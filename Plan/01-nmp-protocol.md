# 01 · NMP 协议详细设计规范

> 状态：定稿（M0 inproc 先行，M2 全传输）· 包：`api/`, `internal/transport/`, `internal/gateway/`（服务端点）

## 1. 职责与非目标

- 职责：定义 UI↔Core 唯一契约。含帧格式、连接生命周期、方法/事件表、seq/重放、背压、多客户端、版本协商。
- 非目标：不定义 UI 渲染、不定义模型语义、不承载传输加密细节（由 transport/gateway 文档定义）。

## 2. 帧格式（JSON-RPC 2.0 严格子集）

### 2.1 传输帧
每帧 = 一行 JSON（stdio/UDS）或一条 WS 文本消息。字段：

```json
{"jsonrpc":"2.0","id":"req-01","method":"thread/list","params":{}}
{"jsonrpc":"2.0","id":"req-01","result":{}}
{"jsonrpc":"2.0","id":"req-01","error":{"code":-32001,"message":"not found","data":{"kind":"not_found","retryable":false}}}
{"jsonrpc":"2.0","method":"item/delta","params":{"thread_id":"...","seq":0,"item_id":"...","delta":"..."}}
```

- `id`：JSON-RPC 请求 ID，opaque 字符串，客户端生成（递增/随机均可），服务端原样回显。与 domain ULID 严格区分（`api` 中 `RpcID` vs `ULID`）。
- 请求必带 `method`，响应必带 `id` + `result|error` 二选一，通知仅 `method+params`。
- 未知字段忽略（向前兼容）。`params` 缺省视为 `{}`。
- 命名规范：wire 一律 snake_case。方法 `<ns>/<verb>`、事件 `<ns>/<noun>` 全小写；字段 `thread_id/after_seq/item_id/device_id` 等，禁止 camelCase。CI 设反例检查。
- 帧大小上限（唯一源为 `initialize result.limits`）：整帧 `max_frame_bytes=16777216`，单 `params` `max_params_bytes=4194304`（`blob/put` chunk 除外，按解码后计），`blob` 单块解码后 `max_blob_chunk_bytes=1048576`（编码后约 1.37MB 仍受 `max_frame` 约束）。超限返回 `code=-32602, kind=invalid_config, retryable:false, data.details{limit, actual}`；`-32600` 仅保留给首帧非 `initialize`/非法 JSON-RPC 信封。

### 2.2 方法命名与版本
- 命名：`<ns>/<verb>` 全小写。ns 白名单：`initialize, authenticate, thread, turn, approval, elicit, config, provider, mcp, skill, hook, memory, fs, blob, device, system, executor`。
- 事件（S→C 通知 + S→C 请求）：`item/*, turn/*, approval/request, elicit/request, mcp/oauth, notification/*, presence/*`。
- 协议版本：`protocol="nmp/1.0"`。`initialize` 协商 `min/max`，服务端返回实际选用版本。

## 3. 连接生命周期（状态机）

```
Disconnected → Connecting(TCP/WS握手或UDS连接)
  → HelloSent(initialize 已发) → Ready(收到 initialize result)
  → AuthNeeded(远程且未配对) → Authenticating → Ready
  → Attached(thread/attach 可选) → Streaming
  任意态 --(断线/帧错误)--> Reconnecting --(attach afterSeq)--> Streaming
```

### 3.1 initialize
```ts
// C→S
{protocol:"nmp/1.0", client:{name:"nekomata-flutter", version:"0.3.0", platform:"android"},
 capabilities:{mcpApps:true, images:true, notifications:true}}
// S→C result
{protocol:"nmp/1.0", server:{version:"0.3.0", platform:"linux/amd64"},
 capabilities:{sandbox:"landlock"|"seatbelt"|"none", executors:["local"], features:["memory","relay","mcpApps"]},
 limits:{max_frame_bytes:16777216, max_params_bytes:4194304, max_blob_chunk_bytes:1048576, heartbeat_ms:15000, heartbeat_miss:3}}
```
- 本机传输（inproc/UDS/stdio）跳过 authenticate；远程必须 authenticate 否则除 `initialize/authenticate/challenge/system/info/device/pair/mcp/oauth_callback` 外一律 `kind=auth`。交集为空 → `kind=invalid_config, code=-32602, data{server_min, server_max}` 并断开。删除“帧头 codec 位”表述：JSON 帧无头，codec 在 Hello 协商，默认 `json`。

### 3.2 authenticate（仅远程）
- `authenticate/challenge{device_id} → {nonce:32B, server_time}`（nonce 服务端随机，5min TTL，单次有效）。
- `authenticate{device_id, nonce, signature(ed25519), pubkey?（仅 pair 后首次可补）}` → `result{scopes:["chat"], server_time}`。
- 失败：`auth` + 客户端退避（服务端不 sleep；`device_id` 维度 5 次失败锁定 5min + 审计，IP 桶 60/min 限流）。Endpoint 持久化 `{core_id, cert_fp, device_id, privkey(Keystore), scopes}`；Relay 明确外层 TLS(to Relay)+内层 Noise E2E(Core↔UI)，Relay 仅转发 `{core_id, ciphertext}`。

### 3.3 thread/attach
- `attach{thread_id, after_seq} → {thread, last_seq, replayed:N}`，随后按 `seq ASC` 分页回放（`limit=100` 循环/`has_more`，或流式分批终批后发 `thread/caught_up`）。`item_id` 为 Streaming 开始预分配 ULID（`snapshot/delta/completed` 同 ID），多 in_progress 按 `started_at` 排序逐发 `snapshot`。
- 若有 in_progress Item：先发 `item/snapshot{item_id, accumulated}` 再继续 `item/delta`。
- 空洞定义：仅 `after_seq > last_seq`（客户端超前/fork 旧游标）→ 回 `kind=conflict, data{last_seq}` 并强制 `thread/read` 全量；正常重放永不空洞。

## 4. 完整方法表（含签名与 scope）

| 方法 | params | result | 所需 scope | 说明 |
|---|---|---|---|---|
| initialize | Hello | HelloResult | none | 首帧必须是它 |
| authenticate | AuthReq | AuthRes | none | 远程 |
| thread/list | `{archived?, projectId?, limit, cursor}` | `{threads[], nextCursor}` | observe | 分页 cursor=lastId |
| thread/create | `{projectId, title?, profile?, overrides?}` | `{thread}` | chat | |
| thread/read | `{thread_id, after_seq?, limit?}` | `{items[], lastSeq}` | observe | 供重放/分页 |
| thread/fork | `{thread_id, at_seq, title?}` | `{thread}` | chat | 复制 ≤atSeq 的 Item（新 ID，新 seq 从 1）+ branch_marker |
| thread/rename, archive, delete | `{thread_id,...}` | `{ok}` | chat(delete 需 admin? 否，chat 即可；批量清空需 admin) | delete=软删除 |
| thread/search | `{query, project_id?, limit}` | `{hits[{thread_id,seq,snippet}]}` | observe | 走 FTS |
| thread/attach, detach | `{thread_id, after_seq?}` | `{last_seq}` | observe | 订阅/退订事件；`attach` 重放见 §3.3 |
| turn/start | `{thread_id, message, attachments?[], overrides?, client_req_id?}` | `{turn_id}` | chat | message 为空且 attachments 非空允许；`client_req_id` 同 thread 同 key 24h 内幂等（重放返同一 `turn_id`，见 06 §8） |
| turn/steer | `{thread_id, message}` | `{ok}` | chat | 运行中追加 |
| turn/interrupt | `{threadId}` | `{ok}` | chat | 幂等 |
| approval/respond | `{approval_id, decision:allow|deny, memo?}` | `{ok, winner:bool}` | chat | 先答先得，非 winner 返回 winner=false |
| elicit/respond | `{requestId, result}` | `{ok}` | chat | 对应 elicit/request |
| config/read, write | `{scope:global|project|thread, project_id?, thread_id?, keys?}` / `{scope, ..., patch, actorNote}` | `{config, version}` / `{version}` | observe / admin(project/global 写需 admin；thread 写需 chat) | write 返回新 version，触发热加载 |
| config/schema | `{}` | `{jsonSchema}` | observe | |
| provider/list, models | `{}` | `{providers[{id, models[]}]}` | observe | 不含密钥 |
| provider/test | `{providerId, model?}` | `{ok, latencyMs, renderedRequest(redacted)}` | admin | 干跑 |
| provider/setSecret | `{name, value}` | `{ok}` | admin | 只写 |
| mcp/list, status, restart | | | observe/admin | restart 需 admin |
| mcp/appCall | `{server, callId, payload}` | `{result}` | chat | MCP Apps 回调桥 |
| mcp/oauthCallback | `{server, code, state}` | `{ok}` | admin | |
| skill/list, read, lint | | | observe | enable 需 admin |
| hook/list, test | `{event, payload}` | `{decision}` | observe/admin | test 需 admin |
| memory/* | 见记忆文档 | | chat 读写；批量导出/清空 admin | |
| fs/list, stat, read | `{executor_id?, path, offset?, limit?}` | | observe（读） | 受 perm 约束；写操作经 `executor/*`（需 exec-proxy，见 14 §5 冻结 A-minimal） |
| blob/put, get | 分块 `{blobId?, chunkIndex, bytesB64, eof}` | `{blobId, sha256, size}` | chat | 见 §6 |
| device/list, revoke | | | admin | |
| device/pair | `{code, device_id, name, pubkey}` | `{device_id, scopes}` | none（单次码+速率限制豁免，见 §3.2 前白名单） | 配对流程见网关文档；需 Core 侧/已有 admin 确认（`approval/request{kind:pair}`，见 §5 事件扩展） |
| system/info, doctor, usage | | | observe | usage 分页；`system/ping{id, client_time}→{server_time}` 双向心跳（WS 协议层 ping 互补，非替代）；inproc 豁免心跳或放宽至 60s |
| executor/list | `{}` | `{executors[{id, platform:{os, arch, shell, sandbox, tools}}]}` | observe | `platform` schema 进 `api/schema.json`；执行面冻结为 A-minimal（见 14 §5）：仅 `executor/run` 可调（exec-proxy），文件走 `fs/*`+`blob/*`，禁双轨 |
| executor/run | `{command, cwd?, env?(K=V[]), timeout_ms?}` | `{stdout, stderr, exit_code}` | exec-proxy（admin 蕴含） | 服务端 opt-in（`serve --executor-run`，缺省关闭）；超时钳 10min，命中按 exit 124 完整返回；env ≤64 项×4k；超大帧由传输层拒 |

未知方法：`-32601, kind=invalid_config, retryable=false`。

## 5. 事件表（S→C）

| 事件 | params 关键字段 | 持久化? | 说明 |
|---|---|---|---|
| item/delta | `{thread_id, item_id, kind, delta, total_bytes}` | 否 | 流式增量，不占 seq |
| item/completed | `{thread, item{...full}}` 含 seq | 是 | 落库后才发 |
| item/snapshot | `{thread_id, item_id, accumulated}` | 否 | 重连时补发进行中内容 |
| turn/started, turn/completed, turn/failed | `{thread_id, turn_id, reason?}` | turn_stats 落库 | |
| approval/request | `{approval_id, thread_id, tool, summary, diff?, risk}` | 是 approvals 表 | 挂起可补发 |
| approval/resolved | `{approval_id, winner_device, decision}` | 是 | 广播给非 winner |
| elicit/request | `{elicit_id, thread_id, schema, prompt}` | 是 | ask_user/MCP elicitation |
| thread/updated | `{thread_id, last_seq, title?}` | 否 | 列表刷新提示 |
| mcp/status | `{server, status}` | 否 | |
| mcp/oauth | `{server, authUrl, fallbackCode}` | 否 | 需用户打开浏览器 |
| notification/message | `{level, text}` | 否 | notice 镜像 |
| presence/update | `{thread_id, viewers[]}` | 否 | 仅提示 |

S→C 请求（需回执）：`approval/request{approval_id}/elicit/request{elicit_id}`，客户端必须回 `approval/respond{approval_id}/elicit/respond{elicit_id}`（废止混用 `requestId`）。超时策略拆分（冻结）：tool-approval 走无人值守 `wait|deny-readonly|deny-all`，`wait` 必须配 `approval_timeout`（默认 5min 超时转 deny，见 13 §4）；`elicit/ask_user` 走 ∞挂起（可被 Interrupt/Steer 抢占，不适用 5min 自动 deny，见 06 §3）。`approval/request` 拆 `tool_approval{thread_id, tool…}` vs `pair_approval{core_id, device_id…}（thread_id nullable）`，或新增 `device/confirm` 方法；`elicit/*` 持久化到 `elicitations` 表（非 `approvals`）。

## 6. blob 通道

- `blob/put{blobId?(首块缺省服务端分配), chunkIndex(从0), bytesB64(≤1MB 解码后), eof:bool, mime?, totalSize?}` → 每块回 `{receivedBytes}`，末块回 `{sha256, size}`。
- 续传：重发 `blob/put{blobId, chunkIndex: nextExpected}`，服务端回 `expectedChunk` 纠偏。
- `blob/get{sha256|blobId, offset, length}` → `{bytesB64, eof, totalSize}`。
- 内容寻址：最终以 sha256 为主键，refcount+1。

## 7. seq、重放、背压、心跳

- seq 分配：提交时事务内 `last_seq+1` 原子递增（`in_progress` 不预占）；`item/delta` 不占 seq；`item/completed` 必带 seq。`item/snapshot` 不占 seq。
- 重放：`attach{after_seq}` 按 seq 升序回放（见 §3.3 分页/`caught_up`）；`after_seq > last_seq` 才视为冲突（回 conflict+全量 `thread/read`），正常永不空洞。
- 背压：唯一所有者为 `gateway/session_queue`（NMP 层），`transport` 仅暴露 `CloseNotify`。队列分级：`control（approval/elicit/turn/*）永不合并永不丢，满则反压停读 actor`；仅 `item/delta+presence` 可合并（`total_bytes` 守恒）。配额 `control 64 + data 256`，仅 data 持续积压 `>30s` 才断开走 snapshot 重连。
- 心跳：`heartbeat_ms=15000, miss=3（45s 任一方向可关）`；`ConnectivityChanged/WS close` 立即重连（不等 45s）；inproc 豁免或 60s。`control` 帧（如 approval）队列满也不丢（见上）。

## 8. 多客户端与审批竞态

- 同一 Thread 多 attach 均收全量事件；`turn/*` 写操作按到达顺序串行进 actor inbox。
- 审批：`approvals` 行状态机 `pending→approved|denied|expired`；`respond` 用 `UPDATE ... WHERE status=pending` 原子抢占，抢到者 winner=true，其余收 `approval/resolved`。
- presence 仅用于 UI 头像，不参与决策。

## 9. 错误码表

| JSON-RPC code | data.kind | retryable | 场景 |
|---|---|---|---|
| -32000 | internal | true（`cancelled` 例外 false） | 未分类服务端错（`Cancelled→internal(retryable:false, details.cancelled)`，-32000 唯一 retryable:false 例外） |
| -32001 | auth | false | 未认证/签名错 |
| -32002 | scope | false | 越权 |
| -32003 | not_found | false | thread/item/device 不存在 |
| -32004 | conflict | false | seq 空洞/fork 点非法/并发写冲突 |
| -32005 | rate_limited | true(+retryAfterMs) | 限流 |
| -32006 | provider | true/false(按子码) | 模型错，details.providerKind；`ContextOverflow→provider(retryable:false,details.contextOverflow)`；`Overloaded/Network/5xx→provider|rate_limited(retryable:true)`；`ContentFilter→provider(details.contentFilter,retryable:false)`（`api/errors.go` 穷举+单测） |
| -32007 | invalid_config | false | 参数/配置非法 |
| -32600/32601/32602 | invalid_config | false | 帧/方法/参数层 |

## 10. Schema-first 流程

1. Go struct 在 `api/types.go` 为源（`json:"xxx" jsonschema:"..."`）。
2. `go generate ./api` → `api/schema.json` + `api/ts/*, api/dart/*, api/kotlin/*`（签入）。
3. CI 校验 `git diff --exit-code api/`；UI 仓库以 schema 为源做类型检查。
4. `codecs`：`Hello{protocol_min, protocol_max, codecs:["json"]}` → `HelloResult{protocol, codecs}`（见 §3.1 交集协商）；`cbor` 为新 `protocolMinor`，不改语义。Transport 定义为 `SendFrame(Payload)/RecvFrame()` 单 NMP 帧语义（stdio/UDS 行定界 `\n`+max_frame 校验+UTF8，WS 为 TextMessage）；一致性断言为 canonical JSON sha256 一致，非 wire 字节一致。

## 11. 边界与测试要点（回链 17）

- 旧 UI 连新 Core：未知 kind/event 忽略 + 折叠卡；未知方法回 -32601。
- FaultTransport 下一致性：同场景各传输 `thread/read` 规范化哈希一致。
- 帧 fuzz：畸形 JSON、大帧、乱序、重复帧不得 panic。




