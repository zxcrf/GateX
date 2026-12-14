import { afterEach, describe, expect, it, vi } from 'vitest'
import { routes as gatexRoutes } from '@/router/routes'
import type { MenuItem } from '@/navigation/menu'
import { applyMenuRoutes, createPortalRouter, createPortalRoutes } from './router'
import { toMenuItems } from './menu'
import { defaultPortalConfig, type PortalConfig } from './config'
import { menuAnswer } from './__tests__/menuFixture'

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
const devGatexPrefix = development.apps.gatex.routePrefix
const devAistackPrefix = development.apps.aistack.routePrefix

// The server composes application-local menu paths with the configured deployment prefixes before answering
// (handlers_menu.go): simulate that here so menu-driven routes are tested under the same prefixes as the routes.
function derivedMenu(items: MenuItem[]): MenuItem[] {
  return items.map((item) => ({
    ...item,
    ...(item.to ? { to: String(item.to).replace('/app/gatex', devGatexPrefix).replace('/app/aistack', devAistackPrefix) } : {}),
    ...(item.activeFor ? { activeFor: item.activeFor.map((p) => p.replace('/app/gatex', devGatexPrefix).replace('/app/aistack', devAistackPrefix)) } : {}),
    ...(item.children ? { children: derivedMenu(item.children) } : {})
  }))
}

afterEach(() => {
  window.history.replaceState({}, '', '/')
})

describe('Portal GateX routes', () => {
  it('registers every public GateX component route with its original metadata in production', () => {
    const portalRoutes = createPortalRoutes(config, false)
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
    const portalRoutes = createPortalRoutes(config, false)
    for (const name of ['login', 'select-team', 'profile']) {
      expect(portalRoutes.some((route) => route.name === name)).toBe(true)
    }
  })

  it('marks GateX micro routes so Portal can key their host by application', () => {
    const portalRoutes = createPortalRoutes(config, false)
    const match = portalRoutes.find((route) => route.path === '/app/gatex/dashboard')
    expect(match?.meta).toMatchObject({ app: 'gatex' })
  })

  it('uses the configured non-default development prefix and Portal context', () => {
    const portalRoutes = createPortalRoutes(config, true)
    const router = createPortalRouter(config, true)

    expect(portalRoutes.find((route) => route.path === `${devGatexPrefix}/dashboard`)?.meta).toMatchObject({ app: 'gatex' })
    expect(portalRoutes.some((route) => route.path === `${devGatexPrefix}/:pathMatch(.*)*`)).toBe(true)
    expect(portalRoutes.some((route) => route.path.startsWith('/app/gatex'))).toBe(false)
    expect(portalRoutes[0]).toMatchObject({ path: '/', redirect: `${devGatexPrefix}/dashboard` })
    expect(portalRoutes.find((route) => route.path === development.portal.contextPath)?.redirect).toBe(`${devGatexPrefix}/dashboard`)
    expect(router.options.history.base).toBe('')
    expect(router.resolve(`${devGatexPrefix}/dashboard`).matched.at(-1)?.path).toBe(`${devGatexPrefix}/dashboard`)
  })

  it('matches a real nested deep link and never doubles GateX menu or catchall URLs', async () => {
    const routePrefix = devGatexPrefix
    const deepLink = `${routePrefix}/team/members/42?from=deep`
    window.history.replaceState({}, '', deepLink)
    const router = createPortalRouter(config, true)

    await router.push(`${window.location.pathname}${window.location.search}`)
    expect(router.currentRoute.value.matched.length).toBeGreaterThan(0)
    expect(router.currentRoute.value.fullPath).toBe(deepLink)
    expect(`${window.location.pathname}${window.location.search}`).toBe(deepLink)

    const catchallPath = `${routePrefix}/not-a-native-route/42`
    await router.push(catchallPath)
    expect(router.currentRoute.value.matched.at(-1)?.path).toBe(`${routePrefix}/:pathMatch(.*)*`)
    expect(window.location.pathname).toBe(catchallPath)
  })

  it('redirects the development Portal context landing to the full GateX dashboard URL', async () => {
    window.history.replaceState({}, '', development.portal.contextPath)
    const router = createPortalRouter(config, true)

    await router.push(development.portal.contextPath)

    expect(router.currentRoute.value.path).toBe(`${devGatexPrefix}/dashboard`)
    expect(window.location.pathname).toBe(`${devGatexPrefix}/dashboard`)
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
    const portalRoutes = createPortalRoutes(config, false)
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
    const push = vi.spyOn(router, 'push').mockResolvedValue(undefined)
    await props.navigate?.('/app/gatex/dashboard')
    expect(push).toHaveBeenCalledWith('/app/gatex/dashboard')
    // AIStack's own paths carry no prefix.
    await props.navigate?.('/admin/models/42/metrics?tab=gpu')
    expect(push).toHaveBeenLastCalledWith('/app/aistack/admin/models/42/metrics?tab=gpu')
    await props.navigate?.('/app/aistack/admin/models')
    expect(push).toHaveBeenLastCalledWith('/app/aistack/admin/models')
    await props.navigate?.('?page=2')
    expect(push).toHaveBeenLastCalledWith('?page=2')
    push.mockRestore()
  })

  it('uses the configured AIStack development route prefix for the catchall and host navigation', async () => {
    const portalRoutes = createPortalRoutes(config, true)
    const router = createPortalRouter(config, true)
    const match = portalRoutes.find((route) => route.path === `${devAistackPrefix}/:pathMatch(.*)*`)
    expect(match).toBeDefined()
    expect(portalRoutes.some((route) => route.path.startsWith('/app/aistack'))).toBe(false)

    const props = match?.props as { navigate?: (path: string) => unknown }
    const push = vi.spyOn(router, 'push').mockResolvedValue(undefined)
    await props.navigate?.('/admin/models/42/metrics')
    expect(push).toHaveBeenLastCalledWith(`${devAistackPrefix}/admin/models/42/metrics`)
    // Already-prefixed paths (either app's) pass through, so navigation never doubles a prefix.
    await props.navigate?.(`${devAistackPrefix}/admin/models`)
    expect(push).toHaveBeenLastCalledWith(`${devAistackPrefix}/admin/models`)
    await props.navigate?.(`${devGatexPrefix}/dashboard`)
    expect(push).toHaveBeenLastCalledWith(`${devGatexPrefix}/dashboard`)
    push.mockRestore()

    await router.push(`${devAistackPrefix}/admin/models/42/metrics`)
    expect(router.currentRoute.value.path).toBe(`${devAistackPrefix}/admin/models/42/metrics`)
    expect(window.location.pathname).toBe(`${devAistackPrefix}/admin/models/42/metrics`)
  })

  it('gives the menu’s AIStack pages their own title, also the one opened before the menu was read', async () => {
    // The menu arrives while the first navigation is under way.
    const router = createPortalRouter(config, false)
    const opened = router.push('/app/aistack/admin/gpu-instances?page=2')
    const applied = applyMenuRoutes(toMenuItems(menuAnswer('platform_admin')))
    await Promise.all([opened, applied])
    expect(document.title).toBe('GPU 实例 · AIStack')
    expect(router.currentRoute.value.fullPath).toBe('/app/aistack/admin/gpu-instances?page=2')
    expect(router.resolve('/app/aistack/admin/models/benchmark').meta.titleKey).toBe('aistack-benchmark-tasks')
    expect(router.resolve('/app/aistack/admin/models/benchmark').meta.title).toBe('压测任务')

    // The next identity's menu has none of them.
    await applyMenuRoutes(toMenuItems(menuAnswer('team_member')))
    expect(router.resolve('/app/aistack/admin/models/benchmark').meta.titleKey).toBe('nav.aistackAdmin')
  })

  it('uses resolved menu labels for AIStack document titles and updates them on a locale change', async () => {
    const router = createPortalRouter(config, false)
    await router.push('/app/aistack/admin/models')
    await applyMenuRoutes([{ key: 'models', labelKey: 'nav.notFound', label: '模型部署', icon: 'serverNode', to: '/app/aistack/admin/models' }])
    expect(document.title).toBe('模型部署 · AIStack')
    expect(router.currentRoute.value.meta.title).toBe('模型部署')

    await applyMenuRoutes([{ key: 'models', labelKey: 'nav.notFound', label: 'Model deployments', icon: 'serverNode', to: '/app/aistack/admin/models' }])
    expect(document.title).toBe('Model deployments · AIStack')
  })

  it('applies the menu’s AIStack leaf routes under the configured development prefix', async () => {
    const router = createPortalRouter(config, true)
    // Starting a navigation also starts the router, as the app does on load.
    const opened = router.push(`${devAistackPrefix}/admin/gpu-instances`)
    // The backend has already rewritten the /app/aistack/* destinations onto the derived prefix.
    const applied = applyMenuRoutes(derivedMenu(toMenuItems(menuAnswer('platform_admin'))))
    await Promise.all([opened, applied])
    expect(router.resolve(`${devAistackPrefix}/admin/models/benchmark`).meta.titleKey).toBe('aistack-benchmark-tasks')
    expect(router.resolve(`${devAistackPrefix}/admin/models/benchmark`).meta.title).toBe('压测任务')
    expect(router.resolve(`${devAistackPrefix}/admin/gpu-instances`).meta.titleKey).toBe('aistack-admin-gpu-instances')
    expect(router.resolve(`${devAistackPrefix}/admin/gpu-instances`).meta.title).toBe('GPU 实例')
  })
})
