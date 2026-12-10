import { describe, expect, it } from 'vitest'
import { isPortalPath, joinPortalPath } from './path'

describe('Portal path helpers', () => {
  it.each([
    '/',
    '/micro.html',
    '/dev-shell/nested/workspace/gx-dev',
    '/gateway/gx-dev/api/v7'
  ])('accepts the same-origin absolute path %s', (path) => {
    expect(isPortalPath(path)).toBe(true)
  })

  it.each([
    '',
    'relative/micro.html',
    'https://example.invalid/micro.html',
    'http://example.invalid/micro.html',
    '//example.invalid/micro.html',
    '///duplicate',
    '/duplicate//slash',
    '/trailing/',
    '/dot/./segment',
    '/dot/../segment',
    '/back\\slash',
    '/white space',
    '/tab\tpath',
    '/query?x=1',
    '/hash#x',
    null,
    42,
    undefined
  ])('rejects invalid Portal path %s', (path) => {
    expect(isPortalPath(path)).toBe(false)
  })

  it('joins absolute paths without duplicate or trailing slashes', () => {
    expect(joinPortalPath('/dev-shell/nested', '/workspace/gx-dev')).toBe('/dev-shell/nested/workspace/gx-dev')
    expect(joinPortalPath('/dev-shell/nested', '/logo.png')).toBe('/dev-shell/nested/logo.png')
    expect(joinPortalPath('/', '/logo.png')).toBe('/logo.png')
    expect(joinPortalPath('/dev-shell/nested', '/')).toBe('/dev-shell/nested')
  })

  it('rejects invalid join inputs', () => {
    expect(() => joinPortalPath('/dev-shell/', '/logo.png')).toThrow(/Portal path/)
    expect(() => joinPortalPath('/dev-shell', 'logo.png')).toThrow(/Portal path/)
  })
})
