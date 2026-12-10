import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { routes as gatexRoutes } from '@/router/routes'
import { i18n } from '@/i18n'
import { gatexPortalPath } from './menu'
import type { MenuItem } from '@/navigation/menu'

const microAppHost = () => import('@/micro/MicroAppHost.vue')

function mapGatexRoute(route: RouteRecordRaw): RouteRecordRaw[] {
  const children = route.children?.flatMap(mapGatexRoute)
  if (!route.component) return children ?? []
  return [{
    ...route,
    path: gatexPortalPath(route.path),
    component: microAppHost,
    meta: { ...route.meta, app: 'gatex' },
    ...(children ? { children } : {})
  }]
}

const integratedGatexRoutes = gatexRoutes
  .filter((route) => !route.path.startsWith('/_'))
  .flatMap(mapGatexRoute)

function collectLeafMenuItems(items: MenuItem[]): MenuItem[] {
  return items.flatMap((item) => (item.children ? collectLeafMenuItems(item.children) : [item]))
}

export const portalRoutes: RouteRecordRaw[] = [
  { path: '/', redirect: '/app/gatex/dashboard' },
  { path: '/portal', redirect: '/app/gatex/dashboard' },
  ...integratedGatexRoutes,
  { path: '/app/gatex/:pathMatch(.*)*', component: microAppHost, meta: { titleKey: 'nav.dashboard', app: 'gatex' } },
  // AIStack's pages: the menu's get a route of their own for the title (applyMenuRoutes), the rest land here.
  {
    path: '/app/aistack/:pathMatch(.*)*',
    component: microAppHost,
    props: { app: 'aistack', navigate: (path: string) => router.push(path) },
    meta: { titleKey: 'nav.aistackAdmin', app: 'aistack', roles: ['platform_admin'], layout: 'app' }
  }
]

export const router = createRouter({
  history: createWebHistory(),
  routes: portalRoutes
})

let removeMenuRoutes: Array<() => void> = []

/** Routes for the AIStack pages of the menu just read, replacing the previous menu's. */
export async function applyMenuRoutes(items: MenuItem[]): Promise<void> {
  removeMenuRoutes.forEach((remove) => remove())
  removeMenuRoutes = collectLeafMenuItems(items)
    .filter((item) => String(item.to).startsWith('/app/aistack/'))
    .map((item) =>
      router.addRoute({
        path: String(item.to),
        component: microAppHost,
        props: { app: 'aistack', navigate: (path: string) => router.push(path) },
        meta: { titleKey: item.labelKey, app: 'aistack', layout: 'app' }
      })
    )
  // A page opened before the menu was read is on the catch-all: resolve it again for its title. The first navigation
  // may still be under way (it resolved its route before these were added).
  await router.isReady()
  const { path, query, hash } = router.currentRoute.value
  if (path.startsWith('/app/aistack/')) await router.replace({ path, query, hash, force: true })
}

router.afterEach((to) => {
  document.title = to.meta.titleKey ? `${i18n.global.t(to.meta.titleKey)} · AIStack` : 'AIStack'
})
