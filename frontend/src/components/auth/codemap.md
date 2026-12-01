# frontend/src/components/auth/

## Responsibility

认证域的 **OAuth Provider Section Library + 2FA Challenge UI**：登录/注册页的第三方登录按钮组（GitHub/Google/LinuxDo/DingTalk/OIDC/WeChat）、登录协议同意提示、OAuth 待建账号表单，以及 TOTP 登录与 step-up 二次验证弹窗。

## Design

- **Provider Section 统一契约**：`EmailOAuthButtons` / `LinuxDoOAuthSection` / `DingTalkOAuthSection` / `OidcOAuthSection` / `WechatOAuthSection` 共享同一组 props 与事件：
  - props：`disabled?`、`affCode?`（联盟推广码）、`showDivider?`（默认 `true`）
  - emits：`start: [request: OAuthLoginStart]`
  父级（`LoginView`/`RegisterView`）只需监听 `start` 并统一处理跳转，新增渠道零成本接入。
- **`OAuthLoginStart` 是跨渠道 DTO**（来自 `@/api/auth`）：把「跳转 URL / 弹窗 / 微信 JSAPI」等差异封装在 section 内部，对外只暴露统一请求对象。
- **联盟码透传**：所有 section 复用 `@/utils/oauthAffiliate` 的 `resolveAffiliateReferralCode` + `storeOAuthAffiliateCode`，从 `route.query` 解析并落盘，保证 OAuth 回跳后归因不丢。
- **能力探测**：`WechatOAuthSection` 用 `resolveWeChatOAuthStart(appStore.cachedPublicSettings)` 判定 `mode`（`null` 即渠道未启用 → 按钮 disabled + `disabledHint`）；`EmailOAuthButtons` 用 `githubEnabled`/`googleEnabled` 布尔 + `visibleProviders` computed 决定渲染集合与栅格列数。
- **品牌图标独立文件**：`GitHubMark.vue` / `GoogleMark.vue` 为纯 SVG 组件，避免内联 path 污染业务模板。
- **`LoginAgreementPrompt` 双模式**：`mode: 'modal' | 'checkbox'`，`documents: LoginAgreementDocument[]` 过滤空标题，`documentRoute()` 生成 `LegalDocument` 路由；emit `accept`/`reject`/`open`。
- **TOTP 双场景复用**：`TotpLoginModal`（登录第二步，`tempToken` + `userEmailMasked`，6 格输入自动提交，`defineExpose({ setVerifying, setError })` 供父级回写状态）与 `TotpStepUpDialog`（敏感操作二次验证，被 `admin/user/UserCreateModal`、`UserEditModal` 复用）。
- **`PendingOAuthCreateAccountForm`**：OAuth 首次登录但邮箱未注册时的建号表单，含邮箱验证码倒计时、邀请码、Turnstile / 腾讯验证码 token 透传。

## 文件清单

| 分组 | 文件 | 关键 props / emits |
|---|---|---|
| OAuth 渠道 | `EmailOAuthButtons.vue` `LinuxDoOAuthSection.vue` `DingTalkOAuthSection.vue` `OidcOAuthSection.vue` `WechatOAuthSection.vue` | `disabled`/`affCode`/`showDivider` → `start` |
| 品牌图标 | `GitHubMark.vue` `GoogleMark.vue` | 无 props |
| 协议 | `LoginAgreementPrompt.vue`(239) | `accepted`/`documents`/`mode`/`visible` → `accept`/`reject`/`open` |
| 2FA | `TotpLoginModal.vue`(212) `TotpStepUpDialog.vue`(180) | `tempToken`/`userEmailMasked` → `verify`/`cancel` |
| OAuth 建号 | `PendingOAuthCreateAccountForm.vue`(394) | `initialEmail`/`testIdPrefix`/`isSubmitting`/`errorMessage` → `submit`/`switchToBind` |

## Flow

1. **登录页装配**：`LoginView` 按 `cachedPublicSettings` 的渠道开关渲染各 section，监听 `start` → 调 `@/api/auth` 拿授权 URL → `window.location` 跳转或开弹窗。
2. **回跳**：`views/auth/*CallbackView.vue`（`LinuxDoCallbackView`/`DingTalkCallbackView`/`WechatCallbackView`/`OidcCallbackView`）处理 code 交换，成功后写 `authStore` 并跳首页。
3. **2FA 挑战**：登录接口返回 `tempToken` → `LoginView` 打开 `TotpLoginModal` → 用户输入 6 位 → `emit('verify', code)` → 父级调验证接口 → 失败时 `totpModalRef.setError(msg)` 清空重填。
4. **协议同意**：`LoginAgreementPrompt` 在 `visible && documents.length > 0` 时展示；`accept` 后父级记录 `accepted` 状态再放行登录。
5. **OAuth 建号**：`PendingOAuthCreateAccountForm` 提交 `PendingOAuthCreateAccountPayload`（含 `turnstileToken`/`tencentCaptchaTicket`/`tencentCaptchaRandstr`/`invitationCode`），或 `switchToBind` 切到「绑定已有账号」分支。

## Integration

- **被消费**：`views/auth/LoginView.vue`、`RegisterView.vue`、`LinuxDoCallbackView.vue`、`DingTalkCallbackView.vue`、`DingTalkEmailCompletionView.vue`、`WechatCallbackView.vue`、`OidcCallbackView.vue`、`MCPOAuthAuthorizeView.vue`；`components/admin/user/UserCreateModal.vue` 与 `UserEditModal.vue`（`TotpStepUpDialog`）；`components/admin/settings/AdminAccessKeysSettings.vue`。
- **依赖**：`@/api/auth`（`OAuthLoginStart`、`resolveWeChatOAuthStart`）、`@/stores`（`useAppStore.cachedPublicSettings`）、`@/utils/oauthAffiliate`、`@/types`（`LoginAgreementDocument`）、`vue-router`（`useRoute` 取 `aff`/`promo` query）、`vue-i18n`（`auth.*` 命名空间）。
- **测试**：`__tests__/` 覆盖 `OAuthLoginSections`、`TotpLoginModal`、`EmailOAuthButtons`、`WechatOAuthSection`。
