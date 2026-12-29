/**
 * 团队密钥: the API keys of the members of a team, for its administrators
 * (backend/internal/gatex/httpapi/handlers_keys.go teamKeys / patchKey, dto.go keyDTO, teamsvc/keys.go).
 * The key value is masked on the server. The only change an administrator can make to somebody else's key
 * is switching it off and on:
 *  - switching OFF a key that is not the actor's own records an administrative lock: its owner can then
 *    neither switch it on nor delete it (upstream's own key endpoints answer 403 GATEX_KEY_ADMIN_LOCKED);
 *  - switching it ON removes the lock. The owner never lifts a lock, not even as an administrator
 *    (403 GATEX_KEY_ADMIN_LOCKED here);
 *  - quota_exhausted / expired keys, keys of a removed member, and (for team administrators) a key an
 *    upstream administrator stored as `disabled` are refused with 409 GATEX_INVALID_STATE.
 */
import { http } from './http'
import type { KeyGovernanceSummary, TeamKeyGovernanceFilter } from './limitsGovernance'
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
  /** Key 应用名: the application the key belongs to, '' when none. */
  app_name: string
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
  /** Static rate-limit & queue summary (list rows only; zero Redis I/O). */
  governance?: KeyGovernanceSummary
}

export interface TeamKeysParams {
  subtree?: boolean
  /** Key name or member e-mail / name substring. */
  q?: string
  status?: TeamKeyStatus | ''
  governance?: TeamKeyGovernanceFilter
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
    ...(p.governance ? { governance: p.governance } : {}),
    ...(p.member_id ? { member_id: p.member_id } : {}),
    ...(p.group_id ? { group_id: p.group_id } : {})
  }
  const { data } = await http.get<PaginatedResponse<TeamKey>>(`/gatex/team/teams/${teamId}/keys`, { params, signal })
  return { ...data, items: data.items ?? [] }
}

export async function setTeamKeyStatus(id: number, status: 'active' | 'inactive'): Promise<TeamKey> {
  return (await http.patch<TeamKey>(`/gatex/team/keys/${id}`, { status })).data
}

/**
 * Key 应用名 (handlers_keys.go putKeyApp / ownKeyApps, teamsvc/key_apps.go): the application a key belongs to, the first
 * source of a call's application on the dashboard. The owner names their own keys; an administrator the keys in scope;
 * anyone else gets 404. The name is trimmed, at most 64 characters; '' removes it.
 */
export async function setKeyApp(id: number, appName: string): Promise<{ api_key_id: number; app_name: string }> {
  return (await http.put<{ api_key_id: number; app_name: string }>(`/gatex/team/keys/${id}/app`, { app_name: appName })).data
}

/** The application names of the caller's own keys (their keys come from upstream's /keys). */
export async function getOwnKeyApps(signal?: AbortSignal): Promise<Map<number, string>> {
  const { data } = await http.get<Array<{ api_key_id: number; app_name: string }> | null>('/gatex/team/me/key-apps', { signal })
  return new Map((data ?? []).map((x) => [x.api_key_id, x.app_name]))
}
