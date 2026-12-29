/**
 * What the CSV exports share (the call list's views/usage/usageExport.ts, the ranking's
 * views/dashboard/parts/rankingExport.ts): the cells, the file, and the wait of a read the rate limit refused.
 */

/**
 * A read answered 429: wait what `Retry-After` says (at most this long, and this long when the header is missing)
 * and read again, as upstream's own export does (frontend/src/views/user/UsageView.vue).
 */
export const RATE_LIMIT_MAX_WAIT_SECONDS = 60
/** This many 429 answers in a row for one read end the export. */
export const RATE_LIMIT_MAX_HITS = 5

export const exportCancelled = () => new DOMException('export cancelled', 'AbortError')

/** Resolves after `ms`; rejects with AbortError as soon as the signal aborts. */
export function abortableSleep(ms: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.reject(exportCancelled())
  return new Promise((resolve, reject) => {
    const onAbort = () => {
      clearTimeout(timer)
      reject(exportCancelled())
    }
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    signal.addEventListener('abort', onAbort, { once: true })
  })
}

export const isRateLimited = (e: unknown): boolean => (e as { status?: number } | null)?.status === 429

/** The seconds to wait after a 429 (`retry_after_seconds` of api/http.ts), from 1 to RATE_LIMIT_MAX_WAIT_SECONDS. */
export function rateLimitWait(e: unknown): number {
  const s = (e as { retry_after_seconds?: number } | null)?.retry_after_seconds
  return Math.min(Math.max(typeof s === 'number' && Number.isFinite(s) ? s : RATE_LIMIT_MAX_WAIT_SECONDS, 1), RATE_LIMIT_MAX_WAIT_SECONDS)
}

/** One cell: quoted when needed, and a leading = + - @ (spreadsheet formula) defused with an apostrophe. */
export function csvCell(v: string | number | null | undefined): string {
  if (v === null || v === undefined) return ''
  if (typeof v === 'number') return Number.isFinite(v) ? String(v) : ''
  const safe = /^[=+\-@\t\r]/.test(v) ? `'${v}` : v
  return /[",\n\r]/.test(safe) ? `"${safe.replace(/"/g, '""')}"` : safe
}

/** U+FEFF written as a code point: an editor or a tool that rewrites the source must not turn it into an invisible character. */
export const CSV_BOM = String.fromCodePoint(0xfeff)

/** The CSV text: UTF-8 BOM (so spreadsheets read the Chinese headers), CRLF line ends. */
export const csvText = (rows: Array<Array<string | number | null | undefined>>): string => `${CSV_BOM}${rows.map((r) => r.map(csvCell).join(',')).join('\r\n')}\r\n`

/** Some browsers cancel a download whose object URL is revoked before they have started reading it. */
const REVOKE_AFTER_MS = 10_000

/** Hands the text to the browser as a file download. */
export function downloadText(filename: string, text: string, type = 'text/csv;charset=utf-8'): void {
  downloadBlob(filename, new Blob([text], { type }))
}

/** Hands a blob (the server's streamed .zip) to the browser as a file download. */
export function downloadBlob(filename: string, blob: Blob): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), REVOKE_AFTER_MS)
}
