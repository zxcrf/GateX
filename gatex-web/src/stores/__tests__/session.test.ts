import axios, { AxiosError, type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { errorMessage } from '@/api/errors'
import { http } from '@/api/http'
import { refreshAuthTokens } from '@/api/tokenRefresh'
import { resolveAccess } from '@/router/guards'
import { routes } from '@/router/routes'
import * as storage from '@/session/storage'
import { currentMember, gatexUser, membership, selectTeamResp, team as fixtureTeam, teamContext } from '@/api/__tests__/fixtures'
import { USER_POLL_INTERVAL_MS, useSessionStore } from '../session'

type Reply = { status?: number; data?: unknown }
const ok = (data: unknown): Reply => ({ status: 200, data: { code: 0, message: 'success', data } })
const fail = (status: number, extra: Record<string, unknown> = {}): Reply => ({ status, data: { code: status, message: `e${status}`, ...extra } })

const calls: { key: string; body: any; auth: string }[] = []
let handlers: Record<string, (c: InternalAxiosRequestConfig, body: any) => Reply | Promise<Reply>> = {}

const adapter: AxiosAdapter = async (config) => {
  const key = `${String(config.method).toUpperCase()} ${String(config.url).split('?')[0]}`
  const body = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
  calls.push({ key, body, auth: String(config.headers.Authorization ?? '') })
  const reply = await (handlers[key]?.(config, body) ?? fail(404))
  const response = { data: reply.data, status: reply.status ?? 200, statusText: '', headers: {}, config }
  if (response.status >= 400) throw new AxiosError('x', String(response.status), config, null, response)
  return response
}
const callsTo = (key: string) => calls.filter((c) => c.key === key)

const team = fixtureTeam()
const gatexSession = (extra: Record<string, unknown> = {}) => ({
  session_token: 'gxs_1',
  expires_at: new Date(Date.now() + 3600_000).toISOString(),
  user: gatexUser(),
  memberships: [membership(9, 'team_member', team, 11)],
  ...extra
})
const selectResp = (userId: number, role = 'user') => selectTeamResp({ nativeUserId: userId, upstreamRole: role })

beforeEach(() => {
  localStorage.clear()
  calls.length = 0
  // The caller's team context is read with the fresh token of every selection.
  handlers = { 'GET /gatex/team/context': () => ok(teamContext()) }
  http.defaults.adapter = adapter
  axios.defaults.adapter = adapter
  setActivePinia(createPinia())
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
})

describe('identity verification', () => {
  const seed = (authUserId: number, platform = true) => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: authUserId, role: 'admin' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_admin', team, native_user_id: 11, platform }))
  }

  it('restore: a foreign upstream identity is dropped and the shell is not rendered (no admin menu)', () => {
    seed(99)
    const s = useSessionStore()
    s.restore()
    expect(s.hasMember).toBe(false)
    expect(s.isPlatformAdmin).toBe(false)
    expect(s.roles).toEqual([])
    expect(storage.getAuthToken()).toBeNull()
    expect(storage.getRefreshToken()).toBeNull()
    expect(storage.getUpstreamUser()).toBeNull()
    expect(storage.readGatexSession()).not.toBeNull()
    const meta = routes.find((r) => r.name === 'dashboard')!.meta!
    expect(resolveAccess(meta, '/dashboard', { hasGatexSession: s.isAuthenticated, hasUpstreamToken: s.hasMember, roles: s.roles })).toMatchObject({ name: 'select-team' })
  })

  it('restore: a matching pair is accepted and roles come from the verified pair', () => {
    seed(11)
    const s = useSessionStore()
    s.restore()
    expect(s.hasMember).toBe(true)
    expect(s.roles).toEqual(['platform_admin', 'team_admin'])
  })

  it('restore: an upstream admin row without the platform flag is NOT a platform admin', () => {
    seed(11, false)
    const s = useSessionStore()
    s.restore()
    expect(s.hasMember).toBe(true)
    expect(s.isPlatformAdmin).toBe(false)
    expect(s.roles).toEqual(['team_admin'])
  })

  it('restore: a gatex:member written before the platform flag existed has no platform role', () => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: 'admin' })
    localStorage.setItem('gatex:member', JSON.stringify({ member_id: 9, role: 'team_admin', team, native_user_id: 11 }))
    const s = useSessionStore()
    s.restore()
    expect(s.roles).toEqual(['team_admin'])
  })

  it('restore: upstream identity without any member record is dropped', () => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 3, role: 'admin' })
    const s = useSessionStore()
    s.restore()
    expect(s.isPlatformAdmin).toBe(false)
    expect(storage.getAuthToken()).toBeNull()
  })

  it('selectTeam persists member.native_user_id and the team context (role, platform, scope_root)', async () => {
    storage.writeGatexSession(gatexSession())
    handlers['POST /gatex/auth/select-team'] = () => ok(selectResp(11))
    handlers['GET /auth/me'] = () => ok({ id: 11, role: 'user' })
    const s = useSessionStore()
    s.restore()
    await s.selectTeam(9)
    // A context without `request_log` (a server without the request log) or `higress_import` (an older server) is
    // stored as "off".
    expect(storage.readMember()).toEqual({
      member_id: 9,
      role: 'team_member',
      team,
      native_user_id: 11,
      platform: false,
      scope_root: 1,
      request_log: { enabled: false, can_read_team: false },
      higress_import: false
    })
    expect(s.hasMember).toBe(true)
    expect(s.roles).toEqual(['team_member'])
    // Both follow-up calls carry the NEW token, which is not stored until they succeed.
    expect(callsTo('GET /auth/me')[0].auth).toBe('Bearer at')
    expect(callsTo('GET /gatex/team/context')[0].auth).toBe('Bearer at')
  })

  it('selectTeam as the platform admin: role stays team_admin, platform comes from the context', async () => {
    storage.writeGatexSession(gatexSession())
    handlers['POST /gatex/auth/select-team'] = () => ok(selectTeamResp({ nativeUserId: 11, role: 'team_admin', upstreamRole: 'admin' }))
    handlers['GET /auth/me'] = () => ok({ id: 11, role: 'admin' })
    handlers['GET /gatex/team/context'] = () => ok(teamContext({ role: 'team_admin', platform: true }))
    const s = useSessionStore()
    s.restore()
    await s.selectTeam(9)
    expect(s.isPlatformAdmin).toBe(true)
    expect(s.roles).toEqual(['platform_admin', 'team_admin'])
    expect(storage.readMember()).toMatchObject({ role: 'team_admin', platform: true, scope_root: 1 })
  })

  it('selectTeam: an upstream admin row is not a platform admin unless the context says so', async () => {
    storage.writeGatexSession(gatexSession())
    handlers['POST /gatex/auth/select-team'] = () => ok(selectTeamResp({ nativeUserId: 11, role: 'team_admin', upstreamRole: 'admin' }))
    handlers['GET /auth/me'] = () => ok({ id: 11, role: 'admin' })
    handlers['GET /gatex/team/context'] = () => ok(teamContext({ role: 'team_admin', platform: false }))
    const s = useSessionStore()
    s.restore()
    await s.selectTeam(9)
    expect(s.isPlatformAdmin).toBe(false)
    expect(s.roles).toEqual(['team_admin'])
  })

  it.each([
    ['a different member id', () => ok(selectTeamResp({ memberId: 8, nativeUserId: 11 })), { id: 11 }, teamContext()],
    ['an upstream user that is not the member row', () => ok(selectResp(11)), { id: 12 }, teamContext()],
    ['a context whose native_user_id is not the member row', () => ok(selectResp(11)), { id: 11 }, teamContext({ nativeUserId: 12 })]
  ])('selectTeam stores nothing when the response is for %s; the error is translated and the new pair revoked', async (_n, select, me, ctx) => {
    storage.writeGatexSession(gatexSession())
    handlers['POST /gatex/auth/select-team'] = select
    handlers['GET /auth/me'] = () => ok({ ...me, role: 'user' })
    handlers['GET /gatex/team/context'] = () => ok(ctx)
    handlers['POST /auth/logout'] = () => ok({ message: 'Logged out successfully' })
    const s = useSessionStore()
    s.restore()
    const err = await s.selectTeam(9).catch((e) => e)
    expect(err).toMatchObject({ reason: 'GATEX_IDENTITY_MISMATCH', message: '进入团队失败：服务返回的身份与所选团队不一致，请重试或重新登录' })
    expect(errorMessage(err)).toBe(err.message)
    expect(storage.getAuthToken()).toBeNull()
    expect(storage.readMember()).toBeNull()
    expect(callsTo('POST /auth/logout').map((c) => c.body)).toEqual([{ refresh_token: 'rt' }])
  })

  it('a selection discarded because the session changed meanwhile revokes its new pair', async () => {
    storage.writeGatexSession(gatexSession())
    const s = useSessionStore()
    handlers['POST /gatex/auth/select-team'] = () => ok(selectResp(11))
    handlers['GET /auth/me'] = () => (s.clearLocal(), ok({ id: 11, role: 'user' }))
    handlers['POST /auth/logout'] = () => fail(500)
    s.restore()
    await expect(s.selectTeam(9)).rejects.toThrow('session changed')
    expect(callsTo('POST /auth/logout').map((c) => c.body)).toEqual([{ refresh_token: 'rt' }])
    expect(storage.getAuthToken()).toBeNull()
  })

  it('a select-team that fails on the server has nothing to revoke', async () => {
    storage.writeGatexSession(gatexSession())
    handlers['POST /gatex/auth/select-team'] = () => fail(409, { reason: 'GATEX_BACKEND_MODE' })
    const s = useSessionStore()
    s.restore()
    await expect(s.selectTeam(9)).rejects.toMatchObject({ reason: 'GATEX_BACKEND_MODE' })
    expect(callsTo('POST /auth/logout')).toHaveLength(0)
  })

  it('selectTeam fails (and stores nothing) when the team context cannot be read', async () => {
    storage.writeGatexSession(gatexSession())
    handlers['POST /gatex/auth/select-team'] = () => ok(selectResp(11))
    handlers['GET /auth/me'] = () => ok({ id: 11, role: 'user' })
    handlers['GET /gatex/team/context'] = () => fail(403, { reason: 'GATEX_NOT_A_MEMBER' })
    const s = useSessionStore()
    s.restore()
    await expect(s.selectTeam(9)).rejects.toMatchObject({ status: 403, reason: 'GATEX_NOT_A_MEMBER' })
    expect(storage.getAuthToken()).toBeNull()
    expect(s.hasMember).toBe(false)
    // the pair the server minted is revoked (best effort; the 404 of this adapter is ignored)
    expect(callsTo('POST /auth/logout').map((c) => c.body)).toEqual([{ refresh_token: 'rt' }])
  })

  it('selectTeam sends the current upstream refresh token as previous_refresh_token', async () => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 'old', refresh_token: 'r-old', expires_in: 3600 }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team, native_user_id: 11 }))
    handlers['POST /gatex/auth/select-team'] = () => ok(selectResp(12))
    handlers['GET /auth/me'] = () => ok({ id: 12, role: 'user' })
    handlers['GET /gatex/team/context'] = () => ok(teamContext({ nativeUserId: 12 }))
    const s = useSessionStore()
    s.restore()
    await s.selectTeam(9)
    expect(callsTo('POST /gatex/auth/select-team')[0].body).toEqual({ member_id: 9, previous_refresh_token: 'r-old' })
  })

  it('selectTeam omits previous_refresh_token when there is none', async () => {
    storage.writeGatexSession(gatexSession())
    handlers['POST /gatex/auth/select-team'] = () => ok(selectResp(11))
    handlers['GET /auth/me'] = () => ok({ id: 11, role: 'user' })
    const s = useSessionStore()
    s.restore()
    await s.selectTeam(9)
    expect(callsTo('POST /gatex/auth/select-team')[0].body).toEqual({ member_id: 9 })
  })
})

describe('login', () => {
  it('best-effort revokes the previous session upstream refresh token before clearing it', async () => {
    storage.writeUpstreamSession({ access_token: 'old', refresh_token: 'r-old', expires_in: 3600 }, { id: 11, role: 'admin' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_admin', team, native_user_id: 11 }))
    handlers['POST /gatex/auth/login'] = () => ok({ ...gatexSession(), session_token: 'gxs_2' })
    handlers['POST /auth/logout'] = () => fail(500)
    const s = useSessionStore()
    await s.login('a@b', 'pw')
    const revoke = callsTo('POST /auth/logout')[0]
    expect(revoke.body).toEqual({ refresh_token: 'r-old' })
    expect(revoke.auth).toBe('Bearer old')
    expect(storage.getAuthToken()).toBeNull()
    expect(storage.readMember()).toBeNull()
    expect(storage.getGatexSessionToken()).toBe('gxs_2')
  })

  it('a failed login stores nothing and does not touch the previous upstream session', async () => {
    storage.writeUpstreamSession({ access_token: 'old', refresh_token: 'r-old', expires_in: 3600 }, { id: 11, role: 'user' })
    handlers['POST /gatex/auth/login'] = () => fail(401, { reason: 'INVALID_CREDENTIALS' })
    await expect(useSessionStore().login('a@b', 'bad')).rejects.toMatchObject({ status: 401 })
    expect(storage.readGatexSession()).toBeNull()
    expect(storage.getAuthToken()).toBe('old')
    expect(callsTo('POST /auth/logout')).toHaveLength(0)
  })
})

describe('the sign-in shared with AIStack', () => {
  const shared = () => {
    storage.writeGatexSession(gatexSession({ session_token: 'cookie' }))
    storage.writeUpstreamSession({ access_token: 'gxm_9' }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team, native_user_id: 11 }))
  }

  it('stores no refresh token and no expiry', () => {
    shared()
    expect(storage.getRefreshToken()).toBeNull()
    expect(storage.getTokenExpiresAt()).toBeNull()
    expect(Object.values(localStorage).join()).not.toContain('undefined')
  })

  it('takes over a sign-in made in AIStack, and says when there is none', async () => {
    handlers['GET /gatex/auth/me'] = () => ok(gatexUser())
    handlers['GET /gatex/auth/memberships'] = () => ok([membership(9, 'team_member', team, 11)])
    const s = useSessionStore()
    expect(await s.adoptSharedSession()).toBe(true)
    expect(s.isAuthenticated).toBe(true)
    expect(s.memberships).toHaveLength(1)
    expect(callsTo('GET /gatex/auth/me')[0].auth).toBe('Bearer cookie')

    localStorage.clear()
    setActivePinia(createPinia())
    handlers['GET /gatex/auth/me'] = () => fail(401, { reason: 'GATEX_SESSION_INVALID' })
    expect(await useSessionStore().adoptSharedSession()).toBe(false)
    expect(storage.readGatexSession()).toBeNull()
  })

  it('renews the cookies once for several 401s and replays the requests', async () => {
    shared()
    let renewed = false
    const refresh = 'POST /api/v1/gatex/auth/refresh'
    handlers[refresh] = () => {
      renewed = true
      return ok({})
    }
    handlers['GET /x'] = () => (renewed ? ok({ v: 1 }) : fail(401, { code: 'INVALID_TOKEN' }))
    handlers['GET /gatex/auth/me'] = () => (renewed ? ok(gatexUser()) : fail(401))
    const [x] = await Promise.all([http.get('/x'), http.get('/x'), http.get('/gatex/auth/me')])
    expect(x.data).toEqual({ v: 1 })
    expect(callsTo(refresh)).toHaveLength(1)
    expect(callsTo('GET /x').every((c) => c.auth === 'Bearer gxm_9')).toBe(true)
  })

  it('replays even when renewing failed: AIStack may have renewed them in the meantime', async () => {
    shared()
    let n = 0
    handlers['GET /x'] = () => (++n > 1 ? ok({ v: 2 }) : fail(401))
    expect((await http.get('/x')).data).toEqual({ v: 2 })
    expect(callsTo('POST /api/v1/gatex/auth/refresh')).toHaveLength(1)
  })
})

describe('profile freshness', () => {
  it('refreshProfile updates display name and memberships from the backend', async () => {
    storage.writeGatexSession(gatexSession())
    handlers['GET /gatex/auth/me'] = () => ok(gatexUser({ display_name: 'Renamed' }))
    handlers['GET /gatex/auth/memberships'] = () => ok([membership(9, 'team_member', team, 11), membership(10, 'team_admin', fixtureTeam({ id: 2, path: '/1/2/' }))])
    const s = useSessionStore()
    s.restore()
    await s.refreshProfile()
    expect(s.displayName).toBe('Renamed')
    expect(s.memberships).toHaveLength(2)
    expect(storage.readGatexSession()!.memberships).toHaveLength(2)
  })

  it('polls upstream /auth/me and the team context every 60s, updating auth_user and the roles', async () => {
    vi.useFakeTimers()
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team, native_user_id: 11 }))
    let role = 'user'
    handlers['GET /auth/me'] = () => ok({ id: 11, role })
    handlers['GET /gatex/team/context'] = () => ok(teamContext({ role: role === 'admin' ? 'team_admin' : 'team_member', platform: role === 'admin' }))
    const s = useSessionStore()
    s.restore()
    expect(s.isPlatformAdmin).toBe(false)
    s.startUserPolling()
    role = 'admin'
    await vi.advanceTimersByTimeAsync(USER_POLL_INTERVAL_MS + 10)
    expect(callsTo('GET /auth/me')).toHaveLength(1)
    expect(storage.getUpstreamUser()!.role).toBe('admin')
    expect(s.isPlatformAdmin).toBe(true)
    expect(s.roles).toEqual(['platform_admin', 'team_admin'])
    expect(storage.readMember()).toMatchObject({ role: 'team_admin', platform: true })
    s.stopUserPolling()
    await vi.advanceTimersByTimeAsync(USER_POLL_INTERVAL_MS * 2)
    expect(callsTo('GET /auth/me')).toHaveLength(1)
  })

  it('a polled identity that is not the member drops the upstream pair (guards then bounce to /select-team)', async () => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team, native_user_id: 11 }))
    handlers['GET /auth/me'] = () => ok({ id: 77, role: 'admin' })
    const s = useSessionStore()
    s.restore()
    await s.pollUpstreamUser()
    expect(s.hasMember).toBe(false)
    expect(s.isPlatformAdmin).toBe(false)
    expect(storage.getAuthToken()).toBeNull()
  })
})

describe('unmount barriers', () => {
  it('an old proactive refresh neither writes its result nor restarts a timer after remount', async () => {
    const timeoutSpy = vi.spyOn(globalThis, 'setTimeout')
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 'old', refresh_token: 'r-old', expires_in: 1 }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team, native_user_id: 11 }))
    let started = false
    let release: (() => void) | undefined
    handlers['POST /api/v1/auth/refresh'] = async () => {
      started = true
      await new Promise<void>((resolve) => (release = resolve))
      return ok({ access_token: 'stale', refresh_token: 'r-stale', expires_in: 3600, token_type: 'Bearer' })
    }
    const oldStore = useSessionStore()
    oldStore.restore()
    for (let i = 0; i < 50 && !started; i++) await new Promise((resolve) => setTimeout(resolve, 0))
    expect(started).toBe(true)

    oldStore.prepareReload()
    const proactiveSchedules = () => timeoutSpy.mock.calls.filter((call) => typeof call[1] === 'number' && call[1] > 120_000).length
    const schedulesAfterUnmount = proactiveSchedules()
    setActivePinia(createPinia())
    release!()
    for (let i = 0; i < 20; i++) await Promise.resolve()
    const schedulesAfterRefresh = proactiveSchedules()
    const accessAfterRefresh = storage.getAuthToken()
    const refreshAfterRefresh = storage.getRefreshToken()
    oldStore.prepareReload()

    expect(schedulesAfterRefresh).toBe(schedulesAfterUnmount)
    expect(accessAfterRefresh).toBe('old')
    expect(refreshAfterRefresh).toBe('r-old')
  })

  it('a current waiter persists the shared refresh after the stale starter unmounts', async () => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 'old', refresh_token: 'r-old', expires_in: 1 }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team, native_user_id: 11 }))
    let started = false
    let release: (() => void) | undefined
    handlers['POST /api/v1/auth/refresh'] = async () => {
      started = true
      await new Promise<void>((resolve) => (release = resolve))
      return ok({ access_token: 'new', refresh_token: 'r-new', expires_in: 3600, token_type: 'Bearer' })
    }
    const storeA = useSessionStore()
    storeA.restore()
    for (let i = 0; i < 50 && !started; i++) await new Promise((resolve) => setTimeout(resolve, 0))
    expect(started).toBe(true)

    storeA.prepareReload()
    setActivePinia(createPinia())
    const currentB = refreshAuthTokens({ isCurrent: () => true })
    release!()
    await expect(currentB).resolves.toMatchObject({ access_token: 'new', refresh_token: 'r-new' })
    for (let i = 0; i < 20; i++) await Promise.resolve()
    const accessAfterRefresh = storage.getAuthToken()
    const refreshAfterRefresh = storage.getRefreshToken()
    storeA.prepareReload()

    expect(callsTo('POST /api/v1/auth/refresh')).toHaveLength(1)
    expect(accessAfterRefresh).toBe('new')
    expect(refreshAfterRefresh).toBe('r-new')
  })

  it('an old profile response cannot write storage after unmount', async () => {
    storage.writeGatexSession(gatexSession())
    let started = false
    let release: (() => void) | undefined
    handlers['GET /gatex/auth/me'] = async () => {
      started = true
      await new Promise<void>((resolve) => (release = resolve))
      return ok(gatexUser({ display_name: 'stale-profile' }))
    }
    handlers['GET /gatex/auth/memberships'] = () => ok([])
    const oldStore = useSessionStore()
    oldStore.restore()
    const pending = oldStore.refreshProfile()
    for (let i = 0; i < 20 && !started; i++) await Promise.resolve()
    expect(started).toBe(true)

    oldStore.prepareReload()
    setActivePinia(createPinia())
    release!()
    await pending

    expect(storage.readGatexSession()?.user.display_name).toBe('A')
    expect(oldStore.displayName).toBe('A')
  })
})

describe('team context freshness', () => {
  const seed = () => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_admin', team, native_user_id: 11 }))
  }

  it('a demotion reported by the context takes effect without a new login', async () => {
    seed()
    handlers['GET /gatex/team/context'] = () => ok(teamContext({ role: 'team_member', team: fixtureTeam({ name: 'Renamed' }) }))
    const s = useSessionStore()
    s.restore()
    expect(s.roles).toEqual(['team_admin'])
    await s.refreshTeamContext()
    expect(s.roles).toEqual(['team_member'])
    expect(s.member!.team.name).toBe('Renamed')
    expect(storage.readMember()!.role).toBe('team_member')
    expect(callsTo('GET /gatex/team/context')[0].auth).toBe('Bearer t')
  })

  it.each([
    ['403 GATEX_NOT_A_MEMBER', () => fail(403, { reason: 'GATEX_NOT_A_MEMBER' })],
    ['403 GATEX_FORBIDDEN (no longer a genuine platform admin)', () => fail(403, { reason: 'GATEX_FORBIDDEN' })],
    ['a context of another member', () => ok(teamContext({ memberId: 10 }))]
  ])('%s drops the upstream pair (guards then bounce to /select-team)', async (_n, reply) => {
    seed()
    handlers['GET /gatex/team/context'] = reply
    const s = useSessionStore()
    s.restore()
    await s.refreshTeamContext()
    expect(s.hasMember).toBe(false)
    expect(storage.getAuthToken()).toBeNull()
    expect(storage.readGatexSession()).not.toBeNull()
  })

  it('a transient failure keeps the stored role', async () => {
    seed()
    handlers['GET /gatex/team/context'] = () => fail(503, { reason: 'GATEX_UNAVAILABLE' })
    const s = useSessionStore()
    s.restore()
    await s.refreshTeamContext()
    expect(s.roles).toEqual(['team_admin'])
    expect(storage.getAuthToken()).toBe('t')
  })
})

describe('silent recovery', () => {
  it('keeps the shell state stable while re-selecting (no flicker, no guard bounce)', async () => {
    storage.writeGatexSession(gatexSession())
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: 'user' })
    storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team, native_user_id: 11 }))
    let during: boolean | null = null
    const s = useSessionStore()
    handlers['POST /gatex/auth/select-team'] = () => {
      during = s.hasMember
      return ok(selectResp(11))
    }
    handlers['GET /auth/me'] = () => ok({ id: 11, role: 'user' })
    s.restore()
    expect(await s.recoverUpstreamSession()).toBe(true)
    expect(during).toBe(true)
    expect(s.hasMember).toBe(true)
  })
})
