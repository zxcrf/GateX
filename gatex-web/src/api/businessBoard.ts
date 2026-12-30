/**
 * 运营报表 (docs/gatex/design/business-token-board.md §4; backend gatex/usage/business_board.go, business_pivot.go): the
 * operational view of the gateway's usage — the totals and their 环比, the request shape, the model experience, the
 * organisation's activity, and one six-dimension tree pivot whatever the reader wants to look along. Two routes answer
 * the same shapes:
 *  - platform: GET /gatex/admin/dashboard/business/{summary,activity,pivot,facets} (30 s cache, key prefix "biz:");
 *  - team: GET /gatex/team/teams/:id/usage/business/{summary,activity,pivot,facets} (`subtree`: the team's own row only,
 *    or its subtree), the team administrator's teams, never an upstream administrator's usage.
 * Both pivots also answer .../pivot/export: a streamed .zip of every row of the window, never through the cache.
 *
 * The pivot takes six independent multi-select slicers — `models`, `task_categories`, `days` (issue 200) and `dept_ids`,
 * `user_ids`, `api_key_ids` (issue 201) — beside its `dims` / `level` hierarchy; `facets` answers their options for the
 * same window and scope.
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

/** The calendar periods the report reads: a month, a week (from Monday), or a custom [start_time, end_time). */
export type BusinessPeriod = 'month' | 'week' | 'custom'

/**
 * Where a read looks: the whole platform, or one team and (unless `subtree === false`) its subtree. A team scope needs
 * its id — the page always has one (the chosen team, or the actor's own).
 */
export interface BusinessScope {
  platform: boolean
  teamId?: number
  subtree?: boolean
}

/** The window of every read of the report (the two ends only for `period=custom`). */
export interface BusinessWindowParams {
  period: BusinessPeriod
  /** `YYYY-MM-DD` of the server's zone, for `period=month|week` (today when absent). */
  date?: string
  /** A custom window, half-open: `[start_time, end_time)`. */
  start_time?: string
  end_time?: string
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
  /**
   * The figures come from the hourly/daily summaries only (#197): `effective_end` is the Event-Time Watermark (an
   * exact hour), so the page says 每小时更新 · 截止至 …. An empty window (`effective_end` at `start`) is a running
   * period whose first hour has no summary yet — a legal empty state, not an error.
   */
  rollup_only?: boolean
}

/**
 * The figures of a window. Token identities (§3.5, backend usage/business_metrics.go):
 * `prompt_tokens = input + cache_creation + cache_read` (the whole input, Total Prompt),
 * `total_tokens = prompt_tokens + output_tokens`, `new_input_tokens = input + cache_creation`,
 * `context_reuse_tokens = cache_read`.
 *
 * `isl` / `osl` are the mean prompt / output tokens of the requests that reported usage, `ttft_ms` and `output_tps`
 * the mean censored first-token time and the token-weighted decode rate (both null without a sample), and
 * `cost_per_million_tokens` the mean price of a million tokens. Every one is null when the server could not divide.
 */
export interface BusinessTotals {
  requests: number
  prompt_tokens: number
  total_tokens: number
  new_input_tokens: number
  context_reuse_tokens: number
  output_tokens: number
  /** 输入复用率: `context_reuse_tokens / prompt_tokens`; null when there was no input at all. */
  context_reuse_rate: number | null
  /** The three parts of 总 Token (0..1, summing to 1; all 0 when the window has no tokens). */
  new_input_share: number
  /** 复用 Token 占总量: `context_reuse_tokens / total_tokens` — NOT `context_reuse_rate`. */
  context_reuse_share: number
  output_share: number
  /** Yuan; 0 in an internal zero-billing deployment (§3.8: the cost figures are hidden then). */
  cost: number
  /** The average of the requests that recorded a duration; null without a sample. */
  avg_duration_ms: number | null
  duration_sample_count: number
  /** 平均输入 ISL / 平均输出 OSL, in tokens per request with usage. */
  isl: number | null
  osl: number | null
  /** The mean censored TTFT of the samples: the rollup's own ttft_sum_ms / ttft_samples, never a percentile. */
  ttft_ms: number | null
  ttft_samples: number
  ttft_censored: number
  /**
   * 快响应达标率: the share of the samples whose right-censored TTFT is at or under 1000 ms
   * (`ttft_le_1000_count / ttft_samples`); null without a sample, and while the slice predates gatex_0056
   * and carries no bucket counter (never read as 0%).
   */
  ttft_fast_rate: number | null
  /** 慢请求占比: the share of the samples slower than 3000 ms (`ttft_gt_3000_count / ttft_samples`); same null rules. */
  ttft_slow_rate: number | null
  /** Token-weighted output rate, tokens per second of decoding. */
  output_tps: number | null
  cost_per_million_tokens: number | null
}

/** The previous window's figures, the ones 环比 compares with (the same shape as the current ones). */
export interface BusinessPrevTotals {
  requests: number
  prompt_tokens: number
  total_tokens: number
  output_tokens: number
  cost: number
  isl: number | null
  osl: number | null
  ttft_ms: number | null
  ttft_samples: number
  ttft_fast_rate: number | null
  ttft_slow_rate: number | null
  output_tps: number | null
  cost_per_million_tokens: number | null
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

/** GET .../business/summary: the overview, its comparison window and the organisation's adoption. */
export interface BusinessSummary {
  window: BusinessWindow
  timezone: string
  /** The instant the figures were read at (RFC 3339, UTC). */
  snapshot_at: string
  totals: BusinessTotals
  prev_totals: BusinessPrevTotals
  adoption: BusinessAdoption
}

/** One natural day of the window (its days only: a running period has no future zero bar). */
export interface BusinessDailyPoint {
  /** `YYYY-MM-DD` of the server's zone. */
  date: string
  requests: number
  prompt_tokens: number
  output_tokens: number
  total_tokens: number
  cost: number
  /** The distinct accounts that called that day. */
  dau: number
  /** The day's mean censored TTFT, folded from the same additive sums as the summary. */
  ttft_ms: number | null
  ttft_samples: number
  output_tps: number | null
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
  /** The day with the most tokens in the window (the same basis as `peak_hour`); null without tokens. */
  peak_date: string | null
  activity_tiers: { mode: BusinessTierMode; tiers: BusinessActivityTier[] }
  weekdays: BusinessWeekdayPoint[]
  hours: BusinessHourPoint[]
  /** The busiest hour; null when the window has no tokens at all (never 0 by default). */
  peak_hour: number | null
}

/* ---- 6 维多层树形透视 (#167 / #168) ————————————————————————————————————————————— */

/** The six dimensions a row hierarchy is built from (backend usage/business_pivot.go). */
export type BusinessPivotDim = 'day' | 'dept' | 'user' | 'api_key' | 'model' | 'task_category'
/** The orders the server accepts for one level; nulls (a ratio) sink last in both directions. */
export type BusinessPivotSortBy =
  | 'total_tokens'
  | 'prompt_tokens'
  | 'output_tokens'
  | 'requests'
  | 'cost'
  | 'context_reuse_rate'
  | 'active_users'
  | 'isl'
  | 'osl'
  | 'ttft_ms'
  | 'ttft_samples'
  | 'output_tps'
  | 'label'
export type BusinessPivotOrder = 'asc' | 'desc'

/** The query of one level: the hierarchy, the level being expanded, the parent filter, the order and the page. */
export interface BusinessPivotQuery {
  /** 1..6 distinct dimensions, the hierarchy from the root. */
  dims: BusinessPivotDim[]
  /** 0..dims.length - 1: the level being read. */
  level: number
  /** The exact parent filter a node returned (its `filter`), passed back unchanged. */
  filter?: Record<string, string>
  sort_by?: BusinessPivotSortBy
  sort_order?: BusinessPivotOrder
  /** 1..200; the server's default is 50. */
  limit?: number
  /** The page start: rows to skip within the level (the server shapes its cached level, no new read). */
  offset?: number
  /** ≤100 characters; the server filters its cached level by label, never re-scanning. */
  q?: string
  /** The raw model names the tree is narrowed to; empty means every model. */
  models?: string[]
  /** The tasktag macro keys the tree is narrowed to (`unknown` / `unlabelled` included); empty means all. */
  task_categories?: string[]
  /** The natural days (`YYYY-MM-DD`) the tree is narrowed to; empty means the whole window. */
  days?: string[]
  /** The departments the tree is narrowed to: a team id, `self` (the scope's own team) or `fallback`; empty means all. */
  dept_ids?: string[]
  /** The native user ids the tree is narrowed to; empty means every user. */
  user_ids?: string[]
  /** The API key ids the tree is narrowed to, or `none` (the calls without a named key); empty means every key. */
  api_key_ids?: string[]
}

/** The sums of the current parent filter: the whole scope of the level, not narrowed by limit, offset or q. */
export interface BusinessPivotTotals {
  requests: number
  prompt_tokens: number
  output_tokens: number
  total_tokens: number
  new_input_tokens: number
  context_reuse_tokens: number
  cost: number
  context_reuse_rate: number | null
  active_users: number
  isl: number | null
  osl: number | null
  /** The censored TTFT mean of the level (the pivot reports the additive mean, not a percentile). */
  ttft_ms: number | null
  ttft_samples: number
  output_tps: number | null
  cost_per_million_tokens: number | null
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
  prompt_tokens: number
  output_tokens: number
  total_tokens: number
  input_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  cost: number
  /** Of the level's whole scope (0..1). */
  token_share: number
  context_reuse_rate: number | null
  active_users: number
  isl: number | null
  osl: number | null
  ttft_ms: number | null
  ttft_samples: number
  output_tps: number | null
  cost_per_million_tokens: number | null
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
  // model / task_category / day
  model: string
  /** The macro key of tasktag.Taxonomy, or `unknown` / `unlabelled`. */
  task_category: string
  date: string
}

/** The answer of one level. `offset` / `has_more` page it; `totals` never narrows with the page. */
export interface BusinessPivotResult {
  window: BusinessWindow
  timezone: string
  dims: BusinessPivotDim[]
  level: number
  dim: BusinessPivotDim
  totals: BusinessPivotTotals
  total_rows: number
  offset: number
  /** The level held more rows than the limit or than the snapshot cap. */
  truncated: boolean
  /** `offset + items.length < total_rows`: the next page has rows. */
  has_more: boolean
  items: BusinessPivotItem[]
}

/** What `getBusinessErrorSummary` answers: the platform's error summary (api/dashboardAdmin.ts ErrorSummary). */
export type BusinessErrorSummary = ErrorSummary

/* ---- 数据汇总完整性 (issue 198) ————————————————————————————————————————————— */

/** How the window's gaps are attributed: complete, waiting for the next run, catching up, or stalled. */
export type BusinessCoverageStatus = 'complete' | 'pending' | 'catching_up' | 'stalled'

/** One contiguous run of settled hours without a complete summary. */
export interface BusinessCoverageGap {
  start: string
  end: string
  hours: number
  missing_hours: number
  partial_hours: number
}

/** A natural day holding at least one unsummarized hour (never a genuinely zero-traffic day). */
export interface BusinessCoverageDay {
  date: string
  status: 'missing' | 'partial'
}

/** One rollup schedule's live state (platform view only). */
export interface BusinessCoverageSchedule {
  id: string
  enabled: boolean
  next_run_at: string
  last_status: string
  last_started_at: string | null
  last_completed_window: string | null
  consecutive_failures: number
  last_error?: string
}

/** GET .../business/coverage: which settled hours of the window have no complete summary. */
export interface BusinessCoverage {
  window: BusinessWindow
  timezone: string
  rollup_only: boolean
  status: BusinessCoverageStatus
  /** Every settled hour is summarized; the page stays silent. */
  complete: boolean
  /** The days the charts must tell from a genuine zero-traffic day. */
  days: BusinessCoverageDay[]
  /** Platform view only: the intervals, the schedule state and the next run. */
  gaps?: BusinessCoverageGap[]
  schedules?: BusinessCoverageSchedule[]
  next_run_at?: string | null
  /** Platform view only: schedule_paused | schedule_failed | run_in_flight | retrying | awaiting_next_run | scheduler_missing. */
  reason?: string
}

const arrays = <T>(v: T[] | null | undefined): T[] => v ?? []

function base(scope: BusinessScope): string {
  if (scope.platform) return '/gatex/admin/dashboard/business'
  if (!scope.teamId) throw new Error('business report: a team scope needs a team id')
  return `/gatex/team/teams/${scope.teamId}/usage/business`
}

/** The window and the scope as the server reads them: `subtree` on a team route only (`1` unless asked off). */
function windowOf(w: BusinessWindowParams, scope: BusinessScope): Record<string, string | number> {
  const out: Record<string, string | number> = { period: w.period }
  if (w.period === 'custom') {
    if (w.start_time) out.start_time = w.start_time
    if (w.end_time) out.end_time = w.end_time
  } else if (w.date) {
    out.date = w.date
  }
  if (!scope.platform) out.subtree = scope.subtree === false ? 0 : 1
  return out
}

const summaryOf = (r: BusinessSummary): BusinessSummary => ({ ...r })

const activityOf = (r: BusinessActivity): BusinessActivity => ({
  ...r,
  daily: arrays(r.daily),
  weekdays: arrays(r.weekdays),
  hours: arrays(r.hours),
  activity_tiers: { mode: r.activity_tiers?.mode ?? 'standard', tiers: arrays(r.activity_tiers?.tiers) }
})

export async function getBusinessSummary(w: BusinessWindowParams, scope: BusinessScope, signal?: AbortSignal): Promise<BusinessSummary> {
  const { data } = await http.get<BusinessSummary>(`${base(scope)}/summary`, { params: withZone(windowOf(w, scope)), signal })
  return summaryOf(data)
}

export async function getBusinessActivity(w: BusinessWindowParams, scope: BusinessScope, signal?: AbortSignal): Promise<BusinessActivity> {
  const { data } = await http.get<BusinessActivity>(`${base(scope)}/activity`, { params: withZone(windowOf(w, scope)), signal })
  return activityOf(data)
}

/** The data-completeness report of the same window (issue 198): read from the summaries, never from usage_logs. */
export async function getBusinessCoverage(w: BusinessWindowParams, scope: BusinessScope, signal?: AbortSignal): Promise<BusinessCoverage> {
  const { data } = await http.get<BusinessCoverage>(`${base(scope)}/coverage`, { params: withZone(windowOf(w, scope)), signal })
  return { ...data, days: arrays(data.days), gaps: arrays(data.gaps), schedules: arrays(data.schedules) }
}

const pivotOf = (r: BusinessPivotResult): BusinessPivotResult => ({
  ...r,
  dims: arrays(r.dims),
  items: arrays(r.items).map((i) => ({ ...i, filter: i.filter ?? {} }))
})

/**
 * One level of the 6-dim tree pivot (`/business/pivot`): `query.dims` names the whole hierarchy, `query.level` the one
 * being read, and `query.filter` is the parent node's own `filter` passed back unchanged. `dims` and the parent filter's
 * fields go flat on the wire, as the server reads them, and so do the six slicers (comma-joined, on every level).
 */
export async function getBusinessPivot(w: BusinessWindowParams, scope: BusinessScope, query: BusinessPivotQuery, signal?: AbortSignal): Promise<BusinessPivotResult> {
  const params: Record<string, string | number> = { ...windowOf(w, scope) }
  params.dims = query.dims.join(',')
  params.level = query.level
  for (const [k, v] of Object.entries(query.filter ?? {})) if (v !== '') params[k] = v
  if (query.sort_by) params.sort_by = query.sort_by
  if (query.sort_order) params.sort_order = query.sort_order
  if (query.limit) params.limit = query.limit
  if (query.offset) params.offset = query.offset
  if (query.q) params.q = query.q.trim()
  if (query.models?.length) params.models = query.models.join(',')
  if (query.task_categories?.length) params.task_categories = query.task_categories.join(',')
  if (query.days?.length) params.days = query.days.join(',')
  if (query.dept_ids?.length) params.dept_ids = query.dept_ids.join(',')
  if (query.user_ids?.length) params.user_ids = query.user_ids.join(',')
  if (query.api_key_ids?.length) params.api_key_ids = query.api_key_ids.join(',')
  const { data } = await http.get<BusinessPivotResult>(`${base(scope)}/pivot`, { params: withZone(params), signal })
  return pivotOf(data)
}

/** One option of a slicer whose label alone does not identify it (a team's code, an email, a masked key under it). */
export interface BusinessFacetOption {
  /** What the query takes (a team id, `self` / `fallback`, a user id, a key id, `none`). */
  value: string
  /** The name shown; never empty. */
  label: string
  /** The second line under the label (team code / email / masked key); may be empty. */
  sub: string
}

/** The slicer options of a window and a scope (GET .../facets): already sorted, either one may be empty. */
export interface BusinessFacets {
  models: string[]
  task_categories: string[]
  /** The departments of the scope (`self` / `fallback` included). */
  depts: BusinessFacetOption[]
  /** The users with calls in the window. */
  users: BusinessFacetOption[]
  /** The API keys with calls in the window (`none` included). */
  api_keys: BusinessFacetOption[]
}

export async function getBusinessFacets(w: BusinessWindowParams, scope: BusinessScope, signal?: AbortSignal): Promise<BusinessFacets> {
  const { data } = await http.get<BusinessFacets>(`${base(scope)}/facets`, { params: withZone(windowOf(w, scope)), signal })
  return { models: arrays(data.models), task_categories: arrays(data.task_categories), depts: arrays(data.depts), users: arrays(data.users), api_keys: arrays(data.api_keys) }
}

/** The export's own query: the row dimensions (all six when absent), the six slicers and the keyword. */
export interface BusinessPivotExportQuery {
  dims?: BusinessPivotDim[]
  models?: string[]
  task_categories?: string[]
  days?: string[]
  dept_ids?: string[]
  user_ids?: string[]
  api_key_ids?: string[]
  q?: string
}

/**
 * The whole window as one .zip (backend usage/business_export.go): the flat rows of `dims` as CSV plus `METRICS.md`.
 * The name comes from the server's `Content-Disposition` (`ops-report-<scope>-<start>_<end>.zip`), with the same shape
 * as the fallback here, so a proxy that rewrites the header never loses the file's name.
 */
export async function getBusinessPivotExport(w: BusinessWindowParams, scope: BusinessScope, query: BusinessPivotExportQuery = {}, signal?: AbortSignal): Promise<{ blob: Blob; filename: string }> {
  const params: Record<string, string | number> = { ...windowOf(w, scope) }
  if (query.dims?.length) params.dims = query.dims.join(',')
  if (query.models?.length) params.models = query.models.join(',')
  if (query.task_categories?.length) params.task_categories = query.task_categories.join(',')
  if (query.days?.length) params.days = query.days.join(',')
  if (query.dept_ids?.length) params.dept_ids = query.dept_ids.join(',')
  if (query.user_ids?.length) params.user_ids = query.user_ids.join(',')
  if (query.api_key_ids?.length) params.api_key_ids = query.api_key_ids.join(',')
  if (query.q?.trim()) params.q = query.q.trim()
  const response = await http.get<Blob>(`${base(scope)}/pivot/export`, { params: withZone(params), responseType: 'blob', signal })
  const filename = filenameOf(response.headers?.['content-disposition']) || fallbackFilename(scope, w)
  return { blob: response.data, filename }
}

/** `attachment; filename="ops-report-platform-2026-12-01_2027-01-01.zip"` -> the quoted name (also the RFC 5987 form). */
function filenameOf(header: unknown): string {
  const text = String(header ?? '')
  const star = /filename\*=(?:UTF-8'')?([^;]+)/i.exec(text)
  if (star?.[1]) {
    try {
      return decodeURIComponent(star[1].trim().replace(/^"|"$/g, ''))
    } catch {
      /* a broken escape: fall through to the plain form */
    }
  }
  const plain = /filename="?([^";]+)"?/i.exec(text)
  return plain?.[1]?.trim() ?? ''
}

/** The same name the server would send, for a response whose header a proxy dropped. */
function fallbackFilename(scope: BusinessScope, w: BusinessWindowParams): string {
  const name = scope.platform ? 'platform' : `team-${scope.teamId ?? 0}`
  const day = (iso: string): string => iso.slice(0, 10)
  const start = w.period === 'custom' ? day(w.start_time ?? '') : day(w.date ?? '')
  const end = w.period === 'custom' ? day(w.end_time ?? '') : day(w.date ?? '')
  return `ops-report-${name}-${start}_${end}.zip`
}

/**
 * The platform's errors of the same window, for the report's availability line (§3.9): the same instants and the
 * server's zone, by day. Only a platform view asks; a team view shows the average response alone and calls nothing here.
 */
export async function getBusinessErrorSummary(startISO: string, endISO: string, signal?: AbortSignal): Promise<BusinessErrorSummary> {
  return getErrorSummary({ start_time: startISO, end_time: endISO, granularity: 'day' }, signal)
}
