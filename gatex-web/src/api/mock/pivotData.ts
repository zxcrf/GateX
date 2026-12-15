/**
 * 用量透视 of the mock (backend usage/pivot.go, httpapi/handlers_pivot.go): the window (a calendar day, week from
 * Monday or month of the request's zone, or a custom range, and the one before it), the checks, the grouping, the
 * filters, the order (ties by total tokens desc, requests desc, key asc), the previous rank, the page and the totals,
 * over the request rows the caller passes (dashboardData.ts for the platform, teamData.ts for a team).
 */
import { isZone, parseWall, wallOf, wallToMs, dayText } from '@/utils/zoned'
import type { PivotDim, PivotItem, PivotPeriod, PivotSortBy, PivotTotals, UsagePivot } from '../usagePivot'
import { PIVOT_EXPORT_ROWS, PIVOT_SORT_KEYS } from '../usagePivot'
import type { Row } from './dashboardData'

type Params = Record<string, string | number | undefined>
type Fail = (status: number, reason: string, message: string) => never

const INVALID = 'invalid pivot query: check dim, period, sort_by, sort_order, page, page_size, team_id and unassigned'

/** Who a row's user, key and team are. */
export interface PivotDirectory {
  user: (native: number) => { name: string; email: string; deleted: boolean; team_id: number; team_name: string } | undefined
  key: (id: number) => { name: string; masked: string; deleted: boolean; user: number } | undefined
  team: (id: number) => { name: string; code: string; deleted: boolean } | undefined
}

export interface MockPivotWindow {
  period: PivotPeriod
  start: number
  end: number
  prevStart: number
  prevEnd: number
}

/** The window of a request (usage.PeriodWindow / CustomWindow); `wall` reads an instant as the dashboard does. */
export function pivotWindow(p: Params, fail: Fail, wall: (raw: string, zone: string) => number | null): MockPivotWindow & { zone: string } {
  const tz = String(p.timezone ?? '')
  if (tz && !isZone(tz)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid timezone')
  const zone = tz || 'UTC'
  const period = String(p.period ?? '').trim()
  if (period === '' || period === 'custom') {
    const rs = String(p.start_time ?? '').trim()
    const re = String(p.end_time ?? '').trim()
    if (!rs || !re) fail(400, 'GATEX_INVALID_REQUEST', 'start_time and end_time are required')
    const start = wall(rs, zone)
    if (start === null) fail(400, 'GATEX_INVALID_REQUEST', 'invalid start_time')
    const end = wall(re, zone)
    if (end === null) fail(400, 'GATEX_INVALID_REQUEST', 'invalid end_time')
    if (end <= start) fail(400, 'GATEX_INVALID_RANGE', 'end must be after start')
    if (end - start > 93 * 86400000) fail(400, 'GATEX_RANGE_TOO_LARGE', 'the time range exceeds 93 days')
    return { period: 'custom', start, end, prevStart: start - (end - start), prevEnd: start, zone }
  }
  if (period !== 'day' && period !== 'week' && period !== 'month') fail(400, 'GATEX_INVALID_REQUEST', 'invalid period')
  const raw = String(p.date ?? '').trim()
  if (raw && (!/^\d{4}-\d{2}-\d{2}$/.test(raw) || parseWall(raw, zone) === null || dayText(parseWall(raw, zone)!, zone) !== raw)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid date')
  const a = wallOf(raw ? parseWall(raw, zone)! : Date.now(), zone)
  const at = (y: number, mo: number, d: number) => wallToMs(y, mo, d, 0, 0, zone)
  let start: number, end: number, prevStart: number
  if (period === 'day') {
    start = at(a.y, a.mo, a.d)
    end = at(a.y, a.mo, a.d + 1)
    prevStart = at(a.y, a.mo, a.d - 1)
  } else if (period === 'week') {
    const back = (new Date(Date.UTC(a.y, a.mo - 1, a.d)).getUTCDay() + 6) % 7
    start = at(a.y, a.mo, a.d - back)
    end = at(a.y, a.mo, a.d - back + 7)
    prevStart = at(a.y, a.mo, a.d - back - 7)
  } else {
    start = at(a.y, a.mo, 1)
    end = at(a.y, a.mo + 1, 1)
    prevStart = at(a.y, a.mo - 1, 1)
  }
  return { period: period as PivotPeriod, start, end, prevStart, prevEnd: start, zone }
}

export interface MockPivotQuery {
  dim: PivotDim
  sortBy: PivotSortBy
  order: 'asc' | 'desc'
  page: number
  pageSize: number
  model: string
  apiKeyId: number
  userId: number
  teamId: number
  unassigned: boolean
}

/** The query of a request, checked like the server (400 GATEX_INVALID_REQUEST). */
export function pivotQuery(p: Params, fail: Fail): MockPivotQuery {
  const s = (k: string) => String(p[k] ?? '').trim()
  const num = (k: string, dflt: number): number => {
    const v = s(k)
    if (v === '') return dflt
    if (!/^\d+$/.test(v) || Number(v) < 1) fail(400, 'GATEX_INVALID_REQUEST', `invalid ${k}`)
    return Number(v)
  }
  const flag = s('unassigned').toLowerCase()
  if (!['', '0', 'false', '1', 'true'].includes(flag)) fail(400, 'GATEX_INVALID_REQUEST', 'invalid unassigned')
  const model = s('model')
  if (model.length > 200) fail(400, 'GATEX_INVALID_REQUEST', 'invalid model')
  const qy: MockPivotQuery = {
    dim: (s('dim') || 'model') as PivotDim,
    sortBy: (s('sort_by') || 'total_tokens') as PivotSortBy,
    order: (s('sort_order').toLowerCase() || 'desc') as 'asc' | 'desc',
    page: num('page', 1),
    pageSize: Math.min(num('page_size', 20), PIVOT_EXPORT_ROWS),
    model,
    apiKeyId: num('api_key_id', 0),
    userId: num('user_id', 0),
    teamId: num('team_id', 0),
    unassigned: flag === '1' || flag === 'true'
  }
  if (!['model', 'api_key', 'user', 'team'].includes(qy.dim) || !PIVOT_SORT_KEYS.includes(qy.sortBy) || (qy.order !== 'asc' && qy.order !== 'desc') || (qy.unassigned && qy.teamId > 0)) {
    fail(400, 'GATEX_INVALID_REQUEST', INVALID)
  }
  return qy
}

const zero = (): PivotTotals => ({ requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 })
const round6 = (v: number): number => Math.round(v * 1e6) / 1e6
function add(t: PivotTotals, r: Row): PivotTotals {
  t.requests++
  t.input_tokens += r.input
  t.output_tokens += r.output
  t.cache_creation_tokens += r.cacheCreation
  t.cache_read_tokens += r.cacheRead
  t.total_tokens += r.input + r.output + r.cacheCreation + r.cacheRead
  // upstream's success filter: only a positive actual cost counts
  if (r.actual > 0) t.cost = round6(t.cost + r.actual)
  return t
}

/** The pivot of the rows of the window (`cur`) and of the window before (`prev`), already in scope. */
export function pivotAnswer(cur: Row[], prev: Row[], qy: MockPivotQuery, dir: PivotDirectory, w: MockPivotWindow): UsagePivot {
  const teamOf = (native: number): number => dir.user(native)?.team_id ?? 0
  const keep = (r: Row): boolean =>
    (!qy.model || r.model === qy.model) &&
    (!qy.apiKeyId || r.key === qy.apiKeyId) &&
    (!qy.userId || r.user === qy.userId) &&
    (!qy.teamId || teamOf(r.user) === qy.teamId) &&
    (!qy.unassigned || teamOf(r.user) === 0)
  const keyOf = (r: Row): string => (qy.dim === 'model' ? r.model : String(qy.dim === 'api_key' ? r.key : qy.dim === 'user' ? r.user : teamOf(r.user)))
  const group = (list: Row[]): Map<string, PivotTotals> => {
    const m = new Map<string, PivotTotals>()
    for (const r of list.filter(keep)) m.set(keyOf(r), add(m.get(keyOf(r)) ?? zero(), r))
    return m
  }
  const dir1 = qy.order === 'asc' ? 1 : -1
  const sorted = (m: Map<string, PivotTotals>) =>
    [...m.entries()].sort(([ka, a], [kb, b]) => {
      const x = a[qy.sortBy]
      const y = b[qy.sortBy]
      if (x !== y) return (x < y ? -1 : 1) * dir1
      return b.total_tokens - a.total_tokens || b.requests - a.requests || (qy.dim === 'model' ? ka.localeCompare(kb) : Number(ka) - Number(kb))
    })
  const now = sorted(group(cur))
  const before = sorted(group(prev))
  const prevRank = new Map(before.map(([k], i) => [k, i + 1]))
  const prevOf = new Map(before)
  const totals = now.reduce((t, [, v]) => sumInto(t, v), zero())
  const prevTotals = before.reduce((t, [, v]) => sumInto(t, v), zero())
  const from = (qy.page - 1) * qy.pageSize
  const items: PivotItem[] = now.slice(from, from + qy.pageSize).map(([k, v], i) => {
    const p = prevOf.get(k)
    const id = qy.dim === 'model' ? 0 : Number(k)
    const base: PivotItem = {
      ...v,
      rank: from + i + 1,
      key: k,
      id,
      name: qy.dim === 'model' ? k : '',
      detail: '',
      deleted: false,
      token_share: totals.total_tokens > 0 ? v.total_tokens / totals.total_tokens : 0,
      cost_share: totals.cost > 0 ? v.cost / totals.cost : 0,
      prev: { rank: prevRank.get(k) ?? null, requests: p?.requests ?? 0, total_tokens: p?.total_tokens ?? 0, cost: p?.cost ?? 0 }
    }
    if (qy.dim === 'team') {
      const tm = dir.team(id)
      Object.assign(base, { name: tm?.name ?? '', detail: tm?.code ?? '', deleted: !!tm?.deleted })
    } else if (qy.dim === 'user') {
      const u = dir.user(id)
      Object.assign(base, { name: u?.name ?? '', detail: u?.email ?? '', deleted: !!u?.deleted, team_id: u?.team_id ?? 0, team_name: u?.team_name ?? '' })
    } else if (qy.dim === 'api_key') {
      const kk = dir.key(id)
      const owner = kk ? dir.user(kk.user) : undefined
      Object.assign(base, {
        name: kk?.name ?? '',
        detail: kk?.deleted ? '' : (kk?.masked ?? ''),
        deleted: !!kk?.deleted,
        owner_user_id: kk?.user ?? 0,
        owner_email: owner?.email ?? '',
        team_id: owner?.team_id ?? 0,
        team_name: owner?.team_name ?? ''
      })
    }
    return base
  })
  return {
    dim: qy.dim,
    window: { period: w.period, start: new Date(w.start).toISOString(), end: new Date(w.end).toISOString(), prev_start: new Date(w.prevStart).toISOString(), prev_end: new Date(w.prevEnd).toISOString() },
    items,
    total: now.length,
    page: qy.page,
    page_size: qy.pageSize,
    sort_by: qy.sortBy,
    sort_order: qy.order,
    totals,
    prev_totals: prevTotals
  }
}

function sumInto(t: PivotTotals, v: PivotTotals): PivotTotals {
  for (const k of Object.keys(t) as Array<keyof PivotTotals>) t[k] = k === 'cost' ? round6(t[k] + v[k]) : t[k] + v[k]
  return t
}
