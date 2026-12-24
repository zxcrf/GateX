import type { PivotDim, PivotFilter, PivotOrder, PivotPeriod, PivotPresence, PivotQuery, PivotSortBy } from '@/api/usagePivot'
import { PIVOT_DIMS, PIVOT_QUERY_MAX, PIVOT_SORT_KEYS } from '@/api/usagePivot'

/**
 * The state of 用量透视 as it lives in the address, so a view can be reloaded and shared. It is a set of independent
 * facets, not a path: every dimension can be narrowed on its own, the listing dimension included, and a drill-down is
 * only one way of filling them in.
 *   scope=all|team  team=<id>  subtree=1  period=day|week|month|custom  date=YYYY-MM-DD
 *   start=YYYY-MM-DD  end=YYYY-MM-DD  dim=<dim>  presence=all|dropped  q=<keyword>
 *   sort=<column>  order=asc|desc  page=<n>
 *   model=<name>  team_id=<id>|unassigned=1  app=<name>|app_unnamed=1
 *   user_id=<id>  api_key_id=<id>  group_id=<id>|no_group=1
 * A facet key is what the server filters by: a model or application name as it is, or an id as text; `0` is the
 * none bucket of team, app and group. Labels are never in the address (the server's `filter_labels` names them).
 * The values go through the router's query, which encodes them (a model name may hold `: | %` or any script).
 */

export type PivotScope = 'all' | 'team'
/** A calendar period: what the day/week/month switch picks. */
export type CalendarPeriod = Exclude<PivotPeriod, 'custom'>
/** The narrowing in force: a dimension, and the key it filters by (`0`: the none bucket). */
export type PivotFacets = Partial<Record<PivotDim, string>>

export interface PivotState {
  scope: PivotScope
  team: number
  subtree: boolean
  period: PivotPeriod
  /** `YYYY-MM-DD` of a calendar period. */
  date: string
  /** The first day of a custom window (inclusive). */
  start: string
  /** The last day of a custom window (inclusive). */
  end: string
  filters: PivotFacets
  dim: PivotDim
  presence: PivotPresence
  q: string
  sort: PivotSortBy
  order: PivotOrder
  page: number
}

/** The query parameter the server reads a facet by. */
export const FACET_PARAM: Record<PivotDim, string> = { model: 'model', team: 'team_id', app: 'app', user: 'user_id', api_key: 'api_key_id', group: 'group_id' }
/** The flag that stands for a facet's none bucket (`key === '0'`), where the dimension has one. */
export const NONE_PARAM: Partial<Record<PivotDim, string>> = { team: 'unassigned', app: 'app_unnamed', group: 'no_group' }
/** The custom window may span this many days, both ends included (the server's MaxRange is [start, end) of 93 days). */
export const CUSTOM_RANGE_MAX_DAYS = 93

type Query = Record<string, unknown>
const first = (v: unknown): string => String(Array.isArray(v) ? (v[0] ?? '') : (v ?? '')).trim()
const DATE = /^\d{4}-\d{2}-\d{2}$/
const ID = /^\d+$/

/** A legacy `path` step: the row that was clicked, before the facets replaced the path. */
export interface PivotStep {
  dim: PivotDim
  key: string
  label: string
}

export function parsePath(raw: string): PivotStep[] {
  if (!raw) return []
  const out: PivotStep[] = []
  for (const seg of raw.split('|')) {
    const [dim, key, label] = seg.split(':').map((x) => {
      try {
        return decodeURIComponent(x ?? '')
      } catch {
        return ''
      }
    })
    if (!PIVOT_DIMS.includes(dim as PivotDim) || key === '' || out.some((s) => s.dim === dim)) continue
    if (!ID.test(key) && dim !== 'model' && dim !== 'app') continue
    out.push({ dim: dim as PivotDim, key, label: label ?? '' })
  }
  return out
}

export const pathText = (path: PivotStep[]): string => path.map((s) => [s.dim, s.key, s.label].map(encodeURIComponent).join(':')).join('|')

/** The filter of a drill-down path: each step narrows by its own dimension; key 0 is the dimension's none bucket. */
export function pathFilter(path: PivotStep[]): PivotFilter {
  return facetFilter(Object.fromEntries(path.map((s) => [s.dim, s.key])))
}

/** The dimensions with no facet yet, in the order a drill-down offers them. */
export const remainingDims = (filters: PivotFacets): PivotDim[] => PIVOT_DIMS.filter((d) => filters[d] === undefined)

/** Whether a dimension has a none bucket (team 0, an unnamed application, no group). */
export const hasNoneBucket = (dim: PivotDim): boolean => NONE_PARAM[dim] !== undefined

/** The facets a state's URL carries, whichever way they were spelled. */
function readFacets(q: Query, truthy: (s: string) => boolean): PivotFacets {
  const out: PivotFacets = {}
  for (const dim of PIVOT_DIMS) {
    const none = NONE_PARAM[dim]
    if (none && truthy(first(q[none]))) {
      out[dim] = '0'
      continue
    }
    const raw = first(q[FACET_PARAM[dim]])
    if (raw === '') continue
    if (dim === 'model' || dim === 'app') {
      out[dim] = raw
      continue
    }
    if (!ID.test(raw)) continue
    const n = Number(raw)
    if (n > 0) out[dim] = String(n)
    else if (n === 0 && hasNoneBucket(dim)) out[dim] = '0'
  }
  return out
}
const truthy = (s: string): boolean => s === '1' || s === 'true'

/** The state of an address; what is absent or invalid takes its default. A legacy `path` is read as facets. */
export function readState(q: Query, opts: { platform: boolean; ownTeam: number; today: string }): PivotState {
  const scope: PivotScope = opts.platform && first(q.scope) !== 'team' ? 'all' : 'team'
  const team = Number(first(q.team)) || opts.ownTeam
  const period = (['day', 'week', 'month', 'custom'].includes(first(q.period)) ? first(q.period) : 'week') as PivotPeriod
  const date = DATE.test(first(q.date)) ? first(q.date) : opts.today
  const start = DATE.test(first(q.start)) ? first(q.start) : addDays(date, -6)
  const end = DATE.test(first(q.end)) ? first(q.end) : date
  const filters: PivotFacets = { ...pathFacets(first(q.path)), ...readFacets(q, truthy) }
  const left = remainingDims(filters)
  const asked = first(q.dim) as PivotDim
  const dim = left.includes(asked) ? asked : (left[0] ?? (PIVOT_DIMS.includes(asked) ? asked : 'model'))
  const presence = (['active', 'all', 'dropped'].includes(first(q.presence)) ? first(q.presence) : 'active') as PivotPresence
  const sort = (PIVOT_SORT_KEYS.includes(first(q.sort) as PivotSortBy) ? first(q.sort) : 'total_tokens') as PivotSortBy
  const order: PivotOrder = first(q.order) === 'asc' ? 'asc' : 'desc'
  const page = Math.max(1, Math.floor(Number(first(q.page))) || 1)
  return { scope, team, subtree: truthy(first(q.subtree)), period, date, start, end, filters, dim, presence, q: first(q.q).slice(0, PIVOT_QUERY_MAX), sort, order, page }
}

/** A legacy `path` as facets: the labels it carried are dropped (they are never written back). */
function pathFacets(raw: string): PivotFacets {
  const out: PivotFacets = {}
  for (const step of parsePath(raw)) out[step.dim] = step.key
  return out
}

/** The address of a state; defaults are left out, and the facets use the server's parameter names. */
export function writeState(s: PivotState): Record<string, string> {
  const q: Record<string, string> = { period: s.period, date: s.date, dim: s.dim }
  if (s.period === 'custom') {
    q.start = s.start
    q.end = s.end
  }
  if (s.scope === 'team') {
    q.scope = 'team'
    if (s.team) q.team = String(s.team)
    if (s.subtree) q.subtree = '1'
  }
  if (s.presence !== 'active') q.presence = s.presence
  if (s.q.trim()) q.q = s.q.trim()
  for (const dim of PIVOT_DIMS) {
    const key = s.filters[dim]
    if (key === undefined) continue
    const none = NONE_PARAM[dim]
    if (key === '0' && none) q[none] = '1'
    else q[FACET_PARAM[dim]] = key
  }
  if (s.sort !== 'total_tokens') q.sort = s.sort
  if (s.order !== 'desc') q.order = s.order
  if (s.page > 1) q.page = String(s.page)
  return q
}

/** The facets as the server reads them; `0` on team, app and group is their none bucket. */
export function facetFilter(f: PivotFacets): PivotFilter {
  const out: PivotFilter = {}
  for (const dim of PIVOT_DIMS) {
    const key = f[dim]
    if (key === undefined) continue
    if (dim === 'model' || dim === 'app') {
      if (key === '0' && dim === 'app') out.app_unnamed = true
      else if (dim === 'model') out.model = key
      else out.app = key
      continue
    }
    const n = Number(key)
    if (dim === 'team') {
      if (n === 0) out.unassigned = true
      else out.team_id = n
    } else if (dim === 'user') out.user_id = n
    else if (dim === 'api_key') out.api_key_id = n
    else if (n === 0) out.no_group = true
    else out.group_id = n
  }
  return out
}

/** The read of a state: its facets, its window and its order. A custom window is [start, end + 1 day). */
export function queryOf(s: PivotState, page: number, pageSize: number): PivotQuery {
  const q: PivotQuery = { period: s.period, dim: s.dim, sort_by: s.sort, sort_order: s.order, page, page_size: pageSize, ...facetFilter(s.filters) }
  if (s.period === 'custom') {
    q.start_time = s.start
    q.end_time = addDays(s.end, 1)
  } else {
    q.date = s.date
  }
  if (s.presence !== 'active') q.presence = s.presence
  if (s.q.trim()) q.q = s.q.trim()
  return q
}

const pad = (n: number): string => String(n).padStart(2, '0')
const toMs = (date: string): number => {
  const [y, m, d] = date.split('-').map(Number)
  return Date.UTC(y, m - 1, d)
}
const fromMs = (ms: number): string => {
  const t = new Date(ms)
  return `${t.getUTCFullYear()}-${pad(t.getUTCMonth() + 1)}-${pad(t.getUTCDate())}`
}

/** `date` moved by `n` days on the calendar. */
export const addDays = (date: string, n: number): string => fromMs(toMs(date) + n * 86400000)

/** How many days [start, end] holds, both ends included; negative when the range is inverted. */
export const rangeDays = (start: string, end: string): number => Math.round((toMs(end) - toMs(start)) / 86400000) + 1

/**
 * The date `n` periods from `date` (a month keeps its day where it can, else the month's last). A custom period shifts
 * by the length of its own window, so the caller hands in its last day.
 */
export function shiftDate(date: string, period: PivotPeriod, n: number, end?: string): string {
  if (period === 'custom') {
    const span = end && DATE.test(end) && end >= date ? rangeDays(date, end) : 1
    return addDays(date, n * span)
  }
  const [y, m, d] = date.split('-').map(Number)
  let t: Date
  if (period === 'month') {
    const last = new Date(Date.UTC(y, m - 1 + n + 1, 0)).getUTCDate()
    t = new Date(Date.UTC(y, m - 1 + n, Math.min(d, last)))
  } else {
    t = new Date(Date.UTC(y, m - 1, d + n * (period === 'week' ? 7 : 1)))
  }
  return t.toISOString().slice(0, 10)
}

/** Why a custom window cannot be read, as an i18n key; null when it can. */
export function customRangeProblem(r: { start: string; end: string; today: string }): string | null {
  if (!DATE.test(r.start) || !DATE.test(r.end)) return 'pivot.custom.invalid'
  if (r.start > r.end) return 'pivot.custom.inverted'
  if (rangeDays(r.start, r.end) > CUSTOM_RANGE_MAX_DAYS) return 'pivot.custom.tooLong'
  if (r.start > r.today) return 'pivot.custom.future'
  return null
}

/** The percent change from `prev` to `now`, one decimal; null without a previous figure. */
export function percentChange(now: number, prev: number): number | null {
  if (!(prev > 0)) return null
  return Math.round(((now - prev) / prev) * 1000) / 10
}

/** The metric family a sort column belongs to: what the share bar and the change column follow. */
export type PivotFamily = 'requests' | 'cost' | 'tokens'

export const sortFamily = (sort: PivotSortBy): PivotFamily =>
  sort === 'requests' || sort === 'delta_requests'
    ? 'requests'
    : sort === 'cost' || sort === 'delta_cost' || sort === 'cost_per_million_tokens'
      ? 'cost'
      : 'tokens'

/** The change column of a family. */
export const familyDelta = (family: PivotFamily): PivotSortBy => (family === 'requests' ? 'delta_requests' : family === 'cost' ? 'delta_cost' : 'delta_tokens')

/** Whether a sort column is a change one. */
export const isDeltaSort = (sort: PivotSortBy): boolean => sort.startsWith('delta_')

/**
 * Sorting by a change column while only rows with usage now are listed would hide the rows that dropped to zero: the
 * presence moves to `all` for it. Sorting by any other column leaves the presence alone.
 */
export const presenceForSort = (sort: PivotSortBy, presence: PivotPresence): PivotPresence => (isDeltaSort(sort) && presence === 'active' ? 'all' : presence)

/** The sort columns a window with nothing billed cannot order by: they fall back to the tokens. */
export const COST_SORTS: readonly PivotSortBy[] = ['cost', 'delta_cost', 'cost_per_million_tokens']

/** The sort column to read with: a window with no billing has no cost column to order by. */
export const fallbackSort = (sort: PivotSortBy, zeroCost: boolean): PivotSortBy => (zeroCost && COST_SORTS.includes(sort) ? 'total_tokens' : sort)

/** Whether a window billed nothing in either half: the cost card and the cost columns are then hidden. */
export const zeroCostWindow = (cost: number, prevCost: number): boolean => cost === 0 && prevCost === 0
