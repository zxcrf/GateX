# backend/internal/gatex/authsvc/

## Responsibility

GateX 的 **Authentication Service + Policy Enforcement Point**：真实邮箱+密码登录、Redis 支持的 GateX session、选队（为成员的上游用户行签发普通上游 token pair）、登出、改密，以及安装进上游认证路径的 **token-issue guard**。

无 HTTP 层；错误由 `errors.go` 的类型化 `*infraerrors.ApplicationError` 承载，由 `httpapi` 的单一映射器翻译成 HTTP 状态码。

## Design

- **单一分类函数**：`guard.go` 的 `classify(ctx, lk, native)` 是 guard、select-team、hash 同步与 force-logout 背后的唯一判定。
  - 返回 `rowUnmapped`（无 gatex_members 记录）/ `rowMember`（合成成员行）/ `rowPlatformAdmin`（真实平台管理员行）。
  - `IsPlatformAdminRow` 是它的公开谓词。
- **fail-closed guard**：`MustInstallGuard(st, BlockPlatformAdmin())` 在 module 构造期安装；未安装时 `service.RequireGatexTokenGuard()` 让所有上游登录被拒。
  - `BlockPlatformAdmin` 表示平台管理员也不能走上游自己的登录路径。
- **双密码哈希**：平台管理员有 GateX 与上游两份哈希，GateX 侧权威，`ChangePassword` 单向同步到 admin 行；上游侧改动不回同步。
- **节流与挑战**：`throttle.go` 的 `NormalizeClientIP` + `ThrottleConfig`（`ChallengeAfter`、in-flight 上限、per-email 延迟）。
  - `LoginPressure` 暴露 `ChallengeRequired`；`Deps.ChallengeDisabled` 整体关闭 CAPTCHA 步骤（math 模式下由 `logincaptcha` 承担）。
- **常量时间**：`New` 预生成 `dummyHash`，避免邮箱不存在时的时序侧信道；密码长度 `8..72` 字节，改密上限 `changePwMax = 5`。
- **文件切分**：`service.go`（555 行，`Login`/`Authenticate`/`Memberships`/`Me`/`UpdateMe`/`Logout`/`ForceLogout`/`HoldsPlatformAdminRow`）、`selectteam.go`、`password.go`、`guard.go`、`throttle.go`、`errors.go`、`doc.go`（包级契约，含「HTTP 层必须做什么」清单）。

## Flow

1. `POST /auth/login` → `Login(LoginInput{Email, Password, ClientIP, ChallengePassed})`：节流检查 → 密码校验（`Auth.CheckPassword`）→ 可选 TOTP → 建 `session.Store` 会话（`gxs_` 前缀 token）。
2. `SessionAuth` 中间件只放行 `Bearer gxs_...`；handler 调 `Authenticate` 校验会话并取 person。
3. `POST /auth/select-team` → `SelectTeam`：
   - `classify` 判定目标行必须是 `rowMember`。
   - 取该成员的上游用户行 → `Auth.GenerateTokenPair(user, familyID)` 签发上游 token pair，family 记在会话上。
4. `Logout`/`ForceLogout`：删 GateX session + `RevokeSessionFamily`/`RevokeAllUserSessions`。
   - `ForceLogout` 额外轮换非 admin 成员行的密码哈希（token version 是 email+hash 指纹，因此在途 access/refresh token 立即失效）。
   - `ForceLogoutResult.AdminRowUntouched` 标记被跳过的真实平台管理员行。
5. `AdminResetPassword`：写新哈希（并同步上游 admin 行）→ 执行 `ForceLogout` 的全部动作。

## Integration

- **依赖**：`gatex/store`（`MemberLookup` 切片）、`gatex/session`、`gatex/domain`、上游 `internal/service`（`AuthService`、`UserRepository`、`SettingService`、`TotpService`、`RefreshTokenCache`）、`redis`、`internal/pkg/errors`。
- **被消费**：`gatex/httpapi`（`handlers_auth.go`、`handlers_captcha.go`、`ScopeResolver.Platform`）、`gatex/teamsvc`（`PersonCredentials`：`ForceLogout`/`AdminResetPassword`）、`gatex.Module`（构造 + `Preflight`）。
- **配置告警**：`Preflight(cfg)` 检查 access token 生命周期（建议 ≤15 分钟）、session 绑定等；`doc.go` 明确列出「GateX 登出后仍存活的凭据」（上游 JWT、MCP OAuth grant、API key）及其关闭手段。
- **信任边界**：`LoginInput.ClientIP` 必须是可信客户端 IP（经 `NormalizeClientIP`），空值或非法值是内部错误，不是用户错误。
- **无 CAPTCHA provider 的取舍**：`ChallengePassed` 永不置位时，`ThrottleConfig.ChallengeAfter` 退化为该邮箱在窗口内的锁定——这是显式接受的权衡，阈值可配。
