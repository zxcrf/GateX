import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  defaultPortalConfig,
  getPortalConfig,
  loadPortalConfig,
  parsePortalConfig,
  type PortalConfig,
  type PortalDevelopmentConfig
} from './config'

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

const development: PortalDevelopmentConfig = {
  portal: { contextPath: '/dev-shell' },
  apps: {
    gatex: {
      name: 'qa-gx',
      entry: '/remote-gx/dev.micro.html',
      routePrefix: '/workspace/gx-dev',
      apiBaseURL: '/gateway/gx-dev/api/v7'
    },
    aistack: {
      name: 'qa-ai',
      entry: '/remote-ai/dev.micro.html',
      routePrefix: '/workspace/ai-dev',
      apiBaseURL: '/workspace/ai-dev/api/v1'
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
  it('loads and caches a production config without a development section', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => runtimeConfig }))

    const loaded = await loadPortalConfig(false)

    expect(loaded).toEqual(runtimeConfig)
    expect(getPortalConfig()).toEqual(runtimeConfig)
    expect(parsePortalConfig(runtimeConfig, false)).toEqual(runtimeConfig)
  })

  it('loads non-default development paths only from runtime config', async () => {
    const config = { ...runtimeConfig, development }
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => config }))

    const loaded = await loadPortalConfig(true)

    expect(loaded.development).toEqual(development)
    expect(getPortalConfig()).toEqual(config)
  })

  it('accepts a development-free config in dev mode (paths come from env)', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => runtimeConfig }))

    const loaded = await loadPortalConfig(true)

    expect(loaded).toEqual(runtimeConfig)
    expect(getPortalConfig()).toEqual(runtimeConfig)
    expect(parsePortalConfig(runtimeConfig, true)).toEqual(runtimeConfig)
  })

  it.each([
    ['contextPath', { ...development, portal: { contextPath: '' } }],
    ['entry', { ...development, apps: { gatex: { ...development.apps.gatex, entry: 42 } } }],
    ['routePrefix', { ...development, apps: { gatex: { ...development.apps.gatex, routePrefix: 'relative/path' } } }],
    ['apiBaseURL', { ...development, apps: { gatex: { ...development.apps.gatex, apiBaseURL: null } } }]
  ])('rejects an invalid development %s', async (_field, invalidDevelopment) => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ ...runtimeConfig, development: invalidDevelopment })
    }))

    await expect(loadPortalConfig(true)).rejects.toThrow(/development/)
    expect(getPortalConfig()).toEqual(defaultPortalConfig)
  })

  it.each([
    ['contextPath', '/dev-shell/'],
    ['contextPath', '//external.example'],
    ['entry', 'relative.micro.html'],
    ['entry', 'https://example.invalid/micro.html'],
    ['entry', '/remote-gx//dev.micro.html'],
    ['entry', '/'],
    ['routePrefix', '/workspace/gx-dev/'],
    ['routePrefix', '/workspace/../gx-dev'],
    ['routePrefix', '/'],
    ['apiBaseURL', '/gateway/gx-dev/api/v7?'],
    ['apiBaseURL', '/gateway/gx-dev\\api\\v7'],
    ['apiBaseURL', '/']
  ])('rejects strict development %s path violations', (field, value) => {
    const invalidDevelopment = field === 'contextPath'
      ? { ...development, portal: { contextPath: value } }
      : {
          ...development,
          apps: { gatex: { ...development.apps.gatex, [field]: value } }
        }

    expect(() => parsePortalConfig({ ...runtimeConfig, development: invalidDevelopment }, true)).toThrow(/development/)
    expect(() => parsePortalConfig({ ...runtimeConfig, development: invalidDevelopment }, false)).toThrow(/development/)
  })

  it.each([
    ['name', ''],
    ['name', 'bad name'],
    ['name', '/slashed'],
    ['name', '9start']
  ])('rejects an invalid development GateX name %s', (_field, value) => {
    const invalidDevelopment = {
      ...development,
      apps: { gatex: { ...development.apps.gatex, name: value } }
    }

    expect(() => parsePortalConfig({ ...runtimeConfig, development: invalidDevelopment }, true)).toThrow(/development/)
    expect(() => parsePortalConfig({ ...runtimeConfig, development: invalidDevelopment }, false)).toThrow(/development/)
  })

  it('requires the AIStack development config in development', () => {
    const invalidDevelopment = {
      ...development,
      apps: { gatex: development.apps.gatex }
    }

    expect(() => parsePortalConfig({ ...runtimeConfig, development: invalidDevelopment }, true)).toThrow(/development/)
    expect(parsePortalConfig(runtimeConfig, false)).toEqual(runtimeConfig)
  })

  it.each([
    ['name', 'bad name'],
    ['entry', '/'],
    ['routePrefix', 'relative/ai'],
    ['apiBaseURL', '/']
  ])('rejects an invalid development AIStack %s', (field, value) => {
    const invalidDevelopment = {
      ...development,
      apps: {
        ...development.apps,
        aistack: { ...development.apps.aistack, [field]: value }
      }
    }

    expect(() => parsePortalConfig({ ...runtimeConfig, development: invalidDevelopment }, true)).toThrow(/development/)
    expect(() => parsePortalConfig({ ...runtimeConfig, development: invalidDevelopment }, false)).toThrow(/development/)
  })

  it.each([
    null,
    {},
    { ...runtimeConfig, portal: null },
    { ...runtimeConfig, portal: { ...runtimeConfig.portal, favicon: 42 } },
    { ...runtimeConfig, apps: null },
    { ...runtimeConfig, apps: { ...runtimeConfig.apps, gatex: null } },
    {
      ...runtimeConfig,
      apps: {
        ...runtimeConfig.apps,
        gatex: { ...runtimeConfig.apps.gatex, label: 42 }
      }
    },
    { ...runtimeConfig, apps: { gatex: runtimeConfig.apps.gatex } }
  ])('rejects malformed consumed base config %#', (value) => {
    expect(() => parsePortalConfig(value, false)).toThrow(/Portal config/)
  })

  it('does not silently fall back to defaults when development config is unavailable', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false }))

    await expect(loadPortalConfig(true)).rejects.toThrow(/development/)
  })

  it('falls back to production defaults when the config is unavailable', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false }))

    const loaded = await loadPortalConfig(false)

    expect(loaded).toEqual(defaultPortalConfig)
    expect(getPortalConfig()).toEqual(defaultPortalConfig)
  })
})
