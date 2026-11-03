# Nekomata 架构文档（实时维护）

本文件是项目架构的唯一实时视图，随每次实现同步更新。
设计依据：Plan/00~17（实现唯一依据）+ 总架构 S0（一页纸/十条决定/术语表）。
当前状态：M0 完成，M1 核心完成，M2 传输/网关/hook/agent 接线 + skill/hook/mcp/memory/配对/relay 骨架落地。

## 1. 仓库布局（实际）

- go.mod: module nekomata, go 1.24, 零第三方（标准库 only）
- api/: NMP wire 类型（含 AttachResult 分页字段） + 错误码 + CoreService 接口（零 internal 依赖）
- internal/errx, idgen, domain, store, config, testkit：见 M0（不变）
- internal/provider: Fake + openai-chat SSE 适配器 + cassette 回放
- internal/tool: builtin（read/grep/glob/write/edit/shell桩，截断，CleanName，IsSerial）
- internal/perm, sandbox, exec：不变
- internal/ctxeng: BuildRequest（base_system → skill_catalog → history 顺序）+ Registry + ProjectForUI + L1/L2 压缩
- internal/agent: 串行 + perm 门控 + pre_tool_use Hook（updated_input 透传 + hook_run 落库）+ Turn 边界 MaybeCompact
- internal/transport: Transport 接口 + FrameConn（行定界/max_frame/UTF8）+ StdioTransport + TCP dial/listen + FaultTransport（control 永不丢）
- internal/gateway: Dispatch（鉴权 scope 矩阵 + 审计 + attach 分页/has_more/caught_up + presence）+ Approvals（tool 5min/elicit 永不过期/先答先得 CAS）+ 持久化镜像（OnPersist/OnResolve → CoreService → store 表，内存 CAS 保持裁决权威）+ PairManager（ed25519+X25519 QR，一次码+nonce 单次+revoke 拉黑）
- internal/hook, skill, mcp, memory：M2 骨架（不变）
- internal/relay: 不透明帧 Router（按 core_id，64 帧/60s 缓冲隔离；E2E Noise 在 M6）
- internal/obs: 不变
- cmd/nekomata: exec/doctor/serve/pair/relay/chat桩/sandbox-exec 拒绝直调
- nekomata/: Flutter UI（M2 接入 NMP；当前为默认模板，未改动）
- Docs/: 只读参考，不可修改；Plan/: 实现唯一依据

依赖规则：api 零 internal 依赖；domain 仅依赖 idgen；store/config 仅依赖 domain+标准库；
ctxeng 依赖 domain/store/config；agent 依赖 domain/ctxeng/provider/tool/perm/hook/store；
gateway/relay 仅依赖 api/domain；transport 仅依赖 api；
provider/tool/perm/sandbox/exec/hook/skill/mcp/memory 仅依赖 domain+自身接口。
tool 经 Resolver 用 workspace；mcp 自带 CleanName 拷贝；ctxeng 用 SkillEntry 拷贝（不 import skill）。

## 2. 模块实现状态

- 01 NMP/14 网关传输：inproc + 行定界帧（stdio/TCP 同语义）+ scope 矩阵 + 审计 + attach 分页 + presence + 背压队列（control 64 永不丢/data 256 合并丢旧）+ FaultTransport。WS bearer 与 Noise E2E 在 M2 后续/M6。
- 14 配对：ed25519 设备密钥 + X25519 noise_pub（QR 预置，M6 IK 用）+ 一次码 5min + nonce 单次 + 确认/撤销；CLI pair 可用；devices 表持久化随 sqlite 后端。
- 14 Relay：不透明路由 + 隔离 + TTL + 有界缓冲；出站 WS 附着在 M2。
- 05/10 接线：skill_catalog 注入 System（80 字截断 + EscapeFragment + kind 包装 + base→catalog→history 顺序）。
- 06/11 接线：pre_tool_use Hook（updated_input 作为 Decide 与执行的唯一输入 + hook_run 落库）。
- 07/08/13/15/02/03/04：同上轮（不变）。
- 09 MCP 真实传输（stdio/http）、12 SQLite 持久化、16 CLI 全量、Flutter NMP：未开始。

## 3. 关键不变量（已落实，新增）

- scope：observe/chat/admin/exec-proxy 分级，admin 全通，exec-proxy 仅 executor/*；远程默认 none（device/pair 与 oauthCallback 豁免）；本机传输默认 admin。
- 审计每调用（method/ok/latency）；审批先答先得；tool 过期转 deny，elicit 永不过期。
- attach 分页 limit+1 探测 + has_more/caught_up；presence 按 thread 记录活跃连接。
- transport 只收发 + CloseNotify；背压归 gateway/session_queue；control 帧在故障注入下永不丢（单测）。
- TCP 回环 dial 在本沙箱被禁：相关测试遇权限错误自动 skip，真实环境跑全量。

## 4. 构建与验证（离线可用）

设置 GOMODCACHE/GOCACHE/GOPATH 到项目内 .gomodcache/.gocache/.gopath，GOPROXY=off，
然后 go build ./... / go vet ./... / go test ./... 全绿。
go run ./cmd/nekomata exec/doctor/serve/pair/relay 可用。

## 5. 下一步

- MCP 真实传输（stdio 子进程 + http）+ list_changed 只影响新 Turn + Apps/oAuth 桩。
- gateway approvals 表持久化 + elicitations 表 + devices 表（随 sqlite 后端）。
- skill extra_roots 热加载（fsnotify 轮询）+ tool_budget 阈值 + memory SQLite（M3）。
- WS bearer + 出站 Relay 附着 + Flutter NMP 接入。
