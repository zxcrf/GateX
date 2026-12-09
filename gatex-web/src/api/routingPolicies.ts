/**
 * 调度策略 (backend/internal/gatex/httpapi/handlers_routing.go, routing/): pure machine-selection templates
 * (default / ttft / tpot / weight), TTFT P99 overflow, primary/fallback model switching and VIP fast-tier
 * toggles. Platform administrator only.
 */
import { http } from './http'

const A = '/gatex/admin/routing-policies'

export const SELECTION_MODES = ['default', 'ttft', 'tpot', 'weight'] as const
export type SelectionMode = (typeof SELECTION_MODES)[number]

export const VIP_FAST_TIER_ACTIONS = ['prefer_only', 'hard_filter'] as const
export type VIPFastTierAction = (typeof VIP_FAST_TIER_ACTIONS)[number]

/** routing/policy.go codeRe: 2..64 chars starting with lowercase letter, digits, _ or -. */
export const ROUTING_POLICY_CODE_RE = /^[a-z][a-z0-9_-]{1,63}$/

export const ROUTING_POLICY_LIMITS = {
  code: 64,
  name: 100,
  description: 500,
  maxWeightAffinityTol: 1000,
  maxStaleProbeSec: 3600
} as const

export interface RoutingStrategyParams {
  tie_epsilon_ratio?: number
  weight_affinity_tolerance?: number
  stale_probe_sec?: number
  vip_fast_tier_action?: VIPFastTierAction
  vip_cross_priority?: boolean
}

export interface RoutingPolicyRef {
  kind: string
  id: number
  code: string
  name: string
}

export interface RoutingPolicy {
  id: number
  code: string
  name: string
  description: string
  selection_mode: SelectionMode
  strategy_params: RoutingStrategyParams
  ttft_p99_fallback_enabled: boolean
  model_fallback_enabled: boolean
  vip_fast_tier_enabled: boolean
  sensitive_hard_filter_enabled: boolean
  enabled: boolean
  is_default: boolean
  is_builtin: boolean
  refs: RoutingPolicyRef[]
  created_at: string
  updated_at: string
}

export interface CreateRoutingPolicyBody {
  code: string
  name: string
  description?: string
  selection_mode: SelectionMode
  strategy_params?: RoutingStrategyParams
  ttft_p99_fallback_enabled?: boolean
  model_fallback_enabled?: boolean
  vip_fast_tier_enabled?: boolean
  sensitive_hard_filter_enabled?: boolean
  enabled?: boolean
  is_default?: boolean
}

export interface UpdateRoutingPolicyBody {
  code?: string
  name: string
  description?: string
  selection_mode: SelectionMode
  strategy_params?: RoutingStrategyParams
  ttft_p99_fallback_enabled: boolean
  model_fallback_enabled: boolean
  vip_fast_tier_enabled: boolean
  sensitive_hard_filter_enabled: boolean
}

const normal = (p: RoutingPolicy): RoutingPolicy => ({
  ...p,
  strategy_params: p.strategy_params ?? {},
  refs: p.refs ?? []
})

export async function listRoutingPolicies(signal?: AbortSignal): Promise<RoutingPolicy[]> {
  return ((await http.get<RoutingPolicy[]>(A, { signal })).data ?? []).map(normal)
}

export async function getRoutingPolicy(id: number, signal?: AbortSignal): Promise<RoutingPolicy> {
  return normal((await http.get<RoutingPolicy>(`${A}/${id}`, { signal })).data)
}

export async function createRoutingPolicy(body: CreateRoutingPolicyBody): Promise<RoutingPolicy> {
  return normal((await http.post<RoutingPolicy>(A, body)).data)
}

export async function updateRoutingPolicy(id: number, body: UpdateRoutingPolicyBody): Promise<RoutingPolicy> {
  return normal((await http.put<RoutingPolicy>(`${A}/${id}`, body)).data)
}

export async function setRoutingPolicyEnabled(id: number, enabled: boolean): Promise<RoutingPolicy> {
  return normal((await http.patch<RoutingPolicy>(`${A}/${id}/status`, { enabled })).data)
}

export async function setRoutingPolicyDefault(id: number): Promise<RoutingPolicy> {
  return normal((await http.patch<RoutingPolicy>(`${A}/${id}/default`, {})).data)
}

export async function deleteRoutingPolicy(id: number): Promise<void> {
  await http.delete(`${A}/${id}`)
}
