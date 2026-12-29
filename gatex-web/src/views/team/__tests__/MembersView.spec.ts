import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import * as api from '@/api/team'
import MembersView from '../MembersView.vue'
import { $, $$, btn, captureRequests, click, menuItem, mountView, pickOption, setInput, spyConsole, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (email: string) => rows().find((r) => r.querySelector('[data-test=member-email]')?.textContent === email)!
const emails = () => rows().map((r) => r.querySelector('[data-test=member-email]')?.textContent)
const more = (email: string) => rowOf(email).querySelector('[data-test=row-more]')!
const inline = (email: string) => rowOf(email).querySelector('[data-test=row-inline]')!
const items = async (email: string) => {
  click(more(email))
  await waitFor(() => $$('[role=menuitem]').length > 0)
  const list = $$('[role=menuitem]').map((e) => ({ label: e.querySelector('.truncate')!.textContent!.trim(), disabled: e.hasAttribute('disabled'), title: e.getAttribute('title') }))
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  await flushPromises()
  return list
}
const labelFor = (text: string) => $$('label').find((l) => l.textContent!.trim().startsWith(text))!.getAttribute('for')!

async function mount(email: string, index = 0, url = '/team/members', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(MembersView, '/team/members', email, index, url, setup)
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
  expect(con.leaked()).toBe(false)
  expect(JSON.stringify([]) && document.body.innerHTML).not.toMatch(/Tmp-[a-z0-9]{8}A1/)
  con.restore()
  cleanup()
})

describe('MembersView list', () => {
  it('defaults to the actor\'s own team; the self row of a team admin is locked with the reason, other rows are not', async () => {
    await mount('alice@gatex.dev', 0)
    expect(emails()).toEqual(['alice@gatex.dev', 'dave@gatex.dev'])
    expect(cap.where('GET', '/teams/2/members')).toHaveLength(1)
    const self = await items('alice@gatex.dev')
    expect(self.find((i) => i.label === '停用')).toMatchObject({ disabled: true, title: '不能对自己执行该操作' })
    expect(self.find((i) => i.label === '额度调拨')).toMatchObject({ disabled: true })
    expect(self.find((i) => i.label === '调拨记录')).toMatchObject({ disabled: false })
    expect(self.find((i) => i.label === '限额')).toMatchObject({ disabled: true, title: '自己的限额由上级管理员设置' })
    expect(inline('alice@gatex.dev').hasAttribute('disabled')).toBe(false)
    const other = await items('dave@gatex.dev')
    expect(other.filter((i) => i.disabled)).toHaveLength(0)
    expect(other.map((i) => i.label)).toEqual(['调整角色', '额度调拨', '限额', '调拨记录', '停用', '强制下线', '移除'])
  })

  it('platform admin: the own (platform) row cannot be modified; 发放额度 is offered only to the platform', async () => {
    await mount('admin@gatex.dev')
    expect(emails()).toEqual(['admin@gatex.dev', 'totp@gatex.dev'])
    const self = await items('admin@gatex.dev')
    expect(self.find((i) => i.label === '移除')).toMatchObject({ disabled: true, title: '平台管理员账号不能通过团队管理修改' })
    const other = await items('totp@gatex.dev')
    // 移动团队 is platform only (right after 调整角色); 扣减余额 right after 发放额度 (both platform only)
    expect(other.map((i) => i.label)).toEqual(['调整角色', '移动团队', '额度调拨', '限额', '调拨记录', '发放额度', '扣减余额', '停用', '强制下线', '移除'])
    cleanup()
    await mount('alice@gatex.dev', 0)
    expect((await items('dave@gatex.dev')).map((i) => i.label)).not.toContain('发放额度')
    expect((await items('dave@gatex.dev')).map((i) => i.label)).not.toContain('扣减余额')
  })

  it('the team picker lists the scope and changes ?team= (the default team is omitted from the URL)', async () => {
    const { router } = await mount('alice@gatex.dev', 0)
    await pickOption('members-team', 'PLATFORM（platform）'.replace('PLATFORM', '平台组'))
    await waitFor(() => emails().includes('bob@gatex.dev'))
    expect(router.currentRoute.value.query.team).toBe('3')
    expect(cap.where('GET', '/teams/3/members')).toHaveLength(1)
    expect(emails()).toEqual(['alice@gatex.dev', 'bob@gatex.dev', 'newbie@gatex.dev', 'carol@gatex.dev'])
    await pickOption('members-team', '研发中心（rd）')
    await waitFor(() => emails().includes('dave@gatex.dev'))
    expect(router.currentRoute.value.query.team).toBeUndefined()
  })

  it('a deep link restores team, status and subtree; a bad ?team is dropped', async () => {
    const { router } = await mount('alice@gatex.dev', 0, '/team/members?team=3&status=all&subtree=1')
    expect(emails()).toContain('frank@gatex.dev')
    expect(cap.where('GET', '/teams/3/members')[0].params).toMatchObject({ status: 'all', subtree: 1 })
    expect(($('#members-team') as HTMLElement).textContent).toContain('平台组')
    cleanup()
    const r2 = await mount('alice@gatex.dev', 0, '/team/members?team=1e21')
    await flushPromises()
    expect(r2.router.currentRoute.value.query).toEqual({})
    expect(router).toBeDefined()
  })

  it('status and subtree are server-side filters; the subtree adds a team column', async () => {
    const { router } = await mount('alice@gatex.dev', 0)
    await pickOption(labelFor('状态'), '已移除')
    await waitFor(() => cap.where('GET', '/teams/2/members').length === 2)
    expect(cap.where('GET', '/teams/2/members')[1].params.status).toBe('removed')
    await waitFor(() => router.currentRoute.value.query.status === 'removed')
    click($('[data-test=qf-reset]'))
    await waitFor(() => emails().includes('alice@gatex.dev'))
    click($('[data-test=subtree]'))
    await waitFor(() => emails().includes('bob@gatex.dev'))
    expect(cap.where('GET', '/teams/2/members').at(-1)!.params.subtree).toBe(1)
    expect($$('thead th').map((th) => th.textContent!.trim())).toContain('团队')
  })

  it('keyword, role, status, subtree and paging are all SERVER side: the request carries q / role / page / page_size', async () => {
    const { router } = await mount('admin@gatex.dev', 0, '/team/members?subtree=1')
    const members = () => cap.where('GET', '/teams/1/members')
    expect(members()[0].params).toMatchObject({ page: 1, page_size: 20, subtree: 1 })
    expect(members()[0].params).not.toHaveProperty('q')
    setInput($<HTMLInputElement>('form input'), '  CAROL ')
    click($('[data-test=qf-search]'))
    await waitFor(() => emails().length === 1 && members().length === 2)
    expect(members()[1].params).toMatchObject({ q: 'CAROL', page: 1, page_size: 20, subtree: 1 }) // trimmed, sent as typed
    expect(emails()).toEqual(['carol@gatex.dev'])
    expect(document.body.textContent).toContain('共 1 条')
    await waitFor(() => String(router.currentRoute.value.query.search).trim() === 'CAROL')
    click($('[data-test=qf-reset]')) // reset clears 含下级 too
    await waitFor(() => members().length === 3)
    expect(members()[2].params).not.toHaveProperty('q')
    expect(members()[2].params).not.toHaveProperty('subtree')
    await pickOption(labelFor('角色'), '团队管理员')
    await waitFor(() => members().length === 4)
    expect(members()[3].params).toMatchObject({ role: 'team_admin' })
    expect(emails().every((e) => ['admin@gatex.dev', 'totp@gatex.dev'].includes(e!))).toBe(true)
  })

  it('pagination is real: page and page_size go to the server and the total is the server\'s', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?subtree=1&status=all&page_size=10', async () => {
      for (const n of [1, 2, 3]) await api.createMember(1, { email: `extra${n}@example.com`, role: 'team_member' })
    })
    const members = () => cap.where('GET', '/teams/1/members')
    expect(members()[0].params).toMatchObject({ page: 1, page_size: 10, status: 'all', subtree: 1 })
    expect(emails()).toHaveLength(10)
    expect(document.body.textContent).toContain('共 13 条')
    click(btn('2'))
    await waitFor(() => members().length === 2 && emails().length === 3)
    expect(members()[1].params).toMatchObject({ page: 2, page_size: 10 })
  })

  it('the 余额 column shows each member\'s balance (display only)', async () => {
    await mount('alice@gatex.dev', 1)
    expect($$('thead th').map((th) => th.textContent!.trim())).toContain('余额')
    const bal = (email: string) => rowOf(email).querySelector('[data-test=member-balance]')!.textContent
    // four decimals: the removal confirmation states the same amount to the same precision
    expect(bal('bob@gatex.dev')).toBe('¥50.0000')
    expect(bal('alice@gatex.dev')).toBe('¥200.0000')
    expect(bal('carol@gatex.dev')).toBe('¥12.5000')
  })

  it('重置 clears the filters but keeps the picked team', async () => {
    const { router } = await mount('alice@gatex.dev', 0, '/team/members?team=3&search=bob&subtree=1')
    expect(emails()).toEqual(['bob@gatex.dev'])
    click($('[data-test=qf-reset]'))
    await waitFor(() => emails().length === 4)
    expect(router.currentRoute.value.query).toEqual({ team: '3' })
    expect(cap.where('GET', '/teams/3/members').at(-1)!.params).not.toHaveProperty('subtree')
  })

  it('shows the inline error with retry when the list fails, and no blank state', async () => {
    await mount('alice@gatex.dev', 0)
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/members', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL_ERROR' }, times: 1 })
    click($('[data-test=qf-search]'))
    await waitFor(() => !!$('[data-test=list-error]'))
    click(btn('重试', $('[data-test=list-error]')!))
    await waitFor(() => emails().length === 2)
  })
})

describe('MembersView add member', () => {
  const openAdd = async () => {
    click($('[data-test=add-member]'))
    await waitFor(() => !!$('#member-email'))
  }
  const fill = (email: string, name = '') => {
    setInput($<HTMLInputElement>('#member-email'), email)
    setInput($<HTMLInputElement>('#member-name'), name)
  }

  it('a new person: the temporary password is shown once in a dialog that only 已保存 closes; it is never kept', async () => {
    await mount('alice@gatex.dev', 0)
    await openAdd()
    expect(($('#member-team') as HTMLElement).textContent).toContain('研发中心')
    fill('Newcomer@Example.com', '新人')
    click($('[data-test=member-add-save]'))
    await waitFor(() => !!$('[data-test=secret-value]'))
    expect(cap.where('POST', '/teams/2/members')[0].body).toEqual({ email: 'Newcomer@Example.com', display_name: '新人', role: 'team_member' })
    const pw = $('[data-test=secret-value]')!.textContent!
    expect(pw).toMatch(/^Tmp-/)
    expect($('.modal-content')!.textContent).toContain('newcomer@example.com')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect($('[data-test=secret-value]')).not.toBeNull()
    click($('[data-test=secret-saved]'))
    await waitFor(() => !$('[data-test=secret-value]'))
    expect(document.body.innerHTML).not.toContain(pw)
    await waitFor(() => emails().includes('newcomer@example.com'))
  })

  it('an existing person is added without a password; a duplicate is explained inline', async () => {
    await mount('alice@gatex.dev', 0)
    await openAdd()
    fill('bob@gatex.dev')
    click($('[data-test=member-add-save]'))
    await waitFor(() => emails().includes('bob@gatex.dev'))
    expect($('[data-test=secret-value]')).toBeNull()
    expect(useToast().toasts.value.some((x) => x.message === '成员已添加')).toBe(true)
    await openAdd()
    fill('bob@gatex.dev')
    click($('[data-test=member-add-save]'))
    await waitFor(() => !!$('[data-test=member-add-error]'))
    expect($('[data-test=member-add-error]')!.textContent).toBe('该用户无法加入此团队（可能已是成员）')
  })

  it('validates the e-mail and the team before sending', async () => {
    await mount('alice@gatex.dev', 0)
    await openAdd()
    fill('not-an-email')
    click($('[data-test=member-add-save]'))
    await flushPromises()
    expect($('.drawer-panel')!.textContent).toContain('请输入有效的邮箱')
    expect(cap.where('POST', '/members')).toHaveLength(0)
    expect(document.activeElement).toBe($('#member-email'))
  })

  it('a removed member is restored; a 202 (applied, sync pending) still reveals the password once and warns', async () => {
    await mount('alice@gatex.dev', 1)
    await openAdd()
    fill('frank@gatex.dev')
    click($('[data-test=member-add-save]'))
    await waitFor(() => emails().includes('frank@gatex.dev'))
    expect(useToast().toasts.value.some((x) => x.message === '成员已恢复')).toBe(true)
    await openAdd()
    fill('pending-new@example.com')
    click($('[data-test=member-add-save]'))
    await waitFor(() => !!$('[data-test=secret-value]'))
    expect(useToast().toasts.value.some((x) => x.type === 'warning' && x.message === '成员已添加，同步稍后完成')).toBe(true)
    click($('[data-test=secret-saved]'))
  })
})

describe('MembersView member actions', () => {
  it('change role: sends only the role', async () => {
    await mount('alice@gatex.dev', 0)
    click(await menuItem(more('dave@gatex.dev'), '调整角色'))
    await waitFor(() => !!$('[data-test=role-options]'))
    expect($<HTMLButtonElement>('[data-test=role-save]')!.disabled).toBe(true)
    click($$('[data-test=role-options] input')[1])
    await flushPromises()
    click($('[data-test=role-save]'))
    await waitFor(() => cap.where('PATCH', '/members/11').length === 1)
    expect(cap.where('PATCH', '/members/11')[0].body).toEqual({ role: 'team_admin' })
    await waitFor(() => rowOf('dave@gatex.dev').textContent!.includes('团队管理员'))
  })

  it('disable and enable ask first and update the row', async () => {
    await mount('alice@gatex.dev', 0)
    click(await menuItem(more('dave@gatex.dev'), '停用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect(cap.where('PATCH', '/members/11')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => rowOf('dave@gatex.dev').textContent!.includes('已停用'))
    expect(cap.where('PATCH', '/members/11')[0].body).toEqual({ status: 'disabled' })
    await waitFor(() => !$('[data-test=confirm-ok]'))
    click(await menuItem(more('dave@gatex.dev'), '启用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !rowOf('dave@gatex.dev').textContent!.includes('已停用'))
  })

  it('force logout and remove need confirmation; a removed member leaves the default list', async () => {
    await mount('alice@gatex.dev', 0)
    click(await menuItem(more('dave@gatex.dev'), '强制下线'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    // The request is recorded when it is sent; the toast comes with the answer, a macrotask later. So the
    // toast itself is waited for, and the first confirmation is gone before the next menu is opened.
    await waitFor(() => useToast().toasts.value.some((x) => x.message === '已强制该成员下线'))
    expect(cap.where('POST', '/force-logout')).toHaveLength(1)
    await waitFor(() => !$('[data-test=confirm-ok]'))
    click(await menuItem(more('dave@gatex.dev'), '移除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('[data-test=confirm-ok]')!.className).toContain('danger')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !emails().includes('dave@gatex.dev'))
    expect(cap.where('DELETE', '/members/11')).toHaveLength(1)
  })

  it('a server refusal (self target / holder) is shown as a toast, not swallowed', async () => {
    await mount('alice@gatex.dev', 0)
    setMockFault({ method: 'PATCH', path: '/gatex/team/members/:id', status: 409, body: { code: 409, message: 'x', reason: 'GATEX_PLATFORM_ADMIN_HOLDER' }, times: 1 })
    click(await menuItem(more('dave@gatex.dev'), '停用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error'))
    expect(useToast().toasts.value.find((x) => x.type === 'error')!.message).toBe('平台管理员账号不能被降级、停用、移除或删除')
  })

  it('查看密钥: read-only drawer with masked keys and paging; the full key never reaches the DOM', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=3')
    click(inline('bob@gatex.dev'))
    await waitFor(() => $$('.drawer-panel tbody tr td').length > 3 && !$('.drawer-panel .gx-skeleton'))
    expect($('.drawer-panel')!.textContent).toContain('bob@gatex.dev')
    const masked = $$('.drawer-panel code').map((c) => c.textContent!)
    expect(masked.length).toBe(20)
    expect(masked.every((m) => /^sk-.{4}….{4}$/.test(m))).toBe(true)
    expect(document.body.innerHTML).not.toMatch(/sk-[a-z0-9]{20}/)
    expect($('.drawer-panel')!.textContent).toContain('共 35 条')
    expect($$('.drawer-panel button').some((b) => ['删除', '编辑'].includes(b.textContent!.trim()))).toBe(false)
    // usage of a key without a quota is not counted upstream: 未统计, never ¥0
    expect($('.drawer-panel')!.textContent).toContain('未统计 / 不限额')
    expect($('.drawer-panel')!.textContent).not.toMatch(/¥\d+\.\d{2} \/ 不限额/)
  })
})

describe('MembersView balance', () => {
  const open = async (email: string, label = '额度调拨') => {
    click(await menuItem(more(email), label))
    await waitFor(() => !!$('#balance-amount'))
  }
  const submit = () => click($('[data-test=balance-save]'))

  it('shows the actor\'s own available balance and validates the amount (>0, <= 8 decimals, <= 1e9) before sending', async () => {
    await mount('alice@gatex.dev', 1) // 平台组, balance 200
    await open('bob@gatex.dev')
    await waitFor(() => $('[data-test=own-balance]')!.textContent!.includes('¥200.00'))
    for (const bad of ['', 'abc', '1.123456789', '-5']) {
      setInput($<HTMLInputElement>('#balance-amount'), bad)
      submit()
      await flushPromises()
      expect($('.modal-content')!.textContent).toContain('请输入金额')
    }
    setInput($<HTMLInputElement>('#balance-amount'), '0')
    submit()
    await flushPromises()
    expect($('.modal-content')!.textContent).toContain('金额需大于 0')
    setInput($<HTMLInputElement>('#balance-amount'), '1000000001')
    submit()
    await flushPromises()
    expect($('.modal-content')!.textContent).toContain('不能超过 10 亿')
    expect(cap.where('POST', '/balance')).toHaveLength(0)
  })

  it('grant: posts direction, amount and notes with an Idempotency-Key and closes', async () => {
    await mount('alice@gatex.dev', 1)
    await open('bob@gatex.dev')
    setInput($<HTMLInputElement>('#balance-amount'), '12.5')
    setInput($<HTMLInputElement>('#balance-notes'), ' 月度 ')
    submit()
    await waitFor(() => !$('.modal-content'))
    const call = cap.where('POST', '/balance')[0]
    expect(call.body).toEqual({ amount: 12.5, notes: '月度', direction: 'grant' })
    expect(call.headers['Idempotency-Key']).toMatch(/^[\w-]{8,}$/)
    expect(useToast().toasts.value.some((x) => x.message === '已调拨额度')).toBe(true)
  })

  it('a retry of the same submission reuses the key; changed parameters get a new one; a new dialog gets a new one', async () => {
    await mount('alice@gatex.dev', 1)
    setMockFault({ method: 'POST', path: '/gatex/team/members/:id/balance', status: 500, body: { code: 500, message: 'boom', reason: 'INTERNAL_ERROR' }, times: 2 })
    await open('bob@gatex.dev')
    setInput($<HTMLInputElement>('#balance-amount'), '5')
    submit()
    await waitFor(() => !!$('[data-test=balance-error]') && !$('[data-test=balance-save]')!.hasAttribute('aria-busy'))
    submit()
    // "the request went out" is not "the answer came back": a click while the button is still busy is ignored
    await waitFor(() => cap.where('POST', '/balance').length === 2 && !$('[data-test=balance-save]')!.hasAttribute('aria-busy') && !!$('[data-test=balance-error]'))
    const [a, b] = cap.where('POST', '/balance').map((c) => c.headers['Idempotency-Key'])
    expect(a).toBe(b)
    setInput($<HTMLInputElement>('#balance-amount'), '6')
    submit()
    await waitFor(() => cap.where('POST', '/balance').length === 3)
    const c3 = cap.where('POST', '/balance')[2].headers['Idempotency-Key']
    expect(c3).not.toBe(a)
    await waitFor(() => !$('.modal-content'))
    await open('carol@gatex.dev')
    setInput($<HTMLInputElement>('#balance-amount'), '6')
    submit()
    await waitFor(() => cap.where('POST', '/balance').length === 4)
    expect(cap.where('POST', '/balance')[3].headers['Idempotency-Key']).not.toBe(c3)
  })

  it('reclaim: shows the member\'s balance, refuses more than that client-side, then sends direction reclaim', async () => {
    await mount('alice@gatex.dev', 1)
    await open('bob@gatex.dev')
    await waitFor(() => $('[data-test=dialog-member-balance]')!.textContent!.includes('¥50.00'))
    click($$('[data-test=direction] input')[1])
    await flushPromises()
    setInput($<HTMLInputElement>('#balance-amount'), '60')
    submit()
    await flushPromises()
    expect($('.modal-content')!.textContent).toContain('超过成员当前余额')
    expect(cap.where('POST', '/balance')).toHaveLength(0)
    setInput($<HTMLInputElement>('#balance-amount'), '20')
    submit()
    await waitFor(() => !$('.modal-content'))
    expect(cap.where('POST', '/balance')[0].body).toMatchObject({ direction: 'reclaim', amount: 20 })
    await waitFor(() => rowOf('bob@gatex.dev').querySelector('[data-test=member-balance]')!.textContent === '¥30.0000')
  })

  it('a grant above the actor\'s own balance is refused by the server and shown inline; the dialog stays open', async () => {
    await mount('alice@gatex.dev', 1)
    await open('bob@gatex.dev')
    setInput($<HTMLInputElement>('#balance-amount'), '9999')
    submit()
    await waitFor(() => !!$('[data-test=balance-error]'))
    expect($('[data-test=balance-error]')!.textContent).toBe('余额不足')
    expect($('.modal-content')).not.toBeNull()
  })

  it('mint (platform only) posts to the admin route without a direction', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=3')
    await open('bob@gatex.dev', '发放额度')
    expect($('[data-test=own-balance]')).toBeNull()
    expect($('[data-test=direction]')).toBeNull()
    setInput($<HTMLInputElement>('#balance-amount'), '30')
    submit()
    await waitFor(() => !$('.modal-content'))
    const call = cap.where('POST', '/mint')[0]
    expect(call.url).toContain('/gatex/admin/members/4/mint')
    expect(call.body).toEqual({ amount: 30 })
    expect(call.headers['Idempotency-Key']).toBeTruthy()
  })

  it('deduct (platform only): the member\'s balance and the preview, 全部, the danger confirm, a POST to /deduct', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=3')
    await open('bob@gatex.dev', '扣减余额')
    expect($('.modal-content .modal-title')!.textContent!.trim()).toBe('扣减余额：bob@gatex.dev')
    expect($('[data-test=own-balance]')).toBeNull()
    expect($('[data-test=direction]')).toBeNull()
    expect($('#balance-account')).toBeNull() // one member row: nothing to pick
    expect($('[data-test=balance-current]')!.textContent).toContain('¥50.0000')
    expect($('[data-test=balance-save]')!.className).toContain('gx-btn-danger')
    setInput($<HTMLInputElement>('#balance-amount'), '20')
    await flushPromises()
    expect($('[data-test=balance-after]')!.textContent).toContain('¥30.0000')
    submit()
    await waitFor(() => !$('.modal-content'))
    const call = cap.where('POST', '/deduct')[0]
    expect(call.url).toContain('/gatex/admin/members/4/deduct')
    expect(call.body).toEqual({ amount: 20 })
    expect(call.headers['Idempotency-Key']).toBeTruthy()
    expect(useToast().toasts.value.some((x) => x.message === '已扣减余额')).toBe(true)
    await waitFor(() => rowOf('bob@gatex.dev').querySelector('[data-test=member-balance]')!.textContent === '¥30.0000')
  })

  it('mint shows the balance before and after, with 发放额度 wording', async () => {
    await mount('admin@gatex.dev', 0, '/team/members?team=3')
    await open('bob@gatex.dev', '发放额度')
    expect($('.modal-content .modal-title')!.textContent!.trim()).toBe('发放额度：bob@gatex.dev')
    expect($('[data-test=balance-all]')).toBeNull() // 全部 is a deduct thing
    setInput($<HTMLInputElement>('#balance-amount'), '12.5')
    await flushPromises()
    expect($('[data-test=balance-current]')!.textContent).toContain('¥50.0000')
    expect($('[data-test=balance-after]')!.textContent).toContain('¥62.5000')
    expect($('[data-test=balance-save]')!.className).toContain('gx-btn-primary')
  })

  it('history: the member tab and the team tab, newest first, with member e-mails', async () => {
    await mount('alice@gatex.dev', 1, '/team/members', async () => {
      await api.transferBalance(4, { amount: 3, direction: 'grant', notes: '一' }, 'h1')
      await api.transferBalance(10, { amount: 2, direction: 'grant', notes: '二' }, 'h2')
    })
    click(await menuItem(more('bob@gatex.dev'), '调拨记录'))
    await waitFor(() => $$('.drawer-panel tbody tr td').length > 3 && !$('.drawer-panel .gx-skeleton'))
    const memberRows = () => $$('.drawer-panel tbody tr').filter((r) => r.querySelector('td'))
    expect(memberRows()).toHaveLength(1)
    expect(memberRows()[0].textContent).toContain('调拨')
    expect(memberRows()[0].textContent).toContain('alice@gatex.dev')
    expect(memberRows()[0].textContent).toContain('bob@gatex.dev')
    click($$('.drawer-panel [role=tab]')[1])
    await waitFor(() => memberRows().length === 2)
    expect(memberRows()[0].textContent).toContain('carol@gatex.dev') // newest first
    expect(cap.where('GET', '/teams/3/transfers')).toHaveLength(1)
  })
})
