# backend/internal/server/routes/

## Responsibility

HTTP 路由注册层（Routing / HTTP Composition Root）。只做「路由分组 + 中间件链装配 + handler 绑定」，不含业务逻辑与响应包装。按域拆文件：`common.go`（健康检查 / 遥测吞掉 / setup 状态）、`auth.go`、`user.go`、`model_plaza.go`、`admin.go`、`mcp.go`、`payment.go`、`gateway.go`、`custom_admin_keys.go`。

## Design

- **导出注册函数**：`RegisterXxxRoutes(group, h *handler.Handlers, ...middleware)`，唯一调用点是 `server/router.go` 的 `registerRoutes`；`h` 是 `handler.Handlers` 聚合体（`h.Auth`、`h.User`、`h.Gateway`、`h.OpenAIGateway`、`h.Admin.*`、`h.Payment`…）。
- **中间件以具名类型作形参**（`middleware.JWTAuthMiddleware` 等），路由层不构造 service，只做 `gin.HandlerFunc(...)` 转换。
- **分组即策略**：
  - `/api/v1/admin`：`adminAuth` → `panelRateLimiter.Global()` → `auditLog` → `AdminComplianceGuard` → `h.Admin.Account.ScopedAdminKeyAccounts`。
  - `/api/v1/auth`：`BackendModeAuthGuard` → `auditLog` → 每端点 `rateLimiter.LimitWithOptions(..., RateLimitFailClose)`。
  - `/api/v1/user`：`jwtAuth` → `BackendModeUserGuard` → `panelRateLimiter.Global()` → `auditLog`；重查询端点额外挂 `panelRateLimiter.Heavy()`。
  - `/api/v1/model-plaza`：`PublicIP()` → `optionalJWT` → `BackendModeUserGuard`。
- **网关链两种写法**：`/v1`、`/v1beta`、`/backend-api/codex`、`/antigravity/v1`、`/antigravity/v1beta` 用 `Group` + 顺序 `Use`；根路径别名（`/responses`、`/chat/completions`、`/v3`、`/api/v3`、空前缀）用 `rootRoute(method, path, limit, handler)` 显式列出完整链，避免逐条手工维护导致漏挂。
- **平台分派在路由层**：`getGroupPlatform(c)` + `domain.UsesOpenAIGateway(platform)` 决定走 `h.Gateway`（Anthropic 原生）还是 `h.OpenAIGateway`（OpenAI/Grok/多协议）；不支持的平台返回 404 并 `MarkOpsClientBusinessLimited(local_feature_gate)`。
- **子注册函数**：`admin.go` 拆成约 35 个 `registerXxxRoutes(admin, h, stepUpAuth)`；`custom_admin_keys.go` 单独承载受限管理密钥生命周期（写操作全部挂 `stepUp`）。
- **MCP 复用**：`mcp.go` 建私有 `gin.New()` 内层 router，用 `managementmcp.DispatchAuth(false/true)` 替换认证中间件后重新调用 `RegisterUserRoutes` / `RegisterAdminRoutes`，把管理面原样暴露为 MCP 工具，保留归属校验、守卫与审计。

### 文件聚类

| 文件 | 路由域 |
|---|---|
| `common.go` | `/health`、`/api/event_logging/batch`、`/setup/status` |
| `auth.go` | `/api/v1/auth/*`（注册/登录/2FA/passkey/refresh/OAuth 回调） |
| `user.go` | `/api/v1/user/*`、`/api/v1/api-keys/*`、订阅与用量自助 |
| `model_plaza.go` | `/api/v1/model-plaza` |
| `admin.go` | `/api/v1/admin/*` 全部子域（约 35 个 `registerXxxRoutes`） |
| `custom_admin_keys.go` | `/api/v1/admin/settings/admin-api-keys/*` |
| `mcp.go` | `/api/v1/mcp`、`/api/v1/mcp/oauth/*`、`/.well-known/oauth-*` |
| `payment.go` | `/api/v1/payment/*`（用户 / public / webhook / admin 四段） |
| `gateway.go` | `/v1`、`/v1beta`、`/backend-api/codex`、`/antigravity/*`、根路径别名 |

## Flow

1. `server.SetupRouter` → `registerRoutes` → 各 `RegisterXxxRoutes`；`panelRateLimiter := middleware.NewPanelRateLimiter(redisClient, settingService)` 在此构造并下传。
2. 请求进入：全局中间件 → 分组中间件 → 路由级中间件 → handler 方法。
3. 网关请求：`apiKeyAuth` 写上下文 → 白名单准入 / 字段冲突拒绝 / 合成路由改写 → handler 读 `middleware.GetAPIKeyFromContext` 并调度上游账号。
4. 响应由 handler 直接写出（`c.JSON` / SSE / WebSocket），路由层不包装。
5. 特性门控：`channelMonitorAdminFeatureGuard` / `channelMonitorModeV2Guard` 按 `SettingService` 开关在注册期决定是否挂载路由。
6. 请求体上限按路由选择：`groupBodyLimit` 对 `textBodyRoutes`（`/v1/systemone`、`/v1/alpha/search`、`/v1/embeddings`、`/backend-api/codex/alpha/search`）用 `textBodyLimit`，其余用 `bodyLimit` —— 因为分组链上的白名单/字段冲突中间件会在 handler 之前读完 body，路由级上限来不及生效。

## Integration

- **被消费**：`internal/server/router.go` 唯一调用；`handler.RegisterPageRoutes` 由 handler 包自行注册。
- **依赖**：`internal/handler`（含 `handler/admin`）、`internal/server/middleware`、`internal/middleware`（Redis 限流）、`internal/managementmcp`、`internal/service`（`SettingService`、`APIKeyService`、`SubscriptionService`、`OpsService`、`CompositeRouteResolver`）、`internal/domain`、`internal/config`、`internal/pkg/{response,httputil,requestmodel}`。
- **关键钩子**：`middleware.GatexGatewayTap(...)`（`ClientRequestID`）与 `middleware.GatexModelGrants(...)`（`GroupModelAllowlist`）两处 `GATEX-HOOK` 标记；`middleware.ForcePlatform(PlatformAntigravity)` 固定 `/antigravity/*` 的调度平台。
- **协议面**：Anthropic（`/v1/messages`）、OpenAI（`/v1/responses`、`/v1/chat/completions`、`/v1/images/*`、`/v1/videos/*`、`/v1/tts|stt|realtime`）、Gemini 原生（`/v1beta/models/*modelAction`、`/v1beta/cachedContents`）、Codex（`/backend-api/codex/*`）、Seedance（`/contents/generations/tasks`）。
- **合成路由**：`compositeTargetPlatformMiddleware` / `compositeGeminiTargetPlatformMiddleware` 在准入之后、handler 之前按 `CompositeRouteResolver` 改写目标平台，使同一 Key 可跨平台调度。
