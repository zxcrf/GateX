# 用户级延迟与输入输出长度

2026-12-07 设计并实现。

## 需求

平台管理员有时要盯几个重点用户的体验，看的是这个用户自己的请求，不是平台整体。要求如下：

- 有 TTFT 和 TPOT 的 P50、P75、P90、P95、P99。
- 口径和南向 Provider 分布一致。
- 数字背后有数据支撑：
  - ISL、Prefill ISL（不含缓存命中的输入）、OSL；
  - 样本数；
  - 请求由哪些上游账号承接，各自的成功率。
- 能和用量排行一起看。

## 之前有什么

- 用量排行（`/gatex/admin/dashboard/ranking`，PR #32）：用户行只有 TTFT P50 / P90 和 TPOT P50 / P90（`usage.UserLatency`），没有 P95 / P99，也没有 ISL / OSL。
- 用户详情页：`latency-summary` 已经读了 P50–P99，但页面只显示平均 TTFT 和平均耗时。
- 南向 Provider 分布：只能按模型看，不能按用户看。

## 口径

和南向分布共用一套逐请求的列（`usage/model_providers.go` 的 `sampleCols`），所以同一账号、同一模型的数字两边一致。

| 指标 | 口径 |
|---|---|
| TTFT | 有首 Token 的请求。始终没有首 Token 的流，按耗时计入（下界），并计入「无首」 |
| TPOT | （耗时 − 首 Token）÷ 输出 Token；只统计输出 ≥ 10 Token 的流 |
| 输出速率 | 1000 ÷ TPOT，Token/s；分位从快到慢排 |
| 请求耗时 | 全部请求 |
| ISL | input + cache_creation + cache_read |
| Prefill ISL | input + cache_creation，不含缓存命中。命中的部分不用再算 Prefill，首 Token 等的是这一部分 |
| OSL | output |

补充说明：

- ISL、Prefill ISL、OSL 按「有用量的请求」统计，值为 0 的请求也算一个样本。
- 没有用量的流不计入 ISL、Prefill ISL、OSL。这类流是在最后一帧前中断的，计入「截断」。
- 分位一律用 `percentile_cont`，即线性插值。
- 五个分位写在同一个 `percentile_cont(ARRAY[…])` 里。PostgreSQL 会把相同的聚合合并，所以同一指标只排一次序。

## 用量排行的改动

后端：

- `UserLatency` 补齐 P75、P95、P99，并新增三个字段：
  - `stream_requests`：流式请求数；
  - `ttft_censored`：无首的流数；
  - `incomplete`：截断的流数。
- 每行新增 `usage_requests`、`isl`、`prefill_isl`、`osl`。后三个按有用量的请求平均。
- `sort_by` 新增：`ttft_p75`、`ttft_p95`、`ttft_p99`、`tpot_p75`、`tpot_p95`、`tpot_p99`、`isl`、`prefill_isl`、`osl`。可为空的列照旧排在最后。

前端（`parts/UsageRanking.vue`）：

- 卡片上新增「延迟分位」开关，可选 P50–P99，默认 P90。
- 「首 Token」和「TPOT」两列跟着开关切换，按这两列排序时也按所选分位排。
- 地址栏里的 `sort_by=ttft_p99` 会把开关拨到 P99。
- ISL、Prefill ISL、OSL 三列放在「列设置」里，默认隐藏。悬停数字可以看到按多少个请求平均。
- 导出 CSV 时多出这些列：
  - TTFT 五个分位及其样本数；
  - TPOT 五个分位及其样本数；
  - 流式请求数、有用量请求数；
  - ISL、Prefill ISL、OSL。

## 用户体验接口

`GET /gatex/admin/dashboard/users/:user_id/performance`

挂在 `ad` 组，带 `Heavy`，走 dashboard 30 秒缓存。

### 参数

| 参数 | 说明 |
|---|---|
| `start_time`、`end_time`、`timezone` | 同其他 GateX 仪表盘接口；窗口最长 31 天，超过返回 400 `GATEX_PROVIDERS_RANGE_TOO_LARGE`，与南向一致 |
| `api_key_id` | 可选，只看这个 Key |
| `model` | 可选，只看这个模型（按 `model` 列，与其他筛选相同） |

`user_id` 必须是正整数，否则返回 400。

### 返回

| 字段 | 说明 |
|---|---|
| `errors` | 失败记录是否可用，同南向的 `ErrorsInfo` |
| `availability` | `requests`、`final_failed`、`recovered`、`rate`；路由后可用性 = 成功 ÷（成功 + 最终失败） |
| `overall` | 这个用户的整体数字，即 `PerfStat` |
| `routes` | 每条路由一行：模型 + 承接的上游账号，内含 `PerfStat`，另加 `failed_attempts` 和 `success_rate` |

`PerfStat` 包含：

- 请求数；
- 各类 Token 合计：`prompt_tokens`、`prefill_tokens`、`total_tokens`；
- 缓存命中率、费用；
- `isl`、`prefill_isl`、`osl` 及对应的 `*_dist` 分布；
- `stream_requests`、`ttft_censored`、`incomplete`、`usage_requests`；
- `ttft`、`tpot`、`output_rate`、`duration` 四个分布。每个分布含 `samples`、`avg` 和 P50–P99。

### 查询与失败归属

- 整体和路由在一条 SQL 里算完：`GROUPING SETS ((), (model, account_id))`。路由的上游模型取众数，其他上游模型另计数。
- 失败从 `ops_error_logs` 读，与南向共用 `opsSQL`：
  - 展开 `upstream_errors` 事件；
  - 按 `user_id` 筛选，有 `api_key_id`、`model` 时一并筛；
  - 客户端错误和业务限流不计入。
- 只失败过、没有成功请求的账号，也会列出一行。
- 以下两种情况下，失败相关的字段全部为 null，前端显示「—」并写明原因：
  - ops 监控未开启；
  - 窗口早于错误日志的保留期。

## 用户详情页

新增卡片「用户体验（延迟与输入输出）」，即 `parts/UserPerformance.vue`，放在统计概览下面。卡片内容依次是：

- 路由后可用性、恢复数、最终失败数。
- 四张数字卡：
  - 请求数（含流式数）；
  - ISL / Prefill ISL / OSL；
  - 缓存命中率（含 Prefill 与输入 Token）；
  - 样本覆盖。
- 分布表：
  - 行：TTFT、TPOT、输出速率、请求耗时、Prefill ISL、ISL、OSL；
  - 列：平均、P50–P99、样本数；
  - 当前分位的那一列高亮。
- 路由表，列为：
  - 模型 / 上游账号；
  - 请求数、成功率；
  - 四个延迟指标，取当前分位；
  - Prefill ISL、ISL、OSL；
  - 缓存命中率、样本覆盖、费用。

行为说明：

- 分位开关只切换显示，不发请求：一次返回已包含全部分位。
- 卡片跟随页面的 API Key 筛选。用户 × 模型页固定为该模型，表头改为「模型供应商」。
- 窗口超过 31 天时不发请求，直接提示。
- 这张卡片单独读取、单独报错、单独重试。

## 怎么用

1. 在用量排行打开「延迟分位」，切到 P95 或 P99，再按首 Token 或 TPOT 排序，找出体验最差的用户。
2. 在「列设置」里勾上 Prefill ISL 和 OSL：
   - 首 Token 高，Prefill ISL 也高：多半是输入太长；
   - Prefill ISL 正常，首 Token 却高：多半是排队或上游变慢；
   - TPOT 正常但请求耗时长：看 OSL。
3. 点进用户，看分布表和路由表，定位是哪个上游账号拖慢、哪个账号在失败。

## 测试

后端，`-tags integration`：

- `usage/user_performance_test.go`：
  - 路由数字与南向 `ProviderStat` 逐项相等；
  - 只失败的路由会列出；
  - 整体的 ISL、Prefill ISL、OSL 和 TTFT 分布；
  - 可用性；
  - 按模型筛选时与南向的可用性一致；
  - 用户、Key 的范围正确，空用户返回全零；
  - 错误不可用时的处理，以及 31 天的限制。
- `usage/dashboard_test.go`：
  - 排行的五个分位与样本数；
  - ISL、Prefill ISL、OSL 的值；
  - 按 `ttft_p99`、`tpot_p75`、`osl`、`prefill_isl` 排序；
  - 无首和截断的计数。
- `dashboard_integration_test.go`：
  - 经 HTTP 固定返回的字段名；
  - 权限：200 / 403 / 401；
  - 非法 id 和超长窗口返回 400。

前端：

- `PlatformDashboardView.spec.ts`：
  - 分位开关和排序联动；
  - 地址栏设置分位；
  - 列设置里的 ISL 三列。
- `rankingExport.test.ts`：CSV 的表头和行。
- `DashboardDrill.spec.ts`：
  - 用户体验卡片的读取参数；
  - 分布与路由表的数字；
  - 分位开关不发请求；
  - 跟随 Key 筛选；
  - 错误不可用；
  - 31 天限制；
  - 单独失败与重试；
  - 用户 × 模型页。
