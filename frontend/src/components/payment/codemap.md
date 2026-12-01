# frontend/src/components/payment/

## Responsibility

支付与订阅领域的 **Domain Component Library + Payment Flow State Machine**：充值/订阅下单 UI、支付方式选择、二维码与 Stripe 内嵌支付、订单表格与状态徽章，以及把「下单 → 拉起支付 → 轮询结果 → 恢复现场」抽象成可测试纯函数的 `paymentFlow.ts`。

## Design

- **UI 组件与纯逻辑严格分离**：6 个 `.ts` 模块承载全部可单测逻辑，`.vue` 只做渲染与事件转发。
  - `paymentFlow.ts`（336 行）：`VisiblePaymentMethod` / `PaymentLaunchKind`（`qr_waiting`/`alipay_deep_link`/`redirect_waiting`/`stripe_popup`/`stripe_route`/`airwallex_route`/`wechat_oauth`/`wechat_jsapi`/`unhandled`）判别 + `PaymentRecoverySnapshot` + `PAYMENT_RECOVERY_STORAGE_KEY` 现场恢复。
  - `alipayDeepLink.ts`：`buildAlipayDeepLink` / `isAlipaySchemeRestrictedBrowser`（微信/QQ 内置浏览器）+ `createAlipayDeepLinkLauncher` 的 `AlipayDeepLinkState`（`idle`/`launching`/`backgrounded`/`fallback`）与双档 fallback 延时（2200ms / 300ms）。
  - `providerConfig.ts`：`ConfigFieldDef` / `TypeOption` / `PROVIDER_SUPPORTED_TYPES` / `CallbackPaths`，是支付渠道配置表单的 schema 真源。
  - `currency.ts`：`DEFAULT_PAYMENT_CURRENCY = 'CNY'` + 18 币种符号表 + `normalizePaymentCurrency` / `currencySymbol` / `formatPaymentAmount`。
  - `orderUtils.ts`：`STATUS_BADGE_MAP`（13 状态 → badge class）+ `canRefund`。
  - `validity.ts`：`planValiditySuffix` 归一化 `day/weeks/months` 单复数，修正「1 个月显示成 1 天」的历史 bug。
- **组件分层**：`PaymentProviderList`（列表 + 拖拽排序）→ `ProviderCard`（单渠道卡片）→ `PaymentProviderDialog`（849 行，schema 驱动表单）；用户侧 `PaymentMethodSelector` → `PaymentQRDialog` / `StripePaymentInline` / `PaymentStatusPanel`。
- **`PaymentStatusPanel` 是复合状态机视图**：内部持有 `qrCanvas` + `remainingSeconds` 倒计时 + `paymentStore` 轮询，emit `settled: [outcome: 'success'|'cancelled'|'expired']` 三态收敛。
- **`StripePaymentInline` 的 popup 分流**：`POPUP_METHODS = Set(['alipay','wechat_pay'])` 走弹窗，其余走 `redirect` 事件交给路由。
- **`AmountInput` 的阶梯优惠**：`bonusTiers` + `bonusMode: 'bonus'|'discount'` + `multiplier`，复用 `@/utils/rechargeBonus` 的 `quoteRechargeBonus`。

## 文件清单

| 分组 | 文件 |
|---|---|
| 纯逻辑 | `paymentFlow.ts`(336) `providerConfig.ts`(227) `alipayDeepLink.ts` `currency.ts` `orderUtils.ts` `validity.ts` |
| 用户下单 | `AmountInput.vue` `PaymentMethodSelector.vue` `SubscriptionPlanCard.vue` `ToggleSwitch.vue` |
| 支付执行 | `PaymentQRDialog.vue`(312) `StripePaymentInline.vue`(211) `PaymentStatusPanel.vue`(510) |
| 管理端渠道 | `PaymentProviderList.vue` `ProviderCard.vue` `PaymentProviderDialog.vue`(849) |
| 订单展示 | `OrderTable.vue` `OrderStatusBadge.vue` |

## Flow

1. **下单**：`AmountInput`（`update:modelValue`）→ 页面组装 `CreateOrderRequest` → `paymentFlow` 判定 `PaymentLaunchKind` → 分派到 `PaymentQRDialog`（扫码）/ `StripePaymentInline`（内嵌）/ 路由跳转（`stripe_route`/`airwallex_route`）。
2. **轮询**：`PaymentStatusPanel` 用 `paymentStore` 拉订单状态，倒计时归零 → `settled('expired')`；成功 → `emit('success')` + `emit('done')`。
3. **现场恢复**：下单前写 `PaymentRecoverySnapshot` 到 localStorage（`payment.recovery.current`），刷新/回跳后由 `PaymentResultView` 读取续接。
4. **管理端渠道配置**：`PaymentProviderList` 读 `ProviderInstance[]` → `ProviderCard` 展示 → `PaymentProviderDialog` 按 `providerConfig` 的 `ConfigFieldDef[]` 动态渲染字段 → `emit('save', payload)`（含 `provider_key`/`supported_types`/`payment_mode`/`refund_enabled`/`allow_user_refund`/`config`/`limits`）。
5. **订单展示**：`OrderTable` 用 `common/DataTable` + `Column[]`，`showUser` 控制是否插入 `user_email` 列，金额按 `order.currency` 取符号。

## Integration

- **被消费**：`views/user/PaymentView.vue`、`PaymentQRCodeView.vue`、`StripePaymentView.vue`、`PaymentResultView.vue`、`UserOrdersView.vue`；`views/admin/SettingsView.vue`（渠道配置）、`views/admin/orders/AdminOrdersView.vue`、`AdminPaymentPlansView.vue`、`PlanEditDialog.vue`；`components/admin/payment/AdminOrderTable.vue`、`AdminOrderDetail.vue`、`AdminRefundDialog.vue`（复用 `orderUtils`/`currency`）。
- **依赖**：`@/types/payment`（`CreateOrderRequest`/`CreateOrderResult`/`MethodLimit`/`OrderType`/`WechatJSAPIPayload`/`WechatOAuthInfo`/`ProviderInstance`/`SubscriptionPlan`/`RechargeBonusTier`）、`@/stores`（`usePaymentStore`/`useAppStore`）、`@/utils/rechargeBonus`、`qrcode`（二维码渲染）、`@stripe/stripe-js`（内嵌支付）、`@/assets/icons/*.svg`。
- **测试**：`__tests__/` 覆盖 `providerConfig`、`paymentFlow`、`PaymentMethodSelector`、`PaymentProviderDialog`；`views/user/__tests__/` 覆盖 `AirwallexPaymentView` 生命周期与 `stripeLazyLoading`。
