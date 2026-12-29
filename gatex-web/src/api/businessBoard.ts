/**
 * 业务用量看板 (docs/gatex/design/business-token-board.md §4; backend usage/business_board.go): the business view of the
 * gateway's usage — adoption, department / application · key / user rankings, read-write composition, request size and
 * the shape of the week and the day. Two routes answer the same shapes:
 *  - platform: GET /gatex/admin/dashboard/business/{summary,activity,rankings} (30 s cache, key prefix "biz:");
 *  - team: GET /gatex/team/teams/:id/usage/business/{summary,activity,rankings} (`subtree`: the team's own row only, or
 *    its subtree), the team administrator's teams, never an upstream administrator's usage.
 *
 * A window is a calendar month or week (from Monday) of the server's zone holding `date`, or a custom
 * [start_time, end_time). The server truncates a period still running at the snapshot: `effective_end`, `elapsed_days`
 * and an equally long prefix of the previous period (`prev_effective_end`), so no figure counts a day that has not
 * happened. Every read names the SERVER's zone (utils/serverZone.ts, `withZone`), never the browser's.
 *
 * The page calls the existing platform error summary (api/dashboardAdmin.ts getErrorSummary) for its availability line;
 * `getBusinessErrorSummary` is the one-argument wrapper (same window and zone, `granularity=day`).
 */
import { withZone } from '@/utils/serverZone'
import { getErrorSummary, type ErrorSummary } from './dashboardAdmin'
import { http } from './http'

/** The calendar periods the board reads: a month, a week (from Monday), or a custom [start_time, end_time). */
export type BusinessPeriod = 'month' | 'week' | 'custom'
/** `tokens`: departments by tokens spent; `low_penetration`: from the staffed ones up, the least used first. */
export type BusinessDeptSort = 'tokens' | 'low_penetration'
/** `key`: one row per API key; `app`: the keys of one application name merged into a row. */
export type BusinessKeyMode = 'key' | 'app'

/**
 * Where a read looks: the whole platform, or one team and (unless `subtree === false`) its subtree. A team scope needs
 * its id — the page always has one (the chosen team, or the actor's own).
 */
export interface BusinessScope {
  platform: boolean
  teamId?: number
  subtree?: boolean
}

/** The window of every read of the board (the two ends only for `period=custom`). */
export interface BusinessWindowParams {
  period: BusinessPeriod
  /** `YYYY-MM-DD` of the server's zone, for `period=month|week` (today when absent). */
  date?: string
  /** A custom window, half-open: `[start_time, end_time)`. */
  start_time?: string
  end_time?: string
}

/** The rankings' own query (§4.4); an absent or empty field does not narrow. */
export interface BusinessRankingsQuery {
  dept_sort?: BusinessDeptSort
  /** 1..100, 20 by default. */
  dept_limit?: number
  key_mode?: BusinessKeyMode
  /** 1..100, 20 by default. */
  key_limit?: number
  /** 1..100, 20 by default. */
  user_limit?: number
  /** At most 100 characters; filters the shown names, e-mails, key names and application names. */
  q?: string
}

/** The window as the server reports it, its running period truncated at the snapshot (§3.1). */
export interface BusinessWindow {
  period: BusinessPeriod
  start: string
  end: string
  /** The upper bound the current period's figures were read with: `now` while the period runs, else `end`. */
  effective_end: string
  prev_start: string
  prev_end: string
  /** The end of the comparable stretch of the previous period: an equally long prefix while the period runs. */
  prev_effective_end: string
  /** The period had not ended at the snapshot: 环比 is 同期, and 日均 divides by `elapsed_days`. */
  is_partial: boolean
  /** The natural days from `start` to the snapshot, today included; the divisor of 日均. */
  elapsed_days: number
}

/**
 * The figures of a window. Token identities (§3.5):
 * `total_tokens = input + output + cache_creation + cache_read`,
 * `new_input_tokens = input + cache_creation`, `context_reuse_tokens = cache_read`.
 */
export interface BusinessTotals {
  requests: number
  total_tokens: number
  /** 新输入内容: the input tokens that were not read from the cache. */
  new_input_tokens: number
  /** 上下文复用: the tokens read from the cache. */
  context_reuse_tokens: number
  output_tokens: number
  /** 输入复用率: `context_reuse_tokens / (new_input + context_reuse)`; null when there was no input at all. */
  context_reuse_rate: number | null
  /** The three parts of 总 Token (0..1, summing to 1; all 0 when the window has no tokens). */
  new_input_share: number
  /** 复用 Token 占总量: `context_reuse_tokens / total_tokens` — NOT `context_reuse_rate`. */
  context_reuse_share: number
  output_share: number
  /** Yuan; 0 in an internal zero-billing deployment (§3.8: the cost KPI and column are hidden then). */
  cost: number
  /** The average of the requests that recorded a duration; null without a sample. */
  avg_duration_ms: number | null
  duration_sample_count: number
}

/** The previous window's figures, the ones 环比 compares with (everything else is not shown). */
export interface BusinessPrevTotals {
  requests: number
  total_tokens: number
  cost: number
}

/** Who used the gateway, and how much of the organisation that is (§3.4: the staffed members are the denominator). */
export interface BusinessAdoption {
  /** Staffed members with at least one call in the window. */
  active_members: number
  /** The staffed members of the scope; 0 makes `penetration` null (never 0%). */
  total_members: number
  /** Every active account of the window, fallback accounts included: a cross-check, never the numerator. */
  active_users_total: number
  /** `active_members / total_members`; null when nobody is staffed. */
  penetration: number | null
  covered_teams: number
  active_keys: number
  /** Keys whose application name is set. */
  named_keys: number
  distinct_apps: number
}

/** §3.6: one request's size (`input + output + cache_creation + cache_read`), in the four neutral sizes and zero. */
export interface RequestSizeBuckets {
  /** 1..2000: `≤ 2K`. */
  light: number
  /** 2001..10000: `2K–10K`. */
  medium: number
  /** 10001..50000: `10K–50K`. */
  heavy: number
  /** > 50000: `＞ 50K`. */
  ultra: number
  /** Requests that recorded no tokens at all; outside the four sizes' denominator. */
  zero_token_requests: number
}

/** One model of the window; no position of its own ("适用定位") — the raw `usage_logs.model` only. */
export interface BusinessModelRow {
  model: string
  requests: number
  /** Of the window's requests (0..1). */
  call_share: number
  total_tokens: number
  /** Of the window's tokens (0..1). */
  token_share: number
  /** `total_tokens / requests`; null without a request. */
  avg_tokens_per_request: number | null
  /** 输入复用率 (see BusinessTotals.context_reuse_rate). */
  context_reuse_rate: number | null
  cost: number
  avg_duration_ms: number | null
}

/** GET .../business/summary: the overview, its comparison window, the request sizes and the models. */
export interface BusinessSummary {
  window: BusinessWindow
  timezone: string
  /** The instant the figures were read at (RFC 3339, UTC). */
  snapshot_at: string
  totals: BusinessTotals
  prev_totals: BusinessPrevTotals
  adoption: BusinessAdoption
  request_size_buckets: RequestSizeBuckets
  /** Sorted by tokens, then requests, then name. */
  models: BusinessModelRow[]
}

/** One natural day of the window (its days only: a running period has no future zero bar). */
export interface BusinessDailyPoint {
  /** `YYYY-MM-DD` of the server's zone. */
  date: string
  requests: number
  total_tokens: number
  cost: number
  /** The distinct accounts that called that day. */
  dau: number
}

/** §3.7: the periods a person was active in, in three tiers whose bounds follow the days the window has. */
export type BusinessTierKey = 'low' | 'regular' | 'high'
export type BusinessTierMode = 'short' | 'medium' | 'standard'

export interface BusinessActivityTier {
  key: BusinessTierKey
  /** Inclusive bounds of the active days, in the window's own mode. */
  min_days: number
  max_days: number | null
  users: number
  /** Of the window's staffed active members (0..1); the three sum to 1. */
  share: number
}

export interface BusinessWeekdayPoint {
  /** ISODOW: 1 = Monday .. 7 = Sunday. Seven items, always. */
  dow: number
  requests: number
  total_tokens: number
}

export interface BusinessHourPoint {
  /** 0..23 of the server's zone. Twenty-four items, always. */
  hour: number
  requests: number
  total_tokens: number
}

/** GET .../business/activity: the days, the DAU, the activity tiers, the week and the day. */
export interface BusinessActivity {
  window: BusinessWindow
  timezone: string
  daily: BusinessDailyPoint[]
  /** The highest DAU of the window (0 when it has no calls). */
  peak_dau: number
  /** The day with the most tokens in the window (the same basis as `peak_hour`); null without tokens (never the first day). */
  peak_date: string | null
  activity_tiers: { mode: BusinessTierMode; tiers: BusinessActivityTier[] }
  weekdays: BusinessWeekdayPoint[]
  hours: BusinessHourPoint[]
  /** The busiest hour; null when the window has no tokens at all (never 0 by default). */
  peak_hour: number | null
}

/** One model's part of a row's tokens; `__other__` folds whatever is outside `model_palette_order`. */
export interface BusinessModelSlice {
  model: string
  total_tokens: number
}

/** A user's part of a department's tokens. */
export interface BusinessDeptTopUser {
  native_user_id: number
  display_name: string
  email: string
  total_tokens: number
}

/**
 * One department of the ranking. Departments come from the staffed side (`gatex_teams` + their staffed members) LEFT
 * JOINed with the window's usage, so a team with members and no calls is listed with `requests = 0` and
 * `penetration = 0` — the low-penetration ranking starts there.
 */
export interface BusinessDeptRow {
  team_id: number
  team_code: string
  team_name: string
  path: string
  depth: number
  /** The view root's own members: the platform root's administrators are the row this marks (§4.4). */
  is_self?: boolean
  /** The row of usage that belongs to no staffed member (§3.2's complement): removed members, purged rows, no member. */
  is_fallback: boolean
  requests: number
  total_tokens: number
  /** Of the window's tokens (0..1). */
  token_share: number
  cost: number
  active_members: number
  total_members: number
  /** `active_members / total_members`; null when the department has nobody staffed. */
  penetration: number | null
  top_users: BusinessDeptTopUser[]
}

/** The departments cut off by `dept_limit`, with what they add up to. */
export interface BusinessDeptOthers {
  team_count: number
  requests: number
  total_tokens: number
  cost: number
}

export interface BusinessDepartments {
  /** The whole scope of the query, whatever `dept_limit` and `q` cut from `items`. */
  totals: { requests: number; total_tokens: number; cost: number }
  total_departments: number
  truncated: boolean
  /**
   * The departments beyond `dept_limit`, only when nothing is searched (`q === ''`) and `truncated`: then
   * `SUM(items) + others === totals`. Null otherwise (a search never claims to add up to the scope).
   */
  others: BusinessDeptOthers | null
  items: BusinessDeptRow[]
}

/**
 * One row of the application / API key ranking. In `key` mode `key_count` is 1 and `key_ids` has the single id; in `app`
 * mode the keys that share a `btrim(app_name)` are one row, and the owner and team figures are their distinct counts.
 */
export interface BusinessKeyRow {
  /** The single key's id; 0 for a merged application row. */
  key_id: number
  key_ids: number[]
  key_count: number
  key_name: string
  key_names: string[]
  /** Masked by the server (`store.MaskedKeyExpr`): a plaintext key never leaves the database. */
  masked_key: string
  /** The application name (`''`: not named yet). */
  app_name: string
  owner_count: number
  /** Filled when `owner_count === 1`, else 0 and `''` (the row says "N 人" instead). */
  owner_user_id: number
  owner_name: string
  owner_email: string
  team_count: number
  team_id: number
  team_name: string
  requests: number
  total_tokens: number
  cost: number
  /**
   * Whether the application name can be edited here: a single key whose owner is a staffed member inside the caller's
   * scope. Always false for a merged row (`key_count > 1`): switch back to 按单个 API Key.
   */
  editable: boolean
  model_breakdown: BusinessModelSlice[]
}

export interface BusinessKeys {
  mode: BusinessKeyMode
  /** Active keys of the scope with no application name yet. */
  unnamed_key_count: number
  total_items: number
  truncated: boolean
  items: BusinessKeyRow[]
}

/** One person of the user ranking (a fallback account: no staffed member row behind it). */
export interface BusinessUserRow {
  native_user_id: number
  member_id: number
  display_name: string
  email: string
  team_id: number
  team_name: string
  is_fallback: boolean
  /** Distinct natural days of the window the user called on. */
  active_days: number
  model_count: number
  requests: number
  total_tokens: number
  avg_tokens_per_request: number | null
  cost: number
  model_breakdown: BusinessModelSlice[]
}

export interface BusinessUsers {
  total_users: number
  truncated: boolean
  /** Of the whole scope's tokens, never of a search (0..1). */
  top5_token_share: number
  top10_token_share: number
  items: BusinessUserRow[]
}

/** GET .../business/rankings: the three rankings of the window. */
export interface BusinessRankings {
  window: BusinessWindow
  timezone: string
  /** The models a row's `model_breakdown` keeps in that order before folding the rest into `__other__`. */
  model_palette_order: string[]
  departments: BusinessDepartments
  keys: BusinessKeys
  users: BusinessUsers
}

/* ---- 5 维多层树形透视 (#152 / #154) ————————————————————————————————————————————— */

/** The five dimensions a row hierarchy is built from (backend usage/business_pivot.go). */
export type BusinessPivotDim = 'dept' | 'user' | 'api_key' | 'model' | 'day'
/** The optional column dimension a level is crossed with; never one of `dims`. */
export type BusinessPivotColDim = 'model' | 'day' | 'dept'
/** The orders the server accepts for one level; nulls (a ratio) sink last in both directions. */
export type BusinessPivotSortBy = 'total_tokens' | 'requests' | 'cost' | 'context_reuse_rate' | 'avg_tokens_per_request' | 'active_users' | 'label'
export type BusinessPivotOrder = 'asc' | 'desc'

/** The query of one level: the hierarchy, the level being expanded, the parent filter and the ordering. */
export interface BusinessPivotQuery {
  /** 1..5 distinct dimensions, the hierarchy from the root. */
  dims: BusinessPivotDim[]
  /** 0..dims.length - 1: the level being read. */
  level: number
  /** The exact parent filter a node returned (its `filter`), passed back unchanged. */
  filter?: Record<string, string>
  sort_by?: BusinessPivotSortBy
  sort_order?: BusinessPivotOrder
  /** 1..200; the server's default is 50. */
  limit?: number
  /** ≤100 characters; the server filters its cached level by label, never re-scanning. */
  q?: string
  /** The column dimension crossed with the rows; absent (or empty) is the multi-metric table. */
  col_dim?: BusinessPivotColDim
  /** Caps the matrix's columns; the server's default is 31 for day, 8 for model / dept. */
  col_limit?: number
  /** Pins the matrix's columns in this order: a child row passes the root header's own keys. */
  col_keys?: string[]
}

/** The sums of the current parent filter: the whole scope of the level, not narrowed by limit or q. */
export interface BusinessPivotTotals {
  requests: number
  total_tokens: number
  new_input_tokens: number
  context_reuse_tokens: number
  output_tokens: number
  cost: number
  context_reuse_rate: number | null
  avg_tokens_per_request: number | null
  active_users: number
}

/** One node of a level. `filter` is the exact parent filter the next level is read with. */
export interface BusinessPivotItem {
  key: string
  label: string
  sub_label: string
  dim: BusinessPivotDim
  has_children: boolean
  filter: Record<string, string>
  requests: number
  total_tokens: number
  input_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  output_tokens: number
  cost: number
  /** Of the level's whole scope (0..1). */
  token_share: number
  context_reuse_rate: number | null
  avg_tokens_per_request: number | null
  active_users: number
  // dept
  team_id: number
  team_code: string
  total_members: number
  penetration: number | null
  is_self: boolean
  is_fallback: boolean
  // user
  native_user_id: number
  display_name: string
  email: string
  team_name: string
  // api_key
  key_id: number
  key_name: string
  app_name: string
  masked_key: string
  owner_name: string
  // model / day
  model: string
  date: string
  /** The matrix row: its non-zero column cells, keyed by column key. Absent without a `col_dim`. */
  cells?: Record<string, BusinessPivotCell>
}

/** One column's part of a row: the sums of that (row, column) pair and the figures derived from them. */
export interface BusinessPivotCell {
  requests: number
  total_tokens: number
  cost: number
  context_reuse_rate: number | null
  avg_tokens_per_request: number | null
  active_users: number
}

/**
 * One column of the matrix. `__other__` / `__earlier__` (and the `fallback` column of a dept axis) carry no label:
 * the page names them 其他 / 更早 / 历史兜底 itself.
 */
export interface BusinessPivotColumn {
  key: string
  label: string
  sub_label: string
  is_other: boolean
  requests: number
  total_tokens: number
  cost: number
  context_reuse_rate: number | null
  avg_tokens_per_request: number | null
  active_users: number
}

/** The answer of one level. */
export interface BusinessPivotResult {
  window: BusinessWindow
  timezone: string
  dims: BusinessPivotDim[]
  level: number
  dim: BusinessPivotDim
  totals: BusinessPivotTotals
  total_rows: number
  truncated: boolean
  items: BusinessPivotItem[]
  /** The matrix header; absent when the level has no `col_dim`. */
  col_dim?: BusinessPivotColDim
  columns?: BusinessPivotColumn[]
  /** A real column was folded into `__other__` / `__earlier__`. */
  cols_truncated?: boolean
  total_cols?: number
}

/** What `getBusinessErrorSummary` answers: the platform's error summary (api/dashboardAdmin.ts ErrorSummary). */
export type BusinessErrorSummary = ErrorSummary

const arrays = <T>(v: T[] | null | undefined): T[] => v ?? []

function base(scope: BusinessScope): string {
  if (scope.platform) return '/gatex/admin/dashboard/business'
  if (!scope.teamId) throw new Error('business board: a team scope needs a team id')
  return `/gatex/team/teams/${scope.teamId}/usage/business`
}

/**
 * The query as the server reads it: the window, `subtree` on a team route only (`1` unless asked off), and the rankings'
 * own fields — an undefined or empty one is not sent.
 */
function paramsOf(w: BusinessWindowParams, scope: BusinessScope, query: BusinessRankingsQuery = {}): Record<string, string | number> {
  const out: Record<string, string | number> = { period: w.period }
  if (w.period === 'custom') {
    if (w.start_time) out.start_time = w.start_time
    if (w.end_time) out.end_time = w.end_time
  } else if (w.date) {
    out.date = w.date
  }
  if (!scope.platform) out.subtree = scope.subtree === false ? 0 : 1
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue
    out[k] = v
  }
  return out
}

const summaryOf = (r: BusinessSummary): BusinessSummary => ({ ...r, models: arrays(r.models) })

const activityOf = (r: BusinessActivity): BusinessActivity => ({
  ...r,
  daily: arrays(r.daily),
  weekdays: arrays(r.weekdays),
  hours: arrays(r.hours),
  activity_tiers: { mode: r.activity_tiers?.mode ?? 'standard', tiers: arrays(r.activity_tiers?.tiers) }
})

const rankingsOf = (r: BusinessRankings): BusinessRankings => ({
  ...r,
  model_palette_order: arrays(r.model_palette_order),
  departments: {
    ...r.departments,
    totals: r.departments?.totals ?? { requests: 0, total_tokens: 0, cost: 0 },
    items: arrays(r.departments?.items).map((d) => ({ ...d, top_users: arrays(d.top_users) }))
  },
  keys: { ...r.keys, items: arrays(r.keys?.items).map((k) => ({ ...k, key_ids: arrays(k.key_ids), key_names: arrays(k.key_names), model_breakdown: arrays(k.model_breakdown) })) },
  users: { ...r.users, items: arrays(r.users?.items).map((u) => ({ ...u, model_breakdown: arrays(u.model_breakdown) })) }
})

export async function getBusinessSummary(w: BusinessWindowParams, scope: BusinessScope, signal?: AbortSignal): Promise<BusinessSummary> {
  const { data } = await http.get<BusinessSummary>(`${base(scope)}/summary`, { params: withZone(paramsOf(w, scope)), signal })
  return summaryOf(data)
}

export async function getBusinessActivity(w: BusinessWindowParams, scope: BusinessScope, signal?: AbortSignal): Promise<BusinessActivity> {
  const { data } = await http.get<BusinessActivity>(`${base(scope)}/activity`, { params: withZone(paramsOf(w, scope)), signal })
  return activityOf(data)
}

export async function getBusinessRankings(w: BusinessWindowParams, scope: BusinessScope, query: BusinessRankingsQuery = {}, signal?: AbortSignal): Promise<BusinessRankings> {
  const { data } = await http.get<BusinessRankings>(`${base(scope)}/rankings`, { params: withZone(paramsOf(w, scope, query)), signal })
  return rankingsOf(data)
}

const pivotOf = (r: BusinessPivotResult): BusinessPivotResult => ({
  ...r,
  dims: arrays(r.dims),
  columns: arrays(r.columns),
  items: arrays(r.items).map((i) => ({ ...i, filter: i.filter ?? {} }))
})

/**
 * One level of the 5-dim tree pivot (`/business/pivot`): `query.dims` names the whole hierarchy, `query.level` the one
 * being read, and `query.filter` is the parent node's own `filter` passed back unchanged. `dims` and the parent filter's
 * fields go flat on the wire, as the server reads them.
 */
export async function getBusinessPivot(w: BusinessWindowParams, scope: BusinessScope, query: BusinessPivotQuery, signal?: AbortSignal): Promise<BusinessPivotResult> {
  const params: Record<string, string | number> = { ...paramsOf(w, scope) }
  params.dims = query.dims.join(',')
  params.level = query.level
  for (const [k, v] of Object.entries(query.filter ?? {})) if (v !== '') params[k] = v
  if (query.sort_by) params.sort_by = query.sort_by
  if (query.sort_order) params.sort_order = query.sort_order
  if (query.limit) params.limit = query.limit
  if (query.q) params.q = query.q.trim()
  if (query.col_dim) {
    params.col_dim = query.col_dim
    if (query.col_limit) params.col_limit = query.col_limit
    if (query.col_keys?.length) params.col_keys = query.col_keys.join(',')
  }
  const { data } = await http.get<BusinessPivotResult>(`${base(scope)}/pivot`, { params: withZone(params), signal })
  return pivotOf(data)
}

/**
 * The platform's errors of the same window, for the board's availability line (§3.9): the same instants and the server's
 * zone, by day. Only a platform view asks; a team view shows the average response alone and calls nothing here.
 */
export async function getBusinessErrorSummary(startISO: string, endISO: string, signal?: AbortSignal): Promise<BusinessErrorSummary> {
  return getErrorSummary({ start_time: startISO, end_time: endISO, granularity: 'day' }, signal)
}
