import type { UsageRecord } from '@/api/usageRecords'
import { decodeEntities } from '@/components/house/entities'
import { formatDateTime } from '@/components/house/format'
import { i18n } from '@/i18n'
import { abortableSleep, csvCell, csvText, downloadText, exportCancelled, isRateLimited, RATE_LIMIT_MAX_HITS, RATE_LIMIT_MAX_WAIT_SECONDS, rateLimitWait } from '@/utils/exportFile'
import { cacheUsage } from './cacheUsage'
import type { UsageExtraColumn, UsageSource } from './usageSource'
import { billingLabel, kindLabel, memberLabel } from './usageLabels'
import { outputRateCsv } from './usageLatency'

/**
 * Hard cap of an export. The list endpoint is limited to 60 heavy queries per user and minute by default
 * and the file is built in the browser; 20,000 rows are 20 requests of 1,000 and a few MB of text.
 * A bigger range is cut off at the cap and the file says so.
 */
export const EXPORT_ROW_CAP = 20000

/** A page answered 429: wait what `Retry-After` says and read the same page again (utils/exportFile.ts). */
export const EXPORT_RATE_LIMIT_MAX_WAIT_SECONDS = RATE_LIMIT_MAX_WAIT_SECONDS
/** This many 429 answers in a row for one page end the export with what was read so far. */
export const EXPORT_RATE_LIMIT_MAX_HITS = RATE_LIMIT_MAX_HITS
export { csvCell, downloadText }

export interface Collected {
  rows: UsageRecord[]
  /** More rows matched than the cap allowed. */
  capped: boolean
  /** The export ended early (rate limit, or a page that failed): `rows` are only the newest part of the set. */
  partial: boolean
  /** What ended it, when `partial`. */
  error?: unknown
}

export interface CollectOptions {
  cap?: number
  signal?: AbortSignal
  /** Called after each page with the rows so far and the total, when the source knows it. */
  onProgress?: (done: number, total: number | null) => void
  /** Called before each wait for the rate limit, with the seconds it will take. */
  onWait?: (seconds: number) => void
}

const cancelled = exportCancelled
const sleep = abortableSleep
const waitSeconds = rateLimitWait

/**
 * Pages through the filtered set with the source's own paging (page numbers or cursors), newest first.
 *
 * - Offset pages shift while new calls are recorded, so a row can come back on the next page: rows are
 *   de-duplicated by id.
 * - A source that fills its rows afterwards (`enrich`: the own list's response id and status) fills each page before
 *   it counts as read: a file never has a page without them. A page filled again after a 429 keeps what its first
 *   try was answered (`answered`): only the rest is asked.
 * - A 429 keeps what was read: the same page is read (or filled) again after the wait. When one page is refused
 *   EXPORT_RATE_LIMIT_MAX_HITS times in a row, or a page fails for any other reason (its filling included), the
 *   result is `partial` with the `error` and the pages read before it (or the error is thrown when nothing was read).
 */
export async function collectUsageRows<V>(source: UsageSource<V>, filters: V, opts: CollectOptions = {}): Promise<Collected> {
  const cap = opts.cap ?? EXPORT_ROW_CAP
  const size = Math.min(source.maxPageSize, cap)
  const signal = opts.signal ?? new AbortController().signal
  const rows: UsageRecord[] = []
  const seen = new Set<number>()
  /** Rows the server has handed out, repeats included: what offset paging has covered. */
  let fetched = 0
  let page = 1
  let cursor: string | null = null
  let total: number | null = null
  let more = true
  let hits = 0
  type Page = Awaited<ReturnType<UsageSource<V>['list']>>
  /** A page read whose filling failed with a 429: filled again after the wait, not read again. */
  let unfilled: Page | null = null
  /** What the filling of the page has been answered so far (handed in again on its retry). */
  let answered = new Map<string, unknown>()
  while (more && rows.length < cap) {
    if (signal.aborted) throw cancelled()
    let res: Page
    try {
      res = unfilled ?? (await source.list({ page, pageSize: size, cursor, sort: { by: 'created_at', order: 'desc' }, filters, signal }))
      if (source.enrich) {
        if (!unfilled) answered = new Map()
        unfilled = res
        res = { ...res, items: await source.enrich(res.items, signal, answered) }
        unfilled = null
      }
    } catch (e) {
      if (signal.aborted) throw e
      // Any failure that ends the export keeps what was read: the caller offers it as an incomplete file
      // and shows `error`. With nothing read there is nothing to offer, and the failure is the result.
      if (!isRateLimited(e) || ++hits >= EXPORT_RATE_LIMIT_MAX_HITS) {
        if (rows.length === 0) throw e
        return { rows: rows.slice(0, cap), capped: false, partial: true, error: e }
      }
      const seconds = waitSeconds(e)
      opts.onWait?.(seconds)
      await sleep(seconds * 1000, signal)
      continue
    }
    hits = 0
    fetched += res.items.length
    for (const r of res.items) {
      if (seen.has(r.id)) continue
      seen.add(r.id)
      rows.push(r)
    }
    if (typeof res.total === 'number') total = res.total
    opts.onProgress?.(Math.min(rows.length, cap), total === null ? null : Math.min(total, cap))
    if (source.paging === 'cursor') {
      cursor = res.nextCursor ?? null
      more = cursor !== null
    } else {
      more = res.items.length === size && (total === null || fetched < total)
      page++
    }
  }
  const capped = rows.length > cap || (rows.length >= cap && more)
  return { rows: rows.slice(0, cap), capped, partial: false }
}

/** The time of a record as the pages show it (to the second, local); a value that is not a time is written as it came. */
const localTime = (iso: string): string => formatDateTime(iso) || iso

/** 客户端中断 as a cell: 是 / 否, empty when GateX did not record it. */
const abortedCell = (r: UsageRecord): string =>
  r.client_aborted == null ? '' : i18n.global.t(r.client_aborted ? 'common.yes' : 'common.no')


/** What an extra column writes after the time: its header key and its cell(s). (`response` goes next to the request id.) */
const EXTRA: Record<Exclude<UsageExtraColumn, 'response'>, { head: string[]; cells: (r: UsageRecord) => Array<string | number> }> = {
  member: { head: ['member', 'memberEmail'], cells: (r) => [r.member ? memberLabel(r.member) : '', r.member?.email ?? ''] },
  team: { head: ['team'], cells: (r) => [r.team ? `${r.team.name}（${r.team.code}）` : ''] },
  // The person and team when GateX knows the upstream user, and always the upstream address. A row whose
  // resolve request failed says 未解析 (an empty cell would read as "this user is nobody in GateX").
  user: {
    head: ['who', 'whoEmail', 'whoTeam', 'user'],
    cells: (r) => [r.who?.name ?? (r.whoFailed ? i18n.global.t('usage.unresolved') : ''), r.who?.email ?? '', r.who ? `${r.who.team_name}（${r.who.team_code}）` : '', r.user?.email ?? '']
  },
  account: { head: ['account', 'upstreamModel'], cells: (r) => [r.account?.name ?? '', r.upstream_model ?? ''] }
}

/**
 * The CSV text (UTF-8 BOM so spreadsheets read the Chinese headers), CRLF line ends. `columns` are the
 * source's extra columns: member / team / user / account written after the time, `response` (the response id, the
 * status code and 客户端中断: 是 / 否, empty when not recorded) after the request id.
 */
export function usageCsv(rows: UsageRecord[], columns: UsageExtraColumn[] = []): string {
  const t = (k: string) => i18n.global.t(`usage.csv.${k}`)
  const extra = columns.filter((c): c is Exclude<UsageExtraColumn, 'response'> => c !== 'response')
  const response = columns.includes('response')
  const head = [
    'time',
    ...extra.flatMap((c) => EXTRA[c].head),
    'requestId',
    ...(response ? ['responseId', 'statusCode', 'clientAborted'] : []),
    // the Token columns in the drawer's order: the input, its parts, then the output
    'model', 'key', 'group', 'kind', 'billing', 'totalInput', 'input', 'cacheCreate', 'cacheRead', 'output', 'cost', 'actualCost', 'rate', 'firstToken', 'duration', 'outputRate'
  ].map(t)
  const lines = rows.map((r) => {
    // The stored input is the part outside the cache (cacheUsage.ts): 总输入 is it plus the cache read and written.
    const cache = cacheUsage(r)
    return [
      localTime(r.created_at),
      ...extra.flatMap((c) => EXTRA[c].cells(r)),
      r.request_id,
      ...(response ? [r.response_id ?? '', r.status_code ?? '', abortedCell(r)] : []),
      r.model,
      // Key names are stored html-escaped (entities.ts); the file gets the name as it was typed.
      r.api_key ? decodeEntities(r.api_key.name) : r.api_key_id,
      r.group?.name ?? '',
      kindLabel(r),
      billingLabel(r),
      cache.total,
      cache.uncached,
      cache.write,
      cache.read,
      r.output_tokens,
      r.total_cost,
      r.actual_cost,
      r.rate_multiplier,
      r.first_token_ms,
      r.duration_ms,
      outputRateCsv(r)
    ]
  })
  return csvText([head, ...lines])
}
