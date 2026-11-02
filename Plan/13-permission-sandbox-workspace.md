# 13 · 权限 / 沙箱 / 工作区详细设计规范

> 状态：定稿（M1）· 包：`internal/perm/`, `internal/sandbox/`, `internal/exec/`（WorkspaceSession）

## 1. WorkspaceSession（会话级根约束）

```go
type WorkspaceSession struct {
  Roots []string      // 可读写根（项目根 + 线程 cwd）
  ReadOnlyRoots []string // skills/临时/系统提示等
  DenyList []string   // ~/.ssh/**, .git/, 凭据目录, Keystore（修正笔误 ~.ssh）
}
func Resolve(p string) (string, error) // 父目录存在前缀解析 + open 后 fstat 复核：Abs→父目录 EvalSymlinks（新文件回退父目录）→大小写归一(Win NFC)→前缀检查→deny 检查→openat2(RESOLVE_BENEATH)/GetFinalPathNameByHandle 打开后复核；禁止 `:` 写（除盘符 ADS），`/proc/self/root` 拒绝；硬链接改为“拒绝跨根创建 + 已存在文件 open 后 fstat 校验”，删除 dev+ino 全盘判等（防 TOCTOU）
```

- 规范化必须处理：`..`、symlink、硬链接（同 dev+ino 判等）、`/proc/self/root`、Unicode NFC/NFD、Windows 大小写/短文件名/ADS(`:zone`)。
- 逃逸一律 `ErrScope`，记审计 + UI 明确提示（不透路径细节给模型，只说“越界被拒”）。

## 2. 双正交维度（表面逻辑跨平台一致，硬性）

| 维度 | 取值与语义（所有平台逐字一致） |
|---|---|
| 审批策略 perm mode | readonly(写/执行全拒) · ask(默认，白名单外问) · auto-edit(工作区内编辑自动，命令问) · auto(沙箱内全自动，越界问) · yolo(不问，需显式开启+二次确认) |
| 沙箱策略 sandbox | read-only · workspace-write · full-access |

- 决策面一致（deny>ask>allow、多层追加、Trust），执行面允许 ask 升级：`auto + none → 强制降为 ask + 警告横幅`，`net:deny + none → 阻断联网工具而非放行`（能力降级矩阵，见下）。平台差异仅 capability 层（`landlock|seatbelt|none`）。
- 能力降级矩阵：`sandbox=full-access + none → 视为 workspace-write + ask`；`net:deny` 在 none 上由 perm 阻断联网工具；`doctor` 断言同脚本三能力按矩阵一致（非“完全一致”，修正 17 用例）。

## 3. 沙箱后端

| 平台 | 方案 |
|---|---|
| Linux | landlock(go-landlock)+可选 seccomp；`sandbox-exec --` re-exec 子进程先设规则再 exec（Landlock 不可逆） |
| macOS | seatbelt profile（allowlist roots，只读 + 写根） |
| Windows P1 | 审批+路径守卫，建议 WSL；P2 受限令牌/Job Object；capability 标 none + UI 显著提示 |
| Android | 探测 Landlock ABI；无则路径守卫+shell 一律审批；应用沙箱本身隔离他 App |

- 规则生成：roots→RW，readOnly→R，余→拒；默认禁网（`net:deny`），按需 `allowNet(domains)`（MCP/模型直连由 Core 侧发，不在沙箱内）。
- 能力上报 + `doctor` 自检（见 15/16）。

## 4. 权限引擎

```go
type Rule struct { Allow, Ask, Deny []string } // 模式如 'read','shell(git status*)','edit(**/go.mod)'
func Decide(tool, input string /*必须为 Hook 改写后最终输入，见 06 §3*/, rules []Rule, mode string, sandbox SandboxState) Decision // Hook 只能降级不能升级：`Hook allow ≤ Perm ask` 上限，高危（rm/edit 外网/sampling）禁止 Hook auto-allow（需 admin+审计）
// Decision{allow|deny|ask, reason, risk, diffPreview?}
```

- 匹配：`tool` 精确 + `tool(args子串 glob)` + `path glob(doublestar)`；deny > ask > allow；多层追加。
- 白名单写入项目配置需 Trust（未信任默认不加载 project-MCP/Hook/Skill/白名单，见 09/10/11）；UI 可管理/撤销。`exec` 无头默认 `unattended=deny-all`（显式 `--unattended=wait --timeout` 才等，`wait` 必须配 `approval_timeout` 默认 5min 超时转 deny+非零退出；此条仅适用于 tool-approval，`elicit/ask_user` 走 ∞挂起不自动过期，见 01 §5/06 §3）；“在线 = 有活跃 NMP 订阅者响应 approval/request”+心跳超时判定。
- 审批请求载荷：`{tool, summary(≤200字), argsRedacted, diffPreview(≤4k), risk(low|med|high)}` 经 `approval/request` 广播，先答先得；无人在线按 `unattended: wait|deny-readonly|deny-all`（默认 wait）+ `notification` 转发（P3 推送）。

TOML（以此为准）：
```toml
[permissions]
mode='ask'; unattended='wait'
allow=['read','shell(git status*)','shell(go test*)','mcp__github__get_*']
ask=['shell(git push*)','edit(**/go.mod)']
deny=['shell(rm -rf /*)','read(~/.ssh/**)']
```

## 5. 错误与事件

- 拒绝：tool_result error + `approval_record{denied}` + UI 横幅；越界：`notice{越界}`。
- 所有决策记审计日志（who/what/when/decision）。

## 6. 测试

- 规则矩阵 golden（含 `yolo` 仍走 Decide+审计、`unattended` 定时器、`deny-readonly=读工具 allow/写执行 deny` 分类表）；逃逸矩阵（07 联合）；三能力按降级矩阵一致（修正“完全一致”）；Trust 变更重确认；审计统一追加 JSONL（见 15）。

