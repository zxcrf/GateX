# backend/internal/payment/provider/

## Responsibility

支付网关**出站适配器层**（Adapter / Strategy Implementations）。为 5 家上游各实现一份 `payment.Provider`，把统一的 `CreatePaymentRequest` / `RefundRequest` 翻译成各家 SDK 或 HTTP 调用，再把上游响应归一成 `CreatePaymentResponse` / `QueryOrderResponse` / `PaymentNotification` / `RefundResponse`。

纯集成层：不碰 DB、不做订单状态机、不写业务事务——只负责协议、签名、金额单位与错误归一。共 16 个 `.go`（6 源文件 + 10 测试）。

## Design

**简单工厂**。`factory.go` 的 `CreateProvider(providerKey, instanceID, config)` 用 `switch` 分发到 `NewEasyPay` / `NewAlipay` / `NewWxpay` / `NewStripe` / `NewAirwallex`，未知 key 返回 error。没有构造函数注册表——新增网关需同时改 `factory.go` 与 `payment.Type*` 常量。

**按实例构造**。每个构造函数签名统一为 `(instanceID string, config map[string]string) (*T, error)`，`config` 来自 `LoadBalancer` 解密后的实例配置。构造函数**立即校验必填项**（如 wxpay 校验 `apiV3Key` 长度 32、`privateKey`/`publicKey` 可解析），因此 `service/payment_config_providers.go` 能用 `CreateProvider(key, "_validate_", cfg)` 做管理端配置校验。

**能力矩阵**（`var _ payment.X = (*T)(nil)` 编译期断言）：

| Provider | Provider | Cancelable | RefundQuery | MerchantIdentity | NotificationConfirmer |
|---|:-:|:-:|:-:|:-:|:-:|
| Alipay | ✓ | ✓ | ✓ | ✓ | |
| Wxpay | ✓ | ✓ | ✓ | | |
| Stripe | ✓ | ✓ | ✓ | ✓ | |
| Airwallex | ✓ | ✓ | ✓ | ✓ | |
| EasyPay | ✓ | | | ✓ | ✓ |

**惰性客户端**：Alipay `getClient()`、Wxpay `ensureClient()`、Stripe `ensureInit()` 首次调用才建 SDK client；Airwallex 用包级 `sync.Map` 缓存 access token（`tokenCacheKey()` 按 instance 隔离）。

**子方式路由内聚在 `CreatePayment`**：
- Alipay：移动端默认 `alipay.trade.wap.pay`；`AlipayMobilePrecreate` 走 `alipay.trade.precreate` 返回二维码；桌面端优先 `precreate`（FACE_TO_FACE_PAYMENT），不可用降级 `alipay.trade.page.pay` 只给 `pay_url`；`paymentMode == "redirect"` 直接走 page.pay。**page.pay 的 URL 绝不放进 `QRCode` 字段**。
- Wxpay：`resolveWxpayCreateMode` 按 `OpenID` 非空 → `jsapi`，`IsMobile` → `h5`（强制要求 `ClientIP`），否则 `native`。
- Stripe：`resolveStripeMethodTypes(InstanceSubMethods)` 决定 `payment_method_types`（card/link/alipay/wxpay 子集）。

**签名与验签**：Alipay RSA2（SDK 内建）；Wxpay APIv3 RSA + `notify.NewRSANotifyHandler(apiV3Key, verifier)`；EasyPay MD5 `easyPaySign`/`easyPayVerifySign` + `pid` 比对；Stripe webhook 签名；Airwallex HMAC + 时间戳窗口（`verifyAirwallexWebhookSignature`）。

**幂等 ID 确定性生成**：`alipayRefundRequestNoSuffix`、`wxpayRefundID(orderID, amount)`、`airwallexDeterministicRequestID(parts...)`——同一退款重试得到同一上游 ID，避免重复退款。

**金额单位**：CNY 系走 `payment.AmountToMinorUnit` 转分；Airwallex 用 `decimal.Decimal` + 自定义 `airwallexRequestAmount.MarshalJSON` 输出字符串金额。

## Flow

**创建支付**：`service` → `CreateProvider` → `CreatePayment(ctx, req)` → 上游 SDK/HTTP → `CreatePaymentResponse{PayURL, QRCode, ClientSecret, IntentID, Currency, CountryCode, PaymentEnv, ResultType, OAuth, JSAPI}`。`ResultType` 是给前端的类型化契约：`order_created` / `oauth_required`（微信需先授权，带 `WechatOAuthInfo`）/ `jsapi_ready`（带 `WechatJSAPIPayload`）。

**异步通知**：`handler.PaymentWebhookHandler` → `service.GetWebhookProviders`（优先按订单 pin 的实例，微信可能返回多候选）→ `VerifyNotification(rawBody, headers)` → `PaymentNotification`。EasyPay 额外实现 `ConfirmNotification`：验签通过后**回查上游订单**，用上游金额/状态二次确认，并从上游补齐缺失的 `TradeNo`。

**查询/退款/关单**：`QueryOrder(tradeNo)` → `QueryOrderResponse{Status: pending|paid|failed|refunded}`；`Refund` → `RefundResponse{RefundID, Status: success|pending|failed}`；`QueryRefund` 轮询终态（Alipay `refund_status=REFUND_SUCCESS`，`alipayRefundAbsenceIsFinal` 判断"查不到即终态"的时间窗）；`CancelPayment` 关闭上游待支付单。

**错误归一**：上游非 2xx 一律包成带截断响应体的 error（`summarizeEasyPayResponse`、`summarizeAirwallexResponse`，上限 512 字节），避免日志泄漏与爆量。

## Integration

**依赖**：`internal/payment`（类型、常量、`AmountToMinorUnit`、`NormalizePaymentCurrency`）、`smartwalle/alipay`、`wechatpay-apiv3/wechatpay-go`、`stripe/stripe-go`、`shopspring/decimal`；EasyPay 与 Airwallex 直接用 `net/http` 手写协议。

**被消费**：`internal/service`（`payment_order.go`、`payment_refund.go`、`payment_service.go`、`payment_config_providers.go`、`payment_webhook_provider.go`）、`internal/handler/payment_webhook_handler.go`。`service/payment_refund.go` 把 `provider.CreateProvider` 存成包级变量 `createPaymentProviderFromInstance` 以便测试替换。

**测试布局**：`easypay_*_test.go` 按关注点拆分（sign / url / query / refund / confirm / notify_security），其余网关各一个 `*_test.go`；测试用 `httptest` 打桩上游，不依赖真实凭据。
