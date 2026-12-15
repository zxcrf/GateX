export function isPortalPath(value: unknown): value is string {
  if (typeof value !== 'string' || !value.startsWith('/')) return false
  if (value !== '/' && value.endsWith('/')) return false
  if (value.includes('//') || /[\\\s?#]/.test(value)) return false
  return !value.split('/').some((segment) => segment === '.' || segment === '..')
}

export function joinPortalPath(base: string, path: string): string {
  if (!isPortalPath(base) || !isPortalPath(path)) throw new Error('Invalid Portal path')
  if (base === '/') return path
  if (path === '/') return base
  return `${base}${path}`
}
