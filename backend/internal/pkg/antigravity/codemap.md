# backend/internal/pkg/antigravity/

## Responsibility

Google **Antigravity / Cloud Code Assist** 上游的完整 **Upstream Adapter**：OAuth 授权、账号开通（onboard）、模型与配额查询、以及 **Claude Messages ↔ Gemini v1internal 双向协议转换**（含流式）。

它是本仓库中唯一同时承担「HTTP Client」与「Protocol Transformer」两个角色的 pkg，因为 Antigravity 上游只讲 Gemini 方言，而客户端讲 Anthropic 方言。

## Design

**分层**：

| 层 | 文件 | 职责 |
|---|---|---|
| Transport / Client | `client.go` | `Client` 结构 + 全部 REST 调用（ExchangeCode/RefreshToken/GetUserInfo/LoadCodeAssist/OnboardUser/FetchAvailableModels/SetUserSettings/FetchUserInfo/RetrieveUserQuotaSummary） |
| Wire types | `claude_types.go`、`gemini_types.go` | Anthropic 侧与 Gemini 侧类型定义（`ClaudeRequest`/`ClaudeResponse`/`ClaudeUsage`；`V1InternalRequest`/`GeminiContent`/`GeminiPart`/`GeminiFunctionDecl`） |
| Request transform | `request_transformer.go` | `TransformClaudeToGemini[WithOptions]` |
| Response transform | `response_transformer.go` | `TransformGeminiToClaude` + `NonStreamingProcessor` |
| Stream transform | `stream_transformer.go` | `StreamingProcessor`（逐行 SSE 状态机） |
| Schema 清洗 | `schema_cleaner.go` | `CleanJSONSchema` / `DeepCleanUndefined` |
| OAuth / UA | `oauth.go` | 端点常量、`BuildUserAgent`、可注入的 `UserAgentVersionResolver` |
| 配额摘要 | `quota_summary.go` | `RetrieveUserQuotaSummary[FromURL]` |

**Processor 模式**：非流式与流式各有一个有状态 processor（`NewNonStreamingProcessor` / `NewStreamingProcessor`），内部维护 `BlockType`（text / thinking / tool_use）当前块、`flushText`/`flushThinking` 边界、grounding 累积。流式额外提供 `UsageMapHook` 回调，让上层在 usage 落库前改写字段。

**多端点故障转移**：`BaseURLs = [prod, daily]`，`ForwardBaseURLs()` 返回 daily 优先的转发顺序；`shouldFallbackToNextURL(err, statusCode)` 与 `IsConnectionError` 决定是否切换；`URLAvailabilityTTL = 5min` 记录不可用 URL 的恢复窗口。`FetchAvailableModels` 有独立 HTTP client 与 `checkFetchAvailableModelsRedirect` 白名单重定向校验（防 SSRF）。

**Schema 清洗**（`schema_cleaner.go`）：Gemini 的 function declaration schema 是 OpenAPI 子集，需 `$ref` 内联（`flattenRefs` + `extractDefs`）、`allOf` 合并（`mergeAllOf`）、约束迁移（`migrateConstraints`）、union 择优（`extractBestSchemaFromUnion` + `scoreSchemaOption`）、剔除 undefined。这是工具调用能否成功的关键路径。

**身份提示词注入**：`TransformOptions{EnableIdentityPatch, IdentityPatch, EnableMCPXML}`，默认全开。`modelInfoMap` 按模型前缀（最长匹配）决定是否注入 `antigravityIdentity` 身份防护提示词，避免上游识别为第三方客户端。

**Token 预算协调**：`MaxTokensBudgetPadding = 1000`、`Gemini25FlashThinkingBudgetLimit = 24576`、`ensureMaxTokensGreaterThanBudget` 保证 `max_tokens > thinking budget`，否则上游报错。

## Flow

**授权链**：`ExchangeCode` → `TokenResponse` → `GetUserInfo` → `LoadCodeAssist`（取 tier / `GetAvailableCredits`）→ 若未开通 `OnboardUser`（轮询直到 `extractProjectIDFromOnboardResponse` 拿到 projectID）→ `SetUserSettings` → 落库。

**请求**：Anthropic body → `ClaudeRequest` → `TransformClaudeToGeminiWithOptions(req, projectID, mappedModel, opts)` → `V1InternalRequest` JSON → `NewAPIRequest(ctx, action, accessToken, body)` → 上游。

**非流式响应**：上游 JSON → `GeminiResponse` → `NewNonStreamingProcessor().Process(resp, responseID, model)` → `ClaudeResponse`（含 `ClaudeUsage`）；`MALFORMED_FUNCTION_CALL` 映射为 `ErrMalformedFunctionCall`。

**流式**：上游 SSE line → `StreamingProcessor.ProcessLine(line)` → 0..n 条 Anthropic SSE 字节 → 写客户端；`Finish()` 返回收尾事件与最终 usage；`MessageStartSent()`/`HasContent()` 供上层判断是否需要补空响应。

## Integration

- **被消费**：`internal/handler/gateway_handler.go`、`gemini_v1beta_handler.go`、`admin/account_handler.go`；`internal/service/antigravity_oauth_service.go`、`antigravity_credits_overages.go`、`antigravity_privacy_service.go`、`antigravity_gemini_thinking_variant.go`、`gateway_request.go`、`setting_parse.go`、`setting_update.go`、`gemini_session_integration.go`。
- **依赖**：`internal/pkg/infraerrors`（结构化错误码）、`internal/pkg/proxyutil`（代理）、标准库 `net/http`/`encoding/json`。
- **关键 API**：`NewClient`、`TransformClaudeToGeminiWithOptions`、`TransformGeminiToClaude`、`NewStreamingProcessor`、`CleanJSONSchema`、`BuildUserAgent`/`SetUserAgentVersionResolver`、`TierIDToPlanType`/`IsPaidPlanType`、`RetrieveUserQuotaSummary`。
- **配置注入**：`ANTIGRAVITY_OAUTH_CLIENT_SECRET`、`ANTIGRAVITY_USER_AGENT_VERSION` 环境变量；`DefaultUserAgentVersion = "2.23.0"`。
