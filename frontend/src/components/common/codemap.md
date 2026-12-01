# frontend/src/components/common/

## Responsibility

跨业务域的 **Shared Component Library**：通用 UI 原子/分子组件（表格、弹窗、分页、选择器、输入、Toast、骨架屏）、平台与分组展示徽章、公告与版本提示等横切 UI。不含业务状态，只通过 props/emits/slots 与外部交互。

## Design

- **Barrel + 深引用双通道**：`index.ts` 只导出 10 个稳定组件（`DataTable`、`Pagination`、`BaseDialog`、`ConfirmDialog`、`StatCard`、`Toast`、`LoadingSpinner`、`EmptyState`、`LocaleSwitcher`、`ExportProgressDialog`）与 `Column` 类型；其余组件按路径直接 import，避免 barrel 膨胀。
- **`Column` 契约**（`types.ts`）：`{ key, label, sortable?, class?, formatter? }` 是 `DataTable` 与所有列表页之间的唯一数据契约。
- **`BaseDialog` 作为弹窗基类**：`Teleport to="body"` + `Transition` + 焦点管理（`previousActiveElement` 恢复）+ `openDialogs: Set<string>` 全局栈 + `dialogIdCounter` 唯一 `aria-labelledby`；`width: 'narrow'|'normal'|'wide'|'extra-wide'|'full'` 五档。`ConfirmDialog` / `ExportProgressDialog` / 各业务 Modal 均以它为壳。
- **`DataTable` 是复合组件**：内部封装 `@tanstack/vue-virtual` 虚拟滚动、`Intl.Collator` 排序、localStorage 排序持久化（`sortStorageKey`）、受控行选择（`selectedKeys` + `update:selectedKeys`/`selectionChange`）、操作列自动折叠（`expandableActions` + 实测按钮总宽）、以及 **移动端卡片降级**（`matchMedia('(min-width: 768px)')` 切换表格/卡片两套模板）。
- **虚拟滚动兜底**：覆写 `observeElementRect` 丢弃 `height <= 0` 读数 + `initialRect` 兜底高度，根治「整表空白」（源码注释详述根因）。
- **受控组件统一模式**：`modelValue` + `update:modelValue`（`Input`/`TextArea`/`Toggle`/`Select`/`ProxySelector`/`ImageUpload`），或 Vue 3.4 `defineModel`（`UpstreamRequestIdHeaderField` 等）。
- **展示型徽章族**：`GroupBadge` / `GroupOptionItem` / `GroupCapacityBadge` / `PlatformIcon` / `PlatformTypeBadge` / `ModelIcon` / `StatusBadge` / `QuotaBadge` 全部为纯 computed 派生样式，无副作用。
- **`Select` 的 portal 方案**：下拉 `Teleport to="body"` + `instanceId` class 隔离 + 动态 `dropdownStyle` 定位，规避父级 `overflow`/stacking context 裁剪。

## 文件清单

| 分组 | 文件 |
|---|---|
| 表格/分页 | `DataTable.vue`(1152) `Pagination.vue` `SearchInput.vue` `AutoRefreshButton.vue` `DateRangePicker.vue` |
| 弹窗 | `BaseDialog.vue` `ConfirmDialog.vue` `ExportProgressDialog.vue` `AnnouncementPopup.vue` |
| 表单控件 | `Input.vue` `TextArea.vue` `Toggle.vue` `Select.vue`(639) `ImageUpload.vue` `ProxySelector.vue`(420) |
| 分组/平台 | `GroupBadge.vue` `GroupOptionItem.vue` `GroupCapacityBadge.vue` `GroupSelector.vue` `PlatformIcon.vue` `PlatformTypeBadge.vue` `ModelIcon.vue` `GrokFreeIcon.vue` |
| 状态/反馈 | `Toast.vue` `LoadingSpinner.vue` `Skeleton.vue` `EmptyState.vue` `StatusBadge.vue` `StatCard.vue` `HelpTooltip.vue` `NavigationProgress.vue` |
| 业务横切 | `AnnouncementBell.vue`(477) `VersionBadge.vue`(954) `SubscriptionProgressMini.vue` `MonitorQuotaView.vue` `LocaleSwitcher.vue` `ProxyAdBanner.vue` |
| IP 地理 | `IpGeoCell.vue` `IpGeoBatchToolbar.vue` |
| 类型/文档 | `types.ts` `index.ts` `README.md` |

## Flow

1. **列表页 → DataTable**：父级传 `columns` + `data` + `loading`，用 `#cell-{key}` 具名插槽渲染自定义单元格（插槽参数 `{ row, value, expanded }`）；`#empty` 覆盖空态。
2. **排序**：`serverSideSort=false` 时内部 `sortedData` 计算；`true` 时只 `emit('sort', key, order)` 交给服务端。
3. **选择**：`selectable` + `selectedKeys` 受控；`toggleRowSelection` / `toggleAllVisible` 后 `emit('update:selectedKeys')` 与 `emit('selectionChange')`，跨页 key 保留。
4. **弹窗**：`show` 变化 → `watch` 挂载/卸载全局 keydown（Esc）与焦点陷阱 → 遮罩 `@click.self` 或关闭按钮 `emit('close')`。
5. **Toast**：`Toast.vue` 从 store 读 `toasts` 数组，`TransitionGroup` 渲染 + `duration` 驱动进度条动画，`removeToast(id)` 出栈。
6. **公告**：`AnnouncementBell`（顶栏铃铛，读 `useAnnouncementStore`）→ 点击后 `AnnouncementPopup` 展示 `announcementStore.currentPopup`，`preview` 模式可脱离 store 渲染草稿。
7. **搜索**：`SearchInput` 用 `useDebounceFn`（默认 300ms）把 `update:modelValue` 与 `search` 事件解耦。

## Integration

- **被消费**：几乎所有 `views/**` 与 `components/**`（`DataTable` 被 `AccountsView`/`UsersView`/`UsageView`/`AdminOrdersView` 等复用；`BaseDialog` 被全部业务 Modal 复用；`GroupBadge` 被 `GroupSelector`/`UserApiKeysModal`/`MonitorKeyPickerDialog` 复用）。
- **依赖**：`vue-i18n`（全组件 `useI18n`，文案 key 集中在 `locales/`）、`@/stores`（`useAppStore`/`useAuthStore`/`useAnnouncementStore`/`useSubscriptionStore`）、`@/components/icons/Icon.vue`（统一图标入口）、`@/utils`（`format`、`peak-rate`、`planType`、`platformColors`、`sanitize`、`ipGeoLookup`、`featureFlags`、`subscriptionQuota`）、`@vueuse/core`（`useDebounceFn`、`useIntervalFn`）。
- **关键 API**：`MonitorQuotaView` 消费 `@/api/admin/channelMonitor` 的 `MonitorQuotaSnapshot`/`MonitorQuotaTier`；`IpGeoCell`/`IpGeoBatchToolbar` 消费 `@/utils/ipGeoLookup` 的 `fetchOne`/`fetchBatch`/`getEntry`。
- **文档**：`README.md` 记录 `DataTable` 的 props/slots 用法示例，是新增列表页的参考模板。
