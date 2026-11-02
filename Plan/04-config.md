# 04 · 配置 Config 详细设计规范

> 状态：定稿 · 包：`internal/config/`

## 1. 分层模型

优先级（低→高）：`内置默认 < 全局 < 项目 < 会话(threads.overrides) < 单轮(turn/start params.overrides)`。

合并语义：
- 标量：后者覆盖。
- map：深合并。
- list：默认替换；追加语法为同级 `*_append` 键（如 `allow_append=[...]`）或 `permissions.append=true`（仅 `allow/ask/deny` 与 `extra_roots` 支持追加，TOML bare key 禁止 `+` 前缀）。
- 权限三列表：跨层追加（求值优先级仍 `deny>ask>allow`，追加≠求值优先，见 13）。`threads.overrides/turn/start.overrides` JSON 层追加语义同（`allow_append` 数组）。会话/单轮 overrides 只允许收紧（`deny>ask>allow` 只能降级），禁止放宽 Trust 未授予以来的 allow；`executor_id` 禁止经 overrides 直改，只能经 `config/write{scope:project}`（见 14 §5），`config/schema` 校验拒绝越权 + 否定测试。

## 2. 文件位置

| 层 | 路径 | 格式 |
|---|---|---|
| 内置 | `config/defaults.go`（编译进） | Go struct |
| 全局 | `$NEKOMATA_HOME/config.toml` | TOML |
| 项目 | `<root>/.nekomata/config.toml` 或 `<root>/AGENTS.md`（指令类） | TOML + Markdown |
| 会话 | `threads.overrides` JSON | JSON |
| 单轮 | `turn/start.overrides` | JSON |

另：`$NEKOMATA_HOME/mcp.json`、`mcp.json`(项目)、`$NEKOMATA_HOME/prompts/*.tmpl` 覆盖、`skills/ hooks/` 目录。

## 3. 完整配置结构（Go 源，TOML tag 即文档）

```go
type Config struct {
  Version int `toml:"version"`
  Providers map[string]ProviderCfg `toml:"providers"`
  Profiles map[string]ProfileRef `toml:"profiles"`
  MCP MCPGlobal `toml:"mcp"`
  Skills SkillCfg `toml:"skills"`
  Hooks []HookCfg `toml:"hooks"`
  Memory MemoryCfg `toml:"memory"`
  Permissions PermCfg `toml:"permissions"`
  Sandbox SandboxCfg `toml:"sandbox"`
  Context ContextCfg `toml:"context"`     // 压缩阈值/保留/预算
  Server ServerCfg `toml:"server"`         // 监听/relay/TLS
  Privacy PrivacyCfg `toml:"privacy"`     // 检查器保留/TTL
}
type ProviderCfg struct {
  APIType, BaseURL string; Auth AuthCfg
  Headers map[string]string; Query map[string]string
  BodyMerge map[string]any; BodyOps []JSONPatchOp
  Compat CompatCfg; Caps *ModelCaps; Network NetCfg
  Models map[string]ModelOverride
}
```

关键字段默认值（内置）：
- `context.compact_threshold=0.8, reserve_output=4096, keep_turns=1, keep_frac_max=0.2, l1_archive_bytes=8192, window_tokens(按 model 查表，见 05 §5.1, 08 Caps 优先), compaction_model='cheap', template_ver=1, system_prefix_budget_tokens=8000, cache_tail_n=2`
- `memory.enabled=true, memory.scopes{session,project,global}{read:bool, write_mode:auto|review|off}(global 默认 review), inject_budget_tokens=1500, top_k=5(≤20), archived_after_days, min_use_count`（`write_mode=off` 蕴含 `write=false`，`config/schema` 校验互斥；`inherit` 链 `threads.memory_mode→projects.memory_mode→memory.enabled` 见 12 §2 真值表）
- `permissions.mode=ask, unattended=wait`
- `sandbox.mode=workspace-write`
- `server.listen="127.0.0.1:7788", tls=false, relay=""`
- `privacy.retain_requests=20, ttl_days=7`

## 4. Secrets（密钥）

- 配置内只存 `secret://name` 引用（范式 `secret://{name}`）；真值后端按平台探测：桌面 OS Keyring → Android Keystore（由 UI 代管，见下） → 加密文件（`secrets.age`，Argon2id 派生，0600）兜底。Android 独立进程方案下 Core 无法直调 Java Keystore：采用 UI 代管模式——启动时 UI 经 loopback+一次性 token 下发 secret（仅内存、永不落盘、重启重下发），Core 侧仅持内存 + age 文件兜底；M5 真机 spike 验证（见 16 §3）。`AuthCfg{secret_ref, header, scheme}`；展开白名单仅 `headers/query/auth`（`body_merge/body_ops` 默认不展开，需显式 allowlist）；`provider/setSecret` 只写，`config/read` 原样不展开。
- `provider/setSecret{name,value}` 只写；`config/read` 返回时 `secret://` 原样，不展开；`provider/test` 渲染脱敏（`***后4`）。
- 模板变量：`{{secret.NAME}} {{env.NAME}} {{thread.id}} {{uuid}} {{now}}`，在 provider headers/auth 处展开。

## 5. Workspace Trust

- 指纹 = `sorted(相对路径+0x00+sha256内容)` 覆盖 `config.toml+mcp.json+hooks/*+skills/*+AGENTS.md`（遍历排序、含文件名、解引用 symlink 后哈希；文件 mode/exec 位变更不触发重确认，内容变更必触发，P2 可选增强）。首次打开 → `approval/request{kind:trust}` 且强制 `scope=admin` 先于广播校验（防非 admin 抢答绕过）。信任存 `trust(project_id,fingerprint,decided_by,at)` 表；未信任只读降级优先于会话 `PermMode`（取最严 `max(readonly,mode)`）+ `notice` 横幅。
- 指纹变化 → 重新确认；远程确认需 `admin`。
- 未信任项目：不加载项目 Hook/MCP/skill-extra-roots，`fs` 限制为只读，横幅 `notice`。

## 6. 热加载

- `fsnotify` 监听全局/项目文件；防抖 500ms；仅 Turn 边界生效（`ConfigService.Watch()->chan Version` 主动推，agent/ctxeng 订阅；`Version` 内存+文件头持久，重启丢失则全量重载）。非法 TOML 由 watcher 回调让 agent 记 `notice`（config 不直接依赖 store 写 Item）。
- 非法 TOML：保留旧配置 + `notice{level:error, text:定位行列}`，不崩溃。

## 7. NMP 映射

- `config/read{scope, project_id?, thread_id?, keys?}` → 返回合并后视图 + `version`（全局 version 递增）。
- `config/write{scope, patch, actorNote}` → 校验（schema + 受保护字段）→ 写文件（全局/项目）或 `threads.overrides`（会话）→ 广播 `thread/updated`。
- `config/schema{}` 返回 JSON Schema（由 `invopop/jsonschema` 生成）。

## 8. 校验规则

- provider `body_merge.messages|input|tools|stream|model` 受保护，无 `unsafe_override=true+admin+审计` 拒绝（加载校验；`provider/test` 干跑渲染脱敏预览；`HookCfg/McpCfg/MemoryCfg` 全 struct 含 `toml:` tag，TOML 行号经 Decoder 保留，错误 `path:line:col+key→invalid_config`）；
- hook `command` 不得为空；mcp `url/command` 二选一；memory `top_k<=20`。
- 错误定位：`path:line:col + key`，映射 NMP `invalid_config`。

## 9. 测试

- 表驱动合并：5 层叠加 golden（含权限追加、list 替换/追加）。
- Trust：指纹变化重确认；未信任不加载。
- 热加载：改文件→下 Turn 生效；非法文件不丢旧配置。



