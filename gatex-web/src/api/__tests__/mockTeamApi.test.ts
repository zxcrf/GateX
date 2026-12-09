import { describe, expect, it } from 'vitest'
import * as api from '../team'
import { listUsers } from '../admin'
import { getErrorRecordBody, getUsageRecordBody } from '../usageRecords'
import { adminTransfers, ownTransfers } from '../billing'
import { http } from '../http'
import { loginAs } from '@/views/keys/__tests__/helpers'

const rejects = async (p: Promise<unknown>) => (await p.then(() => null, (e: unknown) => e)) as { status: number; reason?: string; data?: { failed?: unknown[] } } | null
const expectFail = async (p: Promise<unknown>, status: number, reason: string) => {
  const e = await rejects(p)
  expect(e, `expected ${status} ${reason}`).not.toBeNull()
  expect([e!.status, e!.reason]).toEqual([status, reason])
}

const admin = () => loginAs('admin@gatex.dev')
const alice = (idx = 0) => loginAs('alice@gatex.dev', idx) // 0: team admin of 研发中心 (id 2), 1: of 平台组 (id 3)
const bob = () => loginAs('bob@gatex.dev')

describe('scope and roles', () => {
  it('platform sees every team, ordered by depth then id; a team admin only its own subtree; a member is refused', async () => {
    await admin()
    expect((await api.listTeams()).map((t) => t.code)).toEqual(['root', 'rd', 'mkt', 'platform'])
    await alice(0)
    expect((await api.listTeams()).map((t) => t.code)).toEqual(['rd', 'platform'])
    await alice(1)
    expect((await api.listTeams()).map((t) => t.code)).toEqual(['platform'])
    await bob()
    await expectFail(api.listTeams(), 403, 'GATEX_NOT_TEAM_ADMIN')
  })

  it('a team outside the scope is indistinguishable from a missing one (404)', async () => {
    await alice(1)
    await expectFail(api.getTeamGroups(4), 404, 'GATEX_NOT_FOUND')
    await expectFail(api.listMembers(2, {}), 404, 'GATEX_NOT_FOUND')
  })

  it('context-free rows: upstream admin rows are hidden from team admins but listed for the platform', async () => {
    await admin()
    expect((await api.listMembers(1, {})).items.map((m) => m.person.email)).toContain('admin@gatex.dev')
    await alice(0)
    const res = await api.listMembers(2, { subtree: true })
    expect(res.items.map((m) => m.person.email)).not.toContain('admin@gatex.dev')
    expect(res.items.every((m) => m.status !== 'removed')).toBe(true)
  })
})

describe('teams', () => {
  it('create: code regex, reserved code, duplicate, depth 8, disabled parent', async () => {
    await admin()
    await expectFail(api.createTeam({ parent_id: 1, code: 'Bad Code', name: 'x' }), 400, 'GATEX_INVALID_TEAM_CODE')
    await expectFail(api.createTeam({ parent_id: 1, code: 'a', name: 'x' }), 400, 'GATEX_INVALID_TEAM_CODE')
    await expectFail(api.createTeam({ parent_id: 1, code: 'root', name: 'x' }), 400, 'GATEX_RESERVED_TEAM_CODE')
    await expectFail(api.createTeam({ parent_id: 1, code: 'rd', name: 'x' }), 409, 'GATEX_CONFLICT')
    let parent = 3 // 平台组 is depth 2
    for (let d = 3; d <= 8; d++) parent = (await api.createTeam({ parent_id: parent, code: `lvl${d}`, name: `L${d}` })).id
    await expectFail(api.createTeam({ parent_id: parent, code: 'toodeep', name: 'x' }), 400, 'GATEX_DEPTH_EXCEEDED')
    await api.setTeamStatus(4, 'disabled')
    await expectFail(api.createTeam({ parent_id: 4, code: 'child', name: 'x' }), 409, 'GATEX_TEAM_DISABLED')
  })

  it('rename and status: own team and root are refused for a team admin', async () => {
    await alice(0)
    expect((await api.renameTeam(3, ' 新平台组 ')).name).toBe('新平台组')
    await expectFail(api.setTeamStatus(2, 'disabled'), 403, 'GATEX_OWN_TEAM')
    const r = await api.setTeamStatus(3, 'disabled')
    expect(r.data.status).toBe('disabled')
    expect(r.warning).toBeUndefined()
    await admin()
    await expectFail(api.setTeamStatus(1, 'disabled'), 403, 'GATEX_ROOT_IMMUTABLE')
  })

  it('move and delete are platform only; cycles are refused; delete is blocked by members and children', async () => {
    await alice(0)
    await expectFail(api.moveTeam(3, 2), 403, 'GATEX_PLATFORM_ONLY')
    await expectFail(api.deleteTeam(3), 403, 'GATEX_PLATFORM_ONLY')
    await admin()
    await expectFail(api.moveTeam(2, 3), 400, 'GATEX_CYCLE')
    await expectFail(api.moveTeam(1, 2), 403, 'GATEX_ROOT_IMMUTABLE')
    await expectFail(api.deleteTeam(3), 409, 'GATEX_HAS_MEMBERS')
    const wrap = await api.createTeam({ parent_id: 1, code: 'wrap', name: '容器' })
    await api.createTeam({ parent_id: wrap.id, code: 'inner', name: '内层' })
    await expectFail(api.deleteTeam(wrap.id), 409, 'GATEX_HAS_CHILDREN')
    await api.moveTeam(3, 4)
    const teams = await api.listTeams()
    expect(teams.find((t) => t.id === 3)).toMatchObject({ parent_id: 4, path: '/1/4/3/', depth: 2 })
    const empty = await api.createTeam({ parent_id: 1, code: 'empty', name: '空团队' })
    const rep = await api.deleteTeam(empty.id)
    expect(rep.data).toEqual({ purged: [], failed: [] })
    expect((await api.listTeams()).some((t) => t.id === empty.id)).toBe(false)
  })

  it("202 for a 'pending' team, 500 with a failed[] report for a 'failing' team", async () => {
    await admin()
    const pending = await api.createTeam({ parent_id: 1, code: 'pending-one', name: 'P' })
    const r = await api.setTeamStatus(pending.id, 'disabled')
    expect(r.warning?.reason).toBe('GATEX_PROJECTION_PENDING')
    expect(r.data).toEqual({}) // like the real server: a 202 on a team status change carries no team
    const failing = await api.createTeam({ parent_id: 1, code: 'failing-one', name: 'F' })
    const e = await rejects(api.putTeamGroups(failing.id, [1]))
    expect([e!.status, e!.reason]).toEqual([500, 'GATEX_REVOCATION_OPEN'])
    const gr = await api.putTeamGroups(2, [1])
    expect(gr.data).toMatchObject({ granted: [], revoked: [2] })
  })

  it('groups: a team admin cannot grant what its own team lacks; unknown ids are refused', async () => {
    await alice(0)
    await expectFail(api.putTeamGroups(3, [3]), 403, 'GATEX_ESCALATION')
    await expectFail(api.putTeamGroups(3, [99]), 403, 'GATEX_ESCALATION')
    const ok = await api.putTeamGroups(3, [1, 2])
    expect(ok.data.granted).toEqual([1, 2])
    expect((await api.getTeamGroups(3)).map((g) => g.group_id)).toEqual([1, 2])
    await admin()
    await expectFail(api.putTeamGroups(3, [99]), 400, 'GATEX_INVALID_GROUPS')
    // the ordinary groups, then the subscription groups, the plans' (42 Plus, 43 Pro) last (grants do not apply to those)
    expect((await api.listAllGroups()).map((g) => g.id)).toEqual([1, 2, 3, 4, 5, 42, 43])
  })

  it('the team list carries member_count: direct, non-removed members (team admins do not count upstream admin rows)', async () => {
    await admin()
    const byCode = (rows: Array<{ code: string; member_count: number }>) => Object.fromEntries(rows.map((t) => [t.code, t.member_count]))
    expect(byCode(await api.listTeams())).toEqual({ root: 2, rd: 2, mkt: 1, platform: 4 })
    await alice(0)
    expect(byCode(await api.listTeams())).toEqual({ rd: 2, platform: 4 })
  })
})

describe('members', () => {
  it('a new person gets a one-time temp password, an existing one does not; duplicates are refused', async () => {
    await alice(0)
    const a = await api.createMember(3, { email: 'New@Example.com', display_name: '新人', role: 'team_member' })
    expect(a.data).toMatchObject({ new_person: true, reactivated: false })
    expect(a.data.temp_password).toMatch(/^Tmp-/)
    expect(a.data.person.email).toBe('new@example.com')
    const b = await api.createMember(2, { email: 'new@example.com', role: 'team_member' })
    expect(b.data).toMatchObject({ new_person: false })
    expect(b.data.temp_password).toBeUndefined()
    await expectFail(api.createMember(2, { email: 'new@example.com', role: 'team_member' }), 409, 'GATEX_CANNOT_ADD_PERSON')
    await expectFail(api.createMember(2, { email: 'nope', role: 'team_member' }), 400, 'GATEX_INVALID_EMAIL')
  })

  it('a removed member is reactivated; a pending address answers 202 and still carries the password', async () => {
    await alice(0)
    const r = await api.createMember(3, { email: 'frank@gatex.dev', role: 'team_member' })
    expect(r.data).toMatchObject({ reactivated: true, new_person: false })
    const p = await api.createMember(3, { email: 'pending-x@example.com', role: 'team_member' })
    expect(p.warning?.reason).toBe('GATEX_PROJECTION_PENDING')
    expect(p.data.temp_password).toMatch(/^Tmp-/)
  })

  it('the root team admin role is reserved for the platform', async () => {
    await admin()
    const r = await api.createMember(1, { email: 'second@example.com', role: 'team_admin' })
    expect(r.data.member.role).toBe('team_admin')
  })

  it('role / status / remove / force logout: self-target and the platform-admin holder are refused', async () => {
    await alice(0) // member 2
    await expectFail(api.setMemberRole(2, 'team_member'), 403, 'GATEX_SELF_TARGET')
    await expectFail(api.setMemberStatus(2, 'disabled'), 403, 'GATEX_SELF_TARGET')
    await expectFail(api.removeMember(2), 403, 'GATEX_SELF_TARGET')
    await expectFail(api.forceLogoutMember(2), 403, 'GATEX_SELF_TARGET')
    expect((await api.setMemberRole(3, 'team_member')).role).toBe('team_member')
    expect((await api.setMemberStatus(10, 'disabled')).status).toBe('disabled')
    await api.forceLogoutMember(10)
    expect((await api.removeMember(10)).data.person_disabled).toBe(true)
    await expectFail(api.setMemberStatus(10, 'active'), 409, 'GATEX_INVALID_STATE')
    await admin()
    await expectFail(api.setMemberRole(1, 'team_member'), 409, 'GATEX_PLATFORM_ADMIN_HOLDER') // a role change is a demotion
    await expectFail(api.setMemberStatus(1, 'disabled'), 409, 'GATEX_PLATFORM_ADMIN_HOLDER')
    await expectFail(api.removeMember(1), 409, 'GATEX_PLATFORM_ADMIN_HOLDER')
  })

  it('server-side q (e-mail / name substring, <= 100) and role filters; balance is on every member view', async () => {
    await admin()
    const q = await api.listMembers(1, { subtree: true, q: 'CAROL' })
    expect(q.items.map((m) => m.person.email)).toEqual(['carol@gatex.dev'])
    expect((await api.listMembers(1, { subtree: true, q: 'dave' })).total).toBe(1) // matches the display name too
    expect((await api.listMembers(1, { subtree: true, role: 'team_admin' })).items.every((m) => m.role === 'team_admin')).toBe(true)
    await expectFail(api.listMembers(1, { q: 'x'.repeat(101) }), 400, 'GATEX_INVALID_REQUEST')
    await expectFail(api.listMembers(1, { role: 'boss' as never }), 400, 'GATEX_INVALID_REQUEST')
    const bob = (await api.listMembers(3, {})).items.find((m) => m.person.email === 'bob@gatex.dev')!
    expect(bob.balance).toBe(50)
    expect((await api.setMemberRole(bob.id, 'team_admin')).balance).toBe(50)
  })

  it('list filters: status, subtree, pagination; keys are masked', async () => {
    await admin()
    expect((await api.listMembers(3, { status: 'removed' })).items.map((m) => m.person.email)).toEqual(['frank@gatex.dev'])
    expect((await api.listMembers(3, { status: 'all' })).total).toBe(5)
    const page = await api.listMembers(1, { subtree: true, page: 2, page_size: 3 })
    expect([page.page, page.page_size, page.items.length]).toEqual([2, 3, 3])
    const keys = await api.memberKeys(4, {})
    expect(keys.total).toBe(35)
    expect(keys.items[0].masked_key).toMatch(/^sk-.{4}….{4}$/)
    await expectFail(api.listMembers(1, { status: 'bogus' as never }), 400, 'GATEX_INVALID_REQUEST')
  })
})

describe('balance', () => {
  it('grant moves the actor\'s balance to the member; reclaim moves it back; precision and range are enforced', async () => {
    await alice(1) // member 3, native 1003, balance 200
    expect(await api.ownBalance()).toBe(200)
    const g = await api.transferBalance(4, { amount: 25.5, direction: 'grant', notes: ' 月度 ' }, 'k1')
    expect(g).toMatchObject({ kind: 'transfer', amount: 25.5, notes: '月度', from_native_user_id: 1003, to_native_user_id: 1004 })
    expect(await api.ownBalance()).toBe(174.5)
    const r = await api.transferBalance(4, { amount: 5, direction: 'reclaim' }, 'k2')
    expect(r).toMatchObject({ kind: 'reclaim', from_native_user_id: 1004, to_native_user_id: 1003 })
    expect(await api.ownBalance()).toBe(179.5)
    await expectFail(api.transferBalance(4, { amount: 0.123456789, direction: 'grant' }, 'k3'), 400, 'GATEX_INVALID_AMOUNT')
    await expectFail(api.transferBalance(4, { amount: 0, direction: 'grant' }, 'k4'), 400, 'GATEX_INVALID_REQUEST')
    await expectFail(api.transferBalance(4, { amount: 1e9 + 1, direction: 'grant' }, 'k5'), 400, 'GATEX_INVALID_REQUEST')
    await expectFail(api.transferBalance(4, { amount: 1000, direction: 'grant' }, 'k6'), 409, 'GATEX_INSUFFICIENT_BALANCE')
    await expectFail(api.transferBalance(3, { amount: 1, direction: 'grant' }, 'k7'), 403, 'GATEX_SELF_TARGET')
  })

  it('an Idempotency-Key replays the same movement once and conflicts on different parameters', async () => {
    await alice(1)
    const a = await api.transferBalance(4, { amount: 10, direction: 'grant' }, 'same')
    const b = await api.transferBalance(4, { amount: 10, direction: 'grant' }, 'same')
    expect(b.id).toBe(a.id)
    expect(await api.ownBalance()).toBe(190)
    await expectFail(api.transferBalance(4, { amount: 11, direction: 'grant' }, 'same'), 409, 'GATEX_IDEMPOTENCY_CONFLICT')
  })

  it('mint is platform only and records a ledger row without a source', async () => {
    await alice(1)
    await expectFail(api.mintBalance(4, { amount: 5 }, 'm1'), 403, 'GATEX_FORBIDDEN')
    await admin()
    const m = await api.mintBalance(4, { amount: 5, notes: '补贴' }, 'm2')
    expect(m).toMatchObject({ kind: 'mint', amount: 5, from_native_user_id: null, to_native_user_id: 1004 })
    const hist = await api.memberTransfers(4, {})
    expect(hist.items[0]).toMatchObject({ kind: 'mint', from: null, to: 1004 }) // native user ids, not member ids
    expect((await api.teamTransfers(3, {})).total).toBe(1)
  })

  it('deduct is platform only, takes the amount off the member and records a row without a receiver', async () => {
    await alice(1)
    await expectFail(api.deductBalance(4, { amount: 5 }, 'd0'), 403, 'GATEX_FORBIDDEN')
    await admin()
    const d = await api.deductBalance(4, { amount: 20, notes: ' 退款 ' }, 'd1')
    expect(d).toMatchObject({ kind: 'deduct', amount: 20, notes: '退款', from_native_user_id: 1004, to_native_user_id: null, actor_native_user_id: 1001 })
    expect((await http.get<Record<string, number>>('/__mock/balance')).data[1004]).toBe(30) // 50 - 20: nobody received it
    expect((await http.get<Record<string, number>>('/__mock/balance')).data[1001]).toBe(1000)
    expect((await api.memberTransfers(4, {})).items[0]).toMatchObject({ kind: 'deduct', from: 1004, to: null, from_external: false, to_external: false })
    expect((await api.teamTransfers(3, {})).total).toBe(1)
    // the kind filter of the ledgers knows it
    expect((await adminTransfers({ kind: 'deduct' })).items.map((r) => r.kind)).toEqual(['deduct'])
    expect((await adminTransfers({ kind: 'mint' })).total).toBe(0)
    // the own ledger (a login resets the mock: the administrator's own row): a deduct goes out, to nobody
    await api.deductBalance(1, { amount: 1 }, 'd2')
    const own = await ownTransfers({ kind: 'deduct' })
    expect(own.items).toHaveLength(1)
    expect(own.items[0]).toMatchObject({ kind: 'deduct', direction: 'out', from: 1001, to: null })
  })

  it('deduct: more than the balance is 409 GATEX_MEMBER_BALANCE_INSUFFICIENT, a member who is not live is refused, the input is checked', async () => {
    await admin()
    await expectFail(api.deductBalance(4, { amount: 50.00000001 }, 'x1'), 409, 'GATEX_MEMBER_BALANCE_INSUFFICIENT')
    await expectFail(api.deductBalance(11, { amount: 1 }, 'x2'), 409, 'GATEX_MEMBER_BALANCE_INSUFFICIENT') // dave holds 0
    await expectFail(api.deductBalance(12, { amount: 1 }, 'x3'), 409, 'GATEX_INVALID_STATE') // erin: disabled
    await expectFail(api.deductBalance(13, { amount: 1 }, 'x4'), 409, 'GATEX_INVALID_STATE') // frank: removed
    await expectFail(api.mintBalance(13, { amount: 1 }, 'x5'), 409, 'GATEX_INVALID_STATE') // the same rule as mint
    await expectFail(api.deductBalance(4, { amount: 0 }, 'x6'), 400, 'GATEX_INVALID_REQUEST')
    await expectFail(api.deductBalance(4, { amount: 1.123456789 }, 'x7'), 400, 'GATEX_INVALID_AMOUNT')
    await expectFail(api.deductBalance(4, { amount: 1, notes: 'x'.repeat(501) }, 'x8'), 400, 'GATEX_INVALID_REQUEST')
    expect((await http.get<Record<string, number>>('/__mock/balance')).data[1004]).toBe(50)
  })

  it('deduct: a replay with the same key answers the first row and moves nothing; other parameters are a conflict', async () => {
    await admin()
    const first = await api.deductBalance(4, { amount: 5 }, 'same')
    const again = await api.deductBalance(4, { amount: 5 }, 'same')
    expect(again.id).toBe(first.id)
    expect((await http.get<Record<string, number>>('/__mock/balance')).data[1004]).toBe(45)
    await expectFail(api.deductBalance(4, { amount: 6 }, 'same'), 409, 'GATEX_IDEMPOTENCY_CONFLICT')
  })

  it('the people list carries the balance sum of the live memberships', async () => {
    await admin()
    const byEmail = async () => new Map((await listUsers({ page_size: 100 })).items.map((p) => [p.email, p]))
    let people = await byEmail()
    expect(people.get('alice@gatex.dev')).toMatchObject({ membership_count: 2, balance: 700 }) // 500 + 200
    expect(people.get('bob@gatex.dev')).toMatchObject({ membership_count: 1, balance: 50 })
    expect(people.get('frank@gatex.dev')).toMatchObject({ membership_count: 0, balance: 0 }) // removed: not counted
    await api.deductBalance(3, { amount: 0.5 }, 'p1')
    await api.mintBalance(2, { amount: 10 }, 'p2')
    people = await byEmail()
    expect(people.get('alice@gatex.dev')!.balance).toBe(709.5)
  })

  it('history is newest first, paginated and filterable by date', async () => {
    await alice(1)
    for (const k of ['a', 'b', 'c']) await api.transferBalance(4, { amount: 1, direction: 'grant' }, k)
    const h = await api.memberTransfers(4, { page_size: 2 })
    expect([h.total, h.items.length, h.items[0].id > h.items[1].id]).toEqual([3, 2, true])
    expect((await api.memberTransfers(4, { from: '2999-01-01' })).total).toBe(0)
  })
})

describe('usage', () => {
  it('defaults to 30 days, validates the range, and adds by_team for the subtree', async () => {
    await admin()
    const r = await api.teamUsage(1, { start: '2026-11-01', end: '2026-11-30', subtree: true })
    expect(r.by_team?.map((t) => t.code)).toEqual(['root', 'rd', 'mkt', 'platform'])
    expect(r.member_count).toBe(r.by_member.length)
    expect(r.unlisted_usage.requests).toBeGreaterThan(0)
    expect(r.total_cost).toBeCloseTo(r.by_member.reduce((s, m) => s + m.cost, 0) + r.unlisted_cost, 3)
    const own = await api.teamUsage(3, { start: '2026-11-01', end: '2026-11-30' })
    expect(own.by_team).toBeUndefined()
    expect(own.by_member.find((m) => m.email === 'carol@gatex.dev')).toMatchObject({ cost: 0 })
    expect(own.by_member.find((m) => m.email === 'carol@gatex.dev')!.requests).toBeGreaterThan(0)
    await expectFail(api.teamUsage(3, { start: '2026-01-01', end: '2026-12-31' }), 400, 'GATEX_RANGE_TOO_LARGE')
    await expectFail(api.teamUsage(3, { start: '2026-11-10', end: '2026-11-01' }), 400, 'GATEX_INVALID_RANGE')
    await expectFail(http.get('/gatex/team/teams/3/usage', { params: { start: '2026-11-01' } }).then((x) => x.data), 400, 'GATEX_INVALID_REQUEST')
  })

  it('a team admin never sees upstream admin rows and is limited to its scope', async () => {
    await alice(0)
    const r = await api.teamUsage(2, { start: '2026-11-01', end: '2026-11-30', subtree: true })
    expect(r.by_member.every((m) => m.email !== 'admin@gatex.dev')).toBe(true)
    await expectFail(api.teamUsage(1, { start: '2026-11-01', end: '2026-11-30' }), 404, 'GATEX_NOT_FOUND')
  })
})

describe('stored bodies: usage.CallBody of a usage record and of an error record', () => {
  const FIELDS = [
    'client_request_id', 'request_id', 'created_at', 'started_at', 'duration_ms', 'method', 'path', 'path_truncated', 'status_code', 'stream', 'client_aborted', 'model',
    'request_header', 'response_header', 'request_content_type', 'request_body_bytes', 'request_body', 'request_body_truncated',
    'response_body_bytes', 'response_body', 'response_body_truncated', 'response_body_tail', 'body_omitted_reason'
  ]

  it('a usage record: exactly the fields of the contract (AIStack names), headers never null', async () => {
    await bob()
    const b = await getUsageRecordBody(4001)
    expect(Object.keys(b).sort()).toEqual([...FIELDS].sort())
    expect(b).toMatchObject({ client_request_id: 'req_4_0001', method: 'POST', status_code: 200, stream: false, model: 'gpt-4o', request_body_truncated: false })
    expect(b.request_body_bytes).toBe(new TextEncoder().encode(b.request_body).length)
    expect((await getUsageRecordBody(4019)).response_header).toEqual({}) // i = 18: no response headers stored
  })

  it('an error record: the owner and the platform admin read it; anyone else gets the 404 of a missing row', async () => {
    await bob()
    const own = await getErrorRecordBody(4002)
    expect(Object.keys(own).sort()).toEqual([...FIELDS].sort())
    expect(own.status_code).toBe(429)
    await expectFail(getErrorRecordBody(4001), 404, 'GATEX_REQUEST_LOG_NOT_RECORDED')
    await expectFail(getErrorRecordBody(2002), 404, 'GATEX_NOT_FOUND') // alice's
    await expectFail(getErrorRecordBody(60), 404, 'GATEX_NOT_FOUND') // an ops row of alice's
    await expectFail(getErrorRecordBody(999999), 404, 'GATEX_NOT_FOUND')
    await alice(1) // team admin of 平台组 (bob's team), reading a member's while the operator allows it
    expect((await getErrorRecordBody(4002)).request_body).toContain('#4002')
    await expectFail(getErrorRecordBody(80), 404, 'GATEX_NOT_FOUND') // an upstream row with no member behind it
    await admin()
    expect((await getErrorRecordBody(60)).path).toBe('/v1/messages')
    expect((await getErrorRecordBody(80)).client_request_id).toBe('err-80')
    await expectFail(getErrorRecordBody(77), 404, 'GATEX_REQUEST_LOG_NO_DETAIL')
    await expectFail(getErrorRecordBody(55), 404, 'GATEX_REQUEST_LOG_NOT_RECORDED')
  })
})
