/**
 * 订阅分配 API (platform administrator): the upstream admin subscription endpoints, unchanged
 * (backend/internal/handler/admin/subscription_handler.go, routes/admin.go `/admin/subscriptions`).
 *
 * A subscription hangs on an UPSTREAM user row: for a GateX member that is the native user of one member row
 * (one person in one team), so a subscription is a person in a team, and the same person has a separate one
 * in each team. `user_id` is that native user id; the page names it through the native-user resolver.
 */
import { http } from './http'
import type { PaginatedResponse } from './types'

const S = '/admin/subscriptions'

/** Persisted statuses plus `revoked`, a display state backed by the row's soft delete (`revoked_at`). */
export type SubscriptionStatus = 'active' | 'expired' | 'suspended' | 'revoked'
export const SUBSCRIPTION_STATUSES: readonly SubscriptionStatus[] = ['active', 'expired', 'suspended', 'revoked']

/** The part of the embedded group the page uses (dto.Group; a limit is `null` when the group sets none). */
export interface SubscriptionGroup {
  id: number
  name: string
  platform: string
  status?: string
  subscription_type?: string
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
}

/** dto.AdminUserSubscription. `user` is the synthetic upstream user (its e-mail is never shown). */
export interface AdminSubscription {
  id: number
  user_id: number
  group_id: number
  starts_at: string
  expires_at: string
  status: SubscriptionStatus | string
  daily_window_start: string | null
  weekly_window_start: string | null
  monthly_window_start: string | null
  daily_usage_usd: number
  weekly_usage_usd: number
  monthly_usage_usd: number
  created_at: string
  updated_at: string
  /** Set when the subscription is revoked. */
  revoked_at?: string | null
  assigned_by: number | null
  assigned_at: string
  notes: string
  group?: SubscriptionGroup | null
}

export interface SubscriptionListParams {
  page?: number
  page_size?: number
  status?: SubscriptionStatus | ''
  user_id?: number | null
  group_id?: number | null
  sort_by?: 'created_at' | 'expires_at' | 'status'
  sort_order?: 'asc' | 'desc'
}

export async function listSubscriptions(p: SubscriptionListParams, signal?: AbortSignal): Promise<PaginatedResponse<AdminSubscription>> {
  const params = {
    page: p.page,
    page_size: p.page_size,
    ...(p.status ? { status: p.status } : {}),
    ...(p.user_id ? { user_id: p.user_id } : {}),
    ...(p.group_id ? { group_id: p.group_id } : {}),
    ...(p.sort_by ? { sort_by: p.sort_by, sort_order: p.sort_order ?? 'desc' } : {})
  }
  return (await http.get<PaginatedResponse<AdminSubscription>>(S, { params, signal })).data
}

/** `validity_days` 1..36500 (omitted = 30); `notes` free text. */
export interface AssignBody {
  user_id: number
  group_id: number
  validity_days?: number
  notes?: string
}

/**
 * Assigns a subscription. It is idempotent per (user, group): an expired one is renewed from now; an active one
 * with the same days and notes comes back as it is; with other days or notes it is 409 SUBSCRIPTION_ASSIGN_CONFLICT
 * (extend it instead). 400 GROUP_NOT_SUBSCRIPTION_TYPE for a group that is not a subscription group.
 */
export async function assignSubscription(body: AssignBody): Promise<AdminSubscription> {
  return (await http.post<AdminSubscription>(`${S}/assign`, body)).data
}

export interface BulkAssignBody {
  /** 1..100 upstream user ids. */
  user_ids: number[]
  group_id: number
  validity_days?: number
  notes?: string
}

export interface BulkAssignResult {
  success_count: number
  created_count: number
  reused_count: number
  failed_count: number
  subscriptions: AdminSubscription[]
  /** `user <id>: <message>` of each failure. */
  errors: string[]
  /** By user id: created | reused | failed. */
  statuses?: Record<string, 'created' | 'reused' | 'failed'>
}

export async function bulkAssignSubscriptions(body: BulkAssignBody): Promise<BulkAssignResult> {
  return (await http.post<BulkAssignResult>(`${S}/bulk-assign`, body)).data
}

/**
 * Extends (positive) or shortens (negative) by days, -36500..36500 and not 0. It goes through the idempotency
 * executor and is always sent with an `Idempotency-Key`: the server's default is observe-only (a key is optional),
 * enforcing it answers 400 IDEMPOTENCY_KEY_REQUIRED, and a key in use answers 409 IDEMPOTENCY_IN_PROGRESS /
 * IDEMPOTENCY_RETRY_BACKOFF (try again later) or IDEMPOTENCY_KEY_CONFLICT (the key had other days). An expired
 * subscription counts from now and cannot be shortened (400 CANNOT_SHORTEN_EXPIRED); a result that is not in the
 * future is 400 ADJUST_WOULD_EXPIRE.
 */
export async function extendSubscription(id: number, days: number, idempotencyKey: string): Promise<AdminSubscription> {
  return (await http.post<AdminSubscription>(`${S}/${id}/extend`, { days }, { headers: { 'Idempotency-Key': idempotencyKey } })).data
}

/** At least one window must be true (400 otherwise). */
export async function resetSubscriptionQuota(id: number, windows: { daily: boolean; weekly: boolean; monthly: boolean }): Promise<AdminSubscription> {
  return (await http.post<AdminSubscription>(`${S}/${id}/reset-quota`, windows)).data
}

/** A soft delete: the row stays and can be restored; the member's keys on that group stop working at once. */
export async function revokeSubscription(id: number): Promise<{ message: string }> {
  return (await http.post<{ message: string }>(`${S}/${id}/revoke`)).data
}

/** 409 SUBSCRIPTION_RESTORE_CONFLICT when the person already has another subscription for that group. */
export async function restoreSubscription(id: number): Promise<AdminSubscription> {
  return (await http.post<AdminSubscription>(`${S}/${id}/restore`)).data
}

/** Upstream `GET /admin/groups/all` as the subscription page reads it (subscription groups carry their limits). */
export interface AdminGroup {
  id: number
  name: string
  platform: string
  status: string
  subscription_type: string
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
}

/** The active groups of type `subscription`: the only groups a subscription can be assigned for. */
export async function listSubscriptionGroups(signal?: AbortSignal): Promise<AdminGroup[]> {
  const { data } = await http.get<AdminGroup[]>('/admin/groups/all', { signal })
  return data.filter((g) => g.subscription_type === 'subscription' && g.status === 'active')
}

/** A subscription group's quota per period, in the platform's currency (yuan): `null` = unlimited, 0 = none. */
export interface GroupLimits {
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
}

/**
 * Sets a subscription group's quota: upstream PUT /admin/groups/:id with the three limits only (a missing field is
 * left alone, `null` clears a limit: unlimited). Each subscription of the group counts against it on its own.
 * GateX's catalog keeps the subscription group's models and routes but never writes its quota.
 */
export async function updateGroupLimits(id: number, limits: Partial<GroupLimits>): Promise<AdminGroup> {
  return (await http.put<AdminGroup>(`/admin/groups/${id}`, limits)).data
}
