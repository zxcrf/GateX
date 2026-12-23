// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ConfigEnv, UserConfig } from 'vite'
import viteConfig from '../../vite.config'
import gatexClassicConfig from '../../vite.gatex-classic.config'
import gatexMicroConfig from '../../vite.gatex-micro.config'

function resolveConfig(command: 'serve' | 'build' = 'serve'): UserConfig {
  const createConfig = viteConfig as (env: ConfigEnv) => UserConfig
  return createConfig({ mode: 'test', command })
}

function resolveMicroConfig(): UserConfig {
  const createConfig = gatexMicroConfig as (env: ConfigEnv) => UserConfig
  return createConfig({ mode: 'test', command: 'build' })
}

afterEach(() => vi.unstubAllEnvs())

describe('Portal development base and proxies', () => {
  beforeEach(() => {
    // env 驱动派生：与 portal.config.json 里 JSON 值无关，测试对固定派生前缀断言。
    vi.stubEnv('PORTAL_CONTEXT_PATH', '/portal')
    vi.stubEnv('GATEX_CONTEXT_PATH', '/gatex')
    vi.stubEnv('AISTACK_CONTEXT_PATH', '/aistack')
  })

  it('uses the development context as the dev base and keeps the production placeholder on build', () => {
    expect(resolveConfig('serve').base).toBe('/portal/')
    expect(resolveConfig('build').base).toBe('/__GATEX_BASE__/')
  })

  it('orders each micro API before its assets and keeps the legacy proxies', () => {
    vi.stubEnv('VITE_DEV_PROXY_TARGET', '')
    vi.stubEnv('VITE_AISTACK_PROXY_TARGET', '')
    vi.stubEnv('VITE_GATEX_MICRO_PREVIEW_PORT', '')
    const proxy = resolveConfig().server?.proxy as Record<string, { target: string; changeOrigin: boolean; rewrite?: unknown }>

    expect(Object.keys(proxy).slice(0, 4)).toEqual([
      '/portal/gatex/api/v1',
      '/portal/gatex/',
      '/portal/aistack/api/v1',
      '/portal/aistack/'
    ])
    expect(proxy['/portal/gatex/api/v1']).toMatchObject({
      target: 'http://localhost:8080',
      changeOrigin: true
    })
    expect(proxy['/portal/gatex/']).toMatchObject({
      target: 'http://localhost:3012',
      changeOrigin: true
    })
    expect(proxy['/portal/gatex/']).not.toHaveProperty('ws')
    expect(proxy['/portal/gatex/']?.rewrite).toBeUndefined()
    expect(proxy['/portal/aistack/api/v1']).toMatchObject({
      target: 'https://aistack.token-go.click',
      changeOrigin: true
    })
    expect(proxy['/portal/aistack/']).toMatchObject({
      target: 'http://localhost:3002',
      changeOrigin: true
    })
    expect(proxy['/token/api/']).toEqual({ target: 'https://aistack.token-go.click', changeOrigin: true })
    expect(proxy['/api']).toEqual({ target: 'http://localhost:8080', changeOrigin: true })
  })

  it('strips only the GateX route prefix for the backend', () => {
    const proxy = resolveConfig().server?.proxy as Record<string, { rewrite?: (path: string) => string }>
    const rewrite = proxy['/portal/gatex/api/v1']!.rewrite!
    expect(rewrite('/portal/gatex/api/v1/gatex/auth/login-options')).toBe('/api/v1/gatex/auth/login-options')
    expect(rewrite('/portal/gatex/api/v1/team/42/limits?page=1')).toBe('/api/v1/team/42/limits?page=1')
  })

  it('rewrites AIStack integration API and micro paths to their existing upstreams', () => {
    const proxy = resolveConfig().server?.proxy as Record<string, { rewrite?: (path: string) => string }>
    const apiRewrite = proxy['/portal/aistack/api/v1']!.rewrite!
    const microRewrite = proxy['/portal/aistack/']!.rewrite!

    expect(apiRewrite('/portal/aistack/api/v1/users/me')).toBe('/token/api/v1/users/me')
    expect(apiRewrite('/portal/aistack/api/v1/config/public?x=1')).toBe('/token/api/v1/config/public?x=1')
    expect(microRewrite('/portal/aistack/micro.html')).toBe('/app/aistack/micro.html')
    expect(microRewrite('/portal/aistack/aistack-micro.js')).toBe('/app/aistack/aistack-micro.js')
    expect(microRewrite('/portal/aistack/assets/chart.svg')).toBe('/app/aistack/assets/chart.svg')
  })

  it('uses the configured backend and micro preview targets', () => {
    vi.stubEnv('VITE_DEV_PROXY_TARGET', 'http://gatex.internal:9090')
    vi.stubEnv('VITE_GATEX_MICRO_PREVIEW_PORT', '3022')
    const proxy = resolveConfig().server?.proxy as Record<string, { target: string }>

    expect(proxy['/portal/gatex/api/v1']?.target).toBe('http://gatex.internal:9090')
    expect(proxy['/portal/gatex/']?.target).toBe('http://localhost:3022')
  })
})

describe('GateX micro UMD build', () => {
  it('defines process.env.NODE_ENV for classic browser scripts', () => {
    expect(resolveMicroConfig().define).toMatchObject({ 'process.env.NODE_ENV': '"production"' })
  })
})

describe('GateX production classic UMD build', () => {
  it('builds Portal only in vite.config.ts with Chrome 109 / Firefox 115 targets', () => {
    const build = resolveConfig('build').build
    expect(build?.target).toEqual(expect.arrayContaining(['chrome109', 'firefox115']))
    const input = build?.rollupOptions?.input as Record<string, string>
    expect(Object.keys(input)).toEqual(['portal'])
  })

  it('emits Classic UMD with placeholder base, immutable asset naming, and non-destructive output', () => {
    expect(gatexClassicConfig.base).toBe('/__GATEX_BASE__/')
    expect(gatexClassicConfig.define).toMatchObject({
      __GATEX_MOCK__: 'false',
      'process.env.NODE_ENV': '"production"'
    })
    const build = gatexClassicConfig.build
    expect(build?.emptyOutDir).toBe(false)
    expect(build?.copyPublicDir).toBe(false)
    expect(build?.target).toEqual(expect.arrayContaining(['chrome109', 'firefox115']))
    expect(build?.lib).toMatchObject({
      formats: ['umd'],
      name: 'gatex'
    })
    const output = build?.rollupOptions?.output
    expect(Array.isArray(output)).toBe(false)
    expect(output).toMatchObject({
      entryFileNames: 'assets/main-[hash].js',
      assetFileNames: 'assets/[name]-[hash][extname]'
    })
  })
})
