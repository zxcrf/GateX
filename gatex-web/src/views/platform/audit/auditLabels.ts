import type { AuditRun, AuditSource, AuditVerdict } from '@/api/usageAudit'

type Tone = 'danger' | 'warning' | 'success' | 'brand' | 'neutral'

export const STATUS_TONE: Record<AuditRun['status'], Tone> = { queued: 'neutral', running: 'brand', done: 'success', failed: 'danger', cancelled: 'neutral' }
export const VERDICT_TONE: Record<AuditVerdict, Tone> = { farming: 'danger', suspicious: 'warning', legit: 'success', error: 'neutral' }

/** How often the run list is read again while a run moves (tests shorten it). */
export const auditPoll = { ms: 5000 }

/** A run that is still moving (the page polls while one is). */
export const unfinished = (r: AuditRun): boolean => r.status === 'queued' || r.status === 'running'

const pad = (n: number) => String(n).padStart(2, '0')
/** `YYYY-MM-DDTHH:mm:ss` on the browser's clock: what the call list's time filter reads from the address. */
const local = (ms: number): string => {
  const d = new Date(ms)
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

/** The platform call list on one request: its id, an hour either side of its time. */
export function callLink(sample: AuditSource['samples'][number]): string {
  const at = Date.parse(sample.at)
  const q = new URLSearchParams({ time_from: local(at - 3600000), time_to: local(at + 3600000), request: sample.id })
  return `/usage/all?${q.toString()}`
}

/**
 * The platform call list on the calls the audit judged farming or suspicious (审计结论 刷量或可疑) over a run's
 * window, ten minutes past its end (a call's usage row is written as the call ends).
 */
export function verdictCallsLink(run: Pick<AuditRun, 'window_start' | 'window_end'>): string {
  const q = new URLSearchParams({ time_from: local(Date.parse(run.window_start)), time_to: local(Date.parse(run.window_end) + 600000), audit: 'flagged' })
  return `/usage/all?${q.toString()}`
}

/** `62%`, `0.4%`, `<0.1%` */
export function shareText(x: number): string {
  const p = x * 100
  if (p > 0 && p < 0.1) return '<0.1%'
  return p >= 10 ? `${Math.round(p)}%` : `${p.toFixed(1).replace(/\.0$/, '')}%`
}

/** A day (`YYYY-MM-DD`, the browser's) at 00:00 as an instant. */
export function dayStartMs(day: string): number {
  const [y, m, d] = day.split('-').map(Number)
  return new Date(y, m - 1, d).getTime()
}

/** The day `n` calendar days after `day` (`YYYY-MM-DD`; a day of 23 or 25 hours counts as one). */
export function addDays(day: string, n: number): string {
  const [y, m, d] = day.split('-').map(Number)
  return dayOf(new Date(y, m - 1, d + n).getTime())
}

/** `YYYY-MM-DD` of an instant on the browser's clock. */
export function dayOf(ms: number): string {
  const d = new Date(ms)
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

/**
 * A run's window: whole days of the browser's clock read as days (`2026-12-02`, `2026-11-25 ～ 2026-12-01`; the end
 * is exclusive), anything else with its times.
 */
export function windowText(start: string, end: string, dateTime: (iso: string) => string): string {
  const s = Date.parse(start)
  const e = Date.parse(end)
  const midnight = (ms: number) => {
    const d = new Date(ms)
    return d.getHours() === 0 && d.getMinutes() === 0 && d.getSeconds() === 0 && d.getMilliseconds() === 0
  }
  if (midnight(s) && midnight(e) && e > s) {
    const last = dayOf(e - 1)
    return last === dayOf(s) ? last : `${dayOf(s)} ～ ${last}`
  }
  return `${dateTime(start)} ～ ${dateTime(end)}`
}
