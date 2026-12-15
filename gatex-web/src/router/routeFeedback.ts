import { ref } from 'vue'
import type { Router } from 'vue-router'

export type RouteFeedbackState = 'idle' | 'loading' | 'error'

/** The delay before the single automatic retry of a failed navigation. */
export const RETRY_DELAY_MS = 800

export const routeFeedback = { state: ref<RouteFeedbackState>('idle') }

let counter = 0
let currentToken = 0
let retryTimer: ReturnType<typeof setTimeout> | undefined
let retryTarget: string | null = null
let retrying = false
const navTokens = new Map<string, number>()
let skipFirstNavigation = false
let firstNavigationDone = false

export function resetRouteFeedback(): void {
  routeFeedback.state.value = 'idle'
  counter = 0
  currentToken = 0
  retryTarget = null
  retrying = false
  navTokens.clear()
  skipFirstNavigation = false
  firstNavigationDone = false
  if (retryTimer !== undefined) clearTimeout(retryTimer)
  retryTimer = undefined
}

/**
 * A navigation starts: show the loading state. Navigating to a different page before the pending
 * automatic retry fired abandons that retry (the user asked for something else).
 * With skipFirstNavigation the very first navigation still records its token, retries and errors,
 * but never enters 'loading': the host covers GateX with its own dots until that first route settles.
 */
export function beginNavigation(fullPath: string): number {
  const token = ++counter
  currentToken = token
  navTokens.set(fullPath, token)
  if (retryTarget !== null && retryTarget !== fullPath) {
    if (retryTimer !== undefined) clearTimeout(retryTimer)
    retryTimer = undefined
    retrying = false
    retryTarget = null
  }
  if (!(skipFirstNavigation && !firstNavigationDone)) {
    routeFeedback.state.value = 'loading'
  }
  return token
}

/** A navigation confirmed: only the newest navigation may clear the loading state. */
export function endNavigation(fullPath: string): void {
  const token = navTokens.get(fullPath) ?? -1
  if (token !== currentToken) return
  firstNavigationDone = true
  routeFeedback.state.value = 'idle'
  retrying = false
  retryTarget = null
  if (retryTimer !== undefined) clearTimeout(retryTimer)
  retryTimer = undefined
}

/**
 * A navigation failed. We retry every onError navigation once instead of matching the error text
 * for "dynamically imported"/"chunk": the bundler emits that message with minified chunk names that
 * change across builds, so a string check is the fragile coupling this feature is meant to remove.
 * Retrying any onError navigation once is safe because vue-router only reports genuine navigation
 * failures here (a thrown guard, a failed lazy load) — a guard that wants to reject does so by
 * returning a redirect or `false`, which is a normal navigation and never reaches onError, so the
 * retry can never fight the access guards. Returns true when the error state was entered.
 */
export function onNavigationFailure(fullPath: string, retry: (fullPath: string) => void): boolean {
  const token = navTokens.get(fullPath) ?? -1
  if (token !== currentToken) return false
  if (retrying && retryTarget === fullPath) {
    // The automatic retry failed too: hand control back to the user.
    retrying = false
    retryTarget = null
    firstNavigationDone = true
    routeFeedback.state.value = 'error'
    return true
  }
  retrying = true
  retryTarget = fullPath
  retryTimer = setTimeout(() => {
    retryTimer = undefined
    retry(fullPath)
  }, RETRY_DELAY_MS)
  return false
}

export function installRouteFeedback(router: Router, options?: { skipFirstNavigation?: boolean }): () => void {
  skipFirstNavigation = !!options?.skipFirstNavigation
  const removeBefore = router.beforeEach((to) => {
    beginNavigation(to.fullPath)
  })
  const removeAfter = router.afterEach((to) => {
    endNavigation(to.fullPath)
  })
  const removeError = router.onError((_error, to) => {
    onNavigationFailure(to.fullPath, (fullPath) => {
      void router.replace({ path: fullPath, force: true })
    })
  })
  return () => {
    removeBefore()
    removeAfter()
    removeError()
  }
}
