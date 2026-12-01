# backend/internal/pkg/xai/

## Responsibility

xAI / Grok 上游的 **Domain Layer**：OAuth（含 SSO→Build token 转换）、模型目录与别名映射、订阅档位与配额信号解析、账单/用量探测、CLI 客户端身份伪装。

与 `antigravity` 不同，本包**不做协议转换**（Grok 上游本身兼容 OpenAI 方言），只提供账号生命周期与配额/计费语义。

## Design

**OAuth 会话存储双后端**（`oauth.go`）：`SessionStore` 支持内存 map 与 Redis（`NewRedisSessionStore(rdb)`），通过 `oauthSessionDTO` 序列化。`OAuthSession.TryConsume()` 与 `SessionStore.TryConsumeSession()` 实现**一次性消费**（防重放）；`isLocalOnly` 标记不落 Redis 的会话。端点常量全部可被 `XAI_OAUTH_*` 环境变量覆盖，但受 `oauthEndpointAllowedHosts` / `baseURLAllowedHosts` 白名单约束（`x.ai`、`*.api.x.ai`、`cli-chat-proxy.grok.com`），需 `XAI_ALLOW_UNSAFE_URL_OVERRIDES` 才放开。

**SSO → Build 转换**（`sso_device.go`）：`ConvertSSOToBuild(ctx, ssoToken, opts)` 走 device flow——取 consent token（`ssoConsentToken`）→ 轮询 `pollToken`（`interval`/`expiresIn`）→ 返回 `TokenResponse`。`SSODeviceHTTPClient` 接口 + `SSODeviceOptions` 便于测试注入；`seedSSOCookies`/`captureCookies` 维护 cookie jar 以通过 Google 侧会话校验。`SSOHTTPError{Status}` 保留状态码。

**配额信号解析**（`quota.go`）：`ParseQuotaHeaders` / `ObserveQuotaHeaders` 从响应头提取 `QuotaSnapshot`（`QuotaWindow` 按 dimension 分组），`quotaHeaderAllowlist` 限定可读头，`parseResetHeader`/`parseRetryAfter` 处理时间语义。`GrokFreeRolling24hTokenLimit = 500_000` 为免费档滚动窗口上限。

**订阅档位推导**（`subscription_tier.go`）：`MapJWTSubscriptionTier(uint64)` 与 `SubscriptionTierFromJWT(jwt)` 从 token 解档位；`CanonicalGrokPlan(monthlyLimitCents, tier, quota)` 融合三源得出规范 plan 名；`isAmbiguousGrokPaidPlan` 处理歧义；`ApplyGrok45ResponsesPlanSignal` + `IsQuotaSnapshotFresh`（`GrokQuotaSignalMaxAge = 24h`）做时效性加权。

**账单探测**（`billing.go`）：`BuildBillingURL[WithValidator]` 构造端点，`ApplyCLIBillingHeaders` 注入 CLI 身份头，`ParseBillingPayload` → `BuildBillingSummary` 聚合周/月窗口，`MergeBillingProbeResult(prev, weekly, monthly, weeklyOK, monthlyOK)` 做部分成功合并，`StampBillingSummary(status, source)` 打溯源标记。

**运行时模型映射**（`models.go`）：`atomic.Value` 存 `ModelMappingOptions` + `atomic.Uint64` 版本号，`SetRuntimeModelMappingOptions` 热更新；`RuntimeModelMappingVersion()` 被账号级缓存纳入 key，实现**设置变更免重启生效**。`grokTextResponsesModelAliases` 处理 `grok`/`grok-latest` 等别名，`DefaultTextModel = "grok-4.6"`。

**CLI 身份伪装**（`cli_identity.go`）：`cli-chat-proxy.grok.com` 要求官方 CLI 头。`CLIStableVersion = "1.0.13"`（最低可接受）、`CLIClientVersion`（实际广告版本，定义在 `billing.go`）、`CLITokenAuth = "xai-grok-cli"`、`CLIClientIdentifier = "grok-pager"`、`CLIClientMode = "interactive"`。`ResolveCLIVersion` 读 `XAI_GROK_CLI_VERSION` 并用 `golang.org/x/mod/semver` 校验，非法则回落。

## Flow

**OAuth 授权**：`DiscoveryURL` 拉 OIDC 元数据 → `BuildAuthorizationURL`（PKCE）→ `SessionStore.Set(sessionID, session)` → 回调 → `TryConsumeSession` → token 交换 → 落库。

**SSO 导入**：管理员粘贴 SSO token → `ConvertSSOToBuild` → device flow 轮询 → `TokenResponse` → 落库为 Grok 账号。

**请求期配额观测**：上游响应 → `ObserveQuotaHeaders(headers, status, source)` → `QuotaSnapshot` → `ApplyGrok45ResponsesPlanSignal` → `CanonicalGrokPlan` → 决定 plan 与限流策略。

**账单刷新**：定时任务 → `BuildBillingURL` → `ApplyCLIBillingHeaders` → 请求 → `ParseBillingPayload` → `BuildBillingSummary` → `MergeBillingProbeResult` → `StampBillingSummary` → 落库。

## Integration

- **被消费**：`internal/handler/gateway_web_search.go`、`openai_x_search.go`、`gateway_handler.go`、`admin/grok_oauth_handler.go`、`admin/account_handler.go`、`admin/grok_import_probe_handler.go`；`internal/repository/http_upstream.go`；`internal/service` 的 Grok 计费/配额/模型映射链路。
- **依赖**：`github.com/redis/go-redis/v9`（会话存储）、`golang.org/x/mod/semver`（版本校验）、标准库 `net/http`/`net/url`/`crypto`。
- **关键 API**：`NewSessionStore`/`NewRedisSessionStore`、`ConvertSSOToBuild`、`ParseQuotaHeaders`/`ObserveQuotaHeaders`、`CanonicalGrokPlan`、`SubscriptionTierFromJWT`、`BuildBillingSummary`/`MergeBillingProbeResult`、`SetRuntimeModelMappingOptions`/`RuntimeModelMappingVersion`、`ApplyCLIProxyHeaders`、`IncludeIndependentReasoningTokens`。
- **环境变量**：`XAI_OAUTH_*`、`XAI_BASE_URL`、`XAI_ALLOW_UNSAFE_URL_OVERRIDES`、`XAI_GROK_CLI_VERSION`、`XAI_GROK_UNSAFE_ALLOW_CONCURRENCY_GT_ONE`。
