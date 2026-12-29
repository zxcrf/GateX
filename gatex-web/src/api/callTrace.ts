/**
 * Call Trace (调用轨迹) API & types:
 * - GET /gatex/admin/call-traces/:request_id (platform admin, full view)
 * - GET /gatex/team/call-traces/:request_id (team admin, backend-redacted view)
 * - GET /gatex/admin/call-trace/settings
 * - PUT /gatex/admin/call-trace/settings
 */
import { http } from './http'

export type CallTraceSamplingMode = 'all' | 'abnormal' | 'off'

export type CallTracePillTone = 'green' | 'amber' | 'red' | 'blue' | 'purple' | 'slate'
export type CallTraceStageTone = 'ok' | 'warn' | 'err'

export interface CallTraceStats {
  enqueued: number
  written: number
  dropped: number
  errors: number
}

export interface CallTraceSettings {
  sampling_mode: CallTraceSamplingMode
  slow_threshold_ms: number
  retention_days: number
  stats: CallTraceStats
}

export interface CallTraceOutcomePill {
  text: string
  tone: CallTracePillTone | string
}

export interface CallTraceTimelineSeg {
  label: string
  ms: number
  color: string
}

export interface CallTraceStage1 {
  duration_ms: number
  tone: CallTraceStageTone | string
  summary: string
  requested_model: string
  channel_mapped: boolean
  channel_id?: number
  mapped_model?: string
  billing_source?: string
  composite_matched: boolean
  composite_source?: string
  target_platform?: string
  upstream_model?: string
  endpoint?: string
  composite_detail?: string
  allowlist_status?: string
}

export interface CallTraceStage2 {
  duration_ms: number
  tone: CallTraceStageTone | string
  summary: string
  enabled: boolean
  cyber_session_blocked: boolean
  moderation_mode?: string
  moderation_action?: string
  moderation_detail?: string
  prompt_guard_mode?: string
  prompt_guard_decision?: string
  prompt_guard_detail?: string
}

export interface CallTraceStage3 {
  duration_ms: number
  tone: CallTraceStageTone | string
  summary: string
  queue_id?: number
  queue_code?: string
  is_vip: boolean
  mode?: string
  level?: string
  path?: string
  path_tone?: string
  wait_ms: number
  max_wait_ms?: number
  rank?: number
  queue_used?: number
  queue_min_slots?: number
  queue_max_slots?: number
  pool_used?: number
  pool_capacity?: number
  hard_reserve_note?: string
  overflow_policy?: string
  reject_kind?: string
  billing_multiplier?: number
  billing_checked: boolean
  billing_ok: boolean
  billing_detail?: string
}

export interface CallTraceFilterStep {
  name: string
  val: string
  hit?: boolean
  final?: boolean
}

export interface CallTraceCandidate {
  account_id?: number
  account_name: string
  status: 'selected' | 'backup' | 'excluded' | string
  priority: string
  metric1: string
  metric2: string
  reason: string
}

export interface CallTraceRoutingRound {
  label: string
  pool_tag: string
  model_code?: string
  mode: string
  formula: string
  candidate_count: number
  pipeline?: CallTraceFilterStep[]
  candidates?: CallTraceCandidate[]
  soft_drift_sticky?: boolean
  ttft_p99_overflow?: boolean
}

export interface CallTraceStage4 {
  duration_ms: number
  tone: CallTraceStageTone | string
  summary: string
  rounds?: CallTraceRoutingRound[]
}

export interface CallTraceAttempt {
  index: number
  pool: string
  account_id?: number
  account_name: string
  kind: 'ok' | 'fail' | 'veto' | 'cancel' | string
  http_status: string
  banner?: string
  upstream_model?: string
  endpoint?: string
  ttft_ms?: number | null
  stream_ms?: number | null
  total_ms: number
  cyber_policy?: string
  decision_tone: 'ok' | 'retry' | 'stop' | 'cancel' | string
  decision_title: string
  decision_detail: string
}

export interface CallTraceStage5 {
  duration_ms: number
  tone: CallTraceStageTone | string
  summary: string
  attempts?: CallTraceAttempt[]
}

export interface CallTraceRecord {
  request_id: string
  native_user_id: number
  api_key_id: number
  group_id?: number | null
  requested_model: string
  routing_mode?: string
  status_code: number
  total_ms: number
  created_at: string
  outcome_pills?: CallTraceOutcomePill[]
  timeline?: CallTraceTimelineSeg[]
  stage1?: CallTraceStage1
  stage2?: CallTraceStage2
  stage3?: CallTraceStage3
  stage4?: CallTraceStage4
  stage5?: CallTraceStage5
  short_circuit?: string
}

export interface CallTraceRowMeta {
  createdAt?: string
  caller?: string
  apiKey?: string
  stream?: boolean | null
  model?: string
  statusCode?: number | null
  durationMs?: number | null
}

export interface CallTraceView {
  found: boolean
  expired: boolean
  redacted: boolean
  retention_days: number
  sampling_mode?: CallTraceSamplingMode
  slow_threshold_ms?: number
  trace?: CallTraceRecord | null
}

/** Strips any `client:` billing prefix before hitting the call-trace query endpoint. */
export function normalizeTraceRequestId(requestId: string): string {
  return requestId.trim().replace(/^client:/, '')
}

export async function getCallTrace(requestId: string, scope: 'platform' | 'team', signal?: AbortSignal): Promise<CallTraceView> {
  const clean = normalizeTraceRequestId(requestId)
  const prefix = scope === 'platform' ? '/gatex/admin/call-traces' : '/gatex/team/call-traces'
  return (await http.get<CallTraceView>(`${prefix}/${encodeURIComponent(clean)}`, { signal })).data
}

export async function getCallTraceSettings(signal?: AbortSignal): Promise<CallTraceSettings> {
  return (await http.get<CallTraceSettings>('/gatex/admin/call-trace/settings', { signal })).data
}

export async function setCallTraceSamplingMode(samplingMode: CallTraceSamplingMode): Promise<CallTraceSettings> {
  return (await http.put<CallTraceSettings>('/gatex/admin/call-trace/settings', { sampling_mode: samplingMode })).data
}
