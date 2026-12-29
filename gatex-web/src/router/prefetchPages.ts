/**
 * The lazy loaders of a route tree. `component` is a loader function for lazy routes; anything
 * else (an eagerly imported component, a redirect record) is skipped.
 */
export interface LazyRoute {
  path: string
  component?: unknown
  children?: LazyRoute[]
}

/**
 * The pages most people reach — the console rows and the platform admin pages. Their chunks are
 * warmed in idle time so a slow network does not hold up a click.
 */
export const PREFETCH_PATHS = [
  '/dashboard',
  '/keys',
  '/usage',
  '/billing',
  '/platform/qos-queues',
  '/platform/routing-policies',
  '/platform/models',
  '/platform/providers',
  '/platform/users',
  '/platform/audit',
  '/platform/system',
  '/platform/jobs',
  '/playground',
  '/catalog',
  '/team/teams'
]

const IDLE_TIMEOUT_MS = 2000

function joinPath(parent: string, path: string): string {
  if (path.startsWith('/')) return path
  if (!parent) return `/${path}`
  return `${parent}/${path}`.replace(/\/{2,}/g, '/')
}

function underAnyPrefix(fullPath: string, prefixes: string[]): boolean {
  return prefixes.some((prefix) => fullPath === prefix || fullPath.startsWith(`${prefix}/`))
}

/** Pure: collects the lazy loader functions of the routes under `pathPrefixes`, recursing into children. */
export function collectLazyComponents(routes: LazyRoute[], pathPrefixes: string[]): Array<() => Promise<unknown>> {
  const collect = (route: LazyRoute, parentPath: string): Array<() => Promise<unknown>> => {
    const fullPath = joinPath(parentPath, route.path)
    const own =
      typeof route.component === 'function' && underAnyPrefix(fullPath, pathPrefixes)
        ? [route.component as () => Promise<unknown>]
        : []
    const fromChildren = (route.children ?? []).flatMap((child) => collect(child, fullPath))
    return [...own, ...fromChildren]
  }
  return routes.flatMap((route) => collect(route, ''))
}

interface IdleCallbackWindow {
  requestIdleCallback?: (task: () => void, options: { timeout: number }) => void
}

/** requestIdleCallback with a 2s deadline; plain setTimeout where the browser lacks it. */
function scheduleIdle(task: () => void): void {
  const requestIdle = (window as IdleCallbackWindow).requestIdleCallback
  if (typeof requestIdle === 'function') {
    requestIdle(task, { timeout: IDLE_TIMEOUT_MS })
  } else {
    setTimeout(task, 0)
  }
}

/**
 * Idle-warm the common page chunks. Skipped entirely under test so the suite does not pull the view
 * modules in; each import failure is swallowed (a later click retries on its own).
 */
export function prefetchRoutes(routes: LazyRoute[], pathPrefixes: string[]): void {
  if (import.meta.env.MODE === 'test') return
  for (const loader of collectLazyComponents(routes, pathPrefixes)) {
    scheduleIdle(() => {
      Promise.resolve(loader()).catch(() => {})
    })
  }
}
