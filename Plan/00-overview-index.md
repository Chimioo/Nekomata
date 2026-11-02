# Nekomata 详细设计规范 — 总览索引（00）

> 来源：`Plan/nekomata-go-architecture.md` 的细化落地版。本目录是实现唯一依据。
> 冲突优先级（冻结）：`00~17` > 总架构除 §0 外的全部章节；总架构仅 §0（一页纸、十条决定、术语表）有效，其余如 §12.2/§16.3/§7.1/§4.3/§4.4/§6.8 与细化不一致处一律以细化为准。
> 架构总览的一页纸、十条决定、术语表以源文档 §0 为准，此处不重复，只做模块分解与落地约束。

## 1. 模块清单与文档映射

| # | 模块 | 设计文档 | 对应架构章节 | 代码包 | 里程碑 |
|---|---|---|---|---|---|
| 01 | 协议 NMP | `01-nmp-protocol.md` | §3 | `api/`, `internal/transport/` | M0/M2/M4 |
| 02 | 领域模型 Domain | `02-domain.md` | §5.1-5.3 | `internal/domain/` | M0 |
| 03 | 存储 Store | `03-store.md` | §4 | `internal/store/` | M0 |
| 04 | 配置 Config | `04-config.md` | §4.4-4.5 | `internal/config/` | M0/M3 |
| 05 | 上下文引擎 ContextEngine | `05-context-engine.md` | §5.4-5.7, §6 | `internal/ctxeng/` | M1 |
| 06 | Agent Runtime | `06-agent-runtime.md` | §7.1 | `internal/agent/` | M0/M1 |
| 07 | 工具系统 Tool | `07-tool-system.md` | §7.2-7.3 | `internal/tool/` | M1 |
| 08 | Provider 层 | `08-provider.md` | §8 | `internal/provider/` | M1 |
| 09 | MCP | `09-mcp.md` | §10 | `internal/mcp/` | M2 |
| 10 | Skill | `10-skill.md` | §11 | `internal/skill/` | M2 |
| 11 | Hook | `11-hook.md` | §9 | `internal/hook/` | M2 |
| 12 | 记忆 Memory | `12-memory.md` | §13 | `internal/memory/` | M3 |
| 13 | 权限/沙箱/工作区 | `13-permission-sandbox-workspace.md` | §12 | `internal/perm/`, `internal/sandbox/`, `internal/exec/` | M1 |
| 14 | 网关/传输/Executor/Relay | `14-gateway-transport-executor.md` | §2, §14 | `internal/gateway/`, `internal/transport/`, `internal/exec/` | M2/M4/M5/M6/M7 |
| 15 | 可观测/安全 | `15-observability-security.md` | §17 | `internal/obs/` | 全程 |
| 16 | 二进制/CLI/移动端 | `16-cli-mobile-packaging.md` | §15, §14.9-14.10 | `cmd/nekomata/`, `mobile/` | M1/M5 |
| 17 | 测试策略与 DoD | `17-testing-dod.md` | §16 | `internal/testkit/` | M0 起 |

## 2. 依赖规则（硬约束）

```
domain ──▶ 被所有包依赖，自身零 IO、零第三方（除 ulid）
store, config ──▶ 只依赖 domain + 标准库 + 声明的第三方
ctxeng ──▶ 依赖 domain, store(只读), config(只读), memory(接口)
agent ──▶ 依赖 domain, ctxeng, provider(接口), tool(接口), mcp(接口), hook(接口), memory(接口), perm, sandbox, exec(接口), store, obs
provider/tool/mcp/skill/hook/memory/perm/sandbox/exec ──▶ 只依赖 domain + 各自接口，不许互相 import 实现
gateway ──▶ 只依赖 api(CoreService 接口) + store 只读子集(devices/approvals/audit，经 CoreService 或受限 Store 接口)，禁止 import agent/store 具体实现；会话表=内存 + approvals 回放，不自建业务状态
transport ──▶ 只依赖 api 帧定义，禁止 import agent/store/gateway 具体实现
api ──▶ 零 internal 依赖，只有纯 struct + 错误码定义
```

- 无全局可变状态。所有可变状态归属：Thread actor / Store 单写连接 / Gateway 会话表。
- 外部世界一律接口注入：`Store, Provider, Executor, Clock, IDGen, Secrets, HTTPDoer, Keyring, FSNotify, ExecRunner`。
- `context.Context` 首参；`errors.Is/As` 可判定；对外错误必须映射到 NMP `data.kind`。

## 3. 全局横切约定

### 3.1 ID 与时间
- ULID 类 ID（`oklog/ulid`，时间可排序）：`thread_id, turn_id, item_id, approval_id, memory_id`。`elicit_id` 同 ULID。
- 密码学 ID（非 ULID）：`device_id = base64url(ed25519 pubkey)`，`core_id = sha256(pubkey)` 指纹；`devices` 表 `id` 即该指纹，`pubkey` 另存 BLOB 并建 UNIQUE 索引。禁止给设备 ID 分配 ULID。
- NMP JSON-RPC `id` 为 opaque 字符串（客户端生成，原样回显），不要求 ULID，与 domain ID 严格区分（`api` 中 `RpcID string` vs `ULID` 强类型）。
- 时间一律 `int64` UnixMillis（UTC）。Clock 接口可注入 FakeClock；生产用系统时钟。
- seq：每 Thread 单调递增 `int64` 从 1 开始，无空洞。分配点为提交时事务内 `lastSeq+1` 原子递增，`in_progress` 不预占；compaction 投影排序键为 `(anchor_seq ?? seq, anchor_after, seq)`，禁止小数 `anchor=38.5` 写法，以 `anchor_seq=to + anchor_after=true` 表示。

### 3.2 错误模型
- Go 内错误：`nekomata/internal/errx` 定义 `Kind` 枚举：`Auth, Scope, NotFound, Conflict, RateLimited, Provider, InvalidConfig, Internal, ContextOverflow, Overloaded, ContentFilter, Network, Cancelled`。
- NMP 错误：`{code, message, data:{kind, retryable, details}}`。`errx.Kind` → NMP `data.kind` 为多对一映射（见 `01 §9` 映射表，`api/errors.go` 穷举 + 单测强制覆盖）：`ContextOverflow→provider(details.contextOverflow)`，`Overloaded/Network→provider|rate_limited(retryable:true)`，`ContentFilter→provider(details.contentFilter, retryable:false)`，`Cancelled→internal(retryable:false, details.cancelled)`（-32000 唯一 retryable:false 例外，见 01 §9）。
- 日志/落库/回显三处错误文本必须脱敏后才可含外部输入。

### 3.3 配置键命名
- TOML snake_case，NMP wire 一律 snake_case（与 Go struct tag 一致），全小写下划线。禁止 camelCase 上线；`api` codegen 规则：Go tag snake → Dart/TS/Kotlin 按各端惯例转换但 wire 保持 snake，未知字段忽略。
- NMP 方法命名：`<namespace>/<verb>` 全小写，事件：`<namespace>/<noun>`。`threadId/afterSeq/deviceId` 等 camel 写法一律改 `thread_id/after_seq/device_id`（见 `01 §2.2` 命名规范表 + CI 反例检查）。新增方法必须更新 `api/schema.json` 并通过 CI diff。

### 3.4 金额与用量单位
- token 整数，成本 `cost_micro`（1e-6 USD）整数，避免浮点。
- 延迟 ms 整数。

## 4. 阅读顺序（实现顺序）

M0：02 → 03 → 04 → 01(inproc) → 06(最小循环) → 17(testkit 骨架)
M1：08 → 07 → 13 → 05 → 15
M2：01(全传输) → 09 → 10 → 11 → 14(部分)
M3：12 → 04(全量) → 15(检查器)
M4-M7：14 剩余 → 16

## 5. 文档维护规则

- 每个模块文档头必须含：状态（草案/定稿/已实现）、负责人（包名）、依赖模块、NMP 影响面。
- 任何接口变更必须同步更新对应文档 + `api/schema.json` + golden 用例。
- 开放问题回链到架构 §19，不在此处另开。


