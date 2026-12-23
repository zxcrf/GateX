/**
 * 智能路由 (auto / auto:<slug>) configuration: the business-policy layer persisted in the settings table
 * (backend/internal/gatex/autorouter/) with optimistic locking, plus the read-only dry-run and catalog helpers.
 *
 * GET  /gatex/admin/auto-router/config          → config, source, version, classifier_health
 * PUT  /gatex/admin/auto-router/config          → { config, expected_version } → config, version, applied, warnings
 * POST /gatex/admin/auto-router/dry-run         → stateless simulation (Slice 4b)
 * POST /gatex/admin/auto-router/diagnose        → 12 scenarios × 3 protocols matrix
 * GET  /gatex/admin/auto-router/catalog-models  → published models with a static protocol hint
 */
import { http } from './http'

const A = '/gatex/admin/auto-router'

export const MODES = ['off', 'shadow', 'active'] as const
export type Mode = (typeof MODES)[number]

export const TIERS = ['eco', 'balanced', 'quality'] as const
export type Tier = (typeof TIERS)[number]

export const BIAS_PRESETS = ['cost', 'balanced', 'quality'] as const
export type BiasPreset = (typeof BIAS_PRESETS)[number]

export const ROUTING_MODES = ['dynamic', 'fixed'] as const
export type RoutingMode = (typeof ROUTING_MODES)[number]

/** Per-entry mode override: '' follows the global mode, 'shadow' observes this entry, 'active' serves it. */
export const PROFILE_MODES = ['', 'shadow', 'active'] as const
export type ProfileMode = (typeof PROFILE_MODES)[number]

/** Where the effective configuration comes from. */
export type ConfigSource = 'yaml' | 'db' | 'force_off'

/** classifier_health.status: unconfigured (no decision-service URL), unknown (cold cache), healthy, unhealthy. */
export type ClassifierStatus = 'unconfigured' | 'unknown' | 'healthy' | 'unhealthy'

/** autorouter/profile.go validation limits, mirrored for the form. */
export const AUTO_ROUTER_LIMITS = {
  maxProfiles: 32,
  maxPoolModels: 32,
  profileSlugRe: /^[a-z0-9][a-z0-9_-]{0,31}$/,
  sessionTtlSec: { min: 1, max: 86400 },
  decisionTimeoutMs: { min: 1, max: 30000 }
} as const

export interface Profile {
  id: string
  model_name: string
  label: string
  description: string
  builtin: boolean
  enabled: boolean
  routing_mode: RoutingMode
  bias: BiasPreset | ''
  min_tier: Tier | ''
  max_tier: Tier | ''
  fixed_tier: Tier | ''
  sticky: boolean
  tool_error_upgrade: boolean
  tier_overrides?: Partial<Record<Tier, string[]>>
  /** '' follows the global mode; 'shadow' observes this entry; 'active' serves it. */
  mode?: ProfileMode
  /** This entry's shadow fallbacks, tried in order; empty reuses the global list. */
  shadow_fallback_models: string[]
  /** Groups that serve real traffic while the entry observes (small-blast validation). */
  canary_group_ids: number[]
  /** Groups allowed to call this entry; empty allows every group. */
  allowed_group_ids: number[]
}

/** The business-policy layer the platform administrator edits (DBConfig). */
export interface AutoRouterConfig {
  mode: Mode
  /** Shadow fallbacks, tried in order; empty falls back to the tier baseline pool. */
  shadow_fallback_models: string[]
  expose_in_models_list: boolean | null
  allow_tier_fallback: boolean | null
  explicit_tier_fallback: boolean | null
  bias: BiasPreset
  tool_floor: Tier
  tool_error_upgrade: boolean | null
  session_ttl_sec: number | null
  decision_service_url: string | null
  decision_timeout_ms: number | null
  tier_pools: Partial<Record<Tier, string[]>>
  profiles: Profile[]
}

export interface ClassifierHealth {
  status: ClassifierStatus
  latency_ms?: number
  checked_at?: string
  error?: string
}

export interface AutoRouterState {
  config: AutoRouterConfig
  source: ConfigSource
  version: number
  warnings: string[]
  classifier_health: ClassifierHealth
}

export interface UpdateResult {
  config: AutoRouterConfig
  version: number
  applied: boolean
  warnings: string[]
}

/** One published catalog model the tier pools may reference. */
export interface CatalogModel {
  code: string
  platform: string
  display_name?: string
  /** Static platform hint (anthropic → chat+messages, else chat+responses); the dry-run is the final word. */
  supported_protocols: string[]
  price?: {
    input_price?: number
    output_price?: number
    cache_read_price?: number
    cache_write_price?: number
    per_request_price?: number
  }
}

const poolOf = (pools: Partial<Record<Tier, string[]>> | null | undefined, tier: Tier): string[] => {
  const raw = pools?.[tier]
  return Array.isArray(raw) ? [...raw] : []
}

const listOf = <T>(raw: T[] | null | undefined): T[] => (Array.isArray(raw) ? [...raw] : [])

/** Fills the omitted fields so the form never reads undefined. */
const normalConfig = (c: AutoRouterConfig | null | undefined): AutoRouterConfig => ({
  mode: c?.mode ?? 'off',
  shadow_fallback_models: listOf(c?.shadow_fallback_models),
  expose_in_models_list: c?.expose_in_models_list ?? true,
  allow_tier_fallback: c?.allow_tier_fallback ?? true,
  explicit_tier_fallback: c?.explicit_tier_fallback ?? false,
  bias: c?.bias ?? 'balanced',
  tool_floor: c?.tool_floor ?? 'balanced',
  tool_error_upgrade: c?.tool_error_upgrade ?? true,
  session_ttl_sec: c?.session_ttl_sec ?? 1800,
  decision_service_url: c?.decision_service_url ?? null,
  decision_timeout_ms: c?.decision_timeout_ms ?? 250,
  tier_pools: { eco: poolOf(c?.tier_pools, 'eco'), balanced: poolOf(c?.tier_pools, 'balanced'), quality: poolOf(c?.tier_pools, 'quality') },
  profiles: (c?.profiles ?? []).map((p) => ({
    ...p,
    tier_overrides: p.tier_overrides ?? {},
    mode: p.mode ?? '',
    shadow_fallback_models: listOf(p.shadow_fallback_models),
    canary_group_ids: listOf(p.canary_group_ids),
    allowed_group_ids: listOf(p.allowed_group_ids)
  }))
})

/** The mode an entry actually runs under: the global switch is the master gate, then the entry's override. */
export function effectiveProfileMode(config: Pick<AutoRouterConfig, 'mode'>, profile: Pick<Profile, 'mode'>): Mode {
  if (config.mode === 'off') return 'off'
  if (profile.mode === 'shadow' || profile.mode === 'active') return profile.mode
  return config.mode
}

/**
 * The fallbacks a shadow entry forwards to, in order: its own list first, then
 * the global list. Blanks, auto aliases and duplicates are dropped; an empty
 * result means the router falls back to the tier baseline pool.
 */
export function effectiveShadowFallbacks(
  config: Pick<AutoRouterConfig, 'shadow_fallback_models'>,
  profile: Pick<Profile, 'shadow_fallback_models'>
): string[] {
  const out: string[] = []
  for (const raw of [...listOf(profile.shadow_fallback_models), ...listOf(config.shadow_fallback_models)]) {
    const code = String(raw ?? '').trim()
    if (!code || code === 'auto' || code.startsWith('auto:')) continue
    if (!out.includes(code)) out.push(code)
  }
  return out
}

export async function getAutoRouterConfig(signal?: AbortSignal): Promise<AutoRouterState> {
  const state = (await http.get<AutoRouterState>(`${A}/config`, { signal })).data
  return {
    config: normalConfig(state?.config),
    source: state?.source ?? 'yaml',
    version: state?.version ?? 0,
    warnings: state?.warnings ?? [],
    classifier_health: state?.classifier_health ?? { status: 'unknown' }
  }
}

/** Saves the whole business-policy layer; `expectedVersion` is the optimistic lock (409 on a mismatch). */
export async function putAutoRouterConfig(config: AutoRouterConfig, expectedVersion: number): Promise<UpdateResult> {
  const body = { config, expected_version: expectedVersion }
  const res = (await http.put<UpdateResult>(`${A}/config`, body)).data
  return {
    config: normalConfig(res?.config),
    version: res?.version ?? expectedVersion + 1,
    applied: res?.applied ?? true,
    warnings: res?.warnings ?? []
  }
}

export async function listAutoRouterCatalogModels(signal?: AbortSignal): Promise<CatalogModel[]> {
  const models = (await http.get<{ models: CatalogModel[] }>(`${A}/catalog-models`, { signal })).data?.models ?? []
  return models.map((m) => ({ ...m, supported_protocols: m.supported_protocols ?? [] }))
}

/** Splits a warning into its code and argument (`pool_empty:eco` → pool_empty + eco). */
export function parseWarning(w: string): { code: string; arg: string } {
  const i = w.indexOf(':')
  return i < 0 ? { code: w, arg: '' } : { code: w.slice(0, i), arg: w.slice(i + 1) }
}

/* ---- 试跑（Dry-Run） ---- */

/** Byte limits of one simulation (autorouter/dryrun.go). */
export const DRY_RUN_LIMITS = {
  prompt: 12 << 10,
  systemPrompt: 8 << 10,
  messages: 32,
  messageBytes: 8 << 10,
  draftConfig: 24 << 10
} as const

export const ENDPOINTS = ['chat', 'messages', 'responses'] as const
export type Endpoint = (typeof ENDPOINTS)[number]

/** RejectReason of a candidate (autorouter/evaluator.go). */
export const REJECT_REASONS = [
  'ok',
  'not_in_allowlist',
  'missing_explicit_composite_route',
  'endpoint_incompatible',
  'messages_dispatch_disabled',
  'model_type_mismatch',
  'context_window_exceeded',
  'upstream_unhealthy'
] as const
export type RejectReason = (typeof REJECT_REASONS)[number]

/** Decision path (autorouter/router.go): what produced the tier. */
export const DECISION_PATHS = [
  'explicit_tier',
  'fixed_profile',
  'classifier',
  'heuristic',
  'sticky',
  'sticky_reselect',
  'escalated',
  'shadow',
  'passthrough',
  'profile_unavailable'
] as const
export type DecisionPath = (typeof DECISION_PATHS)[number]

/** Dry-run request (autorouter/dryrun.go DryRunInput); the handler refuses unknown fields. */
export interface DryRunInput {
  model: string
  group_id: number
  endpoint: Endpoint
  prompt: string
  system_prompt?: string
  /** Earlier turns, oldest first (≤ 32 messages, ≤ 8 KiB each). */
  messages?: { role: string; content: string }[]
  user_id?: number
  has_tools?: boolean
  tool_count?: number
  is_tool_turn?: boolean
  has_tool_error?: boolean
  has_vision?: boolean
  has_reasoning?: boolean
  use_classifier?: boolean
  mode_override?: Mode
  /** Replaces the saved business-policy layer for this simulation only (≤ 24 KiB). */
  draft_config?: unknown
}

export interface DryRunStep1 {
  path: string
  reason: string
  /** The decision path the router took before the shadow recorded it. */
  shadow_path?: string
  shadow_reason?: string
  tier?: Tier
  scores?: Record<string, number>
  degraded_reason?: string
  latency_ms: number
}

export interface DryRunCandidate {
  code: string
  tiers?: Tier[]
  /** 1-based position in the pool the router walked. */
  priority?: number
  /** Where the candidate came from: the entry's own override or the global pool. */
  source?: 'override' | 'global' | string
  allowed: boolean
  reason: RejectReason
  selected?: boolean
  /** Skipped for observed upstream health, not by a hard rule. */
  soft_skipped?: boolean
}

export interface DryRunShadow {
  active: boolean
  shadow_selected?: string
  shadow_fallback_model?: string
  fallback_allowed: boolean
  fallback_reason?: RejectReason
}

export interface DryRunStep3 {
  profile?: string
  selected_model?: string
  tier?: Tier
  reason: string
  shadow?: DryRunShadow
}

export interface DryRunResult {
  mode: Mode
  simulated_mode: Mode
  generation: string
  /** The request's draft_config was used. */
  draft: boolean
  /** The member's allowlist projection was applied (public group + user_id). */
  public_group_projected: boolean
  steps: { step1: DryRunStep1; step2: DryRunCandidate[]; step3: DryRunStep3 }
  warnings?: string[]
  error?: string
}

/** Simulates one request through the same router and candidate evaluator as the gateway. */
export async function dryRunAutoRouter(input: DryRunInput): Promise<DryRunResult> {
  const res = (await http.post<DryRunResult>(`${A}/dry-run`, input)).data
  return {
    ...res,
    steps: {
      step1: res?.steps?.step1 ?? { path: '', reason: '', latency_ms: 0 },
      step2: res?.steps?.step2 ?? [],
      step3: res?.steps?.step3 ?? { reason: '' }
    },
    warnings: res?.warnings ?? []
  }
}

/* ---- 12 场景 × 3 协议诊断矩阵 ---- */

export interface DiagnoseInput {
  group_id: number
  model?: string
  user_id?: number
  draft_config?: unknown
  use_classifier?: boolean
}

/** One cell of the matrix: one scenario run through one protocol. */
export interface DiagnoseCell {
  protocol: string
  tier?: Tier
  selected_model?: string
  status: 'ok' | 'no_candidate' | 'error' | 'skipped' | string
  error?: string
  degraded_reason?: string
  latency_ms: number
}

export interface DiagnoseScenario {
  key: string
  label: string
  cells: DiagnoseCell[]
}

/** Tier distribution of the whole matrix; `none` counts calls with no candidate. */
export interface DiagnoseTierCounts {
  eco: number
  balanced: number
  quality: number
  none: number
}

export interface DiagnoseCost {
  /** Some models in the catalog carry no price: the estimate only covers the priced calls. */
  price_incomplete: boolean
  priced_calls: number
  unpriced_calls: number
  estimated_cost: number
  baseline_cost: number
  saving_ratio: number
  currency?: string
}

export interface DiagnoseSummary {
  scenarios: number
  calls: number
  risk_count: number
  tier_counts: DiagnoseTierCounts
  cost: DiagnoseCost
}

export interface DiagnoseResult {
  mode: Mode
  simulated_mode: Mode
  generation: string
  /** The request's draft_config was used. */
  draft: boolean
  model: string
  protocols: string[]
  matrix: DiagnoseScenario[]
  summary: DiagnoseSummary
  recommendations: string[]
  warnings?: string[]
}

/** Runs the built-in 12 scenarios through Chat / Responses / Messages: stateless, nothing is recorded. */
export async function diagnoseAutoRouter(input: DiagnoseInput): Promise<DiagnoseResult> {
  const res = (await http.post<DiagnoseResult>(`${A}/diagnose`, input)).data
  const tiers = res?.summary?.tier_counts
  const cost = res?.summary?.cost
  return {
    mode: res?.mode ?? 'off',
    simulated_mode: res?.simulated_mode ?? res?.mode ?? 'off',
    generation: res?.generation ?? '',
    draft: res?.draft ?? false,
    model: res?.model ?? '',
    protocols: res?.protocols ?? [],
    matrix: (res?.matrix ?? []).map((s) => ({
      key: s?.key ?? '',
      label: s?.label ?? '',
      cells: (s?.cells ?? []).map((c) => ({
        protocol: c?.protocol ?? '',
        tier: c?.tier,
        selected_model: c?.selected_model,
        status: c?.status ?? 'error',
        error: c?.error,
        degraded_reason: c?.degraded_reason,
        latency_ms: c?.latency_ms ?? 0
      }))
    })),
    summary: {
      scenarios: res?.summary?.scenarios ?? 0,
      calls: res?.summary?.calls ?? 0,
      risk_count: res?.summary?.risk_count ?? 0,
      tier_counts: {
        eco: tiers?.eco ?? 0,
        balanced: tiers?.balanced ?? 0,
        quality: tiers?.quality ?? 0,
        none: tiers?.none ?? 0
      },
      cost: {
        price_incomplete: cost?.price_incomplete ?? false,
        priced_calls: cost?.priced_calls ?? 0,
        unpriced_calls: cost?.unpriced_calls ?? 0,
        estimated_cost: cost?.estimated_cost ?? 0,
        baseline_cost: cost?.baseline_cost ?? 0,
        saving_ratio: cost?.saving_ratio ?? 0,
        currency: cost?.currency
      }
    },
    recommendations: res?.recommendations ?? [],
    warnings: res?.warnings ?? []
  }
}

/* ---- 影子观察（实例内存） ---- */

export interface ShadowModelCount {
  model: string
  count: number
}

export interface ShadowSummary {
  total: number
  buffered: number
  avg_latency_ms: number
  degraded_count: number
  last_seen_at: string
  tier_counts: Record<string, number>
  suggested_models: ShadowModelCount[]
  fallback_models: ShadowModelCount[]
}

export interface ShadowProfileStats {
  profile: string
  total: number
  degraded_count: number
  tier_counts: Record<string, number>
  last_seen_at: string
}

export interface ShadowSample {
  timestamp: string
  request_id: string
  profile: string
  requested_model: string
  tier: string
  suggested_model: string
  actual_model: string
  reason: string
  degraded_reason: string
  latency_ms: number
}

export interface ShadowStats {
  /** cluster_redis: a shared Redis buffer; instance_memory: this instance's memory only. */
  scope: 'cluster_redis' | 'instance_memory' | (string & {})
  capacity: number
  started_at: string
  summary: ShadowSummary
  profiles: ShadowProfileStats[]
  recent: ShadowSample[]
}

export interface ShadowStatsQuery {
  profile?: string
  limit?: number
}

/** GET /gatex/admin/auto-router/shadow-stats: this instance's in-memory shadow observation. */
export async function getAutoRouterShadowStats(query: ShadowStatsQuery = {}, signal?: AbortSignal): Promise<ShadowStats> {
  const params: Record<string, string | number> = {}
  if (query.profile) params.profile = query.profile
  if (query.limit !== undefined) params.limit = query.limit
  const res = (await http.get<ShadowStats>(`${A}/shadow-stats`, { params, signal })).data
  return {
    scope: res?.scope ?? 'instance_memory',
    capacity: res?.capacity ?? 500,
    started_at: res?.started_at ?? '',
    summary: {
      total: res?.summary?.total ?? 0,
      buffered: res?.summary?.buffered ?? 0,
      avg_latency_ms: res?.summary?.avg_latency_ms ?? 0,
      degraded_count: res?.summary?.degraded_count ?? 0,
      last_seen_at: res?.summary?.last_seen_at ?? '',
      tier_counts: res?.summary?.tier_counts ?? {},
      suggested_models: res?.summary?.suggested_models ?? [],
      fallback_models: res?.summary?.fallback_models ?? []
    },
    profiles: res?.profiles ?? [],
    recent: res?.recent ?? []
  }
}

export interface ClassifierTestResult {
  ok: boolean
  status?: string
  backend?: string
  model?: string
  latency_ms: number
  error?: string
}

/** POST /gatex/admin/auto-router/test-classifier: probe the classifier /healthz endpoint. */
export async function testAutoRouterClassifier(url: string, timeoutMs = 1000): Promise<ClassifierTestResult> {
  const res = (await http.post<ClassifierTestResult>(`${A}/test-classifier`, { url, timeout_ms: timeoutMs })).data
  return {
    ok: !!res?.ok,
    status: res?.status,
    backend: res?.backend,
    model: res?.model,
    latency_ms: Number(res?.latency_ms ?? 0),
    error: res?.error
  }
}

/** POST /gatex/admin/auto-router/shadow-stats/reset: clear all samples or one profile's. */
export async function resetAutoRouterShadowStats(profile?: string): Promise<{ ok: boolean; reset_at: string }> {
  const body = profile ? { profile } : {}
  const res = (await http.post<{ ok: boolean; reset_at: string }>(`${A}/shadow-stats/reset`, body)).data
  return { ok: res?.ok ?? true, reset_at: res?.reset_at ?? '' }
}
