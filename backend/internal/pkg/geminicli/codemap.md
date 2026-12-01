# backend/internal/pkg/geminicli/

## Responsibility

Google **Gemini CLI / Code Assist / AI Studio** 渠道的 **Domain Constants + OAuth Helper + Wire Types** 包。职责：

1. 端点、scope、内置 OAuth client 凭证常量。
2. OAuth 授权码 + PKCE 会话管理（内存 store + TTL 清理），支持 `code_assist` 与 `ai_studio` 两种 OAuth 类型。
3. Code Assist 的 wire types（`LoadCodeAssist` / `OnboardUser` / `TokenResponse`）。
4. 模型目录（含 legacy Google One 白名单）与日志脱敏工具。
5. Google Drive 存储配额查询（`DriveClient`）。

**不含**协议转换与转发逻辑——那是 `antigravity` 包的职责；本包只服务 Gemini CLI 原生渠道。

## Design

**OAuth 双类型抽象**（`oauth.go`）：`OAuthConfig{ClientID, ClientSecret, Scopes}` + `EffectiveOAuthConfig(cfg, oauthType)` 按类型解析最终配置（`code_assist` 用内置 Gemini CLI client，`ai_studio` 用 AI Studio scope）。`OAuthSession` 携带 `State`/`CodeVerifier`/`ProxyURL`/`RedirectURI`/`ProjectID`/`TierID`/`OAuthType`/`CreatedAt`——`TierID` 是**用户选择的兜底档位**，服务端优先用自动探测结果，探测失败才回落。

**SessionStore**：`sync.RWMutex` + `map[string]*OAuthSession` + `stopCh`，`NewSessionStore()` 启动 `cleanup()` goroutine 按 `SessionTTL = 30min` 回收。`Stop()` 显式关闭。

**PKCE 工具集**：`GenerateRandomBytes` / `GenerateState` / `GenerateSessionID` / `GenerateCodeVerifier` / `GenerateCodeChallenge`（S256）+ `base64URLEncode`，与 `openai`/`xai` 包同构，便于统一调用。

**Scope 安全校验**：`hasRestrictedScope(scope)` 在 `EffectiveOAuthConfig` 中拦截受限 scope，避免用内置 client 申请 Google 不允许的权限。

**凭证来源**：`GeminiCLIOAuthClientID`/`Secret` 为公开内置值；secret 可被 `GEMINI_CLI_OAUTH_CLIENT_SECRET` 环境变量覆盖（`GeminiCLIOAuthClientSecretEnv`）。

**模型目录分层**：

- `DefaultModels`：当前 Gemini 3.x/4.x 全量（含 image 变体），供管理端「测试账号」流程选择。
- `GoogleOneModels`：legacy 保守集合（2.5/2.0），注释明确说明新订阅模型已改由 Antigravity OAuth 提供。
- `GoogleOneModelMapping()`：**每次返回新 map**，防止调用方污染包级目录。

**DriveClient 接口 + 私有实现**（`drive_client.go`）：`DriveClient` 接口 + `driveClient` 结构，`NewDriveClient()` 返回接口。`GetStorageQuota` 走 `httpclient.GetClient(httpclient.Options{ProxyURL, Timeout: 10s})`，带指数退避重试（`sleepWithContext` 支持 ctx 取消）。

**日志脱敏**（`sanitize.go`）：`SanitizeBodyForLogs` 先 `truncateBase64InMessage`（把 >50 字符的 base64 串折叠）再按 `maxLogBodyLen = 2048` 截断，防止图片/音频 base64 撑爆日志。

## Flow

**OAuth 授权**：`EffectiveOAuthConfig(cfg, oauthType)` → `GenerateState` + `GenerateCodeVerifier` → `BuildAuthorizationURL(cfg, state, challenge, redirectURI, projectID, oauthType)` → `SessionStore.Set(sessionID, session)` → 用户授权 → 回调 code → `SessionStore.Get` 取 verifier → token 交换（在 `repository/gemini_oauth_client.go`）→ 落库。

**Code Assist 开通**：`LoadCodeAssistRequest` → `LoadCodeAssistResponse.GetTier()` → 未开通则 `OnboardUserRequest` → `OnboardUserResponse` → `OnboardUserResultData` 取 projectID。

**配额查询**：`NewDriveClient().GetStorageQuota(ctx, accessToken, proxyURL)` → `DriveStorageInfo{Limit, Usage}`。

## Integration

- **被消费**：`internal/handler/gateway_handler.go`、`admin/account_handler.go`；`internal/repository/geminicli_codeassist_client.go`、`gemini_drive_client.go`、`gemini_oauth_client.go`；`internal/service/geminicli_codeassist.go`、`gemini_oauth.go`、`gemini_messages_compat_service.go`、`gemini_models_endpoints.go`、`gemini_cached_content.go`、`batch_image_provider_gemini.go`。
- **依赖**：`internal/pkg/errors`（`infraerrors`）、`internal/pkg/httpclient`（代理 client）、标准库 `crypto/sha256`/`net/url`/`sync`。
- **关键 API**：`NewSessionStore`、`EffectiveOAuthConfig`、`BuildAuthorizationURL`、`GenerateCodeChallenge`、`NewDriveClient`、`GoogleOneModelMapping`、`SanitizeBodyForLogs`、`DefaultModels`/`DefaultModelIDs`。
- **常量契约**：`GeminiCliBaseURL = "https://cloudcode-pa.googleapis.com"`、`AIStudioBaseURL = "https://generativelanguage.googleapis.com"`、`GeminiCLIRedirectURI = "https://codeassist.google.com/authcode"`、`GeminiCLIUserAgent = "GeminiCLI/0.1.5 (Windows; AMD64)"`、`DefaultTestModel = "gemini-3.5-flash"`。
- **环境变量**：`GEMINI_CLI_OAUTH_CLIENT_SECRET`。
