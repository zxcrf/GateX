# 用量查询改读小时预聚合

2026-12-16 设计稿，对应 issue #115。待评审，评审通过前不实现。

## 现状核实

issue 里的说法逐条对过代码，都成立：

- `backend/internal/gatex/usage/` 下有 20 个非测试文件直接查 `usage_logs`，没有一处读汇总表（汇总表只在 `dashboard_fix_test.go`、`dashboard_minute_test.go` 里被计数）。
- `034_usage_dashboard_aggregation_tables.sql` 的 `usage_dashboard_hourly` / `_daily` 只有全平台总量；`usage_dashboard_hourly_users` 只有 `(bucket_start, user_id)`，没有用量。
- 按人、按 Key、按模型都没有汇总。

另外两点和 issue 的前提不同，影响设计：

- issue 引用的 sub2api 提交 `e58c6b5e2`、`8fde5f13f`、`9790ac623` 在 AIStack 仓库，本仓库里没有，本稿没有照抄它们，只借用思路。
- 本仓库已经有一套**精确**的预聚合可以照着做：`usage_group_daily_rollups`（迁移 222、223、251，`repository/custom_group_usage_rollup_repo.go`）。它用「发布水位 + usage_logs 触发器后退水位 + 重建期间记脏」保证汇总与原表一致，也已经解决了多副本、保留期清理和滚动升级。本稿的一致性机制沿用它，只是把日桶换成小时桶、把分组维度换成用户/Key/分组/模型。

## 范围

改读汇总表的查询（第一期）：

| 查询 | 文件 | 接口 |
|---|---|---|
| 全平台排行 `PlatformRanking` | `ranking.go` | `GET /gatex/admin/dashboard/ranking` |
| 团队排行 `TeamRanking` | `ranking.go` | `GET /gatex/team/teams/:id/usage/ranking` |
| 看板用量趋势 `UsageTrend`（日、小时粒度） | `dashboard_trend.go` | 看板趋势 |
| 团队趋势 `Trend`、模型分布 `Models` | `trend.go` | `/teams/:id/usage/trend`、`/usage/models` |
| 看板模型分布 `ModelStats` | `dashboard_models.go` | `GET /gatex/admin/dashboard/models` |

不动：

- 调用明细、导出明细、`records*.go`、`platform_records.go` 等逐条查询。
- 分钟粒度趋势（窗口最长 `MaxMinuteRange`，本来就小）。
- `LatencySummary` 的平均值：它用 `AVG(float8)`，浮点求和的顺序不同结果就差最后几位，做不到「完全一致」。分位数可以做到（见下文），平均值留在原表。
- `task_*`、`pivot.go`、`user_performance.go` 等其余查询，第一期跑通后再按耗时排序逐个迁。

## 汇总表

一张宽表，迁移 `gatex_0042_usage_hourly_rollups.sql`（当前最大号 0041）：

```sql
CREATE TABLE IF NOT EXISTS gatex_usage_hourly (
    bucket_start      TIMESTAMPTZ NOT NULL,   -- UTC 整点
    user_id           BIGINT NOT NULL,
    api_key_id        BIGINT NOT NULL,        -- 原值为 NULL 时存 0
    group_id          BIGINT NOT NULL,        -- 原值为 NULL 时存 0
    model             TEXT NOT NULL,          -- ul.model 原值（实际模型名），NULL 存 ''
    requested_model   TEXT NOT NULL,          -- COALESCE(NULLIF(BTRIM(ul.requested_model), ''), ul.model)

    requests              BIGINT NOT NULL,
    usage_requests        BIGINT NOT NULL,    -- hasUsage 的行数
    stream_requests       BIGINT NOT NULL,
    ttft_censored         BIGINT NOT NULL,
    incomplete            BIGINT NOT NULL,
    input_tokens          BIGINT NOT NULL,
    output_tokens         BIGINT NOT NULL,
    cache_creation_tokens BIGINT NOT NULL,
    cache_read_tokens     BIGINT NOT NULL,
    total_cost            DECIMAL(20,10) NOT NULL,
    actual_cost           DECIMAL(20,10) NOT NULL,          -- SUM(actual_cost)
    actual_cost_positive  DECIMAL(20,10) NOT NULL,          -- SUM(actual_cost) FILTER (WHERE actual_cost > 0)
    account_cost          NUMERIC NOT NULL,                 -- SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1))

    ttft_samples      FLOAT8[] NOT NULL,      -- censoredTTFT 的全部样本
    tpot_samples      FLOAT8[] NOT NULL,      -- latencySample 行的 tpotExpr 样本

    computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (bucket_start, user_id, api_key_id, group_id, model, requested_model)
);
CREATE INDEX ... (user_id, bucket_start);
CREATE INDEX ... (api_key_id, bucket_start);
CREATE INDEX ... (model, bucket_start);
```

### 维度的取舍

- **两个模型名都存。** 现有页面用了两种口径：看板（排行、趋势、模型分布、延迟）按 `ul.model` 过滤和分组；团队趋势和模型分布按 `modelExpr`，即请求模型名，空时回退实际模型名。#114 的运维看板也用请求模型名口径（`resolveModelDimensionExpressionWithAlias(ModelSourceRequested)`，`TRIM` 与 `BTRIM` 等价）。两列都进主键，查询各取所需。
- **团队不进汇总表。** 现在所有团队口径都是查询时用 `gatex_members` 把 `user_id` 映射到团队（成员调动、软删团队的行进 `unlisted`）。如果写汇总时把团队固化下来，人换了团队以后结果就和原表查询不一致。所以汇总表只存 `user_id`，团队照旧在查询时连 `gatex_members`。
- **Key 和用户放在一张表里。** Key 属于唯一一个用户，同一维度组合下多一列 `api_key_id` 不会让行数翻倍。按用户排行就是按 `user_id` 再求和一次。sub2api 拆成两张表，这里没必要。
- NULL 用哨兵值（0、`''`）是为了能进主键；查询把 0 还原成「无 Key / 无分组」，排行 Key 维度照旧排除 `api_key_id = 0`。

### 指标为什么能做到完全一致

- 计数、token 是整数求和，结合律成立。
- 费用是 `DECIMAL` 求和，同样精确。`account_cost` 是逐行乘积再求和，在 `NUMERIC` 下精确；列类型不限定精度，避免截断。
- ISL、Prefill ISL、OSL 是整数和除以 `usage_requests` 再转 `float8`，分子分母相同则结果相同。
- **分位数**：现有代码用 `percentile_cont`，结果只取决于样本的多重集合，与顺序无关。汇总表把每小时的样本原样存进数组，查询时 `unnest` 后和原表尾段的样本合在一起算 `percentile_cont`，结果逐位相同。直方图或 t-digest 更省空间，但只能近似，不满足 issue 的验收要求，所以不用。
  - 代价：每个请求最多存两个 8 字节样本，比 `usage_logs` 一行小一两个数量级；数组超过 2 KB 自动 TOAST，不读样本列的查询不付这个成本。
- 平均延迟（`AVG(float8)`）做不到逐位相同，见「范围」。

## 一致性：水位、触发器与记脏

状态表，单行，照 222/251：

```sql
CREATE TABLE IF NOT EXISTS gatex_usage_hourly_state (
    id                SMALLINT PRIMARY KEY CHECK (id = 1),
    sealed_before     TIMESTAMPTZ NOT NULL DEFAULT 'epoch',  -- 已发布的小时桶的排他上界（整点）
    expired_before    TIMESTAMPTZ NOT NULL DEFAULT 'epoch',  -- 早于它的 usage_logs 已超出保留期
    building_until    TIMESTAMPTZ,                           -- 进行中构建的目标上界
    build_dirty_from  TIMESTAMPTZ,                           -- 构建期间源记录变化的最早小时
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

规则：

1. `[ceil_hour(expired_before), sealed_before)` 里的每一个小时桶都和 `usage_logs` 完全一致，这是唯一可读区间。
2. `usage_logs` 上的触发器（与 251 同构）：
   - `AFTER INSERT ... FOR EACH STATEMENT`，用 transition table 取本批最早的 `created_at`。早于 `sealed_before` 时，在同一事务里把 `sealed_before` 退到该小时；构建进行中且落在 `building_until` 之前时，记入 `build_dirty_from`。正常写入都晚于 `sealed_before`，只读一次状态行（`FOR KEY SHARE`），不写。
   - `AFTER DELETE`、`AFTER UPDATE OF <汇总用到的列>` 行级触发，做同样的后退和记脏；早于 `expired_before` 的行不触发。
   - 触发器和写入在同一事务，所以任何读快照里，「水位」和「汇总内容」要么都包含这次变更，要么都不包含。
3. 构建（周期任务）：
   - 在一个短事务里 `FOR UPDATE` 状态行，登记 `building_until = floor_hour(now - lag)`，清空 `build_dirty_from`。
   - 按小时块（每块一天以内）在各自事务里 `DELETE` 该块再 `INSERT ... SELECT ... GROUP BY` 重算。计算期间不排斥 `usage_logs` 写入。
   - 发布：再 `FOR UPDATE` 状态行，`sealed_before = LEAST(building_until, COALESCE(build_dirty_from, building_until))`，清空登记。
   - `lag` 默认 10 分钟：`created_at` 取的是请求结束时刻，但 usage log 是异步批量写入的，最近几分钟的小时还会继续来数据。lag 只是为了少做无用功，正确性靠触发器，不靠 lag。
4. 读：每个查询在现有的 `readTx`（可重复读）里先读状态行，再读汇总表和原表，三者同一快照。

### 窗口切分

对查询窗口 `[start, end)`：

- 汇总段：`[hs, he)`，`hs = max(ceil_hour(start), ceil_hour(expired_before))`，`he = min(floor_hour(end), sealed_before)`。`hs >= he` 时汇总段为空。
- 原表段：`[start, hs)` 和 `[he, end)`，过滤条件与现在完全相同。
- 两段的结果在 SQL 里 `UNION ALL` 后再聚合（计数和金额求和；样本 `unnest` 后合并），不在 Go 里相加，避免 `float64` 误差。

时区：团队趋势的桶边界在 Go 里按请求时区算好（`width_bucket` 参数），看板趋势按数据库会话时区 `TO_CHAR` 分桶（`sessionLocation` 读得到这个时区）。两种情况都能在查询前算出全部桶边界。只要所有桶边界都落在 UTC 整点，每个汇总小时就只属于一个桶。Asia/Shanghai 等整小时时区都满足。遇到半小时时区（如 Asia/Kolkata）的日桶，整个查询退回原表，并打一个计数指标；有需要再细化成「只有跨边界的那个小时读原表」。

## 回填与多副本

- 首次上线时 `sealed_before = epoch`，所有查询的汇总段为空，结果和现在一样。
- 构建任务从 `expired_before`（即保留期起点）开始，按时间正序一块一块构建，每块发布一次，`sealed_before` 逐步前进。回填期间，已发布的部分读汇总表，其余读原表，结果始终正确。
- 多副本：复用 `DashboardAggregationService` 的 `tryAcquireSingletonLeaderLock`，另起一个锁键 `gatex:usage-hourly:leader`；回填时额外拿 `pg_try_advisory_lock`，拿不到就跳过本轮。即使两个实例同时构建同一块，`DELETE + INSERT` 是幂等的，发布时又在状态行上串行，结果不会重复计数。
- 回填单块的语句超时、每轮最多块数做成配置项，避免首次上线时长时间占用数据库。

## 保留期清理

`usage_logs` 的保留期清理（`CleanupUsageLogs`、按月 `DROP PARTITION`）和汇总表必须对齐，否则汇总表里会留着原表已经删掉的数据：

1. 清理前，在状态行上把 `expired_before` 推到 cutoff。之后删除这些行不会触发后退。
2. 删 `usage_logs`。
3. 删 `bucket_start < floor_hour(cutoff)` 的汇总行。

清理分批执行期间，`expired_before` 之前的小时只读原表，读到的是「还没删完」的原表，和全读原表的结果一致。

## 开关

`config.yaml`：

```yaml
gatex:
  usage_rollup:
    read_enabled: true     # 关掉后所有查询只读原表，用于回退
    build_enabled: true    # 关掉后不再构建；触发器仍会在源数据变化时后退水位
    lag: 10m
    backfill_chunk: 24h
    backfill_max_chunks_per_run: 24
```

- 只关 `read_enabled` 就能回到原表，不需要回退迁移脚本。
- 构建开关独立，这样关了读取后汇总表仍保持最新，再打开时立即可用。
- 与 `tasktag` 一样，启动时读一次；运行时开关是否要进「系统设置」，评审时定。

## 排行的语义

`ranking.go` 的结构不变：`base`（主体，从成员或 Key 出发，零用量的行照样列出）左连接 `agg`。只有 `agg` 的来源从 `usage_logs` 换成「汇总段 ∪ 原表段」，所以 [usage-ranking.md](usage-ranking.md) 里的语义（零用量行、`unlisted`、`known=false` 的上游用户、已删除 Key 有用量才列出、空值排最后、并列规则）全部保留。

性能上再做一件事（usage-ranking.md 里已经写的「退路」）：

- 按非延迟列排序时，先只用汇总的计数和金额排序、分页，再只对当前页的主体 `unnest` 样本算分位数。
- 按延迟列排序时，所有主体都要算分位数，仍走样本数组，但不再回表读 `usage_logs` 的宽行。

## 运维看板的模型维度（配合 #114）

#114 先让带模型过滤的运维查询强制走原表。本期在 `ops_metrics_hourly` 旁边加 `ops_metrics_hourly_models`，结构与 `ops_metrics_hourly` 相同，主键加 `model`（请求模型名口径，与 #114 一致），由运维聚合任务同步写、同步清理。带模型过滤时，`OpsQueryModePreagg` 读这张表；表还没覆盖到的时间段仍按 #114 的规则走原表。运维看板本来就是近似口径（`avg_latency_ms`、`p99_latency_ms`），不受「完全一致」的约束。这部分等 #114 合并后再写详细接口。

## 滚动升级

- 迁移只新建表、函数和触发器，不改 `usage_logs` 的列。建触发器需要 `usage_logs` 上的短锁，照 251 加 `SET LOCAL lock_timeout = '5s'`，失败重试即可。
- 旧版本不知道汇总表，照旧读原表；它写的 `usage_logs` 由数据库触发器处理，所以新旧版本同时运行时汇总表不会和原表不一致。
- 旧版本跑保留期清理时不会推 `expired_before`，删除会把 `sealed_before` 退回去，新版本只是多重建一段，结果仍然正确。
- 新版本上线时汇总表为空，查询自动全读原表，不依赖迁移内回填。

## 测试与验收

- **对照测试**（`usage` 包集成测试）：同一份数据分别以 `read_enabled=false` 和 `true` 调用第一期的每个查询，结果用 `reflect.DeepEqual` 逐行比较。数据要覆盖：
  - 窗口两端不在整点、窗口整个落在一个小时内；
  - 已发布区间里插入、删除、改 `created_at` 的行（验证触发器后退）；
  - 构建进行中写入（验证记脏）；
  - 零用量成员、上游未知用户、已删除 Key、无分组、无 Key 的行；
  - `requested_model` 为空或空白；
  - 费用的小数位到 `DECIMAL(20,10)` 的最后一位；
  - 延迟样本有并列值、只有一个样本、没有样本；
  - 保留期清理进行到一半。
- **性能**：`usage_logs` 灌 100 万行以上、跨 30 天，比较 30 天窗口的全平台排行（默认排序和按 `ttft_p90` 排序两种）在开关两种状态下的耗时，目标下降一个数量级。`EXPLAIN (ANALYZE, BUFFERS)` 的输出记在本文档末尾。

## 切片

1. 迁移（表、状态行、触发器）+ 构建任务 + 保留期对齐 + 开关，汇总表还不被读。附触发器和构建的单测。
2. 窗口切分的公共函数 + `ModelStats`、`UsageTrend` 改读，加对照测试。
3. `Trend`、`Models` 改读。
4. 排行改读，加当前页再算分位数的优化，跑百万行压测，记录 `EXPLAIN ANALYZE`。
5. `ops_metrics_hourly_models`（等 #114 合并）。

## 待评审的问题

1. 样本数组方案的存储开销是否可以接受？如果不接受，退路是排行的分位数列一律只对当前页从原表补算，按延迟列排序时退回原表。
2. 半小时时区是否需要第一期就支持（目前是整个查询退回原表）？
3. 读取开关是否要能在「系统设置」里不重启切换？
