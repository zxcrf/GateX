# backend/internal/repository/

## Responsibility

Persistence & Infrastructure Layer（Repository Pattern / DAO + Cache Adapter + Outbound Port Adapter）。393 个 `.go` 文件（144 生产 + 248 测试，其中 98 个带 `//go:build integration`），全部属于单一扁平包 `repository`。承担四类职责：

1. **数据访问**：Ent ORM 类型安全 CRUD + 原生 SQL 复杂查询（批量 upsert、聚合、CTE、`FOR UPDATE` 行锁）。
2. **缓存实现**：Redis 支撑的 `service.XxxCache` 实现（余额、订阅、API Key 鉴权、调度快照、限流窗口、leader 锁）。
3. **出站端口适配**：上游 HTTP 客户端、OAuth 客户端、验证码校验器、S3 对象存储、pg_dump 备份。
4. **基础设施引导**：`InitEnt` / `InitRedis` / `ApplyMigrations` / Wire ProviderSet。

## Design

**依赖倒置（Ports & Adapters）**：所有实现类型均未导出（`accountRepository`、`apiKeyRepository`、`billingCache`、`schedulerCache`），构造函数导出且**返回 service 层接口**而非具体类型：

```go
func NewAPIKeyRepository(client *dbent.Client, sqlDB *sql.DB) service.APIKeyRepository
func NewBillingCache(rdb *redis.Client, ...) service.BillingCache
```

接口定义在 `internal/service`，本包只做实现，编译期断言用 `var _ service.ImageStorage = (*S3ImageStorage)(nil)`。

**双访问路径**：每个 repo 结构体持有 `client *dbent.Client`（类型安全 ORM）+ `sql sqlExecutor`（原生 SQL）。`sqlExecutor` 定义在 `group_repo.go`，仅含 `ExecContext`/`QueryContext`，因此 `*sql.DB` 与 `ent.Tx` 同时满足，可在同一事务内混用 ORM 与裸 SQL。

**事务传播靠 context**：`clientFromContext(ctx, defaultClient)` 读取 `dbent.TxFromContext(ctx)`，repo 方法无需显式接收 tx 参数。

**错误翻译**：`translatePersistenceError(err, notFound, conflict)` 把 `sql.ErrNoRows` / pq 唯一约束冲突映射为 `infraerrors.ApplicationError`（如 `service.ErrUserNotFound`），数据库细节不外泄。

**软删除**：`activeQuery()` 统一附加 `DeletedAtIsNil()` 谓词。

**缓存约定**：key 前缀为包级 const（`billing:balance:`、`apikey:auth:`、`sched:acc:`、`leader:lock:`）；TTL 带**减法抖动**防雪崩（`jitteredTTL`）；CAS 用 Lua 脚本（`leaderLockReleaseScript` 比较 owner token 后 DEL）；失效走 pub/sub 频道（`auth:cache:invalidate`、`subscription:cache:invalidate`）；快照读用 `singleflight` 合并并发回源。

**Outbox 模式**：`scheduler_outbox` / `auth_cache_invalidation_outbox` 以 `MATERIALIZED` CTE 实现 `ListAfterAndReleaseDedup`（读取即认领去重）。

**命名约定**：`<entity>_repo.go` 主实现，`<entity>_repo_<aspect>.go` 按关注点拆分（`usage_log_repo_{insert,query,stats,trend,dashboard}.go`、`ops_repo_{metrics,trends,alerts,histograms}.go`）；`<name>_cache.go` 缓存；`<vendor>_<protocol>_client.go` 出站客户端；`*_integration_test.go` 需真实 PG/Redis。

**共享工具**：`paginationResultFromTotal` / `paginateSlice[T]`（泛型内存分页）、`scanSingleRow`（单行裸 SQL 扫描，避免 `QueryRowContext` 对 `*sql.Tx` 的强绑定）。

**可观测性**：`serverTimingConnector` 包装 `driver.Connector` 记录 DB 耗时，`serverTimingRedisHook` 实现 `redis.ProcessHook` 记录 Redis 耗时，均写入 `internal/pkg/servertiming`。

## Flow

```
handler → service（业务规则）→ service.XxxRepository 接口
                                      ↓
                    ┌─────────────────┼──────────────────┐
              *dbent.Client      sqlExecutor          *redis.Client
              （CRUD/谓词）    （聚合/批量/CTE）    （缓存/锁/限流）
                    ↓                 ↓                   ↓
                PostgreSQL                          Redis
```

典型序列：

- **读**：service 调 repo → 缓存命中直接返回；未命中回源 PG → 写回缓存（带抖动 TTL）。
- **写**：repo 在事务内更新 PG → 提交后向 outbox 表插入事件 / 向 pub/sub 频道 publish 失效信号 → 其他实例订阅后清本地缓存。
- **账号状态变更**：`accountRepository` 持有 `service.SchedulerCache`，状态写入后主动同步调度快照，保证粘性会话及时感知不可用账号。
- **用量落账**：`usage_log_repo_insert.go` 按 `usageLogInsertArgTypes` 固定列序批量插入；`usage_billing_batch_repo.go` 以 `(request_id, api_key_id)` 为幂等键认领去重，拒绝跨用户混批。
- **启动**：`InitEnt` → `timezone.Init` → `DSNWithTimezone` → `applyDBPoolSettings`（clamp 生命周期）→ `ApplyMigrations`（checksum 校验 + `pg_advisory_lock` 串行化 + Atlas baseline 对齐）。

## Integration

**被谁消费**：`internal/service`（唯一主要消费者，接口定义方）；`cmd/server/wire.go` 通过 `repository.ProviderSet` 注入；`cmd/cleanup-ingress-reject-logs` 等运维命令复用部分 repo。

**依赖**：`ent`（生成 ORM 与 schema）、`internal/config`（DSN、池参数、TTL、代理、加密密钥）、`internal/domain`（`channel_monitor_repo.go`、`user_platform_quota_repo.go` 引用领域类型）、`internal/pkg/{pagination,errors,servertiming,tlsfingerprint,proxyurl,proxyutil,httputil,logger}`、`migrations`（嵌入式 SQL FS）、`lib/pq`、`redis/go-redis/v9`、`shopspring/decimal`、`aws-sdk-go-v2`。

**关键导出**：`ProviderSet`（Wire 集合）、`ProvideEnt` / `ProvideSQLDB` / `ProvideRedis`、`InitEnt` / `InitRedis` / `ApplyMigrations`、`NewAESEncryptor`（AES-256-GCM，密钥来自 `cfg.Totp.EncryptionKey`）、`ProvideImageStorageFactory`（返回工厂而非实例，支持设置变更后重建 S3 客户端）、`CreatePrivacyReqClient`。

**注意**：本包是 `ent` 的下游、`service` 的上游——`service` 不能反向被 `ent` 引用，因此跨层共享类型放在 `internal/domain`。
