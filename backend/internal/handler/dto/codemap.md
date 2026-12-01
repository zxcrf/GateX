# backend/internal/handler/dto/

## Responsibility

DTO / View Model 层 + Mapper。定义 HTTP 响应与请求体的传输结构（json tag 即前端契约），并把 `internal/service` 的领域实体转换为 DTO。

核心职责是**可见性分级**与**脱敏**：同一实体按「用户侧 / 管理侧 / 浅层」产出不同字段集，保证普通用户接口不会泄漏管理员备注、原始凭据、上游成本等内部字段。

## Design

- **三档可见性 + Shallow 变体**（`types.go`，831 行）：
  - `User` / `AdminUser`（嵌入 `User` 再扩展 `Notes`、`LastUsedAt`、`GroupRates`、`RestrictPublicGroups`）
  - `Group` / `AdminGroup`、`Account` / `AccountListItem`、`Proxy` / `AdminProxy`
  - `RedeemCode` / `AdminRedeemCode`、`UsageLog` / `AdminUsageLog`、`UserSubscription` / `AdminUserSubscription`
  - `XxxFromServiceShallow` 不展开关联集合（APIKeys、Subscriptions），避免列表接口 N+1 与体积膨胀
- **Mapper 命名约定**（`mappers.go`，38 个转换函数）：
  - `XxxFromService`（用户侧）、`XxxFromServiceShallow`（不展开关联）、`XxxFromServiceAdmin`（管理侧全量）
  - 共享字段抽 base helper 返回值类型再拷贝：`groupFromServiceBase`、`redeemCodeFromServiceBase`、`userSubscriptionFromServiceBase`、`usageLogFromServiceUser`，避免三份字段列表漂移
- **凭据脱敏**（`credentials_redact.go`）：
  - `RedactCredentials(map[string]any)` 剥离 `service.SensitiveCredentialKeys` 列出的子键，并产出 `has_<key>` 状态位
  - `isCredentialValuePresent` 把空串 / nil / false 视为未配置，其余非零类型视为已配置
  - `redactAccountManagedExtra` 处理账号 `extra` 中的托管字段；管理侧只回「是否已配置」，不回明文
- **就地本地化**（`group_localize.go`）：`Localized(acceptLanguage)` 把 `Name` / `Description` 换成 `I18n` 译文并清空译文表；`APIKey` / `RedeemCode` 委托到内嵌 `Group`。**仅用户侧调用**，管理端保留原字段与译文表供编辑表单回写。
- **可空字段包装**：`NullableTimeField` / `NullableInt64Field` 自定义 `UnmarshalJSON`，用 `Set bool` 区分「字段未提供」与「显式置 null」，支撑 PATCH 语义（见 `BatchUpdateRedeemCodeFields` / `BatchUpdateRedeemCodesRequest`）。
- **设置 DTO 分层**（`settings.go`，634 行）：
  - `SystemSettings`（管理侧全量）与 `PublicSettings`（未认证可读子集）严格分离
  - 子结构按域拆分：`OverloadCooldownSettings`、`RateLimit429CooldownSettings`、`OpenAIImagesOAuthUnavailableCooldownSettings`、`PanelRateLimitSettings`、`StreamTimeoutSettings`、`RectifierSettings`、`BetaPolicySettings`、`OpenAIFastPolicySettings`、`EmailTemplate*`、`CustomMenuItem`、`CustomEndpoint`
- **小文件按域独立**：
  - `announcement.go`（含 `service.AnnouncementTargeting` 直传）
  - `channel_monitor.go`（`ChannelMonitorExtraModelStatus`，admin 与 user 两侧共用同一结构）
  - `notify_email_entry.go`（`NotifyEmailEntry` + `NotifyEmailEntriesFromService`）
  - `recharge_bonus_tiers.go`（`RechargeBonusTier`）
- **命名约定**：json tag 全 `snake_case`；可选字段 `omitempty` + 指针；金额 `float64`、时间 `time.Time` / `*time.Time`、ID `int64`。

## Flow

1. Handler 从 service 拿到领域实体（`*service.User`、`*service.Account`、`*service.UsageLog` …）。
2. 按调用方身份选 mapper：用户侧 `dto.UserFromService`，管理侧 `dto.UserFromServiceAdmin`，列表页 `dto.AccountListItemFromAccount`。
3. Mapper 内部完成字段裁剪、凭据脱敏（`RedactCredentials`）、枚举/请求类型转字符串（`requestTypeStringPtr`）、时间归一（`timeToUnixSeconds`）、reasoning effort 分侧投影（`userFacingReasoningEffort` / `adminUpstreamReasoningEffort`）。
4. 用户侧接口再调 `Localized(c.GetHeader("Accept-Language"))` 做分组名/描述本地化。
5. Handler 把 DTO 交给 `pkg/response.Success` / `response.Paginated` 序列化，成为前端 TypeScript 类型的运行时来源。

## Integration

- **上游依赖**：仅 `internal/service`（17 处 import，领域实体与 `SensitiveCredentialKeys` / `NotifyEmailEntry` / `AnnouncementTargeting`）与 `internal/domain`（2 处）。本包不依赖 gin、不依赖 repository，是纯数据层，可独立测试。
- **被消费**：`internal/handler`（用户侧与网关）与 `internal/handler/admin`（管理侧）全部 handler；`handler/quotaview` 复用其字段语义。
- **契约意义**：DTO 的 json tag 即对外 API 契约，两个 Vue3 前端（用户端 / 管理端）的类型定义与之对齐；新增通用 DTO 字段**不会**自动获得受限管理员密钥的读取权限——受限路径走 `admin/scoped_admin_*_response.go` 的显式白名单投影。
- **测试即规格**：`*_test.go` 按行为命名，锁定脱敏与可见性边界：
  - `account_mapper_redact_test.go`、`credentials_redact_test.go`
  - `group_mapper_profit_visibility_test.go`、`group_mapper_codex_manifest_test.go`、`group_mapper_openai_fast_test.go`
  - `public_settings_injection_schema_test.go`、`mappers_deleted_user_test.go`、`api_key_mapper_last_used_test.go`
