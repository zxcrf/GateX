import type { RouteRecordRaw } from 'vue-router'
import type { Role } from '@/api/types'
import { dashboardHome } from '@/navigation/home'
import type { RouteFeature } from './guards'
import { useSessionStore } from '@/stores/session'

declare module 'vue-router' {
  interface RouteMeta {
    titleKey?: string
    /** Already-resolved Portal title; standalone routes use titleKey. */
    title?: string
    /** The description behind the ⓘ of the top bar; by default `navDesc.<key of titleKey>`. */
    descKey?: string
    access?: 'public' | 'session' | 'member'
    roles?: Role[]
    /** A page that exists only while this server configuration switch is on (see AccessState.features): 404 while off. */
    feature?: RouteFeature
    /** app: the console shell; auth: the AuthShell brand panel; blank or absent: a page of its own (AIStack
     *  /forbidden; the showcase). */
    layout?: 'auth' | 'app' | 'blank'
  }
}

const TEAM_ROLES: Role[] = ['team_admin', 'platform_admin']
const PLATFORM_ROLES: Role[] = ['platform_admin']

// Dev-only: keeps the showcase chunk out of production builds.
const showcaseRoutes: RouteRecordRaw[] = import.meta.env.DEV
  ? [
      {
        path: '/_showcase',
        name: 'showcase',
        component: () => import('@/views/showcase/ShowcaseView.vue'),
        meta: { titleKey: 'nav.showcase', access: 'public' }
      }
    ]
  : []

export const routes: RouteRecordRaw[] = [
  // The dashboard view of the role (全平台 / 团队 / 我的); a visitor with no session is sent to sign in by the guard.
  // A redirect is resolved BEFORE the navigation guards run, so on a full page load the session has not been read yet:
  // it is read here (restore is idempotent), or the roles would be empty and everybody would land on 我的.
  {
    path: '/',
    redirect: () => {
      const session = useSessionStore()
      session.restore()
      // No session: straight to sign in with nothing to come back to (a redirect back to a fixed page would
      // send the platform administrator to 我的 after signing in, not to their own view).
      if (!session.isAuthenticated) return { name: 'login' }
      return dashboardHome(session.roles)
    }
  },
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/auth/LoginView.vue'),
    meta: { titleKey: 'nav.login', access: 'public', layout: 'auth' }
  },
  {
    path: '/select-team',
    name: 'select-team',
    component: () => import('@/views/auth/SelectTeamView.vue'),
    meta: { titleKey: 'nav.selectTeam', access: 'session', layout: 'auth' }
  },
  {
    path: '/403',
    name: 'forbidden',
    component: () => import('@/views/errors/ForbiddenView.vue'),
    meta: { titleKey: 'nav.forbidden', access: 'public', layout: 'blank' }
  },
  {
    path: '/dashboard',
    name: 'dashboard',
    component: () => import('@/views/dashboard/DashboardView.vue'),
    meta: { titleKey: 'nav.dashboard', access: 'member', layout: 'app' }
  },
  {
    path: '/keys',
    name: 'keys',
    component: () => import('@/views/keys/KeysView.vue'),
    meta: { titleKey: 'nav.keys', access: 'member', layout: 'app' }
  },
  {
    // The keys of a team's members: the same menu entry, another tab. The role is on the route.
    path: '/keys/team',
    name: 'keys-team',
    component: () => import('@/views/keys/TeamKeysView.vue'),
    meta: { titleKey: 'nav.keys', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    path: '/team/limits',
    name: 'team-limits',
    // 限流策略 · policies and their bindings, platform administrator only. A member's own limits are on 团队管理 → 成员.
    component: () => import('@/views/team/RatePoliciesView.vue'),
    meta: { titleKey: 'nav.limits', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  { path: '/team/limits/policies', redirect: (to) => ({ name: 'team-limits', query: to.query }) },
  {
    path: '/profile',
    name: 'profile',
    component: () => import('@/views/profile/ProfileView.vue'),
    meta: { titleKey: 'nav.profile', access: 'member', layout: 'app' }
  },
  {
    path: '/usage',
    name: 'usage',
    component: () => import('@/views/usage/UsageView.vue'),
    meta: { titleKey: 'nav.usage', access: 'member', layout: 'app' }
  },
  {
    // 调用明细 of a team: the same page, another source. The role is on the route, so a typed address is refused too.
    path: '/usage/team',
    name: 'usage-team',
    component: () => import('@/views/usage/UsageView.vue'),
    props: { scope: 'team' },
    meta: { titleKey: 'nav.usage', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    path: '/usage/all',
    name: 'usage-all',
    component: () => import('@/views/usage/UsageView.vue'),
    props: { scope: 'all' },
    meta: { titleKey: 'nav.usage', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/billing',
    name: 'billing',
    component: () => import('@/views/billing/BillingView.vue'),
    meta: { titleKey: 'nav.billing', access: 'member', layout: 'app' }
  },
  {
    // 账单 & 充值 of a team: the same page, another scope. The role is on the route, so a typed address is refused too.
    path: '/billing/team',
    name: 'billing-team',
    component: () => import('@/views/billing/BillingView.vue'),
    props: { scope: 'team' },
    meta: { titleKey: 'nav.billing', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    path: '/billing/all',
    name: 'billing-all',
    component: () => import('@/views/billing/BillingView.vue'),
    props: { scope: 'all' },
    meta: { titleKey: 'nav.billing', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    // 套餐订购: the 订阅 tab of 账单 & 充值 as a page of its own (订购关系 and 套餐管理), the platform administrator's.
    path: '/platform/subscriptions',
    name: 'platform-subscriptions',
    component: () => import('@/views/billing/PlanSubscriptionsView.vue'),
    meta: { titleKey: 'nav.planSubscriptions', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    // FinOps of the GPU fleet: a demo dataset of the platform's own hardware (views/finops/finopsModel.ts).
    path: '/platform/finops',
    name: 'platform-finops',
    component: () => import('@/views/finops/FinOpsView.vue'),
    meta: { titleKey: 'nav.finops', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/team/members',
    name: 'team-members',
    component: () => import('@/views/team/MembersView.vue'),
    meta: { titleKey: 'nav.teamMembers', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    // 成员限额 overview: a tab of 团队管理.
    path: '/team/member-limits',
    name: 'team-member-limits',
    component: () => import('@/views/team/MemberLimitsView.vue'),
    meta: { titleKey: 'nav.teamLimits', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    path: '/team/teams',
    name: 'team-teams',
    component: () => import('@/views/team/TeamsView.vue'),
    meta: { titleKey: 'nav.teamTeams', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    path: '/team/dashboard',
    name: 'team-dashboard',
    component: () => import('@/views/team/TeamDashboardView.vue'),
    meta: { titleKey: 'nav.teamDashboard', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    // 运营报表: adoption, cost attribution, model experience and the six-dimension pivot, for the business side of a
    // team. The platform administrator sees the whole platform on it, a team administrator a team. The path stays
    // /business-board so old links keep working (#168).
    path: '/business-board',
    name: 'business-board',
    component: () => import('@/views/business/BusinessBoardView.vue'),
    meta: { titleKey: 'nav.businessBoard', descKey: 'navDesc.businessBoard', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    // 用量透视: the platform administrator's whole platform, a team administrator's own teams.
    path: '/pivot',
    name: 'usage-pivot',
    component: () => import('@/views/pivot/UsagePivotView.vue'),
    meta: { titleKey: 'nav.usagePivot', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  {
    path: '/team/model-grants',
    name: 'team-model-grants',
    component: () => import('@/views/team/ModelGrantsView.vue'),
    meta: { titleKey: 'nav.modelGrants', access: 'member', roles: TEAM_ROLES, layout: 'app' }
  },
  // 团队用量 became the team dashboard; old links keep their team, range and 含下级.
  { path: '/team/usage', redirect: (to) => ({ name: 'team-dashboard', query: to.query }) },
  {
    // Not `/models`: the gateway answers GET /models itself (the root alias of /v1/models), so a reload
    // or a typed address would never reach this page.
    path: '/catalog',
    name: 'model-catalog',
    component: () => import('@/views/models/ModelCatalogView.vue'),
    meta: { titleKey: 'nav.modelPlaza', descKey: 'navDesc.modelPlaza', access: 'member', layout: 'app' }
  },
  {
    path: '/catalog/:code(.+)',
    name: 'model-detail',
    component: () => import('@/views/models/ModelDetailView.vue'),
    meta: { titleKey: 'nav.modelDetail', descKey: 'navDesc.modelDetail', access: 'member', layout: 'app' }
  },
  {
    path: '/playground',
    name: 'model-playground',
    component: () => import('@/views/playground/PlaygroundView.vue'),
    meta: { titleKey: 'nav.modelPlayground', descKey: 'navDesc.modelPlayground', access: 'member', layout: 'app' }
  },
  {
    path: '/platform/dashboard',
    name: 'platform-dashboard',
    component: () => import('@/views/dashboard/PlatformDashboardView.vue'),
    meta: { titleKey: 'nav.teamDashboard', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  // The drill-downs of the platform dashboard: a model, a user, a user's model. The platform administrator only.
  {
    path: '/platform/dashboard/models',
    name: 'platform-dashboard-model',
    component: () => import('@/views/dashboard/DashboardModelView.vue'),
    meta: { titleKey: 'nav.teamDashboard', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/dashboard/users/:userId',
    name: 'platform-dashboard-user',
    component: () => import('@/views/dashboard/DashboardUserView.vue'),
    meta: { titleKey: 'nav.teamDashboard', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/dashboard/users/:userId/models',
    name: 'platform-dashboard-user-model',
    component: () => import('@/views/dashboard/DashboardUserModelView.vue'),
    meta: { titleKey: 'nav.teamDashboard', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/ops',
    name: 'platform-ops',
    component: () => import('@/views/platform/OpsView.vue'),
    meta: { titleKey: 'nav.platformOps', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/qos-queues',
    name: 'platform-qos-queues',
    component: () => import('@/views/platform/QoSQueuesView.vue'),
    meta: { titleKey: 'nav.qosQueues', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/qos-queues/panorama',
    name: 'platform-qos-panorama',
    component: () => import('@/views/platform/QoSPanoramaView.vue'),
    meta: { titleKey: 'nav.qosPanorama', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/routing-policies',
    name: 'platform-routing-policies',
    component: () => import('@/views/platform/RoutingPoliciesView.vue'),
    meta: { titleKey: 'nav.routingPolicies', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/routing',
    name: 'platform-routing',
    component: () => import('@/views/platform/RoutingView.vue'),
    meta: { titleKey: 'nav.routing', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/announcements',
    name: 'platform-announcements',
    component: () => import('@/views/platform/AnnouncementsView.vue'),
    meta: { titleKey: 'nav.announcements', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/audit',
    name: 'platform-audit',
    component: () => import('@/views/platform/AuditLogView.vue'),
    meta: { titleKey: 'nav.auditLog', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/users',
    name: 'platform-users',
    component: () => import('@/views/platform/UsersView.vue'),
    meta: { titleKey: 'nav.platformPeople', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/providers',
    name: 'platform-providers',
    component: () => import('@/views/platform/ProvidersView.vue'),
    meta: { titleKey: 'nav.platformAccounts', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    // 模型目录 management (not `/models`: the gateway answers GET /models itself).
    path: '/platform/models',
    name: 'platform-models',
    component: () => import('@/views/platform/CatalogAdminView.vue'),
    meta: { titleKey: 'nav.modelManage', descKey: 'navDesc.modelManage', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    // 后台任务与调度: the platform job queue (schedules, catch-up, dead letters, bulkheads).
    path: '/platform/jobs',
    name: 'platform-jobs',
    component: () => import('@/views/platform/JobsView.vue'),
    meta: { titleKey: 'nav.jobs', descKey: 'navDesc.jobs', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/ops-agent',
    name: 'platform-ops-agent',
    component: () => import('@/views/platform/OpsAgentView.vue'),
    meta: { titleKey: 'nav.opsAgent', descKey: 'navDesc.opsAgent', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/system',
    name: 'platform-system',
    component: () => import('@/views/platform/SystemView.vue'),
    meta: { titleKey: 'nav.platformSystem', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/usage-audit',
    name: 'platform-usage-audit',
    component: () => import('@/views/platform/UsageAuditView.vue'),
    meta: { titleKey: 'nav.usageAudit', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/settings',
    name: 'platform-settings',
    component: () => import('@/views/platform/SettingsView.vue'),
    meta: { titleKey: 'nav.platformSettings', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/portal-menus',
    name: 'platform-portal-menus',
    component: () => import('@/views/platform/PortalMenusView.vue'),
    meta: { titleKey: 'nav.portalMenuManagement', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  {
    path: '/platform/higress-import',
    name: 'platform-higress-import',
    component: () => import('@/views/platform/higress/HigressImportView.vue'),
    meta: { titleKey: 'nav.higressImport', access: 'member', roles: PLATFORM_ROLES, feature: 'higress_import', layout: 'app' }
  },
  {
    // Reached through the 423 handler (http.ts); platform administrators only, never in the menu.
    path: '/platform/compliance',
    name: 'compliance',
    component: () => import('@/views/platform/ComplianceView.vue'),
    meta: { titleKey: 'nav.compliance', access: 'member', roles: PLATFORM_ROLES, layout: 'app' }
  },
  ...showcaseRoutes,
  {
    path: '/:pathMatch(.*)*',
    name: 'not-found',
    component: () => import('@/views/errors/NotFoundView.vue'),
    meta: { titleKey: 'nav.notFound', access: 'public', layout: 'blank' }
  }
]
