/**
 * 订阅套餐 (subscription plans: Plus, Pro, Max …): /api/v1/gatex/admin/subscription-plans/* and
 * /api/v1/gatex/team/{subscription-plans,me/subscription-change} (backend/internal/gatex/httpapi/handlers_plans.go,
 * subplans/).
 *
 * A plan is one tier of the same model catalog: every plan serves the same models, they differ only in the daily,
 * weekly and monthly quota (in yuan; null = no limit, never 0). The backend keeps each plan on an upstream
 * subscription group (`group_id`, null until the catalog is first published), so the upstream subscription rows
 * of `/admin/subscriptions` name a plan by their `group_id`.
 *
 * The order is the rank (`tier`, 1 = lowest). Assigning a plan to a member, as the vendors do it:
 * - none held → `assigned`, from now;
 * - the same plan → `extended` by the days;
 * - a higher plan → `upgraded` now: the old plan ends (its subscription is revoked), the new one runs its days
 *   from today with fresh usage windows, the member's subscription keys move to it;
 * - a lower plan → `scheduled` for the end of the current subscription (`effective_at`); it can be replaced or
 *   canceled until then, and revoking the current subscription cancels it.
 * A member holds one plan. Errors: 409 GATEX_PLAN_NAME_TAKEN, GATEX_PLAN_DISABLED, GATEX_PLAN_NOT_READY (no group
 * yet: publish a model first), GATEX_PLAN_IN_USE (delete: its group exists), GATEX_PLAN_HELD (restore: the member
 * holds another plan), GATEX_SUBSCRIPTION_REPLACED (restore: a plan change replaced it); 400 GATEX_INVALID_REQUEST.
 */
import { http } from './http'

const A = '/gatex/admin/subscription-plans'

/** Members one assignment may name. */
export const MAX_PLAN_ASSIGN_USERS = 1000
export const MAX_PLAN_NAME = 32
/** The largest limit, in yuan; at most two decimals. */
export const MAX_PLAN_LIMIT = 1e8

export interface PlanLimits {
  daily_limit: number | null
  weekly_limit: number | null
  monthly_limit: number | null
}

export interface SubscriptionPlan extends PlanLimits {
  id: number
  name: string
  /** The rank: 1 is the lowest. */
  tier: number
  /** The upstream group's name (gatex-public-sub, gatex-public-sub-<id>). */
  group_name: string
  /** null until the catalog's first publication makes the group: such a plan cannot be assigned yet. */
  group_id: number | null
  disabled: boolean
  created_at: string
  updated_at: string
  /** Members holding it now (0 on the team read). */
  active_subscriptions: number
  /** Members scheduled to move down to it (0 on the team read). */
  pending_downgrades: number
}

export type PlanAction = 'assigned' | 'extended' | 'upgraded' | 'scheduled' | 'failed'

export interface PlanAssignResult {
  user_id: number
  action: PlanAction
  /** The subscription the member holds now (not for `scheduled`). */
  subscription_id?: number
  expires_at?: string
  /** The plan held before (`upgraded`, `scheduled`). */
  from_plan_id?: number
  /** When a `scheduled` change applies. */
  effective_at?: string
  /** A pending change of the member was canceled by this assignment. */
  canceled_change?: boolean
  keys_moved?: number
  /** Why the member failed, or what is left to do after an upgrade. */
  error?: string
}

/** A plan change: an upgrade (applied at once) or a downgrade (pending until its subscription ends). */
export interface PlanChange {
  id: number
  user_id: number
  kind: 'upgrade' | 'downgrade'
  status: 'pending' | 'applied'
  from_subscription_id: number
  from_plan_id: number | null
  to_plan_id: number
  to_subscription_id: number | null
  validity_days: number
  notes: string
  /** A pending change: when it applies (the end of its subscription). */
  effective_at: string | null
  applied_at: string | null
  /** The last failure to apply it (it is tried again). */
  last_error: string
  created_at: string
}

export async function listPlans(signal?: AbortSignal): Promise<SubscriptionPlan[]> {
  return (await http.get<{ items: SubscriptionPlan[] }>(A, { signal })).data.items
}

/** Every team identity: the plans (names and quotas) without the counts. */
export async function listTeamPlans(signal?: AbortSignal): Promise<SubscriptionPlan[]> {
  return (await http.get<{ items: SubscriptionPlan[] }>('/gatex/team/subscription-plans', { signal })).data.items
}

export interface CreatePlanResult {
  plan: SubscriptionPlan
  /** Saved, but its group could not be made now (the next publication or restart makes it). */
  group_error?: string
}

/** A new plan ranks above every other. */
export async function createPlan(body: { name: string } & PlanLimits): Promise<CreatePlanResult> {
  return (await http.post<CreatePlanResult>(A, body)).data
}

/** Absent fields stay; `limits` replaces all three. */
export interface PlanPatch {
  name?: string
  limits?: PlanLimits
  disabled?: boolean
}

export async function updatePlan(id: number, patch: PlanPatch): Promise<SubscriptionPlan> {
  return (await http.patch<SubscriptionPlan>(`${A}/${id}`, patch)).data
}

/** Every plan's id, lowest rank first. */
export async function reorderPlans(ids: number[]): Promise<SubscriptionPlan[]> {
  return (await http.post<{ items: SubscriptionPlan[] }>(`${A}/reorder`, { ids })).data.items
}

/** Only a plan without a group (never served) can be deleted; otherwise disable it. */
export async function deletePlan(id: number): Promise<void> {
  await http.delete(`${A}/${id}`)
}

export interface PlanAssignBody {
  /** Upstream user ids (one member row each), 1..1000. */
  user_ids: number[]
  /** 1..36500. */
  validity_days: number
  notes?: string
}

export interface PlanAssignResponse {
  items: PlanAssignResult[]
  counts: Partial<Record<PlanAction, number>>
}

export async function assignPlan(id: number, body: PlanAssignBody): Promise<PlanAssignResponse> {
  return (await http.post<PlanAssignResponse>(`${A}/${id}/assign`, body)).data
}

/** The pending and applied changes of these subscriptions (at most 200 ids). */
export async function listPlanChanges(subscriptionIds: number[], signal?: AbortSignal): Promise<PlanChange[]> {
  if (subscriptionIds.length === 0) return []
  const { data } = await http.get<{ items: PlanChange[] }>('/gatex/admin/subscription-changes', { params: { subscription_ids: subscriptionIds.join(',') }, signal })
  return data.items
}

export async function cancelPlanChange(id: number): Promise<void> {
  await http.delete(`/gatex/admin/subscription-changes/${id}`)
}

/** Restore with the plans' rules (one plan per member; a replaced subscription stays replaced). */
export async function restorePlanSubscription(id: number): Promise<{ id: number; status: string; expires_at: string }> {
  return (await http.post<{ id: number; status: string; expires_at: string }>(`/gatex/admin/subscriptions/${id}/restore`)).data
}

/** The signed-in member's pending plan change (null: none). */
export async function myPlanChange(signal?: AbortSignal): Promise<PlanChange | null> {
  return (await http.get<{ change: PlanChange | null }>('/gatex/team/me/subscription-change', { signal })).data.change
}
