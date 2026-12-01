# backend/internal/handler/

## Responsibility

HTTP Handler / Transport Layer（Gin 控制器层）。面向终端用户与 API Key 调用方的全部入口：Claude `/v1/messages` 兼容网关、OpenAI `/openai/v1/*` 网关（Responses / Chat / Images / Embeddings / Realtime WS）、Gemini `/v1beta/*` 与 Antigravity 兼容层、Grok 媒体与 Seedance 任务、认证与 OAuth 家族、用户自助（API Key / 用量 / 兑换 / 订阅 / 支付）、MCP OAuth、异步与批量图片任务。管理后台控制器在子包 `admin/`，本包只保留聚合根与网关逻辑。

## Design

- **一领域一 Handler struct + 构造函数注入**：`NewXxxHandler(...)` 显式接收 `*service.Xxx` 依赖，无包级可变状态；可选依赖用 `SetXxx()` 后置挂载（`SetNotificationEmailService`、`SetUpstreamBillingProbeService`）避免构造函数膨胀。
- **Wire 依赖注入 + 聚合根**：`wire.go` 的 `ProviderSet` 声明全部 provider，`ProvideHandlers` / `ProvideAdminHandlers` 组装 `handler.go` 中的 `Handlers` / `AdminHandlers` 结构体，路由层只依赖这两个聚合根。
- **网关双入口**：`GatewayHandler`（Claude 协议 + Gemini/Antigravity 兼容，`gateway_handler.go` 2671 行）与 `OpenAIGatewayHandler`（OpenAI 协议族，`openai_gateway_handler.go`）。平台差异通过独立文件扩展而非在主干加分支。
- **文件聚类**（按前缀）：
  - `gateway_*`：Claude 网关主干 + `gateway_helper.go`（心跳/退避）、`gateway_key_billing.go`（Key 计费信息）、`gateway_inflight_reservation.go`、`gateway_systemone.go`、`gateway_web_search.go`、`failover_loop.go`。
  - `openai_*`：`openai_gateway_handler.go`（Responses/Messages/WS）、`openai_chat_completions.go`、`openai_images.go`、`openai_embeddings.go`、`openai_live.go`、`openai_alpha_search.go`、`openai_x_search.go`、`openai_gateway_count_tokens.go`、`openai_codex_models_handler.go`、`openai_models_handler.go`、`openai_page_context.go`、`openai_cyber_allowlist.go`、`openai_stream_validation.go`、`openai_gateway_reasoning_failover.go`。
  - `gemini_*` / `grok_*` / `seedance.go`：Gemini v1beta 与 cachedContents、Grok 图片/视频、Seedance 任务，均为 `OpenAIGatewayHandler` 或 `GatewayHandler` 的方法文件。
  - `auth_*`：`auth_handler.go`（45 个方法）+ 每身份一文件（`auth_dingtalk_oauth.go`、`auth_email_oauth.go`、`auth_linuxdo_oauth.go`、`auth_oidc_oauth.go`、`auth_wechat_oauth.go`）+ `auth_oauth_pending_flow.go`（待完成注册/绑定的统一状态机）+ `auth_oauth_captcha_start.go`。
  - 自助与业务：`user_handler.go`、`api_key_handler.go`、`usage_handler.go`、`redeem_handler.go`、`subscription_handler.go`、`payment_handler.go` / `payment_webhook_handler.go`、`announcement_handler.go`、`passkey_handler.go` / `totp_handler.go`、`mcp_oauth_handler.go`、`page_handler.go`、`model_plaza_handler.go`、`available_channel_handler.go`、`channel_monitor_v2_handler.go`。
- **组合式 helper 而非继承**：`ConcurrencyHelper`（槽位获取 + SSE ping）、`UserMsgQueueHelper`（同用户消息串行化）、`imageConcurrencyLimiter`、`failover_loop.go`（换号状态机）、`gateway_inflight_reservation.go`（余额在途预留）。
- **端点规范化单一真源**：`endpoint.go` 用常量表 + `NormalizeInboundEndpoint` 把带前缀路径（`/antigravity/v1/messages`、`/backend-api/codex/responses`）折叠为 canonical endpoint，`InboundEndpointMiddleware` 写入 gin.Context key，供计费/审计/统计统一读取。
- **错误响应分层**：`errorResponse` / `handleStreamingAwareError` / `ensureForwardErrorResponse` 区分「流未开始」（可改状态码）与「流已开始」（只能写 SSE error event，见 `stream_error_event.go`）；`no_account_error.go` 把 `ErrNoAvailableAccounts` 细分为 404 model_not_found / 503。
- **命名约定**：`<domain>_handler.go`；测试同目录 `*_test.go`（`//go:build unit`），文件名即行为规格（如 `openai_gateway_ws_failover_resume_test.go`、`failover_loop_profit_veto_test.go`）。
- 本包还导出两个 gin 中间件：`OpsErrorLoggerMiddleware`（错误归因落库）、`InboundEndpointMiddleware`。

## Flow

1. `internal/server/routes` 注册路由，中间件链：`ClientRequestID` → `RequestBodyLimit` → `APIKeyAuth` → `RequireGroupAssignment` → 分组模型白名单 → `compositeTarget` → `OpsErrorLoggerMiddleware` → `InboundEndpointMiddleware`。
2. Handler 从 context 取认证主体：`middleware2.GetAPIKeyFromContext` / `GetAuthSubjectFromContext`（`server/middleware` 契约）。
3. 读请求体（`request_body_limit.go` / `request_body_read_log.go` / `request_body_parse_log.go`），用 `gjson` 提取 model、stream、max_tokens；`composite_platform.go` 为 Composite 分组解析目标平台。
4. 准入：`billingCacheService.CheckBillingEligibility` → `reserveInflightBalance`（余额模式在途预留）→ `ConcurrencyHelper.Acquire`（并发槽位，失败走 `concurrency_error_response.go`）→ 内容审核（`content_moderation_helper.go`）→ 安全审计（`security_audit_helper.go`，HTTP 与 WS turn 分别缓存/去重）。
5. 调 service 层转发（`GatewayService.Messages`、`OpenAIGatewayService.Responses` 等）；失败进入 `failover_loop.go` 的 `HandleFailoverError`，按 `FailoverContinue` / `FailoverExhausted` / `FailoverCanceled` 决定同账号重试、换号或终止。
6. 流式响应：SSE ping/心跳（`gateway_helper.go`）、`gatewayStreamHasOnlyHeartbeats` 判定空流、`stream_error_event.go` 生成协议对齐的 error event。
7. 用量落库异步化：`submitUsageRecordTask` / `submitMandatoryUsageRecordTask` → `UsageRecordWorkerPool`，在途预留句柄随 context 传递后结算。
8. 出口：`pkg/response.Success` 统一封装（管理/自助接口）或直接写上游 SSE/二进制（网关接口）。

## Integration

- **上游依赖**：`internal/service`（GatewayService、OpenAIGatewayService、BillingCacheService、ConcurrencyService、UsageService、APIKeyService、ContentModerationService、OpsService、CompositeRouteResolver、ImageTaskService、BatchImage*）、`internal/securityaudit`（Coordinator / PromptAdminHandler）、`internal/config`、`internal/domain`、`internal/pkg/{response,errors,ctxkey,logger,httputil,timezone,typesafe,claude,openai,geminicli,antigravity,xai,ip}`。
- **被消费**：`internal/server/routes/{gateway,user,auth,payment,mcp,model_plaza,common}.go` 通过 `handler.Handlers` 聚合根取用；`internal/server/router.go` 经 Wire 注入。
- **跨层契约**：与 `server/middleware` 共享 gin.Context key（APIKey、AuthSubject、UserRole、`auth_method`）；与 `handler/dto` 共享响应结构；与 `handler/admin` 通过 `AdminHandlers` 组合。
- **对外 API 面**：`/v1/messages`、`/v1/chat/completions`、`/v1/responses`、`/v1/responses/compact`、`/v1/responses/input_tokens`、`/v1/embeddings`、`/v1/images/{generations,edits,tasks}`、`/v1/videos/*`、`/v1beta/models`、`/v1beta/cachedContents`、`/api/v3/contents/generations/tasks`、`/v1internal:streamGenerateContent`。
