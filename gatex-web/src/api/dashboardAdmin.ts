/**
 * GateX's platform dashboard reads (GET /gatex/admin/dashboard/*, platform administrator only;
 * backend/internal/gatex/httpapi/handlers_dashboard.go). They answer what upstream's dashboard cannot:
 * latency percentiles over a range, the latency per trend bucket and the model split (the ranking is usageRanking.ts).
 *
 * `start_time` and `end_time` are a half-open range [start, end), read in the `timezone` of the request: RFC 3339,
 * or `YYYY-MM-DDTHH:mm` / `YYYY-MM-DD HH:mm` / `YYYY-MM-DD`. Every read here names the SERVER's zone (utils/serverZone.ts,
 * `withZone`), not the browser's that http.ts adds to other reads: buckets and days are the server's. At most 93 days;
 * by hour at most 7 days, by the minute at most 24 hours.
 * NOTE: upstream's own trend read (adminDashboard.ts) takes whole days with an INCLUSIVE end day; the conversion of one
 * window to both is `gatexWindow` / `upstreamDays` in views/dashboard/dashboardRange.ts.
 */
import { withZone } from '@/utils/serverZone'
import type { PlatformModelStat, PlatformTrendPoint } from './adminDashboard'
import { http } from './http'
import type { UserLatency } from './types'

/** The buckets of a GateX trend: `YYYY-MM-DD`, `YYYY-MM-DD HH:00` (at most 7 days), `YYYY-MM-DD HH:mm` (at most 24 hours). */
export type TrendGranularity = 'day' | 'hour' | 'minute'

export interface DashboardWindow {
  start_time: string
  end_time: string
}

/** Narrows a read; absent = all. `model` is the raw usage_logs.model column, as upstream's trend filters it. */
export interface DashboardFilter {
  user_id?: number
  api_key_id?: number
  group_id?: number
  model?: string
}

/** One latency metric over the range, in milliseconds. The values are null while there is no sample. */
export interface LatencyStats {
  sample_count: number
  avg_ms: number | null
  p50_ms: number | null
  p90_ms: number | null
  p95_ms: number | null
  p99_ms: number | null
}

/** Output speed in tokens per second; the percentiles run descending: P90 is the rate 90% of requests reach. */
export interface ThroughputStats {
  sample_count: number
  avg: number | null
  p50: number | null
  p90: number | null
  p95: number | null
  p99: number | null
}

export interface LatencySummary {
  ttft: LatencyStats
  tpot: LatencyStats
  duration: LatencyStats
  tokens_per_second: ThroughputStats
  /**
   * The population behind the figures: every finished request of the range, the streamed ones (TPOT covers
   * `tpot.sample_count` of them), the streams that never got a first token (their TTFT counts as their whole duration,
   * a lower bound: a stream the upstream left silent is in the TTFT percentiles, not out of them) and the streams that
   * ended without usage (cut before the final chunk). Absent from an older server.
   */
  requests?: number
  stream_requests?: number
  ttft_censored?: number
  incomplete?: number
}

/** A bucket with rows only. `date` is the key of upstream's trend bucket (`YYYY-MM-DD`, `YYYY-MM-DD HH:00` or, by the minute, `YYYY-MM-DD HH:mm`). */
export interface LatencyBucket {
  date: string
  average_ttft_ms: number | null
  ttft_sample_count: number
  average_duration_ms: number | null
  /** First-token percentiles of the bucket's TTFT samples (absent from an older server). */
  ttft_p50_ms?: number | null
  ttft_p90_ms?: number | null
  /**
   * The mean prefill input of the same samples: uncached input plus cache writes, the part the model processes before
   * its first token (a cache hit is not processed again). Absent from an older server.
   */
  prefill_input_avg?: number | null
}

export interface LatencyTrend {
  granularity: TrendGranularity
  buckets: LatencyBucket[]
}

export type { UserLatency }

const BASE = '/gatex/admin/dashboard'

export async function getLatencySummary(p: DashboardWindow & DashboardFilter, signal?: AbortSignal): Promise<LatencySummary> {
  return (await http.get<LatencySummary>(`${BASE}/latency-summary`, { params: withZone(p), signal })).data
}

export async function getLatencyTrend(p: DashboardWindow & DashboardFilter & { granularity: TrendGranularity }, signal?: AbortSignal): Promise<LatencyTrend> {
  const data = (await http.get<LatencyTrend>(`${BASE}/latency-trend`, { params: withZone(p), signal })).data
  return { ...data, buckets: data.buckets ?? [] }
}

/**
 * Upstream's dashboard trend (requests, tokens and cost per bucket; its points field for field) read by GateX: the window
 * to the minute (upstream's own read takes whole days), by day, hour or minute; buckets with rows only, keyed as the
 * latency trend is.
 */
export async function getUsageTrend(p: DashboardWindow & DashboardFilter & { granularity: TrendGranularity }, signal?: AbortSignal): Promise<PlatformTrendPoint[]> {
  return (await http.get<{ trend: PlatformTrendPoint[] | null }>(`${BASE}/usage-trend`, { params: withZone(p), signal })).data.trend ?? []
}

/** The model split of the window to the minute, most tokens first, grouped by the raw `usage_logs.model` column (the one every dashboard filter compares). */
export async function getModelStats(p: DashboardWindow & DashboardFilter, signal?: AbortSignal): Promise<PlatformModelStat[]> {
  return (await http.get<{ models: PlatformModelStat[] | null }>(`${BASE}/models`, { params: withZone(p), signal })).data.models ?? []
}

/* The user ranking is usageRanking.ts (GET /gatex/admin/dashboard/ranking). */

/** Whether the failed attempts of a window can be trusted: when they cannot, every rate that needs them is null (never a 100 %). */
export interface ErrorsInfo {
  available: boolean
  /** '' while available. */
  reason: '' | 'ops_disabled' | 'before_retention'
  retention_days: number | null
  /** Earlier attempts the server had to drop: the success rates are then upper bounds. */
  dropped_attempts: number
}

/** One distribution of a metric: milliseconds (ttft, tpot, duration) or tokens/s (output_rate, percentiles run descending). */
export interface Dist {
  samples: number
  avg: number | null
  p50: number | null
  p75: number | null
  p90: number | null
  p95: number | null
  p99: number | null
}

export type PercentileKey = 'p50' | 'p75' | 'p90' | 'p95' | 'p99'

/**
 * One bucket of the time bar; `start` is the bucket key (`YYYY-MM-DD`, `YYYY-MM-DD HH:00` or `YYYY-MM-DD HH:mm`), `errors`
 * null while errors are unavailable; `ttft_ms` the mean first token of its `ttft_samples` samples (buckets merge weighting by them).
 * A cell of several buckets (merged by the server for `bar_cells`, or by the bar) has `end`, the key of its last one.
 */
export interface BarBucket {
  start: string
  end?: string
  requests: number
  errors: number | null
  ttft_ms: number | null
  ttft_samples: number
}

/** One upstream account's share of a model. */
export interface ProviderStat {
  account_id: number
  name: string
  platform: string
  deleted: boolean
  upstream_model: string
  upstream_model_requests: number
  other_upstream_models: number
  requests: number
  failed_attempts: number | null
  /** 0..1, null while errors are unavailable. */
  success_rate: number | null
  input_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  output_tokens: number
  /** Input + cache creation + cache read. */
  prompt_tokens: number
  total_tokens: number
  /** 0..1. */
  token_share: number
  cache_hit_rate: number | null
  /** Per request WITH usage (`usage_requests`): a stream cut before its final chunk has none and does not shrink them. */
  isl: number | null
  osl: number | null
  /** As LatencySummary's population (absent from an older server). */
  stream_requests?: number
  ttft_censored?: number
  incomplete?: number
  usage_requests?: number
  cost: number
  actual_cost: number
  account_cost: number
  ttft: Dist
  tpot: Dist
  output_rate: Dist
  duration: Dist
  bar: BarBucket[]
}

export interface Availability {
  requests: number
  final_failed: number | null
  recovered: number | null
  /** 0..1. */
  rate: number | null
}

/** GET /gatex/admin/dashboard/model-providers */
export interface ModelProviders {
  model: string
  granularity: TrendGranularity
  start: string
  end: string
  buckets: string[]
  errors: ErrorsInfo
  model_availability: Availability
  total_tokens: number
  providers: ProviderStat[]
}

export interface MappingChain {
  chain: string
  requests: number
}

export interface ProviderTrendPoint {
  start: string
  requests: number
  errors: number | null
  ttft_p50: number | null
  ttft_p90: number | null
  output_rate_p50: number | null
  output_rate_p90: number | null
  duration_avg: number | null
}

/** GET /gatex/admin/dashboard/model-providers/:account_id */
export interface ProviderDetail {
  model: string
  granularity: TrendGranularity
  start: string
  end: string
  buckets: string[]
  errors: ErrorsInfo
  provider: ProviderStat
  mapping_chains: MappingChain[]
  trend: ProviderTrendPoint[]
}

/** `bar_cells`: every provider's bar in at most that many cells, runs of buckets merged by the server (`buckets` stays the whole grid). */
export async function getModelProviders(p: DashboardWindow & { model: string; granularity: TrendGranularity; bar_cells?: number }, signal?: AbortSignal): Promise<ModelProviders> {
  const data = (await http.get<ModelProviders>(`${BASE}/model-providers`, { params: withZone(p), signal })).data
  return { ...data, buckets: data.buckets ?? [], providers: (data.providers ?? []).map((x) => ({ ...x, bar: x.bar ?? [] })) }
}

/**
 * The experience of a set of one user's served requests (usage.PerfStat): the provider distribution's figures, and the
 * request shape as means and distributions (tokens) over the requests that reported usage. Prefill = uncached input +
 * cache writes: what the model processes before its first token (a cache hit is not prefilled again).
 */
export interface PerfStat {
  requests: number
  input_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  output_tokens: number
  /** Input + cache creation + cache read. */
  prompt_tokens: number
  /** Input + cache creation. */
  prefill_tokens: number
  total_tokens: number
  cache_hit_rate: number | null
  actual_cost: number
  isl: number | null
  prefill_isl: number | null
  osl: number | null
  isl_dist: Dist
  prefill_isl_dist: Dist
  osl_dist: Dist
  stream_requests: number
  ttft_censored: number
  incomplete: number
  usage_requests: number
  ttft: Dist
  tpot: Dist
  output_rate: Dist
  duration: Dist
}

/** One route of a user's requests: a model and the upstream account that served it. */
export interface UserPerfRoute extends PerfStat {
  model: string
  account_id: number
  name: string
  platform: string
  deleted: boolean
  upstream_model: string
  other_upstream_models: number
  /** Null while errors are unavailable. */
  failed_attempts: number | null
  success_rate: number | null
}

/** GET /gatex/admin/dashboard/users/:id/performance (usage/user_performance.go). */
export interface UserPerformance {
  user_id: number
  start: string
  end: string
  errors: ErrorsInfo
  availability: Availability
  overall: PerfStat
  /** Most tokens first; a route that only failed is there too. */
  routes: UserPerfRoute[]
}

/** One upstream user's experience: at most 31 days (GATEX_PROVIDERS_RANGE_TOO_LARGE), narrowed to a key or a model. */
export async function getUserPerformance(userId: number, p: DashboardWindow & { api_key_id?: number; model?: string }, signal?: AbortSignal): Promise<UserPerformance> {
  const data = (await http.get<UserPerformance>(`${BASE}/users/${userId}/performance`, { params: withZone(p), signal })).data
  return { ...data, routes: data.routes ?? [] }
}

export async function getProviderDetail(accountId: number, p: DashboardWindow & { model: string; granularity: TrendGranularity }, signal?: AbortSignal): Promise<ProviderDetail> {
  const data = (await http.get<ProviderDetail>(`${BASE}/model-providers/${accountId}`, { params: withZone(p), signal })).data
  return { ...data, mapping_chains: data.mapping_chains ?? [], trend: data.trend ?? [], provider: { ...data.provider, bar: data.provider?.bar ?? [] } }
}

/** GET /gatex/admin/dashboard/active-members: member accounts with a request today, yesterday and this month (the server's calendar). */
export interface ActiveMembers {
  today_active: number
  yesterday_active: number
  month_active: number
  today: string
  month_start: string
  timezone: string
}

export async function getActiveMembers(signal?: AbortSignal): Promise<ActiveMembers> {
  return (await http.get<ActiveMembers>(`${BASE}/active-members`, { signal })).data
}

/**
 * The classes of the errors (backend/internal/gatex/usage/error_reasons.go): who an error is put on and whether it counts
 * against the SLA. They are upstream's ops overview split so that each error has one: the five first count against the
 * SLA (upstream's `error_count_sla`), `business_limited` is upstream's `business_limited_count`, `stream_failed` is a
 * request that failed after its answer had started (the error sent inside the stream, HTTP 200: outside the SLA as
 * upstream records it), `stream_blocked` is a stream a content policy cut after it had started (HTTP 200; upstream's
 * overview counts it nowhere). Neither of the last two is in upstream's request error list.
 */
export const ERROR_CLASSES = ['upstream', 'upstream_429', 'upstream_529', 'platform', 'client', 'business_limited', 'stream_failed', 'stream_blocked'] as const
export type ErrorClass = (typeof ERROR_CLASSES)[number]
export type ErrorClassCounts = Record<ErrorClass, number>

/**
 * Upstream failures the request survived (a retry answered): not errors of the window, but upstream's overview
 * counts them in its upstream errors (`upstream_error_count_excl_429_529` = class `upstream` + `recovered.upstream` +
 * the upstream's part of `stream_failed`, and likewise 429 and 529).
 */
export interface RecoveredCounts {
  total: number
  upstream: number
  upstream_429: number
  upstream_529: number
}

/** One reason: its errors, those of them that count against the SLA, the status codes behind them, and their classes. */
export interface ErrorReasonStat {
  key: string
  count: number
  sla: number
  codes: number[]
  classes: ErrorClassCounts
}

/** One bucket of the window, keyed like the dashboard's other trends (`YYYY-MM-DD HH:00`, `YYYY-MM-DD`), on the server's wall clock. */
export interface ErrorSummaryBucket {
  start: string
  total: number
  classes: ErrorClassCounts
  recovered: number
}

/**
 * GET /gatex/admin/dashboard/error-summary: the errors of the window by class, by reason and by bucket. Unavailable
 * (`errors.available` false: ops logging off, or the window older than the error log is kept): the counts null and the
 * lists empty, never zeros.
 */
export interface ErrorSummary {
  start: string
  end: string
  granularity: TrendGranularity
  errors: ErrorsInfo
  total: number | null
  sla: number | null
  classes: ErrorClassCounts | null
  recovered: RecoveredCounts | null
  reasons: ErrorReasonStat[]
  trend: ErrorSummaryBucket[]
}

/** `model` is the raw model column (the dashboard's filter); `platform` and `group_id` are the ops page's. */
export async function getErrorSummary(p: DashboardWindow & { granularity: TrendGranularity; model?: string; group_id?: number; platform?: string }, signal?: AbortSignal): Promise<ErrorSummary> {
  const data = (await http.get<ErrorSummary>(`${BASE}/error-summary`, { params: withZone(p), signal })).data
  return { ...data, reasons: (data.reasons ?? []).map((r) => ({ ...r, codes: r.codes ?? [] })), trend: data.trend ?? [] }
}

/**
 * GET /gatex/admin/dashboard/live (backend/internal/gatex/httpapi/handlers_live.go): the requests in flight RIGHT NOW on
 * every gateway instance, and the latency of the last minutes with and without them. Never cached: every other figure
 * comes from usage_logs, written when a request ends, so a backlog of stuck requests shows nowhere else until it ends.
 * Ages and times are milliseconds; `*_ms` instants are Unix milliseconds.
 */
export type LivePhase = 'queued' | 'waiting' | 'streaming' | 'stalled' | 'finishing'

export interface LiveCounts {
  in_flight: number
  stream: number
  /** No upstream account yet (waiting for a slot or an account). */
  queued: number
  /** Sent upstream, no output yet. */
  waiting: number
  streaming: number
  /** Had output, none for `stall_after_ms`. */
  stalled: number
  /** The answer's last frame was sent; the gateway is closing (usage, billing). */
  finishing: number
  /** Without output for at least `stall_after_ms`: queued or waiting that long, or stalled. */
  silent: number
  /** The client is gone; the gateway still reads the upstream (to bill what it produces). */
  client_gone: number
  over_1m: number
  over_5m: number
  over_30m: number
  age_p50_ms: number | null
  age_p90_ms: number | null
  age_p99_ms: number | null
  age_max_ms: number | null
  oldest_without_output_ms: number | null
}

export interface LiveAccount {
  /** 0: not yet assigned to an account. */
  account_id: number
  name: string
  platform: string
  deleted: boolean
  /** The account's slots in use (every model); null when unknown. */
  concurrency: number | null
  counts: LiveCounts
}

export interface LiveModel {
  model: string
  counts: LiveCounts
  accounts: LiveAccount[]
}

export interface LiveRequest {
  instance: string
  model: string
  path: string
  stream: boolean
  account_id: number
  account_name: string
  api_key_id: number
  api_key_name: string
  user_id: number
  phase: LivePhase
  started_at_ms: number
  age_ms: number
  ttft_ms: number | null
  since_output_ms: number | null
  output_frames: number
  client_gone: boolean
}

export interface LiveLatencyBlock {
  ttft: LatencyStats
  tpot: LatencyStats
  duration: LatencyStats
}

export interface LiveLatency {
  start: string
  end: string
  /** The finished requests of the window only. */
  completed: LiveLatencyBlock
  /** The finished ones and every in-flight one (its values are lower bounds: these percentiles are lower bounds too). */
  with_in_flight: LiveLatencyBlock
  completed_requests: number
  stream_requests: number
  ttft_censored: number
  incomplete: number
  in_flight_ttft_censored: number
}

export interface LiveDashboard {
  at: string
  /** `cluster`: every instance that published within 10s; `local`: only the instance that answered (see `warning`). */
  scope: 'cluster' | 'local'
  instances: number
  /** Requests other instances had beyond what they publish (20 000 each). */
  unpublished: number
  warning?: string
  stall_after_ms: number
  model: string
  /** The group asked for (the group of the caller's API key); 0: every group. */
  group_id?: number
  window_minutes: number
  totals: LiveCounts
  models: LiveModel[]
  /** The 20 longest-running, oldest first. */
  oldest: LiveRequest[]
  /** Null when the finished requests could not be read (`latency_error`); the in-flight figures stand on their own. */
  latency: LiveLatency | null
  latency_error?: string
}

/**
 * `group_id`: only the requests made through that group (the group of the caller's API key). `latency: false`: the
 * in-flight requests alone, the finished ones are not read (`latency` is null).
 */
export async function getLiveDashboard(p: { model?: string; window_minutes?: number; group_id?: number; latency?: boolean }, signal?: AbortSignal): Promise<LiveDashboard> {
  const params: Record<string, string | number> = {}
  if (p.model) params.model = p.model
  if (p.window_minutes) params.window_minutes = p.window_minutes
  if (p.group_id) params.group_id = p.group_id
  if (p.latency === false) params.latency = 0
  const data = (await http.get<LiveDashboard>(`${BASE}/live`, { params, signal })).data
  return {
    ...data,
    models: (data.models ?? []).map((m) => ({ ...m, accounts: m.accounts ?? [] })),
    oldest: data.oldest ?? []
  }
}


/**
 * 任务类型 (GET /gatex/admin/dashboard/tasks, usage.TaskStats): the window's usage split by the task label the gateway
 * stores with every call (backend/internal/gatex/tasktag, docs/gatex/design/task-tagging.md). Cost is `actual_cost`,
 * tokens the dashboard's total. `unknown` counts the labelled rows only: `macro_unknown` the rows no rule recognised,
 * `sub_unknown` the rows whose task within the category is unknown (macro_unknown included) — the share a stage 2 LLM
 * classifier would label. `unlabelled`: rows without a label (before tagging existed, tagging off, or calls without a
 * client request id such as WebSocket turns and batch settlements).
 */
export interface TaskFigures {
  requests: number
  total_tokens: number
  actual_cost: number
}
export interface TaskModel extends TaskFigures {
  model: string
}
/** `tag` is `macro:sub`, e.g. `software:debugging`; at most 5 models, by cost. */
export interface TaskTagStat extends TaskFigures {
  macro: string
  tag: string
  models: TaskModel[]
}
export interface TaskMacroStat extends TaskFigures {
  macro: string
}
export interface TaskStats {
  /** When the first labelled call still on record finished (tagging went live); null before any. */
  tagging_since: string | null
  /** The rows of the window from `tagging_since` on: the denominator of the labelled share. */
  since_tagging: TaskFigures
  total: TaskFigures
  labelled: TaskFigures
  unlabelled: TaskFigures
  unknown: { macro_unknown: TaskFigures; sub_unknown: TaskFigures }
  macros: TaskMacroStat[]
  tags: TaskTagStat[]
}

export async function getTaskStats(p: DashboardWindow & DashboardFilter, signal?: AbortSignal): Promise<TaskStats> {
  const data = (await http.get<TaskStats>(`${BASE}/tasks`, { params: withZone(p), signal })).data
  return {
    ...data,
    tagging_since: data.tagging_since ?? null,
    since_tagging: data.since_tagging ?? { requests: 0, total_tokens: 0, actual_cost: 0 },
    macros: data.macros ?? [],
    tags: (data.tags ?? []).map((t) => ({ ...t, models: t.models ?? [] }))
  }
}

/**
 * 按应用 (GET /gatex/admin/dashboard/tasks/apps, usage.TaskApps): the labelled calls of the window by application. The
 * name is composed when read: the key's 应用名 (`source` key), the declared title (`title`), the referer's host
 * (`referer`), the client the User-Agent names (`client`), else 未声明 (`none`). `rules` is the split by the rules'
 * label; `estimate` spreads the application's calls, tokens and cost over the labels of its classified samples by their
 * `share`, only with at least `min_samples` samples (`insufficient`: 样本不足). The first 50 applications by cost are
 * listed, the rest summed in `others`.
 */
export type TaskAppSource = 'key' | 'title' | 'referer' | 'client' | 'none'
export interface TaskShare extends TaskFigures {
  tag: string
  samples?: number
  share?: number
}
export interface TaskApp extends TaskFigures {
  name: string
  source: TaskAppSource
  rules: TaskShare[]
  samples: number
  insufficient: boolean
  estimate: TaskShare[]
}
export interface TaskApps {
  min_samples: number
  total: TaskFigures
  samples: number
  apps: TaskApp[]
  others: TaskFigures
  other_apps: number
  other_samples: number
}

export async function getTaskApps(p: DashboardWindow & DashboardFilter, signal?: AbortSignal): Promise<TaskApps> {
  const data = (await http.get<TaskApps>(`${BASE}/tasks/apps`, { params: withZone(p), signal })).data
  return { ...data, apps: (data.apps ?? []).map((a) => ({ ...a, rules: a.rules ?? [], estimate: a.estimate ?? [] })) }
}

/**
 * 任务下钻 (GET /gatex/admin/dashboard/tasks/breakdown, usage.TaskBreakdown): one task's calls split by `model`, by
 * caller (`user`: `key` is the upstream user id, the key of the user page; `detail` the e-mail, `team` the current
 * team) or by `team` (`key` is the team id, "0" for callers without a team). A team is the caller's CURRENT team;
 * `level` > 0 rolls deeper teams up to their ancestor at that depth (1: the teams right under the root). The first 20
 * groups by cost are listed, the rest summed in `others` (`other_groups` groups).
 */
export type TaskBreakdownBy = 'model' | 'user' | 'team'
export interface TaskGroup extends TaskFigures {
  key: string
  name: string
  detail?: string
  team?: string
}
export interface TaskBreakdown {
  tag: string
  by: TaskBreakdownBy
  level: number
  total: TaskFigures
  groups: TaskGroup[]
  others: TaskFigures
  other_groups: number
}

export async function getTaskBreakdown(
  p: DashboardWindow & DashboardFilter & { tag: string; by: TaskBreakdownBy; level?: number },
  signal?: AbortSignal
): Promise<TaskBreakdown> {
  const data = (await http.get<TaskBreakdown>(`${BASE}/tasks/breakdown`, { params: withZone(p), signal })).data
  return { ...data, groups: data.groups ?? [] }
}
