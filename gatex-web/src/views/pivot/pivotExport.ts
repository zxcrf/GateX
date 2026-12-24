import type { PivotItem, PivotQuery, UsagePivot } from '@/api/usagePivot'
import { PIVOT_EXPORT_ROWS } from '@/api/usagePivot'
import { decodeEntities } from '@/components/house/entities'
import { i18n } from '@/i18n'
import { abortableSleep, csvText, downloadText, exportCancelled, isRateLimited, RATE_LIMIT_MAX_HITS, rateLimitWait } from '@/utils/exportFile'
import { getZone } from '@/utils/serverZone'
import { dayText } from '@/utils/zoned'
import { safeFileName } from '@/views/dashboard/parts/rankingExport'
import { writeState, type PivotState } from './pivotState'

/**
 * The CSV export of 用量透视. A pivot read aggregates the whole filter in one answer whatever its page size, so the
 * export is one read of up to PIVOT_EXPORT_ROWS rows in the table's order: one snapshot, one Heavy token (the ranking
 * export's shape, views/dashboard/parts/rankingExport.ts). A 429 is waited out (Retry-After) and the read asked
 * again; RATE_LIMIT_MAX_HITS in a row end it with the rows of nothing — the server answered none.
 */

const t = (k: string): string => i18n.global.t(k)

/** What the running export shows: the rows it holds, the rows the server says matched, and the wait it is in. */
export interface PivotExportProgress {
  rows: number
  total: number | null
  /** Seconds left of a wait a 429 asked for; 0 while it reads. */
  wait: number
}

export interface PivotExportOptions {
  signal: AbortSignal
  onProgress?: (progress: PivotExportProgress) => void
  /** Called after each 429, with the seconds the wait takes. */
  onWait?: (seconds: number) => void
}

/** The read of an export: the whole filtered set, one page. */
export async function readPivotExport(load: (q: PivotQuery, signal: AbortSignal) => Promise<UsagePivot>, query: PivotQuery, opts: PivotExportOptions): Promise<UsagePivot> {
  const progress = (p: PivotExportProgress): void => opts.onProgress?.(p)
  for (let hits = 0; ; ) {
    if (opts.signal.aborted) throw exportCancelled()
    try {
      const res = await load({ ...query, page: 1, page_size: PIVOT_EXPORT_ROWS }, opts.signal)
      // The server may cap the page below what was asked: its own `page_size` says how many it reads.
      progress({ rows: res.items.length, total: res.total, wait: 0 })
      return res
    } catch (e) {
      if (opts.signal.aborted || !isRateLimited(e) || ++hits >= RATE_LIMIT_MAX_HITS) throw e
      const seconds = rateLimitWait(e)
      opts.onWait?.(seconds)
      progress({ rows: 0, total: null, wait: seconds })
      await abortableSleep(seconds * 1000, opts.signal)
      opts.onWait?.(0)
    }
  }
}

/** Whether the file holds fewer rows than matched. */
export const exportTruncated = (r: UsagePivot): boolean => r.items.length < r.total

/**
 * What an export was made for: the window, the facets, the listing dimension, the order, the keyword and the presence.
 * The page compares it with the state it is showing and aborts an export whose view has moved under it (the page's
 * paging is not part of it: the export reads one page of its own).
 */
export const signature = (s: PivotState): string => JSON.stringify(writeState({ ...s, page: 1 }))

/** A row's share as the file writes it: the fraction to six decimals (`0.123457`), not the table's percent. */
const share = (v: number): number => Math.round(v * 1e6) / 1e6
const num = (v: number | null): number | null => (v === null ? null : Math.round(v * 1e6) / 1e6)

type Cell = string | number | null

/** The file's columns, in the order the table and the design list them plus the numbers the table hides. */
const COLUMNS = [
  'rank', 'key', 'name', 'detail', 'appName', 'requests', 'deltaRequests', 'input', 'inputUncached', 'cacheCreation',
  'cacheRead', 'output', 'tokens', 'deltaTokens', 'tokenShare', 'requestShare', 'cost', 'deltaCost', 'costShare',
  'costPer1m', 'contextReuseRate', 'avgTokensPerRequest', 'tokenContribution', 'costContribution', 'dropped',
  'prevRank', 'prevRequests', 'prevTokens', 'prevCost'
] as const

/** One row's cells, in COLUMNS order; the nullable figures stay empty (csvCell writes them empty). */
function cells(r: PivotItem): Cell[] {
  return [
    r.rank || null,
    r.key,
    // a name comes from upstream, which escapes HTML entities on write
    decodeEntities(r.name),
    decodeEntities(r.detail),
    decodeEntities(r.app_name ?? ''),
    r.requests,
    r.delta_requests,
    r.total_input_tokens,
    r.input_tokens,
    r.cache_creation_tokens,
    r.cache_read_tokens,
    r.output_tokens,
    r.total_tokens,
    r.delta_tokens,
    share(r.token_share),
    share(r.request_share),
    r.cost,
    r.delta_cost,
    share(r.cost_share),
    num(r.cost_per_million_tokens),
    num(r.context_reuse_rate),
    num(r.avg_tokens_per_request),
    num(r.token_contribution),
    num(r.cost_contribution),
    t(r.dropped ? 'common.yes' : 'common.no'),
    r.prev.rank,
    r.prev.requests,
    r.prev.total_tokens,
    r.prev.cost
  ]
}

/** The CSV text (UTF-8 BOM, CRLF, formula-defused cells: utils/exportFile.ts). */
export function pivotCsv(data: UsagePivot): string {
  const head = COLUMNS.map((k) => t(`pivot.csv.${k}`))
  return csvText([head, ...data.items.map(cells)])
}

/** The longest facet text a file name takes (a model or application name is anything the keys were named). */
const LABEL_MAX = 60

/** The file's name: the dimension and the days of the window, then the facet labels it was narrowed by. */
export function pivotFileName(s: PivotState, data: UsagePivot, labels: string[]): string {
  const zone = getZone()
  const from = dayText(Date.parse(data.window.start), zone)
  const to = dayText(Date.parse(data.window.effective_end) - 1, zone)
  const where = [...labels.join('-')].slice(0, LABEL_MAX).join('')
  return safeFileName(`${t('pivot.exportFile')}-${t(`pivot.dim.${s.dim}`)}-${from}至${to}${where ? `-${where}` : ''}.csv`)
}

/** Hands the file to the browser. */
export const savePivotCsv = (filename: string, text: string): void => downloadText(filename, text)
