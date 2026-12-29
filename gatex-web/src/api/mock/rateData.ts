/**
 * Mock of 限流策略 (backend/internal/gatex/httpapi/handlers_rate.go, ratelimit/): policies, bindings and the
 * effective lookup. Validation, ordering, refusals and reasons mirror ratelimit/rules.go, schedule.go, store.go
 * and httpapi/errors.go. Usage is not counted here: every window reads as unused, reset at the end of the
 * epoch-aligned window as the server computes it. The period in force is worked out from the browser's clock read
 * in the policy's zone, as each server replica does from its own.
 */
import {
  MAX_REQUEST_LIMIT,
  MAX_RULES_PER_KIND,
  MAX_SCHEDULES,
  MAX_TOKEN_LIMIT,
  MAX_WINDOW_SECONDS,
  POLICY_DESCRIPTION_MAX,
  POLICY_NAME_MAX,
  SCHEDULE_NAME_MAX,
  TIMEZONE_MAX,
  type RateBinding,
  type RatePolicy,
  type RateRule,
  type RateSchedule,
  type RateSubject,
  type RateTargetType,
  type Weekday
} from '../ratePolicies'
import type { PaginatedResponse } from '../types'
import { keysOf } from './userData'
import { mockKeyOwner, mockUsageMember, type MockUsageMember } from './teamData'
import { mockServerZone } from './zone'

export interface RateCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string) => never
}

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

interface StoredBinding {
  id: number
  policy_id: number
  target_type: RateTargetType
  target_id: number
  created_at: string
  updated_at: string
}

const NOW = () => new Date().toISOString()
const ago = (h: number) => new Date(Date.now() - h * 3600000).toISOString()

/** The zone the seed policies' periods are stored in (fixed, so a test can pin the clock against it). */
export const SEED_TIMEZONE = 'Asia/Shanghai'

const policy = (id: number, name: string, over: Partial<RatePolicy>): RatePolicy => ({
  id,
  name,
  description: '',
  request_rules: [],
  token_rules: [],
  schedules: [],
  timezone: SEED_TIMEZONE,
  active_schedule: null,
  is_default: false,
  member_count: 0,
  key_count: 0,
  created_at: ago(240 - id),
  updated_at: ago(48 - id),
  ...over
})

const seedPolicies = (): RatePolicy[] => [
  policy(1, '标准', { description: '未单独绑定的成员', is_default: true, request_rules: [{ limit: 60, window_seconds: 60 }, { limit: 1000, window_seconds: 3600 }], token_rules: [{ limit: 200000, window_seconds: 60 }] }),
  policy(2, '高频', {
    description: '批量任务与评测',
    request_rules: [{ limit: 300, window_seconds: 60 }],
    token_rules: [{ limit: 1000000, window_seconds: 60 }, { limit: 20000000, window_seconds: 86400 }],
    schedules: [{ name: '夜间低谷', days: [1, 2, 3, 4, 5, 6, 7], start: '22:00', end: '08:00', request_rules: [{ limit: 1500, window_seconds: 60 }], token_rules: [{ limit: 5000000, window_seconds: 60 }, { limit: 20000000, window_seconds: 86400 }] }]
  }),
  policy(3, '豁免', { description: '不受默认策略限制' })
]

let policies = seedPolicies()
/** null until a rate route is first used: the seed key binding needs the key store, which is built lazily. */
let bindings: StoredBinding[] | null = null
let seq = { policy: 100, binding: 100 }

function seedBindings(): StoredBinding[] {
  const key = keysOf(4)[0]
  const out: StoredBinding[] = [
    { id: 1, policy_id: 2, target_type: 'member', target_id: 4, created_at: ago(30), updated_at: ago(30) },
    { id: 2, policy_id: 3, target_type: 'member', target_id: 2, created_at: ago(20), updated_at: ago(20) }
  ]
  if (key) out.push({ id: 3, policy_id: 2, target_type: 'api_key', target_id: key.id, created_at: ago(10), updated_at: ago(10) })
  return out
}
const allBindings = (): StoredBinding[] => (bindings ??= seedBindings())

export function resetRateData(): void {
  policies = seedPolicies()
  bindings = null
  seq = { policy: 100, binding: 100 }
}

/**
 * The policy that applies to a member row (the team limits list's `rate_policy`): its binding, else the default
 * for a member that is not removed; null when none applies.
 */
export function mockRatePolicyOf(memberId: number): { id: number; name: string; source: 'binding' | 'default' } | null {
  const b = allBindings().find((x) => x.target_type === 'member' && x.target_id === memberId)
  const bound = b && policies.find((p) => p.id === b.policy_id)
  if (bound) return { id: bound.id, name: bound.name, source: 'binding' }
  const m = mockUsageMember(memberId)
  const def = policies.find((p) => p.is_default)
  return def && m && m.status !== 'removed' ? { id: def.id, name: def.name, source: 'default' } : null
}

export interface MockRatePolicyDetail {
  id: number
  name: string
  source: 'binding' | 'default'
  active_schedule_name?: string
  request_rules: RateRule[]
  token_rules: RateRule[]
}

function policyDetail(p: RatePolicy, source: 'binding' | 'default'): MockRatePolicyDetail {
  const idx = activeOf(p)
  const rules = idx === null ? p : p.schedules[idx]
  return {
    id: p.id,
    name: p.name,
    source,
    ...(idx !== null ? { active_schedule_name: p.schedules[idx].name } : {}),
    request_rules: rules.request_rules.map((r) => ({ ...r })),
    token_rules: rules.token_rules.map((r) => ({ ...r }))
  }
}

export function mockRatePolicyDetailOfMember(memberId: number): MockRatePolicyDetail | null {
  const b = allBindings().find((x) => x.target_type === 'member' && x.target_id === memberId)
  const bound = b && policies.find((p) => p.id === b.policy_id)
  if (bound) return policyDetail(bound, 'binding')
  const m = mockUsageMember(memberId)
  const def = policies.find((p) => p.is_default)
  return def && m && m.status !== 'removed' ? policyDetail(def, 'default') : null
}

export function mockRatePolicyDetailOfKey(keyId: number): MockRatePolicyDetail | null {
  const b = allBindings().find((x) => x.target_type === 'api_key' && x.target_id === keyId)
  const bound = b && policies.find((p) => p.id === b.policy_id)
  return bound ? policyDetail(bound, 'binding') : null
}

export function mockBoundRateKeyIDs(): number[] {
  return allBindings().filter((x) => x.target_type === 'api_key').map((x) => x.target_id)
}

export function mockBoundRateMemberIDs(): number[] {
  return allBindings().filter((x) => x.target_type === 'member').map((x) => x.target_id)
}

export function mockBuildRateSubject(type: RateTargetType, id: number, native: number): RateSubject {
  const b = allBindings().find((x) => x.target_type === type && x.target_id === id)
  const def = type === 'member' && mockUsageMember(id)?.status !== 'removed' ? policies.find((p) => p.is_default) : undefined
  const p = b ? policies.find((x) => x.id === b.policy_id)! : def
  const now = Math.floor(Date.now() / 1000)
  const usage = (rs: RateRule[]) => rs.map((r) => ({ ...r, used: 0, reset_at: new Date((now - (now % r.window_seconds) + r.window_seconds) * 1000).toISOString() }))
  const inForce = p ? rulesNow(p) : null
  return {
    type,
    id,
    native_user_id: native,
    source: b ? 'binding' : def ? 'default' : 'none',
    policy: p ? { ...p, active_schedule: activeOf(p), member_count: 0, key_count: 0 } : null,
    binding_id: b?.id ?? 0,
    request_usage: usage(inForce?.request_rules ?? []),
    token_usage: usage(inForce?.token_rules ?? []),
    usage_unavailable: false
  }
}

/* ---- scheduled periods (ratelimit/schedule.go) ---- */

const DAY = 1440
const WEEK = 7 * DAY
const WEEKDAY_NAMES = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']
const CLOCK = /^([01]\d|2[0-3]):[0-5]\d$/
const minuteOf = (v: string) => Number(v.slice(0, 2)) * 60 + Number(v.slice(3))

function zoneOk(z: string): boolean {
  if (!z || z === 'Local' || z.length > TIMEZONE_MAX) return false
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: z })
    return true
  } catch {
    return false
  }
}

/** Minute of the week (0 = Monday 00:00) of `now` on the wall clock of `zone`. */
export function mockMinuteOfWeek(now: Date, zone: string): number {
  const parts = new Intl.DateTimeFormat('en-US', { timeZone: zone, weekday: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).formatToParts(now)
  const part = (type: string) => parts.find((p) => p.type === type)?.value ?? ''
  return WEEKDAY_NAMES.indexOf(part('weekday')) * DAY + Number(part('hour')) * 60 + Number(part('minute'))
}

/** Schedule.Covers: end <= start runs into the next day; equal is 24 hours. */
function covers(s: RateSchedule, m: number): boolean {
  const start = minuteOf(s.start)
  const length = (((minuteOf(s.end) - start) % DAY) + DAY) % DAY || DAY
  return s.days.some((d) => (((m - ((d - 1) * DAY + start)) % WEEK) + WEEK) % WEEK < length)
}

/** The first period that covers now, null for the base rules. */
function activeOf(p: Pick<RatePolicy, 'schedules' | 'timezone'>): number | null {
  if (p.schedules.length === 0) return null
  const m = mockMinuteOfWeek(new Date(), p.timezone)
  const i = p.schedules.findIndex((s) => covers(s, m))
  return i < 0 ? null : i
}

/** The rules a subject is held to now. */
const rulesNow = (p: RatePolicy): Pick<RatePolicy, 'request_rules' | 'token_rules'> => {
  const i = activeOf(p)
  return i === null ? p : p.schedules[i]
}

const q = (c: Req) => (c.params ?? {}) as Record<string, string>
const idOf = (c: Req, after: string): number => {
  const m = new RegExp(`/${after}/(\\d+)`).exec(String(c.url ?? ''))
  return m ? Number(m[1]) : 0
}

function paginate<T>(rows: T[], p: Record<string, string>): PaginatedResponse<T> {
  const num = (v: string | undefined) => (v !== undefined && /^\d+$/.test(String(v)) ? Number(v) : NaN)
  const page = num(p.page) > 0 ? num(p.page) : 1
  const size = num(p.page_size) > 0 ? Math.min(num(p.page_size), 100) : 20
  return { items: rows.slice((page - 1) * size, page * size), total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
}

interface Resolved {
  member: MockUsageMember | null
  keyName: string
  gone: boolean
}

function resolve(b: { target_type: RateTargetType; target_id: number }): Resolved {
  if (b.target_type === 'member') {
    const m = mockUsageMember(b.target_id)
    return { member: m, keyName: '', gone: !m || m.status === 'removed' }
  }
  const owner = mockKeyOwner(b.target_id)
  return { member: owner?.member ?? null, keyName: owner?.key.name ?? '', gone: !owner }
}

export function rateRoutes(ctx: RateCtx): Record<string, Handler> {
  const admin = (c: Req) => {
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
  }
  const invalid = (msg: string): never => ctx.fail(400, 'GATEX_RATE_INVALID_POLICY', msg)
  const findPolicy = (id: number): RatePolicy => policies.find((p) => p.id === id) ?? ctx.fail(404, 'GATEX_RATE_POLICY_NOT_FOUND', 'rate-limit policy not found')

  const counted = (p: RatePolicy): RatePolicy => {
    const bs = allBindings().filter((b) => b.policy_id === p.id)
    return { ...p, active_schedule: activeOf(p), member_count: bs.filter((b) => b.target_type === 'member').length, key_count: bs.filter((b) => b.target_type === 'api_key').length }
  }
  const sorted = () => [...policies].sort((a, b) => Number(b.is_default) - Number(a.is_default) || a.name.toLowerCase().localeCompare(b.name.toLowerCase()) || a.id - b.id)

  /** rules.go normalizeKind. */
  function rulesOf(raw: unknown, max: number, kind: string): RateRule[] {
    if (raw == null) return []
    if (!Array.isArray(raw)) return ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request')
    if (raw.length > MAX_RULES_PER_KIND) return invalid(`at most ${MAX_RULES_PER_KIND} ${kind} rules`)
    const seen = new Set<number>()
    const out: RateRule[] = []
    for (const r of raw as RateRule[]) {
      if (!Number.isInteger(r?.limit) || r.limit <= 0 || r.limit > max) invalid(`${kind} limit must be between 1 and ${max}`)
      if (!Number.isInteger(r.window_seconds) || r.window_seconds < 1 || r.window_seconds > MAX_WINDOW_SECONDS) invalid(`${kind} window_seconds must be between 1 and ${MAX_WINDOW_SECONDS}`)
      if (seen.has(r.window_seconds)) invalid(`two ${kind} rules with the same window`)
      seen.add(r.window_seconds)
      out.push({ limit: r.limit, window_seconds: r.window_seconds })
    }
    return out.sort((a, b) => a.window_seconds - b.window_seconds)
  }

  /** schedule.go NormalizeSchedules (the message names the period). */
  function schedulesOf(raw: unknown): RateSchedule[] {
    if (!Array.isArray(raw) || raw.length > MAX_SCHEDULES) return ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request')
    return (raw as Record<string, unknown>[]).map((s, i) => {
      const at = (msg: string): never => invalid(`period ${i + 1}: ${msg}`)
      const name = String(s?.name ?? '').trim()
      if ([...name].length > SCHEDULE_NAME_MAX) at(`name must be at most ${SCHEDULE_NAME_MAX} characters`)
      const days = Array.isArray(s?.days) ? (s.days as number[]) : []
      if (days.length === 0) at('pick at least one day')
      if (days.some((d) => !Number.isInteger(d) || d < 1 || d > 7)) at('days must be 1 (Monday) to 7 (Sunday)')
      for (const k of ['start', 'end'] as const) if (!CLOCK.test(String(s?.[k] ?? ''))) at(`time "${String(s?.[k] ?? '')}" must be HH:MM between 00:00 and 23:59`)
      const rules = (v: unknown, max: number, kind: string) => {
        try {
          return rulesOf(v, max, kind)
        } catch (e) {
          const m = e as { message?: string; response?: { data?: { message?: string } } }
          return at(m.response?.data?.message ?? m.message ?? 'invalid rule')
        }
      }
      return {
        name,
        days: [...new Set(days)].sort((a, b) => a - b) as Weekday[],
        start: String(s.start),
        end: String(s.end),
        request_rules: rules(s.request_rules, MAX_REQUEST_LIMIT, 'request'),
        token_rules: rules(s.token_rules, MAX_TOKEN_LIMIT, 'token')
      }
    })
  }

  type Input = Pick<RatePolicy, 'name' | 'description' | 'request_rules' | 'token_rules' | 'is_default'> & Partial<Pick<RatePolicy, 'schedules' | 'timezone'>>

  /** Without `schedules` the periods and zone are left out (kept on an update, none on a create). */
  function inputOf(raw: unknown, selfId: number): Input {
    const b = (raw ?? {}) as Record<string, unknown>
    if (typeof b.name !== 'string' || !b.name) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: name')
    const name = String(b.name).trim()
    const description = String(b.description ?? '').trim()
    if (!name || [...name].length > POLICY_NAME_MAX) invalid(`name must be 1 to ${POLICY_NAME_MAX} characters`)
    if ([...description].length > POLICY_DESCRIPTION_MAX) invalid(`description must be at most ${POLICY_DESCRIPTION_MAX} characters`)
    const request_rules = rulesOf(b.request_rules, MAX_REQUEST_LIMIT, 'request')
    const token_rules = rulesOf(b.token_rules, MAX_TOKEN_LIMIT, 'token')
    const out: Input = { name, description, request_rules, token_rules, is_default: b.is_default === true }
    if (b.schedules != null) {
      out.schedules = schedulesOf(b.schedules)
      // No zone given: the server's, stored by name.
      const zone = String(b.timezone ?? '').trim() || mockServerZone()
      if (!zoneOk(zone)) invalid('timezone must be an IANA name such as Asia/Shanghai')
      out.timezone = zone
    }
    if (policies.some((p) => p.id !== selfId && p.name.toLowerCase() === name.toLowerCase())) ctx.fail(409, 'GATEX_RATE_POLICY_NAME_TAKEN', 'a policy with this name already exists')
    return out
  }

  /** is_default moves the flag (one default at most). */
  function takeDefault(id: number, on: boolean): void {
    if (on) policies = policies.map((p) => (p.id === id ? p : { ...p, is_default: false }))
  }

  function bindingView(b: StoredBinding): RateBinding {
    const r = resolve(b)
    const p = policies.find((x) => x.id === b.policy_id)!
    return {
      id: b.id,
      policy_id: b.policy_id,
      policy_name: p.name,
      target_type: b.target_type,
      target_id: b.target_id,
      native_user_id: r.member?.native_user_id ?? 0,
      key_name: r.keyName,
      email: r.member?.email ?? '',
      display_name: r.member?.display_name ?? '',
      team_id: r.member?.team.id ?? 0,
      team_name: r.member?.team.name ?? '',
      member_status: r.member?.status ?? '',
      gone: r.gone,
      created_at: b.created_at,
      updated_at: b.updated_at
    }
  }

  function subject(type: RateTargetType, id: number, native: number): RateSubject {
    const b = allBindings().find((x) => x.target_type === type && x.target_id === id)
    // The default: member rows only, and only a live one (never an upstream account without a GateX member row).
    const def = type === 'member' && mockUsageMember(id)?.status !== 'removed' ? policies.find((p) => p.is_default) : undefined
    const p = b ? policies.find((x) => x.id === b.policy_id)! : def
    const now = Math.floor(Date.now() / 1000)
    const usage = (rs: RateRule[]) => rs.map((r) => ({ ...r, used: 0, reset_at: new Date((now - (now % r.window_seconds) + r.window_seconds) * 1000).toISOString() }))
    const inForce = p ? rulesNow(p) : null
    return {
      type,
      id,
      native_user_id: native,
      source: b ? 'binding' : def ? 'default' : 'none',
      policy: p ? { ...p, active_schedule: activeOf(p), member_count: 0, key_count: 0 } : null,
      binding_id: b?.id ?? 0,
      request_usage: usage(inForce?.request_rules ?? []),
      token_usage: usage(inForce?.token_rules ?? []),
      usage_unavailable: false
    }
  }

  return {
    'GET /gatex/admin/rate-policies': (c) => {
      admin(c)
      return sorted().map(counted)
    },
    'GET /gatex/admin/rate-policies/:id': (c) => {
      admin(c)
      return counted(findPolicy(idOf(c, 'rate-policies')))
    },
    'POST /gatex/admin/rate-policies': (c, raw) => {
      admin(c)
      const input = inputOf(raw, 0)
      const p = policy(++seq.policy, input.name, { ...input, created_at: NOW(), updated_at: NOW() })
      takeDefault(p.id, p.is_default)
      policies.push(p)
      return counted(p)
    },
    'PUT /gatex/admin/rate-policies/:id': (c, raw) => {
      admin(c)
      const cur = findPolicy(idOf(c, 'rate-policies'))
      const input = inputOf(raw, cur.id)
      takeDefault(cur.id, input.is_default)
      const next = { ...cur, ...input, updated_at: NOW() }
      policies = policies.map((p) => (p.id === cur.id ? next : p))
      return counted(next)
    },
    'DELETE /gatex/admin/rate-policies/:id': (c) => {
      admin(c)
      const cur = findPolicy(idOf(c, 'rate-policies'))
      if (allBindings().some((b) => b.policy_id === cur.id)) ctx.fail(409, 'GATEX_RATE_POLICY_IN_USE', 'the policy is still bound to members or keys; unbind them first')
      policies = policies.filter((p) => p.id !== cur.id)
      return { deleted: true }
    },
    'GET /gatex/admin/rate-bindings': (c) => {
      admin(c)
      const p = q(c)
      const search = String(p.search ?? '').trim().toLowerCase()
      if (search.length > 100) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid search')
      if (p.policy_id !== undefined && !/^\d+$/.test(String(p.policy_id))) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid policy_id')
      const rows = allBindings()
        .filter((b) => (!p.policy_id || b.policy_id === Number(p.policy_id)) && (!p.target_type || b.target_type === p.target_type))
        .map(bindingView)
        .filter((b) => !search || [b.email, b.display_name, b.key_name].some((s) => s.toLowerCase().includes(search)))
        .sort((a, b) => b.updated_at.localeCompare(a.updated_at) || b.id - a.id)
      return paginate(rows, p)
    },
    'PUT /gatex/admin/rate-bindings': (c, raw) => {
      admin(c)
      const b = (raw ?? {}) as { target_type?: string; target_id?: number; policy_id?: number }
      if ((b.target_type !== 'member' && b.target_type !== 'api_key') || !(Number(b.target_id) > 0) || !(Number(b.policy_id) > 0)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request')
      const type = b.target_type as RateTargetType
      const targetId = Number(b.target_id)
      if (resolve({ target_type: type, target_id: targetId }).gone) ctx.fail(404, 'GATEX_RATE_TARGET_NOT_FOUND', 'the member or key does not exist')
      findPolicy(Number(b.policy_id))
      const list = allBindings()
      let row = list.find((x) => x.target_type === type && x.target_id === targetId)
      if (row) Object.assign(row, { policy_id: Number(b.policy_id), updated_at: NOW() })
      else list.push((row = { id: ++seq.binding, policy_id: Number(b.policy_id), target_type: type, target_id: targetId, created_at: NOW(), updated_at: NOW() }))
      return bindingView(row)
    },
    'DELETE /gatex/admin/rate-bindings/:id': (c) => {
      admin(c)
      const id = idOf(c, 'rate-bindings')
      if (!allBindings().some((b) => b.id === id)) ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      bindings = allBindings().filter((b) => b.id !== id)
      return { deleted: true }
    },
    'GET /gatex/admin/rate-limits/effective': (c) => {
      admin(c)
      const p = q(c)
      if (p.member_id !== undefined && p.api_key_id !== undefined) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'give member_id or api_key_id, not both')
      const raw = p.api_key_id ?? p.member_id
      if (raw === undefined || !/^[1-9]\d*$/.test(String(raw))) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'member_id or api_key_id is required')
      const id = Number(raw)
      if (p.api_key_id !== undefined) {
        const owner = mockKeyOwner(id) ?? ctx.fail(404, 'GATEX_RATE_TARGET_NOT_FOUND', 'the member or key does not exist')
        return { member: subject('member', owner.member.member_id, owner.member.native_user_id), api_key: subject('api_key', id, owner.member.native_user_id) }
      }
      const m = mockUsageMember(id) ?? ctx.fail(404, 'GATEX_RATE_TARGET_NOT_FOUND', 'the member or key does not exist')
      return { member: subject('member', id, m.native_user_id), api_key: null }
    }
  }
}
