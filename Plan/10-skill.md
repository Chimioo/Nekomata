# 10 · Skill 详细设计规范

> 状态：定稿（M2）· 包：`internal/skill/`

## 1. 原则

严格最小标准，不新增 Skill 专用工具。发现→目录注入→Agent 用 read 自取→Core 标记 skill_used。

## 2. 发现

| 来源 | 位置 | 优先级（同名覆盖） |
|---|---|---|
| 内置 | `skill/builtin/**` (go:embed) | 低 |
| 全局 | `$NEKOMATA_HOME/skills/<name>/SKILL.md` | 中 |
| 项目 | `<root>/.nekomata/skills/<name>/SKILL.md` | 高（覆盖全局） |
| 额外根 | `skills.extra_roots`（如 `.agents/skills`） | 按配置顺序，低于项目 |

- 扫描：启动 + `fsnotify`；防抖 1s；下一 Turn 生效（当前 Turn 快照）。
- name = 目录名；SKILL.md 必含 `description`（缺失 lint 警告但仍加载）。

## 3. 解析（frontmatter 最小）

```yaml
---
name: pdf-fill        # 须==目录名，否则警告
description: Fill PDF forms...  # 必需
dependencies: [foo]   # 不校验，由 Agent 运行时处理
---
正文 Markdown...
```
- 只认三字段，其余忽略 + lint 提示；畸形 YAML → 该 skill 标记 `broken`，UI 可见，不阻塞其他。
- `lint` 规则：缺 description / name 不一致 / 未知字段 / 正文超 32k / 引用脚本缺失（警告）。

## 4. 目录注入（skill_catalog Fragment）

- 每条 `name / description / path(绝对路径)`，按 name 排序（缓存友好）。同 MCP 结果 `EscapeFragment + kind='skill_catalog'` 包装防提示注入（见 09 §7）；lint 增加注入模式检测。项目级 Skill 同受 Workspace Trust 约束（未信任不加载，见 13）。
- 预算超限：先截 description 至 80 字，再按 内置→全局→项目 顺序丢弃（项目最后丢，保留高优先级）+ `notice`。
- 正文不预注入；脚本/资源相对路径，位于 Skill 目录内。

## 5. 加载与沙箱

- Agent `read(path)` 加载正文；Core 检测 `path ∈ skillRoot` → 追加 `skill_used{skill,path}` Item（UI 标签 + 压缩 `skills_used` 来源）。
- 沙箱：Skill 根（常在工作区外）加只读额外根；脚本经 shell 执行，受审批+沙箱。
- 远程：Skill 在 Core 侧，经 `skill/*` 读写（UI 只展示目录，不直接读设备文件）。

## 6. NMP

- `skill/list{scope?}` → `[{name, scope, path, description, enabled, broken?}]`
- `skill/read{name}` → `{content}`（分页，大文件截断）
- `skill/lint{name?}` → `{warnings[]}`
- `skill/enable{name, enabled}` 需 admin（写对应 scope 配置）。

## 7. 测试

- frontmatter 矩阵；同名覆盖；排序稳定与截断；只读根越界拒绝；热加载下一 Turn 生效；skill_used 标记（含子路径）。

