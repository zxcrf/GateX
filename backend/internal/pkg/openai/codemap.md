# backend/internal/pkg/openai/

## Responsibility

OpenAI / Codex 生态的 **Domain Constants + Client Identity Verification + OAuth PKCE Helper** 包。三块职责：

1. **模型目录与提示词资产**：`DefaultModels`、模型别名规范化、按模型选择 Codex base instructions（`go:embed` 的 `.txt`）。
2. **客户端身份识别与门禁**：判定请求是否来自官方 Codex 客户端（UA + originator 双因子），并提供管理员白名单/黑名单扩展点与「引擎指纹」兜底校验。
3. **OAuth 授权码 + PKCE 流程**：会话存储、URL 构造、token 交换/刷新、ID token 解析。

不含 HTTP 转发逻辑，属于被 service/handler 调用的**纯工具层**。

## Design

**双因子身份模型**（`request.go`）：`originator` header 可伪造，UA 可伪造，故要求两者同时命中。

- `codexOfficialClientUAPrefixes`：`codex_cli_rs/`、`codex-tui/`、`codex_vscode/`、`codex_vscode_copilot/`、`codex_app/`、`codex_chatgpt_desktop/`、`codex_atlas/`、`codex_exec/`、`codex_sdk_ts/`。
- `codexOfficialClientFamilyPrefix = "codex "`（**保留尾随空格**，防止 TrimSpace 后退化成裸 `codex` 而放行任意含 codex 的串）。
- `codexOfficialClientOriginators`：精确字面量集合，拒绝 `evil-codex_` 类前缀伪造。
- 归一化统一走 `normalizeCodexClientHeader`（小写 + trim），但 family prefix 例外。

**白名单扩展**（`allowed_client.go`）：`AllowedClientEntry{Originator, UAContains, SkipEngineFingerprint}`。`UAContains` 为**必填**——列表为空或含空白 marker 即整体安全失败，避免退化为单因子放行。`IsWhitelistable()` 供管理端写入前校验，防止存入静默失效规则。黑名单为 OR 宽 deny，允许 originator-only。

**引擎指纹兜底**（`engine_fingerprint_signal.go`）：`EngineFingerprintSignal{Type, Match, Required}`，三种类型 `header_exact` / `header_prefix` / `body_path`（body 用 `gjson` 取路径）。求值规则：**勾选项之间 AND，同一项内变体 OR**；无任何 Required 时返回 true。默认种子只勾 `x-codex-` 前缀（实测真 Codex 约 98.8% 带 `x-codex-window-id`）。

**模型感知提示词**（`constants.go`）：`CodexBaseInstructionsForModel(model)` 按模型族选择 embed 文本（`instructions.txt` / `_gpt5_1` / `_gpt5_2` / `_gpt5_5` / `_gpt6_astra`），`codexInstructionsTemplate` 用 `CodexGPT6xMetadata` JSON 做模板替换。`CanonicalizeOpenAIModelAliasSpelling` 统一别名拼写；`ValidateGPT6xReasoningEffort` 系列按模型族校验 effort 取值。

**OAuth**（`oauth.go`）：`SessionStore` 为带 TTL 清理 goroutine 的内存 map（`SessionTTL = 30min`），`OAuthSession` 保存 state/verifier/challenge。`BuildAuthorizationURLForPlatform` 支持多 platform 客户端配置；`DecodeIDToken` 手工 base64 解 JWT payload 提取 `OpenAIAuthClaims`（含 organization/plan）。

## Flow

**身份门禁**：请求进入 handler → 取 `User-Agent` + `originator` → `IsCodexOfficialClientByHeaders` → 未命中则查管理员白名单 `IsAllowedClientMatch` → 仍未命中则 `EvaluateEngineFingerprint(header, body, signals)` → 三关全过才按官方客户端处理（透传 UA、走 plan 额度）。

**UA 版本改写**：`ParseCodexEngineVersion` 提取 `x.y.z` → `SetCodexUserAgentVersion` / `rewriteCodexUATrailerVersion` 重写 trailer 版本号，用于对齐上游版本下限。

**OAuth 授权**：`GenerateState` + `GenerateCodeVerifier` → `BuildAuthorizationURL` → 用户浏览器授权 → 回调 code → `BuildTokenRequest(code, verifier, redirect)` → `ToFormData()` POST `TokenURL` → `TokenResponse` → `DecodeIDToken` 取 claims。

**刷新**：`BuildRefreshTokenRequest(refreshToken)`（scope 去掉 `offline_access`，对齐 CRS 项目）。

## Integration

- **被消费**：`internal/handler/gateway_handler.go`、`internal/handler/admin/account_handler.go`、`account_codex_import.go`、`openai_oauth_handler.go`；`internal/repository/openai_oauth_service.go`；`internal/service/openai_model_alias.go`、`openai_gateway_usage.go`、`openai_codex_version_sync_service.go`、`setting_parse.go`、`openai_gateway_upstream_errors.go`。
- **依赖**：`golang.org/x/net/http/httpguts`（UA 合法性）、`github.com/tidwall/gjson`（body_path 指纹）、标准库 crypto/url。
- **关键 API**：`IsCodexOfficialClientRequest`、`IsCodexOfficialClientByHeaders`、`PairCodexClientIdentity`、`NormalizeCodexClientIdentityToCLI`、`EvaluateEngineFingerprint`、`IsAllowedClientMatch`、`CodexBaseInstructionsForModel`、`CanonicalizeOpenAIModelAliasSpelling`、`NewSessionStore`、`BuildAuthorizationURLForPlatform`、`DecodeIDToken`。
- **配置耦合**：`DefaultTestModel = "gpt-5.4"`、`CodexUsageProbeModel = "codex-auto-review"` 被探测/测试链路引用。
