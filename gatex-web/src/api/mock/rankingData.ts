/**
 * The ranking of the mock (backend usage/ranking.go): the checks, the search, the usage filter, the order (both
 * directions, nulls last, ties by total tokens desc, requests desc, id asc), the page and the totals, over rows the
 * caller builds (dashboardData.ts for the platform, teamData.ts for a team).
 */
import type { UserLatency } from '../types'
import type { RankDim, RankingItem, RankingTotals, RankSortBy, UsageRanking } from '../usageRanking'
import { RANK_EXPORT_ROWS, RANK_KEY_SORT_KEYS, RANK_SORT_ALIAS, RANK_SORT_KEYS } from '../usageRanking'

type Params = Record<string, string | number | undefined>
type Fail = (status: number, reason: string, message: string) => never

/** A ranking row before its rank: `id` is the tie-break (native user id or key id). */
export type MockRankRow = Omit<RankingItem, 'rank'> & { id: number }

export interface MockRankQuery {
  dim: RankDim
  q: string
  usage: 'all' | 'active' | 'idle'
  sortBy: RankSortBy
  order: 'asc' | 'desc'
  page: number
  pageSize: number
}

const INVALID = 'invalid ranking query: check dim, usage, sort_by, sort_order, page and page_size'

/** The query of a request, checked like the server (400 GATEX_INVALID_REQUEST). */
export function rankQuery(p: Params, fail: Fail): MockRankQuery {
  const s = (k: string) => String(p[k] ?? '').trim()
  const dim = (s('dim') || 'user') as RankDim
  const usage = (s('usage') || 'all') as MockRankQuery['usage']
  const raw = s('sort_by') || 'total_tokens'
  const sortBy = (RANK_SORT_ALIAS[raw] ?? raw) as RankSortBy
  const order = (s('sort_order').toLowerCase() || 'desc') as 'asc' | 'desc'
  const q = s('q')
  if (q.length > 100 || q.includes('\u0000')) fail(400, 'GATEX_INVALID_REQUEST', 'invalid q')
  const num = (k: string, dflt: number): number => {
    const v = s(k)
    if (v === '') return dflt
    if (!/^\d+$/.test(v)) fail(400, 'GATEX_INVALID_REQUEST', `invalid ${k}`)
    return Number(v)
  }
  const page = num('page', 1)
  // the server's MaxRankPageSize: the CSV export reads one page of up to 5,000 rows
  const pageSize = Math.min(num('page_size', 10), RANK_EXPORT_ROWS)
  const sortable = RANK_SORT_KEYS.includes(sortBy) || (dim === 'key' && RANK_KEY_SORT_KEYS.includes(sortBy))
  if ((dim !== 'user' && dim !== 'key') || !['all', 'active', 'idle'].includes(usage) || (order !== 'asc' && order !== 'desc') || page < 1 || pageSize < 1 || !sortable) {
    fail(400, 'GATEX_INVALID_REQUEST', INVALID)
  }
  return { dim, q, usage, sortBy, order, page, pageSize }
}

/** A latency sort key (`ttft_p95`) names its column of `latency` (`ttft_p95_ms`). */
const LATENCY_KEY = /^(ttft|tpot)_p(50|75|90|95|99)$/

const sortValue = (r: MockRankRow, by: RankSortBy): number | string | null => {
  if (LATENCY_KEY.test(by)) return r.latency[`${by}_ms` as keyof UserLatency]
  switch (by) {
    case 'total_input_tokens':
      return r.input_tokens + r.cache_creation_tokens + r.cache_read_tokens
    case 'member':
      return (r.display_name || r.email).toLowerCase()
    case 'team':
      return r.team_code || null
    case 'key':
      return (r.key_name ?? '').toLowerCase()
    case 'group':
      return r.group_name || null
    case 'key_status':
      return r.key_status ?? ''
    case 'key_created_at':
      return r.key_created_at ?? null
    case 'last_used_at':
      return r.last_used_at
    default:
      // (the latency keys are read above)
      return r[by as Exclude<typeof by, `ttft_${string}` | `tpot_${string}`>]
  }
}

const zero = (): RankingTotals => ({ requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 })
const add = (t: RankingTotals, r: RankingTotals): RankingTotals => ({
  requests: t.requests + r.requests,
  input_tokens: t.input_tokens + r.input_tokens,
  output_tokens: t.output_tokens + r.output_tokens,
  cache_creation_tokens: t.cache_creation_tokens + r.cache_creation_tokens,
  cache_read_tokens: t.cache_read_tokens + r.cache_read_tokens,
  total_tokens: t.total_tokens + r.total_tokens,
  cost: Math.round((t.cost + r.cost) * 1e6) / 1e6
})

/** The answer over every candidate row (searched by `searchIn`), and the unlisted sums the caller has (team only). */
export function rankAnswer(rows: MockRankRow[], qy: MockRankQuery, unlisted: RankingTotals = zero()): UsageRanking {
  const needle = qy.q.toLowerCase()
  const searched = rows.filter((r) => !needle || [r.email, r.display_name, qy.dim === 'key' ? (r.key_name ?? '') : ''].some((v) => v.toLowerCase().includes(needle)))
  const matched = searched.filter((r) => (qy.usage === 'active' ? r.requests > 0 : qy.usage === 'idle' ? r.requests === 0 : true))
  const dir = qy.order === 'asc' ? 1 : -1
  matched.sort((a, b) => {
    const x = sortValue(a, qy.sortBy)
    const y = sortValue(b, qy.sortBy)
    if (x !== y) {
      if (x === null) return 1
      if (y === null) return -1
      return (x < y ? -1 : 1) * dir
    }
    return b.total_tokens - a.total_tokens || b.requests - a.requests || a.id - b.id
  })
  const from = (qy.page - 1) * qy.pageSize
  return {
    dim: qy.dim,
    items: matched.slice(from, from + qy.pageSize).map(({ id: _id, ...r }, i) => ({ ...r, rank: from + i + 1 })),
    total: matched.length,
    all: searched.length,
    active: searched.filter((r) => r.requests > 0).length,
    page: qy.page,
    page_size: qy.pageSize,
    sort_by: qy.sortBy,
    sort_order: qy.order,
    totals: matched.reduce<RankingTotals>((t, r) => add(t, r), zero()),
    unlisted
  }
}

/** A live member row as a ranking shows it. */
export type MockRankMember = Pick<
  RankingItem,
  'member_id' | 'native_user_id' | 'gatex_user_id' | 'email' | 'display_name' | 'member_status' | 'member_purged' | 'team_id' | 'team_code' | 'team_name' | 'team_deleted'
>
/** A key as a ranking shows it; `user` is the owner's upstream id. */
export type MockRankKey = Required<Pick<RankingItem, 'key_id' | 'key_name' | 'masked_key' | 'key_status' | 'key_deleted' | 'group_name'>> &
  Pick<RankingItem, 'group_id' | 'key_created_at' | 'last_used_at'> & { user: number }
/** Who the platform ranking lists (teamData.ts rankDirectory). */
export interface MockRankDirectory {
  members: MockRankMember[]
  /** The member rows that are not live (purged, or of a deleted team): a former member's usage is shown under them. */
  former?: MockRankMember[]
  keys: MockRankKey[]
}

/** store.MaskedKeyExpr: 4 + **** + 4 from 24 characters, 4 + **** from 12, nothing below. */
export function maskKey(k: string): string {
  const v = k.trim()
  if (v.length >= 24) return `${v.slice(0, 4)}****${v.slice(-4)}`
  if (v.length >= 12) return `${v.slice(0, 4)}****`
  return '****'
}

/** The latency of a row without a sample (no usage, or nothing streamed). */
export const NO_LATENCY: UserLatency = {
  ttft_samples: 0,
  ttft_p50_ms: null,
  ttft_p75_ms: null,
  ttft_p90_ms: null,
  ttft_p95_ms: null,
  ttft_p99_ms: null,
  tpot_samples: 0,
  tpot_p50_ms: null,
  tpot_p75_ms: null,
  tpot_p90_ms: null,
  tpot_p95_ms: null,
  tpot_p99_ms: null,
  stream_requests: 0,
  ttft_censored: 0,
  incomplete: 0
}

/** The request shape of a ranking row: the means over its `usage` requests with usage (null without one). */
export function rankShape(m: Pick<RankingTotals, 'input_tokens' | 'output_tokens' | 'cache_creation_tokens' | 'cache_read_tokens'>, usage: number): Pick<RankingItem, 'usage_requests' | 'isl' | 'prefill_isl' | 'osl'> {
  const per = (v: number): number | null => (usage > 0 ? v / usage : null)
  return {
    usage_requests: usage,
    isl: per(m.input_tokens + m.cache_creation_tokens + m.cache_read_tokens),
    prefill_isl: per(m.input_tokens + m.cache_creation_tokens),
    osl: per(m.output_tokens)
  }
}

/** Sums of usage rows into a ranking row's metrics. */
export function rankMetrics(
  list: Array<{ input: number; output: number; cacheCreation: number; cacheRead: number; actual: number }>
): RankingTotals & Pick<RankingItem, 'cache_hit_rate' | 'usage_requests' | 'isl' | 'prefill_isl' | 'osl'> {
  const m = list.reduce<RankingTotals>(
    (t, r) => add(t, { requests: 1, input_tokens: r.input, output_tokens: r.output, cache_creation_tokens: r.cacheCreation, cache_read_tokens: r.cacheRead, total_tokens: r.input + r.output + r.cacheCreation + r.cacheRead, cost: r.actual > 0 ? r.actual : 0 }),
    zero()
  )
  const prompt = m.input_tokens + m.cache_creation_tokens + m.cache_read_tokens
  const used = list.filter((r) => r.input + r.output + r.cacheCreation + r.cacheRead > 0).length
  return { ...m, cache_hit_rate: prompt > 0 ? m.cache_read_tokens / prompt : null, ...rankShape(m, used) }
}
