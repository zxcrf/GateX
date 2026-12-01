# frontend/src/components/user/

## Responsibility

用户侧（非管理端）的 **Shared Cell & Modal Components**：用量/成本/并发/配额等只读展示单元格、错误请求表格与详情弹窗、用户属性表单与属性定义管理弹窗、渠道监控详情弹窗。是 `views/user/*` 与部分 `views/admin/*` 的复用层。

## Design

- **纯展示 Cell 族**（无状态、无请求）：`PlatformCostCell`（`usage?: PlatformUsage`）、`UserConcurrencyCell`（`current`/`max` → 三档色：满=红/占用=黄/空闲=灰）、`UserPlatformQuotaCell`（`quotas?: PlatformQuotaItem[]`，按 `listPlatformIds()` 顺序排序，只显示「至少一档限额非空」的平台）、`PlatformUsageBreakdown`（`today`/`total`/`byPlatform`，用 `OTHER_THRESHOLD = 0.0001` 把「总值 − 各平台之和」补成「其他」行，保证 tooltip 加总与列首一致）。
- **数据自取型**：`MonitorDetailDialog`（`monitorId` → `@/api/channelMonitor` 拉 `UserMonitorDetail`，用 `requestVersion` 递增做竞态防护）、`UserErrorDetailModal`（`errorId` → `getMyErrorDetail`，`watch` 的 `onCleanup` 里 `requestVersion++` 取消过期响应）。
- **表格容器**：`UserErrorRequestsTable` 是 `common/DataTable` 的业务封装，接 `rows`/`total`/`loading`/`page`/`pageSize`/`visibleColumnKeys`（列设置裁剪），emit `update:page`/`update:pageSize`/`sort`/`ipGeoBatchFailed`，内部用 `mapErrorSortKey` 把列 key 映射为后端排序字段。
- **属性系统双组件**：`UserAttributeForm`（`userId?` + `v-model:modelValue: UserAttributeValuesMap`，按 `adminAPI.userAttributes.listEnabledDefinitions()` 动态渲染 `text/textarea/number/email/url/date/select/multi_select` 八种控件）与 `UserAttributesConfigModal`（属性定义 CRUD，`attributeTypes` 常量 + `createStableObjectKeyResolver` 稳定 key）。
- **格式化复用**：`@/utils/errorBadges`（`statusCodeBadgeClass`）、`@/utils/format`（`formatDateTime`/`formatNumber`/`formatCurrency`）、`@/composables/useChannelMonitorFormat`。
- **竞态防护统一手法**：所有自取数据的组件都用「递增 `requestVersion` + 响应回来时比对」丢弃过期结果（`MonitorDetailDialog`、`UserErrorDetailModal`、`UserAttributesConfigModal`），避免快速切换 `id` 时的旧数据覆盖。
- **列可见性由父级驱动**：`UserErrorRequestsTable` 的 `visibleColumnKeys?: string[]` 让页面把「列设置」持久化在父级，表格只做过滤，不持有偏好状态。
- **IP 地理信息按需加载**：错误请求表格通过 `IpGeoCell`（单 IP）与 `IpGeoBatchToolbar`（当前页批量）接入 `@/utils/ipGeoLookup`，批量失败时 `emit('ipGeoBatchFailed')` 由页面统一提示，组件自身不弹 toast。

## 文件清单

| 分组 | 文件 | 关键 props / emits |
|---|---|---|
| 只读 Cell | `PlatformCostCell.vue` `UserConcurrencyCell.vue` `UserPlatformQuotaCell.vue` `PlatformUsageBreakdown.vue` | `usage` / `current`+`max` / `quotas` / `today`+`total`+`byPlatform` |
| 错误请求 | `UserErrorRequestsTable.vue`(204) `UserErrorDetailModal.vue` | `rows`/`total`/`loading`/`page`/`pageSize`/`visibleColumnKeys` → `update:page`/`update:pageSize`/`sort`/`ipGeoBatchFailed` |
| 用户属性 | `UserAttributeForm.vue`(201) `UserAttributesConfigModal.vue`(407) | `userId`+`modelValue` → `update:modelValue` / `show` → `close` |
| 监控详情 | `MonitorDetailDialog.vue` | `show`/`monitorId`/`title` → `close` |

## Flow

1. **用量页**：`views/user/UsageView.vue` 拉分页数据 → `UserErrorRequestsTable` 渲染 → 分页/排序事件回传父级重新请求 → 点行打开 `UserErrorDetailModal`（`update:show` 双向）。
2. **仪表盘**：`views/user/DashboardView.vue` 传 `PlatformUsage` 给 `PlatformCostCell` / `PlatformUsageBreakdown`，后者在 tooltip 内做平台费用分解。
3. **管理端用户编辑**：`components/admin/user/UserEditModal.vue` 内嵌 `UserAttributeForm`，`v-model` 收集 `UserAttributeValuesMap` 后随用户更新一起提交。
4. **属性定义管理**：`UserAttributesConfigModal` 打开时拉全量定义 → 编辑/删除走 `adminAPI.userAttributes.*` → 成功后本地重载。
5. **监控详情**：`views/user/ChannelStatusV1View.vue` 传 `monitorId` → `MonitorDetailDialog` 按 `requestVersion` 丢弃过期响应，`emit('close')` 关闭。

## Integration

- **被消费**：`views/user/UsageView.vue`、`DashboardView.vue`、`ChannelStatusV1View.vue`、`ProfileView.vue`；`views/admin/UsersView.vue`、`UsageView.vue`；`components/admin/user/UserEditModal.vue`、`components/admin/monitor/MonitorFormDialog.vue`。
- **依赖**：`@/api/admin`（`adminAPI.userAttributes`、`PlatformQuotaItem`）、`@/api/admin/dashboard`（`PlatformUsage`）、`@/api/usage`（`getMyErrorDetail`）、`@/api/channelMonitor`、`@/constants/platformCatalog`（`listPlatformIds`）、`@/components/common`（`BaseDialog`/`DataTable`/`Select`/`IpGeoBatchToolbar`/`IpGeoCell`）、`@/types`（`UserAttributeDefinition`/`UserErrorRequest`/`UserMonitorDetail`）。
- **子目录**（独立 codemap 范围）：`dashboard/`（`UserDashboardStats`/`Charts`/`QuickActions`/`RecentUsage`）、`monitor/`（`MonitorCard`/`MonitorCardGrid`/`MonitorHero`/`MonitorTimeline`/`MonitorMetricPair`/`MonitorAvailabilityRow`/`ProviderIcon`）、`profile/`（见 `profile/codemap.md`）。
