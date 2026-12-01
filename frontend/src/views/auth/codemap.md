# frontend/src/views/auth/

## Responsibility

认证与授权视图层（Authentication View Layer）。承载登录、注册、邮箱验证、找回/重置密码，以及全部第三方身份提供方（OAuth / OIDC / 企业 IM）的回调落地页与 MCP OAuth 授权同意页。这些页面是 `requiresAuth: false` 的公共路由，是未登录用户进入系统的唯一入口。

## Design

- **两类页面形态**：
  - **表单页**：`LoginView`、`RegisterView`、`EmailVerifyView`、`ForgotPasswordView`、`ResetPasswordView` — 使用 `AuthLayout`（居中卡片、无侧边栏），含表单校验、验证码（`TurnstileWidget`）、协议勾选（`LoginAgreementPrompt`）。
  - **回调页**：`OAuthCallbackView`、`LinuxDoCallbackView`、`DingTalkCallbackView`、`OidcCallbackView`、`WechatCallbackView`、`DingTalkEmailCompletionView`、`WechatPaymentCallbackView` — 从 URL query 取 `code` / `state` / `ticket`，换取 token 后跳转。
- **回调页统一三段式状态机**：`isProcessing`（转圈）→ `needsRegistrationCompletion`（首登需补邮箱/密码/邀请码，渲染 `PendingOAuthCreateAccountForm`）→ `error`（失败提示 + 重试）。`OAuthCallbackView` 是通用实现，各 provider 页复用同一骨架并叠加 provider 特有分支。
- **Token 落地集中化**：`@/api/auth` 提供 `setAuthToken` / `setRefreshToken` / `setTokenExpiresAt` / `clearAuthToken` 与 `isTotp2FARequired()` 类型守卫；回调页拿到 `AuthResponse` 后写 localStorage 并调 `authStore.checkAuth()`。
- **2FA 与 Step-Up**：`LoginView` 在 `isTotp2FARequired(loginResponse)` 为真时弹 `TotpLoginModal` 走 `login2FA()`；`MCPOAuthAuthorizeView` 用 `useStepUp` + `TotpStepUpDialog` 对授权动作做二次验证（`isStepUpBlocked` / `isStepUpCancelled` / `stepUpBlockReason`）。
- **邀请码透传**：`@/utils/oauthAffiliate` 的 `clearAllAffiliateReferralCodes` 与 referral code 存取，保证 OAuth 注册链路不丢推广归因。
- **目录内 barrel**：`index.ts` 仅导出 `LoginView`、`RegisterView`；其余页面由路由直接懒加载。`README.md` / `USAGE_EXAMPLES.md` / `VISUAL_GUIDE.md` 为历史文档，非运行时代码。

### 文件清单（13 个 View + `index.ts` + 3 个文档）

| 分组 | 文件 | 职责 |
|---|---|---|
| 表单 | `LoginView.vue` | 账号密码登录、TOTP 弹窗、OAuth 入口、验证码、协议勾选 |
| 表单 | `RegisterView.vue` | 注册、邮箱策略校验、邀请码、验证码、协议 |
| 表单 | `EmailVerifyView.vue` | 邮箱验证码校验与重发 |
| 表单 | `ForgotPasswordView.vue` | 找回密码（发码 + 验证码门禁） |
| 表单 | `ResetPasswordView.vue` | 重置密码（token + 新密码） |
| 回调 | `OAuthCallbackView.vue` | 通用 OAuth 回调，含首登补注册表单 |
| 回调 | `LinuxDoCallbackView.vue` | LinuxDo OAuth 回调 |
| 回调 | `DingTalkCallbackView.vue` | 钉钉 OAuth 回调 |
| 回调 | `DingTalkEmailCompletionView.vue` | 钉钉缺邮箱时补录 |
| 回调 | `OidcCallbackView.vue` | 通用 OIDC 回调 |
| 回调 | `WechatCallbackView.vue` | 微信公众号 / 开放平台回调 |
| 回调 | `WechatPaymentCallbackView.vue` | 微信支付回跳，转交 `/payment` 路由 |
| 授权 | `MCPOAuthAuthorizeView.vue` | MCP OAuth 同意页（scope / read_only / Step-Up） |
| barrel | `index.ts` | 仅导出 `LoginView`、`RegisterView` |

## Flow

1. **进入**：路由 `meta.requiresAuth: false`；`beforeEach` 对已登录用户访问 `/login`、`/register` 时重定向到 `/admin/dashboard` 或 `/dashboard`。后端模式（`backendModeEnabled`）下非管理员不被重定向，避免循环。
2. **表单提交**：`LoginView` → `authAPI.login()` → 成功写 token + `authStore.checkAuth()` → `router.push(redirect ?? 目标首页)`；需 2FA 则先弹窗再 `authAPI.login2FA()`。
3. **OAuth 发起**：`authAPI.startOAuthLogin()` / `buildOAuthLoginStartURL()` 生成带 `state` 的授权 URL，`window.location.href` 跳转。
4. **回调落地**：provider 回跳 → 页面 `onMounted` 解析 query → `apiClient` 调 `/auth/<provider>/callback` 或 `exchangePendingOAuth*` → 分支：直接登录 / 需补注册 / 需绑定已有账号 / 失败。
5. **离开**：`router.push` 到目标页；`WechatPaymentCallbackView` 额外把微信支付回跳参数转交 `/payment` 路由（配合 `views/user/paymentWechatResume.ts`）。

## Integration

- **依赖**：`@/api/auth`（`login`、`register`、`login2FA`、`startOAuthLogin`、`exchangePendingOAuth*`、token 存取）、`@/api/client`（`apiClient`）、`@/api/url`（`buildApiUrl`）、`@/api/mcp`（`mcpAPI` 授权预览与提交）、`@/stores`（`useAuthStore`、`useAppStore`）、`@/composables/useStepUp`、`@/composables/useClipboard`、`@/utils/oauthAffiliate`、`@/utils/authError`、`@/utils/registrationEmailPolicy`、`@/utils/apiError`。
- **组件依赖**：`@/components/layout`（`AuthLayout`）、`@/components/auth/*`（`LinuxDoOAuthSection`、`DingTalkOAuthSection`、`OidcOAuthSection`、`WechatOAuthSection`、`EmailOAuthButtons`、`LoginAgreementPrompt`、`TotpLoginModal`、`TotpStepUpDialog`、`PendingOAuthCreateAccountForm`）、`@/components/CaptchaChallenge`。
- **被消费**：`router/index.ts` 懒加载；`client.ts` 拦截器在 401 且刷新失败时把用户送回 `/login` 并置 `sessionStorage.auth_expired=1`。
- **关键路由**：`/login`、`/register`、`/email-verify`、`/forgot-password`、`/reset-password`、`/auth/callback`（alias `/auth/oauth/callback`）、`/auth/linuxdo/callback`、`/auth/dingtalk/callback`、`/auth/dingtalk/email-completion`、`/auth/oidc/callback`、`/auth/wechat/callback`、`/auth/wechat/payment/callback`、`/mcp/authorize`。
