import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault, setMockSubscriptions } from '@/api/mock'
import { mockSeedTransfer, setMockFrozen } from '@/api/mock/teamData'
import { MOCK_PRO_GROUP_ID, mockPlanChanges, mockSubscriptionRows } from '@/api/mock/subscriptionData'
import { mintBalance, transferBalance, reclaimBalance } from './seedLedger'
import { $, $$, click, pickOption, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { cellsOf, openBilling, tableRows, text } from './billingHelpers'

vi.setConfig({ testTimeout: 20000 })

let page: Awaited<ReturnType<typeof openBilling>>
let con: ReturnType<typeof spyConsole>
const ownCalls = () => page.get(/\/gatex\/team\/me\/transfers$/)
const overviewCalls = () => page.get(/\/balances$/)
const adminCalls = () => page.get(/\/gatex\/admin\/(transfers|leftovers)$/)

async function open(email: string, url: string, index = 0, setup?: () => void | Promise<void>) {
  page = await openBilling(email, url, index, setup)
  await waitFor(() => tableRows('own-transfers').length > 0 || !!$('[data-test=list-error], [data-test=list-empty], [data-test=list-no-results]'))
  await flushPromises()
  return page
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

describe('账单 & 充值 · 我的账单', () => {
  it('a member sees the own balance, hold, spending and subscription; no scope switch, no top-up, nothing of the team or the platform', async () => {
    await open('bob@gatex.dev', '/billing', 0, () => setMockFrozen(4, 3))
    await waitFor(() => text('[data-test=own-frozen]').includes('¥3.00') && !!$('[data-test=subscription-row]') && text('[data-test=own-consumption]').includes('¥'))
    expect($('[data-test=billing-scope]')).toBeNull()
    expect($('[data-test=billing-console-link]')).toBeNull()
    expect(text('[data-test=own-balance]')).toContain('¥50.00')
    expect(text('[data-test=own-frozen]')).toContain('¥3.00')
    expect($('[data-test=to-usage]')!.getAttribute('href')).toBe('/usage')
    expect(text('[data-test=subscription-row]')).toContain('Claude 标准')
    expect(text('[data-test=subscription-row]')).toContain('月 ¥18.50 / ¥100.00')
    expect(document.body.textContent).not.toContain('充值')
    expect(document.body.textContent).not.toContain('全平台')
    // the upstream user endpoints only: nothing of the team or the platform is asked
    expect(overviewCalls()).toHaveLength(0)
    expect(adminCalls()).toHaveLength(0)
    expect(page.get(/\/subscriptions\/summary$/)).toHaveLength(1)
    expect(page.get(/^\/usage\/stats$/)).toHaveLength(1)
    // the spending is the number of the call list: a 30 day window, in the same stats call
    const stats = page.get(/^\/usage\/stats$/)[0].params as Record<string, string>
    const days = (Date.parse(`${stats.end_date}T00:00:00Z`) - Date.parse(`${stats.start_date}T00:00:00Z`)) / 86400000
    expect(days).toBe(29) // 30 days counting both ends
  })

  it('a figure the server did not send is "-", not ¥0.00', async () => {
    await open('bob@gatex.dev', '/billing', 0, () => setMockFault({ method: 'GET', path: '/auth/me', status: 200, body: { code: 0, message: 'success', data: { id: 3 } }, times: 1 }))
    await waitFor(() => text('[data-test=own-balance]').includes('-'))
    expect(text('[data-test=own-balance]')).not.toContain('¥')
    expect(text('[data-test=own-frozen]')).not.toContain('¥')
  })

  it('an empty ledger and no subscription say so', async () => {
    await open('alice@gatex.dev', '/billing')
    expect($('[data-test=list-empty]')).not.toBeNull()
    await waitFor(() => !!$('[data-test=subscriptions-empty]'))
    expect(text('[data-test=subscriptions-empty]')).toBe('没有生效的订阅')
  })

  it('a failed subscription read and a failed ledger read each show their own error with a retry; the rest of the page stays', async () => {
    await open('bob@gatex.dev', '/billing', 0, () => {
      setMockFault({ method: 'GET', path: '/subscriptions/summary', status: 500, body: { code: 500, message: '订阅服务暂不可用' }, times: 1 })
      setMockFault({ method: 'GET', path: '/gatex/team/me/transfers', status: 500, body: { code: 500, message: '流水暂不可用' }, times: 1 })
    })
    await waitFor(() => !!$('[data-test=subscriptions-error]'))
    expect(text('[data-test=subscriptions-error]')).toContain('订阅服务暂不可用')
    expect(text('[data-test=list-error]')).toContain('流水暂不可用')
    expect(text('[data-test=own-balance]')).toContain('¥50.00')
    click($('[data-test=subscriptions-retry]'))
    await waitFor(() => !!$('[data-test=subscription-row]'))
    click($('[data-test=list-error] button'))
    await waitFor(() => ownCalls().length === 2)
    await waitFor(() => !$('[data-test=list-error]'))
  })

  it('a plan the member holds is named by the plan, and a downgrade scheduled for the end of its term is said on it', async () => {
    // Alice (平台组) holds Pro; the administrator gave her Plus, which starts when Pro ends
    await open('alice@gatex.dev', '/billing', 1, () => {
      const pro = mockSubscriptionRows().find((r) => r.user_id === 1003 && r.group_id === MOCK_PRO_GROUP_ID)!
      mockPlanChanges().push({ id: 77, user_id: 1003, kind: 'downgrade', status: 'pending', cancel_reason: '', from_subscription_id: pro.id, from_plan_id: 2, to_plan_id: 1, to_subscription_id: null, validity_days: 30, notes: '', applied_at: null, last_error: '', created_at: new Date().toISOString() })
    })
    await waitFor(() => !!$('[data-test=subscription-change]'))
    const row = $$('[data-test=subscription-row]').find((r) => r.textContent!.includes('Pro'))!
    expect(row.querySelector('[data-test=subscription-change]')!.textContent).toMatch(/^将于 \d{4}-\d{2}-\d{2} 降为「Plus」$/)
    expect(page.get(/\/gatex\/team\/me\/subscription-change$/)).toHaveLength(1)
    expect(page.get(/\/gatex\/team\/subscription-plans$/)).toHaveLength(1)
  })

  it('a subscription that has no limit on a window lists only the windows that have one', async () => {
    await open('bob@gatex.dev', '/billing', 0, () => setMockSubscriptions(4, [{ id: 9, group_id: 2, group_name: 'OpenAI 包月', status: 'active', monthly_used_usd: 4, monthly_limit_usd: 20 }]))
    await waitFor(() => !!$('[data-test=subscription-row]'))
    const row = text('[data-test=subscription-row]')
    expect(row).toContain('月 ¥4.00 / ¥20.00')
    expect(row).not.toContain('日')
    expect(row).not.toContain('周')
  })

  it('the own ledger: what came in is +, what went out is -, the other side is never somebody else\'s e-mail; kind filters on the server', async () => {
    await open('admin@gatex.dev', '/billing', 0, async () => {
      await transferBalance(4, 10, 'k1')
      await reclaimBalance(4, 4, 'k2')
      await mintBalance(1, 7, 'k3', '补发')
    })
    expect(tableRows('own-transfers')).toHaveLength(3)
    const rows = tableRows('own-transfers').map(cellsOf)
    // newest first: the mint (in), the reclaim (in), the transfer (out)
    expect(rows.map((r) => [r[1], r[2]])).toEqual([
      ['发放', '+¥7.0000'],
      ['收回', '+¥4.0000'],
      ['调拨', '-¥10.0000']
    ])
    expect(rows[0][4]).toBe('补发')
    // no sender for a mint; the administrator's lookup names bob (a member would only get "账号 #id", see the next test)
    expect(rows[0][3]).toBe('-')
    await waitFor(() => cellsOf(tableRows('own-transfers')[2])[3] === 'Bob平台组')
    expect(document.body.textContent).not.toContain('bob@gatex.dev')

    await pickOption($$('label').find((l) => l.textContent!.trim() === '类型')!.getAttribute('for')!, '收回')
    await waitFor(() => ownCalls().some((c) => c.params.kind === 'reclaim'))
    await waitFor(() => tableRows('own-transfers').length === 1)
    expect(cellsOf(tableRows('own-transfers')[0])[1]).toBe('收回')
    expect(page.router.currentRoute.value.query.kind).toBe('reclaim')
  })

  it('a deduct the platform took off the member is 扣减, outgoing, with no other side; the kind filter offers it', async () => {
    await open('bob@gatex.dev', '/billing', 0, () => mockSeedTransfer({ from: 4, to: null, actorMemberId: 1, amount: 5, kind: 'deduct' }))
    expect(tableRows('own-transfers')).toHaveLength(1)
    const [row] = tableRows('own-transfers').map(cellsOf)
    expect([row[1], row[2], row[3]]).toEqual(['扣减', '-¥5.0000', '-'])
    await pickOption($$('label').find((l) => l.textContent!.trim() === '类型')!.getAttribute('for')!, '扣减')
    await waitFor(() => ownCalls().some((c) => c.params.kind === 'deduct'))
    await waitFor(() => page.router.currentRoute.value.query.kind === 'deduct')
    await waitFor(() => tableRows('own-transfers').length === 1)
  })

  it('the platform administrator sees the other side of the own ledger by name (one lookup for the page)', async () => {
    await open('admin@gatex.dev', '/billing', 0, async () => {
      await transferBalance(4, 10, 'n1')
      await reclaimBalance(4, 4, 'n2')
    })
    await waitFor(() => cellsOf(tableRows('own-transfers')[0])[3].includes('Bob'))
    expect(tableRows('own-transfers').map((r) => cellsOf(r)[3])).toEqual(['Bob平台组', 'Bob平台组'])
    expect(page.get(/\/native-users\/resolve$/)).toHaveLength(1)
    expect(document.body.textContent).not.toContain('账号 #')
  })

  it('a team administrator has no lookup for the other side (the resolver is the platform administrator\'s): a neutral label, no request', async () => {
    await open('alice@gatex.dev', '/billing', 0, async () => {
      await transferBalance(4, 10, 'm1')
    })
    expect(tableRows('own-transfers').map((r) => cellsOf(r)[3])).toEqual(['账号 #1004'])
    expect(page.get(/\/native-users\/resolve$/)).toHaveLength(0)
  })

  it('a masked other side: an administrator above is named with the role; a parallel team stays "团队外账号"; a role with no name shows the role alone', async () => {
    await open('bob@gatex.dev', '/billing', 0, () => {
      mockSeedTransfer({ from: 2, to: 4, actorMemberId: 2 }) // 研发中心's administrator (Alice), above bob
      mockSeedTransfer({ from: 12, to: 4, actorMemberId: 12 }) // Erin, in the parallel team 市场部
      mockSeedTransfer({ from: 1, to: 4, actorMemberId: 1 }) // a platform administrator
    })
    // newest first: the platform administrator, Erin, Alice
    const sides = () => tableRows('own-transfers').map((r) => cellsOf(r)[3])
    expect(sides()).toEqual(['平台管理员 · 平台管理员', '团队外账号', 'Alice · 团队管理员'])
    expect(page.get(/\/native-users\/resolve$/)).toHaveLength(0)
    cleanup()
    page.cap.stop()
    // the server gives a role but no name: the role alone
    await open('bob@gatex.dev', '/billing', 0, async () => {
      mockSeedTransfer({ from: 2, to: 4, actorMemberId: 2 })
      setMockFault({ method: 'GET', path: '/gatex/team/me/transfers', times: 1, status: 200, body: { code: 0, message: 'success', data: { items: [{ id: 1, kind: 'transfer', amount: 5, notes: '', created_at: new Date().toISOString(), actor_member_id: null, from: null, to: 4, actor_external: true, from_external: true, to_external: false, direction: 'in', from_name: null, from_role: 'team_admin' }], total: 1, page: 1, page_size: 20 } } })
    })
    expect(tableRows('own-transfers').map((r) => cellsOf(r)[3])).toEqual(['团队管理员'])
  })

  it('every scope link is offered by role: the platform administrator gets 我的 / 团队 / 全平台, and no console link', async () => {
    await open('admin@gatex.dev', '/billing')
    expect($$('[data-test=billing-scope] a').map((a) => [a.textContent!.trim(), a.getAttribute('href')])).toEqual([
      ['我的', '/billing'],
      ['团队', '/billing/team'],
      ['全平台', '/billing/all']
    ])
    expect($('[data-test=billing-console-link]')).toBeNull()
    expect($$('a').some((a) => a.getAttribute('href')?.startsWith('/console'))).toBe(false)
    cleanup()
    await open('alice@gatex.dev', '/billing')
    expect($$('[data-test=billing-scope] a').map((a) => a.textContent!.trim())).toEqual(['我的', '团队'])
    expect($('[data-test=billing-console-link]')).toBeNull()
  })
})
