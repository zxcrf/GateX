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
