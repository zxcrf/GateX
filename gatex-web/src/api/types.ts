/** Shared API types. Only gatexAuth.ts and the session layer know the GateX auth contract. */

/**
 * Success / handler-error envelope (backend/internal/pkg/response/response.go:16). `code` is 0 on
 * success and the HTTP status on errors; GateX errors always carry `reason`.
 */
export interface ApiResponse<T = unknown> {
  code: number
  message: string
  reason?: string
  metadata?: Record<string, string>
  data?: T
}

/**
 * Rejection shape produced by http.ts (mirrors upstream frontend/src/api/client.ts).
 *
 * Three wire shapes end up here:
 * - handler / GateX errors: numeric `code` (= HTTP status) + `reason`;
 * - upstream middleware errors (JWT auth, panel limiter; server/middleware/middleware.go:78):
 *   string `code` such as `TOKEN_EXPIRED`, no `reason`;
 * - the login rate limiter (internal/middleware/rate_limiter.go:196): `{error, message}`, no `code`.
 */
export interface ApiError {
  status: number
  code?: number | string
  message: string
  reason?: string
  metadata?: Record<string, unknown>
  /** Error bodies that carry data (403 GATEX_CHALLENGE_REQUIRED, 500 reports). */
  data?: unknown
  /** From the `Retry-After` header (429, 503 GATEX_RETRY). */
  retry_after_seconds?: number
  /** 503 GATEX_RETRY: nothing was applied; sending the same request again is expected to work. */
  retryable?: boolean
}

/** Attached to a 202 GATEX_PROJECTION_PENDING response: the change is recorded and will converge. */
export interface ApiWarning {
  reason: string
  message: string
}

export type CaptchaProvider = 'turnstile' | 'tencent' | 'aliyun' | 'none'

/** Body (`data`, mirrored in `metadata`) of 403 GATEX_CHALLENGE_REQUIRED (handlers_auth.go:76). */
export interface CaptchaChallenge {
  provider: CaptchaProvider | string
  /** Turnstile site key / Tencent CaptchaAppId. */
  site_key?: string
  /** Not sent by the backend today (Tencent defaults to the mainland site). */
  region?: string
}

/** An arithmetic question for the sign-in page (POST /gatex/auth/captcha): a picture, valid for `expires_in` seconds, answered once. */
export interface LoginCaptchaQuestion {
  captcha_id: string
  /** `data:image/png;base64,...` of "a + b = ?" or "a x b = ?" (the answer is a whole number of at most three digits). */
  image: string
  expires_in: number
}

/** GET /gatex/auth/login-options: how the sign-in is protected. `math` is asked on every login (`required`). */
export interface LoginOptions {
  captcha: {
    provider: 'math' | 'none' | 'turnstile' | 'tencent' | string
    required: boolean
    expire_seconds?: number
    site_key?: string
    extra?: Record<string, unknown>
  }
  /** The sign-in is the cookie shared with AIStack: the browser may already have one. */
  shared_session?: boolean
}

/** Proof sent with the next login attempt (handlers_auth.go:18 loginReq). */
export interface CaptchaProof {
  captcha_id?: string
  captcha_answer?: string
  turnstile_token?: string
  tencent_captcha_ticket?: string
  tencent_captcha_randstr?: string
  /** The second factor: asked for at login under the shared sign-in (400 TOTP_REQUIRED). */
  totp_code?: string
}

export type Role = 'platform_admin' | 'team_admin' | 'team_member'
export type MemberRole = 'team_admin' | 'team_member'

export interface Team {
  id: number
  code: string
  name: string
  /** Ancestor ids including self, e.g. `/1/7/12/`. */
  path: string
}

/** authsvc.MembershipView (authsvc/service.go:138). */
export interface Membership {
  member_id: number
  role: MemberRole
  status: string
  /** Upstream user row of this membership. */
  native_user_id: number
  team: Team
}

/** authsvc.PersonView (authsvc/service.go:121). */
export interface GatexUser {
  id: number
  email: string
  display_name: string
  must_change_password: boolean
  last_login_at?: string
}

export interface GatexLoginResponse {
  session_token: string
  expires_at: string | number
  user: GatexUser
  memberships: Membership[]
}

/** Upstream user row (the shared `auth_user` key). Only id and role are relied upon. */
export interface UpstreamUser {
  id: number
  email?: string
  username?: string
  role: string
  [key: string]: unknown
}

export interface TokenPair {
  access_token: string
  /** Absent, like expires_in, under the sign-in shared with AIStack. */
  refresh_token?: string
  expires_in?: number
  token_type: string
}

/** selectedMember (handlers_auth.go:113) and selectedMemberCtx (handlers_team.go:27). */
export interface SelectedMember {
  id: number
  role: MemberRole
  status: string
  native_user_id: number
}

/** selectTeamResp (handlers_auth.go:120). */
export interface SelectTeamResponse extends TokenPair {
  user: UpstreamUser
  member: SelectedMember
  team: Team
}

/** contextResp of GET /gatex/team/context (handlers_team.go:19). */
export interface TeamContext {
  member: SelectedMember
  team: Team
  /** The MEMBER role, also for the platform admin (whose row is a root-team admin). Use `platform`. */
  role: MemberRole
  /** The caller is a genuine platform administrator. */
  platform: boolean
  /** Id of the team where the caller's scope starts (own team; the root team for the platform admin). */
  scope_root: number
  /** Absent on a server without the request log. */
  request_log?: RequestLogCaps
  /**
   * 「Higress 迁移」 is switched on in the server configuration (gatex.higress_import.enabled, off by default) and
   * the caller is the platform administrator. Absent on an older server: off.
   */
  higress_import?: boolean
}

/** requestLogCaps (handlers_reqlog.go): what the caller can do with stored request / response bodies. */
export interface RequestLogCaps {
  /** The request log is on and readable on this server. Everyone may read the bodies of their own requests. */
  enabled: boolean
  /** The caller may also read other members' bodies (platform admin; team admin while the operator allows it). */
  can_read_team: boolean
}

/** Persisted `gatex:member` value. */
export interface CurrentMember {
  member_id: number
  role: MemberRole
  team: Team
  /** Upstream user row this member maps to (select-team `member.native_user_id`); must equal `auth_user.id`. */
  native_user_id: number
  /** `platform` of /gatex/team/context: the only source of the platform_admin role. */
  platform: boolean
  /** `scope_root` of /gatex/team/context. */
  scope_root: number
  /** `request_log` of /gatex/team/context (absent = off). */
  request_log?: RequestLogCaps
  /** `higress_import` of /gatex/team/context (absent = off). */
  higress_import?: boolean
}

/* ---- Upstream user-facing types (copied from frontend/src/types/index.ts and api/usage.ts) ---- */

/** frontend/src/types/index.ts:491 */
export interface PaginatedResponse<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  pages: number
}

/** Subset of upstream `Group` (types/index.ts:579) that the user-facing pages read. */
export interface Group {
  id: number
  name: string
  description: string
  platform: string
  rate_multiplier: number
  is_exclusive: boolean
  status: 'active' | 'inactive'
  subscription_type: string
}

export type ApiKeyStatus = 'active' | 'inactive' | 'quota_exhausted' | 'expired'

/** frontend/src/types/index.ts:749 */
export interface ApiKey {
  id: number
  user_id: number
  key: string
  name: string
  group_id: number | null
  status: ApiKeyStatus
  /** Go nil slice -> null */
  ip_whitelist: string[] | null
  ip_blacklist: string[] | null
  last_used_at: string | null
  last_used_ip: string | null
  /** In the platform's currency (yuan), 0 = unlimited */
  quota: number
  quota_used: number
  expires_at: string | null
  created_at: string
  updated_at: string
  current_concurrency: number
  group?: Group
  rate_limit_5h: number
  rate_limit_1d: number
  rate_limit_7d: number
  usage_5h: number
  usage_1d: number
  usage_7d: number
  window_5h_start: string | null
  window_1d_start: string | null
  window_7d_start: string | null
  /** `omitempty` upstream: absent unless a window is running. */
  reset_5h_at?: string
  reset_1d_at?: string
  reset_7d_at?: string
}

/** frontend/src/types/index.ts:781 */
export interface CreateApiKeyRequest {
  name: string
  group_id?: number | null
  custom_key?: string
  ip_whitelist?: string[]
  ip_blacklist?: string[]
  quota?: number
  expires_in_days?: number
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
}

/** frontend/src/types/index.ts:794. `expires_at: ''` clears the expiry (KeysView.vue:1864). */
export interface UpdateApiKeyRequest {
  name?: string
  group_id?: number | null
  status?: 'active' | 'inactive'
  /** null/absent = no change, [] = clear */
  ip_whitelist?: string[] | null
  ip_blacklist?: string[] | null
  quota?: number
  expires_at?: string | null
  reset_quota?: boolean
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
  reset_rate_limit_usage?: boolean
}

export interface ListKeysParams {
  page?: number
  page_size?: number
  search?: string
  status?: string
  /** 0 = keys without a group */
  group_id?: number | string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

/** frontend/src/api/usage.ts:33 (UserDashboardStats), by_platform omitted. */
export interface UserDashboardStats {
  total_api_keys: number
  active_api_keys: number
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_tokens: number
  total_cost: number
  total_actual_cost: number
  today_requests: number
  today_input_tokens: number
  today_output_tokens: number
  today_cache_creation_tokens: number
  today_cache_read_tokens: number
  today_tokens: number
  today_cost: number
  today_actual_cost: number
  average_duration_ms: number
  rpm: number
  tpm: number
}

/** frontend/src/types/index.ts:2067 */
export interface TrendDataPoint {
  date: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number
  actual_cost: number
}

/** frontend/src/api/usage.ts:73 */
export interface TrendResponse {
  trend: TrendDataPoint[]
  start_date: string
  end_date: string
  granularity: string
}

/* ---- GateX team API (backend/internal/gatex/httpapi/dto.go) ---- */

export type TeamStatus = 'active' | 'disabled'
export type MemberStatus = 'active' | 'disabled' | 'removed'

/** dto.go:27 teamDTO */
export interface TeamNode {
  id: number
  code: string
  name: string
  parent_id: number | null
  /** 'root' | 'business' */
  kind: string
  status: TeamStatus
  path: string
  /** root = 0, max 8 (domain.MaxTeamDepth) */
  depth: number
  created_at: string
  updated_at: string
}

/** handlers_team.go listTeams: teamDTO plus `member_count` (direct, non-removed members). */
export interface TeamListItem extends TeamNode {
  member_count: number
}

/** dto.go:48 personDTO */
export interface PersonInfo {
  id: number
  email: string
  display_name: string
  status: string
  disabled_reason?: string
  must_change_password: boolean
  last_login_at?: string
  is_vip?: boolean
  vip_granted_at?: string | null
}

/** dto.go personListItemDTO (GET /admin/users) */
export interface PersonListItem extends PersonInfo {
  /** The person's non-removed memberships in live teams. */
  membership_count: number
  /** The sum of the upstream balances of those memberships (each membership is its own upstream account). */
  balance: number
}

/** dto.go personLogoutDTO (POST /admin/users/:id/force-logout; a 500 carries it as `data`) */
export interface PersonLogoutResult {
  sessions_revoked: boolean
  memberships: number
  admin_row_untouched: boolean
  failed: RowFailure[]
}

/** dto.go:68 memberDTO */
export interface MemberRow {
  id: number
  team_id: number
  gatex_user_id: number
  role: MemberRole
  status: MemberStatus
  native_user_id: number
  created_at: string
  updated_at: string
}

/** dto.go:88 memberViewDTO (list item of GET /teams/:id/members) */
export interface MemberView extends MemberRow {
  person: PersonInfo
  team: TeamNode
  /** The status after the team chain and the person are taken into account: can the membership be used. */
  effective_status: string
  /** What to show: `removed` for a removed membership, else equal to `effective_status` (see house/memberStatus.ts). */
  display_status?: string
  /** The member's upstream balance (display only). */
  balance: number
  /** Upstream request limits (0 RPM = unlimited). */
  concurrency?: number
  rpm_limit?: number
}

export interface ActiveKeyBrief {
  id: number
  name: string
  group_id: number | null
  group_name: string
}

export interface GroupBrief {
  id: number
  name: string
}

export interface MoveMissingGroup {
  group_id: number
  group_name: string
  key_names: string[]
}

export type RolePolicy = 'keep' | 'team_member' | 'team_admin'

export interface MovePrecheckItem {
  member_id: number
  email: string
  display_name: string
  current_team_name: string
  current_team_code: string
  current_role: MemberRole
  next_role: MemberRole
  status: MemberStatus
  balance: number
  active_keys: ActiveKeyBrief[]
  ok: boolean
  block_code?: string
  missing_groups: MoveMissingGroup[]
}

export interface MovePrecheckResult {
  target_team: TeamNode
  target_groups: GroupBrief[]
  items: MovePrecheckItem[]
  pass_count: number
  block_count: number
}

export type BatchItemStatus = 'ok' | 'pending' | 'skipped' | 'failed'

export interface BatchMemberOutcome {
  member_id: number
  email: string
  display_name: string
  status: BatchItemStatus
  code: string
  before?: string
  after?: string
  detail?: string
}

export interface BatchResult {
  succeeded: BatchMemberOutcome[]
  skipped: BatchMemberOutcome[]
  failed: BatchMemberOutcome[]
}

/** dto.go:99 createMemberResp. `temp_password` is present once (also on 202). */
export interface CreateMemberResult {
  member: MemberRow
  person: PersonInfo
  new_person: boolean
  reactivated: boolean
  temp_password?: string
}

/** dto.go:119 keyDTO (GET /members/:id/keys; the key is masked server side) */
export interface MemberKey {
  id: number
  name: string
  masked_key: string
  group_id: number | null
  status: string
  last_used_at: string | null
  created_at: string
  expires_at: string | null
  quota: number
  quota_used: number
}

/**
 * transfer / reclaim: between an administrator and a member; mint: a platform administrator creates balance on a
 * member (no `from`); deduct: a platform administrator takes balance off a member (no `to`, the money leaves).
 */
export type TransferKind = 'transfer' | 'reclaim' | 'mint' | 'deduct' | string

/**
 * dto.go:141 transferDTO. `from`/`to` are NATIVE (upstream) user ids (teamsvc/balance.go), `actor_member_id` is a member id.
 * An id outside the viewer's scope is masked: null with the matching `*_external` flag.
 */
export interface TransferRow {
  id: number
  kind: TransferKind
  amount: number
  notes: string
  created_at: string
  actor_member_id: number | null
  from: number | null
  to: number | null
  actor_external: boolean
  from_external: boolean
  to_external: boolean
}

/** dto.go:171 ledgerDTO (the row a balance operation wrote). */
export interface LedgerRow {
  id: number
  kind: TransferKind
  amount: number
  notes: string
  created_at: string
  actor_member_id: number | null
  from_native_user_id: number | null
  to_native_user_id: number | null
  actor_native_user_id: number | null
}

/** dto.go:191 teamGroupDTO */
export interface TeamGroup {
  team_id: number
  group_id: number
  granted_by_member_id: number | null
  created_at: string
}

export type RowFailureReason = 'PROJECTION_FAILED' | 'CONTAINED_BY_DISABLING' | 'REVOCATION_NOT_CONTAINED'

/** dto.go:204 rowFailureDTO */
export interface RowFailure {
  member_id: number
  native_user_id: number
  reason: RowFailureReason | string
  /** The row was disabled upstream to contain the failure. */
  disabled: boolean
  /** The revoked access is still usable on this row. */
  exposed: boolean
}

/** dto.go:257 grantResultDTO (PUT /teams/:id/groups) */
export interface GrantResult {
  granted: number[]
  revoked: number[]
  members_synced: number
  failed: RowFailure[]
}

/** dto.go:271 purgeReportDTO (DELETE /teams/:id) */
export interface PurgeReport {
  purged: number[]
  failed: RowFailure[]
}

/** handlers_team.go:121 patchTeamResp */
export interface PatchTeamResult extends TeamNode {
  skipped_protected?: number
}

/** dto.go:285 removeResultDTO */
export interface RemoveResult {
  person_disabled: boolean
  admin_row_untouched: boolean
  /** The balance the removal moved from the member's row to the acting administrator's own row (0 when none). */
  reclaimed_amount?: number
}

/**
 * dto.go heldBalanceDTO: a member row whose upstream row still holds balance. Carried as `data.held[]` by
 * 409 GATEX_TEAM_HAS_BALANCE, GATEX_PERSON_HAS_BALANCE and GATEX_MEMBER_HAS_FROZEN_BALANCE.
 */
export interface HeldBalance {
  member_id: number
  native_user_id: number
  team_id: number
  team_code: string
  balance: number
  /** An upstream hold that has not settled yet. */
  frozen: number
}

/** usage/usage.go:35 Metrics (embedded, flattened in the JSON) */
export interface UsageMetrics {
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
}

/**
 * A user's first-token and per-output-token times over the window (ms): TTFT over the streamed requests with a first
 * token (a stream that never got one counts with its duration, a lower bound), TPOT over the streamed ones with at least
 * 10 output tokens (the dashboard's TTFT / TPOT rules); the percentiles of the provider distribution. A percentile is
 * null without a sample. The last three are the population: the streamed requests (the TPOT coverage is
 * `tpot_samples / stream_requests`), the streams without a first token, the streams cut before their usage.
 */
export interface UserLatency {
  ttft_samples: number
  ttft_p50_ms: number | null
  ttft_p75_ms: number | null
  ttft_p90_ms: number | null
  ttft_p95_ms: number | null
  ttft_p99_ms: number | null
  tpot_samples: number
  tpot_p50_ms: number | null
  tpot_p75_ms: number | null
  tpot_p90_ms: number | null
  tpot_p95_ms: number | null
  tpot_p99_ms: number | null
  stream_requests: number
  ttft_censored: number
  incomplete: number
}

/** usage/usage.go:72 MemberUsage */
export interface MemberUsage extends UsageMetrics {
  member_id: number
  native_user_id: number
  gatex_user_id: number
  email: string
  display_name: string
  team_id: number
  team_code: string
  member_status: string
  cost: number
  today_cost: number
  /** The member's TTFT / TPOT over the range; absent when the member made no request in it. */
  latency?: UserLatency
}

/** usage/usage.go:88 TeamCost (own members only; `subtree_cost` includes descendants) */
export interface TeamUsageRow extends UsageMetrics {
  team_id: number
  code: string
  name: string
  path: string
  cost: number
  today_cost: number
  subtree_cost: number
}

/** usage/usage.go:104 TeamUsageResult */
export interface TeamUsageResult extends UsageMetrics {
  total_cost: number
  today_cost: number
  /** Soft-deleted members / teams, which have no row in by_member. */
  unlisted_cost: number
  unlisted_usage: UsageMetrics
  by_member: MemberUsage[]
  /** only with subtree=1 */
  by_team?: TeamUsageRow[]
  member_count: number
}

/** Item of upstream `GET /admin/groups/all` (platform only). */
export interface GroupOption {
  id: number
  name: string
  platform: string
  /** `subscription` for a subscription group (not limited by team grants), `standard` otherwise. */
  subscription_type?: string
}

/* ---- Platform admin (backend/internal/gatex/httpapi/handlers_admin.go, dto.go) ---- */

/** Upstream `GET /admin/compliance` (service.AdminComplianceStatus). */
export interface ComplianceStatus {
  required: boolean
  version: string
  document_path_zh: string
  document_path_en: string
  document_url_zh: string
  document_url_en: string
  ack_phrase_zh: string
  ack_phrase_en: string
  acknowledgement?: { version: string; admin_user_id: number; accepted_at: string }
}

/** dto.go personStatusDTO (PATCH /admin/users/:id) */
export interface PersonStatusResult {
  /** A genuine platform-admin row kept its credentials: tokens already issued stay valid. */
  admin_row_untouched: boolean
  skipped_protected: number
}

/** dto.go containDTO (POST /admin/members/:id/contain) */
export interface ContainResult {
  demoted: boolean
  status: string
  sessions_revoked: boolean
  password_rotated: boolean
}

/** dto.go pendingDTO (GET /admin/pending) */
export interface PendingStats {
  count: number
  oldest_age_seconds: number
  max_attempts: number
}

/** dto.go drainDTO (POST /admin/pending/drain) */
export interface DrainResult {
  attempted: number
  drained: number
  failed: number
  remaining: number
  oldest_age_seconds: number
}

/** dto.go WarningDTO (GET /admin/preflight) */
export interface PreflightWarning {
  source: string
  code: string
  message: string
}

export interface RowChange {
  member_id: number
  native_user_id: number
  from: string
  to: string
}

export interface Tamper {
  member_id: number
  native_user_id: number
  field: string
  expected: string
  actual: string
}

export interface AdminRowAnomaly {
  member_id: number
  native_user_id: number
  team_code: string
  reason: string
}

export interface AdminRow {
  member_id: number
  team_id: number
  team_code: string
  native_user_id: number
  email: string
  in_root_team: boolean
  member_role: string
  suspicious: boolean
}

/** dto.go reconcileDTO (POST /admin/reconcile). `failed[].reason` keeps the service detail on /admin. */
export interface ReconcileReport {
  scanned: number
  status_fixed: RowChange[]
  overridden_upstream_disable: RowChange[]
  groups_fixed: number[]
  purged: number[]
  failed: RowFailure[]
  tampered: Tamper[]
  admin_row_anomalies: AdminRowAnomaly[]
  contained_tampered: number[]
  admin_rows: AdminRow[]
}
