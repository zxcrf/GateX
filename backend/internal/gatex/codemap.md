# backend/internal/gatex/

## Responsibility

GateX 团队系统的 **Composition Root**（组装根）：把上游 `internal/service` 的仓储与服务适配成各子包声明的窄接口（port），构造 `store` / `authsvc` / `teamsvc` / `usage` / `catalog` / `providers` / `ratelimit` / `grants` / `reqlog` 等组件，安装 fail-closed 守卫，跑启动序列与后台投影 drain，最后把 `/api/v1/gatex` 挂到 gin 路由上。

本目录不含业务规则，只做三件事：

- **wiring**：依赖注入（google/wire provider set）。
- **生命周期**：`New` / `RegisterRoutes` / `Stop` / `Close`。
- **启动期不变量**：连接池下限、守卫安装、backfill、preflight 告警。

## Design

- **Module 即容器**：`Module`（module.go:195）持有全部已构造组件——`Store`/`Auth`/`Team`/`Usage`/`Catalog`/`Providers`/`RateLimits`/`Grants`/`reqlog`/`responses`/`retention`/`sysSettings`/`loginCaptcha`；`api *httpapi.API` 私有，外部只能经 `RegisterRoutes` 触达。
- **端口-适配器**：`ModuleDeps`（module.go:54）全部字段是接口（`teamsvc.AdminUsers`、`authsvc.AuthAPI`、`usage.BatchStatsSource`、`catalog.Upstream`、`providers.Accounts`…），生产实现由 wire.go 注入，测试可替换任意一个。
- **可选依赖 → 可选路由**：`Accounts`/`Providers`/`SystemSettings`/`CatalogUpstream`/`ModelFetcher`/`AccountLoad` 为 nil 时对应路由不挂载或返回 503，而不是启动失败。
- **fail-closed 守卫**：构造期执行 `authsvc.MustInstallGuard(st, authsvc.BlockPlatformAdmin())` 与 `teamsvc.InstallKeyStatusGuard(st)`。
  - `RegisterRoutes` 再用 `service.GatexTokenGuardInstalled()` / `servermiddleware.GatexModelGrantSourceInstalled()` 双重断言。
  - 缺失即返回 `ErrGuardNotInstalled` / `ErrGrantSourceNotInstalled`，进程不得起来。
- **降级而非崩溃**：backfill 找不到可用 admin 时把错误存进 `unavailable atomic.Pointer[error]`，`Gate` 中间件对全部 GateX 路由回 503，服务器其余部分照常运行。
- **Options + defaults()**：零值即默认（`StartupBudget` 30s、`DrainInterval` 20s、`DrainBatch` 500、`PendingWarnAge` 2m、`PendingWarnAttempts` 10、`DriftInterval` 5m）；只有 `LoginCaptcha`/`LoginCaptchaExpire`/`RequestLog` 来自配置。
- **配置解析独立成文件**：`login_captcha_mode.go` 定义 `LoginCaptchaMode`（off/challenge/math）与 `ParseLoginCaptchaMode`/`ParseLoginCaptchaExpire`。
  - 拒绝无单位时长：`120` 会被当成 120ns 而让每个挑战瞬间过期，因此必须写 `2m`/`90s`。
- **文件构成**：`module.go`（767 行，容器 + 生命周期 + 启动序列）、`wire.go`（180 行，wire provider set 与生产适配器）、`login_captcha_mode.go`（59 行，配置解析），其余 34 个为 `*_integration_test.go` 与 `module_testhook.go`。

## Flow

1. `ProvideModule`（wire.go:49）从 viper 读 `gatex.login_captcha*`，构造 `catalog.UpstreamServices`、`captchaAdapter`、面板限流器（`NewPanelRateLimiter`），调用 `New`。
2. `New`（module.go:265）按序构造：`CheckPool`（≥4 连接）→ `ModuleDeps.validate` → `store.New` → 装守卫 → `session.New` → `authsvc.New` → `teamsvc.New` → `usage.New` → `ratelimit.New` → 可选 `catalog.New`/`providers.New` → `httpapi.New`。
3. `backfill`（`bootstrap.EnsureBackfill`）映射既有 admin；`logPreflight` 汇总 `authsvc.Preflight` + `teamsvc.Preflight` 告警。
4. `startRequestLog` / `startRateLimits` / `startGrants`：这三者属于网关而非团队系统，即使 `unavailable` 也照常启动。
5. `run`（module.go:481）单后台 goroutine：
   - `startupTasks`：最多 `maxStartupDrainPasses = 50` 轮 `Team.DrainPending` + 一次 `Team.Reconcile`。
   - 可选 catalog 启动 reconcile + `WatchDrift`。
   - 带 ±20% jitter 的 drain 循环（`drainOnce` 用 `PendingStats` 报队列不收敛）。
6. `ProvideRouter` 调 `m.RegisterRoutes(r)` 挂载路由；`Stop`/`Close` 逆序关停（cancel → reqlog → ratelimits → grants），`closeTimeout = 10s`。

## Integration

- **上游**：`internal/service`（UserRepository/AdminService/AuthService/SettingService/DashboardService/ChannelService/AccountTestService）、`internal/config`、`internal/server/middleware`、`internal/handler`、`internal/repository`。
- **下游子包**：`gatex/{store,authsvc,teamsvc,usage,catalog,providers,ratelimit,grants,reqlog,syssettings,session,logincaptcha,bootstrap,domain}`。
- **反向钩子（关键）**：
  - `servermiddleware.SetGatexGatewayTap`：请求体日志 tap。
  - `servermiddleware.SetGatexModelGrantSource`：成员模型授权快照（Stop 后仍保留，避免回落到组级 allowlist）。
  - `service.SetGatexRateLimiter`：网关限流器。
  - `m.Catalog.SetChangeHook(m.Grants.Changed)`、`m.sysSettings.SetOpsRefresher`。
- **wire 替换**：`ServerProviderSet` 取代 `server.ProviderSet`，使 `ProvideRouter` 依赖 `*Module`，从而保证守卫安装先于任何路由注册。
- **测试**：34 个 `*_integration_test.go` 覆盖 backfill、ledger、captcha、rate limit、reqlog、catalog publish 等端到端路径；`module_testhook.go` 提供测试钩子。
