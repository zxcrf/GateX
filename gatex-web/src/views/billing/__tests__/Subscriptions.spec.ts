import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { mockGrantTeamGroup } from '@/api/mock/teamData'
import { extendSubscription } from '@/api/subscriptions'
import { setUserStatus } from '@/api/admin'
import { MOCK_PRO_GROUP_ID, mockAddSubscription, mockCatalogPublished, mockExtendBackoff, mockPlans, mockSubscriptionRows } from '@/api/mock/subscriptionData'
import TeamGroupsDialog from '@/views/team/TeamGroupsDialog.vue'
import { $, $$, click, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { openBilling, tableRows, text } from './billingHelpers'

vi.setConfig({ testTimeout: 20000 })

let page: Awaited<ReturnType<typeof openBilling>>
let con: ReturnType<typeof spyConsole>
const toasts = () => useToast().toasts.value.map((x) => x.message)
const listCalls = () => page.get(/\/admin\/subscriptions$/)
const writes = (suffix: string) => page.cap.calls.filter((c) => c.method === 'POST' && c.url.endsWith(suffix))
const putGroups = () => page.cap.calls.filter((c) => c.method === 'PUT' && c.url.endsWith('/groups'))
const rows = () => tableRows('subscriptions-table')
const cell = (r: Element, key: string): string => (r.querySelector(`[data-test=${key}]`)?.textContent ?? '').replace(/\s+/g, ' ').trim()
/** The row of one member and group (by the names the page shows). */
const rowOf = (who: string, group: string): HTMLElement => rows().find((r) => cell(r, 'sub-member').includes(who) && cell(r, 'sub-group').startsWith(group)) as HTMLElement
const idle = () => !$('[data-test=subscriptions-table]')!.hasAttribute('aria-busy') || $('[data-test=subscriptions-table]')!.getAttribute('aria-busy') === 'false'
const dialog = async (): Promise<HTMLElement> => {
  await waitFor(() => $$('[role=dialog]').length > 0)
  return $$('[role=dialog]').pop()!
}
const dialogGone = () => waitFor(() => $$('[role=dialog]').length === 0)
/** 重置用量 and 撤销 sit behind the row's ⋮ (AIStack: one inline action, the rest in the menu). */
async function rowMenu(r: HTMLElement, key: 'sub-reset' | 'sub-revoke') {
  click(r.querySelector('[data-test=sub-more]'))
  await waitFor(() => !!$(`[role=menu] [data-test=${key}]`))
  click($(`[role=menu] [data-test=${key}]`))
}

async function open(url = '/billing/all?tab=subscriptions', setup?: () => void | Promise<void>) {
  page = await openBilling('admin@gatex.dev', url, 0, setup)
  await waitFor(() => rows().length > 0 || !!$('[data-test=list-error], [data-test=list-empty], [data-test=list-no-results]'))
  await waitFor(() => rows().every((r) => !cell(r, 'sub-member').startsWith('账号 #')) || rows().length === 0)
  await flushPromises()
  return page
}

/** Types into the search of a member select that is open and picks the option whose text contains `label`. */
async function pickMember(root: string, query: string, label: string) {
  click($(`${root} button`))
  await waitFor(() => !!$('.select-search-input'))
  setInput($('.select-search-input') as HTMLInputElement, query)
  await waitFor(() => $$('[role=option]').some((o) => o.textContent!.includes(label)))
  click($$('[role=option]').find((o) => o.textContent!.includes(label)))
}
async function pickFrom(root: string, label: string) {
  click($(`${root} button`))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.trim() === label))
}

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

describe('账单 & 充值 · 订阅', () => {
  it('the list: one call, newest first, every row named by the resolver (one lookup), with status, limits, usage and expiry', async () => {
    await open()
    expect(listCalls()).toHaveLength(1)
    expect(listCalls()[0].params).toMatchObject({ page: 1 })
    expect(page.get(/\/native-users\/resolve$/)).toHaveLength(1)
    // the teams are read once for the page (the dialogs share them), the plans once, the rows' plan changes once
    expect(page.get(/\/gatex\/team\/teams$/)).toHaveLength(1)
    expect(page.get(/\/gatex\/admin\/subscription-plans$/)).toHaveLength(1)
    expect(page.get(/\/gatex\/admin\/subscription-changes$/)).toHaveLength(1)
    // nothing chosen reads as "all", not as an empty choice
    expect($('[data-test=group-filter] button')!.textContent).toContain('全部套餐')
    expect($('[data-test=status-filter] button')!.textContent).toContain('全部状态')
    expect($('[data-test=member-filter] button')!.textContent).toContain('全部成员')
    expect(rows()).toHaveLength(5)
    // newest first (the first four were made ten days ago, in order; the lapsed one forty days ago)
    expect(rows().map((r) => [cell(r, 'sub-member'), cell(r, 'sub-group'), cell(r, 'sub-status')])).toEqual([
      ['Alice研发中心', 'Plus', '已暂停'],
      ['Dave研发中心', 'Pro', '已撤销'],
      ['Carol平台组', 'Plus', '生效中'],
      ['Alice平台组', 'Pro', '生效中'],
      ['Carol平台组', 'Pro', '已过期']
    ])
    expect(cell(rows()[1], 'sub-notes')).toBe('误分配')
    expect(cell(rows()[3], 'sub-notes')).toBe('研发月度')
    const claude = rowOf('Alice平台组', 'Pro')
    expect(cell(claude, 'sub-daily')).toBe('¥4.50 / ¥20.00')
    expect(cell(claude, 'sub-weekly')).toBe('¥31.20 / ¥100.00')
    expect(cell(claude, 'sub-monthly')).toBe('¥88.80 / ¥300.00')
    // a group with no daily or weekly limit says so; the month is limited
    const openai = rowOf('Carol平台组', 'Plus')
    expect(cell(openai, 'sub-daily')).toBe('不限')
    expect(cell(openai, 'sub-monthly')).toBe('¥20.25 / ¥150.00')
    // a lapsed subscription's expiry is flagged; a revoked one says since when
    expect(rowOf('Carol平台组', 'Pro').querySelector('[data-test=sub-expires]')!.className).toContain('text-danger-500')
    expect(cell(rows()[1], 'sub-revoked-at')).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} 撤销$/)
    // the real e-mail and the synthetic one are never shown
    expect(document.body.textContent).not.toContain('@gatex.dev')
  })

  it('status, group and member are asked of the server and kept in the URL; a filter that matches nothing says so', async () => {
    await open()
    await pickFrom('[data-test=status-filter]', '已撤销')
    await waitFor(() => listCalls().some((c) => c.params.status === 'revoked'))
    await waitFor(() => rows().length === 1)
    expect(cell(rows()[0], 'sub-status')).toBe('已撤销')
    expect(page.router.currentRoute.value.query).toMatchObject({ tab: 'subscriptions', status: 'revoked' })
    await pickFrom('[data-test=status-filter]', '全部状态')
    await pickFrom('[data-test=group-filter]', 'Plus')
    await waitFor(() => listCalls().some((c) => c.params.group_id === 42))
    await waitFor(() => rows().length === 2 && idle())
    expect(rows().every((r) => cell(r, 'sub-group').startsWith('Plus'))).toBe(true)
    // a member: the select lists member rows found by name, the removed ones too (a filter looks at history)
    await pickFrom('[data-test=group-filter]', '全部套餐')
    await pickMember('[data-test=member-filter]', 'carol', 'Carol')
    await waitFor(() => listCalls().some((c) => c.params.user_id === 1010))
    await waitFor(() => rows().length === 2 && idle())
    expect(rows().every((r) => cell(r, 'sub-member').startsWith('Carol'))).toBe(true)
    await pickFrom('[data-test=status-filter]', '已暂停')
    await waitFor(() => !!$('[data-test=list-no-results]'))
  })

  it('a member in the URL is named in the filter (not a bare number) and filters the list', async () => {
    await open('/billing/all?tab=subscriptions&user=1010')
    expect(listCalls()[0].params.user_id).toBe(1010)
    await waitFor(() => $('[data-test=member-filter] button')!.textContent!.includes('Carol'))
    expect(rows()).toHaveLength(2)
  })

  it('assign: a member found by name, a plan (by tier, with its quota), a term; one call, then the list shows it', async () => {
    await open()
    click($('[data-test=assign-open]'))
    await dialog()
    // the plans by tier, each with its quota
    click($('[data-test=assign-plan] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['Plus', 'Pro'])
    click($$('[role=option]').find((o) => o.textContent!.trim() === 'Pro'))
    await waitFor(() => !!$('[data-test=assign-plan-limits]'))
    expect(text('[data-test=assign-plan-limits]')).toBe('日 ¥20.00 · 周 ¥100.00 · 月 ¥300.00')
    // the rule is said before anything is sent
    expect(text('[data-test=assign-rule]')).toContain('分配更高的套餐立即生效')
    await pickMember('[data-test=assign-member]', 'bob', 'Bob')
    setInput($('#sub-assign-days') as HTMLInputElement, '45')
    setInput($('#sub-assign-notes') as HTMLInputElement, '试用')
    click($('[data-test=assign-save]'))
    await dialogGone()
    expect(writes('/assign')).toHaveLength(1)
    expect(writes('/assign')[0].url).toMatch(/\/gatex\/admin\/subscription-plans\/2\/assign$/)
    expect(writes('/assign')[0].body).toEqual({ user_ids: [1004], validity_days: 45, notes: '试用' })
    await waitFor(() => toasts().some((m) => m.startsWith('已开通「Pro」，')))
    await waitFor(() => rows().length === 6 && !!rowOf('Bob平台组', 'Pro'))
    expect(cell(rowOf('Bob平台组', 'Pro'), 'sub-status')).toBe('生效中')
    // the member sees it in the own bill: the same upstream user row, on the plan's group
    expect(mockSubscriptionRows().some((r) => r.user_id === 1004 && r.group_id === MOCK_PRO_GROUP_ID)).toBe(true)
  })

  it('assign: nothing is sent without a member, a plan and a whole number of days; a member who cannot take one is listed greyed with the reason', async () => {
    await open()
    click($('[data-test=assign-open]'))
    await dialog()
    click($('[data-test=assign-save]'))
    await waitFor(() => $$('[role=dialog]').pop()!.textContent!.includes('请选择成员'))
    expect($$('[role=dialog]').pop()!.textContent).toContain('请选择套餐')
    setInput($('#sub-assign-days') as HTMLInputElement, '0')
    click($('[data-test=assign-save]'))
    await waitFor(() => $$('[role=dialog]').pop()!.textContent!.includes('有效期需为 1 至 36500 的整数'))
    expect(writes('/assign')).toHaveLength(0)
    // a disabled member (Erin) is there, greyed, with her state; a removed one (Frank) is not offered at all
    click($('[data-test=assign-member] button'))
    await waitFor(() => !!$('.select-search-input'))
    setInput($('.select-search-input') as HTMLInputElement, 'erin')
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.includes('Erin')))
    const erin = $$('[role=option]').find((o) => o.textContent!.includes('Erin'))!
    expect(erin.textContent).toContain('已停用')
    expect(erin.getAttribute('aria-disabled')).toBe('true')
    setInput($('.select-search-input') as HTMLInputElement, 'frank')
    await waitFor(() => $$('[role=option]').every((o) => !o.textContent!.includes('Erin')))
    expect($$('[role=option]').some((o) => o.textContent!.includes('Frank'))).toBe(false)
  })

  it('assign: a plan that cannot be given (disabled, or not ready before the first publication) is listed off with why; with none the buttons say so', async () => {
    await open('/billing/all?tab=subscriptions', () => {
      mockPlans()[1].disabled = true
      mockPlans().push({ ...mockPlans()[0], id: 9, name: 'Max', tier: 3, group_name: 'gatex-public-sub-9', group_id: null })
    })
    click($('[data-test=assign-open]'))
    await dialog()
    click($('[data-test=assign-plan] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => [o.textContent!.trim(), o.getAttribute('aria-disabled')])).toEqual([
      ['Plus', 'false'],
      ['Pro（已停用）', 'true'],
      ['Max（待就绪）', 'true']
    ])
    cleanup()
    page.cap.stop()
    // no plan that can be given: the assign buttons are off and say what to do
    await open('/billing/all?tab=subscriptions', () => {
      for (const p of mockPlans()) p.disabled = true
    })
    expect(($('[data-test=assign-open]') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=assign-open]')!.getAttribute('title')).toContain('还没有可分配的套餐')
    expect(($('[data-test=assign-team-open]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('assign: a higher plan upgrades now (the old one ends and says by what); a lower one is scheduled for the end of the term, shown on it, and can be canceled; a replaced subscription cannot be restored', async () => {
    await open()
    const assignCarol = async (plan: string) => {
      click($('[data-test=assign-open]'))
      await dialog()
      await pickFrom('[data-test=assign-plan]', plan)
      await pickMember('[data-test=assign-member]', 'carol', 'Carol')
      click($('[data-test=assign-save]'))
      await dialogGone()
    }
    // Carol holds Plus (three days left): Pro is an upgrade, now
    await assignCarol('Pro')
    await waitFor(() => toasts().some((m) => m.startsWith('已升级为「Pro」，原套餐已结束')))
    const plusRow = () => rows().find((r) => cell(r, 'sub-member').includes('Carol') && cell(r, 'sub-group').startsWith('Plus')) as HTMLElement
    // her lapsed Pro is renewed (upstream keeps one row per member and group), the Plus one ends
    await waitFor(() => idle() && rows().length === 5 && cell(plusRow(), 'sub-status') === '已撤销')
    await waitFor(() => cell(plusRow(), 'sub-change-applied') === '已升级为「Pro」')
    const proRow = () => rows().find((r) => cell(r, 'sub-member').includes('Carol') && cell(r, 'sub-group').startsWith('Pro') && cell(r, 'sub-status') === '生效中') as HTMLElement
    expect(proRow()).toBeTruthy()

    // Plus again: a downgrade, at the end of the Pro term; Carol keeps Pro until then
    useToast().clear()
    await assignCarol('Plus')
    await waitFor(() => toasts().some((m) => m.startsWith('已安排在 ') && m.includes('降为「Plus」')))
    await waitFor(() => !!proRow()?.querySelector('[data-test=sub-change-pending]'))
    expect(cell(proRow(), 'sub-change-pending')).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} 降为「Plus」取消降级$/)
    expect(cell(proRow(), 'sub-status')).toBe('生效中')

    // canceled: said first, then gone from the row
    click(proRow().querySelector('[data-test=sub-change-cancel]'))
    const d = await dialog()
    expect(d.textContent).toContain('该成员保持现在的套餐直到到期')
    click([...d.querySelectorAll('button')].find((b) => b.textContent!.trim() === '取消降级'))
    await dialogGone()
    await waitFor(() => toasts().includes('已取消降级'))
    await waitFor(() => idle() && !proRow().querySelector('[data-test=sub-change-pending]'))
    expect(page.cap.calls.filter((c) => c.method === 'DELETE' && /\/gatex\/admin\/subscription-changes\/\d+$/.test(c.url))).toHaveLength(1)

    // the Plus subscription the upgrade replaced stays replaced
    click(plusRow().querySelector('[data-test=sub-restore]'))
    const r = await dialog()
    click([...r.querySelectorAll('button')].find((b) => b.textContent!.trim() === '恢复'))
    await dialogGone()
    await waitFor(() => toasts().includes('这份订阅已被套餐变更替换，不能恢复'))
    expect(page.cap.calls.some((c) => c.method === 'POST' && /\/gatex\/admin\/subscriptions\/\d+\/restore$/.test(c.url))).toBe(true)
  })

  it('extend: days and a direction; the preview is the new expiry; the call carries an Idempotency-Key, kept for a retry of the same days, fresh for other days', async () => {
    await open()
    const row = rowOf('Alice平台组', 'Pro')
    const before = cell(row, 'sub-expires')
    click(row.querySelector('[data-test=sub-extend]'))
    await dialog()
    expect(text('[data-test=extend-preview]')).toMatch(/^调整后到期：\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)
    setInput($('#sub-extend-days') as HTMLInputElement, '0')
    click($('[data-test=extend-save]'))
    await waitFor(() => $$('[role=dialog]').pop()!.textContent!.includes('天数需为 1 至 36500 的整数'))
    expect(writes('/extend')).toHaveLength(0)
    // a server failure (no answer to count on): the same submission again reuses the key
    setMockFault({ method: 'POST', path: '/admin/subscriptions/:id/extend', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    setInput($('#sub-extend-days') as HTMLInputElement, '10')
    click($('[data-test=extend-save]'))
    await waitFor(() => !!$('[data-test=extend-error]'))
    // (the first failure above and this one: two attempts with the same days)
    setMockFault({ method: 'POST', path: '/admin/subscriptions/:id/extend', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=extend-save]'))
    await waitFor(() => writes('/extend').length === 2 && !($('[data-test=extend-save]') as HTMLElement).hasAttribute('aria-busy'))
    // other days are another submission: a fresh key
    setInput($('#sub-extend-days') as HTMLInputElement, '11')
    click($('[data-test=extend-save]'))
    await dialogGone()
    const keys = writes('/extend').map((c) => c.headers['Idempotency-Key'])
    expect(keys).toHaveLength(3)
    expect(keys[0]).toBeTruthy()
    expect(keys[0]).toBe(keys[1])
    expect(keys[2]).toBeTruthy()
    expect(keys[2]).not.toBe(keys[0])
    expect(writes('/extend').map((c) => c.body)).toEqual([{ days: 10 }, { days: 10 }, { days: 11 }])
    expect(toasts()).toContain('已调整到期时间')
    await waitFor(() => cell(rowOf('Alice平台组', 'Pro'), 'sub-expires') !== before)
  })

  it('extend: shortening is a direction; an expired subscription cannot be shortened (the radio is off and says why); a shortening to the past is refused in words', async () => {
    await open()
    click(rowOf('Carol平台组', 'Pro').querySelector('[data-test=sub-extend]'))
    await dialog()
    expect(($('[data-test=extend-shorten]') as HTMLInputElement).disabled).toBe(true)
    expect(text('[data-test=extend-lapsed]')).toBe('已过期的订阅不能缩短，只能延长（从现在起算）')
    click($('.modal-content button, [role=dialog] button'))
    await dialogGone()
    click(rowOf('Alice平台组', 'Pro').querySelector('[data-test=sub-extend]'))
    await dialog()
    click($('[data-test=extend-shorten]'))
    setInput($('#sub-extend-days') as HTMLInputElement, '60') // 20 days are left
    click($('[data-test=extend-save]'))
    await waitFor(() => !!$('[data-test=extend-error]'))
    expect(text('[data-test=extend-error]')).toBe('调整后订阅会立即到期：剩余天数必须大于 0')
    expect(writes('/extend')[0].body).toEqual({ days: -60 })
    expect($$('[role=dialog]')).toHaveLength(1)
  })

  it('reset: the periods with usage start ticked; none ticked is a button that is off with its reason; the call names the periods', async () => {
    await open()
    await rowMenu(rowOf('Carol平台组', 'Plus'), 'sub-reset')
    await dialog()
    // only the month has usage on this one
    expect(($('[data-test=reset-daily]') as HTMLInputElement).checked).toBe(false)
    expect(($('[data-test=reset-monthly]') as HTMLInputElement).checked).toBe(true)
    click($('[data-test=reset-monthly]'))
    await waitFor(() => ($('[data-test=reset-save]') as HTMLButtonElement).disabled)
    expect($('[data-test=reset-save]')!.getAttribute('title')).toBe('请至少选择一个周期')
    click($('[data-test=reset-daily]'))
    click($('[data-test=reset-weekly]'))
    await waitFor(() => !($('[data-test=reset-save]') as HTMLButtonElement).disabled)
    click($('[data-test=reset-save]'))
    await dialogGone()
    expect(writes('/reset-quota')[0].body).toEqual({ daily: true, weekly: true, monthly: false })
    expect(toasts()).toContain('已重置用量')
  })

  it('revoke: a confirmation that says what follows; the row becomes 已撤销 and can be restored; a restore that clashes with a newer subscription is refused in words', async () => {
    await open()
    await rowMenu(rowOf('Alice平台组', 'Pro'), 'sub-revoke')
    const d = await dialog()
    expect(d.textContent).toContain('撤销「Alice · 平台组」的订阅「Pro」')
    expect(d.textContent).toContain('密钥会立即无法使用')
    expect(writes('/revoke')).toHaveLength(0)
    click([...d.querySelectorAll('button')].find((b) => b.textContent!.trim() === '撤销'))
    await dialogGone()
    await waitFor(() => cell(rowOf('Alice平台组', 'Pro'), 'sub-status') === '已撤销')
    expect(toasts()).toContain('已撤销订阅')
    expect(rowOf('Alice平台组', 'Pro').querySelector('[data-test=sub-more]')).toBeNull()
    click(rowOf('Alice平台组', 'Pro').querySelector('[data-test=sub-restore]'))
    const r = await dialog()
    expect(r.textContent).toContain('恢复「Alice · 平台组」的订阅「Pro」')
    click([...r.querySelectorAll('button')].find((b) => b.textContent!.trim() === '恢复'))
    await dialogGone()
    await waitFor(() => cell(rowOf('Alice平台组', 'Pro'), 'sub-status') === '生效中')
    expect(toasts()).toContain('已恢复订阅')
    // Dave's revoked Pro subscription: a new one was made meanwhile, so the old one cannot come back
    mockAddSubscription({ user_id: 1011, group_id: MOCK_PRO_GROUP_ID, notes: '新的' })
    click($('[data-test=sub-restore]'))
    const c = await dialog()
    click([...c.querySelectorAll('button')].find((b) => b.textContent!.trim() === '恢复'))
    await dialogGone()
    await waitFor(() => toasts().includes('该成员已有此分组的另一份订阅，无法恢复'))
  })

  it('a write that fails leaves the list as the server has it (the other row actions wait for it)', async () => {
    await open()
    setMockFault({ method: 'POST', path: '/admin/subscriptions/:id/revoke', status: 404, body: { code: 404, message: 'x', reason: 'SUBSCRIPTION_NOT_FOUND' }, times: 1 })
    await rowMenu(rowOf('Alice平台组', 'Pro'), 'sub-revoke')
    const d = await dialog()
    click([...d.querySelectorAll('button')].find((b) => b.textContent!.trim() === '撤销'))
    await dialogGone()
    await waitFor(() => toasts().includes('订阅不存在，列表已过期'))
    await waitFor(() => idle() && rows().length === 5)
    expect(cell(rowOf('Alice平台组', 'Pro'), 'sub-status')).toBe('生效中')
  })

  it('by team: every active member of the team gets the plan by the rules; the count is shown first; the result counts what happened, with each failure by name', async () => {
    await open()
    await openTeamDialog('平台组', 'Plus')
    await waitFor(() => /位有效成员/.test(text('[data-test=team-members]')))
    // the members of 平台组 (the team itself): Alice (holds Pro), Bob, Carol (holds Plus) and Newbie
    expect(text('[data-test=team-members]')).toBe('该团队有 4 位有效成员（不含下级团队），将逐一按规则分配')
    expect(page.get(/\/gatex\/team\/teams\/3\/members$/)[0].params).toMatchObject({ status: 'active', page_size: 100 })
    click($('[data-test=team-save]'))
    await waitFor(() => !!$('[data-test=team-result]'))
    expect(writes('/assign')).toHaveLength(1)
    const body = writes('/assign')[0].body as { user_ids: number[]; validity_days: number }
    expect(writes('/assign')[0].url).toMatch(/\/subscription-plans\/1\/assign$/)
    expect(body.validity_days).toBe(30)
    expect(body.user_ids).toHaveLength(4)
    // Bob and Newbie opened, Carol's Plus extended, Alice's Pro goes down to Plus at its end
    expect(text('[data-test=team-result-counts]')).toBe('开通 2 位，续期 1 位，升级 0 位，预约降级 1 位，失败 0 位')
    expect($('[data-test=team-failures]')).toBeNull()
    click($('[data-test=team-done]'))
    await dialogGone()
    await waitFor(() => idle() && rows().length === 7)
  })

  it('by team: a failure is listed by name with its reason in words, and a team with no active member cannot be assigned (the button says why)', async () => {
    await open()
    click($('[data-test=assign-team-open]'))
    await dialog()
    await pickFrom('[data-test=team-plan]', 'Plus')
    click($('[data-test=team-team] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.includes('市场部')))
    // 市场部 has one member and he is disabled: nothing to assign
    await waitFor(() => text('[data-test=team-members]') === '该团队没有有效成员（不含下级团队），无法分配')
    expect(($('[data-test=team-save]') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=team-save]')!.getAttribute('title')).toBe('该团队没有有效成员（不含下级团队），无法分配')
    click($('[data-test=team-team] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.includes('平台组')))
    await waitFor(() => /位有效成员/.test(text('[data-test=team-members]')))
    setMockFault({
      method: 'POST',
      path: '/gatex/admin/subscription-plans/:id/assign',
      body: { code: 0, message: 'success', data: { items: [{ user_id: 1003, action: 'assigned', subscription_id: 99 }, { user_id: 1004, action: 'failed', error: 'not a GateX member' }, { user_id: 1010, action: 'failed', error: 'subscription is suspended' }], counts: {} } },
      times: 1
    })
    click($('[data-test=team-save]'))
    await waitFor(() => !!$('[data-test=team-failures]'))
    expect(text('[data-test=team-result-counts]')).toBe('开通 1 位，续期 0 位，升级 0 位，预约降级 0 位，失败 2 位')
    const items = $$('[data-test=team-failures] li').map((li) => li.textContent!.replace(/\s+/g, ' ').trim())
    // a reason the backend gives is put in words; anything else is shown as it came
    expect(items).toEqual(['Bob不是 GateX 成员（可能已被移除）', 'Carolsubscription is suspended'])
  })

  it('subscription groups cannot be granted to a team (the grant means nothing for them): the team groups dialog does not offer them; one the team already holds keeps its name and says so', async () => {
    await open()
    // the platform administrator: the ordinary groups only
    const w = mountReal(TeamGroupsDialog, { props: { show: true, team: { id: 2, code: 'rd', name: '研发中心', parent_id: 1, kind: 'business', status: 'active', path: '/1/2/', depth: 1, created_at: '', updated_at: '' }, platform: true, ownTeamId: 1 } })
    await waitFor(() => $$('[data-test=groups-list] input').length === 3)
    expect($$('[data-test=groups-list] input').map((i) => i.getAttribute('data-group'))).toEqual(['1', '2', '3'])
    expect($('[data-test=group-subscription]')).toBeNull()
    // the team holds a subscription group (a grant made earlier): it stays, by its real name, marked, and can be taken away
    mockGrantTeamGroup(2, 4)
    await w.setProps({ show: false })
    await w.setProps({ show: true })
    await waitFor(() => $$('[data-test=groups-list] input').length === 4)
    const held = $('[data-group="4"]')!.closest('label')!
    expect(held.textContent).toContain('Claude 订阅')
    expect(held.textContent).not.toContain('分组 #4')
    expect(held.querySelector('[data-test=group-subscription]')!.textContent).toBe('订阅分组，授权无效')
    expect(($('[data-group="4"]') as HTMLInputElement).checked).toBe(true)
    expect(($('[data-group="4"]') as HTMLInputElement).disabled).toBe(false)
    click($('[data-group="4"]'))
    await flushPromises()
    click($('[data-test=groups-save]'))
    await waitFor(() => putGroups().length === 1)
    expect(putGroups()[0].body).toEqual({ group_ids: [1, 2] })
  })

  it('a team administrator\'s groups dialog leaves out the subscription groups too (and names one the team holds)', async () => {
    page = await openBilling('alice@gatex.dev', '/billing/team', 0, () => {
      mockGrantTeamGroup(2, 4)
      // what the administrator can bind: a standard group and a subscription group they have a subscription for
      setMockFault({ method: 'GET', path: '/groups/available', body: { code: 0, message: 'success', data: [{ id: 1, name: 'Claude 标准', platform: 'anthropic', subscription_type: 'standard' }, { id: 4, name: 'Claude 订阅', platform: 'anthropic', subscription_type: 'subscription' }] } })
    })
    const w = mountReal(TeamGroupsDialog, { props: { show: true, team: { id: 3, code: 'platform', name: '平台组', parent_id: 2, kind: 'business', status: 'active', path: '/1/2/3/', depth: 2, created_at: '', updated_at: '' }, platform: false, ownTeamId: 2 } })
    // the own team (2) holds 1, 2 and 4: the grantable ones are 1 and 2 (4 is a subscription group)
    await waitFor(() => $$('[data-test=groups-list] input').length === 2)
    expect($$('[data-test=groups-list] input').map((i) => i.getAttribute('data-group'))).toEqual(['1', '2'])
    w.unmount()
  })

  /** `n` fake active member rows of 平台组, as `GET /teams/:id/members` answers them. */
  const fakeMembers = (from: number, to: number) =>
    Array.from({ length: to - from }, (_x, k) => {
      const i = from + k
      return {
        id: 500 + i,
        team_id: 3,
        gatex_user_id: 500 + i,
        role: 'team_member',
        status: 'active',
        native_user_id: 5000 + i,
        created_at: '',
        updated_at: '',
        person: { id: 500 + i, email: `m${i}@gatex.dev`, display_name: `M${i}`, status: 'active', must_change_password: false },
        team: { id: 3, code: 'platform', name: '平台组', parent_id: 2, kind: 'business', status: 'active', path: '/1/2/3/', depth: 2, created_at: '', updated_at: '' },
        effective_status: 'active',
        balance: 0
      }
    })
  /** A team of 120 members is read in two pages of the member list (100 and 20). */
  const bigTeam = () => {
    const page = (items: unknown[]) => ({ code: 0, message: 'success', data: { items, total: 120, page: 1, page_size: 100, pages: 2 } })
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/members', body: page(fakeMembers(0, 100)), times: 1 })
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/members', body: page(fakeMembers(100, 120)), times: 1 })
  }
  /** What the plan assignment answers for members 5000+from .. 5000+to-1: each opened. */
  const planAnswer = (from: number, to: number) => ({
    code: 0,
    message: 'success',
    data: { items: Array.from({ length: to - from }, (_x, k) => ({ user_id: 5000 + from + k, action: 'assigned', subscription_id: 900 + from + k })), counts: { assigned: to - from } }
  })
  async function openTeamDialog(team = '平台组', group = 'Plus') {
    click($('[data-test=assign-team-open]'))
    await dialog()
    click($('[data-test=team-plan] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.trim() === group))
    click($('[data-test=team-team] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.includes(team)))
  }
  const closeX = () => click($$('[role=dialog]').pop()!.querySelector('button[aria-label]'))

  it('by team: a team of more than 100 goes in batches of 100 (100 then 20), and says so in the result', async () => {
    await open()
    bigTeam() // the next read of a team's members (the dialog's, when the team is chosen) answers 120 members in two pages
    await openTeamDialog()
    await waitFor(() => text('[data-test=team-members]') === '该团队有 120 位有效成员（不含下级团队），将逐一按规则分配')
    setMockFault({ method: 'POST', path: '/gatex/admin/subscription-plans/:id/assign', body: planAnswer(0, 100), times: 1 })
    setMockFault({ method: 'POST', path: '/gatex/admin/subscription-plans/:id/assign', body: planAnswer(100, 120), times: 1 })
    click($('[data-test=team-save]'))
    await waitFor(() => !!$('[data-test=team-result]'))
    expect(writes('/assign').map((c) => (c.body as { user_ids: number[] }).user_ids.length)).toEqual([100, 20])
    expect(text('[data-test=team-result-counts]')).toBe('开通 120 位，续期 0 位，升级 0 位，预约降级 0 位，失败 0 位')
    expect($('[data-test=team-stopped]')).toBeNull()
    // The counts are told once, in the result: no toast says them again.
    expect(toasts()).toEqual([])
  })

  it('by team: a run that stops half way shows the result with how far it got and why (the form is gone, so the reason is in the result), and closing it with the X reads the list again', async () => {
    await open()
    bigTeam()
    await openTeamDialog()
    await waitFor(() => /有 120 位/.test(text('[data-test=team-members]')))
    setMockFault({ method: 'POST', path: '/gatex/admin/subscription-plans/:id/assign', body: planAnswer(0, 100), times: 1 })
    setMockFault({ method: 'POST', path: '/gatex/admin/subscription-plans/:id/assign', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=team-save]'))
    await waitFor(() => !!$('[data-test=team-stopped]'))
    expect(text('[data-test=team-stopped]')).toContain('中途停止：已处理 100/120 位')
    expect(text('[data-test=team-stopped-reason]')).toBe('boom')
    expect(text('[data-test=team-result-counts]')).toBe('开通 100 位，续期 0 位，升级 0 位，预约降级 0 位，失败 0 位')
    // closed with the X (not 完成): the list is read again all the same
    const before = listCalls().length
    closeX()
    await dialogGone()
    await waitFor(() => listCalls().length === before + 1)
  })

  it('by team: a member row that is active but cannot be used (the person is disabled) is not counted and not assigned to', async () => {
    await open('/billing/all?tab=subscriptions', async () => {
      await setUserStatus(5, 'disabled') // Newbie, member 6 of 平台组
    })
    await openTeamDialog()
    await waitFor(() => /位有效成员/.test(text('[data-test=team-members]')))
    // 平台组 has Alice, Bob, Carol and Newbie in the mock; Newbie is disabled as a person
    expect(text('[data-test=team-members]')).toBe('该团队有 3 位有效成员（不含下级团队），将逐一按规则分配')
    click($('[data-test=team-save]'))
    await waitFor(() => !!$('[data-test=team-result]'))
    const ids = (writes('/assign')[0].body as { user_ids: number[] }).user_ids
    expect(ids).toHaveLength(3)
    expect(ids).not.toContain(1006)
  })

  it('by team: members that cannot be read are said so with a retry (the button is off meanwhile), and the retry reads them again', async () => {
    await open()
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/members', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    await openTeamDialog()
    await waitFor(() => text('[data-test=team-members]').includes('无法读取该团队的成员'))
    expect(($('[data-test=team-save]') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=team-save]')!.getAttribute('title')).toBe('无法读取该团队的成员')
    click($('[data-test=team-members-retry]'))
    await waitFor(() => /位有效成员/.test(text('[data-test=team-members]')))
    expect(($('[data-test=team-save]') as HTMLButtonElement).disabled).toBe(false)
  })

  it('assign: the plan a member holds is extended (the server says so, with the new end)', async () => {
    await open()
    const assignBob = async () => {
      click($('[data-test=assign-open]'))
      await dialog()
      await pickFrom('[data-test=assign-plan]', 'Plus')
      await pickMember('[data-test=assign-member]', 'bob', 'Bob')
      setInput($('#sub-assign-days') as HTMLInputElement, '10')
      click($('[data-test=assign-save]'))
      await dialogGone()
    }
    await assignBob()
    await waitFor(() => toasts().some((m) => m.startsWith('已开通「Plus」')))
    const row = () => mockSubscriptionRows().find((r) => r.user_id === 1004 && !r.deleted_at)!
    const first = Date.parse(row().expires_at)
    useToast().clear()
    await assignBob()
    await waitFor(() => toasts().some((m) => m.startsWith('「Plus」已续期至 ')))
    expect(Date.parse(row().expires_at) - first).toBe(10 * 86400000)
    expect(mockSubscriptionRows().filter((r) => r.user_id === 1004)).toHaveLength(1)
  })

  it('extend: the idempotency executor — a key in backoff is told in words and the retry with the same key goes through; the same key replays (no second extension) and with other days is a conflict', async () => {
    await open()
    mockExtendBackoff(1)
    click(rowOf('Alice平台组', 'Pro').querySelector('[data-test=sub-extend]'))
    await dialog()
    click($('[data-test=extend-save]'))
    await waitFor(() => !!$('[data-test=extend-error]'))
    expect(text('[data-test=extend-error]')).toBe('同一操作刚失败过，请稍等片刻再重试')
    click($('[data-test=extend-save]'))
    await dialogGone()
    const [a, b] = writes('/extend').map((c) => c.headers['Idempotency-Key'])
    expect(a).toBe(b)
    // the executor itself: the same key and days replay the first answer without extending again
    const id = rowOf('Alice平台组', 'Pro') ? mockSubscriptionRows().find((r) => r.user_id === 1003 && r.group_id === MOCK_PRO_GROUP_ID)!.id : 0
    const first = await extendSubscription(id, 5, 'k-replay')
    const again = await extendSubscription(id, 5, 'k-replay')
    expect(again.expires_at).toBe(first.expires_at)
    await expect(extendSubscription(id, 6, 'k-replay')).rejects.toMatchObject({ reason: 'IDEMPOTENCY_KEY_CONFLICT' })
  })

  it('a dialog closed after a failed submission reads the list again (the server may have applied it); one closed after nothing was sent does not', async () => {
    await open()
    click(rowOf('Alice平台组', 'Pro').querySelector('[data-test=sub-extend]'))
    const d = await dialog()
    const before = listCalls().length
    click([...d.querySelectorAll('button')].find((b) => b.textContent!.trim() === '取消'))
    await dialogGone()
    await flushPromises()
    expect(listCalls()).toHaveLength(before)
    click(rowOf('Alice平台组', 'Pro').querySelector('[data-test=sub-extend]'))
    const d2 = await dialog()
    setMockFault({ method: 'POST', path: '/admin/subscriptions/:id/extend', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=extend-save]'))
    await waitFor(() => !!$('[data-test=extend-error]'))
    click([...d2.querySelectorAll('button')].find((b) => b.textContent!.trim() === '取消'))
    await dialogGone()
    await waitFor(() => listCalls().length === before + 1)
  })

  it('while a revoke is being answered every other row action waits (and the row shows it is busy)', async () => {
    await open()
    setMockFault({ method: 'POST', path: '/admin/subscriptions/:id/revoke', delayMs: 400, times: 1 })
    await rowMenu(rowOf('Alice平台组', 'Pro'), 'sub-revoke')
    const d = await dialog()
    click([...d.querySelectorAll('button')].find((b) => b.textContent!.trim() === '撤销'))
    await dialogGone()
    await waitFor(() => rows().every((r) => (r.querySelector('[data-test=sub-extend], [data-test=sub-restore]') as HTMLButtonElement | null)?.disabled !== false))
    const mine = rowOf('Alice平台组', 'Pro')
    expect(mine.querySelector('[data-test=sub-more]')!.hasAttribute('aria-busy')).toBe(true)
    for (const r of rows()) for (const b of r.querySelectorAll('[data-test^=sub-]')) if (['sub-extend', 'sub-more', 'sub-restore'].includes(b.getAttribute('data-test')!)) expect((b as HTMLButtonElement).disabled).toBe(true)
    await waitFor(() => cell(rowOf('Alice平台组', 'Pro'), 'sub-status') === '已撤销')
    await waitFor(() => rows().every((r) => [...r.querySelectorAll('[data-test=sub-extend], [data-test=sub-restore]')].every((b) => !(b as HTMLButtonElement).disabled)))
  })

  it('the assign buttons say why they are off while the teams are being read', async () => {
    page = await openBilling('admin@gatex.dev', '/billing/all?tab=subscriptions', 0, () => {
      setMockFault({ method: 'GET', path: '/gatex/team/teams', delayMs: 300, times: 1 })
    })
    await waitFor(() => !!$('[data-test=assign-open]'))
    expect(($('[data-test=assign-open]') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=assign-open]')!.getAttribute('title')).toBe('正在读取团队')
    await waitFor(() => !($('[data-test=assign-open]') as HTMLButtonElement).disabled)
    expect($('[data-test=assign-open]')!.getAttribute('title')).toBeNull()
  })

  it('a list that cannot be read has its error and retry; plans that cannot be read switch the assign buttons off with the reason', async () => {
    page = await openBilling('admin@gatex.dev', '/billing/all?tab=subscriptions', 0, () => {
      setMockFault({ method: 'GET', path: '/admin/subscriptions', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
      setMockFault({ method: 'GET', path: '/gatex/admin/subscription-plans', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    })
    await waitFor(() => !!$('[data-test=list-error]'))
    await waitFor(() => ($('[data-test=assign-open]') as HTMLButtonElement).disabled && $('[data-test=assign-open]')!.getAttribute('title') === '无法读取套餐')
    click($('[data-test=list-error] button'))
    await waitFor(() => rows().length === 5)
  })

  it('套餐: by tier with quota and holders; a new plan (empty is unlimited, 0 is refused before the call) ranks highest; edit, reorder, disable; only a plan never served can be deleted', async () => {
    await open()
    // the filter offers the plans
    click($('[data-test=group-filter] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['全部套餐', 'Plus', 'Pro'])
    click($$('[role=option]')[0])

    click($('[data-test=plans-open]'))
    const d = await dialog()
    await waitFor(() => $$('[data-test=plan-row]').length === 2)
    const planRows = () => $$('[data-test=plan-row]').map((r) => [r.getAttribute('data-plan'), cell(r, 'plan-row-limits'), cell(r, 'plan-row-holders')])
    expect(d.textContent).toContain('只差额度')
    expect(planRows()).toEqual([
      ['Plus', '日 不限 · 周 不限 · 月 ¥150.00', '1 人'],
      ['Pro', '日 ¥20.00 · 周 ¥100.00 · 月 ¥300.00', '1 人']
    ])
    // a plan in use cannot be deleted (no button), only disabled
    expect($('[data-test=plan-delete]')).toBeNull()

    // new: 0 is no limit upstream, so it is refused here; empty is unlimited
    click($('[data-test=plan-add]'))
    await waitFor(() => !!$('#plan-name'))
    setInput($('#plan-name') as HTMLInputElement, 'Max')
    setInput($('#plan-daily') as HTMLInputElement, '0')
    click($('[data-test=plan-save]'))
    await waitFor(() => d.textContent!.includes('请输入大于 0 的金额（最多两位小数）'))
    expect(page.cap.calls.filter((c) => c.method === 'POST' && c.url.endsWith('/subscription-plans'))).toHaveLength(0)
    setInput($('#plan-daily') as HTMLInputElement, '100')
    setInput($('#plan-monthly') as HTMLInputElement, '2000.5')
    click($('[data-test=plan-save]'))
    await waitFor(() => $$('[data-test=plan-row]').length === 3)
    const created = page.cap.calls.filter((c) => c.method === 'POST' && c.url.endsWith('/subscription-plans'))
    expect(created.map((c) => c.body)).toEqual([{ name: 'Max', daily_limit: 100, weekly_limit: null, monthly_limit: 2000.5 }])
    expect(toasts()).toContain('已新建套餐「Max」')
    expect(planRows()[2]).toEqual(['Max', '日 ¥100.00 · 周 不限 · 月 ¥2,000.50', '0 人'])
    // a name in use is refused by the server, in words
    click($('[data-test=plan-add]'))
    await waitFor(() => !!$('#plan-name'))
    setInput($('#plan-name') as HTMLInputElement, 'plus')
    click($('[data-test=plan-save]'))
    await waitFor(() => text('[data-test=plan-form-error]') === '已有同名套餐')
    click($('[data-test=plan-back]'))

    // edit: only what changed is sent (the limits as a whole)
    await waitFor(() => $$('[data-test=plan-row]').length === 3)
    click($$('[data-test=plan-row]')[0].querySelector('[data-test=plan-edit]'))
    await waitFor(() => !!$('#plan-name'))
    expect(($('#plan-monthly') as HTMLInputElement).value).toBe('150')
    setInput($('#plan-weekly') as HTMLInputElement, '60')
    click($('[data-test=plan-save]'))
    await waitFor(() => page.cap.calls.some((c) => c.method === 'PATCH'))
    expect(page.cap.calls.find((c) => c.method === 'PATCH')!.body).toEqual({ limits: { daily_limit: null, weekly_limit: 60, monthly_limit: 150 } })
    await waitFor(() => $$('[data-test=plan-row]').length === 3 && planRows()[0][1] === '日 不限 · 周 ¥60.00 · 月 ¥150.00')

    // reorder: Max one up (between Plus and Pro); every plan is sent, lowest first
    click($$('[data-test=plan-row]')[2].querySelector('[data-test=plan-up]'))
    await waitFor(() => planRows().map((r) => r[0]).join() === 'Plus,Max,Pro')
    expect(page.cap.calls.find((c) => c.url.endsWith('/reorder'))!.body).toEqual({ ids: [1, 3, 2] })

    // disable asks first; the plan stays (its holders keep it)
    click($$('[data-test=plan-row]')[2].querySelector('[data-test=plan-disable]'))
    const c = await dialog()
    expect(c.textContent).toContain('已持有的成员不受影响')
    click([...c.querySelectorAll('button')].find((b) => b.textContent!.trim() === '停用'))
    await waitFor(() => !!$$('[data-test=plan-row]')[2]?.querySelector('[data-test=plan-row-disabled]'))
    expect(mockPlans().find((p) => p.name === 'Pro')!.disabled).toBe(true)

    // a plan never served (no group: the catalog was not published when it was made) can be deleted
    mockCatalogPublished(false)
    click($('[data-test=plan-add]'))
    await waitFor(() => !!$('#plan-name'))
    setInput($('#plan-name') as HTMLInputElement, 'Ultra')
    click($('[data-test=plan-save]'))
    await waitFor(() => $$('[data-test=plan-row]').length === 4)
    const ultra = $$('[data-test=plan-row]')[3]
    expect(cell(ultra, 'plan-row-not-ready')).toBe('待就绪')
    click(ultra.querySelector('[data-test=plan-delete]'))
    const del = await dialog()
    click([...del.querySelectorAll('button')].find((b) => b.textContent!.trim() === '删除'))
    await waitFor(() => $$('[data-test=plan-row]').length === 3)
    expect(toasts()).toContain('已删除「Ultra」')
  })

  it('only the platform administrator has the page: a team administrator does not get the tab', async () => {
    page = await openBilling('alice@gatex.dev', '/billing/team', 0)
    await flushPromises()
    expect($('[data-test=subscriptions]')).toBeNull()
    expect($$('[data-test=page-tabs] [role=tab]').map((t) => t.textContent!.trim())).not.toContain('订阅')
  })
})
