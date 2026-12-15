import { describe, expect, it } from 'vitest'
import { portalDevFallback } from '../devFallback'
import type { DevelopmentRouting } from '../devProxy'

const development: DevelopmentRouting = {
  contextPath: '/qa/shell',
  routePrefix: '/qa/shell/work/gx',
  apiBaseURL: '/qa/shell/work/gx/api/v1',
  aistack: {
    entry: '/qa/shell/ai/micro.html',
    routePrefix: '/qa/shell/ai',
    apiBaseURL: '/qa/shell/ai/api/v1'
  }
}

describe('portalDevFallback (production default)', () => {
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

describe('portalDevFallback (development config)', () => {
  it.each([
    ['/qa/shell', 'text/html'],
    ['/qa/shell/', 'text/html'],
    ['/qa/shell/work/gx/dashboard', 'text/html'],
    ['/qa/shell/work/gx/dashboard', '*/*'],
    ['/qa/shell/work/gx/team/members/42', 'text/html,application/xhtml+xml'],
    ['/qa/shell/ai/admin/models', 'text/html'],
    ['/qa/shell/ai/admin/gpu-instances', '*/*']
  ])('serves the Portal HTML at the configured context for Portal navigation %s', (url, accept) => {
    expect(portalDevFallback(url, development, accept)).toBe('/qa/shell/portal/index.html')
  })

  it.each([
    ['/qa/shell/work/gx/api/v1/gatex/auth/login-options', 'application/json'],
    ['/qa/shell/work/gx/micro.html', 'text/html'],
    ['/qa/shell/work/gx/qa-gx.js', '*/*'],
    ['/qa/shell/work/gx/style.css', 'text/html'],
    ['/qa/shell/work/gx/assets/logo.123.png', '*/*'],
    ['/qa/shell/work/gx/assets/app.js', 'text/html'],
    ['/qa/shell/work/gx-extra', 'text/html'],
    ['/qa/shell/ai/api/v1/users/me', 'application/json'],
    ['/qa/shell/ai/micro.html', 'text/html'],
    ['/qa/shell/ai/qa-ai.js', '*/*'],
    ['/qa/shell/ai/assets/chart.svg', '*/*']
  ])('never falls back API or UMD micro assets for %s', (url, accept) => {
    expect(portalDevFallback(url, development, accept)).toBeUndefined()
  })

  it('does not fall back legacy /app paths when a development config is present (dev base owns them)', () => {
    expect(portalDevFallback('/app/aistack/admin/gpu-instances', development, 'text/html')).toBeUndefined()
  })

  it('does not swallow dev-base module URLs when the Portal context is /portal', () => {
    const portalDev: DevelopmentRouting = {
      contextPath: '/portal',
      routePrefix: '/portal/gatex',
      apiBaseURL: '/portal/gatex/api/v1',
      aistack: { entry: '/portal/aistack/micro.html', routePrefix: '/portal/aistack', apiBaseURL: '/portal/aistack/api/v1' }
    }

    // 页面导航照常 fallback
    expect(portalDevFallback('/portal/gatex/dashboard', portalDev, 'text/html')).toBe('/portal/portal/index.html')
    // 模块/资源/API 不得被 /portal legacy 分支吞掉
    for (const [url, accept] of [
      ['/portal/@vite/client', '*/*'],
      ['/portal/src/portal/main.ts', '*/*'],
      ['/portal/src/api/http.ts', 'text/html'],
      ['/portal/gatex/api/v1/x', 'application/json'],
      ['/portal/aistack/api/v1/users/me', 'application/json']
    ]) {
      expect(portalDevFallback(url, portalDev, accept)).toBeUndefined()
    }
  })
})
