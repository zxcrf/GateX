import { afterEach, describe, expect, it, vi } from 'vitest'

const state = vi.hoisted(() => ({
  createApp: vi.fn(() => {
    const app = { use: vi.fn(), mount: vi.fn(), unmount: vi.fn() }
    app.use.mockReturnValue(app)
    return app
  })
}))

vi.mock('vue', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue')>()),
  createApp: state.createApp
}))
vi.mock('@/session/hooks', () => ({
  installHttpHooks: () => () => {},
  installCrossTab: () => () => {}
}))

const count = (calls: ReadonlyArray<readonly unknown[]>, event: string) => calls.filter((call) => call[0] === event).length

afterEach(() => {
  vi.restoreAllMocks()
  delete (window as Window & { __POWERED_BY_QIANKUN__?: boolean }).__POWERED_BY_QIANKUN__
})

describe('real vue-router history ownership', () => {
  it('creates no standalone history in qiankun and destroys both micro histories', async () => {
    vi.resetModules()
    Object.defineProperty(window, '__POWERED_BY_QIANKUN__', { configurable: true, value: true })
    const addWindow = vi.spyOn(window, 'addEventListener')
    const removeWindow = vi.spyOn(window, 'removeEventListener')
    const addDocument = vi.spyOn(document, 'addEventListener')
    const removeDocument = vi.spyOn(document, 'removeEventListener')

    const main = await import('../main')
    expect(count(addWindow.mock.calls, 'popstate')).toBe(0)
    expect(count(addWindow.mock.calls, 'pagehide')).toBe(0)
    expect(count(addDocument.mock.calls, 'visibilitychange')).toBe(0)

    for (let round = 1; round <= 2; round++) {
      await main.mount({ container: document.createElement('div'), basename: `/micro-${round}/` })
      expect(count(addWindow.mock.calls, 'popstate')).toBe(round)
      expect(count(addWindow.mock.calls, 'pagehide')).toBe(round)
      expect(count(addDocument.mock.calls, 'visibilitychange')).toBe(round)

      await main.unmount()
      expect(count(removeWindow.mock.calls, 'popstate')).toBe(round)
      expect(count(removeWindow.mock.calls, 'pagehide')).toBe(round)
      expect(count(removeDocument.mock.calls, 'visibilitychange')).toBe(round)
    }
  })
})
