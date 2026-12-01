# backend/internal/handler/admin/

## Responsibility

管理后台 HTTP Handler 层（Admin API Controller），承载 `/api/v1/admin/**` 全部端点：

- 账号池与凭据（含 Codex 导入、影子父账号、上游账单探测）
- 分组与定价、用户与配额、系统设置
- 运营监控（Ops：错误日志、告警、实时流、快照）
- 渠道与渠道监控、支付/兑换/推广/返利、订阅
- 审计日志、插件、备份与数据管理、合规确认

只做协议适配与权限投影，业务规则在 `internal/service`。

## Design

- **35 个 `XxxHandler` struct，构造函数注入 service**。方法数分布：`AccountHandler` 68（3393 行）、`OpsHandler` 48、`SettingHandler` 41、`GroupHandler` 25、`UserHandler` 19、`PaymentHandler` 17、`DataManagementHandler` 17。
- **可选依赖后置挂载**：`SetUpstreamBillingProbeService`、`SetOllamaCloudUsageService`、`SetOpenCodeGoUsageService`、`SetClaudeResetCreditService`、`SetStepUpDeps`，避免构造函数参数无限膨胀。
- **按子域拆文件而非拆包**（同包共享 helper，避免循环依赖）：
  - 账号：`account_handler.go` + `account_data.go` + `account_codex_import.go` + `account_*_usage.go` + `account_shadow_parent.go` + `account_upstream_billing_probe.go` + `account_upstream_billing_rates.go`
  - 设置：`setting_handler.go` + `setting_handler_update.go`(2556 行) + `setting_handler_audit.go` + `setting_handler_runtime.go` + `setting_handler_email.go` + `setting_handler_email_blacklist.go` + `setting_handler_recharge_bonus.go`
  - 运营：`ops_handler.go` + `ops_alerts_handler.go` + `ops_ws_handler.go` + `ops_dashboard_handler.go` + `ops_snapshot_v2_handler.go` + `ops_system_log_handler.go` + `ops_ingress_reject_handler.go`
- **幂等写入**：`idempotency_helper.go` 的 `executeAdminIdempotent(scope, payload, ttl, fn)` / `...WithTimeout` 委托 `service.IdempotencyCoordinator`；降级模式二选一 `idempotencyStoreUnavailableFailClose` / `FailOpen`；scope 由 `adminaccess` 与请求体哈希共同决定。
- **受限管理员密钥（scoped admin key）**：
  - 鉴权：`adminaccess.Principal` / `Policy` / `RouteAllowed` / `AllowsAccount` 做路由级 + 资源级校验
  - 投影：`scoped_admin_{content,subscription,usage}_response.go` 用字段白名单，只回 ID 不回关联对象，防止受限密钥读到原始 Key、用户余额
  - 管理：`custom_admin_key_*.go` 实现密钥 CRUD、Codex 导入、代理/用户/分组绑定与统计；`custom_admin_key_accounts.go` 的 `ScopedAdminKeyAccounts` 是挂在 admin 路由组上的中间件
- **读路径缓存**：`snapshot_cache.go` 提供 TTL + `singleflight` + ETag 的进程内缓存；`dashboard_query_cache.go`（trend / model / group / users-trend / apikeys-trend 五个 30s 缓存）、`usage_query_cache.go`（`usageStatsCache`）、`account_today_stats_cache.go` 按过滤条件序列化为 cache key。
- **校验标签由平台清单驱动**：`platform_validation.go` 在 `init()` 向 go-playground validator 注册 `group_platform` / `concrete_platform`，取值来自 `domain/platforms.go`，新增平台无需改 binding tag。
- **命名约定**：`<domain>_handler.go`；请求体 struct 就近定义（`CreateUsageCleanupTaskRequest`、`BatchUpdateRedeemCodesRequest`、`optionalLimitField`）；响应统一 `response.Success` / `response.Paginated` / `response.ErrorFrom(infraerrors)`。

## Flow

1. `routes/admin.go` 挂载中间件链：`adminAuth` → `panelRateLimiter.Global()` → `auditLog` → `AdminComplianceGuard` → `h.Admin.Account.ScopedAdminKeyAccounts`，再按子域 `registerXxxRoutes` 分组注册。
2. Handler 解析 `c.Param` / `c.Query` / `ShouldBindJSON`（validator tag 校验平台、必填、范围）；时间范围统一走 `pkg/timezone` 的 `ParseInUserLocation` / `StartOfDayInUserLocation`。
3. 受限密钥路径：`adminaccess.RestrictedFromContext` 取 Principal → `RouteAllowed` 校验路由 → `AllowsAccount` 校验资源 → 响应走 `scopedAdmin*DTO` 投影。
4. 调 service：`service.AdminService`（账号/分组/用户 CRUD）、`SettingService`、`OpsService`、`DashboardService`、`UsageService`、`ChannelService`、`PaymentService`、各平台 OAuth Service。
5. 写操作包 `executeAdminIdempotent`；成功后失效相关缓存（`billingCache`、`snapshotCache`、`account_today_stats_cache.go`）。
6. 出口：`response.Success(c, dto)` 或 `response.Paginated`；错误经 `response.ErrorFrom` 映射 `infraerrors` 的 code/status。

## Integration

- **上游依赖**：
  - `internal/service`：AdminService、SettingService、OpsService、DashboardService、UsageService、ChannelService、PaymentService、各平台 OAuth Service、IdempotencyCoordinator、PluginManager、UpstreamBillingProbeService、OllamaCloudUsageService、OpenCodeGoUsageService、ClaudeResetCreditService
  - `internal/handler/dto`（service→DTO 映射）、`internal/handler/quotaview`
  - `internal/pkg/{response,errors,adminaccess,usagestats,pagination,timezone,logger,typesafe,claude,openai,geminicli,antigravity,xai}`、`internal/domain`、`internal/platform/liveattestation`
- **被消费**：`handler.go` 的 `AdminHandlers` 聚合根 + `wire.go` 的 `ProvideAdminHandlers`（含 `securityaudit.PromptAdminHandler` 跨包挂载）→ `routes/admin.go`。
- **跨层契约**：依赖 `server/middleware` 的 `AdminAuth` / `AuditLog` / `StepUpAuth` / `AdminComplianceGuard` 与 context 取值（`GetUserRoleFromContext`、`GetAuthSubjectFromContext`、`auth_method`）；`adminaccess` 的权限目录（`PermissionCatalog`）同时下发给前端密钥编辑表单。
- **对外 API 面**：`/api/v1/admin/{dashboard,users,groups,accounts,settings,ops,channels,payments,redeem,promo,affiliate,subscriptions,usage,audit-logs,plugins,backup,compliance,risk,prompt-audit}`，以及 `/api/v1/plugin-ui/:token/*path` 静态资源。
