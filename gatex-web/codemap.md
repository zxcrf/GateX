# gatex-web/

## Responsibility

Build Config & Frontend Root —— GateX 的 Vue 3 前端工程根目录：包与依赖清单、Vite/Vitest/TypeScript/ESLint/Tailwind/PostCSS 配置、HTML 入口、环境类型声明与代码生成脚本。产物直接落到 Go 后端的静态资源目录，由后端二进制内嵌托管。

## Design

- 技术栈（`package.json`）：Vue `3.5.43` + `vue-router` `4.6.4` + `pinia` `^2.1.7` + `vue-i18n` `11.4.16` + `axios` `1.20.0` + `@tanstack/vue-virtual` `3.13.23` + `@vueuse/core`。构建 `vite ^5`，类型检查 `vue-tsc ^2.2`，测试 `vitest ^2.1` + `jsdom` + `@vue/test-utils`，样式 `tailwindcss ^3.4` + `autoprefixer`，lint `eslint ^8.57` + `eslint-plugin-vue` + `@typescript-eslint`。依赖版本全部**精确锁定**（无 `^`），`pnpm.overrides` 强制 `postcss >= 8.5.18`、`source-map-js >= 1.2.2` 与 `@intlify/*` 三件套统一到 `11.4.16`（避免 vue-i18n 运行时/编译器版本错配）。
- 脚本契约：`dev` = `vite`；`build` = `vue-tsc --noEmit && vite build`（类型不过不产出）；`typecheck` = `vue-tsc --noEmit`；`test` = `vitest run`；`lint` 带 `--fix`，`lint:check` 不带。
- `vite.config.ts` 是函数式配置（`({ mode, command })`）：
  - `base: '/'`，插件仅 `@vitejs/plugin-vue`。
  - `define: { __GATEX_MOCK__ }` —— 只有 `command === 'serve'` 且 `VITE_GATEX_MOCK === '1'` 时为 `true`；`vite build` 恒为 `false`，于是 `main.ts` 里 `if (__GATEX_MOCK__) await import('./api/mock')` 被摇掉，mock 不进生产包。
  - alias：`@` → `src`；`vue-i18n` → `vue-i18n/dist/vue-i18n.runtime.esm-bundler.js`（运行时版，规避 CSP `unsafe-eval`）。
  - `build.outDir: '../backend/internal/web/gatexdist'` + `emptyOutDir: true` —— 前端产物直接写进 Go 后端的 embed 目录。
  - `server`：`host: 0.0.0.0`、`port: VITE_DEV_PORT || 3000`、`fs.allow` 额外放行 `../docs/legal`（合规声明以文本 import）、proxy `/api`、`/v1`、`/setup` → `VITE_DEV_PROXY_TARGET || http://localhost:8080`（浏览器侧始终同源 `/api/v1`）。
- `vitest.config.ts`：`environment: 'jsdom'`、`globals: true`、`setupFiles: ['./src/components/base/__tests__/setup.ts']`、`include: ['src/**/*.{test,spec}.ts']`；`define: { __GATEX_MOCK__: 'false' }`（测试显式调 `installMock()`，不加载 `main.ts`）；alias 与 vite 保持一致。
- `tsconfig.json`：`strict: true` + `noUnusedLocals` + `noUnusedParameters` + `noFallthroughCasesInSwitch`，`moduleResolution: 'bundler'`、`isolatedModules`、`noEmit`、`jsx: 'preserve'`，`paths: { '@/*': ['./src/*'] }`，`types: ['vite/client']`；`include` 覆盖 `src/**/*.{ts,tsx,vue}` 与三个配置文件本身。
- `tailwind.config.ts`：**覆盖而非扩展** `theme.colors`（默认调色板 gray/blue/teal 等不可用，AIStack 颜色铁律），色阶与字号全部从 `src/theme/tokens.ts`（`tailwindColors`、`fontScale`）导入，语义色（`border`/`canvas`/`surface`/`fg`/`fg-muted`/`icon`…）映射到 `src/theme/cssVariables.ts` 写入 `:root` 的 CSS 变量；`darkMode: 'class'`；`content: ['./index.html', './src/**/*.{vue,ts}']`。
- `postcss.config.js`：仅 `tailwindcss` + `autoprefixer`。`.npmrc`：`legacy-peer-deps=true`、`ignore-scripts=false`。
- `env.d.ts`：`/// <reference types="vite/client" />` + `declare const __GATEX_MOCK__: boolean` + `declare module '*.vue'`（让 TS 认识 SFC 默认导出）。
- `index.html`：`lang="zh-CN"`、`#app` 挂载点、`/src/main.ts` 为唯一 module 入口、favicon `/logo-aistack.png`。
- `scripts/` 是**离线代码生成器**，不参与构建：`derive-antd-tokens.mjs` 用一份装了 antd 的外部前端目录跑 `theme.getDesignToken()`，把 antd 默认算法派生的 hover/active/disabled/fill/shadow token 写进 `src/theme/antdDerived.ts`（GateX 运行时没有 antd，只读这些值当 CSS 变量）；`extract-modo-icons.mjs` 从 `modo-icon` 抽取指定图标的 duotone path 生成 `src/components/icons/modoDuotone.ts`。
- `public/`：`logo-aistack.png` 与 `gatex/console-guard.js`（原样拷贝，不经打包）。`.eslintignore` 排除 `vite.config.js`/`vite.config.d.ts`/`node_modules`/`dist`/`../backend/internal/web/gatexdist`/`coverage`/`.cache`/`.vite`。
- `.eslintrc.cjs`：`vue-eslint-parser` + `@typescript-eslint/parser`（`extraFileExtensions: ['.vue']`），extends `eslint:recommended` / `plugin:vue/vue3-essential` / `plugin:@typescript-eslint/recommended`；刻意放宽 `no-explicit-any`、`ban-types`、`ban-ts-comment`、`vue/multi-word-component-names`、`vue/no-use-v-if-with-v-for`，未使用变量降为 `warn` 且 `^_` 前缀豁免。
- 文件清单：`package.json`（依赖与脚本）、`pnpm-lock.yaml`（锁定树）、`vite.config.ts`（构建 + dev proxy + mock 开关）、`vitest.config.ts`（测试）、`tsconfig.json`（严格类型）、`tailwind.config.ts`（token 化主题）、`postcss.config.js`、`.eslintrc.cjs`/`.eslintignore`、`.npmrc`、`.gitignore`、`index.html`、`env.d.ts`、`scripts/`（两个生成器）、`public/`（静态资源）。

## Flow

- 开发：`pnpm dev` → Vite dev server（3000）→ 浏览器请求 `/api/v1/*` 被 proxy 到 `localhost:8080` 的 Go 后端；设 `VITE_GATEX_MOCK=1` 时 `__GATEX_MOCK__` 为真，`main.ts` 动态 import `api/mock` 并 `installMock()` 替换 axios adapter，无需后端。
- 构建：`pnpm build` → `vue-tsc --noEmit` 全量类型检查 → `vite build` → 产物写入 `../backend/internal/web/gatexdist`（`emptyOutDir` 先清空）→ Go 后端 `go build` 时通过 embed 打包，前端与后端同源部署。
- 启动：`index.html` → `src/main.ts` 的 `bootstrap()` → 条件装 mock → `createApp(App).use(createPinia()).use(router).use(i18n)` → `installHttpHooks(router)`（注入 `HttpHooks`）+ `installCrossTab(router)`（跨 tab 身份同步）→ `app.mount('#app')`。
- 测试：`pnpm test` → Vitest 读 `vitest.config.ts` → jsdom + `base/__tests__/setup.ts` → 跑 `src/**/*.{test,spec}.ts`。

## Integration

- 上游依赖：Node + pnpm（`pnpm-lock.yaml` 锁定）；`scripts/` 需要一份装了 `antd` / `modo-icon` 的外部前端目录作为输入。
- 下游消费：`vite.config.ts` 的 `build.outDir` 把产物交给 `backend/internal/web/gatexdist`，由 Go 后端 embed 托管；`server.proxy` 指向 `backend` 的 `:8080`。
- 与 `src/` 的契约：`@` alias（vite + vitest + tsconfig 三处一致）、`__GATEX_MOCK__` 编译期常量（`env.d.ts` 声明、`vite.config.ts` 定义、`main.ts` 消费）、`src/theme/tokens.ts` + `src/theme/cssVariables.ts`（Tailwind 与组件样式的唯一 token 源）。
- 环境变量：`VITE_API_BASE_URL`（`src/api/url.ts`，默认 `/api/v1`）、`VITE_DEV_PROXY_TARGET`、`VITE_DEV_PORT`、`VITE_GATEX_MOCK`。
