/**
 * Wall-clock time in a named IANA zone, without a date library. The dashboards run on the SERVER's zone (the one
 * upstream cuts its days in and keys its buckets by), whatever the browser's zone is: an instant is a `Date`/ms as
 * always, and these functions say what the wall clock of a zone shows at it, and which instant a wall time is.
 */

export interface Wall {
  y: number
  mo: number
  d: number
  h: number
  mi: number
}

const formats = new Map<string, Intl.DateTimeFormat>()
function formatOf(zone: string): Intl.DateTimeFormat {
  let f = formats.get(zone)
  if (!f) {
    f = new Intl.DateTimeFormat('en-US', { timeZone: zone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric' })
    formats.set(zone, f)
  }
  return f
}

export function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

/** Whether the runtime knows `zone` as an IANA time zone. */
export function isZone(zone: unknown): zone is string {
  if (typeof zone !== 'string' || zone === '') return false
  try {
    formatOf(zone)
    return true
  } catch {
    return false
  }
}

/** What the wall clock of `zone` shows at the instant `ms`. */
export function wallOf(ms: number, zone: string): Wall {
  const v: Record<string, number> = {}
  for (const p of formatOf(zone).formatToParts(new Date(ms))) if (p.type !== 'literal') v[p.type] = Number(p.value)
  return { y: v.year, mo: v.month, d: v.day, h: v.hour === 24 ? 0 : v.hour, mi: v.minute }
}

/** Milliseconds the wall clock of `zone` is ahead of UTC at the instant `ms` (to the minute). */
export function offsetAt(ms: number, zone: string): number {
  const w = wallOf(ms, zone)
  return Date.UTC(w.y, w.mo - 1, w.d, w.h, w.mi) - Math.floor(ms / 60_000) * 60_000
}

/**
 * The instant at which the wall clock of `zone` shows y-mo-d h:mi. Month, day, hour and minute may overflow
 * (day 32 is the next month's first): they are normalised as the calendar does. A wall time that happens twice
 * (clocks set back) is its first instant; one that does not happen (clocks set forward) is the instant after the gap.
 */
export function wallToMs(y: number, mo: number, d: number, h: number, mi: number, zone: string): number {
  const guess = Date.UTC(y, mo - 1, d, h, mi)
  const first = guess - offsetAt(guess, zone)
  return guess - offsetAt(first, zone)
}

const pad = (n: number): string => String(n).padStart(2, '0')

/** `2026-11-20` of an instant in `zone`. */
export function dayText(ms: number, zone: string): string {
  const w = wallOf(ms, zone)
  return `${w.y}-${pad(w.mo)}-${pad(w.d)}`
}

/** `2026-11-20T14:30` (an `<input type="datetime-local">` value) of an instant in `zone`. */
export function inputText(ms: number, zone: string): string {
  const w = wallOf(ms, zone)
  return `${w.y}-${pad(w.mo)}-${pad(w.d)}T${pad(w.h)}:${pad(w.mi)}`
}

/**
 * `2026-11-20T14:30:00+08:00`: the minute of an instant as RFC 3339 with the offset `zone` has at that instant. Unlike
 * the wall clock alone it names one instant even where the clock is set back and shows the same time twice.
 */
export function rfc3339Text(ms: number, zone: string): string {
  const at = Math.floor(ms / 60_000) * 60_000
  const minutes = Math.round(offsetAt(at, zone) / 60_000)
  const abs = Math.abs(minutes)
  return `${inputText(at, zone)}:00${minutes < 0 ? '-' : '+'}${pad(Math.floor(abs / 60))}:${pad(abs % 60)}`
}

/**
 * `2026-11-20 14:30:05`: the time of a record in `zone`, to the second. Zone offsets are whole minutes, so the second
 * is the instant's own.
 */
export function secondText(ms: number, zone: string): string {
  const s = ((Math.floor(ms / 1000) % 60) + 60) % 60
  return `${inputText(ms, zone).replace('T', ' ')}:${pad(s)}`
}

/** The instant a `YYYY-MM-DD[T ]HH:mm` (or a bare date, midnight) names in `zone`; null when it is not a real wall time. */
export function parseWall(text: string | null | undefined, zone: string): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2}))?$/.exec(String(text ?? ''))
  if (!m) return null
  const [y, mo, d, h, mi] = [Number(m[1]), Number(m[2]), Number(m[3]), Number(m[4] ?? 0), Number(m[5] ?? 0)]
  const ms = wallToMs(y, mo, d, h, mi, zone)
  const w = wallOf(ms, zone)
  // The calendar normalises 02-30 to 03-02: that is not what was typed.
  return w.y === y && w.mo === mo && w.d === d && w.h === h && w.mi === mi ? ms : null
}

/** `UTC+8`, `UTC-5`, `UTC+5:30` for `zone` at the instant `ms`. */
export function offsetLabel(zone: string, ms = Date.now()): string {
  const minutes = Math.round(offsetAt(ms, zone) / 60_000)
  const sign = minutes < 0 ? '-' : '+'
  const abs = Math.abs(minutes)
  return `UTC${sign}${Math.floor(abs / 60)}${abs % 60 ? `:${pad(abs % 60)}` : ''}`
}
