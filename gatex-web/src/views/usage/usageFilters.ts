import type { UsageErrorParams, UsageFilterParams } from '@/api/usageRecords'
import { REQUEST_TYPES, USAGE_ERROR_CATEGORIES } from '@/api/usageRecords'
import { formatDate } from '@/components/house'
import { boolField, dateRangeField, enumField, idField, numberField, textField, type FieldCodec, type FilterValues } from '@/composables/listFields'

/** The filters of the call list; the key is also the URL key. */
export const usageFields = {
  range: dateRangeField(),
  key: idField(),
  model: textField('', { maxLength: 100 }),
  kind: enumField(REQUEST_TYPES),
  billing: enumField(['0', '1'] as const)
}
export type UsageFilterValues = FilterValues<typeof usageFields>

/** The filters of the error list. */
export const errorFields = {
  range: dateRangeField(),
  key: idField(),
  model: textField('', { maxLength: 100 }),
  status: numberField({ min: 100, max: 599, int: true }),
  category: enumField(USAGE_ERROR_CATEGORIES)
}
export type ErrorFilterValues = FilterValues<typeof errorFields>

/** No date range chosen: the last seven days, as upstream's own usage page does. */
export const DEFAULT_RANGE_DAYS = 7

/** Local midnight of a `YYYY-MM-DD` day, or null when it is not one. */
function dayOf(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s)
  if (!m) return null
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return Number.isNaN(d.getTime()) ? null : d
}

/**
 * The range the requests carry. Nothing chosen: the last seven days up to today. Only the end chosen (a
 * hand-written URL): the seven days ending there, never a start after the end. Only the start chosen:
 * from there to today, or that single day when it lies in the future.
 */
export function effectiveRange(r: { from: string; to: string }): { from: string; to: string } {
  if (r.from && r.to) return r
  const today = new Date()
  if (r.from) {
    const start = dayOf(r.from)
    return { from: r.from, to: start && start.getTime() > today.getTime() ? r.from : formatDate(today) }
  }
  const end = (r.to && dayOf(r.to)) || today
  const start = new Date(end.getFullYear(), end.getMonth(), end.getDate() - (DEFAULT_RANGE_DAYS - 1))
  return { from: formatDate(start), to: r.to || formatDate(end) }
}

/** 流式 / 非流式 as a URL value. */
export const STREAM_VALUES = ['1', '0'] as const
/**
 * 客户端中断 as a URL value: '1' the calls recorded as aborted, '0' those recorded as not. A call with nothing recorded
 * (not observed by the gateway, a WebSocket call, or one before the flag existed) matches neither.
 */
export const ABORTED_VALUES = ['1', '0'] as const
const BILLING_VALUES = ['0', '1'] as const

/** The longest response id the filter takes: GateX's limit (a longer one is refused with 400, failing the list). */
export const RESPONSE_ID_MAX = 255

/**
 * The filters of the team list (GET /gatex/team/teams/:id/usage-records). `team` unset = the actor's own
 * team. `model` and `request` are exact matches on the server, `response` a part of the response id. `key` is one
 * API key (upstream id; the 用量排行 opens a key's calls with it).
 */
export const teamUsageFields = {
  team: idField(),
  subtree: boolField(),
  range: dateRangeField(),
  member: idField(),
  key: idField(),
  model: textField('', { maxLength: 200 }),
  request: textField('', { maxLength: 255 }),
  response: textField('', { maxLength: RESPONSE_ID_MAX }),
  stream: enumField(STREAM_VALUES),
  aborted: enumField(ABORTED_VALUES),
  billing: enumField(BILLING_VALUES)
}
export type TeamUsageFilterValues = FilterValues<typeof teamUsageFields>

/** A local wall time to the second, `YYYY-MM-DDTHH:mm:ss` (the browser's zone); '' = open. */
export interface InstantRange {
  from: string
  to: string
}

const WALL_SECONDS = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})$/

/**
 * Why a `YYYY-MM-DDTHH:mm:ss` is not an instant in the browser's zone: `format` (not that shape, or no such
 * date), `gap` (a wall time the clocks skip, e.g. the hour lost to daylight saving); null when it is one.
 */
export function wallProblem(s: string): 'format' | 'gap' | null {
  const m = WALL_SECONDS.exec(s)
  if (!m) return 'format'
  const [y, mo, d, h, mi, se] = m.slice(1).map(Number)
  if (mo < 1 || mo > 12 || d < 1 || d > new Date(y, mo, 0).getDate() || h > 23 || mi > 59 || se > 59) return 'format'
  const t = new Date(y, mo - 1, d, h, mi, se)
  return t.getFullYear() === y && t.getMonth() === mo - 1 && t.getDate() === d && t.getHours() === h && t.getMinutes() === mi && t.getSeconds() === se ? null : 'gap'
}

/** The instant of a `YYYY-MM-DDTHH:mm:ss` in the browser's zone; null when it is not a real wall time. */
export function parseWallSeconds(s: string): Date | null {
  if (wallProblem(s)) return null
  const [y, mo, d, h, mi, se] = WALL_SECONDS.exec(s)!.slice(1).map(Number)
  return new Date(y, mo - 1, d, h, mi, se)
}

const pad2 = (n: number): string => String(n).padStart(2, '0')
/** `YYYY-MM-DDTHH:mm:ss` of an instant in the browser's zone. */
export const wallSeconds = (d: Date): string =>
  `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`

/**
 * Two URL keys, `<name>_from` / `<name>_to`, each a wall time to the second; both ends are inclusive (a one-second
 * window has from = to). An inverted pair resets to open.
 */
export function instantRangeField(): FieldCodec<InstantRange> {
  const def: InstantRange = { from: '', to: '' }
  return {
    default: def,
    keys: (n) => [`${n}_from`, `${n}_to`],
    parse: (n, raw) => {
      const pick = (k: string): string => {
        const v = raw[k]?.[0] ?? ''
        return parseWallSeconds(v) ? v : ''
      }
      const r = { from: pick(`${n}_from`), to: pick(`${n}_to`) }
      return r.from && r.to && r.from > r.to ? { ...def } : r
    },
    serialise: (n, v) => ({ ...(v.from ? { [`${n}_from`]: v.from } : {}), ...(v.to ? { [`${n}_to`]: v.to } : {}) })
  }
}

/** No window chosen: the last 24 hours up to now, to the second (AIStack's default). */
export const DEFAULT_WINDOW_MS = 24 * 3600 * 1000

/**
 * The window a request carries, as instants [from, to): the server's end is exclusive, a chosen end is inclusive
 * to the second, so it is sent one second later. Open on both ends: the 24 hours up to `now` (inclusive of `now`'s
 * second, i.e., `floor(now) + 1s`, matching an explicit `to` chosen at `now` so freshly recorded rows in the
 * current second are never excluded). Only the start: from there to `now`'s inclusive end. Only the end: the 24
 * hours before it. `now` is the instant the query was applied (the caller freezes it, so paging and the export do
 * not move the window).
 */
export function effectiveInstants(r: InstantRange, now = new Date()): { from: Date; to: Date } {
  const from = r.from ? parseWallSeconds(r.from) : null
  const to = r.to ? parseWallSeconds(r.to) : null
  const nowEnd = Math.floor(now.getTime() / 1000) * 1000 + 1000
  const end = to ? new Date(to.getTime() + 1000) : from && from.getTime() >= nowEnd ? new Date(from.getTime() + DEFAULT_WINDOW_MS) : new Date(nowEnd)
  return { from: from ?? new Date(end.getTime() - DEFAULT_WINDOW_MS), to: end }
}

/** What is wrong with a window before it is sent: inverted, or longer than the server takes. */
export function windowProblem(w: { from: Date; to: Date }): 'inverted' | 'tooLarge' | null {
  if (w.from.getTime() >= w.to.getTime()) return 'inverted'
  if (w.to.getTime() - w.from.getTime() > TEAM_RANGE_MAX_DAYS * 86400000) return 'tooLarge'
  return null
}

/** The largest value a range bound takes (the server's maxRangeBound, 2^40). */
export const MAX_BOUND = 2 ** 40
/** The largest cache hit rate bound, in percent (the server's usage.MaxCacheHitRate). */
export const MAX_HIT_RATE = 100
/** A bound the server would refuse: negative, fractional or above `limit` (MAX_BOUND unless the field has its own). */
export const badBound = (v: number | null, limit = MAX_BOUND): boolean => v !== null && (!Number.isInteger(v) || v < 0 || v > limit)

export const REQUEST_TYPE_VALUES = ['sync', 'stream', 'ws_v2', 'cyber', 'live'] as const
export const BILLING_MODE_VALUES = ['token', 'per_request', 'image', 'video'] as const
/** 审计结论 (the usage audit's verdict of the calls' source): 刷量, 可疑, either. */
export const AUDIT_VERDICT_VALUES = ['farming', 'suspicious', 'flagged'] as const

const bound = (max = MAX_BOUND) => numberField({ min: 0, max, int: true })

/**
 * The filters of the platform list (GET /gatex/admin/usage-records). The URL key is the name. `team` reads its
 * subtree (a team with its descendants); `mismatch` is upstream's upstream_model_mismatch; `audit` is the usage
 * audit's verdict of the calls' source (only the sources the model reviewed keep their calls). `package` is AIStack's
 * 套餐: a subscription group (the group a subscription call was billed under), so it and `group` are one
 * dimension and the bar keeps only one of them set.
 */
export const platformUsageFields = {
  time: instantRangeField(),
  user: idField(),
  team: idField(),
  key: idField(),
  model: textField('', { maxLength: 200 }),
  request: textField('', { maxLength: 255 }),
  response: textField('', { maxLength: RESPONSE_ID_MAX }),
  stream: enumField(STREAM_VALUES),
  package: idField(),
  account: idField(),
  group: idField(),
  ip: textField('', { maxLength: 64 }),
  type: enumField(REQUEST_TYPE_VALUES),
  billing: enumField(BILLING_VALUES),
  mode: enumField(BILLING_MODE_VALUES),
  mismatch: enumField(['1', '0'] as const),
  audit: enumField(AUDIT_VERDICT_VALUES),
  aborted: enumField(ABORTED_VALUES),
  dur_min: bound(),
  dur_max: bound(),
  ttft_min: bound(),
  ttft_max: bound(),
  tok_min: bound(),
  tok_max: bound(),
  /** 缓存命中率 in whole percent: the share of all the call's input read from the cache. */
  hit_min: bound(MAX_HIT_RATE),
  hit_max: bound(MAX_HIT_RATE)
}
export type PlatformUsageFilterValues = FilterValues<typeof platformUsageFields>

export const OPS_PHASES = ['request', 'auth', 'account_auth', 'routing', 'upstream', 'network', 'internal'] as const
export const OPS_OWNERS = ['provider', 'client', 'platform'] as const

/**
 * The filters of the platform 错误请求 list (GET /admin/ops/request-errors), in the URL like the call list's.
 * `user` is one upstream user and `key` one API key (upstream ids, as in the call list). `view` '' is the SLA view
 * (`errors`).
 */
export const platformErrorFields = {
  time: instantRangeField(),
  q: textField('', { maxLength: 200 }),
  user: idField(),
  key: idField(),
  status: numberField({ min: 100, max: 599, int: true }),
  phase: enumField(OPS_PHASES),
  owner: enumField(OPS_OWNERS),
  group: idField(),
  view: enumField(['excluded', 'all'] as const)
}
export type PlatformErrorFilterValues = FilterValues<typeof platformErrorFields>

/** usage.MaxRange: the team endpoints refuse more than 93 days; the dates are inclusive. */
export const TEAM_RANGE_MAX_DAYS = 93

/** Inclusive number of days of a `YYYY-MM-DD` pair. */
export function rangeDays(from: string, to: string): number {
  return Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / 86400000) + 1
}

export const browserTimezone = (): string => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai'
  } catch {
    return 'Asia/Shanghai'
  }
}

/** The query of /usage and /usage/stats for the applied filters (the end day is inclusive on the server). */
export function toUsageParams(f: UsageFilterValues): UsageFilterParams {
  const { from, to } = effectiveRange(f.range)
  return {
    start_date: from,
    end_date: to,
    timezone: browserTimezone(),
    api_key_id: f.key ?? undefined,
    model: f.model.trim() || undefined,
    request_type: f.kind || undefined,
    billing_type: f.billing === '' ? undefined : Number(f.billing)
  }
}

export function toErrorParams(f: ErrorFilterValues): UsageErrorParams {
  const { from, to } = effectiveRange(f.range)
  return {
    start_date: from,
    end_date: to,
    timezone: browserTimezone(),
    api_key_id: f.key ?? undefined,
    model: f.model.trim() || undefined,
    status_code: f.status ?? undefined,
    category: f.category || undefined
  }
}
