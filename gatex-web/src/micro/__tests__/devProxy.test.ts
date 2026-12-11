// @vitest-environment node
import { describe, expect, it } from 'vitest'
import {
  aistackDevProxyRules,
  classifyDevRequest,
  deriveDevelopmentConfig,
  developmentOverridesFromEnv,
  gatexDevProxyRules,
  type DevelopmentRouting
} from '../devProxy'
import type { PortalDevelopmentConfig } from '../../portal/config'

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

describe('classifyDevRequest', () => {
  it('routes the GateX API to the backend without inventing a fixed /api segment', () => {
    expect(classifyDevRequest(development, '/qa/shell/work/gx/api/v1/gatex/auth/login-options')).toBe('api')
    expect(classifyDevRequest(development, '/qa/shell/work/gx/api/v1/team/42/limits?page=1')).toBe('api')
    expect(classifyDevRequest(development, development.apiBaseURL)).toBe('api')
  })

  it('routes GateX micro.html and UMD assets to the micro server', () => {
    expect(classifyDevRequest(development, '/qa/shell/work/gx/micro.html', 'text/html')).toBe('micro')
    expect(classifyDevRequest(development, '/qa/shell/work/gx/qa-gx.js', '*/*')).toBe('micro')
    expect(classifyDevRequest(development, '/qa/shell/work/gx/style.css', 'text/html')).toBe('micro')
    expect(classifyDevRequest(development, '/qa/shell/work/gx/assets/logo.123.png', '*/*')).toBe('micro')
  })

  it('routes AIStack micro.html and UMD assets independently of GateX', () => {
    expect(classifyDevRequest(development, '/qa/shell/ai/micro.html', 'text/html')).toBe('micro')
    expect(classifyDevRequest(development, '/qa/shell/ai/qa-ai.js', '*/*')).toBe('micro')
    expect(classifyDevRequest(development, '/qa/shell/ai/token-ops.css', 'text/html')).toBe('micro')
    expect(classifyDevRequest(development, '/qa/shell/ai/assets/chart.svg', '*/*')).toBe('micro')
  })

  it('routes the AIStack API separately from its micro assets', () => {
    expect(classifyDevRequest(development, '/qa/shell/ai/api/v1/users/me', 'application/json')).toBe('api')
    expect(classifyDevRequest(development, '/qa/shell/ai/api/v1/config/public', '*/*')).toBe('api')
  })

  it('treats extension-less navigation for either app as a Portal page', () => {
    expect(classifyDevRequest(development, '/qa/shell/work/gx/dashboard', 'text/html')).toBe('portal-page')
    expect(classifyDevRequest(development, '/qa/shell/work/gx/dashboard', '*/*')).toBe('portal-page')
    expect(classifyDevRequest(development, '/qa/shell/ai/admin/models', 'text/html')).toBe('portal-page')
    expect(classifyDevRequest(development, '/qa/shell/ai/admin/gpu-instances', '*/*')).toBe('portal-page')
  })

  it('treats the Portal landing under the context path as a Portal page', () => {
    expect(classifyDevRequest(development, '/qa/shell', 'text/html')).toBe('portal-page')
    expect(classifyDevRequest(development, '/qa/shell/', 'text/html')).toBe('portal-page')
  })

  it('leaves host-owned, similar-prefix or unrelated paths untouched', () => {
    expect(classifyDevRequest(development, '/qa/shell/@vite/client')).toBe('none')
    expect(classifyDevRequest(development, '/qa/shell/portal.config.json')).toBe('none')
    expect(classifyDevRequest(development, '/app/aistack/admin/gpu-instances')).toBe('none')
    expect(classifyDevRequest(development, '/qa/shell/work/gx-extra')).toBe('none')
    expect(classifyDevRequest(development, '/qa/shell/ai-extra')).toBe('none')
  })
})

describe('GateX development proxy rules', () => {
  const rules = gatexDevProxyRules(development, 'http://backend.internal:8080', 'http://localhost:3012')

  it('keeps the API rule first and strips only the GateX route prefix', () => {
    expect(Object.keys(rules)).toEqual([development.apiBaseURL, `${development.routePrefix}/`])
    expect(rules[development.apiBaseURL]).toMatchObject({ target: 'http://backend.internal:8080', changeOrigin: true })
    const rewrite = rules[development.apiBaseURL]!.rewrite!
    expect(rewrite('/qa/shell/work/gx/api/v1/gatex/auth/login-options')).toBe('/api/v1/gatex/auth/login-options')
    expect(rewrite('/qa/shell/work/gx/api/v1/team/42/limits?page=1')).toBe('/api/v1/team/42/limits?page=1')
  })

  it('keeps the GateX micro rule unchanged', () => {
    expect(rules[`${development.routePrefix}/`]).toEqual({ target: 'http://localhost:3012', changeOrigin: true })
  })
})

describe('AIStack development proxy rules', () => {
  const rules = aistackDevProxyRules(
    development.aistack!,
    'http://localhost:3999/upstream/ai/micro.html',
    '/standalone-ai',
    'http://ai-backend.internal:8080'
  )

  it('places the API before micro and rewrites integration routePrefix to the standalone basePath', () => {
    expect(Object.keys(rules)).toEqual([development.aistack!.apiBaseURL, `${development.aistack!.routePrefix}/`])
    expect(rules[development.aistack!.apiBaseURL]).toMatchObject({
      target: 'http://ai-backend.internal:8080',
      changeOrigin: true
    })
    const rewrite = rules[development.aistack!.apiBaseURL]!.rewrite!
    expect(rewrite('/qa/shell/ai/api/v1/users/me')).toBe('/standalone-ai/api/v1/users/me')
    expect(rewrite('/qa/shell/ai/api/v1/config/public?x=1')).toBe('/standalone-ai/api/v1/config/public?x=1')
  })

  it('derives the micro origin and base path from the existing devEntry', () => {
    const micro = rules[`${development.aistack!.routePrefix}/`]!
    expect(micro).toMatchObject({ target: 'http://localhost:3999', changeOrigin: true })
    expect(micro.rewrite!('/qa/shell/ai/micro.html')).toBe('/upstream/ai/micro.html')
    expect(micro.rewrite!('/qa/shell/ai/qa-ai.js')).toBe('/upstream/ai/qa-ai.js')
    expect(micro.rewrite!('/qa/shell/ai/assets/chart.svg')).toBe('/upstream/ai/assets/chart.svg')
  })
})

describe('deriveDevelopmentConfig / developmentOverridesFromEnv', () => {
  const baseDevelopment: PortalDevelopmentConfig = {
    portal: { contextPath: '/app' },
    apps: {
      gatex: { name: 'gatex', entry: '/app/gatex/micro.html', routePrefix: '/app/gatex', apiBaseURL: '/app/gatex/api/v1' },
      aistack: { name: 'aistack', entry: '/app/aistack/micro.html', routePrefix: '/app/aistack', apiBaseURL: '/app/aistack/api/v1' }
    }
  }

  it('derives all prefixes from the three path values', () => {
    const overrides = developmentOverridesFromEnv(
      { PORTAL_CONTEXT_PATH: '/portal', GATEX_CONTEXT_PATH: '/gatex', AISTACK_CONTEXT_PATH: '/aistack' },
      baseDevelopment
    )
    const dev = deriveDevelopmentConfig(baseDevelopment, overrides)

    expect(dev.portal.contextPath).toBe('/portal')
    expect(dev.apps.gatex).toEqual({
      name: 'gatex',
      entry: '/portal/gatex/micro.html',
      routePrefix: '/portal/gatex',
      apiBaseURL: '/portal/gatex/api/v1'
    })
    expect(dev.apps.aistack).toEqual({
      name: 'aistack',
      entry: '/portal/aistack/micro.html',
      routePrefix: '/portal/aistack',
      apiBaseURL: '/portal/aistack/api/v1'
    })
  })

  it('keeps JSON-derived segment values when only some envs are set', () => {
    const overrides = developmentOverridesFromEnv({ PORTAL_CONTEXT_PATH: '/portal' }, baseDevelopment)
    expect(overrides).toEqual({ portal: '/portal', gatex: '/gatex', aistack: '/aistack' })
  })

  it('normalizes trailing slashes and empty envs', () => {
    const overrides = developmentOverridesFromEnv(
      { PORTAL_CONTEXT_PATH: '/portal/', GATEX_CONTEXT_PATH: '', AISTACK_CONTEXT_PATH: '/aistack/' },
      baseDevelopment
    )
    expect(overrides.portal).toBe('/portal')
    expect(overrides.aistack).toBe('/aistack')
  })
})
