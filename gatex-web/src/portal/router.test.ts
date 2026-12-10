import { describe, expect, it, vi } from 'vitest'
import { routes as gatexRoutes } from '@/router/routes'
import type { MenuItem } from '@/navigation/menu'
import { portalRoutes, router } from './router'
import { portalMenu } from './menu'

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
    push.mockRestore()
  })

  it('registers every AIStack menu leaf with its own header title', () => {
    const leaves: MenuItem[] = portalMenu.flatMap((group) => group.children ?? [group])
    for (const leaf of leaves.filter((item) => String(item.to).startsWith('/app/aistack/'))) {
      const match = portalRoutes.find((route) => route.path === String(leaf.to))
      expect(match, String(leaf.to)).toBeDefined()
      expect(match?.meta?.titleKey).toBe(leaf.labelKey)
    }
  })

  it('updates the document title on direct AIStack navigation', async () => {
    await router.push('/app/aistack/admin/gpu-instances')

    expect(document.title).toBe('GPU 实例 · AIStack')
  })
})
