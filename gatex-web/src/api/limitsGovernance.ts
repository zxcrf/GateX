/**
 * Rate-limit & QoS governance views for regular members and administrators
 * (backend/internal/gatex/httpapi/handlers_governance.go).
 */
import { http } from './http'
import type { MemberLimits } from './limits'
import type { RateSubject } from './ratePolicies'
import type { TeamKey } from './teamKeys'

export interface RateRuleItem {
  limit: number
  window_seconds: number
}

export interface RateUsageItem {
  limit: number
  window_seconds: number
  used: number
  reset_at: string
}

export interface RatePolicySummary {
  id: number
  name: string
  source: 'binding' | 'default' | 'none' | string
  active_schedule_name?: string
  request_rules: RateRuleItem[]
  token_rules: RateRuleItem[]
}

export type QueueSource = 'key_binding' | 'user_binding' | 'default'
export type VIPSource = 'key' | 'user' | 'none'

export interface KeyGovernanceSummary {
  effective_concurrency: number
  qos_enabled?: boolean
  member_concurrency: number
  member_rpm_limit: number
  key_policy?: RatePolicySummary
  member_policy?: RatePolicySummary
  queue_code?: string
  queue_name?: string
  queue_source?: QueueSource | string
  per_key_max?: number
  per_key_overridden?: boolean
  per_user_max?: number
  is_vip?: boolean
  vip_source?: VIPSource | string
}

export interface MemberGovernanceSummary {
  effective_concurrency: number
  qos_enabled?: boolean
  queue_code?: string
  queue_name?: string
  queue_source?: QueueSource | string
  per_user_max?: number
  per_key_max?: number
  is_vip?: boolean
  active_schedule_name?: string
  request_rules: RateRuleItem[]
  token_rules: RateRuleItem[]
  key_count: number
  custom_rule_key_count: number
}

export type TeamKeyGovernanceFilter = '' | 'key_policy' | 'vip' | 'key_queue'
export type MemberLimitsGovernanceFilter = '' | 'explicit_policy' | 'vip' | 'conflict'

export interface DesensitizedRateWindow {
  request_usage: RateUsageItem[]
  token_usage: RateUsageItem[]
  usage_unavailable: boolean
}

export interface MyKeyLimitSummary {
  api_key_id: number
  effective_concurrency: number
  has_custom_rate: boolean
  active_schedule_name?: string
  request_rules: RateRuleItem[]
  token_rules: RateRuleItem[]
}

export interface MyLimitsResponse {
  effective_concurrency: number
  base_rpm: number
  base_rpm_used: number
  base_rpm_unavailable: boolean
  active_schedule_name?: string
  request_usage: RateUsageItem[]
  token_usage: RateUsageItem[]
  usage_unavailable: boolean
  keys: MyKeyLimitSummary[]
}

export interface MyKeyLimitsDetail {
  api_key_id: number
  name: string
  masked_key: string
  status: string
  quota: number
  quota_used: number
  rate_limit_5h: number
  rate_limit_1d: number
  rate_limit_7d: number
  usage_5h: number
  usage_1d: number
  usage_7d: number
  effective_concurrency: number
  member_concurrency: number
  active_schedule_name?: string
  base_rpm: number
  base_rpm_used: number
  base_rpm_unavailable: boolean
  key_windows?: DesensitizedRateWindow
  account_windows?: DesensitizedRateWindow
}

export interface QueueParamsDetail {
  min_pct: number
  max_pct: number
  hard_reserve: boolean
  overflow_mode: string
  routing_policy_name: string
}

export interface AdminQoSGovernance {
  enabled: boolean
  queue_id?: number
  queue_code?: string
  queue_name?: string
  queue_priority?: number
  queue_source?: QueueSource | string
  is_vip: boolean
  vip_source?: VIPSource | string
  per_key_max: number
  per_key_overridden: boolean
  per_user_max: number
  /** Populated ONLY for platform_admin when QoS is enabled. */
  queue_params?: QueueParamsDetail
}

export interface AdminKeyGovernance {
  key: TeamKey
  effective_concurrency: number
  account_concurrency: number
  member_concurrency: number
  base_rpm: number
  base_rpm_used: number
  base_rpm_unavailable: boolean
  api_key_rate: RateSubject | null
  member_rate: RateSubject | null
  /** Populated ONLY for platform_admin. */
  qos?: AdminQoSGovernance
}

export interface AdminMemberKeySummary {
  id: number
  name: string
  masked_key: string
  status: string
  effective_concurrency: number
  has_custom_policy: boolean
  custom_policy_name?: string
  has_custom_queue?: boolean
  queue_name?: string
  per_key_max?: number
  per_key_overridden?: boolean
  per_user_max?: number
  is_vip?: boolean
}

export interface AdminMemberGovernance {
  member: MemberLimits
  effective_concurrency: number
  base_rpm: number
  base_rpm_used: number
  base_rpm_unavailable: boolean
  rate: RateSubject | null
  /** Populated ONLY for platform_admin. */
  qos?: AdminQoSGovernance
  keys: AdminMemberKeySummary[]
}

export async function getMyLimits(signal?: AbortSignal): Promise<MyLimitsResponse> {
  const { data } = await http.get<MyLimitsResponse>('/gatex/team/me/limits', { signal })
  return {
    ...data,
    request_usage: data.request_usage ?? [],
    token_usage: data.token_usage ?? [],
    keys: data.keys ?? []
  }
}

export async function getMyKeyLimits(keyId: number, signal?: AbortSignal): Promise<MyKeyLimitsDetail> {
  const { data } = await http.get<MyKeyLimitsDetail>(`/gatex/team/me/keys/${keyId}/limits`, { signal })
  return data
}

export async function getAdminKeyGovernance(keyId: number, signal?: AbortSignal): Promise<AdminKeyGovernance> {
  const { data } = await http.get<AdminKeyGovernance>(`/gatex/team/keys/${keyId}/governance`, { signal })
  return data
}

export async function getAdminMemberGovernance(memberId: number, signal?: AbortSignal): Promise<AdminMemberGovernance> {
  const { data } = await http.get<AdminMemberGovernance>(`/gatex/team/members/${memberId}/governance`, { signal })
  return {
    ...data,
    member: {
      ...data.member,
      platform_quotas: data.member.platform_quotas ?? [],
      limits_version: data.member.limits_version ?? ''
    },
    keys: data.keys ?? []
  }
}
