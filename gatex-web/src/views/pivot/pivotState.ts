import type { PivotDim, PivotFilter, PivotOrder, PivotPeriod, PivotSortBy } from '@/api/usagePivot'
import { PIVOT_DIMS, PIVOT_SORT_KEYS } from '@/api/usagePivot'

/**
 * The state of 用量透视 as it lives in the address, so a drill-down can be reloaded and shared:
 *   scope=all|team  team=<id>  subtree=1  period=day|week|month  date=YYYY-MM-DD  dim=<dim>
 *   path=<dim>:<key>:<label>|...  sort=<column>  order=asc|desc  page=<n>
 * Each step of `path` is a row that was clicked: its dimension, the key that filters by it and the label it showed.
 */

export type PivotScope = 'all' | 'team'
export type CalendarPeriod = Exclude<PivotPeriod, 'custom'>

export interface PivotStep {
  dim: PivotDim
  key: string
  label: string
}

export interface PivotState {
  scope: PivotScope
  team: number
  subtree: boolean
  period: CalendarPeriod
  date: string
  dim: PivotDim
  path: PivotStep[]
  sort: PivotSortBy
  order: PivotOrder
  page: number
}

type Query = Record<string, unknown>
const first = (v: unknown): string => String(Array.isArray(v) ? (v[0] ?? '') : (v ?? '')).trim()
const DATE = /^\d{4}-\d{2}-\d{2}$/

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
    if (dim !== 'model' && !/^\d+$/.test(key)) continue
    out.push({ dim: dim as PivotDim, key, label: label ?? '' })
  }
  return out
}

export const pathText = (path: PivotStep[]): string => path.map((s) => [s.dim, s.key, s.label].map(encodeURIComponent).join(':')).join('|')

/** The dimensions not yet drilled through, in the order a drill-down offers them. */
export const remainingDims = (path: PivotStep[]): PivotDim[] => PIVOT_DIMS.filter((d) => !path.some((s) => s.dim === d))

/** The state of an address; what is absent or invalid takes its default. */
export function readState(q: Query, opts: { platform: boolean; ownTeam: number; today: string }): PivotState {
  const scope: PivotScope = opts.platform && first(q.scope) !== 'team' ? 'all' : 'team'
  const team = Number(first(q.team)) || opts.ownTeam
  const period = (['day', 'week', 'month'].includes(first(q.period)) ? first(q.period) : 'week') as CalendarPeriod
  const date = DATE.test(first(q.date)) ? first(q.date) : opts.today
  const path = parsePath(first(q.path))
  const left = remainingDims(path)
  const asked = first(q.dim) as PivotDim
  const dim = left.includes(asked) ? asked : (left[0] ?? 'model')
  const sort = (PIVOT_SORT_KEYS.includes(first(q.sort) as PivotSortBy) ? first(q.sort) : 'total_tokens') as PivotSortBy
  const order: PivotOrder = first(q.order) === 'asc' ? 'asc' : 'desc'
  const page = Math.max(1, Math.floor(Number(first(q.page))) || 1)
  return { scope, team, subtree: ['1', 'true'].includes(first(q.subtree)), period, date, dim, path, sort, order, page }
}

/** The address of a state; defaults are left out. */
export function writeState(s: PivotState): Record<string, string> {
  const q: Record<string, string> = { period: s.period, date: s.date, dim: s.dim }
  if (s.scope === 'team') {
    q.scope = 'team'
    if (s.team) q.team = String(s.team)
    if (s.subtree) q.subtree = '1'
  }
  if (s.path.length) q.path = pathText(s.path)
  if (s.sort !== 'total_tokens') q.sort = s.sort
  if (s.order !== 'desc') q.order = s.order
  if (s.page > 1) q.page = String(s.page)
  return q
}

/** The filter of a drill-down path: each step narrows by its own dimension; team 0 is the users without a team. */
export function pathFilter(path: PivotStep[]): PivotFilter {
  const f: PivotFilter = {}
  for (const s of path) {
    if (s.dim === 'model') f.model = s.key
    else if (s.dim === 'api_key') f.api_key_id = Number(s.key)
    else if (s.dim === 'user') f.user_id = Number(s.key)
    else if (s.key === '0') f.unassigned = true
    else f.team_id = Number(s.key)
  }
  return f
}

/** The calendar date `n` periods from `date` (a month keeps its day where it can, else the month's last). */
export function shiftDate(date: string, period: CalendarPeriod, n: number): string {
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

/** The percent change from `prev` to `now`, one decimal; null without a previous figure. */
export function percentChange(now: number, prev: number): number | null {
  if (!(prev > 0)) return null
  return Math.round(((now - prev) / prev) * 1000) / 10
}
