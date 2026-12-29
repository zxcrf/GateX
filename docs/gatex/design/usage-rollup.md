# 用量双层预聚合（gatex usage rollup）

> Issue: [#179](https://github.com/zxcrf/GateX/issues/179) · 压测与结论 [#177](https://github.com/zxcrf/GateX/issues/177) · 调度基础 [#136](https://github.com/zxcrf/GateX/issues/136) / [#178](https://github.com/zxcrf/GateX/issues/178)
> 状态：迁移 `gatex_0054`、写入引擎 `internal/gatex/usage/rollup`、两条 `gatex/jobs` 周期任务与冷启动自举已落地。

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

- 小时表只含**已闭合**小时：当前小时的报表仍需读明细（冷热拼接属读路径 Issue）；
- 日表 `< today`：当天只能读小时表；
- 重建窗口内的**标签变化**会把旧 bucket 删除并按新标签重建（`unlabelled` → `software` 会使旧行组消失），这是期望行为，但一次重算可能让切片行数变化；
- 保留期护栏以 `MIN(usage_logs.created_at)` 为界；人为提前清理 `gatex_response_ids` 会触发标签护栏，需 `ForceRebuildHours` 显式接受标签降级;
- `gatex_usage_rollup_coverage.status = 'partial'` 目前只在「小时层早于保留期无法补齐」时写入。
