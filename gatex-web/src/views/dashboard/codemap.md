# gatex-web/src/views/dashboard/

## Responsibility

仪表盘的 View Layer 与组合层：我的（`/dashboard`）、全平台（`/platform/dashboard`）以及三个 drill-down 页（模型、用户、用户 × 模型）。

负责窗口（到分钟、按**服务端时区**）与桶网格的计算、把两个后端（GateX 的 `dashboardAdmin` 与 upstream 的 `adminDashboard`）的读数拼成同一张图，并把每个区块的读取/失败/重试独立编排。团队仪表盘在 `../team/TeamDashboardView.vue`，不在本目录。

## Design

- **View / Body 分离**：每个 `*View.vue` 只有 11 行——`useServerZone()` 拿到 `ready` 后才挂 `*Body.vue`。原因：窗口与桶网格必须在服务端时区已知后构建，否则「今日」会按浏览器时区切错。
- **`panel.ts` 是区块状态机**：
  - `PanelView<T>`（`loading`/`error`/`data`）是传给 `parts/*` 的唯一形状。
  - `runPanel(state, fetch, fallback, memo?)` 中止旧请求、失败即清空 `data`（旧窗口的数据不能冒充新窗口）、`Memo<T>` 按 key 缓存（切回小时/天不重发）。
  - `idlePanel()` 表示「当前没有问题可问」（如地址里没有 model）。
- **`useDrill.ts`**：三个 drill 页共用的 composable，参数 `{ scope, keyId?, enabled?, extraQuery? }`，返回 `range`/`granularity`/`readToken`/`busy`/`summary`/`latTrend`/`models`/`totals`/`rows`/`latRows`/`setRange`/`refresh`/`windowQuery`/`homeQuery`。`enabled()` 为假时全部 `idlePanel`；`totals` 的 rpm/tpm 用「窗口起点到 min(end, now)」的分钟数折算。
- **`dashboardRange.ts` 纯函数层**：`PRESETS`/`presetRange`/`rollingRange`/`pickedRange`/`shiftRange`/`rangeIssue`/`hourlyAllowed`（≤7 天才允许小时粒度）/`gatexWindow`（半开区间 `start_time`/`end_time`）/`upstreamDays`（整日、end 含当天）/`bucketKeys`/`windowTrend`（把整日的小时桶裁回窗口）/`rangeQuery`/`rangeFromQuery`/`refreshedRange`/`rangeText`。全部在 `utils/serverZone` 的时区里。
- **`dashboardMetrics.ts` 纯计算**：`totalsOf`/`sumModels`（窗口数字 = 模型分布各行之和）/`trendRows`（把 upstream tokens 与 GateX latency 按同一 bucket key 合并，缺桶补零）/`tokensPerSecond`/`tpotShown`/`tpotText`/`rateOfTpot`/`latencyRows`/`rateRow`/`formatTokens`/`msText`/`rateText`/`DASH`。
- **`dashboardSources.ts`**：模型分布与 token 趋势的**唯一**数据源切换点（`readModels` → GateX `/admin/dashboard/models`，到分钟；`readTrend` → upstream 整日趋势），换源只改这里。
- **`dashboardCompare.ts`**：区间卡的对比文案（`percentChangeHint`/`pairChangeHint`/`rateChangeHint`/`formatPercentChange`），纯文本，上一期为 0 或缺失时只给「环比 -」。
- **`dashboardOps.ts`**：把 dashboard 窗口映射成 ops 查询（`opsWindow` 截到 30 天并保留末端、`opsQuery`/`opsAlertsQuery`/`zonedBucketLabel`/`longWindow`/`alertRows`）。
- **`southMetrics.ts`**：南向分布的阈值与文案（`barTone`/`TONE_CLASS`/`toneCounts`/`SOUTH_MAX_DAYS = 31`/`SOUTH_RANGE_REASON`/`errorsReasonKey`/`pctText`/`successText`/`providerName`/`topModel`/`barWidth`）。
- **`userId.ts`**：路由参数 → upstream user id 的严格解析（`-5`/`0x10`/`1e3`/`007`/` 5` 都不是 id，返回 0）。
- **`DashboardTabs.vue`**：全平台 / 团队 / 我的三个视图的切换（各自是带角色守卫的路由），顺序即默认落点；只有一个视图时不渲染 tab。

## Flow

1. **进入**：`route.query`（`range`/`start`/`end`/`granularity`/`model`/`sort_by`/`key`）→ `rangeFromQuery()` → `range` ref；`watch([range, granularity, model, sort])` 立刻 `router.replace()` 回写地址（滚动窗口保持 `range=24h` 这种命名形式，刷新时按当前时钟重算）。
2. **读取**：`loadWindow()` 并发 `runPanel` 各区块（`readTrend`/`getLatencySummary`/`getLatencyTrend`/`readModels`/`getUsersRanking` + 上一窗口的 `prevModels`/`prevSummary`）；`getPlatformStats`/`getActiveMembers` 是「现在」，不随窗口变。
3. **下发**：`totals`/`trendView`/`previous` 等 `PanelView` → `parts/RangeMetrics`、`TokenTrend`、`TokenTtftTrend`、`ModelDistribution`、`UserRanking`、`SystemMetrics`、`OpsPanels`、`SouthSection`；`DashFilterBar` 收 `range`/`granularity`/`busy`，emit `update:range`/`update:granularity`/`refresh`。
4. **我的**：`DashboardBody` 只读成员端点（`/usage/stats`、`/usage/dashboard/snapshot-v2`、`/models`、`/keys`、`/groups/available`），按 key 逐个读分布（5 个一批，全失败才算失败），选择项级联收窄（分组 → key → 模型）。
5. **离开 / 下钻**：`openModel(m)` → `/platform/dashboard/models?model=…`；`openUser(id)` → `/platform/dashboard/users/:id`；`DashboardUserBody` 再 `openModel` → `/users/:id/models`。drill 页用 `d.windowQuery()` 把窗口带下去、`d.homeQuery()` 作为面包屑回程。
6. **刷新**：`refresh()` 清缓存但保留「上一窗口」（在过去，不会变）；滚动窗口或「今日」按当前时钟重算，固定窗口原地重读并 `opsToken++` 让 ops 面板重读。

## Integration

- **依赖**：`@/api/adminDashboard`、`@/api/dashboardAdmin`、`@/api/usageDashboard`、`@/api/usageRecords`、`@/api/groups`、`@/api/keys`、`@/api/ops`、`@/api/admin`（`ResolvedNativeUser`）、`@/utils/serverZone`、`@/utils/zoned`、`@/composables/nativeUsers`、`@/views/platform/ops/loaded`（`Loaded`/`num`/`orDash`）、`@/stores/features|session`、`@/navigation/home`。
- **被消费**：`@/router/routes.ts` 挂载 5 条路由；`DashboardTabs.vue` 被 `../team/TeamDashboardView.vue` 复用；`PanelError.vue` 被 `../platform/ops/*`、`../usage/*`、`../platform/RoutingView.vue` 复用；`parts/` 全部子组件只服务本目录。
- **关键契约**：窗口是半开区间 `[start, end)`；upstream 读整日、GateX 读到分钟，两者差异只在 `dashboardRange.ts` 与 `dashboardSources.ts` 处理；每个区块必须能独立失败（`PanelView` + `PanelError` + 自己的 retry）。
- **测试**：`__tests__/` 覆盖 `dashboardRange`、`dashboardCompare`、`dashboardPeriod`、drill 导航、ops 面板、南向分布与抽屉、时区（`DashboardZone.spec.ts`）。
