import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { routes as gatexRoutes } from '@/router/routes'
import { i18n } from '@/i18n'
import { gatexPortalPath, portalMenu } from './menu'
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

const aistackLeaves = collectLeafMenuItems(portalMenu).filter((item) =>
  String(item.to).startsWith('/app/aistack/')
)

const aistackPortalRoutes: RouteRecordRaw[] = aistackLeaves.map((item) => ({
  path: String(item.to),
  component: microAppHost,
  props: { app: 'aistack', navigate: (path: string) => router.push(path) },
  meta: {
    titleKey: item.labelKey,
    app: 'aistack',
    ...(item.roles ? { roles: item.roles } : {}),
    layout: 'app'
  }
}))

export const portalRoutes: RouteRecordRaw[] = [
  { path: '/', redirect: '/app/gatex/dashboard' },
  { path: '/portal', redirect: '/app/gatex/dashboard' },
  ...integratedGatexRoutes,
  { path: '/app/gatex/:pathMatch(.*)*', component: microAppHost, meta: { titleKey: 'nav.dashboard', app: 'gatex' } },
  ...aistackPortalRoutes,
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

router.afterEach((to) => {
  document.title = to.meta.titleKey ? `${i18n.global.t(to.meta.titleKey)} · AIStack` : 'AIStack'
})
