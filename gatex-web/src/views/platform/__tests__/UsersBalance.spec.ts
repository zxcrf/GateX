import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockBalance } from '@/api/mock/teamData'
import { createUser } from '@/api/admin'
import * as team from '@/api/team'
import UsersView from '../UsersView.vue'
import { $, $$, captureRequests, click, menuItem, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=users-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (email: string) => rows().find((r) => r.querySelector('[data-test=user-email]')!.textContent === email)!
const balanceOf = (email: string) => rowOf(email).querySelector('[data-test=user-balance]')!.textContent
const toasts = () => useToast().toasts.value.map((x) => x.message)
const modal = () => $('.modal-content')
const title = () => $('.modal-content .modal-title')!.textContent!.trim()
const save = () => click($('[data-test=balance-save]'))
const mints = () => cap.where('POST', '/gatex/admin/members/').filter((r) => r.url.endsWith('/mint'))
const deducts = () => cap.where('POST', '/gatex/admin/members/').filter((r) => r.url.endsWith('/deduct'))
const accountOptions = () => $$('[role=option]').map((o) => o.textContent!.replace(/\s+/g, ' ').trim())

async function mount(setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(UsersView, '/platform/users', 'admin@gatex.dev', 0, '/platform/users', setup)
  await waitFor(() => rows().length > 0)
  await flushPromises()
  return r
}

/** Opens a row's ⋮ item and waits for the balance dialog. */
async function openDialog(email: string, label: '充值' | '扣减余额') {
  click(await menuItem(rowOf(email).querySelector('[data-test=row-more]')!, label))
  await waitFor(() => !!$('#balance-amount'))
  await flushPromises()
}

async function pickAccount(teamName: string) {
  click(document.getElementById('balance-account'))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.includes(teamName)))
  await flushPromises()
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('用户管理 · 余额 column', () => {
  it('shows the sum of the live memberships\' balances, four decimals, right-aligned like the count', async () => {
    await mount()
    expect(balanceOf('alice@gatex.dev')).toBe('¥700.0000') // 研发中心 500 + 平台组 200
    expect(balanceOf('admin@gatex.dev')).toBe('¥1,000.0000')
    expect(balanceOf('bob@gatex.dev')).toBe('¥50.0000')
    expect(balanceOf('frank@gatex.dev')).toBe('¥0.0000') // removed: not counted
    const th = $$('[data-test=users-table] thead th').find((x) => x.textContent!.trim() === '余额')!
    expect(th.className).toContain('text-right')
  })

  it('the row menu leads with 充值 / 扣减余额 / 余额记录, each with its icon; 成员关系 stays the inline action', async () => {
    await mount()
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=row-inline]')!.getAttribute('aria-label')).toBe('成员关系')
    click(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const items = $$('[role=menuitem]')
    expect(items.slice(0, 3).map((e) => e.querySelector('.truncate')!.textContent!.trim())).toEqual(['充值', '扣减余额', '余额记录'])
    for (const e of items) expect(e.querySelector('svg'), e.textContent!).not.toBeNull()
  })

  it('a person in no team cannot be topped up or debited, and the menu says why', async () => {
    await mount(async () => void (await createUser({ email: 'zoe@gatex.dev' })))
    click(rowOf('zoe@gatex.dev').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    for (const label of ['充值', '扣减余额']) {
      const item = $$('[role=menuitem]').find((e) => e.querySelector('.truncate')!.textContent!.trim() === label)!
      expect(item.hasAttribute('disabled'), label).toBe(true)
      expect(item.textContent).toContain('该用户未加入团队，没有可操作的账号')
    }
    $$('[role=menuitem]')[0].click()
    await flushPromises()
    expect(cap.where('GET', '/memberships')).toHaveLength(0)
    expect($('#balance-amount')).toBeNull()
  })
})

describe('用户管理 · 充值', () => {
  it('a person with several memberships picks the account; the preview shows the balance before and after', async () => {
    await mount()
    await openDialog('alice@gatex.dev', '充值')
    expect(cap.where('GET', '/gatex/admin/users/2/memberships')).toHaveLength(1)
    expect(title()).toBe('充值：alice@gatex.dev')
    // nothing is preselected when there is a choice: money must not land on the wrong team by default
    expect($('#balance-account')!.textContent).toContain('选择要操作的团队账号')
    expect($('[data-test=balance-current]')!.textContent).toContain('-')
    setInput($<HTMLInputElement>('#balance-amount'), '25')
    save()
    await flushPromises()
    expect($('[data-test=balance-account-error]')!.textContent).toBe('请选择团队账号')
    expect(mints()).toHaveLength(0)

    click(document.getElementById('balance-account'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect(accountOptions()).toEqual(['研发中心（rd）¥500.0000', '平台组（platform）¥200.0000'])
    click($$('[role=option]').find((o) => o.textContent!.includes('平台组')))
    await flushPromises()
    expect($('[data-test=balance-account-error]')).toBeNull()
    expect($('[data-test=balance-current]')!.textContent).toContain('¥200.0000')
    expect($('[data-test=balance-after]')!.textContent).toContain('¥225.0000')
    setInput($<HTMLInputElement>('#balance-amount'), '0.5')
    await flushPromises()
    expect($('[data-test=balance-after]')!.textContent).toContain('¥200.5000')
    setInput($<HTMLInputElement>('#balance-notes'), ' 季度 ')
    save()
    await waitFor(() => !modal())
    expect(mints()).toHaveLength(1)
    expect(mints()[0].url).toContain('/gatex/admin/members/3/mint')
    expect(mints()[0].body).toEqual({ amount: 0.5, notes: '季度' })
    expect(mints()[0].headers['Idempotency-Key']).toMatch(/^[\w-]{8,}$/)
    expect(toasts()).toContain('已充值')
    await waitFor(() => balanceOf('alice@gatex.dev') === '¥700.5000')
  })

  it('a single live membership is preselected; only active memberships are offered', async () => {
    await mount(async () => {
      // bob also joins 市场部 and that membership is disabled: it is not an account money can go to
      const res = await team.createMember(4, { email: 'bob@gatex.dev', role: 'team_member' })
      await team.setMemberStatus(res.data.member.id, 'disabled')
    })
    await openDialog('bob@gatex.dev', '充值')
    expect($('#balance-account')!.textContent).toContain('平台组（platform）')
    expect($('[data-test=balance-current]')!.textContent).toContain('¥50.0000')
    click(document.getElementById('balance-account'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect(accountOptions()).toEqual(['平台组（platform）¥50.0000'])
  })

  it('a person whose memberships are all disabled gets the reason and no confirm', async () => {
    await mount()
    await openDialog('erin@gatex.dev', '充值')
    expect($('[data-test=balance-no-account]')!.textContent).toContain('该用户没有可操作的团队账号')
    expect($('#balance-account')).toBeNull()
    expect(($('[data-test=balance-save]') as HTMLButtonElement).disabled).toBe(true)
    expect(($('#balance-amount') as HTMLInputElement).disabled).toBe(true)
  })

  it('a failed memberships read is a toast and opens nothing', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/gatex/admin/users/:id/memberships', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL_ERROR' }, times: 1 })
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '充值'))
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error'))
    expect($('#balance-amount')).toBeNull()
  })
})

describe('用户管理 · 扣减余额', () => {
  it('全部 fills the whole balance, the preview reaches zero, the confirm is the danger button and posts to /deduct', async () => {
    await mount()
    await openDialog('bob@gatex.dev', '扣减余额')
    expect(title()).toBe('扣减余额：bob@gatex.dev')
    expect($('[data-test=balance-save]')!.className).toContain('gx-btn-danger')
    expect($('[data-test=balance-deduct-note]')!.textContent).toContain('不转入任何账号')
    click($('[data-test=balance-all]'))
    await flushPromises()
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('50')
    expect($('[data-test=balance-after]')!.textContent).toContain('¥0.0000')
    save()
    await waitFor(() => !modal())
    expect(deducts()).toHaveLength(1)
    expect(deducts()[0].url).toContain('/gatex/admin/members/4/deduct')
    expect(deducts()[0].body).toEqual({ amount: 50 })
    expect(deducts()[0].headers['Idempotency-Key']).toBeTruthy()
    expect(toasts()).toContain('已扣减余额')
    await waitFor(() => balanceOf('bob@gatex.dev') === '¥0.0000')
  })

  it('全部 keeps the 8 decimals of the balance, never rounding above it', async () => {
    await mount(async () => setMockBalance(4, 12.34567891))
    await openDialog('bob@gatex.dev', '扣减余额')
    click($('[data-test=balance-all]'))
    await flushPromises()
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('12.34567891')
    expect($('#balance-amount-desc')!.textContent).not.toContain('超过')
  })

  it('more than the balance is an inline error as soon as it is typed, and nothing is sent', async () => {
    await mount()
    await openDialog('bob@gatex.dev', '扣减余额')
    setInput($<HTMLInputElement>('#balance-amount'), '60')
    await flushPromises()
    expect($('#balance-amount-desc')!.textContent).toBe('超过该账号当前余额')
    expect($('[data-test=balance-after]')!.className).not.toContain('text-danger')
    expect($('[data-test=balance-after] .text-danger-500')!.textContent).toBe('-¥10.0000')
    save()
    await flushPromises()
    expect(deducts()).toHaveLength(0)
    expect(modal()).not.toBeNull()
    setInput($<HTMLInputElement>('#balance-amount'), '50')
    await flushPromises()
    expect($('#balance-amount-desc')!.textContent).not.toContain('超过')
  })

  it('an account without balance stays selectable but says there is nothing to take; 全部 is off', async () => {
    await mount()
    await openDialog('dave@gatex.dev', '扣减余额') // dave: 研发中心, balance 0
    expect($('#balance-amount-desc')!.textContent).toBe('该账号没有可扣减的余额')
    expect(($('[data-test=balance-all]') as HTMLButtonElement).disabled).toBe(true)
    setInput($<HTMLInputElement>('#balance-amount'), '1')
    save()
    await flushPromises()
    expect(deducts()).toHaveLength(0)
  })

  it('the server\'s 409 GATEX_MEMBER_BALANCE_INSUFFICIENT (the balance moved meanwhile) is shown in the dialog', async () => {
    await mount()
    await openDialog('bob@gatex.dev', '扣减余额')
    setMockBalance(4, 10) // spent behind the page's back
    setInput($<HTMLInputElement>('#balance-amount'), '40')
    save()
    await waitFor(() => !!$('[data-test=balance-error]'))
    expect($('[data-test=balance-error]')!.textContent).toBe('扣减金额超过该账号的余额')
    expect($('[data-test=balance-unknown]')).toBeNull()
    expect(modal()).not.toBeNull()
  })

  it('an unknown outcome keeps the key for that account; another account starts clean, picking it again resumes', async () => {
    await mount(async () => {
      setMockFault({ method: 'POST', path: '/gatex/admin/members/:id/deduct', networkError: true, times: 1 })
    })
    await openDialog('alice@gatex.dev', '扣减余额')
    await pickAccount('平台组')
    setInput($<HTMLInputElement>('#balance-amount'), '7')
    save()
    await waitFor(() => !!$('[data-test=balance-unknown]'))
    expect($('[data-test=balance-unknown]')!.textContent).toContain('扣减可能已经生效')
    await pickAccount('研发中心')
    expect($('[data-test=balance-unknown]')).toBeNull()
    await pickAccount('平台组')
    expect($('[data-test=balance-unknown]')).not.toBeNull()
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('7')
    save()
    await waitFor(() => !modal())
    const keys = deducts().map((c) => c.headers['Idempotency-Key'])
    expect(keys).toHaveLength(2)
    expect(keys[0]).toBe(keys[1])
    expect(deducts().map((c) => c.url)).toEqual([expect.stringContaining('/members/3/deduct'), expect.stringContaining('/members/3/deduct')])
  })
})

describe('用户管理 · 余额记录', () => {
  it('one tab per membership, the person\'s own accounts named; mint and deduct rows have one side "-"', async () => {
    await mount(async () => {
      await team.mintBalance(3, { amount: 8, notes: '补贴' }, 'h1')
      await team.deductBalance(3, { amount: 3 }, 'h2')
    })
    click(await menuItem(rowOf('alice@gatex.dev').querySelector('[data-test=row-more]')!, '余额记录'))
    await waitFor(() => !!$('.drawer-panel [role=tab]'))
    expect($('.drawer-panel .drawer-title')!.textContent).toBe('alice@gatex.dev 的余额记录')
    expect($$('.drawer-panel [role=tab]').map((b) => b.textContent!.trim())).toEqual(['研发中心', '平台组'])
    await waitFor(() => cap.where('GET', '/gatex/team/members/2/transfers').length === 1)
    click($$('.drawer-panel [role=tab]')[1])
    const ledgerRows = () => $$('.drawer-panel tbody tr').filter((r) => r.querySelectorAll('td').length > 3)
    await waitFor(() => ledgerRows().length === 2)
    expect(cap.where('GET', '/gatex/team/members/3/transfers')).toHaveLength(1)
    const cells = ledgerRows().map((r) => [...r.querySelectorAll('td')].map((c) => c.textContent!.trim()))
    // newest first: the deduct (from alice's 平台组 account, to nobody), then the mint (from nobody)
    expect(cells.map((c) => c.slice(1, 5))).toEqual([
      ['扣减', '¥3.00', 'alice@gatex.dev（平台组）', '-'],
      ['发放', '¥8.00', '-', 'alice@gatex.dev（平台组）']
    ])
    expect(cells[1][5]).toBe('补贴')
  })
})

describe('成员关系 drawer · 充值 / 扣减余额', () => {
  const openDrawer = async (email: string) => {
    click(rowOf(email).querySelector('[data-test=row-inline]'))
    await waitFor(() => $$('.drawer-panel [data-test=membership-balance]').length > 0)
  }
  const drawerRow = (teamName: string) => $$('.drawer-panel tbody tr').find((r) => r.querySelector('td')?.textContent?.includes(teamName))!

  it('each live membership has 充值 inline and 扣减余额 / 强制下线 behind ⋮, with icons', async () => {
    await mount()
    await openDrawer('alice@gatex.dev')
    const row = drawerRow('平台组')
    const inline = row.querySelector('[data-test=row-inline]')!
    expect(inline.getAttribute('aria-label')).toBe('充值')
    expect(inline.querySelector('svg')).not.toBeNull()
    click(row.querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    expect($$('[role=menuitem]').map((e) => e.querySelector('.truncate')!.textContent!.trim())).toEqual(['扣减余额', '强制下线'])
    for (const e of $$('[role=menuitem]')) expect(e.querySelector('svg')).not.toBeNull()
  })

  it('充值 credits that membership (no account choice), then the drawer and the users list reload', async () => {
    await mount()
    await openDrawer('alice@gatex.dev')
    click(drawerRow('平台组').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#balance-amount'))
    expect(title()).toBe('充值：alice@gatex.dev（平台组）')
    expect($('#balance-account')).toBeNull()
    expect($('[data-test=balance-current]')!.textContent).toContain('¥200.0000')
    const before = cap.where('GET', '/gatex/admin/users').filter((r) => !r.url.includes('/memberships')).length
    setInput($<HTMLInputElement>('#balance-amount'), '10')
    save()
    await waitFor(() => !modal())
    expect(mints()[0].url).toContain('/gatex/admin/members/3/mint')
    await waitFor(() => drawerRow('平台组').querySelector('[data-test=membership-balance]')!.textContent === '¥210.0000')
    await waitFor(() => cap.where('GET', '/gatex/admin/users').filter((r) => !r.url.includes('/memberships')).length === before + 1)
    await waitFor(() => balanceOf('alice@gatex.dev') === '¥710.0000')
  })

  it('扣减余额 from the drawer debits that membership', async () => {
    await mount()
    await openDrawer('alice@gatex.dev')
    click(await menuItem(drawerRow('研发中心').querySelector('[data-test=row-more]')!, '扣减余额'))
    await waitFor(() => !!$('#balance-amount'))
    expect(title()).toBe('扣减余额：alice@gatex.dev（研发中心）')
    click($('[data-test=balance-all]'))
    await flushPromises()
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('500')
    save()
    await waitFor(() => !modal())
    expect(deducts()[0].url).toContain('/gatex/admin/members/2/deduct')
    await waitFor(() => drawerRow('研发中心').querySelector('[data-test=membership-balance]')!.textContent === '¥0.0000')
    await waitFor(() => balanceOf('alice@gatex.dev') === '¥200.0000')
  })

  it('a disabled membership cannot be topped up or debited, with the reason visible', async () => {
    await mount()
    await openDrawer('erin@gatex.dev')
    const row = drawerRow('市场部')
    const inline = row.querySelector<HTMLButtonElement>('[data-test=row-inline]')!
    expect(inline.disabled).toBe(true)
    expect(inline.getAttribute('aria-label')).toBe('充值（该成员关系已停用，不能充值或扣减）')
    const item = await menuItem(row.querySelector('[data-test=row-more]')!, '扣减余额')
    expect(item.hasAttribute('disabled')).toBe(true)
    expect(item.textContent).toContain('该成员关系已停用，不能充值或扣减')
  })
})
