import axios, { AxiosError, type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { aliasErrorMessage, errorKey, errorMessage } from '../errors'
import { COMPLIANCE_REQUIRED, http, setHttpHooks } from '../http'
import { refreshAuthTokens } from '../tokenRefresh'
import { getAPIBaseURL, setAPIBaseURL } from '../url'
import * as storage from '@/session/storage'
import { getEpoch, useSessionStore } from '@/stores/session'
import { hasServerClock, resetServerClock, serverClockOffsetMs } from '@/utils/serverClock'
import { currentMember, selectTeamResp, teamContext } from './fixtures'

type Reply = { status?: number; data?: unknown; headers?: Record<string, string> }
type Handler = (config: InternalAxiosRequestConfig) => Reply
const ok = (data: unknown): Reply => ({ status: 200, data: { code: 0, message: 'success', data } })
const fail = (status: number, extra: Record<string, unknown> = {}): Reply => ({ status, data: { code: status, message: `e${status}`, ...extra } })

const calls: string[] = []
let handlers: Record<string, Handler> = {}

const adapter: AxiosAdapter = async (config) => {
  const key = `${String(config.method).toUpperCase()} ${String(config.url).replace(/^\/api\/v1/, '').split('?')[0]}`
  calls.push(key)
  const h = handlers[key]
  const reply = h ? h(config) : fail(404)
  const response = { data: reply.data, status: reply.status ?? 200, statusText: '', headers: reply.headers ?? {}, config }
  if (response.status >= 400) throw new AxiosError('x', String(response.status), config, null, response)
  return response
}

const bearer = (c: InternalAxiosRequestConfig) => String(c.headers.Authorization ?? '')
const count = (k: string) => calls.filter((c) => c === k).length
const pair = (a: string, r: string) => ({ access_token: a, refresh_token: r, expires_in: 3600, token_type: 'Bearer' })

let epoch = 0
const hooks = {
  getEpoch: vi.fn(() => epoch),
  onGatexSessionInvalid: vi.fn(),
  recoverUpstreamSession: vi.fn(async () => false),
  onUpstreamSessionLost: vi.fn()
}

function seedSession() {
  storage.writeUpstreamSession({ access_token: 'old', refresh_token: 'r1', expires_in: 3600 }, { id: 5, role: 'user' })
  storage.writeMember(currentMember({ member_id: 9, role: 'team_member', team: { id: 1, code: 'c', name: 'n', path: '/1/' }, native_user_id: 5 }))
  storage.writeGatexSession({
    session_token: 'gxs_1',
    expires_at: new Date(Date.now() + 3600_000).toISOString(),
    user: { id: 1, email: 'a@b', display_name: 'A', must_change_password: false },
    memberships: []
  })
}

beforeEach(() => {
  localStorage.clear()
  resetServerClock()
  calls.length = 0
  epoch = 0
  handlers = {}
  Object.values(hooks).forEach((h) => h.mockClear())
  hooks.getEpoch.mockImplementation(() => epoch)
  hooks.recoverUpstreamSession.mockImplementation(async () => false)
  http.defaults.adapter = adapter
  axios.defaults.adapter = adapter
  // Web Locks present so tokenRefresh.ts does not assume an uncoordinated peer (30 s wait on 4xx).
  Object.defineProperty(navigator, 'locks', { configurable: true, value: { request: (_n: string, cb: () => unknown) => cb() } })
  setHttpHooks(hooks)
  setActivePinia(createPinia())
  seedSession()
})

afterEach(() => {
  resetServerClock()
  Object.defineProperty(navigator, 'locks', { configurable: true, value: undefined })
})

describe('runtime API base URL', () => {
  it('rebinds statically imported http, auth URL matching and token refresh', async () => {
    const previous = getAPIBaseURL()
    const base = 'https://micro.example.test/gatex/api/v1'
    const seen: { baseURL?: string; authorization?: string; refreshURL?: string } = {}
    const restore = setAPIBaseURL(`${base}/`)
    const response = (config: InternalAxiosRequestConfig, data: unknown) => ({
      data: { code: 0, message: 'success', data }, status: 200, statusText: '', headers: {}, config
    })
    http.defaults.adapter = async (config) => {
      seen.baseURL = config.baseURL
      seen.authorization = bearer(config)
      return response(config, {})
    }
    axios.defaults.adapter = async (config) => {
      seen.refreshURL = config.url
      return response(config, pair('new', 'r2'))
    }

    try {
      expect(getAPIBaseURL()).toBe(base)
      await http.get(`${base}/gatex/auth/me`)
      await refreshAuthTokens()
      expect(seen).toEqual({
        baseURL: base,
        authorization: 'Bearer gxs_1',
        refreshURL: `${base}/auth/refresh`
      })
    } finally {
      restore()
    }
    expect(getAPIBaseURL()).toBe(previous)
  })

  it('preserves an explicit baseURL, including an empty string, and defaults only when absent', async () => {
    const restore = setAPIBaseURL('https://runtime.example.test/api/v1')
    const seen: Array<string | undefined> = []
    http.defaults.adapter = async (config) => {
      seen.push(config.baseURL)
      return { data: { code: 0, message: 'success', data: {} }, status: 200, statusText: '', headers: {}, config }
    }

    try {
      await http.get('/explicit', { baseURL: 'https://caller.example.test/custom/v1' })
      await http.get('/empty', { baseURL: '' })
      await http.get('/default')
      expect(seen).toEqual([
        'https://caller.example.test/custom/v1',
        '',
        'https://runtime.example.test/api/v1'
      ])
    } finally {
      restore()
    }
  })

  it('does not let an old cleanup overwrite a newer base', () => {
    const previous = getAPIBaseURL()
    const restoreOld = setAPIBaseURL('/old/api/v1')
    const restoreLatest = setAPIBaseURL('/latest/api/v1')

    restoreOld()
    expect(getAPIBaseURL()).toBe('/latest/api/v1')
    restoreLatest()
    expect(getAPIBaseURL()).toBe('/old/api/v1')
    restoreOld()
    expect(getAPIBaseURL()).toBe(previous)
  })
})

describe('http envelope', () => {
  it('unwraps code 0 and rejects other codes with the structured shape', async () => {
    handlers['GET /a'] = () => ok({ v: 1 })
    handlers['GET /b'] = () => ({ status: 200, data: { code: 1001, message: 'nope', reason: 'R', metadata: { k: 1 } } })
    expect((await http.get('/a')).data).toEqual({ v: 1 })
    await expect(http.get('/b')).rejects.toEqual({ status: 200, code: 1001, message: 'nope', reason: 'R', metadata: { k: 1 } })
  })

  it('uses the gxs token for /gatex/auth/* and the upstream token elsewhere', async () => {
    const seen: Record<string, string> = {}
    handlers['GET /gatex/auth/me'] = (c) => (seen.gxs = bearer(c), ok({}))
    handlers['GET /gatex/team/context'] = (c) => (seen.jwt = bearer(c), ok({}))
    handlers['POST /gatex/auth/login'] = (c) => (seen.login = bearer(c), ok({}))
    await http.get('/gatex/auth/me')
    await http.get('/gatex/team/context')
    await http.post('/gatex/auth/login', {})
    expect(seen).toEqual({ gxs: 'Bearer gxs_1', jwt: 'Bearer old', login: '' })
  })
})

describe('401 handling', () => {
  it('refreshes once and retries the request once', async () => {
    handlers['GET /keys'] = (c) => (bearer(c) === 'Bearer old' ? fail(401) : ok({ items: [] }))
    handlers['POST /auth/refresh'] = () => ok(pair('new', 'r2'))
    const res = await http.get('/keys')
    expect(res.data).toEqual({ items: [] })
    expect(count('GET /keys')).toBe(2)
    expect(count('POST /auth/refresh')).toBe(1)
    expect(storage.getAuthToken()).toBe('new')
    expect(storage.getRefreshToken()).toBe('r2')
  })

  it('does not retry a second time when the retry is also 401', async () => {
    handlers['GET /keys'] = () => fail(401)
    handlers['POST /auth/refresh'] = () => ok(pair('new', 'r2'))
    await expect(http.get('/keys')).rejects.toMatchObject({ status: 401 })
    expect(count('GET /keys')).toBe(2)
    expect(count('POST /auth/refresh')).toBe(1)
    expect(hooks.recoverUpstreamSession).not.toHaveBeenCalled()
  })

  it('keeps the session when refresh fails with a 5xx', async () => {
    handlers['GET /keys'] = () => fail(401)
    handlers['POST /auth/refresh'] = () => fail(503)
    await expect(http.get('/keys')).rejects.toMatchObject({ code: 'TOKEN_REFRESH_UNAVAILABLE', status: 503 })
    expect(storage.getRefreshToken()).toBe('r1')
    expect(hooks.recoverUpstreamSession).not.toHaveBeenCalled()
    expect(hooks.onUpstreamSessionLost).not.toHaveBeenCalled()
  })

  it('keeps the session when refresh is rate limited (429)', async () => {
    handlers['GET /keys'] = () => fail(401)
    handlers['POST /auth/refresh'] = () => fail(429)
    await expect(http.get('/keys')).rejects.toMatchObject({ code: 'TOKEN_REFRESH_UNAVAILABLE' })
    expect(storage.getAuthToken()).toBe('old')
  })

  it('refresh 4xx: silently re-selects the team and retries the request', async () => {
    setHttpHooks({ ...hooks, getEpoch, recoverUpstreamSession: () => useSessionStore().recoverUpstreamSession() })
    handlers['GET /keys'] = (c) => (bearer(c) === 'Bearer fresh' ? ok({ ok: true }) : fail(401))
    handlers['POST /auth/refresh'] = () => fail(401)
    handlers['POST /gatex/auth/select-team'] = (c) => {
      expect(JSON.parse(c.data)).toEqual({ member_id: 9 })
      return ok(selectTeamResp({ access: 'fresh', refresh: 'r9', nativeUserId: 5 }))
    }
    handlers['GET /auth/me'] = (c) => (expect(bearer(c)).toBe('Bearer fresh'), ok({ id: 5, role: 'user', run_mode: 'standard' }))
    handlers['GET /gatex/team/context'] = (c) => (expect(bearer(c)).toBe('Bearer fresh'), ok(teamContext({ nativeUserId: 5 })))
    const res = await http.get('/keys')
    expect(res.data).toEqual({ ok: true })
    expect(count('POST /gatex/auth/select-team')).toBe(1)
    expect(storage.getAuthToken()).toBe('fresh')
    expect(storage.getRefreshToken()).toBe('r9')
    expect(storage.getUpstreamUser()).toEqual({ id: 5, role: 'user' })
    expect(hooks.onUpstreamSessionLost).not.toHaveBeenCalled()
  })

  it('refresh 4xx and silent re-select fails: clears upstream keys and falls back to /select-team', async () => {
    setHttpHooks({ ...hooks, getEpoch, recoverUpstreamSession: () => useSessionStore().recoverUpstreamSession() })
    handlers['GET /keys'] = () => fail(401)
    handlers['POST /auth/refresh'] = () => fail(400)
    handlers['POST /gatex/auth/select-team'] = () => fail(409, { reason: 'GATEX_BACKEND_MODE' })
    await expect(http.get('/keys')).rejects.toMatchObject({ code: 'TOKEN_REFRESH_FAILED' })
    expect(count('POST /gatex/auth/select-team')).toBe(1)
    expect(hooks.onUpstreamSessionLost).toHaveBeenCalledTimes(1)
    expect(storage.getAuthToken()).toBeNull()
    expect(storage.getRefreshToken()).toBeNull()
    expect(storage.getGatexSessionToken()).toBe('gxs_1')
  })

  it('401 from /gatex/auth/* invalidates the GateX session without refreshing', async () => {
    handlers['GET /gatex/auth/memberships'] = () => fail(401, { reason: 'GATEX_SESSION_INVALID' })
    await expect(http.get('/gatex/auth/memberships')).rejects.toMatchObject({ status: 401 })
    expect(hooks.onGatexSessionInvalid).toHaveBeenCalledTimes(1)
    expect(count('POST /auth/refresh')).toBe(0)
  })

  it('does not invalidate the session for a failed login or a TOTP prompt', async () => {
    handlers['POST /gatex/auth/login'] = () => fail(401, { reason: 'INVALID_CREDENTIALS' })
    handlers['POST /gatex/auth/select-team'] = () => fail(400, { reason: 'TOTP_REQUIRED' })
    await expect(http.post('/gatex/auth/login', {})).rejects.toMatchObject({ reason: 'INVALID_CREDENTIALS' })
    await expect(http.post('/gatex/auth/select-team', {})).rejects.toMatchObject({ status: 400, reason: 'TOTP_REQUIRED' })
    expect(hooks.onGatexSessionInvalid).not.toHaveBeenCalled()
  })

  it('anonymous 401 (no tokens at all) goes straight to the upstream-lost handler without refreshing', async () => {
    localStorage.clear()
    handlers['GET /keys'] = () => fail(401)
    await expect(http.get('/keys')).rejects.toMatchObject({ code: 'TOKEN_REFRESH_FAILED' })
    expect(count('POST /auth/refresh')).toBe(0)
    expect(hooks.onUpstreamSessionLost).toHaveBeenCalledTimes(1)
  })
  it('a stale GateX 401 cannot invalidate the replacement instance', async () => {
    const replacementInvalid = vi.fn()
    handlers['GET /gatex/auth/memberships'] = () => {
      setHttpHooks({ ...hooks, getEpoch: () => epoch + 1, onGatexSessionInvalid: replacementInvalid })
      return fail(401, { reason: 'GATEX_SESSION_INVALID' })
    }
    await expect(http.get('/gatex/auth/memberships')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
    expect(replacementInvalid).not.toHaveBeenCalled()
    expect(hooks.onGatexSessionInvalid).not.toHaveBeenCalled()
  })

  it('a stale 423 cannot trigger the replacement compliance hook', async () => {
    const replacementCompliance = vi.fn()
    handlers['GET /platform/users'] = () => {
      setHttpHooks({ ...hooks, getEpoch: () => epoch + 1, onComplianceRequired: replacementCompliance })
      return fail(423, { code: COMPLIANCE_REQUIRED })
    }
    await expect(http.get('/platform/users')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
    expect(replacementCompliance).not.toHaveBeenCalled()
  })
})

describe('concurrent 401s share one recovery', () => {
  const selectTeamOk = () =>
    ok(selectTeamResp({ access: 'fresh', refresh: 'r9', nativeUserId: 5 }))

  beforeEach(() => {
    setHttpHooks({ ...hooks, getEpoch, recoverUpstreamSession: () => useSessionStore().recoverUpstreamSession() })
    handlers['GET /keys'] = (c) => (bearer(c) === 'Bearer fresh' ? ok({ ok: true }) : fail(401))
    handlers['POST /auth/refresh'] = () => fail(401)
    handlers['POST /gatex/auth/select-team'] = selectTeamOk
    handlers['GET /auth/me'] = () => ok({ id: 5, role: 'user' })
    handlers['GET /gatex/team/context'] = () => ok(teamContext({ nativeUserId: 5 }))
  })

  it('N parallel 401s: one refresh, one select-team, N successes', async () => {
    const results = await Promise.allSettled([http.get('/keys'), http.get('/keys'), http.get('/keys'), http.get('/keys')])
    expect(results.map((r) => r.status)).toEqual(['fulfilled', 'fulfilled', 'fulfilled', 'fulfilled'])
    expect(count('POST /auth/refresh')).toBe(1)
    expect(count('POST /gatex/auth/select-team')).toBe(1)
    expect(hooks.onUpstreamSessionLost).not.toHaveBeenCalled()
  })

  it('a request of an older epoch (team switched meanwhile) is rejected and never retried', async () => {
    handlers['GET /slow'] = () => {
      // The user switches team while this request is in flight.
      storage.writeMember(currentMember({ member_id: 10, role: 'team_member', team: { id: 2, code: 'd', name: 'm', path: '/1/2/' }, native_user_id: 6 }))
      storage.writeUpstreamSession({ access_token: 'teamB', refresh_token: 'rB', expires_in: 3600 }, { id: 6, role: 'user' })
      useSessionStore().resync()
      return fail(401)
    }
    await expect(http.get('/slow')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
    expect(count('GET /slow')).toBe(1)
    expect(count('POST /auth/refresh')).toBe(0)
    expect(count('POST /gatex/auth/select-team')).toBe(0)
    expect(storage.getAuthToken()).toBe('teamB')
  })

  it('requests started before logout trigger no recovery afterwards', async () => {
    handlers['GET /slow'] = () => {
      useSessionStore().clearLocal()
      return fail(401)
    }
    await expect(http.get('/slow')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
    expect(count('POST /auth/refresh')).toBe(0)
    expect(count('POST /gatex/auth/select-team')).toBe(0)
    expect(hooks.onUpstreamSessionLost).not.toHaveBeenCalled()
    expect(localStorage.length).toBe(0)
  })

  it('a logout during the silent re-select discards its result', async () => {
    handlers['POST /gatex/auth/select-team'] = () => {
      useSessionStore().clearLocal()
      return selectTeamOk()
    }
    await expect(http.get('/keys')).rejects.toBeTruthy()
    expect(storage.getAuthToken()).toBeNull()
    expect(storage.readGatexSession()).toBeNull()
  })
})

describe('request routing and responses', () => {
  it('matches /gatex/auth/ on the URL path only, not in the query', async () => {
    const seen: Record<string, string> = {}
    handlers['GET /keys'] = (c) => (seen.keys = bearer(c), ok({}))
    handlers['GET /gatex/auth/me'] = (c) => (seen.me = bearer(c), ok({}))
    await http.get('/keys', { params: { next: '/gatex/auth/me' } })
    await http.get('/keys?next=/gatex/auth/me#/gatex/auth/')
    await http.get('/api/v1/gatex/auth/me')
    expect(seen).toEqual({ keys: 'Bearer old', me: 'Bearer gxs_1' })
  })

  it('a 401 on a non-auth URL carrying the auth prefix in its query does not invalidate the GateX session', async () => {
    handlers['GET /keys'] = () => fail(401)
    handlers['POST /auth/refresh'] = () => fail(503)
    await expect(http.get('/keys?x=/gatex/auth/y')).rejects.toBeTruthy()
    expect(hooks.onGatexSessionInvalid).not.toHaveBeenCalled()
  })

  it('rejects a 200 response with a non-JSON body', async () => {
    handlers['GET /page'] = () => ({ status: 200, data: '<html>spa fallback</html>' })
    await expect(http.get('/page')).rejects.toMatchObject({ code: 'INVALID_RESPONSE', status: 200 })
  })

  it('TOTP_INVALID with HTTP 401 does not invalidate the session either', async () => {
    handlers['POST /gatex/auth/select-team'] = () => fail(401, { reason: 'TOTP_INVALID' })
    await expect(http.post('/gatex/auth/select-team', {})).rejects.toMatchObject({ reason: 'TOTP_INVALID' })
    expect(hooks.onGatexSessionInvalid).not.toHaveBeenCalled()
  })

  it('uses translated fallbacks when the backend sends no message', async () => {
    handlers['GET /a'] = () => ({ status: 500, data: { code: 500 } })
    await expect(http.get('/a')).rejects.toMatchObject({ message: '请求失败' })
  })
})

/** Bodies copied from the Go code paths named in each test. */
describe('backend error contract', () => {
  it('GateX error (httpapi/errors.go fail): numeric code + reason', async () => {
    handlers['GET /gatex/team/teams'] = () => ({ status: 403, data: { code: 403, message: 'team administrator required', reason: 'GATEX_NOT_TEAM_ADMIN' } })
    await expect(http.get('/gatex/team/teams')).rejects.toMatchObject({
      status: 403, code: 403, reason: 'GATEX_NOT_TEAM_ADMIN', message: 'team administrator required'
    })
  })

  it('upstream middleware error (middleware.go AbortWithError): string code, no reason', async () => {
    handlers['GET /keys'] = () => ({ status: 401, data: { code: 'TOKEN_EXPIRED', message: 'Token has expired' } })
    handlers['POST /auth/refresh'] = () => ({ status: 401, data: { code: 401, message: 'invalid refresh token', reason: 'REFRESH_TOKEN_INVALID' } })
    await expect(http.get('/keys', { skipAuthHandling: true })).rejects.toEqual({
      status: 401, code: 'TOKEN_EXPIRED', reason: undefined, message: 'Token has expired', metadata: undefined, data: undefined, retry_after_seconds: undefined, retryable: undefined
    })
  })

  it('upstream handler error without a reason: an empty reason is not reported', async () => {
    handlers['POST /keys'] = () => ({ status: 400, data: { code: 400, message: 'Invalid request: name', reason: '' } })
    const err = await http.post('/keys', {}).catch((e) => e)
    expect(err).toMatchObject({ status: 400, code: 400, message: 'Invalid request: name' })
    expect(err.reason).toBeUndefined()
  })

  it('202 GATEX_PROJECTION_PENDING is a success with data and a warning', async () => {
    handlers['PATCH /gatex/team/teams/7'] = () => ({
      status: 202,
      data: { code: 0, message: 'the change is recorded and will converge', reason: 'GATEX_PROJECTION_PENDING', data: { id: 7, status: 'disabled' } }
    })
    const res = await http.patch('/gatex/team/teams/7', { status: 'disabled' })
    expect(res.status).toBe(202)
    expect(res.data).toEqual({ id: 7, status: 'disabled' })
    expect(res.warning).toEqual({ reason: 'GATEX_PROJECTION_PENDING', message: 'the change is recorded and will converge' })
  })

  it('a plain success carries no warning', async () => {
    handlers['GET /a'] = () => ok({ v: 1 })
    expect((await http.get('/a')).warning).toBeUndefined()
  })

  it('503 GATEX_UNAVAILABLE (Gate) is reported and not retried', async () => {
    handlers['GET /gatex/auth/me'] = () => ({ status: 503, data: { code: 503, message: 'the team system is not available', reason: 'GATEX_UNAVAILABLE' } })
    await expect(http.get('/gatex/auth/me')).rejects.toMatchObject({ status: 503, reason: 'GATEX_UNAVAILABLE' })
    expect(count('GET /gatex/auth/me')).toBe(1)
    expect(hooks.onGatexSessionInvalid).not.toHaveBeenCalled()
  })

  describe('503 GATEX_RETRY (Retry-After: 1)', () => {
    const retry = (): Reply => ({ status: 503, headers: { 'retry-after': '1' }, data: { code: 503, message: 'concurrent update, please retry', reason: 'GATEX_RETRY' } })
    beforeEach(() => vi.useFakeTimers())
    afterEach(() => vi.useRealTimers())

    const idem = { headers: { 'Idempotency-Key': 'k-1' } }

    it.each(['get', 'head'] as const)('%s is replayed once after Retry-After and then succeeds', async (method) => {
      let n = 0
      const key = `${method.toUpperCase()} /gatex/team/teams`
      handlers[key] = () => (++n === 1 ? retry() : ok([{ id: 3 }]))
      const pending = http[method]('/gatex/team/teams')
      await vi.advanceTimersByTimeAsync(900)
      expect(count(key)).toBe(1)
      await vi.advanceTimersByTimeAsync(200)
      expect((await pending).data).toEqual([{ id: 3 }])
      expect(count(key)).toBe(2)
    })

    it('a mutation with an Idempotency-Key is replayed once, with the same key', async () => {
      const keys: string[] = []
      handlers['POST /gatex/team/members/4/balance'] = (c) => (keys.push(String(c.headers['Idempotency-Key'])), keys.length === 1 ? retry() : ok({ id: 9 }))
      const pending = http.post('/gatex/team/members/4/balance', { amount: 1 }, idem)
      await vi.advanceTimersByTimeAsync(1100)
      expect((await pending).data).toEqual({ id: 9 })
      expect(keys).toEqual(['k-1', 'k-1'])
    })

    it.each(['post', 'put', 'patch', 'delete'] as const)('%s without an Idempotency-Key is NOT replayed: the error is retryable', async (method) => {
      const key = `${method.toUpperCase()} /gatex/team/teams/7`
      handlers[key] = retry
      const pending = (method === 'delete' ? http.delete('/gatex/team/teams/7') : http[method]('/gatex/team/teams/7', {})).catch((e) => e)
      await vi.advanceTimersByTimeAsync(5000)
      const err = await pending
      expect(err).toMatchObject({ status: 503, reason: 'GATEX_RETRY', retry_after_seconds: 1, retryable: true })
      expect(errorMessage(err)).toBe('有其他操作同时在修改，本次未生效，请重试')
      expect(count(key)).toBe(1)
    })

    it('an empty Idempotency-Key does not make a mutation replayable', async () => {
      handlers['POST /gatex/team/teams'] = retry
      const pending = http.post('/gatex/team/teams', {}, { headers: { 'Idempotency-Key': ' ' } }).catch((e) => e)
      await vi.advanceTimersByTimeAsync(5000)
      expect(await pending).toMatchObject({ reason: 'GATEX_RETRY', retryable: true })
      expect(count('POST /gatex/team/teams')).toBe(1)
    })

    it('a second conflict is reported as retryable with retry_after_seconds', async () => {
      handlers['GET /gatex/team/teams'] = retry
      const pending = http.get('/gatex/team/teams').catch((e) => e)
      await vi.advanceTimersByTimeAsync(1100)
      expect(await pending).toMatchObject({ status: 503, reason: 'GATEX_RETRY', retry_after_seconds: 1, retryable: true })
      expect(count('GET /gatex/team/teams')).toBe(2)
    })

    it('is not replayed when the identity changed while waiting', async () => {
      handlers['GET /gatex/team/teams'] = retry
      const pending = http.get('/gatex/team/teams').catch((e) => e)
      await vi.advanceTimersByTimeAsync(10)
      epoch++
      await vi.advanceTimersByTimeAsync(1100)
      expect(await pending).toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(count('GET /gatex/team/teams')).toBe(1)
    })

    it('other 503s are not marked retryable', async () => {
      handlers['GET /gatex/auth/me'] = () => ({ status: 503, data: { code: 503, message: 'x', reason: 'GATEX_UNAVAILABLE' } })
      const err = await http.get('/gatex/auth/me').catch((e) => e)
      expect(err.retryable).toBeUndefined()
    })
  })

  it('429 with a reason (GateX): reason and status are kept', async () => {
    handlers['POST /gatex/auth/login'] = () => ({ status: 429, data: { code: 429, message: 'too many attempts, please try again later', reason: 'GATEX_TOO_MANY_ATTEMPTS' } })
    const err = await http.post('/gatex/auth/login', {}).catch((e) => e)
    expect(err).toMatchObject({ status: 429, code: 429, reason: 'GATEX_TOO_MANY_ATTEMPTS' })
    expect(errorKey(err)).toBe('GATEX_TOO_MANY_ATTEMPTS')
    expect(errorMessage(err)).toBe('尝试次数过多，请稍后再试')
  })

  it('409 GATEX_MODEL_ACCESS_CONFLICT names the code or alias and the other name', () => {
    const named = { status: 409, reason: 'GATEX_MODEL_ACCESS_CONFLICT', data: { name: 'pub-model-thinking', conflict_code: 'pub-model' } }
    expect(errorMessage(named)).toBe('编码或映射名「pub-model-thinking」与已发布的「pub-model」互为变体，白名单无法区分')
    expect(errorMessage({ status: 409, reason: 'GATEX_MODEL_ACCESS_CONFLICT' })).toBe('这个模型的编码或映射名与另一个已发布模型的名称互为变体，白名单无法区分')
  })

  it('an alias error names the alias, without "X 已被 X 使用" when the other name is spelled the same or unknown', () => {
    const taken = (w?: string) => ({ status: 409, reason: 'GATEX_ALIAS_CONFLICT', data: { reason: 'taken', alias: 'Glm-X', ...(w ? { conflict_with: w } : {}) } })
    expect(aliasErrorMessage(taken('glm-x'))).toBe('「Glm-X」已被「glm-x」使用')
    expect(aliasErrorMessage(taken('Glm-X'))).toBe('「Glm-X」已被其他模型或映射使用')
    expect(aliasErrorMessage(taken())).toBe('「Glm-X」已被其他模型或映射使用')
    expect(aliasErrorMessage({ status: 400, reason: 'GATEX_ALIAS_INVALID', data: { reason: 'gemini_slash', alias: 'a/b' } })).toBe('Gemini 平台的映射名称不能含 /：「a/b」')
    expect(aliasErrorMessage({ status: 400, reason: 'GATEX_ALIAS_INVALID', data: { reason: 'unknown_reason', alias: 'a' } })).toBeNull()
    expect(aliasErrorMessage({ status: 409, reason: 'GATEX_MODEL_CODE_TAKEN', data: { reason: 'taken' } })).toBeNull()
  })

  it('429 from the login route limiter (rate_limiter.go abortRateLimit): no code, no reason, Retry-After', async () => {
    handlers['POST /gatex/auth/login'] = () => ({
      status: 429, headers: { 'retry-after': '42' }, data: { error: 'rate limit exceeded', message: 'Too many requests, please try again later' }
    })
    const err = await http.post('/gatex/auth/login', {}).catch((e) => e)
    expect(err).toMatchObject({ status: 429, message: 'Too many requests, please try again later', retry_after_seconds: 42 })
    expect(err.code).toBeUndefined()
    expect(err.reason).toBeUndefined()
    expect(errorKey(err)).toBe('RATE_LIMITED')
    expect(errorMessage(err)).toBe('请求过于频繁，请 42 秒后再试')
  })

  it('429 from the panel limiter (panel_rate_limit.go): string code RATE_LIMITED', async () => {
    handlers['GET /usage/dashboard/stats'] = () => ({ status: 429, headers: { 'retry-after': '60' }, data: { code: 'RATE_LIMITED', message: 'Too many requests, please slow down and try again later' } })
    const err = await http.get('/usage/dashboard/stats').catch((e) => e)
    expect(err).toMatchObject({ status: 429, code: 'RATE_LIMITED', retry_after_seconds: 60 })
    expect(errorKey(err)).toBe('RATE_LIMITED')
  })

  it('403 GATEX_CHALLENGE_REQUIRED carries the provider in data and metadata', async () => {
    const meta = { challenge_required: 'true', provider: 'turnstile', site_key: '0x4AAA' }
    handlers['POST /gatex/auth/login'] = () => ({
      status: 403,
      data: { code: 403, message: 'verification challenge required', reason: 'GATEX_CHALLENGE_REQUIRED', metadata: meta, data: { ...meta, challenge_required: true } }
    })
    await expect(http.post('/gatex/auth/login', {})).rejects.toMatchObject({
      status: 403, reason: 'GATEX_CHALLENGE_REQUIRED', metadata: meta, data: { provider: 'turnstile', site_key: '0x4AAA', challenge_required: true }
    })
    expect(hooks.onGatexSessionInvalid).not.toHaveBeenCalled()
  })

  it('unknown codes fall back to the server message', () => {
    expect(errorMessage({ status: 409, code: 409, reason: 'GATEX_SOMETHING_NEW', message: 'something new' })).toBe('something new')
    expect(errorMessage({ status: 500 }, '保存失败')).toBe('保存失败')
    expect(errorMessage(undefined)).toBe('请求失败')
  })

  describe('server clock synchronisation', () => {
    it('syncs from X-Server-Time on success and error responses, and falls back to HTTP Date', async () => {
      const nowSpy = vi.spyOn(Date, 'now').mockReturnValue(1_797_252_000_000)
      try {
        expect(hasServerClock()).toBe(false)
        handlers['GET /gatex/team/context'] = () => ({
          status: 200,
          headers: { 'x-server-time': String(1_797_252_061_000) },
          data: { code: 0, message: 'success', data: {} }
        })
        await http.get('/gatex/team/context')
        expect(hasServerClock()).toBe(true)
        expect(serverClockOffsetMs()).toBe(61_000)

        handlers['GET /gatex/auth/me'] = () => ({
          status: 500,
          headers: { 'X-Server-Time': String(1_797_252_015_000) },
          data: { code: 500, message: 'boom' }
        })
        await http.get('/gatex/auth/me').catch(() => undefined)
        expect(serverClockOffsetMs()).toBe(15_000)

        resetServerClock()
        const dateHeader = new Date(1_797_252_060_000).toUTCString()
        handlers['GET /gatex/team/context'] = () => ({
          status: 200,
          headers: { date: dateHeader },
          data: { code: 0, message: 'success', data: {} }
        })
        await http.get('/gatex/team/context')
        expect(hasServerClock()).toBe(true)
        expect(serverClockOffsetMs()).toBe(61_000)
      } finally {
        nowSpy.mockRestore()
      }
    })
  })
})
