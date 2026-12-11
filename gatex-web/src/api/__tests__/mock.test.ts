import axios from 'axios'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'
import { http } from '../http'
import {
  MOCK_CAPTCHA_PROOF,
  MOCK_CHALLENGE_AFTER,
  installMock,
  resetMockState,
  setMockCaptcha,
  setMockLatency,
  setMockTotpLocked,
  setMockUnavailable
} from '../mock'
import { setMockHigressImport } from '../mock/higressData'
import * as storage from '@/session/storage'
import { useSessionStore } from '@/stores/session'

beforeEach(() => {
  localStorage.clear()
  setActivePinia(createPinia())
  installMock()
  Object.defineProperty(navigator, 'locks', { configurable: true, value: { request: (_n: string, cb: () => unknown) => cb() } })
})

describe('mock backend flows', () => {
  it('platform admin: login, select root team, upstream role is admin, logout clears all six keys', async () => {
    const s = useSessionStore()
    await s.login('admin@gatex.dev', 'gatex123')
    expect(s.memberships).toHaveLength(1)
    await s.selectTeam(s.memberships[0].member_id)
    expect(s.isPlatformAdmin).toBe(true)
    expect(s.roles).toEqual(['platform_admin', 'team_admin'])
    expect(storage.getUpstreamUser()?.role).toBe('admin')
    await s.logout()
    expect(localStorage.length).toBe(0)
  })

  it('team admin: two memberships, switching changes the upstream user', async () => {
    const s = useSessionStore()
    await s.login('alice@gatex.dev', 'gatex123')
    expect(s.memberships).toHaveLength(2)
    await s.selectTeam(s.memberships[0].member_id)
    const first = s.upstreamUser!.id
    await s.selectTeam(s.memberships[1].member_id)
    expect(s.upstreamUser!.id).not.toBe(first)
    expect(s.roles).toEqual(['team_admin'])
  })

  it('plain member: one membership, no platform role', async () => {
    const s = useSessionStore()
    await s.login('bob@gatex.dev', 'gatex123')
    expect(s.memberships).toHaveLength(1)
    await s.selectTeam(s.memberships[0].member_id)
    expect(s.roles).toEqual(['team_member'])
  })

  it('rejects a wrong password and answers upstream refresh', async () => {
    const s = useSessionStore()
    await expect(s.login('bob@gatex.dev', 'bad')).rejects.toMatchObject({ status: 401 })
    await s.login('bob@gatex.dev', 'gatex123')
    await s.selectTeam(s.memberships[0].member_id)
    const res = await axios.post('/api/v1/auth/refresh', { refresh_token: storage.getRefreshToken() })
    expect(res.data.data.access_token).toMatch(/^mockat\./)
    expect((await http.get('/auth/me')).data.id).toBe(storage.getUpstreamUser()!.id)
  })
})

/** The mock answers with the shapes, reasons and statuses of the Go backend (file:line in each test). */
describe('mock mirrors the backend contract', () => {
  beforeEach(() => {
    resetMockState()
    setMockLatency(0)
  })

  const loginRaw = (email: string, password: string, extra: Record<string, unknown> = {}) =>
    http.post('/gatex/auth/login', { email, password, ...extra }).then((r) => r.data, (e) => e)

  it('login: PersonView + MembershipView with native_user_id (authsvc/service.go:121-143)', async () => {
    const data = await loginRaw('alice@gatex.dev', 'gatex123')
    expect(Object.keys(data).sort()).toEqual(['expires_at', 'memberships', 'session_token', 'user'])
    expect(data.session_token).toMatch(/^gxs_/)
    expect(Object.keys(data.user).sort()).toEqual(['display_name', 'email', 'id', 'last_login_at', 'must_change_password'])
    expect(Object.keys(data.memberships[0]).sort()).toEqual(['member_id', 'native_user_id', 'role', 'status', 'team'])
    expect(Object.keys(data.memberships[0].team).sort()).toEqual(['code', 'id', 'name', 'path'])
  })

  it('select-team: member carries native_user_id equal to user.id (handlers_auth.go:113-128)', async () => {
    const s = useSessionStore()
    await s.login('bob@gatex.dev', 'gatex123')
    const { data } = await http.post('/gatex/auth/select-team', { member_id: s.memberships[0].member_id })
    expect(Object.keys(data).sort()).toEqual(['access_token', 'expires_in', 'member', 'refresh_token', 'team', 'token_type', 'user'])
    expect(data.token_type).toBe('Bearer')
    expect(data.member).toEqual({ id: 4, role: 'team_member', status: 'active', native_user_id: data.user.id })
    expect(data.member.native_user_id).toBe(s.memberships[0].native_user_id)
  })

  it('team context of a member: own role, platform false, scope_root = own team (handlers_team.go:19-63)', async () => {
    const s = useSessionStore()
    await s.login('bob@gatex.dev', 'gatex123')
    await s.selectTeam(s.memberships[0].member_id)
    const { data } = await http.get('/gatex/team/context')
    expect(data).toEqual({
      member: { id: 4, role: 'team_member', status: 'active', native_user_id: 1004 },
      team: { id: 3, code: 'platform', name: '平台组', path: '/1/2/3/' },
      role: 'team_member',
      platform: false,
      scope_root: 3,
      // requestLogCaps (handlers_reqlog.go): a member reads only their own bodies
      request_log: { enabled: true, can_read_team: false },
      // the platform administrator's only, and only while the server configuration switches it on
      higress_import: false
    })
    expect(storage.readMember()).toMatchObject({ platform: false, scope_root: 3, native_user_id: 1004 })
  })

  it('team context of the platform admin: role is the MEMBER role, platform true, scope_root = root team', async () => {
    const s = useSessionStore()
    await s.login('admin@gatex.dev', 'gatex123')
    await s.selectTeam(s.memberships[0].member_id)
    const { data } = await http.get('/gatex/team/context')
    expect(data).toMatchObject({ role: 'team_admin', platform: true, scope_root: 1, team: { id: 1, code: 'root' } })
    expect(data.role).not.toBe('platform_admin')
    // 「Higress 迁移」: off by default (gatex.higress_import.enabled), on once the configuration switches it on.
    expect(data.higress_import).toBe(false)
    setMockHigressImport(true)
    expect((await http.get('/gatex/team/context')).data.higress_import).toBe(true)
  })

  it('change-password reasons: INVALID_PASSWORD, INVALID_OLD_PASSWORD, PASSWORD_UNCHANGED (errors.go:127-129)', async () => {
    const s = useSessionStore()
    await s.login('newbie@gatex.dev', 'gatex123')
    const change = (o: string, n: string) => http.post('/gatex/auth/change-password', { old: o, new: n }).then(() => null, (e) => e)
    expect(await change('gatex123', 'short')).toMatchObject({ status: 400, code: 400, reason: 'INVALID_PASSWORD' })
    expect(await change('gatex123', 'x'.repeat(73))).toMatchObject({ status: 400, reason: 'INVALID_PASSWORD' })
    expect(await change('wrong-old', 'a-new-password')).toMatchObject({ status: 400, reason: 'INVALID_OLD_PASSWORD' })
    expect(await change('gatex123', 'gatex123')).toMatchObject({ status: 400, reason: 'PASSWORD_UNCHANGED' })
    expect(s.mustChangePassword).toBe(true)
    expect(await change('gatex123', 'a-new-password')).toBeNull()
  })

  it('select-team gates: 403 PASSWORD_CHANGE_REQUIRED, 404 GATEX_MEMBER_NOT_FOUND', async () => {
    const s = useSessionStore()
    await s.login('newbie@gatex.dev', 'gatex123')
    await expect(http.post('/gatex/auth/select-team', { member_id: 6 })).rejects.toMatchObject({ status: 403, reason: 'PASSWORD_CHANGE_REQUIRED' })
    await expect(http.post('/gatex/auth/select-team', { member_id: 1 })).rejects.toMatchObject({ status: 404, reason: 'GATEX_MEMBER_NOT_FOUND' })
  })

  it('TOTP: 400 TOTP_REQUIRED, 400 TOTP_INVALID, 429 TOTP_TOO_MANY_ATTEMPTS; the session survives', async () => {
    const s = useSessionStore()
    await s.login('totp@gatex.dev', 'gatex123')
    const select = (code?: string) => http.post('/gatex/auth/select-team', { member_id: 5, totp_code: code }).then(() => null, (e) => e)
    expect(await select()).toMatchObject({ status: 400, reason: 'TOTP_REQUIRED' })
    expect(await select('000000')).toMatchObject({ status: 400, reason: 'TOTP_INVALID' })
    setMockTotpLocked(true)
    expect(await select('123456')).toMatchObject({ status: 429, code: 429, reason: 'TOTP_TOO_MANY_ATTEMPTS' })
    expect(storage.readGatexSession()).not.toBeNull()
  })

  it('an invalid gxs session is 401 GATEX_SESSION_INVALID (middleware.go SessionAuth)', async () => {
    await expect(http.get('/gatex/auth/me', { headers: { Authorization: 'Bearer not-a-session' } })).rejects.toMatchObject({
      status: 401, code: 401, reason: 'GATEX_SESSION_INVALID'
    })
  })

  it('an invalid upstream JWT is a middleware error: string code, no reason (jwt_auth.go:64-67)', async () => {
    const err = await http.get('/keys', { headers: { Authorization: 'Bearer nope' }, skipAuthHandling: true }).catch((e) => e)
    expect(err).toMatchObject({ status: 401, code: 'INVALID_TOKEN', message: 'Invalid token' })
    expect(err.reason).toBeUndefined()
    const expired = await http.get('/gatex/team/context', { headers: { Authorization: 'Bearer mockat.1004.4.1' }, skipAuthHandling: true }).catch((e) => e)
    expect(expired).toMatchObject({ status: 401, code: 'TOKEN_EXPIRED' })
    expect(expired.reason).toBeUndefined()
  })

  it('login challenge: 403 GATEX_CHALLENGE_REQUIRED with provider and site key in data and metadata (handlers_auth.go:76-93)', async () => {
    setMockCaptcha({ provider: 'turnstile', site_key: '0x4AAAA-site' })
    for (let i = 0; i <= MOCK_CHALLENGE_AFTER; i++) {
      expect(await loginRaw('bob@gatex.dev', 'bad')).toMatchObject({ status: 401, reason: 'INVALID_CREDENTIALS' })
    }
    const challenged = await loginRaw('bob@gatex.dev', 'gatex123')
    expect(challenged).toMatchObject({
      status: 403,
      code: 403,
      reason: 'GATEX_CHALLENGE_REQUIRED',
      metadata: { challenge_required: 'true', provider: 'turnstile', site_key: '0x4AAAA-site' },
      data: { challenge_required: true, provider: 'turnstile', site_key: '0x4AAAA-site' }
    })
    // A rejected proof answers with upstream's reason; an accepted one lets the attempt through.
    expect(await loginRaw('bob@gatex.dev', 'gatex123', { turnstile_token: 'bogus' })).toMatchObject({ status: 400, reason: 'TURNSTILE_VERIFICATION_FAILED' })
    expect(await loginRaw('bob@gatex.dev', 'gatex123', { turnstile_token: MOCK_CAPTCHA_PROOF })).toMatchObject({ session_token: expect.stringMatching(/^gxs_/) })
  })

  it('login challenge without a configured provider reports provider none (a lockout)', async () => {
    for (let i = 0; i <= MOCK_CHALLENGE_AFTER; i++) await loginRaw('bob@gatex.dev', 'bad')
    const locked = await loginRaw('bob@gatex.dev', 'gatex123')
    expect(locked).toMatchObject({ status: 403, reason: 'GATEX_CHALLENGE_REQUIRED', data: { provider: 'none', challenge_required: true } })
    expect(locked.data.site_key).toBeUndefined()
  })

  it('503 GATEX_UNAVAILABLE on every /gatex route while the team system is not ready (middleware.go Gate)', async () => {
    setMockUnavailable(true)
    expect(await loginRaw('bob@gatex.dev', 'gatex123')).toMatchObject({ status: 503, code: 503, reason: 'GATEX_UNAVAILABLE' })
  })

  it('upstream refresh rejects an unknown token with 401 REFRESH_TOKEN_INVALID (auth_service.go:36)', async () => {
    const err = await axios.post('/api/v1/auth/refresh', { refresh_token: 'nope' }).catch((e) => e)
    expect(err.response.status).toBe(401)
    expect(err.response.data).toMatchObject({ code: 401, reason: 'REFRESH_TOKEN_INVALID' })
  })
})
