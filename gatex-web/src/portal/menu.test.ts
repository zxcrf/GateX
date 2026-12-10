import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { Role } from '@/api/types'
import { GxIcon } from '@/components/icons'
import { menu, visibleMenu, type MenuItem } from '@/navigation/menu'
import { i18n } from '@/i18n'
import { menuAnswer } from './__tests__/menuFixture'
import { gatexPortalPath, toMenuItems } from './menu'

const flatten = (items: MenuItem[]): MenuItem[] => items.flatMap((item) => [item, ...flatten(item.children ?? [])])
const portalMenuOf = (role: Role) => toMenuItems(menuAnswer(role))
const pages = (items: MenuItem[]) => flatten(items).filter((item) => !item.children)
const isAIStack = (item: MenuItem) => String(item.to).startsWith('/app/aistack/')

// The store's roles (stores/session.ts): the platform admin's member role is team_admin.
const roleSets: [Role, Role[]][] = [
  ['platform_admin', ['platform_admin', 'team_admin']],
  ['team_admin', ['team_admin']],
  ['team_member', ['team_member']]
]

describe('the Portal menu the server sends', () => {
  it.each(roleSets)("%s: GateX's own entries, order and destinations are those of the standalone GateX", (role, roles) => {
    const own = pages(visibleMenu(menu, roles, { model_plaza_enabled: true, ops_monitoring_enabled: true }))
    const sent = pages(portalMenuOf(role)).filter((item) => !isAIStack(item))
    expect(sent.map((item) => [item.key, item.labelKey, item.icon, item.to])).toEqual(
      own.map((item) => [item.key, item.labelKey, item.icon, gatexPortalPath(String(item.to))])
    )
  })

  it('AIStack pages are the platform administrator’s alone', () => {
    expect(pages(portalMenuOf('platform_admin')).filter(isAIStack)).toHaveLength(24)
    expect(pages(portalMenuOf('team_admin')).filter(isAIStack)).toHaveLength(0)
    expect(pages(portalMenuOf('team_member')).filter(isAIStack)).toHaveLength(0)
  })

  it('every entry has a name and an icon here', () => {
    for (const item of flatten(portalMenuOf('platform_admin')).concat(flatten(portalMenuOf('team_member')))) {
      expect(i18n.global.te(item.labelKey), item.labelKey).toBe(true)
      expect(mount(GxIcon, { props: { name: item.icon } }).html(), item.icon).toContain('<path')
    }
  })
})

describe('the Portal menu prefixes', () => {
  it('prepends the default GateX route prefix to a standalone path', () => {
    expect(gatexPortalPath('/dashboard')).toBe('/app/gatex/dashboard')
    expect(gatexPortalPath('/platform/ops')).toBe('/app/gatex/platform/ops')
  })

  it('prepends a configured non-default GateX route prefix', () => {
    const routePrefix = '/workspace/gx-dev'
    expect(gatexPortalPath('/dashboard', routePrefix)).toBe(`${routePrefix}/dashboard`)
    expect(gatexPortalPath('/dashboard', routePrefix)).not.toBe('/app/gatex/dashboard')
  })

  it("passes the server's already-derived destinations through unchanged", () => {
    // The backend rewrites portal_menu.json's /app/* prefixes before answering (handlers_menu.go).
    const derived = toMenuItems([
      { key: 'dashboard', label_key: 'nav.dashboard', icon: 'dashboard', path: '/workspace/gx-dev/dashboard', active_for: ['/workspace/gx-dev/dashboard'] },
      { key: 'aistack-models', label_key: 'nav.aistackModelDeployments', icon: 'serverNode', path: '/workspace/ai-dev/admin/models', active_for: ['/workspace/ai-dev/admin/models'] }
    ])
    expect(derived[0]).toMatchObject({ to: '/workspace/gx-dev/dashboard', activeFor: ['/workspace/gx-dev/dashboard'] })
    expect(derived[1]).toMatchObject({ to: '/workspace/ai-dev/admin/models', activeFor: ['/workspace/ai-dev/admin/models'] })
  })
})
