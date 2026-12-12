import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { mockCatalogPublished, mockPlans } from '@/api/mock/subscriptionData'
import { routes } from '@/router/routes'
import PlanSubscriptionsView from '../PlanSubscriptionsView.vue'
import { $, $$, captureRequests, click, loginAs, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { tableRows, text } from './billingHelpers'

vi.setConfig({ testTimeout: 20000 })

/** 套餐订购 on its route, as the app declares it. */
async function openPage(url = '/platform/subscriptions', setup?: () => void) {
  const { pinia } = await loginAs('admin@gatex.dev', 0)
  // After the (state-resetting) login, before the page mounts.
  setup?.()
  const cap = captureRequests()
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/platform/subscriptions', component: PlanSubscriptionsView }] })
  await router.push(url)
  await router.isReady()
  mountReal(RouterView, { global: { plugins: [router, pinia] } })
  await flushPromises()
  return { router, cap, get: (re: RegExp) => cap.calls.filter((c) => c.method === 'GET' && re.test(c.url)) }
}

let page: Awaited<ReturnType<typeof openPage>>
let con: ReturnType<typeof spyConsole>
const toasts = () => useToast().toasts.value.map((x) => x.message)
const tabs = () => $$('[data-test=page-tabs] [role=tab]').map((t) => [t.textContent!.trim(), t.getAttribute('aria-selected')])
const cell = (r: Element, key: string): string => (r.querySelector(`[data-test=${key}]`)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const subRows = () => tableRows('subscriptions-table')
const planRows = () => tableRows('plan-table')
const planCells = () => planRows().map((r) => [cell(r, 'plan-row-tier'), cell(r, 'plan-row-name'), cell(r, 'plan-row-limits'), cell(r, 'plan-row-holders')])
const dialog = async (): Promise<HTMLElement> => {
  await waitFor(() => $$('[role=dialog]').length > 0)
  return $$('[role=dialog]').pop()!
}
const subsReady = () => waitFor(() => subRows().length > 0 && subRows().every((r) => !cell(r, 'sub-member').startsWith('账号 #')))

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  page?.cap.stop()
  con.restore()
  cleanup()
  vi.restoreAllMocks()
})

describe('套餐订购', () => {
  it('is its own page for the platform administrator only', () => {
    const r = routes.find((x) => x.path === '/platform/subscriptions')!
    expect(r.meta).toMatchObject({ titleKey: 'nav.planSubscriptions', access: 'member', roles: ['platform_admin'], layout: 'app' })
  })

  it('opens on 订购关系: the 订阅 tab of 账单 & 充值, whole (the list, its filters and its writes)', async () => {
    page = await openPage()
    expect(tabs()).toEqual([
      ['订购关系', 'true'],
      ['套餐管理', 'false']
    ])
    await subsReady()
    expect(subRows()).toHaveLength(5)
    expect(page.get(/\/admin\/subscriptions$/)).toHaveLength(1)
    for (const b of ['plans-open', 'assign-team-open', 'assign-open', 'member-filter', 'group-filter', 'status-filter']) expect($(`[data-test=${b}]`), b).not.toBeNull()
  })

  it('the 套餐 button opens 套餐管理 here (not the dialog); a tab starts clean', async () => {
    page = await openPage('/platform/subscriptions?status=revoked')
    await subsReady()
    expect(subRows()).toHaveLength(1)
    click($('[data-test=plans-open]'))
    await waitFor(() => !!$('[data-test=plans-panel]'))
    expect($$('[role=dialog]')).toHaveLength(0)
    expect(page.router.currentRoute.value.query).toEqual({ tab: 'plans' })
    expect(tabs().map((t) => t[1])).toEqual(['false', 'true'])
    // back to 订购关系: the filter of before is gone
    click($$('[data-test=page-tabs] [role=tab]')[0])
    await waitFor(() => !!$('[data-test=subscriptions]'))
    expect(page.router.currentRoute.value.query).toEqual({})
    await waitFor(() => subRows().length === 5)
  })

  it('套餐管理: the plans by tier with quota and holders; create (0 refused before the call), edit, reorder, disable, delete one never served', async () => {
    page = await openPage('/platform/subscriptions?tab=plans')
    await waitFor(() => planRows().length === 2)
    expect(page.get(/\/gatex\/admin\/subscription-plans$/)).toHaveLength(1)
    expect(text('[data-test=plans-panel]')).toContain('只差额度')
    expect(planCells()).toEqual([
      ['1', 'Plus', '日 不限 · 周 不限 · 月 ¥150.00', '1 人'],
      ['2', 'Pro', '日 ¥20.00 · 周 ¥100.00 · 月 ¥300.00', '1 人']
    ])
    // a plan in use cannot be deleted, only disabled; the lowest cannot go up, the highest not down
    expect($('[data-test=plan-delete]')).toBeNull()
    expect((planRows()[0].querySelector('[data-test=plan-up]') as HTMLButtonElement).disabled).toBe(true)
    expect((planRows()[1].querySelector('[data-test=plan-down]') as HTMLButtonElement).disabled).toBe(true)

    // create, in a dialog: 0 is refused before the call; empty is unlimited
    click($('[data-test=plan-add]'))
    const d = await dialog()
    expect(d.textContent).toContain('新建套餐')
    setInput($('#plan-name') as HTMLInputElement, 'Max')
    setInput($('#plan-daily') as HTMLInputElement, '0')
    click($('[data-test=plan-save]'))
    await waitFor(() => d.textContent!.includes('请输入大于 0 的金额（最多两位小数）'))
    const posts = () => page.cap.calls.filter((c) => c.method === 'POST' && c.url.endsWith('/subscription-plans'))
    expect(posts()).toHaveLength(0)
    setInput($('#plan-daily') as HTMLInputElement, '100')
    setInput($('#plan-monthly') as HTMLInputElement, '2000.5')
    click($('[data-test=plan-save]'))
    await waitFor(() => planRows().length === 3)
    await waitFor(() => $$('[role=dialog]').length === 0)
    expect(posts().map((c) => c.body)).toEqual([{ name: 'Max', daily_limit: 100, weekly_limit: null, monthly_limit: 2000.5 }])
    expect(toasts()).toContain('已新建套餐「Max」')
    expect(planCells()[2]).toEqual(['3', 'Max', '日 ¥100.00 · 周 不限 · 月 ¥2,000.50', '0 人'])

    // a name in use is refused by the server, in words; cancel closes the dialog
    click($('[data-test=plan-add]'))
    await dialog()
    setInput($('#plan-name') as HTMLInputElement, 'plus')
    click($('[data-test=plan-save]'))
    await waitFor(() => text('[data-test=plan-form-error]') === '已有同名套餐')
    click($('[data-test=plan-back]'))
    await waitFor(() => $$('[role=dialog]').length === 0)

    // edit: the form holds the plan; only what changed is sent (the limits as a whole)
    click(planRows()[0].querySelector('[data-test=plan-edit]'))
    expect((await dialog()).textContent).toContain('编辑「Plus」')
    expect(($('#plan-monthly') as HTMLInputElement).value).toBe('150')
    setInput($('#plan-weekly') as HTMLInputElement, '60')
    click($('[data-test=plan-save]'))
    await waitFor(() => page.cap.calls.some((c) => c.method === 'PATCH'))
    expect(page.cap.calls.find((c) => c.method === 'PATCH')!.body).toEqual({ limits: { daily_limit: null, weekly_limit: 60, monthly_limit: 150 } })
    await waitFor(() => planCells()[0][2] === '日 不限 · 周 ¥60.00 · 月 ¥150.00')

    // reorder: Max one up (between Plus and Pro); every plan is sent, lowest first
    click(planRows()[2].querySelector('[data-test=plan-up]'))
    await waitFor(() => planCells().map((r) => r[1]).join() === 'Plus,Max,Pro')
    expect(page.cap.calls.find((c) => c.url.endsWith('/reorder'))!.body).toEqual({ ids: [1, 3, 2] })

    // disable asks first; the plan stays (its holders keep it)
    click(planRows()[2].querySelector('[data-test=plan-disable]'))
    const c = await dialog()
    expect(c.textContent).toContain('已持有的成员不受影响')
    click([...c.querySelectorAll('button')].find((b) => b.textContent!.trim() === '停用'))
    await waitFor(() => !!planRows()[2]?.querySelector('[data-test=plan-row-disabled]'))
    expect(mockPlans().find((p) => p.name === 'Pro')!.disabled).toBe(true)
    // and is enabled again without a question
    click(planRows()[2].querySelector('[data-test=plan-enable]'))
    await waitFor(() => !planRows()[2]?.querySelector('[data-test=plan-row-disabled]'))
    expect(toasts()).toContain('已启用「Pro」')

    // a plan never served (no group: the catalog was not published when it was made) can be deleted
    mockCatalogPublished(false)
    click($('[data-test=plan-add]'))
    await dialog()
    setInput($('#plan-name') as HTMLInputElement, 'Ultra')
    click($('[data-test=plan-save]'))
    await waitFor(() => planRows().length === 4)
    const ultra = planRows()[3]
    expect(cell(ultra, 'plan-row-not-ready')).toBe('待就绪')
    expect(ultra.querySelector('[data-test=plan-holders-link]')).toBeNull()
    click(ultra.querySelector('[data-test=plan-delete]'))
    const del = await dialog()
    click([...del.querySelectorAll('button')].find((b) => b.textContent!.trim() === '删除'))
    await waitFor(() => planRows().length === 3)
    expect(toasts()).toContain('已删除「Ultra」')
  })

  it('a plan\'s holders open 订购关系 filtered to it (active only)', async () => {
    page = await openPage('/platform/subscriptions?tab=plans')
    await waitFor(() => planRows().length === 2)
    click(planRows()[0].querySelector('[data-test=plan-holders-link]'))
    await waitFor(() => !!$('[data-test=subscriptions]'))
    expect(page.router.currentRoute.value.query).toEqual({ group: '42', status: 'active' })
    await waitFor(() => page.get(/\/admin\/subscriptions$/).some((c) => c.params.group_id === 42 && c.params.status === 'active'))
    await subsReady()
    expect(subRows().map((r) => [cell(r, 'sub-group'), cell(r, 'sub-status')])).toEqual([['Plus', '生效中']])
    expect($('[data-test=group-filter] button')!.textContent).toContain('Plus')
    expect($('[data-test=status-filter] button')!.textContent).toContain('生效中')
  })

  it('plans that cannot be read say so with a retry', async () => {
    page = await openPage('/platform/subscriptions?tab=plans', () => setMockFault({ method: 'GET', path: '/gatex/admin/subscription-plans', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=list-error]'))
    expect(($('[data-test=plan-add]') as HTMLButtonElement).disabled).toBe(true)
    click($('[data-test=list-error] button'))
    await waitFor(() => planRows().length === 2)
  })
})
