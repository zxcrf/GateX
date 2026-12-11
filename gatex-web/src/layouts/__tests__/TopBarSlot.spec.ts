import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import DashboardTabs from '@/views/dashboard/DashboardTabs.vue'
import AppLayout from '../AppLayout.vue'
import TopBarSlot from '../TopBarSlot.vue'
import { $, $$, loginAs, waitFor } from '../../views/team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
})

/** A page that puts a control of its own in the top bar, and something of its own in place. */
const Page = defineComponent({
  render: () => h('div', { 'data-test': 'page' }, [h(TopBarSlot, null, () => h('b', { 'data-test': 'slotted' }, 'x'))])
})

async function mountIn(layout: boolean, component = Page, path = '/page', email = 'alice@gatex.dev') {
  const { pinia } = await loginAs(email, 0)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component, meta: { titleKey: 'nav.dashboard' } }] })
  await router.push(path)
  const plugins = { global: { plugins: [router, pinia] } }
  if (layout) mountReal(defineComponent({ render: () => h(AppLayout, null, () => h(RouterView)) }), plugins)
  else mountReal(RouterView, plugins)
  await flushPromises()
}

describe('a page\'s own control at the right of the top bar', () => {
  it('in the app layout it stands in the top bar, before the bell, and not in the page', async () => {
    await mountIn(true)
    await waitFor(() => !!$('header [data-test=topbar-slot] [data-test=slotted]'))
    expect($('[data-test=page] [data-test=slotted]')).toBeNull()
    const slot = $('header [data-test=topbar-slot]')!
    expect(!!(slot.compareDocumentPosition($('header [data-test=bell]')!) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true)
  })

  it('outside the app layout it stays where the page put it', async () => {
    await mountIn(false)
    expect($('[data-test=slotted]')).not.toBeNull()
    expect($('header')).toBeNull()
  })

  it('仪表盘: 全平台 / 团队 / 我的 at the right of the top bar', async () => {
    await mountIn(true, DashboardTabs as never, '/platform/dashboard', 'admin@gatex.dev')
    await waitFor(() => !!$('header [data-test=dashboard-tabs]'))
    expect($$('header [data-test=dashboard-tabs] a').map((a) => [a.textContent!.trim(), a.getAttribute('aria-current')])).toEqual([
      ['全平台', 'page'],
      ['团队', null],
      ['我的', null]
    ])
  })
})
