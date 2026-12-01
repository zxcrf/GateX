# backend/internal/gatex/httpapi/

## Responsibility

GateX 的 **HTTP Transport / Adapter Layer**：DTO 定义与映射、单一 service-error → HTTP 状态码映射器、scope 中间件，以及全部 handler。

Handler 只做「绑定并校验请求 → 从上游身份构造 caller → 调用恰好一个 service 方法」，不含业务规则；业务规则全部在 `teamsvc`/`authsvc`/`usage`/`catalog`/`providers`/`ratelimit`/`grants` 里。

## Design

- **单一错误映射器**：`errors.go` 的 `fail(c, err, data)` / `failReason(c, status, reason, msg)` 把各 service 的类型化错误统一翻译成 `GATEX_*` reason，handler 里没有 switch。
  - 覆盖 `authsvc`/`teamsvc`/`catalog`/`providers`/`ratelimit`/`usage`/`session`/`bootstrap`。
  - reason 例：`GATEX_NOT_FOUND`、`GATEX_PROJECTION_PENDING`、`GATEX_REVOCATION_OPEN`、`GATEX_PURGE_INCOMPLETE`、`GATEX_REQUEST_LOG_*`。
- **显式 DTO**：`dto.go`（606 行）全部响应结构体显式声明，避免 domain 字段（密码哈希、软删标记）意外上线；泛型 `mapSlice[T,U]` 做批量映射，`ids()` 保证 nil 序列化成 `[]`。
- **中间件链**（`middleware.go`）：
  - 公共：`NoStore()`（禁缓存）→ `Gate(ready)`（不可用时 503）→ `BodyLimit`。
  - `/auth`：`SessionAuth()`，只认 `Bearer gxs_...`，上游 JWT 一律 401。
  - `/team`：上游 `JWTAuth` + `BackendModeGuard` + `Global` + 可选 `AuditLog` + `scope.TeamScope()`。
  - `/admin`：`AdminAuth` + `Global` + `AdminCompliance` + `scope.AdminScope()`。
- **ScopeResolver**：从上游中间件留在 gin context 的 subject 解析 `Scope{Actor, Platform, Detail}`，无 per-user 缓存（降级/禁用下一请求即生效）；平台管理员需 `IsPlatformAdminRow` 为真，否则 403；root team path 用 `atomic.Pointer[string]` 缓存。
- **可选路由**：`registerCatalog` / `registerProviders` / `registerGrants` 在依赖为 nil 时直接 return，路由不挂载。
- **读缓存**：`dashboard_cache.go` 是 30s TTL + `singleflight` 的进程内缓存（`dashboardCacheMax = 256`，只缓存成功），`handlers_dashboard.go` 用它包住昂贵的 `percentile_cont` 查询。
- **限流与预算**：`bodyReads` 限制并发大 body 读取，`bodyRefusalAt`/`bodyRefusalSkipped` 对拒绝告警做速率限制；`Heavy` 中间件挂在所有重查询路由上。
- **文件按资源切分**：
  - 大文件：`handlers_team.go`（21 个 handler）、`handlers_admin.go`（13）、`handlers_catalog.go`（13）、`handlers_keys.go`（11）。
  - 中等：`handlers_reqlog.go`（10）、`handlers_providers.go`（9）、`handlers_rate.go`（9）、`handlers_auth.go`（8）、`handlers_usage.go`（6）。
  - 小文件：`handlers_dashboard.go`（5）、`handlers_grants.go`（5）、`handlers_model_providers.go`（4）、`handlers_balances.go`/`handlers_captcha.go`（各 3）、`handlers_settings.go`（2）。

## Flow

1. 请求进入 `root := r.Group("/api/v1/gatex")`，先过 `NoStore`/`Gate`/`BodyLimit`。
2. 认证中间件写入上游身份 → `ScopeResolver.resolve` 读 `gatex_members`（`GetActiveScopeByNativeUserID`）与 root team path，构造 `Scope` 存入 gin context。
3. Handler：`bindJSON`/`parseID`/`parsePage`（`httputil.go`）→ `scopeOf(c)` 取 Actor → 调一个 service 方法。
   - 分页与上限：`DefaultPageSize=20`、`MaxPageSize=100`、`DefaultBodyLimit=64KiB`、`MaxGroupIDs=1000`。
4. 成功走 `response.Success`；失败走 `fail`，按错误类型选状态码与 reason，敏感字段经 `logredact` 处理。
5. 写操作由 `/team`、`/admin` 组上的 `AuditLog` 中间件记录审计。

## Integration

- **依赖**：`gatex/{authsvc,teamsvc,usage,catalog,providers,ratelimit,grants,reqlog,store,domain,session}`、上游 `internal/service`、`internal/server/middleware`、`internal/pkg/{response,errors,ctxkey,pagination}`、`internal/handler/quotaview`、`internal/util/logredact`。
- **被消费**：`gatex.Module.RegisterRoutes` 调用 `API.Register`；`Deps` 由 module.go 逐字段注入（含 `Ready`/`Preflight`/`RequestLogStats`/`RequestLogEnabled`/`RequestLogRetention` 等回调）。
- **路由规模**：`api.go:134` 一处集中注册——`/auth` 8 条、`/team` 约 40 条（`RequireTeamAdmin` 分组）、`/admin` 约 45 条，另有 catalog/providers/grants 三个子注册函数。
- **契约**：`Prefix = "/api/v1/gatex"`；`errors.go` 的 reason 常量是前端 i18n 的稳定契约；`CaptchaInfo` 只暴露公开标识（site key），绝不暴露 secret。
