import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'

const state = vi.hoisted(() => ({
  restore: vi.fn(),
  mount: vi.fn(),
  use: vi.fn(),
  pinia: { marker: 'pinia' }
}))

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
vi.mock('./router', () => ({ router: { marker: 'router' } }))
vi.mock('./App.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/i18n', () => ({ i18n: { marker: 'i18n' } }))

beforeEach(() => {
  vi.resetModules()
  vi.clearAllMocks()
  state.use.mockReturnValue({ use: state.use, mount: state.mount })
  document.body.innerHTML = '<div id="app"></div>'
})

describe('Portal startup', () => {
  it('restores the GateX session before mounting the shared layout', async () => {
    await import('./main')
    await flushPromises()

    expect(state.restore).toHaveBeenCalledTimes(1)
    expect(state.mount).toHaveBeenCalledWith('#app')
    expect(state.restore.mock.invocationCallOrder[0]).toBeLessThan(state.mount.mock.invocationCallOrder[0])
  })
})
