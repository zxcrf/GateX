# backend/internal/securityaudit/

## Responsibility

Prompt 内容安全审计子系统（Domain Service + Queue/Worker + Repository + Admin API）。对网关请求的 prompt 做内容安全判定，支持 `off` / `async_audit` / `blocking` 三种模式，并与旧版 `service.ContentModerationService` 协同仲裁。同时提供管理面配置、运行时快照、事件检索与删除、endpoint 探活。

## Design

- **分层**：`prompt_types.go` 领域类型与常量 → `prompt_config.go` + `prompt_config_store.go` 配置（`ConfigStore` 接口 / `ConfigManager` 实现，`atomic.Pointer` 快照 + Redis 失效订阅）→ `prompt_snapshot.go` 协议无关 prompt 抽取 → `prompt_guard.go` 同步评估 → `prompt_enqueue.go` + `prompt_worker.go` 异步队列 → `prompt_repository.go` + `prompt_event_repository.go` PostgreSQL 持久化 → `prompt_payload_store.go` Redis 原文存储 → `prompt_qwen3guard.go` + `prompt_scanner.go` 扫描器与结果归一化 → `prompt_service.go` 门面 → `prompt_handler.go` 管理 API → `coordinator.go` 新旧引擎仲裁。
- **接口边界**：`ConfigStore`、`JobRepository`、`EventRepository`、`PayloadStore`、`PromptScanner`、`Metrics`、`Clock`、`LegacyEngine`、`PromptEngine`、`PromptAdminService`；`prompt_module.go` 的 wire `ProviderSet` 绑定具体实现。
- **Job 状态机**：`staging → queued → processing → done/failed/retry`。`CreateStagingWithCapacity` 在单事务内做容量准入（`ErrQueueFull` / `ErrQueueAdmissionBusy`），`ClaimNextJob` 用 `claim_version` 乐观锁 + lease，`ReclaimStale` 回收过期 lease。
- **并发控制**：`GuardEvaluator` 双层信号量（全局 64 + 每 endpoint 16，溢出计 `bulkhead_full`）；`Runner` 固定 `MaxWorkerCount` worker + 每 worker 容量 1 的 wake channel（`Notify()` 非阻塞广播）；`PromptService.enqueueSlots` 限制在途 enqueue。
- **失败语义显式化**：`ConfigManager.configUntrusted` + `expectedBlocking` 组合 —— 持久化要求 blocking 但配置加载失败时 fail-closed；默认 off 部署不会因配置不可信而全量拦截。`GuardError` 携带稳定 error code（`prompt_guard_unavailable` / `prompt_guard_invalid_response` 等）。
- **脱敏与出站安全**：`PromptSnapshot.Redacted()` 清空 `ScanText`；`prompt_logging.go` 白名单字段 + 稳定错误码；`prompt_outbound_security.go` 校验 base URL、限制响应体 256KB、构造受限 HTTP client（SSRF 防护）。
- **结果归一化**：`NormalizeCategory` / `ParseQwen3Guard` / `AggregateResults` 把多 scanner、多 chunk 结果合并为 `NormalizedResult`（decision / risk_level / action / categories / scores / evidence），`BuildIssueSummaries` 生成中文可读摘要。

### 文件聚类

| 聚类 | 文件 |
|---|---|
| 领域类型 | `prompt_types.go`（`Mode` / `DecisionKind` / `EventDecision` / `RiskLevel` / `Action` / `Request` / `PromptSnapshot` / `NormalizedResult` / `Decision` / `RuntimeSnapshot`） |
| 配置 | `prompt_config.go` `prompt_config_store.go` |
| 抽取 | `prompt_snapshot.go`（Anthropic / OpenAI / Responses / Gemini / SystemOne 各协议 segment 抽取） |
| 同步评估 | `prompt_guard.go` `prompt_scanner.go` `prompt_qwen3guard.go` `prompt_outbound_security.go` |
| 异步队列 | `prompt_enqueue.go` `prompt_worker.go` `prompt_payload_store.go` |
| 持久化 | `prompt_repository.go` `prompt_event_repository.go` |
| 门面 / 仲裁 | `prompt_service.go` `coordinator.go` `coordinator_legacy.go` |
| 管理面 | `prompt_handler.go` `prompt_issue_summary.go` |
| 可观测 | `prompt_metrics.go` `prompt_logging.go` |
| 装配 | `prompt_module.go` |

## Flow

1. 网关 handler（`internal/handler/security_audit_helper.go`）构造 `securityaudit.Request`（request_id / user / api_key / group / protocol / model / body / stage）→ `Coordinator.Check`。
2. `Coordinator` 按 `PromptEngine.EffectiveMode()` 分派：`off` → 只跑 legacy；`async_audit` → `Enqueue`（best-effort）+ legacy；`blocking` → 并行跑 legacy 与 prompt 评估，`prioritize` 取更严格结果。
3. **blocking 路径**：`PromptService.Evaluate` → `ExtractBlockingPromptSnapshot` → `GuardEvaluator.Evaluate` → `SplitRunes` 分块 → `scanWithFailover`（多 endpoint 故障转移）→ `AggregateResults` → `PromptDecision`；同时 `RecordBlocking` 落事件。
4. **async 路径**：`Enqueuer.Enqueue` → `ExtractPromptSnapshot` → `CreateStagingWithCapacity` → `RedisPayloadStore.Set`（原文，TTL 30min）→ `PublishQueued` → `Runner.Notify` → worker `ClaimNextJob` → 取 payload → 扫描 → `Complete` / `Retry` / `Fail`。
5. **管理面**：`PromptAdminHandler` 暴露 config / runtime / events / probe / delete，经 `routes/admin.go` 的 `/api/v1/admin/prompt-audit/*` 注册。
6. **配置热更新**：`ConfigManager.refreshLoop` 周期重载 + `subscribeLoop` 监听 Redis 失效频道，`Reload` 成功后原子替换 `activeConfigSnapshot` 并递增 `ConfigVersion`。

## Integration

- **被消费**：`internal/handler`（`GatewayHandler` / `OpenAIGatewayHandler` 的 `securityAuditCoordinator`、`Handlers.PromptAudit`、`security_audit_errors.go` 的协议化错误输出）、`internal/server/routes/admin.go`（`registerPromptAuditRoutes`）。
- **依赖**：`internal/service`（`SettingRepository`、`SecretEncryptor`、`ContentModerationService`）、`internal/config`、`database/sql`（PostgreSQL）、`redis/go-redis`、`google/wire`。
- **装配与生命周期**：`cmd/server/wire_gen.go` 按 `ConfigManager → PostgreSQLRepository → RedisPayloadStore → OpenAICompatibleScanner → AtomicMetrics → PromptService → PromptAdminHandler → Coordinator` 装配；`cmd/server/main.go` 调 `app.PromptAudit.Start(ctx)`。
- **外部契约**：设置键 `prompt_audit_config` / `risk_control_enabled`；Redis 失效频道 `sub2api:prompt_guard:config:invalidate`；payload 前缀 `sub2api:prompt_audit:payload:`；默认扫描模型 `sileader/qwen3guard:0.6b`。
- **错误码契约**：`prompt_guard_blocked` / `prompt_guard_unavailable` / `prompt_guard_invalid_response` / `prompt_audit_config_conflict` / `prompt_audit_config_unavailable` / `prompt_audit_encryption_key_required` / `prompt_guard_requires_audit_enabled`，由 handler 映射为各协议错误体与 WebSocket close code。
