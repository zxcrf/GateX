/**
 * Mock of the upstream admin subscription API (`/admin/subscriptions/*`, `/admin/groups/all`). Shapes, reasons,
 * status codes and rules mirror backend/internal/handler/admin/subscription_handler.go and
 * service/subscription_service.go (assign is idempotent per user and group, an expired one is renewed with a fresh
 * term, revoke is a soft delete that restore can undo) and repository/user_subscription_repo.go (the list).
 *
 * A subscription hangs on an upstream (native) user id. An id that is no known member row fails on the foreign key
 * (a bare 500 for one assignment, a database message in the bulk `errors`).
 * Extend goes through the idempotency executor: the same key with the same payload replays the first answer and
 * does not apply again; the same key with another payload is 409 IDEMPOTENCY_KEY_CONFLICT; a key is optional
 * (the server's default is observe-only; enforcing it answers 400 IDEMPOTENCY_KEY_REQUIRED, not mocked).
 * `mockExtendBackoff(n)` makes the next n extends answer 409 IDEMPOTENCY_RETRY_BACKOFF with a Retry-After.
 */
import type { PaginatedResponse } from '../types'
import type { AdminGroup, AdminSubscription, BulkAssignResult } from '../subscriptions'
import { GROUPS } from './userData'
import { mockAllUsageMembers } from './teamData'

type Handler = (config: Req, body: unknown) => unknown
interface Req {
  url?: string
  headers: unknown
  params?: unknown
}

export interface SubscriptionCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string, extra?: Record<string, unknown>) => never
}

const DAY = 86400000
const MAX_DAYS = 36500
/** upstream's MaxExpiresAt (year 2099). */
const MAX_EXPIRES = Date.parse('2099-12-31T23:59:59Z')

/** The catalog's subscription group (backend catalog.SubscriptionGroupName), next to the public group 41. */
export const MOCK_SUBSCRIPTION_GROUP_ID = 42
/**
 * The groups of `/admin/groups/all`: the ordinary ones of the member API plus three subscription groups, the
 * catalog's among them. Their limits change with PUT /admin/groups/:id (mockPatchGroupLimits).
 */
const seedSubscriptionGroups = (): AdminGroup[] => [
  { id: 4, name: 'Claude 订阅', platform: 'anthropic', status: 'active', subscription_type: 'subscription', daily_limit_usd: 20, weekly_limit_usd: 100, monthly_limit_usd: 300 },
  { id: 5, name: 'OpenAI 订阅', platform: 'openai', status: 'active', subscription_type: 'subscription', daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: 150 },
  { id: MOCK_SUBSCRIPTION_GROUP_ID, name: 'gatex-public-sub', platform: 'composite', status: 'active', subscription_type: 'subscription', daily_limit_usd: 50, weekly_limit_usd: 200, monthly_limit_usd: null }
]
let subscriptionGroups = seedSubscriptionGroups()
export const MOCK_ADMIN_GROUPS = (): AdminGroup[] => [
  ...GROUPS.map((g) => ({ id: g.id, name: g.name, platform: g.platform, status: g.status, subscription_type: g.subscription_type, daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: null })),
  ...subscriptionGroups.map((g) => ({ ...g }))
]

const LIMIT_KEYS = ['daily_limit_usd', 'weekly_limit_usd', 'monthly_limit_usd'] as const
/**
 * PUT /admin/groups/:id with limits, for a subscription group of this mock (the routing mock owns the route and
 * asks here first): upstream's optionalLimitField, a missing key is left alone, `null` / '' / a negative number is
 * unlimited (null), any other number is the limit (0 allows nothing); anything else is 400. undefined for a group
 * this mock does not hold or a body without limits.
 */
export function mockPatchGroupLimits(id: number, body: Record<string, unknown>, fail: (status: number, reason: string, message: string) => never): AdminGroup | undefined {
  const g = subscriptionGroups.find((x) => x.id === id)
  if (!g || !LIMIT_KEYS.some((k) => k in body)) return undefined
  const next = { ...g }
  for (const k of LIMIT_KEYS) {
    if (!(k in body)) continue
    const v = body[k]
    const n = v === null || v === '' ? null : typeof v === 'number' ? v : typeof v === 'string' && v.trim() !== '' && Number.isFinite(Number(v)) ? Number(v) : NaN
    if (n !== null && !Number.isFinite(n)) fail(400, '', `Invalid request: ${k}`)
    next[k] = n === null || n < 0 ? null : n
  }
  Object.assign(g, next)
  return { ...g }
}

interface Row extends Omit<AdminSubscription, 'status' | 'group'> {
  /** The persisted status (active | expired | suspended); revoked is `deleted_at`. */
  status: string
  deleted_at: string | null
}

let rows: Row[] = []
let seq = 1
/** Extend answers by Idempotency-Key: the payload it was made with and the answer. */
let replays = new Map<string, { payload: string; answer: unknown }>()
let backoff = 0
/** Test hook: the next `n` extends are told to retry later (409 IDEMPOTENCY_RETRY_BACKOFF, Retry-After 2). */
export const mockExtendBackoff = (n: number): void => {
  backoff = n
}

const iso = (ms: number): string => new Date(ms).toISOString()
const nowMs = (): number => Date.now()

function seed(): Row[] {
  const now = nowMs()
  const mk = (userId: number, groupId: number, over: Partial<Row>): Row => ({
    id: seq++,
    user_id: userId,
    group_id: groupId,
    starts_at: iso(now - 10 * DAY),
    expires_at: iso(now + 20 * DAY),
    status: 'active',
    daily_window_start: null,
    weekly_window_start: null,
    monthly_window_start: null,
    daily_usage_usd: 0,
    weekly_usage_usd: 0,
    monthly_usage_usd: 0,
    created_at: iso(now - 10 * DAY),
    updated_at: iso(now - 10 * DAY),
    assigned_by: 1001,
    assigned_at: iso(now - 10 * DAY),
    notes: '',
    deleted_at: null,
    ...over
  })
  // Native ids are 1000 + member id: 1003 alice (platform 组), 1010 carol, 1011 dave, 1002 alice (研发中心), 1012 erin (disabled).
  return [
    mk(1003, 4, { daily_usage_usd: 4.5, weekly_usage_usd: 31.2, monthly_usage_usd: 88.8, notes: '研发月度', daily_window_start: iso(now - 3 * 3600000), weekly_window_start: iso(now - 2 * DAY), monthly_window_start: iso(now - 10 * DAY) }),
    mk(1010, 4, { starts_at: iso(now - 40 * DAY), expires_at: iso(now - 10 * DAY), status: 'expired', created_at: iso(now - 40 * DAY), assigned_at: iso(now - 40 * DAY), monthly_usage_usd: 120 }),
    mk(1010, 5, { monthly_usage_usd: 20.25, monthly_window_start: iso(now - 5 * DAY), expires_at: iso(now + 3 * DAY) }),
    mk(1011, 4, { deleted_at: iso(now - 2 * DAY), monthly_usage_usd: 9, notes: '误分配' }),
    mk(1002, 5, { status: 'suspended', monthly_usage_usd: 1.5 })
  ]
}

export function resetSubscriptionData(): void {
  subscriptionGroups = seedSubscriptionGroups()
  replays = new Map()
  backoff = 0
  seq = 1
  rows = seed()
}
resetSubscriptionData()

/** Test hook: the rows as the server holds them. */
export const mockSubscriptionRows = (): Row[] => rows
/** Test hook: add a row directly. */
export function mockAddSubscription(over: Partial<Row> & { user_id: number; group_id: number }): Row {
  const now = nowMs()
  const row: Row = {
    id: seq++,
    starts_at: iso(now),
    expires_at: iso(now + 30 * DAY),
    status: 'active',
    daily_window_start: null,
    weekly_window_start: null,
    monthly_window_start: null,
    daily_usage_usd: 0,
    weekly_usage_usd: 0,
    monthly_usage_usd: 0,
    created_at: iso(now),
    updated_at: iso(now),
    assigned_by: 1001,
    assigned_at: iso(now),
    notes: '',
    deleted_at: null,
    ...over
  }
  rows = [row, ...rows]
  return row
}

/** The active subscriptions of an upstream user, as `GET /subscriptions/summary` lists them. */
export function mockActiveSubscriptionsOf(userId: number): Array<{ id: number; group_id: number; group_name: string; status: string; expires_at: string; monthly_used_usd?: number; monthly_limit_usd?: number }> {
  return rows
    .filter((r) => r.user_id === userId && !r.deleted_at && r.status === 'active' && Date.parse(r.expires_at) > nowMs())
    .map((r) => {
      const g = MOCK_ADMIN_GROUPS().find((x) => x.id === r.group_id)
      return { id: r.id, group_id: r.group_id, group_name: g?.name ?? `#${r.group_id}`, status: 'active', expires_at: r.expires_at, monthly_used_usd: r.monthly_usage_usd, ...(g?.monthly_limit_usd != null ? { monthly_limit_usd: g.monthly_limit_usd } : {}) }
    })
}

const groupOf = (id: number): AdminGroup | undefined => MOCK_ADMIN_GROUPS().find((g) => g.id === id)

/** dto.AdminUserSubscription of a row: `revoked` is its display status, an elapsed `active` one reads `expired`. */
function view(r: Row): AdminSubscription {
  const { deleted_at, ...rest } = r
  const g = groupOf(r.group_id)
  const status = deleted_at ? 'revoked' : r.status === 'active' && Date.parse(r.expires_at) <= nowMs() ? 'expired' : r.status
  return { ...rest, status, revoked_at: deleted_at, group: g ? { id: g.id, name: g.name, platform: g.platform, status: g.status, subscription_type: g.subscription_type, daily_limit_usd: g.daily_limit_usd, weekly_limit_usd: g.weekly_limit_usd, monthly_limit_usd: g.monthly_limit_usd } : null }
}

const q = (c: Req): Record<string, string> => (c.params ?? {}) as Record<string, string>
const headerOf = (c: Req, name: string): string => {
  const h = c.headers as { get?: (n: string) => unknown } & Record<string, unknown>
  return String((typeof h?.get === 'function' ? h.get(name) : h?.[name]) ?? '')
}

export function subscriptionRoutes(ctx: SubscriptionCtx): Record<string, Handler> {
  const admin = (c: Req): void => {
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
  }
  const idOf = (c: Req): number => {
    const m = /\/admin\/subscriptions\/(\d+)/.exec(String(c.url ?? ''))
    if (!m) ctx.fail(400, 'BAD_REQUEST', 'Invalid subscription ID')
    return Number(m[1])
  }
  const byId = (id: number, withDeleted = false): Row => {
    const r = rows.find((x) => x.id === id && (withDeleted || !x.deleted_at))
    if (!r) ctx.fail(404, 'SUBSCRIPTION_NOT_FOUND', 'subscription not found')
    return r
  }
  /** A user that does not exist is not checked first: the insert fails on the foreign key (a bare 500 for one assignment). */
  const knownUser = (id: number): void => {
    if (!mockAllUsageMembers().some((m) => m.native_user_id === id)) ctx.fail(500, '', 'internal error')
  }
  /** How the service writes a failure of one user of a bulk assignment into `errors` (an `infraerrors` value prints so). */
  const bulkLine = (id: number, e: unknown): string => {
    const err = e as { status?: number; reason?: string; message?: string; extra?: { metadata?: Record<string, string> } }
    if (err.status === 500 && !err.reason) return `user ${id}: ent: constraint failed: pq: insert or update on table "user_subscriptions" violates foreign key constraint "user_subscriptions_user_id_fkey"`
    const meta = Object.entries(err.extra?.metadata ?? {}).map(([k, v]) => `${k}:${v}`).join(' ')
    return `user ${id}: error: code=${err.status} reason="${err.reason}" message="${err.message}" metadata=map[${meta}]`
  }
  const days = (v: unknown): number => {
    const n = typeof v === 'number' ? v : 0
    return n <= 0 ? 30 : Math.min(n, MAX_DAYS)
  }
  const cap = (ms: number): number => Math.min(ms, MAX_EXPIRES)

  /** service.assignSubscriptionWithReuse: [row, reused]. */
  function assignOne(userId: number, groupId: number, validity: number, notes: string): [Row, boolean] {
    const g = groupOf(groupId)
    if (!g) ctx.fail(404, 'GROUP_NOT_FOUND', 'group not found')
    if (g.subscription_type !== 'subscription') ctx.fail(400, 'GROUP_NOT_SUBSCRIPTION_TYPE', 'group is not a subscription type')
    const existing = rows.find((r) => r.user_id === userId && r.group_id === groupId && !r.deleted_at)
    const n = days(validity)
    const now = nowMs()
    if (existing) {
      const lapsed = existing.status === 'expired' || (existing.status !== 'suspended' && Date.parse(existing.expires_at) <= now)
      if (lapsed) {
        // renewedSubscriptionTerm: a new term starts now, the windows start over and their usage is zero; a note
        // that differs from the old one is appended.
        const startOfDay = new Date(now)
        startOfDay.setHours(0, 0, 0, 0)
        existing.starts_at = iso(now)
        existing.expires_at = iso(cap(now + n * DAY))
        existing.status = 'active'
        existing.daily_window_start = iso(startOfDay.getTime())
        existing.weekly_window_start = iso(now)
        existing.monthly_window_start = iso(now)
        existing.daily_usage_usd = 0
        existing.weekly_usage_usd = 0
        existing.monthly_usage_usd = 0
        if (notes.trim() && notes.trim() !== existing.notes.trim()) existing.notes = existing.notes ? `${existing.notes}\n${notes.trim()}` : notes.trim()
        existing.updated_at = iso(now)
        return [existing, true]
      }
      if (Date.parse(existing.expires_at) !== cap(Date.parse(existing.starts_at) + n * DAY)) ctx.fail(409, 'SUBSCRIPTION_ASSIGN_CONFLICT', 'subscription exists but request conflicts with existing assignment semantics', { metadata: { conflict_reason: 'validity_days_mismatch' } })
      if (existing.notes.trim() !== notes.trim()) ctx.fail(409, 'SUBSCRIPTION_ASSIGN_CONFLICT', 'subscription exists but request conflicts with existing assignment semantics', { metadata: { conflict_reason: 'notes_mismatch' } })
      return [existing, true]
    }
    const row: Row = {
      id: seq++,
      user_id: userId,
      group_id: groupId,
      starts_at: iso(now),
      expires_at: iso(cap(now + n * DAY)),
      status: 'active',
      daily_window_start: null,
      weekly_window_start: null,
      monthly_window_start: null,
      daily_usage_usd: 0,
      weekly_usage_usd: 0,
      monthly_usage_usd: 0,
      created_at: iso(now),
      updated_at: iso(now),
      assigned_by: 1001,
      assigned_at: iso(now),
      notes,
      deleted_at: null
    }
    rows = [row, ...rows]
    return [row, false]
  }

  return {
    'GET /admin/groups/all': (c) => {
      admin(c)
      return MOCK_ADMIN_GROUPS()
    },
    'GET /admin/subscriptions': (c): PaginatedResponse<AdminSubscription> => {
      admin(c)
      const p = q(c)
      const now = nowMs()
      let list = rows.slice()
      if (p.user_id && /^\d+$/.test(p.user_id)) list = list.filter((r) => r.user_id === Number(p.user_id))
      if (p.group_id && /^\d+$/.test(p.group_id)) list = list.filter((r) => r.group_id === Number(p.group_id))
      // Without a status (or `revoked`) the soft-deleted rows are in; with any other they are out.
      switch (p.status ?? '') {
        case '':
          break
        case 'active':
          list = list.filter((r) => !r.deleted_at && r.status === 'active' && Date.parse(r.expires_at) > now)
          break
        case 'expired':
          list = list.filter((r) => !r.deleted_at && (r.status === 'expired' || (r.status === 'active' && Date.parse(r.expires_at) <= now)))
          break
        case 'revoked':
          list = list.filter((r) => !!r.deleted_at)
          break
        default:
          list = list.filter((r) => !r.deleted_at && r.status === p.status)
      }
      const field = p.sort_by === 'expires_at' ? 'expires_at' : p.sort_by === 'status' ? 'status' : 'created_at'
      const dir = p.sort_order === 'asc' && p.sort_by ? 1 : -1
      list.sort((a, b) => (a[field] < b[field] ? -1 : a[field] > b[field] ? 1 : a.id - b.id) * dir)
      const num = (v: string | undefined, d: number): number => (v !== undefined && /^\d+$/.test(v) && Number(v) > 0 ? Number(v) : d)
      const page = num(p.page, 1)
      const size = Math.min(num(p.page_size, 20), 100)
      return { items: list.slice((page - 1) * size, page * size).map(view), total: list.length, page, page_size: size, pages: Math.max(1, Math.ceil(list.length / size)) }
    },
    'POST /admin/subscriptions/assign': (c, raw) => {
      admin(c)
      const b = (raw ?? {}) as { user_id?: number; group_id?: number; validity_days?: number; notes?: string }
      if (!b.user_id || !b.group_id) ctx.fail(400, 'BAD_REQUEST', 'Invalid request: user_id and group_id are required')
      if (typeof b.validity_days === 'number' && b.validity_days > MAX_DAYS) ctx.fail(400, 'BAD_REQUEST', 'Invalid request: validity_days')
      knownUser(b.user_id)
      return view(assignOne(b.user_id, b.group_id, b.validity_days ?? 0, b.notes ?? '')[0])
    },
    'POST /admin/subscriptions/bulk-assign': (c, raw): BulkAssignResult => {
      admin(c)
      const b = (raw ?? {}) as { user_ids?: number[]; group_id?: number; validity_days?: number; notes?: string }
      if (!Array.isArray(b.user_ids) || b.user_ids.length < 1 || b.user_ids.length > 100 || !b.group_id) ctx.fail(400, 'BAD_REQUEST', 'Invalid request: user_ids must hold 1 to 100 ids')
      if (typeof b.validity_days === 'number' && b.validity_days > MAX_DAYS) ctx.fail(400, 'BAD_REQUEST', 'Invalid request: validity_days')
      const out: BulkAssignResult = { success_count: 0, created_count: 0, reused_count: 0, failed_count: 0, subscriptions: [], errors: [], statuses: {} }
      for (const id of b.user_ids) {
        try {
          knownUser(id)
          const [row, reused] = assignOne(id, b.group_id!, b.validity_days ?? 0, b.notes ?? '')
          out.success_count++
          out.subscriptions.push(view(row))
          if (reused) {
            out.reused_count++
            out.statuses![String(id)] = 'reused'
          } else {
            out.created_count++
            out.statuses![String(id)] = 'created'
          }
        } catch (e) {
          out.failed_count++
          out.errors.push(bulkLine(id, e))
          out.statuses![String(id)] = 'failed'
        }
      }
      return out
    },
    'POST /admin/subscriptions/:id/extend': (c, raw) => {
      admin(c)
      const id = idOf(c)
      const b = (raw ?? {}) as { days?: number }
      if (typeof b.days !== 'number' || b.days === 0 || b.days < -MAX_DAYS || b.days > MAX_DAYS || !Number.isInteger(b.days)) ctx.fail(400, 'BAD_REQUEST', 'Invalid request: days')
      // The idempotency executor (observe-only by default: a key is optional): a key already answered replays the
      // answer without applying again, for another payload it is a conflict; a key may be told to wait.
      const key = headerOf(c, 'Idempotency-Key')
      const payload = JSON.stringify({ id, days: b.days })
      if (backoff > 0) {
        backoff--
        ctx.fail(409, 'IDEMPOTENCY_RETRY_BACKOFF', 'idempotent request is in retry backoff window', { headers: { 'Retry-After': '2' } })
      }
      const seen = key ? replays.get(key) : undefined
      if (seen) {
        if (seen.payload !== payload) ctx.fail(409, 'IDEMPOTENCY_KEY_CONFLICT', 'idempotency key reused with different payload')
        return seen.answer
      }
      const r = byId(id)
      const now = nowMs()
      const expired = Date.parse(r.expires_at) <= now
      if (expired && b.days < 0) ctx.fail(400, 'CANNOT_SHORTEN_EXPIRED', 'cannot shorten an expired subscription')
      const next = cap((expired ? now : Date.parse(r.expires_at)) + b.days * DAY)
      if (next <= now) ctx.fail(400, 'ADJUST_WOULD_EXPIRE', 'adjustment would result in expired subscription (remaining days must be > 0)')
      r.expires_at = iso(next)
      if (r.status === 'expired') r.status = 'active'
      r.updated_at = iso(now)
      const answer = view(r)
      if (key) replays.set(key, { payload, answer })
      return answer
    },
    'POST /admin/subscriptions/:id/reset-quota': (c, raw) => {
      admin(c)
      const b = (raw ?? {}) as { daily?: boolean; weekly?: boolean; monthly?: boolean }
      if (!b.daily && !b.weekly && !b.monthly) ctx.fail(400, 'BAD_REQUEST', "At least one of 'daily', 'weekly', or 'monthly' must be true")
      const r = byId(idOf(c))
      if (b.daily) {
        r.daily_usage_usd = 0
        r.daily_window_start = null
      }
      if (b.weekly) {
        r.weekly_usage_usd = 0
        r.weekly_window_start = null
      }
      if (b.monthly) {
        r.monthly_usage_usd = 0
        r.monthly_window_start = null
      }
      r.updated_at = iso(nowMs())
      return view(r)
    },
    'POST /admin/subscriptions/:id/revoke': (c) => {
      admin(c)
      const r = byId(idOf(c))
      r.deleted_at = iso(nowMs())
      return { message: 'Subscription revoked successfully' }
    },
    'POST /admin/subscriptions/:id/restore': (c) => {
      admin(c)
      const r = byId(idOf(c), true)
      if (!r.deleted_at) ctx.fail(409, 'SUBSCRIPTION_NOT_REVOKED', 'subscription is not revoked')
      if (rows.some((x) => x.id !== r.id && !x.deleted_at && x.user_id === r.user_id && x.group_id === r.group_id)) ctx.fail(409, 'SUBSCRIPTION_RESTORE_CONFLICT', 'subscription already exists for this user and group')
      r.deleted_at = null
      if (r.status === 'active' && Date.parse(r.expires_at) <= nowMs()) r.status = 'expired'
      r.updated_at = iso(nowMs())
      return view(r)
    }
  }
}
