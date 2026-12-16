/**
 * 运维监控: the read-only part of upstream's ops endpoints, unchanged (platform administrator only;
 * backend/internal/handler/admin/ops_*.go, mirrors frontend/src/api/admin/ops.ts). Everything else of ops
 * (alert rules, silences, e-mail, runtime settings, system logs) stays in the console.
 * Every endpoint answers 404 OPS_DISABLED while the upstream switch `ops_monitoring_enabled` is off.
 *
 * The windowed reads take the same filter: a `time_range` (5m..24h) or an explicit `start_time` / `end_time`
 * (ISO), and the optional `platform`, `group_id` and `model`.
 *
 * `model` (the model the caller asked for, the actual one when it named none) narrows the dashboard reads; the
 * server then reads the raw logs and echoes what it applied in `filter_applied`. A server that does not know the
 * parameter ignores it and sends no `filter_applied`: see modelFilterIgnored.
 */
import { http } from './http'
import type { PaginatedResponse } from './types'

export const OPS_TIME_RANGES = ['5m', '30m', '1h', '6h', '24h'] as const
export type OpsTimeRange = (typeof OPS_TIME_RANGES)[number]

/** What every windowed read is asked with. `time_range` and `start_time`/`end_time` are alternatives. */
export interface OpsQuery {
  time_range?: OpsTimeRange
  start_time?: string
  end_time?: string
  platform?: string
  group_id?: number | null
  model?: string
}

/** What a dashboard answer was computed with (only sent for a model-filtered read). */
export interface OpsFilterApplied {
  platform?: string
  group_id?: number | null
  model?: string
  query_mode?: string
}

/** A model was asked for, and the answer does not say it was applied: the server ignored the parameter. */
export const modelFilterIgnored = (model: string | undefined, answer: { filter_applied?: OpsFilterApplied | null } | null | undefined): boolean =>
  !!model && !!answer && answer.filter_applied?.model !== model

/** The query string of a filter: what is not set is left out (the server reads an empty value as invalid). */
export function opsParams<T extends object>(p: T): Record<string, unknown> {
  return Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined && v !== null && v !== '' && v !== 0))
}

export interface OpsRate {
  current: number
  peak: number
  avg: number
}

/** GET /admin/ops/realtime-traffic */
export interface OpsRealtime {
  /** False while the realtime monitor is switched off in the ops settings. */
  enabled: boolean
  summary: { window: string; qps: OpsRate; tps: OpsRate } | null
}

export const OPS_REALTIME_WINDOWS = ['1min', '5min', '30min', '1h'] as const
export type OpsRealtimeWindow = (typeof OPS_REALTIME_WINDOWS)[number]

export interface OpsPercentiles {
  p50_ms?: number | null
  p90_ms?: number | null
  p95_ms?: number | null
  p99_ms?: number | null
  avg_ms?: number | null
  max_ms?: number | null
}

/** service.OpsSystemMetricsSnapshot: the host and its dependencies at the last collection. */
export interface OpsSystemMetrics {
  cpu_usage_percent?: number | null
  memory_used_mb?: number | null
  memory_total_mb?: number | null
  memory_usage_percent?: number | null
  db_ok?: boolean | null
  redis_ok?: boolean | null
  db_max_open_conns?: number | null
  redis_pool_size?: number | null
  redis_conn_total?: number | null
  redis_conn_idle?: number | null
  db_conn_active?: number | null
  db_conn_idle?: number | null
  db_conn_waiting?: number | null
  goroutine_count?: number | null
  concurrency_queue_depth?: number | null
  account_switch_count?: number | null
}

/** service.OpsJobHeartbeat: the last run of one background job. */
export interface OpsJobHeartbeat {
  job_name: string
  last_run_at?: string | null
  last_success_at?: string | null
  last_error_at?: string | null
  last_error?: string | null
  last_duration_ms?: number | null
  last_result?: string | null
  updated_at?: string
}

/** The overview of a window: counts, rates and latency percentiles. Fields a server may omit are optional. */
export interface OpsOverview {
  request_count_total: number
  success_count: number
  error_count_total: number
  business_limited_count?: number
  /** Requests and errors on the SLA basis (business-limited ones left out). */
  request_count_sla?: number
  error_count_sla?: number
  upstream_error_count_excl_429_529?: number
  upstream_429_count?: number
  upstream_529_count?: number
  token_consumed?: number
  /** 0..1 */
  sla?: number
  error_rate?: number
  upstream_error_rate?: number
  qps?: OpsRate
  tps?: OpsRate
  duration?: OpsPercentiles
  ttft?: OpsPercentiles
  /** Per-request output speed (tokens/s); null while there are no samples. */
  output_tps?: { p5: number | null; p10: number | null; p50: number | null; avg: number | null; sample_count: number } | null
  health_score?: number
  system_metrics?: OpsSystemMetrics | null
  job_heartbeats?: OpsJobHeartbeat[] | null
}

export interface OpsThroughputPoint {
  bucket_start: string
  request_count: number
  token_consumed: number
  /** Account switches in the bucket (the switch-rate chart divides it by the requests). */
  switch_count?: number
  qps: number
  tps: number
}

export interface OpsThroughputTrend {
  bucket: string
  points: OpsThroughputPoint[] | null
  by_platform?: Array<{ platform: string; request_count: number; token_consumed: number }> | null
  top_groups?: Array<{ group_id: number; group_name: string; request_count: number; token_consumed: number }> | null
  filter_applied?: OpsFilterApplied | null
}

export interface OpsErrorPoint {
  bucket_start: string
  error_count_total: number
  business_limited_count: number
  error_count_sla: number
  upstream_error_count_excl_429_529: number
  upstream_429_count: number
  upstream_529_count: number
}

/** GET /admin/ops/dashboard/snapshot-v2 */
export interface OpsSnapshot {
  generated_at: string
  overview: OpsOverview
  throughput_trend: OpsThroughputTrend
  error_trend: { bucket: string; points: OpsErrorPoint[] | null }
  filter_applied?: OpsFilterApplied | null
}

export interface OpsLatencyHistogram {
  total_requests: number
  buckets: Array<{ range: string; count: number }> | null
  filter_applied?: OpsFilterApplied | null
}

export interface OpsErrorDistribution {
  total: number
  items: Array<{ status_code: number; total: number; sla: number; business_limited: number }> | null
}

/** GET /admin/ops/settings/metric-thresholds: where the cards turn amber and red (a missing one means "no threshold"). */
export interface OpsMetricThresholds {
  sla_percent_min?: number | null
  ttft_p99_ms_max?: number | null
  request_error_rate_percent_max?: number | null
  upstream_error_rate_percent_max?: number | null
}

export interface OpsAlertEvent {
  id: number
  rule_id: number
  /** P0 (most severe) to P3; older rules may carry critical / warning / info. */
  severity: string
  /** firing | resolved | manual_resolved */
  status: string
  title?: string
  description?: string
  metric_value?: number
  threshold_value?: number
  fired_at: string
  resolved_at?: string | null
  email_sent?: boolean
  created_at?: string
}

/** The filters of the alert list; it pages by cursor (the last row's `fired_at` and `id`). */
export interface OpsAlertEventsQuery {
  limit?: number
  status?: string
  severity?: string
  email_sent?: boolean
  time_range?: string
  /** An explicit window (ISO, at most 30 days) instead of `time_range`. */
  start_time?: string
  end_time?: string
  before_fired_at?: string
  before_id?: number
}

/** One failed request, or one failed upstream call (GET /admin/ops/request-errors, /upstream-errors). */
export interface OpsRequestError {
  id: number
  created_at: string
  phase: string
  type: string
  /** provider | client | platform */
  error_owner: string
  status_code: number
  platform: string
  model: string
  request_id: string
  message: string
  /** The upstream user; `user_email` is its synthetic address (`<team code>-<e-mail>`), so people are named through the resolver. */
  user_id?: number | null
  user_email: string
  api_key_id?: number | null
  api_key_name?: string
  account_id?: number | null
  account_name: string
  group_id?: number | null
  group_name: string
  inbound_endpoint?: string
  client_request_id?: string
}

/** GET /admin/ops/request-errors/:id (and upstream-errors/:id): the row with what was kept of the exchange. */
export interface OpsErrorDetail extends OpsRequestError {
  error_body: string
  error_source?: string
  upstream_endpoint?: string
  requested_model?: string
  upstream_model?: string
  /** 1 sync, 2 stream, 3 websocket */
  request_type?: number | null
  upstream_status_code?: number | null
  upstream_error_message?: string
  upstream_error_detail?: string
  upstream_errors?: string
  is_business_limited?: boolean
  api_key_prefix?: string | null
  /** Where the time went (ms): each is there only when the gateway measured it. */
  auth_latency_ms?: number | null
  routing_latency_ms?: number | null
  upstream_latency_ms?: number | null
  response_latency_ms?: number | null
  time_to_first_token_ms?: number | null
}

/** Which failed requests a list holds: those that count against the SLA, those left out of it, or both. */
export type OpsErrorView = 'errors' | 'excluded' | 'all'

/**
 * The filters of the two error lists (server side: search, status codes, view, sort, page). `phase` and
 * `error_owner` are read by the request-error list only: the upstream list is fixed to the provider's upstream
 * and account-auth failures (ops_handler.go ListUpstreamErrors), so it is never sent them. (The repository knows
 * a `status_codes_other` filter, but no list handler reads it, so it is not offered.)
 */
export interface OpsErrorsQuery extends OpsQuery {
  q?: string
  /** One upstream user / one API key (the request-error list only: GateX's 错误请求 of 调用明细). */
  user_id?: number
  api_key_id?: number
  status_codes?: string
  phase?: string
  error_owner?: string
  view?: OpsErrorView
  sort_by?: string
  sort_order?: 'asc' | 'desc'
  page: number
  page_size: number
}

/** GET /admin/ops/requests: successes and failures of the window, one row each. */
export interface OpsRequestRow {
  kind: 'success' | 'error'
  created_at: string
  request_id: string
  platform?: string
  model?: string
  duration_ms?: number | null
  first_token_ms?: number | null
  status_code?: number | null
  error_id?: number | null
  phase?: string
  severity?: string
  message?: string
  user_id?: number | null
  api_key_id?: number | null
  account_id?: number | null
  group_id?: number | null
  stream?: boolean
}

export type OpsRequestKind = 'all' | 'success' | 'error'
export type OpsRequestSort = 'created_at_desc' | 'duration_desc' | 'ttft_desc'

export interface OpsRequestsQuery extends OpsQuery {
  kind?: OpsRequestKind
  sort?: OpsRequestSort
  page: number
  /** At most 100 on this endpoint. */
  page_size: number
}

/* ---- concurrency and account availability ---- */

export interface OpsConcurrencyLoad {
  current_in_use: number
  max_capacity: number
  load_percentage: number
  waiting_in_queue: number
}

/** GET /admin/ops/concurrency: the load by platform, group and account (keyed by name / id). */
export interface OpsConcurrency {
  /** False while the realtime monitor is off. */
  enabled: boolean
  platform: Record<string, Partial<OpsConcurrencyLoad> & { platform?: string }>
  group: Record<string, Partial<OpsConcurrencyLoad> & { group_id?: number; group_name?: string; platform?: string }>
  account: Record<string, Partial<OpsConcurrencyLoad> & { account_id?: number; account_name?: string; platform?: string; group_id?: number; group_name?: string }>
}

interface OpsCounts {
  total_accounts?: number
  available_count?: number
  rate_limit_count?: number
  error_count?: number
}

/** GET /admin/ops/account-availability. */
export interface OpsAvailability {
  enabled: boolean
  platform: Record<string, OpsCounts & { platform?: string }>
  group: Record<string, OpsCounts & { group_id?: number; group_name?: string; platform?: string }>
  account: Record<
    string,
    {
      account_id?: number
      account_name?: string
      platform?: string
      group_id?: number
      group_name?: string
      status?: string
      is_available?: boolean
      is_rate_limited?: boolean
      rate_limit_remaining_sec?: number
      is_overloaded?: boolean
      overload_remaining_sec?: number
      has_error?: boolean
      error_message?: string
    }
  >
}

/** GET /admin/ops/user-concurrency. */
export interface OpsUserConcurrency {
  enabled: boolean
  user: Record<string, Partial<OpsConcurrencyLoad> & { user_id?: number; user_email?: string; username?: string }>
}

export async function getOpsRealtime(window: OpsRealtimeWindow, f: Pick<OpsQuery, 'platform' | 'group_id'> = {}, signal?: AbortSignal): Promise<OpsRealtime> {
  return (await http.get<OpsRealtime>('/admin/ops/realtime-traffic', { params: opsParams({ window, ...f }), signal })).data
}

export async function getOpsSnapshot(q: OpsQuery, signal?: AbortSignal): Promise<OpsSnapshot> {
  return (await http.get<OpsSnapshot>('/admin/ops/dashboard/snapshot-v2', { params: opsParams(q), signal })).data
}

/**
 * GET /admin/ops/dashboard/models: the models with traffic (successes and errors) in the window, platform and group,
 * most requests first: the options of the model filter. An older server without it answers 404: no options.
 */
export async function getOpsDashboardModels(q: Omit<OpsQuery, 'model'>, signal?: AbortSignal): Promise<Array<{ model: string; request_count: number }>> {
  return (await http.get<{ models: Array<{ model: string; request_count: number }> | null }>('/admin/ops/dashboard/models', { params: opsParams(q), signal })).data.models ?? []
}

export async function getOpsThroughputTrend(q: OpsQuery, signal?: AbortSignal): Promise<OpsThroughputTrend> {
  return (await http.get<OpsThroughputTrend>('/admin/ops/dashboard/throughput-trend', { params: opsParams(q), signal })).data
}

export async function getOpsLatency(q: OpsQuery, signal?: AbortSignal): Promise<OpsLatencyHistogram> {
  return (await http.get<OpsLatencyHistogram>('/admin/ops/dashboard/latency-histogram', { params: opsParams(q), signal })).data
}

export async function getOpsErrorDistribution(q: OpsQuery, signal?: AbortSignal): Promise<OpsErrorDistribution> {
  return (await http.get<OpsErrorDistribution>('/admin/ops/dashboard/error-distribution', { params: opsParams(q), signal })).data
}

export async function getOpsMetricThresholds(signal?: AbortSignal): Promise<OpsMetricThresholds> {
  return (await http.get<OpsMetricThresholds | null>('/admin/ops/settings/metric-thresholds', { signal })).data ?? {}
}

export async function listOpsAlertEvents(limit: number, signal?: AbortSignal): Promise<OpsAlertEvent[]> {
  return (await http.get<OpsAlertEvent[] | null>('/admin/ops/alert-events', { params: { limit }, signal })).data ?? []
}

export async function listOpsAlertEventsQuery(p: OpsAlertEventsQuery, signal?: AbortSignal): Promise<OpsAlertEvent[]> {
  return (await http.get<OpsAlertEvent[] | null>('/admin/ops/alert-events', { params: opsParams(p), signal })).data ?? []
}

/** The alert rules, read only (the part of GET /admin/ops/alert-rules a name needs). */
export interface OpsAlertRule {
  id: number
  name: string
}

export async function listOpsAlertRules(signal?: AbortSignal): Promise<OpsAlertRule[]> {
  return (await http.get<OpsAlertRule[] | null>('/admin/ops/alert-rules', { signal })).data ?? []
}

/** What an alert rule watches (upstream's validOpsAlertMetricTypes, handler/admin/ops_alerts_handler.go). */
export const OPS_ALERT_METRICS = [
  'success_rate',
  'error_rate',
  'upstream_error_rate',
  'cpu_usage_percent',
  'memory_usage_percent',
  'concurrency_queue_depth',
  'group_available_accounts',
  'group_available_ratio',
  'group_rate_limit_ratio',
  'account_rate_limited_count',
  'account_error_count',
  'account_error_ratio',
  'account_temp_unscheduled_count',
  'overload_account_count'
] as const
export type OpsAlertMetric = (typeof OPS_ALERT_METRICS)[number]
export const OPS_ALERT_OPERATORS = ['>', '>=', '<', '<=', '==', '!='] as const
export type OpsAlertOperator = (typeof OPS_ALERT_OPERATORS)[number]
export const OPS_ALERT_SEVERITIES = ['P0', 'P1', 'P2', 'P3'] as const
/** The statistics windows upstream accepts (minutes). */
export const OPS_ALERT_WINDOWS = [1, 5, 60] as const

/** An alert rule as upstream keeps it (service.OpsAlertRule). `filters` narrows it to a platform and / or a group. */
export interface OpsAlertRuleDetail {
  id: number
  name: string
  description: string
  enabled: boolean
  severity: string
  metric_type: string
  operator: string
  threshold: number
  window_minutes: number
  sustained_minutes: number
  cooldown_minutes: number
  notify_email: boolean
  filters?: { platform?: string; group_id?: number } | null
  last_triggered_at?: string | null
  created_at?: string
  updated_at?: string
}

/** What a rule is saved with (POST / PUT /admin/ops/alert-rules): the whole rule, upstream validates each field. */
export type OpsAlertRuleInput = Omit<OpsAlertRuleDetail, 'id' | 'last_triggered_at' | 'created_at' | 'updated_at'>

/** GET /admin/ops/alert-rules: every rule, whole. */
export async function listOpsAlertRuleDetails(signal?: AbortSignal): Promise<OpsAlertRuleDetail[]> {
  return (await http.get<OpsAlertRuleDetail[] | null>('/admin/ops/alert-rules', { signal })).data ?? []
}

export async function createOpsAlertRule(input: OpsAlertRuleInput): Promise<OpsAlertRuleDetail> {
  return (await http.post<OpsAlertRuleDetail>('/admin/ops/alert-rules', input)).data
}

export async function updateOpsAlertRule(id: number, input: OpsAlertRuleInput): Promise<OpsAlertRuleDetail> {
  return (await http.put<OpsAlertRuleDetail>(`/admin/ops/alert-rules/${id}`, input)).data
}

/** Removes the rule (upstream keeps its past events). */
export async function deleteOpsAlertRule(id: number): Promise<void> {
  await http.delete(`/admin/ops/alert-rules/${id}`)
}

/**
 * Who gets the alert e-mails (the `alert` part of GET /admin/ops/email-notification/config). `min_severity`: '' every
 * level, `info` P0-P3, `warning` P0 and P1, `critical` P0 only (upstream maps the rule's level so). `rate_limit_per_hour`
 * 0 = no cap. Upstream sends through the mail server of 系统设置 (SMTP).
 */
export interface OpsEmailAlertConfig {
  enabled: boolean
  recipients: string[]
  min_severity: '' | 'critical' | 'warning' | 'info'
  rate_limit_per_hour: number
  batching_window_seconds: number
  include_resolved_alerts: boolean
}

export async function getOpsEmailAlertConfig(signal?: AbortSignal): Promise<OpsEmailAlertConfig> {
  return (await http.get<{ alert: OpsEmailAlertConfig }>('/admin/ops/email-notification/config', { signal })).data.alert
}

/** PUT /admin/ops/email-notification/config with the alert part only: upstream leaves the report part as it is. */
export async function setOpsEmailAlertConfig(alert: OpsEmailAlertConfig): Promise<OpsEmailAlertConfig> {
  return (await http.put<{ alert: OpsEmailAlertConfig }>('/admin/ops/email-notification/config', { alert })).data.alert
}

export async function getOpsAlertEvent(id: number, signal?: AbortSignal): Promise<OpsAlertEvent> {
  return (await http.get<OpsAlertEvent>(`/admin/ops/alert-events/${id}`, { signal })).data
}

/** The failed requests: what the client saw (`request-errors`) or the upstream calls that failed (`upstream-errors`). */
export type OpsErrorKind = 'request' | 'upstream'

export async function listOpsErrors(kind: OpsErrorKind, p: OpsErrorsQuery, signal?: AbortSignal): Promise<PaginatedResponse<OpsRequestError>> {
  const { data } = await http.get<PaginatedResponse<OpsRequestError>>(kind === 'upstream' ? '/admin/ops/upstream-errors' : '/admin/ops/request-errors', { params: opsParams(p), signal })
  return { ...data, items: data.items ?? [] }
}

export const listOpsRequestErrors = (p: OpsErrorsQuery, signal?: AbortSignal) => listOpsErrors('request', p, signal)

export async function getOpsError(kind: OpsErrorKind, id: number, signal?: AbortSignal): Promise<OpsErrorDetail> {
  return (await http.get<OpsErrorDetail>(`/admin/ops/${kind === 'upstream' ? 'upstream' : 'request'}-errors/${id}`, { signal })).data
}

/** The upstream calls behind one failed request (with their bodies). */
export async function listOpsRelatedUpstreamErrors(requestErrorId: number, signal?: AbortSignal): Promise<OpsErrorDetail[]> {
  const { data } = await http.get<PaginatedResponse<OpsErrorDetail>>(`/admin/ops/request-errors/${requestErrorId}/upstream-errors`, { params: { page: 1, page_size: 100, view: 'all', include_detail: '1' }, signal })
  return data.items ?? []
}

export async function listOpsRequests(p: OpsRequestsQuery, signal?: AbortSignal): Promise<PaginatedResponse<OpsRequestRow>> {
  const { data } = await http.get<PaginatedResponse<OpsRequestRow>>('/admin/ops/requests', { params: opsParams(p), signal })
  return { ...data, items: data.items ?? [] }
}

export async function getOpsConcurrency(f: Pick<OpsQuery, 'platform' | 'group_id'>, signal?: AbortSignal): Promise<OpsConcurrency> {
  return (await http.get<OpsConcurrency>('/admin/ops/concurrency', { params: opsParams(f), signal })).data
}

export async function getOpsAvailability(f: Pick<OpsQuery, 'platform' | 'group_id'>, signal?: AbortSignal): Promise<OpsAvailability> {
  return (await http.get<OpsAvailability>('/admin/ops/account-availability', { params: opsParams(f), signal })).data
}

export async function getOpsUserConcurrency(signal?: AbortSignal): Promise<OpsUserConcurrency> {
  return (await http.get<OpsUserConcurrency>('/admin/ops/user-concurrency', { signal })).data
}
