# frontend/src/api/admin/

## Responsibility

管理端 API Client 子层（Admin API Client）。把 `/api/v1/admin/**` 的 REST 契约按业务域拆成 35 个模块，覆盖用户、分组、渠道、账号、代理、兑换码、订阅、支付、风控、运维监控、备份、插件、系统升级等全部后台能力，并通过 `index.ts` 聚合为单一 `adminAPI` 门面。

## Design

- **门面 + 具名导出双通道**：`index.ts` 同时导出 `adminAPI`（嵌套对象，`adminAPI.users.list()`）与扁平具名导出（`usersAPI`、`groupsAPI`…），并 `export type` 转发跨组件复用的 DTO（`AuditLog`、`ErrorPassthroughRule`、`TLSFingerprintProfile`、`PluginInstallation` 等）。
- **命名约定**：文件名为业务域单数/复数（`users.ts`、`groups.ts`、`channels.ts`），导出 `xxxAPI` 对象 + `export default`；`ops.ts`、`settings.ts` 因体量巨大（1372 / 1651 行）以 `// ====================` 分节组织。
- **条件请求（ETag）**：`accounts.ts` 的 `listWithEtag()` / `getUpstreamBillingRatesWithEtag()` 返回 `{ notModified, etag, data }`，用 `If-None-Match` + `validateStatus` 接受 304，避免大列表重复传输。
- **取消与并发**：列表类函数普遍接受 `options?: { signal?: AbortSignal }`，配合 view 的 `onUnmounted` 取消在途请求。
- **纯函数归一化器**：`settings.ts` 导出 `normalizePlatformQuotasMap` / `sanitizeAccountSchedulingThresholdsMap` / `normalizeAccountSchedulingThresholdsMap` 等，把后端可能缺字段的配置收敛成前端稳定形状。
- **实时通道**：`ops.ts` 除 REST 外提供 `subscribeQPS(onMessage, options)` WebSocket 订阅（`Sec-WebSocket-Protocol: ["sub2api-admin", "jwt.<token>"]`，因浏览器无法给 WS 设 Authorization 头），带重连退避、心跳观测、`OPS_WS_CLOSE_CODES.REALTIME_DISABLED = 4001` 致命关闭码与 `OpsWSStatus` 状态机。
- **非 barrel 模块**：`adminAccessKeys.ts`（Admin Access Key 权限策略）与 `claudeResetCredits.ts`（Claude 重置额度）刻意不进 `index.ts`，由 `composables/useAdminAccessKeyPermissions.ts`、`components/account/ClaudeResetCreditsCell.vue` 深导入，避免污染主门面。

### 模块分组（35 个业务模块 + `index.ts`）

| 分组 | 模块 |
|---|---|
| 核心资源 | `users` / `groups` / `channels` / `accounts` / `proxies` / `apiKeys` / `userAttributes` |
| 计费与营销 | `subscriptions` / `payment` / `redeem` / `promo` / `affiliates` |
| 平台适配 | `gemini` / `antigravity` / `grok` / `cnProviders` / `claudeResetCredits` / `tlsFingerprintProfile` |
| 监控与运维 | `ops` / `channelMonitor` / `channelMonitorTemplate` / `scheduledTests` / `dashboard` / `usage` / `audit` |
| 治理与安全 | `riskControl` / `compliance` / `errorPassthrough` / `adminAccessKeys` / `settings` |
| 系统与数据 | `system` / `backup` / `dataManagement` / `plugins` / `announcements` |

## Flow

1. View 调用 `adminAPI.<domain>.<fn>(...)` 或 `import { xxxAPI } from '@/api/admin'`。
2. 请求经 `@/api/client` 的 `apiClient` 发出（自动带 Bearer、`Accept-Language`、GET `timezone`、`X-Admin-UI-Request`）。
3. 响应被拦截器解包为裸 `data`；`code !== 0` 抛结构化错误，由 view 用 `extractApiErrorMessage` 转 i18n 提示。
4. 写操作（create / update / delete / toggleStatus / batch*）返回更新后的实体或 `{ message }`，view 就地替换列表项或重新拉取。
5. `ops.ts` 的 `subscribeQPS` 返回 `() => void` 取消函数，view 在 `onUnmounted` 调用以关闭 socket 并停止重连。

## Integration

- **被消费**：`views/admin/**`（几乎全部）、`views/admin/ops/components/**`、`components/admin/**`、`stores/adminSettings.ts`、`stores/adminCompliance.ts`。
- **依赖**：`@/api/client`、`@/types`、`@/constants/channel`；`channelMonitor.ts` 的 `Provider` / `MonitorStatus` 类型被用户端 `@/api/channelMonitor.ts` 反向复用。
- **跨域协作**：`dashboard.ts` 与 `usage.ts` 共享统计口径；`groups.ts` 的 `getModelAllowlistCandidates()` 供 `views/admin/modelAllowlistCandidates.ts` 做请求竞态守卫；`compliance.ts` 的 423 语义由 `client.ts` 拦截器转成 `admin-compliance-required` 事件。
- **关键端点族**：`/admin/settings/*`（含 email templates、cooldown、rate limit、rectifier、beta policy、web search emulation）、`/admin/ops/*`（overview / trend / error / alert / runtime log）、`/admin/accounts/*`（含 OAuth exchange、quota probe、scheduled tests）、`/admin/plugins/*`（上传 File、启用/禁用、UI session）。
