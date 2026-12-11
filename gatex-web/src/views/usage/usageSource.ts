import {
  getOwnUsageSummary,
  getPlatformUsageSummary,
  getTeamUsageRecord,
  getTeamUsageSummary,
  getUsageRecord,
  getUsageStats,
  fromPlatformRecord,
  fromTeamRecord,
  getMyUsageExtras,
  listOwnUsageRecords,
  listPlatformUsageRecords,
  listTeamUsageRecords,
  listUsageRecords,
  USAGE_EXTRAS_MAX,
  type PlatformUsageParams,
  type TeamUsageRecordParams,
  type UsageExtras,
  type UsageRecord,
  type UsageRecordSummary
} from '@/api/usageRecords'
import { formatDate } from '@/components/house'
import { i18n } from '@/i18n'
import type { UsageScope } from './platformColumns'
import {
  browserTimezone,
  effectiveInstants,
  effectiveRange,
  rangeDays,
  TEAM_RANGE_MAX_DAYS,
  toUsageParams,
  windowProblem,
  type InstantRange,
  type PlatformUsageFilterValues,
  type TeamUsageFilterValues,
  type UsageFilterValues
} from './usageFilters'

export interface UsageListQuery<V = UsageFilterValues> {
  page: number
  pageSize: number
  /** Cursor sources: the keyset cursor of the page (null = first). */
  cursor: string | null
  sort: { by: string; order: 'asc' | 'desc' }
  filters: V
  signal: AbortSignal
  /**
   * The query was just applied (搜索, reset, a sort, a retry): a source that resolves a relative window resolves
   * it again. Paging back and forth and the export leave it unset and keep the window of the query.
   */
  fresh?: boolean
}

/** The four cards above the list (请求数, Token 总数, 实际费用, 平均耗时), for the filters applied. */
export interface UsageSummary {
  requests: number
  /** All the input (the cache included) plus the output. */
  tokens: number
  /** What was charged. */
  cost: number
  /** Average duration; null when no call had one. */
  durationMs: number | null
}

/**
 * What a list adds to the export (and the detail) beyond the common fields: whose call it was (member / team /
 * user), the serving account, and the response id with the status code (GateX's lists carry it; the own list has
 * it looked up, withUsageExtras).
 */
export type UsageExtraColumn = 'member' | 'team' | 'user' | 'account' | 'response'

/**
 * Where a call list gets its data. The panel, table, export and detail drawer know only this interface,
 * so the own list, the team list (keyset cursor) and the platform-wide list are three sources, not three pages.
 * `V` is the value type of the list's filters (each list has its own filter bar and URL keys).
 */
export interface UsageSource<V = UsageFilterValues> {
  /** Whose calls these are: decides the table's columns and where their settings are kept (platformColumns.ts). */
  scope: UsageScope
  /**
   * `page`: page numbers and an exact total; `cursor`: next/previous with `nextCursor`, and a total when the server
   * counted one (it may not).
   */
  paging: 'page' | 'cursor'
  list(q: UsageListQuery<V>): Promise<{ items: UsageRecord[]; total?: number; nextCursor?: string | null }>
  /**
   * What the list endpoint does not carry, filled into rows already read (the own list: the response id and status,
   * withUsageExtras). The table shows the rows first and fills them in when this answers, the export waits for it.
   * It throws when it could not (the error as it came, a 429 with its Retry-After included). `answered` keeps what
   * was answered before such a failure: the export hands the same map in again when it fills the page again after
   * the wait, and only the rest is asked.
   */
  enrich?(items: UsageRecord[], signal: AbortSignal, answered?: Map<string, unknown>): Promise<UsageRecord[]>
  /**
   * The totals of the records the filters match: the same rows the list pages through (any page, any order). Every
   * list has one; absent = no cards (a list made up for a test).
   */
  stats?(filters: V, signal: AbortSignal): Promise<UsageSummary>
  /** One record by id (the detail drawer refreshes from it). */
  detail?(id: number, signal: AbortSignal): Promise<UsageRecord>
  /** Every row is a call of the signed-in member (the own list). */
  ownRecords?: boolean
  /** What the export writes beyond the common fields. */
  columns?: UsageExtraColumn[]
  /** The detail also names the upstream endpoint and model that served the call (platform administrator only). */
  showUpstream?: boolean
  /** Largest page the server accepts (the export pages with it). */
  maxPageSize: number
  /** The date range the requests carry for these filters (the export names its file after it). */
  range(filters: V): { from: string; to: string }
  /** Where the 会话 view reads a conversation of this list (absent = no 会话 view). */
  session?: SessionSource<V>
}

/**
 * How far back the 会话 view looks: a year. GateX takes a query with a session id over at most 370 days
 * (usage.MaxSessionRange); a conversation's calls are found by the session index whatever the span.
 */
export const SESSION_LOOKBACK_DAYS = 365
/** A conversation is read this many calls at a time (the server's largest page). */
export const SESSION_PAGE_SIZE = 100

/** The instants a 会话 view reads, RFC 3339: frozen when it opens, so its pages and its totals are of one set. */
export interface SessionWindow {
  start: string
  end: string
}

/**
 * The window of a 会话 view opened at `now`: the year up to it and a day past it, so a call made while the view is
 * open is reached by 加载更多 (the calls come oldest first).
 */
export function sessionWindow(now = new Date()): SessionWindow {
  const day = 86400000
  return { start: new Date(now.getTime() - SESSION_LOOKBACK_DAYS * day).toISOString(), end: new Date(now.getTime() + day).toISOString() }
}

/** One page of a conversation's calls, oldest first. */
export interface SessionPage {
  items: UsageRecord[]
  /** null on the last page */
  nextCursor: string | null
  /** The number of calls in the conversation, when the server counted them (the first page asks). */
  total?: number
}

/**
 * Where the 会话 view reads one conversation: the calls the client sent with one session id (session-id,
 * X-Session-Id, X-Client-Id …), through the list's own endpoint, oldest first. Only the list's scope carries over
 * (the team picked in the team list, with its descendants); its other filters do not: a conversation is shown whole.
 */
export interface SessionSource<V = unknown> {
  turns(sessionId: string, window: SessionWindow, cursor: string | null, filters: V, signal: AbortSignal): Promise<SessionPage>
  /** The totals of the conversation (the same calls as `turns`). */
  summary(sessionId: string, window: SessionWindow, filters: V, signal: AbortSignal): Promise<UsageSummary>
}

/**
 * The response id and status of own rows, which upstream's GET /usage does not carry: one GateX lookup per page read
 * (the request ids of the page, de-duplicated, at most USAGE_EXTRAS_MAX a request, so an export page of 1000 is ten
 * requests one after the other; never one per row). A failed request throws its error: the rows are then not filled
 * (the table says so, the export ends as an incomplete file or waits out a 429). Every id of a request that was
 * answered goes into `answered` (null when GateX has nothing for it), so a call with the same map asks only for the
 * ids left: after a 429 at lookup 7 of 10, the export asks 7 to 10 again, not all ten.
 */
export async function withUsageExtras(items: UsageRecord[], signal: AbortSignal, answered: Map<string, unknown> = new Map()): Promise<UsageRecord[]> {
  const known = answered as Map<string, UsageExtras | null>
  // an id the endpoint refuses (over 255 characters) would fail its whole batch: such a row just stays —
  const left = [...new Set(items.map((r) => r.request_id).filter((id) => id && id.length <= 255 && !known.has(id)))]
  for (let i = 0; i < left.length; i += USAGE_EXTRAS_MAX) {
    const batch = left.slice(i, i + USAGE_EXTRAS_MAX)
    const got = new Map((await getMyUsageExtras(batch, signal)).map((x) => [x.request_id, x]))
    for (const id of batch) known.set(id, got.get(id) ?? null)
  }
  return items.map((r) => {
    const x = known.get(r.request_id)
    return x ? { ...r, response_id: x.response_id ?? null, status_code: x.status_code ?? null } : r
  })
}

/**
 * The signed-in member's own records: upstream's user endpoints, page-number paging; GateX adds the response id and
 * status (`enrich`), after the rows are on screen.
 */
export const ownUsageSource: UsageSource<UsageFilterValues> = {
  scope: 'mine',
  paging: 'page',
  ownRecords: true,
  maxPageSize: 1000,
  columns: ['response'],
  async list(q) {
    const res = await listUsageRecords(
      { ...toUsageParams(q.filters), page: q.page, page_size: q.pageSize, sort_by: q.sort.by, sort_order: q.sort.order },
      q.signal
    )
    return { items: res.items, total: res.total }
  },
  enrich: withUsageExtras,
  /** Upstream's GET /usage/stats over the same filters as GET /usage. */
  async stats(filters, signal) {
    const s = await getUsageStats(toUsageParams(filters), signal)
    return { requests: s.total_requests, tokens: s.total_tokens, cost: s.total_actual_cost, durationMs: s.total_requests > 0 ? s.average_duration_ms : null }
  },
  detail: (id, signal) => getUsageRecord(id, signal),
  range: (filters) => effectiveRange(filters.range),
  /** GateX's GET /gatex/team/me/usage-records: upstream's own list cannot filter by session. */
  session: {
    async turns(sessionId, w, cursor, _filters, signal) {
      const res = await listOwnUsageRecords(
        { start: w.start, end: w.end, timezone: browserTimezone(), session_id: sessionId, sort_order: 'asc', cursor: cursor ?? undefined, page_size: SESSION_PAGE_SIZE, with_total: cursor === null || undefined },
        signal
      )
      return pageOf(res.items.map(fromTeamRecord), res)
    },
    async summary(sessionId, w, _filters, signal) {
      return fromSummary(await getOwnUsageSummary({ start: w.start, end: w.end, timezone: browserTimezone(), session_id: sessionId }, signal))
    }
  }
}

/** A keyset page of a conversation as the 会话 view reads it. */
function pageOf(items: UsageRecord[], res: { has_more: boolean; next_cursor: string; total?: number }): SessionPage {
  return { items, nextCursor: res.has_more && res.next_cursor ? res.next_cursor : null, ...(typeof res.total === 'number' ? { total: res.total } : {}) }
}

function fromSummary(s: UsageRecordSummary): UsageSummary {
  return { requests: s.requests, tokens: s.total_tokens, cost: s.actual_cost, durationMs: s.average_duration_ms }
}

const streamOf = (v: '1' | '0' | ''): boolean | undefined => (v === '' ? undefined : v === '1')
const billingOf = (v: '0' | '1' | ''): number | undefined => (v === '' ? undefined : Number(v))

/** The range of a team request, refused here when the server would refuse it (a deep link can carry any range). */
function teamRange(filters: TeamUsageFilterValues): { from: string; to: string } {
  const r = effectiveRange(filters.range)
  if (r.from > r.to) throw { message: i18n.global.t('team.usage.rangeInverted') }
  if (rangeDays(r.from, r.to) > TEAM_RANGE_MAX_DAYS) throw { message: i18n.global.t('team.usage.rangeTooLarge', { max: TEAM_RANGE_MAX_DAYS }) }
  return r
}

export function toTeamRecordParams(f: TeamUsageFilterValues): TeamUsageRecordParams {
  const { from, to } = teamRange(f)
  return {
    start: from,
    end: to,
    timezone: browserTimezone(),
    subtree: f.subtree || undefined,
    member_id: f.member ?? undefined,
    api_key_id: f.key ?? undefined,
    model: f.model.trim() || undefined,
    // as typed: the server matches the stored id or `client:` + it (the list shows the bare id)
    request_id: f.request.trim() || undefined,
    response_id: f.response.trim() || undefined,
    session_id: f.session.trim() || undefined,
    stream: streamOf(f.stream),
    billing_type: billingOf(f.billing)
  }
}

/**
 * The records of a team (and, with 含下级, of its descendants): GateX's team endpoint, keyset cursor paging.
 * `ownTeamId` is the team used while the filter names none. The count (`with_total`, a count over the filtered set)
 * is asked for once per query: on its first page when the filters are new, when 搜索
 * applies the same filters again, or when no count is held (the first load failed: its retry counts). A sort or
 * page-size change, paging and the way back to page 1 keep the count held (the server may answer without one).
 */
export function teamUsageSource(ownTeamId: () => number): UsageSource<TeamUsageFilterValues> {
  const teamOf = (f: TeamUsageFilterValues): number => f.team ?? ownTeamId()
  /** The count held, and for which filters (`undefined`: the server answered without one). */
  let counted: { query: string; total: number | undefined } | null = null
  /** The sort and page size of the list's last applied query (the export's reads are not the list's). */
  let shown = ''
  return {
    scope: 'team',
    paging: 'cursor',
    maxPageSize: 100,
    columns: ['member', 'team', 'response'],
    async list(q) {
      const query = JSON.stringify(q.filters)
      const view = `${q.sort.order}|${q.pageSize}`
      const held = counted?.query === query ? counted : null
      // An applied query (`fresh`) with the sort and page size already shown is 搜索 / 重置 of the same filters;
      // with others, a sort or page-size change, which leaves the count as it is.
      const resorted = q.fresh === true && view !== shown
      if (q.fresh) shown = view
      const recount = q.cursor === null && (!held || (q.fresh === true && !resorted))
      const res = await listTeamUsageRecords(
        teamOf(q.filters),
        { ...toTeamRecordParams(q.filters), sort_order: q.sort.order, cursor: q.cursor ?? undefined, page_size: Math.min(q.pageSize, 100), with_total: recount || undefined },
        q.signal
      )
      if (recount) counted = { query, total: res.total }
      const total = counted?.query === query ? counted.total : undefined
      return { items: res.items.map(fromTeamRecord), nextCursor: res.has_more && res.next_cursor ? res.next_cursor : null, ...(total === undefined ? {} : { total }) }
    },
    /** GET /teams/:id/usage-records/summary: every filter of the list, so the cards total its rows. */
    async stats(f, signal) {
      return fromSummary(await getTeamUsageSummary(teamOf(f), toTeamRecordParams(f), signal))
    },
    detail: (id, signal) => getTeamUsageRecord(id, signal),
    range: (f) => effectiveRange(f.range),
    /** The team the list shows, with its descendants: a conversation of any member in it. */
    session: {
      async turns(sessionId, w, cursor, f, signal) {
        const res = await listTeamUsageRecords(
          teamOf(f),
          { start: w.start, end: w.end, timezone: browserTimezone(), subtree: true, session_id: sessionId, sort_order: 'asc', cursor: cursor ?? undefined, page_size: SESSION_PAGE_SIZE, with_total: cursor === null || undefined },
          signal
        )
        return pageOf(res.items.map(fromTeamRecord), res)
      },
      async summary(sessionId, w, f, signal) {
        return fromSummary(await getTeamUsageSummary(teamOf(f), { start: w.start, end: w.end, timezone: browserTimezone(), subtree: true, session_id: sessionId }, signal))
      }
    }
  }
}

/**
 * The window of a request, refused here when the server would refuse it (a deep link can carry any). `now` is the
 * frozen instant of the query (see platformUsageSource).
 */
export function checkedWindow(range: InstantRange, now: Date): { from: Date; to: Date } {
  const w = effectiveInstants(range, now)
  const problem = windowProblem(w)
  if (problem === 'inverted') throw { message: i18n.global.t('team.usage.rangeInverted') }
  if (problem === 'tooLarge') throw { message: i18n.global.t('team.usage.rangeTooLarge', { max: TEAM_RANGE_MAX_DAYS }) }
  return w
}

const optNum = (v: number | null): number | undefined => (v === null ? undefined : v)

/** The query of GET /gatex/admin/usage-records for the applied filters (no paging), the open window ending at `now`. */
export function toPlatformParams(f: PlatformUsageFilterValues, now = new Date()): PlatformUsageParams {
  const w = checkedWindow(f.time, now)
  return {
    start: w.from.toISOString(),
    end: w.to.toISOString(),
    team_id: optNum(f.team),
    subtree: f.team !== null || undefined,
    user_id: optNum(f.user),
    api_key_id: optNum(f.key),
    account_id: optNum(f.account),
    // 套餐 is a subscription group: the same dimension as 分组 (the bar keeps one of the two).
    group_id: optNum(f.package ?? f.group),
    model: f.model.trim() || undefined,
    request_id: f.request.trim() || undefined,
    response_id: f.response.trim() || undefined,
    session_id: f.session.trim() || undefined,
    client_ip: f.ip.trim() || undefined,
    stream: streamOf(f.stream),
    request_type: f.type || undefined,
    billing_type: billingOf(f.billing),
    billing_mode: f.mode || undefined,
    upstream_model_mismatch: f.mismatch === '' ? undefined : f.mismatch === '1',
    audit_verdict: f.audit || undefined,
    duration_min: optNum(f.dur_min),
    duration_max: optNum(f.dur_max),
    first_token_min: optNum(f.ttft_min),
    first_token_max: optNum(f.ttft_max),
    tokens_min: optNum(f.tok_min),
    tokens_max: optNum(f.tok_max)
  }
}

/**
 * Every record of the platform: GateX's GET /gatex/admin/usage-records (platform administrator only), keyset
 * cursor paging like the team list, the membership (person and team) of each row attached by the server. It has
 * no single-record endpoint, so the drawer shows the row.
 *
 * The window: an open one ("the last 24 hours", a start with no end) ends at the instant the query was applied.
 * That instant is frozen when the query is applied (`fresh`, or filters the source has not seen) and reused
 * for every later page of it, going back to the first included, and for the export: a window recomputed per
 * request would slide while one pages, and rows would fall between two pages.
 *
 * The total: `with_total` makes the server count the filtered set (bounded; it may answer without one). It is
 * asked for on the first page of a query and kept while paging through the same query, the list's pager and
 * the export alike. One source per list: it remembers the last query.
 */
export function platformUsageSource(): UsageSource<PlatformUsageFilterValues> {
  let frozen: { query: string; now: Date; total: number | undefined } | null = null
  /** The instant the list's last query took its window from, set before it asks: the cards read the same window. */
  let latest: { query: string; now: Date } | null = null
  return {
    scope: 'all',
    paging: 'cursor',
    maxPageSize: 100,
    columns: ['user', 'account', 'response'],
    showUpstream: true,
    async list(q) {
      // The filters as applied, before the window is resolved: the key of the frozen instant and of the total
      // (neither depends on the order, so the export, always newest first, shares them with an oldest-first table).
      const query = JSON.stringify(q.filters)
      const first = q.cursor === null
      const now = (first && q.fresh) || frozen?.query !== query ? new Date() : frozen!.now
      latest = { query, now }
      const filters = toPlatformParams(q.filters, now)
      const res = await listPlatformUsageRecords(
        { ...filters, sort_order: q.sort.order, cursor: q.cursor ?? undefined, page_size: Math.min(q.pageSize, 100), with_total: first || undefined },
        q.signal
      )
      if (first || frozen?.query !== query) frozen = { query, now, total: res.total }
      const total = frozen.total
      return { items: res.items.map(fromPlatformRecord), nextCursor: res.has_more && res.next_cursor ? res.next_cursor : null, ...(total === undefined ? {} : { total }) }
    },
    /** GET /gatex/admin/usage-records/summary over the list's window (its frozen instant) and filters. */
    async stats(f, signal) {
      const query = JSON.stringify(f)
      const now = latest?.query === query ? latest.now : frozen?.query === query ? frozen.now : new Date()
      return fromSummary(await getPlatformUsageSummary(toPlatformParams(f, now), signal))
    },
    range: (f) => {
      const w = effectiveInstants(f.time, frozen?.now ?? new Date())
      return { from: formatDate(w.from), to: formatDate(new Date(w.to.getTime() - 1000)) }
    },
    /** The whole platform: the conversation of whoever sent the session id. */
    session: {
      async turns(sessionId, w, cursor, _f, signal) {
        const res = await listPlatformUsageRecords(
          { start: w.start, end: w.end, session_id: sessionId, sort_order: 'asc', cursor: cursor ?? undefined, page_size: SESSION_PAGE_SIZE, with_total: cursor === null || undefined },
          signal
        )
        return pageOf(res.items.map(fromPlatformRecord), res)
      },
      async summary(sessionId, w, _f, signal) {
        return fromSummary(await getPlatformUsageSummary({ start: w.start, end: w.end, session_id: sessionId }, signal))
      }
    }
  }
}
