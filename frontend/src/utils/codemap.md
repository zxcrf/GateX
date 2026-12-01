# frontend/src/utils/

## Responsibility

Utility Layer（工具层）：46 个无 UI 依赖的模块，承载格式化、校验、错误解析、特性开关、领域计算与浏览器能力封装。绝大多数是纯函数，可脱离 Vue 运行时单测；少数模块持有模块级单例缓存（`ipGeoLookup`、`tencentCaptcha`、`stableObjectKey`）或读取 Pinia store（`featureFlags`）。本层是 views/components 与 `@/api` 之间的适配与规约层，不发起业务请求（`ipGeoLookup` 的第三方 geo 查询除外）。

## Design

按职责聚为六簇：

| 簇 | 模块 |
|---|---|
| 格式化/展示 | `format.ts`(449L)、`formatters.ts`、`maskApiKey.ts`、`platformColors.ts`(350L)、`errorBadges.ts`、`latencyHealth.ts`、`proxyExpiry.ts`、`planType.ts`、`billingMode.ts`、`siteBillingMode.ts`、`usageServiceTier.ts`、`usageRequestType.ts`、`imageUsage.ts`、`peak-rate.ts`、`pricing.ts`、`usagePricing.ts`、`subscriptionQuota.ts`、`keyGroupProviders.ts` |
| 错误处理 | `apiError.ts`、`authError.ts`、`errorCategory.ts` |
| 安全/校验 | `sanitize.ts`、`url.ts`、`registrationEmailBlacklist.ts`、`registrationEmailPolicy.ts` |
| 开关/配置 | `featureFlags.ts`(231L)、`tablePreferences.ts`、`openaiWsMode.ts`、`geminiExplicitCache.ts`、`codexAuthConfig.ts`、`codexCatalogConfig.ts` |
| 领域计算 | `rechargeBonus.ts`(217L)、`accountQuota.ts`、`accountSelection.ts`、`accountUsageRefresh.ts`、`oauthAffiliate.ts`、`ccswitchImport.ts` |
| 浏览器/DOM | `device.ts`、`branding.ts`、`floatingPanel.ts`、`embedded-url.ts`、`tencentCaptcha.ts`、`ipGeoLookup.ts`、`stableObjectKey.ts`、`usageLoadQueue.ts` |

关键约定：

- **命名即语义**：`format*` 返回展示字符串，`get*` 读配置/派生值，`is*/has*` 返回布尔，`build*` 拼装字符串（URL/TOML/deeplink），`resolve*` 做多来源优先级裁决，`normalize*` 做输入收敛。
- **可注入环境以便测试**：`detectMobileDevice(env)`、`detectIOSDevice(env)` 接受 `{ navigator, matchMedia }`；`resolveFeatureFlag(settings, flag)` 是 `isFeatureFlagEnabled` 的纯函数内核，避免测试时拉起 Pinia。
- **常量即协议**：`BILLING_MODE_TOKEN/PER_REQUEST/IMAGE/VIDEO`、`OPENAI_WS_MODE_*`、`EXPIRY_WARN_DAYS=7`、`MAX_RECHARGE_BONUS_TIERS=20`、`COMMON_ERROR_STATUS_CODES` 均导出，供 UI 与校验共用。
- **类型守卫**：`isUsageRequestType`、`isRechargeBonusMinAmountValid`、`isPrivateIp` 收窄 `unknown`。
- **模块级单例**：`ipGeoLookup` 用 `reactive(new Map())` + localStorage（key `sub2api:ip-geo-cache:v1`，TTL 24h，批量 50/片）；`tencentCaptcha` 缓存 SDK loader Promise 并区分 cn/intl 两套脚本与构造签名；`stableObjectKey` 用 `WeakMap` + 全局自增 seed 生成稳定 key，不污染业务对象。
- **与后端镜像**：`errorCategory.mapErrorCategory` 显式镜像 `backend/internal/service/ops_user_error.go` 的 `MapUserErrorCategory`，两处须同步修改。

## Flow

1. **展示链路**：组件拿到后端 DTO → `format.ts` / `imageUsage.ts` / `latencyHealth.ts` 等纯函数 → 内部经 `i18n.global.t` 取文案 → 返回字符串或 Tailwind class → 模板渲染。
2. **错误链路**：axios 拦截器 reject 出 `{ status, code, reason, message, metadata }` → `extractApiErrorCode`（优先 `reason` 字符串）→ `extractApiErrorMetadata` 取插值参数 → `extractI18nErrorMessage` 尝试 `t(key)` 命中则翻译、否则回退原文 → `extractApiErrorMessage` 输出用户文案。
3. **开关链路**：`window.__APP_CONFIG__` → `appStore.initFromInjectedConfig()` 写入 `cachedPublicSettings` → `resolveFeatureFlag` 按 `opt-in`/`opt-out` 处理 `undefined` → `makeSidebarFlag` 产出 `() => boolean` 供 `AppSidebar.NavItem.featureFlag` 过滤菜单。
4. **分页链路**：`tablePreferences` 读注入配置 `table_default_page_size` / `table_page_size_options` → 夹取到 `[5, 1000]` 并对齐到最近选项 → 供 `usePersistedPageSize` 与 `useTableLoader` 使用。

## Integration

- 依赖：`@/types`、`@/i18n`、`@/constants/*`（`platformCatalog`、`channelMonitor`、`account`）、`@/stores/app`（仅 `featureFlags`）、`dompurify`（`sanitize.ts`）。
- 被消费热度（`from '@/utils/x'` 计数）：`apiError` 50、`format` 46、`platformColors` 17、`featureFlags` 16、`oauthAffiliate` 15、`url` 13。
- 测试：`__tests__/` 下 36 个 spec，覆盖 `featureFlags`、`tablePreferences`、`rechargeBonus`、`registrationEmailPolicy`、`ipGeoLookup`、`floatingPanel` 等；纯函数设计使这些用例无需挂载组件。
- 新增特性开关须同步 11 处（后端 6 + 前端 5），清单写在 `featureFlags.ts` 文件头注释中，后端有 drift test 兜底。
