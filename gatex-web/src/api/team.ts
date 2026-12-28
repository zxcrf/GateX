/** GateX team API (backend/internal/gatex/httpapi/api.go: /api/v1/gatex/team/*, /admin/members/:id/mint|deduct). */
import type { AxiosResponse } from 'axios'
import { http } from './http'
import type {
  ActiveKeyBrief,
  ApiWarning,
  BatchResult,
  CreateMemberResult,
  GrantResult,
  GroupOption,
  LedgerRow,
  MemberKey,
  MemberRole,
  MemberStatus,
  MemberView,
  MovePrecheckResult,
  PaginatedResponse,
  PatchTeamResult,
  PurgeReport,
  RemoveResult,
  RolePolicy,
  TeamGroup,
  TeamListItem,
  TeamNode,
  TeamStatus,
  TeamUsageResult,
  TransferRow,
  UsageMetrics
} from './types'

const T = '/gatex/team'

/** A mutation result plus the 202 GATEX_PROJECTION_PENDING marker (applied, upstream sync still queued). */
export interface Outcome<D> {
  data: D
  warning?: ApiWarning
}

const outcome = <D>(r: AxiosResponse<D>): Outcome<D> => ({ data: r.data, ...(r.warning ? { warning: r.warning } : {}) })

/* ---- teams ---- */

export async function listTeams(signal?: AbortSignal): Promise<TeamListItem[]> {
  return (await http.get<TeamListItem[]>(`${T}/teams`, { signal })).data
}

export async function createTeam(body: { parent_id: number; code: string; name: string }): Promise<TeamNode> {
  return (await http.post<TeamNode>(`${T}/teams`, body)).data
}

export async function renameTeam(id: number, name: string): Promise<PatchTeamResult> {
  return (await http.patch<PatchTeamResult>(`${T}/teams/${id}`, { name })).data
}

/** A 202 (applied, sync pending) answers `{}`; a 200 the team with `skipped_protected`. */
export async function setTeamStatus(id: number, status: TeamStatus): Promise<Outcome<Partial<PatchTeamResult>>> {
  return outcome(await http.patch<Partial<PatchTeamResult>>(`${T}/teams/${id}`, { status }))
}

/** Platform only (teamsvc/teams.go MoveTeam). */
export async function moveTeam(id: number, newParentId: number): Promise<Outcome<Record<string, never>>> {
  return outcome(await http.post(`${T}/teams/${id}/move`, { new_parent_id: newParentId }))
}

/** Platform only. 409 GATEX_HAS_MEMBERS / GATEX_HAS_CHILDREN; 500 GATEX_PURGE_INCOMPLETE carries the report. */
export async function deleteTeam(id: number): Promise<Outcome<PurgeReport>> {
  return outcome(await http.delete<PurgeReport>(`${T}/teams/${id}`))
}

export async function getTeamGroups(id: number, signal?: AbortSignal): Promise<TeamGroup[]> {
  return (await http.get<TeamGroup[]>(`${T}/teams/${id}/groups`, { signal })).data
}

export async function putTeamGroups(id: number, groupIds: number[]): Promise<Outcome<GrantResult>> {
  return outcome(await http.put<GrantResult>(`${T}/teams/${id}/groups`, { group_ids: groupIds }))
}

/** Upstream `GET /admin/groups/all` (platform administrators only). */
export async function listAllGroups(signal?: AbortSignal): Promise<GroupOption[]> {
  return (await http.get<GroupOption[]>('/admin/groups/all', { signal })).data
}

/* ---- members ---- */

export interface ListMembersParams {
  subtree?: boolean
  /** Substring of the real e-mail / display name, at most 100 characters (server side). */
  q?: string
  role?: MemberRole | ''
  /** '' = non-removed (server default); 'all' | 'active' | 'disabled' | 'removed' */
  status?: MemberStatus | 'all' | ''
  page?: number
  page_size?: number
}

export async function listMembers(teamId: number, p: ListMembersParams, signal?: AbortSignal): Promise<PaginatedResponse<MemberView>> {
  const params = {
    page: p.page,
    page_size: p.page_size,
    ...(p.subtree ? { subtree: 1 } : {}),
    ...(p.status ? { status: p.status } : {}),
    ...(p.q ? { q: p.q } : {}),
    ...(p.role ? { role: p.role } : {})
  }
  return (await http.get<PaginatedResponse<MemberView>>(`${T}/teams/${teamId}/members`, { params, signal })).data
}

export async function createMember(
  teamId: number,
  body: { email: string; display_name?: string; role: MemberRole }
): Promise<Outcome<CreateMemberResult>> {
  return outcome(await http.post<CreateMemberResult>(`${T}/teams/${teamId}/members`, body))
}

export async function setMemberRole(id: number, role: MemberRole): Promise<MemberView> {
  return (await http.patch<MemberView>(`${T}/members/${id}`, { role })).data
}

export async function setMemberStatus(id: number, status: 'active' | 'disabled'): Promise<MemberView> {
  return (await http.patch<MemberView>(`${T}/members/${id}`, { status })).data
}

export async function removeMember(id: number): Promise<Outcome<RemoveResult>> {
  return outcome(await http.delete<RemoveResult>(`${T}/members/${id}`))
}

export async function forceLogoutMember(id: number): Promise<void> {
  await http.post(`${T}/members/${id}/force-logout`)
}

export async function memberKeys(id: number, p: { page?: number; page_size?: number }, signal?: AbortSignal): Promise<PaginatedResponse<MemberKey>> {
  return (await http.get<PaginatedResponse<MemberKey>>(`${T}/members/${id}/keys`, { params: p, signal })).data
}

/* ---- batch operations & member move ---- */

export async function precheckMoveMembers(
  body: { member_ids: number[]; target_team_id: number; role_policy?: RolePolicy },
  signal?: AbortSignal
): Promise<MovePrecheckResult> {
  return (await http.post<MovePrecheckResult>(`${T}/members/batch-move/precheck`, body, { signal })).data
}

export async function moveMember(
  id: number,
  body: { target_team_id: number; role_policy?: RolePolicy }
): Promise<Outcome<MemberView>> {
  return outcome(await http.post<MemberView>(`${T}/members/${id}/move`, body))
}

export async function batchMoveMembers(body: {
  member_ids: number[]
  target_team_id: number
  role_policy?: RolePolicy
}): Promise<BatchResult> {
  return (await http.post<BatchResult>(`${T}/members/batch-move`, body)).data
}

export async function batchMintMembers(
  body: { member_ids: number[]; amount: number; notes: string },
  idempotencyKey: string
): Promise<BatchResult> {
  return (await http.post<BatchResult>('/gatex/admin/members/batch-mint', body, { headers: { 'Idempotency-Key': idempotencyKey } })).data
}

export async function batchTransferMembers(
  body: { member_ids: number[]; amount: number; notes: string },
  idempotencyKey: string
): Promise<BatchResult> {
  return (await http.post<BatchResult>(`${T}/members/batch-transfer`, body, { headers: { 'Idempotency-Key': idempotencyKey } })).data
}

export async function batchSetMemberLimits(body: {
  member_ids: number[]
  concurrency?: number
  rpm_limit?: number
}): Promise<BatchResult> {
  return (await http.post<BatchResult>(`${T}/members/batch-limits`, body)).data
}

export async function batchSetMemberStatus(body: {
  member_ids: number[]
  status: 'active' | 'disabled'
}): Promise<BatchResult> {
  return (await http.post<BatchResult>(`${T}/members/batch-status`, body)).data
}

export async function getMembersActiveKeys(
  memberIds: number[],
  signal?: AbortSignal
): Promise<Record<string, ActiveKeyBrief[]>> {
  return (await http.post<Record<string, ActiveKeyBrief[]>>(`${T}/members/active-keys`, { member_ids: memberIds }, { signal })).data
}

/* ---- balance ---- */

export interface BalanceBody {
  amount: number
  /** grant: from the actor to the member; reclaim: from the member back to the actor (handlers_team.go balanceReq). */
  direction: 'grant' | 'reclaim'
  notes?: string
}

/** Sent with an Idempotency-Key header: a retry of the same submission must reuse the key. */
export async function transferBalance(id: number, body: BalanceBody, idempotencyKey: string): Promise<LedgerRow> {
  return (await http.post<LedgerRow>(`${T}/members/${id}/balance`, body, { headers: { 'Idempotency-Key': idempotencyKey } })).data
}

/** Platform only: create balance on the member's row. */
export async function mintBalance(id: number, body: { amount: number; notes?: string }, idempotencyKey: string): Promise<LedgerRow> {
  return (await http.post<LedgerRow>(`/gatex/admin/members/${id}/mint`, body, { headers: { 'Idempotency-Key': idempotencyKey } })).data
}

/**
 * Platform only: take balance off the member's row (the counterpart of mint; the money leaves the system, a
 * ledger row of kind `deduct` with the member as `from` and no `to`). Same body and idempotency rules as mint;
 * 409 GATEX_MEMBER_BALANCE_INSUFFICIENT when the amount is more than the member's balance.
 */
export async function deductBalance(id: number, body: { amount: number; notes?: string }, idempotencyKey: string): Promise<LedgerRow> {
  return (await http.post<LedgerRow>(`/gatex/admin/members/${id}/deduct`, body, { headers: { 'Idempotency-Key': idempotencyKey } })).data
}

export interface TransfersParams {
  page?: number
  page_size?: number
  from?: string
  to?: string
}

export async function memberTransfers(id: number, p: TransfersParams, signal?: AbortSignal): Promise<PaginatedResponse<TransferRow>> {
  return (await http.get<PaginatedResponse<TransferRow>>(`${T}/members/${id}/transfers`, { params: p, signal })).data
}

export async function teamTransfers(id: number, p: TransfersParams, signal?: AbortSignal): Promise<PaginatedResponse<TransferRow>> {
  return (await http.get<PaginatedResponse<TransferRow>>(`${T}/teams/${id}/transfers`, { params: p, signal })).data
}

/** The actor's own upstream balance (upstream `GET /auth/me`). */
export async function ownBalance(signal?: AbortSignal): Promise<number> {
  const { data } = await http.get<{ balance?: number }>('/auth/me', { signal })
  return typeof data.balance === 'number' ? data.balance : 0
}

/* ---- usage ---- */

export interface UsageParams {
  /** YYYY-MM-DD, inclusive; the server adds a day to a date-only `end`. Both or neither. */
  start: string
  end: string
  subtree?: boolean
}

export async function teamUsage(id: number, p: UsageParams, signal?: AbortSignal): Promise<TeamUsageResult> {
  return (await http.get<TeamUsageResult>(`${T}/teams/${id}/usage`, { params: { start: p.start, end: p.end, ...(p.subtree ? { subtree: 1 } : {}) }, signal })).data
}

/** usage/trend.go Totals: the request / token sums plus the billed cost. */
export interface UsageTotals extends UsageMetrics {
  cost: number
}

/** usage/trend.go Bucket: one day or hour; `start` is its first instant in the requested time zone. */
export interface TrendBucket extends UsageTotals {
  start: string
}

/** usage/trend.go TrendResult: contiguous, zero-filled buckets. */
export interface TeamTrend {
  granularity: 'day' | 'hour'
  timezone: string
  start: string
  end: string
  buckets: TrendBucket[]
  totals: UsageTotals
}

export interface ModelUsage extends UsageTotals {
  model: string
}

/** usage/trend.go ModelsResult: sorted by cost, highest first. */
export interface TeamModels {
  start: string
  end: string
  models: ModelUsage[]
  totals: UsageTotals
}

/**
 * GET /teams/:id/usage/trend. Hourly buckets only for a range of at most 7 days
 * (400 GATEX_HOURLY_RANGE_TOO_LARGE). The time zone of the buckets is the `timezone` http.ts adds to every GET.
 */
export async function teamUsageTrend(id: number, p: UsageParams & { granularity: 'day' | 'hour' }, signal?: AbortSignal): Promise<TeamTrend> {
  const params = { start: p.start, end: p.end, granularity: p.granularity, ...(p.subtree ? { subtree: 1 } : {}) }
  return (await http.get<TeamTrend>(`${T}/teams/${id}/usage/trend`, { params, signal })).data
}

/** GET /teams/:id/usage/models: the split by requested model. */
export async function teamUsageModels(id: number, p: UsageParams, signal?: AbortSignal): Promise<TeamModels> {
  return (await http.get<TeamModels>(`${T}/teams/${id}/usage/models`, { params: { start: p.start, end: p.end, ...(p.subtree ? { subtree: 1 } : {}) }, signal })).data
}
