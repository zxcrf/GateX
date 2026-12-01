# gatex-web/src/views/dashboard/parts/

## Responsibility

仪表盘的 Presentational Components 层：区间卡、趋势图、分布环、Top 10 排行、系统指标、南向 Provider 分布与抽屉、时间条、筛选条、面包屑与 drill 页框架。

本目录不持有路由、不发请求（`OpsPanels`/`SouthSection`/`ProviderDrawer` 例外，它们各自读自己的数据），只把父层算好的 `PanelView<T>` 变成 DOM。

## Design

- **统一入参形状**：几乎所有卡片收 `state: PanelView<T>`（`{ loading, error, data }`）+ `emit('retry')`，内部固定三段式：`GxSkeleton`（loading 且无数据）→ `PanelError`（error 且无数据）→ 内容。
- **失败互不牵连**：`DrillTrends`/`DrillStats`/`RangeMetrics` 同时收 tokens 与 latency 两个 state，各自 `retry-tokens`/`retry-latency`；`TokenTtftTrend` 在只有延迟读失败时仍画 token 线，把错误放在图下。
- **图表适配**：组件内 `computed<ChartSeries[]>` 把 `TrendRow[]`/`DistRow[]`/`PlatformModelStat[]` 转成 `@/components/charts` 的 `LineChart`/`BarChart`/`DonutChart` 入参；空数据返回 `[]` 而不是零线（`TokenTrend`/`TokenTtftTrend`/`DrillTrends` 都做 `some(...)` 判定）。
- **`icon.ts`**：`iconOf(name)` 把卡片 key 映射到 `GxIconName`，避免每个卡片重复写图标名。
- **`southMetrics.ts`（在 `../`）提供纯函数**：`barTone`/`TONE_CLASS`/`toneCounts`/`pctText`/`successText`/`errorsReasonKey`/`providerName`/`topModel`/`barWidth`/`tpotMs`/`ttftText`/`durationText`/`outputRateText`，`TimeBar`/`SouthSection`/`ProviderDrawer` 共用同一套阈值与文案。
- **微组件**：
  - `PercentileGrid`：百分位小表（`PercentileRow[]`），作区间卡 hint。
  - `TimeBar`：一格一桶，按 TTFT 与错误占比着色，>72 桶去间隙，附 `aria` 摘要。
  - `DashBreadcrumbs`：除末项外都是 `RouterLink`。
  - `DrillFrame`：`Page` + `PageHeader` + 面包屑 + 可选 `backTo`/`backLabel`。
- **命名**：`Dash*` 是仪表盘专属（`DashFilterBar`/`DashAlertEvents`/`DashErrorDays`/`DashBreadcrumbs`），其余按内容命名（`RangeMetrics`/`TokenTrend`/`SouthSection`/`ProviderDrawer`）。

## Flow

1. **进入**：父 Body 计算 `PanelView` 与选项列表 → props 下发。
   - `RangeMetrics` 还收 `previous`（上一窗口的 tokens/latency + `label`），用于生成对比文案。
   - `SouthSection` 收 `range`/`granularity`/`refreshToken`/`models`/`modelsLoading`/`preferred`/`fixedModel`。
   - `ProviderDrawer` 收 `provider`/`model`/`range`/`granularity`/`errors`/`percentile`。
2. **内部**：`computed` 派生 series / rows / 文案；`DashFilterBar` 自带 15s 时钟（`clock`）以判断「今日」与前进箭头是否可用，`from`/`to` 用 `dayText(ms, getZone())` 在服务端时区渲染，`rangeIssue` 校验顺序与 93 天上限。
3. **自读区块**：`OpsPanels` 用 `runPanel` 读 `getOpsSnapshot`/`getOpsLatency`/`getErrorDays`/`listOpsAlertEventsQuery`+`listOpsAlertRules`，`guard()` 捕获 `OPS_DISABLED` 后整块消失；`SouthSection` 读 `getModelProviders`，窗口超 31 天直接不请求并说明原因。
4. **离开**：`emit('retry')`、`emit('open', model|userId)`、`emit('update:range'|'update:granularity'|'refresh')`、`emit('update:sort')`、`emit('update:selected')`、`emit('close')`（`ProviderDrawer`）。`OpsPanels`/`SouthSection` 靠 `refreshToken` 跟随父层刷新。

## Integration

- **依赖**：`@/components/base`（`GxSkeleton`/`GxStatCard`/`GxSelect`/`GxTag`/`GxDrawer`/`GxTooltip`/`GxEmpty`）、`@/components/house`（`CardHeader`/`Segmented`/`formatCompact`/`formatMoney`/`formatHitRate`/`formatNumber`）、`@/components/charts`、`@/components/icons`、`@/api/adminDashboard|dashboardAdmin|ops`、`@/utils/serverZone|zoned`、`@/composables/nativeUsers`、`@/views/platform/ops/loaded`。
- **同目录依赖**：`../panel`（`PanelView`/`runPanel`）、`../dashboardMetrics`、`../dashboardRange`、`../dashboardCompare`、`../dashboardOps`、`../southMetrics`、`../PanelError.vue`、`../useDrill`（`DrillStats` 用 `DrillTotals`）。
- **跨目录复用**：`OpsPanels` 直接复用 `@/views/platform/ops/OpsThroughputCard.vue`、`OpsLatencyCard.vue`、`OpsErrorTrendCard.vue` 与 `alerts.ts`；`DashAlertEvents` 复用 `alerts.ts` 的 `lifeSeconds`/`severityTone`/`spanText`。
- **被消费**：
  - `../PlatformDashboardBody.vue`：`DashFilterBar`/`RangeMetrics`/`TokenTrend`/`TokenTtftTrend`/`ModelDistribution`/`UserRanking`/`SystemMetrics`/`OpsPanels`/`SouthSection`。
  - `../DashboardBody.vue`：`DistributionCard`/`TokenTrend`/`icon`。
  - `../DashboardModelBody.vue`/`DashboardUserBody.vue`/`DashboardUserModelBody.vue`：`DrillFrame`/`DrillStats`/`DrillTrends`/`DashFilterBar`/`SouthSection`/`ModelDistribution`。
