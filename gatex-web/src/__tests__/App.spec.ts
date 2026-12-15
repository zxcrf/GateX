import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter, type RouteRecordRaw } from 'vue-router'
import App from '@/App.vue'
import { installRouteFeedback, routeFeedback } from '@/router/routeFeedback'
import { cleanup, mountReal } from '@/components/base/__tests__/real'

const Page = { template: '<div data-test="page" />' }
const routes: RouteRecordRaw[] = [
  { path: '/app', component: Page, meta: { layout: 'app' } },
  { path: '/auth', component: Page, meta: { layout: 'auth' } },
  { path: '/blank', component: Page, meta: { layout: 'blank' } }
]

async function render(path: string, embedded: boolean) {
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push(path)
  await router.isReady()
  const wrapper = mountReal(App, {
    props: { embedded },
    global: {
      plugins: [router],
      stubs: {
        AppLayout: { template: '<div data-test="app-layout"><slot /></div>' },
        AuthLayout: { template: '<div data-test="auth-layout"><slot /></div>' },
        GxToastHost: true
      }
    }
  })
  await flushPromises()
  return wrapper
}

afterEach(() => {
  cleanup()
  routeFeedback.state.value = 'idle'
})

describe('App layout in standalone and embedded modes', () => {
  it.each([
    { embedded: true, position: 'absolute' },
    { embedded: false, position: 'fixed' }
  ])('loading state covers the page with a plain white overlay and three breathing dots (embedded=$embedded)', async ({ embedded, position }) => {
    routeFeedback.state.value = 'loading'
    const wrapper = await render('/app', embedded)
    const loading = wrapper.find('[data-test=gatex-route-loading]')
    expect(loading.exists()).toBe(true)
    expect(loading.attributes('role')).toBe('status')
    const classes = loading.classes()
    expect(classes).toContain(position)
    expect(classes).toContain('inset-0')
    expect(classes).toContain('bg-white')
    // the indicator stands alone on the white field: no capsule and no progress bar around it
    for (const capsuleClass of ['bg-surface', 'shadow-popover', 'rounded-full']) {
      expect(loading.html(), capsuleClass).not.toContain(capsuleClass)
    }
    expect(loading.find('.gatex-route-progress').exists()).toBe(false)
    expect(loading.find('.gx-spinner').exists()).toBe(false)
    // three brand-gradient dots breathe in a staggered wave
    const dots = loading.findAll('.gatex-route-loading-dot')
    expect(dots).toHaveLength(3)
    expect(dots.map((d) => (d.element as HTMLElement).style.animationDelay)).toEqual(['0s', '0.15s', '0.3s'])
    // the accessible label of the status region survives the decorative dots
    expect(loading.text()).toBe('加载中')
  })

  it.each([
    { path: '/app', embedded: false, app: true, auth: false },
    { path: '/auth', embedded: false, app: false, auth: true },
    { path: '/blank', embedded: false, app: false, auth: false },
    { path: '/app', embedded: true, app: false, auth: false },
    { path: '/auth', embedded: true, app: false, auth: false },
    { path: '/blank', embedded: true, app: false, auth: false }
  ])('$path with embedded=$embedded', async ({ path, embedded, app, auth }) => {
    const wrapper = await render(path, embedded)
    expect(wrapper.find('[data-test="app-layout"]').exists()).toBe(app)
    expect(wrapper.find('[data-test="auth-layout"]').exists()).toBe(auth)
    expect(wrapper.find('[data-test="page"]').exists()).toBe(true)
  })

  it('leaves the first route uncovered when its loading state is skipped', async () => {
    let release: (() => void) | undefined
    const SlowPage = { template: '<div data-test="page" />' }
    const slowRouter = createRouter({
      history: createMemoryHistory(),
      routes: [
        {
          path: '/slow',
          component: () => new Promise<typeof SlowPage>((resolve) => { release = () => resolve(SlowPage) }),
          meta: { layout: 'app' }
        }
      ]
    })
    const remove = installRouteFeedback(slowRouter, { skipFirstNavigation: true })

    // the first navigation is still loading its chunk: the state must stay idle so the host covers it
    const pushing = slowRouter.push('/slow')
    await vi.waitFor(() => expect(release).toBeTypeOf('function')) // wait until the chunk starts loading
    expect(routeFeedback.state.value).toBe('idle')
    release!()
    await pushing
    await slowRouter.isReady()

    const wrapper = mountReal(App, {
      props: { embedded: true },
      global: {
        plugins: [slowRouter],
        stubs: {
          AppLayout: { template: '<div data-test="app-layout"><slot /></div>' },
          AuthLayout: { template: '<div data-test="auth-layout"><slot /></div>' },
          GxToastHost: true
        }
      }
    })
    await flushPromises()
    expect(wrapper.find('[data-test=gatex-route-loading]').exists()).toBe(false)
    expect(wrapper.find('[data-test=page]').exists()).toBe(true)
    remove()
  })
})
