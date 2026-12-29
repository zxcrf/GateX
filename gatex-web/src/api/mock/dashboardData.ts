/**
 * Mock of the platform dashboard reads: upstream's (GET /admin/dashboard/trend) and GateX's
 * (GET /gatex/admin/dashboard/latency-summary, latency-trend, models, ranking), and upstream's
 * GET /admin/users/:id/api-keys.
 *
 * All are computed from ONE set of request rows (a few requests at :20 past 09, 10 and 15 o'clock of every day), laid
 * out on the wall clock of the SERVER's zone (mock/zone.ts: the zone it reports as `server_timezone`), so the two
 * sides agree the way the real ones do over usage_logs and a browser in another zone sees the same buckets. The
 * contracts are the servers':
 *  - upstream (handler/admin/dashboard_handler.go parseTimeRange): only `start_date`/`end_date` as `YYYY-MM-DD` (anything
 *    else is the last seven days), WHOLE days in the request's `timezone`, the end day included; a bucket is returned only
 *    when it has rows; hour buckets are `YYYY-MM-DD HH:00`, day buckets `YYYY-MM-DD`, both on the server's clock.
 *  - GateX (gatex/httpapi/handlers_dashboard.go, usage/dashboard.go): `timezone` must name a zone, `start_time`/`end_time`
 *    both required (RFC 3339 with seconds, or `YYYY-MM-DD[T ]HH:mm`, or `YYYY-MM-DD`, read in `timezone`), the half-open
 *    range [start, end), at most 93 days, hourly buckets at most 7 days, minute buckets (`YYYY-MM-DD HH:mm`) at most 24
 *    hours; usage-trend is upstream's trend points over that range; the model filter is the raw column; only buckets
 *    with rows; models and the ranking take user_id/api_key_id/model filters (the ranking ignores user_id); sort_by
 *    cost|requests|tokens, limit 1..50 (default 12); 403 unless the caller is the platform administrator.
 */
import { dayText, inputText, isZone, parseWall, wallOf, wallToMs } from '@/utils/zoned'
import { mergeBuckets } from '@/views/dashboard/southMetrics'
import type { UserLatency } from '../types'
import { activeMembers, errorSummary, liveDashboard, modelProviders, providerDetail } from './providersData'
import { mockServerZone } from './zone'
import { mockTeamOf } from './teamData'
import { userPerformance } from './userPerformanceData'
import { maskKey, NO_LATENCY, rankAnswer, rankMetrics, rankQuery, type MockRankDirectory, type MockRankRow } from './rankingData'
import { pivotAnswer, pivotCut, pivotQuery, pivotWindow, type PivotDirectory } from './pivotData'
import { GROUPS, keyApps } from './userData'

type Req = { url?: string; headers: unknown; params?: unknown }
type Handler = (config: Req, body: unknown) => unknown

export interface DashboardCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string) => never
  /** The live member rows and their keys (teamData.ts), for the ranking; none when absent. */
  directory?: () => MockRankDirectory
}

const q = (c: Req) => (c.params ?? {}) as Record<string, string | number | undefined>
const pad = (n: number): string => String(n).padStart(2, '0')
const hourKey = (ms: number, zone: string): string => `${dayText(ms, zone)} ${pad(wallOf(ms, zone).h)}:00`
const minuteKey = (ms: number, zone: string): string => inputText(ms, zone).replace('T', ' ')

/** GateX's trend buckets. */
export type MockGranularity = 'day' | 'hour' | 'minute'
/** The bucket key of an instant, as TO_CHAR writes it on the server's clock. */
const keyOf = (ms: number, zone: string, g: MockGranularity): string => (g === 'minute' ? minuteKey(ms, zone) : g === 'hour' ? hourKey(ms, zone) : dayText(ms, zone))

/** An instant as the server reads it: RFC 3339 (seconds required, as Go's), or a wall-clock text in `zone`. */
export function wall(raw: string, zone: string): number | null {
  if (/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/.test(raw)) {
    const t = Date.parse(raw)
    return Number.isNaN(t) ? null : t
  }
  return parseWall(raw, zone)
}

/** Who made the requests: three people of the seed and one upstream user that is no GateX member row. */
export const MOCK_USERS: Record<number, { email: string; username: string }> = {
  1002: { email: 'rd-alice@gatex.dev', username: 'Alice' },
  1004: { email: 'rd-bob@gatex.dev', username: 'Bob' },
  1001: { email: 'admin@gatex.dev', username: 'Admin' },
  9001: { email: 'legacy@upstream.invalid', username: '' }
}
/** Their API keys (name by id). */
/** The application name and the group a mock key was given (the pivot's app and group dimensions). */
export const MOCK_KEYS: Record<number, { user: number; name: string; status: string; deleted?: boolean; app?: string; group?: number }> = {
  // The statuses are upstream's (service/api_key.go: active, disabled, quota_exhausted, expired).
  11: { user: 1002, name: 'Alice 主密钥', status: 'active', app: '数据分析', group: 1 },
  12: { user: 1002, name: 'Alice 脚本', status: 'disabled', group: 2 },
  13: { user: 1002, name: 'Alice 试用', status: 'quota_exhausted', app: '客服机器人', group: 3 },
  14: { user: 1002, name: 'Alice 旧版 &amp; 备份', status: 'expired' },
  21: { user: 1004, name: 'Bob 密钥', status: 'active', app: '知识库助手', group: 2 },
  1: { user: 1001, name: 'Admin 密钥', status: 'active', group: 1 },
  91: { user: 9001, name: '旧密钥', status: 'active', deleted: true }
}

export interface Row {
  at: number
  user: number
  key: number
  model: string
  /** The name the model was mapped to, when it was (kept in the table's `upstream_model`; no dashboard read groups or filters by it). */
  upstreamModel?: string
  input: number
  output: number
  cacheCreation: number
  cacheRead: number
  cost: number
  actual: number
  /** First-token and total time in ms; the first token is 0 for a request that was not streamed. */
  ttft: number
  duration: number
  stream: boolean
}

const SLOTS = [9, 10, 15]
const TEMPLATES: Array<Omit<Row, 'at'>> = [
  { user: 1002, key: 11, model: 'claude-sonnet-4-5', input: 4000, output: 1000, cacheCreation: 0, cacheRead: 6000, cost: 1.2, actual: 1, ttft: 300, duration: 2300, stream: true },
  { user: 1004, key: 21, model: 'gpt-5', input: 3000, output: 800, cacheCreation: 0, cacheRead: 0, cost: 0.8, actual: 0.6, ttft: 500, duration: 3100, stream: true },
  // A mapped model, as the real table records it (walk-through, usage_logs): `model` (and requested_model) is the name the client
  // asked for, `claude-haiku-4-5`; the name it was mapped to, `claude-haiku-4-5-20251001`, is in `upstream_model` only.
  // GateX groups and filters by the `model` column everywhere, so the dashboard knows this row by the requested name and
  // a filter by the mapped name finds nothing.
  { user: 1002, key: 12, model: 'claude-haiku-4-5', upstreamModel: 'claude-haiku-4-5-20251001', input: 500, output: 200, cacheCreation: 0, cacheRead: 100, cost: 0.1, actual: 0.08, ttft: 0, duration: 900, stream: false },
  { user: 1001, key: 1, model: 'gpt-5', input: 1200, output: 300, cacheCreation: 100, cacheRead: 400, cost: 0.4, actual: 0.3, ttft: 700, duration: 4000, stream: true },
  { user: 9001, key: 91, model: 'claude-haiku-4-5', input: 90, output: 5, cacheCreation: 0, cacheRead: 0, cost: 0.01, actual: 0.01, ttft: 150, duration: 400, stream: true }
]

/** Every request row in [from, to) (instants): the slots of each wall day of the server's zone. The hours differ a little so a trend is not a straight line. */
export function rows(from: number, to: number, zone: string): Row[] {
  const out: Row[] = []
  const w = wallOf(from, zone)
  for (let i = -1; i < 400 && out.length < 20000; i++) {
    const day = wallOf(wallToMs(w.y, w.mo, w.d + i, 12, 0, zone), zone)
    if (wallToMs(day.y, day.mo, day.d, 0, 0, zone) > to) break
    SLOTS.forEach((h, s) => {
      const at = wallToMs(day.y, day.mo, day.d, h, 20, zone)
      if (at < from || at >= to) return
      const k = 1 + s * 0.1
      for (const t of TEMPLATES) out.push({ ...t, at, input: Math.round(t.input * k), output: Math.round(t.output * k), ttft: t.ttft ? Math.round(t.ttft * k) : 0, duration: Math.round(t.duration * k) })
    })
  }
  return out
}

const tokensOf = (r: Row): number => r.input + r.output + r.cacheCreation + r.cacheRead
/** A made-up task label of a mock row (tasktag's "macro:sub"), steady per row; '' = unlabelled. */
const MOCK_TASKS = ['software:implementation', 'software:debugging', 'software:unknown', 'software:code_review', 'writing:translation', 'data:extraction', 'unknown:unknown', 'information:summarization', 'assistance:unknown', '']
const taskOf = (r: Row): string => MOCK_TASKS[(Math.floor(r.at / 3600000) * 7 + r.key * 3 + r.model.length + Math.floor(r.input / 100)) % MOCK_TASKS.length]
const round2 = (v: number): number => Math.round(v * 100) / 100

interface Filter {
  user?: number
  key?: number
  model?: string
}
const filterOf = (c: Req): Filter => ({
  user: q(c).user_id ? Number(q(c).user_id) : undefined,
  key: q(c).api_key_id ? Number(q(c).api_key_id) : undefined,
  model: q(c).model ? String(q(c).model) : undefined
})
const matches = (r: Row, f: Filter): boolean => (!f.user || r.user === f.user) && (!f.key || r.key === f.key) && (!f.model || r.model === f.model)

/** percentile_cont over the sorted values (linear interpolation); null without samples. */
function percentile(sorted: number[], p: number): number | null {
  if (sorted.length === 0) return null
  const at = p * (sorted.length - 1)
  const lo = Math.floor(at)
  const hi = Math.ceil(at)
  return round2(sorted[lo] + (sorted[hi] - sorted[lo]) * (at - lo))
}
function statsOf(values: number[], descending: boolean, unit: 'ms' | 'rate') {
  const sorted = values.filter((v) => v > 0).sort((a, b) => (descending ? b - a : a - b))
  const avg = sorted.length ? round2(sorted.reduce((s, v) => s + v, 0) / sorted.length) : null
  const k = unit === 'ms' ? '_ms' : ''
  return { sample_count: sorted.length, [`avg${k}`]: avg, [`p50${k}`]: percentile(sorted, 0.5), [`p90${k}`]: percentile(sorted, 0.9), [`p95${k}`]: percentile(sorted, 0.95), [`p99${k}`]: percentile(sorted, 0.99) }
}
const sum = (list: Row[], f: (r: Row) => number): number => list.reduce((s, r) => s + f(r), 0)

/** A user's TTFT and TPOT (the server's UserLatency): the dashboard's sample rules, P50 to P99 and the population. */
function latencyOf(list: Row[]): UserLatency {
  const ttft = list.filter((r) => r.ttft > 0).map((r) => r.ttft).sort((a, b) => a - b)
  const tpot = list.filter((r) => r.stream && r.ttft > 0 && r.output >= 10 && r.duration > r.ttft).map((r) => (r.duration - r.ttft) / r.output).sort((a, b) => a - b)
  return {
    ttft_samples: ttft.length,
    ttft_p50_ms: percentile(ttft, 0.5),
    ttft_p75_ms: percentile(ttft, 0.75),
    ttft_p90_ms: percentile(ttft, 0.9),
    ttft_p95_ms: percentile(ttft, 0.95),
    ttft_p99_ms: percentile(ttft, 0.99),
    tpot_samples: tpot.length,
    tpot_p50_ms: percentile(tpot, 0.5),
    tpot_p75_ms: percentile(tpot, 0.75),
    tpot_p90_ms: percentile(tpot, 0.9),
    tpot_p95_ms: percentile(tpot, 0.95),
    tpot_p99_ms: percentile(tpot, 0.99),
    stream_requests: list.filter((r) => r.stream).length,
    ttft_censored: 0,
    incomplete: 0
  }
}

export function dashboardRoutes(ctx: DashboardCtx): Record<string, Handler> {
  const admin = (c: Req) => {
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
  }

  /** Upstream's whole days of the request's zone: `start_date`, and `end_date` INCLUDED. Absent or not `YYYY-MM-DD`: the last seven days. */
  const upstreamWindow = (c: Req): { from: number; to: number; zone: string } => {
    const zone = isZone(q(c).timezone) ? String(q(c).timezone) : mockServerZone()
    const now = wallOf(Date.now(), zone)
    const day = (v: unknown): number | null => (/^\d{4}-\d{2}-\d{2}$/.test(String(v ?? '')) ? parseWall(String(v), zone) : null)
    const s = day(q(c).start_date)
    const e = day(q(c).end_date)
    const from = s ?? wallToMs(now.y, now.mo, now.d - 7, 0, 0, zone)
    const to = e !== null ? wallToMs(wallOf(e, zone).y, wallOf(e, zone).mo, wallOf(e, zone).d + 1, 0, 0, zone) : wallToMs(now.y, now.mo, now.d + 1, 0, 0, zone)
    return { from, to, zone }
  }

  /** GateX's window: `timezone` a zone, both times required, [start, end), at most 93 days. */
  const gatexWindow = (c: Req): { start: number; end: number; zone: string } => {
    admin(c)
    const tz = q(c).timezone
    if (!isZone(tz)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid timezone')
    const rs = String(q(c).start_time ?? '').trim()
    const re = String(q(c).end_time ?? '').trim()
    if (!rs || !re) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'start_time and end_time are required')
    const start = wall(rs, tz)
    if (start === null) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid start_time')
    const end = wall(re, tz)
    if (end === null) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid end_time')
    if (end <= start) ctx.fail(400, 'GATEX_INVALID_RANGE', 'end must be after start')
    if (end - start > 93 * 86400000) ctx.fail(400, 'GATEX_RANGE_TOO_LARGE', 'the time range exceeds 93 days')
    return { start, end, zone: tz }
  }

  /** `granularity`: day (absent), hour (at most 7 days) or minute (at most 24 hours), as usage.CheckGranularity. */
  const granularityOf = (c: Req, w: { start: number; end: number }): MockGranularity => {
    const gran = String(q(c).granularity ?? '') || 'day'
    if (gran !== 'day' && gran !== 'hour' && gran !== 'minute') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid granularity')
    if (gran === 'hour' && w.end - w.start > 7 * 86400000) ctx.fail(400, 'GATEX_HOURLY_RANGE_TOO_LARGE', 'hourly buckets are limited to a range of 7 days')
    if (gran === 'minute' && w.end - w.start > 86400000) ctx.fail(400, 'GATEX_MINUTE_RANGE_TOO_LARGE', 'minute buckets are limited to a range of 24 hours')
    return gran
  }

  /** The window, the model and the granularity of the two provider reads. */
  const providersParams = (c: Req) => {
    const w = gatexWindow(c)
    const model = String(q(c).model ?? '').trim()
    if (!model) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'model is required')
    const gran = granularityOf(c, w)
    // (the code is b-dash's to confirm)
    if (w.end - w.start > 31 * 86400000) ctx.fail(400, 'GATEX_PROVIDERS_RANGE_TOO_LARGE', 'the provider distribution is limited to a range of 31 days')
    return { ...w, model, gran }
  }

  /** The trend points of rows by bucket (upstream's TrendDataPoint), buckets with rows only, in key order. */
  const trendPoints = (list: Row[], zone: string, g: MockGranularity) => {
    const buckets = new Map<string, Row[]>()
    for (const r of list) {
      const key = keyOf(r.at, zone, g)
      buckets.set(key, [...(buckets.get(key) ?? []), r])
    }
    return [...buckets.entries()]
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([date, rs]) => ({
        date,
        requests: rs.length,
        input_tokens: sum(rs, (r) => r.input),
        output_tokens: sum(rs, (r) => r.output),
        cache_creation_tokens: sum(rs, (r) => r.cacheCreation),
        cache_read_tokens: sum(rs, (r) => r.cacheRead),
        total_tokens: sum(rs, tokensOf),
        cost: round2(sum(rs, (r) => r.cost)),
        actual_cost: round2(sum(rs, (r) => r.actual))
      }))
  }

  return {
    /** Upstream: the keys of one user, paged (the real rows also carry the key itself, which no page reads). */
    'GET /admin/users/:id/api-keys': (c) => {
      admin(c)
      const userId = Number(/\/admin\/users\/(\d+)\//.exec(String(c.url))?.[1])
      const page = Math.max(1, Number(q(c).page) || 1)
      const size = Math.max(1, Number(q(c).page_size) || 20)
      const all = Object.entries(MOCK_KEYS)
        .filter(([, k]) => k.user === userId)
        .map(([id, k]) => ({ id: Number(id), user_id: userId, key: `sk-mock-secret-${id}`, name: k.name, status: k.status }))
      return { items: all.slice((page - 1) * size, page * size), total: all.length, page, page_size: size, pages: Math.max(1, Math.ceil(all.length / size)) }
    },

    /** Upstream: buckets with rows only, by day or hour of the server's clock; `model` narrows it. */
    'GET /admin/dashboard/trend': (c) => {
      admin(c)
      const { from, to, zone } = upstreamWindow(c)
      const hourly = q(c).granularity === 'hour'
      const f = filterOf(c)
      const trend = trendPoints(
        rows(from, to, zone).filter((x) => matches(x, f)),
        zone,
        hourly ? 'hour' : 'day'
      )
      return { trend, start_date: q(c).start_date, end_date: q(c).end_date, granularity: hourly ? 'hour' : 'day' }
    },

    /** GateX: upstream's trend points over [start, end) to the minute, by day, hour or minute (usage/dashboard_trend.go). */
    'GET /gatex/admin/dashboard/usage-trend': (c) => {
      const w = gatexWindow(c)
      const gran = granularityOf(c, w)
      return { granularity: gran, trend: trendPoints(rows(w.start, w.end, w.zone).filter((x) => matches(x, filterOf(c))), w.zone, gran) }
    },

    /** GateX: the requests in flight now (handlers_live.go); never cached, no time range. */
    'GET /gatex/admin/dashboard/live': (c) => {
      admin(c)
      const raw = q(c).window_minutes
      const w = raw === undefined || raw === '' ? 5 : Number(raw)
      if (!Number.isInteger(w) || w < 1 || w > 60) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'window_minutes must be 1..60')
      // group_id (optional): the requests made through that group only.
      const g = q(c).group_id
      const given = g !== undefined && g !== ''
      const group = given ? Number(g) : 0
      if (given && !(Number.isInteger(group) && group >= 1)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid group_id')
      // latency=0: the in-flight requests alone (no finished ones read).
      const lat = String(q(c).latency ?? '').toLowerCase()
      if (!['', '0', '1', 'true', 'false'].includes(lat)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid latency')
      const out = liveDashboard(String(q(c).model ?? '').trim(), w, Date.now(), group)
      return lat === '0' || lat === 'false' ? { ...out, latency: null } : out
    },

    'GET /gatex/admin/dashboard/latency-summary': (c) => {
      const { start, end, zone } = gatexWindow(c)
      const list = rows(start, end, zone).filter((r) => matches(r, filterOf(c)))
      // AIStack's sample condition for TPOT and the rate: streamed, first token seen, at least 10 output tokens, finished after it.
      const sample = list.filter((r) => r.stream && r.ttft > 0 && r.output >= 10 && r.duration > r.ttft)
      return {
        ttft: statsOf(list.map((r) => r.ttft), false, 'ms'),
        tpot: statsOf(sample.map((r) => (r.duration - r.ttft) / r.output), false, 'ms'),
        duration: statsOf(list.map((r) => r.duration), false, 'ms'),
        tokens_per_second: statsOf(sample.map((r) => (r.output * 1000) / (r.duration - r.ttft)), true, 'rate'),
        requests: list.length,
        stream_requests: list.filter((r) => r.stream).length,
        ttft_censored: 0,
        incomplete: 0
      }
    },

    'GET /gatex/admin/dashboard/latency-trend': (c) => {
      const { start, end, zone } = gatexWindow(c)
      const gran = granularityOf(c, { start, end })
      const buckets = new Map<string, Row[]>()
      for (const r of rows(start, end, zone).filter((x) => matches(x, filterOf(c)))) {
        const key = keyOf(r.at, zone, gran)
        buckets.set(key, [...(buckets.get(key) ?? []), r])
      }
      const mean = (xs: number[]): number | null => (xs.length ? round2(xs.reduce((s, v) => s + v, 0) / xs.length) : null)
      return {
        granularity: gran,
        buckets: [...buckets.entries()]
          .sort(([a], [b]) => a.localeCompare(b))
          .map(([date, list]) => ({
            date,
            average_ttft_ms: mean(list.filter((r) => r.ttft > 0).map((r) => r.ttft)),
            ttft_sample_count: list.filter((r) => r.ttft > 0).length,
            average_duration_ms: mean(list.filter((r) => r.duration > 0).map((r) => r.duration)),
            ttft_p50_ms: percentile(list.filter((r) => r.ttft > 0).map((r) => r.ttft).sort((a, b) => a - b), 0.5),
            ttft_p90_ms: percentile(list.filter((r) => r.ttft > 0).map((r) => r.ttft).sort((a, b) => a - b), 0.9),
            prefill_input_avg: mean(list.filter((r) => r.ttft > 0).map((r) => r.input + r.cacheCreation))
          }))
      }
    },

    /** The model split of [start, end) by the raw model column, most tokens first (ties by name), as ModelStat. */
    'GET /gatex/admin/dashboard/models': (c) => {
      const { start, end, zone } = gatexWindow(c)
      const byModel = new Map<string, Row[]>()
      for (const r of rows(start, end, zone).filter((x) => matches(x, filterOf(c)))) byModel.set(r.model, [...(byModel.get(r.model) ?? []), r])
      const models = [...byModel.entries()]
        .map(([model, list]) => ({
          model,
          requests: list.length,
          input_tokens: sum(list, (r) => r.input),
          output_tokens: sum(list, (r) => r.output),
          cache_creation_tokens: sum(list, (r) => r.cacheCreation),
          cache_read_tokens: sum(list, (r) => r.cacheRead),
          total_tokens: sum(list, tokensOf),
          cost: round2(sum(list, (r) => r.cost)),
          actual_cost: round2(sum(list, (r) => r.actual)),
          account_cost: round2(sum(list, (r) => r.cost))
        }))
        .sort((a, b) => b.total_tokens - a.total_tokens || a.model.localeCompare(b.model))
      return { models, start_date: dayText(start, zone), end_date: dayText(end - 1, zone) }
    },

    /** The task split of [start, end) (usage.TaskStats): every mock row gets a label from taskOf, some none. */
    'GET /gatex/admin/dashboard/tasks': (c) => {
      const { start, end, zone } = gatexWindow(c)
      type Fig = { requests: number; total_tokens: number; actual_cost: number }
      const fig = (list: Row[]): Fig => ({ requests: list.length, total_tokens: sum(list, tokensOf), actual_cost: round2(sum(list, (r) => r.actual)) })
      const byCost = <T extends Fig>(a: T & { k: string }, b: T & { k: string }) => b.actual_cost - a.actual_cost || b.requests - a.requests || a.k.localeCompare(b.k)
      const all = rows(start, end, zone).filter((x) => matches(x, filterOf(c)))
      const labelled = all.filter((r) => taskOf(r) !== '')
      const byTag = new Map<string, Row[]>()
      for (const r of labelled) byTag.set(taskOf(r), [...(byTag.get(taskOf(r)) ?? []), r])
      const macroOf = (tag: string) => tag.split(':')[0]
      const byMacro = new Map<string, Row[]>()
      for (const r of labelled) byMacro.set(macroOf(taskOf(r)), [...(byMacro.get(macroOf(taskOf(r))) ?? []), r])
      const tags = [...byTag.entries()]
        .map(([tag, list]) => {
          const byModel = new Map<string, Row[]>()
          for (const r of list) byModel.set(r.model, [...(byModel.get(r.model) ?? []), r])
          const models = [...byModel.entries()].map(([model, l]) => ({ k: model, model, ...fig(l) })).sort(byCost).slice(0, 5).map(({ k: _k, ...m }) => m)
          return { k: tag, macro: macroOf(tag), tag, ...fig(list), models }
        })
        .sort(byCost)
        .map(({ k: _k, ...t }) => t)
      const macros = [...byMacro.entries()].map(([macro, list]) => ({ k: macro, macro, ...fig(list) })).sort(byCost).map(({ k: _k, ...m }) => m)
      // Tagging went live with the first labelled row of the mock data (of any window).
      const since = rows(0, Date.now() + 86400000, zone).filter((r) => taskOf(r) !== '').reduce((m, r) => Math.min(m, r.at), Infinity)
      return {
        tagging_since: Number.isFinite(since) ? new Date(since).toISOString() : null,
        since_tagging: fig(all.filter((r) => Number.isFinite(since) && r.at >= since)),
        total: fig(all),
        labelled: fig(labelled),
        unlabelled: fig(all.filter((r) => taskOf(r) === '')),
        unknown: { macro_unknown: fig(labelled.filter((r) => taskOf(r).startsWith('unknown:'))), sub_unknown: fig(labelled.filter((r) => taskOf(r).endsWith(':unknown'))) },
        macros,
        tags
      }
    },

    /**
     * The labelled calls by application (usage.TaskApps): the key decides the application here (a 应用名, a declared
     * title, a known client, none), every third call has a classified sample, and 30 samples make an estimate.
     */
    'GET /gatex/admin/dashboard/tasks/apps': (c) => {
      const { start, end, zone } = gatexWindow(c)
      type Fig = { requests: number; total_tokens: number; actual_cost: number }
      const fig = (list: Row[]): Fig => ({ requests: list.length, total_tokens: sum(list, tokensOf), actual_cost: round2(sum(list, (r) => r.actual)) })
      const APPS = [
        { name: '工单系统', source: 'key' },
        { name: '知识库助手', source: 'title' },
        { name: 'Claude Code', source: 'client' },
        { name: '未声明', source: 'none' }
      ] as const
      const MIN = 30
      const labelled = rows(start, end, zone).filter((x) => matches(x, filterOf(c)) && taskOf(x) !== '')
      const byApp = new Map<number, Row[]>()
      for (const r of labelled) byApp.set(r.key % APPS.length, [...(byApp.get(r.key % APPS.length) ?? []), r])
      const split = (list: Row[], label: (r: Row) => string) => {
        const m = new Map<string, Row[]>()
        for (const r of list) m.set(label(r), [...(m.get(label(r)) ?? []), r])
        return m
      }
      const apps = [...byApp.entries()]
        .map(([i, list]) => {
          const total = fig(list)
          const rules = [...split(list, taskOf).entries()].map(([tag, l]) => ({ tag, ...fig(l) })).sort((a, b) => b.actual_cost - a.actual_cost || a.tag.localeCompare(b.tag))
          // The sample: every third call, which the model sometimes labels differently from the rules.
          const sampled = list.filter((r) => Math.floor(r.at / 60000) % 3 === 0)
          const llm = (r: Row) => (taskOf(r).endsWith(':unknown') ? MOCK_TASKS[(r.input + r.key) % (MOCK_TASKS.length - 1)] : taskOf(r))
          const insufficient = sampled.length < MIN
          const estimate = insufficient
            ? []
            : [...split(sampled, llm).entries()]
                .map(([tag, l]) => {
                  const p = l.length / sampled.length
                  return { tag, samples: l.length, share: p, requests: Math.round(p * total.requests), total_tokens: Math.round(p * total.total_tokens), actual_cost: round2(p * total.actual_cost) }
                })
                .sort((a, b) => b.samples - a.samples || a.tag.localeCompare(b.tag))
          return { ...APPS[i], ...total, rules, samples: sampled.length, insufficient, estimate }
        })
        .sort((a, b) => b.actual_cost - a.actual_cost || a.name.localeCompare(b.name))
      return {
        min_samples: MIN,
        total: fig(labelled),
        samples: apps.reduce((n, a) => n + a.samples, 0),
        apps,
        others: { requests: 0, total_tokens: 0, actual_cost: 0 },
        other_apps: 0,
        other_samples: 0
      }
    },

    /**
     * One task split by model, caller or team (usage.TaskBreakdown): the caller's team is its live member row's, rolled
     * up to `level` along the team's path; callers without one are team "0".
     */
    'GET /gatex/admin/dashboard/tasks/breakdown': (c) => {
      const { start, end, zone } = gatexWindow(c)
      const tag = String(q(c).tag ?? '')
      const by = String(q(c).by ?? 'model')
      const rawLevel = String(q(c).level ?? '0')
      if (!/^[a-z_]{1,31}:[a-z_]{1,32}$/.test(tag)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid tag')
      if (!['model', 'user', 'team'].includes(by)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid by')
      if (!/^\d$/.test(rawLevel) || Number(rawLevel) > 8) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid level')
      const level = by === 'team' ? Number(rawLevel) : 0
      type Fig = { requests: number; total_tokens: number; actual_cost: number }
      const fig = (list: Row[]): Fig => ({ requests: list.length, total_tokens: sum(list, tokensOf), actual_cost: round2(sum(list, (r) => r.actual)) })
      const mine = rows(start, end, zone).filter((x) => matches(x, filterOf(c)) && taskOf(x) === tag)
      const members = new Map((ctx.directory?.() ?? { members: [], keys: [] }).members.map((m) => [m.native_user_id, m]))
      const groupOf = (r: Row): { key: string; name: string; detail?: string; team?: string } => {
        const m = members.get(r.user)
        if (by === 'model') return { key: r.model, name: r.model }
        if (by === 'user') return { key: String(r.user), name: m?.display_name ?? MOCK_USERS[r.user]?.username ?? '', detail: m?.email ?? MOCK_USERS[r.user]?.email ?? '', team: m?.team_name ?? '' }
        const t = m ? mockTeamOf(m.team_id) : null
        if (!t) return { key: '0', name: '' }
        const id = level > 0 && t.path.length - 1 > level ? t.path[level] : t.path[t.path.length - 1]
        return { key: String(id), name: mockTeamOf(id)?.name ?? '' }
      }
      const groups = new Map<string, { g: ReturnType<typeof groupOf>; list: Row[] }>()
      for (const r of mine) {
        const g = groupOf(r)
        const e = groups.get(g.key) ?? { g, list: [] }
        e.list.push(r)
        groups.set(g.key, e)
      }
      const all = [...groups.values()]
        .map(({ g, list }) => ({ ...g, ...fig(list) }))
        .sort((a, b) => b.actual_cost - a.actual_cost || b.requests - a.requests || a.key.localeCompare(b.key))
      const rest = all.slice(20)
      return {
        tag,
        by,
        level,
        total: fig(mine),
        groups: all.slice(0, 20),
        others: rest.reduce((o, g) => ({ requests: o.requests + g.requests, total_tokens: o.total_tokens + g.total_tokens, actual_cost: round2(o.actual_cost + g.actual_cost) }), { requests: 0, total_tokens: 0, actual_cost: 0 }),
        other_groups: rest.length
      }
    },

    /**
     * One user's experience (userPerformanceData.ts): the user's rows of the window, narrowed by `api_key_id` and
     * `model`; at most 31 days, as the provider distribution.
     */
    'GET /gatex/admin/dashboard/users/:id/performance': (c) => {
      const w = gatexWindow(c)
      const id = String((c.url ?? '').match(/\/users\/([^/?]+)\/performance/)?.[1] ?? '')
      if (!/^[1-9]\d*$/.test(id)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid user_id')
      const key = q(c).api_key_id
      if (key !== undefined && key !== '' && !/^\d+$/.test(String(key))) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid api_key_id')
      if (w.end - w.start > 31 * 86400000) ctx.fail(400, 'GATEX_PROVIDERS_RANGE_TOO_LARGE', 'the provider distribution is limited to a range of 31 days')
      const f = filterOf(c)
      return userPerformance(Number(id), rows(w.start, w.end, w.zone).filter((r) => matches(r, { ...f, user: Number(id) })), w.start, w.end)
    },

    /** The south-bound split of one model (providersData.ts): `model` required, `granularity` day (default), hour (at most 7 days) or minute (at most 24 hours). */
    'GET /gatex/admin/dashboard/model-providers': (c) => {
      const { start, end, zone, model, gran } = providersParams(c)
      // `bar_cells`: every bar in at most that many cells, as usage.MergeBar
      const raw = q(c).bar_cells
      const cells = raw === undefined || raw === '' ? 0 : Number(raw)
      if (!Number.isInteger(cells) || cells < 0) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid bar_cells')
      const body = modelProviders(model, rows(start, end, zone).some((r) => r.model === model), start, end, zone, gran)
      return cells > 0 ? { ...body, providers: body.providers.map((p) => ({ ...p, bar: mergeBuckets(p.bar, cells) })) } : body
    },
    'GET /gatex/admin/dashboard/model-providers/:id': (c) => {
      const { start, end, zone, model, gran } = providersParams(c)
      const id = Number(/\/model-providers\/(\d+)/.exec(String(c.url))?.[1])
      const body = providerDetail(model, id, rows(start, end, zone).some((r) => r.model === model), start, end, zone, gran)
      if (!body) ctx.fail(404, 'GATEX_NOT_FOUND', 'account not found')
      return body
    },
    'GET /gatex/admin/dashboard/active-members': (c) => {
      admin(c)
      return activeMembers(mockServerZone())
    },
    'GET /gatex/admin/dashboard/error-summary': (c) => {
      const { start, end, zone } = gatexWindow(c)
      const gran = granularityOf(c, { start, end })
      const groupId = Number(q(c).group_id ?? 0)
      return errorSummary(start, end, zone, gran, { model: String(q(c).model ?? '').trim(), platform: String(q(c).platform ?? '').trim().toLowerCase(), groupId: groupId > 0 ? groupId : undefined })
    },

    /**
     * 用量排行 (usage.PlatformRanking): every live member row (or every key of one) with its usage of the window, zero
     * included, plus every upstream user (or key) with usage that no live member row owns (`known: false`). The model
     * filter narrows the usage; the rows' keys of the request rows (MOCK_KEYS) are their owners' keys too.
     */
    /**
     * 用量透视 (usage.PlatformPivot): every request row of the window (and of the one before), grouped by one dimension
     * and narrowed by the others; a row's team is its user's live member row (none: team 0).
     */
    'GET /gatex/admin/dashboard/pivot': (c) => {
      admin(c)
      const w = pivotWindow(q(c), ctx.fail, wall)
      const qy = pivotQuery(q(c), ctx.fail)
      const cut = pivotCut(w, Date.now(), ctx.fail)
      return pivotAnswer(rows(w.start, cut.effectiveEnd, w.zone), rows(w.prevStart, cut.prevEffectiveEnd, w.zone), qy, pivotDirectory(ctx.directory?.() ?? { members: [], keys: [] }), w, cut)
    },

    'GET /gatex/admin/dashboard/ranking': (c) => {
      const { start, end, zone } = gatexWindow(c)
      const qy = rankQuery(q(c), ctx.fail)
      const gid = q(c).group_id
      if (gid !== undefined && gid !== '' && !/^\d+$/.test(String(gid))) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid group_id')
      const used = rows(start, end, zone).filter((r) => matches(r, { model: filterOf(c).model }))
      const dir = ctx.directory?.() ?? { members: [], keys: [] }
      const byNative = new Map(dir.members.map((m) => [m.native_user_id, m]))
      const formerOf = new Map((dir.former ?? []).map((m) => [m.native_user_id, m]))
      const who = (native: number) => {
        const m = byNative.get(native)
        if (m) return { known: true, ...m }
        const u = MOCK_USERS[native]
        const f = formerOf.get(native)
        if (f) return { known: false, ...f, email: f.email || u?.email || '', display_name: f.email ? f.display_name : (u?.username ?? '') }
        return { known: false, member_id: 0, native_user_id: native, gatex_user_id: 0, email: u?.email ?? '', display_name: u?.username ?? '', member_status: '', member_purged: false, team_id: 0, team_code: '', team_name: '', team_deleted: false }
      }
      const usage = (list: Row[]) => ({ ...rankMetrics(list), latency: list.length ? latencyOf(list) : NO_LATENCY })
      let out: MockRankRow[]
      if (qy.dim === 'user') {
        const natives = new Set([...dir.members.map((m) => m.native_user_id), ...used.map((r) => r.user)])
        out = [...natives].map((native) => {
          const mine = used.filter((r) => r.user === native)
          const lastUsed = dir.keys.filter((k) => k.user === native).map((k) => k.last_used_at).filter((v): v is string => !!v).sort().pop() ?? null
          return { id: native, ...who(native), ...usage(mine), last_used_at: lastUsed }
        })
      } else {
        const keys = [...dir.keys]
        for (const r of used) {
          if (keys.some((k) => k.key_id === r.key)) continue
          const mk = MOCK_KEYS[r.key]
          // A deleted key's value is upstream's tombstone: nothing to mask.
          const gone = !!mk?.deleted
          keys.push({ key_id: r.key, user: r.user, key_name: mk?.name ?? `#${r.key}`, masked_key: gone ? '' : maskKey(`sk-mock-${r.key}-abcdefghijklmnopqr`), key_status: mk?.status ?? 'active', key_deleted: gone, group_name: '', key_created_at: undefined, last_used_at: null })
        }
        out = keys
          .filter((k) => byNative.has(k.user) || used.some((r) => r.key === k.key_id))
          .map(({ user, ...k }) => ({ id: k.key_id, ...who(user), ...k, ...usage(used.filter((r) => r.key === k.key_id)) }))
      }
      return rankAnswer(out, qy)
    }
  }
}

/**
 * Who the pivot's rows are (the live member rows and their keys, else upstream's users and the request rows' keys), with
 * the application name (`gatex_api_key_apps`) and the group (`api_keys.group_id`) of a key.
 */
export function pivotDirectory(dir: MockRankDirectory): PivotDirectory {
  const byNative = new Map(dir.members.map((m) => [m.native_user_id, m]))
  const former = new Map((dir.former ?? []).map((m) => [m.native_user_id, m]))
  const groupName = (id: number): string => GROUPS.find((g) => g.id === id)?.name ?? ''
  return {
    user: (native) => {
      const m = byNative.get(native) ?? former.get(native)
      const u = MOCK_USERS[native]
      if (!m && !u) return undefined
      const email = m?.email || u?.email || ''
      return { name: m?.display_name || email || u?.username || '', email, deleted: !byNative.has(native) && !!m, team_id: m?.team_id ?? 0, team_name: m?.team_name ?? '', member_id: m?.member_id }
    },
    key: (id) => {
      const k = dir.keys.find((x) => x.key_id === id)
      const mk = MOCK_KEYS[id]
      const app = keyApps.get(id) ?? mk?.app ?? ''
      const group = k?.group_id ?? mk?.group ?? 0
      const extra = { app_name: app, group_id: group, group_name: groupName(group) }
      if (k) return { name: k.key_name, masked: k.masked_key, deleted: k.key_deleted, user: k.user, ...extra }
      return mk ? { name: mk.name, masked: maskKey(`sk-mock-${id}-abcdefghijklmnopqr`), deleted: !!mk.deleted, user: mk.user, ...extra } : undefined
    },
    team: (id) => {
      const m = [...dir.members, ...(dir.former ?? [])].find((x) => x.team_id === id)
      return m ? { name: m.team_name, code: m.team_code, deleted: m.team_deleted } : undefined
    },
    group: groupName
  }
}
