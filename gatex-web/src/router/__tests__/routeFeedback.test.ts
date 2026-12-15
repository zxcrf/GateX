import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Router } from 'vue-router'
import { RETRY_DELAY_MS, installRouteFeedback, resetRouteFeedback, routeFeedback } from '../routeFeedback'

type RouteLike = { fullPath: string }
type BeforeEachGuard = (to: RouteLike) => unknown
type ErrorHandler = (error: Error, to: RouteLike, from: RouteLike) => void

function mockRouter() {
  const guards: { before?: BeforeEachGuard; after?: BeforeEachGuard; error?: ErrorHandler } = {}
  const router = {
    beforeEach: vi.fn((guard: BeforeEachGuard) => {
      guards.before = guard
      return () => {}
    }),
    afterEach: vi.fn((guard: BeforeEachGuard) => {
      guards.after = guard
      return () => {}
    }),
    onError: vi.fn((handler: ErrorHandler) => {
      guards.error = handler
      return () => {}
    }),
    replace: vi.fn(() => Promise.resolve())
  } as unknown as Router
  return { router, guards, replace: router.replace as ReturnType<typeof vi.fn> }
}

const to = (fullPath: string): RouteLike => ({ fullPath })
const chunkError = new Error('Failed to fetch dynamically imported module: /assets/index-abc123.js')

describe('routeFeedback', () => {
  beforeEach(resetRouteFeedback)
  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows loading between beforeEach and afterEach', () => {
    const { router, guards } = mockRouter()
    installRouteFeedback(router)

    guards.before!(to('/keys'))
    expect(routeFeedback.state.value).toBe('loading')
    guards.after!(to('/keys'))
    expect(routeFeedback.state.value).toBe('idle')
  })

  it('does not let a stale navigation clear a newer one', () => {
    const { router, guards } = mockRouter()
    installRouteFeedback(router)

    guards.before!(to('/keys'))
    guards.before!(to('/usage'))
    guards.after!(to('/keys'))
    expect(routeFeedback.state.value).toBe('loading')
    guards.after!(to('/usage'))
    expect(routeFeedback.state.value).toBe('idle')
  })

  it('retries a lazy-load failure once and only then shows the error', () => {
    vi.useFakeTimers()
    const { router, guards, replace } = mockRouter()
    installRouteFeedback(router)

    guards.before!(to('/keys'))
    guards.error!(chunkError, to('/keys'), to('/'))
    expect(routeFeedback.state.value).toBe('loading')
    expect(replace).not.toHaveBeenCalled()

    vi.advanceTimersByTime(RETRY_DELAY_MS)
    expect(replace).toHaveBeenCalledWith({ path: '/keys', force: true })

    // The automatic retry is a new navigation; it fails again → the error state.
    guards.before!(to('/keys'))
    guards.error!(chunkError, to('/keys'), to('/'))
    expect(routeFeedback.state.value).toBe('error')

    // A manual retry (the 重试 button) starts a new navigation and clears the error.
    guards.before!(to('/keys'))
    expect(routeFeedback.state.value).toBe('loading')
  })

  it('clears the retry marker once a navigation succeeds', () => {
    vi.useFakeTimers()
    const { router, guards, replace } = mockRouter()
    installRouteFeedback(router)

    guards.before!(to('/keys'))
    guards.error!(chunkError, to('/keys'), to('/'))
    vi.advanceTimersByTime(RETRY_DELAY_MS)
    guards.before!(to('/keys'))
    guards.after!(to('/keys')) // the automatic retry succeeds
    expect(routeFeedback.state.value).toBe('idle')

    // A fresh failure on another route gets its own automatic retry, not the error state.
    guards.before!(to('/usage'))
    guards.error!(chunkError, to('/usage'), to('/keys'))
    expect(routeFeedback.state.value).toBe('loading')
    expect(replace).not.toHaveBeenCalledWith({ path: '/usage', force: true })
    vi.advanceTimersByTime(RETRY_DELAY_MS)
    expect(replace).toHaveBeenCalledWith({ path: '/usage', force: true })
  })

  it('abandons a pending automatic retry when the user navigates elsewhere', () => {
    vi.useFakeTimers()
    const { router, guards, replace } = mockRouter()
    installRouteFeedback(router)

    guards.before!(to('/keys'))
    guards.error!(chunkError, to('/keys'), to('/'))
    guards.before!(to('/usage')) // the user moves on before the timer fires
    vi.advanceTimersByTime(RETRY_DELAY_MS)
    expect(replace).not.toHaveBeenCalled()
    expect(routeFeedback.state.value).toBe('loading')
  })

  it('skips the loading state on the first navigation when skipFirstNavigation is set', () => {
    const { router, guards } = mockRouter()
    installRouteFeedback(router, { skipFirstNavigation: true })

    guards.before!(to('/keys'))
    expect(routeFeedback.state.value).toBe('idle')
    guards.after!(to('/keys'))
    expect(routeFeedback.state.value).toBe('idle')

    // the first navigation is done: the normal loading state applies from now on
    guards.before!(to('/usage'))
    expect(routeFeedback.state.value).toBe('loading')
    guards.after!(to('/usage'))
    expect(routeFeedback.state.value).toBe('idle')
  })

  it('retries a failed first navigation and only then lets later navigations show loading', () => {
    vi.useFakeTimers()
    const { router, guards, replace } = mockRouter()
    installRouteFeedback(router, { skipFirstNavigation: true })

    guards.before!(to('/keys'))
    expect(routeFeedback.state.value).toBe('idle')
    guards.error!(chunkError, to('/keys'), to('/'))
    vi.advanceTimersByTime(RETRY_DELAY_MS)
    expect(replace).toHaveBeenCalledWith({ path: '/keys', force: true })

    // the automatic retry is still the first navigation: no loading state yet
    guards.before!(to('/keys'))
    expect(routeFeedback.state.value).toBe('idle')
    guards.after!(to('/keys'))
    expect(routeFeedback.state.value).toBe('idle')

    guards.before!(to('/usage'))
    expect(routeFeedback.state.value).toBe('loading')
  })

  it('shows the error state when the first navigation and its retry both fail', () => {
    vi.useFakeTimers()
    const { router, guards, replace } = mockRouter()
    installRouteFeedback(router, { skipFirstNavigation: true })

    guards.before!(to('/keys'))
    guards.error!(chunkError, to('/keys'), to('/'))
    vi.advanceTimersByTime(RETRY_DELAY_MS)
    expect(replace).toHaveBeenCalledWith({ path: '/keys', force: true })

    guards.before!(to('/keys'))
    guards.error!(chunkError, to('/keys'), to('/'))
    expect(routeFeedback.state.value).toBe('error')
  })
})
