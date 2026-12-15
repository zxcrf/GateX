/**
 * 用量透视 (docs/gatex/design/usage-pivot.md; backend usage/pivot.go): the usage of a window grouped by one dimension
 * (model, API key, user or team) and narrowed by any combination of the others, each row with its place in the window
 * before. A drill-down is the same read with the clicked row moved into the filter and another dimension picked.
 * Two routes answer the same shape:
 *  - platform: GET /gatex/admin/dashboard/pivot (30 s cache);
 *  - team: GET /gatex/team/teams/:id/usage/pivot (`subtree`): the team admin's own teams, never an upstream admin.
 * The window is a calendar day, week (from Monday) or month of the server's zone holding `date`, or a custom
 * [start_time, end_time). Only rows with usage are listed. A row's team is its user's CURRENT team.
 */
import { withZone } from '@/utils/serverZone'
import { http } from './http'

export type PivotDim = 'model' | 'api_key' | 'user' | 'team'
export type PivotPeriod = 'day' | 'week' | 'month' | 'custom'
export type PivotSortBy = 'requests' | 'input_tokens' | 'output_tokens' | 'cache_creation_tokens' | 'cache_read_tokens' | 'total_tokens' | 'cost'
export type PivotOrder = 'asc' | 'desc'

export const PIVOT_DIMS: readonly PivotDim[] = ['model', 'team', 'user', 'api_key']
export const PIVOT_SORT_KEYS: readonly PivotSortBy[] = ['requests', 'input_tokens', 'output_tokens', 'cache_creation_tokens', 'cache_read_tokens', 'total_tokens', 'cost']
/** The rows a CSV export reads at most, in one page (the server's MaxRankPageSize; the table pages by at most 100). */
export const PIVOT_EXPORT_ROWS = 5000

/** What narrows the usage rows; absent fields do not. `unassigned`: the users with no team (not with `team_id`). */
export interface PivotFilter {
  model?: string
  api_key_id?: number
  user_id?: number
  team_id?: number
  unassigned?: boolean
  group_id?: number
}

export interface PivotWindowQuery {
  period: PivotPeriod
  /** `YYYY-MM-DD` of the server's zone (a calendar period; today when absent). */
  date?: string
  /** A custom window. */
  start_time?: string
  end_time?: string
}

export interface PivotQuery extends PivotWindowQuery, PivotFilter {
  dim?: PivotDim
  sort_by?: PivotSortBy
  sort_order?: PivotOrder
  page?: number
  page_size?: number
}

export interface PivotTotals {
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number
}

export interface PivotItem extends PivotTotals {
  /** The row's place in the whole sorted result, from 1. */
  rank: number
  /** The model name, or the key, user or team id as text (`0`: no team): what a drill-down filters by. */
  key: string
  id: number
  /** model: the model; api_key: the key's name; user: display name, else e-mail; team: the team's name ('' for no team). */
  name: string
  /** api_key: the masked key; user: the e-mail; team: the team's code. */
  detail: string
  /** The key, the member row or the team is deleted. */
  deleted: boolean
  owner_user_id?: number
  owner_email?: string
  team_id?: number
  team_name?: string
  token_share: number
  cost_share: number
  /** The row in the window before; `rank` null when it had no usage there. */
  prev: { rank: number | null; requests: number; total_tokens: number; cost: number }
}

export interface UsagePivot {
  dim: PivotDim
  window: { period: PivotPeriod; start: string; end: string; prev_start: string; prev_end: string }
  items: PivotItem[]
  total: number
  page: number
  page_size: number
  sort_by: PivotSortBy
  sort_order: PivotOrder
  totals: PivotTotals
  prev_totals: PivotTotals
}

const normalize = (r: UsagePivot): UsagePivot => ({ ...r, items: r.items ?? [] })

/** The query as the server reads it: no empty filter, `unassigned=1`. */
function params(p: PivotQuery): Record<string, string | number> {
  const out: Record<string, string | number> = {}
  for (const [k, v] of Object.entries(p)) {
    if (v === undefined || v === null || v === '' || v === false || v === 0) continue
    out[k] = v === true ? 1 : (v as string | number)
  }
  if (p.period === 'custom') delete out.period
  return out
}

export async function getPlatformPivot(p: PivotQuery, signal?: AbortSignal): Promise<UsagePivot> {
  return normalize((await http.get<UsagePivot>('/gatex/admin/dashboard/pivot', { params: withZone(params(p)), signal })).data)
}

export async function getTeamPivot(teamId: number, p: PivotQuery & { subtree?: boolean }, signal?: AbortSignal): Promise<UsagePivot> {
  return normalize((await http.get<UsagePivot>(`/gatex/team/teams/${teamId}/usage/pivot`, { params: withZone(params(p)), signal })).data)
}
