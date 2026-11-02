# 06 · Agent Runtime 详细设计规范

> 状态：定稿 · 包：`internal/agent/`

## 1. 职责

- 每 Thread 一个 actor；Turn 状态机；模型流驱动；工具调度（并行/串行）；steer/interrupt；审批挂起；压缩触发点；用量记账。

## 2. Thread Actor 模型

```go
type CmdKind int // Start, Steer, Interrupt, ApproveResolved, CompactNow（删除 Attach：订阅属 gateway，见 01 §3.3）
type Cmd struct { Kind CmdKind; Payload StartPayload|SteerPayload|InterruptPayload|ApprovePayload|CompactPayload; Resp chan error } // 强类型 union + clientReqId+actorSeq 幂等（见 §3 补充）
type Actor struct {
  threadID string; inbox chan Cmd; ctx context.Context; cancel context.CancelFunc
  store Store; ctxeng Engine; providers ProviderHub; tools Registry
  hooks HookEngine; perms PermEngine; exec Executor; cfg ConfigView; bus EventBus
}
func (a *Actor) Loop() // 单 goroutine，顺序处理 inbox + 当前 Turn 状态机
```

- Actor 常驻内存（LRU 128 个，超限钝化：钝化前 drain inbox→Store，运行中 actor 拒绝钝化；inbox 重建后重放排队命令）。
- 跨 Thread 通信只经 `EventBus` + Store，禁止直接调另一 Actor。
- 所有阻塞操作带 `ctx`（Turn ctx），Interrupt 取消。

## 3. Turn 状态机（严格）

```
Idle
 → Preparing: 入队 Start{message, attachments}
    - user_prompt_submit Hook（可改写/阻断）
    - Append user_message + environment(若首 Turn 或已压缩重建) + memory_injection(首 Turn)
    - MaybeCompact 检查
 → Streaming: ctxeng.BuildRequest → provider.Stream
    - 消费 text/reasoning/tool_call 流 → 发 item/delta（不落库）
    - 完成 → 落 assistant/reasoning/tool_call（completed）
    - provider 错误分类处理（见 §6）
 → ToolPhase: 若无 tool_calls → Finishing；否则
    - pre_tool_use Hook（收集 updated_input） → Decide(改写后最终输入) → permission_request auto-answer hooks（仅 allow/deny/ask，不可再改 input） → 需审批则挂起为 ToolPhase:AwaitingApproval{approval_id, deadline}（Approvals 持久化 + 广播，Loop 仍可收 Interrupt/ApproveResolved/expired）
    - 批准后执行：只读并行（max 8），写类串行；每工具 timeout + 输出上限
    - 批准后执行：调度谍词 `serial = Destructive||OpenWorld||needsApproval||!Idempotent`（ReadOnly+OpenWorld→串行，见 07 §1）；只读并行 max 8；并行批按 callIndex 排序回填；`ask_user/elicit` 显式 `timeout=∞`（∞挂起，可被 Interrupt/Steer 抢占，不适用 5min 自动 deny，见 01 §5/13 §4）；tool-approval 才走 `unattended+approval_timeout`。
    - 落 tool_result；post_tool_use/failure Hook（可追加 context/替换结果）
    - 回 Preparing（step+1，检查 max_steps）
 → Finishing:
    - stop Hook（可 block 要求继续）
    - 记忆抽取（异步，不阻塞 turn/completed）
    - 落 turn_stats + usage；发 turn/completed
 → Idle
Interrupt: 任意态 → 取消 ctx → 已产出落库（用户 Interrupt→cancelled，崩溃/系统→interrupted，与 03 §5 对齐） → 孤儿 tool_call 由 ctxeng 修复（补 tool_result） → Idle（Idle 时 Interrupt 幂等 ok）
Steer: Preparing/Streaming/ToolPhase(含 awaiting)/Finishing×Interrupt/Steer 矩阵：Streaming 中等流结束，ToolPhase 长执行/awaiting 下 step 边界排队，Finishing 异步记忆抽取不阻塞；Steer 带 targetStep，多条按 inbox FIFO 依次注入；双 Start 运行中回 conflict（或显式排队版本号），pending→expired 由 actor approvalTimer 按 unattended 执行 CASApproval（仅 tool-approval；elicit 不适用自动过期，见 13 §4）
```

约束：
- `max_steps=32, max_tokens_per_turn=128k, max_cost_micro` 超限 → `notice` + 停等用户。
- step 内 tool_call 解析失败（坏 JSON）→ 当 tool_result error 回模型，不崩。
- 同一 Turn 内 `turn_stats` 唯一。

## 4. 工具调度细节

- 分类：`ReadOnly` 并行；`Destructive/OpenWorld` 串行且必经 perm。
- 超时：`effectiveTimeout = call.args.timeout ?? mcp.tool_timeout ?? tool.default ?? 60s`，超时杀进程组 + `tool_result{error:timeout}`；长工具 `Emit(progress)` 心跳不续租（明确）；shell/grep 沿用各自上限。
- 输出上限：单工具 64KB 文本直传，超限截断头尾（各 16KB）+ 全量 blob。
- 进度：`Emit(progress)` → 转 `item/delta{kind:tool_result partial}`（可选）。

## 5. Sub Agent（P2，预留接口）

- 子 Thread：`parent_thread_id=父ID`，独立 actor；父经 `sub_start` tool 调用，子结果以 tool_result 回父。
- 子上下文不继承父历史，仅传任务描述 + 必要文件引用。

## 6. Provider 错误驱动表

| ProviderErr | 动作 |
|---|---|
| rate_limited | 指数退避+抖动重试（≤3），遵守 Retry-After |
| overloaded | 换 fallback 链下一模型，重试 1 次（fallback 按序，见 08 §4） |
| context_overflow | MaybeCompact(L1+L2) 后重试 1 次，仍溢出则 notice 停下 |
| network/server_5xx | ≤3 次+fallback（`Kind` 含 server_5xx，`Status` 补充；06/08 同表，删除重复定义） |
| auth/invalid_request/content_filter | 0 次，turn/failed + notice + 检查器 |
| yolo | 仍走 Decide 强制 allow+audit{mode:yolo}，二次确认证据落库（不跳过 perm，见 13） |

## 7. 事件发出点

- `item/delta`（流中）、`item/completed`（每次落库）、`turn/started|completed|failed`、`approval/request`（挂起时）、`notification/message`（notice 同步）。
- `presence` 由 gateway 维护，agent 只读。

## 8. 接口

```go
type Runtime struct { actors sync.Map; ... }
func (r *Runtime) StartTurn(ctx, threadID, msg string, attach [][]byte, overrides map[string]any, clientReqId string) (turnID string, err error) // clientReqId 对应 NMP turn/start.client_req_id（见 01 §4），同 thread 同 key 24h 幂等
func (r *Runtime) Steer(ctx, threadID, msg string) error
func (r *Runtime) Interrupt(ctx, threadID string) error
```

## 9. 测试

- 脚本化 FakeProvider：纯文本/多工具并行/失败继续/流中断/工具中中断/steer 时机/审批挂起恢复/max_steps/溢出兜底/中途换模型。
- 并发：同 Thread 双 Start 串行化；不同 Thread 并行无交叉 seq。



