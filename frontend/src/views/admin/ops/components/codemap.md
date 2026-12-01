# frontend/src/views/admin/ops/components/

## Responsibility

运维监控页（`/admin/ops`）的组件层（Presentational + Container Components）。把 `OpsDashboard.vue` 的 865 行模板拆成 20 个可独立测试的单元：仪表盘头部、骨架屏、趋势/分布/延迟图表、错误与系统日志表格、请求与错误详情弹窗、告警规则与事件、并发与 OpenAI Token 统计卡片、运行时设置与邮件通知配置。

## Design

- **两类组件严格区分**：
  - **纯展示型（props in / emit out）**：`OpsLatencyChart`、`OpsErrorDistributionChart`、`OpsErrorTrendChart`、`OpsSwitchRateTrendChart`、`OpsThroughputTrendChart`、`OpsDashboardSkeleton`、`LogRetentionSelect`。只接收已聚合的数据点，不发起请求。
  - **自取数容器型（self-fetching）**：`OpsAlertEventsCard`、`OpsAlertRulesCard`、`OpsConcurrencyCard`、`OpsEmailNotificationCard`、`OpsOpenAITokenStatsCard`、`OpsRuntimeSettingsCard`、`OpsSystemLogTable`、`OpsDashboardHeader`。内部 `onMounted` 直接调 `opsAPI.*`，自带 loading / 分页 / 错误态，父页面只传筛选上下文。
- **弹窗契约统一**：`OpsErrorDetailsModal` / `OpsRequestDetailsModal` 用 `update:show` / `update:modelValue` 双向绑定可见性，并通过 `openErrorDetail(errorId)` 上抛「下钻到单条错误」意图，由父页面切换到 `OpsErrorDetailModal`（单数）——形成「列表 → 详情」两级弹窗。
- **头部即控制台**：`OpsDashboardHeader`（1649 行）是最大组件，接收 `overview` / `platform` / `groupId` / `timeRange` / `queryMode` / `thresholds` / `autoRefresh*` / `fullscreen` / `customStartTime` / `customEndTime`，emit 12 个事件（`update:platform`、`update:group`、`update:timeRange`、`update:queryMode`、`update:customTimeRange`、`refresh`、`openRequestDetails`、`openErrorDetails`、`openSettings`、`openAlertRules`、`enterFullscreen`、`exitFullscreen`），是典型的「受控组件 + 事件上抛」。
- **响应式降级**：宽表用 `useMediaQuery('(min-width: 768px)')` 在 `< 768px` 切换卡片视图，与 `DataTable` 行为一致。
- **共享格式化**：严重级别配色、消息截断、时间格式统一走 `../utils/opsFormatters.ts`；错误查询参数构造走 `../utils/opsErrorParams.ts`；账号名映射走 `../utils/accountNameMap.ts`。

### 文件清单（20 个组件）

| 分组 | 文件 | 形态 |
|---|---|---|
| 骨架与头部 | `OpsDashboardSkeleton.vue` | 纯展示（首屏占位，`fullscreen` 变体） |
| 骨架与头部 | `OpsDashboardHeader.vue` | 自取数 + 受控（12 个 emit，含 QPS WebSocket 订阅） |
| 图表 | `OpsThroughputTrendChart.vue` | 纯展示（吞吐趋势 + 平台/分组分解） |
| 图表 | `OpsSwitchRateTrendChart.vue` | 纯展示（切换率趋势） |
| 图表 | `OpsLatencyChart.vue` | 纯展示（延迟直方图） |
| 图表 | `OpsErrorTrendChart.vue` | 纯展示（错误趋势） |
| 图表 | `OpsErrorDistributionChart.vue` | 纯展示（错误分布） |
| 表格 | `OpsErrorLogTable.vue` | 纯展示（错误日志行渲染 + 分页事件） |
| 表格 | `OpsSystemLogTable.vue` | 自取数（系统日志、sink 健康、清理） |
| 弹窗 | `OpsRequestDetailsModal.vue` | 自取数（请求明细，emit `openErrorDetail`） |
| 弹窗 | `OpsErrorDetailsModal.vue` | 自取数（错误列表，emit `openErrorDetail`） |
| 弹窗 | `OpsErrorDetailModal.vue` | 自取数（单条错误详情） |
| 弹窗 | `OpsSettingsDialog.vue` | 自取数（高级设置 / 阈值 / 保留策略） |
| 卡片 | `OpsConcurrencyCard.vue` | 自取数（并发、账号可用性、用户并发） |
| 卡片 | `OpsOpenAITokenStatsCard.vue` | 自取数（OpenAI Token 统计，含时间范围切换） |
| 卡片 | `OpsAlertRulesCard.vue` | 自取数（告警规则 CRUD、时长、严重级别） |
| 卡片 | `OpsAlertEventsCard.vue` | 自取数（告警事件列表、分页、静默） |
| 卡片 | `OpsEmailNotificationCard.vue` | 自取数（邮件通知配置） |
| 卡片 | `OpsRuntimeSettingsCard.vue` | 自取数（运行时日志配置、重置） |
| 控件 | `LogRetentionSelect.vue` | 纯展示（`v-model` 数字，日志保留天数） |

## Flow

1. **进入**：`OpsDashboard.vue` 渲染 `OpsDashboardSkeleton`（首屏）→ 数据就绪后渲染 `OpsDashboardHeader` + 各卡片/图表。
2. **筛选传播**：用户在 Header 改平台 / 分组 / 时间范围 / 查询模式 → emit `update:*` → 父页面更新 `ref` → 作为 props 下发给图表与卡片 → 各组件 `watch` props 重新取数（自取数型）或直接重绘（纯展示型）。
3. **下钻链路**：Header `openRequestDetails(preset)` / `openErrorDetails(kind)` → 父页面打开 `OpsRequestDetailsModal` / `OpsErrorDetailsModal` → 弹窗内点击行 emit `openErrorDetail(id)` → 父页面打开 `OpsErrorDetailModal` 拉 `opsAPI.getErrorLogDetail(id)`。
4. **写操作**：`OpsAlertRulesCard` / `OpsEmailNotificationCard` / `OpsRuntimeSettingsCard` / `OpsSettingsDialog` 内部调 `opsAPI.createAlertRule` / `updateEmailNotificationConfig` / `updateRuntimeLogConfig` / `updateAdvancedSettings`，成功后本地刷新并 toast。
5. **实时数据**：`OpsDashboardHeader` 通过 `opsAPI.subscribeQPS()` 订阅 WebSocket QPS，`onBeforeUnmount` 调用返回的取消函数。

## Integration

- **依赖**：`@/api/admin/ops`（`opsAPI` + 全部 DTO：`OpsDashboardOverview`、`OpsErrorLog`、`OpsErrorDetail`、`OpsRequestDetail`、`AlertRule`、`AlertEvent`、`OpsRuntimeLogConfig`、`OpsSystemLog`、`OpsMetricThresholds`…）、`@/api`（`adminAPI`，用于分组/平台选项）、`@/stores/app`、`@/stores/adminSettings`、`@/composables/useClipboard`、`@/composables/useMediaQuery`、`@/utils/format`。
- **被消费**：`views/admin/ops/OpsDashboard.vue`（唯一父级）。
- **类型桥接**：`views/admin/ops/types.ts` 从 `@/api/admin/ops` 再导出告警/设置类型，组件统一从 `../types` 或 `@/api/admin/ops` 导入，保持 API 契约单一来源。
- **测试**：`__tests__/` 覆盖 Header 时区、告警规则时长、错误表格、Token 统计、设置弹窗 loading 等关键行为。
