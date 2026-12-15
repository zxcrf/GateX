import { createApp, type App as VueApp } from 'vue'
import { createPinia } from 'pinia'
import { createWebHistory, type Router, type RouterHistory } from 'vue-router'
import App from './App.vue'
import { createAppRouter } from './router'
import { routes } from './router/routes'
import { installRouteFeedback } from './router/routeFeedback'
import { prefetchRoutes, PREFETCH_PATHS } from './router/prefetchPages'
import { i18n } from './i18n'
import { installCrossTab, installHttpHooks } from './session/hooks'
import { useSessionStore } from './stores/session'
import { useToast } from './components/base/useToast'
import { setAPIBaseURL } from './api/url'
import './styles/index.css'

interface MountProps {
  container: HTMLElement
  basename?: string
  apiBaseURL?: string
  /** Called once the first route settles (success or failure) so the host can stop covering GateX. */
  onReady?: () => void
}

interface Instance {
  app?: VueApp
  cleanups: Array<() => void>
}

let active: Instance | undefined
let standaloneRouter: Router | undefined
let pendingMount: Promise<void> | undefined
let mockInstallation: Promise<void> | undefined

function installMockOnce(): Promise<void> {
  // Compile-time flag: `vite build` replaces it with `false` and drops the mock chunk entirely.
  if (!__GATEX_MOCK__) return Promise.resolve()
  mockInstallation ??= import('./api/mock')
    .then(({ installMock }) => installMock())
    .catch((error) => {
      mockInstallation = undefined
      throw error
    })
  return mockInstallation
}

function bestEffortCleanup(instance: Instance): void {
  let failed = false
  let firstError: unknown
  const cleanups = instance.app ? [() => instance.app!.unmount(), ...instance.cleanups] : instance.cleanups
  for (const cleanup of cleanups) {
    try {
      cleanup()
    } catch (error) {
      if (!failed) {
        failed = true
        firstError = error
      }
    }
  }
  if (failed) throw firstError
}

async function start(props?: MountProps): Promise<void> {
  const instance: Instance = { cleanups: [] }
  try {
    if (props?.apiBaseURL) instance.cleanups.push(setAPIBaseURL(props.apiBaseURL))
    await installMockOnce()
    let appRouter: Router
    let target: string | Element
    if (props) {
      const history: RouterHistory = createWebHistory(props.basename ?? import.meta.env.BASE_URL)
      instance.cleanups.push(() => history.destroy())
      appRouter = createAppRouter(history)
      target = props.container.querySelector('#app') ?? props.container
    } else {
      standaloneRouter ??= createAppRouter()
      appRouter = standaloneRouter
      target = '#app'
    }
    instance.cleanups.push(installRouteFeedback(appRouter, { skipFirstNavigation: !!props }))
    const pinia = createPinia()
    instance.cleanups.push(() => useSessionStore(pinia).prepareReload())
    const app = createApp(App, { embedded: !!props })
    app.use(pinia)
    app.use(appRouter)
    app.use(i18n)
    // The first navigation starts when the router is installed above; warm the common page chunks
    // once it has settled, without delaying the mount.
    void appRouter
      .isReady()
      .catch(() => undefined)
      .then(() => prefetchRoutes(routes, PREFETCH_PATHS))
    instance.app = app
    instance.cleanups.push(installHttpHooks(appRouter))
    instance.cleanups.push(installCrossTab(appRouter))
    instance.cleanups.push(() => useToast().clear())
    active = instance
    app.mount(target)
    // The host keeps its own loading layer until this first route settles: tell it whether it
    // succeeded or failed (router.isReady rejects on a genuine navigation error).
    void appRouter.isReady().catch(() => undefined).finally(() => props?.onReady?.())
  } catch (error) {
    if (active === instance) active = undefined
    try {
      bestEffortCleanup(instance)
    } catch {
      // Preserve the start failure; rollback is best-effort.
    }
    throw error
  }
}

export async function bootstrap(): Promise<void> {
  if ((window as Window & { __POWERED_BY_QIANKUN__?: boolean }).__POWERED_BY_QIANKUN__) return
  await start()
}

export async function mount(props: MountProps): Promise<void> {
  if (active || pendingMount) throw new Error('GateX is already mounted or mounting')
  const pending = start(props)
  pendingMount = pending
  try {
    await pending
  } finally {
    if (pendingMount === pending) pendingMount = undefined
  }
}

export async function unmount(): Promise<void> {
  const pending = pendingMount
  if (pending) {
    try {
      await pending
    } catch {
      // start() already rolled back; the mount caller still receives the original failure.
    }
  }
  if (!active) return
  const current = active
  active = undefined
  bestEffortCleanup(current)
}

// A production build treats this entry only as a side effect: its exports never reach qiankun, so the
// lifecycle is exposed through the window[appName] fallback (`window.gatex` by default) instead.
const appName = (window as Window & { __GATEX_MICRO_APP_NAME__?: string }).__GATEX_MICRO_APP_NAME__ ?? 'gatex'
const qiankunWindow = window as Window & { __POWERED_BY_QIANKUN__?: boolean }

if (!qiankunWindow.__POWERED_BY_QIANKUN__) {
  void bootstrap()
} else {
  // A production build loads this module from index.html for its side effects only, so the
  // exports above do not reach qiankun (they do in `pnpm dev`). qiankun then reads the
  // lifecycles from window['<app name>'] of the sandbox: the Portal registers this app by name.
  ;(window as unknown as Record<string, unknown>)[appName] = { bootstrap, mount, unmount }
}
