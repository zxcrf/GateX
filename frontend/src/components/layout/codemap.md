# frontend/src/components/layout/

## Responsibility

应用外壳 **Layout Shell Components**：主应用布局（侧边栏 + 顶栏 + 内容槽）、认证页布局、表格页三段式布局。负责导航结构、响应式折叠、引导（onboarding）挂载点，不承载业务逻辑。

## Design

- **`AppLayout` 是主壳**：`<AppSidebar />` + `<AppHeader />` + `<main><slot /></main>`；侧边栏宽度由 `appStore.sidebarCollapsed` 驱动（`lg:ml-[72px]` vs `lg:ml-64`），`transition-all duration-300` 平滑过渡。
- **引导集成**：`AppLayout` 内 `useOnboardingTour({ storageKey: isAdmin ? 'admin_guide' : 'user_guide', autoStart: true })`，并在 `onMounted` 把 `replayTour` 注册进 `useOnboardingStore().setReplayCallback`，同时 `defineExpose({ replayTour })` 供外部触发。
- **`AppSidebar` 是导航真源**：1112 行，`router-link` 驱动的多级菜单，按 `authStore` 角色（admin/user）与 `useAdminSettingsStore` 的功能开关过滤条目；含移动端抽屉（`appStore` 控制开合）与分组展开状态。
- **`AppHeader` 是横切功能区**：`glass` 吸顶 + `z-30`；左侧移动端菜单按钮 + 页面标题/描述（来自路由 meta），右侧聚合 `AnnouncementBell`、文档链接、`LocaleSwitcher`、`SubscriptionProgressMini`、余额、用户下拉菜单。
- **`AuthLayout` 是纯装饰壳**：渐变背景 + 模糊光球 + 网格纹理 + 玻璃卡片，`<slot />` 放表单、`<slot name="footer" />` 放页脚；从 `appStore` 读 `siteLogo`/`siteName`/`siteSubtitle`，`settingsLoaded` 前不渲染品牌区避免闪烁。
- **`TablePageLayout` 是布局原语**：四个具名插槽 `actions` / `filters` / `table` / `pagination`，`height: calc(100vh - 64px - 4rem)` 固定视口高度，`layout-section-fixed`（不滚动）+ `layout-section-scrollable`（`flex-1 min-h-0`）实现「表头筛选固定、表格区滚动」；`isMobile`（`innerWidth < 1024`）切 `mobile-mode`。
- **Barrel 导出**：`index.ts` 导出 `AppLayout`/`AppSidebar`/`AppHeader`/`AuthLayout` 四个稳定入口。

## 文件清单

| 文件 | 行数 | 职责 |
|---|---|---|
| `AppLayout.vue` | 60 | 主壳：Sidebar + Header + `<slot />` + onboarding 注册 |
| `AppSidebar.vue` | 1112 | 多级导航树、角色/功能开关过滤、移动端抽屉 |
| `AppHeader.vue` | 407 | 吸顶栏：标题、公告、语言、订阅进度、余额、用户菜单 |
| `AuthLayout.vue` | 90 | 认证页装饰壳：`<slot />` + `<slot name="footer" />` |
| `TablePageLayout.vue` | 90 | 四插槽三段式布局 + `isMobile` 切换 |
| `index.ts` | 9 | barrel 导出 |
| `README.md` / `INTEGRATION.md` / `EXAMPLES.md` | — | 用法、路由集成、页面模板示例 |

## Flow

1. **路由装配**：业务页面在自身模板里包 `<AppLayout>`（或 `<AuthLayout>`），内容走默认插槽；`TablePageLayout` 由列表页按需嵌套在 `AppLayout` 内。
2. **折叠联动**：`AppHeader` 的移动端菜单按钮 → `appStore.toggleMobileSidebar()` → `AppSidebar` 抽屉开合；桌面端折叠 → `appStore.sidebarCollapsed` → `AppLayout` 的 `lg:ml-*` 与 `AppSidebar` 宽度同步。
3. **角色过滤**：`AppSidebar` 读 `authStore.user.role` 与 `useAdminSettingsStore` 的模块开关，`computed` 出可见菜单树，非 admin 隐藏管理端入口。
4. **引导回放**：任意位置调 `onboardingStore.replay()` → 触发 `AppLayout` 注册的 `replayTour` → driver.js 式高亮流程。
5. **表格页高度链**：`TablePageLayout` 的 `flex-1 min-h-0` 是 `common/DataTable` 虚拟滚动能拿到正确 `scrollRect` 的前提（`DataTable` 覆写 `observeElementRect` 丢弃 0 高度读数作为二次兜底）。

## Integration

- **被消费**：`views/**` 几乎所有页面（`AppLayout` 用于业务页、`AuthLayout` 用于 `views/auth/*`）；`TablePageLayout` 被 `components/channels/AvailableChannelsTable.vue`、`components/modelPlaza/ModelPlazaContent.vue`、`features/prompt-audit/PromptAuditView.vue` 等列表页使用。
- **依赖**：`@/stores`（`useAppStore`/`useAuthStore`/`useAdminSettingsStore`/`useOnboardingStore`）、`@/composables/useOnboardingTour`、`@/styles/onboarding.css`、`vue-router`（`router-link`、路由 meta 取标题）、`vue-i18n`（`nav.*`/`common.*`）。
- **文档**：`README.md`（组件用法）、`INTEGRATION.md`（路由集成示例）、`EXAMPLES.md`（页面模板示例）。
- **测试**：`__tests__/TablePageLayout.spec.ts`。
