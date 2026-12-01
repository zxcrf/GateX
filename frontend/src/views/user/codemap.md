# frontend/src/views/user/

## Responsibility

普通用户端的 View Layer（页面级容器组件）。承载 `/dashboard`、`/keys`、`/usage`、`/redeem`、`/profile`、`/subscriptions`、`/payment/**`、`/orders`、`/affiliate`、`/channels`、`/mcp`、`/batch-image`、`/custom/:slug` 等路由，负责用户自助操作：API Key 管理、用量查询、充值订阅、订单查看、渠道状态、邀请返利、MCP 授权。

## Design

- **薄壳 + 组件下沉**：`DashboardView.vue` 仅 40 行，把展示完全委托给 `@/components/user/dashboard/*`（`UserDashboardStats` / `UserDashboardCharts` / `UserDashboardRecentUsage` / `UserDashboardQuickActions`）；重页面（`KeysView` 2114 行、`BatchImageGuideView` 2693 行）保留状态编排，表格与弹窗复用 `DataTable` / `BaseDialog` / `Select` / `SearchInput`。
- **支付流程多入口同构**：`PaymentView`（主收银台）→ 按支付方式分流到 `PaymentQRCodeView`（扫码）、`StripePaymentView` / `StripePopupView`（Stripe 内嵌 / 弹窗）、`AirwallexPaymentView`（Airwallex 托管页）→ 统一回落到 `PaymentResultView`（轮询订单状态）。共享逻辑抽到 `@/components/payment/paymentFlow` 与 `@/components/payment/providerConfig`。
- **版本切换器**：`ChannelStatusView.vue` 是 13 行的分发壳，按 `isChannelMonitorV1Mode()` 渲染 `ChannelStatusV1View` 或 `ChannelStatusV2View`（V2 基于 `@/features/channel-monitor-v2/*` 与 `@/api/channelMonitorV2`）。
- **嵌入式页面**：`CustomPageView.vue` 用 `buildEmbeddedUrl` + `detectTheme` 渲染后台配置的自定义页（iframe 或 markdown，`marked` + `DOMPurify` 消毒）。

### 文件清单（21 个 View + 2 个纯函数助手）

| 分组 | 文件 | 职责 |
|---|---|---|
| 概览 | `DashboardView.vue` | 余额/用量统计、趋势图、最近用量、快捷入口 |
| 密钥 | `KeysView.vue` | API Key CRUD、分组绑定、批量编辑、CCSwitch 导入、端点提示 |
| 用量 | `UsageView.vue` | 用量日志查询、日期区间、模型/Key 维度统计 |
| 兑换 | `RedeemView.vue` | 兑换码提交与历史记录 |
| 资料 | `ProfileView.vue` | 资料修改、改密、通知邮箱、OAuth 绑定/解绑、Passkey |
| 订阅 | `SubscriptionsView.vue` | 我的订阅、进度、额度摘要 |
| 支付 | `PaymentView.vue` | 收银台：金额输入、支付方式选择、套餐卡、状态面板 |
| 支付 | `PaymentQRCodeView.vue` | 扫码支付二维码与轮询 |
| 支付 | `PaymentResultView.vue` | 订单结果页，轮询 `paymentAPI.getOrder()` |
| 支付 | `StripePaymentView.vue` / `StripePopupView.vue` | Stripe 内嵌表单 / 弹窗跳转 |
| 支付 | `AirwallexPaymentView.vue` | Airwallex 托管页跳转与生命周期处理 |
| 订单 | `UserOrdersView.vue` | 我的订单列表与筛选 |
| 返利 | `AffiliateView.vue` | 邀请码、返利明细、额度划转 |
| 渠道 | `AvailableChannelsView.vue` | 可用渠道与定价展示 |
| 渠道 | `ChannelStatusView.vue` | V1/V2 分发壳 |
| 渠道 | `ChannelStatusV1View.vue` / `ChannelStatusV2View.vue` | 渠道状态旧版 / 新版（矩阵、趋势、排名） |
| MCP | `MCPView.vue` | MCP 连接配置、授权列表、撤销 |
| 生图 | `BatchImageGuideView.vue` | 批量生图任务提交、列表、下载、取消 |
| 自定义 | `CustomPageView.vue` | 后台配置的自定义页（iframe / markdown） |
| 助手 | `paymentUx.ts` | 支付方式展示名归一（`wechat` / `wechat_pay` → `wxpay`）、i18n key 生成、按设备/浏览器场景选择错误提示 key |
| 助手 | `paymentWechatResume.ts` | 解析微信支付回跳 query（`wechat_resume` / `wechat_resume_token` / `openid`），还原订单金额、类型、套餐与支付方式 |

## Flow

1. **进入**：路由 `meta.requiresAuth = true`（`requiresAdmin: false`），`beforeEach` 校验登录态；`onMounted` 触发首屏加载。
2. **取数**：`import { keysAPI, usageAPI, userGroupsAPI } from '@/api'` 或 `@/api/payment`、`@/api/user`、`@/api/batchImage` → 写入 `ref`；筛选 / 翻页 / 日期区间变化经 `watch` 重取，`AbortSignal` 取消在途请求。
3. **状态来源**：`useAuthStore`（`user`、`balance`、`isSimpleMode`、`refreshUser()`）、`usePaymentStore`、`useSubscriptionStore`、`useAppStore`（`publicSettings`、`backendModeEnabled`）。
4. **写操作**：弹窗 `emit('submit')` → 调 API → 就地更新或重取 → `useToast` 提示；支付类操作成功后 `router.push` 到 `PaymentResultView` 并轮询 `paymentAPI.getOrder()`。
5. **离开**：`onBeforeUnmount` 清理轮询定时器 / WebSocket / 事件监听（`PaymentResultView`、`BatchImageGuideView`、`ChannelStatusV2View` 均有显式清理）。

## Integration

- **依赖**：`@/api`（用户端 barrel）、`@/api/payment`、`@/api/user`、`@/api/batchImage`、`@/api/channelMonitorV2`、`@/stores/*`、`@/composables/*`（`useClipboard`、`usePersistedPageSize`）、`@/utils/*`（`apiError`、`format`、`device`、`featureFlags`、`peak-rate`、`rechargeBonus`、`ccswitchImport`、`maskApiKey`、`keyGroupProviders`、`embedded-url`）。
- **被消费**：`router/index.ts` 懒加载；`components/layout` 侧边栏按 `meta` 生成菜单。
- **跨层协作**：`KeysView` 复用 `@/components/keys/*`（`UseKeyModal`、`EndpointPopover`、`BulkEditKeysModal`）；`PaymentView` 复用 `@/components/payment/*`（`AmountInput`、`PaymentMethodSelector`、`SubscriptionPlanCard`、`PaymentStatusPanel`）；`ChannelStatusV2View` 复用 `@/features/channel-monitor-v2/*`。
- **关键约定**：金额格式化统一 `formatPaymentAmount` / `normalizePaymentCurrency`；错误统一 `extractApiErrorMessage` / `extractI18nErrorMessage`；功能开关统一 `@/utils/featureFlags`。
