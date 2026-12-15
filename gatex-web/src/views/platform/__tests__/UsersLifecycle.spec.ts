import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { mockSeedNoTeamPerson, setMockBalance } from '@/api/mock/teamData'
import { createMember, removeMember } from '@/api/team'
import UsersView from '../UsersView.vue'
import { $, $$, btn, captureRequests, click, menuItem, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
const toasts = () => useToast().toasts.value.map((x) => x.message)
const rows = () => $$('[data-test=users-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (email: string) => rows().find((r) => r.querySelector('[data-test=user-email]')!.textContent === email)!
const topDialog = () => $$('[role=dialog]').pop()!
const creates = () => cap.calls.filter((c) => c.method === 'POST' && c.url === '/gatex/admin/users')
const deletes = () => cap.calls.filter((c) => c.method === 'DELETE' && /^\/gatex\/admin\/users\/\d+$/.test(c.url))

async function mount(url = '/platform/users', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(UsersView, '/platform/users', 'admin@gatex.dev', 0, url, setup)
  await waitFor(() => rows().length > 0)
  await flushPromises()
  return r
}
const pickTeam = () => pickOption('user-create-team', '研发中心（rd）')
async function del(email: string) {
  // a confirmation of an earlier delete in the same test is gone before the next one is asked for
  await waitFor(() => !$('[data-test=confirm-ok]'))
  click(await menuItem(rowOf(email).querySelector('[data-test=row-more]')!, '删除用户'))
  await waitFor(() => !!$('[data-test=confirm-ok]'))
  click($('[data-test=confirm-ok]'))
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

describe('用户管理: 新建用户', () => {
  it('posts e-mail, name, team and role, shows the temporary password once, and lists the person as 正常', async () => {
    await mount()
    click($('[data-test=user-create]'))
    await waitFor(() => !!document.getElementById('user-create-email'))
    setInput(document.getElementById('user-create-email') as HTMLInputElement, ' Zoe@Gatex.dev ')
    setInput(document.getElementById('user-create-name') as HTMLInputElement, ' Zoe ')
    await pickTeam()
    await pickOption('user-create-role', '团队管理员')
    click($('[data-test=user-create-save]'))
    await waitFor(() => creates().length === 1)
    expect(creates()[0].body).toEqual({ email: 'Zoe@Gatex.dev', display_name: 'Zoe', team_id: 2, role: 'team_admin' })
    await waitFor(() => !!$('[data-test=secret-value]') && toasts().includes('用户已创建'))
    expect($('[data-test=secret-value]')!.textContent).toMatch(/^New-[a-z0-9]+A1$/)
    await waitFor(() => !!rowOf('zoe@gatex.dev'))
    const row = rowOf('zoe@gatex.dev')
    expect(row.querySelector('[data-test=no-team]')).toBeNull()
    expect(row.querySelector('[data-test=user-state]')!.textContent).toContain('正常')
    expect(row.querySelector('[data-test=membership-count]')!.textContent).toBe('1')
  })

  it('without a team nothing is sent', async () => {
    await mount()
    click($('[data-test=user-create]'))
    await waitFor(() => !!document.getElementById('user-create-email'))
    setInput(document.getElementById('user-create-email') as HTMLInputElement, 'zoe@gatex.dev')
    click($('[data-test=user-create-save]'))
    await waitFor(() => !!$('[data-test=user-create-team-error]'))
    expect(creates()).toHaveLength(0)
  })

  it('a person who lost their last team shows as 未加入团队 (not 已停用)', async () => {
    await mount('/platform/users', async () => mockSeedNoTeamPerson('zoe@gatex.dev'))
    const row = rowOf('zoe@gatex.dev')
    expect(row.querySelector('[data-test=no-team]')!.textContent).toContain('未加入团队')
    expect(row.textContent).not.toContain('已停用')
    expect(row.querySelector('[data-test=disabled-reason]')).toBeNull()
  })

  it('a person without a team is not offered 启用: the entry is disabled and says "加入团队后才能启用"', async () => {
    await mount('/platform/users', async () => mockSeedNoTeamPerson('zoe@gatex.dev'))
    click(rowOf('zoe@gatex.dev').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const enable = $$('[role=menuitem]').find((e) => e.textContent!.trim().startsWith('启用'))!
    expect(enable.hasAttribute('disabled')).toBe(true)
    expect(enable.textContent).toContain('加入团队后才能启用')
    enable.click()
    await flushPromises()
    expect(cap.where('PATCH', '/gatex/admin/users/')).toHaveLength(0)
    expect($('[data-test=confirm-ok]')).toBeNull()
    // deleting such a person stays possible
    expect($$('[role=menuitem]').find((e) => e.textContent!.trim().startsWith('删除用户'))!.hasAttribute('disabled')).toBe(false)
  })

  it('without a name only the e-mail is sent; a malformed e-mail is refused on the page', async () => {
    await mount()
    click($('[data-test=user-create]'))
    await waitFor(() => !!document.getElementById('user-create-email'))
    setInput(document.getElementById('user-create-email') as HTMLInputElement, 'not-an-email')
    click($('[data-test=user-create-save]'))
    await flushPromises()
    expect(creates()).toHaveLength(0)
    expect(document.body.textContent).toContain('请输入正确的邮箱')
    setInput(document.getElementById('user-create-email') as HTMLInputElement, 'yan@gatex.dev')
    await pickTeam()
    click($('[data-test=user-create-save]'))
    await waitFor(() => creates().length === 1)
    expect(creates()[0].body).toEqual({ email: 'yan@gatex.dev', team_id: 2, role: 'team_member' })
    await waitFor(() => !!rowOf('yan@gatex.dev'))
  })

  it.each([
    [409, 'GATEX_PERSON_EXISTS', '该邮箱的用户已存在'],
    [400, 'GATEX_INVALID_EMAIL', '邮箱格式不正确']
  ])('a refused create (%i %s) keeps the dialog with the reason', async (_status, reason, message) => {
    await mount()
    click($('[data-test=user-create]'))
    await waitFor(() => !!document.getElementById('user-create-email'))
    // bob exists already: the mock answers 409 by itself; the 400 is injected
    if (reason === 'GATEX_INVALID_EMAIL') setMockFault({ method: 'POST', path: '/gatex/admin/users', status: 400, body: { code: 400, reason, message: 'x' }, times: 1 })
    setInput(document.getElementById('user-create-email') as HTMLInputElement, 'bob@gatex.dev')
    await pickTeam()
    click($('[data-test=user-create-save]'))
    await waitFor(() => !!$('[data-test=user-create-error]'))
    expect($('[data-test=user-create-error]')!.textContent).toBe(message)
    expect(document.getElementById('user-create-email')).not.toBeNull()
  })

  it('once added to a team the person is no longer 未加入团队', async () => {
    await mount('/platform/users', async () => {
      mockSeedNoTeamPerson('zoe@gatex.dev')
      await createMember(4, { email: 'zoe@gatex.dev', role: 'team_member' })
    })
    const row = rowOf('zoe@gatex.dev')
    expect(row.querySelector('[data-test=no-team]')).toBeNull()
    expect(row.textContent).toContain('正常')
    expect(row.querySelector('[data-test=membership-count]')!.textContent).toBe('1')
  })
})

describe('用户管理: 删除用户', () => {
  it('a person without memberships is deleted after the confirmation', async () => {
    await mount('/platform/users', async () => mockSeedNoTeamPerson('zoe@gatex.dev'))
    await del('zoe@gatex.dev')
    await waitFor(() => deletes().length === 1 && toasts().includes('用户已删除'))
    await waitFor(() => !rowOf('zoe@gatex.dev'))
  })

  it('409 GATEX_PERSON_HAS_MEMBERSHIPS: said in Chinese, the person stays', async () => {
    await mount()
    await del('bob@gatex.dev')
    await waitFor(() => toasts().includes('该用户仍有团队成员关系，请先在各团队中移除'))
    expect($('[data-test=outcome-dialog]')).toBeNull()
    expect(rowOf('bob@gatex.dev')).toBeTruthy()
  })

  it('409 GATEX_PLATFORM_ADMIN_HOLDER: said in Chinese', async () => {
    await mount('/platform/users', async () => setMockFault({ method: 'DELETE', path: '/gatex/admin/users/:id', status: 409, body: { code: 409, reason: 'GATEX_PLATFORM_ADMIN_HOLDER', message: 'x' }, times: 1 }))
    await del('bob@gatex.dev')
    await waitFor(() => toasts().includes('平台管理员账号不能被降级、停用、移除或删除'))
  })

  it('409 GATEX_PERSON_HAS_BALANCE: the held membership is listed and can be settled; then the delete succeeds', async () => {
    let member = 0
    await mount('/platform/users', async () => {
      const added = await createMember(4, { email: 'zoe@gatex.dev', role: 'team_member' })
      member = added.data.member.id
      await removeMember(member)
      setMockBalance(member, 3)
    })
    await del('zoe@gatex.dev')
    await waitFor(() => !!$('[data-test=outcome-held]'))
    expect($('[data-test=outcome-dialog]')!.textContent).toContain('用户未删除：有 1 个已移除的成员关系仍有余额或欠额，结清后才能删除。')
    await waitFor(() => $('[data-test=held-row]')!.textContent!.includes('zoe@gatex.dev'))
    expect($('[data-test=held-row]')!.textContent).toContain('mkt')
    click($('[data-test=held-settle]'))
    await waitFor(() => topDialog().textContent!.includes('回收到你的余额'))
    click(btn('结清', topDialog()))
    await waitFor(() => !!$('[data-test=held-settled]'))
    expect(cap.where('POST', `/gatex/admin/members/${member}/settle`)).toHaveLength(1)
    click($('[data-test=outcome-close]'))
    await waitFor(() => !$('[data-test=outcome-dialog]'))
    await del('zoe@gatex.dev')
    await waitFor(() => toasts().includes('用户已删除') && !rowOf('zoe@gatex.dev'))
  })

  it('500 GATEX_PURGE_INCOMPLETE: the report lists the rows that were not cleaned', async () => {
    await mount('/platform/users', async () =>
      setMockFault({ method: 'DELETE', path: '/gatex/admin/users/:id', status: 500, body: { code: 500, reason: 'GATEX_PURGE_INCOMPLETE', message: 'x', data: { purged: [], failed: [{ member_id: 4, native_user_id: 1004, reason: 'PROJECTION_FAILED', disabled: false, exposed: false }] } }, times: 1 })
    )
    await del('bob@gatex.dev')
    await waitFor(() => !!$('[data-test=outcome-rows]'))
    expect($('[data-test=outcome-dialog]')!.textContent).toContain('同步失败')
    // the sentence speaks of this person's memberships, not of a team
    expect($('[data-test=outcome-dialog]')!.textContent).toContain('用户的 1 个成员关系未能清理完成，可重试删除。')
    expect($('[data-test=outcome-dialog]')!.textContent).not.toContain('团队已处理')
    expect($('[data-test=outcome-held]')).toBeNull()
  })
})

describe('成员关系: settle a removed membership', () => {
  it('a removed membership with balance offers 结清 (confirmation, one POST, the result); an active one does not', async () => {
    await mount('/platform/users', async () => setMockBalance(13, 4.25))
    click(rowOf('frank@gatex.dev').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('[data-test=settle]'))
    expect($$('[data-test=settle]')).toHaveLength(1)
    expect($('[data-test=membership-balance]')!.textContent).toBe('¥4.2500')
    click($('[data-test=settle]'))
    await waitFor(() => topDialog().textContent!.includes('回收到你的余额'))
    expect(topDialog().textContent).toContain('frank@gatex.dev（平台组）')
    click(btn('结清', topDialog()))
    await waitFor(() => !!$('[data-test=settled]'))
    expect(cap.where('POST', '/gatex/admin/members/13/settle')).toHaveLength(1)
    expect($('[data-test=settled]')!.textContent).toBe('已回收 ¥4.2500，转入你的余额')
    expect($('[data-test=membership-balance]')!.textContent).toBe('¥0.0000')
    expect($('[data-test=settle]')).toBeNull()
  })

  it('a removed membership whose balance is zero, and active memberships, have no settle', async () => {
    // As a real server answers it: a removed membership of a person who has no team left has effective_status
    // `disabled`; what to show is its display_status.
    await mount('/platform/users', async () => {
      const row = { id: 13, team_id: 3, gatex_user_id: 13, role: 'team_member', status: 'removed', native_user_id: 1013, created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z', effective_status: 'disabled', display_status: 'removed', balance: 0, person: { id: 13, email: 'frank@gatex.dev', display_name: 'Frank', status: 'disabled', disabled_reason: 'no_team', must_change_password: false }, team: { id: 3, code: 'platform', name: '平台组', parent_id: 2, kind: 'business', status: 'active', path: '/1/2/3/', depth: 2, created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z' } }
      setMockFault({ method: 'GET', path: '/gatex/admin/users/:id/memberships', body: { code: 0, message: 'success', data: [row] }, times: 1 })
    })
    click(rowOf('frank@gatex.dev').querySelector('[data-test=row-inline]'))
    await waitFor(() => $$('[data-test=membership-balance]').length > 0)
    expect($('[data-test=settle]')).toBeNull()
    expect($('[data-test=membership-status]')!.textContent).toContain('已移除')
    cleanup()
    cap.stop()
    await mount()
    click(rowOf('bob@gatex.dev').querySelector('[data-test=row-inline]'))
    await waitFor(() => $$('[data-test=membership-balance]').length > 0)
    expect($('[data-test=settle]')).toBeNull()
    expect($('.drawer-panel [data-test=row-actions]')).not.toBeNull()
  })
})
