# gatex-web/src/layouts/

## Responsibility

Layout Shell —— 应用外壳（app shell）与认证外壳。`AppLayout` 是登录后的主框架（侧边栏 + 顶栏 + 滚动内容区），`AuthLayout` 是登录/选团队等未认证页面的左右分栏框架。本目录只负责「框架与导航」，不含业务数据。

## Design

- 组合方式：`AppLayout` = `AppSidebar` + `TopBar` + `<main><slot /></main>`；`AuthLayout` = `AuthBrandPanel` + `AuthLogo` + `<slot />`。两者都是纯插槽容器，页面通过 router 的 layout 路由挂进去。
- `AuthLayout` 是 `lg` 起的两栏网格（`lg:grid-cols-[minmax(420px,0.95fr)_minmax(520px,1.05fr)]`）：左侧品牌面板常驻，右侧表单列 `max-w-[440px]` 居中；`lg` 以下隐藏品牌面板、把 `AuthLogo` 移到表单上方。背景是两层 `radial-gradient` 光斑（`pointer-events-none`）。
- 响应式双模：`AppSidebar` 在 `md` 以上是 `md:static` 常驻栏，`md` 以下是 `fixed` 抽屉（`open` prop 控制 `translate-x`，`max-md:invisible` 收起）；`AppLayout` 用 `menuOpen` ref + 半透明遮罩（`md:hidden`）驱动，`watch(route.fullPath)` 在导航后自动关闭。
- 折叠态持久化：`sidebarState.ts` 是唯一状态源。`SIDEBAR_COLLAPSED_KEY = 'gatex.sidebar.collapsed'`（`'1'`/`'0'`）与 `SIDEBAR_SECTIONS_KEY = 'gatex.sidebar.sections'`（只存折叠的分组 `{ [sectionKey]: true }`）；`useSidebarCollapsed()` 返回 `{ collapsed, toggle }`，`readCollapsedSections`/`writeSectionCollapsed` 读写分组折叠。所有 storage 访问都 try/catch，失败退化为「本次访问有效」。
- 导航数据来自 `@/navigation/menu`（`menu` / `visibleMenu` / `MenuItem`），`AppSidebar` 只做渲染与权限过滤（`useSessionStore` + `useFeaturesStore`）；分组用 `SidebarSection`（`title`/`sectionKey`/`containsActive`/`path`/`rail`），叶子用 `SidebarLink`（`item`/`collapsed`，`RouterLink` + `useRoute()` 判 active）。
- 顶栏：`TopBar` 从 `route.meta` 取标题与描述（描述藏在 `GxTooltip` 的 ⓘ 后），右侧固定 `AnnouncementBell` + `UserMenu`；`emit('toggle-menu')` 交给 `AppLayout` 开抽屉。
- 团队切换是独立 composable：`useTeamSwitch()` 返回 `{ current, options, roleLabel, isCurrent, pick }`。`landingFor(m)` 决定切换后落点——新角色能开当前路由（`route.meta.access === 'member'` 且 `route.meta.roles` 命中）且路由无 params 时留在原路径，否则去 `dashboardHome(roles)`；query 一律丢弃（团队间筛选不通用）。`pick` 复用 `/select-team` 的 `selectTeamAndEnter`，`TOTP_REQUIRED`/`PASSWORD_CHANGE_REQUIRED` 时跳 `select-team`，其余错误 toast。
- `UserMenu` 把 `useTeamSwitch` 的结果渲染成 `GxDropdown`：头部身份卡（姓名/邮箱/角色徽标）、团队列表（`TeamRow`，按 `indent` 缩进，`max-h-[192px]` 内滚，单团队时渲染为不可点的 `aria-current` 行）、`个人资料` 与 `退出登录`（`danger`）。
- `AnnouncementBell` 是外壳内唯一自带数据请求的组件：`listAnnouncements` + `usePolling` 轮询未读数，点开 `GxDrawer` 用 `MarkdownLite` 渲染正文，`markAnnouncementRead` 后本地更新。
- 生命周期钩子集中在 `AppLayout`：`onMounted` 调 `session.refreshProfile()` / `session.refreshTeamContext()` / `session.startUserPolling()`，`onBeforeUnmount` 调 `session.stopUserPolling()`；`watch([session.roles, session.hasMember])` 触发 `recheckCurrentRoute(router)`，让原地变更的角色/身份重新过路由守卫。
- 文件清单按职责分三组：
  - 外壳：`AppLayout`、`AppSidebar`、`TopBar`、`AuthLayout`。
  - 导航原子：`SidebarSection`（`title`/`sectionKey`/`containsActive`/`path`/`rail`，`useId()` 生成 `aria-controls`）、`SidebarLink`（`item`/`collapsed`）、`TeamRow`（`membership`/`current`/`roleLabel`）。
  - 品牌与状态：`AuthBrandPanel`、`AuthLogo`、`UserMenu`、`AnnouncementBell`、`sidebarState.ts`、`useTeamSwitch.ts`。
- 尺寸 token：`h-topbar`（48px）、`w-sidebar` / `w-sidebar-rail`、`h-sidebar-logo` 均来自 `tailwind.config.ts` 的 theme 扩展；`TopBar` 用 `glass` 类做磨砂背景 + `border-b border-border` 发丝线。
- 无障碍：`AppSidebar` 的折叠按钮带 `aria-expanded` 与 `aria-label`（`shell.expandSidebar`/`shell.collapseSidebar`）；`SidebarSection` 用 `useId()` 生成 `aria-controls` 并 `nextTick` 后把焦点移入展开内容；`UserMenu` 的团队列表是 `role="group"` + `role="menuitem"`，当前团队带 `aria-current="true"`，单团队时渲染为 `aria-disabled="true"` 的不可点行。

## Flow

- 进入：router 匹配到 layout 路由 → `AppLayout` 挂载 → `session` store 拉 profile 与 team context → `AppSidebar` 用 `visibleMenu` 按角色/feature 过滤出菜单 → `TopBar` 从 `route.meta` 取标题。
- 交互：点侧栏 → `RouterLink` 导航 → `watch(route.fullPath)` 关抽屉 → `SidebarLink` 的 active 态由 `useRoute()` 重算；点折叠按钮 → `useSidebarCollapsed().toggle()` → 写 localStorage → `AppSidebar` 切到 `md:w-sidebar-rail` 图标栏。
- 切团队：`UserMenu` 点 `TeamRow` → `useTeamSwitch().pick(m)` → `selectTeamAndEnter(router, member_id, { redirect: landingFor(m) })` → 整页加载新会话 → 新角色下重新过守卫。
- 数据离开：`emit('toggle-menu')`（`TopBar` → `AppLayout`）；`AppSidebar` 无 emit，导航即副作用；`AnnouncementBell` 直接调 API 并更新自身状态。

## Integration

- 依赖：`vue-router`（`RouterLink`/`useRoute`/`useRouter`/`routeLocationKey`）、`@/stores/session`、`@/stores/team`、`@/stores/features`、`@/navigation/menu`、`@/navigation/home`（`dashboardHome`）、`@/session/enter`（`selectTeamAndEnter`）、`@/router/guards`（`recheckCurrentRoute`）、`@/components/base`（`GxDropdown`/`GxDropdownItem`/`GxTooltip`/`GxDrawer`/`GxAlert`/`GxButton`/`GxSkeleton`/`GxEmpty`/`GxTag`/`useToast`）、`@/components/house`（`formatDateTime`/`MarkdownLite`）、`@/components/icons`、`@/api/announcements`、`@/api/errors`、`@/composables/usePolling`。
- 被消费：`@/router` 把 `AppLayout` 挂到受保护路由、`AuthLayout` 挂到 `/login`、`/select-team`、`/change-password` 等公开路由。
- 关键导出：`AppLayout`、`AuthLayout`、`AppSidebar`、`TopBar`、`UserMenu`、`AnnouncementBell`、`SidebarLink`、`SidebarSection`、`TeamRow`、`AuthBrandPanel`、`AuthLogo`、`useSidebarCollapsed`/`readCollapsedSections`/`writeSectionCollapsed`/`SIDEBAR_COLLAPSED_KEY`/`SIDEBAR_SECTIONS_KEY`、`useTeamSwitch`。
- 测试：`__tests__/AppShell.spec.ts`、`AppSidebar.spec.ts`、`UserMenu.test.ts`、`UserMenuLanding.test.ts`、`AnnouncementBell.spec.ts` 覆盖外壳渲染、侧栏折叠持久化、团队切换落点与公告抽屉。
- 边界：本目录不持有业务列表数据，也不做权限判定本身——菜单可见性来自 `@/navigation/menu` 的 `visibleMenu`，路由准入来自 `route.meta.roles` / `route.meta.access`，本目录只消费结果。
- 唯一例外是 `AnnouncementBell`：它自带 `listAnnouncements` 轮询与已读状态，因为公告是外壳级而非页面级关注点。
