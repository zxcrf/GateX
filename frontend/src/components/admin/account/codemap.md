# frontend/src/components/admin/account/

## Responsibility

管理端账号页（`AccountsView`）的 **Page-Level Action Components**：表格工具栏与筛选栏、行内操作菜单、批量操作条、账号测试/统计/重新授权弹窗、定时测试面板、数据导入弹窗。与 `components/account/` 的分工是：本目录管「页面动作与编排」，`components/account/` 管「账号领域展示与表单」。

## Design

- **工具栏三件套**：`AccountTableActions`（`props: ['loading']` + `emits: ['refresh','create']`，最简契约）、`AccountTableFilters`（`searchQuery` + `filters: Record<string, any>` 双 `update:*` 事件，内部 `updatePlatform`/`updateType`/`updateStatus`/`updatePrivacyMode`/`updateGroup` 五个 setter 各自 `emit('update:filters', { ...filters, key: value })` 做不可变更新）、`AccountBulkActionsBar`。
- **`AccountBulkActionsBar` 是批量动作总线**：props `selectedIds` / `totalResults` / `selectingAll` / `allResultsSelected`，emit 10 个语义事件（`delete`/`edit-selected`/`edit-filtered`/`clear`/`select-page`/`select-all-results`/`toggle-schedulable`/`reset-status`/`refresh-token`/`probe-upstream-billing`），把「选中集 vs 全量筛选集」两种作用域显式建模。
- **`AccountActionMenu` 是锚点定位浮层**：`props: { show, account, anchorRect: DOMRect | null }`，用外部传入的 `DOMRect` 定位（避免内部测量），emit 11 个动作（`test`/`stats`/`schedule`/`duplicate`/`reauth`/`refresh-token`/`recover-state`/`reset-quota`/`set-privacy`/`create-spark-shadow`）。
- **弹窗复用与分叉**：`AccountTestModal`（1065 行）与 `AccountStatsModal`（713 行）在本目录有一份**管理端增强版**，与 `components/account/` 同名组件并存（后者更轻）；`ReAuthAccountModal`（751 行）复用 `components/account/OAuthAuthorizationFlow.vue` 并并行持有 5 个 OAuth composable（`useAccountOAuth`/`useOpenAIOAuth`/`useGeminiOAuth`/`useAntigravityOAuth`/`useGrokOAuth`）。
- **`ScheduledTestsPanel` 是内嵌面板而非 Modal**：`props: { show, accountId, modelOptions: SelectOption[] }`，内部管理 `plans`/`results`/`expandedPlanId` 与 `resultsRequestId` 竞态令牌。
- **`ImportDataModal` 是文件导入器**：`dragDepth` 计数实现拖拽高亮（`dragActive`），`files: File[]` 多文件，`hasCreatedData` 标记是否已产生数据以切换后续 UI。

## 文件清单

| 文件 | 行数 | 关键 props → emits |
|---|---|---|
| `AccountTableActions.vue` | — | `loading` → `refresh`/`create` |
| `AccountTableFilters.vue` | — | `searchQuery`/`filters`/`groups` → `update:searchQuery`/`update:filters`/`change` |
| `AccountBulkActionsBar.vue` | — | `selectedIds`/`totalResults`/`selectingAll`/`allResultsSelected` → 10 个动作事件 |
| `AccountActionMenu.vue` | — | `show`/`account`/`anchorRect` → 11 个动作事件 |
| `AccountTestModal.vue` | 1065 | `show`/`account` → `close` |
| `AccountStatsModal.vue` | 713 | `show`/`account` → `close` |
| `ReAuthAccountModal.vue` | 751 | `show`/`account` → `close`/`reauthorized(account)` |
| `ScheduledTestsPanel.vue` | 695 | `show`/`accountId`/`modelOptions` → `close` |
| `ImportDataModal.vue` | 326 | `show` → `close`/`imported` |

## Flow

1. **筛选**：`AccountTableFilters` 的 `update:filters` → `AccountsView` 合并到 `filters` ref → 触发查询；`update:searchQuery` 走防抖。
2. **行内动作**：点行尾「更多」→ `AccountsView` 记录 `anchorRect` 并打开 `AccountActionMenu` → 选中某项 emit 语义事件 → 父级分派到对应 Modal（`AccountTestModal`/`AccountStatsModal`/`ScheduledTestsPanel`/`ReAuthAccountModal`）。
3. **批量**：`AccountBulkActionsBar` 的 `select-page` / `select-all-results` 切换选中作用域 → `edit-selected` 打开 `components/account/BulkEditAccountModal`（`target.mode='selected'`），`edit-filtered` 传 `target.mode='filtered'` + `filters` + `previewCount`。
4. **重新授权**：`ReAuthAccountModal` 按 `account.platform` 选择对应 OAuth composable → 渲染 `OAuthAuthorizationFlow`（`showProjectId`/`showCookieOption` 等按平台裁剪）→ 成功后 `emit('reauthorized', account)`。
5. **定时测试**：`ScheduledTestsPanel` 打开即拉 `plans`，展开某 plan 时按 `resultsRequestId` 拉 `results`，创建/删除后本地重载。
6. **导入**：`ImportDataModal` 拖入文件 → `adminAPI` 导入 → `emit('imported')` → 父级重载。

## Integration

- **被消费**：`views/admin/AccountsView.vue`（唯一页面级消费者，同时消费 `components/account/` 的 Cell 与 CRUD Modal）。
- **依赖**：`@/api/admin`（`adminAPI`、`AdminDataImportResult`/`AdminDataPayload`）、`@/components/account/OAuthAuthorizationFlow.vue`、`@/composables`（`useAccountOAuth` 系列）、`@/components/common`（`BaseDialog`/`Select`/`SearchInput`）、`@/constants/platforms`（`CONCRETE_PLATFORM_OPTIONS`）、`@/stores/app`、`@/types`（`Account`/`AdminGroup`/`ScheduledTestPlan`/`ScheduledTestResult`/`AuthInputMethod`）。
- **测试**：`__tests__/ReAuthAccountModal.grok.spec.ts`；`views/admin/__tests__/AccountsView.sparkShadow.spec.ts`、`AccountsView.lite.spec.ts`、`platformFilterCatalogUsage.spec.ts` 覆盖本目录组件与 `AccountsView` 的集成行为。
