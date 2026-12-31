import { describe, expect, it } from 'vitest'
import { parseForwardList } from '@/session/__tests__/forwardList'
import { routes } from '../routes'
import { menu } from '@/navigation/menu'

// Prefixes the Go server forwards to the /console/ SPA (parsed from gatex_routes.go), plus the
// console mount itself and the static guard script directory.
const forwarded = parseForwardList()
const FORBIDDEN = [...forwarded.map((f) => ({ base: f.base, prefixOnly: f.prefixOnly })), { base: '/console', prefixOnly: false }, { base: '/gatex', prefixOnly: false }]

const owns = (path: string, f: { base: string; prefixOnly: boolean }): boolean =>
  f.prefixOnly ? path.startsWith(`${f.base}/`) : path === f.base || path.startsWith(`${f.base}/`)

describe('routes', () => {
  it('defines no route under a console-forwarded prefix', () => {
    const offenders = routes.map((r) => r.path).filter((p) => FORBIDDEN.some((f) => owns(p, f)))
    expect(offenders).toEqual([])
  })

  it('every non-redirect route declares access and a title key', () => {
    for (const r of routes.filter((x) => !('redirect' in x))) {
      expect(r.meta?.access, r.path).toBeTruthy()
      expect(r.meta?.titleKey, r.path).toBeTruthy()
    }
  })

  it('registers Portal menu management for platform admins without adding it to the standalone menu', () => {
    const route = routes.find((r) => r.path === '/platform/portal-menus')
    expect(route?.name).toBe('platform-portal-menus')
    expect(route?.meta).toMatchObject({ titleKey: 'nav.portalMenuManagement', access: 'member', roles: ['platform_admin'], layout: 'app' })
    expect(route?.component).toBeTypeOf('function')
    expect(JSON.stringify(menu)).not.toContain('/platform/portal-menus')
  })

  it('registers the platform ops agent as the platform administrator\'s page', () => {
    const route = routes.find((r) => r.path === '/platform/ops-agent')
    expect(route?.name).toBe('platform-ops-agent')
    expect(route?.meta).toMatchObject({ titleKey: 'nav.opsAgent', access: 'member', roles: ['platform_admin'], layout: 'app' })
    expect(route?.component).toBeTypeOf('function')
  })

  it('registers /_showcase only in dev builds', () => {
    expect(routes.some((r) => r.path === '/_showcase')).toBe(import.meta.env.DEV)
  })

  it('no longer registers the loading-variants picker', () => {
    expect(routes.some((r) => r.path === '/dev/loading-variants')).toBe(false)
  })
})
