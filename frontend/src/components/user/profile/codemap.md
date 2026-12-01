# frontend/src/components/user/profile/

## Responsibility

用户个人中心（Profile）的 **View Composition Layer**：把账号信息、头像、密码、2FA（TOTP）、Passkey、第三方身份绑定、余额提醒等自助设置拆成可独立挂载的卡片组件，供 `ProfileView` 组合，也支持 `embedded` 模式嵌入其他页面。

## Design

- **Card-per-concern 组合**：每个 `Profile*Card.vue` 对应一个设置域，统一 `card` 外壳 + 标题/描述 + 内容区，父级只负责布局与数据注入。
- **`embedded` 布尔开关**：`ProfileAvatarCard` / `ProfileEditForm` / `ProfilePasswordForm` / `ProfileIdentityBindingsSection` 均支持 `embedded?: boolean`，为 `true` 时去掉外层卡片样式，便于嵌入 `ProfileInfoCard` 或管理端。
- **`ProfileInfoCard` 是聚合容器**：内部再组合 `ProfileEditForm` + `ProfileIdentityBindingsSection`，把「基本信息 + 身份绑定」收敛为一个卡片。
- **`ProfileAccountBindingsCard` 是薄包装**：仅透传 `user` 与 7 个 provider 开关（`linuxdoEnabled`/`dingtalkEnabled`/`oidcEnabled`/`oidcProviderName`/`wechatEnabled`/`wechatOpenEnabled`/`wechatMpEnabled`）给 `ProfileIdentityBindingsSection`。
- **provider 开关矩阵**：`ProfileIdentityBindingsSection` 用 `BindableProvider = Exclude<UserAuthProvider, 'email'>` 类型约束，按开关动态渲染可绑定渠道，`compact` 模式压缩为行内列表。
- **2FA 三件套**：`ProfileTotpCard`（状态展示 + 入口）→ `TotpSetupModal`（二维码/密钥 + 校验）→ `TotpDisableDialog`（确认 + 密码/验证码），状态由 `ProfileTotpCard` 自持（`status.feature_enabled` / `status.enabled` 双分支）。
- **头像压缩策略**：`ProfileAvatarCard` 内置 `targetAvatarUploadBytes = 20KB` 与 `avatarScaleSteps`/`avatarQualitySteps` 双降级数组，逐档压缩直到达标。
- **余额提醒**：`ProfileBalanceNotifyCard` 管理 `enabled` / `threshold` / `extraEmails`（含未验证邮箱的 `pendingEmails` 与倒计时 `timer`），`systemDefaultThreshold` 作为占位提示。

## 文件清单

| 分组 | 文件 | 关键 props |
|---|---|---|
| 聚合容器 | `ProfileInfoCard.vue`(382) | `user` + 7 provider 开关 |
| 基本信息 | `ProfileEditForm.vue` `ProfileAvatarCard.vue`(270) | `initialUsername` / `user` + `embedded` |
| 安全 | `ProfilePasswordForm.vue` `ProfilePasskeyCard.vue`(307) | `embedded` / `enabled` |
| 2FA | `ProfileTotpCard.vue` `TotpSetupModal.vue`(408) `TotpDisableDialog.vue`(191) | 自持 status / emit |
| 身份绑定 | `ProfileIdentityBindingsSection.vue`(671) `ProfileAccountBindingsCard.vue` | `user` + provider 开关 + `compact` |
| 通知 | `ProfileBalanceNotifyCard.vue`(378) | `enabled`/`threshold`/`extraEmails`/`systemDefaultThreshold`/`userEmail` |

## Flow

1. **数据进入**：`ProfileView` 从 `useAuthStore().user` 取 `User`，按卡片需要切片传入（`user` / `enabled` / `threshold` / `extraEmails` / `systemDefaultThreshold` / `userEmail`）。
2. **写操作**：卡片内部直接调 `userAPI` / `authStore` action（如 `ProfileEditForm` → `userAPI.updateProfile`、`ProfilePasswordForm` → 改密接口、`ProfileAvatarCard` → 头像上传），成功后 `appStore.showSuccess(...)` 并刷新 `authStore.user`。
3. **2FA 流程**：`ProfileTotpCard` 拉 `status` → 点「启用」开 `TotpSetupModal` → 提交验证码 → 关闭并重拉 `status`；点「禁用」开 `TotpDisableDialog` → 确认后重拉。
4. **身份绑定**：`ProfileIdentityBindingsSection` 读 `user.auth_bindings`（`UserAuthBindingStatus[]`），点击绑定 → 跳转对应 OAuth 授权路由；解绑 → 调接口后本地更新。
5. **事件出口**：`TotpSetupModal` / `TotpDisableDialog` 只 emit（`success`/`close` 类），状态回写由父卡片负责。

## Integration

- **被消费**：`views/user/ProfileView.vue`（唯一页面级消费者）；`ProfileInfoCard` / `ProfileIdentityBindingsSection` 亦被 `components/user/profile/ProfileAccountBindingsCard.vue` 内部复用。
- **依赖**：`@/stores/auth`（`useAuthStore`）、`@/stores/app`（`useAppStore` 的 toast）、`@/api`（`userAPI`）、`@/utils/apiError`（`extractApiErrorMessage`）、`@/types`（`User`/`UserAuthBindingStatus`/`UserAuthProvider`/`UserProfileSourceContext`）、`vue-i18n`（`profile.*` 命名空间）。
- **测试**：`__tests__/` 覆盖 `ProfileEditForm`、`ProfileAvatarCard`、`ProfilePasswordForm`、`ProfileInfoCard`、`ProfileIdentityBindingsSection` 及 `totp-timer-cleanup`（定时器泄漏回归）。
