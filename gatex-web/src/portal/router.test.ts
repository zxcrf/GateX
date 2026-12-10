import { describe, expect, it, vi } from 'vitest'
import { routes as gatexRoutes } from '@/router/routes'
import { menuAnswer } from './__tests__/menuFixture'
import { applyMenuRoutes, portalRoutes, router } from './router'
import { toMenuItems } from './menu'

describe('Portal GateX routes', () => {
  it('registers every public GateX component route with its original metadata', () => {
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
    for (const name of ['login', 'select-team', 'profile']) {
      expect(portalRoutes.some((route) => route.name === name)).toBe(true)
    }
  })

  it('marks GateX micro routes so Portal can key their host by application', () => {
    const match = portalRoutes.find((route) => route.path === '/app/gatex/dashboard')
    expect(match?.meta).toMatchObject({ app: 'gatex' })
  })
})

describe('Portal AIStack routes', () => {
  it('uses one MicroAppHost catchall for deep links with Portal metadata and host navigation', async () => {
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

  it('gives the menu’s AIStack pages their own title, also the one opened before the menu was read', async () => {
    // The menu arrives while the first navigation is under way.
    const opened = router.push('/app/aistack/admin/gpu-instances?page=2')
    const applied = applyMenuRoutes(toMenuItems(menuAnswer('platform_admin')))
    await Promise.all([opened, applied])
    expect(document.title).toBe('GPU 实例 · AIStack')
    expect(router.currentRoute.value.fullPath).toBe('/app/aistack/admin/gpu-instances?page=2')
    expect(router.resolve('/app/aistack/admin/models/benchmark').meta.titleKey).toBe('nav.aistackBenchmarkTasks')

    // The next identity's menu has none of them.
    await applyMenuRoutes(toMenuItems(menuAnswer('team_member')))
    expect(router.resolve('/app/aistack/admin/models/benchmark').meta.titleKey).toBe('nav.aistackAdmin')
  })
})
