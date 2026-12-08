import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockBalance, setMockFrozen } from '@/api/mock/teamData'
import { teamBalances } from '@/api/billing'
import { createTeam, teamTransfers } from '@/api/team'
import { transferBalance } from './seedLedger'
import { $, $$, click, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { cellsOf, openBilling, tableRows, text } from './billingHelpers'

vi.setConfig({ testTimeout: 20000 })

let page: Awaited<ReturnType<typeof openBilling>>
let con: ReturnType<typeof spyConsole>
const calls = () => page.get(/\/teams\/\d+\/balances$/)

async function open(email: string, url: string, index = 0, setup?: () => void | Promise<void>) {
  page = await openBilling(email, url, index, setup)
  await waitFor(() => tableRows('balance-table').length > 0 || !!$('[data-test=list-error], [data-test=list-empty]'))
  await flushPromises()
  return page
}
const totals = () => ({
  balance: text('[data-test=total-balance]'),
  frozen: text('[data-test=total-frozen]'),
  members: text('[data-test=total-members]'),
  negative: text('[data-test=total-negative]'),
  removed: text('[data-test=total-removed]')
})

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

describe('余额总览 · 团队', () => {
  it('a team administrator sees their own team (one row) and the totals; 含下级 adds the teams below and asks with subtree', async () => {
    // alice administers 研发中心 (team 2, member 2): alice ¥500 and dave ¥0; 平台组 (3) below it: alice ¥200, bob ¥50, newbie ¥0, carol ¥12.50
    await open('alice@gatex.dev', '/billing/team')
    expect(calls()[0].url).toContain('/teams/2/balances')
    expect(calls()[0].params.subtree).toBeUndefined()
    expect(tableRows('balance-table').map((r) => cellsOf(r).slice(0, 4))).toEqual([['研发中心rd', '2', '¥500.00', '¥0.00']])
    expect(totals().balance).toContain('¥500.00')
    expect(totals().members).toContain('2')

    click($('[data-test=subtree]'))
    await waitFor(() => calls().some((c) => c.params.subtree === 1))
    await waitFor(() => tableRows('balance-table').length === 2)
    expect(tableRows('balance-table').map((r) => cellsOf(r).slice(0, 4))).toEqual([
      ['研发中心rd', '2', '¥500.00', '¥0.00'],
      ['平台组platform', '4', '¥262.50', '¥0.00']
    ])
    expect(totals().balance).toContain('¥762.50')
    expect(totals().members).toContain('6')
    expect(page.router.currentRoute.value.query.subtree).toBe('1')
  })

  it('frozen holds, debts and removed members that still hold a balance are told apart', async () => {
    await open('alice@gatex.dev', '/billing/team?subtree=1', 0, () => {
      setMockBalance(4, -8) // bob owes
      setMockFrozen(3, 5) // alice's other row holds ¥5
      setMockBalance(13, 20) // frank, removed, still holds ¥20
    })
    await waitFor(() => tableRows('balance-table').length === 2)
    const byTeam = Object.fromEntries(tableRows('balance-table').map((r) => [cellsOf(r)[0], cellsOf(r)]))
    // 平台组: alice(3) ¥200 with ¥5 held, bob -¥8 (a debt), newbie ¥0, carol ¥12.50; frank is removed and still holds ¥20 (in no total)
    expect(byTeam['平台组platform'].slice(1, 6)).toEqual(['4', '¥204.50', '¥5.00', '1', '1'])
    expect(totals()).toMatchObject({ negative: expect.stringContaining('1'), removed: expect.stringContaining('1'), frozen: expect.stringContaining('¥5.00') })
    expect($$('[data-test=row-negative]').some((e) => e.className.includes('text-danger'))).toBe(true)
    expect($$('[data-test=row-removed]').some((e) => e.className.includes('text-warning'))).toBe(true)
  })

  it('the totals are those of the whole scope and do not move with the page', async () => {
    await open('admin@gatex.dev', '/billing/team?subtree=1&page_size=10', 0, async () => {
      for (let i = 1; i <= 14; i++) await createTeam({ parent_id: 1, code: `tm${String(i).padStart(2, '0')}`, name: `临时${i}` })
    })
    await waitFor(() => tableRows('balance-table').length === 10)
    const first = totals()
    expect(first.balance).not.toContain('¥0.00')
    // 18 teams at ten a page: the second page has the other eight, the figures above the table are the same
    click($$('[data-test=balance-table] button').find((b) => b.textContent!.trim() === '2')!)
    await waitFor(() => calls().some((c) => c.params.page === 2))
    await waitFor(() => tableRows('balance-table').length === 8)
    expect(cellsOf(tableRows('balance-table')[0])[0]).toContain('临时')
    expect(totals()).toEqual(first)
  })

  it('a team the actor does not administer is refused by the server; the platform administrator may open any', async () => {
    await open('alice@gatex.dev', '/billing/team')
    await expect(teamBalances(4, {})).rejects.toMatchObject({ status: 404 })
    await expect(teamBalances(1, {})).rejects.toMatchObject({ status: 404 })
    await expect(teamBalances(3, { subtree: true })).resolves.toMatchObject({ totals: { members: 4 } })
  })

  it('the team ledger opens in the same drawer as under 团队管理, without the member tab', async () => {
    await open('alice@gatex.dev', '/billing/team', 0, async () => {
      await transferBalance(10, 5, 'a1', '奖励')
    })
    click($('[data-test=row-transfers]'))
    await waitFor(() => !!$('[data-test=transfer-note]'))
    expect($('[data-test=transfer-note]')!.textContent).toBe('奖励')
    expect($$('[role=tab]')).toHaveLength(0)
    expect(page.get(/\/teams\/2\/transfers$/).length + page.get(/\/teams\/3\/transfers$/).length).toBeGreaterThan(0)
  })

  it('the team ledger covers the teams below and says so; a party that is outside the team but inside the viewer\'s scope is named', async () => {
    // alice (研发中心 admin) gives bob (平台组, below it) ¥5; her own row is not a member of 平台组
    await open('alice@gatex.dev', '/billing/team?subtree=1', 0, async () => {
      await transferBalance(4, 5, 'd1', '奖励')
    })
    // 研发中心's own drawer already holds the row of the team below it
    click($$('[data-test=row-transfers]')[0])
    await waitFor(() => !!$('[data-test=transfer-note]'))
    expect($('[role=dialog]')!.textContent).toContain('调拨记录（含下级）')
    expect($('[data-test=transfer-note]')!.textContent).toBe('奖励')
    expect(page.get(/\/teams\/2\/transfers$/)).toHaveLength(1)
    cleanup()

    // 平台组's drawer: alice is the sender, and she is nobody in 平台组
    await open('alice@gatex.dev', '/billing/team?subtree=1', 0, async () => {
      await transferBalance(4, 5, 'd2', '奖励')
    })
    click($$('[data-test=row-transfers]')[1])
    await waitFor(() => !!$('[data-test=transfer-note]'))
    await waitFor(() => $('[role=dialog]')!.textContent!.includes('alice@gatex.dev'))
    expect($('[role=dialog]')!.textContent).not.toContain('账号 #1002')
    expect($('[role=dialog]')!.textContent).toContain('bob@gatex.dev')
    // the lookup reads the viewer's own scope (研发中心), not the team on screen
    expect(page.get(/\/teams\/2\/members$/).length).toBeGreaterThan(0)
  })

  it('a failed read shows the error with a retry and no totals', async () => {
    await open('alice@gatex.dev', '/billing/team', 0, () => setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/balances', status: 500, body: { code: 500, message: '余额暂不可用' }, times: 1 }))
    await waitFor(() => !!$('[data-test=list-error]'))
    expect(text('[data-test=list-error]')).toContain('余额暂不可用')
    expect($('[data-test=balance-totals]')).toBeNull()
    click($('[data-test=list-error] button'))
    await waitFor(() => tableRows('balance-table').length === 1)
    expect(totals().balance).toContain('¥500.00')
  })

  it('a member is refused by the server; their own page never asks for the overview', async () => {
    page = await openBilling('bob@gatex.dev', '/billing')
    expect(calls()).toHaveLength(0)
    await expect(teamBalances(3, {})).rejects.toMatchObject({ status: 403 })
    await expect(teamTransfers(3, {})).rejects.toMatchObject({ status: 403 })
  })
})
