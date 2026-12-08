import { RANK_EXPORT_ROWS, type RankDim, type RankingItem, type RankingQuery, type UsageRanking } from '@/api/usageRanking'
import { decodeEntities } from '@/components/house/entities'
import { i18n } from '@/i18n'
import { abortableSleep, exportCancelled, isRateLimited, RATE_LIMIT_MAX_HITS, rateLimitWait } from '@/utils/exportFile'
import { offsetLabel, secondText } from '@/utils/zoned'

/**
 * The CSV export of 用量排行 (docs/gatex/design/usage-ranking.md, 切片 4). Every ranking read aggregates the whole
 * window whatever its page size, so the export is one read of up to RANK_EXPORT_ROWS rows in the card's order: one
 * snapshot, one Heavy token. A 429 is waited out (Retry-After) and the same read asked again; RATE_LIMIT_MAX_HITS
 * in a row end it.
 */
export async function readRankingExport(
  load: (q: RankingQuery, signal: AbortSignal) => Promise<UsageRanking>,
  query: RankingQuery,
  opts: { signal: AbortSignal; onWait?: (seconds: number) => void }
): Promise<UsageRanking> {
  for (let hits = 0; ; ) {
    if (opts.signal.aborted) throw exportCancelled()
    try {
      return await load({ ...query, page: 1, page_size: RANK_EXPORT_ROWS }, opts.signal)
    } catch (e) {
      if (opts.signal.aborted || !isRateLimited(e) || ++hits >= RATE_LIMIT_MAX_HITS) throw e
      const seconds = rateLimitWait(e)
      opts.onWait?.(seconds)
      await abortableSleep(seconds * 1000, opts.signal)
      // the wait is over: the read is asked again
      opts.onWait?.(0)
    }
  }
}

/**
 * Whether the file has fewer rows than matched: the cap, or a server that read a smaller page than asked (its
 * `page_size` says what it used). The file then says which part it holds: the first rows in the card's order.
 */
export const exportCut = (r: UsageRanking): boolean => r.items.length < r.total

type Cell = string | number | null
const t = (k: string, v?: Record<string, unknown>) => (v ? i18n.global.t(k, v) : i18n.global.t(k))
const ms = (v: number | null | undefined): Cell => (typeof v === 'number' && Number.isFinite(v) ? Math.round(v) : null)
/** TPOT is a few milliseconds: kept to a tenth. Token means to a tenth too. */
const tenth = (v: number | null | undefined): Cell => (typeof v === 'number' && Number.isFinite(v) ? Math.round(v * 10) / 10 : null)
const PCTS = ['p50', 'p75', 'p90', 'p95', 'p99'] as const
const inputOf = (r: Pick<RankingItem, 'input_tokens' | 'cache_creation_tokens' | 'cache_read_tokens'>): number => r.input_tokens + r.cache_creation_tokens + r.cache_read_tokens

/** A row's member state as the table tags it: the member's status, or what a row no live member owns is. */
function memberState(r: RankingItem): string {
  if (!r.known) return !r.member_id ? t('usage.upstreamUser') : r.team_deleted ? t('ranking.teamDeleted') : t('ranking.removed')
  return r.member_status ? t(`team.memberStatus.${r.member_status}`) : ''
}

/** The usage cells, shared by both dimensions and the 未列出 row. */
const usageCells = (r: Pick<RankingItem, 'requests' | 'input_tokens' | 'cache_creation_tokens' | 'cache_read_tokens' | 'output_tokens' | 'total_tokens' | 'cost'>): Cell[] => [
  r.requests,
  inputOf(r),
  r.input_tokens,
  r.cache_creation_tokens,
  r.cache_read_tokens,
  r.output_tokens,
  r.total_tokens,
  r.cost
]
const USAGE_HEAD = ['requests', 'totalInput', 'input', 'cacheCreate', 'cacheRead', 'output', 'total', 'cost']

/**
 * The rows of the file, header first: every column of the dimension (not only those shown), numbers as they are
 * (not the table's compact form), times to the second in `zone` (the zone of the window the file is named after; the
 * time headers name it, as the file leaves the page that says it). `unlisted` (the team's removed members, which have
 * no row) is written last, without a rank, when the caller says the listed rows are the whole scope (no search, no
 * usage filter).
 */
export function rankingRows(dim: RankDim, data: UsageRanking, unlisted: boolean, zone: string): Cell[][] {
  const zoneLabel = offsetLabel(zone)
  const h = (k: string) => (k === 'lastUsed' || k === 'createdAt' ? `${t(`ranking.csv.${k}`)}(${zoneLabel})` : t(`ranking.csv.${k}`))
  const time = (iso: string | null | undefined): string => {
    const at = iso ? Date.parse(iso) : NaN
    return Number.isNaN(at) ? (iso ?? '') : secondText(at, zone)
  }
  const who = (r: RankingItem): Cell[] => [r.display_name, r.email, memberState(r), r.team_name, r.team_code]
  // Every percentile of both latencies (the card shows one at a time), their samples, and the request shape behind them.
  const after = (r: RankingItem): Cell[] => [
    r.cache_hit_rate === null ? null : Math.round(r.cache_hit_rate * 10000) / 100,
    time(r.last_used_at),
    ...PCTS.map((p) => ms(r.latency?.[`ttft_${p}_ms`])),
    r.latency?.ttft_samples ?? 0,
    ...PCTS.map((p) => tenth(r.latency?.[`tpot_${p}_ms`])),
    r.latency?.tpot_samples ?? 0,
    r.latency?.stream_requests ?? 0,
    r.usage_requests ?? 0,
    tenth(r.isl),
    tenth(r.prefill_isl),
    tenth(r.osl)
  ]
  const afterHead = [
    h('hitRate'),
    h('lastUsed'),
    ...PCTS.map((p) => t('ranking.csv.ttft', { p: p.toUpperCase() })),
    h('ttftSamples'),
    ...PCTS.map((p) => t('ranking.csv.tpot', { p: p.toUpperCase() })),
    h('tpotSamples'),
    h('streams'),
    h('usageRequests'),
    h('isl'),
    h('prefillIsl'),
    h('osl')
  ]
  const WHO_HEAD = ['member', 'email', 'memberState', 'team', 'teamCode']
  const head =
    dim === 'key'
      ? [...['rank', 'keyName', 'maskedKey', 'keyStatus', ...WHO_HEAD, 'group', ...USAGE_HEAD].map(h), ...afterHead, h('createdAt')]
      : [...['rank', ...WHO_HEAD, ...USAGE_HEAD].map(h), ...afterHead]
  const rows: Cell[][] = [head]
  for (const r of data.items) {
    if (dim === 'key') {
      const status = r.key_deleted ? t('ranking.deleted') : r.key_status ? t(`keys.status.${r.key_status}`) : ''
      // Key names are stored html-escaped (entities.ts); the file gets the name as it was typed.
      rows.push([r.rank, decodeEntities(r.key_name ?? ''), r.masked_key ?? '', status, ...who(r), r.group_name || t('ranking.noGroup'), ...usageCells(r), ...after(r), time(r.key_created_at)])
    } else {
      rows.push([r.rank, ...who(r), ...usageCells(r), ...after(r)])
    }
  }
  const u = data.unlisted
  if (unlisted && u && (u.requests > 0 || u.cost > 0)) {
    const lead: Cell[] = dim === 'key' ? [null, '', '', '', t('team.usage.unlisted'), '', '', '', '', ''] : [null, t('team.usage.unlisted'), '', '', '', '']
    // (no hit rate, no last use, and no latency or shape: the unlisted usage has no row of its own)
    rows.push([...lead, ...usageCells(u), null, '', ...afterHead.slice(2).map(() => null), ...(dim === 'key' ? [''] : [])])
  }
  return rows
}

/** The longest label a file name takes (a model name comes from the address and can be anything). */
const LABEL_MAX = 120

/** A name that every file system keeps: no path separators, reserved or control characters. */
export const safeFileName = (s: string): string =>
  [...s]
    .map((c) => (c.charCodeAt(0) < 0x20 || c.charCodeAt(0) === 0x7f ? '|' : c))
    .join('')
    .replace(/[\\/:*?"<>|]+/g, '-')
    .trim()

/** The export's file name: the dimension and the host's label, the label cut to LABEL_MAX characters. */
export const exportFileName = (dim: string, label: string): string => safeFileName(t('ranking.export.file', { dim, label: [...label].slice(0, LABEL_MAX).join('') }))
