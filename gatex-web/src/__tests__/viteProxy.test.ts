// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ConfigEnv, UserConfig } from 'vite'
import viteConfig from '../../vite.config'

function resolveConfig(): UserConfig {
  const createConfig = viteConfig as (env: ConfigEnv) => UserConfig
  return createConfig({ mode: 'test', command: 'serve' })
}

afterEach(() => vi.unstubAllEnvs())

describe('Portal development proxies', () => {
  it('proxies AIStack without stripping /token and preserves the GateX /api proxy', () => {
    vi.stubEnv('VITE_AISTACK_PROXY_TARGET', '')
    vi.stubEnv('VITE_DEV_PROXY_TARGET', '')
    const proxy = resolveConfig().server?.proxy as Record<string, { target: string; changeOrigin: boolean; rewrite?: unknown }>

    expect(proxy['/token/api/']).toEqual({
      target: 'https://aistack.token-go.click',
      changeOrigin: true
    })
    expect(proxy['/token/api/']?.rewrite).toBeUndefined()
    expect(proxy['/api']).toEqual({ target: 'http://localhost:8080', changeOrigin: true })
  })

  it('uses the configured AIStack proxy target', () => {
    vi.stubEnv('VITE_AISTACK_PROXY_TARGET', 'http://aistack.internal:8080')
    const proxy = resolveConfig().server?.proxy as Record<string, { target: string }>
    expect(proxy['/token/api/']?.target).toBe('http://aistack.internal:8080')
  })
})
