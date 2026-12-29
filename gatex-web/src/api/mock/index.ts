/**
 * In-memory backend for vitest and for `pnpm dev` with `VITE_GATEX_MOCK=1` (never part of a production
 * build: main.ts imports it behind the compile-time `__GATEX_MOCK__` flag). Stateless tokens so a page
 * reload keeps working. Shapes, reasons and status codes mirror backend/internal/gatex/httpapi
 * (handlers_auth.go, handlers_team.go, errors.go) and the upstream middleware.
 */
import axios, { AxiosError, CanceledError, type AxiosAdapter, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import { http } from '../http'
import { resetServerClock } from '@/utils/serverClock'
import type { SubscriptionItem } from '../billing'
import type { CaptchaChallenge, Membership } from '../types'
import { MOCK_TOTP_CODE, people, teams, type SeedMember, type SeedPerson } from './seed'
import { accountsRoutes, mockAccountTestFetch, resetAccountsData, type AccountsCtx } from './accountsData'
import { adminRoutes, resetAdminData } from './adminData'
import { auditRoutes, resetAuditData } from './auditData'
import { callTraceRoutes, resetCallTraceData } from './callTraceData'
import { canonicalizeRoutes, resetCanonicalizeData } from './canonicalizeData'
import { catalogRoutes, resetCatalogData } from './catalogData'
import { dashboardRoutes } from './dashboardData'
import { setMockLiveScene, setMockProviderErrors } from './providersData'
import { setMockServerTimezone } from './zone'

export { setMockServerTimezone }
import { MockText, platformRoutes, resetPlatformData } from './platformData'
import { modelGrantRoutes, resetModelGrantsData } from './modelGrantsData'
import { providerOnboardRoutes, resetProviderOnboardData } from './providerOnboardData'
import { rateRoutes, resetRateData } from './rateData'
import { limitsGovernanceRoutes, resetLimitsGovernanceData } from './limitsGovernanceData'
import { jobsRoutes, resetJobsData } from './jobsData'
import { qosRoutes, resetQoSData } from './qosData'
import { resetRoutingData, routingRoutes } from './routingData'
import { resetRoutingPoliciesData, routingPoliciesRoutes } from './routingPoliciesData'
import { balanceOf, frozenOfMember, MockReply, rankDirectory, resetTeamData, teamRoutes } from './teamData'
import { mockActiveSubscriptionsOf, resetSubscriptionData, subscriptionRoutes } from './subscriptionData'
import { mockRequestLogCaps, resetTeamUsageData, teamUsageRoutes } from './teamUsageData'
import { mockHigressImportEnabled, setMockHigressImport } from './higressData'
import { resetUsageRecords, usageRecordsRoutes } from './usageRecordsData'
import { resetUserData, userRoutes } from './userData'

const ACCESS_TTL_S = Number(import.meta.env.VITE_GATEX_MOCK_TTL) || 1800
const SESSION_TTL_MS = 12 * 3600 * 1000

/**
 * How an error is put on the wire:
 * - `envelope`: handler errors, GateX and upstream alike (pkg/response/response.go): numeric `code`
 *   (= HTTP status) + `reason` (omitted when empty) [+ metadata, data];
 * - `middleware`: upstream JWT middleware / panel limiter (server/middleware/middleware.go:78): the
 *   machine code is the STRING `code`, there is no `reason`;
 * - `limiter`: the login route limiter (internal/middleware/rate_limiter.go:196): `{error, message}`.
 */
type ErrorShape = 'envelope' | 'middleware' | 'limiter'

interface ErrorExtra {
  shape?: ErrorShape
  metadata?: Record<string, string>
  data?: unknown
  headers?: Record<string, string>
}

class MockHttpError extends Error {
  constructor(
    readonly status: number,
    readonly reason: string,
    message: string,
    readonly extra: ErrorExtra = {}
  ) {
    super(message)
  }

  body(): Record<string, unknown> {
    if (this.extra.shape === 'middleware') return { code: this.reason, message: this.message }
    if (this.extra.shape === 'limiter') return { error: 'rate limit exceeded', message: this.message }
    const body: Record<string, unknown> = { code: this.status, message: this.message }
    if (this.reason) body.reason = this.reason
    if (this.extra.metadata) body.metadata = this.extra.metadata
    if (this.extra.data !== undefined) body.data = this.extra.data
    return body
  }
}

const sessionInvalid = () => new MockHttpError(401, 'GATEX_SESSION_INVALID', 'session is invalid or expired')
const jwtError = (code: string, message: string) => new MockHttpError(401, code, message, { shape: 'middleware' })

/** The proof the mock CAPTCHA verifier accepts. */
export const MOCK_CAPTCHA_PROOF = 'mock-captcha-ok'
/** Failed logins of one email after which a proof is demanded (authsvc default: 50). */
export const MOCK_CHALLENGE_AFTER = 2

/** Configured CAPTCHA provider (null = none: the threshold is then a lockout). */
let captcha: CaptchaChallenge | null = null
const loginFailures = new Map<string, number>()

/** Active subscriptions by member id (bob, member 4, has one; everybody else none). */
type MockSubscription = SubscriptionItem
const seedSubscriptions = (): Map<number, MockSubscription[]> =>
  new Map([[4, [{ id: 1, group_id: 1, group_name: 'Claude 标准', status: 'active', daily_used_usd: 1.25, daily_limit_usd: 10, monthly_used_usd: 18.5, monthly_limit_usd: 100, expires_at: new Date(Date.now() + 20 * 86400000).toISOString() }]]])
let subscriptions = seedSubscriptions()
const subscriptionsOf = (memberId: number): MockSubscription[] => subscriptions.get(memberId) ?? []
/** Test hook: replace a member's active subscriptions. */
export function setMockSubscriptions(memberId: number, items: MockSubscription[]): void {
  subscriptions.set(memberId, items)
}

/** `?mock=backend-mode` on the page URL (read once at install) or VITE_GATEX_MOCK_BACKEND_MODE=1. */
let backendMode = import.meta.env.VITE_GATEX_MOCK_BACKEND_MODE === '1'

const seedState = () => new Map(people.map((p) => [p.id, { password: p.password, mustChange: p.must_change_password, name: p.display_name }]))
const state = seedState()

function person(id: number): SeedPerson {
  const p = people.find((x) => x.id === id)
  if (!p) throw sessionInvalid()
  return p
}

const nativeId = (m: SeedMember): number => 1000 + m.member_id

function toMembership(m: SeedMember): Membership {
  return { member_id: m.member_id, role: m.role, status: 'active', native_user_id: nativeId(m), team: teams[m.team_id] }
}

const selectedMember = (m: SeedMember) => ({ id: m.member_id, role: m.role, status: 'active', native_user_id: nativeId(m) })

function gatexUser(p: SeedPerson) {
  const s = state.get(p.id)!
  return { id: p.id, email: p.email, display_name: s.name, must_change_password: s.mustChange, last_login_at: new Date().toISOString() }
}

function nativeUser(p: SeedPerson, m: SeedMember) {
  return {
    id: nativeId(m),
    email: p.upstream_role === 'admin' ? p.email : `${teams[m.team_id].code}-${p.email}`,
    username: s(p).name,
    role: p.upstream_role,
    status: 'active'
  }
}

const s = (p: SeedPerson) => state.get(p.id)!

function bearer(config: InternalAxiosRequestConfig): string {
  const h = config.headers.Authorization
  return typeof h === 'string' && h.startsWith('Bearer ') ? h.slice(7) : ''
}

function gxsPerson(config: InternalAxiosRequestConfig): SeedPerson {
  const m = /^gxs_mock_(\d+)$/.exec(bearer(config))
  if (!m) throw sessionInvalid()
  return person(Number(m[1]))
}

function memberOf(p: SeedPerson, memberId: number): SeedMember {
  const m = p.members.find((x) => x.member_id === memberId)
  if (!m) throw new MockHttpError(404, 'GATEX_MEMBER_NOT_FOUND', 'membership not found')
  return m
}

function accessMember(config: InternalAxiosRequestConfig): { p: SeedPerson; m: SeedMember } {
  const t = /^mockat\.(\d+)\.(\d+)\.(\d+)$/.exec(bearer(config))
  if (!t) throw jwtError(bearer(config) ? 'INVALID_TOKEN' : 'UNAUTHORIZED', bearer(config) ? 'Invalid token' : 'Authorization header is required')
  if (Number(t[3]) <= Date.now()) throw jwtError('TOKEN_EXPIRED', 'Token has expired')
  const native = Number(t[1])
  const p = people.find((x) => x.members.some((m) => nativeId(m) === native))
  const m = p?.members.find((x) => x.member_id === Number(t[2]))
  if (!p || !m) throw jwtError('USER_NOT_FOUND', 'User not found')
  return { p, m }
}

function mintPair(member: SeedMember) {
  const nonce = Math.random().toString(36).slice(2, 10)
  return {
    access_token: `mockat.${1000 + member.member_id}.${member.member_id}.${Date.now() + ACCESS_TTL_S * 1000}`,
    refresh_token: `mockrt.${1000 + member.member_id}.${member.member_id}.${nonce}`,
    expires_in: ACCESS_TTL_S,
    token_type: 'Bearer'
  }
}

type Handler = (config: InternalAxiosRequestConfig, body: any) => unknown

/**
 * The arithmetic login captcha (handlers_auth.go: login-options, captcha, and captcha_id / captcha_answer on login).
 * `login-options` reports the `math` provider (always required) unless another provider is configured
 * (`setMockCaptcha`) or the math one is switched off. The question is one fixed picture; its answer is fixed and
 * a test can set it (the dev preview's answer is 7). Enforcement on login is ON by default; the shared vitest setup
 * switches it off (the many helpers that sign in directly send no question) and a login test switches it on.
 */
const MOCK_CAPTCHA_IMAGE = `data:image/svg+xml;utf8,${encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="260" height="64" viewBox="0 0 260 64"><rect width="260" height="64" fill="#fff"/><text x="130" y="42" font-size="28" text-anchor="middle" fill="#2d72d2" font-family="monospace">3 + 4 = ?</text></svg>')}`
export const MOCK_CAPTCHA_EXPIRES_IN = 120
export const MOCK_CAPTCHA_DEFAULT_ANSWER = '7'
interface MockQuestion {
  expired: boolean
}
let mathOn = true
let mathEnforcedDefault = true
let mathEnforced = true
let mathAnswer = MOCK_CAPTCHA_DEFAULT_ANSWER
let mathIssued = new Map<string, MockQuestion>()
let mathSeq = 0
let mathRateLimited = 0
let mathUnavailable = false
let mathExpiresIn = MOCK_CAPTCHA_EXPIRES_IN
/** The seconds a question is valid for (a test makes it short to see the out-of-time hint). */
export function setMockCaptchaExpiresIn(seconds: number): void {
  mathExpiresIn = seconds
}
/** Switch the math captcha on (the default) or off (`login-options` then reports `none`). */
export function setMockMathCaptcha(on: boolean): void {
  mathOn = on
}
/** Make a login check the question (missing / wrong / expired / used are 400 GATEX_CAPTCHA_*). */
export function setMockCaptchaEnforced(on: boolean): void {
  mathEnforced = on
}
/**
 * What enforcement goes back to on every `resetMockState`. It is on (the dev preview checks the answer, as the real
 * service does); the shared vitest setup turns it off so the tests' direct sign-in helpers need no question.
 */
export function setMockCaptchaEnforcedDefault(on: boolean): void {
  mathEnforcedDefault = on
  mathEnforced = on
}
/** The answer the mock accepts. */
export function setMockCaptchaAnswer(answer: string): void {
  mathAnswer = answer
}
/** The next `n` requests for a question are 429 GATEX_CAPTCHA_RATE_LIMITED with Retry-After 7. */
export function setMockCaptchaRateLimited(n: number): void {
  mathRateLimited = n
}
/** Requests for a question answer 503 GATEX_CAPTCHA_UNAVAILABLE. */
export function setMockCaptchaUnavailable(on: boolean): void {
  mathUnavailable = on
}
/** Every question issued so far is out of time. */
export function expireMockCaptchas(): void {
  for (const q of mathIssued.values()) q.expired = true
}
/** How many questions were asked of the mock (a refresh is one more). */
export const mockCaptchasIssued = (): number => mathSeq

const accountsCtx: AccountsCtx = {
  platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
  fail: (status, reason, message, data) => {
    throw new MockHttpError(status, reason, message, data === undefined ? {} : { data })
  }
}

const catalogHandlers = catalogRoutes(accountsCtx)

const providerHandlers = providerOnboardRoutes({
  ...accountsCtx,
  reply: (status, data) => new MockReply(status, { code: 0, message: 'success', data }),
  createDraft: (config, body) => {
    try {
      const r = catalogHandlers['POST /gatex/admin/catalog/models'](config, body) as MockReply
      return { model_id: Number((r.body.data as { id: number }).id) }
    } catch (e) {
      if (e instanceof MockHttpError) return { reason: e.reason, message: e.message }
      throw e
    }
  }
})

const routes: Record<string, Handler> = {
  'GET /gatex/auth/login-options': () => {
    if (captcha) return { captcha: { provider: captcha.provider, required: false, ...(captcha.site_key ? { site_key: captcha.site_key } : {}), ...(captcha.region ? { extra: { region: captcha.region } } : {}) } }
    return mathOn ? { captcha: { provider: 'math', required: true, expire_seconds: MOCK_CAPTCHA_EXPIRES_IN } } : { captcha: { provider: 'none', required: false } }
  },
  'POST /gatex/auth/captcha': () => {
    if (!mathOn || captcha) throw new MockHttpError(404, 'GATEX_CAPTCHA_DISABLED', 'captcha is not enabled')
    if (mathUnavailable) throw new MockHttpError(503, 'GATEX_CAPTCHA_UNAVAILABLE', 'captcha store unavailable')
    if (mathRateLimited > 0) {
      mathRateLimited--
      throw new MockHttpError(429, 'GATEX_CAPTCHA_RATE_LIMITED', 'too many captcha requests', { headers: { 'Retry-After': '7' } })
    }
    const id = `mockcaptcha-${++mathSeq}`
    mathIssued.set(id, { expired: false })
    return new MockReply(201, { code: 0, message: 'success', data: { captcha_id: id, image: MOCK_CAPTCHA_IMAGE, expires_in: mathExpiresIn } })
  },
  'POST /gatex/auth/login': (_c, body) => {
    const email = String(body?.email ?? '').trim().toLowerCase()
    if (mathEnforced && mathOn && !captcha) {
      const id = String(body?.captcha_id ?? '')
      const answer = String(body?.captcha_answer ?? '').trim()
      if (!id || !answer) throw new MockHttpError(400, 'GATEX_CAPTCHA_REQUIRED', 'captcha is required', { metadata: { type: 'captcha_required' } })
      // A question is used up by the attempt that names it, whatever comes of the rest of the login.
      const q = mathIssued.get(id)
      mathIssued.delete(id)
      if (!q || q.expired || answer !== mathAnswer) throw new MockHttpError(400, 'GATEX_CAPTCHA_INVALID', 'captcha is invalid or expired', { metadata: { type: 'invalid_captcha' } })
    }
    // handlers_auth.go login: a supplied proof is verified first (upstream's verifier and reasons).
    const proofs = [body?.turnstile_token, body?.tencent_captcha_ticket].filter(Boolean)
    let passed = false
    if (captcha && proofs.length > 0) {
      if (proofs[0] !== MOCK_CAPTCHA_PROOF || (captcha.provider === 'tencent' && !body?.tencent_captcha_randstr)) {
        throw captcha.provider === 'tencent'
          ? new MockHttpError(400, 'TENCENT_CAPTCHA_VERIFICATION_FAILED', 'tencent captcha verification failed')
          : new MockHttpError(400, 'TURNSTILE_VERIFICATION_FAILED', 'turnstile verification failed')
      }
      passed = true
    }
    if ((loginFailures.get(email) ?? 0) > MOCK_CHALLENGE_AFTER && !passed) {
      // challengeRequired (handlers_auth.go:76): the public values are in `metadata` AND `data`.
      const meta: Record<string, string> = { challenge_required: 'true', provider: captcha?.provider ?? 'none' }
      if (captcha?.site_key) meta.site_key = captcha.site_key
      // CaptchaInfo.Extra (wire.go) is merged into metadata and data: Tencent's `region`.
      if (captcha?.region) meta.region = captcha.region
      throw new MockHttpError(403, 'GATEX_CHALLENGE_REQUIRED', 'verification challenge required', {
        metadata: meta,
        data: { ...meta, challenge_required: true }
      })
    }
    const p = people.find((x) => x.email.toLowerCase() === email)
    if (!p || s(p).password !== body?.password) {
      loginFailures.set(email, (loginFailures.get(email) ?? 0) + 1)
      throw new MockHttpError(401, 'INVALID_CREDENTIALS', 'invalid email or password')
    }
    return {
      session_token: `gxs_mock_${p.id}`,
      expires_at: new Date(Date.now() + SESSION_TTL_MS).toISOString(),
      user: gatexUser(p),
      memberships: p.members.map(toMembership)
    }
  },
  'GET /gatex/auth/memberships': (c) => gxsPerson(c).members.map(toMembership),
  'POST /gatex/auth/select-team': (c, body) => {
    const p = gxsPerson(c)
    const m = memberOf(p, Number(body?.member_id))
    if (s(p).mustChange) throw new MockHttpError(403, 'PASSWORD_CHANGE_REQUIRED', 'password change required')
    if (backendMode && p.upstream_role !== 'admin') {
      throw new MockHttpError(409, 'GATEX_BACKEND_MODE', 'backend mode is enabled; team login is unavailable')
    }
    if (p.totp) {
      if (!body?.totp_code) throw new MockHttpError(400, 'TOTP_REQUIRED', 'totp code required')
      if (totpLocked) {
        throw new MockHttpError(429, 'TOTP_TOO_MANY_ATTEMPTS', 'too many verification attempts, please try again later')
      }
      if (body.totp_code !== MOCK_TOTP_CODE) throw new MockHttpError(400, 'TOTP_INVALID', 'invalid totp code')
    }
    return { ...mintPair(m), user: nativeUser(p, m), member: selectedMember(m), team: teams[m.team_id] }
  },
  'POST /gatex/auth/logout': (c) => {
    gxsPerson(c)
    return {}
  },
  'POST /gatex/auth/change-password': (c, body) => {
    const p = gxsPerson(c)
    // Same order as authsvc.ChangePassword (password.go): new password first, then the old one.
    const next = String(body?.new ?? '')
    const bytes = new TextEncoder().encode(next).length
    if (bytes < 8 || bytes > 72) throw new MockHttpError(400, 'INVALID_PASSWORD', 'password must be 8 to 72 bytes')
    if (s(p).password !== body?.old) throw new MockHttpError(400, 'INVALID_OLD_PASSWORD', 'old password is incorrect')
    if (next === body?.old) throw new MockHttpError(400, 'PASSWORD_UNCHANGED', 'new password must differ from the old one')
    s(p).password = next
    s(p).mustChange = false
    return {}
  },
  'GET /gatex/auth/me': (c) => gatexUser(gxsPerson(c)),
  'PATCH /gatex/auth/me': (c, body) => {
    const p = gxsPerson(c)
    if (typeof body?.display_name === 'string' && body.display_name.trim()) s(p).name = body.display_name.trim()
    return gatexUser(p)
  },
  'GET /gatex/team/context': (c) => {
    // contextResp (handlers_team.go:19). `role` is the member role for the platform admin too;
    // `scope_root` is where the caller's scope starts: the own team (the root team for the platform
    // admin, whose row lives there).
    const { p, m } = accessMember(c)
    const team = teams[m.team_id]
    const platform = p.upstream_role === 'admin'
    return {
      member: selectedMember(m),
      team,
      role: m.role,
      platform,
      scope_root: team.id,
      request_log: mockRequestLogCaps({ platform, role: m.role }),
      higress_import: platform && mockHigressImportEnabled()
    }
  },
  'GET /auth/me': (c) => {
    const { p, m } = accessMember(c)
    return { ...nativeUser(p, m), balance: balanceOf(nativeId(m)), frozen_balance: frozenOfMember(m.member_id), run_mode: 'standard' }
  },
  // handler.SubscriptionHandler.GetSummary: the active subscriptions of the token's user (member row).
  'GET /subscriptions/summary': (c) => {
    // The seeded ones of the page tests, and the ones an administrator assigned (the admin mock's rows).
    const m = accessMember(c).m
    const subs = [...subscriptionsOf(m.member_id), ...mockActiveSubscriptionsOf(nativeId(m))]
    return { active_count: subs.length, total_used_usd: subs.reduce((sum, x) => sum + (x.monthly_used_usd ?? 0), 0), subscriptions: subs }
  },
  'POST /auth/refresh': (_c, body) => {
    const t = /^mockrt\.(\d+)\.(\d+)\.\w+$/.exec(String(body?.refresh_token ?? ''))
    if (!t) throw new MockHttpError(401, 'REFRESH_TOKEN_INVALID', 'invalid refresh token')
    const p = people.find((x) => x.members.some((m) => m.member_id === Number(t[2])))
    if (!p) throw new MockHttpError(401, 'REFRESH_TOKEN_INVALID', 'invalid refresh token')
    return mintPair(memberOf(p, Number(t[2])))
  },
  'POST /auth/logout': () => ({}),
  ...userRoutes({
    memberId: (c) => accessMember(c as InternalAxiosRequestConfig).m.member_id,
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...usageRecordsRoutes({
    memberId: (c) => accessMember(c as InternalAxiosRequestConfig).m.member_id,
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...adminRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    fail: (status, reason, message, data) => {
      throw new MockHttpError(status, reason, message, data === undefined ? {} : { data })
    },
    locked: () => {
      throw new MockHttpError(423, 'ADMIN_COMPLIANCE_ACK_REQUIRED', 'administrator compliance acknowledgement is required', { shape: 'middleware' })
    },
    // An admin reset sets a new one-time password and the person must change it at the next login.
    resetPassword: (personId, temp) => {
      const st = state.get(personId)
      if (st) Object.assign(st, { password: temp, mustChange: true })
    }
  }),
  ...auditRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    fail: (status, reason, message, data) => {
      throw new MockHttpError(status, reason, message, data === undefined ? {} : { data })
    }
  }),
  ...accountsRoutes(accountsCtx),
  ...catalogHandlers,
  ...providerHandlers,
  ...platformRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    nativeId: (c) => nativeId(accessMember(c as InternalAxiosRequestConfig).m),
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...subscriptionRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    native: (c) => nativeId(accessMember(c as InternalAxiosRequestConfig).m),

    fail: (status, reason, message, extra) => {
      throw new MockHttpError(status, reason, message, (extra ?? {}) as ErrorExtra)
    }
  }),
  ...dashboardRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    },
    directory: rankDirectory
  }),
  ...routingRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...routingPoliciesRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    fail: (status, reason, message, data) => {
      throw new MockHttpError(status, reason, message, data === undefined ? {} : { data })
    },
    reply: (status, data) => new MockReply(status, { code: 0, message: 'success', data })
  }),
  ...qosRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    actor: (c) => {
      const { p, m } = accessMember(c as InternalAxiosRequestConfig)
      return { memberId: m.member_id, nativeId: nativeId(m), platform: p.upstream_role === 'admin', role: m.role, teamId: m.team_id }
    },
    fail: (status, reason, message, data) => {
      throw new MockHttpError(status, reason, message, data === undefined ? {} : { data })
    },
    reply: (status, data) => new MockReply(status, { code: 0, message: 'success', data })
  }),
  ...jobsRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...rateRoutes({
    platform: (c) => accessMember(c as InternalAxiosRequestConfig).p.upstream_role === 'admin',
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...limitsGovernanceRoutes({
    actor: (c) => {
      const { p, m } = accessMember(c as InternalAxiosRequestConfig)
      return { memberId: m.member_id, nativeId: nativeId(m), platform: p.upstream_role === 'admin', role: m.role, teamId: m.team_id }
    },
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...teamUsageRoutes({
    actor: (c) => {
      const { p, m } = accessMember(c as InternalAxiosRequestConfig)
      return { memberId: m.member_id, nativeId: nativeId(m), platform: p.upstream_role === 'admin', role: m.role, teamId: m.team_id }
    },
    fail: (status, reason, message, headers) => {
      throw new MockHttpError(status, reason, message, headers ? { headers } : {})
    }
  }),
  ...teamRoutes({
    actor: (c) => {
      const { p, m } = accessMember(c as InternalAxiosRequestConfig)
      return { memberId: m.member_id, nativeId: nativeId(m), platform: p.upstream_role === 'admin', role: m.role, teamId: m.team_id }
    },
    fail: (status, reason, message, data) => {
      throw new MockHttpError(status, reason, message, data === undefined ? {} : { data })
    },
    pending: (data) => new MockReply(202, pendingBody(data))
  }),
  ...modelGrantRoutes({
    actor: (c) => {
      const { p, m } = accessMember(c as InternalAxiosRequestConfig)
      return { memberId: m.member_id, nativeId: nativeId(m), platform: p.upstream_role === 'admin', role: m.role, teamId: m.team_id }
    },
    fail: (status, reason, message, metadata) => {
      throw new MockHttpError(status, reason, message, metadata === undefined ? {} : { metadata })
    }
  }),
  ...callTraceRoutes({
    actor: (c) => {
      const { p, m } = accessMember(c as InternalAxiosRequestConfig)
      return { memberId: m.member_id, nativeId: nativeId(m), platform: p.upstream_role === 'admin', role: m.role, teamId: m.team_id }
    },
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  }),
  ...canonicalizeRoutes({
    actor: (c) => {
      const { p } = accessMember(c as InternalAxiosRequestConfig)
      return { platform: p.upstream_role === 'admin' }
    },
    fail: (status, reason, message) => {
      throw new MockHttpError(status, reason, message)
    }
  })
}

let clockOffsetMs: number | null = null

/** Test hook: emit `X-Server-Time` on mock responses shifted by `ms` from `Date.now()`; null disables it. */
export function setMockServerClockOffset(ms: number | null): void {
  clockOffsetMs = ms
}

function hasClockHeader(headers: Record<string, string>): boolean {
  return Object.keys(headers).some((k) => {
    const lower = k.toLowerCase()
    return lower === 'x-server-time' || lower === 'date'
  })
}

function respond(config: InternalAxiosRequestConfig, status: number, data: unknown, headers: Record<string, string> = {}): AxiosResponse {
  const nextHeaders =
    clockOffsetMs !== null && !hasClockHeader(headers) ? { 'x-server-time': String(Date.now() + clockOffsetMs), ...headers } : headers
  return { data, status, statusText: String(status), headers: nextHeaders, config }
}

export interface MockFault {
  /** Upper-case HTTP method; omitted = any. */
  method?: string
  /** Path relative to /api/v1, e.g. `/keys` or `/keys/:id`. */
  path: string
  /** Respond with this HTTP status (error envelope unless `body` is given). */
  status?: number
  /** Replaces the response body (the full `{code,message,...}` envelope). */
  body?: Record<string, unknown>
  /** Response headers (lower-case names), e.g. `{ 'retry-after': '1' }`. */
  headers?: Record<string, string>
  /** Extra delay before the response (or before falling through to the real handler). */
  delayMs?: number
  /** How many matching requests the fault applies to (default: unlimited). */
  times?: number
  /** Fail like a dropped connection / timeout: no response at all (the request's outcome is unknown). */
  networkError?: boolean
}

let faults: Array<MockFault & { left: number }> = []
const DEFAULT_LATENCY_MS = 120
let latencyMs = DEFAULT_LATENCY_MS

/** Inject a failure / slow response for matching requests; consumed first-match-first. */
export function setMockFault(fault: MockFault): void {
  faults.push({ ...fault, left: fault.times ?? Infinity })
}

export function clearMockFaults(): void {
  faults = []
}

/** Simulated network latency of every mock response (tests use 0). */
export function setMockLatency(ms: number): void {
  latencyMs = ms
}

/** Wait `ms`, rejecting with a CanceledError when the request's signal aborts first. */
function wait(ms: number, config: InternalAxiosRequestConfig): Promise<void> {
  const signal = config.signal as AbortSignal | undefined
  if (signal?.aborted) return Promise.reject(new CanceledError(undefined, config))
  return new Promise((resolve, reject) => {
    const onAbort = () => {
      clearTimeout(timer)
      reject(new CanceledError(undefined, config))
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

/** `/gatex/team/teams/12/members` -> `/gatex/team/teams/:id/members`; an audit fingerprint (hex) -> `:fp`. */
const normalisePath = (path: string): string =>
  path
    // Schedule ids and bulkhead names are stable strings, not numbers.
    .replace(/(\/jobs\/(?:schedules|queues)\/)[^/]+/, '$1:id')
    .replace(/(\/call-traces\/)[^/]+$/, '$1:request_id')
    .replace(/\/\d+(?=\/|$)/g, '/:id')
    .replace(/(\/usage-audit\/allowlist\/)[^/]+$/, '$1:fp')

/** `fail()` of httpapi/errors.go: a 202 GATEX_PROJECTION_PENDING is a success with `code` 0, `reason` and data. */
export function pendingBody(data: unknown = {}): Record<string, unknown> {
  return { code: 0, message: 'the change is recorded and will converge', reason: 'GATEX_PROJECTION_PENDING', data }
}

/** Gate() of httpapi/middleware.go while the team system is not ready (every /gatex route). */
let unavailable = false
export function setMockUnavailable(on: boolean): void {
  unavailable = on
}

/**
 * Requests the transport has received and not answered yet. Test aid: a request is "sent" long before its
 * answer is there (the answer comes on a timer, even at latency 0), so a test that must know the answer has
 * arrived waits for this to be 0 (see `answered()` in the test helpers).
 */
let inFlight = 0
export const mockInFlight = (): number => inFlight

export const mockAdapter: AxiosAdapter = async (config) => {
  inFlight++
  try {
    return await answer(config)
  } finally {
    inFlight--
  }
}

const answer: AxiosAdapter = async (config) => {
  const method = String(config.method || 'get').toUpperCase()
  const path = String(config.url || '').replace(/^\/api\/v1/, '').split('?')[0]
  const route = normalisePath(path)
  // Dev/browser-test aid: a page may define `window.__GATEX_MOCK_LOG__ = []` to record every request.
  ;(globalThis as { __GATEX_MOCK_LOG__?: unknown[] }).__GATEX_MOCK_LOG__?.push({ method, path, params: config.params, body: config.data })
  const fault = faults.find((f) => f.left > 0 && f.path === route && (!f.method || f.method.toUpperCase() === method))
  if (fault) fault.left--
  await wait(latencyMs + (fault?.delayMs ?? 0), config)
  if (fault?.networkError) throw new AxiosError('Network Error', 'ERR_NETWORK', config)
  if (fault && (fault.status !== undefined || fault.body !== undefined)) {
    const status = fault.status ?? 200
    const data = fault.body ?? { code: status, message: 'mock fault', reason: 'MOCK_FAULT' }
    const res = respond(config, status, data, fault.headers)
    if (status >= 400) throw new AxiosError(String(data.message ?? 'mock fault'), String(status), config, null, res)
    return res
  }
  if (unavailable && route.startsWith('/gatex/')) {
    const res = respond(config, 503, { code: 503, message: 'the team system is not available', reason: 'GATEX_UNAVAILABLE' })
    throw new AxiosError('the team system is not available', '503', config, null, res)
  }
  const handler = routes[`${method} ${route}`]
  let body: unknown = config.data
  if (typeof body === 'string') {
    try {
      body = JSON.parse(body)
    } catch {
      body = {}
    }
  }
  try {
    if (!handler) throw new MockHttpError(404, 'NOT_FOUND', `mock: no handler for ${method} ${path}`)
    const result = handler(config, body)
    // The body as text: axios then runs the request's own transformResponse on it, as over the network.
    if (result instanceof MockText) return respond(config, 200, result.text)
    if (result instanceof MockReply) {
      const res = respond(config, result.status, result.body)
      if (result.status >= 400) throw new AxiosError(String(result.body.message ?? ''), String(result.status), config, null, res)
      return res
    }
    return respond(config, 200, { code: 0, message: 'success', data: result })
  } catch (e) {
    if (!(e instanceof MockHttpError)) throw e
    const res = respond(config, e.status, e.body(), e.extra.headers)
    throw new AxiosError(e.message, String(e.status), config, null, res)
  }
}

/** Test helper: restore the seeded passwords, flags and names. */
export function resetMockState(): void {
  state.clear()
  seedState().forEach((v, k) => state.set(k, v))
  resetUserData()
  resetTeamData()
  resetAdminData()
  resetAuditData()
  resetCallTraceData()
  resetCanonicalizeData()
  resetAccountsData()
  resetCatalogData()
  resetModelGrantsData()
  resetProviderOnboardData()
  resetPlatformData()
  resetRoutingData()
  resetRoutingPoliciesData()
  resetQoSData()
  resetJobsData()
  resetRateData()
  resetLimitsGovernanceData()
  resetUsageRecords()
  setMockServerTimezone(null)
  setMockLiveScene('default')
  resetSubscriptionData()
  resetTeamUsageData()
  clearMockFaults()
  subscriptions = seedSubscriptions()
  latencyMs = DEFAULT_LATENCY_MS
  backendMode = false
  captcha = null
  mathOn = true
  mathEnforced = mathEnforcedDefault
  mathAnswer = MOCK_CAPTCHA_DEFAULT_ANSWER
  mathIssued = new Map()
  mathSeq = 0
  mathRateLimited = 0
  mathUnavailable = false
  mathExpiresIn = MOCK_CAPTCHA_EXPIRES_IN
  loginFailures.clear()
  totpLocked = false
  unavailable = false
  clockOffsetMs = null
  resetServerClock()
}

/** Configure the CAPTCHA provider the login challenge reports (null = none configured). */
export function setMockCaptcha(next: CaptchaChallenge | null): void {
  captcha = next
}

/** Make TOTP verification answer 429 TOTP_TOO_MANY_ATTEMPTS. */
let totpLocked = false
export function setMockTotpLocked(on: boolean): void {
  totpLocked = on
}

/** Test/dev switch for the 409 GATEX_BACKEND_MODE branch of select-team (non-admin rows). */
export function setMockBackendMode(on: boolean): void {
  backendMode = on
}

/**
 * `fetch` for the one streaming endpoint (POST /admin/accounts/:id/test, an SSE body axios cannot read);
 * every other URL goes to the real fetch.
 */
function installMockFetch(): void {
  const real = globalThis.fetch
  if (typeof real !== 'function' || (real as { __gatexMock?: boolean }).__gatexMock) return
  const mocked = (async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    const m = /\/admin\/accounts\/(\d+)\/test$/.exec(url.split('?')[0])
    if (!m || String(init?.method ?? 'GET').toUpperCase() !== 'POST') return real(input, init)
    const headers = new Headers(init?.headers)
    await new Promise((resolve) => setTimeout(resolve, latencyMs))
    let body: unknown = {}
    try {
      body = JSON.parse(String(init?.body ?? '{}'))
    } catch {
      /* an empty body is allowed */
    }
    const config = { url, headers: { Authorization: headers.get('Authorization') ?? '' } }
    try {
      return mockAccountTestFetch(accountsCtx, config, Number(m[1]), body, init?.signal)
    } catch (e) {
      if (!(e instanceof MockHttpError)) throw e
      return new Response(JSON.stringify(e.body()), { status: e.status, headers: { 'Content-Type': 'application/json' } })
    }
  }) as typeof fetch & { __gatexMock?: boolean }
  mocked.__gatexMock = true
  globalThis.fetch = mocked
}

/** Route the shared axios instances (http.ts and the bare axios used by tokenRefresh.ts) to the mock. */
export function installMock(): void {
  const params = new URLSearchParams(window.location.search)
  if (params.get('mock') === 'backend-mode') backendMode = true
  // Dev aid: `?mock_errors=ops_disabled` (or `before_retention`) makes the failed-request data untrustworthy, as the server says then.
  const errors = params.get('mock_errors')
  if (errors === 'ops_disabled' || errors === 'before_retention') setMockProviderErrors({ available: false, reason: errors })
  // Dev aid: `?mock_live=idle` empties the in-flight scene (the quiet state of 实时在途 and of the concurrency card);
  // `busy` fills it (six models, overflowing tables), `stuck` adds both notes to the stuck default (setMockLiveScene).
  const scene = params.get('mock_live')
  if (scene === 'idle' || scene === 'busy' || scene === 'stuck') setMockLiveScene(scene)
  // Dev aid: `?mock_higress=on` switches 「Higress 迁移」 on, as gatex.higress_import.enabled does on the server.
  if (params.get('mock_higress') === 'on') setMockHigressImport(true)
  axios.defaults.adapter = mockAdapter
  http.defaults.adapter = mockAdapter
  installMockFetch()
}
