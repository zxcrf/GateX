# backend/internal/gatex/teamsvc/

## Responsibility

GateX 的 **Service Layer / 领域业务层**：团队树（增删改移）、成员生命周期（映射到上游 `users` 行）、组授权、余额划转、有效状态投影（projection）与对账（reconciliation），全部在基于 scope 的授权之下。

它同时是**唯一允许写上游用户行 status / allowed_groups / role / password 的地方**——由单测解析包源码强制，任何绕过 projector 的写入都会让测试失败。

## Design

- **显式 Actor 授权**：每个方法首参 `Actor`（actor.go），字段私有，只能由 `PlatformActor` / `NewMemberActor` 构造，平台标志不可伪造。
  - 授权顺序固定：① 必须是 team admin 或 platform admin；② 目标必须在 scope 内，否则 `domain.ErrNotFound`（不用 forbidden，避免枚举存在性）；③ 才做操作级权限判断（`ErrForbidden`）。
- **One Writer（projector.go）**：`projectRow` 是唯一写上游行的入口。
  - 取 per-row Postgres advisory lock（`store.ProjectionLockNamespace` + native user id，two-int4 键空间）。
  - 读 GateX 真值 → 算期望状态 → 一次 `UpdateUser`（status + allowed groups + restrict flag 同时写）→ 重读校验。
  - 失败 fail-closed：禁用 + 清空 allowed groups，用 `context.WithoutCancel` 保证取消的请求不能把 containment 变成 exposure。
- **GateX-first 顺序**：先在 GateX 自己的事务里改状态，再由 projector 写上游；不存在 upstream-first 的窗口（那会允许并发 enabler 在 containment 与翻转之间重开一行）。
- **保证收敛的投影队列**（drain.go）：所有影响上游行的变更在**同一事务**内 `store.EnqueueProjection*` 入队；projector 成功后按 version compare-and-delete 出队，失败保留并累加 attempts/last_error；`DrainPending` 兜底。
- **连接池纪律**：`projSem` 上限 = `min(16, max(1,(MaxOpenConns-2)/2))`，在 `New` 时一次性算出；持事务时禁止取行锁（`ErrLockInTransaction`，`go test` 下 panic）。
- **窄接口 Deps**（service.go:109）：`UserRepository`/`AdminUsers`/`SessionRevoker`/`Settings`/`APIKeyLister`/`AuthCacheInvalidator`/`BalanceCacheInvalidator`/`PersonCredentials`/`PlatformQuotaStore`/`RedeemCodeWriter`，全部由上游 service 满足。
- **文件按聚合切分**：
  - `teams.go`（树）、`members.go`（成员）、`people.go`/`people_admin.go`（自然人）。
  - `groups.go`（组授权）、`balance.go`/`balances.go`/`settle.go`（资金）、`keys.go`（API key）。
  - `leftovers.go`（遗留清理）、`resolve.go`（id 反查）、`reconcile.go`（对账）。
  - `projector.go`/`drain.go`（投影）、`doc.go`（包级契约，95 行）。

## Flow

1. HTTP handler 构造 `Actor` → 调 `Service.Xxx`。
2. 授权 + scope 校验（`store.ListSubtree`/`ListAncestors` 的 path 前缀）。
3. `st.WithTx` 内：读真值 → 写 GateX 表（`gatex_teams`/`gatex_members`/`gatex_team_groups`/`gatex_balance_transfers`）→ `EnqueueProjection*` 入队。
4. 事务提交后逐行 `projectRow`：
   - 期望状态 = member、person、team 与全部祖先都 live 且 active 才 active。
   - `AllowedGroups` = 团队当前 grants；`RestrictPublicGroups = true`。
   - 有差异才写，`projectBound` 轮内收敛。
5. 无法确认的行返回 `*ProjectionPendingError`（`ErrProjectionPending`）：变更已记录、会收敛，与「什么都没发生」可区分。
6. 后台 `DrainPending`（module 每 20s±20%）重试队列；`Reconcile` 把上游被手工改动的行收敛回 GateX 真值，并报告 `Tamper`/`RowFailure`/`DanglingGrant`。

## Integration

- **依赖**：`gatex/store`（全部 SQL）、`gatex/domain`（实体与错误）、`gatex/authsvc`（`PersonCredentials`：ForceLogout / AdminResetPassword）、上游 `internal/service`（UserRepository、AdminService、APIKeyRepository、BillingCacheService、UserPlatformQuotaRepository、RedeemCodeRepository）、`internal/pkg/pagination`。
- **被消费**：`gatex/httpapi`（全部 `/team` 与 `/admin` handler）、`gatex`（module.go 的启动 drain/reconcile）、`gatex/usage`（通过 store 读同一批 member 行）。
- **关键不变量**：
  - 上游 `role=admin` 的成员行对非平台 actor 完全不可见（lookup 返回 NotFound、列表/计数剔除、ledger 打码）。
  - root team 与 team_admin 角色保留给平台管理员；`NewMemberActor` 拒绝 root-team actor 与 admin 行。
  - 没有 last-admin 规则：团队可以没有 admin，由祖先或平台代管。
- **运维钩子**：`Preflight(ctx)` 返回配置/池/队列告警（`pool_shrunk`、`pool_unlimited`、`LeftoversWarningCode`），由 module 在启动时记录。
- **已知边界**：已建立的 OpenAI WebSocket 会话在重连前不受撤销影响；上游「ungrouped key scheduling」开启时无组 key 会绕过授权（必须关闭）。
