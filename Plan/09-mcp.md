# 09 · MCP 详细设计规范

> 状态：定稿（M2）· 包：`internal/mcp/`

## 1. 选型与分层

- Go 客户端优先 `modelcontextprotocol/go-sdk`，外包 `mcp.Client` 接口（可替换/可 fake）。
- 传输：`stdio` / `streamable-http`（旧 SSE 回退）。SDK 自带内存传输作测试夹具。

## 2. 配置（mcp.json，兼容 mcpServers 导入）

```json
{"mcpServers":{
  "github":{"transport":"http","url":"https://...","headers":{"Authorization":"{{secret.github}}"},
    "enabled":true,"startup_timeout":"10s","tool_timeout":"60s",
    "tools":{"allow":["get_*"],"deny":[]}, "approval":"ask",
    "run_on":"core","scope":"global"}
}}
```
- stdio 另有 `command,args,env,cwd`；`auth: none|bearer(secret)|oauth`。
- `approval`: `ask|always_allow(单工具例外)`；`run_on: core|executor:ID(P3)`；`scope: global|project`（project 需 Trust，未信任默认不加载，见 13 Trust）。合并顺序：`Hook deny > Perm deny > MCP deny > Perm ask > MCP ask > allow`，`always_allow` 仅 perm 显式 allow 时生效，永不覆盖 deny（见 07/13）。

## 3. 生命周期

- 懒启动（首需工具时）或 `eager:true`；健康检查 + 指数退避重连（1s→60s）。
- `list_changed` → 刷新目录，只影响新 Turn（当前 Turn 快照工具集）。
- 状态机：`disabled|starting|ready|auth_required|failed`，经 `mcp/status` 广播；`mcp/restart{server}` 需 admin。
- 子进程独立进程组，Core 退出统一清理；stdio 超时杀组。

## 4. 能力映射

| 能力 | 处理 |
|---|---|
| tools | Registry `mcp__server__tool`，默认 ask，白/黑名单 glob 过滤 |
| resources | `@` 引用/按需 `resources/read`，结果当数据包装 |
| prompts | 映射斜杠命令（`/mcp.server.prompt`） |
| roots | 告知项目根（workspace root） |
| sampling | 默认 deny；开启走审批 + usage 计费 |
| elicitation | 转 `elicit/request` |
| progress/cancel | 工具卡片进度 + Interrupt 联动 |
| logging | 进 slog，不进上下文 |

- 工具名清洗：小写化非法字符→`_`，超 64 截断 + hash 后缀，保留 `wire→real` 反查。
- 超大结果：同 tool 截断+blob（见 07）。

## 5. MCP Apps（交互式 UI）

- Core 拉 `ui://` 资源（HTML+CSP）→ `mcp_app{server, htmlHash, csp}` 事件 → UI 沙箱 WebView 渲染。
- 页面内工具调用 → `mcp/appCall{server, callId, payload}` → Core 转 MCP → 结果回页面。UI 永不直连 MCP。
- `initialize.capabilities.mcpApps=false` 则回退文本结果。

## 6. OAuth（远程 MCP）

- Core 生成授权 URL → `mcp/oauth{server, authUrl, fallbackCode}` → 当前活跃 UI 在本机浏览器打开。
- 回调：自定义 scheme/应用链接回 UI → `mcp/oauthCallback{server, code, state}` → Core 换 token 存 secrets。
- 兜底 device-code：UI 显示 code，用户任意设备完成。

## 7. 安全

- MCP 视为不可信：结果必 `EscapeFragment` + `hook_context` 同等包装；annotations 仅提示。`sampling` 默认 deny 开启走审批计费；`elicitation` 转 `elicit/request`（持久化 `elicitations` 表，见 01/03）。
- 项目级需 Trust；远程改 MCP 需 admin；sampling/elicitation 显式审批。

## 8. 测试

- 内存传输 + stdio 夹具二进制；`list_changed` 只影响新 Turn；重连退避；名清洗冲突；超大截断；OAuth 伪 IdP；Apps 桥 e2e。
