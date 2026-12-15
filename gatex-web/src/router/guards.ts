import type { RouteLocationRaw, RouteMeta, Router } from 'vue-router'
import type { Role } from '@/api/types'
import { i18n } from '@/i18n'
import { useSessionStore } from '@/stores/session'
import { isAuthPagePath } from './redirect'

/** Pages a server configuration switch turns on (GET /gatex/team/context); off by default. */
export type RouteFeature = 'higress_import'

export interface AccessState {
  hasGatexSession: boolean
  hasUpstreamToken: boolean
  roles: Role[]
  /** The switched-on features; one not listed is off. */
  features?: Partial<Record<RouteFeature, boolean>>
}

/**
 * `redirect` query for a bounced navigation. A target that is itself /login or /select-team is
 * replaced by its own inner `redirect` (innermost real target), so redirects never nest.
 */
export function redirectQuery(fullPath: string): Record<string, string> {
  let target = fullPath
  for (let i = 0; i < 5 && target; i++) {
    let url: URL
    try {
      url = new URL(target, 'http://redirect-probe.invalid')
    } catch {
      return {}
    }
    if (!isAuthPagePath(url.pathname)) break
    target = url.searchParams.get('redirect') ?? ''
  }
  return target && target !== '/' && !isAuthPagePath(target) ? { redirect: target } : {}
}

/** The 404 page at the address asked for (the address stays as typed). */
function notFound(fullPath: string): RouteLocationRaw {
  const url = new URL(fullPath, 'http://not-found.invalid')
  return { name: 'not-found', params: { pathMatch: url.pathname.slice(1).split('/') }, query: Object.fromEntries(url.searchParams), hash: url.hash }
}

/**
 * Pure access decision. Order: public -> login -> select-team -> roles -> feature. A page whose feature is switched
 * off does not exist, as its endpoints do not: 404, not 403.
 */
export function resolveAccess(meta: Partial<RouteMeta>, fullPath: string, state: AccessState): true | RouteLocationRaw {
  const access = meta.access ?? 'public'
  if (access === 'public') return true
  if (!state.hasGatexSession) return { name: 'login', query: redirectQuery(fullPath) }
  if (access === 'member' && !state.hasUpstreamToken) return { name: 'select-team', query: redirectQuery(fullPath) }
  if (meta.roles && meta.roles.length > 0 && !meta.roles.some((r) => state.roles.includes(r))) {
    return { name: 'forbidden' }
  }
  if (meta.feature && state.features?.[meta.feature] !== true) return notFound(fullPath)
  return true
}

function accessState(): AccessState {
  const session = useSessionStore()
  return {
    hasGatexSession: session.isAuthenticated,
    hasUpstreamToken: session.hasMember,
    roles: session.roles,
    features: { higress_import: session.higressImport }
  }
}

/** Re-evaluate the CURRENT route after the session changed in place (role/identity update). */
export function recheckCurrentRoute(router: Router): void {
  const route = router.currentRoute.value
  const result = resolveAccess(route.meta, route.fullPath, accessState())
  if (result !== true) void router.replace(result)
}

export function installGuards(router: Router): void {
  router.beforeEach((to) => {
    const session = useSessionStore()
    session.restore()
    // The stored team context may predate the switch being turned on: ask the server once before turning a
    // platform administrator away from a switched-off page (a refresh that fails keeps what is stored).
    const feature = to.meta.feature
    if (feature && session.isPlatformAdmin && accessState().features?.[feature] !== true) {
      return session.refreshTeamContext().then(() => resolveAccess(to.meta, to.fullPath, accessState()))
    }
    return resolveAccess(to.meta, to.fullPath, accessState())
  })
  router.afterEach((to) => {
    document.title = to.meta.titleKey ? `${i18n.global.t(to.meta.titleKey)} · AIStack` : 'AIStack'
  })
}
