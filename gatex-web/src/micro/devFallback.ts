import { classifyDevRequest, type DevelopmentRouting } from './devProxy'
import { joinPortalPath } from '../portal/path'

export function portalDevFallback(url?: string, development?: DevelopmentRouting, accept = ''): string | undefined {
  if (!url) return undefined
  const path = url.split(/[?#]/)[0]
  // The /app and /portal aliases are pre-development production fallbacks. With a dev config the
  // Portal base is config-driven and classify must own every request, otherwise the dev base itself
  // (e.g. /app/@vite/client, /app/src/*, /app/gatex/api/*) gets swallowed by the legacy branch.
  const legacy = !development && (
    path === '/app' || path.startsWith('/app/') ||
    path === '/portal' || path.startsWith('/portal/')
  )
  if (development && classifyDevRequest(development, url, accept) === 'portal-page') {
    return joinPortalPath(development.contextPath, '/portal/index.html')
  }
  return legacy ? '/portal/index.html' : undefined
}
