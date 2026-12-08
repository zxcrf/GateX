/**
 * GET /gatex/admin/catalog/serving (backend/internal/gatex/httpapi/handlers_catalog_serving.go), platform administrator
 * only: the public group and the models it serves now, each with the sources of its published version.
 *
 * In service means applied upstream: published models only (a delist not complete yet is listed with `pending_action`
 * delist; it is no promise of service: a reconciliation takes the model off the allowlist first thing); drafts,
 * delisted models and aliases are never listed. The ops page's 并发 / 排队 card lists these models under the public
 * group, and their sources as the model's providers.
 */
import { http } from './http'

export interface ServingSource {
  account_id: number
  /** Empty when the account no longer exists. */
  account_name: string
  /** Empty (with `vendor_name`) when the account is no longer a model provider. */
  provider_kind: 'self_hosted' | 'vendor' | ''
  vendor_name: string
  upstream_model: string
  /** A disabled source is not routed to. */
  enabled: boolean
  /** The last reconciliation relies on this source (one it dropped, or a disabled one, is not). */
  applied: boolean
  /**
   * Why an enabled source of an existing account is not applied, as the account reads now: no longer a model provider,
   * or its mapping does not send the code to `upstream_model`; empty otherwise (nothing wrong with it now: the next
   * reconciliation takes it).
   */
  unapplied_reason: '' | 'not_provider' | 'not_in_mapping'
}

export interface ServingModel {
  id: number
  code: string
  platform: string
  display_name: string
  status: 'published'
  /** `delist`: a delist not complete yet (the model may no longer take requests); `publish`: a newer version is queued (the sources are the version serving meanwhile). */
  pending_action: '' | 'publish' | 'delist'
  /** Why the pending intent has not converged yet (empty: none). */
  last_publish_error: string
  sources: ServingSource[]
  /** `publish` pending: the accounts of the queued version's enabled sources (what will serve once it is applied). */
  pending_account_ids: number[]
}

export interface CatalogServing {
  /** The public group; null before the first publication. */
  group_id: number | null
  models: ServingModel[]
}

export async function getCatalogServing(signal?: AbortSignal): Promise<CatalogServing> {
  const data = (await http.get<CatalogServing>('/gatex/admin/catalog/serving', { signal })).data
  return {
    group_id: data.group_id ?? null,
    models: (data.models ?? []).map((m) => ({
      ...m,
      last_publish_error: m.last_publish_error ?? '',
      sources: (m.sources ?? []).map((x) => ({ ...x, unapplied_reason: x.unapplied_reason ?? '' })),
      pending_account_ids: m.pending_account_ids ?? []
    }))
  }
}
