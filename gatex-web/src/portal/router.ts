import { createRouter, createWebHistory, type RouteRecordRaw, type Router } from 'vue-router'
import { routes as gatexRoutes } from '@/router/routes'
import { i18n } from '@/i18n'
import { gatexPortalPath } from './menu'
import { defaultPortalConfig, getDevelopmentPortalConfig, type PortalConfig } from './config'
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

// The running Portal's router and route prefixes: the factories set them from the loaded config, and
// navigateFromAIStack / applyMenuRoutes use the same values the routes were built with.
let router: Router | undefined
let gatexPrefix = defaultPortalConfig.apps.gatex.routePrefix
let aistackPrefix = defaultPortalConfig.apps.aistack.routePrefix

/**
 * AIStack navigates with its own paths (/admin/models/7/metrics): they live under the configured AIStack
 * route prefix here. Without the prefix nothing matches and the whole Portal goes blank; prefixed paths
 * (either app's, including the configured prefixes) pass through.
 */
function navigateFromAIStack(path: string): unknown {
  const prefixed = [gatexPrefix, aistackPrefix].some((p) => path === p || path.startsWith(`${p}/`))
  return router!.push(path.startsWith('/') && !prefixed ? `${aistackPrefix}${path}` : path)
}

const aistackProps = { app: 'aistack', navigate: navigateFromAIStack }

export function createPortalRoutes(config: PortalConfig, dev = import.meta.env.DEV): RouteRecordRaw[] {
  const development = dev ? getDevelopmentPortalConfig(config) : undefined
  const routePrefix = development ? development.apps.gatex.routePrefix : (config.apps.gatex.routePrefix ?? defaultPortalConfig.apps.gatex.routePrefix!)
  const aistackRoutePrefix = development ? development.apps.aistack.routePrefix : (config.apps.aistack.routePrefix ?? defaultPortalConfig.apps.aistack.routePrefix!)
  gatexPrefix = routePrefix
  aistackPrefix = aistackRoutePrefix

  const integratedGatexRoutes = gatexRoutes
    .filter((route) => !route.path.startsWith('/_'))
    .flatMap((route) => mapGatexRoute(route, routePrefix))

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
    // AIStack's pages: the menu's get a route of their own for the title (applyMenuRoutes), the rest land here.
    {
      path: `${aistackRoutePrefix}/:pathMatch(.*)*`,
      component: microAppHost,
      props: aistackProps,
      meta: { titleKey: 'nav.aistackAdmin', app: 'aistack', roles: ['platform_admin'], layout: 'app' }
    }
  ]
}

export function createPortalRouter(config: PortalConfig, dev = import.meta.env.DEV): Router {
  const routes = createPortalRoutes(config, dev)
  const created = createRouter({
    history: createWebHistory(),
    routes
  })
  router = created
  created.afterEach((to) => {
    const title = to.meta.title ?? (to.meta.titleKey ? i18n.global.t(to.meta.titleKey) : '')
    document.title = title ? `${title} · AIStack` : 'AIStack'
  })
  return created
}

let removeMenuRoutes: Array<() => void> = []

/** Routes for the AIStack pages of the menu just read, replacing the previous menu's. */
export async function applyMenuRoutes(items: MenuItem[]): Promise<void> {
  removeMenuRoutes.forEach((remove) => remove())
  removeMenuRoutes = collectLeafMenuItems(items)
    .filter((item) => String(item.to).startsWith(`${aistackPrefix}/`))
    .map((item) =>
      router!.addRoute({
        path: String(item.to),
        component: microAppHost,
        props: aistackProps,
        meta: { titleKey: item.labelKey, title: item.label, app: 'aistack', layout: 'app' }
      })
    )
  // A page opened before the menu was read is on the catch-all: resolve it again for its title. The first navigation
  // may still be under way (it resolved its route before these were added).
  await router!.isReady()
  const { path, query, hash } = router!.currentRoute.value
  if (path.startsWith(`${aistackPrefix}/`)) await router!.replace({ path, query, hash, force: true })
}
