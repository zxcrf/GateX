import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import * as api from '@/api/team'
import TeamGroupsDialog from '../TeamGroupsDialog.vue'
import TransfersDrawer from '../TransfersDrawer.vue'
import TeamsView from '../TeamsView.vue'
import MembersView from '../MembersView.vue'
import TeamDashboardView from '../TeamDashboardView.vue'
import { $, $$, captureRequests, click, loginAs, menuItem, mountView, setInput, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
beforeEach(() => {
  useToast().clear()
  cap = captureRequests()
})
afterEach(() => {
  cap.stop()
  cleanup()
})

const team = (id: number, name: string) => ({ id, code: name, name, parent_id: 1, kind: 'business', status: 'active' as const, path: `/1/${id}/`, depth: 1, created_at: '', updated_at: '' })
const rows = (sel: string) => $$(sel).filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton'))

describe('transfer history parties are native user ids (review 1)', () => {
  it('labels by native_user_id, never by member id; masked ids are 团队外账号; unknown ids are a neutral 账号 #id', async () => {
    await loginAs('alice@gatex.dev', 1) // member 3, native 1003
    await api.transferBalance(4, { amount: 3, direction: 'grant' }, 'n1') // alice (native 1003) -> bob (member 4, native 1004)
    const history = await api.memberTransfers(4, {})
    expect(history.items[0]).toMatchObject({ from: 1003, to: 1004 }) // member ids would be 3 and 4
    const labels: Record<number, string> = { 1003: 'alice@gatex.dev', 1004: 'bob@gatex.dev' }
    mountReal(TransfersDrawer, { props: { show: true, memberId: 4, teamId: 3, teamName: '平台组', nativeLabel: (n: number) => labels[n] ?? null } })
    await waitFor(() => rows('.drawer-panel tbody tr').length === 1)
    const cells = [...rows('.drawer-panel tbody tr')[0].querySelectorAll('td')].map((c) => c.textContent!.trim())
    expect(cells.slice(3, 5)).toEqual(['alice@gatex.dev', 'bob@gatex.dev'])
    cleanup()
    // The list on screen does not hold 1003 and the team lookup fails: a neutral id, never the e-mail of
    // member #1003 or of member 3 (the id spaces differ).
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/members', status: 500, body: { code: 500, message: 'x', reason: 'INTERNAL_ERROR' } })
    mountReal(TransfersDrawer, { props: { show: true, memberId: 4, teamId: 3, teamName: '平台组', nativeLabel: (n: number) => labels[n] && n !== 1003 ? labels[n] : null } })
    await waitFor(() => rows('.drawer-panel tbody tr').length === 1)
    await flushPromises()
    const cells2 = [...rows('.drawer-panel tbody tr')[0].querySelectorAll('td')].map((c) => c.textContent!.trim())
    expect(cells2.slice(3, 5)).toEqual(['账号 #1003', 'bob@gatex.dev'])
  })

  it('a party the list on screen does not hold is looked up in the team (a filter must not turn names into ids)', async () => {
    await loginAs('alice@gatex.dev', 1)
    await api.transferBalance(4, { amount: 3, direction: 'grant' }, 'lk1')
    mountReal(TransfersDrawer, { props: { show: true, memberId: 4, teamId: 3, teamName: '平台组', nativeLabel: () => null } })
    await waitFor(() => rows('.drawer-panel tbody tr').length === 1)
    await waitFor(() => {
      const c = [...rows('.drawer-panel tbody tr')[0].querySelectorAll('td')].map((x) => x.textContent!.trim())
      return c[3] === 'alice@gatex.dev' && c[4] === 'bob@gatex.dev'
    })
    expect(cap.where('GET', '/teams/3/members')).toHaveLength(1)
  })

  it('the member list view labels both sides correctly, and the second tab is named after the team', async () => {
    await mountView(MembersView, '/team/members', 'alice@gatex.dev', 1, '/team/members', async () => {
      await api.transferBalance(4, { amount: 2, direction: 'grant', notes: '一' }, 'v1')
      await api.transferBalance(4, { amount: 1, direction: 'reclaim' }, 'v2')
    })
    await waitFor(() => rows('tbody tr').length === 4)
    const row = rows('tbody tr').find((r) => r.querySelector('[data-test=member-email]')?.textContent === 'bob@gatex.dev')!
    click(await menuItem(row.querySelector('[data-test=row-more]')!, '调拨记录'))
    await waitFor(() => rows('.drawer-panel tbody tr').length === 2)
    const text = rows('.drawer-panel tbody tr').map((r) => [...r.querySelectorAll('td')].map((c) => c.textContent!.trim()).slice(1, 5))
    expect(text).toEqual([
      ['收回', '¥1.00', 'bob@gatex.dev', 'alice@gatex.dev'],
      ['调拨', '¥2.00', 'alice@gatex.dev', 'bob@gatex.dev']
    ])
    expect($$('.drawer-panel [role=tab]').map((t) => t.textContent!.trim())).toEqual(['该成员', '平台组'])
  })

  it('a party outside the viewer\'s scope is masked by the server (null + *_external) and shown as 团队外账号', async () => {
    await loginAs('admin@gatex.dev')
    await api.transferBalance(11, { amount: 1, direction: 'grant' }, 'ext1') // platform admin (root team, native 1001) -> dave (rd)
    await loginAs('alice@gatex.dev', 0, { reset: false }) // team admin of 研发中心: the admin row is outside her scope
    const asAlice = await api.memberTransfers(11, {})
    expect(asAlice.items[0]).toMatchObject({ from: null, from_external: true, to: 1011, to_external: false })
    mountReal(TransfersDrawer, { props: { show: true, memberId: 11, teamId: 2, teamName: '研发中心', nativeLabel: (n: number) => (n === 1011 ? 'dave@gatex.dev' : null) } })
    await waitFor(() => rows('.drawer-panel tbody tr').length === 1)
    const cells = [...rows('.drawer-panel tbody tr')[0].querySelectorAll('td')].map((c) => c.textContent!.trim())
    expect(cells.slice(3, 5)).toEqual(['团队外账号', 'dave@gatex.dev'])
  })
})

describe('TeamGroupsDialog (reviews 2 and 9)', () => {
  const mountDialog = async (platform: boolean, ownTeamId: number, t = team(2, '研发中心')) => {
    return mountReal(TeamGroupsDialog, { props: { show: true, team: t, platform, ownTeamId } })
  }
  const checked = () => $$('[data-test=groups-list] input').map((i) => `${i.getAttribute('data-group')}:${(i as HTMLInputElement).checked}`)

  it('a late answer for the team the dialog has left never overwrites the new team\'s selection or what 保存 writes', async () => {
    await loginAs('admin@gatex.dev')
    // rd (2) holds groups 1 and 2; mkt (4) holds group 1. The first groups request (rd) is slow.
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/groups', delayMs: 250, times: 1 })
    const w = await mountDialog(true, 1, team(2, '研发中心'))
    await w.setProps({ show: false })
    await w.setProps({ show: true, team: team(4, '市场部') })
    await waitFor(() => $$('[data-test=groups-list] input').length === 3)
    expect(checked()).toEqual(['1:true', '2:false', '3:false'])
    await new Promise((r) => setTimeout(r, 400)) // the stale rd response has arrived by now
    await flushPromises()
    expect(checked()).toEqual(['1:true', '2:false', '3:false']) // still mkt's set
    click($('[data-group="3"]'))
    await flushPromises()
    click($('[data-test=groups-save]'))
    await waitFor(() => cap.where('PUT', '/groups').length === 1)
    expect(cap.where('PUT', '/groups')[0].url).toContain('/teams/4/groups')
    expect(cap.where('PUT', '/groups')[0].body).toEqual({ group_ids: [1, 3] })
  })

  it('closing the dialog drops whatever is still loading', async () => {
    await loginAs('admin@gatex.dev')
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/groups', delayMs: 150, times: 1 })
    const w = await mountDialog(true, 1)
    await w.setProps({ show: false })
    await new Promise((r) => setTimeout(r, 350))
    await flushPromises()
    expect($$('[data-test=groups-list] input')).toHaveLength(0)
  })

  it('a team admin sees the grants of the team it administers read-only (no save); child teams stay editable', async () => {
    await loginAs('alice@gatex.dev', 0) // team admin of 研发中心 (2)
    const w = await mountDialog(false, 2, team(2, '研发中心'))
    await waitFor(() => $$('[data-test=groups-list] input').length === 2)
    expect($$('[data-test=groups-list] input').every((i) => (i as HTMLInputElement).disabled)).toBe(true)
    expect($('[data-test=groups-save]')).toBeNull()
    expect($('[data-test=groups-readonly]')!.textContent).toBe('你不能修改自己所在团队的分组授权。')
    await w.setProps({ show: false })
    await w.setProps({ show: true, team: team(3, '平台组') })
    await waitFor(() => $$('[data-test=groups-list] input').length === 2 && !(($$('[data-test=groups-list] input')[0]) as HTMLInputElement).disabled)
    expect($('[data-test=groups-save]')).not.toBeNull()
    expect($('[data-test=groups-readonly]')).toBeNull()
  })

  it('the platform administrator may edit any team, including the one it sits in', async () => {
    await loginAs('admin@gatex.dev')
    await mountDialog(true, 1, team(1, '总部'))
    await waitFor(() => $$('[data-test=groups-list] input').length === 3)
    expect($('[data-test=groups-readonly]')).toBeNull()
    expect($('[data-test=groups-save]')).not.toBeNull()
  })

  it('a failure report lists the members by e-mail (a best-effort lookup), not by bare ids', async () => {
    await loginAs('admin@gatex.dev')
    const failing = await api.createTeam({ parent_id: 1, code: 'failing-lbl', name: '会失败' })
    await api.createMember(failing.id, { email: 'who@example.com', role: 'team_member' })
    const { provideOutcome } = await import('@/components/house')
    const { defineComponent, h } = await import('vue')
    const { OutcomeDialog } = await import('@/components/house')
    mountReal(
      defineComponent({
        setup() {
          const o = provideOutcome()
          return () => [h(TeamGroupsDialog, { show: true, team: { ...team(failing.id, '会失败') }, platform: true, ownTeamId: 1 }), h(OutcomeDialog, { state: o.state.value, onClose: o.close })]
        }
      })
    )
    await waitFor(() => $$('[data-test=groups-list] input').length === 3)
    click($('[data-group="1"]'))
    await flushPromises()
    click($('[data-test=groups-save]'))
    await waitFor(() => !!$('[data-test=outcome-rows]'))
    expect($('[data-test=outcome-rows]')!.textContent).toContain('who@example.com')
  })
})

describe('balance / mint gating (review 3)', () => {
  it('調拨 and 发放 are disabled for a member who is not active, with the reason visible in the menu', async () => {
    await mountView(MembersView, '/team/members', 'admin@gatex.dev', 0, '/team/members?team=4&status=all')
    await waitFor(() => rows('tbody tr').length === 1)
    const erin = rows('tbody tr')[0]
    expect(erin.querySelector('[data-test=member-email]')!.textContent).toBe('erin@gatex.dev')
    click(erin.querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const item = (label: string) => $$('[role=menuitem]').find((e) => e.querySelector('.truncate')!.textContent!.trim() === label)!
    for (const label of ['额度调拨', '发放额度', '扣减余额']) {
      expect(item(label).hasAttribute('disabled'), label).toBe(true)
      expect(item(label).textContent).toContain('该成员已停用，不能调拨额度') // visible, not only a tooltip
    }
    expect(item('调拨记录').hasAttribute('disabled')).toBe(false)
    click(item('额度调拨'))
    await Promise.resolve()
    expect($('#balance-amount')).toBeNull() // a disabled item opens nothing
  })

  it('active members can be targeted; a removed member says so', async () => {
    await mountView(MembersView, '/team/members', 'admin@gatex.dev', 0, '/team/members?team=3&status=all')
    await waitFor(() => rows('tbody tr').length >= 3)
    const frank = rows('tbody tr').find((r) => r.querySelector('[data-test=member-email]')?.textContent === 'frank@gatex.dev')!
    click(frank.querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    expect($$('[role=menuitem]').find((e) => e.textContent!.includes('额度调拨'))!.textContent).toContain('该成员已被移除')
  })
})

describe('indeterminate balance failures keep the idempotency key (review 6)', () => {
  const open = async (email: string) => {
    const row = rows('tbody tr').find((r) => r.querySelector('[data-test=member-email]')?.textContent === email)!
    click(await menuItem(row.querySelector('[data-test=row-more]')!, '额度调拨'))
    await waitFor(() => !!$('#balance-amount'))
  }
  const keys = () => cap.where('POST', '/balance').map((c) => c.headers['Idempotency-Key'])

  it('after a dropped connection the dialog stays, warns to check the history, and 重试 sends the SAME key', async () => {
    await mountView(MembersView, '/team/members', 'alice@gatex.dev', 1, '/team/members', async () => {
      setMockFault({ method: 'POST', path: '/gatex/team/members/:id/balance', networkError: true, times: 1 })
    })
    await waitFor(() => rows('tbody tr').length === 4)
    await open('bob@gatex.dev')
    setInput($<HTMLInputElement>('#balance-amount'), '7')
    click($('[data-test=balance-save]'))
    await waitFor(() => !!$('[data-test=balance-unknown]'))
    expect($('[data-test=balance-unknown]')!.textContent).toContain('请先到调拨记录确认')
    expect($('.modal-content')).not.toBeNull()
    click($('[data-test=balance-save]'))
    await waitFor(() => !$('.modal-content'))
    expect(keys()).toHaveLength(2)
    expect(keys()[0]).toBe(keys()[1])
    expect(cap.where('POST', '/balance').map((c) => c.body)).toEqual([expect.objectContaining({ amount: 7 }), expect.objectContaining({ amount: 7 })])
  })

  it('closing and reopening after an unknown outcome resumes the same submission and key; a typed error clears it', async () => {
    await mountView(MembersView, '/team/members', 'alice@gatex.dev', 1, '/team/members', async () => {
      setMockFault({ method: 'POST', path: '/gatex/team/members/:id/balance', status: 500, body: { code: 500, message: 'boom', reason: 'INTERNAL_ERROR' }, times: 1 })
    })
    await waitFor(() => rows('tbody tr').length === 4)
    await open('bob@gatex.dev')
    setInput($<HTMLInputElement>('#balance-amount'), '4.5')
    setInput($<HTMLInputElement>('#balance-notes'), '补发')
    click($('[data-test=balance-save]'))
    await waitFor(() => !!$('[data-test=balance-unknown]'))
    click([...document.querySelectorAll('.modal-content button')].find((b) => b.textContent!.trim() === '取消'))
    await waitFor(() => !$('.modal-content'))
    await open('bob@gatex.dev')
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('4.5')
    expect($<HTMLInputElement>('#balance-notes')!.value).toBe('补发')
    expect($('[data-test=balance-unknown]')).not.toBeNull()
    click($('[data-test=balance-save]'))
    await waitFor(() => !$('.modal-content'))
    expect(keys()).toHaveLength(2)
    expect(keys()[0]).toBe(keys()[1])
    // success cleared the pending submission: a fresh dialog starts clean with a new key
    await open('bob@gatex.dev')
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('')
    expect($('[data-test=balance-unknown]')).toBeNull()
    setInput($<HTMLInputElement>('#balance-amount'), '1')
    click($('[data-test=balance-save]'))
    await waitFor(() => keys().length === 3)
    expect(keys()[2]).not.toBe(keys()[1])
  })

  it('a typed rejection (409) is not indeterminate: no warning, nothing is resumed', async () => {
    await mountView(MembersView, '/team/members', 'alice@gatex.dev', 1)
    await waitFor(() => rows('tbody tr').length === 4)
    await open('bob@gatex.dev')
    setInput($<HTMLInputElement>('#balance-amount'), '9999')
    click($('[data-test=balance-save]'))
    await waitFor(() => !!$('[data-test=balance-error]'))
    expect($('[data-test=balance-unknown]')).toBeNull()
    click([...document.querySelectorAll('.modal-content button')].find((b) => b.textContent!.trim() === '取消'))
    await waitFor(() => !$('.modal-content'))
    await open('bob@gatex.dev')
    expect($<HTMLInputElement>('#balance-amount')!.value).toBe('')
  })
})

describe('team pickers (reviews 10 and 14)', () => {
  it('disabled teams cannot be picked as a parent (create team) or as the team of a new member', async () => {
    await mountView(TeamsView, '/team/teams', 'admin@gatex.dev', 0, '/team/teams', async () => {
      await api.setTeamStatus(4, 'disabled')
    })
    await waitFor(() => $$('[data-test=tree-row]').length === 4)
    click($('[data-test=create-team]'))
    await waitFor(() => !!$('#team-parent'))
    expect($('#team-parent')!.getAttribute('aria-label')).toBe('上级团队')
    click($('#team-parent'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').filter((o) => o.getAttribute('aria-disabled') === 'true').map((o) => o.textContent!.trim())).toEqual(['市场部（mkt）'])
  })

  it('members page: picker carries a real aria-label (not GxSelect\'s default) and disabled teams are not offered for a new member', async () => {
    await mountView(MembersView, '/team/members', 'admin@gatex.dev', 0, '/team/members', async () => {
      await api.setTeamStatus(4, 'disabled')
    })
    await waitFor(() => rows('tbody tr').length > 0 && !($('[data-test=add-member]') as HTMLButtonElement).disabled)
    expect($('#members-team')!.getAttribute('aria-label')).toBe('团队')
    click($('[data-test=add-member]'))
    await waitFor(() => !!$('#member-team'))
    expect($('#member-team')!.getAttribute('aria-label')).toBe('团队')
    expect($('#member-role')!.getAttribute('aria-label')).toBe('角色')
    click($('#member-team'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').filter((o) => o.getAttribute('aria-disabled') === 'true').map((o) => o.textContent!.trim())).toEqual(['市场部（mkt）'])
  })
})

describe('TeamsView member counts (backend member_count)', () => {
  it('reads member_count from the team list: not a single /counts request', async () => {
    await mountView(TeamsView, '/team/teams', 'admin@gatex.dev')
    await waitFor(() => $$('[data-test=team-members]').length === 4)
    expect($$('[data-test=team-members]').map((e) => e.textContent)).toEqual(['2', '2', '4', '1'])
    expect(cap.calls.some((c) => c.url.includes('/counts'))).toBe(false)
    expect(cap.where('GET', '/gatex/team/teams')).toHaveLength(1)
  })
})

describe('UI labels (the label rule) and result dialogs', () => {
  it('TeamsView has no caption; MembersView / TeamUsageView have no 范围 field and the picker has no visible 团队 caption', async () => {
    await mountView(TeamsView, '/team/teams', 'admin@gatex.dev')
    await waitFor(() => $$('[data-test=tree-row]').length === 4)
    expect($('[data-test=page-scope]')).toBeNull()
    expect(document.body.textContent).not.toContain('你可管理的团队')
    cleanup()
    await mountView(MembersView, '/team/members', 'admin@gatex.dev')
    await waitFor(() => rows('tbody tr').length > 0)
    expect($$('label').map((l) => l.textContent!.trim())).not.toContain('范围')
    expect($$('label').map((l) => l.textContent!.trim())).not.toContain('团队')
    expect(document.body.textContent).toContain('包含下级团队')
    cleanup()
    await mountView(TeamDashboardView, '/team/dashboard', 'admin@gatex.dev')
    await waitFor(() => !!$('[data-test=usage-stats]'))
    expect($$('label').map((l) => l.textContent!.trim())).not.toContain('范围')
    expect($('[id^=qf-]')!.getAttribute('aria-label')).toBe('团队')
  })

  it('a team status failure is a plain error toast: no result dialog (the server never sends failed[] there)', async () => {
    await mountView(TeamsView, '/team/teams', 'admin@gatex.dev')
    await waitFor(() => $$('[data-test=tree-row]').length === 4)
    setMockFault({ method: 'PATCH', path: '/gatex/team/teams/:id', status: 500, body: { code: 500, message: 'x', reason: 'GATEX_PROJECTION_INCOMPLETE', data: { failed: [{ member_id: 1, native_user_id: 1, reason: 'PROJECTION_FAILED', disabled: false, exposed: false }] } }, times: 1 })
    const row = $$('[data-test=tree-row]').find((r) => r.querySelector('[data-test=team-name]')!.textContent === '市场部')!
    click(await menuItem(row.querySelector('[data-test=row-more]')!, '停用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error'))
    expect(useToast().toasts.value.find((x) => x.type === 'error')!.message).toBe('变更已记录，部分成员尚未同步')
    expect($('[data-test=outcome-dialog]')).toBeNull()
  })

  it('the usage page keeps the picked team on 重置, and its empty state does not blame the time range', async () => {
    const { router } = await mountView(TeamDashboardView, '/team/dashboard', 'alice@gatex.dev', 0, '/team/dashboard?team=3&subtree=1&range_from=2026-11-01&range_to=2026-11-10')
    await waitFor(() => !!$('[data-test=usage-ranking]') && rows('[data-test=ranking-table] tbody tr').length > 0)
    click($('[data-test=qf-reset]'))
    await waitFor(() => Object.keys(router.currentRoute.value.query).join() === 'team')
    expect(router.currentRoute.value.query.team).toBe('3')
    // the ranking's empty state names no time range
    const { default: zh } = await import('@/i18n/zh-CN')
    expect((zh as { ranking: { empty: string } }).ranking.empty).not.toMatch(/时间|范围/)
  })
})
