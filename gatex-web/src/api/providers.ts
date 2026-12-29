/**
 * 模型供应商 onboarding (backend/internal/gatex/httpapi/handlers_providers.go, gatex/providers): upstream API key
 * accounts created and edited from a vendor's point of view, platform administrator only.
 *
 * - kind `self_hosted`: a private deployment, one model (one model_mapping entry);
 *   kind `vendor`: one vendor credential, many models (one entry per model).
 *   Every upstream account is created here: the list holds the accounts with a GateX record only, and one without
 *   a record is 404 GATEX_PROVIDER_NOT_FOUND.
 * - A new account joins no group: it serves nobody until a catalog model that uses it is published.
 * - The connection test is upstream's SSE test (api/accounts.ts streamAccountTest). A failed test can leave the
 *   account in error and out of scheduling; nothing undoes that by itself: `provider.needs_recovery`, and
 *   recoverProvider puts it back.
 * - A full edit carries the `provider.version` it was loaded with (409 GATEX_PROVIDER_CHANGED when someone saved
 *   in between); it cannot remove a code published from the account or change its upstream model (409
 *   GATEX_PROVIDER_CODE_PUBLISHED, data.codes).
 */
import type { ProviderAccount } from './accounts'
import { http } from './http'
import type { PaginatedResponse } from './types'

export { MODEL_TYPES, type ModelType } from './catalog'

export const PROVIDER_KINDS = ['self_hosted', 'vendor'] as const
export type ProviderKind = (typeof PROVIDER_KINDS)[number]

/** Protocols a private deployment speaks (providers.SelfHostedPlatforms). */
export const SELF_HOSTED_PLATFORMS = ['openai', 'anthropic', 'gemini'] as const

/** Platforms a vendor account can be on: the self-hosted ones plus the native CN ones (providers.VendorPlatforms). */
export const VENDOR_PLATFORMS = [...SELF_HOSTED_PLATFORMS, 'kimi', 'zhipu', 'deepseek', 'minimax'] as const

/** Every platform a provider can be on, self-hosted first (the vendor set already holds the self-hosted one). */
export const PROVIDER_PLATFORMS = VENDOR_PLATFORMS
export type ProviderPlatform = (typeof PROVIDER_PLATFORMS)[number]

/** How an openai-platform account is spoken to (the choices a vendor account has). */
export const OPENAI_PROTOCOLS = ['chat_completions', 'responses'] as const
/**
 * `passthrough` (private deployments only): a private-protocol small model served at /x/{code}/..., requests
 * forwarded unchanged and recorded at zero cost; never a standard endpoint, and its API key is optional.
 */
export type OpenAIProtocol = (typeof OPENAI_PROTOCOLS)[number] | 'passthrough'

/** providers.go limits. */
export const PROVIDER_LIMITS = {
  name: 100,
  url: 500,
  apiKey: 2000,
  models: 100,
  concurrency: 10000,
  loadFactor: 10000,
  priority: 10000,
  upstream: 200,
  contextWindow: 100_000_000,
  ttftP99ThresholdMs: 600_000,
  maxDataLevel: 100
} as const

export const PROVIDER_REGIONS = ['internal', 'external'] as const
export type ProviderRegion = (typeof PROVIDER_REGIONS)[number]

export const PROVIDER_TIERS = ['normal', 'fast'] as const
export type ProviderTier = (typeof PROVIDER_TIERS)[number]

/** A model code: what the account is asked for, and a catalog code candidate (catalog.go codeRe). */
export const CODE_RE = /^[a-z0-9][a-z0-9._/-]{0,127}$/

/** Fixed reasoning mapping conditions matching backend pkg/reasoning.ValidConditions. */
export const REASONING_CONDITIONS = ['disabled', 'enabled', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const
export type ReasoningCondition = (typeof REASONING_CONDITIONS)[number]
export type ReasoningRuleMode = 'default' | 'strip' | 'replace'
export type ReasoningParamType = 'string' | 'boolean' | 'number'

export interface ReasoningParameter {
  path: string
  type: ReasoningParamType
  value: string | boolean | number
}

export interface ReasoningRule {
  mode: ReasoningRuleMode
  params?: ReasoningParameter[]
}

export interface ReasoningModelConfig {
  schema_version: 1
  rules: Partial<Record<ReasoningCondition, ReasoningRule>>
}

/** Keyed by actual upstream chat model ID (accounts.extra["reasoning_mappings"]). */
export type ReasoningMappings = Record<string, ReasoningModelConfig>

export interface ProviderModel {
  code: string
  /** What the code is sent upstream as ('' when the mapping key was removed upstream). */
  upstream: string
  model_type: string
  context_window: number
}

export interface ProviderInfo {
  kind: ProviderKind
  /** Preset id (views/platform/providers/presets.ts); '' for a private deployment. */
  vendor: string
  vendor_name: string
  metrics_url: string
  region?: ProviderRegion
  performance_tier?: ProviderTier
  ttft_p99_threshold_ms?: number
  max_data_level?: number
  models: ProviderModel[]
  /**
   * In error, or in a temporary state that is still running (rate limit, overload, temporary pause, a model rate
   * limit): recoverProvider clears it. Never for a paused (schedulable off) or disabled account.
   */
  needs_recovery: boolean
  /** The GateX record's updated_at, opaque; sent back by a full edit. */
  version: string
  /** '' unless the platform is openai. */
  openai_protocol: OpenAIProtocol | ''
  /**
   * openai only: a Chat Completions request without a user message is sent with an empty one (Qwen 3.5+ chat
   * templates refuse a system-only conversation). Absent from older servers.
   */
  fill_missing_user?: boolean
  /** Per-upstream-model reasoning parameter rewrite rules (non-passthrough openai, anthropic, kimi, zhipu, deepseek, minimax). */
  reasoning_mappings?: ReasoningMappings
  /** Code → upstream model of the catalog models published (or being published) with this account as a source. */
  published_codes: Record<string, string>
  /** The pause probe on this account; null when it never probed it and plans no probe. Absent from older servers. */
  probe?: ProviderProbe | null
}

/**
 * The pause probe (backend internal/gatex/pauseprobe): a pause written for a transient upstream failure (529, a
 * temporary pause, a 429 without a reset time, a model's transient limit) is probed with the account's connection
 * test 30 s in; a success ends that pause, a failure leaves it and the next probe is 30 s later.
 */
export interface ProviderProbe {
  /** When the last probe ended; null: none yet. */
  last_at: string | null
  last_ok: boolean
  /** Why it failed, shortened: the upstream's error, `timeout`, or `no_model` (the account serves no model to probe with). */
  last_reason: string
  last_model: string
  /** When the next probe is due; null: none planned. */
  next_at: string | null
}

/** Upstream's account object (credentials redacted) with the provider fields beside it. */
export interface ProviderItem extends ProviderAccount {
  current_concurrency: number
  provider: ProviderInfo
}

export interface ProviderDraft {
  code: string
  /** Set when the draft was created. */
  model_id?: number
  /** Set when it was not (GATEX_MODEL_CODE_TAKEN: the catalog already has the code). */
  reason?: string
  message?: string
}

export interface ProviderModelInput {
  code: string
  upstream: string
  model_type: string
  context_window: number
}

export interface ProviderSchedule {
  priority?: number
  concurrency?: number
  /** 0 clears it. */
  load_factor?: number
  /** Upstream proxy; on create absent = none, on an edit 0 clears it and absent keeps it. */
  proxy_id?: number
}

export interface CreateProviderBody extends ProviderSchedule {
  kind: 'self_hosted' | 'vendor'
  name: string
  platform: string
  /** Native CN platforms only: payg (default) or coding. */
  account_mode?: string
  /** openai platform only; absent = responses for api.openai.com, chat_completions otherwise. */
  openai_protocol?: OpenAIProtocol
  /** openai platform only (not passthrough): send requests without a user message with an empty one. */
  fill_missing_user?: boolean
  reasoning_mappings?: ReasoningMappings
  vendor?: string
  vendor_name?: string
  base_url: string
  api_key: string
  metrics_url?: string
  region?: ProviderRegion
  performance_tier?: ProviderTier
  ttft_p99_threshold_ms?: number
  max_data_level?: number
  models: ProviderModelInput[]
  /** 同时生成目录草稿: one catalog draft per model code, with the new account as its source. */
  create_drafts?: boolean
  /** A GPUStack deployment in AIStack (api/aistack.ts): base_url and api_key are read from it on the server. */
  aistack?: { connection_id: string; model_id: number }
}

/**
 * The scheduling fields alone (proxy_id included) are a scheduling edit; any other field makes it a full edit,
 * which then carries all of them and the `version` it was loaded with; api_key or
 * account_mode empty or absent keeps the stored one, openai_protocol and fill_missing_user absent keep the current ones.
 */
export interface UpdateProviderBody extends ProviderSchedule {
  version?: string
  name?: string
  account_mode?: string
  openai_protocol?: OpenAIProtocol
  fill_missing_user?: boolean
  reasoning_mappings?: ReasoningMappings
  vendor?: string
  vendor_name?: string
  base_url?: string
  api_key?: string
  metrics_url?: string
  region?: ProviderRegion
  performance_tier?: ProviderTier
  ttft_p99_threshold_ms?: number
  max_data_level?: number
  models?: ProviderModelInput[]
}

/** The list's filters: those of upstream's account list that mean something for a provider (all are API key accounts), plus the kind. */
export interface ListProvidersParams {
  page: number
  page_size: number
  kind?: ProviderKind | ''
  platform?: string
  status?: string
  group?: string
  search?: string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

const clean = (p: object): Record<string, unknown> => Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined && v !== null && v !== ''))

export async function listProviders(p: ListProvidersParams, signal?: AbortSignal): Promise<PaginatedResponse<ProviderItem>> {
  return (await http.get<PaginatedResponse<ProviderItem>>('/gatex/admin/providers', { params: clean(p), signal })).data
}

export async function getProvider(id: number, signal?: AbortSignal): Promise<ProviderItem> {
  return (await http.get<ProviderItem>(`/gatex/admin/providers/${id}`, { signal })).data
}

export async function createProvider(body: CreateProviderBody): Promise<ProviderItem & { drafts?: ProviderDraft[] }> {
  return (await http.post<ProviderItem & { drafts?: ProviderDraft[] }>('/gatex/admin/providers', body)).data
}

export async function updateProvider(id: number, body: UpdateProviderBody): Promise<ProviderItem> {
  return (await http.put<ProviderItem>(`/gatex/admin/providers/${id}`, body)).data
}

/**
 * The models an upstream offers (its live /models list): a saved provider by id, or a connection not saved yet.
 * Nothing is stored. Failures carry their own reason: GATEX_PROVIDER_DISCOVERY_{UNSUPPORTED,CONFIG,AUTH,NO_LIST,
 * UNREACHABLE,TIMEOUT,UPSTREAM,UNAVAILABLE}.
 */
export type DiscoverModelsBody = { account_id: number } | { platform: string; base_url: string; api_key: string; openai_protocol?: OpenAIProtocol }

export async function discoverModels(body: DiscoverModelsBody, signal?: AbortSignal): Promise<string[]> {
  return (await http.post<{ models: string[] }>('/gatex/admin/providers/discover-models', body, { signal })).data.models
}

/**
 * 恢复调度: clears the error and temporary state; scheduling is switched back on only if the account was in
 * error. 409 GATEX_PROVIDER_DISABLED for a disabled account.
 */
export async function recoverProvider(id: number): Promise<ProviderItem> {
  return (await http.post<ProviderItem>(`/gatex/admin/providers/${id}/recover`)).data
}
