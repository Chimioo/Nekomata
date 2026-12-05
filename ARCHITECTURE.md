# Nekomata 架构文档（实时维护）

本文件是项目架构的唯一实时视图，随每次实现同步更新。
设计依据：`Plan/00~17`（实现唯一依据）+ 总架构 S0（一页纸/十条决定/术语表）。
当前状态：后端 M0–M4 核心完成（协议、Core、Agent、工具、Provider、MCP、记忆、网关、
传输、CLI、SQLite），Flutter UI 已接入 NMP（含 Noise E2E 双闭环）；远程 Executor
（Core→Core）已落地；剩余为 M5 真机验证、M7 手机无障碍自动化与运营侧收尾。

## 1. 仓库布局（实际）

- `go.mod`: module `nekomata`, go 1.24；第三方仅 `modernc.org/sqlite`（纯 Go，CGO=0）
  与 `golang.org/x/sys`（Windows 磁盘自检）。
- `api/`: NMP wire 类型、错误码、`CoreService`/`AdvancedCore` 接口（按 thread/turn/
  approval/config/provider/mcp/skill-hook/memory/file/workspace/system/event 能力分组）、
  `methods.go`（方法契约唯一事实源：白名单 + scope + 认证豁免 + 审计脱敏标记，
  gateway 授权、`api/schema.json`、serve 认证门全部由它派生）、`api/schema.json`
  （由 `go generate ./api` 经 `cmd/schemagen` 生成）。零 internal 依赖。
- `internal/domain`: Thread/Turn/Item/Fragment、kind 表、校验、Transition、投影排序、
  `EscapeFragment`/`WrapFragment`、`CoveredBy`。零 IO。
- `internal/store`: 单一 `Store` 接口；默认 SQLite（WAL + FTS5 + 内容寻址 blob），
  `-tags nosqlite` 使用纯内存后端（离线/测试）。含 turns/elicitations/devices/trust/
  memories/approvals/usage/blob GC、崩溃恢复、迁移版本。
- `internal/config`: 完整四层配置（默认<全局<项目<会话/单轮）、TOML 子集解析器（含
  `[[hooks]]`/dotted key/inline table）、合并/校验、`SecretStore` 模板、Trust 指纹、
  热加载 `Service.Watch`、`WritePatch`/`Schema`。
- `internal/ctxeng`: Fragment 注册表 + `ProjectForModel`（工具配对修复、reasoning 跨族
  剥离、能力降级、缓存断点）+ L1/L2 压缩（L1 归档 stub、L2 摘要 + memory candidates、
  撤销/锚点排序）+ `ProjectForUI`。
- `internal/agent`: 每 Thread 串行 Turn、多 step 工具循环、只读并行（max 8，结果按 call 序回填）+ 基线模型工具（todowrite/skill/同步 subagent，depth 上限 1）、Hook 全事件接线、审批 broker、
  API 适配层按能力拆分文件（`service_threads/workspaces/providers/mcp/files/...`，共享
  `Service` 状态），不再单文件堆叠、
  steer/interrupt、max_steps/max_tokens、usage/turn_stats、事件 sink、凭据/记忆重注入；AGENTS.md/CLAUDE.md 上下文装配（`LoadProjectContext`）。
- `internal/tool`: 动态 Registry + 内置 read/write/edit/grep/glob/shell/web_fetch/
  ask_user/memory_*；路径守卫、SSRF 防护、原子写、MTIME 冲突、截断+blob。
- `internal/provider`: OpenAI Chat、OpenAI Responses、Anthropic Messages、Gemini、
  compat 模板/body_merge/body_ops、SSE 统一事件、重试分类、Hub。
- `internal/mcp`: Manager 生命周期、stdio 子进程、streamable HTTP（initialize/session/SSE）、
  工具命名清洗与 allow/deny、EscapeFragment、重启/状态。
- `internal/skill`, `internal/hook`, `internal/memory`: 发现/解析/目录预算；command/http/
  builtin Hook（并行+确定性合并、fail_open/closed、secret_scan）；三层 Scope 记忆
  （写模式、去重、打分、注入预算、衰减、store 后端）。
- `internal/gateway`: 完整 NMP 方法路由（thread/turn/approval/elicit/config/provider/
  mcp/skill/hook/memory/fs/blob/device/system；`dispatch_<domain>.go` 按域拆分，
  router 只做前缀分派）、scope 矩阵（唯一来源 `api/methods.go`）、审计（脱敏）、限流、
  attach 分页/重放、审批先答先得/过期、连接生命周期、事件投递、per-boot loopback
  token 门（M5 Keystore 代管，空即关闭）；工作区信任（threadless trust approval）
  在 `thread/create` 创建、`thread/attach` 复用并投递到当前连接，避免 UI 订阅晚于
  create 时永久停留在 readonly。
- `internal/transport`: 行定界 FrameConn（TCP/stdio/UDS）、WebSocket（RFC6455 最小实现，
  含 TLS 由调用方包裹）、inproc 管道、FaultTransport、Noise 承载（`NoiseConn`，
  仅依赖 stdlib 的 `noise` 原语包做 XX/IK 握手 + base64 成帧）。
- `internal/relay`: 不透明按 core_id 路由 + 离线短缓冲；`nekomata relay` 提供 WS relay，
  Core 出站 attach（`--noise` 时整条出站链路经 Noise 加密）。
- `internal/obs`: `Redact`、JSONL 审计、slog、请求快照 Inspector、doctor（磁盘/DNS/
  时钟/沙箱/可写）。
- `internal/sandbox`, `internal/exec`: 能力降级矩阵、`WorkspaceSession` 路径守卫
  （sandbox 持有，零 internal 依赖；exec 仅类型别名再导出）、路径规范化/逃逸拒绝、
  LocalExecutor（进程组超时清理）、RemoteExecutor（Core→Core：TCP/WS + 可选 Noise XX/IK +
  bootstrap token，经 `executor/run` 执行、`executor/list` 取平台；冻结 14 §5
  选项 A-minimal，FS 复用既有 `fs/*`+`blob/*`，不另起双轨）。
- `internal/workspace`: opencode 工作区机制（多根 + git worktree 隔离 + 会话搬移）：
  `Manager` 拥有 `default`（主根）与 `.nekomata/workspaces.json` 持久化的隔离目录
  （git 仓库用 `git worktree add --detach/-B`，非 git 用 `mkdir`；目标默认主根的
  sibling `<base>--<id>`）；`workspace/add` 可登记任意现有目录（`linked`，移除只删
  记录不动用户文件）；`workspace/list|create|add|remove` + `thread/move|rename|autotitle`
  经 NMP 暴露（`workspace/list:observe`，其余 `chat`；`thread/move` 为安全边界切换，
  下一 Turn 起按新 `project_id` 路由工具路径与环境 `cwd`）；每工作区独立 Trust
  指纹与只读降级（`agent.TrustedLookup` 按 Turn 强制非读工具 deny）；`tool` 经
  `ResolveContext` 按 ctx 工作区路由，`fs/*` 按 `workspace_id` 选根；CLI
  `nekomata workspace list|create|add|remove` + `nekomata thread move|rename`；Flutter
  `CodexShell` 工作区分组边栏（添加现有目录/创建/删除/搬移，`force` 丢弃未提交改动）。
  首轮完成后 `agent.GenerateTitle` 用当前模型生成短标题（`thread/updated` 推送；
  仅覆盖 `New thread`/`untitled` 等占位标题，手动重命名不会被覆盖）。
- `internal/perf`: 冻结的性能基线表（`Baselines`，零依赖）+ `TestFrozenBaseline` CI 门
  （10k 夹具与 store/ctxeng 的 report-only 基准同构，双后端实测；测试代码依赖
  store/ctxeng/domain/provider）。
- `cmd/nekomata`: serve/chat/exec/pair/relay/doctor/export/import/version（`main.go` 只做
  分发，子命令各自 `cmd_<name>.go`；serve 支持 `--noise xx|ik [--noise-key FILE]` 的 TCP Noise 接入；自带 UI 的子进程模式用 `--bootstrap-token`/`NEKOMATA_BOOTSTRAP_TOKEN` + `--exit-on-stdin-close`，UI 退出即收尾，不留 loopback 孤儿）。
- `cmd/schemagen`: 生成 `api/schema.json`。
- `nekomata/`: Flutter UI（`main.dart` 仅入口/再导出；`app.dart` 主题与启动壳，
  `features/chat/`、`features/endpoint/` 按特性分文件，测试继续从 `main.dart` 导入）。
  Windows 桌面优先：NMP TCP/WS 客户端、Noise XX/IK E2E、`cryptography` 纯 Dart 原语与 Go 互操作向量回归、Codex 三栏 Shell + 项目文件夹边栏 + 空态 composer、连接页 Noise 选择器（off/xx/ik + 本地/对端静态键）、设置页权限双开关 + 提供商管理（CRUD/测速/拉取模型，保存即热重载） + 默认模型配置（profiles.default 读写 + provider/test）+ 功能开关（记忆/MCP 即时开关）、流式聊天、内联审批卡、模型选择器；聊天转录采用 pi 风格静默默认：工具调用与结果合并为单行摘要，输入/输出与 Hook 内部事件默认折叠隐藏，Ctrl+O 或视图菜单按需展开；自包含启动默认先拉起应用内置 Core 并自动连接（Android 经 `app.nekomata/core` MethodChannel → `CoreService`，桌面经 `dart:io` 子进程 + 随机 loopback 端口 + per-boot token），启动失败页仍可切到远程 Core 手动模式）。
- `scripts/`: `build-app.sh` 构建自包含分发（Core + UI，桌面产物在 `dist/`、Android 为含 jniLibs Core 的 APK）；`build.sh` 仅交叉编译 headless Core（无 UI）；`build-android.sh` 只 stage Android Core ELF。
- `Docs/`: 只读参考；`Plan/`: 实现唯一依据。

依赖规则：`api` 零 internal 依赖；`domain` 仅依赖 idgen；`store/config` 仅依赖
domain+标准库/声明依赖；`ctxeng` 依赖 domain/store/config/provider 接口；`agent` 依赖
domain/ctxeng/provider/tool/perm/hook/store/mcp/skill/memory 接口 + `workspace`
（按 Turn 路由工作区根与信任，不含 git 进程细节）；`workspace` 仅依赖
`sandbox`（`WorkspaceSession` 守卫复用）与标准库，不依赖 `exec`；`gateway` 仅依赖
api（+obs 脱敏）与 transport 承载类型（Noise 接入所需，不含业务状态），
授权/认证豁免只读 `api` 方法契约；
`transport` 仅依赖 api 与 stdlib `noise` 原语；`internal/noise` 零 internal 依赖；
`exec` 另依赖 transport/noise 做 RemoteExecutor（transport 不依赖 exec，无环；
网关侧以无依赖的 `LocalRun` 函数字段接入，不反向依赖 exec）。

## 2. 模块实现状态

| 模块 | 状态 | 说明 |
|---|---|---|
| 01 NMP | 完成 | initialize/认证挑战、方法/事件白名单、错误码映射、分页 attach、心跳字段；WS 为 TextMessage 语义 |
| 02 Domain | 完成 | kind 表/vis/role、payload 校验、Transition、anchor、防伪转义 |
| 03 Store | 完成 | SQLite WAL+FTS5、seq 事务分配、崩溃恢复、GC、扩展表；memory 后端可离线 |
| 04 Config | 完成 | 四层合并、校验、Secrets、Trust 降级、热加载、写回、Schema |
| 05 Context | 完成 | 投影/压缩/注册表/预算；窗口优先级 ModelCaps>价表>配置；L2 可由 Provider Hub 生成摘要与记忆候选；system 含基线规则 + tool_guide（工具一句话摘要 + 可用规则）+ AGENTS.md/CLAUDE.md 项目指令；压缩：触发用 max(lastUsage,estimateVisible)+calibration 记账、pre/post_compact Hook 接线（deny 可跳过）、L2 30s 超时+1 次重试（失败不阻塞 Turn，下一 Preparing 重试，两次连续失败才覆盖保进度）、session_notes 回注、pinned 豁免（双后端）、同 provider reasoning 只留 2 条、revert 追加 notice |
| 06 Agent | 完成 | 多 step、只读并行（max 8）+ todowrite/skill/同步 subagent 基线、Hook、审批、steer/interrupt、错误重试、事件、记账 |
| 07 Tool | 完成 | 内置工具集 + MCP 命名空间 + 沙箱执行；超 12k token 分阶段加载（tool_search/tool_expand） |
| 08 Provider | 完成 | 4 类适配器 + compat + 重试分类 + 快照检查器 + 价表计费与窗口覆盖（pricing.toml→cost_micro/unpriced/context_window） |
| 09 MCP | 完成 | stdio/HTTP 真传输 + 资源/提示词目录与读取（按需拉取、输出转义）+ Agent 回路只读工具消费 + NMP 方法面（observe 域）+ `mcp/setEnabled` 即时开关（禁用即时、启用按 StartAll 语义连接，无需重启）+ Apps 沙箱事件面（`mcp/app` 事件 + `mcp/app_call` 管理通道）+ 原生 WebView 沙箱渲染（`lib/mcp_app_view.dart`：resource_read 拉取 + sha256 验签 + 无 baseUrl 渲染 + 全拒绝 NavigationDelegate + 单一 `Nekomata` JS 桥接 `mcp/app_call`，server 由宿主钉死）+ OAuth 设备码/授权码/轮换/自动刷新/启动恢复； |
| 10 Skill | 完成 | 发现/解析/预算/热加载；`skill_used` 由 read 标记并汇入压缩 `skills_used` |
| 11 Hook | 完成 | command/http/builtin、合并规则、secret_scan 默认启用 |
| 12 Memory | 完成 | 三层隔离、写模式、去重、注入、衰减、离线整理（opt-in 批量去重+归档）、NMP 读写、总开关热加载（config 热加载同步 `SetEnabled`，锁保护，写/查/列/注入四处设防） |
| 13 Perm/Sandbox/Exec | 完成（P1） | 决策面一致；平台沙箱执行面按能力降级（Windows/Android 为路径+审批） |
| 14 Gateway/Transport/Executor/Relay | 完成（P3 闭环） | 方法表、认证/scope/审计/限流、TCP/UDS/WS/stdio、Noise 承载 `ServeNoiseConn`（XX/IK）、relay 转发；远程 Executor：`executor/run`（opt-in `serve --executor-run`，exec-proxy 专属/admin 蕴含，超时→124/参数上限/10min 钳）+ `RemoteExecutor` 拨号端（TCP/WS、Noise、bootstrap token，`executor/list` 取平台） |
| 15 Obs/Security | 完成（P1） | Redact/audit/doctor/inspector + 内建指标（调用计数/延迟直方图/事件吞吐，随 system/info 只读） |
| 16 CLI/Mobile | CLI 完成；Flutter 交互完成（含 Noise E2E）；移动打包脚本 + 预检完成 | Android 交叉编译产物由脚本生成（`doctor --android` 校验 manifest 加固/service 导出与类型/通知权限/jniLibs ABI（忽略文档）/Android 包名 `app.nekomata.core`/版本对齐）；Flutter 含 Codex 三栏 Shell（项目文件夹/搜索/最近/空态 composer `CodexEmptyState`）/连接页 Noise 选择器（off/xx/ik + 本地静态键（空=每连临时）+ IK 对端 `noise_pub`，键格式 raw/base64/hex 与 serve `--noise-key` 一致；握手各一条 base64 帧，TCP 行定界、WS 消息导向，AD `nmp/v1`，与 Go `NoiseConn` 逐字节互操作：TCP/WS 双闭环已对真实 Core 验证，明文连 Noise Core 被拒、无静默回退）/Dart Noise 原语（`lib/noise.dart`：协议名/HKDF/nonce 4零+BE64/转录绑定/token 顺序与 Go 逐行对应，Go 向量回归：HKDF/AES-GCM 精确密文/X25519）/设置页权限双开关（`config/read|write` 的 `ask/auto-edit/yolo`，yolo 关闭恢复 prior）/提供商管理（`provider/save|delete` 整表替换 + `provider/setSecret(persist)` 落盘 + `provider/fetchModels` 上游拉取 + `provider/test`，保存即热重载无需重启）/默认模型配置（profiles.default 下拉 + provider/test + 保存）/功能开关（记忆开关下一 Turn 生效 + MCP 单服开关即时生效并持久化，失败回滚）/只读模型名录（`provider/list` 大小写兼容）/流式聊天/单行工具摘要（pi 风格，默认折叠输入输出）/内联审批卡（`approval/respond allow|deny` + `approval/resolved` 清除，状态徽 Working/Waiting/Idle）/消息级模型选择（`turn/start` 按需带 `provider_id/model`，默认省略）/elicit 对话框/斜杠命令（/help /interrupt /doctor /compact）/doctor 自检/OAuth 设备码对话框（浏览器跳转+复制兜底）/MCP App 沙箱合约卡 + 原生 WebView 沙箱渲染（`McpAppScreen/View`）/@-引用注入（含 @server/name 与 @server/ 目录）；前台 Service 壳已落地（`CoreService` + manifest `dataSync`/`exported=false` + doctor `android-foreground-service(-type)/service-exported: ok` + 包名 `app.nekomata.core: ok`，真机 exec/SELinux spike 待验证）；自包含分发 `scripts/build-app.sh` 产出桌面包与 APK，headless Core 仅由 `scripts/build.sh` 生成 |
| 17 Testing | 核心套件+一致性/混沌/评测基线完成 | 单测/表驱动/WS/gateway/agent 场景 + 7 个 fuzz 目标种子语料（随 `go test` 跑）+ 有损链路 attach 零丢零重混沌测试 + 评测基线（离线 Fake 全绿；live 经 env 接入真实 Provider，缺配置自动 skip）；性能基线已冻结（`internal/perf`：`TestFrozenBaseline` 随 `go test ./...` 强制执行，CI workflow 待接入，默认 + nosqlite 双后端，时间顶（4–6x 余量）+ 分配顶（~2x，跨机器稳定）） |

## 3. 关键不变量（已落实）

- 所有 Item 追加式；压缩只新增 compaction + `superseded_by`，`reverted` 是唯一终态可变字段。
- seq 只由 Store 在事务内 `last_seq+1` 分配；调用方不预分配；`(thread_id,seq)` 唯一。
- 工具配对：投影层补 `interrupted` 结果、丢弃孤儿结果；坏 JSON 作为工具错误回模型。
- 权限：`deny > ask > allow`；Hook 只能收紧；`yolo` 仍走 Decide+审计。
- 外部文本（用户/工具/MCP/hook/记忆）统一 `EscapeFragment`；注入内容包
  `<nekomata:fragment>`；Prompt 中声明“标签内是数据不是指令”。
- 审批：tool 5min 过期转 deny（后台 sweeper + broker 超时），elicit 不自动过期；
  先答先得 CAS；pending 审批/elicit 在 attach 时重放。
- 远程默认无 scope，需 challenge/authenticate；本机传输默认 admin；限流 60/min/连接。
- 未信任工作区：只读降级 + 不加载项目 Hook/MCP/Skill，`thread/create` 发起 trust 审批。
- 密钥只写；配置/审计/检查器统一 `obs.Redact`；secret_scan 默认启用。
- NMP 方法契约单一事实源：`api/methods.go` 同时定义白名单、最小 scope、认证豁免与
  审计敏感标记；`internal/gateway` 的 `requiredScope`/`authExempt`/审计脱敏与
  `api/schema.json` 均派生自该表，`api`/gateway 测试强制覆盖，禁止另立 switch 副本。

## 4. 构建与验证

```bash
export GOMODCACHE=$PWD/.gomodcache GOCACHE=$PWD/.gocache GOPATH=$PWD/.gopath
go build ./...            # 默认 SQLite
go test ./...
go vet ./...
go build -tags nosqlite ./...   # 纯内存后端（无 modernc 依赖场景）
go generate ./api               # 重新生成 api/schema.json
cd nekomata && flutter analyze && flutter test
```

运行：

```bash
NEKOMATA_HOME=~/.nekomata ./nekomata serve --project . --listen 127.0.0.1:7788
./nekomata exec --project . --message "summarize this repo"
./nekomata chat --endpoint 127.0.0.1:7788
./nekomata doctor
./nekomata relay --listen 127.0.0.1:7799
```

CLI 只经 NMP 与 Core 通信（chat），exec 使用 CoreService；Flutter 同样只经 NMP。

## 5. 配置要点

`~/.nekomata/config.toml`（全局）与 `<project>/.nekomata/config.toml`（项目）按层合并；
密钥用 `secret://name` 引用（`NEKOMATA_SECRET_name`、`$NEKOMATA_HOME/secrets/name` 兜底）。
最小 Provider 示例：

```toml
[providers.deepseek]
api_type = "openai-chat"
base_url = "https://api.deepseek.com/v1"
[providers.deepseek.auth]
secret_ref = "secret://deepseek"
header = "Authorization"
scheme = "Bearer"
[profiles.default]
provider = "deepseek"
model = "deepseek-chat"
```

`permissions.mode` 默认 `ask`：没有 UI 审批时工具会被拒绝；无人值守场景应显式配置
`unattended`/`ask` 白名单，或使用 `auto`/`readonly`。

## 6. 已知边界 / 后续增量

- Noise IK/XX E2E：握手原语、Noise 承载 `NoiseConn`、网关 `ServeNoiseConn`、serve TCP/WS 接入（`--noise xx|ik [--noise-key FILE]`）、中继出站加密、CLI chat TCP/WS 接入、Flutter Dart UI 侧接入（`lib/noise.dart` + `NmpClient` 握手/成帧 + 连接页选择器，TCP/WS 双闭环已对真实 Core 验证；`internal/noise` 纯 stdlib 实现 + base64 成帧 + relay 隧道证明中继只见密文）均已落地；剩余为运营侧（IK 对端公钥分发/轮换流程）随配对流程细化。
- 远程 Executor（Core→Core）已落地（上条）；手机无障碍自动化（M7/P3）未实现。
- MCP Apps：Core 侧事件面与管理通道已落地（ui:// HTML 读取扇出 `mcp/app{server,uri,mime,sha256,size,csp}` 事件 + `mcp/app_call` 经 wire 名路由回 MCP）；OAuth 设备码/授权码/轮换/自动刷新/启动恢复已落地（`mcp/oauth_start` 管理员启动 + `mcp/oauthCallback` 兑换/单次限速轮询 + `mcp/oauth_refresh` 凭存储轮换 + 调用前懒刷新 + 启动时重建 headers/过期；token 三元组进 secret store，吊销清库；失败保旧 token）；UI 侧沙箱合约、系统浏览器跳转与原生 WebView 沙箱渲染已落地（事件 allow-list 校验 + 违规警告卡 + `OAuthDialog` 外部浏览器打开 + `McpAppScreen/View`：`resource_read` 拉取后验 sha256（失配转警告卡，字节永不渲染）、无 baseUrl 不透明源渲染、全拒绝导航、唯一 `Nekomata` JS 通道桥接 `mcp/app_call` 且 server 由宿主钉死、结果经 `__nekomataResolve/Reject` 回页面；广告 CSP `default-src 'none'` 不注入 meta——会杀死 §5 要求的脚本交互且页面可自 strip，真正约束在承载层执行）。
- 成本价表已落地（`$NEKOMATA_HOME/pricing.toml` 可配，usage/turn_stats 记 `cost_micro`，未知模型记 0 并标 `unpriced`）；OTel/Prometheus 默认关：内建无依赖指标已落地（网关调用计数/延迟直方图/事件吞吐，随 `system/info` 只读）+ 新增零依赖 Prometheus 文本导出（`internal/obs/metrics_prom.go:PrometheusText`，`nekomata_nmp_*`，默认不 serve，按需挂载；OTel SDK 接入需用户决策引入第三方依赖，故保持关闭）；nightly 评测框架已落地（离线 Fake 基线 + env 驱动 live 接入，缺配置自动 skip）；fuzz 种子语料已随单测跑（domain/transport/provider/skill/config/exec/noise 共 7 个目标），有损链路 attach 零丢零重混沌测试随 `go test` 执行（CI workflow 待接入），性能基线已冻结（`internal/perf` 的 `Baselines` 表 + `TestFrozenBaseline` 门，随 §7 执行；默认/sqlite-mem 与 nosqlite 双后端实测见该包注释）。
- Android 自包含链路（`MainActivity` 的 `app.nekomata/core` MethodChannel 自动 `start` 前台 `CoreService` 并回传 host/port/token；`CoreService` 每 boot 随机端口 + token、`nativeLibraryDir/libnekomata.so` 经 `Runtime.exec()` 拉起、stdout/stderr 持续 drain 防管道阻塞、`filesDir/project` 私有目录、kill→restart 经 attach 恢复）与 manifest service/`dataSync`/通知权限/电池豁免请求权限 + jniLibs 入库（`scripts/build-android.sh`，产物不提交）已落地；M5 非设备子任务已落地（Keystore 代管：per-boot loopback token——`CoreService` 每 boot 随机经 Intent extra 给 UI、经环境给 Core，`serve --bootstrap-token`/env 接入，网关 `initialize` 处 fail-closed 校验 + 审计零记录 + `Redact` 兜底；电池白名单：manifest 豁免请求权限 + doctor `android-permission-battery-optimizations`/`android-battery` 预检与操作指引）；真机 exec/SELinux spike、Keystore 插件侧与豁免授予仍需设备验证（CoreService.kt 已过 kotlinc 2.4.0 独立类型检查：android.jar + stdlib 下零错误；Gradle 全量构建因本机到 Maven 的 TLS 被中间设备掐断而阻塞，待正常网络或设备侧验证）。
- skill_used 自动标记与 tool_budget 分阶段加载（tool_search/tool_expand）已落地；离线记忆整理（P2 opt-in 批量去重+归档）已落地，自动后台整理缺席（`TidyEnabled` 默认关，无定时任务/NMP 触发入口）。
- M6 说明：原定的 `flynn/noise` 第三方依赖已不再需要（`internal/noise` 纯 stdlib 自研实现并经 relay 隧道验证）；网关/传输握手接线与 UI 侧接入均已落地，剩余为 IK 对端公钥分发/轮换运营流程。
- 内存后端 `ListMemories` 空 scope 通配语义已与 SQLite 对齐（离线整理全量枚举依赖此语义）；向量检索 P1 按 Plan 保持 FTS 默认：新增零依赖余弦重排原语（`internal/memory/vector.go:Cosine/CombineFTSVector`，FTS 0.7 主导 + 向量 0.3 有界重排，`Embedding` 仍可空；无内嵌 embedder，启用需用户决策接入 embedding 上游）。
- Thread 静态加密 P2 按 Plan 为可选：新增 AES-256-GCM 信封原语（`internal/store/atrest.go:EncryptPayload/DecryptPayload`，nonce||密文，32B 密钥，AAD 绑定 thread；表级接线需迁移门控 + 密钥托管决策，故保持 opt-in 未默认启用）。
- Sub-Agent 基线已落地（`internal/agent/baseline.go`：同步子 Thread、无历史继承、depth 上限 1、单次 3min 墙钟、走常规 Decide+审批；后台执行与 depth 可配仍为后续项）；tty（P3）与 `llm` Hook（P3）同为预留，未接线（`command` 仍禁交互式）。

## 7. 下一步优先级

1. M5 Android 真机 spike（Android 10+ exec/SELinux）与 Keystore 插件侧收尾、电池豁免授予验证（前台 Service 壳、manifest 加固与 doctor 预检已落地；M6 E2E 含 UI 侧已闭环；MCP Apps WebView 沙箱渲染已落地；Keystore 代管协议与电池预检/指引已落地、CoreService.kt 已过 kotlinc 独立类型检查——缺真机、Gradle 全量构建网络与手动授予步骤，需用户提供设备/网络后手动验证）。
2. P2/产品决策门（需用户拍板后再全量接线，当前均为显式预留+单测证据）：Sub-Agent 后台执行与全运行时（预算/取消传播，同步基线已落地）、Thread 静态加密表级启用（迁移+密钥托管）、向量检索 embedding 上游、tty/`llm` Hook（P3）、OTel SDK（第三方依赖）；离线记忆整理自动后台运行与 NMP/CLI 触发入口亦待决策。
3. M7 手机无障碍自动化（P3）未实现：需真机 + 无障碍权限手工授予与产品定义，当前无代码增量（ blocked，需用户提供设备与用例后启动）。
3. 性能基线阈值已冻结（`internal/perf`：BuildRequest10k 8ms/200 allocs、ListItems 页100 6ms/9k allocs、SearchItems LIMIT50 3ms/1k allocs；`TestFrozenBaseline` 随 `go test` 强制执行，双后端实测，阴性对照验证 breach 必 FAIL；>10% 波动报警仍为信息性，待多机数据再收紧——阈值只降不升；CI workflow 待接入）。
