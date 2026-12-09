import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockBalance, setMockClaimed, setMockFrozen } from '@/api/mock/teamData'
import { adminTransfers, listLeftovers } from '@/api/billing'
import { http } from '@/api/http'
import { createMember, createTeam, deductBalance, deleteTeam, removeMember } from '@/api/team'
import { mintBalance, reclaimBalance, transferBalance } from './seedLedger'
import { $, $$, btn, click, pickOption, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { cellsOf, openBilling, tableRows, text } from './billingHelpers'

vi.setConfig({ testTimeout: 20000 })

let page: Awaited<ReturnType<typeof openBilling>>
let con: ReturnType<typeof spyConsole>
const toasts = () => useToast().toasts.value.map((x) => x.message)
const transferCalls = () => page.get(/\/gatex\/admin\/transfers$/)
const leftoverCalls = () => page.get(/\/gatex\/admin\/leftovers$/)
const labelFor = (label: string) => $$('label').find((l) => l.textContent!.trim() === label)!.getAttribute('for')!
const tabs = () => $$('[data-test=page-tabs] [role=tab]').map((b) => b.textContent!.trim())
/** The confirmation dialog that is open (GxConfirmDialog: no test ids, so by its buttons). */
const dialog = async (): Promise<HTMLElement> => {
  await waitFor(() => $$('[role=dialog]').length > 0)
  return $$('[role=dialog]').pop()!
}
const dialogGone = () => waitFor(() => $$('[role=dialog]').length === 0)

async function open(url: string, setup?: () => void | Promise<void>, ready = 'balance-table') {
  page = await openBilling('admin@gatex.dev', url, 0, setup)
  await waitFor(() => tableRows(ready).length > 0 || !!$('[data-test=list-error], [data-test=list-empty], [data-test=list-no-results]'))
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

describe('账单 & 充值 · 全平台', () => {
  it('three lists in tabs, the balance overview first; the tab is in the URL and a tab starts clean', async () => {
    await open('/billing/all')
    expect(tabs()).toEqual(['余额', '流水', '订阅', '余留'])
    expect($('[data-test=balance-overview]')).not.toBeNull()
    expect(page.get(/\/teams\/1\/balances$/)).toHaveLength(1)
    // the platform-wide overview starts from the root WITH the teams below it: every team, the figures of the platform
    expect(page.get(/\/teams\/1\/balances$/)[0].params.subtree).toBe(1)
    expect(tableRows('balance-table').map((r) => cellsOf(r)[0])).toEqual(['总部root', '研发中心rd', '平台组platform', '市场部mkt'])
    expect(text('[data-test=total-balance]')).toContain('¥1,762.50')
    expect(text('[data-test=total-members]')).toContain('9')
    expect((document.querySelector('[data-test=subtree]') as HTMLInputElement).checked).toBe(true)
    // the tab strip and its panel belong together for assistive technology
    const selected = $$('[data-test=page-tabs] [role=tab]').find((t) => t.getAttribute('aria-selected') === 'true')!
    expect(document.getElementById(selected.getAttribute('aria-controls')!)?.getAttribute('role')).toBe('tabpanel')
    expect(document.getElementById(selected.getAttribute('aria-controls')!)?.getAttribute('aria-labelledby')).toBe(selected.id)
    click($$('[data-test=page-tabs] [role=tab]')[1])
    await waitFor(() => !!$('[data-test=platform-transfers]'))
    expect(page.router.currentRoute.value.query.tab).toBe('transfers')
    click($$('[data-test=page-tabs] [role=tab]')[2])
    await waitFor(() => !!$('[data-test=subscriptions]'))
    expect(page.router.currentRoute.value.query.tab).toBe('subscriptions')
    click($$('[data-test=page-tabs] [role=tab]')[3])
    await waitFor(() => !!$('[data-test=leftovers]'))
    expect(page.router.currentRoute.value.query).toEqual({ tab: 'leftovers' })
    click($$('[data-test=page-tabs] [role=tab]')[0])
    await waitFor(() => !!$('[data-test=balance-overview]'))
    expect(page.router.currentRoute.value.query).toEqual({})
    // the upstream console is hidden: no link into it
    expect($('[data-test=billing-console-link]')).toBeNull()
  })

  it('含下级 can be switched off (the URL says so); the team ledger drawer of the platform administrator names people with the resolver, not a member listing', async () => {
    await open('/billing/all', async () => {
      await transferBalance(4, 5, 'p1', '奖励')
    })
    click($('[data-test=subtree]'))
    await waitFor(() => page.get(/\/teams\/1\/balances$/).length === 2)
    expect(page.get(/\/teams\/1\/balances$/)[1].params.subtree).toBeUndefined()
    expect(page.router.currentRoute.value.query.subtree).toBe('0')
    await waitFor(() => tableRows('balance-table').length === 1)
    click($('[data-test=row-transfers]'))
    await waitFor(() => !!$('[data-test=transfer-note]'))
    await waitFor(() => $('[role=dialog]')!.textContent!.includes('bob@gatex.dev'))
    expect($('[role=dialog]')!.textContent).toContain('admin@gatex.dev')
    expect(page.get(/\/native-users\/resolve$/).length).toBeGreaterThan(0)
    expect(page.get(/\/members$/)).toHaveLength(0)
  })

  it('the overview starts at the root team and a picked team is asked for', async () => {
    await open('/billing/all')
    expect(tableRows('balance-table').map((r) => cellsOf(r)[0])[0]).toBe('总部root')
    click(document.getElementById(labelFor('团队')))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.includes('市场部'))!)
    await waitFor(() => page.get(/\/teams\/4\/balances$/).length === 1)
    await waitFor(() => cellsOf(tableRows('balance-table')[0])[0].startsWith('市场部'))
  })
})

describe('账单 & 充值 · 全平台流水', () => {
  it('a deduct is 扣减 with the member as 转出 and nobody as 转入; kind=deduct is asked of the server', async () => {
    await open('/billing/all?tab=transfers', async () => {
      await mintBalance(10, 7, 'dd1')
      await deductBalance(4, { amount: 2.5, notes: '退款' }, 'dd2')
    }, 'platform-transfers-table')
    await waitFor(() => cellsOf(tableRows('platform-transfers-table')[0])[3].includes('Bob'))
    const [deduct, mint] = tableRows('platform-transfers-table').map(cellsOf)
    expect([deduct[1], deduct[2], deduct[4], deduct[5]]).toEqual(['扣减', '¥2.5000', '-', '退款'])
    expect([mint[1], mint[3]]).toEqual(['发放', '-'])
    await pickOption(labelFor('类型'), '扣减')
    await waitFor(() => transferCalls().some((c) => c.params.kind === 'deduct'))
    await waitFor(() => tableRows('platform-transfers-table').length === 1)
    expect(page.router.currentRoute.value.query.kind).toBe('deduct')
    expect(cellsOf(tableRows('platform-transfers-table')[0])[1]).toBe('扣减')
  })

  const seed = async () => {
    await transferBalance(4, 10, 's1', '季度补充')
    await reclaimBalance(4, 4, 's2')
    await mintBalance(10, 7, 's3', '补发')
  }

  it('lists every row of the platform with the people named; kind, team and range are asked of the server', async () => {
    await open('/billing/all?tab=transfers', seed, 'platform-transfers-table')
    expect(tableRows('platform-transfers-table')).toHaveLength(3)
    // newest first: mint (nobody -> carol), reclaim (bob -> admin), transfer (admin -> bob)
    await waitFor(() => cellsOf(tableRows('platform-transfers-table')[2])[4].includes('Bob'))
    const rows = tableRows('platform-transfers-table').map(cellsOf)
    expect(rows.map((r) => [r[1], r[2]])).toEqual([
      ['发放', '¥7.0000'],
      ['收回', '¥4.0000'],
      ['调拨', '¥10.0000']
    ])
    expect(rows[0][3]).toBe('-')
    expect(rows[0][4]).toContain('Carol')
    expect(rows[1][3]).toContain('Bob')
    expect(rows[2][5]).toBe('季度补充')
    // one lookup for the page, not one per row
    expect(page.get(/\/native-users\/resolve$/)).toHaveLength(1)

    await pickOption(labelFor('类型'), '发放')
    await waitFor(() => transferCalls().some((c) => c.params.kind === 'mint'))
    await waitFor(() => tableRows('platform-transfers-table').length === 1)
    expect(page.router.currentRoute.value.query.kind).toBe('mint')

    click($('[data-test=qf-reset]'))
    await waitFor(() => tableRows('platform-transfers-table').length === 3)
    // a team filter keeps the rows that touch the team (平台组 = bob's)
    click(document.getElementById(labelFor('团队')))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.includes('平台组'))!)
    await waitFor(() => transferCalls().some((c) => c.params.team_id === 3))
    await waitFor(() => tableRows('platform-transfers-table').length === 3)
  })

  it('an empty ledger and a failed read are told apart', async () => {
    await open('/billing/all?tab=transfers', undefined, 'platform-transfers-table')
    expect($('[data-test=list-empty]')!.textContent).toContain('暂无记录')
    cleanup()
    await open('/billing/all?tab=transfers', () => setMockFault({ method: 'GET', path: '/gatex/admin/transfers', status: 500, body: { code: 500, message: '流水暂不可用' }, times: 1 }), 'platform-transfers-table')
    expect(text('[data-test=list-error]')).toContain('流水暂不可用')
  })

  it('a date-only bound is a day of the request\'s own time zone; a team that does not exist is a 404', async () => {
    await open('/billing/all?tab=transfers', seed, 'platform-transfers-table')
    const dayIn = (timeZone: string, shiftDays = 0): string => {
      const d = new Date(Date.now() + shiftDays * 86400000)
      return new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(d)
    }
    // http.ts sends the browser's zone with every GET: the test's "browser" is in the zone asked for
    const total = async (timeZone: string, day: string): Promise<number> => {
      const zone = vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockReturnValue({ timeZone } as Intl.ResolvedDateTimeFormatOptions)
      try {
        return (await http.get('/gatex/admin/transfers', { params: { start: day, end: day } })).data.total
      } finally {
        zone.mockRestore()
      }
    }
    // UTC+14 and UTC-11 are 25 hours apart: "today" there is two different calendar days, and each holds the three rows
    expect(await total('Pacific/Kiritimati', dayIn('Pacific/Kiritimati'))).toBe(3)
    expect(await total('Pacific/Pago_Pago', dayIn('Pacific/Pago_Pago'))).toBe(3)
    expect(await total('Pacific/Kiritimati', dayIn('Pacific/Kiritimati', -1))).toBe(0)
    await expect(adminTransfers({ team_id: 999 })).rejects.toMatchObject({ status: 404 })
  })

  it('the platform endpoints refuse a team administrator', async () => {
    page = await openBilling('alice@gatex.dev', '/billing')
    await expect(adminTransfers({})).rejects.toMatchObject({ status: 403 })
    await expect(listLeftovers({})).rejects.toMatchObject({ status: 403 })
  })
})

describe('账单 & 充值 · 余留', () => {
  const rows = () => tableRows('leftovers-table')
  /** The row's 结清: an icon-only button, found by its accessible name. */
  const settle = (row: Element) => [...row.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === '结清')

  it('lists removed members that still hold a balance; settling asks first, then refreshes the list', async () => {
    // frank (13, 平台组) holds ¥12.50; gone (14) is a debt of ¥3
    await open('/billing/all?tab=leftovers', () => {
      setMockBalance(13, 12.5)
      setMockBalance(14, -3)
    }, 'leftovers-table')
    expect(rows().map((r) => cellsOf(r).slice(0, 5))).toEqual([
      ['Frankfrank@gatex.dev', '平台组', '已移除', '¥12.5000', '¥0.0000'],
      ['Gonegone@gatex.dev', '平台组', '已移除', '-¥3.0000', '¥0.0000']
    ])
    click(settle(rows()[0])!)
    expect((await dialog()).textContent).toContain('「frank@gatex.dev」剩余的 ¥12.5000')
    // nothing is sent before the confirmation
    expect(page.cap.calls.filter((c) => c.method === 'POST' && c.url.endsWith('/settle'))).toHaveLength(0)
    click(btn('结清', await dialog())!)
    await waitFor(() => toasts().includes('已回收 ¥12.5000，转入你的余额'))
    await waitFor(() => rows().length === 1)
    expect(leftoverCalls()).toHaveLength(2)
    expect(cellsOf(rows()[0])[0]).toContain('Gone')
    await dialogGone()

    // a debt is written off with a mint, and says so in the confirmation
    click(settle(rows()[0])!)
    expect((await dialog()).textContent).toContain('补平欠额')
    click(btn('结清', await dialog())!)
    await waitFor(() => toasts().includes('已发放 ¥3.0000 补平欠额'))
    await waitFor(() => !!$('[data-test=list-empty]'))
    expect($('[data-test=list-empty]')!.textContent).toContain('没有需要处理的余留')
  })

  it('cancelling the confirmation settles nothing', async () => {
    await open('/billing/all?tab=leftovers', () => setMockBalance(13, 5), 'leftovers-table')
    click(settle(rows()[0])!)
    click(btn('取消', await dialog())!)
    await dialogGone()
    expect(page.cap.calls.filter((c) => c.method === 'POST' && c.url.endsWith('/settle'))).toHaveLength(0)
    expect(rows()).toHaveLength(1)
  })

  it('a hold that has not settled blocks the settling and says why', async () => {
    await open('/billing/all?tab=leftovers', () => {
      setMockBalance(13, 5)
      setMockFrozen(13, 2)
    }, 'leftovers-table')
    expect(text('[data-test=settle-blocked]')).toBe('有冻结余额未结算，稍后再试')
    expect(settle(rows()[0])).toBeUndefined()
    expect(cellsOf(rows()[0])[4]).toBe('¥2.0000')
  })

  it('an unfinished purge is pointed at the pages that finish it; with nothing to settle there is no settle button', async () => {
    await open('/billing/all?tab=leftovers', () => setMockClaimed(14), 'leftovers-table')
    expect(rows()).toHaveLength(1)
    expect(text('[data-test=claimed]')).toBe('清除未完成')
    expect(settle(rows()[0])).toBeUndefined()
    const links = $$('[data-test=claimed-hint] a')
    expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
      ['用户管理', '/platform/users'],
      ['系统状态', '/platform/system']
    ])
    click(links[0])
    await waitFor(() => page.router.currentRoute.value.path === '/platform/users')
  })

  it('a removed member of a deleted team with nothing to settle is listed with the way to finish it, not left without an action', async () => {
    await open('/billing/all?tab=leftovers', async () => {
      const t = await createTeam({ parent_id: 1, code: 'gone-team', name: '已删团队' })
      const m = await createMember(t.id, { email: 'leaver@gatex.dev', role: 'team_member' })
      await removeMember(m.data.member.id)
      await deleteTeam(t.id)
    }, 'leftovers-table')
    expect(rows()).toHaveLength(1)
    expect(cellsOf(rows()[0]).slice(0, 5)).toEqual(['leaver@gatex.dev', '已删团队 团队已删除', '已移除', '¥0.0000', '¥0.0000'])
    expect(settle(rows()[0])).toBeUndefined()
    expect($$('[data-test=claimed-hint] a').map((a) => a.getAttribute('href'))).toEqual(['/platform/users', '/platform/system'])
    // it was not claimed: no "清除未完成" tag
    expect($('[data-test=claimed]')).toBeNull()
  })

  it('while one row is being settled (and the list refreshed) the other rows cannot be settled', async () => {
    await open('/billing/all?tab=leftovers', () => {
      setMockBalance(13, 5)
      setMockBalance(14, 6)
      setMockFault({ method: 'POST', path: '/gatex/admin/members/:id/settle', delayMs: 400, times: 1 })
    }, 'leftovers-table')
    expect(rows()).toHaveLength(2)
    // the refresh after the settling is slow too
    setMockFault({ method: 'GET', path: '/gatex/admin/leftovers', delayMs: 400, times: 1 })
    click(settle(rows()[0])!)
    click(btn('结清', await dialog())!)
    await waitFor(() => page.cap.calls.some((c) => c.method === 'POST' && c.url.endsWith('/settle')))
    // in flight: the second row's button is locked
    expect((settle(rows()[1]) as HTMLButtonElement).disabled).toBe(true)
    await waitFor(() => toasts().includes('已回收 ¥5.0000，转入你的余额'))
    // settled, the list not yet refreshed: still locked, and the old rows are still on screen
    await waitFor(() => leftoverCalls().length === 2)
    expect(rows()).toHaveLength(2)
    expect((settle(rows()[1]) as HTMLButtonElement).disabled).toBe(true)
    await waitFor(() => rows().length === 1)
    await waitFor(() => !(settle(rows()[0]) as HTMLButtonElement).disabled)
  })

  it('a refused settling shows the server\'s reason and keeps the row', async () => {
    await open('/billing/all?tab=leftovers', () => {
      setMockBalance(13, 5)
      setMockFault({ method: 'POST', path: '/gatex/admin/members/:id/settle', status: 409, body: { code: 409, message: '成员有未结算的冻结余额', reason: 'GATEX_MEMBER_HAS_FROZEN_BALANCE' }, times: 1 })
    }, 'leftovers-table')
    click(settle(rows()[0])!)
    click(btn('结清', await dialog())!)
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error' && x.message.includes('冻结')))
    expect(rows()).toHaveLength(1)
  })

  it('a failed read shows the error with a retry; a list with nothing in it says so', async () => {
    await open('/billing/all?tab=leftovers', () => setMockFault({ method: 'GET', path: '/gatex/admin/leftovers', status: 500, body: { code: 500, message: '余留暂不可用' }, times: 1 }), 'leftovers-table')
    expect(text('[data-test=list-error]')).toContain('余留暂不可用')
    click($('[data-test=list-error] button'))
    await waitFor(() => !!$('[data-test=list-empty]'))
    expect($('[data-test=list-empty]')!.textContent).toContain('没有需要处理的余留')
  })
})
