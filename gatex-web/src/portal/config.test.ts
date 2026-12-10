import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defaultPortalConfig, getPortalConfig, loadPortalConfig, type PortalConfig } from './config'

const runtimeConfig: PortalConfig = {
  portal: { title: '生产门户', favicon: '/custom-favicon.png' },
  apps: {
    gatex: {
      label: 'GateX',
      devEntry: '/',
      prodEntry: '/gatex/',
      routePrefix: '/app/gatex',
      apiPrefix: '/api',
      contextPath: '/gatex'
    },
    aistack: {
      label: 'AIStack',
      devEntry: '/dev',
      prodEntry: '/remotes/aistack/',
      routePrefix: '/app/aistack',
      apiPrefix: '/token/api',
      basePath: '/token',
      remotePath: '/remotes/aistack'
    }
  }
}

beforeEach(() => {
  delete (window as unknown as Record<string, unknown>).__PORTAL_CONFIG__
})

afterEach(() => {
  vi.unstubAllGlobals()
  delete (window as unknown as Record<string, unknown>).__PORTAL_CONFIG__
})

describe('portal runtime config', () => {
  it('loads and caches the runtime portal.config.json', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => runtimeConfig }))

    const loaded = await loadPortalConfig()

    expect(loaded).toEqual(runtimeConfig)
    expect(getPortalConfig()).toEqual(runtimeConfig)
  })

  it('falls back to defaults when the config is unavailable', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false }))

    const loaded = await loadPortalConfig()

    expect(loaded).toEqual(defaultPortalConfig)
    expect(getPortalConfig()).toEqual(defaultPortalConfig)
  })
})
