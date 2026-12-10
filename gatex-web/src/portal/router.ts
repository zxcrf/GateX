import { createRouter, createWebHistory, type RouteRecordRaw, type Router } from 'vue-router'
import { routes as gatexRoutes } from '@/router/routes'
import { i18n } from '@/i18n'
import { createPortalMenu, gatexPortalPath } from './menu'
import { getDevelopmentPortalConfig, type PortalConfig } from './config'
import type { MenuItem } from '@/navigation/menu'

const microAppHost = () => import('@/micro/MicroAppHost.vue')

function mapGatexRoute(route: RouteRecordRaw, routePrefix: string): RouteRecordRaw[] {
  const children = route.children?.flatMap((child) => mapGatexRoute(child, routePrefix))
  if (!route.component) return children ?? []
  return [{
    ...route,
    path: gatexPortalPath(route.path, routePrefix),
    component: microAppHost,
    meta: { ...route.meta, app: 'gatex' },
    ...(children ? { children } : {})
  }]
}

function collectLeafMenuItems(items: MenuItem[]): MenuItem[] {
  return items.flatMap((item) => (item.children ? collectLeafMenuItems(item.children) : [item]))
}

export function createPortalRoutes(
  config: PortalConfig,
  navigate: (path: string) => unknown,
  dev = import.meta.env.DEV
): RouteRecordRaw[] {
  const development = dev ? getDevelopmentPortalConfig(config) : undefined
  const routePrefix = development
    ? development.apps.gatex.routePrefix
    : config.apps.gatex.routePrefix
  const aistackRoutePrefix = development
    ? development.apps.aistack.routePrefix
    : config.apps.aistack.routePrefix
  const integratedGatexRoutes = gatexRoutes
    .filter((route) => !route.path.startsWith('/_'))
    .flatMap((route) => mapGatexRoute(route, routePrefix))
  const menu = createPortalMenu(config, dev)
  const aistackLeaves = collectLeafMenuItems(menu).filter((item) =>
    String(item.to).startsWith(`${aistackRoutePrefix}/`)
  )
  const aistackPortalRoutes: RouteRecordRaw[] = aistackLeaves.map((item) => ({
    path: String(item.to),
    component: microAppHost,
    props: { app: 'aistack', navigate },
    meta: {
      titleKey: item.labelKey,
      app: 'aistack',
      ...(item.roles ? { roles: item.roles } : {}),
      layout: 'app'
    }
  }))

  const landingPaths = [...new Set([
    '/',
    '/portal',
    ...(development ? [development.portal.contextPath] : [])
  ])]
  const landingRoutes: RouteRecordRaw[] = landingPaths.map((path) => ({
    path,
    redirect: `${routePrefix}/dashboard`
  }))

  return [
    ...landingRoutes,
    ...integratedGatexRoutes,
    { path: `${routePrefix}/:pathMatch(.*)*`, component: microAppHost, meta: { titleKey: 'nav.dashboard', app: 'gatex' } },
    ...aistackPortalRoutes,
    {
      path: `${aistackRoutePrefix}/:pathMatch(.*)*`,
      component: microAppHost,
      props: { app: 'aistack', navigate },
      meta: { titleKey: 'nav.aistackAdmin', app: 'aistack', roles: ['platform_admin'], layout: 'app' }
    }
  ]
}

export function createPortalRouter(config: PortalConfig, dev = import.meta.env.DEV): Router {
  let router: Router
  const routes = createPortalRoutes(config, (path) => router.push(path), dev)
  router = createRouter({
    history: createWebHistory(),
    routes
  })

  router.afterEach((to) => {
    document.title = to.meta.titleKey ? `${i18n.global.t(to.meta.titleKey)} · AIStack` : 'AIStack'
  })
  return router
}
