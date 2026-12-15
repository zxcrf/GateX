import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { defaultPortalConfig, type PortalConfig } from './config'

const state = vi.hoisted(() => ({
  restore: vi.fn(),
  mount: vi.fn(),
  use: vi.fn(),
  pinia: { marker: 'pinia' },
  loadPortalConfig: vi.fn(),
  createPortalRouter: vi.fn(),
  routerModuleLoaded: false,
  setAPIBaseURL: vi.fn()
}))

const config: PortalConfig = {
  ...defaultPortalConfig,
  development: {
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
}

vi.mock('vue', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue')>()),
  createApp: vi.fn(() => ({ use: state.use, mount: state.mount }))
}))
vi.mock('pinia', async (importOriginal) => ({
  ...(await importOriginal<typeof import('pinia')>()),
  createPinia: vi.fn(() => state.pinia)
}))
vi.mock('@/stores/session', () => ({
  useSessionStore: vi.fn(() => ({ restore: state.restore }))
}))
vi.mock('./config', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./config')>()),
  loadPortalConfig: state.loadPortalConfig
}))
vi.mock('./router', () => {
  state.routerModuleLoaded = true
  return { createPortalRouter: state.createPortalRouter }
})
vi.mock('./App.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/i18n', () => ({ i18n: { marker: 'i18n' } }))
vi.mock('@/api/url', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/url')>()),
  setAPIBaseURL: state.setAPIBaseURL
}))

beforeEach(() => {
  vi.resetModules()
  vi.clearAllMocks()
  state.routerModuleLoaded = false
  state.use.mockReturnValue({ use: state.use, mount: state.mount })
  state.loadPortalConfig.mockResolvedValue(config)
  state.createPortalRouter.mockReturnValue({ marker: 'custom-router' })
  document.body.innerHTML = '<div id="app"></div>'
})

describe('Portal startup', () => {
  it('loads config before importing and creating the router', async () => {
    let resolveConfig!: (value: PortalConfig) => void
    state.loadPortalConfig.mockReturnValue(new Promise<PortalConfig>((resolve) => { resolveConfig = resolve }))

    await import('./main')
    expect(state.routerModuleLoaded).toBe(false)
    expect(state.mount).not.toHaveBeenCalled()

    resolveConfig(config)
    await flushPromises()

    expect(state.createPortalRouter).toHaveBeenCalledWith(config)
    expect(state.use).toHaveBeenCalledWith({ marker: 'custom-router' })
    expect(state.setAPIBaseURL).toHaveBeenCalledWith(config.development!.apps.gatex.apiBaseURL)
    expect(state.restore).toHaveBeenCalledTimes(1)
    expect(state.mount).toHaveBeenCalledWith('#app')
    expect(document.querySelector('link[rel="icon"]')?.getAttribute('href')).toBe(
      `${config.development!.portal.contextPath}${config.portal.favicon}`
    )
    expect(state.restore.mock.invocationCallOrder[0]).toBeLessThan(state.mount.mock.invocationCallOrder[0])
  })
})
