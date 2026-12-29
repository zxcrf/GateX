/**
 * 成员限额: the request limits of a member's upstream row, for team administrators
 * (backend/internal/gatex/httpapi/handlers_keys.go teamLimits / patchMemberLimits / resetMemberQuota,
 * teamsvc/people_admin.go SetMemberLimits, handler/quotaview for the quota item).
 *
 * `platform_quotas` of a PATCH REPLACES the member's whole set: a platform that is left out (or sent with no
 * limit at all) loses its quota AND its accumulated usage. Callers always send the full set they loaded.
 */
import { http } from './http'
import type { MemberGovernanceSummary, MemberLimitsGovernanceFilter } from './limitsGovernance'
import type { MemberView, PaginatedResponse } from './types'

/**
 * The platforms a quota may name: upstream's `service.AllowedQuotaPlatforms`, which is
 * `domain.ConcretePlatformIDs()`, the ids of backend/internal/domain/platforms.go `platformList` in its
 * display order (ids from the Platform* constants). The server refuses any other value with 400. Labels are
 * that list's DisplayName. A test reads the Go file and fails when this list no longer matches it.
 */
export const QUOTA_PLATFORMS: ReadonlyArray<{ id: string; label: string }> = [
  { id: 'anthropic', label: 'Anthropic' },
  { id: 'openai', label: 'OpenAI' },
  { id: 'gemini', label: 'Gemini' },
  { id: 'antigravity', label: 'Antigravity' },
  { id: 'grok', label: 'Grok' },
  { id: 'kimi', label: 'Kimi' },
  { id: 'zhipu', label: 'Zhipu GLM' },
  { id: 'deepseek', label: 'DeepSeek' },
  { id: 'minimax', label: 'MiniMax' },
  { id: 'opencode_go', label: 'OpenCode' },
  { id: 'typesafe', label: 'TypeSafe / Jev' },
  { id: 'command_code', label: 'Command Code' },
  { id: 'cline', label: 'Cline' }
]

export const platformLabel = (id: string): string => QUOTA_PLATFORMS.find((p) => p.id === id)?.label ?? id

export const QUOTA_WINDOWS = ['daily', 'weekly', 'monthly'] as const
export type QuotaWindow = (typeof QUOTA_WINDOWS)[number]

/** One platform's cost quota as upstream renders it: yuan (GateX bills in CNY); a null limit = no limit for that window, 0 = nothing allowed. */
export interface PlatformQuota {
  platform: string
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
  /** Usage of the running window (0 once the window has expired). */
  daily_usage_usd: number
  weekly_usage_usd: number
  monthly_usage_usd: number
  daily_window_resets_at: string | null
  weekly_window_resets_at: string | null
  monthly_window_resets_at: string | null
}

/** dto.go memberLimitsDTO: the member view plus the limits of its upstream row. */
export interface MemberLimits extends MemberView {
  /** Concurrent requests; at least 1 (upstream reads 0 as "no limit", which GateX does not offer). */
  concurrency: number
  /** Requests per minute; 0 = unlimited. */
  rpm_limit: number
  platform_quotas: PlatformQuota[]
  /**
   * Opaque version of this member's limits: it changes when concurrency, rpm_limit or a platform quota
   * LIMIT changes (not when usage does). Sent back with every PATCH: when the limits were changed in
   * between (another administrator, another tab) the server answers 409 GATEX_LIMITS_CHANGED with the
   * current item as `data` and saves nothing.
   */
  limits_version: string
  /**
   * List rows only: the rate-limit policy that applies to the member's row (its binding, or the default), set by
   * the platform administrator on 限流策略. Absent when none applies.
   */
  rate_policy?: { id: number; name: string; source: 'binding' | 'default' }
  /** Static QoS, rate-limit, and key-override summary (list rows only; zero Redis I/O). */
  governance?: MemberGovernanceSummary
}

export interface PlatformQuotaInput {
  platform: string
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
}

export interface LimitsPatch {
  /** The `limits_version` of the item the edit started from. */
  limits_version: string
  /** Only when changed: optional on the server, and a row whose stored value GateX would not accept (0) can still be edited. */
  concurrency?: number
  rpm_limit?: number
  /** The WHOLE set (see the file comment). */
  platform_quotas?: PlatformQuotaInput[]
}

const normal = (m: MemberLimits): MemberLimits => ({ ...m, platform_quotas: m.platform_quotas ?? [], limits_version: m.limits_version ?? '' })

/** GET /team/members/:id/limits: one member's limits as they are now (the edit dialog starts from this read, not from a list row). */
export async function getMemberLimits(memberId: number, signal?: AbortSignal): Promise<MemberLimits> {
  return normal((await http.get<MemberLimits>(`/gatex/team/members/${memberId}/limits`, { signal })).data)
}

/** The current item carried by a 409 GATEX_LIMITS_CHANGED (`error.data`), or null when the error is not that. */
export function limitsConflict(e: unknown): MemberLimits | null {
  const err = (e ?? {}) as { reason?: string; data?: unknown }
  if (err.reason !== 'GATEX_LIMITS_CHANGED' || !err.data || typeof err.data !== 'object') return null
  return normal(err.data as MemberLimits)
}

export async function listTeamLimits(
  teamId: number,
  p: { subtree?: boolean; q?: string; governance?: MemberLimitsGovernanceFilter; page: number; page_size: number },
  signal?: AbortSignal
): Promise<PaginatedResponse<MemberLimits>> {
  const params = {
    page: p.page,
    page_size: p.page_size,
    ...(p.subtree ? { subtree: 1 } : {}),
    ...(p.q ? { q: p.q } : {}),
    ...(p.governance ? { governance: p.governance } : {})
  }
  const { data } = await http.get<PaginatedResponse<MemberLimits>>(`/gatex/team/teams/${teamId}/limits`, { params, signal })
  return { ...data, items: (data.items ?? []).map(normal) }
}

/**
 * 409 GATEX_LIMITS_CHANGED (see limitsConflict), 403 GATEX_SELF_TARGET (a team administrator's own row),
 * 409 GATEX_INVALID_STATE (removed member), 400 GATEX_INVALID_INPUT.
 */
export async function patchMemberLimits(memberId: number, body: LimitsPatch): Promise<MemberLimits> {
  return normal((await http.patch<MemberLimits>(`/gatex/team/members/${memberId}/limits`, body)).data)
}

/**
 * Zeroes the usage of one window of one platform quota; the answer is the member's limits as they are now,
 * with their `limits_version`. 404 GATEX_PLATFORM_QUOTA_NOT_FOUND when the member has none for the platform.
 */
export async function resetMemberQuota(memberId: number, platform: string, window: QuotaWindow): Promise<MemberLimits> {
  return normal((await http.post<MemberLimits>(`/gatex/team/members/${memberId}/limits/reset-quota`, { platform, window })).data)
}
