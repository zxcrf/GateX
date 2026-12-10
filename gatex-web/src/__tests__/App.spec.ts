import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter, type RouteRecordRaw } from 'vue-router'
import App from '@/App.vue'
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

afterEach(cleanup)

describe('App layout in standalone and embedded modes', () => {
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
})
