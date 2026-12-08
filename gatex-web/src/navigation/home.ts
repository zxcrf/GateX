import type { Role } from '@/api/types'

/**
 * 仪表盘 is one place with up to three views, each a route: 全平台 (/platform/dashboard), 团队 (/team/dashboard) and
 * 我的 (/dashboard). Which one it opens on follows the role, widest first: the platform administrator on 全平台, a team
 * administrator on 团队, a member on 我的. The menu entry, the page after login and after a team switch, and `/` all use this.
 */
export const DASHBOARD_HOME: Array<{ roles: Role[]; to: string }> = [
  { roles: ['platform_admin'], to: '/platform/dashboard' },
  { roles: ['team_admin'], to: '/team/dashboard' }
]

export const MY_DASHBOARD = '/dashboard'

/**
 * 调用明细 opens the same way: 全平台 (/usage/all) for the platform administrator, 团队 (/usage/team) for a team
 * administrator, 我的 (/usage) for a member. Its menu entry uses this; a link to a given view still goes there.
 */
export const USAGE_HOME: Array<{ roles: Role[]; to: string }> = [
  { roles: ['platform_admin'], to: '/usage/all' },
  { roles: ['team_admin'], to: '/usage/team' }
]

export const MY_USAGE = '/usage'

/**
 * 账单 & 充值 likewise: 全平台 (/billing/all) for the platform administrator, 团队 (/billing/team) for a team
 * administrator, 我的 (/billing) for a member. Its menu entry uses this; a link to a given view still goes there.
 */
export const BILLING_HOME: Array<{ roles: Role[]; to: string }> = [
  { roles: ['platform_admin'], to: '/billing/all' },
  { roles: ['team_admin'], to: '/billing/team' }
]

export const MY_BILLING = '/billing'

/** The dashboard view a person with these roles lands on. */
export function dashboardHome(roles: readonly Role[]): string {
  return DASHBOARD_HOME.find((h) => h.roles.some((r) => roles.includes(r)))?.to ?? MY_DASHBOARD
}
