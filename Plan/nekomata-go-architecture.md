# Nekomata 架构设计文档

> ⚠️  superseded 声明（2026-11-02 再审冻结）：本文件仅 §0（一页纸、十条决定、术语表）为有效总纲；除 §0 外与 `Plan/00~17` 不一致处一律以细化为准：§12.2/§16.3“表面完全一致”以 `13 §2` 降级矩阵为准；§7.1 Actor 命令以 `06` 为准（删 Attach，Approve→ApproveResolved）；§4.3 items DDL 以 `02/03` 为准（含 anchor_seq/after、vis 位、trust 表）；§4.4 以 `02 §4/05 §5.6` 为准（reverted 唯一例外）；§6.8 失败降级以 `05 §5.4` 为准（禁无 compaction 物理删）。冲突优先级见 `00` 头部。



## 0. 一页纸总览

**一句话**：Nekomata = 一个 Go 写的 **Core（大脑）** + 任意数量的 **UI（脸）**，中间只隔一份 **协议（NMP）**。Core 跑在本机、远端还是手机上，UI 是 Flutte、TUI 还是网页，用起来没有任何区别。

**十条核心决定**

| # | 决定 | 解决什么 |
|---|---|---|
| 1 | UI↔Core 唯一契约是 NMP：JSON-RPC 2.0 + 事件流，传输层可插拔 | 本地 / 远程 / 手机「无差别」 |
| 2 | 会话 = 追加式 Item 日志，模型视图与 UI 视图是两份「投影」 | 压缩摘要发给模型，但不混进用户消息 |
| 3 | 所有「非用户亲手输入、但要给模型看」的文本统一叫 Fragment，有注册表、模板、可见性规则 | metadata / prompt 分离 |
| 4 | 压缩 = 新增一条 compaction item，永不改写历史 | 可撤销、可审计、UI 可回看 |
| 5 | 存储 = 纯 Go SQLite（WAL + FTS5）+ 内容寻址 blob + 可手改的 TOML/JSON/Markdown | 零 CGO、好交叉编译、可检索 |
| 6 | 配置四层覆盖：默认 < 全局 < 项目 < 会话/单轮 | 项目级定制、临时覆盖 |
| 7 | 记忆 = 原子事实 + 检索 + 原始历史可回查；session / project / global 三层独立开关 | 低成本长期记忆 |
| 8 | 「大脑在哪」（Core）与「手脚在哪」（Executor）是两个独立概念 | 手机 ↔ PC 双向操控 |
| 9 | API Key 永远留在 Core，UI 只写不读 | 远程场景安全 |
| 10 | 同一套协议一致性测试跑遍所有传输层 | 把「没有区别」变成可验证的事实 |

**设计原则**：克制（Codex 风格，内置工具少而精）· model-agnostic · 所有外部依赖接口化（可测试）· 安全默认（默认只监听 loopback、默认审批、默认沙箱）· 断线可恢复 · 事件日志是唯一事实来源 · **决策面跨平台必须一致（执行面允许按能力降级矩阵 ask 升级，见 13 §2 修正）**（平台差异只允许下沉到 capability / 内部实现，不允许出现表面漂移）

**术语**

| 术语 | 含义 |
|---|---|
| Core | Go 实现的 Agent 运行时（含 Gateway） |
| Client / UI | 任何说 NMP 的前端 |
| Endpoint | UI 里「一个 Core 的连接配置」（本机、PC、手机……） |
| Project | 一个工作目录 + 它的项目级配置 / 记忆 |
| Thread | 一段对话；可 fork |
| Turn | 从一条用户输入到 Agent 本轮结束 |
| Item | Thread 里最小的不可变条目（用户消息、工具调用、压缩摘要……） |
| Fragment | Core 生成、给模型看的合成文本（摘要、记忆、环境信息……） |
| Projection | 把 Item 日志转成「模型请求」或「UI 视图」的纯函数 |
| Executor | 真正执行文件 / 命令操作的「手脚」（本机或远程设备） |

## 1. 总体架构

```
┌──────────── Clients（只会说 NMP）────────────┐
│ Flutter / Compose UI · TUI · CLI · Web          │
└───────────────────┬─────────────────────────────┘
                    │ NMP（JSON-RPC 2.0 + 事件流）
┌───────────────────┴─────────────────────────────┐
│ Transport：inproc 管道 │ UDS/stdio │ WS+TLS │ Relay │
├──────────────────────────────────────────────────┤
│ Gateway：认证 · 授权(scope) · 会话路由 · seq 重放   │
├──────────────────────────────────────────────────┤
│ Core Services                                     │
│  ThreadManager → AgentRuntime（每 Thread 一个 actor）│
│  ContextEngine（投影 · 压缩 · PromptAssembler）     │
│  ProviderHub · ToolRegistry · HookEngine           │
│  MCPManager · SkillCatalog · MemoryService         │
│  Permission · Sandbox · ConfigService              │
├──────────────────────────────────────────────────┤
│ Store（SQLite + blob） │ Executor（Local / Remote） │
└──────────────────────────────────────────────────┘
```

**代码布局**

```
nekomata/
├─ cmd/nekomata/       单一二进制：serve | chat(TUI) | exec | pair | relay | sandbox-exec | doctor
├─ api/                NMP 定义（Go struct → JSON Schema → Dart/Kotlin/TS codegen）
├─ internal/
│  ├─ domain/          Item / Thread / Turn / Fragment 与不变量（零 IO）
│  ├─ ctxeng/          投影、压缩、PromptAssembler、Fragment 注册表
│  ├─ agent/           AgentRuntime：Thread actor、Turn 状态机、Sub
│  ├─ provider/        Provider 接口 + openai/ anthropic/ gemini/ compat/ + 请求定制
│  ├─ tool/            Tool 接口、Registry、内置工具
│  ├─ mcp/             stdio / streamable-http / OAuth / MCP Apps
│  ├─ skill/           SKILL.md 发现、解析、目录生成
│  ├─ hook/            HookEngine
│  ├─ memory/          抽取、检索、整合
│  ├─ perm/            权限规则与审批
│  ├─ sandbox/         landlock / seatbelt / noop
│  ├─ exec/            Executor：local、remote（Core→Core）
│  ├─ gateway/         认证、授权、重放、配对、设备表
│  ├─ transport/       inproc | uds | stdio | websocket | relay
│  ├─ store/           SQLite、迁移、blob、FTS
│  ├─ config/          分层配置、Secrets、热加载
│  ├─ obs/             slog、usage 记账、请求检查器
│  └─ testkit/         FakeProvider、FakeExecutor、一致性套件、cassette
├─ mobile/             gomobile 绑定（可选）
└─ docs/ adr/
```

**依赖规则**

- `domain` 零 IO、零第三方依赖（除 ULID）；其余包只能依赖 `domain`，不得反向。
- 外部世界一律接口注入：`Store`、`Provider`、`Executor`、`Clock`、`IDGen`、`Secrets`、`HTTPDoer`。生产用真实现，测试用 `testkit` 的假实现。
- `transport` / `gateway` 不得 import `agent`；它们只和 `api` 里的 `CoreService` 接口对话。
- 无全局可变状态；每个 Thread 一个 actor goroutine（单写者），跨 Thread 只通过事件总线与 Store。

## 2. 运行形态与多设备拓扑

同一个 `nekomata` 二进制，四种启动形态：

| 形态 | 启动方式 | UI↔Core 链路 | 典型场景 |
|---|---|---|---|
| Embedded | UI 进程内加载 Core（gomobile / c-shared） | inproc 字节管道，**仍然是 NMP 帧** | 手机独立使用 |
| Sidecar | UI 拉起 `nekomata serve --uds` | UDS / loopback / stdio | 桌面本机 |
| Remote | `nekomata serve --listen :7788 --tls` | WebSocket + TLS + 设备认证 | 手机遥控 PC |
| Hosted | 任意设备跑 Core 并开启 Gateway | 同 Remote | PC 操作手机上的 Nekomata |

**Endpoint**：UI 里维护一个端点列表（名称、类型、地址、配对凭据）。可同时连接多个端点（标签页「我的 PC」「我的手机」）；Thread ID 带端点命名空间，互不冲突。

**五种典型场景**

| 场景 | Core | UI | 工具作用于（Executor） | 用到的能力 |
|---|---|---|---|---|
| A 本机使用 | PC | PC | PC | Sidecar / Embedded |
| B 出门用手机遥控 PC | PC | 手机 | PC | Remote + 配对 + 断线重放 |
| C 手机独立使用 | 手机 | 手机 | 手机 | Embedded 或本机进程 |
| D 在 PC 上操作手机里的 Nekomata | 手机 | PC | 手机 | Hosted + Remote |
| E PC 上的 Agent 去操作手机（文件 / shell / 无障碍） | PC | PC | 手机（远程 Executor） | Core→Core Executor（P3） |

**关键结论**：A–D 全部只靠一个原语「UI 连接一个 Endpoint」；E 靠另一个原语「Core 挂载一个远程 Executor」。两个原语组合即覆盖全部拓扑，不需要为「手机版」「远程版」单独造功能。

**「没有区别」的五条保证**

1. UI 只依赖 `Transport` 接口（收发字节帧），不知道对端是进程内还是千里之外。
2. 所有设置（Provider、MCP、Hook、Skill、记忆）都通过 NMP 读写 Core 端配置；不存在「本地设置」和「远程设置」两套。
3. 文件选择、附件、剪贴板图片统一走 `fs/*` 与 `blob/*`；路径永远指 Core / Executor 侧的文件系统，而不是 UI 所在设备。
4. 断线可恢复（seq 重放）；挂起的审批可跨断线保留。
5. 同一套协议一致性测试覆盖 inproc / UDS / WS / Relay（见测试章节）。

## 3. 协议（NMP）

### 3.1 选型

JSON-RPC 2.0（请求 / 响应 / 通知三类帧）+ 事件流。**Schema-first**：以 Go struct 为源，生成 JSON Schema，再生成 Dart / Kotlin / TS 类型；CI 校验生成物无 diff。帧头预留 `codec` 协商位，将来换 CBOR / Protobuf 不改语义。不选 gRPC：移动端、Relay、浏览器穿透麻烦，调试成本高。可选再加一层 ACP（Agent Client Protocol）适配，接入编辑器。

### 3.2 连接生命周期

```
C→S initialize   {protocol, client:{name,version,platform}, capabilities:{mcpApps,images,notifications}}
S→C result       {protocol, server:{version,platform}, capabilities:{sandbox:landlock, executors:[...], features:[...]}}
C→S authenticate {deviceId, proof}          # 仅远程传输；本机 UDS / inproc 由传输层身份保证
C→S thread/attach{threadId, afterSeq}       # 断点续传
S→C 事件流 ……
```

### 3.3 核心对象

`Thread → Turn → Item`。Item 是一切的最小单位：用户消息、模型文本、推理、工具调用、工具结果、压缩摘要、通知……（完整分类见 §5）。

### 3.4 方法命名空间

| 命名空间 | 主要方法 | 说明 |
|---|---|---|
| thread/ | list create fork archive rename delete attach detach search | fork = 从某个 seq 分叉 |
| turn/ | start steer interrupt | steer = 运行中追加指令（下一个 step 边界生效） |
| item/（事件） | started delta completed snapshot | 流式 |
| approval/ | S→C request；C→S respond | 工具 / 沙箱审批 |
| elicit/ | S→C request | MCP elicitation、ask_user |
| config/ | read write schema | 带 scope 参数（global/project/thread） |
| provider/ | list models test setSecret | 密钥只有 setSecret（只写） |
| mcp/ | list status restart oauth appCall | appCall = MCP Apps 的回调桥 |
| skill/ | list read lint enable | |
| hook/ | list test | |
| memory/ | list search write update delete inbox | |
| fs/ | list stat read | 浏览 Executor 文件系统（受权限限制） |
| blob/ | put（分块）get | 附件上传 / 大输出下载 |
| device/ | pair list revoke | |
| system/ | info doctor usage | |

### 3.5 事件、seq 与断线恢复

- 每个 Thread 一条单调递增的 `seq`；每个落库 Item 占一个 seq，事件携带 `threadId + seq`。
- 流式增量（`item/delta`）**不落库**、不占 seq；`item/completed` 才落库。
- 重连：`thread/attach {afterSeq}` → Core 从 `items` 回放 seq 之后已完成的 Item；若有进行中的 Item，先发一条 `item/snapshot`（当前累计内容），再继续 delta。客户端无需知道断线期间发生了什么。
- 背压：每个客户端一个有界发送队列；积压时把同一 Item 的 delta 合并成更大的块；持续积压则断开，让它走重连路径。
- 心跳：ping/pong 15s；手机切网后连续丢 3 次即重连。

### 3.6 多客户端

同一 Thread 可被多个客户端同时 attach（PC 看着，手机也看着）。

- 所有 attach 者都收到事件；`turn/start|steer|interrupt` 任何有 `chat` scope 的 attach 者都能发，Core 按到达顺序串行化（Thread 是单写者 actor）。
- 审批广播给所有 attach 者，**先答先得**，其余收到 `approval/resolved`。
- presence（谁在线）只用于 UI 提示，不影响逻辑。

### 3.7 Server→Client 请求

`approval/request`、`elicit/request`（MCP elicitation / ask_user 工具）。规则：请求持久化到 `approvals` 表；无人在线时挂起（不超时失败），有客户端 attach 时立刻补发；「无人值守策略」可配置（一律拒绝 / 仅放行只读 / 一直等待）。

### 3.8 错误、版本与向前兼容

- 错误 = JSON-RPC error + `data.kind`（`auth` / `scope` / `not_found` / `conflict` / `rate_limited` / `provider` / `invalid_config` / `internal`）+ `data.retryable`。
- 协议 semver；`initialize` 协商能力位。未知字段忽略；未知 Item `kind` 在 UI 里渲染成折叠的「未知条目」而不是崩溃——旧 UI 连新 Core 不会炸。

## 4. 数据模型与存储

### 4.1 选型

| 数据 | 存储 | 理由 |
|---|---|---|
| Thread / Item / 审批 / 用量 / 记忆 / 设备 | SQLite（`modernc.org/sqlite`，纯 Go，WAL，FTS5） | 事务、检索、投影查询；零 CGO，交叉编译到 Android / Windows 无痛 |
| 大输出、图片、附件 | 内容寻址文件 `blobs/ab/cd/<sha256>` | 去重；DB 保持小；压缩时可「归档 + 留引用」 |
| 配置 | TOML（人可改） | 可进 Git、可手写 |
| MCP 服务器 | `mcp.json`（兼容常见 `mcpServers` 格式，便于导入） | 生态通用 |
| Skill / AGENTS.md | 文件系统原样 | 遵循官方最小标准 |
| 密钥 | 系统钥匙串（zalando/go-keyring）→ Android Keystore → 加密文件（Argon2id）兜底 | 配置里只放 `secret://name` 引用 |

不用 JSONL 当主存：缺 FTS、事务和投影查询。但提供 `nekomata export --jsonl` 作为备份 / 调试格式。

### 4.2 目录布局

```
$NEKOMATA_HOME/                 # Linux ~/.nekomata · Windows %AppData% · Android filesDir
├─ config.toml                  # 全局：Provider、全局 Hook / Skill、记忆开关、默认权限
├─ mcp.json                     # 全局 MCP
├─ prompts/                     # 覆盖内置 Prompt 模板（可选）
├─ skills/  hooks/              # 全局 Skill / Hook 脚本
├─ data/nekomata.db             # SQLite
├─ data/blobs/
└─ logs/
<project>/.nekomata/            # 项目级（受 Workspace Trust 约束）
├─ config.toml  mcp.json  skills/  hooks/
└─ AGENTS.md（或项目根的 AGENTS.md）
```

### 4.3 核心表

```sql
CREATE TABLE projects (
  id TEXT PRIMARY KEY,            -- ULID；稳定，不随路径变化
  name TEXT, root_path TEXT,
  executor_id TEXT DEFAULT 'local',
  memory_mode TEXT DEFAULT 'inherit',   -- inherit | on | off
  created_at INTEGER
);

CREATE TABLE threads (
  id TEXT PRIMARY KEY,
  project_id TEXT, title TEXT,
  parent_thread_id TEXT, fork_at_seq INTEGER,   -- fork 关系
  profile JSON,                   -- 模型 / 推理强度 / 权限模式快照
  overrides JSON,                 -- 会话级配置覆盖
  memory_mode TEXT DEFAULT 'inherit',
  last_seq INTEGER NOT NULL DEFAULT 0,
  archived INTEGER DEFAULT 0, created_at INTEGER, updated_at INTEGER
);

CREATE TABLE items (
  id TEXT PRIMARY KEY,            -- ULID，按时间可排序
  thread_id TEXT NOT NULL,
  seq INTEGER NOT NULL,           -- Thread 内单调递增；事件重放游标
  turn_id TEXT,
  kind TEXT NOT NULL,             -- user_message / assistant_message / tool_call / compaction ...
  origin TEXT NOT NULL,           -- user | model | tool | system | hook | memory | skill | compaction
  model_role TEXT,                -- user | assistant | tool；NULL = 不发给模型
  vis INTEGER NOT NULL,           -- 位掩码：MODEL=1 UI=2 SEARCH=4 MEMORY=8
  status TEXT NOT NULL,           -- in_progress | completed | failed | cancelled | interrupted
  superseded_by TEXT,             -- 被哪条 compaction 覆盖（只影响模型投影）
  payload JSON NOT NULL,          -- 按 kind 的结构化内容
  provider_data JSON,             -- 供应商私有回放数据（thinking 签名等）
  created_at INTEGER NOT NULL,
  UNIQUE(thread_id, seq)
);
```

其余表（列名级）：`approvals(id, thread_id, item_id, status, request, response, created_at, resolved_at)` · `usage(id, thread_id, turn_id, provider, model, in_tok, out_tok, cache_read, cache_write, reasoning_tok, cost_micro, latency_ms)` · `devices(id, name, pubkey, scopes, created_at, last_seen, revoked)` · `memories(...)`（见记忆章节）· `blobs(sha256, size, mime, refcount)`。`items_fts` 对可检索的文本 Item 建 FTS5，供 `thread/search` 与 `thread_search` 工具使用。

### 4.4 数据不变量与写入策略

- **Item 完成后 payload 不可变**；唯一允许的后续 UPDATE 是 `superseded_by`（压缩 / 撤销压缩）。
- 写入：单写连接 + 读连接池；每个 Thread actor 顺序提交，并做 group commit；流式 delta 不写库。
- **崩溃恢复**：启动时把 `in_progress` 的 Item 标为 `interrupted`；若某 tool_call 没有对应 tool_result，补一条合成的 `tool_result{error: interrupted}`，保证模型投影始终合法。
- 迁移：`PRAGMA user_version` + 内嵌 SQL，只进不退；迁移前自动备份 DB；每个历史版本有一份样本库做迁移测试。
- 删除：Thread 删除是软删除 + 延迟清理 blob（refcount 归零后 GC）。

### 4.5 配置分层

| 层 | 位置 | 典型内容 |
|---|---|---|
| 内置默认 | 编译进二进制 | 默认 Prompt、默认权限、默认超时 |
| 全局 | `$HOME/config.toml` | Provider、全局 MCP / Hook / Skill、记忆总开关 |
| 项目 | `<root>/.nekomata/` | 项目 MCP / Hook / Skill、记忆 scope、权限规则 |
| 会话 | `threads.overrides` | 模型、推理强度、权限模式、记忆开关 |
| 单轮 | `turn/start` 参数 | 临时覆盖（一次性） |

合并语义：标量后者覆盖；map 深合并；list 默认替换，可用 `append` 语法追加；**权限规则**按层追加且 deny 优先。

**Workspace Trust**：项目目录里的 Hook / MCP 配置本质是可执行代码。首次打开项目需用户确认信任（信任指纹 = 相关配置文件哈希），配置变化后重新确认；远程客户端确认信任需要 `admin` scope。

## 5. Item 分类、元数据与 Prompt 分离（重点）

### 5.1 要解决的问题

压缩摘要、记忆、环境信息、Hook 注入这些内容，对模型来说只能以 user（或 system）角色出现；但在 UI 里它们既不是用户说的话，也不该和用户消息混在一起。如果把它们存成「一条 role=user 的消息」，UI 就无法区分，搜索、导出、记忆抽取、撤销压缩都会出错。

### 5.2 解法：三个正交属性

每个 Item 同时带三个互不相干的属性：

- `origin`：谁产生的（user / model / tool / system / hook / memory / skill / compaction）。
- `model_role`：以什么角色发给模型（user / assistant / tool / NULL = 不发给模型）。
- `vis`：谁能看见（位掩码 MODEL / UI / SEARCH / MEMORY）。

「是不是用户亲手输入的」只看 `origin`，而不是看 `model_role`。压缩摘要的 `model_role = user`，`origin = compaction`——模型当 user 消息读，UI 当压缩卡片画。

### 5.3 Item kind 全表

| kind | origin | model_role | UI 呈现 | 备注 |
|---|---|---|---|---|
| user_message | user | user | 气泡 | 附件以 blob 引用 |
| assistant_message | model | assistant | 气泡（Markdown） | |
| reasoning | model | assistant | 折叠「思考」 | 带 provider_data；跨供应商剥离 |
| tool_call | model | assistant | 工具卡片 | |
| tool_result | tool | tool | 并入工具卡片 | 大输出 → blob 引用 |
| compaction | compaction | user | 折叠卡「上下文已压缩 128k→9k」 | 摘要正文 |
| memory_injection | memory | user | 折叠卡「使用了 N 条记忆」 | |
| environment_context | system | user | 默认隐藏（调试可见） | cwd / OS / 日期 / shell / 沙箱状态 |
| hook_injection | hook | user | 带来源标签的小卡片 | Hook 返回的 additional_context |
| steering | user | user | 气泡（标「中途追加」） | 运行中追加的指令 |
| system_reminder | system | user | 隐藏 | 计划模式、截断提示等 |
| notice | system | NULL | 提示条 | 重试 / 降级 / 错误 |
| approval_record | system | NULL | 审批记录 | |
| hook_run | hook | NULL | 折叠 | Hook 运行记录，便于排错 |
| turn_stats | system | NULL | 小字 | tokens / 耗时 / 成本 |
| skill_used | skill | NULL | 小标签 | read 工具读到 skill 目录时由 Core 标记 |
| checkpoint / branch_marker | system | NULL | 分隔线 | 回滚点、fork 点 |

### 5.4 Fragment 注册表

Fragment = Core 生成、给模型看的合成文本。每种 Fragment 在注册表里声明自己的一切，新增一种只需注册，不改 Agent 循环：

| id | 内容 | 放置 | 角色 | 生命周期 | 落 Item |
|---|---|---|---|---|---|
| base_system | 基础系统提示（按模型族微调） | system 前缀 | system | 每次请求重建 | 否（记模板版本） |
| project_instructions | AGENTS.md / 全局指令 | system 前缀 | system | 每次请求重建 | 否 |
| tool_defs | 工具定义 | tools 字段 | - | 每次请求重建 | 否 |
| skill_catalog | available_skills（名称 / 描述 / 路径） | system 前缀末尾 | system | 每次重建，排序确定 | 否（记目录哈希） |
| environment_context | cwd / OS / shell / 日期 / 沙箱 | 历史开头 | user | until_compaction | 是 |
| memory_injection | 记忆块 | 历史开头 | user | until_compaction | 是 |
| compaction_summary | 摘要 | 取代被覆盖区间 | user | 直到被下一次压缩覆盖 | 是 |
| hook_context | Hook 注入 | 触发点之后 | user | once | 是 |
| steering | 运行中追加指令 | step 边界 | user | once | 是 |
| system_reminder | 计划 / 待办 / 截断提示 | 历史尾部 | user | once 或 each_turn | 是 |

每条声明：模板（`go:embed`，可被 `prompts/` 目录覆盖）、`template_ver`、`placement`、`role`、`lifetime`（once / until_compaction / each_request）、`cache_class`（stable / volatile）、`ui`（样式、是否折叠）、`vis`。

「落 Item」的意义：落了 Item 才能回放、才能在 UI 里看到、才能被压缩覆盖；前缀类内容随配置变化，只存哈希 + 模板版本，完整文本在请求检查器里看。

### 5.5 两个投影函数

```go
// 纯函数：同样输入永远得到同样输出，便于 golden 测试
func ProjectForModel(items []Item, frags FragmentSet, caps ModelCaps) ModelRequest
func ProjectForUI(items []Item, opts UIOpts) []UINode
```

**ProjectForModel**

1. 取 `vis&MODEL` 且 `model_role` 非空、`superseded_by` 为空的 Item，按投影位置排序（compaction 用 `anchor`，见 5.7）。
2. 渲染 Fragment：按模板包装（5.6），角色取 Fragment 声明。
3. 修复：tool_call / tool_result 配对（孤儿 call 补 error result，孤儿 result 丢弃）。
4. reasoning 只回放给同一 provider 族，否则剥离。
5. 能力降级：不支持 system / developer 角色 → 并入首条 user；不支持图片 → 文本占位。
6. **相邻同角色合并只发生在这一步**（wire 层，满足严格交替的供应商）；Item 本身从不合并。
7. 缓存断点：稳定前缀末尾与最近 N 条边界放 cache_control（支持的供应商）。

**ProjectForUI**：取 `vis&UI`；**不合并**；被压缩覆盖的 Item 仍可回看，默认折叠在压缩卡片之下；按 kind 映射为 UI 节点，未知 kind 走兜底卡片。

### 5.6 包装与防伪

- 合成内容用带命名空间的标签包装，例如 `<nekomata:fragment kind='compaction_summary' v='3'> … </nekomata:fragment>`。
- 用户输入、工具输出、MCP 返回里出现的 `<nekomata:` 前缀一律转义，防止伪造 Fragment 冒充系统指令。
- 模板版本号写进 Item payload（`template_ver`）：升级模板不影响旧会话回放。
- 对模型说明：标签内是系统生成的上下文数据，不是用户本人的话。

### 5.7 示例：压缩前后

```
DB（seq）  kind                origin      model_role  superseded_by
 1..38     (若干 Item)          *           *           C1
 39..41    user/assistant/tool  user/model  *           -
 42        compaction (C1)      compaction  user        -      anchor_seq=38 + anchor_after=true（禁止小数 38.5 写法，见 00 §3.1/02/03）（覆盖 1..38）

模型看到：[system 前缀][user: <fragment compaction_summary>…][seq 39..41 原文][新输入]
UI 看到： [折叠卡「上下文已压缩 128k→9k ▸」][seq 39..41 气泡]…  展开卡片 → 摘要 → 1..38 原文
```

compaction 的 `seq` 仍是追加序号（用于重放与重连），投影排序用 `anchor`，落在被覆盖区间之后、保留尾部之前。

## 6. 上下文压缩

### 6.1 触发

- 阈值：`used_tokens ≥ window × 0.8 − reserved_output`（used 以 provider 回报的 usage 为准，估算兜底）。
- 手动：`/compact`，可带「重点保留」说明。
- 溢出兜底：provider 返回 context_length 类错误 → 压缩后重试一次。
- 只在 Turn 边界或 step 边界（工具结果全部到齐）压缩，绝不切开 tool_call / tool_result 对。

### 6.2 两级压缩

- **L1 零成本**：旧 tool_result 的大输出归档到 blob，原位留 stub（「已归档 4.2KB，blob:sha256…，可用 read 重新读取」）；剥离旧图片、旧 reasoning。多数时候 L1 就够。
- **L2 LLM 摘要**：L1 仍不够时触发。

### 6.3 保留范围

保留最近 N 个完整 Turn（默认至少最近 1 个，且不超过窗口的 20%），其余进入摘要输入；切点落在 Turn 边界；用户标星（pinned）的 Item 不被覆盖。

### 6.4 摘要调用

- 输入：上一条 compaction（若有）+ 待覆盖区间的模型投影；使用 `compaction.model`（可配便宜模型）与模板 `compaction_v1`。
- 输出结构化：`{summary, session_notes[], memory_candidates[], skills_used[]}`。**一次调用同时产出记忆候选，零额外成本**。
- summary 固定骨架：目标 / 已完成 / 关键决定与原因 / 未完成与下一步 / 关键文件、命令、标识符（逐字保留）/ 用户偏好与约束 / 待确认问题。

### 6.5 落库

compaction item payload：`{summary, covers:[from,to], anchor, tokens_before, tokens_after, model, template_ver, session_notes}`；被覆盖 Item 写 `superseded_by`。多次压缩时，下一次的输入包含上一条 summary，上一条同样被覆盖。

### 6.6 Fragment 重建

被覆盖区间里 `lifetime = until_compaction` 的 Fragment（环境信息、记忆块）在 compaction 之后用当前状态重新渲染再发一份。skill 目录在 system 前缀里，天然不丢；摘要中的 `skills_used` 提醒模型必要时重读对应 SKILL.md。

### 6.7 UI 行为

- 折叠卡：「上下文已压缩 · 128k → 9k · 用时 6s」；展开 = 摘要正文；再展开 = 被覆盖原文（仍在 DB）。
- **撤销压缩**：清空被覆盖 Item 的 `superseded_by`，compaction item 标 `reverted`——不可变设计白送的能力。
- 搜索 / 导出始终基于原始 Item，不受压缩影响。

### 6.8 Hook 与失败处理

- `pre_compact`：Hook 可追加「必须保留」的指令；`post_compact`：通知 / 备份。
- 摘要调用失败：重试 → 降级为仅 L1 + 丢弃最旧 Turn，并发 `notice`，不阻塞对话。

## 7. Agent Runtime 与工具

### 7.1 Thread actor 与 Turn 状态机

每个 Thread 一个 goroutine（单写者），`inbox chan Cmd`；命令：Start / Steer / Interrupt / Attach / Approve / Compact。

```
Idle → Preparing（Hook: user_prompt_submit；记忆注入；必要时压缩）
     → Streaming（调模型，产出 item/delta）
     → ToolPhase（解析 tool_calls → 权限 → 并行/串行执行 → tool_result）
     → 有 tool_calls ? 回 Preparing（下一 step）
                     : Finishing（Hook: stop；记忆抽取；turn_stats）→ Idle
```

- 取消：`context.Context` 贯穿；Interrupt 取消当前模型流 / 工具进程，已产出内容落库，状态 `cancelled`，补合成 tool_result。
- Steer：运行中收到的新指令入队，在下一个 step 边界以 `steering` Item 注入。
- 并行工具：只读工具可并行，写类串行；每个工具有超时与输出上限。
- 上限：`max_steps`、`max_tokens_per_turn`、`max_cost`；超限发 notice 并停下等用户。
- Sub（子 Agent）：子 Thread（`parent_thread_id`），独立上下文，结果以 tool_result 回父 Thread；P2。

### 7.2 Tool 接口

```go
type Tool interface {
    Spec() ToolSpec   // name / description / JSON Schema / annotations
    Call(ctx context.Context, call ToolCall, env ToolEnv) (ToolResult, error)
}
// annotations：ReadOnly / Destructive / Idempotent / OpenWorld，仅作权限提示，不作信任依据
// ToolEnv：Executor（文件/进程）、Workspace、Emit(progress)、Perm、Blob、Logger
```

- 来源：内置 · MCP · （P2）Sub，统一进 Registry，按 Thread 的有效配置过滤。
- 命名：MCP 工具 `mcp__<server>__<tool>`；发给供应商前按各家正则清洗（如 `^[a-zA-Z0-9_-]{1,64}$`）并保留反查表。
- 结果：文本 + 结构化 + 图片；超出上限 → 截断头尾 + 全量落 blob，结果带 blob 引用，模型可用 read 取回。
- 大目录延迟加载（P2）：工具总 token 超阈值时只给名字 + `tool_search`，按需展开 schema。

### 7.3 内置工具集（克制）

| 工具 | 说明 |
|---|---|
| read | 读文件 / 目录；也是读 SKILL.md 的入口 |
| edit | 精确补丁式编辑（格式另文设计） |
| write | 新建 / 整文件覆盖 |
| shell | 沙箱内执行命令，流式输出，超时杀进程组 |
| grep / glob | 检索；移动端没有 rg 时用内置 Go 实现 |
| web_fetch | 抓取 URL → 文本 / Markdown |
| ask_user | 向用户提问（走 elicit/request） |
| memory_* / thread_search | 仅记忆开启时注册 |

`web_search` 默认不内置：通过 MCP 接入（例如把 MioSearch 暴露成 MCP 服务）。

## 8. Provider 层与自定义请求

### 8.1 抽象

```go
type Provider interface {
    Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error)
    Capabilities(model string) ModelCaps  // 窗口 / 最大输出 / 视觉 / 工具 / 推理 / 缓存
}
```

- 适配器：OpenAI Chat Completions · OpenAI Responses · Anthropic Messages · Gemini · 通用 OpenAI 兼容（DeepSeek、LM Studio、llama.cpp 等，靠 compat 开关）。
- 统一流事件：`text_delta / reasoning_delta / tool_call_start / tool_args_delta / tool_call_done / usage / done(finish_reason) / error(类型化)`。
- 错误类型化：`auth / rate_limited(retry_after) / context_overflow / overloaded / invalid_request / network / content_filter`，驱动重试、压缩兜底与模型回退。

### 8.2 推理内容与跨模型切换

reasoning Item 的 `provider_data` 存供应商私有回放数据（Anthropic thinking 签名、OpenAI 加密 reasoning、DeepSeek reasoning_content 等），只回放给同一 provider 族；切换模型时剥离，因此同一 Thread 可以中途换模型。

### 8.3 自定义请求（头 / 查询参数 / 正文）

叠加顺序：适配器生成 → provider → model → profile（预设，如 deep）→ 会话 → 单轮，**后者覆盖前者**。

| 项 | 说明 |
|---|---|
| base_url / api_type / auth | auth 支持自定义 header 名与 scheme（Bearer / x-api-key / 自定义）与 secret 引用 |
| headers | 静态值 + 模板值：`{{secret.X}}` `{{env.X}}` `{{thread.id}}` `{{uuid}}` `{{now}}` |
| query | 附加 URL 参数（如 Azure 的 api-version） |
| body_merge | **JSON Merge Patch（RFC 7396）** 叠到适配器生成的正文上；值为 null = 删除该字段 |
| body_ops | 可选 **JSON Patch（RFC 6902）**，做精确操作（数组、顺序、移动） |
| compat | 兼容开关：max_tokens_field、supports_developer_role、tool_choice、merge_consecutive_user、system_as_user、reasoning_field、parallel_tool_calls、strip_unknown_params |
| caps | 覆盖模型能力表（窗口、最大输出、视觉、推理、缓存） |
| network | proxy、超时（连接 / 首 token / 总）、TLS 选项、重试（指数退避 + 抖动，遵守 Retry-After）、fallback 模型链 |

保护规则：`messages / input / tools / stream / model` 默认受保护，body_merge 不能覆盖，除非显式 `unsafe_override = true`（UI 标红）。加载时校验；`provider/test` 干跑并渲染脱敏后的最终请求供预览。

```toml
[providers.my-gateway]
api_type = 'openai-chat'
base_url = 'https://llm.example.com/v1'
auth = { header = 'Authorization', scheme = 'Bearer', secret = 'secret://my-gateway' }
headers = { 'X-Client' = 'nekomata', 'X-Trace' = '{{thread.id}}' }
query = { 'api-version' = '2025-01-01' }

[providers.my-gateway.body_merge]
top_p = 0.9
stream_options = { include_usage = true }

[providers.my-gateway.models.deepseek-r1]
caps = { context = 131072, max_output = 8192, reasoning = true }
compat = { reasoning_field = 'reasoning_content', max_tokens_field = 'max_tokens' }
body_merge = { thinking = { type = 'enabled' } }

[profiles.deep]                 # 预设：UI 一键切换
model = 'my-gateway/deepseek-r1'
body_merge = { temperature = 0.6 }
```

### 8.4 请求检查器与诊断

- 每次请求保存脱敏后的最终请求 / 响应（可开关，默认只留最近 N 条并设 TTL）；UI 里提供「查看原始请求」。
- usage 记账：每次模型调用一行（含缓存读写、推理 token、成本）；Turn 汇总进 `turn_stats`。
- 密钥：配置里只有 `secret://` 引用；`provider/setSecret` 只写不读；日志与检查器统一脱敏 Authorization / api-key 类头与已知密钥模式。

## 9. Hook 系统

### 9.1 事件

| 事件 | 触发点 | 可做什么 |
|---|---|---|
| session_start / session_end | Thread 打开 / 归档 | 注入上下文、清理 |
| user_prompt_submit | 用户消息入库前 | 拦截、改写、追加上下文 |
| pre_model_request | 发请求前 | 追加 Fragment、调整请求（受保护字段除外） |
| post_model_response | 一次模型输出完成 | 审计、记账 |
| pre_tool_use | 工具执行前（权限判定之前） | allow / deny / ask、改写参数 |
| post_tool_use / post_tool_failure | 工具完成后 | 追加上下文、替换结果、触发格式化 / 测试 |
| permission_request | 即将弹出审批时 | 自动应答 |
| pre_compact / post_compact | 压缩前后 | 追加「必须保留」指令、备份 |
| turn_stop | Agent 想结束时 | 阻止结束并要求继续（例如测试没过） |
| notification | Core 要通知用户时 | 转发到外部（ntfy / Telegram 等） |
| subagent_start / subagent_stop | 子 Agent 起止 | 审计 |
| memory_write | 记忆写入前 | 过滤敏感内容 |

### 9.2 处理器类型

| 类型 | 说明 |
|---|---|
| command | 子进程；stdin 收事件 JSON，stdout 回决策 JSON；退出码 0 = 成功，2 = 阻断并把 stderr 反馈给模型，其他 = 非阻断错误 |
| http | POST 事件到 webhook，响应体为决策 JSON |
| builtin | Go 内置（如 secret 扫描、自动格式化） |
| llm（P3） | 用小模型做判断 |

### 9.3 决策协议

输入：`{event, thread_id, turn_id, project, cwd, tool:{name, input}, ...}`；输出（所有字段可选）：

```
decision:           allow | deny | ask | continue | block
reason:             反馈给模型或用户的文字
updated_input:      改写后的工具参数 / 用户输入
additional_context: 注入模型的文字（落 hook_injection Item）
system_message:     只给用户看的提示（落 notice）
suppress_output:    是否在 UI 隐藏本次工具输出
```

### 9.4 合并与执行规则

- 同一事件的多个 Hook **并行**执行；可改写输入的事件按 scope 顺序**串行**（全局 → 项目 → 会话）。
- 决策合并：deny > ask > allow；`updated_input` 串行叠加；`additional_context` 拼接。
- matcher：工具名 glob / 正则、路径 glob、MCP server 名。
- 超时默认 10s；失败策略 `fail_open`（默认）/ `fail_closed`（安全类 Hook 用）。
- 每次运行记录一条 `hook_run` Item（UI 折叠），方便排错。
- Hook 在 **Core 所在设备**（或其 Executor）上执行；注入 `NEKOMATA_THREAD_ID` 等环境变量；工作目录 = 项目根。

### 9.5 安全

- 项目级 Hook = 可执行代码 → 通过 Workspace Trust 后才加载。
- 远程客户端修改 Hook 需 `admin` scope。
- `additional_context` 视为不可信文本：包进 Fragment，不提升为 system 指令。

### 9.6 配置示例

```toml
[[hooks]]
event = 'pre_tool_use'
matcher = { tool = 'shell' }
type = 'command'
command = './.nekomata/hooks/guard.sh'
timeout = '5s'
on_error = 'fail_closed'

[[hooks]]
event = 'post_tool_use'
matcher = { tool = 'edit', path = '**/*.go' }
type = 'command'
command = 'gofmt -w {{path}}'

[[hooks]]
event = 'notification'
type = 'http'
url = 'https://ntfy.example.com/nekomata'
```

## 10. MCP

### 10.1 选型

Go 客户端优先官方 go-sdk（选型时以当时的版本稳定性为准），外面包一层 `mcp.Client` 接口，便于替换与测试；官方 SDK 自带内存传输，可直接当测试夹具。

### 10.2 传输与配置

支持 stdio 与 Streamable HTTP（含旧 SSE 回退）。`mcp.json` 兼容常见 `mcpServers` 格式（方便从别处导入），并扩展：

| 字段 | 说明 |
|---|---|
| enabled | 开关 |
| transport | stdio / http / sse |
| command, args, env, cwd | stdio 专用 |
| url, headers | http 专用；headers 支持 secret 模板 |
| auth | none / bearer（secret）/ oauth |
| startup_timeout, tool_timeout | 超时 |
| tools.allow / tools.deny | 工具白 / 黑名单（glob） |
| approval | 默认 ask；可对具体工具设 always_allow |
| run_on | core（默认）/ executor:ID（P3：在远程设备上启动 stdio 服务器） |
| scope | global / project（project 受 Workspace Trust） |

### 10.3 生命周期

- 懒启动（首次需要工具时）或 eager，可按服务器配置。
- 健康检查 + 指数退避重连；`list_changed` 通知触发目录刷新，**刷新只影响新 Turn**，保护 Prompt 缓存。
- 状态：`disabled / starting / ready / auth_required / failed`，UI 可见、可重启。
- 子进程放进独立进程组，Core 退出时统一清理。

### 10.4 能力面

| 能力 | 处理 |
|---|---|
| tools | 进 Registry，名为 `mcp__server__tool`，默认审批 ask |
| resources | 作为 @ 引用 / 按需读取 |
| prompts | 映射为斜杠命令 |
| roots | 把项目根告知服务器 |
| sampling | 默认 deny；开启后走审批并计入 usage |
| elicitation | 转 `elicit/request` 给 UI |
| progress / cancel | 映射到工具卡片进度与 Interrupt |
| logging | 进日志，不进上下文 |

### 10.5 MCP Apps（交互式 UI）

Core 拉取 `ui://` 资源（HTML + CSP 元数据），连同工具结果以 `mcp_app` 事件发给 UI；UI 在沙箱 WebView 里渲染，页面内发起的工具调用经 `mcp/appCall` 回到 Core 再转给 MCP 服务器。**UI 永远不直连 MCP 服务器**，所以远程场景一样可用。UI 在 `initialize` 里用 `capabilities.mcpApps` 声明是否支持，不支持则回退为文本结果。

### 10.6 OAuth（远程 MCP 服务器）

难点：Core 在 PC、UI 在手机时，回调落在哪里？

- Core 生成授权 URL，通过 `mcp/oauth` 事件交给**当前活跃的 UI**，在该设备的浏览器里打开。
- 回调以自定义 scheme / 应用链接回到 UI，UI 把 `code` 经 `mcp/oauthCallback` 交还 Core；Core 完成 token 交换并存入 secrets。
- 兜底：device-code 风格，把授权码显示在 UI 里，让用户在任意设备上完成授权。

### 10.7 安全

- annotations 只是提示，MCP 服务器视为不可信 → 默认 ask。
- 工具结果当不可信数据（包装并转义 `<nekomata:`），防提示注入。
- 项目级 `mcp.json` 需 Workspace Trust；远程客户端改 MCP 配置需 `admin` scope。

## 11. Skill

沿用此前的决定：**严格遵循最小标准，不新增专门的 Skill 工具**。

### 11.1 发现

| 来源 | 位置 | 优先级 |
|---|---|---|
| 内置 | `go:embed` | 最低 |
| 全局 | `$NEKOMATA_HOME/skills/<name>/SKILL.md` | 中 |
| 项目 | `<root>/.nekomata/skills/<name>/SKILL.md` | 同名覆盖全局 |
| 额外根 | `skills.extra_roots`（可指向 `.agents/skills` 等） | 按配置顺序 |

### 11.2 解析

frontmatter 只认 `name`、`description`、`dependencies`，其余字段忽略并在 lint 里提示。name 与目录名不一致、description 缺失 → lint 警告但不拒绝加载。`dependencies` **不做静态校验**，保留在 frontmatter 里，由 Agent 读到 SKILL.md 后在运行时自行处理。

### 11.3 目录注入

`skill_catalog` Fragment：每个 Skill 一条 `name / description / path`（绝对路径），按 name 排序保证稳定（缓存友好）。条目过多时先截断 description，再按「项目 > 全局 > 内置」优先级丢弃并发 notice。正文**不**预先注入。

### 11.4 加载与执行

- Agent 用 `read` 读取 `path` 加载正文；正文引用的脚本 / 资源用相对路径，位于 Skill 目录内。
- **沙箱要点**：Skill 目录常在工作区之外 → 沙箱策略为 Skill 根目录加**只读额外根**；脚本执行走 shell 工具，受同样的审批与沙箱。
- `read` 命中 Skill 根时，Core 发 `skill_used` Item：UI 显示「使用了技能 xxx」，压缩摘要的 `skills_used` 也据此生成。

### 11.5 热加载与管理

fsnotify 监听 → 重建目录 → **下一个 Turn 生效**（避免中途变动破坏缓存与连贯性）。UI 的 Skill 管理页：列表 / 按 scope 启停 / lint / 查看路径；安装（git / zip）放 P2。远程场景下 Skill 在 Core 所在设备，经 `skill/*` 读写。

## 12. 工作区、沙箱与权限

### 12.1 WorkspaceSession

会话级根目录约束（延续 Kotlin 版思路）：路径规范化（解析符号链接，最终路径必须落在允许根内）· 读写根 · 额外只读根（skills、临时目录）· 拒绝列表（`~/.ssh`、`.git` 内部、凭据目录等）。

### 12.2 两个正交维度：审批 × 沙箱

| 维度 | 取值 |
|---|---|
| 审批策略 | readonly（写 / 执行一律拒）· ask（默认，不在白名单的写 / 执行询问）· auto-edit（工作区内编辑自动通过，命令询问）· auto（沙箱内全自动，越界询问）· yolo（不询问，仅限用户显式开启） |
| 沙箱策略 | read-only · workspace-write · full-access |

**表面逻辑一致性（跨平台硬性要求）**：审批策略与沙箱策略的**语义面**、工具行为面、错误面、事件面必须**完全一致**，不允许出现"同一策略名在不同平台产生不同决策语义"的表面漂移。平台之间只允许存在**能力层**差异——即 `initialize.capabilities.sandbox` 上 `landlock / seatbelt / none` 的区分；各平台的降级实现（Windows P1、Android 无 Landlock 等）是同一逻辑在能力不足时的**运行时保护等价实现**，对外仍必须呈现为同一套审批策略 × 沙箱策略，底层用「审批 + 路径守卫」兜底替代 OS 沙箱时，决策面（deny > ask > allow、多层追加、Workspace Trust）保持不变。

### 12.3 沙箱后端

| 平台 | 方案 | 说明 |
|---|---|---|
| Linux | Landlock（go-landlock）+ 可选 seccomp | Landlock 对进程不可逆：shell 工具用 `nekomata sandbox-exec -- cmd` 重新执行自身，在子进程里先施加规则再 exec |
| macOS | seatbelt profile | |
| Windows | P1：仅审批 + 路径守卫，建议 WSL；P2：受限令牌 / Job Object | 如实标注能力等级 |
| Android | 运行时探测 Landlock ABI（内核需支持并启用）；不可用则降级为「路径守卫 + shell 一律审批」 | 应用沙箱本身已隔离其他 App |

能力等级经 `initialize.capabilities.sandbox` 告知 UI（`landlock / seatbelt / none`），UI 对 `none` 显著提示。路径守卫只管 Core 自己的文件工具；**没有 OS 沙箱时，shell 命令无法被路径守卫约束**，所以必须走审批。**任何平台的降级路径都不得改变表面逻辑**：即便底层用「审批 + 路径守卫」兜底替代 OS 沙箱，其决策语义对模型 / UI / 事件 / Item 的呈现，必须与原生沙箱路径完全一致。

### 12.4 权限引擎

决策 = f(工具 annotations, 规则, 审批策略, 沙箱状态)。

```toml
[permissions]
allow = ['read', 'shell(git status*)', 'shell(go test*)', 'mcp__github__get_*']
ask   = ['shell(git push*)', 'edit(**/go.mod)']
deny  = ['shell(rm -rf /*)', 'read(~/.ssh/**)']
```

- deny > ask > allow；多层配置按层追加。
- 「总是允许」写入项目配置（受 Workspace Trust），UI 可管理与撤销。
- 审批请求携带：工具、参数摘要、diff 预览、风险说明；经 `approval/request` 广播给所有 attach 的客户端，先答先得。
- 无人在线 → 按「无人值守策略」，默认等待；Core 发 `notification` 事件，可由 Hook 转发到手机推送（ntfy / UnifiedPush 等，P3）。

## 13. 记忆系统

### 13.1 目标与原则

- 多对话共享；**可开关**；可按**项目**区分，也可**全局**；会话级随压缩自然产生。
- 低成本长期保留：不做「摘要的摘要」（逐层失真），改为「原子事实 + 检索 + 原始历史可回查」。
- 一切可见、可编辑、可删除；默认保守。

### 13.2 三层 Scope 与开关

| Scope | 内容 | 写入时机 | 读取 |
|---|---|---|---|
| session | 本 Thread 的决定、未完成事项、约定 | 每次压缩（同一次调用产出）与 Thread 结束 | 压缩后随摘要重新注入；归档后降级为可检索档案 |
| project | 该项目的架构决定、约定、踩过的坑 | 压缩 / 结束时的候选，或用户显式「记住」 | 该项目下新 Thread 开始时 |
| global | 用户偏好、跨项目通用事实 | 候选（门槛更严）或显式 | 所有 Thread |

开关逐级覆盖：全局总开关 `memory.enabled` → 各 scope 的 `read / write` → 项目 `memory_mode = inherit / on / off` → Thread 级「无痕」（不读不写）。

项目之间**物理隔离**：查询永远带 `scope_id`，项目 A 读不到项目 B（有专门的隔离测试）。global 写入默认进收件箱审核。

### 13.3 数据模型

```sql
CREATE TABLE memories (
  id TEXT PRIMARY KEY,
  scope TEXT NOT NULL,            -- global | project | session
  scope_id TEXT,                  -- project_id / thread_id；global 为 NULL
  kind TEXT,                      -- fact | preference | decision | todo | reference
  content TEXT NOT NULL,          -- 一条原子事实，一两句话
  tags JSON,
  source JSON,                    -- {thread_id, seq_range} 溯源
  status TEXT DEFAULT 'active',   -- active | inbox | archived | superseded
  supersedes TEXT,
  pinned INTEGER DEFAULT 0,
  created_at INTEGER, updated_at INTEGER,
  last_used_at INTEGER, use_count INTEGER DEFAULT 0,
  embedding BLOB                  -- 可空
);
-- memories_fts：FTS5；向量可选，规模不大时在 Go 里暴力余弦即可
```

DB 为准；另提供 Markdown 投影（每 scope 一份 `MEMORY.md`）用于阅读、手改后导入、进 Git。

### 13.4 读路径（注入）

- Thread 第一个 Turn 构建 `memory_injection`：pinned + 与首条用户消息最相关的 top-K（FTS + 可选向量），总量有预算（默认 ≤ 1.5k token）。落成 Item，回放确定；UI 显示「使用了 N 条记忆」，可展开。
- 深度回忆走工具：`memory_search(query, scopes)` 与 `thread_search(query)`（FTS 搜原始历史）。**原文永不丢，所以摘要失真不致命。**
- 不在每个 Turn 重新注入（保护 Prompt 缓存）；压缩后按当前状态重新渲染一次。

### 13.5 写路径

1. **候选来源**：压缩调用产出的 `memory_candidates`（零额外成本）· Thread 结束时的轻量抽取（可选）· 用户说「记住…」→ `memory_write` 工具 · UI 手工添加。
2. **整合**（纯 Go + 可选便宜模型）：与既有条目做相似度比对，重复则合并并更新 `updated_at`；矛盾则新条目 `supersedes` 旧条目，旧条目标 `superseded`；project / global 的归类由候选自带建议 + 规则校正。
3. **入库策略** `memory.write_mode`：`auto`（直接 active）· `review`（进收件箱待确认，global 默认）· `off`。
4. **过滤**：写入前跑 secret 扫描（密钥 / Token / 私钥模式）与 `memory_write` Hook；疑似凭据不存。

### 13.6 低成本长期保留

- 原子事实，不是摘要链。
- 衰减：评分 = 相关度 × 新近度 × 使用频次，pinned 豁免；长期未用 → `archived`（可检索但不再注入），不物理删除。
- 可选离线「整理」任务：设备空闲 / 充电时批量合并重复，用便宜模型或本地模型。
- 记忆专用模型 `memory.model` 与主模型分离，可指向本地 LLM。

### 13.7 UI 与远程

- 记忆管理页：按 scope 浏览 / 搜索 / 编辑 / 固定 / 删除 / 导出；收件箱审核；Thread 内的「记忆开关」与「本次用到的记忆」。
- 记忆存放在 **Core 端**：手机 UI 连 PC Core，看到的就是 PC 的记忆，天然一致。两个 Core 之间的记忆同步不在 P1（先提供导出 / 导入，之后按 `updated_at` + 墓碑做同步）。

### 13.8 安全与隐私

注入时包装为「数据」，不具指令效力；每条可溯源；`memory/*` 写入需 `chat` scope，批量导出 / 清空需 `admin`。

## 14. 多设备：Gateway、配对、中继与 Executor

### 14.1 Gateway 组成

- 监听器：inproc / UDS / stdio / loopback TCP / TCP+TLS（WebSocket）/ Relay 出站连接；可同时开多个，默认只开本机的。
- 认证：本机 UDS / inproc 靠传输层身份（文件权限、进程关系）；远程靠设备密钥签名。
- 审计日志：哪个设备、何时、调用了什么方法（摘要）；`admin` 类操作必记。
- 防护：认证失败退避、连接数上限、帧大小上限、请求限流。

授权 scope：

| scope | 能力 |
|---|---|
| observe | 只读：看 Thread 与事件 |
| chat | 发消息、审批、改会话级设置、记忆读写 |
| admin | Provider / 密钥写入、MCP / Hook / Skill 配置、Workspace Trust、设备管理、批量导出 / 清空 |
| exec-proxy | 允许本设备作为 Executor 被其他 Core 使用（P3） |

### 14.2 配对流程

1. Core 端执行 `nekomata pair`（或 UI 里「添加设备」），生成一次性配对码 + QR，内容：`{core_id, 证书指纹, addrs[], relay?, one_time_secret, expires}`，5 分钟有效、一次有效。
2. 新设备扫码连接，用 one_time_secret 证明身份并提交自己的公钥（Ed25519）。
3. Core 在 `devices` 登记（名称、公钥、scope）；**需要用户在 Core 侧或已有 admin 设备上确认**。
4. 之后每次连接：挑战-应答（设备私钥签 nonce），无需密码；TLS 使用自签证书 + 指纹钉扎（首次配对已取得指纹）。
5. 撤销：`device/revoke` 立即断开并拒绝后续连接。

### 14.3 发现与可达性

| 方式 | 适用 | 说明 |
|---|---|---|
| 局域网 mDNS | 同一 Wi-Fi | 广播 `_nekomata._tcp`，发现后走配对 |
| 手动地址 / QR | 任意 | 直接填 host:port |
| 第三方隧道 | 已有 Tailscale / WireGuard / Cloudflare Tunnel | 零额外开发：当普通地址用 |
| 自建 Relay | 外网、双 NAT | 见 14.4 |

### 14.4 Relay（可选组件）

`nekomata relay` 同一个二进制，部署在自托管服务器上：

- Core 与 UI **都主动出站**连接 Relay，不需要端口映射或公网 IP；Relay 按 `core_id` 匹配并转发不透明帧。
- 端到端加密：Core 与 UI 之间用 Noise 握手（如 XX / IK），Relay 只见密文；设备公钥即身份。
- 基本无状态：只做会话匹配与转发，可选极短的离线缓冲用于唤醒推送。
- 若你之后要做统一的自建中继（例如和传输类项目共用），可把 NMP 当作 Relay 上的一种信道类型复用同一套部署与认证——可选，不在本设计里绑定。

### 14.5 断线、移动网络与后台

- 重连：指数退避；网络切换事件触发立即重连；`afterSeq` 重放。
- Core 在手机上：Android 前台服务（常驻通知）保活，引导加入电池优化白名单；有 root 时可额外保活，但设计上不依赖。
- 手机作 UI：应用被后台杀掉后重新打开自动 attach 补齐；关键事件（审批、Turn 完成）靠 `notification`（Hook → 推送，P3）。
- 带宽：delta 合并、可选 permessage-deflate、大 blob 按需拉取（缩略图 / 分块）。

### 14.6 Executor 抽象（手脚）

```go
type Executor interface {
    ID() string
    Platform() PlatformInfo        // os / arch / shell / 可用工具
    FS() FileSystem                // stat / read / write / list / glob / watch，受 WorkspaceSession 约束
    Start(ctx context.Context, spec ExecSpec) (Process, error)  // 流式 stdout / stderr、信号、可选 tty
}
```

- `LocalExecutor`：本机；沙箱由 `sandbox` 包施加。其行为面（策略语义、错误、事件、对外表现）与任何其他 Executor 平台完全一致；`Platform()` 只返回能力描述，不改变工具逻辑本身。
- `RemoteExecutor`：通过 NMP 的 `executor/*` 子集连接另一个 Core（对端授予 `exec-proxy`）。工具逻辑不变，只是 `env.Executor` 换了实现。
- Project 绑定 `executor_id`：同一个大脑（PC）可以在项目 A 操作 PC，在项目 B 操作手机。
- 能力差异由 `Platform()` 声明（无 rg / git / python…），工具层据此降级，`environment_context` 如实告诉模型当前 Executor 平台。
- 场景 E 的边界：手机端默认只暴露应用沙箱内的文件与 shell；有 root 时可选 su 通道，必须显式开启并逐次审批；无障碍 UI 自动化属于手机端 Executor 的能力扩展，与 Core 解耦（P3 以后）。

### 14.7 设置的归属

| 属于 UI 本机 | 属于 Core（经 NMP 读写） |
|---|---|
| 主题、字体、布局、快捷键、通知偏好 | Provider / 模型 / 密钥、MCP、Hook、Skill、记忆、权限、Prompt 模板覆盖、项目列表 |

这条边界保证「在手机上改的设置，在 PC 上看到的是同一份」。

### 14.8 文件与附件

- UI 里选的本地文件、图片、粘贴内容 → `blob/put`（分块、可续传）→ 以 blob 引用进入 `user_message`。
- 工作区目录选择器永远浏览 **Executor 的文件系统**（`fs/list`），而不是 UI 所在设备的。
- 查看 diff / 文件：Core 发内容，UI 渲染；大文件分页；大输出点开才 `blob/get`。

### 14.9 Core 在手机上：嵌入方式

| 方案 | 做法 | 优点 | 缺点 |
|---|---|---|---|
| A 独立进程（推荐默认） | Core 交叉编译为 android/arm64 可执行文件，作为 `libnekomata.so` 放进 jniLibs，由前台 Service 拉起；UI 经 UDS / loopback WS 连接 | 与桌面 Sidecar 同一路径；崩溃隔离；可 re-exec 施加沙箱；无需 gomobile | 要管理进程生命周期 |
| B gomobile AAR | Core 作为库进 UI 进程，字节管道 API：`Start / Send / SetReceiver / Stop` | 无进程管理，延迟最低 | 崩溃连带；re-exec 沙箱不便；与 UI 框架绑得更紧 |

结论：**协议为主，传输可换**。默认方案 A；方案 B 只是「inproc 传输」的一种实现，承载完全相同的 NMP 帧。无论 UI 选 Flutter 还是 Compose，只需实现一个 `Transport`（WS / UDS / 管道）+ NMP 编解码。

### 14.10 Android 上的 Go 坑位清单

- DNS：纯 Go 解析器依赖 `/etc/resolv.conf`，Android 上没有 → 自建 `net.Resolver`（从 UI / Java 层传入系统 DNS，或内置备用 / DoH）。
- CA 证书：系统证书路径与格式不同 → 内嵌根证书包（`x509roots/fallback`），并允许用户导入自定义 CA。
- 时区：内嵌 tzdata。
- 内核 / SELinux：Landlock 可用性探测；`/proc`、临时目录路径差异。
- 无 CGO：SQLite 用 modernc；避免依赖 libc 的库。
- 存储：用应用私有目录；共享存储访问由 UI 层走 SAF，再经 `blob` 通道交给 Core，Core 不直接碰共享存储。

### 14.11 数据归属

P1 规则：**一个 Thread 只属于一个 Core**，不做多主同步；UI 的多 Endpoint 视图只是并排展示。跨 Core 迁移走 Thread 导出 / 导入（JSONL + blob 包）；之后再考虑按 seq / 墓碑做单向同步。

## 15. Go 工程实践

### 15.1 二进制与子命令

`nekomata serve`（Core + Gateway）· `chat`（TUI 客户端）· `exec`（无头一次性执行）· `pair` · `relay` · `sandbox-exec`（内部 re-exec 入口）· `doctor` · `export / import`。全部 `CGO_ENABLED=0`，一份代码交叉编译：linux amd64 / arm64、darwin、windows、android arm64。

### 15.2 并发模型

- 每 Thread 一个 actor（单写者）；跨 Thread 只经事件总线与 Store。
- 事件总线：每个订阅者一个有界队列；慢订阅者合并 delta，持续积压则断开。
- 所有阻塞操作接 `context.Context`；所有子进程放进独立进程组，取消时整组终止。
- 不在包边界传播 panic；goroutine 入口统一 recover + 日志 + 转成 `notice`。

### 15.3 依赖候选（落地时再核对版本与维护状态）

| 用途 | 候选 |
|---|---|
| SQLite（纯 Go） | `modernc.org/sqlite` |
| WebSocket | `coder/websocket` |
| TOML | `pelletier/go-toml/v2` |
| JSON Merge Patch / Patch | `evanphx/json-patch` |
| JSON Schema 生成 | `invopop/jsonschema` |
| ULID | `oklog/ulid` |
| 文件监听 | `fsnotify/fsnotify` |
| Landlock | `landlock-lsm/go-landlock` |
| 系统钥匙串 | `zalando/go-keyring` |
| Noise | `flynn/noise` |
| mDNS | `grandcat/zeroconf` 或 `hashicorp/mdns` |
| MCP | `modelcontextprotocol/go-sdk` |
| 日志 | 标准库 `log/slog` |
| Token 估算 | 以供应商 usage 为准 + 字符启发式兜底；tiktoken 类库可选 |

### 15.4 工程约定

- `context.Context` 作首参；错误类型化（`errors.Is/As`），对外错误映射到 NMP 错误码。
- 配置与 Prompt 模板热加载，但**只在 Turn 边界生效**。
- 发布：goreleaser；NMP 协议版本与二进制版本解耦；schema 生成物进 CI diff 校验。
- 性能目标（待基准验证，不是承诺）：Core 冷启动 < 300ms（手机）· 空闲 RSS < 60MB · 单 Thread 事件吞吐 ≥ 5k/s。

## 16. 测试策略与用例

### 16.1 分层

单元 → 属性 / golden → 契约（cassette）→ 场景（脚本化 Agent）→ 协议一致性 → 混沌 / fuzz → 端到端（真二进制）→ 评测（nightly，不阻塞）。

### 16.2 testkit 基础设施

| 组件 | 作用 |
|---|---|
| FakeProvider | 脚本化：按顺序吐出 text / reasoning / tool_call / usage / error 流事件，可在任意字节处断流 |
| FakeExecutor | 内存文件系统 + 脚本化进程（可模拟超时、大输出、信号） |
| FakeClock / DeterministicIDGen | 让 golden 稳定 |
| Cassette | HTTP 录制回放，录制时自动脱敏密钥 |
| FaultTransport | 包在任意传输外：注入断线、延迟、乱序、重复帧 |
| MCP 夹具 | 内存传输服务器 + 一个 stdio 夹具二进制 |
| Hook 夹具 | 脚本：各种退出码、超时、畸形输出 |

### 16.3 按模块的关键用例

| 模块 | 关键用例 |
|---|---|
| 投影（domain / ctxeng） | **属性测试**：任意合法 Item 序列下 ProjectForModel 满足——每个 tool_call 恰有一个紧随的 tool_result、不含被覆盖项、角色序列满足目标供应商约束、纯函数幂等。**Golden**：压缩前 / 后 / 二次压缩 / 撤销压缩；Fragment 渲染；reasoning 跨 provider 剥离。**UI 投影**：压缩卡片不并入 user 气泡、未知 kind 兜底、被覆盖项默认折叠。**防伪**：用户输入含伪造 `<nekomata:` 标签被转义 |
| store | 历史版本样本库逐版迁移；`kill -9` 后恢复（in_progress → interrupted 并补 tool_result）；并发读写；seq 单调无空洞；FTS 命中；blob 引用计数 GC |
| Agent 循环 | 纯文本；多工具并行；工具失败后继续；流式中 / 工具执行中中断；steer 注入时机；审批通过 / 拒绝 / 挂起后恢复；max_steps；压缩阈值触发与溢出兜底；中途换模型；子 Agent |
| Provider 适配器 | cassette 契约：分片边界、半截 tool args、畸形 JSON、429 + Retry-After、context overflow、5xx 重试与回退；body_merge / body_ops 叠加顺序、null 删除、受保护字段拒绝、header 模板、compat 开关；`-tags live` 真实冒烟 |
| 工具 | 路径逃逸（`..`、符号链接、硬链接、`/proc/self/root`、Unicode 规范化、Windows 大小写 / 短文件名）；edit 冲突；大输出截断 + blob；超时杀进程组 |
| 沙箱 | 真实 Landlock 下的逃逸尝试（CI 用内核 ≥ 5.13 的 runner）；无 Landlock 时降级路径：shell 必审批；**跨平台表面一致性**：同一脚本化场景在各能力等级（landlock / seatbelt / none）下，对外决策结果、事件与 Item 必须完全一致 |
| 权限 | deny > ask > allow；多层追加；glob 与参数模式匹配；Workspace Trust 变更后重新确认 |
| Hook | 退出码语义；超时与 fail_open / fail_closed；并行 / 串行合并；updated_input 叠加；matcher；http 失败；additional_context 落 Item；未信任项目不加载 |
| MCP | `list_changed` 刷新只影响新 Turn；启动失败与重连退避；工具名清洗与冲突；白 / 黑名单；sampling 默认拒；elicitation 转发；OAuth 回调（伪 IdP）；MCP Apps 桥；超大结果截断 |
| Skill | frontmatter 解析（缺字段 / 多余字段 / 畸形 YAML）；同名覆盖优先级；目录排序稳定与截断；Skill 根只读；热加载下一 Turn 生效；`skill_used` 标记 |
| 记忆 | **项目隔离（安全不变量）**；开关组合矩阵（总开关 × scope × 项目 × Thread 无痕）；去重 / 合并 / superseded；注入预算；secret 过滤；衰减与归档；固定语料上的召回评测（recall@k）；压缩 → 候选 → 入库端到端 |
| Gateway / 传输 | 一次性配对码重放被拒、过期被拒、指纹不符被拒；撤销即断；scope 越权矩阵（observe 调 chat 方法被拒等）；限流与帧大小上限 |
| 配置 | 分层合并语义表驱动；非法配置的错误定位；密钥不以明文落盘；热加载 |

### 16.4 协议一致性套件（把「没有区别」变成测试）

同一组脚本化场景，依次在 **inproc / UDS / WebSocket / WebSocket+Relay / 外包 FaultTransport** 下运行，断言：

- 对同一场景，各传输下 `thread/read` 的规范化 JSON 哈希**完全一致**。
- 任意时刻断线再 `attach{afterSeq}`：不丢事件、不重复。
- 多客户端：审批先答先得；后到者收到 `approval/resolved`。
- 慢客户端：背压触发 delta 合并，最终内容不变。
- 旧版 UI（缺少新 kind）连新 Core：降级渲染而非崩溃（向前兼容）。

### 16.5 混沌、长稳与 fuzz

- 随机断线 1000 次、随机 kill Core、磁盘满、时钟回拨。
- 长会话：10k Item 的加载、投影、压缩耗时与内存基线。
- fuzz：JSON-RPC 解码、body merge / patch、路径规范化、SKILL.md frontmatter、Hook 输出 JSON、SSE 流解析。

### 16.6 端到端（真实二进制）

起真实 Core + mock HTTP 的脚本化 Provider；用 `nekomata exec` 跑场景并比对产物；Android 真机 / 模拟器冒烟（进程方案）：启动 → UDS 连接 → 一轮对话 → 杀进程 → 重启恢复 → 继续。

### 16.7 评测（nightly，不阻塞合入）

压缩质量（埋 N 个事实，压缩两次后问答）· 记忆召回 · 工具调用成功率（按模型）· 成本 / 延迟基线。

### 16.8 CI 矩阵与门槛

- 平台：linux amd64 / arm64（QEMU）、macOS、Windows、Android 模拟器；全量 `-race`。
- 覆盖率：`domain`、`ctxeng` ≥ 85%，其余 ≥ 70%。
- golden 变更必须人工 review；NMP schema 生成物无 diff；基准回归超过 10% 报警；`govulncheck` 与依赖锁定。

### 16.9 模块完成定义（DoD）

每个模块合入前需具备：接口 + Fake 实现 · 表驱动单测 · 至少一个场景测试 · 错误路径测试 · 文档片段（含配置项说明）· 对应的一致性 / 隔离 / 安全用例（如适用）。

## 17. 可观测性与安全

### 17.1 可观测性

- 结构化日志（`slog`）：每条带 `thread_id / turn_id / step / tool_call_id`；日志默认脱敏。
- 请求检查器 + usage 记账（见 8.4）；崩溃信息只存本地。
- `nekomata doctor`：检查沙箱能力、DNS / CA、Provider 连通、MCP 状态、磁盘空间、系统时间偏差，并输出可复制的诊断报告。
- 指标 / 追踪：可选 OTel / Prometheus 导出，默认关闭。

### 17.2 威胁模型

| 威胁 | 缓解 |
|---|---|
| 远程 Core = 远程代码执行入口 | 默认只监听 loopback；开启远程需显式配置；TLS + 指纹钉扎；设备密钥；最小 scope；审计；限流 |
| 配对码被截获 | 一次性 + 5 分钟有效 + Core 侧确认 |
| 恶意项目配置（Hook / MCP） | Workspace Trust；远程改配置需 admin |
| 提示注入（网页 / MCP / 文件内容） | 外部内容包装为数据并转义标签；高风险工具默认 ask；沙箱内默认禁网、按需放行 |
| 密钥泄露 | `secret://` 引用、只写不读、日志与检查器脱敏、记忆写入前 secret 扫描 |
| 恶意 Skill | 脚本只能经 shell 工具执行，受审批与沙箱约束 |
| 供应链 | 依赖锁定、`govulncheck`、可复现构建、签名发布 |
| Relay 被攻陷 | 端到端加密，Relay 只见密文 |
| 手机丢失 | `device/revoke`；设备私钥放 Keystore；可选 Thread 静态加密（P2） |

## 18. 路线图

| 里程碑 | 内容 | 退出标准 |
|---|---|---|
| M0 骨架 | domain · store · NMP（inproc）· FakeProvider · 最小 Agent 循环 · testkit | 脚本化场景全绿；崩溃恢复测试通过 |
| M1 可用 CLI / TUI | 真实 Provider（OpenAI 兼容 + Anthropic）· 内置工具 · 权限 · Landlock · 压缩 L1 + L2 · Fragment / 投影 golden | 能用它开发 Nekomata 自己 |
| M2 UI 接入 | UDS / WS 传输 · schema codegen · 一致性套件（inproc / UDS / WS）· Hook · 自定义请求 · MCP · Skill | UI 与 TUI 行为一致；套件全绿 |
| M3 记忆与配置全量 | 三层记忆、收件箱、开关矩阵 · 请求检查器 · 配置 UI | 隔离与开关矩阵测试通过 |
| M4 远程 | Gateway · 配对 · TLS 钉扎 · seq 重放 · 多客户端 · 审批广播 · scope | **场景 B** 打通：手机遥控 PC，断线重连无感 |
| M5 手机上的 Core | Android 进程方案 · DNS / CA 坑位 · Landlock 探测 · 前台服务 | **场景 C、D** 打通 |
| M6 Relay | Relay + Noise 端到端加密 · 推送通知 | 双 NAT 下可用 |
| M7 进阶 | 远程 Executor（**场景 E**）· Sub · MCP Apps · tool_search 延迟加载 · Windows 沙箱 | 按需排期 |

建议顺序上始终保持「每个里程碑结束时都有一个能用的东西」，并把一致性套件从 M2 起就接进 CI。

## 19. 开放问题与待定决策（ADR 待办）

| # | 问题 | 当前倾向 | 决定依据 |
|---|---|---|---|
| 1 | UI 框架：Flutter 还是 Compose Multiplatform + miuix | 不影响 Core，两者都只需实现 Transport + NMP 编解码 | 桌面端体验、承载 MCP Apps 的 WebView、Transport 实现成本 |
| 2 | Core 在手机上的嵌入方式 | 默认独立进程（方案 A），gomobile 作为 inproc 传输的可选实现 | Android 上真机验证稳定性与保活 |
| 3 | 协议编码 | JSON-RPC，保留 `codec` 协商位 | 移动端带宽与解析开销的实测 |
| 4 | 记忆检索 | P1 只用 FTS5，向量可选（PC 端可接本地 embedding 服务） | 召回评测结果 |
| 5 | Windows 沙箱 | P1 仅审批 + 路径守卫，建议 WSL；P2 再做受限令牌 | 使用反馈 |
| 6 | edit / patch 工具的具体格式 | 另文设计 | 模型无关性与出错率评测 |
| 7 | 多 Core 数据同步 | P1 不做，走导出 / 导入 | 实际使用中是否频繁需要 |
| 8 | Relay 是否与其他自建中继共用 | 可选，不绑定 | 是否真有第二个使用方 |
| 9 | Thread 静态加密 | P2 可选（应用层加密 payload，保持 CGO-free） | 手机丢失场景的需求强度 |
| 10 | Hook 是否兼容其他工具的格式 | 先自成体系，必要时加适配层 | 迁移成本 |

## 附录 A：场景 B 的一次完整 Turn（手机遥控 PC）

```
手机 UI                 LAN / Relay              PC Core                     Provider
  │ turn/start ───────────────────────────────▶│                               │
  │                                             │── Stream ───────────────────▶│
  │◀──────────────── item/delta … ──────────────│◀──────── text_delta ─────────│
  │◀──────── approval/request（shell）──────────│  （挂起，持久化到 approvals）  │
  │── approval/respond（allow）────────────────▶│  在 PC 的 Executor 上执行      │
  │      ⚡ 断线（进电梯）                       │  …继续运行，事件照常落库        │
  │── thread/attach {afterSeq = 57} ───────────▶│                               │
  │◀───── 回放 seq 58.. + item/snapshot ─────────│                               │
  │◀──────────── turn/completed ────────────────│                               │
```

要点：手机端没有任何「本地逻辑」，断线期间 Core 不停；重连后只靠 `afterSeq` 就能无缝补齐，这与本机 UI 重新打开应用的路径完全相同。

---

*文档到此。下一步建议：先把 §5（Item / Fragment / 投影）和 §3（NMP）定稿成可编译的 Go 类型，再写 testkit 的 FakeProvider，M0 就能跑起来啦。* 🐾

