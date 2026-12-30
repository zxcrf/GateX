# 用量双层预聚合（gatex usage rollup）

> Issue: [#179](https://github.com/zxcrf/GateX/issues/179)（写入侧）· [#180](https://github.com/zxcrf/GateX/issues/180)（读路径）· 压测与结论 [#177](https://github.com/zxcrf/GateX/issues/177) · 调度基础 [#136](https://github.com/zxcrf/GateX/issues/136) / [#178](https://github.com/zxcrf/GateX/issues/178)
> 状态：迁移 `gatex_0054`（非 UTC 会话时区的分区自愈见 `gatex_0055`，§2.3）、写入引擎 `internal/gatex/usage/rollup`、两条 `gatex/jobs` 周期任务与冷启动自举已落地；运营报表三组核心读路径的三层拼接与回退开关见 §8。

## 1. 目标

运营报表（#165 / #167）要在 93 天、2M 行量级上快速出数，而 `usage_logs` 是明细表：直接 `GROUP BY` 六个维度既慢又扫全表。本设计把明细压成两层**可加**汇总表，读路径按「已闭合小时 + 已闭合自然日」拼接（读路径改造见后续 Issue，本 Issue 只交付写入侧与水位）。

真值永远是 `usage_logs` + `gatex_response_ids`：汇总表是派生、可重建的，任何缺口用「重建切片」修，而不是打补丁。

## 2. 表结构（`gatex_0054_usage_rollup_tables.sql`）

| 表 | Grain | 说明 |
|---|---|---|
| `gatex_usage_hourly` | `(bucket_hour, user_id, api_key_id, model, task_macro)` | `bucket_hour` 为 UTC 整点；只写**已闭合**小时 |
| `gatex_usage_daily` | `(bucket_day, user_id, api_key_id, model, task_macro)` | `bucket_day` 为 `Asia/Shanghai` 自然日；只写 `< today`，由日任务从小时表压缩 |
| `gatex_usage_rollup_coverage` | `(granularity, bucket_start)` | 水位：每个已覆盖切片一行，**零流量切片也写**（`row_count = 0`），连续区间因此没有假空洞 |
| `gatex_usage_rollup_bootstrap` | 单行（`CHECK (id = 1)`） | 冷启动补历史的唯一认领行 |

### 2.1 16 个完全可加原子列

`requests`、`input_tokens`、`cache_creation_tokens`、`cache_read_tokens`、`output_tokens`、`actual_cost`、`total_cost`、`account_cost`（费用统一 `NUMERIC(20,10)`）、`usage_requests`、`decode_tokens`、`decode_ms`、`ttft_sum_ms`、`ttft_samples`、`ttft_censored`、`duration_sum_ms`、`duration_samples`。

口径直接复用报表自身：`internal/gatex/usage/rollup_predicates.go` 导出 `hasUsage` / `latencySample` / `censoredTTFT` / `businessCostSum` / `account_cost` 表达式，引擎不再另写一份，汇总与明细不会各算一套。

- `task_macro`：`COALESCE(gatex_response_ids.task_macro, 'unlabelled')`；`unknown`（规则未命中）与 `unlabelled`（没有响应行）保持两个桶；
- `api_key_id` / `model`：`NOT NULL DEFAULT 0` / `''`，NULL 落到 0 / 空串，grain 不出现 NULL（主键无法去重 NULL）；
- `duration_sum_ms` / `duration_samples`：`duration_ms > 0` 行的 `duration_ms` 之和与行数（与 `business_board.go` 的 `AvgDurationMs` / `DurationSampleCount` 完全一致——非流式或输出 token 未达 TPOT 下限的请求同样计入；`decode_*` 才是 `latencySample` 口径）；
- 不固化 `dept` / `team_id`：保持 **SCD Type 1**，报表读当前成员关系（兼容 `gatex_0048` 成员迁移）。

### 2.2 分区与索引

- 两表均**按月声明式分区**（3 年 = 36 分区；#177 实测 Planning Time 0.2–5.2 ms，日分区 1,095 个是 7.4–86 ms）；
- 只保留主键 `UNIQUE` + 窄索引 `(bucket_hour)` / `(bucket_day)`；**不建** 211 MB 宽覆盖索引（#177 实测 93 天从未被选中）；
- 每个叶子分区 `autovacuum_vacuum_scale_factor = 0.02`（无此设置时 10 轮 `DELETE+INSERT` 膨胀 10.8×）。注意：PostgreSQL 不允许在分区父表上设置存储参数（`cannot specify storage parameters for a partitioned table`），因此只能逐个叶子分区设置——迁移在预创建时设置，引擎在新建分区时同样设置。

### 2.3 非 UTC 会话时区与 `gatex_0055` 自愈（#190）

`gatex_0054` 预建小时分区时把无类型 `DATE` 字面量传给 `TIMESTAMPTZ` 分区键，PostgreSQL 按**会话时区**解释：部署实例为 `Asia/Shanghai`（`+08`）时，小时表的月分区比 UTC 整月边界早 8 小时，与写侧 `ensurePartitions` 的 UTC 精确边界重叠，跨月回填即报 `partition ... would overlap`。`gatex_usage_daily.bucket_day` 是 `DATE`，不受会话时区影响。

`gatex_0055_fix_usage_hourly_partition_bounds.sql` 幂等自愈：

- 从 `pg_get_expr(relpartbound, oid)` 的 `FROM ('...') TO ('...')` 取证；渲染始终带显式偏移，强转 `TIMESTAMPTZ` 后是绝对时刻，再与 `make_timestamptz(..., 'UTC')` / `+ INTERVAL '1 month'` 比较。全程不使用 `SET timezone`：会话时区既不参与判断，也不会被污染；
- 无偏移分区（UTC 环境或已修复的 `+08`）直接 `RETURN`：零锁表、完全 no-op；
- 存在偏移分区时：`SET LOCAL lock_timeout = '5s'` + `ACCESS EXCLUSIVE`，把全部偏移分区的行暂存到临时表，**先全部 DROP 再统一重建**（逐个重建会与相邻偏移分区 overlap）；目标月份 = 被 DROP 的月份 ∪ 暂存行按 UTC 实际落入的月份（`+08` 倒退 8h 落入上月、负偏移前进 5h 落入次月，对应月份可能尚不存在）。重建统一用 `'YYYY-MM-01 00:00:00+00'` 显式 UTC 字面量并设置 `autovacuum_vacuum_scale_factor = 0.02`；回灌后校验行数完全一致，不等则 `RAISE EXCEPTION` 回滚整个事务；
- 全部在迁移运行器的默认事务内执行，不含 `CONCURRENTLY` / `VACUUM`。

写侧 `internal/gatex/usage/rollup` 的 `monthStart` / `monthName` / `quoteTime` / `quoteDate` 均显式按 UTC 计算（`quoteDate` 只服务 `DATE` 分区键），不依赖进程或会话时区；`partition_repair_integration_test.go` 在真实 PG 上覆盖 `+08` 全新/已踩坑、`America/New_York` 负偏移与 UTC/已修复的 no-op 四类场景。

## 3. 写入引擎（`internal/gatex/usage/rollup`）

### 3.1 `RebuildHours(ctx, start, end)`

1. 校验两端为 UTC 整点、`end` 不越过「最近一个已闭合小时」；
2. **原表保留期护栏**：若目标切片仍有汇总行，且起点早于 `MIN(usage_logs.created_at)` 所在小时 → `ErrBeforeRetention`；`gatex_response_ids` 有独立下限（打标保留），若切片内存在早于标签下限的已打标行组 → 同样拒绝（`ForceRebuildHours` 是唯一显式覆盖）；
3. 按月预创建分区（含下个月余量）；
4. 单事务内对涉及的 UTC 日期**升序**取 `pg_advisory_xact_lock(hour_class, epoch_day)`；
5. 一条语句完成：`agg` 聚合 → `before` 读取同快照下的现存行组（区分 insert / update）→ `INSERT … ON CONFLICT DO UPDATE … WHERE ROW(...) IS DISTINCT FROM ROW(...)` → 删除切片内源已不存在的 key → upsert `coverage('hour', …)`（每个小时一行，含零流量）。

不使用 `TRUNCATE PARTITION`：实测持 `ACCESS EXCLUSIVE` 阻塞读 7.5 s；本路径只取 `RowExclusiveLock`。

### 3.2 `CompactDays(ctx, dayStart, dayEnd)`

1. 校验两端为 `Asia/Shanghai` 零点、`dayEnd ≤ 今天零点`；
2. 先补齐缺失小时（`MissingHours` → `RebuildHours` 整天）；若原表已清理到保留期之前，则用现有小时数据压缩并把水位标为 `partial`，不假装完整；
3. 事务内**先**取排序后的 `hour` 类日锁、**再**取排序后的 `day` 类日锁（全局固定顺序，杜绝 AB-BA 死锁）；
4. 从 `gatex_usage_hourly` 聚合差分 upsert 进 `gatex_usage_daily`，并 upsert `coverage('day', …)`（`reconciled_at` 一并写入）。

**Single-Writer**：小时任务绝不写 `gatex_usage_daily`；日任务负责日表与日水位。

### 3.3 冷分区卸载

`DetachMonth(ctx, "hour"|"day", month)` 执行 `ALTER TABLE … DETACH PARTITION … CONCURRENTLY`（不在事务块内），返回被摘下的表名（保留数据，供归档后人工 DROP），并打结构化日志。

## 4. 调度（`backend/internal/gatex/jobs_wiring.go`）

| schedule ID | 节奏 | 窗口模式 | 队列 | 尝试 | 处理器 |
|---|---|---|---|---|---|
| `usage.rollup.hourly` | `0 * * * *`（UTC） | `closed`，`WindowDelay = 10m` | `maintenance` | 5 | 重算 `[min(win.End-3h, todayStart), win.End)` |
| `usage.rollup.daily_reconcile` | `0 0 * * *`（`Asia/Shanghai`） | `closed`，`WindowDelay = 15m` | `maintenance` | 5 | 校准昨日 24h → 压缩昨日进日表 |

`closed` 窗口语义见 [job-queue.md §5.1](job-queue.md)。

**停机恢复分工**：

- **短停机（同一天内）**：`SyncDefaults` 保留水位，恢复后 `usage.rollup.hourly` 自动补齐当天错过的闭合小时；
- **跨多日长停机**：`usage.rollup.hourly` 的窗口若 `win.End ≤ todayStart(Asia/Shanghai, now)` 直接跳过（返回 nil，不重算），历史由 `usage.rollup.daily_reconcile` **每天 1 个窗口**补齐（24h 小时桶 + 日压缩 + 双水位），因此不会出现 24× 重复扫描；
- `closed` 模式本身会逐窗补齐，两个 schedule 的窗口键 `(schedule_id, window_start)` 保证与回填不重复。

## 5. 冷启动自动补历史（多副本安全）

配置：`gatex.usage.auto_backfill_on_startup`（env `GATEX_USAGE_AUTO_BACKFILL_ON_STARTUP`），**默认 `true`**。

安全边界：

- 只在**真正的冷启动**触发：`gatex_usage_hourly` 与 `gatex_usage_daily` 都为空，且 `gatex_usage_rollup_bootstrap` 尚无认领行；
- 认领在 `pg_try_advisory_xact_lock(GXRB, 0)` + 单行 `INSERT … ON CONFLICT DO NOTHING` 的同一事务内完成：多副本只有一个抢到，重启不会再次入队；
- 历史上限 = `MIN(usage_logs.created_at)`（保留期已经删掉的时段无法补，也不假装能补）；
- 入队失败或进程在「认领后、入队前」崩溃时，认领行 `enqueued_at IS NULL`，下次启动续跑（窗口键幂等）；
- 启动不被它阻塞：失败只 warn，不影响服务起来。

动作：

1. 完整自然日 `[oldest_day, today_start)` → `jobs.Backfill("usage.rollup.daily_reconcile", …, BackfillNewestFirst)` 进 `catchup` 队列（每天 1 个窗口、先近后远，先补 7/30 天热窗）；
2. 上线当日已闭合小时 `[today_start, last_closed_hour)` → 直接 `RebuildHours`（≤ 24 小时，立即出数，避免当天上午空窗）；
3. 写 `enqueued_at`。

运维在 `/platform/jobs` 观察 `catchup` 队列进度、暂停/恢复队列或手动 `Backfill`（见 job-queue.md §8.1）。

关闭自动补历史（例如只想从上线时刻开始积累）：设 `gatex.usage.auto_backfill_on_startup: false`；历史可随时用 `POST /admin/jobs/schedules/usage.rollup.daily_reconcile/backfill` 手动补。

## 6. 测试

- 单元（`-tags=unit`）：小时/日边界与空/未闭合区间校验、锁类别互不相同、触发器窗口裁剪（含跨日、跨多日跳过）；
- 集成（`-tags=integration`，真实 PG）：
  - 16 列精确口径（`NUMERIC(20,10)` 小数费用、NULL `api_key_id` → 0、`unlabelled` vs `unknown`、`account_cost`、零流量水位）；
  - 差量幂等：无变化二次运行 insert/update/delete 全 0；
  - 保留期护栏（用量下限 + 标签下限）与 force；
  - 并行 `RebuildHours` / `CompactDays` 不死锁、结果一致；
  - 月分区自动创建（含 autovacuum 参数）与 `DETACH PARTITION CONCURRENTLY`；
  - 用例 A 短停机 3h、用例 B 跨 3 天长停机（每天 1 次、无重复重算）、用例 C 冷启动 + 双副本只入队一次 + 二次重启不重复。

## 7. 已知边界

- 小时表只含**已闭合**小时：当前小时的报表仍需读明细（冷热拼接见 §8，#180 已实现）；
- 日表 `< today`：当天只能读小时表；
- 重建窗口内的**标签变化**会把旧 bucket 删除并按新标签重建（`unlabelled` → `software` 会使旧行组消失），这是期望行为，但一次重算可能让切片行数变化；
- 保留期护栏以 `MIN(usage_logs.created_at)` 为界；人为提前清理 `gatex_response_ids` 会触发标签护栏，需 `ForceRebuildHours` 显式接受标签降级;
- `gatex_usage_rollup_coverage.status = 'partial'` 目前只在「小时层早于保留期无法补齐」时写入。

## 8. 读路径（#180）

运营报表的三组核心读路径（`business_board.go` 的 summary/activity、`business_pivot.go`、`business_export.go`）在开关打开时按三层连续切片读，对外 HTTP/JSON 契约不变。

### 8.1 回退开关

`gatex.usage.hourly_rollup_enabled`（env `GATEX_USAGE_HOURLY_ROLLUP_ENABLED`），**默认 `true`**；`wire.go` 的 `LoadUsageRollupRead` 读取后经 `UsageRollupOptions.ReadEnabled` 注入 `usage.Service.SetUsageRollupEnabled`。设为 `false` 时所有报表读路径强制走纯原表 `usage_logs`，行为与改造前逐字节一致，用于滚动升级的无感回退。库内零值（直接 construction 的测试）是关，只有真实进程按默认开。

### 8.2 三层连续 Time Boundary 路由器

`internal/gatex/usage/business_rollup.go` 的 `planBusinessSegments` 在同一只读事务的快照里读 `gatex_usage_rollup_coverage`，**只信任 `status = 'complete'`** 的切片，把查询区间切成不相交、无缝连续、无重叠无遗漏的 `TierDaily | TierHourly | TierRaw` 切片（相邻同层合并）：

| 层 | 条件 |
|---|---|
| `TierDaily` | `allowDaily` 且时区为 `Asia/Shanghai`、整自然日、`day < todayStart(Asia/Shanghai)`、`day` 覆盖为 `complete` |
| `TierHourly` | 已闭合 UTC 整点且 `hour_end <= hourFloor(now - 10m)`（与 `usage.rollup.hourly` 的 `WindowDelay` 一致）、`hour` 覆盖为 `complete`、且时区偏移为整小时（见下） |
| `TierRaw` | 其余：未对齐边界、当前未闭合小时与 `10m` 延迟期内、`coverage` 缺失/`partial`/补跑中途、以及无法精确分桶的时区 |

要点：

- **只信 `complete`**：缺失或 `partial` 的切片按 `daily → hourly → raw` 逐层回退，数字永不掉零；
- **整小时偏移才走 hourly**：日/小时表以 UTC 小时或 Asia/Shanghai 日切分，只有查询时区相对 UTC 为整小时偏移时，一个 UTC 小时才恰好落在一个本地小时/本地日内（DST 是整小时，安全）；半小时时区（如 `Asia/Kolkata`）整窗回退原表，正确性优先；
- **补跑中途无感回退**：回填未完成的日期没有 `complete` 行，自动走原表；补完后自动改走冷层，结果不变（用例 C）；
- 切片过多（>200 段）时整窗回退原表，避免为病态空洞拼出超大 `UNION ALL`；
- 无任何冷层可用时直接走改造前的原表查询，零额外开销。

三层统一投影成 19 列的可加 `src` CTE（`business_rollup_src.go`），raw 分支逐行复刻 `businessMetricSumCols` 的原子表达式，因此 `SUM(src.*)` 与原表聚合逐值相等。

### 8.3 各读路径的口径

- `BusinessSummary`：当期/环比的可加总量（含 `AvgDurationMs`/`DurationSampleCount`）与 `GROUPING SETS ((user_id), (api_key_id))` 活跃用户/Key 走 `daily+hourly+raw`；体验指标为可加的右删失 TTFT 均值（`SUM(ttft_sum_ms) / SUM(ttft_samples)`）与 Token 加权吞吐（`SUM(decode_tokens) / SUM(decode_ms)`），**两路读法都零 `percentile_cont`**（#196）。
- `BusinessActivity`：小时分桶传 `allowDaily=false`（仅 `hourly+raw`，日表无小时维度），分桶时同时取 TTFT 与 decode 原子列，日级均值/吞吐由这些分桶和折叠得出；124-bit `BIT_OR` DAU/活跃天掩码传 `allowDaily=true` 并在 Go 侧按 `user_id` 做 bitwise-OR；**不再有第二条按日回扫 `usage_logs` 的分位数查询**。
- `BusinessPivot`：全部 6 维；`daily`/`hourly` 段零 `gatex_response_ids` JOIN（`task_macro` 已在汇总列中，`unlabelled`/`unknown` 两桶保持区分）；`active_users` 由 Go 侧按 per-node `map[int64]struct{}` 精确去重。
- `BusinessExport`：常量内存流式 `WITH src AS (<UNION ALL>) SELECT … GROUP BY …`，预检（活跃用户/Key 探测、计费列探测）同样走 `src`；CSV 的列口径与 `METRICS.md` 不变。
- **SCD Type 1**：汇总表不存 `dept`/`team_id`，读路径仍读当前成员关系，`gatex_0048` 成员迁移后的归属与改造前一致。

### 8.4 实测对比（93 天）

`TestMeasureBusinessRollupRead`（`GATEX_MEASURE=1`）在一张临时本地 PG 18.4 库造 93 天、**2,000,000 行**、60 成员/60 Key、6 个模型的样本（`work_mem=4MB`），同一窗口分别以纯原表与 `daily + hourly + raw` 三层读，`EXPLAIN (ANALYZE, BUFFERS)`：

| 读 | 纯原表 exec | 三层 exec | 加速 | 原表 shared hit/read | 三层 shared hit/read |
|---|---|---|---|---|---|
| summary 可加总量+duration | 601.36 ms | 5.90 ms | 102× | 607 / 0 | 807 / 280 |
| activity 小时分桶（hourly+raw） | 935.53 ms | 89.41 ms | 10× | 73 / 0 | 380 / 2651 |
| activity DAU 位掩码（daily+hourly+raw） | 2176.91 ms | 6.79 ms | 321× | 259 / 0 | 29 / 280 |
| pivot model | 850.91 ms | 6.66 ms | 128× | 19 / 0 | 70 / 280 |
| pivot day 汇总 | 1309.96 ms | 7.48 ms | 175× | 18 / 0 | 86 / 280 |
| pivot day 去重用户 | 898.71 ms | 7.24 ms | 124× | 249 / 0 | 35 / 280 |

Planning Time 两侧均在 0.1–1.7 ms。数字随机器与数据分布变化；小时分桶的收益取决于「每小时每个 Key/模型的请求数」（合成样本压缩比有限，真实聊天流量更高），其余读因日表把 93 天压成少量行组而快两个数量级。
