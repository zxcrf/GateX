import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { Pinia } from 'pinia'
import type { HttpHooks } from '@/api/http'
import type { AxiosAdapter } from 'axios'
import { currentMember, gatexUser, team, teamContext } from '@/api/__tests__/fixtures'
import { installRouteFeedback } from '@/router/routeFeedback'

const state = vi.hoisted(() => {
  const apps: Array<{ use: ReturnType<typeof vi.fn>; mount: ReturnType<typeof vi.fn>; unmount: ReturnType<typeof vi.fn> }> = []
  const histories: Array<{ basename?: string; destroy: ReturnType<typeof vi.fn> }> = []
  const crossTabCleanups: Array<ReturnType<typeof vi.fn>> = []
  const mountErrors: Error[] = []
  const createApp = vi.fn((_component: unknown, _props?: { embedded?: boolean }) => {
    const app = {
      use: vi.fn(),
      mount: vi.fn(() => {
        const error = mountErrors.shift()
        if (error) throw error
      }),
      unmount: vi.fn()
    }
    app.use.mockReturnValue(app)
    apps.push(app)
    return app
  })
  return {
    apps,
    histories,
    crossTabCleanups,
    mountErrors,
    createApp,
    standaloneRouter: { name: 'standalone-router' },
    createWebHistory: vi.fn((basename?: string) => {
      const history = { basename, destroy: vi.fn() }
      histories.push(history)
      return history
    }),
    createAppRouter: vi.fn((history?: unknown) => ({
      history,
      isReady: vi.fn(() => Promise.resolve()),
      beforeEach: vi.fn(() => () => {}),
      afterEach: vi.fn(() => () => {}),
      onError: vi.fn(() => () => {}),
      replace: vi.fn(() => Promise.resolve())
    })),
    installCrossTab: vi.fn(() => {
      const cleanup = vi.fn()
      crossTabCleanups.push(cleanup)
      return cleanup
    })
  }
})

vi.mock('vue', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue')>()),
  createApp: state.createApp
}))
vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-router')>()),
  createWebHistory: state.createWebHistory
}))
vi.mock('@/router', () => ({ router: state.standaloneRouter, createAppRouter: state.createAppRouter }))
const prefetchRoutes = vi.hoisted(() => vi.fn())
vi.mock('@/router/prefetchPages', () => ({ prefetchRoutes, PREFETCH_PATHS: [] }))
vi.mock('@/router/routeFeedback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/router/routeFeedback')>()
  return { ...actual, installRouteFeedback: vi.fn(actual.installRouteFeedback) }
})
vi.mock('@/session/hooks', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/session/hooks')>()),
  installCrossTab: state.installCrossTab
}))

function loadMain(qiankun: boolean, appName?: string) {
  Object.defineProperty(window, '__POWERED_BY_QIANKUN__', { configurable: true, value: qiankun })
  if (appName !== undefined) {
    Object.defineProperty(window, '__GATEX_MICRO_APP_NAME__', { configurable: true, value: appName })
  }
  return import('../main')
}

const piniaOf = (index: number): Pinia => state.apps[index]!.use.mock.calls[0]![0] as Pinia

const hooks = (epoch: number): HttpHooks => ({
  getEpoch: () => epoch,
  onGatexSessionInvalid: () => {},
  recoverUpstreamSession: async () => false,
  onUpstreamSessionLost: () => {}
})

beforeEach(() => {
  vi.resetModules()
  vi.clearAllMocks()
  state.apps.length = 0
  state.histories.length = 0
  state.crossTabCleanups.length = 0
  state.mountErrors.length = 0
  localStorage.clear()
  document.body.innerHTML = ''
})

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  delete (window as Window & { __POWERED_BY_QIANKUN__?: boolean }).__POWERED_BY_QIANKUN__
  delete (window as Window & { __GATEX_MICRO_APP_NAME__?: unknown }).__GATEX_MICRO_APP_NAME__
  const registered = window as unknown as Record<string, unknown>
  delete registered.gatex
  delete registered['my-gatex-app']
  delete registered['standalone-app']
})

describe('standalone and qiankun entry lifecycles', () => {
  it('automatically bootstraps the singleton router at #app outside qiankun', async () => {
    const main = await loadMain(false)
    await flushPromises()

    expect(typeof main.bootstrap).toBe('function')
    expect(typeof main.mount).toBe('function')
    expect(typeof main.unmount).toBe('function')
    expect(state.createApp).toHaveBeenCalledTimes(1)
    expect(state.createApp.mock.calls[0]?.[1]?.embedded ?? false).toBe(false)
    expect(state.createAppRouter).toHaveBeenCalledTimes(1)
    expect(state.apps[0]?.use).toHaveBeenCalledWith(state.createAppRouter.mock.results[0]?.value)
    expect(state.apps[0]?.mount).toHaveBeenCalledWith('#app')
  })

  it('does not bootstrap standalone or create an unused history under qiankun', async () => {
    const main = await loadMain(true)
    await flushPromises()
    expect(state.createApp).not.toHaveBeenCalled()
    expect(state.createAppRouter).not.toHaveBeenCalled()
    expect(state.createWebHistory).not.toHaveBeenCalled()
    await main.bootstrap()
    expect(state.createApp).not.toHaveBeenCalled()
  })

  it('publishes the lifecycles as window.gatex only under qiankun (production builds drop the exports)', async () => {
    const holder = window as Window & { gatex?: { bootstrap: unknown; mount: unknown; unmount: unknown } }
    delete holder.gatex
    await loadMain(false)
    expect(holder.gatex).toBeUndefined()

    vi.resetModules()
    const main = await loadMain(true)
    expect(holder.gatex).toEqual({ bootstrap: main.bootstrap, mount: main.mount, unmount: main.unmount })
    delete holder.gatex
  })

  it('mount uses a real #app descendant, a new pinia/router and the supplied basename', async () => {
    const main = await loadMain(true)
    const container = document.createElement('div')
    container.innerHTML = '<div id="app"></div>'
    const target = container.querySelector('#app')!
    await main.mount({ container, basename: '/portal/gatex/' })

    expect(state.createApp).toHaveBeenCalledWith(expect.anything(), { embedded: true })
    expect(piniaOf(0).install).toBeTypeOf('function')
    expect(state.createWebHistory).toHaveBeenCalledWith('/portal/gatex/')
    expect(state.createAppRouter).toHaveBeenCalledTimes(1)
    const router = state.createAppRouter.mock.results[0]?.value
    expect(state.apps[0]?.use).toHaveBeenCalledWith(router)
    expect(state.apps[0]?.mount).toHaveBeenCalledWith(target)
  })

  it('mount falls back to the real container when it has no #app descendant', async () => {
    const main = await loadMain(true)
    const container = document.createElement('div')
    await main.mount({ container })
    expect(state.apps[0]?.mount).toHaveBeenCalledWith(container)
  })

  it('sets an injected API base before lifecycle setup and restores it on unmount', async () => {
    const main = await loadMain(true)
    const { getAPIBaseURL } = await import('@/api/url')
    const previous = getAPIBaseURL()
    const base = 'https://micro.example.test/gatex/api/v1'
    let baseDuringSetup: string | undefined
    state.installCrossTab.mockImplementationOnce(() => {
      baseDuringSetup = getAPIBaseURL()
      return vi.fn()
    })

    await main.mount({
      container: document.createElement('div'),
      apiBaseURL: `${base}/`
    })
    expect(baseDuringSetup).toBe(base)
    expect(getAPIBaseURL()).toBe(base)
    await main.unmount()
    expect(getAPIBaseURL()).toBe(previous)
  })

  it('keeps the existing API base when the mount prop is omitted', async () => {
    const main = await loadMain(true)
    const { getAPIBaseURL } = await import('@/api/url')
    const previous = getAPIBaseURL()

    await main.mount({ container: document.createElement('div') })
    expect(getAPIBaseURL()).toBe(previous)
    await main.unmount()
    expect(getAPIBaseURL()).toBe(previous)
  })

  it('keeps API bases in separate host and micro module graphs isolated', async () => {
    const host = await import('@/api/url')
    const hostBase = host.getAPIBaseURL()
    vi.resetModules()
    const micro = await import('@/api/url')
    const restoreMicro = micro.setAPIBaseURL('/micro/api/v1')

    expect(micro.getAPIBaseURL()).toBe('/micro/api/v1')
    expect(host.getAPIBaseURL()).toBe(hostBase)
    restoreMicro()
    expect(micro.getAPIBaseURL()).toBe(hostBase)
    expect(host.getAPIBaseURL()).toBe(hostBase)
  })

  it('bootstraps standalone without registering a lifecycle even with an injected app name', async () => {
    await loadMain(false, 'standalone-app')
    await flushPromises()
    expect((window as unknown as Record<string, unknown>)['standalone-app']).toBeUndefined()
    expect((window as unknown as Record<string, unknown>).gatex).toBeUndefined()
    expect(state.createApp).toHaveBeenCalledTimes(1)
  })

  it('registers bootstrap, mount and unmount on window.gatex by default under qiankun', async () => {
    const main = await loadMain(true)
    expect((window as unknown as Record<string, unknown>).gatex).toEqual({
      bootstrap: main.bootstrap,
      mount: main.mount,
      unmount: main.unmount
    })
  })

  it('registers the lifecycle on the injected __GATEX_MICRO_APP_NAME__ under qiankun', async () => {
    const main = await loadMain(true, 'my-gatex-app')
    expect((window as unknown as Record<string, unknown>)['my-gatex-app']).toEqual({
      bootstrap: main.bootstrap,
      mount: main.mount,
      unmount: main.unmount
    })
    expect((window as unknown as Record<string, unknown>).gatex).toBeUndefined()
  })

  it('destroys both histories and restores the same http module across two mounts', async () => {
    const main = await loadMain(true)
    const http = await import('@/api/http')
    const originalEpoch = http.currentEpoch()
    const restoreOriginal = http.setHttpHooks(hooks(73))
    try {
      await main.mount({ container: document.createElement('div'), basename: '/first/' })
      await main.unmount()
      expect(state.apps[0]?.unmount).toHaveBeenCalledTimes(1)
      expect(state.crossTabCleanups[0]).toHaveBeenCalledTimes(1)
      expect(state.histories[0]?.destroy).toHaveBeenCalledTimes(1)
      expect(http.currentEpoch()).toBe(73)

      await main.mount({ container: document.createElement('div'), basename: '/second/' })
      expect(state.apps).toHaveLength(2)
      expect(piniaOf(1)).not.toBe(piniaOf(0))
      expect(state.createAppRouter).toHaveBeenCalledTimes(2)
      expect(state.crossTabCleanups[0]).toHaveBeenCalledTimes(1)
      await main.unmount()
      expect(state.apps[1]?.unmount).toHaveBeenCalledTimes(1)
      expect(state.crossTabCleanups[1]).toHaveBeenCalledTimes(1)
      expect(state.histories[1]?.destroy).toHaveBeenCalledTimes(1)
      expect(http.currentEpoch()).toBe(73)
    } finally {
      restoreOriginal()
    }
    expect(http.currentEpoch()).toBe(originalEpoch)
  })

  it('rejects in-flight and repeated mounts before they can replace the active instance', async () => {
    const main = await loadMain(true)
    const first = main.mount({ container: document.createElement('div') })
    await expect(main.mount({ container: document.createElement('div') })).rejects.toThrow(/already mounted or mounting/)
    await first
    await expect(main.mount({ container: document.createElement('div') })).rejects.toThrow(/already mounted or mounting/)
    expect(state.createApp).toHaveBeenCalledTimes(1)
    expect(state.createWebHistory).toHaveBeenCalledTimes(1)
    await main.unmount()
  })

  it('does not let a stale HTTP cleanup overwrite newer hooks', async () => {
    await loadMain(true)
    const http = await import('@/api/http')
    const originalEpoch = http.currentEpoch()
    const restoreOriginal = http.setHttpHooks(hooks(1))
    const restoreOld = http.setHttpHooks(hooks(2))
    const restoreLatest = http.setHttpHooks(hooks(3))

    restoreOld()
    expect(http.currentEpoch()).toBe(3)
    restoreLatest()
    expect(http.currentEpoch()).toBe(2)
    restoreOld()
    expect(http.currentEpoch()).toBe(1)
    restoreOriginal()
    expect(http.currentEpoch()).toBe(originalEpoch)
  })

  it('runs the remaining cleanups when app unmount throws', async () => {
    const main = await loadMain(true)
    const http = await import('@/api/http')
    const restoreOriginal = http.setHttpHooks(hooks(41))
    try {
      await main.mount({ container: document.createElement('div') })
      state.apps[0]?.unmount.mockImplementation(() => {
        throw new Error('unmount failed')
      })
      await expect(main.unmount()).rejects.toThrow('unmount failed')
      expect(state.crossTabCleanups[0]).toHaveBeenCalledTimes(1)
      expect(state.histories[0]?.destroy).toHaveBeenCalledTimes(1)
      expect(http.currentEpoch()).toBe(41)
    } finally {
      restoreOriginal()
    }
  })

  it('rolls back every acquired resource when app.mount fails and allows the next mount', async () => {
    const main = await loadMain(true)
    const http = await import('@/api/http')
    const { useToast } = await import('@/components/base/useToast')
    const restoreOriginal = http.setHttpHooks(hooks(51))
    const toast = useToast()
    toast.show('info', 'stale toast')
    try {
      state.mountErrors.push(new Error('mount failed'))
      await expect(main.mount({ container: document.createElement('div') })).rejects.toThrow('mount failed')
      expect(state.apps[0]?.unmount).toHaveBeenCalledTimes(1)
      expect(state.crossTabCleanups[0]).toHaveBeenCalledTimes(1)
      expect(state.histories[0]?.destroy).toHaveBeenCalledTimes(1)
      expect(http.currentEpoch()).toBe(51)
      expect(toast.toasts.value).toEqual([])

      await main.mount({ container: document.createElement('div') })
      await main.unmount()
    } finally {
      restoreOriginal()
    }
  })

  it('restores hooks and destroys history when installCrossTab fails', async () => {
    const main = await loadMain(true)
    const http = await import('@/api/http')
    const restoreOriginal = http.setHttpHooks(hooks(61))
    state.installCrossTab.mockImplementationOnce(() => {
      throw new Error('cross-tab install failed')
    })
    try {
      await expect(main.mount({ container: document.createElement('div') })).rejects.toThrow('cross-tab install failed')
      expect(state.histories[0]?.destroy).toHaveBeenCalledTimes(1)
      expect(http.currentEpoch()).toBe(61)
    } finally {
      restoreOriginal()
    }
  })

  it('an immediate unmount waits for the pending mount and leaves no active resources', async () => {
    const main = await loadMain(true)
    const http = await import('@/api/http')
    const restoreOriginal = http.setHttpHooks(hooks(71))
    try {
      const mounting = main.mount({ container: document.createElement('div') })
      const unloading = main.unmount()
      await Promise.all([mounting, unloading])

      expect(state.apps[0]?.unmount).toHaveBeenCalledTimes(1)
      expect(state.crossTabCleanups[0]).toHaveBeenCalledTimes(1)
      expect(state.histories[0]?.destroy).toHaveBeenCalledTimes(1)
      expect(http.currentEpoch()).toBe(71)
      await main.mount({ container: document.createElement('div') })
      await main.unmount()
    } finally {
      restoreOriginal()
    }
  })

  it('waits for router readiness before idle-preloading the common pages', async () => {
    const main = await loadMain(true)
    const order: string[] = []
    state.createAppRouter.mockImplementationOnce((history?: unknown) => ({
      history,
      isReady: vi.fn(() => {
        order.push('isReady')
        return Promise.resolve()
      }),
      beforeEach: vi.fn(() => () => {}),
      afterEach: vi.fn(() => () => {}),
      onError: vi.fn(() => () => {}),
      replace: vi.fn(() => Promise.resolve())
    }))
    prefetchRoutes.mockImplementation(() => {
      order.push('prefetch')
    })
    await main.mount({ container: document.createElement('div') })
    await flushPromises()
    // both the prefetch chain and the onReady signal consume isReady; prefetch still waits for it
    expect(order).toEqual(['isReady', 'isReady', 'prefetch'])
    await main.unmount()
  })

  it('skips the first navigation loading state only when embedded', async () => {
    const main = await loadMain(true)
    await main.mount({ container: document.createElement('div') })
    expect(installRouteFeedback).toHaveBeenLastCalledWith(expect.anything(), { skipFirstNavigation: true })
    await main.unmount()
  })

  it('does not skip the first navigation loading state standalone', async () => {
    await loadMain(false)
    await flushPromises()
    expect(installRouteFeedback).toHaveBeenLastCalledWith(expect.anything(), { skipFirstNavigation: false })
  })

  it('calls the host onReady after the first route settles, and only then', async () => {
    const main = await loadMain(true)
    const onReady = vi.fn()
    await main.mount({ container: document.createElement('div'), onReady })
    await flushPromises()

    expect(onReady).toHaveBeenCalledTimes(1)
    expect(state.apps[0]?.mount.mock.invocationCallOrder[0]).toBeLessThan(onReady.mock.invocationCallOrder[0])
    await main.unmount()
  })

  it('notifies the host onReady even when the first route fails', async () => {
    const main = await loadMain(true)
    state.createAppRouter.mockImplementationOnce((history?: unknown) => ({
      history,
      isReady: vi.fn(() => Promise.reject(new Error('chunk failed'))),
      beforeEach: vi.fn(() => () => {}),
      afterEach: vi.fn(() => () => {}),
      onError: vi.fn(() => () => {}),
      replace: vi.fn(() => Promise.resolve())
    }))
    const onReady = vi.fn()
    await main.mount({ container: document.createElement('div'), onReady })
    await flushPromises()

    expect(onReady).toHaveBeenCalledTimes(1)
    await main.unmount()
  })

  it('stops logged-in timers, invalidates an old poll and clears toasts without clearing the session', async () => {
    const main = await loadMain(true)
    await main.mount({ container: document.createElement('div') })
    const pinia = piniaOf(0)
    const { getEpoch, useSessionStore } = await import('@/stores/session')
    const storage = await import('@/session/storage')
    const { http } = await import('@/api/http')
    const { useToast } = await import('@/components/base/useToast')

    vi.useFakeTimers()
    const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout')
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const clearTimeoutSpy = vi.spyOn(globalThis, 'clearTimeout')
    const clearIntervalSpy = vi.spyOn(globalThis, 'clearInterval')
    storage.writeGatexSession({
      session_token: 'gxs_1',
      expires_at: new Date(Date.now() + 3_600_000).toISOString(),
      user: gatexUser(),
      memberships: []
    })
    storage.writeUpstreamSession(
      { access_token: 'tokA', refresh_token: 'rA', expires_in: 3600 },
      { id: 11, role: 'user', username: 'before-unmount' }
    )
    storage.writeMember(currentMember({ member_id: 1, role: 'team_member', native_user_id: 11, team: team() }))
    const session = useSessionStore(pinia)
    session.restore()
    const refreshTimer = setTimeoutSpy.mock.results.at(-1)?.value
    session.startUserPolling()
    const pollTimer = setIntervalSpy.mock.results.at(-1)?.value
    const toast = useToast()
    toast.success('old toast', 10_000)
    const toastTimer = setTimeoutSpy.mock.results.at(-1)?.value
    expect(refreshTimer).toBeDefined()
    expect(pollTimer).toBeDefined()
    expect(toastTimer).toBeDefined()

    let pollStarted = false
    let releasePoll = (): void => {}
    const adapter: AxiosAdapter = async (config) => {
      const response = (data: unknown) => ({ data: { code: 0, message: 'success', data }, status: 200, statusText: '', headers: {}, config })
      if (config.url === '/gatex/team/context') return response(teamContext({ memberId: 1, nativeUserId: 11 }))
      pollStarted = true
      await new Promise<void>((resolve) => {
        releasePoll = resolve
      })
      return response({ id: 11, role: 'user', username: 'stale-after-unmount' })
    }
    http.defaults.adapter = adapter
    const oldPoll = session.pollUpstreamUser()
    for (let i = 0; i < 20 && !pollStarted; i++) await Promise.resolve()
    expect(pollStarted).toBe(true)
    const before = getEpoch()

    await main.unmount()
    const after = getEpoch()
    const clearedTimeouts = clearTimeoutSpy.mock.calls.map((call) => call[0])
    const clearedIntervals = clearIntervalSpy.mock.calls.map((call) => call[0])
    const toastsAfter = [...toast.toasts.value]
    releasePoll()
    await oldPoll

    expect(after).toBe(before + 1)
    expect(clearedTimeouts).toContain(refreshTimer)
    expect(clearedTimeouts).toContain(toastTimer)
    expect(clearedIntervals).toContain(pollTimer)
    expect(toastsAfter).toEqual([])
    expect(storage.getUpstreamUser()?.username).toBe('before-unmount')
    expect(storage.getAuthToken()).toBe('tokA')
    expect(storage.readGatexSession()?.session_token).toBe('gxs_1')
    expect(session.isAuthenticated).toBe(true)
  })
})
