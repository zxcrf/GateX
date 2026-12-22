/**
 * 场景并发队列 (QoS Queues), 预设模板, VIP 名单 & 单模型配额覆盖 API:
 * /api/v1/gatex/admin/qos/*, /api/v1/gatex/admin/api-keys/:id/qos,
 * /api/v1/gatex/team/qos/summary (backend/internal/gatex/httpapi/handlers_qos.go).
 */
import { http } from './http'
import type { ModelQoSMode } from './catalog'
import type { PaginatedResponse } from './types'

const Q = '/gatex/admin/qos'

export const QOS_MODES = ['off', 'shadow', 'enforce'] as const
export type QoSGlobalMode = (typeof QOS_MODES)[number]

export const QOS_OVERFLOW_MODES = ['fallback', 'retry_pool', 'fail_fast'] as const
export type QoSOverflowMode = (typeof QOS_OVERFLOW_MODES)[number]

export const QOS_WAIT_DEPTH_MODES = ['pct', 'fixed'] as const
export type QoSWaitDepthMode = (typeof QOS_WAIT_DEPTH_MODES)[number]

/**
 * Billing multiplier presets of a queue: 0.5x economy, 1.0x standard (default), 1.5x premium,
 * plus custom values in [0.10, 10.00] with at most 2 decimal places.
 * Applied to token billing, inflight balance reservations, and profit control when enforced.
 */
export const QOS_BILLING_MULTIPLIERS = [0.5, 1, 1.5] as const
export type QoSBillingMultiplier = number
export const QOS_DEFAULT_BILLING_MULTIPLIER = 1
export const QOS_BILLING_MULTIPLIER_MIN = 0.1
export const QOS_BILLING_MULTIPLIER_MAX = 10

export const isQoSBillingMultiplier = (v: unknown): v is number =>
  typeof v === 'number' &&
  Number.isFinite(v) &&
  v >= QOS_BILLING_MULTIPLIER_MIN - 1e-9 &&
  v <= QOS_BILLING_MULTIPLIER_MAX + 1e-9 &&
  Math.abs(v * 100 - Math.round(v * 100)) < 1e-6

export const isPresetBillingMultiplier = (v: number): boolean =>
  (QOS_BILLING_MULTIPLIERS as readonly number[]).includes(Math.round(v * 100) / 100)

/** "0.5x", "1.0x", "1.5x", "2.0x", "1.25x". */
export const formatBillingMultiplier = (v: number): string => {
  const r = Math.round(v * 100) / 100
  return Math.abs(r * 10 - Math.round(r * 10)) < 1e-6 ? `${r.toFixed(1)}x` : `${r.toFixed(2)}x`
}

export type QoSBillingTier = 'economy' | 'standard' | 'premium' | 'custom'

/** The tier name of a multiplier (i18n key under qos.billingTier). */
export const billingTierOf = (v: number | undefined): QoSBillingTier => {
  if (v === undefined || v === null) return 'standard'
  const r = Math.round(v * 100) / 100
  if (r === 0.5) return 'economy'
  if (r === 1) return 'standard'
  if (r === 1.5) return 'premium'
  return 'custom'
}

export const billingToneOf = (v: number | undefined): 'success' | 'neutral' | 'warning' => {
  if (v === undefined || v === null || Math.round(v * 100) / 100 === 1) return 'neutral'
  return v < 1 ? 'success' : 'warning'
}

export const QOS_PRIORITIES = [1, 2, 3, 4] as const
export type QoSPriority = (typeof QOS_PRIORITIES)[number]

/** Template codes: lowercase. */
export const QOS_CODE_RE = /^[a-z][a-z0-9_-]{1,63}$/

/**
 * Queue codes are written the standard way and keep their case, e.g. "Tier 1": a letter first, then 2–64 chars
 * of letters, digits, single spaces, _ and -. Uniqueness is case-insensitive (backend migration gatex_0034).
 */
export const QOS_QUEUE_CODE_RE = /^[A-Za-z][A-Za-z0-9 _-]{0,62}[A-Za-z0-9_-]$/

/** Trim and turn inner runs of whitespace into one space, as the backend does ("  Tier   1 " → "Tier 1"). */
export const normalizeQueueCode = (raw: string): string => raw.trim().split(/\s+/).filter(Boolean).join(' ')

export const QOS_LIMITS = {
  codeMax: 64,
  nameMax: 100,
  descMax: 500,
  groupTagMax: 64,
  minWaitSeconds: 1,
  maxWaitSeconds: 300,
  waitWarnSeconds: 45,
  maxWaitDepthPct: 500,
  streamPingDelaySeconds: 12,
  billingMultiplierMin: QOS_BILLING_MULTIPLIER_MIN,
  billingMultiplierMax: QOS_BILLING_MULTIPLIER_MAX
} as const

export interface QoSSettings {
  global_mode: QoSGlobalMode
  updated_at: string
}

export interface QoSTemplate {
  id: number
  code: string
  name: string
  description: string
  default_priority: number
  default_max_wait_seconds: number
  default_wait_depth_mode?: QoSWaitDepthMode
  default_wait_depth_value?: number
  default_per_user_max?: number
  default_overflow_mode: QoSOverflowMode
  default_routing_policy_id: number | null
  default_routing_policy_code?: string
  default_routing_policy_name?: string
  default_profile_isl: number
  default_profile_osl: number
  default_profile_cache_hit_pct: number
  default_min_pct: number
  default_max_pct: number
  is_builtin: boolean
  created_at: string
  updated_at: string
}

export interface QoSQueue {
  id: number
  code: string
  name: string
  description: string
  template_id: number | null
  template_code?: string
  template_name?: string
  priority: number
  max_wait_seconds: number
  wait_depth_mode?: QoSWaitDepthMode
  wait_depth_value?: number
  overflow_mode: QoSOverflowMode
  min_pct: number
  max_pct: number
  hard_reserve: boolean
  per_key_max: number
  per_user_max?: number
  group_tag?: string
  routing_policy_id: number | null
  routing_policy_code?: string
  routing_policy_name?: string
  profile_isl: number
  profile_osl: number
  profile_cache_hit_pct: number
  /** One of QOS_BILLING_MULTIPLIERS; older servers may omit it (read as 1.0x). */
  billing_multiplier?: number
  enabled: boolean
  is_default: boolean
  bound_key_count: number
  bound_user_count?: number
  created_at: string
  updated_at: string
}

export interface QoSBindableKey {
  api_key_id: number
  key_name: string
  masked_key: string
  status: string
  team_id: number
  team_code: string
  team_name: string
  member_id: number
  gatex_user_id: number
  user_email: string
  user_display_name: string
  user_is_vip: boolean
  queue_id: number | null
  queue_code: string
  queue_name: string
  inherited_from_user?: boolean
  user_queue_id?: number | null
  user_queue_name?: string
  key_is_vip: boolean
  vip_granted_at?: string | null
  per_key_max_override?: number | null
  routing_policy_id?: number | null
  routing_policy_name?: string
}

export interface QoSKeyQuery {
  team_id?: number
  queue_id?: number
  unbound?: boolean
  assignable_for_queue_id?: number
  search?: string
  page?: number
  page_size?: number
}

export interface QoSBindableUser {
  user_id: number
  email: string
  display_name: string
  status: string
  is_vip: boolean
  teams: string[]
  key_count: number
  queue_id: number | null
  queue_code: string
  queue_name: string
  is_default: boolean
}

export interface QoSUserQuery {
  queue_id?: number
  unbound?: boolean
  assignable_for_queue_id?: number
  search?: string
  page?: number
  page_size?: number
}

export interface QoSVIPUser {
  user_id: number
  email: string
  display_name: string
  status: string
  is_vip: boolean
  vip_granted_at?: string | null
  teams: string[]
}

export interface QoSVIPKey {
  api_key_id: number
  key_name: string
  masked_key: string
  status: string
  team_id: number
  team_name: string
  user_email: string
  queue_id: number | null
  queue_name: string
  is_vip: boolean
  vip_granted_at?: string | null
}

export interface QoSVIPList {
  users: QoSVIPUser[]
  keys: QoSVIPKey[]
}

export interface QoSSharedProviderModelRef {
  model_id: number
  model_code: string
  effective_cm: number
  capped_cm: number
  passthrough: boolean
}

export interface QoSSharedProviderWarning {
  account_id: number
  account_name: string
  provider_concurrency: number
  sum_effective_cm: number
  has_unlimited_model?: boolean
  models: QoSSharedProviderModelRef[]
}

export interface QoSIsolationWarning {
  kind: 'region_hard_filter' | 'vip_hard_filter' | string
  policy_names: string[]
  detail: string
}

export interface QoSOverrideEntry {
  queue_id: number
  queue_code: string
  queue_name: string
  priority: number
  is_default: boolean
  min_pct: number
  max_pct: number
  effective_min_slots: number
  effective_max_slots: number
  global_min_pct: number
  global_max_pct: number
  hard_reserve: boolean
  hard_reserve_configured?: boolean
  wait_depth_mode?: QoSWaitDepthMode | null
  wait_depth_value?: number | null
  global_wait_depth_mode?: QoSWaitDepthMode
  global_wait_depth_value?: number
  effective_wait_depth_mode?: QoSWaitDepthMode
  effective_wait_depth_value?: number
  effective_wait_depth?: number
  per_key_max: number
  per_user_max?: number
  max_wait_seconds: number
  overflow_mode: QoSOverflowMode
}

export interface QoSPrimarySourceCapacity {
  account_id: number
  account_name: string
  concurrency: number
  health: string
  counted: boolean
  region?: string
  performance_tier?: string
  shared_other_cm?: number
  shared_model_codes?: string[]
}

export interface QoSModelCapacityDetail {
  model_id: number
  model_code: string
  capped_cm: number
  raw_cm: number
  effective_cm: number
  passthrough: boolean
  qos_mode: ModelQoSMode
  global_mode?: QoSGlobalMode
  effective_mode: QoSGlobalMode
  qos_override_enabled: boolean
  row_version: number
  primary_sources: QoSPrimarySourceCapacity[]
  allocations: QoSOverrideEntry[]
  shared_provider_warnings?: QoSSharedProviderWarning[]
  isolation_warnings?: QoSIsolationWarning[]
}

export interface QoSQueueMetrics {
  queue_id: number
  queue_code: string
  queue_name: string
  priority: number
  is_default: boolean
  min_pct: number
  max_pct: number
  min_slots: number
  max_slots: number
  max_wait_depth?: number
  overflow_mode?: QoSOverflowMode
  per_user_max?: number
  group_tag?: string
  hard_reserve: boolean
  hard_reserve_configured?: boolean
  inflight: number
  waiting: number
  admitted_total: number
  enqueued_total: number
  timeout_total: number
  overflow_total: number
  queue_full_total: number
  rejected_total: number
  timeout_rejected_total?: number
  busy_rejected_total?: number
  no_capacity_rejected_total?: number
  shadow_total: number
  shadow_would_block_total: number
  shadow_would_block_rate: number
  wait_p50_ms: number
  wait_p95_ms: number
}

export interface QoSModelMetrics {
  model_id: number
  model_code: string
  effective_cm: number
  raw_cm: number
  passthrough: boolean
  debounce_pending: boolean
  effective_mode: QoSGlobalMode
  qos_override_enabled: boolean
  inflight_total: number
  waiting_total: number
  cm_changes_total: number
  queues: QoSQueueMetrics[]
  shared_provider_warnings?: QoSSharedProviderWarning[]
  isolation_warnings?: QoSIsolationWarning[]
}

export interface QoSMetricsSnapshot {
  global_mode: QoSGlobalMode
  collected_at: string
  stats_scope?: 'cluster_daily' | 'node_local' | string
  stats_date?: string
  shared_provider_warnings?: QoSSharedProviderWarning[]
  models: QoSModelMetrics[]
}

export interface TeamKeyQoSInfo {
  api_key_id: number
  key_name: string
  masked_key: string
  status: string
  queue_id: number
  queue_code: string
  queue_name: string
  priority: number
  is_default: boolean
  is_vip: boolean
  per_key_max: number
  per_user_max?: number
}

export interface TeamModelWaterline {
  model_code: string
  effective_cm: number
  passthrough: boolean
  effective_mode: QoSGlobalMode
  inflight_total: number
  waiting_total: number
}

export interface TeamQoSSummary {
  team_id: number
  global_mode: QoSGlobalMode
  keys: TeamKeyQoSInfo[]
  models: TeamModelWaterline[]
}

export interface CreateQoSQueueBody {
  code: string
  name: string
  description: string
  template_id: number | null
  priority: number
  max_wait_seconds: number
  wait_depth_mode?: QoSWaitDepthMode
  wait_depth_value?: number
  overflow_mode: QoSOverflowMode
  min_pct: number
  max_pct: number
  hard_reserve: boolean
  per_key_max: number
  per_user_max?: number
  group_tag?: string
  routing_policy_id: number | null
  profile_isl: number
  profile_osl: number
  profile_cache_hit_pct: number
  billing_multiplier?: QoSBillingMultiplier
  enabled?: boolean
  api_key_ids?: number[]
}

export interface UpdateQoSQueueBody {
  code?: string
  name: string
  description: string
  template_id: number | null
  priority: number
  max_wait_seconds: number
  wait_depth_mode?: QoSWaitDepthMode
  wait_depth_value?: number
  overflow_mode: QoSOverflowMode
  min_pct?: number
  max_pct: number
  hard_reserve: boolean
  per_key_max: number
  per_user_max?: number
  group_tag?: string
  routing_policy_id: number | null
  profile_isl: number
  profile_osl: number
  profile_cache_hit_pct: number
  billing_multiplier?: QoSBillingMultiplier
}

export interface CreateQoSTemplateBody {
  code: string
  name: string
  description: string
  default_priority: number
  default_max_wait_seconds: number
  default_wait_depth_mode?: QoSWaitDepthMode
  default_wait_depth_value?: number
  default_per_user_max?: number
  default_overflow_mode: QoSOverflowMode
  default_routing_policy_id: number | null
  default_profile_isl: number
  default_profile_osl: number
  default_profile_cache_hit_pct: number
  default_min_pct: number
  default_max_pct: number
}

export interface UpdateQoSTemplateBody {
  code?: string
  name: string
  description: string
  default_priority: number
  default_max_wait_seconds: number
  default_wait_depth_mode?: QoSWaitDepthMode
  default_wait_depth_value?: number
  default_per_user_max?: number
  default_overflow_mode: QoSOverflowMode
  default_routing_policy_id: number | null
  default_profile_isl: number
  default_profile_osl: number
  default_profile_cache_hit_pct: number
  default_min_pct: number
  default_max_pct: number
}

export interface SetAPIKeyQoSBody {
  queue_id?: number | null
  is_vip?: boolean
  per_key_max_override?: number | null
  clear_per_key_max?: boolean
  routing_policy_id?: number | null
}

export interface SetModelOverridesBody {
  row_version: number
  qos_override_enabled: boolean
  overrides: Array<{
    queue_id: number
    min_pct: number
    max_pct: number
    wait_depth_mode?: QoSWaitDepthMode | null
    wait_depth_value?: number | null
  }>
}

const clean = (p: object): Record<string, unknown> =>
  Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined && v !== null && v !== ''))

export async function getQoSSettings(signal?: AbortSignal): Promise<QoSSettings> {
  return (await http.get<QoSSettings>(`${Q}/settings`, { signal })).data
}

export async function updateQoSSettings(globalMode: QoSGlobalMode): Promise<QoSSettings> {
  return (await http.put<QoSSettings>(`${Q}/settings`, { global_mode: globalMode })).data
}

export async function getQoSMetrics(signal?: AbortSignal): Promise<QoSMetricsSnapshot> {
  return (await http.get<QoSMetricsSnapshot>(`${Q}/metrics`, { signal })).data
}

export async function listQoSQueues(signal?: AbortSignal): Promise<QoSQueue[]> {
  return (await http.get<QoSQueue[]>(`${Q}/queues`, { signal })).data
}

export async function getQoSQueue(id: number, signal?: AbortSignal): Promise<QoSQueue> {
  return (await http.get<QoSQueue>(`${Q}/queues/${id}`, { signal })).data
}

export async function createQoSQueue(body: CreateQoSQueueBody): Promise<QoSQueue> {
  return (await http.post<QoSQueue>(`${Q}/queues`, body)).data
}

export async function updateQoSQueue(id: number, body: UpdateQoSQueueBody): Promise<QoSQueue> {
  return (await http.put<QoSQueue>(`${Q}/queues/${id}`, body)).data
}

export async function setQoSQueueStatus(id: number, enabled: boolean): Promise<QoSQueue> {
  return (await http.patch<QoSQueue>(`${Q}/queues/${id}/status`, { enabled })).data
}

export async function deleteQoSQueue(id: number): Promise<void> {
  await http.delete(`${Q}/queues/${id}`)
}

export async function bindQoSQueueKeys(id: number, apiKeyIds: number[], mode: 'add' | 'replace' = 'add'): Promise<void> {
  await http.post(`${Q}/queues/${id}/keys`, { api_key_ids: apiKeyIds, mode })
}

export async function unbindQoSQueueKey(id: number, keyId: number): Promise<void> {
  await http.delete(`${Q}/queues/${id}/keys/${keyId}`)
}

export async function listQoSKeys(p: QoSKeyQuery = {}, signal?: AbortSignal): Promise<PaginatedResponse<QoSBindableKey>> {
  const params = clean({
    team_id: p.team_id,
    queue_id: p.queue_id,
    unbound: p.unbound ? '1' : undefined,
    assignable_for_queue_id: p.assignable_for_queue_id,
    search: p.search?.trim() || undefined,
    page: p.page,
    page_size: p.page_size
  })
  return (await http.get<PaginatedResponse<QoSBindableKey>>(`${Q}/keys`, { params, signal })).data
}

export async function bindQoSQueueUsers(id: number, userIds: number[], mode: 'add' | 'replace' = 'add'): Promise<void> {
  await http.post(`${Q}/queues/${id}/users`, { user_ids: userIds, mode })
}

export async function unbindQoSQueueUser(id: number, userId: number): Promise<void> {
  await http.delete(`${Q}/queues/${id}/users/${userId}`)
}

export async function listQoSUsers(p: QoSUserQuery = {}, signal?: AbortSignal): Promise<PaginatedResponse<QoSBindableUser>> {
  const params = clean({
    queue_id: p.queue_id,
    unbound: p.unbound ? '1' : undefined,
    assignable_for_queue_id: p.assignable_for_queue_id,
    search: p.search?.trim() || undefined,
    page: p.page,
    page_size: p.page_size
  })
  return (await http.get<PaginatedResponse<QoSBindableUser>>(`${Q}/users`, { params, signal })).data
}

export async function listQoSTemplates(signal?: AbortSignal): Promise<QoSTemplate[]> {
  return (await http.get<QoSTemplate[]>(`${Q}/templates`, { signal })).data
}

export async function createQoSTemplate(body: CreateQoSTemplateBody): Promise<QoSTemplate> {
  return (await http.post<QoSTemplate>(`${Q}/templates`, body)).data
}

export async function updateQoSTemplate(id: number, body: UpdateQoSTemplateBody): Promise<QoSTemplate> {
  return (await http.put<QoSTemplate>(`${Q}/templates/${id}`, body)).data
}

export async function deleteQoSTemplate(id: number): Promise<void> {
  await http.delete(`${Q}/templates/${id}`)
}

export async function listQoSVIPs(signal?: AbortSignal): Promise<QoSVIPList> {
  return (await http.get<QoSVIPList>(`${Q}/vips`, { signal })).data
}

export async function setAPIKeyQoS(keyId: number, body: SetAPIKeyQoSBody): Promise<QoSBindableKey> {
  return (await http.put<QoSBindableKey>(`/gatex/admin/api-keys/${keyId}/qos`, body)).data
}

export async function getQoSModelOverrides(modelId: number, signal?: AbortSignal): Promise<QoSModelCapacityDetail> {
  return (await http.get<QoSModelCapacityDetail>(`${Q}/models/${modelId}/overrides`, { signal })).data
}

export async function updateQoSModelOverrides(modelId: number, body: SetModelOverridesBody): Promise<QoSModelCapacityDetail> {
  return (await http.put<QoSModelCapacityDetail>(`${Q}/models/${modelId}/overrides`, body)).data
}

export async function getTeamQoSSummary(signal?: AbortSignal): Promise<TeamQoSSummary> {
  return (await http.get<TeamQoSSummary>('/gatex/team/qos/summary', { signal })).data
}

export interface SlotPreviewSpec {
  queue_id: number
  priority: number
  min_pct: number
  max_pct: number
  is_default: boolean
}

export interface SlotPreviewAlloc {
  min_slots: number
  max_slots: number
}

/**
 * Exact client-side mirror of backend/internal/gatex/qos/allocate.go (ComputeWaitDepth).
 */
export function computeWaitDepthPreview(
  maxSlots: number,
  mode?: QoSWaitDepthMode | null,
  value?: number | null,
  overflowMode?: QoSOverflowMode
): number {
  if (overflowMode === 'fail_fast') return 0
  const m: QoSWaitDepthMode = mode === 'fixed' ? 'fixed' : 'pct'
  const v = value == null || Number.isNaN(value) ? (m === 'pct' ? 50 : 0) : Math.max(0, Math.floor(value))
  if (m === 'fixed') return v
  if (maxSlots <= 0 || v <= 0) return 0
  return Math.floor((maxSlots * v + 99) / 100)
}

/** Mirrors backend AllocateSlots hard-reserve softening rule on small capacities. */
export function isHardReserveEffective(
  cm: number,
  minSlots: number,
  configured: boolean,
  sumConfiguredHardReserveMin: number
): boolean {
  if (!configured || cm <= 0 || minSlots <= 0) return false
  if (sumConfiguredHardReserveMin >= cm) return false
  return true
}

/**
 * Exact client-side mirror of backend/internal/gatex/qos/allocate.go (AllocateSlots)
 * for instant preview while editing queue percentages or model capped_cm.
 */
export function allocateSlotsPreview(cm: number, specs: SlotPreviewSpec[]): Map<number, SlotPreviewAlloc> {
  const out = new Map<number, SlotPreviewAlloc>()
  if (cm <= 0 || specs.length === 0) {
    for (const s of specs) out.set(s.queue_id, { min_slots: 0, max_slots: 0 })
    return out
  }
  const active = specs.slice()
  const base = active.map((s) => Math.max(0, Math.floor((cm * s.min_pct) / 100)))
  const sumBase = base.reduce((a, b) => a + b, 0)
  const defaultIdx = active.findIndex((s) => s.is_default)

  let remainder = cm - sumBase
  if (remainder > 0) {
    const zeroCands = active
      .map((s, idx) => ({ idx, priority: s.priority, queue_id: s.queue_id, zero: !s.is_default && s.min_pct > 0 && base[idx] === 0 }))
      .filter((c) => c.zero)
      .sort((a, b) => (a.priority !== b.priority ? a.priority - b.priority : a.queue_id - b.queue_id))
    for (const c of zeroCands) {
      if (remainder <= 0) break
      base[c.idx]++
      remainder--
    }
  }
  if (remainder > 0) {
    let targetIdx = defaultIdx
    if (targetIdx < 0) {
      targetIdx = 0
      for (let i = 1; i < active.length; i++) {
        if (active[i].priority < active[targetIdx].priority || (active[i].priority === active[targetIdx].priority && active[i].queue_id < active[targetIdx].queue_id)) {
          targetIdx = i
        }
      }
    }
    base[targetIdx] += remainder
  } else if (remainder < 0) {
    let excess = -remainder
    if (defaultIdx >= 0 && base[defaultIdx] > 0) {
      const take = Math.min(excess, base[defaultIdx])
      base[defaultIdx] -= take
      excess -= take
    }
    if (excess > 0) {
      const idxs = active.map((s, idx) => ({ idx, priority: s.priority, queue_id: s.queue_id }))
      idxs.sort((a, b) => (a.priority !== b.priority ? b.priority - a.priority : b.queue_id - a.queue_id))
      for (const item of idxs) {
        if (excess <= 0) break
        const take = Math.min(excess, base[item.idx])
        base[item.idx] -= take
        excess -= take
      }
    }
  }

  for (let i = 0; i < active.length; i++) {
    const s = active[i]
    const minS = base[i]
    let rawMax = Math.floor((cm * s.max_pct) / 100)
    if (s.max_pct > 0 && rawMax < 1) rawMax = 1
    if (rawMax < minS) rawMax = minS
    if (rawMax > cm) rawMax = cm
    out.set(s.queue_id, { min_slots: minS, max_slots: rawMax })
  }
  return out
}
