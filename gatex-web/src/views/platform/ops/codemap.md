# gatex-web/src/views/platform/ops/

## Responsibility

运维监控页（`/platform/ops`）的 View Layer 与其展示逻辑层。只读消费 upstream 的 ops endpoints（`/admin/ops/*`），把实时吞吐、健康分、延迟/错误分布、并发排队、告警事件、错误与请求明细呈现给 platform_admin。

告警规则、静默、邮件、运行时设置、系统日志没有 GateX 页面（upstream console 已隐藏），本目录不涉及写操作。

## Design

- **容器 / 展示分离**：`../OpsView.vue` 是唯一容器，持有 filters、轮询与全部 `Loaded<T>` 状态；本目录组件只收 props、只 emit。唯一例外是 `OpsConcurrencyCard` 与 `OpsAlertEvents`，它们自带读取，靠 `refreshToken` 跟随页面节奏。
- **`Loaded<T>` 状态机**（`loaded.ts`）：`{ loading, error, data, at, controller }`。刷新失败保留 `data` 并打 `staleOf()` 陈旧标记（`更新失败，显示的是 15:04 的数据`），只有无数据时才显示 `PanelError`。`num()` / `orDash()` 把服务端缺省值归一为 `0` / `-`，永不 `NaN`。
- **纯函数模块**（无 Vue 依赖，可单测）：
  - `diagnosis.ts`：健康分规则（资源 → 延迟 → 错误率 → SLA → 分数，按严重度排序）+ `slaLevel`/`maxLevel`/`usageLevel` 阈值分级 + `jobFailing`。
  - `errorCategories.ts`：status code → `upstream`(502/503/504) / `client`(4xx) / `system`(500) / `other`，`categorise()` 按 SLA 计数聚合并给出可点击的 codes。
  - `errorDetail.ts`：`rootCause`（upstream message → detail → gateway message → body 的首个有效值）、`payloadSections`（去重后的 payload 分区）、`pretty`（递归展开内嵌 JSON 字符串）、`hasModelMapping`/`displayModel`。
  - `alerts.ts`：P0–P3 归一（兼容旧 `critical`/`warning`/`info`）、`lifeSeconds`/`spanText`、`sameSource`（事件无 scope，只能按 `rule_id` 归并）。
  - `latency.ts`：`0-100ms` → `0-100`、`2000ms+` → `2k+` 的轴标签压缩。
  - `opsFilters.ts`：`defaultFilters`/`isCustom`/`rangeMinutes`/`queryOf`/`realtimeWindowsFor`/`switchQuery`/`bucketLabel`/`toLocalInput`。
  - `requestPresets.ts`：`all`/`error`/`duration`/`ttft` 四个进入请求列表的预设。
  - `usageLink.ts`：`displayRequestId` 去掉 `client:` 前缀；`usageLinkOf` 生成带当天 `range_from`/`range_to` 的 `/usage/all?request=` 深链。
- **布局原语**：`OpsCard`（带边框面板，`heading` 控制标题层级）/ `OpsTile`（无边框内嵌块）/ `OpsOverviewCard`（命名 slot：`header`/`live`/`tiles`/`system`）。
- **命名约定**：组件 `Ops*` 前缀；`PersonCell` 是唯一跨页复用的行内单元（upstream user id → 人 + 团队 + 成员状态标签）。
- **`people.ts`**：`useOpsPeople()` 包装 `createNativeResolver()`，一页一次批量解析、去重、5 分钟 TTL；失败时 `failed=true`，行保留 upstream 地址并标注「上游用户」。

## Flow

1. **进入**：`OpsView` 从 `route.query`（`tr`/`platform`/`group_id`/`start`/`end`）经 `readFilters()` 还原 `OpsFilters`；非法或超 30 天的自定义窗口回落默认 1h。
2. **构造查询**：`queryOf()` 产出 `time_range` 或 `start_time`+`end_time`（二选一）；`switchQuery()` 固定近 5 小时；`realtimeWindowsFor()` 保证实时窗口不超出页面窗口。
3. **读取**：`run(state, fetch)` 中止上一次请求 → `api/ops.ts`（`getOpsRealtime`/`getOpsSnapshot`/`getOpsThroughputTrend`/`getOpsLatency`/`getOpsErrorDistribution`/`getOpsMetricThresholds`）→ 写回 `Loaded`，全部成功时刷新 `updatedAt`。
4. **轮询**：`usePolling(tick, 15000)`；实时面板每 tick、其余每两 tick；隐藏标签页不请求，回到前台全量重读；连续失败按倍数退避到 5 分钟。
5. **下发**：`snapshot.data.overview` → `OpsHealthPanel`（`diagnose()` 结果进 `OpsDiagnosisPopover`）、`OpsMetricCards`（阈值着色，无阈值不着色）、`OpsSystemCards`（CPU/内存/DB/Redis/goroutine/后台任务）；`throughput_trend` → `OpsThroughputCard`/`OpsSwitchTrendCard`/`OpsErrorTrendCard`。
6. **离开 / 交互**：`emit('retry')` 单面板重读；`emit('selectPlatform'|'selectGroup')` 把图表 chip 变成页面 filter；`emit('open', codes)` 打开 `OpsErrorList`；`emit('openDetail', id)` 打开 `OpsErrorDetailDrawer`；`emit('refused')` 表示 404 `OPS_DISABLED`，页面切到关闭态并每分钟复查开关。
7. **深链**：`?open_error_details=1&error_type=request|upstream` 在开关已知后才消费，消费后从 URL 移除。

## Integration

- **依赖**：`@/api/ops`（全部类型与读接口）、`@/api/team`（`listAllGroups`）、`@/api/limits`（`platformLabel`/`QUOTA_PLATFORMS`）、`@/api/errors`（`errorKey`/`errorMessage`）、`@/api/usageRecords`（`getErrorRecordBody`）、`@/composables/usePolling`、`@/composables/nativeUsers`、`@/stores/features`（`ops_monitoring_enabled`）、`@/components/base|house|charts|icons`、`@/views/dashboard/PanelError.vue`、`@/views/usage/callBody` + `CallBodySections.vue`。
- **被消费**：`../OpsView.vue` 组装整页；`@/views/usage/PlatformErrorsPanel.vue` 复用 `OpsErrorDetailDrawer`/`PersonCell`/`people`；`@/views/dashboard/parts/OpsPanels.vue` 复用 `OpsThroughputCard`/`OpsLatencyCard`/`OpsErrorTrendCard`；`@/views/dashboard/*` 复用 `loaded.ts` 的 `Loaded`/`num`/`orDash` 与 `alerts.ts`。
- **关键契约**：所有读接口接受 `AbortSignal`；`OPS_DISABLED` 是唯一的「关闭」信号；`OpsQuery` 只允许 `time_range` 或 `start_time`+`end_time` 二选一，自定义窗口上限 30 天；错误详情抽屉的 body 读取走 `GET /gatex/team/error-records/:id/body`，每次成功读取都写审计。
