import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { Role } from '@/api/types'
import { GxIcon } from '@/components/icons'
import { menu, visibleMenu, type MenuItem } from '@/navigation/menu'
import { menuAnswer } from './__tests__/menuFixture'
import { gatexPortalPath, menuDescriptionFor, toMenuItems } from './menu'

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
    // every switch on: the server hides Higress 迁移 itself while gatex.higress_import is off (handlers_menu.go)
    const own = pages(visibleMenu(menu, roles, { model_plaza_enabled: true, ops_monitoring_enabled: true, higress_import: true }))
    const sent = pages(portalMenuOf(role)).filter((item) => !isAIStack(item))
    expect(sent.map((item) => [item.key, item.labelKey, item.icon, item.to])).toEqual(
      own.map((item) => [item.key, item.key, item.icon, gatexPortalPath(String(item.to))])
    )
  })

  it('AIStack pages are the platform administrator’s alone', () => {
    expect(pages(portalMenuOf('platform_admin')).filter(isAIStack)).toHaveLength(27)
    expect(pages(portalMenuOf('team_admin')).filter(isAIStack)).toHaveLength(0)
    expect(pages(portalMenuOf('team_member')).filter(isAIStack)).toHaveLength(0)
  })

  it('every entry has a name and an icon here', () => {
    for (const item of flatten(portalMenuOf('platform_admin')).concat(flatten(portalMenuOf('team_member')))) {
      expect(item.label).toBeTruthy()
      expect(mount(GxIcon, { props: { name: item.icon } }).html(), item.icon).toContain('<path')
    }
  })
})

describe('Portal menu labels', () => {
  const entry = (key: string, labels: Record<string, string>) => ({ key, labels, icon: 'home' })

  it('uses the current locale, then simplified Chinese, then the stable key', () => {
    expect(toMenuItems([
      entry('current', { 'zh-CN': '当前中文', 'en': 'Current English' }),
      entry('chinese', { 'en': 'English only' }),
      { ...entry('zh-fallback', { 'zh-CN': '中文回退' }) },
      entry('key-fallback', {})
    ], 'en').map((item) => item.label)).toEqual(['Current English', 'English only', '中文回退', 'key-fallback'])

    expect(toMenuItems([
      entry('current', { 'zh-CN': '当前中文', 'en': 'Current English' }),
      entry('chinese', { 'en': 'English only' })
    ], 'zh-CN').map((item) => item.label)).toEqual(['当前中文', 'chinese'])
  })

  it('never falls back to an i18n key as the Portal display label', () => {
    expect(toMenuItems([entry('stable-key', {})], 'zh-CN')[0].label).toBe('stable-key')
  })
})

describe('menuDescriptionFor', () => {
  it('finds a leaf description by its full path and falls back through groups', () => {
    const entries = [
      {
        key: 'system',
        labels: { 'zh-CN': '系统' },
        icon: 'gear',
        description: '平台配置',
        children: [
          {
            key: 'p-settings',
            labels: { 'zh-CN': '系统设置' },
            icon: 'gear',
            description: '平台配置与系统开关',
            path: '/portal/gatex/platform/settings'
          }
        ]
      }
    ]
    expect(menuDescriptionFor(entries, '/portal/gatex/platform/settings')).toBe('平台配置与系统开关')
    expect(menuDescriptionFor(entries, '/portal/gatex/unknown')).toBe('')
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
    // The backend composes application-local paths with the configured deployment prefixes.
    const derived = toMenuItems([
      { key: 'dashboard', labels: { 'zh-CN': '仪表盘' }, icon: 'dashboard', path: '/workspace/gx-dev/dashboard', active_for: ['/workspace/gx-dev/dashboard'] },
      { key: 'aistack-models', labels: { 'zh-CN': '模型部署' }, icon: 'serverNode', path: '/workspace/ai-dev/admin/models', active_for: ['/workspace/ai-dev/admin/models'] }
    ])
    expect(derived[0]).toMatchObject({ to: '/workspace/gx-dev/dashboard', activeFor: ['/workspace/gx-dev/dashboard'] })
    expect(derived[1]).toMatchObject({ to: '/workspace/ai-dev/admin/models', activeFor: ['/workspace/ai-dev/admin/models'] })
  })
})
