/**
 * 用量排行 (docs/gatex/design/usage-ranking.md; backend usage/ranking.go): every member row, or every API key of one,
 * with its usage of a window, zero usage included, sorted on any column in both directions (nulls last) and paged by
 * the server. Two routes answer the same shape:
 *  - platform: GET /gatex/admin/dashboard/ranking (the dashboard's window, `model` and `group_id`, 30 s cache); it also
 *    lists the upstream users (or their keys) with usage that no live member row owns, `known: false` (a removed member,
 *    or a member of a deleted team, still under its own name and team, flagged);
 *  - team: GET /gatex/team/teams/:id/usage/ranking (`start`, `end`, `timezone`, `subtree`).
 * Tokens are the dashboard's: total = input + output + cache creation + cache read. A key is only ever masked.
 */
import { withZone } from '@/utils/serverZone'
import type { DashboardFilter, DashboardWindow } from './dashboardAdmin'
import { http } from './http'
import type { UserLatency } from './types'

export type RankDim = 'user' | 'key'
export type RankUsage = 'all' | 'active' | 'idle'
export type RankSortBy =
  | 'requests'
  | 'input_tokens'
  /** Input with the cache (what 输入 shows). */
  | 'total_input_tokens'
  | 'output_tokens'
  | 'cache_creation_tokens'
  | 'cache_read_tokens'
  | 'total_tokens'
  | 'cost'
  | 'cache_hit_rate'
  | 'last_used_at'
  | 'ttft_p50'
  | 'ttft_p75'
  | 'ttft_p90'
  | 'ttft_p95'
  | 'ttft_p99'
  | 'tpot_p50'
  | 'tpot_p75'
  | 'tpot_p90'
  | 'tpot_p95'
  | 'tpot_p99'
  /** The mean input (cache included), prefill input (uncached input + cache writes) and output tokens per request. */
  | 'isl'
  | 'prefill_isl'
  | 'osl'
  | 'member'
  | 'team'
  // dim key only
  | 'key'
  | 'group'
  | 'key_status'
  | 'key_created_at'
export type RankOrder = 'asc' | 'desc'

export const RANK_SORT_KEYS: readonly RankSortBy[] = [
  'requests', 'input_tokens', 'total_input_tokens', 'output_tokens', 'cache_creation_tokens', 'cache_read_tokens', 'total_tokens', 'cost',
  'cache_hit_rate', 'last_used_at', 'ttft_p50', 'ttft_p75', 'ttft_p90', 'ttft_p95', 'ttft_p99', 'tpot_p50', 'tpot_p75', 'tpot_p90', 'tpot_p95', 'tpot_p99',
  'isl', 'prefill_isl', 'osl', 'member', 'team'
]
export const RANK_KEY_SORT_KEYS: readonly RankSortBy[] = ['key', 'group', 'key_status', 'key_created_at']
/** The names the old dashboard address used (sort_by=tokens|ttft); the server reads them too. */
export const RANK_SORT_ALIAS: Readonly<Record<string, RankSortBy>> = { tokens: 'total_tokens', ttft: 'ttft_p90', actual_cost: 'cost' }

/** The rows a CSV export reads at most, in one page (the server's MaxRankPageSize; the cards page by at most 100). */
export const RANK_EXPORT_ROWS = 5000

export interface RankingQuery {
  dim?: RankDim
  q?: string
  usage?: RankUsage
  sort_by?: RankSortBy
  sort_order?: RankOrder
  page?: number
  page_size?: number
}

export interface RankingMetrics {
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
}

export interface RankingTotals extends RankingMetrics {
  cost: number
}

export interface RankingItem extends RankingTotals {
  /** The row's place in the whole sorted result, from 1. */
  rank: number
  /**
   * false: an upstream user (or a key of one) no live member row owns (platform only). A removed member row
   * (`member_purged`) or a member of a deleted team (`team_deleted`) keeps its person and team; any other has
   * `member_id` 0 and upstream's address and name.
   */
  known: boolean
  member_id: number
  native_user_id: number
  gatex_user_id: number
  email: string
  display_name: string
  member_status: string
  member_purged: boolean
  team_id: number
  team_code: string
  team_name: string
  team_deleted: boolean
  // dim key
  key_id?: number
  key_name?: string
  masked_key?: string
  key_status?: string
  key_deleted?: boolean
  group_id?: number
  group_name?: string
  key_created_at?: string
  /** Cache reads over all input; null without input. */
  cache_hit_rate: number | null
  /** Upstream's last use (not limited to the window); a member's: the latest of their keys'. */
  last_used_at: string | null
  latency: UserLatency
  /** The requests that reported usage (a stream cut before its final chunk has none): what the three means below are over. */
  usage_requests: number
  /** Mean input tokens per request, cache hits and writes included (the provider distribution's ISL); null without one. */
  isl: number | null
  /** Mean prefill input per request: uncached input + cache writes, what the model processes before its first token. */
  prefill_isl: number | null
  /** Mean output tokens per request. */
  osl: number | null
}

export interface UsageRanking {
  dim: RankDim
  items: RankingItem[]
  /** The rows matching every filter (the pages). */
  total: number
  /** The rows matching the search, whatever the usage filter. */
  all: number
  /** Of `all`, the rows with usage. */
  active: number
  page: number
  page_size: number
  sort_by: RankSortBy
  sort_order: RankOrder
  /** The sums of every matching row, not only the page. */
  totals: RankingTotals
  /** Team only: the usage of soft-deleted member rows, which have no row. */
  unlisted: RankingTotals
}

const normalize = (r: UsageRanking): UsageRanking => ({ ...r, items: r.items ?? [] })

/** The platform ranking; `user_id` and `api_key_id` have no meaning here. */
export async function getPlatformRanking(p: DashboardWindow & Pick<DashboardFilter, 'model' | 'group_id'> & RankingQuery, signal?: AbortSignal): Promise<UsageRanking> {
  return normalize((await http.get<UsageRanking>('/gatex/admin/dashboard/ranking', { params: withZone(p), signal })).data)
}

/** A team's ranking (its subtree with `subtree`). */
export async function getTeamRanking(
  teamId: number,
  p: { start: string; end: string; timezone?: string; subtree?: boolean } & RankingQuery,
  signal?: AbortSignal
): Promise<UsageRanking> {
  const { subtree, ...rest } = p
  return normalize((await http.get<UsageRanking>(`/gatex/team/teams/${teamId}/usage/ranking`, { params: { ...rest, ...(subtree ? { subtree: 1 } : {}) }, signal })).data)
}
