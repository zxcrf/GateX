import { describe, expect, it } from 'vitest'
import type { Role } from '@/api/types'
import { menu, visibleMenu, type MenuFlag, type MenuItem } from '../menu'

const keys = (roles: Role[], flags: Partial<Record<MenuFlag, boolean>> = {}) => {
  const out: string[] = []
  const walk = (items: MenuItem[]) => items.forEach((i) => (out.push(i.key), i.children && walk(i.children)))
  walk(visibleMenu(menu, roles, flags))
  return out
}
const sections = (roles: Role[]) => visibleMenu(menu, roles).map((s) => s.key)
const flat = (items: MenuItem[]): MenuItem[] => items.flatMap((i) => [i, ...(i.children ? flat(i.children) : [])])

/** Every switch on: the upstream ones and GateX's configuration switch (higress_import). */
const ALL: Partial<Record<MenuFlag, boolean>> = { model_plaza_enabled: true, ops_monitoring_enabled: true, higress_import: true }

describe('visibleMenu (docs/gatex/v1-plan.md section 2)', () => {
  it('a member sees exactly: 总览 (仪表盘, API 密钥), 模型服务 (模型广场, 模型体验) and 用量与计费 (调用明细, 账单 & 充值)', () => {
    expect(sections(['team_member'])).toEqual(['overview', 'models', 'billing'])
    expect(keys(['team_member'])).toEqual(['overview', 'dashboard', 'keys', 'models', 'catalog', 'playground', 'billing', 'usage', 'bills'])
  })

  it('a team admin adds 限流策略 and 团队管理 and nothing that has no page', () => {
    expect(keys(['team_admin'])).toEqual(['overview', 'dashboard', 'keys', 'models', 'catalog', 'playground', 'billing', 'usage', 'pivot', 'bills', 'team', 'team-manage', 'model-grants'])
  })

  it('a platform admin (who is also a team admin) sees every section; there is no 高级控制台 section', () => {
    expect(sections(['platform_admin', 'team_admin'])).toEqual(['overview', 'models', 'billing', 'team', 'system'])
    expect(keys(['platform_admin', 'team_admin'], ALL)).toEqual(
      expect.arrayContaining(['dashboard', 'p-ops', 'keys', 'catalog', 'playground', 'p-accounts', 'p-models', 'p-qos-queues', 'p-routing-policies', 'p-auto-router', 'limits', 'usage', 'pivot', 'bills', 'team-manage', 'model-grants', 'p-people', 'p-announcements', 'p-audit', 'p-usage-audit', 'p-system', 'p-settings', 'p-higress-import'])
    )
    expect(keys(['platform_admin', 'team_admin'], ALL)).not.toContain('console')
  })

  it('the upstream console is hidden: no entry leads into /console, every leaf is a native route', () => {
    for (const flags of [{}, ALL]) {
      for (const roles of [['platform_admin', 'team_admin'], ['team_admin'], ['team_member'], []] as Role[][]) {
        const leaves = flat(visibleMenu(menu, roles, flags)).filter((i) => !i.children)
        for (const i of leaves) {
          expect(i.to, i.key).toBeDefined()
          expect(JSON.stringify(i.to), i.key).not.toContain('/console')
        }
      }
    }
    expect(flat(menu).map((i) => i.key).filter((k) => k.startsWith('c-'))).toEqual([])
  })

  it('the 系统 section holds the six native pages, 用量审计 after 审计日志, 系统设置 last (where AIStack has it)', () => {
    const system = visibleMenu(menu, ['platform_admin']).find((s) => s.key === 'system')!.children!
    expect(system.map((c) => c.key)).toEqual(['p-people', 'p-announcements', 'p-audit', 'p-usage-audit', 'p-system', 'p-settings'])
    expect(system.find((c) => c.key === 'p-usage-audit')).toMatchObject({ to: '/platform/usage-audit', labelKey: 'nav.usageAudit', roles: ['platform_admin'] })
    expect(system.every((c) => typeof c.to === 'string' && c.to.startsWith('/platform/'))).toBe(true)
    expect(system.find((c) => c.key === 'p-settings')).toMatchObject({ to: '/platform/settings', labelKey: 'nav.platformSettings', roles: ['platform_admin'] })
    for (const role of [['team_admin'], ['team_member']] as Role[][]) {
      expect(keys(role)).not.toEqual(expect.arrayContaining(['p-announcements']))
      expect(keys(role)).not.toContain('p-audit')
      expect(keys(role)).not.toContain('p-usage-audit')
      expect(keys(role)).not.toContain('p-settings')
    }
  })

  it('运维监控 and 模型目录 are native pages offered whatever their switch says (the page explains an off switch)', () => {
    const all = menu.flatMap((s) => s.children ?? [])
    const ops = all.find((i) => i.key === 'p-ops')!
    expect(ops).toMatchObject({ to: '/platform/ops', roles: ['platform_admin'] })
    expect(ops.flag).toBeUndefined()
    expect(keys(['platform_admin'], { ops_monitoring_enabled: false })).toContain('p-ops')
    expect(keys(['team_admin'], { ops_monitoring_enabled: true })).not.toContain('p-ops')
    const catalog = all.find((i) => i.key === 'catalog')!
    expect(catalog).toMatchObject({ to: '/catalog' })
    expect(catalog.flag ?? catalog.roles).toBeUndefined()
    for (const role of [['team_member'], ['team_admin']] as Role[][]) expect(keys(role, { model_plaza_enabled: false })).toContain('catalog')
    expect(all.map((i) => i.key)).not.toContain('p-catalog')
  })

  it('Higress 迁移 follows the server configuration (off by default): after 系统设置 once on, and for the platform admin only', () => {
    const entry = flat(menu).find((i) => i.key === 'p-higress-import')!
    expect(entry).toMatchObject({ to: '/platform/higress-import', labelKey: 'nav.higressImport', roles: ['platform_admin'], flag: 'higress_import' })
    expect(keys(['platform_admin', 'team_admin'])).not.toContain('p-higress-import')
    expect(keys(['platform_admin', 'team_admin'], { model_plaza_enabled: true, ops_monitoring_enabled: true, higress_import: false })).not.toContain('p-higress-import')
    const system = visibleMenu(menu, ['platform_admin'], { higress_import: true }).find((s) => s.key === 'system')!.children!
    expect(system.map((c) => c.key).slice(-2)).toEqual(['p-settings', 'p-higress-import'])
    for (const role of [['team_admin'], ['team_member']] as Role[][]) expect(keys(role, { higress_import: true })).not.toContain('p-higress-import')
  })

  it('an entry with a flag is shown only while the flag is on', () => {
    const items: MenuItem[] = [{ key: 'x', labelKey: 'x', icon: 'cog', to: '/x', flag: 'model_plaza_enabled' }]
    expect(visibleMenu(items, ['platform_admin'])).toEqual([])
    expect(visibleMenu(items, ['platform_admin'], { model_plaza_enabled: true })).toHaveLength(1)
  })

  it('模型广场与模型体验 are visible for every role, while 模型管理 is the platform administrator\'s page after 模型供应商 and before 资源队列', () => {
    const models = (roles: Role[]) => visibleMenu(menu, roles).find((s) => s.key === 'models')!.children!.map((c) => c.key)
    expect(models(['platform_admin', 'team_admin'])).toEqual(['catalog', 'playground', 'p-accounts', 'p-models', 'p-qos-queues', 'p-routing-policies', 'p-auto-router', 'limits'])
    expect(models(['team_admin'])).toEqual(['catalog', 'playground'])
    expect(models(['team_member'])).toEqual(['catalog', 'playground'])
    const plaza = menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'catalog')!
    expect(plaza).toMatchObject({ to: '/catalog', activeFor: ['/catalog'], labelKey: 'nav.modelPlaza' })
    expect(plaza.roles ?? plaza.notRoles).toBeUndefined()
    const pg = menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'playground')!
    expect(pg).toMatchObject({ to: '/playground', activeFor: ['/playground'], labelKey: 'nav.modelPlayground' })
    expect(pg.roles ?? pg.notRoles).toBeUndefined()
    const managed = menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'p-models')!
    expect(managed).toMatchObject({ to: '/platform/models', labelKey: 'nav.modelManage', roles: ['platform_admin'] })
  })

  it('仪表盘 is ONE entry for every role (no 工作台, no separate team or platform entry); it opens on the widest view of the role and stays highlighted on all of them and their drill-downs', () => {
    const entries = (roles: Role[]) => visibleMenu(menu, roles).flatMap((s) => s.children ?? []).filter((i) => i.labelKey === 'nav.dashboard' || i.labelKey === 'nav.teamDashboard')
    for (const roles of [['team_member'], ['team_admin'], ['platform_admin', 'team_admin'], []] as Role[][]) expect(entries(roles), roles.join()).toHaveLength(1)
    expect(keys(['platform_admin', 'team_admin'])).not.toEqual(expect.arrayContaining(['p-dashboard']))
    expect(keys(['team_admin'])).not.toContain('team-dashboard')
    expect(entries(['platform_admin', 'team_admin'])[0].to).toBe('/platform/dashboard')
    expect(entries(['team_admin'])[0].to).toBe('/team/dashboard')
    expect(entries(['team_member'])[0].to).toBe('/dashboard')
    expect(entries([])[0].to).toBe('/dashboard')
    expect(menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'dashboard')!.activeFor).toEqual(['/dashboard', '/team/dashboard', '/platform/dashboard'])
  })

  it('限流策略 is the platform administrator\'s policy page; API 密钥 stays highlighted on its team tab', () => {
    const all = menu.flatMap((s) => s.children ?? [])
    const limits = all.find((i) => i.key === 'limits')!
    expect(limits).toMatchObject({ to: '/team/limits', roles: ['platform_admin'] })
    expect(keys(['team_admin'])).not.toContain('limits')
    expect(keys(['platform_admin', 'team_admin'])).toContain('limits')
    expect(keys(['team_member'])).not.toContain('limits')
    expect(all.map((i) => i.key)).not.toContain('p-limits')
    expect(all.find((i) => i.key === 'keys')!.activeFor).toEqual(['/keys'])
  })

  it('资源队列与调度策略 are native for the platform administrator; 废弃路由策略 is hidden from sidebar menu', () => {
    expect(flat(menu).find((i) => i.key === 'p-qos-queues')).toMatchObject({ to: '/platform/qos-queues', activeFor: ['/platform/qos-queues'], roles: ['platform_admin'] })
    expect(flat(menu).find((i) => i.key === 'p-routing-policies')).toMatchObject({ to: '/platform/routing-policies', roles: ['platform_admin'] })
    // 智能路由 sits right after 调度策略, the platform administrator's page.
    expect(flat(menu).find((i) => i.key === 'p-auto-router')).toMatchObject({
      to: '/platform/auto-router',
      activeFor: ['/platform/auto-router'],
      labelKey: 'nav.autoRouter',
      roles: ['platform_admin']
    })
    expect(flat(menu).find((i) => i.key === 'p-routing')).toBeUndefined()
  })

  it('团队用量 is gone: team roles get 仪表盘 under 总览 (opening on 团队), and 调用明细 is one entry for all of its scopes', () => {
    const team = visibleMenu(menu, ['team_admin'])
    expect(team.find((s) => s.key === 'billing')!.children!.map((c) => c.key)).toEqual(['usage', 'pivot', 'bills'])
    const dash = team.find((s) => s.key === 'overview')!.children!.find((c) => c.key === 'dashboard')!
    expect(dash.to).toBe('/team/dashboard')
    const usage = menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'usage')!
    expect(usage.activeFor).toEqual(['/usage'])
    expect(flat(menu).map((i) => i.key)).not.toContain('team-usage')
  })

  it('用量透视 is one entry for the team and platform administrators, after 调用明细', () => {
    const entry = menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'pivot')!
    expect(entry).toMatchObject({ to: '/pivot', labelKey: 'nav.usagePivot', roles: ['team_admin', 'platform_admin'] })
    for (const role of [['team_member'], []] as Role[][]) expect(keys(role)).not.toContain('pivot')
  })

  it('anonymous sees only what has no role', () => {
    expect(keys([])).toEqual(['overview', 'dashboard', 'keys', 'models', 'catalog', 'playground', 'billing', 'usage', 'bills'])
  })

  it('账单 & 充值 is one native entry for every role (the page switches 我的 / 团队 / 全平台)', () => {
    const bills = flat(menu).find((i) => i.key === 'bills')!
    expect(bills).toMatchObject({ to: '/billing', activeFor: ['/billing'] })
    expect(bills.roles ?? bills.flag).toBeUndefined()
    expect(flat(menu).map((i) => i.key)).not.toContain('p-billing')
    for (const role of [['team_member'], ['team_admin'], ['platform_admin', 'team_admin']] as Role[][]) expect(keys(role)).toContain('bills')
  })

  it('FinOps (bill, utilisation and advice of the GPU fleet) is the last entry of 用量与计费, for the platform administrator only', () => {
    const billing = visibleMenu(menu, ['platform_admin', 'team_admin']).find((s) => s.key === 'billing')!
    expect(billing.children!.map((c) => c.key)).toEqual(['usage', 'pivot', 'bills', 'p-subscriptions', 'p-finops'])
    expect(billing.children!.find((c) => c.key === 'p-finops')).toMatchObject({ to: '/platform/finops', labelKey: 'nav.finops', roles: ['platform_admin'] })
    for (const role of [['team_member'], ['team_admin'], []] as Role[][]) expect(keys(role)).not.toContain('p-finops')
  })

  it('套餐订购 (订购关系 and 套餐管理) follows 账单 & 充值, for the platform administrator only', () => {
    const billing = visibleMenu(menu, ['platform_admin']).find((s) => s.key === 'billing')!
    const keysOf = billing.children!.map((c) => c.key)
    expect(keysOf.indexOf('p-subscriptions')).toBe(keysOf.indexOf('bills') + 1)
    expect(billing.children!.find((c) => c.key === 'p-subscriptions')).toMatchObject({ to: '/platform/subscriptions', labelKey: 'nav.planSubscriptions', roles: ['platform_admin'] })
    for (const role of [['team_member'], ['team_admin'], []] as Role[][]) expect(keys(role)).not.toContain('p-subscriptions')
  })

  it('模型供应商 is the native providers page for the platform administrator only', () => {
    const entry = menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'p-accounts')!
    expect(entry).toMatchObject({ to: '/platform/providers', roles: ['platform_admin'] })
    expect(keys(['platform_admin'])).toContain('p-accounts')
    for (const role of [['team_admin'], ['team_member']] as Role[][]) expect(keys(role)).not.toContain('p-accounts')
  })

  it('模型授权 sits in 团队 after 团队管理, for team and platform administrators only', () => {
    const team = (roles: Role[]) => visibleMenu(menu, roles).find((s) => s.key === 'team')?.children?.map((c) => c.key)
    expect(team(['team_admin'])).toEqual(['team-manage', 'model-grants'])
    expect(team(['platform_admin', 'team_admin'])).toEqual(['team-manage', 'model-grants'])
    expect(team(['team_member'])).toBeUndefined()
    expect(flat(menu).find((i) => i.key === 'model-grants')).toMatchObject({ to: '/team/model-grants', labelKey: 'nav.modelGrants', roles: ['team_admin', 'platform_admin'] })
  })

  it('团队管理 stays highlighted on both of its pages', () => {
    const item = menu.flatMap((s) => s.children ?? []).find((i) => i.key === 'team-manage')!
    expect(item.activeFor).toEqual(['/team/teams', '/team/members', '/team/member-limits'])
  })
})
