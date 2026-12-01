# backend/internal/gatex/store/

## Responsibility

GateX 的 **DAO / Repository Layer**：手写 `database/sql` 仓储，覆盖 `gatex_*` 自有表与上游表（`users`、`api_keys`、`user_platform_quotas`、`audit_logs`）的只读视图。

不使用 Ent 实体，但可以加入 ctx 中携带的上游 Ent 事务——这是 GateX 与上游写操作能保持原子的唯一机制。

## Design

- **事务穿透**：`Store.WithTx(ctx, fn)`（store.go:70）若 ctx 已带 Ent 事务则直接加入，否则开一个 Ent 事务放进 ctx。
  - 上游仓储用 `dbent.TxFromContext` 解析同一事务，因此 GateX 与上游写可在同一原子单元。
  - `ex(ctx)` 统一解析 executor（事务或连接池）。
- **重试**：`Retry` / `WithTxRetry` 只对 `domain.ErrRetryable`（40P01 死锁、40001 序列化失败）重跑，指数退避 + jitter（`retryBackoffBase = 5ms`）。
- **行锁**：`rowlock.go` 的 `AcquireRowLock` 用 two-int4 advisory lock（`ProjectionLockNamespace` + native user id），与 bootstrap/migration/上游的 bigint 锁键空间隔离；ctx 带事务时拒绝（`ErrLockInTransaction`）。
- **投影队列**：`pending.go` 是 `gatex_projection_pending` 的完整 API。
  - 入队：`EnqueueProjection{IDs,Member,User,Team,Subtree}` / `EnqueueAllMembers`，set-based，必须在变更的同一事务内调用。
  - 出队：`PendingVersion` + `ClearPending`（compare-and-delete）。
  - 失败与监控：`MarkPendingFailed`、`ListPending`、`PendingStats`、`ListProjectionRows`。
- **文件按表/聚合切分**：
  - 树与成员：`teams.go`（path 前缀做 scope）、`members.go`（最大，含 `ReadMemberTruth`/`GetNativeRole`/`LockMembershipContext`）、`users.go`。
  - 上游视图：`upstream_views.go`（只读 + `LockKeyOff`/`UnlockKeyOn`）。
  - 资金与账本：`transfers.go`（幂等 `InsertBalanceTransferKeyed`）、`balances.go`、`counterparts.go`。
  - 辅助：`resolve.go`、`leftovers.go`、`dangling.go`、`audit.go`、`filters.go`（`StatusFilter`，零值 = NonRemoved）、`util.go`（`validScope` 校验 LIKE 前缀）。
- **命名约定**：`Get*Raw` 返回未过滤的原始行（含软删），`List*ByScope*` 走 path 前缀，`*Opts` 变体接受 `filters`/`Page`，`Lock*` 表示 `SELECT ... FOR UPDATE`，`Iter*` 表示流式游标（`IterLiveMembersByTeam`）。

## Flow

1. service 层调 `st.WithTx(ctx, fn)`。
2. fn 内先读真值（`GetMemberDetail`/`ReadMemberTruth`/`ListAncestors`），再写 GateX 表。
3. 同一事务内 `EnqueueProjection*` 把受影响的 native user id 入队。
4. 提交；`MapErr` 把 pq 错误码映射成 `domain.ErrRetryable`/`ErrNotFound`/`ErrConflict`。
5. 读路径（usage/dashboard）直接走 `Store.DB()` 或 `List*` 查询，不写。

## Integration

- **依赖**：`gatex/domain`（实体、错误）、`ent`/`entsql`（仅为事务桥接）、`lib/pq`。
- **被消费**：`teamsvc`（主要写方）、`authsvc`（`MemberLookup` 切片）、`usage`（读 member 行集合与 `usage_logs`）、`httpapi`（`ScopeStore` 切片）、`catalog`（`Querier` 兼容 `*sql.DB`/`*sql.Tx`/`*sql.Conn`）。
- **约束**：HTTP 层禁止直接调用 store 的 mutator（`Set*`/`Replace*`/`Remove*`/`Move*`/`Enqueue*`），只有 `teamsvc` 能把 GateX 变更、队列项与上游投影放在一起。
- **并发规则**：跨多个 GateX user 的事务必须按 user id 升序加锁，否则可能死锁（PostgreSQL 40P01 → `ErrRetryable`）。
- **迁移**：依赖 `gatex_0002`、`gatex_0003` 等迁移先于 `teamsvc.New` 应用。
