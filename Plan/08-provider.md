# 08 · Provider 层详细设计规范

> 状态：定稿 · 包：`internal/provider/`

## 1. 抽象

```go
type ModelCaps struct {
  Context, MaxOutput int
  Vision, ToolUse, Reasoning, Cache bool
  StrictAlternation bool // 需 user/assistant 严格交替
}
type StreamEvent struct {
  Kind string // text_delta|reasoning_delta|tool_call_start|tool_args_delta|tool_call_done|usage|done|error
  SeqInTurn int64; CallID string // 多 tool_call 多路复用关联键，必填
  Text, Reasoning string; ToolCall *ToolCallFrag; Usage *Usage; Err *ProviderErr
} // 契约：usage→done 有序，error 为终态不再发 done；半截 JSON 拼接失败转 tool_call_done{parseError} 走 06 §3 路径（不作 provider 错误）
type Provider interface {
  Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error)
  Capabilities(model string) ModelCaps
  Family() string // anthropic|openai|gemini|deepseek-compat（ctxeng 剥离 reasoning 用，见 05 §3）
}
type ProviderErr struct {
  Kind string // auth|rate_limited|context_overflow|overloaded|invalid_request|network|server_5xx|content_filter // server_5xx 含 5xx（network 含连接/超时/DNS），Status 补充 HTTP 码
  RetryAfterMs *int64; Status int; Message string
}
```

- 适配器：`openai-chat, openai-responses, anthropic, gemini, compat`。compat 覆盖 DeepSeek/LMStudio/llama.cpp 等。
- 统一流：各家 SSE/事件逐块翻译；`tool_args_delta` 累积为完整 JSON 后才发 `tool_call_done`（半截 JSON 容忍拼接）。

## 2. 请求定制（叠加顺序，后者覆盖前者）

`适配器生成 → provider → model → profile → 会话 → 单轮`

| 项 | 说明与校验 |
|---|---|
| base_url/api_type/auth | auth `{header, scheme, secret:secret://}`；header 名白名单正则 `^[A-Za-z0-9-]+$` |
| headers/query | headers 值支持模板 `{{secret/env/thread/uuid/now}}`；query 附加（如 Azure api-version） |
| body_merge | JSON Merge Patch RFC7396；`null`=删除；受保护字段默认拒绝 |
| body_ops | JSON Patch RFC6902（test/remove/replace/move）；顺序执行于 body_merge 之后 |
| compat | `max_tokens_field, supports_developer_role, tool_choice, merge_consecutive_user, system_as_user, reasoning_field, parallel_tool_calls(false→单轮单 tool_call，多余排队下 step), strip_unknown_params` // `parallel=false` 语义冻结；`StrictAlternation→tool_result 包 user + system_as_user 降级` 经 golden；`Caps` 按 (providerID,model) 缓存 |
| caps | 覆盖窗口/输出/视觉/推理/缓存 |
| network | proxy/timeouts(connect/firstToken/total)/tls/retry(fallback 链)/Retry-After 遵守 |

受保护字段：`messages,input,tools,stream,model`。`body_merge` 碰它们需 `unsafe_override=true`（UI 红字警告 + 需 admin + 记审计）。

TOML 示例见架构 §8.3（以此为准，不另增字段）。

## 3. reasoning 跨模型

- `reasoning` Item 的 `provider_data={providerFamily, signature|encrypted}` 只回放给同族；切换模型自动剥离（ctxeng 执行，provider 声明 `Family()`）。
- 族划分：`anthropic|openai|gemini|deepseek-compat`。

## 4. 重试/回退/超时

- 重试：指数退避 500ms*2^n + 抖动 ≤3 次；`Retry-After` 优先；统一表（与 06 §6 同表，删除重复定义）：`rate_limited≤3+Retry-After / network|server_5xx≤3+fallback / overloaded→fallback 下一模型 1 次 / context_overflow→压缩后 1 次 / auth|invalid|filter 0 次`。
- fallback：`network.fallback=[modelB, modelC]`，按序试（每次记 usage `fallback:true`）。
- 超时：connect 10s / 首 token 60s / 总 600s（可配），超时转 `network` 错误。

## 5. 请求检查器与记账

- 每次请求存脱敏快照：`{thread_id, turn_id, provider, model, req_hash, redacted_req, redacted_resp_head, usage, latency_ms, fallback_trail}`，保留 `privacy.retain_requests` 条 + `privacy.ttl_days`（统一键 `privacy.{retain_requests,ttl_days,inspect_enabled}`，见 15；`redactedReq` 禁含 secret，见 04 §4）。
- usage 行：`in/out/cache_read/cache_write/reasoning/cost_micro/latency_ms`；成本按模型价表（`provider/pricing.toml` 可配，未知记 0 并标 `unpriced:true`）。
- 脱敏：统一 `obs.Redact` 唯一实现（头名大小写不敏感 + `key/token/secret/passwd/auth` 子串 + PEM 块 + 高熵 token 正则 + 已知 secret 值 Aho），覆盖 `headers/query/url/body(messages/tool args/results)/hook context`。

## 6. 接口与测试

```go
type Hub interface { Get(providerID, model string) (Provider, error); List() []Info }
```

- cassette 契约：分片边界/半截 tool args/畸形 JSON/429+Retry-After/overflow/5xx；body_merge 叠加/golden；header 模板；compat 开关矩阵。
- `-tags live` 真实冒烟（手动，不进 CI）。
