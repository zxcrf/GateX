/**
 * Mock of the member's own call records (backend/internal/handler/usage_handler.go):
 * GET /usage, /usage/stats, /usage/:id, /usage/errors, /usage/errors/:id. Records are generated
 * deterministically per member (57 calls, one every 3 hours back from "now"; 14 failed requests).
 * Filters and paging follow the server: the end day is inclusive, `page_size` at most 1000 (100 for errors),
 * `/usage/errors` answers 403 while the administrator has the error view switched off.
 */
import type { PaginatedResponse } from '../types'
import type { UsageErrorDetail, UsageErrorRow, UsageRecord, UsageStats } from '../usageRecords'
import { browserZone, dayText, isZone, wallOf } from '@/utils/zoned'
import { GROUPS, keysOf } from './userData'

export interface UsageCtx {
  memberId: (c: Req) => number
  fail: (status: number, reason: string, message: string) => never
}
interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

const HOUR = 3600000
const MODELS = ['gpt-4o', 'claude-sonnet-4', 'gemini-2.5-pro']
const REQUEST_TYPES = ['sync', 'stream', 'stream', 'ws_v2']
const COUNT = 57
const ERROR_COUNT = 14

let errorViewAllowed = true

/** The administrator's switch allow_user_view_error_requests (default on in the mock; off answers 403). */
export function setMockUserErrorView(on: boolean): void {
  errorViewAllowed = on
}

/** The switch as GET /settings/public reports it. */
export const mockUserErrorViewAllowed = (): boolean => errorViewAllowed

/** Test hook: the stats of these API keys answer 500 (a read per key can fail on its own). */
let failingKeyStats = new Set<number>()
export function setMockFailingKeyStats(ids: number[] | 'all'): void {
  failingKeyStats = ids === 'all' ? new Set([-1]) : new Set(ids)
}

export function resetUsageRecords(): void {
  errorViewAllowed = true
  failingKeyStats = new Set()
}

/**
 * The conversations of the generated calls (session_id, the id a chat client sends with every call): the newest
 * seven calls are one chat (`chat-<member>`, turn 1 the oldest), calls 21 to 25 one coding session
 * (`cli-<member>`); the rest carry none.
 */
export const MOCK_SESSIONS = [
  { prefix: 'chat', first: 0, last: 6 },
  { prefix: 'cli', first: 20, last: 24 }
] as const

/** The session of call `i` (0 = newest) of a member, with its turn in it (1 = the oldest); null when it has none. */
export function mockSessionOf(memberId: number, i: number): { id: string; turn: number } | null {
  const s = MOCK_SESSIONS.find((x) => i >= x.first && i <= x.last)
  return s ? { id: `${s.prefix}-${memberId}`, turn: s.last - i + 1 } : null
}

const num = (v: string | undefined): number => (v !== undefined && /^\d+$/.test(v) ? Number(v) : NaN)
const q = (c: Req) => (c.params ?? {}) as Record<string, string>
const idOf = (c: Req): number => Number(/\/(\d+)$/.exec(String(c.url))?.[1])

function records(memberId: number): UsageRecord[] {
  const keys = keysOf(memberId)
  const now = Date.now()
  return Array.from({ length: COUNT }, (_, i) => {
    const input = 800 + ((i * 373) % 4000)
    const output = 120 + ((i * 211) % 1800)
    const cacheRead = i % 3 === 0 ? 400 + ((i * 97) % 900) : 0
    const cost = Number(((input * 2.5 + output * 10) / 1e6).toFixed(6))
    // Some calls carry images (every tenth from the fifth, an image answer every twentieth): billing prices their
    // tokens apart, so the text input / output cost is what is left. The image tokens stay inside the counts, and the
    // parts still add up to the total.
    const imageIn = i % 10 === 4 ? Math.round(input * 0.6) : 0
    const imageOut = i % 20 === 4 ? Math.round(output * 0.5) : 0
    const inputCost = Number((((input - imageIn) * 2.5) / 1e6).toFixed(6))
    const outputCost = Number((((output - imageOut) * 10) / 1e6).toFixed(6))
    const imageOutCost = Number(((imageOut * 10) / 1e6).toFixed(6))
    const imageInCost = imageIn > 0 ? Number((cost - inputCost - outputCost - imageOutCost).toFixed(6)) : 0
    const key = keys.length ? keys[i % keys.length] : null
    const type = REQUEST_TYPES[i % REQUEST_TYPES.length]
    return {
      id: memberId * 1000 + i + 1,
      request_id: `req_${memberId}_${String(i + 1).padStart(4, '0')}`,
      api_key_id: key?.id ?? 0,
      group_id: key?.group_id ?? null,
      model: MODELS[i % MODELS.length],
      service_tier: null,
      reasoning_effort: i % 5 === 0 ? 'high' : null,
      inbound_endpoint: '/v1/chat/completions',
      upstream_endpoint: '/v1/responses',
      input_tokens: input,
      output_tokens: output,
      cache_creation_tokens: i % 7 === 0 ? 256 : 0,
      cache_read_tokens: cacheRead,
      input_cost: inputCost,
      output_cost: outputCost,
      cache_creation_cost: 0,
      cache_read_cost: 0,
      image_input_tokens: imageIn,
      image_input_cost: imageInCost,
      image_output_tokens: imageOut,
      image_output_cost: imageOutCost,
      total_cost: cost,
      actual_cost: Number((cost * 1.2).toFixed(6)),
      rate_multiplier: 1.2,
      billing_type: i % 4 === 3 ? 1 : 0,
      billing_mode: 'token',
      request_type: type,
      stream: type === 'stream',
      duration_ms: 400 + ((i * 137) % 9000),
      first_token_ms: 120 + ((i * 53) % 900),
      image_count: 0,
      user_agent: 'mock-client/1.0',
      ip_address: '203.0.113.7',
      session_id: mockSessionOf(memberId, i)?.id ?? null,
      created_at: new Date(now - i * 3 * HOUR).toISOString(),
      api_key: key ? { id: key.id, name: key.name } : null,
      // The real endpoint embeds the caller's own upstream user in every row.
      user: { id: 1000 + memberId, email: `member-${memberId}@upstream.invalid` },
      group: null
    }
  })
}

/** The generated failed requests of a member row (the error-records body of teamUsageData.ts). */
export const mockErrorsOf = (memberId: number): UsageErrorDetail[] => errors(memberId)

/** The generated records of a member row (teamUsageData.ts builds the team and platform lists from them). */
export const mockRecordsOf = (memberId: number): UsageRecord[] => records(memberId)

const CATEGORIES: Array<[string, number]> = [
  ['auth', 401],
  ['rate_limit', 429],
  ['upstream', 502],
  ['quota', 402],
  ['invalid_request', 400],
  ['internal', 500],
  ['other', 503]
]

function errors(memberId: number): UsageErrorDetail[] {
  const keys = keysOf(memberId)
  const now = Date.now()
  return Array.from({ length: ERROR_COUNT }, (_, i) => {
    const [category, status] = CATEGORIES[i % CATEGORIES.length]
    const key = keys.length ? keys[i % keys.length] : null
    return {
      id: memberId * 1000 + i + 1,
      created_at: new Date(now - (i * 5 + 1) * HOUR).toISOString(),
      model: MODELS[i % MODELS.length],
      inbound_endpoint: '/v1/chat/completions',
      status_code: status,
      category,
      platform: 'openai',
      message: `mock error ${i + 1}: ${category}`,
      key_name: key?.name ?? 'deleted-key',
      key_deleted: !key,
      client_ip: '203.0.113.7',
      stream: i % 2 === 0,
      user_agent: 'mock-client/1.0',
      error_body: JSON.stringify({ error: { type: category, message: `mock error ${i + 1}` } }),
      upstream_status_code: category === 'upstream' ? 500 : undefined
    }
  })
}

/** The zone a request's days are cut in: its `timezone` (the browser's unless the page names the server's). */
const zoneOf = (p: Record<string, string>): string => (isZone(p.timezone) ? p.timezone : browserZone())

/** `YYYY-MM-DD` day bounds in the request's zone: the end day is inclusive (the server adds one day). */
function inRange(iso: string, from: string | undefined, to: string | undefined, zone: string): boolean {
  const day = dayText(Date.parse(iso), zone)
  return (!from || day >= from) && (!to || day <= to)
}

function filterRecords(memberId: number, p: Record<string, string>): UsageRecord[] {
  return records(memberId).filter(
    (r) =>
      inRange(r.created_at, p.start_date, p.end_date, zoneOf(p)) &&
      (!p.api_key_id || r.api_key_id === Number(p.api_key_id)) &&
      (!p.group_id || r.group_id === Number(p.group_id)) &&
      (!p.model || r.model === p.model) &&
      (!p.request_type || r.request_type === p.request_type) &&
      (p.billing_type === undefined || p.billing_type === '' || r.billing_type === Number(p.billing_type))
  )
}

/** The bucket key upstream's trend uses: `YYYY-MM-DD HH:00` by hour, `YYYY-MM-DD` by day. */
const bucketKey = (iso: string, hourly: boolean, zone: string): string => {
  const ms = Date.parse(iso)
  return hourly ? `${dayText(ms, zone)} ${String(wallOf(ms, zone).h).padStart(2, '0')}:00` : dayText(ms, zone)
}

function sums(list: UsageRecord[]) {
  const sum = (f: (r: UsageRecord) => number) => list.reduce((s, r) => s + f(r), 0)
  const r6 = (v: number) => Number(v.toFixed(6))
  return {
    requests: list.length,
    input_tokens: sum((r) => r.input_tokens),
    output_tokens: sum((r) => r.output_tokens),
    cache_creation_tokens: sum((r) => r.cache_creation_tokens),
    cache_read_tokens: sum((r) => r.cache_read_tokens),
    total_tokens: sum((r) => r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens),
    cost: r6(sum((r) => r.total_cost)),
    actual_cost: r6(sum((r) => r.actual_cost))
  }
}

/** The split by requested model, most tokens first. */
function modelStats(rows: UsageRecord[]) {
  const by = new Map<string, UsageRecord[]>()
  for (const r of rows) by.set(r.model, [...(by.get(r.model) ?? []), r])
  return [...by.entries()].map(([model, list]) => ({ model, ...sums(list) })).sort((a, b) => b.total_tokens - a.total_tokens)
}

export function usageRecordsRoutes(ctx: UsageCtx): Record<string, Handler> {
  const bad = (m: string): never => ctx.fail(400, 'INVALID_REQUEST', m)
  return {
    'GET /usage': (c): PaginatedResponse<UsageRecord> => {
      const p = q(c)
      const memberId = ctx.memberId(c)
      if (p.billing_type !== undefined && p.billing_type !== '' && !/^\d+$/.test(p.billing_type)) bad('Invalid billing_type')
      if (p.request_type && !['unknown', 'sync', 'stream', 'ws_v2', 'cyber', 'live'].includes(p.request_type)) bad('invalid request_type')
      const rows = filterRecords(memberId, p)
      if (p.sort_order === 'asc') rows.reverse()
      const size = num(p.page_size) > 0 && num(p.page_size) <= 1000 ? num(p.page_size) : 20
      const page = num(p.page) > 0 ? num(p.page) : 1
      return { items: rows.slice((page - 1) * size, page * size), total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
    },
    'GET /usage/stats': (c): UsageStats => {
      const keyId = Number(q(c).api_key_id)
      if (q(c).api_key_id && (failingKeyStats.has(-1) || failingKeyStats.has(keyId))) ctx.fail(500, 'INTERNAL_ERROR', 'mock: this key\'s stats failed')
      const rows = filterRecords(ctx.memberId(c), q(c))
      const sum = (f: (r: UsageRecord) => number) => rows.reduce((s, r) => s + f(r), 0)
      return {
        total_requests: rows.length,
        total_input_tokens: sum((r) => r.input_tokens),
        total_output_tokens: sum((r) => r.output_tokens),
        total_cache_tokens: sum((r) => r.cache_creation_tokens + r.cache_read_tokens),
        total_cache_creation_tokens: sum((r) => r.cache_creation_tokens),
        total_cache_read_tokens: sum((r) => r.cache_read_tokens),
        total_tokens: sum((r) => r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens),
        total_cost: Number(sum((r) => r.total_cost).toFixed(6)),
        total_actual_cost: Number(sum((r) => r.actual_cost).toFixed(6)),
        average_duration_ms: rows.length ? sum((r) => r.duration_ms ?? 0) / rows.length : 0
      }
    },
    // handler.UsageHandler.DashboardModels: the member's own model split of the days (only model_source=requested).
    'GET /usage/dashboard/models': (c) => {
      const p = q(c)
      if (p.model_source && p.model_source !== 'requested') bad('Invalid model_source, user usage only supports requested')
      return { models: modelStats(filterRecords(ctx.memberId(c), p)), start_date: p.start_date, end_date: p.end_date }
    },
    // handler.UsageHandler.DashboardSnapshotV2: trend (buckets with rows only), models and groups, each by its include_* flag.
    'GET /usage/dashboard/snapshot-v2': (c) => {
      const p = q(c)
      // The wire carries text, read by Go's strconv.ParseBool: 1, t, T, TRUE, true, True are true; 0, f, F, FALSE, false, False are false.
      const flag = (k: string): string => String((p as Record<string, unknown>)[k] ?? '').trim()
      const TRUE = ['1', 't', 'T', 'TRUE', 'true', 'True']
      const FALSE = ['0', 'f', 'F', 'FALSE', 'false', 'False']
      for (const k of ['include_trend', 'include_model_stats', 'include_group_stats']) if (flag(k) !== '' && ![...TRUE, ...FALSE].includes(flag(k))) bad(`Invalid ${k} value, use true or false`)
      const on = (k: string, fallback: boolean): boolean => (flag(k) === '' ? fallback : TRUE.includes(flag(k)))
      const rows = filterRecords(ctx.memberId(c), p)
      const hourly = p.granularity === 'hour'
      const out: Record<string, unknown> = { generated_at: new Date().toISOString(), start_date: p.start_date, end_date: p.end_date, granularity: hourly ? 'hour' : 'day' }
      if (on('include_trend', true)) {
        const buckets = new Map<string, UsageRecord[]>()
        for (const r of rows) {
          const key = bucketKey(r.created_at, hourly, zoneOf(p))
          buckets.set(key, [...(buckets.get(key) ?? []), r])
        }
        out.trend = [...buckets.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([date, list]) => ({ date, ...sums(list) }))
      }
      if (on('include_model_stats', true)) out.models = modelStats(rows)
      if (on('include_group_stats', false)) {
        const byGroup = new Map<number, UsageRecord[]>()
        for (const r of rows) if (r.group_id) byGroup.set(r.group_id, [...(byGroup.get(r.group_id) ?? []), r])
        out.groups = [...byGroup.entries()].map(([group_id, list]) => {
          const s = sums(list)
          return { group_id, group_name: GROUPS.find((g) => g.id === group_id)?.name ?? '', requests: s.requests, total_tokens: s.total_tokens, cost: s.cost, actual_cost: s.actual_cost }
        })
      }
      return out
    },
    'GET /usage/errors': (c): PaginatedResponse<UsageErrorRow> => {
      const memberId = ctx.memberId(c)
      if (!errorViewAllowed) ctx.fail(403, '', 'Error requests view is disabled')
      const p = q(c)
      const rows = errors(memberId)
        .filter(
          (e) =>
            inRange(e.created_at, p.start_date, p.end_date, zoneOf(p)) &&
            (!p.api_key_id || keysOf(memberId).some((k) => k.id === Number(p.api_key_id) && k.name === e.key_name)) &&
            (!p.model || e.model === p.model) &&
            (!p.status_code || e.status_code === Number(p.status_code)) &&
            (!p.category || e.category === p.category)
        )
        .map(({ error_body: _b, upstream_status_code: _u, ...row }) => (void _b, void _u, row))
      const size = Math.min(num(p.page_size) > 0 ? num(p.page_size) : 20, 100)
      const page = num(p.page) > 0 ? num(p.page) : 1
      return { items: rows.slice((page - 1) * size, page * size), total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
    },
    'GET /usage/errors/:id': (c): UsageErrorDetail => {
      const memberId = ctx.memberId(c)
      if (!errorViewAllowed) ctx.fail(403, '', 'Error requests view is disabled')
      const row = errors(memberId).find((e) => e.id === idOf(c))
      if (!row) ctx.fail(404, 'NOT_FOUND', 'error request not found')
      return row as UsageErrorDetail
    },
    'GET /usage/:id': (c): UsageRecord => {
      const memberId = ctx.memberId(c)
      const id = idOf(c)
      if (Math.floor((id - 1) / 1000) !== memberId) ctx.fail(403, '', 'Not authorized to access this record')
      const row = records(memberId).find((r) => r.id === id)
      if (!row) ctx.fail(404, 'USAGE_LOG_NOT_FOUND', 'usage log not found')
      return row as UsageRecord
    }
  }
}
