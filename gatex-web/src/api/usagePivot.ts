/**
 * 用量透视 (docs/gatex/design/usage-pivot.md; backend usage/pivot.go): the usage of a window grouped by one of six
 * conformed dimensions (model, team, application, user, API key, group) and narrowed by any combination of the
 * others, each row with its place in the window before, its absolute deltas and its contribution to the change.
 * A drill-down is the same read with the clicked row moved into the filter and another dimension picked.
 * Two routes answer the same shape:
 *  - platform: GET /gatex/admin/dashboard/pivot (30 s cache);
 *  - team: GET /gatex/team/teams/:id/usage/pivot (`subtree`): the team admin's own teams, never an upstream admin.
 * The window is a calendar day, week (from Monday) or month of the server's zone holding `date`, or a custom
 * [start_time, end_time). An in-progress window is compared with the same elapsed stretch of the period before it
 * (`window.is_partial`, `window.effective_end`). Rows with usage in neither window are never listed; a row with
 * usage only in the previous one is `dropped`. A row's team is its user's CURRENT team.
 */
import { withZone } from '@/utils/serverZone'
import { http } from './http'

/** The six conformed dimensions, in the order a drill-down offers them. */
export type PivotDim = 'model' | 'team' | 'app' | 'user' | 'api_key' | 'group'
export type PivotPeriod = 'day' | 'week' | 'month' | 'custom'
export type PivotPresence = 'active' | 'all' | 'dropped'
export type PivotSortBy =
  | 'requests'
  | 'input_tokens'
  | 'output_tokens'
  | 'cache_creation_tokens'
  | 'cache_read_tokens'
  | 'total_tokens'
  | 'total_input_tokens'
  | 'cost'
  | 'delta_requests'
  | 'delta_tokens'
  | 'delta_cost'
  | 'context_reuse_rate'
  | 'avg_tokens_per_request'
  | 'cost_per_million_tokens'
export type PivotOrder = 'asc' | 'desc'

export const PIVOT_DIMS: readonly PivotDim[] = ['model', 'team', 'app', 'user', 'api_key', 'group']
export const PIVOT_SORT_KEYS: readonly PivotSortBy[] = [
  'requests',
  'input_tokens',
  'output_tokens',
  'cache_creation_tokens',
  'cache_read_tokens',
  'total_tokens',
  'total_input_tokens',
  'cost',
  'delta_requests',
  'delta_tokens',
  'delta_cost',
  'context_reuse_rate',
  'avg_tokens_per_request',
  'cost_per_million_tokens'
]
export const PIVOT_PRESENCES: readonly PivotPresence[] = ['active', 'all', 'dropped']
/** The longest keyword `q` the search takes (the server refuses a longer one). */
export const PIVOT_QUERY_MAX = 100
/** The rows a CSV export reads at most, in one page (the server's MaxRankPageSize; the table pages by at most 100). */
export const PIVOT_EXPORT_ROWS = 5000

/**
 * What narrows the usage rows; absent fields do not. `unassigned`: the users with no team (not with `team_id`).
 * `app_unnamed`: the keys with no application name (not with `app`). `no_group`: the calls with no group (not with
 * `group_id`).
 */
export interface PivotFilter {
  model?: string
  api_key_id?: number
  user_id?: number
  team_id?: number
  unassigned?: boolean
  group_id?: number
  no_group?: boolean
  app?: string
  app_unnamed?: boolean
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
  /** Which rows to list: the ones with usage now (default), all, or only the ones that dropped to zero. */
  presence?: PivotPresence
  /** A keyword matched (case insensitive) against the listed dimension's label; the totals do not move. */
  q?: string
  sort_by?: PivotSortBy
  sort_order?: PivotOrder
  page?: number
  page_size?: number
}

/** The window asked for and the one compared with it; `*_effective_end` is the same-elapsed cut for a partial one. */
export interface PivotWindow {
  period: PivotPeriod
  start: string
  end: string
  prev_start: string
  prev_end: string
  effective_end: string
  prev_effective_end: string
  /** The window is still running: it is compared with the same elapsed stretch of the period before. */
  is_partial: boolean
  /** The whole days the window has begun. */
  elapsed_days: number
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
  /** The row's place in the whole sorted result of the rows with usage now, from 1; 0 for a dropped row. */
  rank: number
  /** The model or application name, or the key, user, team or group id as text (`0`: none): what a drill-down filters by. */
  key: string
  id: number
  /**
   * model: the model; team: the team's name ('' for no team); app: the application name ('' for unnamed);
   * user: display name, else e-mail; api_key: the key's name; group: the group's name ('' for no group).
   */
  name: string
  /** api_key: the masked key; user: the e-mail; team: the team's code; app: ''; group: ''. */
  detail: string
  /** The key, the member row, the team or the group is deleted. */
  deleted: boolean
  owner_user_id?: number
  owner_email?: string
  team_id?: number
  team_name?: string
  /** The GateX member id of the row's user (the API key's owner in the key dimension): the team call list's `member`. */
  member_id?: number
  /** The API key's application name (the key dimension's own extra; '' when unnamed). */
  app_name?: string
  /** input + cache creation + cache read: the column the dashboard's usage ranking shows as the input. */
  total_input_tokens: number
  token_share: number
  request_share: number
  cost_share: number
  /** cache read / total input; null when there was no input. */
  context_reuse_rate: number | null
  /** total tokens / requests; null without a request. */
  avg_tokens_per_request: number | null
  /** cost / total tokens * 1e6; null without a token. */
  cost_per_million_tokens: number | null
  delta_requests: number
  delta_tokens: number
  delta_cost: number
  /** (now - before) / (the slice's now - the slice's before); null when the slice's change is 0. */
  token_contribution: number | null
  cost_contribution: number | null
  /** The row had usage in the previous window and none now. */
  dropped: boolean
  /** The row in the window before; `rank` null when it had no usage there. */
  prev: { rank: number | null; requests: number; total_tokens: number; cost: number }
}

export interface UsagePivot {
  dim: PivotDim
  window: PivotWindow
  items: PivotItem[]
  total: number
  page: number
  page_size: number
  sort_by: PivotSortBy
  sort_order: PivotOrder
  /** Every row of the slice that matches the filter, whatever `presence` and `q` show. */
  totals: PivotTotals
  prev_totals: PivotTotals
  /** The rows that had usage in the previous window and none now, whatever `presence` shows. */
  dropped_count: number
  dropped_prev_totals: PivotTotals
  /** The display labels of the numeric filters in force, as the server has them now (never another team's). */
  filter_labels: Record<string, string>
}

const normalize = (r: UsagePivot): UsagePivot => ({
  ...r,
  items: r.items ?? [],
  filter_labels: r.filter_labels ?? {},
  totals: r.totals ?? EMPTY_TOTALS,
  prev_totals: r.prev_totals ?? EMPTY_TOTALS,
  dropped_prev_totals: r.dropped_prev_totals ?? EMPTY_TOTALS
})

export const EMPTY_TOTALS: PivotTotals = {
  requests: 0,
  input_tokens: 0,
  output_tokens: 0,
  cache_creation_tokens: 0,
  cache_read_tokens: 0,
  total_tokens: 0,
  cost: 0
}

/** The query as the server reads it: no empty filter, `unassigned=1`, a custom window without `period`. */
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
