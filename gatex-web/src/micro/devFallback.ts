import { classifyDevRequest, type DevelopmentRouting } from './devProxy'
import { joinPortalPath } from '../portal/path'

export function portalDevFallback(url?: string, development?: DevelopmentRouting, accept = ''): string | undefined {
  if (!url) return undefined
  const path = url.split(/[?#]/)[0]
  // /app legacy stays in both modes; /portal legacy is only the pre-development alias and must not
  // swallow module/resource URLs under the dev base (e.g. /portal/@vite/client) — dev relies on classify.
  const legacy =
    path === '/app' || path.startsWith('/app/') ||
    (!development && (path === '/portal' || path.startsWith('/portal/')))
  if (development && classifyDevRequest(development, url, accept) === 'portal-page') {
    return joinPortalPath(development.contextPath, '/portal/index.html')
  }
  return legacy ? '/portal/index.html' : undefined
}
