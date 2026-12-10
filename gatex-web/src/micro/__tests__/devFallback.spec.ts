import { describe, expect, it } from 'vitest'
import { portalDevFallback } from '../devFallback'

describe('portalDevFallback', () => {
  it.each([
    '/app/gatex/keys',
    '/app/gatex/dashboard?from=menu',
    '/portal/',
    '/portal'
  ])('serves the portal HTML for %s', (url) => {
    expect(portalDevFallback(url)).toBe('/portal/index.html')
  })

  it.each([
    '/',
    '/api/v1/gatex/auth/login-options',
    '/assets/portal.js',
    '/application/not-portal',
    undefined
  ])('leaves non-portal request %s unchanged', (url) => {
    expect(portalDevFallback(url)).toBeUndefined()
  })
})
