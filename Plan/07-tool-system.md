# 07 · 工具系统 Tool 详细设计规范

> 状态：定稿 · 包：`internal/tool/`

## 1. Tool 接口（唯一扩展点）

```go
type Annotations struct { ReadOnly, Destructive, Idempotent, OpenWorld bool }
type ToolSpec struct {
  Name, Description string; Schema json.RawMessage; SchemaVer string; WireName string // JSON Schema(draft 2020-12)，启动校验失败则不注册+notice
  Annotations Annotations
}
type ToolEnv struct {
  Executor Executor; Workspace WorkspaceSession; Emit func(Progress)
  Perm PermEngine; Blob BlobStore; Logger *slog.Logger; ThreadID, TurnID string
}
type Tool interface {
  Spec() ToolSpec
  Call(ctx context.Context, call ToolCall, env ToolEnv) (ToolResult, error)
}
type ToolCall struct { ID, Name string; Args json.RawMessage }
type ToolResult struct {
  OK bool; Text string; Structured any; Images []ImageRef
  Blobs []string; Truncated bool; LatencyMs int64
}
```

- Registry：`Register(Tool) + RegisterMCP(namespaced) + FilterByConfig(threadCfg)`。调度谓词：`serial = Destructive||OpenWorld||needsApproval||!Idempotent`；`ReadOnly ∧ OpenWorld（如 web_fetch）→串行`；MCP 默认 ask 即 `needsApproval=true→串行`（即使 ReadOnly）；并行批按 `callIndex` 排序回填。按 Thread 有效配置过滤（如记忆关闭则不注册 memory_*）。
- 命名：MCP `mcp__<server>__<tool>`；发供应商前统一清洗：小写化、非法字符→`_`、超 64 截断+hash 后缀，保留 `wire→real` 反查表（与 09 §4 同规则，冻结）。

## 2. 内置工具（克制 8+2，参数 schema 精确）

### read(path, offset?, limit?, as?)
- 读文件/目录（目录返回条目表，默认 200 条分页）。`as=skill` 内部标记 skill_used（见 skill 文档）。
- 路径经 WorkspaceSession 规范化；逃逸返回 `ErrScope`（NMP `scope(-32002)` + UI 提示，不透路径细节给模型，见 13 §5）。
- 大文件分页；二进制返回 `[binary <mime> <size>]` + blob。

### edit(path, oldString, newString, replaceAll?)
- 精确补丁：oldString 唯一匹配（多匹配失败，除非 replaceAll=true）；原子写（临时文件+rename）；返回 unified diff 预览（审批用）。
- 冲突：文件 mtime 变化 → `conflict` 错误，不覆盖。

### write(path, content, createDirs?)
- 新建/整覆盖；已存在需 `overwrite=true` 显式；目录自动建（受 workspace 约束）。

### shell(command, cwd?, timeout?(秒，有效超时见 06 §4 effectiveTimeout), env?)
- 沙箱内执行（见 13/14）；流式 stdout/stderr（Emit）；超时杀进程组；输出上限 64KB 直传+blob。
- 禁止交互式（无 tty，P3 才可选 tty）；`command` 原样记审批摘要。

### grep(pattern, path?, include?, literal?, caseSensitive?)
- 无 rg 时 Go 内置（filepath.Walk + regexp）；有 rg 且 local executor 则优先 rg（`--json` 解析，超时 15s）。

### glob(pattern, root?)
- `doublestar` 语义；结果排序稳定；上限 1000 条（超限截断+提示）。

### web_fetch(url, maxBytes?, as?)
- GET → html 转 Markdown（`strip scripts`）；上限 512KB；重定向 ≤5；超时 20s；禁内网 IP（SSRF 防护：解析后若为 loopback/私网拒绝，除非 `allowPrivate=true` 且 admin）。

### ask_user(question, options?)
- 走 `elicit/request`，挂起等 `elicit/respond`；超时不失败（挂起），由无人值守策略定。

### memory_write / memory_search / thread_search（条件注册）
- 仅 `memory.enabled && scope.read/write` 时注册；签名见记忆文档。

## 3. 结果处理

- 文本超限：`head 16KB + "\n…[truncated N bytes → blob:sha256]…\n" + tail 16KB`，全量写 blob，`truncated=true`。
- 图片：`images[{blob, mime, w,h}]`，无视觉模型时投影层转占位。
- 错误：`Call` 返回 error → 统一转 `ToolResult{OK:false, Text: errText}`（fail_open 类工具除外），绝不抛 panic 出包边界。

## 4. 大目录延迟加载（P2 预留）

- 工具总数 token 超 `tool_budget=12k` → 仅发 `name+description` + `tool_search(query)` 工具；按需 `tool_expand(name)` 取 schema。P1 先实现阈值检测 + notice，P2 全量。

## 5. 安全

- annotations 仅提示，不作信任依据；MCP 工具默认 ask（ask 即串行，见 §1）。合并顺序：`Hook deny > Perm deny > MCP deny > Perm ask > MCP ask > allow`，`always_allow` 仅 perm 显式 allow 时生效，永不覆盖 deny（见 09/13）。Skill 目录注入同 MCP 结果 `EscapeFragment+kind=skill_catalog` 包装（见 10）。
- 所有路径/命令记审计；`edit/write/shell` 必经 perm（见 13）。

## 6. 测试

- 路径逃逸矩阵：`..`、 symlink、硬链接、`/proc/self/root`、Unicode NFC/NFD、Windows 大小写/短文件名（8.3）。
- edit 冲突、大输出 blob、超时杀组、MCP 名清洗冲突。


