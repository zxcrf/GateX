# frontend/

## Responsibility

Build & Toolchain Config（构建与工具链配置层）：Vue3 + TypeScript + Vite 单页应用的工程配置根目录。11 个配置文件定义依赖清单、构建产物落点、路径别名、分包策略、开发代理、类型检查、Lint、Tailwind 主题与测试环境。**关键约束**：构建产物输出到 `../backend/internal/web/dist`，由 Go 后端 embed 后随二进制分发——前端不是独立部署单元。

## Design

| 文件 | 作用 |
|---|---|
| `package.json` | 依赖与脚本；`name: sub2api-frontend`，`type: module` |
| `vite.config.ts` | 插件、alias、manualChunks、dev server proxy |
| `tsconfig.json` / `tsconfig.node.json` | 应用严格模式 / 配置文件 composite 引用 |
| `vitest.config.ts` | jsdom 测试环境与覆盖率阈值 |
| `tailwind.config.js` | `darkMode: 'class'`、primary/accent/dark 色板、动画 keyframes |
| `postcss.config.js` | `tailwindcss` + `autoprefixer` |
| `.eslintrc.cjs` / `.eslintignore` | `vue3-essential` + `@typescript-eslint/recommended` |
| `.npmrc` | `legacy-peer-deps=true`、`ignore-scripts=false`（esbuild/vue-demi 需 postinstall） |
| `index.html` | 入口，`<div id="app">` + `/src/main.ts` |
| `audit.json` | `xlsx@0.18.5` 的 CVE-2023-30533 审计留痕 |

关键设计点：

- **脚本流水线**：`build = check:i18n && vue-tsc -b && vite build`——i18n key 完整性测试（`src/i18n/__tests__/localeKeyCompleteness.spec.ts`）是构建前置门禁，类型错误同样阻断产物。
- **三个 Vite 插件**：`vue()`；`checker({ vueTsc: true })` 开发期类型反馈；自研 `injectPublicSettings(backendUrl)`（`apply: 'serve'`）在 dev 下 `fetch /api/v1/settings/public`（2s 超时）后把 `window.__APP_CONFIG__` 注入 `<head>`，并用 `injectBranding` 覆写 `<title>` 与 `<link rel="icon">`，与生产环境后端注入行为对齐以消除闪烁。
- **安全边界**：`escapeHtml` 转义 5 个字符；`isSafeImageUrl` 只放行 `/` 开头（非 `//`）、`data:image/`、`http(s):`，防止 favicon 注入 `javascript:`。
- **CSP 友好**：alias 把 `vue-i18n` 指向 `vue-i18n.runtime.esm-bundler.js`，v10+ 消息编译为 AST 而非 JS 代码，规避 `unsafe-eval`。
- **分包策略**：`manualChunks` 仅对 `node_modules` 分组——`vendor-vue`（vue/vue-router/pinia/@vue）、`vendor-ui`（@vueuse/xlsx）、`vendor-chart`、`vendor-i18n`、`vendor-stripe`（按需，不进首页公共依赖）、`vendor-misc`；应用代码交给 Rollup 按入口自动分包，避免循环依赖。
- **开发代理**：`/api`、`/v1`、`/setup` → `VITE_DEV_PROXY_TARGET`（默认 `http://localhost:8080`），端口 `VITE_DEV_PORT`（默认 3000），`host: 0.0.0.0`。
- **TS 严格度**：`strict` + `noUnusedLocals` + `noUnusedParameters` + `noFallthroughCasesInSwitch`；`paths: { "@/*": ["./src/*"] }`；`exclude` 掉 `__tests__` 与 `*.spec.ts`（测试类型由 vitest 侧承担）。
- **测试基线**：`globals: true`、`environment: 'jsdom'`、`setupFiles: ['./src/__tests__/setup.ts']`，覆盖率 v8 provider，四项阈值均 80%。
- **依赖治理**：`pnpm.overrides` 强制升级 `js-cookie`、`form-data`、`postcss`、`dompurify`、`source-map-js`、`follow-redirects`、`decode-uri-component` 到安全版本。

## Flow

1. **开发**：`pnpm dev` → Vite serve → `injectPublicSettings` 拉公开配置并注入 `window.__APP_CONFIG__` → `index.html` 加载 `/src/main.ts` → `main.ts` 先 `initThemeClass()`/`initIOSViewportZoomFix()`，再 `createPinia` + `appStore.initFromInjectedConfig()`，`await initI18n()`、`await router.isReady()` 后 `app.mount('#app')`。
2. **构建**：`pnpm build` → `check:i18n`（vitest 单测）→ `vue-tsc -b`（含 `tsconfig.node.json` 项目引用）→ `vite build` → 产物写入 `../backend/internal/web/dist`（`emptyOutDir: true`）→ Go 侧 embed 进二进制。
3. **运行期配置**：生产由后端在 HTML 中注入 `window.__APP_CONFIG__`；dev 由插件模拟同一契约，两条通道共用 `appStore.initFromInjectedConfig()` 与 `utils/featureFlags` 的解析逻辑。

## Integration

- 上游：`src/main.ts`（入口）、`src/App.vue`、`src/router`、`src/i18n`、`src/style.css`、`public/logo.svg`。
- 下游：`backend/internal/web/dist` 被 Go 后端 embed；`/api/v1/settings/public` 的响应结构（`PublicSettingsInjectionPayload`）与 `src/types` 的 `PublicSettings` 必须一致，后端有 drift test 守护。
- 环境变量契约：`VITE_DEV_PROXY_TARGET`、`VITE_DEV_PORT`、`VITE_API_BASE_URL`（见 `src/vite-env.d.ts`）。
- 质量门禁：`pnpm lint:check`、`pnpm typecheck`、`pnpm test:run`、`pnpm test:coverage`；`audit.json` 记录 `xlsx` 已知漏洞的处置决策，升级该依赖时需同步更新。
