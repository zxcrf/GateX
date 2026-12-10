export function portalDevFallback(url?: string): string | undefined {
  const path = (url ?? '').split(/[?#]/)[0]
  if (path === '/app' || path.startsWith('/app/') || path === '/portal' || path.startsWith('/portal/')) {
    return '/portal/index.html'
  }
  return undefined
}
