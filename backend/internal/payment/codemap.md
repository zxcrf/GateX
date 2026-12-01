# backend/internal/payment/

## Responsibility

支付子系统的**领域契约层 + 实例选择层**（Domain Contract / Provider Abstraction / Load Balancing），不是 Service Layer，也不持有业务事务。它定义：

- `Provider` 接口与能力扩展接口（所有网关适配器必须满足的契约）
- `Registry`：`PaymentType → Provider` 的线程安全注册表
- `LoadBalancer`：按支付方式 + 金额从 DB 中挑选 `PaymentProviderInstance`，并解密其配置
- 共享值对象与工具：币种精度、金额换算、手续费、订单/通知状态常量、遗留 AES 加解密
- Wire 依赖注入装配（`ProviderSet`）

共 14 个 `.go`（8 源文件 + 6 测试），无 DB 写入、无 HTTP 出站调用。

## Design

**接口隔离 + 可选能力探测**。`types.go` 以最小 `Provider`（Name/ProviderKey/SupportedTypes/CreatePayment/QueryOrder/VerifyNotification/Refund）为基座，能力用独立接口叠加，调用方通过 type assertion 探测：

| 扩展接口 | 语义 |
|---|---|
| `RefundQueryProvider` | 增加 `QueryRefund`，退款终态轮询 |
| `NotificationConfirmer` | 通知不足以证明支付，需回查上游（EasyPay） |
| `CancelableProvider` | 关闭/过期上游待支付单 |
| `MerchantIdentityProvider` | 暴露非敏感商户身份，用于订单快照一致性校验 |

**Registry**：`sync.RWMutex` + `map[PaymentType]Provider`；`Register` 按 `SupportedTypes()` 展开，同类型后注册覆盖先注册；未命中返回 `infraerrors.NotFound("PROVIDER_NOT_FOUND")`。

**LoadBalancer 策略模式**：`LoadBalancer` 接口只有 `SelectInstance` / `GetInstanceConfig` 两个方法，`DefaultLoadBalancer` 是唯一实现，`wire.Bind` 绑定。策略为 `round-robin`（`atomic.Uint64` 自增取模）与 `least-amount`（当日用量最小），默认 `DefaultLoadBalanceStrategy = "round-robin"`。

**命名约定**：`Type*` 支付方式常量；`OrderStatus*` 全大写（跨 service 共享）；`ProviderStatus*` 全小写（provider 回传给 service 的语义，刻意与订单状态区分）；`GetBasePaymentType` 把复合键归一（`alipay_direct → alipay`、`card/link → stripe`）。

**金额一律走 `shopspring/decimal`**，禁止 float 运算。`currency.go` 用表驱动 `paymentCurrencyAmountUnit{apiMinorUnit, maxFractionDigits}` 区分 0/2/3 位小数币种（JPY/KRW 为 0，KWD/BHD 为 3，ISK/UGX 为 Stripe 遗留特例 `apiMinorUnit=2, maxFractionDigits=0`）。`fee.go` 手续费按币种精度 `RoundUp` 向上取整。

**加密降级**：`crypto.go` 的 AES-256-GCM `Encrypt/Decrypt` 已标记 `Deprecated`——provider 配置现以明文 JSON 存储，仅保留为旧记录读路径 fallback。`wire.go` 用命名类型 `EncryptionKey []byte` 规避 Wire 对 `[]byte` 的歧义，并拒绝自动生成的 TOTP key（重启会变，静默破坏 resume token）。

## Flow

**创建支付（选择实例）**：

1. `service.PaymentService` 调 `loadBalancer.SelectInstance(ctx, providerKey, paymentType, strategy, orderAmount)`；`providerKey` 传空串表示**跨 provider 负载均衡**（EasyPay + 官方 Alipay 同抢 `alipay` 流量）。
2. `queryEnabledInstances`：ent 查 `PaymentProviderInstance`（`enabled=true`，按 `sort_order` 升序），按 `InstanceSupportsType` 过滤；`stripe` 特例按 `provider_key` 匹配（其 `supported_types` 存的是 card/link 子类型）。
3. `attachDailyUsage`：一次 `GROUP BY provider_instance_id` + `SUM(pay_amount)` 批量取当日用量，**含 PENDING**（防超卖）。
4. `filterByLimits`：剔除 `singleMin/singleMax` 越界与 `dailyLimit - used < orderAmount` 的实例；全被剔除时降级为全量候选（让上游自己拒）。
5. `pickByStrategy` → `buildSelection`：`decryptConfig` 先按明文 JSON 解析，失败再走遗留 AES 分支，仍失败则告警并返回空 map（保证服务不中断，等管理员重填）。
6. 产出 `InstanceSelection{InstanceID, ProviderKey, Config, SupportedTypes, PaymentMode}`，交给 `provider.CreateProvider`。

**Webhook**：`registry.GetProvider(type)` / `GetProviderByKey(key)` 取验证器。

**Context 钩子**：`WithWxpayJSAPIAppID` 把期望 AppID 注入 ctx，`queryEnabledInstances` 据此只保留 `mpAppId`/`appId` 匹配的 wxpay 实例（JSAPI 必须同 AppID 才能 prepay）。

## Integration

**被消费**：`internal/service`（`payment_service.go`、`payment_order.go`、`payment_refund.go`、`payment_webhook_provider.go`、`payment_order_lifecycle.go`、`payment_fulfillment.go`；`payment_resume_service.go` 用 `visibleMethodLoadBalancer` 装饰器包住 `LoadBalancer` 做可见方式过滤）、`internal/handler`（`payment_handler.go`、`payment_webhook_handler.go`、`auth_wechat_oauth.go`）、`cmd/server/wire_gen.go`。

**依赖**：`ent`（`PaymentProviderInstance`、`PaymentOrder`）、`internal/config`（`Totp.EncryptionKey`）、`internal/pkg/errors`、`shopspring/decimal`、`google/wire`。

**关键导出**：`Provider` 及扩展接口、`Registry`、`LoadBalancer`/`DefaultLoadBalancer`、`InstanceSelection`、`CreatePaymentRequest/Response`、`PaymentNotification`、`RefundRequest/Response`、`AmountToMinorUnit`/`MinorUnitToAmount`、`CalculatePayAmountForCurrency`、`ProviderSet`。
