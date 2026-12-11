/**
 * 团队密钥: the API keys of the members of a team, for its administrators
 * (backend/internal/gatex/httpapi/handlers_keys.go teamKeys / patchKey, dto.go keyDTO, teamsvc/keys.go).
 * The key value is masked on the server. The only change a team administrator can make to somebody else's key
 * is switching it off and on (the platform administrator also creates, edits and deletes members' keys, below):
 *  - switching OFF a key that is not the actor's own records an administrative lock: its owner can then
 *    neither switch it on nor delete it (upstream's own key endpoints answer 403 GATEX_KEY_ADMIN_LOCKED);
 *  - switching it ON removes the lock. The owner never lifts a lock, not even as an administrator
 *    (403 GATEX_KEY_ADMIN_LOCKED here);
 *  - quota_exhausted / expired keys, keys of a removed member, and (for team administrators) a key an
 *    upstream administrator stored as `disabled` are refused with 409 GATEX_INVALID_STATE.
 */
import { http } from './http'
import type { PaginatedResponse } from './types'

/** 'active' | 'inactive' are the two an administrator switches between; the rest are upstream's own. */
export type TeamKeyStatus = 'active' | 'inactive' | 'disabled' | 'quota_exhausted' | 'expired'

export interface TeamKey {
  id: number
  name: string
  masked_key: string
  group_id: number | null
  group_name: string
  status: TeamKeyStatus | string
  /** An administrator switched the key off; its owner cannot switch it on again. */
  admin_locked: boolean
  /**
   * The key's model scope (Key 级模型限定): catalog codes, aliases following their code. null = not limited, the
   * key calls every model its member may. A code the member lost is kept here but no longer callable.
   */
  models: string[] | null
  last_used_at: string | null
  created_at: string
  updated_at: string
  expires_at: string | null
  /** Yuan; 0 = unlimited. */
  quota: number
  quota_used: number
  ip_whitelist: string[]
  ip_blacklist: string[]
  /** Cost limits per rolling window, yuan; 0 = unlimited. Usage is of the running window (0 once it expired). */
  rate_limit_5h: number
  rate_limit_1d: number
  rate_limit_7d: number
  usage_5h: number
  usage_1d: number
  usage_7d: number
  window_5h_start: string | null
  window_1d_start: string | null
  window_7d_start: string | null
  reset_5h_at: string | null
  reset_1d_at: string | null
  reset_7d_at: string | null
  /** The membership that owns the key. */
  member_id: number
  member_email: string
  member_display_name: string
  member_status: string
  team_id: number
  team_code: string
  team_name: string
}

export interface TeamKeysParams {
  subtree?: boolean
  /** Key name or member e-mail / name substring. */
  q?: string
  status?: TeamKeyStatus | ''
  member_id?: number | null
  group_id?: number | null
  page: number
  page_size: number
}

export async function listTeamKeys(teamId: number, p: TeamKeysParams, signal?: AbortSignal): Promise<PaginatedResponse<TeamKey>> {
  const params = {
    page: p.page,
    page_size: p.page_size,
    ...(p.subtree ? { subtree: 1 } : {}),
    ...(p.q ? { q: p.q } : {}),
    ...(p.status ? { status: p.status } : {}),
    ...(p.member_id ? { member_id: p.member_id } : {}),
    ...(p.group_id ? { group_id: p.group_id } : {})
  }
  const { data } = await http.get<PaginatedResponse<TeamKey>>(`/gatex/team/teams/${teamId}/keys`, { params, signal })
  return { ...data, items: data.items ?? [] }
}

export async function setTeamKeyStatus(id: number, status: 'active' | 'inactive'): Promise<TeamKey> {
  return (await http.patch<TeamKey>(`/gatex/team/keys/${id}`, { status })).data
}

/*
 * The platform administrator's writes to members' keys (handlers_keys.go importKey / patchMemberKey /
 * deleteMemberKey, teamsvc/key_import.go CreateMemberKey, teamsvc/key_admin.go). Team administrators get 403.
 */

/** POST /admin/members/:id/keys. Without `key` the server generates the value. */
export interface AdminCreateKeyRequest {
  name: string
  /** A value to carry over; omitted = generated. */
  key?: string
  group_id: number
  quota: number
  /** RFC3339, in the future; omitted = never expires. */
  expires_at?: string
  ip_whitelist: string[]
  ip_blacklist: string[]
  rate_limit_5h: number
  rate_limit_1d: number
  rate_limit_7d: number
  /** Codes the member may call now (adminMemberModels); omitted or empty = not limited. */
  models?: string[]
}

/**
 * PATCH /admin/keys/:id: only what changed; `expires_at` '' = never expires; an empty IP list clears it; `models` []
 * removes the key's model scope.
 */
export interface AdminUpdateKeyRequest {
  name?: string
  group_id?: number | null
  quota?: number
  /** null = no change (as absent). */
  expires_at?: string | null
  ip_whitelist?: string[] | null
  ip_blacklist?: string[] | null
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
  models?: string[]
}

/**
 * GET /admin/members/:id/models: the catalog codes the member may call now, sorted: the choices of a key's model
 * scope. A code outside them is refused with 400 GATEX_KEY_MODELS_INVALID (its data names the codes).
 */
export async function adminMemberModels(memberId: number): Promise<string[]> {
  return (await http.get<{ models: string[] | null }>(`/gatex/admin/members/${memberId}/models`)).data.models ?? []
}

/**
 * GET /team/me/key-models: the model scopes of the caller's own keys, by key id; a key without one is absent (it may
 * call every model its owner may). Any team identity.
 */
export async function ownKeyModels(signal?: AbortSignal): Promise<Record<number, string[]>> {
  const { data } = await http.get<{ keys: Record<string, string[]> | null }>('/gatex/team/me/key-models', { signal })
  const out: Record<number, string[]> = {}
  for (const [id, codes] of Object.entries(data.keys ?? {})) out[Number(id)] = codes
  return out
}

/** A created key: the generated value rides along once, in `key` (absent for a carried-over value). */
export type AdminCreatedKey = TeamKey & { key?: string }

export async function adminCreateMemberKey(memberId: number, body: AdminCreateKeyRequest): Promise<AdminCreatedKey> {
  return (await http.post<AdminCreatedKey>(`/gatex/admin/members/${memberId}/keys`, body)).data
}

export async function adminUpdateMemberKey(id: number, body: AdminUpdateKeyRequest): Promise<TeamKey> {
  return (await http.patch<TeamKey>(`/gatex/admin/keys/${id}`, body)).data
}

/** Answers the key as it was. */
export async function adminDeleteMemberKey(id: number): Promise<TeamKey> {
  return (await http.delete<TeamKey>(`/gatex/admin/keys/${id}`)).data
}
