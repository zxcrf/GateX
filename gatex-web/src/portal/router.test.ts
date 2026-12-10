import { afterEach, describe, expect, it, vi } from 'vitest'
import { routes as gatexRoutes } from '@/router/routes'
import type { MenuItem } from '@/navigation/menu'
import { createPortalRouter, createPortalRoutes } from './router'
import { createPortalMenu, portalMenu } from './menu'
import { defaultPortalConfig, type PortalConfig } from './config'

const development: NonNullable<PortalConfig['development']> = {
  portal: { contextPath: '/dev-shell/nested' },
  apps: {
    gatex: {
      name: 'qa-gx',
      entry: '/remote-gx/dev.micro.html',
      routePrefix: '/dev-shell/nested/workspace/gx-dev',
      apiBaseURL: '/gateway/gx-dev/api/v7'
    },
    aistack: {
      name: 'qa-ai',
      entry: '/dev-shell/nested/workspace/ai-dev/micro.html',
      routePrefix: '/dev-shell/nested/workspace/ai-dev',
      apiBaseURL: '/dev-shell/nested/workspace/ai-dev/api/v1'
    }
  }
}
const config: PortalConfig = { ...defaultPortalConfig, development }

afterEach(() => {
  window.history.replaceState({}, '', '/')
})

describe('Portal GateX routes', () => {
  it('registers every public GateX component route with its original metadata in production', () => {
    const portalRoutes = createPortalRoutes(config, vi.fn(), false)
    const expected = gatexRoutes.filter((route) => route.component && !route.path.startsWith('/_'))
    for (const route of expected) {
      const portalPath = `/app/gatex${route.path}`
      const match = portalRoutes.find((candidate) => candidate.path === portalPath)
      expect(match, portalPath).toBeDefined()
      expect(match?.name).toBe(route.name)
      expect(match?.meta).toMatchObject(route.meta ?? {})
    }
  })

  it('keeps the route names used by the shared top bar', () => {
    const portalRoutes = createPortalRoutes(config, vi.fn(), false)
    for (const name of ['login', 'select-team', 'profile']) {
      expect(portalRoutes.some((route) => route.name === name)).toBe(true)
    }
  })

  it('marks GateX micro routes so Portal can key their host by application', () => {
    const portalRoutes = createPortalRoutes(config, vi.fn(), false)
    const match = portalRoutes.find((route) => route.path === '/app/gatex/dashboard')
    expect(match?.meta).toMatchObject({ app: 'gatex' })
  })

  it('uses the configured non-default development prefix and Portal context', () => {
    const routePrefix = development.apps.gatex.routePrefix
    const portalRoutes = createPortalRoutes(config, vi.fn(), true)
    const router = createPortalRouter(config, true)

    expect(portalRoutes.find((route) => route.path === `${routePrefix}/dashboard`)?.meta).toMatchObject({ app: 'gatex' })
    expect(portalRoutes.some((route) => route.path === `${routePrefix}/:pathMatch(.*)*`)).toBe(true)
    expect(portalRoutes.some((route) => route.path.startsWith('/app/gatex'))).toBe(false)
    expect(portalRoutes[0]).toMatchObject({ path: '/', redirect: `${routePrefix}/dashboard` })
    expect(portalRoutes.find((route) => route.path === development.portal.contextPath)?.redirect).toBe(`${routePrefix}/dashboard`)
    expect(router.options.history.base).toBe('')
    expect(router.resolve(`${routePrefix}/dashboard`).matched.at(-1)?.path).toBe(`${routePrefix}/dashboard`)
  })

  it('matches a real nested deep link and never doubles GateX menu or catchall URLs', async () => {
    const routePrefix = development.apps.gatex.routePrefix
    const deepLink = `${routePrefix}/team/members/42?from=deep`
    window.history.replaceState({}, '', deepLink)
    const router = createPortalRouter(config, true)

    await router.push(`${window.location.pathname}${window.location.search}`)
    expect(router.currentRoute.value.matched.length).toBeGreaterThan(0)
    expect(router.currentRoute.value.fullPath).toBe(deepLink)
    expect(`${window.location.pathname}${window.location.search}`).toBe(deepLink)

    const menu = createPortalMenu(config, true)
    const dashboard = menu[0]!.children!.find((item) => item.key === 'dashboard')!
    await router.push(String(dashboard.to))
    expect(router.currentRoute.value.path).toBe(`${routePrefix}/dashboard`)
    expect(window.location.pathname).toBe(`${routePrefix}/dashboard`)

    const catchallPath = `${routePrefix}/not-a-native-route/42`
    await router.push(catchallPath)
    expect(router.currentRoute.value.matched.at(-1)?.path).toBe(`${routePrefix}/:pathMatch(.*)*`)
    expect(window.location.pathname).toBe(catchallPath)
  })

  it('redirects the development Portal context landing to the full GateX dashboard URL', async () => {
    window.history.replaceState({}, '', development.portal.contextPath)
    const router = createPortalRouter(config, true)

    await router.push(development.portal.contextPath)

    expect(router.currentRoute.value.path).toBe(`${development.apps.gatex.routePrefix}/dashboard`)
    expect(window.location.pathname).toBe(`${development.apps.gatex.routePrefix}/dashboard`)
  })

  it.each(['/', '/portal'])('keeps the production %s landing redirect unchanged', async (landing) => {
    const router = createPortalRouter(config, false)

    await router.push(landing)

    expect(router.currentRoute.value.path).toBe('/app/gatex/dashboard')
    expect(window.location.pathname).toBe('/app/gatex/dashboard')
  })
})

describe('Portal AIStack routes', () => {
  it('uses one MicroAppHost catchall for deep links with Portal metadata and host navigation', async () => {
    const navigate = vi.fn()
    const portalRoutes = createPortalRoutes(config, navigate, false)
    const router = createPortalRouter(config, false)
    const match = portalRoutes.find((route) => route.path === '/app/aistack/:pathMatch(.*)*')
    expect(match).toBeDefined()
    expect(match?.component).toBeDefined()
    expect(match?.meta).toMatchObject({
      app: 'aistack',
      titleKey: 'nav.aistackAdmin',
      roles: ['platform_admin']
    })
    expect(router.resolve('/app/aistack/admin/models/42/metrics').matched.at(-1)?.path).toBe(match?.path)

    const props = match?.props as { app?: string; navigate?: (path: string) => unknown }
    expect(props.app).toBe('aistack')
    await props.navigate?.('/app/gatex/dashboard')
    expect(navigate).toHaveBeenCalledWith('/app/gatex/dashboard')
  })

  it('uses the configured AIStack development route prefix', () => {
    const portalRoutes = createPortalRoutes(config, vi.fn(), true)
    const routePrefix = development.apps.aistack.routePrefix

    expect(portalRoutes.some((route) => route.path === `${routePrefix}/admin/models`)).toBe(true)
    expect(portalRoutes.some((route) => route.path === `${routePrefix}/:pathMatch(.*)*`)).toBe(true)
    expect(portalRoutes.some((route) => route.path.startsWith('/app/aistack'))).toBe(false)
  })

  it('pushes an exact configured AIStack development URL without doubling prefixes', async () => {
    const router = createPortalRouter(config, true)
    const path = `${development.apps.aistack.routePrefix}/admin/models/42/metrics`

    await router.push(path)

    expect(router.currentRoute.value.path).toBe(path)
    expect(window.location.pathname).toBe(path)
  })

  it('registers every AIStack menu leaf with its own header title', () => {
    const portalRoutes = createPortalRoutes(config, vi.fn(), false)
    const leaves: MenuItem[] = portalMenu.flatMap((group) => group.children ?? [group])
    for (const leaf of leaves.filter((item) => String(item.to).startsWith('/app/aistack/'))) {
      const match = portalRoutes.find((route) => route.path === String(leaf.to))
      expect(match, String(leaf.to)).toBeDefined()
      expect(match?.meta?.titleKey).toBe(leaf.labelKey)
    }
  })

  it('updates the document title on direct AIStack navigation', async () => {
    const router = createPortalRouter(config, false)
    await router.push('/app/aistack/admin/gpu-instances')

    expect(document.title).toBe('GPU 实例 · AIStack')
  })
})
