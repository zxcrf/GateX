# backend/internal/server/middleware/

## Responsibility

HTTP 中间件层（Middleware / Cross-Cutting Concern Layer），基于 Gin `HandlerFunc`。承担四类职责：

- **Authentication**：JWT（`jwt_auth.go`）、可选 JWT（`optional_jwt_auth.go`）、管理员双通道（`admin_auth.go`：`x-api-key` / Bearer JWT / WebSocket subprotocol）、API Key（`api_key_auth.go`、`api_key_auth_google.go`）。
- **Authorization / Admission**：`admin_only.go`、`step_up.go`（敏感操作 TOTP 二次验证）、`admin_compliance.go`（管理员合规确认）、`backend_mode_guard.go`（backend 模式收敛自助面）、`group_model_allowlist.go`、`gatex_model_grants.go`、`request_field_conflict.go`、`request_body_limit.go`。
- **Observability**：`request_logger.go`（request-scoped zap logger）、`client_request_id.go`、`server_timing.go`（Server-Timing 头）、`audit_log.go`（操作审计）、`ingress_reject.go` + `ingress_reject_access_sampler.go`（准入拒绝指标与采样）。
- **Response Hygiene**：`cors.go`、`security_headers.go`（CSP nonce）、`recovery.go`、`logger.go`、`request_body_memory.go` / `request_body_read_failure.go`（请求体读取失败统一响应）。

## Design

- **一文件一关注点**，命名 `<concern>.go` + `<concern>_test.go`；导出构造函数 `NewXxxMiddleware(...)` 或 `Xxx(...) gin.HandlerFunc`。
- **具名类型 + wire 注入**：`wire.go` 把 `gin.HandlerFunc` 提升为 `JWTAuthMiddleware` / `OptionalJWTAuthMiddleware` / `AdminAuthMiddleware` / `APIKeyAuthMiddleware` / `AuditLogMiddleware` / `StepUpAuthMiddleware`，由 `ProviderSet` 交给 `server.SetupRouter` 形参，路由层不自行构造。
- **上下文契约集中**：`middleware.go` 定义 `ContextKey` 常量（`user` / `user_role` / `api_key` / `subscription` / `force_platform` / `ops_fallback_api_key`）；`auth_subject.go` 的 `AuthSubject{UserID, Concurrency}` 是唯一身份载体，读取器 `GetAPIKeyFromContext` / `GetAuthSubjectFromContext` / `GetUserRoleFromContext` / `GetSubscriptionFromContext`。
- **协议无关错误写入器**：`GatewayErrorWriter` 函数类型 + `AnthropicErrorWriter` / `GoogleErrorWriter` / `OpenAIErrorWriter`，同一准入逻辑按入口协议输出错误体。
- **依赖倒置小接口**：`stepUpGrantChecker` / `stepUpUserReader` / `stepUpSettingReader`、`jwtUserReader` / `userActivityToucher`、`panelRateLimitAllower`、`IngressRejectRecorder`、`GatexModelGrantSource`。
- **后置安装钩子**：`atomic.Pointer` 全局注册，允许 GateX 模块在路由构建后注入而不改上游文件 —— `SetGatexGatewayTap`（`gatex_hook.go`）、`SetGatexModelGrantSource`（`gatex_model_grants.go`）、`SetIngressRejectRecorder`（`ingress_reject.go`）。
- **失败模式显式化**：面板限流 Redis 异常 fail-open（`panel_rate_limit.go`）；step-up 服务不可用 fail-closed 503；MCP 传输限流 fail-close；准入默认拒绝。

### 文件聚类

| 聚类 | 文件 |
|---|---|
| 认证 | `jwt_auth.go` `optional_jwt_auth.go` `admin_auth.go` `api_key_auth.go` `api_key_auth_google.go` `auth_subject.go` |
| 授权 / 门控 | `admin_only.go` `step_up.go` `admin_compliance.go` `backend_mode_guard.go` `session_binding.go` |
| 网关准入 | `group_model_allowlist.go` `gatex_model_grants.go` `request_field_conflict.go` `request_body_limit.go` `request_body_memory.go` `request_body_read_failure.go` |
| 限流 | `panel_rate_limit.go` `ingress_reject.go` `ingress_reject_access_sampler.go` |
| 可观测 | `request_logger.go` `client_request_id.go` `logger.go` `server_timing.go` `audit_log.go` `request_metadata.go` |
| 响应 / 基础设施 | `cors.go` `security_headers.go` `recovery.go` `middleware.go` `wire.go` `gatex_hook.go` |

## Flow

1. **全局链**（`server/router.go`）：`RequestLogger` → `SessionBindingContext` → `Logger` → `CORS` → `SecurityHeaders` → `ServerTiming` →（`web` 前端中间件）→ 路由。
2. **网关链**（`routes/gateway.go`）：`RequestBodyLimit` → `ClientRequestID`（经 `GatexGatewayTap` 包装）→ `OpsErrorLogger` → `InboundEndpoint` → `APIKeyAuth` → `GroupModelAllowlist`（经 `GatexModelGrants` 包装）→ `RejectConflictingRequestFields` → `compositeTarget` → `RequireGroupAssignment` → handler。
3. **APIKeyAuth 七段**：提取 Key（Bearer / `x-api-key` / `x-goog-api-key`，query key 直接 400）→ 无效鉴权滥用限流 → `GetByKey` → 基础鉴权（Key 状态 / IP 白黑名单 / 用户状态 / 分组可用与归属）→ `RunModeSimple` 早退 → 订阅加载 → 计费执行（`/v1/usage`、`/v1/sub2api/billing`、异步生图查询 `skipBilling`）→ 写上下文 + `TouchLastUsed` → `Next`。
4. **拒绝路径**：统一 `MarkIngressRejected(reason)` 打标 → 响应后 `recordIngressReject` 取 `SecurityClientIP`（IPv6 归一到 /64）与 user/apiKey 交给 Ops 采样器限速上报。
5. **审计夹层**：`NewAuditLogMiddleware` 在 `c.Next()` 前后夹住请求 —— 前置按 `method + FullPath` 判定是否记录、按上限读 body 并用 `restoredBody` 回填、`RedactAuditBody` 脱敏；后置组装 `service.AuditLog`（actor / auth_method / credential 掩码 / params / query）并 `auditService.Record`。
6. **step-up 门控**：`enforceStepUp` 依次校验功能开关 → 机器凭证拒绝（`MachineCredentialReason`）→ 用户 TOTP 已启用 → 当前会话持有 step-up grant（`StepUpSessionKey` 优先绑 session ID）。

## Integration

- **被消费**：`internal/server/router.go`（全局链 + 分组链）、`internal/server/http.go`（`Recovery`）、`internal/server/routes/*`（网关与管理面分组）；`wire.go` 的 `ProviderSet` 由 `cmd/server/wire_gen.go` 装配。
- **依赖**：`internal/service`（`APIKeyService`、`SubscriptionService`、`AuthService`、`UserService`、`SettingService`、`AuditLogService`、`TotpService`、`OpsService`）、`internal/config`、`internal/middleware`（Redis 限流原语）、`internal/pkg/{ctxkey,ip,logger,httputil,requestmodel,googleapi,adminaccess}`。
- **对外契约**：`ContextKey*` 与 `Get*FromContext` 被 handler 层广泛读取；`MarkIngressRejected` / `IngressRejectReason` 被 routes 与 handler 调用；`SetIngressRejectRecorder` 由 router 注入 `OpsService`；`SetGatexGatewayTap` / `SetGatexModelGrantSource` 由 GateX 模块注入；`EnforceStepUp` / `EnforceStepUpAlways` 供 handler 按请求内容条件触发。
- **跨层不变量**：`ContextKeyOpsFallbackAPIKey` 与 `ContextKeyAPIKey` 严格区分 —— 前者只服务 Ops 错误日志，写入它不代表请求已通过鉴权。
