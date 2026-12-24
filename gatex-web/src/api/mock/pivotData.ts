/**
 * 用量透视 of the mock (backend usage/pivot.go, httpapi/handlers_pivot.go): the window (a calendar day, week from
 * Monday or month of the request's zone, or a custom range, and the one before it, each cut at the snapshot when the
 * window is still running), the checks, the six dimensions, the facets, the presence (the rows with usage now, all of
 * them, or the ones that dropped to zero), the keyword, the order (NULLS LAST for the ratios, ties by total tokens
 * descending, then requests, then the key), the previous rank, the page and the totals, over the request rows the
 * caller passes (dashboardData.ts for the platform, teamData.ts for a team).
 */
import { dayText, isZone, parseWall, wallOf, wallToMs } from '@/utils/zoned'
import type { PivotDim, PivotItem, PivotPeriod, PivotPresence, PivotSortBy, PivotTotals, UsagePivot } from '../usagePivot'
import { PIVOT_DIMS, PIVOT_EXPORT_ROWS, PIVOT_QUERY_MAX, PIVOT_SORT_KEYS } from '../usagePivot'
import type { Row } from './dashboardData'

type Params = Record<string, string | number | undefined>
type Fail = (status: number, reason: string, message: string) => never

const INVALID = 'invalid pivot query: check dim, presence, period, sort_by, sort_order, q, page, page_size and the filters'
/** The longest window the boards read, as gatex MaxRange. */
const MAX_RANGE_MS = 93 * 86400000

/** Who a row's user, key, team, application and group are. */
export interface PivotDirectory {
  user: (native: number) => { name: string; email: string; deleted: boolean; team_id: number; team_name: string; member_id?: number } | undefined
  /** `app_name`: the key's application name ('' when it has none); `group_id`/`group_name`: the group it calls through. */
  key: (id: number) => { name: string; masked: string; deleted: boolean; user: number; app_name?: string; group_id?: number; group_name?: string } | undefined
  team: (id: number) => { name: string; code: string; deleted: boolean } | undefined
  /** A group's name ('' when the id names none). */
  group?: (id: number) => string | undefined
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
    if (end - start > MAX_RANGE_MS) fail(400, 'GATEX_RANGE_TOO_LARGE', 'the time range exceeds 93 days')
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

/** The cut of a running window, and what it has begun (usage.BusinessWindowOf, business_board.go:178-226). */
export interface PivotCut {
  effectiveEnd: number
  prevEffectiveEnd: number
  isPartial: boolean
  elapsedDays: number
}

/**
 * The instant a running window is cut at: the minute-truncated now, unless that is not a cut at all (not past the
 * start) or falls on today's midnight (which would leave today out of the elapsed days). The window before is cut by
 * the same elapsed stretch, bounded by its own end (which may be shorter: 28 days against a month's 30th day).
 */
export function pivotCut(w: MockPivotWindow & { zone: string }, now: number, fail: Fail): PivotCut {
  if (!(now > w.start)) fail(400, 'GATEX_INVALID_RANGE', 'the window has not begun')
  if (w.end - w.start > MAX_RANGE_MS || w.prevEnd - w.prevStart > MAX_RANGE_MS) fail(400, 'GATEX_RANGE_TOO_LARGE', 'the time range exceeds 93 days')
  const isPartial = w.end > now
  let effectiveEnd = w.end
  let prevEffectiveEnd = w.prevEnd
  if (isPartial) {
    effectiveEnd = pivotSnapshot(w.start, now, w.zone)
    const cut = w.prevStart + (effectiveEnd - w.start)
    if (cut < w.prevEnd) prevEffectiveEnd = cut
  }
  return { effectiveEnd, prevEffectiveEnd, isPartial, elapsedDays: countDays(w.start, effectiveEnd, w.zone) }
}

function pivotSnapshot(start: number, now: number, zone: string): number {
  const snapshot = Math.floor(now / 60000) * 60000
  if (!(snapshot > start)) return now
  const w = wallOf(now, zone)
  if (!(snapshot > wallToMs(w.y, w.mo, w.d, 0, 0, zone))) return now
  return snapshot
}

/** The natural days of the zone that [start, end) has begun, the day of start included. */
function countDays(start: number, end: number, zone: string): number {
  const w = wallOf(start, zone)
  let days = 0
  for (let i = 0; i < 400; i++) {
    if (wallToMs(w.y, w.mo, w.d + i, 0, 0, zone) >= end) break
    days++
  }
  return days
}

export interface MockPivotQuery {
  dim: PivotDim
  presence: PivotPresence
  q: string
  sortBy: PivotSortBy
  order: 'asc' | 'desc'
  page: number
  pageSize: number
  model: string
  app: string
  appUnnamed: boolean
  apiKeyId: number
  userId: number
  teamId: number
  unassigned: boolean
  groupId: number
  noGroup: boolean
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
  const flag = (k: string): boolean => {
    const v = s(k).toLowerCase()
    if (!['', '0', 'false', '1', 'true'].includes(v)) fail(400, 'GATEX_INVALID_REQUEST', `invalid ${k}`)
    return v === '1' || v === 'true'
  }
  const model = s('model')
  if (model.length > 200) fail(400, 'GATEX_INVALID_REQUEST', 'invalid model')
  const app = s('app')
  if (app.length > 200) fail(400, 'GATEX_INVALID_REQUEST', 'invalid app')
  const q = s('q')
  if (q.length > PIVOT_QUERY_MAX || q.includes('\u0000')) fail(400, 'GATEX_INVALID_REQUEST', 'invalid q')
  const dim = (s('dim') || 'model') as PivotDim
  const presence = (s('presence') || 'active') as PivotPresence
  const sortBy = (s('sort_by') || 'total_tokens') as PivotSortBy
  const order = (s('sort_order').toLowerCase() || 'desc') as 'asc' | 'desc'
  const qy: MockPivotQuery = {
    dim,
    presence,
    q,
    sortBy,
    order,
    page: num('page', 1),
    pageSize: Math.min(num('page_size', 20), PIVOT_EXPORT_ROWS),
    model,
    app,
    appUnnamed: flag('app_unnamed'),
    apiKeyId: num('api_key_id', 0),
    userId: num('user_id', 0),
    teamId: num('team_id', 0),
    unassigned: flag('unassigned'),
    groupId: num('group_id', 0),
    noGroup: flag('no_group')
  }
  if (
    !PIVOT_DIMS.includes(qy.dim) ||
    !['active', 'all', 'dropped'].includes(qy.presence) ||
    !PIVOT_SORT_KEYS.includes(qy.sortBy) ||
    (qy.order !== 'asc' && qy.order !== 'desc') ||
    (qy.unassigned && qy.teamId > 0) ||
    (qy.appUnnamed && qy.app !== '') ||
    (qy.noGroup && qy.groupId > 0)
  ) {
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

/** A grouped row with everything the answer derives from it. */
interface Built extends PivotItem {
  /** The row's own change of the metric family the order reads, for the delta sorts. */
  sortValue: number | null
}

/** The pivot of the rows of the window (`cur`) and of the window before (`prev`), already in scope. */
export function pivotAnswer(cur: Row[], prev: Row[], qy: MockPivotQuery, dir: PivotDirectory, w: MockPivotWindow, cut: PivotCut): UsagePivot {
  const teamOf = (native: number): number => dir.user(native)?.team_id ?? 0
  const appOf = (keyId: number): string => dir.key(keyId)?.app_name ?? ''
  const groupOf = (keyId: number): { id: number; name: string } => {
    const k = dir.key(keyId)
    const id = k?.group_id ?? 0
    return { id, name: id ? (k?.group_name || dir.group?.(id) || '') : '' }
  }
  const keep = (r: Row): boolean => {
    const t = teamOf(r.user)
    if (qy.model && r.model !== qy.model) return false
    if (qy.apiKeyId && r.key !== qy.apiKeyId) return false
    if (qy.userId && r.user !== qy.userId) return false
    if (qy.teamId && t !== qy.teamId) return false
    if (qy.unassigned && t !== 0) return false
    if (qy.app && appOf(r.key) !== qy.app) return false
    if (qy.appUnnamed && appOf(r.key) !== '') return false
    const g = groupOf(r.key)
    if (qy.groupId && g.id !== qy.groupId) return false
    if (qy.noGroup && g.id !== 0) return false
    return true
  }
  /** The key a row is grouped by: the model or application name as it is, or the id as text (0: the none bucket). */
  const keyOf = (r: Row): string => {
    switch (qy.dim) {
      case 'model':
        return r.model
      case 'team':
        return String(teamOf(r.user))
      case 'app':
        return appOf(r.key) || '0'
      case 'user':
        return String(r.user)
      case 'api_key':
        return String(r.key)
      default:
        return String(groupOf(r.key).id)
    }
  }
  const group = (list: Row[]): Map<string, PivotTotals> => {
    const m = new Map<string, PivotTotals>()
    for (const r of list) {
      if (!keep(r)) continue
      const k = keyOf(r)
      m.set(k, add(m.get(k) ?? zero(), r))
    }
    return m
  }
  const nowMap = group(cur)
  const prevMap = group(prev)
  const sum = (m: Map<string, PivotTotals>): PivotTotals => {
    const t = zero()
    for (const v of m.values()) sumInto(t, v)
    return t
  }
  const totals = sum(nowMap)
  const prevTotals = sum(prevMap)
  const droppedKeys = [...prevMap.keys()].filter((k) => !nowMap.has(k))
  const droppedPrevTotals = droppedKeys.reduce((t, k) => sumInto(t, prevMap.get(k)!), zero())

  /** A row's label, what the keyword searches. */
  const labelOf = (key: string): string => {
    switch (qy.dim) {
      case 'model':
        return key
      case 'team':
        return dir.team(Number(key))?.name ?? ''
      case 'app':
        return key === '0' ? '' : key
      case 'user': {
        const u = dir.user(Number(key))
        return u?.name || u?.email || ''
      }
      case 'api_key':
        return dir.key(Number(key))?.name ?? ''
      default:
        return key === '0' ? '' : (dir.group?.(Number(key)) ?? '')
    }
  }

  const build = (key: string, v: PivotTotals, rank: number): Built => {
    const p = prevMap.get(key)
    const id = qy.dim === 'model' || qy.dim === 'app' ? 0 : Number(key)
    const totalInput = v.input_tokens + v.cache_creation_tokens + v.cache_read_tokens
    const totalNow = totals.total_tokens
    const totalPrev = prevTotals.total_tokens
    const deltaTokens = v.total_tokens - (p?.total_tokens ?? 0)
    const deltaRequests = v.requests - (p?.requests ?? 0)
    const deltaCost = round6(v.cost - (p?.cost ?? 0))
    const item: Built = {
      ...v,
      rank,
      key,
      id,
      name: qy.dim === 'model' ? key : '',
      detail: '',
      deleted: false,
      total_input_tokens: totalInput,
      token_share: totalNow > 0 ? v.total_tokens / totalNow : 0,
      request_share: totals.requests > 0 ? v.requests / totals.requests : 0,
      cost_share: totals.cost > 0 ? v.cost / totals.cost : 0,
      context_reuse_rate: totalInput > 0 ? v.cache_read_tokens / totalInput : null,
      avg_tokens_per_request: v.requests > 0 ? v.total_tokens / v.requests : null,
      cost_per_million_tokens: v.total_tokens > 0 ? (v.cost / v.total_tokens) * 1e6 : null,
      delta_requests: deltaRequests,
      delta_tokens: deltaTokens,
      delta_cost: deltaCost,
      token_contribution: totalNow - totalPrev !== 0 ? deltaTokens / (totalNow - totalPrev) : null,
      cost_contribution: round6(totals.cost - prevTotals.cost) !== 0 ? deltaCost / round6(totals.cost - prevTotals.cost) : null,
      dropped: false,
      prev: { rank: null, requests: p?.requests ?? 0, total_tokens: p?.total_tokens ?? 0, cost: p?.cost ?? 0 },
      sortValue: null
    }
    if (qy.dim === 'team') {
      const tm = dir.team(id)
      Object.assign(item, { name: tm?.name ?? '', detail: tm?.code ?? '', deleted: !!tm?.deleted })
    } else if (qy.dim === 'app') {
      item.name = key === '0' ? '' : key
    } else if (qy.dim === 'user') {
      const u = dir.user(id)
      Object.assign(item, { name: u?.name || u?.email || '', detail: u?.email ?? '', deleted: !!u?.deleted, team_id: u?.team_id ?? 0, team_name: u?.team_name ?? '', member_id: u?.member_id || undefined })
    } else if (qy.dim === 'api_key') {
      const kk = dir.key(id)
      const owner = kk ? dir.user(kk.user) : undefined
      Object.assign(item, {
        name: kk?.name ?? '',
        detail: kk?.deleted ? '' : (kk?.masked ?? ''),
        deleted: !!kk?.deleted,
        owner_user_id: kk?.user ?? 0,
        owner_email: owner?.email ?? '',
        team_id: owner?.team_id ?? 0,
        team_name: owner?.team_name ?? '',
        member_id: owner?.member_id || undefined,
        app_name: kk?.app_name ?? ''
      })
    } else if (qy.dim === 'group') {
      item.name = key === '0' ? '' : (dir.group?.(id) ?? '')
    }
    item.sortValue = sortValueOf(item, qy.sortBy)
    return item
  }

  const tie = (a: Built, b: Built): number => {
    const at = qy.dim === 'model' || qy.dim === 'app' ? a.key : String(Number(a.key))
    const bt = qy.dim === 'model' || qy.dim === 'app' ? b.key : String(Number(b.key))
    if (a.total_tokens !== b.total_tokens) return b.total_tokens - a.total_tokens
    if (a.requests !== b.requests) return b.requests - a.requests
    return qy.dim === 'model' || qy.dim === 'app' ? at.localeCompare(bt) : Number(a.key) - Number(b.key)
  }
  const dir1 = qy.order === 'asc' ? 1 : -1
  /** The ratios have no value for a row the window could not compute them for: they come last whatever the order. */
  const bySort = (a: Built, b: Built): number => {
    if (a.sortValue === null && b.sortValue === null) return tie(a, b)
    if (a.sortValue === null) return 1
    if (b.sortValue === null) return -1
    if (a.sortValue !== b.sortValue) return (a.sortValue < b.sortValue ? -1 : 1) * dir1
    return tie(a, b)
  }
  const prevOrder = [...prevMap.entries()].map(([k, v]) => build(k, v, 0)).sort(bySort)
  const prevRank = new Map(prevOrder.map((r, i) => [r.key, i + 1]))

  const needle = qy.q.toLowerCase()
  const matchesQ = (key: string): boolean => needle === '' || labelOf(key).toLowerCase().includes(needle)
  const active = [...nowMap.entries()]
    .filter(([k]) => matchesQ(k))
    .map(([k, v]) => build(k, v, 0))
    .sort(bySort)
    .map((r, i) => ({ ...r, rank: i + 1, prev: { ...r.prev, rank: prevRank.get(r.key) ?? null } }))
  // A dropped row has nothing now: its own figures are the zero the server writes, its `prev` the window before.
  const dropped = droppedKeys
    .filter(matchesQ)
    .map((k) => build(k, zero(), 0))
    .sort((a, b) => b.prev.total_tokens - a.prev.total_tokens || b.prev.requests - a.prev.requests || tie(a, b))
    .map((r) => ({ ...r, dropped: true, prev: { ...r.prev, rank: prevRank.get(r.key) ?? null } }))

  const listed: Built[] = qy.presence === 'active' ? active : qy.presence === 'dropped' ? dropped : [...active, ...dropped]
  const from = (qy.page - 1) * qy.pageSize
  const items: PivotItem[] = listed.slice(from, from + qy.pageSize).map(({ sortValue: _sort, ...rest }) => {
    void _sort
    return rest
  })
  const labels: Record<string, string> = {}
  if (qy.teamId) labels.team_id = dir.team(qy.teamId)?.name ?? ''
  if (qy.userId) labels.user_id = dir.user(qy.userId)?.name || dir.user(qy.userId)?.email || ''
  if (qy.apiKeyId) labels.api_key_id = dir.key(qy.apiKeyId)?.name ?? ''
  if (qy.groupId) labels.group_id = dir.group?.(qy.groupId) ?? ''
  return {
    dim: qy.dim,
    window: {
      period: w.period,
      start: new Date(w.start).toISOString(),
      end: new Date(w.end).toISOString(),
      prev_start: new Date(w.prevStart).toISOString(),
      prev_end: new Date(w.prevEnd).toISOString(),
      effective_end: new Date(cut.effectiveEnd).toISOString(),
      prev_effective_end: new Date(cut.prevEffectiveEnd).toISOString(),
      is_partial: cut.isPartial,
      elapsed_days: cut.elapsedDays
    },
    items,
    total: listed.length,
    page: qy.page,
    page_size: qy.pageSize,
    sort_by: qy.sortBy,
    sort_order: qy.order,
    totals,
    prev_totals: prevTotals,
    dropped_count: droppedKeys.length,
    dropped_prev_totals: droppedPrevTotals,
    filter_labels: labels
  }
}

/** The value an order reads from a row (the ratios: null when the row cannot compute one). */
function sortValueOf(r: PivotItem, sort: PivotSortBy): number | null {
  switch (sort) {
    case 'requests':
      return r.requests
    case 'input_tokens':
      return r.input_tokens
    case 'output_tokens':
      return r.output_tokens
    case 'cache_creation_tokens':
      return r.cache_creation_tokens
    case 'cache_read_tokens':
      return r.cache_read_tokens
    case 'total_tokens':
      return r.total_tokens
    case 'total_input_tokens':
      return r.total_input_tokens
    case 'cost':
      return r.cost
    case 'delta_requests':
      return r.delta_requests
    case 'delta_tokens':
      return r.delta_tokens
    case 'delta_cost':
      return r.delta_cost
    case 'context_reuse_rate':
      return r.context_reuse_rate
    case 'avg_tokens_per_request':
      return r.avg_tokens_per_request
    default:
      return r.cost_per_million_tokens
  }
}

function sumInto(t: PivotTotals, v: PivotTotals): PivotTotals {
  for (const k of Object.keys(t) as Array<keyof PivotTotals>) t[k] = k === 'cost' ? round6(t[k] + v[k]) : t[k] + v[k]
  return t
}
