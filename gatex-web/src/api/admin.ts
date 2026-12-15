/** Platform administrator API (backend/internal/gatex/httpapi/api.go: /api/v1/gatex/admin/*, handlers_admin.go). */
import { http } from './http'
import type { Outcome } from './team'
import type {
  ComplianceStatus,
  ContainResult,
  CreateMemberResult,
  DrainResult,
  PaginatedResponse,
  MemberRole,
  MemberView,
  PendingStats,
  PersonListItem,
  PurgeReport,
  PersonLogoutResult,
  PersonStatusResult,
  PreflightWarning,
  ReconcileReport
} from './types'

const A = '/gatex/admin'

/* ---- people (gatex_users) ---- */

export interface ListUsersParams {
  page?: number
  page_size?: number
  /** Substring of the e-mail / display name, at most 100 characters (server side). */
  search?: string
  status?: 'active' | 'disabled' | ''
}

export async function listUsers(p: ListUsersParams, signal?: AbortSignal): Promise<PaginatedResponse<PersonListItem>> {
  const params = { page: p.page, page_size: p.page_size, ...(p.search ? { search: p.search } : {}), ...(p.status ? { status: p.status } : {}) }
  return (await http.get<PaginatedResponse<PersonListItem>>(`${A}/users`, { params, signal })).data
}

/** Every membership of one person (member views, unpaginated). */
export async function listPersonMemberships(id: number, signal?: AbortSignal): Promise<MemberView[]> {
  return (await http.get<MemberView[]>(`${A}/users/${id}/memberships`, { signal })).data
}

/** Ends every session of the person; a 500 GATEX_LOGOUT_INCOMPLETE carries `failed[]` in `error.data`. */
export async function forceLogoutPerson(id: number): Promise<PersonLogoutResult> {
  return (await http.post<PersonLogoutResult>(`${A}/users/${id}/force-logout`, {})).data
}

/** Disabling ends the person's sessions; a platform-admin holder is refused (409 GATEX_PLATFORM_ADMIN_HOLDER). */
export async function setUserStatus(id: number, status: 'active' | 'disabled'): Promise<PersonStatusResult> {
  return (await http.patch<PersonStatusResult>(`${A}/users/${id}`, { status })).data
}

export interface UserVIPState {
  user_id: number
  is_vip: boolean
  vip_granted_at?: string | null
}

/** Updates natural-person VIP fast-track privilege across all teams (PATCH /gatex/admin/users/:id/vip). */
export async function setUserVIP(id: number, isVIP: boolean): Promise<UserVIPState> {
  return (await http.patch<UserVIPState>(`${A}/users/${id}/vip`, { is_vip: isVIP })).data
}

/** The new temporary password is returned once (the person must change it at the next login). */
export async function resetUserPassword(id: number): Promise<{ temp_password: string }> {
  return (await http.post<{ temp_password: string }>(`${A}/users/${id}/reset-password`, {})).data
}

/**
 * Creates a person in their first team. The temporary password is returned once.
 * 409 GATEX_PERSON_EXISTS, 400 GATEX_INVALID_EMAIL, 409 GATEX_TEAM_DISABLED.
 */
export async function createUser(body: { email: string; display_name?: string; team_id: number; role: MemberRole }): Promise<Outcome<CreateMemberResult>> {
  const r = await http.post<CreateMemberResult>(`${A}/users`, body)
  return { data: r.data, ...(r.warning ? { warning: r.warning } : {}) }
}

/**
 * Deletes a person who has no membership left. 409 GATEX_PERSON_HAS_MEMBERSHIPS, 409 GATEX_PERSON_HAS_BALANCE
 * (`data.held[]`), 409 GATEX_PLATFORM_ADMIN_HOLDER, 500 GATEX_PURGE_INCOMPLETE (`data.failed[]`).
 */
export async function deleteUser(id: number): Promise<PurgeReport | null> {
  return (await http.delete<PurgeReport | null>(`${A}/users/${id}`)).data
}

/** What POST /admin/members/:id/settle did with the balance of a removed member's upstream row. */
export interface SettleResult {
  /** reclaimed: a positive balance went to the platform administrator's row; covered: a negative one was written off by a mint. */
  direction: 'reclaimed' | 'covered' | 'none'
  amount: number
}

export async function settleMember(memberId: number): Promise<SettleResult> {
  return (await http.post<SettleResult>(`${A}/members/${memberId}/settle`, {})).data
}

/** One upstream user id resolved to the person and team behind it. */
export interface ResolvedNativeUser {
  native_user_id: number
  member_id: number
  member_status: string
  /** The member row is purged or claimed for purge. */
  member_purged: boolean
  person: { id: number; email: string; display_name: string; deleted: boolean }
  team: { id: number; code: string; name: string; path: string; deleted: boolean }
}

/** At most this many ids per request (handlers_admin.go resolveNativeUsers). */
export const RESOLVE_MAX_IDS = 200

/** GET /admin/native-users/resolve?ids=1,2,3 (platform administrator). Ids that are no GateX member row come back in `unknown`. */
export async function resolveNativeUsers(ids: number[], signal?: AbortSignal): Promise<{ resolved: ResolvedNativeUser[]; unknown: number[] }> {
  const { data } = await http.get<{ resolved: ResolvedNativeUser[] | null; unknown: number[] | null }>(`${A}/native-users/resolve`, { params: { ids: ids.join(',') }, signal })
  return { resolved: data.resolved ?? [], unknown: data.unknown ?? [] }
}

/** One upstream user found by searchNativeUsers: its own address, and the person and team behind it (null: not a GateX member row). */
export interface NativeUserMatch {
  native_user_id: number
  /** The upstream row's own address (a member row's is the synthetic `<team code>-<e-mail>`). */
  email: string
  /** The upstream row is deleted. */
  deleted: boolean
  resolved: ResolvedNativeUser | null
}

/** The longest query searchNativeUsers takes (handlers_admin.go searchNativeUsers; longer is 400). */
export const NATIVE_USER_QUERY_MAX = 100

/**
 * GET /admin/native-users/search?q= (platform administrator): at most 30 upstream users whose person's e-mail or
 * display name, or own address or username, contains `q`. A person in two teams is found once per team. Empty `q`: none.
 */
export async function searchNativeUsers(q: string, signal?: AbortSignal): Promise<NativeUserMatch[]> {
  return (await http.get<NativeUserMatch[] | null>(`${A}/native-users/search`, { params: { q }, signal })).data ?? []
}

/* ---- system ---- */

export async function pendingStats(signal?: AbortSignal): Promise<PendingStats> {
  return (await http.get<PendingStats>(`${A}/pending`, { signal })).data
}

/** Projects up to `limit` due queue rows (server default 200, maximum 1000). */
export async function drainPending(limit?: number): Promise<DrainResult> {
  return (await http.post<DrainResult>(`${A}/pending/drain`, limit ? { limit } : {})).data
}

export async function preflight(signal?: AbortSignal): Promise<PreflightWarning[]> {
  return (await http.get<PreflightWarning[]>(`${A}/preflight`, { signal })).data
}

export interface ReconcileOptions {
  /** Team path to scan (default: the whole tree). */
  scope_path?: string
  /** Also demote / contain tampered admin rows. */
  contain_tampered?: boolean
}

export async function reconcile(opts: ReconcileOptions = {}): Promise<ReconcileReport> {
  return (await http.post<ReconcileReport>(`${A}/reconcile`, opts)).data
}

/** Demote a tampered admin row, revoke its sessions and rotate its password. */
export async function containMember(memberId: number): Promise<ContainResult> {
  return (await http.post<ContainResult>(`${A}/members/${memberId}/contain`, {})).data
}

/* ---- request log retention (AIStack CallLogRetentionSettings) ---- */

/**
 * GET / PUT /gatex/admin/request-log/retention: the daily cleanup of the stored call bodies (Elasticsearch, every
 * day at 02:00 Beijing time) and how its last round went. The settings and the summary come in one answer.
 */
export interface RequestLogRetention {
  /** The request log (Elasticsearch) is enabled on this server; false: nothing to configure. */
  available: boolean
  enabled: boolean
  /** 1..3650 */
  retention_days: number
  /** A cleanup round is in progress. */
  running: boolean
  /** The last round's outcome could not be confirmed. */
  needs_attention: boolean
  started_at: string | null
  finished_at: string | null
  last_success_at: string | null
  /** Documents older than this were deleted in the last round. */
  cutoff: string | null
  /** Documents deleted by the last round. */
  deleted: number
  /** Documents without @timestamp (never deleted). */
  missing_timestamp: number
  /** '' or a short message for the operator. */
  error: string
  /** When the settings were last saved. */
  updated_at: string | null
}

export const RETENTION_DAYS_MIN = 1
export const RETENTION_DAYS_MAX = 3650

export async function getRequestLogRetention(signal?: AbortSignal): Promise<RequestLogRetention> {
  return (await http.get<RequestLogRetention>(`${A}/request-log/retention`, { signal })).data
}

/** 400 GATEX_INVALID_REQUEST when `retention_days` is not an integer in 1..3650. */
export async function setRequestLogRetention(body: { enabled: boolean; retention_days: number }): Promise<RequestLogRetention> {
  return (await http.put<RequestLogRetention>(`${A}/request-log/retention`, body)).data
}

/* ---- 现场日志镜像 (AIStack LogMirrorSettings) ---- */

/**
 * GET / PUT / DELETE /gatex/admin/log-mirror: every gateway request mirrored to the customer's Elasticsearch in the
 * Higress `ai_model_log_YYYYMM` format. `source` says where the answer comes from; DELETE drops the saved setting.
 */
export interface LogMirrorView {
  source: 'runtime_setting' | 'deployment_config'
  enabled: boolean
  urls: string[]
  index_prefix: string
  timezone: string
  route_name_template: string
  deployment: {
    raw_credentials: boolean
    auth_mode: 'none' | 'basic' | 'api_key'
    insecure_skip_verify: boolean
    urls_locked: boolean
  }
  /** The instance that answered; the others follow within ~15 s. */
  status: { active: boolean; urls: string[]; dropped: number; failures: number }
}

export interface LogMirrorInput {
  enabled: boolean
  urls: string[]
  index_prefix: string
  timezone: string
  route_name_template: string
}

export interface LogMirrorTestResult {
  url: string
  ok: boolean
  version: string
  error: string
}

export const LOG_MIRROR_MAX_URLS = 10

export async function getLogMirror(signal?: AbortSignal): Promise<LogMirrorView> {
  return (await http.get<LogMirrorView>(`${A}/log-mirror`, { signal })).data
}

/** 400 on invalid input. */
export async function setLogMirror(body: LogMirrorInput): Promise<LogMirrorView> {
  return (await http.put<LogMirrorView>(`${A}/log-mirror`, body)).data
}

/** Back to the deployment config. */
export async function resetLogMirror(): Promise<LogMirrorView> {
  return (await http.delete<LogMirrorView>(`${A}/log-mirror`)).data
}

export async function testLogMirror(urls: string[]): Promise<{ results: LogMirrorTestResult[] }> {
  return (await http.post<{ results: LogMirrorTestResult[] }>(`${A}/log-mirror/test`, { urls })).data
}

/**
 * 系统设置 · 任务打标 (GET / PUT / DELETE /gatex/admin/task-tag, tasktag.View): the headers an application declares
 * itself in, and the sampled classification by a small model. Each item has the value that applies, its `source`
 * (`runtime_setting` saved here, `deployment_config` from the deployment, `default`), the deployment value it falls
 * back to, and whether it can be changed here. The classifier's key is deployment configuration only: the view says
 * whether one is set (`llm_api_key_set`), never what it is; while it is set the classifier's address cannot be changed
 * here (`base_url_locked`). `llm_source` is where the classifier model comes from (`usage_audit`: the 用量审计
 * settings), '' when none is set (samples are then dropped). `status` are the counters of the instance that answered.
 */
export type TaskTagSource = 'runtime_setting' | 'deployment_config' | 'default'
export interface TaskTagItem<T> {
  value: T
  source: TaskTagSource
  deployment: T
  editable: boolean
}
export interface TaskTagItems {
  enabled: TaskTagItem<boolean>
  title_headers: TaskTagItem<string[]>
  referer_headers: TaskTagItem<string[]>
  sample_rate: TaskTagItem<number>
  sample_max_per_minute: TaskTagItem<number>
  sample_turn_chars: TaskTagItem<number>
  sample_total_chars: TaskTagItem<number>
  sample_min_samples: TaskTagItem<number>
  llm_base_url: TaskTagItem<string>
  llm_model: TaskTagItem<string>
  llm_timeout_seconds: TaskTagItem<number>
}
export type TaskTagKey = keyof TaskTagItems
export interface TaskTagView {
  items: TaskTagItems
  llm_api_key_set: boolean
  llm_source: '' | 'runtime_setting' | 'deployment_config' | 'usage_audit'
  base_url_locked: boolean
  rules_version: number
  status: { sampled: number; classified: number; dropped: number; failed: number }
}
/** PUT body: a field left out takes the deployment value; there is no key field. */
export type TaskTagInput = Partial<{ [K in TaskTagKey]: TaskTagItems[K]['value'] }>

export async function getTaskTag(signal?: AbortSignal): Promise<TaskTagView> {
  return (await http.get<TaskTagView>(`${A}/task-tag`, { signal })).data
}

/** 400 names the refused field ("sample_rate: ..."). */
export async function setTaskTag(body: TaskTagInput): Promise<TaskTagView> {
  return (await http.put<TaskTagView>(`${A}/task-tag`, body)).data
}

/** Back to the deployment config. */
export async function resetTaskTag(): Promise<TaskTagView> {
  return (await http.delete<TaskTagView>(`${A}/task-tag`)).data
}

/* ---- compliance (upstream /admin/compliance, outside the guard) ---- */

export async function getComplianceStatus(signal?: AbortSignal): Promise<ComplianceStatus> {
  return (await http.get<ComplianceStatus>('/admin/compliance', { signal })).data
}

/** The phrase must be typed by the administrator; the server compares it with the expected one. */
export async function acceptCompliance(phrase: string): Promise<ComplianceStatus> {
  return (await http.post<ComplianceStatus>('/admin/compliance/accept', { phrase, language: 'zh' })).data
}
