# 02 · 领域模型 Domain 详细设计规范

> 状态：定稿 · 包：`internal/domain/`（零 IO、零第三方除 ulid，可选时钟接口）

## 1. 职责

- 定义 Thread/Turn/Item/Fragment 的内存模型、不变量、纯函数校验器。
- 不做 IO、不读 DB、不调网络；所有副作用由上层注入。

## 2. 核心类型（Go 源，以此为准生成 schema）

```go
package domain

type ID string // ULID 字符串

type Thread struct {
  ID string; ProjectID string; Title string
  ParentThreadID *string; ForkAtSeq *int64
  Profile Profile; Overrides map[string]any
  MemoryMode string // inherit|on|off
  LastSeq int64; Archived int // 0 active,1 archived,2 tombstone(见 03 §7)
  CreatedAt, UpdatedAt int64
}
type Profile struct {
  ProviderID, Model string; ReasoningEffort string
  PermMode string // readonly|ask|auto-edit|auto|yolo
  SandboxMode string // read-only|workspace-write|full-access
}
type Turn struct {
  ID, ThreadID string; Status string // running|completed|failed|cancelled|interrupted
  Step int; StartedAt, EndedAt int64
}

type Origin string // user|model|tool|system|hook|memory|skill|compaction
type ModelRole string // user|assistant|tool|""(不发模型)
const (
  VisModel  Vis = 1<<0
  VisUI     Vis = 1<<1
  VisSearch Vis = 1<<2
  VisMemory Vis = 1<<3
)
type Item struct {
  ID string; ThreadID string; Seq int64; TurnID *string
  Kind string; Origin Origin; ModelRole ModelRole // ""=NULL
  Vis int; Status string // in_progress|completed|failed|cancelled|interrupted
  SupersededBy *string
  AnchorSeq *int64; AnchorAfter bool // 仅 compaction：anchor = AnchorSeq + (AnchorAfter?0.5:0)，禁止浮点
  Payload map[string]any // 按 kind 强类型（下表）
  ProviderData map[string]any // 推理回放等
  CreatedAt int64
}
```

Anchor 实现：`AnchorSeq int64 + AnchorAfter bool`，语义 `anchor = AnchorSeq + 0.5`。避免浮点。

### 2.1 kind 全表（与架构 §5.3 一致，细化 payload）

| kind | origin 固定 | model_role | vis 默认 | payload 字段 |
|---|---|---|---|---|
| user_message | user | user | MODEL\|UI\|SEARCH\|MEMORY | `{text, attachments:[{blob, mime, name}]}` |
| steering | user | user | 同上 | `{text, atStep}` |
| assistant_message | model | assistant | MODEL\|UI\|SEARCH | `{text}` |
| reasoning | model | assistant | MODEL\|UI | `{text, provider, signature?}` provider_data 存签名 |
| tool_call | model | assistant | MODEL\|UI(3) | `{name, args_json, call_id}` |
| tool_result | tool | tool | MODEL\|UI(3) | `{call_id, name, ok, text, error?, blobs:[], truncated:bool, latency_ms}` // `error` 与 `text` 互斥；孤儿判定键为 `payload.call_id`（store 建 `json_extract(payload,'$.call_id')` 索引）；合成恢复结果 `status=interrupted`（见 03 §5） |
| compaction | compaction | user | MODEL\|UI(3) | `{summary, covers:[from,to], anchor_seq, tokens_before/after, model, template_ver, session_notes[], variant:full\|l1only, reverted:false}` // `variant=l1only` 仅 L1 归档（见 05 §5.3）；`reverted` 为唯一允许终态后变更字段（false→true，见 05 §5.6） |
| memory_injection | memory | user | MODEL\|UI | `{memoryIds[], text}` |
| environment_context | system | user | MODEL(1，默认 UI 隐藏，调试可见) | `{cwd, os, shell, date, sandbox, executor_id}` |
| hook_injection | hook | user | MODEL\|UI | `{hook, event, text}` |
| system_reminder | system | user | MODEL(1) | `{text, policy}` // `each_turn` 变体已删除，lifetime 仅 `once\|until_compaction\|each_request`（见 05 §2） |
| notice | system | "" | UI | `{level, text}` |
| approval_record | system | "" | UI | `{approvalId, tool, decision, by}` |
| hook_run | hook | "" | UI | `{hook, event, exitCode, latencyMs, decision}` |
| turn_stats | system | "" | UI | `{tokens{in,out,cacheRead,reasoning}, costMicro, latencyMs, steps}` |
| skill_used | skill | "" | UI | `{skill, path}` |
| checkpoint | system | "" | UI | `{label}` |
| branch_marker | system | "" | UI | `{fromThread, atSeq}` |

### 2.2 Fragment 声明（注册表项）

```go
type Lifetime string // once|until_compaction|each_request
type Placement string // system_prefix|history_start|trigger_point|history_end|tools_field
type FragmentDef struct {
  ID string; Placement Placement; Role ModelRole
  Lifetime Lifetime; CacheClass string // stable|volatile
  TemplateVer int; UIHint string; DefaultVis Vis
  Render func(ctx FragCtx) (string, error) // 纯函数
}
type FragCtx struct {
  Thread Thread; Items []Item; Config map[string]any; Now int64
}
```

内置 Fragment ID 白名单（冻结 10 个，`Registry.Render(FragmentID)` 强类型）：`base_system, project_instructions, tool_defs, skill_catalog, environment_context, memory_injection, compaction_summary, hook_context, steering, system_reminder`。映射：`hook_context(FragmentID)→hook_injection(Item.kind)`，`compaction_summary→compaction`，`environment_context/memory_injection/steering/system_reminder` 同名。新增必须注册，否则 `ctxeng` 拒绝渲染（见 05 §2 kind×fragment 对照表）。

## 3. 不变量（必须由 `Validate` 强制）

1. `Seq>0` 且 `(thread_id,seq)` 唯一；`Seq` 提交时事务内分配（见 03 §4），调用方不得预分配。
2. `Kind↔Origin↔ModelRole` 必须符合上表（错配拒绝落库）。
3. `payload` 按 kind 的 JSON Schema 校验（`domain/item_schema.go` 内嵌）。
4. `status=in_progress` 的 Item 不得有 `supersededBy`；`supersededBy` 只能指向 `kind=compaction`。
5. `tool_call/tool_result` 配对由投影层修复，但存储层允许短暂孤儿（崩溃恢复时补）。
6. `model_role=""` 则 `vis&MODEL==0`（不发模型的不得标 MODEL）。
7. `compaction.covers` 必须 `[from,to]` 闭区间且 `to < compaction.seq`，`anchorSeq==to`。
8. 附件 blob 引用必须已存在（由 store 外键逻辑检查，domain 只做格式校验）。

```go
func ValidateItem(it Item) error
func ValidateTransition(old, new Item) error // 仅允许 in_progress→终态；终态不可变，唯一例外 compaction.payload.reverted false→true（见 §2.1/05 §5.6），由 store 层 CHECK/应用层双重守卫
func IsUserAuthored(it Item) bool // origin==user
```

## 4. 纯函数

- `SortForProjection(items)`: 按 `(anchorOrSeq, seq)` 排序，compaction 按 anchor 排。
- `CoveredBy(items, c CompactionPayload) []Item`: 返回被覆盖项。
- `EscapeFragment(s string) string`: 转义一切 `<nekomata:` → `<nekomata&#58;` 且 `</nekomata` → `</nekomata&#58;`（覆盖 `</nekomata:fragment>` 闭标签伪造闭合；大小写敏感原样匹配 + 全小写二次匹配；用户/工具/MCP 输入必经，见 05 §4 golden）。
- `WrapFragment(kind string, ver int, body string) string`: `<nekomata:fragment kind='x' v='n'>\n...\n</nekomata:fragment>`。

## 5. 序列化

- DB `payload/provider_data` 存 canonical JSON（key 排序，`encoding/json` + `sort`）。
- NMP 与 DB 同构，`vis` 以整数传输，UI 解码为标签数组。

## 6. 测试（DoD）

- 表驱动：每 kind 一个合法/非法样例；错配 origin 拒绝。
- 属性：随机 Item 序列 `Validate` + `SortForProjection` 幂等。
- Golden：`testdata/items/*.json` → `ProjectForModel` 期望（由 ctxeng 消费，此处只保证排序/转义）。


