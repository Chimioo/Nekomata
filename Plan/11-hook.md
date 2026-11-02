# 11 · Hook 系统详细设计规范

> 状态：定稿（M2）· 包：`internal/hook/`

## 1. 事件表（触发点与载荷）

| 事件 | 触发点 | 输入载荷 | 可返回决策 |
|---|---|---|---|
| session_start/end | Thread 打开/归档 | thread, project | additional_context, system_message |
| user_prompt_submit | 用户消息入库前 | text, attachments | allow/deny/block, updated_input, additional_context |
| pre_model_request | 每次发模型前 | ModelRequest 草稿（脱敏） | additional_context（追加 Fragment），受保护字段不可改 |
| post_model_response | 单次模型完成 | usage, text | 审计/记账用，decision 忽略 |
| pre_tool_use | 工具执行前（perm 之前） | tool{name,input} | allow/deny/ask, updated_input, additional_context |
| post_tool_use/failure | 工具完成/失败 | result/error | additional_context, suppress_output, updated_result |
| permission_request | 即将弹窗时 | approval 草稿 | allow/deny/ask（自动应答） |
| pre_compact/post_compact | 压缩前后 | covers, summary | 必须保留指令 / 备份通知 |
| turn_stop | Agent 想结束时 | draftSummary | block(要求继续)+reason |
| notification | Core 通知用户时 | level,text | 转发外部（ntfy/Telegram），可 suppress |
| subagent_start/stop | 子 Agent 起止 | parent/child | 审计 |
| memory_write | 记忆写入前 | candidate | deny(过滤敏感)/改写 content |

## 2. 处理器类型

| 类型 | 执行 | 超时/失败 |
|---|---|---|
| command | 子进程，stdin 事件 JSON，stdout 决策 JSON；exit 0=成功，2=阻断并反馈 stderr，其余=非阻断错 | 默认 10s；on_error fail_open(默认)/fail_closed |
| http | POST 事件 JSON → 决策 JSON | 同上，重试 1 次 |
| builtin | Go 内置（secret 扫描、gofmt 等） | 永不超时（限 5s） |
| llm(P3) | 小模型判断 | 预留接口，不在 P1 实现 |

决策 JSON（全可选）：
```json
{"decision":"allow|deny|ask|continue|block","reason":"...","updated_input":{...},
 "additional_context":"...","system_message":"...","suppress_output":false}
```

## 3. 合并与执行规则

- 同一事件多 Hook 并行（command/http 并发跑，限 8 并发）；可改写类（user_prompt_submit/pre_tool_use 的 updated_input）按 scope 串行叠加：全局→项目→会话。
- 决策合并：deny > ask > allow；block > continue；Hook 只能降级（allow→ask/deny），不能升级（ask→allow、deny→allow），`permission_request` auto-allow 需 admin 且高危工具（rm/edit 外网/sampling）禁止自动 allow（记审计）。`additional_context` 按 hook 名确定性排序拼接（禁止完成序，保证缓存友好），各包 `<nekomata:fragment kind='hook_context'>`。
- matcher：`{tool: glob|regex, path: glob, mcpServer: glob, eventData: expr}`；无 matcher = 全匹配。
- 每次运行记 `hook_run{hook, event, exitCode, latencyMs, decision}` Item（UI 折叠）。
- 工作目录 = 项目根；env 注入 `NEKOMATA_THREAD_ID/TURN_ID/PROJECT_ROOT/EVENT`。

## 4. 配置示例（TOML，以此为准）

```toml
[[hooks]]
event='pre_tool_use'; matcher.tool='shell'; type='command'
command='./.nekomata/hooks/guard.sh'; timeout='5s'; on_error='fail_closed'
[[hooks]]
event='post_tool_use'; matcher.tool='edit'; matcher.path='**/*.go'
type='command'; command='gofmt -w {{path}}'
[[hooks]]
event='notification'; type='http'; url='https://ntfy.example.com/nekomata'
```

字段：`event, matcher{tool,path,mcpServer}, type, command|url|builtin, timeout, on_error, enabled, scope`。

## 5. 安全

- 项目级 Hook = 可执行代码 → Workspace Trust 后加载；远程改 Hook 需 admin。
- `additional_context` 视为不可信数据（EscapeFragment + hook_context 包装），永不升 system 指令。
- secret 扫描 builtin 在 memory_write/pre_tool_use 默认启用（可关，需 admin；关闭后 OAuth token 扫描仍强制，Hook stdout/stderr 强制过 Redact，见 15）。`updated_input` 串行叠加后 `Decide` 输入必须为最终执行输入并记审计（防 Hook 改写绕过 allowlist，见 06 §3）。

## 6. 测试

- 退出码语义矩阵；超时 fail_open/closed；并行/串行合并 golden；matcher；http 失败；未信任项目不加载；additional_context 落 Item。
