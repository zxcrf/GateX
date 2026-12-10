import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resolveMicroApp } from '../apps'
import { defaultPortalConfig, type PortalConfig } from '@/portal/config'

const development: NonNullable<PortalConfig['development']> = {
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
      entry: '/workspace/ai-dev/micro.html',
      routePrefix: '/workspace/ai-dev',
      apiBaseURL: '/workspace/ai-dev/api/v1'
    }
  }
}

beforeEach(() => {
  ;(window as unknown as Record<string, unknown>).__PORTAL_CONFIG__ = {
    ...defaultPortalConfig,
    development
  }
})

afterEach(() => {
  vi.unstubAllEnvs()
  delete (window as unknown as Record<string, unknown>).__PORTAL_CONFIG__
})

describe('micro app registry', () => {
  it('uses the configured GateX development name, entry, basename and API base URL', () => {
    expect(resolveMicroApp('gatex', true)).toEqual({
      name: development.apps.gatex.name,
      label: 'GateX',
      entry: development.apps.gatex.entry,
      basename: `${development.apps.gatex.routePrefix}/`,
      apiBaseURL: development.apps.gatex.apiBaseURL
    })
  })

  it('ignores the removed GateX development entry override', () => {
    vi.stubEnv('VITE_GATEX_DEV_ENTRY', '/legacy-gx/micro.html')

    expect(resolveMicroApp('gatex', true).entry).toBe(development.apps.gatex.entry)
  })

  it('keeps the GateX production contract and omits apiBaseURL', () => {
    const registration = resolveMicroApp('gatex', false)

    expect(registration).toMatchObject({
      name: 'gatex',
      entry: '/gatex/',
      basename: '/app/gatex/'
    })
    expect(registration).not.toHaveProperty('apiBaseURL')
  })

  it('uses the configured AIStack development name, entry, basename and API base URL', () => {
    expect(resolveMicroApp('aistack', true)).toEqual({
      name: development.apps.aistack.name,
      label: 'AIStack',
      entry: development.apps.aistack.entry,
      basename: `${development.apps.aistack.routePrefix}/`,
      apiBaseURL: development.apps.aistack.apiBaseURL
    })
  })

  it('keeps AIStack production registration unchanged', () => {
    expect(resolveMicroApp('aistack', false)).toEqual({
      name: 'aistack',
      label: 'AIStack',
      entry: '/remotes/aistack/micro.html',
      basename: '/app/aistack/'
    })
  })

  it('ignores the legacy AIStack development entry override', () => {
    vi.stubEnv('VITE_AISTACK_DEV_ENTRY', '/remote-aistack/custom.micro.html')

    expect(resolveMicroApp('aistack', true).entry).toBe(development.apps.aistack.entry)
  })

  it('fails fast instead of using production GateX paths for an invalid development config', () => {
    ;(window as unknown as Record<string, unknown>).__PORTAL_CONFIG__ = defaultPortalConfig

    expect(() => resolveMicroApp('gatex', true)).toThrow(/development/)
  })

  it('exposes the derived production apiBaseURL when portal.contextPath is set', () => {
    ;(window as unknown as Record<string, unknown>).__PORTAL_CONFIG__ = {
      ...defaultPortalConfig,
      portal: { ...defaultPortalConfig.portal, contextPath: '/portal' },
      apps: {
        ...defaultPortalConfig.apps,
        gatex: {
          ...defaultPortalConfig.apps.gatex,
          routePrefix: '/portal/gatex',
          apiPrefix: '/portal/gatex/api'
        },
        aistack: {
          ...defaultPortalConfig.apps.aistack,
          routePrefix: '/portal/aistack',
          apiPrefix: '/portal/aistack/api'
        }
      }
    }

    expect(resolveMicroApp('gatex', false)).toMatchObject({
      name: 'gatex',
      basename: '/portal/gatex/',
      apiBaseURL: '/portal/gatex/api/v1'
    })
    expect(resolveMicroApp('aistack', false)).toMatchObject({
      name: 'aistack',
      basename: '/portal/aistack/',
      apiBaseURL: '/portal/aistack/api/v1'
    })
  })
})
