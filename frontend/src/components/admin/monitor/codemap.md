# frontend/src/components/admin/monitor/

## Responsibility

渠道监控（Channel Monitor）管理端的 **CRUD Dialog Set + Table Cell Set**：监控项的新建/编辑表单、模板管理与批量套用、API Key 选择器、运行结果展示、筛选栏与行内操作菜单。

## Design

- **Dialog-per-action**：`MonitorFormDialog`（885 行，新建/编辑复用，`monitor: ChannelMonitor | null` 决定模式）、`MonitorTemplateManagerDialog`（模板 CRUD + 套用）、`MonitorTemplateApplyPickerDialog`（选择目标监控项批量套用）、`MonitorKeyPickerDialog`（按 provider 过滤可用 API Key）、`MonitorRunResultDialog`（`CheckResult[]` 展示）。
- **Cell-per-column**：`MonitorActionsCell`（`run`/`duplicate`/`edit`/`delete` 四动作，`running`/`duplicating` 双 loading 态）、`MonitorPrimaryModelCell`（主模型 + 配额快照）。
- **`MonitorFiltersBar` 用 `defineModel`**：`search` / `provider` / `enabled` 三个 `defineModel<T>('name', { required: true })`，父级 `v-model:search` 直接双向绑定，无需手写 `update:*`；emit `reload`/`create`/`manage-templates`/`search-input`。
- **`MonitorAdvancedRequestConfig` 是受控子表单**：`extraHeaders` / `bodyOverrideMode` / `bodyOverride` 三组 `update:*` 事件，内部维护 `HeaderRow[]` 键值行编辑。
- **格式化逻辑外置**：全部 Cell 与 Dialog 复用 `@/composables/useChannelMonitorFormat` 的 `statusLabel` / `statusBadgeClass` / `formatLatency` / `formatPercent` / `formatMonitorModel` / `providerPickerClass`，保证状态色与文案单点一致。
- **常量集中**：`@/constants/channelMonitor` 提供 `PROVIDER_*`、`API_MODE_*`、`DEFAULT_INTERVAL_SECONDS`、`DEFAULT_OPENCODE_GO_ENDPOINT` 等，Dialog 与 FiltersBar 共用同一份 provider 列表。
- **系统默认值回退**：`MonitorFormDialog` 的 `systemDefaultInterval` 优先读 `appStore.cachedPublicSettings.channel_monitor_default_interval_seconds`，为 0/未加载时回退静态常量。

## 文件清单

| 分组 | 文件 | 关键 props / emits |
|---|---|---|
| 表单 | `MonitorFormDialog.vue`(885) | `show`/`monitor` → `close`/`saved` |
| 高级配置 | `MonitorAdvancedRequestConfig.vue`(322) | `provider`/`apiMode`/`extraHeaders`/`bodyOverrideMode`/`bodyOverride` → 三组 `update:*` |
| 模板 | `MonitorTemplateManagerDialog.vue`(544) `MonitorTemplateApplyPickerDialog.vue`(181) | `show` → `updated` / `applied(affected)` |
| 选择器 | `MonitorKeyPickerDialog.vue` | `show`/`loading`/`keys`/`provider`/`userGroupRates` → `pick(key)` |
| 结果 | `MonitorRunResultDialog.vue` | `show`/`results: CheckResult[]` → `close` |
| 表格 | `MonitorFiltersBar.vue` `MonitorActionsCell.vue` `MonitorPrimaryModelCell.vue` | `defineModel` / `row`+`running`+`duplicating` / `row` |

## Flow

1. **列表 → 筛选**：`ChannelMonitorView` 持有 `search`/`provider`/`enabled` 三个 ref，`v-model:*` 绑到 `MonitorFiltersBar`；`search-input` 事件触发防抖查询。
2. **新建/编辑**：点 `create` 或 `MonitorActionsCell` 的 `edit` → 打开 `MonitorFormDialog`（`monitor=null` 为新建）→ 表单内可打开 `MonitorKeyPickerDialog` 选 key（`emit('pick', key)` 回填）→ 保存后 `emit('saved')` → 父级重载列表。
3. **模板**：`manage-templates` → `MonitorTemplateManagerDialog`（`emit('updated')` 通知任何变更）→ 模板套用走 `MonitorTemplateApplyPickerDialog`（拉 `AssociatedMonitorBrief[]`，多选后 `emit('applied', affected)`）。
4. **运行/复制**：`MonitorActionsCell` emit `run`/`duplicate`，父级维护 `running`/`duplicating` 集合回传控制按钮态；运行结果进 `MonitorRunResultDialog`。
5. **配额展示**：`MonitorPrimaryModelCell` 与 `MonitorRunResultDialog` 内嵌 `common/MonitorQuotaView`（`MonitorQuotaSnapshot`），复用 `account/UsageProgressBar` 的阈值配色与倒计时。

## Integration

- **被消费**：`views/admin/ChannelMonitorView.vue`（唯一页面级消费者）；`MonitorTemplateManagerDialog` 内部复用 `MonitorFormDialog` 的字段片段。
- **依赖**：`@/api/admin/channelMonitor`（`ChannelMonitor`/`CheckResult`）、`@/api/admin/channelMonitorTemplate`（`AssociatedMonitorBrief`）、`@/api/admin`（`adminAPI` 取 key 列表）、`@/constants/channelMonitor`、`@/composables/useChannelMonitorFormat`、`@/components/common`（`BaseDialog`/`GroupBadge`/`HelpTooltip`/`MonitorQuotaView`）、`@/utils/maskApiKey`、`@/stores/app`。
- **测试**：`MonitorActionsCell.spec.ts`（同目录）、`views/admin/__tests__/MonitorFormDialog.accountSelector.spec.ts`、`ChannelMonitorView.duplicate.spec.ts`、`ChannelMonitorView.grok.spec.ts`。
