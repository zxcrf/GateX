/**
 * 模型目录 (management): /api/v1/gatex/admin/catalog/* (backend/internal/gatex/httpapi/handlers_catalog.go),
 * platform administrator only.
 *
 * - Every write carries the model's `row_version`; another write in between answers 409 GATEX_MODEL_CHANGED.
 * - Prices use upstream's channel pricing units: token prices in yuan (CNY) per token, `per_request_price` in yuan per
 *   request. The page shows token prices per million tokens (see views/platform/catalog/catalogForm.ts).
 * - Publishing (S2) freezes the draft and reconciles the public gateway (one composite group upstream). A
 *   reconciliation that fails keeps the intent: 502 GATEX_MODEL_PUBLISH_FAILED with `data.model`, the row shows
 *   `pending_action` and `last_publish_error`, and 重新对账 (reconcileCatalog) completes it. Publishing a delisted
 *   model lists it again.
 * - Error data: `field` names an invalid field (`code` for a taken code), `account_id` the source an error is about.
 *   409 GATEX_MODEL_ACCESS_CONFLICT (a variant collision) has `data.name` (this model's code or alias) and
 *   `data.conflict_code` (the other model's name); 409 GATEX_MODEL_CODE_TAKEN by another code with one price key
 *   (claude-x.1 / claude-x-1) has `data.conflict_code`.
 * - 映射 (aliases): an old gateway's name for a standard model (kept with its case, e.g. GLM-5.3). Calling it is
 *   calling the model (its sources, price and access); it is served only while the model is. The list mixes both
 *   kinds (`kind`). Alias errors: 409 GATEX_ALIAS_CONFLICT (`data.reason` taken | own_code | variant,
 *   `data.conflict_with`), 400 GATEX_ALIAS_INVALID (`data.reason`), 400 GATEX_ALIAS_TARGET_INVALID, 409
 *   GATEX_ALIAS_CHANGED; `data.alias` names the alias. A code taken by an alias is 409 GATEX_MODEL_CODE_TAKEN with
 *   `data.conflict_alias`.
 */
import { http } from './http'
import type { PaginatedResponse } from './types'

const C = '/gatex/admin/catalog'

export type CatalogStatus = 'draft' | 'published' | 'delisted'
export type CatalogAccess = 'all' | 'granted'
/** Upstream's billing modes; per_request, image and video all take `per_request_price`. */
export const BILLING_MODES = ['token', 'per_request', 'image', 'video'] as const
export type BillingMode = (typeof BILLING_MODES)[number]
export type SourceHealth = 'healthy' | 'unschedulable' | 'error' | 'disabled' | 'missing'

export const MODEL_TYPES = ['chat', 'embedding', 'rerank', 'image', 'audio', 'video'] as const
export type ModelType = (typeof MODEL_TYPES)[number]

export const SOURCE_ROLES = ['primary', 'fallback'] as const
export type SourceRole = (typeof SOURCE_ROLES)[number]

export const MODEL_QOS_MODES = ['inherit', 'off', 'shadow', 'enforce'] as const
export type ModelQoSMode = (typeof MODEL_QOS_MODES)[number]

export interface CatalogFallbackModel {
  model_id: number
  code: string
  display_name: string
  platform: string
  status: CatalogStatus
  priority: number
}

/** Upstream channel pricing keys; unset keys are absent. */
export interface CatalogPrices {
  input_price?: number
  output_price?: number
  cache_write_price?: number
  cache_read_price?: number
  per_request_price?: number
  /** 峰谷定价 (token billing only): the token prices above are the off-peak ones. */
  time_pricing?: CatalogTimePricing
}

/**
 * Upstream's channel time pricing (catalog.TimePricing): a call made within a period is billed at `multiplier` × the
 * prices, every token kind. Periods are [start, end) in `timezone`, HH:mm, end "00:00" = midnight, sorted, never
 * overlapping; `weekdays_only` applies them Monday to Friday only.
 */
export interface CatalogTimePricing {
  timezone: string
  weekdays_only?: boolean
  periods: CatalogTimePeriod[]
}

export interface CatalogTimePeriod {
  start_time: string
  end_time: string
  multiplier: number
}

export interface CatalogSource {
  account_id: number
  /** Empty when the account no longer exists (`health: 'missing'`). */
  account_name: string
  account_platform: string
  account_status: string
  upstream_model: string
  enabled: boolean
  source_role?: SourceRole
  fallback_priority?: number
  concurrency?: number
  health: SourceHealth
}

export interface CatalogVersion {
  id: number
  version_no: number
  display_name: string
  vendor: string
  model_type: ModelType
  context_window: number
  description: string
  billing_mode: BillingMode
  prices: CatalogPrices
  /** Published once: the snapshot never changes. */
  frozen: boolean
  updated_at: string
  sources: CatalogSource[]
}

export interface CatalogModelBase {
  id: number
  code: string
  platform: string
  status: CatalogStatus
  access: CatalogAccess
  row_version: number
  last_publish_error: string
  /** Published once: code and platform are fixed. */
  code_locked: boolean
  /** A draft differs from the published version. */
  pending_draft: boolean
  /** Member grants kept for the model; they apply again whenever its access is `granted`. */
  grant_count: number
  /** A publication not yet applied to the gateway (only after a failed reconciliation). */
  pending_action: CatalogPendingAction
  published_at: string | null
  capped_cm?: number
  qos_mode?: ModelQoSMode
  qos_override_enabled?: boolean
  primary_cm?: number
  passthrough?: boolean
  fallback_models?: CatalogFallbackModel[]
  created_at: string
  updated_at: string
  /** The model's 映射 (old names), sorted. */
  aliases: string[]
}

export type CatalogPendingAction = '' | 'publish' | 'delist'

export type CatalogKind = 'standard' | 'alias'

/**
 * Whether calls to an alias are served now: `active`; `pending` (its model is served, the alias waits for a
 * reconciliation); `target_draft` / `target_delisted` (its model is not served: the alias answers like an unknown
 * model).
 */
export type CatalogAliasState = 'active' | 'pending' | 'target_draft' | 'target_delisted'

/** An alias row of the list (and what the alias writes answer). */
export interface CatalogAliasRow {
  kind: 'alias'
  id: number
  alias: string
  row_version: number
  state: CatalogAliasState
  target: {
    id: number
    code: string
    platform: string
    status: CatalogStatus
    access: CatalogAccess
    pending_action: CatalogPendingAction
    display_name: string
  }
  created_at: string
  updated_at: string
}

export interface CatalogDrift {
  kind: 'group' | 'channel' | 'route' | 'pricing' | 'account'
  ref: string
  detail: string
}

/** The public gateway: the composite group and channel publication maintains upstream. */
export interface CatalogGateway {
  /** Publication is wired on this server (not in simple mode). */
  available: boolean
  group_id: number | null
  channel_id: number | null
  desired_rev: number
  applied_rev: number
  pending_models: number
  last_error: string
  last_reconciled_at: string | null
  /** Upstream differs from what the last reconciliation wrote. */
  drift: CatalogDrift[]
}

export interface ReconcileResult {
  changes: string[]
  published: number[]
  delisted: number[]
}

/** A standard model row: `version` is the published version when there is one, else the draft. */
export interface CatalogListItem extends CatalogModelBase {
  kind: 'standard'
  version: CatalogVersion | null
}

/** One row of the catalog list. */
export type CatalogRow = CatalogListItem | CatalogAliasRow

export interface CatalogDetail extends CatalogModelBase {
  draft: CatalogVersion | null
  published: CatalogVersion | null
}

export interface CatalogCandidate {
  account_id: number
  name: string
  platform: string
  status: string
  schedulable: boolean
  health: SourceHealth
  /** The concrete keys of the account's model mapping and what each is sent upstream as. */
  models: Array<{ name: string; upstream: string }>
}

/** An alias row matches `platform` and `status` by its model's, `search` by its own name or its model's code. */
export interface ListCatalogParams {
  page: number
  page_size: number
  search?: string
  platform?: string
  status?: CatalogStatus | ''
  kind?: CatalogKind | ''
}

export interface SourceBody {
  account_id: number
  upstream_model: string
  enabled?: boolean
  source_role?: SourceRole
  fallback_priority?: number
}

export interface VersionBody {
  display_name: string
  vendor: string
  model_type: ModelType
  context_window: number
  description: string
  billing_mode: BillingMode
  prices: CatalogPrices
}

export interface CreateCatalogBody extends VersionBody {
  code: string
  platform: string
  /** Absent = 'all' (the page leaves it out; access is changed with setCatalogAccess). */
  access?: CatalogAccess
  sources: SourceBody[]
}

/** The draft. Access is not part of it: it is the model's, set by setCatalogAccess and applied at once. */
export interface UpdateCatalogBody extends VersionBody {
  row_version: number
  code: string
  platform: string
  /** Absent keeps the draft's sources; an array replaces them. */
  sources?: SourceBody[]
}

const clean = (p: object): Record<string, unknown> => Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined && v !== null && v !== ''))

export async function listCatalogModels(p: ListCatalogParams, signal?: AbortSignal): Promise<PaginatedResponse<CatalogRow>> {
  return (await http.get<PaginatedResponse<CatalogRow>>(`${C}/models`, { params: clean(p), signal })).data
}

/** Adds old names to a standard model, all or none (201). A served model reconciles at once. */
export async function createCatalogAliases(modelId: number, aliases: string[]): Promise<CatalogAliasRow[]> {
  return (await http.post<CatalogAliasRow[]>(`${C}/aliases`, { model_id: modelId, aliases })).data
}

/** Points an alias at another standard model. */
export async function updateCatalogAlias(id: number, rowVersion: number, modelId: number): Promise<CatalogAliasRow> {
  return (await http.put<CatalogAliasRow>(`${C}/aliases/${id}`, { row_version: rowVersion, model_id: modelId })).data
}

export async function deleteCatalogAlias(id: number, rowVersion: number): Promise<void> {
  await http.delete(`${C}/aliases/${id}`, { params: { row_version: rowVersion } })
}

export async function getCatalogModel(id: number, signal?: AbortSignal): Promise<CatalogDetail> {
  return (await http.get<CatalogDetail>(`${C}/models/${id}`, { signal })).data
}

export async function createCatalogModel(body: CreateCatalogBody): Promise<CatalogDetail> {
  return (await http.post<CatalogDetail>(`${C}/models`, body)).data
}

export async function updateCatalogModel(id: number, body: UpdateCatalogBody): Promise<CatalogDetail> {
  return (await http.put<CatalogDetail>(`${C}/models/${id}`, body)).data
}

export async function deleteCatalogModel(id: number, rowVersion: number): Promise<void> {
  await http.delete(`${C}/models/${id}`, { params: { row_version: rowVersion } })
}

export async function addCatalogSource(id: number, rowVersion: number, source: SourceBody): Promise<CatalogDetail> {
  return (await http.post<CatalogDetail>(`${C}/models/${id}/sources`, { row_version: rowVersion, ...source })).data
}

export async function removeCatalogSource(id: number, rowVersion: number, accountId: number): Promise<CatalogDetail> {
  return (await http.delete<CatalogDetail>(`${C}/models/${id}/sources/${accountId}`, { params: { row_version: rowVersion } })).data
}

/** Publishes the draft (or lists a delisted model again) and reconciles the gateway. */
export async function publishCatalogModel(id: number, rowVersion: number): Promise<CatalogDetail> {
  return (await http.post<CatalogDetail>(`${C}/models/${id}/publish`, { row_version: rowVersion })).data
}

/** Takes a published model off the gateway (or cancels a publication that did not complete). */
export async function delistCatalogModel(id: number, rowVersion: number): Promise<CatalogDetail> {
  return (await http.post<CatalogDetail>(`${C}/models/${id}/delist`, { row_version: rowVersion })).data
}

/** 重新对账: writes the whole published state to the gateway again. */
export async function reconcileCatalog(): Promise<ReconcileResult> {
  return (await http.post<ReconcileResult>(`${C}/reconcile`)).data
}

export async function getCatalogGateway(signal?: AbortSignal): Promise<CatalogGateway> {
  return (await http.get<CatalogGateway>(`${C}/gateway`, { signal })).data
}

/** Who may use the model; applies at once (no draft, nothing to publish). */
export async function setCatalogAccess(id: number, rowVersion: number, access: CatalogAccess): Promise<CatalogDetail> {
  return (await http.post<CatalogDetail>(`${C}/models/${id}/access`, { row_version: rowVersion, access })).data
}

/** The API key accounts of one platform (required) that can serve a model, with their model mapping. */
export async function listSourceCandidates(platform: string, signal?: AbortSignal): Promise<CatalogCandidate[]> {
  return (await http.get<CatalogCandidate[]>(`${C}/source-candidates`, { params: { platform }, signal })).data
}

export async function setCatalogFallbackModels(id: number, rowVersion: number, fallbackModelIds: number[]): Promise<CatalogDetail> {
  return (await http.put<CatalogDetail>(`${C}/models/${id}/fallback-models`, { row_version: rowVersion, fallback_model_ids: fallbackModelIds })).data
}

export async function updateCatalogModelQoS(
  id: number,
  body: { row_version: number; capped_cm: number; qos_mode: ModelQoSMode; qos_override_enabled: boolean }
): Promise<CatalogDetail> {
  return (await http.patch<CatalogDetail>(`${C}/models/${id}/qos`, body)).data
}
