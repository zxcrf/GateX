# 全平台异步作业队列与定时调度（gatex/jobs）

> Issue: [#136](https://github.com/zxcrf/GateX/issues/136) · Slice 2 [ #139 ](https://github.com/zxcrf/GateX/issues/139) · Slice 3A [#141](https://github.com/zxcrf/GateX/issues/141) · Slice 3B [#140](https://github.com/zxcrf/GateX/issues/140)
> 状态：Slice 2 / 3A / 3B 均已落地（核心队列与调度、运维 HTTP API、业务周期任务接入）。

## 1. 目标与不变量

GateX 需要一个**不新增中间件**的可靠异步执行底座：周期任务（含 `#115` 小时预聚合、既有手写 ticker 收编）与业务异步作业（导出、审计、通知、重试、死信）共用一套队列与调度语义。

设计不变量：

1. **River 只出现在一个文件**：`backend/internal/gatex/jobs/river_bridge.go` 是仓库内（除 `internal/repository/migrations_runner_river.go` 迁移底座外）唯一 `import github.com/riverqueue/river*` 的位置。业务包零 River 依赖，River 0.x 升级只改这一个文件。
2. **jobs 包永不 import 业务包**：业务通过 `Schedule`（周期）与 `Register[T]`（异步作业）两个注册点接入。
3. **同事务入队**：原生 `*sql.Tx` 路径用 `EnqueueTx` 与业务写同事务原子提交；Ent 的 `Store.WithTx`（`*dbent.Tx`）**不得**「先提交再塞任务」，确需原子异步走 `*sql.Tx` 或 Outbox。
4. **单 Leader 调度**：调度扫描由持有 PostgreSQL session advisory lock（`694208311321144028`）的副本独占，窗口插入与调度表水位推进在同一个 `*sql.Tx` 内提交。持锁连接每轮 tick 前做一次 3s 超时的探活（`PingContext`）：任何报错即 `pg_advisory_unlock` 尽力解锁、关闭连接、置 nil、`setLeader(false)`、跳过本轮，下一轮重新竞争锁——否则 PG 重启或连接被掐断后服务端已释放锁、其他副本会持锁上任，而原副本仍以为自己独占，形成静默双 Leader。先解锁再关闭是必需的：探活也可能因「服务端慢、撞上 3s 超时」失败，此时会话仍活着且持锁，直接还给连接池会让本副本（或池里同会话的后续请求）再也拿不到锁。
5. **停机先排空作业，再关下游资源**。排空与网关 `closeTimeout` 解耦。

## 2. 运行时拓扑

```
业务包（零 river import）
  │  Schedule(spec, func(ctx, Window) error)        ← 周期任务
  │  Register[T Payload](func(ctx, T) error)        ← 异步作业
  │  Enqueue / EnqueueTx(ctx, *sql.Tx, payload, …)  ← 入队
  ▼
gatex/jobs.Service ── Store（gatex_job_schedules CRUD）
  │                └─ Dispatcher（单 Leader，5s 扫描到期窗口）
  ▼
river_bridge.go ── River client（lib/pq *sql.DB 为主，pgx LISTEN 池仅唤醒）
  ├─ queue default      MaxWorkers=4   短快任务
  ├─ queue maintenance  MaxWorkers=2   清理/聚合/审计
  └─ queue catchup      MaxWorkers=2   历史补齐
```

连接预算：8 个 worker + 每个 worker 副本 **1 条**专用 `pgxpool(MaxConns=1)`（LISTEN/NOTIFY；驱动会 hijack 连接，**禁止多 client 共享 listener pool**）。生产 `database.max_open_conns ≥ 24`（推荐 80），`teamsvc.poolLimit` 不受影响。

## 3. 数据库

### 3.1 River 自建表（`rivermigrate`，Slice 1 落地）

`river_job` / `river_leader`（UNLOGGED）/ `river_queue` / `river_notification` / `river_migration`。启动期在 GateX advisory lock（`694208311321144027`）临界区内由 `repository.ApplyMigrations` 串行执行，多副本安全；`river_migration` 固定 8 行。

保留期由 `Options` 显式配置（默认 completed 7 天 / discarded 30 天 / cancelled 24 小时），防止 `river_job` 膨胀。

### 3.2 GateX 薄调度表 `gatex_job_schedules`（`gatex_0047_job_schedules.sql`）

| 列组 | 列 | 说明 |
|---|---|---|
| 声明 | `id` / `kind` / `queue` | `id` 是稳定主键；`kind` 是业务名（日志/运维展示） |
| 节奏 | `schedule_type` + `interval_seconds` / `cron_expr` / `timezone` | `interval` 与 `cron` 互斥（CHECK）；cron 为 5 字段，默认 `Asia/Shanghai` |
| 补全 | `catchup_policy` / `misfire_grace_seconds` / `max_catchup_windows` / `max_catchup_age_seconds` | 见第 5 节；枚举由 CHECK 约束 |
| 窗口模式 | `window_mode` / `window_delay_seconds` / `next_window_start` | `forward`（默认，窗口起点即触发）或 `closed`（数据区间闭合后才触发，见 §5.1）；`next_window_start` 只在 `closed` 下维护 |
| 重试 | `max_attempts` | 本调度窗口的尝试预算；`0` 表示沿用部署默认 `Options.MaxAttempts` |
| 水位 | `next_run_at` / `last_dispatched_window` / `last_completed_window` | 调度派发与完成水位；两种模式都保证 `next_run_at` 是**下一次真实触发时刻** |
| 运行态 | `last_started_at` / `last_finished_at` / `last_status` / `last_error` / `last_warning` / `last_duration_ms` / `consecutive_failures` | `last_status ∈ {idle,running,succeeded,failed,blocked}` |
| 运维 | `enabled` / `config_overridden` | `config_overridden=TRUE` 后部署默认值不再覆盖参数 |

索引：`idx_gatex_job_schedules_due (next_run_at) WHERE enabled = TRUE`（部分索引，迁移文件全文无 `CONCURRENTLY`）。

启动同步：`Service.SyncDefaults` 对每个已注册 schedule 执行 `INSERT … ON CONFLICT (id) DO UPDATE … WHERE config_overridden = FALSE`。**行为**：

- 新行：`next_run_at` = cron 下一个触发点 / interval 的当前时刻；`closed` 模式另有 `next_window_start` = 包含 `now` 的自然窗起点，`next_run_at` = 该窗结束 + `window_delay_seconds`；
- 已有且未覆盖：仅刷新参数，**不重置** `next_run_at` 与水位（重启不丢进度、不重复补跑）；`closed` 行若 `next_window_start` 已被清空（NULL）则按「模式变更」重新锚定，否则保留；
- 已有且已覆盖：整行不动，运维人工配置长期生效；
- 模式变更（默认值从 `forward` 改成 `closed` 或反之）时 `next_run_at` 与 `next_window_start` 一并按新声明重建。

## 4. 启动与停机

`module.go` 顺序（`jobs_wiring.go` 承载注册与生命周期）：

1. 构造业务服务 → `jobs.New`（不连接）；
2. `m.registerJobs()`：**全平台唯一注册总表**，重复 ID/Kind 直接拒绝启动；
3. `m.Jobs.SyncDefaults(ctx)`：同步声明（短 DB 操作，可用 startup ctx）；
4. `m.Jobs.Start(jobsCtx)`：`jobsCtx = context.WithCancel(context.Background())`，**严禁**传入 `New` 的 startup ctx（`wire.go:91` 的 `defer cancel()` 会立刻取消并让 River 硬停）；
5. `WorkerEnabled=false`（`gatex.jobs.worker_enabled`）时以 insert-only 模式启动：建立 client 供入队，不 `Start`、不跑 dispatcher/listener。

停机：`Module.Stop(ctx)` **最先**调用 `m.stopJobs(ctx)`：

1. 停 dispatcher → `client.Stop(ctx)` 优雅排空（预算 `min(20s, 调用方剩余 deadline)`）；
2. 超时后 `StopAndCancel(5s)`，在途任务收到 `ctx.Done()` 协作退出并退回 `available`；
3. 关闭 listener pool，最后 `jobsCancel()`；
4. 之后才关 ES/DB/Redis 等下游。`Module.Close()` 预算 35s（20+5+10），远小于 `gatex-k8s.yaml` 的 `terminationGracePeriodSeconds: 660`。

停机与取消的区分靠 `Service.stopping`（`Stop` 入口置位）：只有 `stopping` 为真时，处理器返回的 `context.Canceled` 才算「停机打断」——River 不消耗重试次数直接退回 `available`，窗口既不算失败也不置 blocked。**非停机**的 `context.Canceled`（运维 `CancelJob`、他人取消）走失败路径：`oldest_first` 直接置 `blocked`（其余策略记 `failed`）。此外，被取消的窗口若还没被 worker 取到（`available`/`scheduled`），它不会经过完成回调，所以 `CancelJob` 自己补这一步：取消后作业状态为 `cancelled` 且属于 `oldest_first` 时置 blocked；`manual` / `backfill` 回放窗口与运行中作业（由完成回调负责）不在此列。

## 5. 四种补全策略（`CatchupPolicy`）

窗口语义：`Window = [Start, End)`；interval 的窗口以 `next_run_at` 为锚逐段推进，cron 的窗口为 `[fire, next fire)`，时区取 schedule 的 `timezone`（默认 `Asia/Shanghai`，与报表口径一致）。

| 策略 | 停机恢复行为 |
|---|---|
| `skip` | 只派发**最新到期窗口** `Wn`：宽限期（`misfire_grace`，默认 60s，**必须大于** River 最坏 15s 切主耗时）按 `Wn.Start` 判定。停机 3 小时后在 `03:00:05` 恢复（60s 宽限）时，`00:00`/`01:00`/`02:00` 早已过期丢弃，但 `03:00` 在宽限期内必须照常派发；`now - Wn.Start` 超出宽限期才 0 派发并把 `next_run_at` 推进到下一个自然触发点 |
| `latest_only` | 无论错过多少窗口，只派发**最新**的 1 个窗口 `Wk`，然后推进 |
| `newest_first` | 保留最新 `max_catchup_windows`（默认 30）个窗口，按 `Wk → … → W1` 倒序一次性 `InsertManyTx`：最新窗口进 `queue` 且 `Priority=1`，历史窗口进 `catchup` 队列 `Priority=4`；超限缺口写入 `last_warning`，不塞爆队列 |
| `oldest_first` | **严禁一次性入队**。严格链式：只派发最老未完成窗口 `W1`；成功后推进 `last_completed_window` 并在**同一回调内立即派发** `W2`（两次各自原子的写入，靠 `(schedule_id, window_start)` 唯一键幂等，不空转一个扫描周期）；`max_catchup_age` **只裁剪超龄前缀**——逐个判断 `now - win.End > max_catchup_age`，跳过满足条件的窗口、从最老的未超龄窗口开始补，跳过的数量与起止写入 `last_warning`；只有全部到期窗口都超龄（积压深于 100000 窗口的走查上限）时才 0 派发并跳到下一个未来窗口。`W1` 进入死信（`discarded`）或**非停机取消**时置 `last_status='blocked'`，**绝不跳过**跑 `W2`，待运维 `RetryJob`/`RetryBlocked`（重投 + 清 blocked）后自动续跑 |

去重：所有窗口作业以 `(schedule_id, window_start)` 为唯一键——`scheduleWindowArgs` 的这两个字段带 `river:"unique"`，所以改 `timeout_seconds`、`job_kind` 或回放标记都不会改变去重哈希。去重状态集显式取 **live 态**（`available` / `pending` / `retryable` / `running` / `scheduled`），**不含 `completed`**：River 默认状态集含 `completed`（保留 7 天），若不覆盖会让「已完成的同窗口」在 7 天内无法重投，`Backfill` 与手动触发会被静默吞掉。`WithUnique(period>0)` 的周期去重仍保留默认状态集（周期内防重正是要包含 `completed`）。

回放（`manual` / `backfill`）与自然派发的区别只在**完成语义**，唯一键完全相同：

- 回放窗口的完成、失败、取消、死信**绝不**改 `next_run_at` / `last_dispatched_window` / `last_completed_window` / `last_status` / `consecutive_failures`，也**绝不**把 `oldest_first` 链置 `blocked`（`onWindowFinished` 与 `CancelJob` 两侧一致判断），更不会续派链上下一个窗口；
- 唯一例外是**它占住的那一格**：回放与自然窗口同键，若运维先回填了尚未派发的窗口，派发器那次插入会被 live 去重吞掉、但水位照样推进，而回放自身不写完成水位——链就会永远「有在飞」。因此回放**成功**时补写 `last_completed_window = GREATEST(last_completed, window_start)`，且只在水位范围内生效（`window_start <= last_dispatched_window`，从不越过派发前沿、也不在从未派发时凭空造完成）。回放失败不写，链保持等待，等运维重试。

手动回填 `Backfill(ctx, id, start, end, order)` 复用同一套窗口切片与唯一键，不推进水位（纯追加回放）；已完成的窗口可以重复回填（live 态去重，`inserted` 不再恒为 0）。边界语义：

- **窗口起点 `s` 落在 `[start, end)` 内才回放**（`start <= s < end`），不同模式取各自的自然栅格：`interval` 用 `next_run_at`（`closed` 用 `next_window_start`）所在的周期栅格，cron 用调度时区的自然触发点。因此回填窗口与自然窗口共享 `(schedule_id, window_start)` 键，不会切出歪斜首窗；`start` 落在窗口中间时从下一个栅格点开始，**历史区间（锚点之前）同样支持**；
- 区间内没有任何栅格点时返回 `ErrInvalidArgument`（HTTP 400），不再静默返回 `inserted=0`；
- 单次上限 100000 个窗口（超出同样 400）；按 500 条一批调用 `InsertManyTx`（同一事务）。**消费顺序 = 插入顺序**：同一事务内 `scheduled_at` 相同，River 按 `priority → scheduled_at → id` 取作业，所以 `catchup` 队列严格按请求的 `order` 消费；刻意**不**给窗口设未来 `ScheduledAt`（那会把它们放进 `scheduled` 态而不是立即 `available`）。

`TriggerNow(ctx, id)` 插入**以当前时刻为起点的窗口**并打 `manual=true` 标记（`forward` 模式）：它的完成回调**不写任何水位**（`next_run_at` / `last_dispatched_window` / `last_completed_window` / `last_status` 全部不动），也不触发 `oldest_first` 的链式续跑。这样「下一次自然触发在明天 02:00」时手动触发不会把明天的起点写成已完成窗口、污染水位，也不会让链把 `last_completed_window` 推到 `last_dispatched_window` 之后而误判「无在飞」。同一时刻重复触发各自插入一次（手动动作按次执行）。`closed` 模式下改为触发**最近一个已闭合的自然窗**（`End <= now`，`manual=true`，同样不改水位），不会切出非对齐窗口。

### 5.1 闭合数据区间（`window_mode = 'closed'`）

默认 `forward` 的窗口在**起点**触发：处理器与数据写入方并发，可能读到还在写的尾巴。`closed` 模式让窗口在**数据区间闭合之后**才触发：

- `win = [next_window_start, cad.nextStart(next_window_start))`，到期时刻 `next_run_at = win.End + window_delay_seconds`（`window_delay_seconds` 是给数据写入方留的余量，默认 0）。`next_run_at` 始终表示下一次真实触发时间，`/platform/jobs` 的 `next_run_at` / `lag_seconds` 语义不变；
- 派发时把 `next_window_start = win.End`、`next_run_at` 推进到下一个窗口的结束 + 延迟。一次扫描派发**所有已闭合且已到点**的窗口（单次上限 100，超出部分留到下一轮）：周期短于 `Jobs.DispatcherInterval` 时不会积压；`oldest_first` 例外——它一次只发 1 个，由完成回调续派下一个，慢跑不会与下一段重叠。停机期间错过的窗口会在恢复后**逐窗补齐**（不跳过），因为每个窗口代表一段必须落地的数据区间；
- 首次 `SyncDefaults`（或运维把调度切到 `closed`）时，以 `t0 = 包含 now 的自然窗起点` 为锚（interval 取 `now` 按周期向下对齐，cron 取 now 之前最近一次触发），所以当前窗口闭合后立刻首跑，不会白等一个额外周期；
- 因为不存在「要不要跳过」的问题，`catchup_policy` / `misfire_grace` / `max_catchup_age` 在 `closed` 下不参与决策；`oldest_first` 的「失败/取消即 blocked」仍然生效（在派发前统一判断），保证消费掉的区间不会被悄悄越过；
- 运维改 `Every` / `Cron` / `Timezone` / `WindowMode` / `WindowDelay` 时，在同一行锁事务内按 `now` 重算 `next_run_at`（`closed` 同时重算 `next_window_start`），改点位立即生效；已在飞的窗口不会被取消。

### 5.2 业务接入（Slice 3B）

`jobs_wiring.go` 是全平台唯一注册总表，目前登记四类真实周期任务（含 `#179` 的两条用量汇总），旧的手写 ticker 已全部移除：

| schedule ID | 节奏 | 队列 | 补全 | 处理器 |
|---|---|---|---|---|
| `subplans.downgrade` | `interval = 15s` | `default` | `skip` | `m.Plans.RunDue(ctx)`；每成员行锁保证一次只应用一次 |
| `reqlog.retention` | `cron = 0 2 * * *`（`Asia/Shanghai`） | `maintenance` | `latest_only` | `Retention.StartDailyRound`：任意时刻都能发起（补跑）一轮，已在跑的轮次只观察不覆盖 |
| `usage.rollup.hourly` | `cron = 0 * * * *`（`UTC`） | `maintenance` | `closed` + `WindowDelay=10m` | 重算刚闭合小时 + 前 2 个闭合小时（`[win.End-3h, win.End)`），窗口早于「今日 `Asia/Shanghai` 零点」则跳过；只写 `gatex_usage_hourly`（见 [usage-rollup.md](usage-rollup.md)） |
| `usage.rollup.daily_reconcile` | `cron = 0 0 * * *`（`Asia/Shanghai`） | `maintenance` | `closed` + `WindowDelay=15m` | 校准昨日 24 小时进小时表并压缩进 `gatex_usage_daily`，写双层水位；长停机时每天 1 窗补齐 |

`reqlog.retention` 的 ES `_delete_by_query` 是异步任务，因此拆成「每日发起」+「进行中轮询」：`StartDailyRound` / `Poll` 返回「是否仍在运行」，运行中则由 `reqlog.retention.poll`（`maintenance` 队列）在 `+15s` 带 `Unique(0)` 自续派，直到任务结束。payload 带 `scheduled_for` 只用于让后继作业与正在运行的自身不撞 River 的 live 去重（running 也在去重状态集内）。`RetentionState` 字段与系统设置页读取路径不变；`NextRetentionRun` 仍表示下一个 02:00。

## 6. 事务入队边界（红线）

| 场景 | 允许 | 禁止 |
|---|---|---|
| 原生 `*sql.Tx` 内的业务写 | `Service.EnqueueTx(ctx, tx, payload, …)` 同事务 | 提交后再 `Enqueue`（崩溃窗口产生孤儿） |
| Ent `Store.WithTx`（`*dbent.Tx`） | 先落 Outbox 行，事务提交后由投影/作业补偿 | 调用 `EnqueueTx`（类型不兼容）；先提交再塞任务 |
| 只读/非关键异步 | 直接 `Enqueue` | 假定投递成功即业务成功 |

`EnqueueTx` 只接受 `*sql.Tx`，`tx` 为 nil 直接报错。

## 7. Payload 演进（滚动升级 Expand-and-Contract）

River 以 JSON 反序列化历史 args，`kind` 是跨版本契约：

1. **Expand**：新增字段必须可选（零值可解析），先发「能读新字段」的版本；
2. **Observe**：等所有副本都升级、旧队列清空；
3. **Contract**：下一版本才可删除字段或改语义。

**禁止**重命名 kind（会留下无法消费的旧作业）；确需更名走 `JobArgsWithKindAliases` 的多版本流程。Payload 结构体字段带 `json` tag，删除字段前确认 `river_job` 中没有历史行。

## 8. 可观测与运维能力

- 结构化日志：派发（schedule/windows）、失败尝试、死信、blocked、停机排空；
- 事件订阅：`river.EventKindJobFailed` → warn，`discarded` → error（死信告警）；
- `last_warning`：截断的补全缺口、超龄跳过等；
- 运维面（Slice 3A `httpapi` 消费）：`ListQueues` / `ListJobs` / `ListSchedules` / `UpdateSchedule` / `TriggerNow` / `Backfill` / `RetryJob` / `CancelJob` / `PauseQueue` / `ResumeQueue`，外加 `RetryBlocked` 恢复 `oldest_first` 链。契约要点：
  - `QueueInfo` 带 `Paused` / `PausedAt` 与 `StateCounts`（按 `river_job` 聚合各状态计数），队列集合以配置的 bulkhead 为准；
  - `JobFilter` 支持 `Queues` / `Kinds` / `States` / `Tags`（AND 语义）与游标分页 `After`；`ListJobs` 返回 `JobPage{Jobs, NextCursor}`，只有本页填满时才给出 `NextCursor`（为空即末页；River 对任何非空页都会给游标，这里刻意收窄），`JobInfo` 带 `Tags` / `Unique`，以及只读排障字段 `AttemptErrors`（逐次失败尝试的 `Attempt` / `At` / `Error`，既有 `Errors []string` 保留不动）与 `Window`（见 §8.1 的 `window` 契约）；
  - `ScheduleUpdate` 支持 `Every` / `Cron` / `Timezone`（互斥切换，落库时清空另一列），`Validate` 在落库前强校验 cron 语法、IANA 时区（空串直接拒——`time.LoadLocation("")` 会静默当成 UTC，而空 timezone 在 cadence 里表示默认 `Asia/Shanghai`）、数值 CHECK 边界（`misfire_grace ≥ 0`、`max_catchup_windows ≥ 1`、`timeout ≥ 1s`、周期 ≥ 1s）与队列是否已注册；`RowsAffected()==0` 返回 `ErrUnknownSchedule`；
  - `RetryJob` 重投的是 `oldest_first` schedule 的窗口且该 schedule 处于 `blocked` 时，一并清 blocked 恢复链（`RetryBlocked` 内部即走它）。运行中的作业 River 不会重投（静默跳过），所以 `RetryJob` 在重投前后都核对作业状态：仍为 `running` 或重投后没回到 `available` 时返回 `ErrJobNotRetryable` 且**不清** blocked——否则一次无效重投会把 blocked 抹掉、链却停在「有在飞」状态再也推不动；
  - `RetryBlocked`（「恢复被 block 的链」）同时看 `discarded` 与 `cancelled` 两种窗口：取消导致的 blocked 与死信导致的 blocked 必须能被同一个运维动作恢复；
   - 窗口作业统一带 tag `schedule-<净化 id>-<8 位 hash>`（`jobs.ScheduleTag` 导出给 #141 拼过滤条件；River 的 tag 只接受 `[\w-]`，冒号/点会被拒；hash 保证「净化后同名」的两个 id 不共享死信），死信检索先按 tag 在 SQL 里收窄、再按 args 精确过滤，不被相邻 schedule 的死信挤出分页。

### 8.1 运维 HTTP 面（Slice 3A `#141`）

挂在 `/api/v1/gatex/admin/jobs`，仅平台管理员（复用 `/admin` 的 AdminAuth + AdminCompliance + AdminScope 守卫）。`httpapi.Deps.Jobs` 是可选窄接口，`nil` 时不挂载路由；接了但未启用（`ErrDisabled` / `ErrNotStarted`）时全部返回 `503`。`httpapi` 不 import River。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/queues` | 队列、`max_workers`、`paused`/`paused_at`、各状态计数 |
| GET | `/items` | `queue`/`kind`/`state`/`tag`/`schedule`+`limit`+`cursor` 过滤分页；`schedule=<id>` 即 `jobs.ScheduleTag(id)`；每项带 `error_entries` 与（仅窗口作业的）`window`，见下文契约 |
| GET | `/schedules` | 节奏、补全策略、`window_mode`/`window_delay_seconds`/`next_window_start`、`max_attempts`、启停、`config_overridden`、`last_status`/`last_error`/`last_warning`、`last_completed_window`、`next_run_at`、`lag_seconds` |
| PUT | `/schedules/:id` | 启停 / 周期 / 时区 / 窗口模式与延迟 / `max_attempts` / 补全参数，落库前强校验并置 `config_overridden`；全 `nil` 空更新体与越界秒数（`> math.MaxInt32`，PG `INTEGER` 上限）、`max_attempts` 越界（`< 0` 或 `> math.MaxInt32`）直接 400，避免空 PUT 静默锁死默认值刷新；改节奏字段（`every_seconds`/`cron`/`timezone`/`window_mode`/`window_delay_seconds`）会在行锁内按 `now` 重算水位 |
| POST | `/schedules/:id/trigger` | 立即触发一次（`manual`，不改水位） |
| POST | `/schedules/:id/backfill` | `[start,end)` 回填，`order` 默认 `oldest_first` |
| POST | `/schedules/:id/retry-blocked` | 重投死信/取消窗口并清 `blocked`，恢复 `oldest_first` 链 |
| POST | `/items/:id/retry` | 重试 `discarded`/`cancelled` 作业（同时清链上 blocked） |
| POST | `/items/:id/cancel` | 取消待执行/运行中作业 |
| POST | `/queues/:name/pause` `/resume` | 队列级暂停/恢复（名称须为已配置 bulkhead；`river_queue` 行尚未创建时归一为 503） |

`GET /items` 每项的 JSON 契约（Slice 3C `#172`，零新增 SQL / 零数据库迁移、既有 `errors` 字段原样保留）：`errors`（`[]string`，既有字段）与 `error_entries`（`[{attempt, at, error}]`，逐次失败尝试及其时间戳）并存，`error_entries` 为空时输出 `[]` 而非 `null`；`window`（`{schedule_id, job_kind, start, end, manual, backfill?}`）只在 `kind == gatex_schedule_window`、`scheduleWindowArgs` 解析成功且 `schedule_id` 非空时出现，其余作业的 `window` 字段被省略——任意业务 payload 都不会经由该字段外泄。`backfill` 是 `#178` 新增的**可选**字段（`omitempty`）：回填窗口为 `true`，自然派发与手动触发不出现该键，因此 `#176` 已上线的 `/platform/jobs` 前端无需改动即可继续工作。

错误映射（`httpapi/errors.go`）：`ErrUnknownSchedule`/`ErrJobNotFound` → 404（含 `retry-blocked` 对未知 schedule）；`ErrJobNotRetryable` → 409；`ErrDisabled`/`ErrNotStarted` → 503；参数解析、`ScheduleUpdate.Validate`（含 `Local` 时区与 `math.MaxInt32` 上限）、非法回填区间、非法游标 → 400（`jobs.ErrInvalidArgument`）。400 需要的判别点是 Slice 2 补齐的窄哨兵：`ErrInvalidArgument`（游标解码 / 回填参数 / 覆盖校验）与 `ErrJobNotFound`（River `ErrNotFound` 归一），否则这些调用方错误只能落 500。

## 9. 测试

- 单元（`-tags=unit`）：4 种补全策略（宽限期内/外、**长停机后最新窗口仍在宽限期内**、**超龄前缀裁剪与全超龄**、截断与优先级、串行与 blocked 等待）、`Asia/Shanghai` cron 窗口、注册重复拒绝、spec 校验、`ScheduleUpdate.Validate` 全部非法输入、**回填栅格对齐（含边界点、历史区间、cron 时区）**、**前一自然边界搜索（含 DST）**、**closed 模式到期判定/无锚点/blocked 等待**、**closed 初始水位与手动触发取最近已闭合窗**；
- 集成（`-tags=integration`，真实 PG）：`EnqueueTx` 回滚不入队/提交立即可消费、`NewWithPgxListener` 跨副本唤醒（5s poll 下的 NOTIFY 实测）、双副本选主与停机接管、`UniqueOpts` live 态去重与**完成后可再次入队**、4 种策略端到端（`oldest_first` 严格串行 + 死信 blocked + `RetryBlocked` 续跑）、**`Backfill` 重跑已完成窗口**、**`Backfill` 失败/取消不污染水位、不 block `oldest_first` 链**、**回填与自然窗口同键时的水位收口（不永久「有在飞」）**、**回填栅格对齐与 >500 窗口分批保序**、**closed 模式按区间闭合触发与锚点推进**、**closed 模式手动触发取最近已闭合窗且不改水位**、**单调度 `max_attempts` 覆盖全局默认**、**改节奏在行锁内重算 `next_run_at`/`next_window_start`**、**`TriggerNow` 不改水位/不续链**、**取消未开始与运行中的 `oldest_first` 窗口均置 blocked 且 `RetryJob` 恢复**（用占满唯一 worker 的 hold 作业替代 `QueuePause`，消除 #149 的异步生效抖动）、运维面（队列计数与 pause、tag 过滤与游标分页、override 校验与 `ErrUnknownSchedule`）、`config_overridden` 覆盖保留、优雅停机（短任务完成、长任务收到 `ctx.Done()` 并退回 `available`）。

## 10. 已知边界

- `newest_first` 的优先级只在「同一次派发」内区分（River priority 1..4 是队列内排序），历史窗口并发仍受 `catchup` 队列 `MaxWorkers=2` 约束；
- cron 为 5 字段（分钟精度），秒级周期请用 interval；
- `ScheduleUpdate` 改周期/cron/时区/窗口模式/延迟时会在行锁内按 `now` 重算 `next_run_at`（`closed` 同时重算 `next_window_start`）：`forward + interval` 重算后立即到期（等价于「从现在重新开始」），`forward + cron` 跳到新时区下的下一个触发点。改节奏**不会取消在飞窗口**；`closed` 下若已有 `next_window_start` 则保留它、只按时延重算触发时刻，因此不会重放已闭合的窗口；
- `closed` 模式不做补全裁剪（`catchup_policy` / `misfire_grace` / `max_catchup_age` 不参与）：停机错过的区间会逐窗补齐，因为每个区间都是一段必须落地的数据；`oldest_first` 的 blocked 语义仍然生效；
- `closed` 的 interval 栅格按**绝对时长**（epoch 对齐）划分：`Every = 24h` 的窗口边界落在 `Asia/Shanghai 08:00`。需要「按本地自然日/小时切窗」请用 cron + 时区；
- `TriggerNow` 在 `forward` 下窗口起点是调用时刻（不是周期对齐边界），因此不会与自然窗口撞唯一键，两次手动触发各跑一次；`closed` 下取最近一个已闭合的自然窗（对齐），可能与「已闭合但尚未派发」的自然窗同键——此时回放就是那一段的运行：成功由 §5 的水位收口推进前沿，**失败/被取消则非 `oldest_first` 策略下这一段不会被自动补发**（回放不改水位），需要重新回填或重试；`oldest_first` 则会 blocked 等运维重试；
- `gatex-web` 的编辑抽屉目前还不能切换 `window_mode` / `window_delay_seconds` / `max_attempts`，这三个是纯 API 能力（`PUT /admin/jobs/schedules/:id`）。
- HTTP 运维面由 Slice 3A（#141）提供（见 §8.1）；`registerJobs` 已含 `subplans.downgrade`、`reqlog.retention` 与 `#179` 的两条用量汇总 schedule（`usage.rollup.hourly` / `usage.rollup.daily_reconcile`，见 [usage-rollup.md](usage-rollup.md)）。
