/**
 * Own call records (upstream's user endpoints, unchanged; mirrors frontend/src/api/usage.ts):
 * GET /usage, /usage/stats, /usage/:id, /usage/errors, /usage/errors/:id
 * (backend/internal/handler/usage_handler.go, dto/types.go UsageLog, service/ops_user_error.go).
 */
import { http } from './http'
import type { PaginatedResponse } from './types'

/** dto.UsageLog: the fields the pages use. Costs are yuan (GateX bills in CNY). */
export interface UsageRecord {
  id: number
  request_id: string
  /**
   * The id of the upstream's answer as the client got it (`chatcmpl-…`, `msg_…`, `resp_…`). Only the GateX lists
   * (team and platform) carry it; null / absent = not recorded.
   */
  response_id?: string | null
  /** The HTTP status the client got; only the GateX lists carry it; null / absent = not recorded. */
  status_code?: number | null
  api_key_id: number
  group_id: number | null
  model: string
  service_tier?: string | null
  reasoning_effort?: string | null
  inbound_endpoint?: string | null
  upstream_endpoint?: string | null
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  input_cost: number
  output_cost: number
  cache_creation_cost: number
  cache_read_cost: number
  /**
   * The image part of the call, priced apart from the text (billing moves the image tokens' price out of
   * `input_cost` / `output_cost` into these). The image tokens are already inside `input_tokens` / `output_tokens`.
   * Absent in older GateX answers: read as 0 (imageParts).
   */
  image_input_tokens?: number
  image_input_cost?: number
  image_output_tokens?: number
  image_output_cost?: number
  /** Standard price before the group rate multiplier. */
  total_cost: number
  /** What was charged. */
  actual_cost: number
  rate_multiplier: number
  /** 0 balance, 1 subscription */
  billing_type: number
  billing_mode?: string | null
  request_type: string
  stream: boolean
  duration_ms: number | null
  first_token_ms: number | null
  image_count: number
  user_agent?: string | null
  ip_address?: string | null
  session_id?: string | null
  created_at: string
  api_key?: { id: number; name: string } | null
  group?: { id: number; name: string } | null

  /* ---- only in the team list (GateX usage records) ---- */
  /** The membership the call belongs to; `id` 0 when the member row has vanished. */
  member?: { id: number; email: string; display_name: string; status: string } | null
  team?: { id: number; code: string; name: string } | null

  /* ---- only in the platform list (upstream's admin usage log) ---- */
  /** The upstream user row. */
  user?: { id: number; email: string } | null
  /**
   * Who that upstream user is in GateX (filled in by the platform list from the resolve endpoint);
   * null/absent = not a GateX member row, the upstream e-mail is all there is.
   */
  who?: { name: string; email: string; team_code: string; team_name: string; member_status: string } | null
  /** The resolve request for this row's page failed: who the user is could not be read (not the same as "not a GateX member"). */
  whoFailed?: boolean
  /** The serving account. */
  account?: { id: number; name: string } | null
  /** The model actually sent upstream, when a mapping changed it. */
  upstream_model?: string | null
  /** usage_logs.upstream_model_mismatch: the upstream answered with another model than it was sent (null = not recorded). */
  upstream_model_mismatch?: boolean | null
  /** The model the upstream answered with. */
  upstream_response_model?: string | null
}

/** service.UsageStats (GET /usage/stats) */
export interface UsageStats {
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_tokens: number
  total_cost: number
  total_actual_cost: number
  average_duration_ms: number
}

/**
 * usage.RecordSummary: the totals of the records a 调用明细 query matches (GET /gatex/team/teams/:id/usage-records/summary,
 * GET /gatex/admin/usage-records/summary), the same rows the list returns for the same parameters.
 */
export interface UsageRecordSummary {
  requests: number
  /** All the input (cache read and written included) plus the output. */
  total_tokens: number
  actual_cost: number
  /** Over the rows that have a duration; null when none has. */
  average_duration_ms: number | null
}

/** service.UserErrorRequest (GET /usage/errors) */
export interface UsageErrorRow {
  id: number
  created_at: string
  model: string
  inbound_endpoint: string
  status_code: number
  /** auth, service_unavailable, upstream, internal, rate_limit, quota, invalid_request, cyber, other */
  category: string
  platform: string
  message: string
  key_name: string
  key_deleted: boolean
  client_ip?: string
  group_name?: string
  request_type?: number
  stream: boolean
  user_agent?: string
}

/** service.UserErrorRequestDetail (GET /usage/errors/:id) */
export interface UsageErrorDetail extends UsageErrorRow {
  error_body: string
  upstream_status_code?: number
}

export const USAGE_ERROR_CATEGORIES = ['auth', 'service_unavailable', 'upstream', 'internal', 'rate_limit', 'quota', 'invalid_request', 'cyber', 'other'] as const
export const REQUEST_TYPES = ['sync', 'stream', 'ws_v2', 'cyber', 'live'] as const

/** Query of GET /usage and /usage/stats. Dates are `YYYY-MM-DD` (the end day is inclusive), read in `timezone`. */
export interface UsageFilterParams {
  api_key_id?: number
  group_id?: number
  model?: string
  request_type?: string
  /** 0 balance, 1 subscription */
  billing_type?: number
  billing_mode?: string
  start_date?: string
  end_date?: string
  timezone?: string
}

export interface UsageListParams extends UsageFilterParams {
  page?: number
  page_size?: number
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export interface UsageErrorParams {
  api_key_id?: number
  model?: string
  status_code?: number
  category?: string
  start_date?: string
  end_date?: string
  timezone?: string
  page?: number
  /** at most 100 on this endpoint */
  page_size?: number
}

/** Drops unset values: the server reads an empty string as an invalid number. */
const clean = <T extends object>(p: T): Partial<T> => Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined && v !== null && v !== '')) as Partial<T>

export async function listUsageRecords(params: UsageListParams, signal?: AbortSignal): Promise<PaginatedResponse<UsageRecord>> {
  return (await http.get<PaginatedResponse<UsageRecord>>('/usage', { params: clean(params), signal })).data
}

export async function getUsageStats(params: UsageFilterParams, signal?: AbortSignal): Promise<UsageStats> {
  return (await http.get<UsageStats>('/usage/stats', { params: clean(params), signal })).data
}

export async function getUsageRecord(id: number, signal?: AbortSignal): Promise<UsageRecord> {
  return (await http.get<UsageRecord>(`/usage/${id}`, { signal })).data
}

/**
 * The 403 of /usage/errors while the administrator has the error view switched off
 * (usage_handler.go: `response.Forbidden(c, "Error requests view is disabled")`; the envelope carries no
 * reason, so the message is the only thing that tells it from any other 403).
 */
export function isErrorViewDisabled(e: unknown): boolean {
  const err = (e ?? {}) as { status?: number; message?: string }
  return err.status === 403 && /error requests view is disabled/i.test(String(err.message ?? ''))
}

/** 403 when the administrator has switched the error view off (allow_user_view_error_requests); see isErrorViewDisabled. */
export async function listUsageErrors(params: UsageErrorParams, signal?: AbortSignal): Promise<PaginatedResponse<UsageErrorRow>> {
  return (await http.get<PaginatedResponse<UsageErrorRow>>('/usage/errors', { params: clean(params), signal })).data
}

export async function getUsageError(id: number, signal?: AbortSignal): Promise<UsageErrorDetail> {
  return (await http.get<UsageErrorDetail>(`/usage/errors/${id}`, { signal })).data
}

/* ------------------------------------------------------------------------------------------------
 * Team records (GateX): backend/internal/gatex/httpapi/handlers_usage.go, usage/records.go.
 * GET /gatex/team/teams/:id/usage-records (keyset cursor), GET /gatex/team/usage-records/:id.
 * Errors: 400 GATEX_INVALID_REQUEST / GATEX_INVALID_RANGE / GATEX_RANGE_TOO_LARGE / GATEX_INVALID_CURSOR,
 * 404 GATEX_NOT_FOUND (team outside the scope), 503 GATEX_USAGE_QUERY_TIMEOUT.
 * ---------------------------------------------------------------------------------------------- */

/** usage.Record: one usage_logs row as a team admin may see it (nothing about the serving account). */
export interface TeamUsageRecordRaw {
  id: number
  request_id: string
  /** The upstream response id returned to the client; null / absent = not recorded. */
  response_id?: string | null
  /** The HTTP status returned to the client; null / absent = not recorded. */
  status_code?: number | null
  created_at: string
  model: string
  service_tier: string | null
  inbound_endpoint: string | null
  group_id: number | null
  group_name: string
  api_key_id: number
  api_key_name: string
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  input_cost: number
  output_cost: number
  cache_creation_cost: number
  cache_read_cost: number
  /** As upstream's GET /usage has them; absent in older GateX answers. */
  image_input_tokens?: number
  image_input_cost?: number
  image_output_tokens?: number
  image_output_cost?: number
  total_cost: number
  actual_cost: number
  rate_multiplier: number
  billing_type: number
  billing_mode: string | null
  request_type: string
  stream: boolean
  openai_ws_mode: boolean
  duration_ms: number | null
  first_token_ms: number | null
  ip_address: string | null
  user_agent: string | null
  member_id: number
  member_email: string
  member_display_name: string
  member_status: string
  team_id: number
  team_code: string
  team_name: string
}

/** usage.RecordPage */
export interface TeamUsagePage {
  items: TeamUsageRecordRaw[]
  /** '' on the last page */
  next_cursor: string
  has_more: boolean
  page_size: number
  total?: number
  total_timed_out?: boolean
}

export interface TeamUsageRecordParams {
  /** YYYY-MM-DD (read in `timezone`, the end day inclusive) or RFC 3339; required, at most 93 days. */
  start: string
  end: string
  timezone?: string
  subtree?: boolean
  member_id?: number
  api_key_id?: number
  group_id?: number
  /** exact */
  model?: string
  /** exact */
  request_id?: string
  /** case-insensitive substring of the response id */
  response_id?: string
  stream?: boolean
  billing_type?: number
  sort_order?: 'asc' | 'desc'
  cursor?: string
  /** at most 100 */
  page_size?: number
  with_total?: boolean
}

/** The team shape as the record every list, the export and the drawer use. */
export function fromTeamRecord(r: TeamUsageRecordRaw): UsageRecord {
  return {
    id: r.id,
    request_id: r.request_id,
    response_id: r.response_id ?? null,
    status_code: r.status_code ?? null,
    api_key_id: r.api_key_id,
    group_id: r.group_id,
    model: r.model,
    service_tier: r.service_tier,
    inbound_endpoint: r.inbound_endpoint,
    input_tokens: r.input_tokens,
    output_tokens: r.output_tokens,
    cache_creation_tokens: r.cache_creation_tokens,
    cache_read_tokens: r.cache_read_tokens,
    input_cost: r.input_cost,
    output_cost: r.output_cost,
    cache_creation_cost: r.cache_creation_cost,
    cache_read_cost: r.cache_read_cost,
    image_input_tokens: r.image_input_tokens ?? 0,
    image_input_cost: r.image_input_cost ?? 0,
    image_output_tokens: r.image_output_tokens ?? 0,
    image_output_cost: r.image_output_cost ?? 0,
    total_cost: r.total_cost,
    actual_cost: r.actual_cost,
    rate_multiplier: r.rate_multiplier,
    billing_type: r.billing_type,
    billing_mode: r.billing_mode,
    request_type: r.request_type,
    stream: r.stream,
    duration_ms: r.duration_ms,
    first_token_ms: r.first_token_ms,
    image_count: 0,
    user_agent: r.user_agent,
    ip_address: r.ip_address,
    created_at: r.created_at,
    api_key: r.api_key_name ? { id: r.api_key_id, name: r.api_key_name } : null,
    group: r.group_id !== null && r.group_name ? { id: r.group_id, name: r.group_name } : null,
    member: { id: r.member_id, email: r.member_email, display_name: r.member_display_name, status: r.member_status },
    team: r.team_id ? { id: r.team_id, code: r.team_code, name: r.team_name } : null
  }
}

const flag = (v: boolean | undefined): 1 | 0 | undefined => (v === undefined ? undefined : v ? 1 : 0)

/** A list's parameters without its paging (cursor, order, page size, count): what its summary reads. */
function withoutPaging<P extends { cursor?: string; sort_order?: 'asc' | 'desc'; page_size?: number; with_total?: boolean }>(p: P): P {
  const out = { ...p }
  delete out.cursor
  delete out.sort_order
  delete out.page_size
  delete out.with_total
  return out
}

export async function listTeamUsageRecords(teamId: number, p: TeamUsageRecordParams, signal?: AbortSignal): Promise<TeamUsagePage> {
  const params = clean({ ...p, subtree: p.subtree ? 1 : undefined, stream: flag(p.stream), with_total: p.with_total ? 1 : undefined })
  return (await http.get<TeamUsagePage>(`/gatex/team/teams/${teamId}/usage-records`, { params, signal })).data
}

/** The totals of what listTeamUsageRecords returns for the same filters (cursor, order and page size do not matter). */
export async function getTeamUsageSummary(teamId: number, p: TeamUsageRecordParams, signal?: AbortSignal): Promise<UsageRecordSummary> {
  const params = clean({ ...withoutPaging(p), subtree: p.subtree ? 1 : undefined, stream: flag(p.stream) })
  return (await http.get<UsageRecordSummary>(`/gatex/team/teams/${teamId}/usage-records/summary`, { params, signal })).data
}

export async function getTeamUsageRecord(id: number, signal?: AbortSignal): Promise<UsageRecord> {
  return fromTeamRecord((await http.get<TeamUsageRecordRaw>(`/gatex/team/usage-records/${id}`, { signal })).data)
}

/* ------------------------------------------------------------------------------------------------
 * Team failed requests (GateX): handlers_usage.go teamUsageErrors / teamUsageError, usage/team_errors.go.
 * GET /gatex/team/teams/:id/usage-errors (page / page_size), GET /gatex/team/usage-errors/:id.
 * Errors: 400 GATEX_INVALID_REQUEST / GATEX_INVALID_RANGE / GATEX_RANGE_TOO_LARGE / GATEX_PAGE_TOO_DEEP,
 * 404 GATEX_NOT_FOUND (team or row outside the scope), 503 GATEX_USAGE_QUERY_TIMEOUT.
 * ---------------------------------------------------------------------------------------------- */

/**
 * usage.TeamError: one failed request of a member as a team administrator may see it. A whitelist: nothing about
 * the serving account, the upstream's own status or error text, or the platform's attribution of the error.
 */
export interface TeamUsageError {
  id: number
  created_at: string
  /** The client request id (X-Client-Request-ID); '' when none was recorded. */
  request_id: string
  model: string
  api_key_id: number
  api_key_name: string
  /** The HTTP status the client got. */
  status_code: number
  /** One of USAGE_ERROR_CATEGORIES (the member-facing class, as in 我的 → 错误请求). */
  category: string
  message: string
  stream: boolean
  client_ip: string | null
  /** The membership the request belongs to; member_id 0 when the member row has vanished. */
  member_id: number
  member_email: string
  member_display_name: string
  member_status: string
  team_id: number
  team_code: string
  team_name: string
}

/**
 * usage.ErrorsInfo: whether the ops error log holds the whole range. It is written only while 运维监控 is on
 * (`ops_disabled`), and its cleanup removes rows older than the retention (`before_retention`).
 */
export interface ErrorLogInfo {
  available: boolean
  reason: '' | 'ops_disabled' | 'before_retention'
  retention_days: number | null
}

/** usage.TeamErrorPage. */
export interface TeamUsageErrorPage {
  items: TeamUsageError[]
  /** Every row the filters match. */
  total: number
  page: number
  page_size: number
  error_log: ErrorLogInfo
}

/** Query of GET /teams/:id/usage-errors. The range as GET /teams/:id/usage-records takes it. */
export interface TeamUsageErrorParams {
  start: string
  end: string
  timezone?: string
  subtree?: boolean
  member_id?: number
  api_key_id?: number
  model?: string
  status_code?: number
  request_id?: string
  page?: number
  /** at most 100 */
  page_size?: number
}

export async function listTeamUsageErrors(teamId: number, p: TeamUsageErrorParams, signal?: AbortSignal): Promise<TeamUsageErrorPage> {
  const { subtree, ...rest } = p
  return (await http.get<TeamUsageErrorPage>(`/gatex/team/teams/${teamId}/usage-errors`, { params: clean({ ...rest, subtree: subtree ? 1 : undefined }), signal })).data
}

export async function getTeamUsageError(id: number, signal?: AbortSignal): Promise<TeamUsageError> {
  return (await http.get<TeamUsageError>(`/gatex/team/usage-errors/${id}`, { signal })).data
}

/* ------------------------------------------------------------------------------------------------
 * Stored request / response of one call (the request log, kept in Elasticsearch in AIStack's format):
 * GET /gatex/team/usage-records/:id/body (`:id` = the usage record id) and
 * GET /gatex/team/error-records/:id/body (`:id` = the ops_error_logs id: a row of /usage/errors or of
 * /admin/ops/request-errors and /admin/ops/upstream-errors). The platform admin, the owner of the request and a
 * team admin for members in scope (while `request_log.can_read_team`) may read it; everyone else gets the 404
 * of a missing row. EVERY successful read is written to the audit log, so a body is fetched only when someone
 * opens a detail drawer.
 * Errors: 404 GATEX_NOT_FOUND, 404 GATEX_REQUEST_LOG_DISABLED, 404 GATEX_REQUEST_LOG_NO_DETAIL,
 * 404 GATEX_REQUEST_LOG_NOT_RECORDED, 503 GATEX_REQUEST_LOG_UNAVAILABLE (Retry-After),
 * 503 GATEX_REQUEST_LOG_BUSY (the read budget is full; Retry-After), 503 GATEX_REQUEST_LOG_AUDIT_FAILED.
 * ---------------------------------------------------------------------------------------------- */
export interface CallBody {
  /** The id the gateway gave the request (bare UUID, no `client:` prefix). */
  client_request_id: string
  /** The server request id (X-Request-Id of the response), '' when unknown. */
  request_id: string
  /** Completion time (RFC 3339, UTC, ms): AIStack's @timestamp / created_at. */
  created_at: string
  /** Start time (RFC 3339, UTC, ms). */
  started_at: string
  duration_ms: number
  method: string
  /** URL path only, no query. */
  path: string
  path_truncated: boolean
  status_code: number
  stream: boolean
  /** The client went away before the response was complete. */
  client_aborted: boolean
  /** The model the client asked for ('' when the gateway never read one). */
  model: string
  /** Allowlisted headers, lower-case names; credentials are never stored. Never null ({} when none). */
  request_header: Record<string, string>
  response_header: Record<string, string>
  request_content_type: string
  /** Size of the whole body; the stored `request_body` is shorter when `request_body_truncated`. */
  request_body_bytes: number
  request_body: string
  request_body_truncated: boolean
  response_body_bytes: number
  response_body: string
  response_body_truncated: boolean
  /** The last 16 KiB of a truncated stream; NOT contiguous with `response_body`. '' otherwise. */
  response_body_tail: string
  /** '' | binary | multipart | budget | route: why a body is not stored. */
  body_omitted_reason: string
}

/** What GateX records of one of the caller's own calls that upstream's GET /usage does not carry. */
export interface UsageExtras {
  request_id: string
  response_id: string | null
  status_code: number | null
}

/** The most request ids one GET /gatex/team/me/usage-extras takes. */
export const USAGE_EXTRAS_MAX = 100

/**
 * The request of getMyUsageExtras: each id its own `request_ids=` (repeated, no brackets). GateX also splits each
 * value on commas, so an id with a comma in it would be read as two; request ids are uuids and have none.
 */
export const usageExtrasRequest = (requestIds: string[]) => ({
  url: '/gatex/team/me/usage-extras',
  params: { request_ids: requestIds },
  paramsSerializer: { indexes: null }
})

/**
 * The response id and status of the caller's own calls, by request id (at most USAGE_EXTRAS_MAX, each a bare uuid or
 * `client:<uuid>`, echoed as sent). An id that is not one of the caller's calls is absent; an own call GateX did not
 * observe (the request log off) comes back with nulls.
 */
export async function getMyUsageExtras(requestIds: string[], signal?: AbortSignal): Promise<UsageExtras[]> {
  const { url, ...config } = usageExtrasRequest(requestIds)
  return (await http.get<{ items: UsageExtras[] }>(url, { ...config, signal })).data.items ?? []
}

export async function getUsageRecordBody(id: number, signal?: AbortSignal): Promise<CallBody> {
  return (await http.get<CallBody>(`/gatex/team/usage-records/${id}/body`, { signal })).data
}

export async function getErrorRecordBody(id: number, signal?: AbortSignal): Promise<CallBody> {
  return (await http.get<CallBody>(`/gatex/team/error-records/${id}/body`, { signal })).data
}

/* ------------------------------------------------------------------------------------------------
 * Platform records (GateX): GET /gatex/admin/usage-records (handlers_usage.go adminUsageRecords,
 * usage/platform_records.go), platform administrator only. Keyset cursor like the team records; the
 * filters upstream's /admin/usage also has keep upstream's semantics, the rest (team, client IP, an
 * instant range, latency and token ranges) are GateX's.
 * Errors: 400 GATEX_INVALID_REQUEST / GATEX_INVALID_RANGE / GATEX_RANGE_TOO_LARGE / GATEX_INVALID_CURSOR,
 * 404 GATEX_NOT_FOUND (team), 503 GATEX_USAGE_QUERY_TIMEOUT.
 * ---------------------------------------------------------------------------------------------- */

/** usage.PlatformRecord: the team view plus the upstream user, the serving account and the upstream side. */
export interface PlatformUsageRecordRaw extends TeamUsageRecordRaw {
  user_id: number
  /** The upstream user row's (synthetic) address. */
  user_email: string
  account_id: number | null
  account_name: string
  upstream_model: string | null
  upstream_endpoint: string | null
  reasoning_effort: string | null
  image_count: number
  upstream_model_mismatch: boolean | null
  upstream_response_model: string | null
}

export interface PlatformUsagePage extends Omit<TeamUsagePage, 'items'> {
  items: PlatformUsageRecordRaw[]
}

export interface PlatformUsageParams {
  /** RFC 3339, to the second; [start, end), at most 93 days. */
  start: string
  end: string
  team_id?: number
  subtree?: boolean
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string
  /** exact: the stored id, or `client:` + the value (the bare id the list shows) */
  request_id?: string
  /** case-insensitive substring of the response id */
  response_id?: string
  /** WebSocket calls count as streams */
  stream?: boolean
  request_type?: string
  billing_type?: number
  billing_mode?: string
  upstream_model_mismatch?: boolean
  /** the usage audit's verdict of the call's source (gatex_audit_requests): farming, suspicious, or flagged (either) */
  audit_verdict?: 'farming' | 'suspicious' | 'flagged'
  client_ip?: string
  duration_min?: number
  duration_max?: number
  first_token_min?: number
  first_token_max?: number
  tokens_min?: number
  tokens_max?: number
  sort_order?: 'asc' | 'desc'
  cursor?: string
  /** at most 100 */
  page_size?: number
  with_total?: boolean
}

/** A platform record as the record every list, the export and the drawer use. */
export function fromPlatformRecord(r: PlatformUsageRecordRaw): UsageRecord {
  const base = fromTeamRecord(r)
  const member = r.member_id > 0
  return {
    ...base,
    upstream_endpoint: r.upstream_endpoint,
    reasoning_effort: r.reasoning_effort,
    image_count: r.image_count,
    member: member ? base.member : null,
    team: member ? base.team : null,
    user: { id: r.user_id, email: r.user_email },
    who: member
      ? { name: r.member_display_name || r.member_email, email: r.member_email, team_code: r.team_code, team_name: r.team_name, member_status: r.member_status }
      : null,
    account: r.account_id !== null ? { id: r.account_id, name: r.account_name } : null,
    upstream_model: r.upstream_model,
    upstream_model_mismatch: r.upstream_model_mismatch ?? null,
    upstream_response_model: r.upstream_response_model ?? null
  }
}

export async function listPlatformUsageRecords(p: PlatformUsageParams, signal?: AbortSignal): Promise<PlatformUsagePage> {
  const params = clean({
    ...p,
    subtree: p.subtree ? 1 : undefined,
    with_total: p.with_total ? 1 : undefined,
    stream: p.stream === undefined ? undefined : p.stream ? 'true' : 'false',
    upstream_model_mismatch: p.upstream_model_mismatch === undefined ? undefined : p.upstream_model_mismatch ? 'true' : 'false'
  })
  return (await http.get<PlatformUsagePage>('/gatex/admin/usage-records', { params, signal })).data
}

/** The totals of what listPlatformUsageRecords returns for the same filters (cursor, order and page size do not matter). */
export async function getPlatformUsageSummary(p: PlatformUsageParams, signal?: AbortSignal): Promise<UsageRecordSummary> {
  const params = clean({
    ...withoutPaging(p),
    subtree: p.subtree ? 1 : undefined,
    stream: p.stream === undefined ? undefined : p.stream ? 'true' : 'false',
    upstream_model_mismatch: p.upstream_model_mismatch === undefined ? undefined : p.upstream_model_mismatch ? 'true' : 'false'
  })
  return (await http.get<UsageRecordSummary>('/gatex/admin/usage-records/summary', { params, signal })).data
}

/* ------------------------------------------------------------------------------------------------
 * Platform-wide records: upstream's admin endpoints (handler/admin/usage_handler.go), platform
 * administrator only. GET /admin/usage, /admin/usage/stats, /admin/usage/search-users,
 * /admin/usage/search-api-keys; accounts are searched with GET /admin/accounts.
 * ---------------------------------------------------------------------------------------------- */

/** dto.AdminUsageLog: the user record plus what only an administrator may see. */
export interface AdminUsageRecord extends UsageRecord {
  user_id: number
  account_id: number | null
}

export interface AdminUsageFilterParams {
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string
  stream?: boolean
  billing_type?: number
  start_date?: string
  end_date?: string
  timezone?: string
}

export interface AdminUsageListParams extends AdminUsageFilterParams {
  /** exact; the stats endpoint has no such filter */
  request_id?: string
  /**
   * Count the matching rows exactly. Without it upstream answers a cheap lower bound ("this page and one
   * more"), which a pager and an export cannot work with.
   */
  exact_total?: boolean
  page?: number
  page_size?: number
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

/** GET /admin/usage/stats */
export interface AdminUsageStats extends UsageStats {
  total_account_cost?: number
}

export async function listAdminUsage(params: AdminUsageListParams, signal?: AbortSignal): Promise<PaginatedResponse<AdminUsageRecord>> {
  return (await http.get<PaginatedResponse<AdminUsageRecord>>('/admin/usage', { params: clean(params), signal })).data
}

export async function getAdminUsageStats(params: AdminUsageFilterParams, signal?: AbortSignal): Promise<AdminUsageStats> {
  return (await http.get<AdminUsageStats>('/admin/usage/stats', { params: clean(params), signal })).data
}

/** At most 30 keys, of one user when `userId` is given. */
export async function searchUsageApiKeys(userId: number | null, q: string, signal?: AbortSignal): Promise<Array<{ id: number; name: string; user_id: number }>> {
  const params = clean({ user_id: userId ?? undefined, q })
  return (await http.get<Array<{ id: number; name: string; user_id: number }>>('/admin/usage/search-api-keys', { params, signal })).data
}

/** The first 20 accounts whose name matches (upstream GET /admin/accounts). */
export async function searchUsageAccounts(q: string, signal?: AbortSignal): Promise<Array<{ id: number; name: string }>> {
  const res = await http.get<PaginatedResponse<{ id: number; name: string }>>('/admin/accounts', { params: clean({ page: 1, page_size: 20, search: q }), signal })
  return (res.data.items ?? []).map((a) => ({ id: a.id, name: a.name }))
}
