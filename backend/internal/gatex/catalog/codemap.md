# backend/internal/gatex/catalog/

## Responsibility

GateX 的 **Model Catalog Domain Service + Publication Reconciler**：管理公开模型 code、其版本化内容（展示字段、价格）与服务它的上游账号（source），并把已发布集合投影到上游「公共网关」（group allowlist、channel、composite routes、account 绑定）。

S1 全本地（草稿/版本/source），S2 发布，S3 成员授权（`Model.Access`）。

## Design

- **Copy-on-write 版本**：版本在被冻结前原地编辑；需要草稿而草稿已冻结/不存在时先复制最新版本，因此已发布快照永不改变。
  - 无差异的保存不写；草稿改回已发布内容则丢弃草稿，使 "pending" 恒等于真实差异。
- **乐观并发**：每次写都带 `row_version`，落后即 `ErrStale`。
- **纯函数规划层**（`plan.go`）：`TargetModel` + 规划函数把「已发布模型集合」算成上游目标状态，无 I/O；`publish.go` 负责应用。
  - `NoModelsSentinel = "gatex:none"` 表示「什么都没发布」的关闭态（上游拒绝空 allowlist，禁用又等于全开）。
- **发布 = 记录意图 + Reconcile**：`Publish`/`Delist` 在一个 GateX 事务里冻结版本并记录意图，然后跑 `Reconcile`。
  - Reconcile 在集群级 advisory lock（`PublishLockNamespace = 0x47584350` / `PublishLockKey = 1`，"GXCP"）下从全部已发布模型 + 待处理意图算出完整目标状态并写上游。
  - 运行是 **detached** 的：关标签页不中断、不丢结果。
- **失败隔离**：单个 source 不可服务（provider mapping 缺 code、账号不再是 provider）只让该模型失败（保留意图 + `last_publish_error`，下次 Reconcile 重试）；共享对象（group/channel/routes/allowlist）失败则整轮失败并保留全部意图。
- **写入顺序**：code 先离开 allowlist → accounts → channel → routes → code 最后进入 allowlist；纯删除时中间步骤逆序。
- **所有权边界**（`ownership.go`）：只有经「模型供应商」创建、有 `gatex_providers` 行的账号才能当 source（否则 `ErrAccountNotProvider`）。
  - provider 记录拥有 `model_mapping` 与 Responses WebSocket flags，catalog 只做 group 绑定，绝不写凭据。
  - `LockPublish` 让 provider 编辑与 reconcile 串行。
- **上游只经服务**（`upstream.go`）：`Upstream` 接口全部走上游 `AdminService`/`ChannelService`（校验、缓存失效、调度 outbox），绝不直接 SQL 写上游表。
- **文件构成**：`publish.go`（1586 行，发布与对账）、`service.go`（985 行，CRUD + 版本 + source）、`catalog.go`（571 行，常量与校验）、`plan.go`（270 行，纯规划）、`upstream.go`（127 行，上游端口）、`ownership.go`（102 行，锁与所有权）。

## Flow

1. `POST /admin/catalog/models/:id/publish` → `Publish`：事务内锁模型行 → 冻结版本 → 记录意图 → 提交。
2. `Reconcile`：取 `LockPublish` → 读全部已发布模型与意图 → `plan.go` 算 `TargetModel` 集合与每个 source 的可服务性 → 按顺序写上游 → 记录 `DesiredRev`/`AppliedRev`。
3. `Gateway(ctx)` 读当前状态（`PendingModels`、`DesiredRev`、`AppliedRev`）；`Drift(ctx)` 比对上游实际状态，`WatchDrift` 只报告不修复。
4. 变更后触发 `onChange` 钩子（`SetChangeHook`，module 里接 `grants.Service.Changed`），刷新成员模型授权快照。
5. 启动时 `Module.run` 若发现 `PendingModels > 0` 或 `DesiredRev > AppliedRev` 先跑一次 `Reconcile`。

## Integration

- **依赖**：`gatex/store`（`Querier` 兼容 `*sql.DB`/`*sql.Tx`/`*sql.Conn`）、上游 `internal/service`（`AdminService`、`ChannelService`、`Account`/`Group`/`Channel`/`CompositeModelRoute` 类型）、`internal/domain`、`lib/pq`。
- **被消费**：`gatex/httpapi`（`registerCatalog`，13 个 handler，全部平台管理员 + 审计）、`gatex.Module`（构造、启动 reconcile、`WatchDrift`）、`gatex/providers`（`providers.Drafts`/`providers.Catalog` 适配，`publishLock` 在 module.go:741）、`gatex/grants`（变更钩子）。
- **错误契约**：`ErrNotPublishable`、`ErrReconcileFailed`、`ErrNoUpstream`、`ErrAccessConflict`、`ErrNotInProviderMapping`、`ErrStale`、`ErrAccountNotProvider`。
- **运行模式**：simple 模式下上游拒绝 composite group，因此 `catalog.Upstream` 为 nil，catalog 仍可读写但发布返回 503（`ErrNoUpstream`）。
