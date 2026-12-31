import type { RouteLocationRaw } from 'vue-router'
import type { Role } from '@/api/types'
import type { GxIconName } from '@/components/icons'
import { DASHBOARD_HOME, MY_DASHBOARD, MY_USAGE, USAGE_HOME } from './home'

/**
 * Feature flags a menu entry can depend on: the upstream `model_plaza_enabled` from GET /settings/public and
 * `ops_monitoring_enabled` from GET /admin/settings (platform administrator only), and GateX's `higress_import` from
 * GET /gatex/team/context (a server configuration switch, off by default). The features store supplies them.
 */
export type MenuFlag = 'model_plaza_enabled' | 'ops_monitoring_enabled' | 'higress_import'

export interface MenuItem {
  key: string
  labelKey: string
  /** The page's one-line description (the header ⓘ tooltip); a `navDesc.*` key. */
  descKey?: string
  /** Already-resolved Portal label; standalone entries leave this unset and translate labelKey. */
  label?: string
  /** The sidebar header icon tooltip text (Portal, from the menu's description). */
  description?: string
  icon: GxIconName
  to?: RouteLocationRaw
  /** Where the entry leads for the first of these role sets a person has (else `to`): one entry, a landing view per role. */
  toFor?: Array<{ roles: Role[]; to: RouteLocationRaw }>
  /** Route path prefixes that keep this entry highlighted (the entry's own `to` always does). */
  activeFor?: string[]
  roles?: Role[]
  /** Hidden from these roles (another entry covers them), whatever `roles` says. */
  notRoles?: Role[]
  /** Shown only while the flag is on (unknown counts as off). */
  flag?: MenuFlag
  /** Children make this entry a section header. */
  children?: MenuItem[]
}

const TEAM_ROLES: Role[] = ['team_admin', 'platform_admin']
const PLATFORM: Role[] = ['platform_admin']

/**
 * docs/gatex/v1-plan.md §2. Native pages only: the upstream console is hidden (docs/gatex/six-items-plan.md §1),
 * and a feature without a native page has no entry (no dead links, no placeholders).
 */
export const menu: MenuItem[] = [
  {
    key: 'overview',
    labelKey: 'nav.sectionOverview',
    icon: 'home',
    children: [
      // 仪表盘 is one entry for everybody. It opens on the widest view the role has (全平台, 团队, 我的: navigation/home.ts)
      // and the page's tabs switch between the views; it stays highlighted on all of them and on their drill-downs.
      { key: 'dashboard', labelKey: 'nav.dashboard', descKey: 'navDesc.dashboard', icon: 'dashboard', to: MY_DASHBOARD, toFor: DASHBOARD_HOME, activeFor: ['/dashboard', '/team/dashboard', '/platform/dashboard'] },
      // 运营报表: the operational side of the same usage — adoption, cost, experience, activity and the 6-dim pivot.
      // Right after 仪表盘: a platform administrator sees the whole platform on it, a team administrator a team.
      { key: 'business-board', labelKey: 'nav.businessBoard', descKey: 'navDesc.businessBoard', icon: 'chartBar', roles: TEAM_ROLES, to: '/business-board', activeFor: ['/business-board'] },
      // No flag: while ops monitoring is off the page itself says so and where to turn it on.
      { key: 'p-ops', labelKey: 'nav.platformOps', descKey: 'navDesc.platformOps', icon: 'monitorService', to: '/platform/ops', roles: PLATFORM },
      // One entry for the own keys and the team's (/keys, /keys/team).
      { key: 'keys', labelKey: 'nav.keys', descKey: 'navDesc.keys', icon: 'key', to: '/keys', activeFor: ['/keys'] }
    ]
  },
  {
    key: 'models',
    labelKey: 'nav.sectionModels',
    icon: 'grid',
    children: [
      // All signed-in roles can browse published callable models and call examples in 模型广场.
      { key: 'catalog', labelKey: 'nav.modelPlaza', descKey: 'navDesc.modelPlaza', icon: 'appstore', to: '/catalog', activeFor: ['/catalog'] },
      // Interactive multi-modal model playground (chat / image / embedding / rerank).
      { key: 'playground', labelKey: 'nav.modelPlayground', descKey: 'navDesc.modelPlayground', icon: 'message2', to: '/playground', activeFor: ['/playground'] },
      // Native (API Key accounts).
      { key: 'p-accounts', labelKey: 'nav.platformAccounts', descKey: 'navDesc.platformAccounts', icon: 'api', to: '/platform/providers', roles: PLATFORM },
      // 模型管理 (drafts, prices, sources), placed as in AIStack: after 模型供应商, before 资源队列.
      { key: 'p-models', labelKey: 'nav.modelManage', descKey: 'navDesc.modelManage', icon: 'appstore', to: '/platform/models', roles: PLATFORM },
      { key: 'p-qos-queues', labelKey: 'nav.qosQueues', descKey: 'navDesc.qosQueues', icon: 'cluster', to: '/platform/qos-queues', activeFor: ['/platform/qos-queues'], roles: PLATFORM },
      { key: 'p-routing-policies', labelKey: 'nav.routingPolicies', descKey: 'navDesc.routingPolicies', icon: 'routingTable', to: '/platform/routing-policies', roles: PLATFORM },
      // Rate-limit policies and their bindings: the platform administrator's (a member's limits are on 团队管理 → 成员).
      { key: 'limits', labelKey: 'nav.limits', descKey: 'navDesc.limits', icon: 'clock', to: '/team/limits', activeFor: ['/team/limits'], roles: PLATFORM }
    ]
  },
  {
    key: 'billing',
    labelKey: 'nav.sectionBilling',
    icon: 'chartBar',
    children: [
      // One entry for the own, the team and the platform-wide list (/usage, /usage/team, /usage/all), opening on the
      // widest view the role has, like 仪表盘 (navigation/home.ts).
      { key: 'usage', labelKey: 'nav.usage', descKey: 'navDesc.usage', icon: 'history', to: MY_USAGE, toFor: USAGE_HOME, activeFor: ['/usage'] },
      // One entry for the own, the team and the platform-wide figures (/billing, /billing/team, /billing/all).
      // 用量透视: usage by model, team, user and key, drilled down row by row (the platform's, or a team admin's teams).
      { key: 'pivot', labelKey: 'nav.usagePivot', icon: 'ranking', to: '/pivot', roles: TEAM_ROLES },
      { key: 'bills', labelKey: 'nav.billing', descKey: 'navDesc.billing', icon: 'creditCard', to: '/billing', activeFor: ['/billing'] },
      // 套餐订购: who holds which plan, and the plans themselves (also the 订阅 tab of 账单 & 充值 全平台): the platform
      // administrator's, as the upstream subscriptions are.
      { key: 'p-subscriptions', labelKey: 'nav.planSubscriptions', icon: 'tags', to: '/platform/subscriptions', roles: PLATFORM },
      // FinOps of the GPU fleet (last month's bill, utilization, optimisation advice): the platform administrator's.
      { key: 'p-finops', labelKey: 'nav.finops', icon: 'wallet', to: '/platform/finops', roles: PLATFORM }
    ]
  },
  {
    key: 'team',
    labelKey: 'nav.sectionTeam',
    icon: 'users',
    roles: TEAM_ROLES,
    children: [
      { key: 'team-manage', labelKey: 'nav.teamManage', descKey: 'navDesc.teamManage', icon: 'group', to: '/team/teams', activeFor: ['/team/teams', '/team/members', '/team/member-limits'], roles: TEAM_ROLES },
      // Member model grants (models with access 仅授权成员); a team admin passes on what it holds.
      { key: 'model-grants', labelKey: 'nav.modelGrants', descKey: 'navDesc.modelGrants', icon: 'shieldCheck', to: '/team/model-grants', roles: TEAM_ROLES }
    ]
  },
  {
    key: 'system',
    labelKey: 'nav.sectionSystem',
    icon: 'cog',
    roles: PLATFORM,
    children: [
      { key: 'p-people', labelKey: 'nav.platformPeople', descKey: 'navDesc.platformPeople', icon: 'human', to: '/platform/users', roles: PLATFORM },
      { key: 'p-announcements', labelKey: 'nav.announcements', descKey: 'navDesc.announcements', icon: 'bell', to: '/platform/announcements', roles: PLATFORM },
      { key: 'p-audit', labelKey: 'nav.auditLog', descKey: 'navDesc.auditLog', icon: 'documentCheck', to: '/platform/audit', roles: PLATFORM },
      // The token-farming audit (runs, verdicts, its private model): the platform administrator's.
      { key: 'p-usage-audit', labelKey: 'nav.usageAudit', descKey: 'navDesc.usageAudit', icon: 'shieldCheck', to: '/platform/usage-audit', roles: PLATFORM },
      { key: 'p-system', labelKey: 'nav.platformSystem', descKey: 'navDesc.platformSystem', icon: 'serverNode', to: '/platform/system', roles: PLATFORM },
      // 后台任务与调度: the async job queue and its schedules, next to 系统状态 (not 资源队列, which is QoS).
      { key: 'p-jobs', labelKey: 'nav.jobs', descKey: 'navDesc.jobs', icon: 'calendarClock', to: '/platform/jobs', roles: PLATFORM },
      { key: 'p-ops-agent', labelKey: 'nav.opsAgent', descKey: 'navDesc.opsAgent', icon: 'message2', to: '/platform/ops-agent', roles: PLATFORM },
      // Last in 系统, as in AIStack: the few upstream switches GateX needs now that the console is hidden.
      { key: 'p-settings', labelKey: 'nav.platformSettings', descKey: 'navDesc.platformSettings', icon: 'gear', to: '/platform/settings', roles: PLATFORM },
      // Carrying a Higress gateway's consumers over: its own page, next to the settings it belongs with. Only where the
      // server configuration switches it on (gatex.higress_import.enabled, off by default).
      { key: 'p-higress-import', labelKey: 'nav.higressImport', descKey: 'navDesc.higressImport', icon: 'download', to: '/platform/higress-import', roles: PLATFORM, flag: 'higress_import' }
    ]
  }
]

function isVisible(item: MenuItem, roles: Role[], flags: Partial<Record<MenuFlag, boolean>>): boolean {
  if (item.flag && !flags[item.flag]) return false
  if (item.notRoles?.some((r) => roles.includes(r))) return false
  return !item.roles || item.roles.some((r) => roles.includes(r))
}

/** Filter the menu for a role set and the upstream flags; sections without visible children are dropped. */
export function visibleMenu(items: MenuItem[], roles: Role[], flags: Partial<Record<MenuFlag, boolean>> = {}): MenuItem[] {
  const out: MenuItem[] = []
  for (const item of items) {
    if (!isVisible(item, roles, flags)) continue
    if (item.children) {
      const children = visibleMenu(item.children, roles, flags)
      if (children.length > 0) out.push({ ...item, children })
    } else {
      const to = item.toFor?.find((x) => x.roles.some((r) => roles.includes(r)))?.to ?? item.to
      out.push(to === item.to ? item : { ...item, to })
    }
  }
  return out
}

/** The leaf menu item whose entry matches a route path (`to`, `toFor` paths or `activeFor` prefixes). */
export function activeMenuLeaf(path: string): MenuItem | undefined {
  const under = (prefix: string) => path === prefix || path.startsWith(`${prefix}/`)
  const matches = (item: MenuItem) => {
    if (item.activeFor?.some(under)) return true
    const targets = [item.to, ...(item.toFor?.map((x) => x.to) ?? [])].filter((t): t is string => typeof t === 'string')
    return targets.some((t) => path === t || path.startsWith(`${t}/`))
  }
  for (const section of menu) {
    const leaf = section.children?.find(matches)
    if (leaf) return leaf
  }
  return undefined
}
