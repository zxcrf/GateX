# backend/internal/web/

## Responsibility

嵌入式静态资源服务层（Static Asset Hosting / Presentation Layer）。用 `//go:embed` 把两个 Vue3 SPA 的构建产物编进二进制，在服务端对 `index.html` 做运行时配置注入，并按路径把请求分派到对应 SPA 或静态文件。无独立 CDN / 反向代理依赖。

## Design

- **build tag 双实现**：`embed_on.go`、`gatex_frontend.go`、`html_cache.go`、`static_cache.go`、`html_cache_headers.go`、`gatex_routes.go` 用 `//go:build embed`（部分 `embed || unit`）；`embed_off.go`、`gatex_frontend_off.go` 用 `//go:build !embed` 提供同签名 stub（`NewFrontendServer` 返回 error、`Middleware` 返回 404、`HasEmbeddedFrontend() == false`），保证无 embed 构建可编译。
- **双 SPA 组合**：`FrontendServer`（上游 console，`//go:embed all:dist`）与 `GateXFrontendServer`（GateX app，`//go:embed all:gatexdist`）。`GateXFrontendServer.Middleware()` 做路径路由：`/console/*` → console SPA（strip 前缀后改写 `URL.Path` 再委派）；`/gatex/*` → app 静态资源，缺失直接 404 不回退 index；其余 → app SPA。
- **模板注入**：`serveIndexHTML` 读 `index.html`，替换 `__CSP_NONCE_VALUE__`（`middleware.GetNonceFromContext`）、注入 `window.__PUBLIC_SETTINGS__`（`PublicSettingsProvider.GetPublicSettingsForInjection`）、站点标题与 favicon（`injectSiteTitle` / `injectSiteFavicon` / `safeImageURL` 做 URL 白名单）。
- **缓存分层**：`HTMLCache` 用 `sync.RWMutex` + `baseHTMLHash` + `settingsVersion` 生成 ETag（base hash + settings hash 各取 8 字节），`Invalidate()` 由 `SettingService.SetOnUpdateCallback` 触发；`applyHTMLNoCacheHeaders` 对注入后 HTML 强制 `no-store`（含 `CDN-Cache-Control` / `Surrogate-Control`）；`applyStaticAssetCacheHeaders` 只对 Vite 指纹资源（`assets/*-<8位hash>.<ext>`）给 `immutable`。
- **本地覆盖优先**：`overrideDir`（`data/public`、`data/public/console`）中的同名文件优先于 embed 文件，运维可替换 logo / favicon 而无需重编译。
- **降级与开关**：`gatexdist/index.html` 缺失时 `app == nil`，根路径 302 到 `/console/`；`gatex.console`（viper，env `GATEX_CONSOLE`）关闭时 `/console/*` 返回 404，上游专属路由（`/auth/*`、`/payment/*`、`/admin/*` 等）按 `consoleForwardTarget` 302 到 `/console/...`。
- **首次安装模式**：`ServeGateXSetupFrontend` 是独立 handler，只服务 console SPA，非 `/console/*` 的 GET/HEAD 一律 `no-store` 302 到 `/console/setup`；不注入 `console-guard.js`（否则匿名安装者会被弹回 `/login` 形成循环）。

### 文件聚类

| 文件 | 职责 |
|---|---|
| `embed_on.go` | `FrontendServer`：console SPA 服务、settings 注入、override、`ServeEmbeddedFrontend`、`shouldBypassEmbeddedFrontend` |
| `embed_off.go` | 非 embed 构建 stub |
| `gatex_frontend.go` | `GateXFrontendServer`：双 SPA 路径分派、`console-guard.js` 注入、`ServeGateXSetupFrontend` |
| `gatex_frontend_off.go` | 非 embed 构建 stub |
| `gatex_routes.go` | `consolePrefix`、`isConsolePath`、`stripConsolePrefix`、`consoleForwardTarget` 白名单 |
| `html_cache.go` | `HTMLCache`：ETag 生成与失效 |
| `html_cache_headers.go` | `applyHTMLNoCacheHeaders` |
| `static_cache.go` | Vite 指纹识别 + `immutable` Cache-Control |

## Flow

1. `server.SetupRouter` → `web.HasEmbeddedFrontend()` → `web.NewGateXFrontendServer(settingService)` → `r.Use(frontendServer.Middleware())`；同时注册 `settingService.SetOnUpdateCallback(InvalidateCache + refreshFrameOrigins)`。
2. 请求进入 → `shouldBypassEmbeddedFrontend(path)` 命中 API 前缀则 `c.Next()` 交给路由层；否则按路径分派。
3. `serveIndexHTML`：查 `HTMLCache` → 命中则写 ETag 并支持 304；未命中则渲染 + 注入 + `cache.Set`。
4. 静态文件：`tryServeOverride` → `fileServer.ServeHTTP` + `applyStaticAssetCacheHeaders`。
5. 系统设置变更 → `InvalidateCache()` → 下次请求重新渲染并换 ETag。
6. 降级路径：`app == nil` 时根级 console 文件（favicon / logo）仍可达，其余 302 到 `/console/`。

## Integration

- **被消费**：`internal/server/router.go`（`NewGateXFrontendServer` / `Middleware` / `ServeEmbeddedFrontend` 降级路径）；`ServeGateXSetupFrontend` 供 setup 模式使用。
- **依赖**：`internal/server/middleware`（CSP nonce）、`internal/service`（`PublicSettingsProvider` 由 `SettingService` 实现）、`gin`、`spf13/viper`（`gatex.console`）。
- **构建契约**：`-tags embed` 决定是否编入 `dist/` 与 `gatexdist/`；仓库中 `gatexdist/` 只有 `.keep`，由前端构建填充。`gatex_routes.go` 的 `consolePrefix` 与 `consoleForward*` 白名单是后端生成链接与前端路由之间的同步点。
- **安全边界说明**：`gatex.console` 只关闭入口，`/api/v1/admin/*` 对管理员始终开放，因此它不是安全边界；`console-guard.js` 只做前端跳转引导。
