import { http } from './http'
import type { PaginatedResponse } from './types'

/**
 * Higress 迁移 (platform administrator): /gatex/admin/higress-import. The consumers of a Higress AI gateway (people,
 * their API keys with the values, the models each key may call) are read from its MySQL database into a staging
 * list, the flagged ones are decided about, and a sync creates members, keys and model grants. A key value is never
 * sent to the page: only `key_masked`.
 */
const H = '/gatex/admin/higress-import'

export const HIGRESS_STATUSES = ['hold', 'ready', 'failed', 'done', 'skip'] as const
export type HigressKeyStatus = (typeof HIGRESS_STATUSES)[number]

export const HIGRESS_ISSUES = ['scope_differs', 'no_user', 'no_phone', 'bad_phone', 'multi_owner', 'name_conflict', 'bad_key'] as const
export type HigressIssue = (typeof HIGRESS_ISSUES)[number]

export interface HigressConfig {
  host: string
  port: number
  username: string
  /** The password is write-only. */
  has_password: boolean
  database: string
  query: string
  team_id: number
  group_id: number
  email_domain: string
  /** Higress model name (lower case) → model code here; an empty code leaves the model out. */
  model_map: Record<string, string>
  /** False until a connection was saved. */
  configured: boolean
}

export type HigressConfigInput = Omit<HigressConfig, 'has_password' | 'configured'> & { password?: string }

export interface HigressSummary {
  total: number
  by_status: Record<HigressKeyStatus, number>
  /** Only the keys still waiting (`hold`). */
  by_issue: Partial<Record<HigressIssue, number>>
  last_extract_at: string | null
  last_sync_at: string | null
}

export interface HigressView {
  config: HigressConfig
  summary: HigressSummary
}

export interface HigressKey {
  id: number
  key_masked: string
  status: HigressKeyStatus
  issues: HigressIssue[]
  key_name: string
  email: string
  display_name: string
  models: string[]
  decision: string
  edited: boolean
  user_name: string
  phone_number: string
  consumer_name: string
  app_name: string
  creator: string
  member_id: number | null
  key_id: number | null
  error: string
  warning: string
  extracted_at: string
  updated_at: string
  synced_at: string | null
}

export interface HigressExtractResult {
  rows: number
  keys: number
  new: number
  refreshed: number
  kept: number
}

export interface HigressNewPassword {
  email: string
  display_name: string
  temp_password: string
}

export interface HigressSyncResult {
  people: number
  members_created: number
  keys_created: number
  keys_existing: number
  keys_failed: number
  /** Keys limited to their own Higress models (the key model scope, #58). */
  keys_scoped: number
  /** Keys none of whose models is callable here: left unlimited (they reach every model of their member). */
  keys_unscoped: number
  grants: number
  /** Shown once: the temporary passwords of the people this round created. */
  passwords: HigressNewPassword[]
  /** Keys still ready: sync again until it is 0. */
  remaining: number
}

export interface HigressDecision {
  status: 'ready' | 'skip' | 'hold'
  key_name: string
  email: string
  display_name: string
  models: string[]
  decision: string
}

export async function getHigressImport(signal?: AbortSignal): Promise<HigressView> {
  return (await http.get<HigressView>(H, { signal })).data
}

export async function setHigressConfig(body: HigressConfigInput): Promise<HigressConfig> {
  return (await http.put<HigressConfig>(H, body)).data
}

/** Connects with what the form holds and runs the query for one row; nothing is saved. */
export async function testHigressConnection(body: HigressConfigInput): Promise<void> {
  await http.post(`${H}/test`, body)
}

export async function extractHigress(): Promise<HigressExtractResult> {
  return (await http.post<HigressExtractResult>(`${H}/extract`)).data
}

export interface HigressKeyQuery {
  page: number
  page_size: number
  status?: HigressKeyStatus | ''
  issue?: HigressIssue | ''
  q?: string
}

export async function listHigressKeys(params: HigressKeyQuery, signal?: AbortSignal): Promise<PaginatedResponse<HigressKey>> {
  return (await http.get<PaginatedResponse<HigressKey>>(`${H}/keys`, { params, signal })).data
}

export async function resolveHigressKey(id: number, body: HigressDecision): Promise<HigressKey> {
  return (await http.patch<HigressKey>(`${H}/keys/${id}`, body)).data
}

/**
 * The issues a key can be carried over with as it is (only a confirmation is missing): bulk 迁移 is offered for these.
 * The server also accepts scope_differs (higressimport.BulkAcceptable), which holds a key no more since #58: a key
 * waiting with it waits for another issue too, so 迁移 in bulk would carry nothing over and is not offered.
 */
export const HIGRESS_BULK_ACCEPTABLE: readonly HigressIssue[] = ['name_conflict']

/**
 * Issues that only inform and hold nothing (higressimport.Informational): scope_differs, since each key keeps its own
 * models as its model scope (#58).
 */
export const HIGRESS_INFORMATIONAL: readonly HigressIssue[] = ['scope_differs']

/** One decision for every key on hold with the issue. `ready` is refused for the issues that need a correction per key. */
export async function resolveHigressBulk(body: { issue: HigressIssue; status: 'ready' | 'skip'; decision: string }): Promise<{ updated: number }> {
  return (await http.post<{ updated: number }>(`${H}/keys/bulk`, body)).data
}

export async function retryHigressFailed(): Promise<{ retried: number }> {
  return (await http.post<{ retried: number }>(`${H}/retry`)).data
}

/** One round (at most 20 people); the caller repeats it until `remaining` is 0. */
export async function syncHigress(): Promise<HigressSyncResult> {
  return (await http.post<HigressSyncResult>(`${H}/sync`)).data
}
