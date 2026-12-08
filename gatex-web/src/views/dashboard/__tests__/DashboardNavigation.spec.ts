import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { routes } from '@/router/routes'
import { $, $$, click, loginAs, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 20000 })

let con: ReturnType<typeof spyConsole>
beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  con.restore()
  cleanup()
})

const title = () => ($('[data-test=drill-title]')?.textContent ?? '').replace(/\s+/g, ' ').trim()

describe('the dashboard\'s drill-downs are routes of the app, not paths that something else catches', () => {
  it('home -> model -> home -> user -> user x model -> user -> home, by the real routes (names and rendered pages)', async () => {
    const { pinia } = await loginAs('admin@gatex.dev', 0)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=hour')
    await router.isReady()
    mountReal(RouterView, { global: { plugins: [router, pinia] } })
    expect(router.currentRoute.value.name).toBe('platform-dashboard')
    await waitFor(() => !!$('[data-test=dash-model-link]') && !!$('[data-test=ranking-open-user]'))

    click($$('[data-test=dash-model-link]').find((e) => e.textContent === 'gpt-5'))
    await waitFor(() => router.currentRoute.value.name === 'platform-dashboard-model' && title() === 'gpt-5')
    expect(router.currentRoute.value.query.model).toBe('gpt-5')

    // the way back is the path's first step
    expect($('[data-test=page-back]')).toBeNull()
    click($('[data-test=dash-breadcrumbs] a'))
    await waitFor(() => router.currentRoute.value.name === 'platform-dashboard' && !!$('[data-test=ranking-open-user]'))
    expect(router.currentRoute.value.query).toMatchObject({ start: '2026-11-20T00:00', end: '2026-11-21T00:00', granularity: 'hour' })

    click($$('[data-test=ranking-open-user]').find((e) => e.textContent === 'Alice'))
    await waitFor(() => router.currentRoute.value.name === 'platform-dashboard-user' && title() === 'Alice')
    expect(router.currentRoute.value.params.userId).toBe('1002')

    await waitFor(() => !!$('[data-test=dash-model-link]'))
    click($$('[data-test=dash-model-link]').find((e) => e.textContent === 'claude-sonnet-4-5'))
    await waitFor(() => router.currentRoute.value.name === 'platform-dashboard-user-model' && title() === 'claude-sonnet-4-5')

    click($('[data-test=page-back]'))
    await waitFor(() => router.currentRoute.value.name === 'platform-dashboard-user' && title() === 'Alice')
    click($$('[data-test=dash-breadcrumbs] a')[0])
    await waitFor(() => router.currentRoute.value.name === 'platform-dashboard')
    await flushPromises()
  })

  it('a team member is not let into a drill-down (the platform administrator\'s only): the routes carry the role', () => {
    for (const name of ['platform-dashboard-model', 'platform-dashboard-user', 'platform-dashboard-user-model']) {
      expect(routes.find((r) => r.name === name)?.meta?.roles).toEqual(['platform_admin'])
    }
  })
})
