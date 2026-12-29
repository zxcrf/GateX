import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockBalance, setMockFrozen } from '@/api/mock/teamData'
import { createMember, createTeam, removeMember } from '@/api/team'
import MembersView from '../MembersView.vue'
import TeamsView from '../TeamsView.vue'
import { $, $$, btn, captureRequests, click, menuItem, mountView, spyConsole, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
const toasts = () => useToast().toasts.value.map((x) => x.message)
const memberRows = () => $$('[data-test=members-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const memberRow = (email: string) => memberRows().find((r) => r.querySelector('[data-test=member-email]')?.textContent === email)!
const teamRow = (name: string) => $$('[data-test=tree-row]').find((r) => r.querySelector('[data-test=team-name]')?.textContent === name)!
const topDialog = () => $$('[role=dialog]').pop()!

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('removing a member reclaims the balance', () => {
  /** alice as the administrator of 平台组 (team 3): bob is a member there with ¥50. */
  async function mount(setup?: () => Promise<void>) {
    cap = captureRequests()
    await mountView(MembersView, '/team/members', 'alice@gatex.dev', 1, '/team/members', setup)
    await waitFor(() => memberRows().length > 0)
    await flushPromises()
  }
  async function removeBob() {
    click(await menuItem(memberRow('bob@gatex.dev').querySelector('[data-test=row-more]')!, '移除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
  }

  it('the confirmation says how much moves to the administrator; the result says what was reclaimed; the ledger names the row', async () => {
    await mount()
    await removeBob()
    expect($('[data-test=confirm-message]')!.textContent).toContain('剩余的 ¥50.0000 余额会转入你的余额')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cap.where('DELETE', '/gatex/team/members/4').length === 1)
    await waitFor(() => toasts().includes('成员已移除，其余额 ¥50.0000 已转入你的余额'))
    // the ledger row of the removal, with its system note named
    await waitFor(() => !memberRow('bob@gatex.dev'))
    click(await menuItem(memberRow('carol@gatex.dev').querySelector('[data-test=row-more]')!, '调拨记录'))
    await waitFor(() => $$('[role=tab]').length === 2)
    click($$('[role=tab]')[1])
    await waitFor(() => $$('[data-test=transfer-note]').length > 0)
    expect($$('[data-test=transfer-note]').map((n) => n.textContent)).toContain('移除成员时回收')
    expect(document.body.textContent).not.toContain('gatex:removed_member')
  })

  it('a member without balance: the confirmation still says where a balance would go, and the result is the plain one', async () => {
    await mount(async () => setMockBalance(4, 0))
    await removeBob()
    expect($('[data-test=confirm-message]')!.textContent).toContain('若仍有余额会转入你的余额')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes('成员已移除'))
  })

  it('a member in debt: the confirmation says the debt stays on the closed row and who has to settle it', async () => {
    await mount(async () => setMockBalance(4, -3.5))
    expect(memberRow('bob@gatex.dev').querySelector('[data-test=member-balance]')!.textContent).toBe('-¥3.5000')
    await removeBob()
    const said = $('[data-test=confirm-message]')!.textContent!
    expect(said).toContain('该成员欠款 ¥3.5000，移除后欠款保留在已关闭的账号上，需由平台管理员结清后才能删除该用户或团队。')
    expect(said).not.toContain('转入你的余额')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes('成员已移除'))
  })

  it('the balance column and the confirmation state the same amount to the same precision', async () => {
    await mount(async () => setMockBalance(4, 19.9989))
    expect(memberRow('bob@gatex.dev').querySelector('[data-test=member-balance]')!.textContent).toBe('¥19.9989')
    await removeBob()
    expect($('[data-test=confirm-message]')!.textContent).toContain('剩余的 ¥19.9989 余额会转入你的余额')
    click($('[data-test=confirm-cancel]'))
    await waitFor(() => !$('[data-test=confirm-ok]'))
  })

  it('the status badge is the server\'s display_status: a removed membership reads 已移除 although its effective status is disabled', async () => {
    cap = captureRequests()
    await mountView(MembersView, '/team/members', 'alice@gatex.dev', 1, '/team/members?status=removed', async () => {
      const row = { id: 13, team_id: 3, gatex_user_id: 13, role: 'team_member', status: 'removed', native_user_id: 1013, created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z', effective_status: 'disabled', display_status: 'removed', balance: 0, person: { id: 13, email: 'frank@gatex.dev', display_name: 'Frank', status: 'disabled', disabled_reason: 'no_team', must_change_password: false }, team: { id: 3, code: 'platform', name: '平台组', parent_id: 2, kind: 'business', status: 'active', path: '/1/2/3/', depth: 2, created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z' } }
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/members', body: { code: 0, message: 'success', data: { items: [row], total: 1, page: 1, page_size: 20, pages: 1 } } })
    })
    await waitFor(() => !!memberRow('frank@gatex.dev'))
    const text = memberRow('frank@gatex.dev').textContent!
    expect(text).toContain('已移除')
    expect(text).not.toContain('已停用')
  })

  it('409 GATEX_MEMBER_HAS_FROZEN_BALANCE: the dialog names the member and the frozen amount; nothing is removed and no settle is offered', async () => {
    await mount(async () => setMockFrozen(4, 3.5))
    await removeBob()
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !!$('[data-test=outcome-held]'))
    const dialog = $('[data-test=outcome-dialog]')!
    expect(dialog.textContent).toContain('成员未移除：其账户有尚未结算的冻结金额，请稍后再试。')
    const row = $('[data-test=held-row]')!.textContent!.replace(/\s+/g, ' ')
    expect(row).toContain('bob@gatex.dev')
    expect(row).toContain('platform')
    expect(row).toContain('余额 ¥50.0000')
    expect(row).toContain('冻结 ¥3.5000')
    expect($('[data-test=held-settle]')).toBeNull()
    click($('[data-test=outcome-close]'))
    await waitFor(() => !!memberRow('bob@gatex.dev'))
  })

  it('409 GATEX_RECIPIENT_BALANCE_NEGATIVE is said in Chinese', async () => {
    await mount(async () => setMockFault({ method: 'DELETE', path: '/gatex/team/members/:id', status: 409, body: { code: 409, reason: 'GATEX_RECIPIENT_BALANCE_NEGATIVE', message: 'x' }, times: 1 }))
    await removeBob()
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes('对方余额为负，调入金额需至少补足欠额'))
  })
})

describe('deleting a team whose removed members still hold balance', () => {
  let heldMember = 0
  /** A team with one removed member whose upstream row holds `balance`. */
  async function mount(balance: number) {
    cap = captureRequests()
    await mountView(TeamsView, '/team/teams', 'admin@gatex.dev', 0, '/team/teams', async () => {
      const team = await createTeam({ parent_id: 1, code: 'tmp', name: '临时组' })
      const added = await createMember(team.id, { email: 'held@gatex.dev', role: 'team_member' })
      heldMember = added.data.member.id
      await removeMember(heldMember)
      setMockBalance(heldMember, balance)
    })
    await waitFor(() => !!teamRow('临时组'))
    await flushPromises()
  }
  async function deleteTeam() {
    click(await menuItem(teamRow('临时组').querySelector('[data-test=row-more]')!, '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
  }
  const settles = () => cap.where('POST', `/gatex/admin/members/${heldMember}/settle`)

  it('409 GATEX_TEAM_HAS_BALANCE lists who holds what (by e-mail, one resolve request); settle, then the delete succeeds', async () => {
    await mount(7.5)
    await deleteTeam()
    await waitFor(() => !!$('[data-test=outcome-held]'))
    expect($('[data-test=outcome-dialog]')!.textContent).toContain('团队未删除：有 1 名已移除成员的账户仍有余额或欠额，结清后才能删除。')
    await waitFor(() => $('[data-test=held-row]')!.textContent!.includes('held@gatex.dev'))
    const resolves = cap.where('GET', '/gatex/admin/native-users/resolve')
    expect(resolves).toHaveLength(1)
    expect(String(resolves[0].params.ids)).toBe(String(1000 + heldMember))
    expect($('[data-test=held-row]')!.textContent!.replace(/\s+/g, ' ')).toContain('余额 ¥7.5000')
    expect(teamRow('临时组')).toBeTruthy()

    click($('[data-test=held-settle]'))
    await waitFor(() => topDialog().textContent!.includes('回收到你的余额'))
    expect(topDialog().textContent).toContain('held@gatex.dev')
    expect(topDialog().textContent).toContain('¥7.5000')
    expect(settles()).toHaveLength(0)
    click(btn('结清', topDialog()))
    await waitFor(() => settles().length === 1 && !!$('[data-test=held-settled]'))
    expect($('[data-test=held-settled]')!.textContent).toBe('已回收 ¥7.5000，转入你的余额')
    expect($('[data-test=held-settle]')).toBeNull()

    click($('[data-test=outcome-close]'))
    await waitFor(() => !$('[data-test=outcome-dialog]'))
    await deleteTeam()
    await waitFor(() => toasts().includes('团队已删除') && !teamRow('临时组'))
  })

  it('a negative balance: the confirmation says it is covered by minting; the result says so', async () => {
    await mount(-2)
    await deleteTeam()
    await waitFor(() => !!$('[data-test=held-settle]'))
    click($('[data-test=held-settle]'))
    await waitFor(() => topDialog().textContent!.includes('补平欠额'))
    expect(topDialog().textContent).toContain('余额为 -¥2.0000')
    expect(topDialog().textContent).toContain('记为一笔发放')
    click(btn('结清', topDialog()))
    await waitFor(() => !!$('[data-test=held-settled]'))
    expect($('[data-test=held-settled]')!.textContent).toBe('已发放 ¥2.0000 补平欠额')
  })

  it('a settle that is refused is said on the row and can be tried again', async () => {
    await mount(7.5)
    setMockFault({ method: 'POST', path: '/gatex/admin/members/:id/settle', status: 409, body: { code: 409, reason: 'GATEX_MEMBER_HAS_FROZEN_BALANCE', message: 'x' }, times: 1 })
    await deleteTeam()
    await waitFor(() => !!$('[data-test=held-settle]'))
    click($('[data-test=held-settle]'))
    await waitFor(() => topDialog().textContent!.includes('回收到你的余额'))
    click(btn('结清', topDialog()))
    await waitFor(() => !!$('[data-test=held-error]'))
    expect($('[data-test=held-error]')!.textContent).toBe('该成员有尚未结算的冻结金额，请稍后再试')
    expect($('[data-test=held-settle]')).not.toBeNull()
  })

  it('a team administrator is never offered the delete', async () => {
    cap = captureRequests()
    await mountView(TeamsView, '/team/teams', 'alice@gatex.dev')
    await waitFor(() => !!teamRow('平台组'))
    click(teamRow('平台组').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    expect($$('[role=menuitem]').map((e) => e.textContent!.trim()).filter((x) => x.startsWith('删除'))).toEqual([])
  })
})
