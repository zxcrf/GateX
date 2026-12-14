import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockLogoutFailures } from '@/api/mock/adminData'
import * as team from '@/api/team'
import UsersView from '../UsersView.vue'
import { $, $$, btn, captureRequests, click, menuItem, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const emailOf = (r: Element) => r.querySelector('[data-test=user-email]')!.textContent
const rowOf = (email: string) => rows().find((r) => emailOf(r) === email)!
const emails = () => rows().map(emailOf)
const money = (s: string) => Number(s.replace(/[¥,]/g, ''))
const statValue = (key: string) => $(`[data-test=${key}] [data-test=stat-value]`)!.textContent!.trim()
const users = () => cap.where('GET', '/gatex/admin/users')
const labelFor = (text: string) => $$('label').find((l) => l.textContent!.trim() === text)!.getAttribute('for')!

async function mount(email = 'admin@gatex.dev', url = '/platform/users', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(UsersView, '/platform/users', email, 0, url, setup)
  await waitFor(() => rows().length > 0 || !!$('[data-test^=list-]'))
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  expect(JSON.stringify(document.body.innerHTML)).not.toMatch(/Reset-[a-z0-9]{8}A1/)
  con.restore()
  cleanup()
})

describe('UsersView (GET /gatex/admin/users)', () => {
  it('fills one screen with a scrolling table and fixed pagination', async () => {
    await mount()
    const table = $('[data-test=users-table]')!
    const pane = table.parentElement!
    const page = pane.parentElement!
    expect(page.className).toContain('h-full')
    expect(page.className).toContain('min-h-0')
    expect(pane.className).toContain('min-h-0')
    expect(pane.className).toContain('flex-1')
    for (const className of ['flex', 'min-h-0', 'max-h-full', 'flex-col', 'overflow-hidden']) expect(table.className).toContain(className)
    expect($('[data-test=pagination-total]')!.parentElement!.className).toContain('shrink-0')
  })

  it('loads the first page with the server defaults', async () => {
    await mount()
    expect(users()).toHaveLength(1)
    expect(users()[0].params).toMatchObject({ page: 1, page_size: 20 })
    expect(users()[0].params).not.toHaveProperty('search')
    expect(emails()).toEqual(expect.arrayContaining(['admin@gatex.dev', 'alice@gatex.dev', 'bob@gatex.dev']))
    expect($$('thead th').map((th) => th.textContent!.trim())).toEqual(['用户', '联系方式', '状态', '成员关系数', '余额', '最近登录', '操作'])
  })

  it('the 用户 cell is a round avatar and the name (the e-mail when there is no name); 联系方式 is the e-mail', async () => {
    await mount()
    for (const r of rows()) {
      expect(r.querySelector('[data-test=user-avatar]')!.className).toContain('rounded-full')
      expect(r.querySelector('[data-test=user-name]')!.textContent!.trim()).not.toBe('')
    }
  })

  it('four stat cards: the list total and the sum / funded / in-debt figures of the current page', async () => {
    await mount()
    const balances = rows().map((r) => money(r.querySelector('[data-test=user-balance]')!.textContent!))
    expect($$('[data-test=user-stats] .gx-card')).toHaveLength(4)
    expect(statValue('stat-total')).toBe(String(rows().length))
    const sum = balances.reduce((a, b) => a + b, 0)
    expect(money(statValue('stat-balance'))).toBeCloseTo(sum, 4)
    expect(statValue('stat-funded')).toBe(String(balances.filter((b) => b > 0).length))
    expect(statValue('stat-debt')).toBe(String(balances.filter((b) => b < 0).length))
  })

  it('shows how many memberships each person has (membership_count from the server)', async () => {
    await mount()
    const count = (email: string) => rowOf(email).querySelector('[data-test=membership-count]')!.textContent
    expect(count('alice@gatex.dev')).toBe('2')
    expect(count('admin@gatex.dev')).toBe('1')
  })

  it('search and status are SERVER side (search / status request params) and mirrored in the URL', async () => {
    const { router } = await mount()
    setInput($<HTMLInputElement>('form input'), '  ALICE ')
    click($('[data-test=qf-search]'))
    await waitFor(() => users().length === 2 && emails().length === 1)
    expect(users()[1].params).toMatchObject({ search: 'ALICE', page: 1 })
    expect(emails()).toEqual(['alice@gatex.dev'])
    await waitFor(() => String(router.currentRoute.value.query.search).trim() === 'ALICE')
    click($('[data-test=qf-reset]'))
    await waitFor(() => users().length === 3 && emails().length > 3)
    expect(users()[2].params).not.toHaveProperty('search')
    await pickOption(labelFor('状态'), '已停用')
    await waitFor(() => users().length === 4)
    expect(users()[3].params).toMatchObject({ status: 'disabled' })
    await waitFor(() => router.currentRoute.value.query.status === 'disabled')
    expect($('[data-test=list-no-results]')).not.toBeNull() // nobody is disabled yet
  })

  it('pagination is real: page and page_size go to the server', async () => {
    await mount('admin@gatex.dev', '/platform/users?page_size=10', async () => {
      for (const n of [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]) await team.createMember(1, { email: `extra${n}@example.com`, role: 'team_member' })
    })
    expect(users()[0].params).toMatchObject({ page: 1, page_size: 10 })
    expect(emails()).toHaveLength(10)
    click(btn('2'))
    await waitFor(() => users().length === 2 && emails().length > 0 && !emails().includes('admin@gatex.dev'))
    expect(users()[1].params).toMatchObject({ page: 2, page_size: 10 })
  })

  it('reset password: asks first, sends the request, shows the new password once in a dialog only 已保存 closes', async () => {
    await mount()
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '重置密码'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('bob@gatex.dev')
    expect(cap.where('POST', '/reset-password')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !!$('[data-test=secret-value]'))
    expect(cap.where('POST', '/reset-password')).toHaveLength(1)
    expect(cap.where('POST', '/reset-password')[0].url).toMatch(/\/gatex\/admin\/users\/\d+\/reset-password/)
    const password = $('[data-test=secret-value]')!.textContent!
    expect(password).toMatch(/^Reset-/)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect($('[data-test=secret-value]')).not.toBeNull()
    click($('[data-test=secret-saved]'))
    await waitFor(() => !$('[data-test=secret-value]'))
    expect(document.body.innerHTML).not.toContain(password)
    await waitFor(() => !!rowOf('bob@gatex.dev').querySelector('[data-test=must-change]'))
  })

  it('disable and enable send the status, show the reason, and reload the list', async () => {
    await mount()
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '停用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect(cap.where('PATCH', '/gatex/admin/users/')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => rowOf('bob@gatex.dev').textContent!.includes('已停用'))
    expect(cap.where('PATCH', '/gatex/admin/users/')[0].body).toEqual({ status: 'disabled' })
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=disabled-reason]')!.textContent).toBe('管理员停用')
    await waitFor(() => !$('[data-test=confirm-ok]'))
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '启用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !rowOf('bob@gatex.dev').textContent!.includes('已停用'))
    expect(cap.where('PATCH', '/gatex/admin/users/')[1].body).toEqual({ status: 'active' })
  })

  it('the administrator\'s own account cannot be disabled (reason as visible text); reset and forced logout stay available', async () => {
    await mount()
    click(rowOf('admin@gatex.dev').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const item = (label: string) => $$('[role=menuitem]').find((e) => e.textContent!.trim().startsWith(label))!
    expect($$('[role=menuitem]')).toHaveLength(8)
    expect($$('[role=menuitem]').map((e) => (e.querySelector('.truncate')?.textContent ?? e.textContent)!.trim())).toEqual(['充值', '扣减余额', '余额记录', '限额', '重置密码', '强制下线', '停用', '删除用户'])
    expect(item('充值').hasAttribute('disabled')).toBe(false)
    expect(item('限额').hasAttribute('disabled')).toBe(false)
    expect(item('停用').hasAttribute('disabled')).toBe(true)
    expect(item('停用').textContent).toContain('平台管理员账号不能停用或删除')
    expect(item('删除用户').hasAttribute('disabled')).toBe(true)
    expect(item('删除用户').textContent).toContain('平台管理员账号不能停用或删除')
    expect(item('重置密码').hasAttribute('disabled')).toBe(false)
    expect(item('强制下线').hasAttribute('disabled')).toBe(false)
  })

  it('person-level forced logout asks first, sends one POST and reports success', async () => {
    await mount()
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '强制下线'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect(cap.where('POST', '/force-logout')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/users/').filter((r) => r.url.endsWith('/force-logout')).length === 1)
    await waitFor(() => useToast().toasts.value.some((x) => x.message === '已强制该账号下线'))
  })

  it('an incomplete forced logout (500 with failed[]) opens the shared outcome dialog listing the memberships', async () => {
    await mount()
    setMockLogoutFailures([4]) // bob's membership
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '强制下线'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !!$('[data-test=outcome-dialog]'))
    expect($('[data-test=outcome-dialog]')!.textContent).toContain('有 1 个成员关系的登录凭据未能收回')
    expect($('[data-test=outcome-rows]')!.textContent).toContain('收回失败')
    expect(useToast().toasts.value.some((x) => x.type === 'error')).toBe(false)
  })

  it('a server refusal is a toast, not swallowed', async () => {
    await mount()
    setMockFault({ method: 'PATCH', path: '/gatex/admin/users/:id', status: 409, body: { code: 409, message: 'x', reason: 'GATEX_PLATFORM_ADMIN_HOLDER' }, times: 1 })
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '停用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error'))
    expect(useToast().toasts.value.find((x) => x.type === 'error')!.message).toBe('平台管理员账号不能被降级、停用、移除或删除')
  })

  it('a refused or failed disable still reloads the list so it shows what is true now', async () => {
    await mount()
    const before = users().length
    setMockFault({ method: 'PATCH', path: '/gatex/admin/users/:id', status: 500, body: { code: 500, message: 'x', reason: 'INTERNAL_ERROR' }, times: 1 })
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '停用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error'))
    await waitFor(() => users().length === before + 1)
  })

  it('the list error is inline with retry', async () => {
    cap = captureRequests()
    const r = mountView(UsersView, '/platform/users', 'admin@gatex.dev', 0, '/platform/users', async () => {
      setMockFault({ method: 'GET', path: '/gatex/admin/users', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL_ERROR' }, times: 1 })
    })
    await r
    await waitFor(() => !!$('[data-test=list-error]'))
    // a failed load is not a zero: the stat cards show a dash
    for (const k of ['stat-total', 'stat-balance', 'stat-funded', 'stat-debt']) expect(statValue(k)).toBe('-')
    click(btn('重试', $('[data-test=list-error]')!))
    await waitFor(() => emails().length > 0)
    expect(statValue('stat-total')).not.toBe('-')
  })

  it('a disabled person is a red pill, 待改密 is a warning pill, an enabled one green', async () => {
    await mount()
    click(await menuItem(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]')!, '停用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => rowOf('bob@gatex.dev').querySelector('[data-test=user-state]')!.className.includes('danger'))
    expect(rowOf('alice@gatex.dev').querySelector('[data-test=user-state]')!.className).toContain('success')
    const mustChange = $$('[data-test=must-change]')
    for (const el of mustChange) expect(el.className).toMatch(/rounded-full.*warning|warning.*rounded-full/)
  })

  it('a person without a display name shows the local part of the e-mail as the name; the contact keeps the full e-mail', async () => {
    await mount('admin@gatex.dev', '/platform/users', async () => {
      await team.createMember(1, { email: 'noname.person@example.com', role: 'team_member' })
    })
    const r = rowOf('noname.person@example.com')
    expect(r.querySelector('[data-test=user-name]')!.textContent).toBe('noname.person')
  })

  it('does not expose natural-person VIP badges or row-menu VIP actions (VIP is unified on API keys)', async () => {
    await mount()
    expect($('[data-test=user-vip-badge]')).toBeNull()
    click(rowOf('bob@gatex.dev').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const labels = $$('[role=menuitem]').map((e) => (e.querySelector('.truncate')?.textContent ?? e.textContent)!.trim())
    expect(labels).not.toContain('设为 VIP')
    expect(labels).not.toContain('取消 VIP')
  })
})

describe('person memberships drawer', () => {
  it('loads the person\'s memberships from the per-person endpoint (no team-list search, no paging)', async () => {
    await mount()
    click(rowOf('alice@gatex.dev').querySelector('[data-test=row-inline]'))
    await waitFor(() => $$('.drawer-panel tbody tr td').length > 3 && !$('.drawer-panel .gx-skeleton'))
    expect(cap.where('GET', '/gatex/admin/users/').filter((r) => r.url.endsWith('/memberships'))).toHaveLength(1)
    expect(cap.where('GET', '/gatex/team/teams/1/members')).toHaveLength(0)
    const teams = $$('.drawer-panel tbody tr').filter((r) => r.querySelector('td')).map((r) => r.querySelector('td')!.textContent!.replace(/\s+/g, ' ').trim())
    expect(teams).toEqual(['研发中心rd', '平台组platform'])
    expect($('.drawer-panel')!.textContent).toContain('alice@gatex.dev')
  })

  it('強制下线 asks first, then ends that membership\'s credentials', async () => {
    await mount()
    click(rowOf('bob@gatex.dev').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('.drawer-panel [data-test=row-more]'))
    // 充值 inline, 扣减余额 and 强制下线 behind ⋮ (AIStack: three actions, the first inline)
    click(await menuItem($('.drawer-panel [data-test=row-more]')!, '强制下线'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('[data-test=confirm-message]')!.textContent).toBe('「bob@gatex.dev」在「平台组」的登录状态将立即失效。确定继续吗？')
    expect(cap.where('POST', '/force-logout')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cap.where('POST', '/force-logout').length === 1)
    expect(cap.where('POST', '/force-logout')[0].url).toContain('/gatex/team/members/4/force-logout')
    await waitFor(() => useToast().toasts.value.some((x) => x.message === '已强制该成员下线'))
  })

  it('the administrator\'s own membership cannot be forced out, with the reason visible', async () => {
    await mount()
    click(rowOf('admin@gatex.dev').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('.drawer-panel [data-test=row-more]'))
    const item = await menuItem($('.drawer-panel [data-test=row-more]')!, '强制下线')
    expect(item.hasAttribute('disabled')).toBe(true)
    expect(item.textContent).toContain('平台管理员账号不能通过团队管理修改') // visible, not only a tooltip
    item.click()
    await flushPromises()
    expect($('[data-test=confirm-ok]')).toBeNull()
  })
})
