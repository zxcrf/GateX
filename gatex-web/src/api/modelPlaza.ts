/**
 * 模型目录: upstream's model plaza, unchanged (GET /model-plaza; backend/internal/handler/model_plaza_handler.go,
 * mirrors frontend/src/api/modelPlaza.ts). The caller's visible groups with their models and prices; which
 * groups those are is decided on the server (a team member sees the groups granted to the team).
 * 404 while the upstream switch `model_plaza_enabled` is off.
 */
import { http } from './http'
import type { CatalogAccess, CatalogPrices, ModelType } from './catalog'

/** One long-context tier. Prices are yuan (CNY) per token; a tier gives absolute prices or multipliers of the base price. */
export interface PlazaPricingInterval {
  min_tokens: number
  max_tokens: number | null
  tier_label?: string
  input_price: number | null
  output_price: number | null
  cache_write_price: number | null
  cache_read_price: number | null
  input_multiplier?: number | null
  output_multiplier?: number | null
  cache_write_multiplier?: number | null
  cache_read_multiplier?: number | null
  per_request_price: number | null
}

/** The price the group charges before its rate multiplier (standard hours). Yuan (CNY) per token. */
export interface PlazaPricing {
  /** 'token' | 'per_request' | 'image' | 'video'; empty counts as 'token'. */
  billing_mode: string
  input_price: number | null
  output_price: number | null
  cache_write_price: number | null
  cache_read_price: number | null
  image_input_price?: number | null
  image_output_price?: number | null
  per_request_price: number | null
  intervals?: PlazaPricingInterval[] | null
}

/** The provider's list price (USD per token); a missing field = not in the price catalogue. */
export interface PlazaOfficialPricing {
  input_price: number | null
  output_price: number | null
  cache_write_price: number | null
  cache_read_price: number | null
}

/** Time-of-day multipliers that billing applies: within [start_time, end_time) of `timezone` the charge is multiplied. */
export interface PlazaTimePricing {
  timezone: string
  weekdays_only?: boolean
  periods: Array<{ start_time: string; end_time: string; multiplier: number }>
}

export interface PlazaModel {
  name: string
  platform: string
  pricing: PlazaPricing | null
  official_pricing: PlazaOfficialPricing | null
  time_pricing?: PlazaTimePricing
}

export interface PlazaGroup {
  id: number
  name: string
  description: string
  platform: string
  /** 'standard' | 'subscription' */
  subscription_type: string
  rate_multiplier: number
  /** Set when the administrator gave this user a rate of their own; it then replaces `rate_multiplier`. */
  user_rate_multiplier?: number
  peak_rate_enabled: boolean
  peak_start: string
  peak_end: string
  peak_rate_multiplier: number
  is_exclusive: boolean
  /** True: a model billed per image is charged at `image_rate_multiplier`, not at the group's / user's rate. */
  image_rate_independent?: boolean
  image_rate_multiplier?: number | null
  /** The same for models billed per video. */
  video_rate_independent?: boolean
  video_rate_multiplier?: number | null
  models: PlazaModel[]
}

export interface ModelPlaza {
  /** The administrator's note on prices (Markdown). */
  description: string
  groups: PlazaGroup[]
}

export async function getModelPlaza(signal?: AbortSignal): Promise<ModelPlaza> {
  const { data } = await http.get<ModelPlaza>('/model-plaza', { signal })
  return { description: data?.description ?? '', groups: data?.groups ?? [] }
}

/** An alias (兼容名称) and the code of the standard model it calls. */
export interface PlazaAlias {
  alias: string
  model: string
}

/**
 * GateX's GET /gatex/team/me/model-aliases (backend/internal/gatex/httpapi/handlers_grants.go): the aliases the
 * caller may call through the public group, read from the caller's own model access, so a granted model's aliases
 * reach its holders only. Aliases that differ from their code only in case are listed too (the plaza does not list
 * them: upstream prices names without case). `group_id` is the public group, null while there is none;
 * `subscription_group_ids` the subscription plans' groups (订阅套餐: the same models, billed against a
 * subscription), by plan; `subscription_group_id` the first of them (null with none), what an older server sends.
 */
export interface OwnModelAliases {
  group_id: number | null
  subscription_group_id?: number | null
  subscription_group_ids?: number[]
  items: PlazaAlias[]
}

export async function getOwnModelAliases(signal?: AbortSignal): Promise<OwnModelAliases> {
  const { data } = await http.get<OwnModelAliases>('/gatex/team/me/model-aliases', { signal })
  const first = data?.subscription_group_id ?? null
  const ids = data?.subscription_group_ids ?? (first !== null ? [first] : [])
  return { group_id: data?.group_id ?? null, subscription_group_id: first, subscription_group_ids: ids, items: data?.items ?? [] }
}

/** A published GateX catalog model callable by the current user (GET /gatex/team/me/catalog). */
export interface CallableModel {
  id: number
  code: string
  platform: string
  access: CatalogAccess
  display_name: string
  vendor: string
  model_type: ModelType | string
  context_window: number
  description: string
  billing_mode: string
  prices: CatalogPrices
  aliases: string[]
  available: boolean
  rate_multiplier: number
}

export interface OwnCatalogResponse {
  items: CallableModel[]
  rate_multiplier: number
}

export async function getOwnCatalog(signal?: AbortSignal): Promise<OwnCatalogResponse> {
  const { data } = await http.get<OwnCatalogResponse>('/gatex/team/me/catalog', { signal })
  return {
    items: data?.items ?? [],
    rate_multiplier: data?.rate_multiplier ?? 1
  }
}
