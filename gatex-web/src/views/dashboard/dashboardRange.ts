/**
 * The window of the dashboards and its conversion to what each backend reads. EVERYTHING here is in the dashboard's
 * zone (utils/serverZone.ts: the server's), never the browser's: the preset "today", the hour a bucket belongs to,
 * the day an end falls in. Instants are plain `Date`s; only their reading as wall-clock text is zoned.
 *
 * One page window is [start, end), to the minute. The two backends read it differently:
 *  - GateX's dashboard reads (api/dashboardAdmin.ts) take the window as it is: `start_time`, `end_time`, half-open.
 *  - upstream's trend reads (api/adminDashboard.ts) take WHOLE DAYS, `start_date` and `end_date`, the end day
 *    INCLUDED (handler/admin/dashboard_handler.go parseTimeRange: end = date + 24h).
 * So 11-20 00:00 ~ 11-21 00:00 is `start_time=2026-11-20T00:00:00+08:00 end_time=2026-11-21T00:00:00+08:00` for GateX and
 * `start_date=2026-11-20 end_date=2026-11-20` for upstream: the last instant of the window is the day before
 * its end. Where upstream's answer is hourly, `windowTrend` cuts it back to the window's hours.
 *
 * The buckets of a trend are days, hours (a window of at most 7 days) or minutes (at most 24 hours), keyed
 * `YYYY-MM-DD`, `YYYY-MM-DD HH:00`, `YYYY-MM-DD HH:mm` on the server's clock (`bucketKeys`).
 */
import type { LocationQuery } from 'vue-router'
import { getZone } from '@/utils/serverZone'
import { dayText, inputText, parseWall, rfc3339Text, wallOf, wallToMs } from '@/utils/zoned'

export type Granularity = 'minute' | 'hour' | 'day'

export interface DashRange {
  start: Date
  end: Date
  /** The last 1, 6 or 24 hours up to now: refreshing moves it (`range=1h`, `6h`, `24h` in the address). */
  rolling: boolean
  /** The end is "now" (today so far, the last 7 days, a picked range ending today): refreshing moves it to the new now. */
  open?: boolean
  /** The quick range it came from (a window from `presetRange`): it is named in the address, and a refresh re-computes it. */
  preset?: PresetKey
}

/** GateX: a window longer than this is a 400 GATEX_RANGE_TOO_LARGE. */
export const MAX_RANGE_DAYS = 93
/** GateX: an hourly read over more than this is a 400 GATEX_HOURLY_RANGE_TOO_LARGE. */
export const HOURLY_MAX_DAYS = 7
/** GateX: a read by the minute over more than this is a 400 GATEX_MINUTE_RANGE_TOO_LARGE. */
export const MINUTE_MAX_HOURS = 24
/** A window picked by hand of at most this many hours opens by the minute, of at most HOUR_DEFAULT_DAYS by the hour (`defaultGranularity`). */
export const MINUTE_DEFAULT_HOURS = 6
export const HOUR_DEFAULT_DAYS = 2

const MINUTE = 60_000
const HOUR = 3_600_000
const DAY = 86_400_000

/** The minute of an instant (zone offsets are whole minutes: it is the wall clock's minute in every zone). */
const minuteOf = (d: Date): Date => new Date(Math.floor(d.getTime() / MINUTE) * MINUTE)
/** The first instant of the day, or the hour, of `ms` on the wall clock of the dashboard's zone. */
export function startOfDay(ms: number): number {
  const w = wallOf(ms, getZone())
  return wallToMs(w.y, w.mo, w.d, 0, 0, getZone())
}
export function startOfHour(ms: number): number {
  const w = wallOf(ms, getZone())
  return wallToMs(w.y, w.mo, w.d, w.h, 0, getZone())
}
/** `ms` moved by whole days on the wall clock (a day is 23 or 25 hours across a clock change). */
export function addDays(ms: number, n: number): number {
  const w = wallOf(ms, getZone())
  return wallToMs(w.y, w.mo, w.d + n, w.h, w.mi, getZone())
}

/** `2026-11-20T14:30` of a Date on the wall clock of the dashboard's zone (the value of an `<input type="datetime-local">`). */
export const localInput = (d: Date): string => inputText(d.getTime(), getZone())

/** A `YYYY-MM-DDTHH:mm` (or with a space) in the dashboard's zone as a Date; null when it is not one. */
export function parseLocal(text: string | null | undefined): Date | null {
  const ms = /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}$/.test(String(text ?? '')) ? parseWall(text, getZone()) : null
  return ms === null ? null : new Date(ms)
}

export const PRESETS = ['last1h', 'last6h', 'today', 'yesterday', 'last24h', 'last7d', 'last14d', 'last30d', 'thisMonth', 'lastMonth'] as const
export type PresetKey = (typeof PRESETS)[number]

/** The rolling quick ranges and their length in hours. */
const ROLLING: Array<[PresetKey, number]> = [
  ['last1h', 1],
  ['last6h', 6],
  ['last24h', 24]
]
/** The rolling quick range a window of `ms` is (1, 6 or 24 hours), if any. */
const rollingKeyOf = (ms: number): PresetKey | undefined => ROLLING.find(([, h]) => h * HOUR === ms)?.[0]

/** The last `hours` (1, 6 or 24) up to now, to the minute; refreshing moves it. */
export function rollingRange(now = new Date(), hours: 1 | 6 | 24 = 24): DashRange {
  const end = minuteOf(now)
  const len = hours * HOUR
  return { start: new Date(end.getTime() - len), end, rolling: true, open: true, preset: rollingKeyOf(len) }
}

/**
 * AIStack's eight presets (dashboard-new/page.tsx DATE_RANGE_PRESETS) and the last hour and six hours; a day that is
 * over ends at the next midnight.
 */
export function presetRange(key: PresetKey, now = new Date()): DashRange {
  const today = startOfDay(now.getTime())
  // An open window is never empty: in the first minute of the day "today" is that minute.
  const end = new Date(Math.max(minuteOf(now).getTime(), today + MINUTE))
  const fixed = (start: number, stop: Date): DashRange => ({ start: new Date(start), end: stop, rolling: false, preset: key, open: stop === end })
  const w = wallOf(now.getTime(), getZone())
  const monthStart = (offset: number): number => wallToMs(w.y, w.mo + offset, 1, 0, 0, getZone())
  switch (key) {
    case 'last1h':
      return rollingRange(now, 1)
    case 'last6h':
      return rollingRange(now, 6)
    case 'today':
      return fixed(today, end)
    case 'yesterday':
      return fixed(addDays(today, -1), new Date(today))
    case 'last24h':
      return rollingRange(now)
    case 'last7d':
      return fixed(addDays(today, -6), end)
    case 'last14d':
      return fixed(addDays(today, -13), end)
    case 'last30d':
      return fixed(addDays(today, -29), end)
    case 'thisMonth':
      return fixed(monthStart(0), end)
    case 'lastMonth':
      return fixed(monthStart(-1), new Date(monthStart(0)))
  }
}

/**
 * What is wrong with a window: given the clock, its start is later than now (the fields: a window that has not begun);
 * its end is not after its start; or it is longer than the backend answers for.
 */
export function rangeIssue(r: Pick<DashRange, 'start' | 'end'>, now?: Date): '' | 'future' | 'order' | 'long' {
  if (now && r.start.getTime() > now.getTime()) return 'future'
  const ms = r.end.getTime() - r.start.getTime()
  if (!Number.isFinite(ms) || ms <= 0) return 'order'
  return ms > MAX_RANGE_DAYS * DAY ? 'long' : ''
}

type Window = Pick<DashRange, 'start' | 'end'> & Partial<Pick<DashRange, 'preset'>>
const lengthOf = (r: Window): number => r.end.getTime() - r.start.getTime()

/** Whether a window can be read in buckets of `g`: minutes up to 24 hours, hours up to 7 days, days always. */
export function granularityAllowed(g: Granularity, r: Window): boolean {
  if (g === 'minute') return lengthOf(r) <= MINUTE_MAX_HOURS * HOUR
  if (g === 'hour') return lengthOf(r) <= HOURLY_MAX_DAYS * DAY
  return true
}
/** An hourly read is possible for a window of at most 7 days. */
export const hourlyAllowed = (r: Window): boolean => granularityAllowed('hour', r)
/** A read by the minute is possible for a window of at most 24 hours. */
export const minuteAllowed = (r: Window): boolean => granularityAllowed('minute', r)

/** The granularity each quick range opens with: the last hour or six by the minute, a day by the hour, a week or more by the day. */
const PRESET_GRANULARITY: Record<PresetKey, Granularity> = {
  last1h: 'minute',
  last6h: 'minute',
  today: 'hour',
  yesterday: 'hour',
  last24h: 'hour',
  last7d: 'day',
  last14d: 'day',
  last30d: 'day',
  thisMonth: 'day',
  lastMonth: 'day'
}

/**
 * The granularity a window opens with: a quick range its own (`PRESET_GRANULARITY`: 今日 by the hour even before 06:00,
 * 近 7 天 by the day); any other window by its length: minutes for at most 6 hours, hours for at most 2 days, days beyond.
 */
export function defaultGranularity(r: Window): Granularity {
  if (r.preset) return PRESET_GRANULARITY[r.preset]
  const ms = lengthOf(r)
  return ms <= MINUTE_DEFAULT_HOURS * HOUR ? 'minute' : ms <= HOUR_DEFAULT_DAYS * DAY ? 'hour' : 'day'
}

/** The granularity a window is read with after a change of window that names none: the one shown while the window allows it, else the window's default. */
export const fitGranularity = (g: Granularity, r: Window): Granularity => (granularityAllowed(g, r) ? g : defaultGranularity(r))

/**
 * The granularity for a window picked by hand: the window's default when it is of another kind than the one before
 * (a few hours after a day, a day after a week: its own default), else the one shown, while it is allowed. A
 * granularity chosen for a window survives a small change of that window.
 */
export function granularityFor(next: Window, prev: Window, current: Granularity): Granularity {
  return defaultGranularity(next) === defaultGranularity(prev) ? fitGranularity(current, next) : defaultGranularity(next)
}

/** The granularity of an address (`granularity=minute|hour|day`) when the window allows it, else the window's default. */
export function granularityFromQuery(v: unknown, r: Window): Granularity {
  const g = String(Array.isArray(v) ? v[0] : (v ?? '')).trim()
  return (g === 'minute' || g === 'hour' || g === 'day') && granularityAllowed(g, r) ? g : defaultGranularity(r)
}

/**
 * GateX's reads: the window as it is, each end RFC 3339 with the zone's offset (`2026-11-20T09:00:00+08:00`), to the
 * minute. The wall clock alone is ambiguous where the clock is set back: the last hour at the second 01:30 of a
 * fall-back night would be `01:30 ~ 01:30`.
 */
export function gatexWindow(r: Pick<DashRange, 'start' | 'end'>): { start_time: string; end_time: string } {
  return { start_time: rfc3339Text(r.start.getTime(), getZone()), end_time: rfc3339Text(r.end.getTime(), getZone()) }
}

/** Upstream's reads: whole days; the end day is the day of the last instant of the window. */
export function upstreamDays(r: Pick<DashRange, 'start' | 'end'>): { start_date: string; end_date: string } {
  return { start_date: dayText(r.start.getTime(), getZone()), end_date: dayText(r.end.getTime() - 1, getZone()) }
}

/** How a quick range is written in the address: `range=today`. */
const RANGE_TOKENS: Record<PresetKey, string> = {
  last1h: '1h',
  last6h: '6h',
  today: 'today',
  yesterday: 'yesterday',
  last24h: '24h',
  last7d: '7d',
  last14d: '14d',
  last30d: '30d',
  thisMonth: 'month',
  lastMonth: 'lastmonth'
}

/**
 * The window as every dashboard page keeps it in its address: a quick range by its name (`range=today`, `7d`, `1h` ...: it is
 * read again from the clock when the address is opened, so it never replays a frozen end), any other window by its start and end.
 */
export function rangeQuery(r: DashRange): { range?: string; start?: string; end?: string } {
  if (r.preset) return { range: RANGE_TOKENS[r.preset] }
  const rolling = r.rolling ? rollingKeyOf(lengthOf(r)) : undefined
  if (rolling) return { range: RANGE_TOKENS[rolling] }
  // An open window (a picked range ending today) is its start alone: it is read up to now when the address is opened.
  return r.open ? { start: localInput(r.start) } : { start: localInput(r.start), end: localInput(r.end) }
}

/** A drill-down names its window the same way. */
export const drillRangeQuery = rangeQuery

/** A window from an address; an absent or unusable one is today so far (AIStack opens on 今日). */
export function rangeFromQuery(q: LocationQuery, now = new Date()): DashRange {
  const first = (v: unknown): string => String(Array.isArray(v) ? v[0] : (v ?? ''))
  const named = PRESETS.find((p) => RANGE_TOKENS[p] === first(q.range))
  if (named) return presetRange(named, now)
  const start = parseLocal(first(q.start))
  // A start alone is the open window from it to now (a start in the future, or one too far back, is not a window).
  if (start && !first(q.end)) {
    const open = { start, end: new Date(Math.max(minuteOf(now).getTime(), start.getTime() + MINUTE)), rolling: false, open: true }
    return start.getTime() <= now.getTime() && !rangeIssue(open) ? open : presetRange('today', now)
  }
  const end = parseLocal(first(q.end))
  if (!start || !end || rangeIssue({ start, end })) return presetRange('today', now)
  return { start, end, rolling: false }
}

/** A window picked by hand is a rolling one again when it is exactly the last 1, 6 or 24 hours up to now; `open`: its end is now. */
export function pickedRange(start: Date, end: Date, now = new Date(), open = false): DashRange {
  const rolling = rollingKeyOf(end.getTime() - start.getTime()) !== undefined && Math.abs(now.getTime() - end.getTime()) < MINUTE
  return { start, end, rolling, ...(open ? { open } : {}) }
}

/**
 * The window of the two fields of the filter bar (instants, already on the hour where the hand picked them): from the
 * start to the end; an end at or after now runs up to now (an open window, never empty). A start in the future is no
 * window (its end is its start: 'order').
 */
export function fieldRange(start: Date, end: Date, now = new Date()): DashRange {
  const nowMinute = minuteOf(now).getTime()
  if (start.getTime() > now.getTime()) return pickedRange(start, start, now)
  const open = end.getTime() >= nowMinute
  return pickedRange(start, open ? new Date(Math.max(nowMinute, start.getTime() + MINUTE)) : end, now, open)
}

/** `YYYY-MM-DD HH:00` (an hour bucket key of upstream's trend, in the dashboard's zone) as the start of that hour; null for any other key. */
function hourKey(key: string): number | null {
  return /^\d{4}-\d{2}-\d{2} \d{2}:00$/.test(key) ? parseWall(key, getZone()) : null
}

/**
 * Upstream's hourly trend covers whole days; the buckets of the window are those whose hour starts at or after the
 * hour the window starts in (that first hour is kept whole) and before the end. A daily trend is whole days and stays so.
 */
export function windowTrend<T extends { date: string }>(points: T[], r: Pick<DashRange, 'start' | 'end'>): T[] {
  const first = startOfHour(r.start.getTime())
  return points.filter((p) => {
    const t = hourKey(p.date)
    return t === null || (t >= first && t < r.end.getTime())
  })
}

/** The minutes of the last window asked (1440 wall-clock readings are not free, and every chart of a page asks for the same grid). */
let minuteMemo: { at: string; keys: string[] } | null = null

/** Every minute key of [start, end) on the zone's clock; a minute the clock shows twice (set back) is one key, at its first place. */
function minuteKeys(start: number, end: number, zone: string): string[] {
  const at = `${start}~${end}~${zone}`
  if (minuteMemo?.at === at) return minuteMemo.keys
  const keys: string[] = []
  const seen = new Set<string>()
  // 24 hours are 1440 minutes; the bound only stops a window that should not be read by the minute at all.
  for (let t = Math.floor(start / MINUTE) * MINUTE; t < end && keys.length < MINUTE_MAX_HOURS * 60 + 60; t += MINUTE) {
    const k = inputText(t, zone).replace('T', ' ')
    if (seen.has(k)) continue
    seen.add(k)
    keys.push(k)
  }
  minuteMemo = { at, keys }
  return keys
}

/**
 * Every bucket key of the window, in order: the grid a trend is drawn on (a bucket without rows is empty, not missing).
 * A day `YYYY-MM-DD`, an hour `YYYY-MM-DD HH:00`, a minute `YYYY-MM-DD HH:mm`, all on the server's clock, as GateX's
 * and upstream's TO_CHAR write them. The first bucket is the one the start falls in; the end is exclusive.
 */
export function bucketKeys(r: Pick<DashRange, 'start' | 'end'>, granularity: Granularity): string[] {
  const keys: string[] = []
  const zone = getZone()
  const lastInstant = r.end.getTime() - 1
  if (granularity === 'minute') return minuteKeys(r.start.getTime(), r.end.getTime(), zone)
  if (granularity === 'day') {
    for (let d = startOfDay(r.start.getTime()); d <= lastInstant && keys.length < 400; d = addDays(d, 1)) keys.push(dayText(d, zone))
    return keys
  }
  // An hour the clock shows twice (set back) is one key, at its first place, as for minutes.
  const seen = new Set<string>()
  for (let t = startOfHour(r.start.getTime()); t <= lastInstant && keys.length < 400; t += HOUR) {
    const k = `${dayText(t, zone)} ${String(wallOf(t, zone).h).padStart(2, '0')}:00`
    if (seen.has(k)) continue
    seen.add(k)
    keys.push(k)
  }
  return keys
}

/**
 * A bucket key as an axis writes it: a day `11-20`, an hour `11-20 14:00`; a minute `14:05`, or `11-20 14:05` where the
 * window spans more than one day (`multiDay`). Without a granularity a key loses its year only (`11-20 14:00`); any text
 * that is not a `YYYY-MM-DD…` is left alone.
 */
export function bucketLabel(key: string, granularity?: Granularity, multiDay = true): string {
  if (granularity === 'minute' && !multiDay && /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/.test(key)) return key.slice(11)
  return /^\d{4}-\d{2}-\d{2}/.test(key) ? key.slice(5) : key
}

/** Whether the keys of a grid fall on more than one day. */
export const spansDays = (keys: string[]): boolean => keys.length > 1 && keys[0].slice(0, 10) !== keys[keys.length - 1].slice(0, 10)

/** The axis labels of a grid: minutes carry their day only when the grid spans several days. */
export function bucketLabels(keys: string[], granularity: Granularity): string[] {
  const multiDay = spansDays(keys)
  return keys.map((k) => bucketLabel(k, granularity, multiDay))
}

export interface PreviousWindow {
  start: Date
  end: Date
  /**
   * How AIStack names it: `sameTime` (较昨日同期: today so far against yesterday up to the same time), `previousDay` (较前一日: one
   * whole day), `previousSame` (较上期同期: several days, the last one partial), `previous` (较上期: whole days, or a window from some minute).
   */
  label: 'sameTime' | 'previousDay' | 'previousSame' | 'previous'
}

/**
 * Whether a window is one of days: from a midnight to a midnight, or to now (today so far, the last 7 days). A rolling
 * window never is (GateX's own kind, whatever hour it starts at). The comparison (`previousWindow`) and the arrows
 * (`shiftRange`) both go by the days such a window spans, and by its own length for any other: 较上期 is where ‹ goes.
 */
function ofDays(r: Pick<DashRange, 'start' | 'end'> & Partial<Pick<DashRange, 'rolling' | 'open'>>): boolean {
  const s = r.start.getTime()
  return !r.rolling && startOfDay(s) === s && (startOfDay(r.end.getTime()) === r.end.getTime() || !!r.open)
}

/**
 * The window the figures of `r` are compared with, exactly comparable: the same length, the same alignment.
 *  - A window of days (`ofDays`) spans N whole days, the last one partial when it runs to now: it is moved back N days on the
 *    wall clock, both ends (today so far is yesterday up to the same time; yesterday, the day before; the last 7 days, the 7
 *    before, up to the same time of day).
 *  - Any other window (a rolling one, some hours, a part of a past day) is the same length straight before its start:
 *    the window ‹ goes to.
 * GateX's reads take both to the minute, so nothing is approximate.
 */
export function previousWindow(r: Pick<DashRange, 'start' | 'end'> & Partial<Pick<DashRange, 'rolling' | 'open'>>): PreviousWindow {
  const s = r.start.getTime()
  const e = r.end.getTime()
  if (ofDays(r)) {
    const days = Math.max(1, bucketKeys(r, 'day').length)
    const partial = e !== addDays(s, days)
    // "同期" is for a window that runs to now; a part of a past day (an old address) is only 较上期.
    const label = days === 1 ? (!partial ? 'previousDay' : r.open ? 'sameTime' : 'previous') : partial && r.open ? 'previousSame' : 'previous'
    return { start: new Date(addDays(s, -days)), end: new Date(addDays(e, -days)), label }
  }
  return { start: new Date(s - (e - s)), end: new Date(s), label: 'previous' }
}

/**
 * The window of a refresh: the rolling one and a quick range are computed again from the clock (today after midnight is the new
 * today); any other open window (a picked range ending today) keeps its start and its end moves to now, so across midnight it
 * grows; a window that would pass the 93 days the backend answers for loses its first days instead (the longest window that
 * still ends now). A closed one stays. The caller sets it like any change of window (`setRange`: hours only up to 7 days).
 */
export function refreshedRange(r: DashRange, now = new Date()): DashRange {
  if (r.preset) return presetRange(r.preset, now)
  if (r.rolling) return presetRange(rollingKeyOf(lengthOf(r)) ?? 'last24h', now)
  if (!r.open) return r
  const end = new Date(Math.max(minuteOf(now).getTime(), r.start.getTime() + MINUTE))
  const grown = { ...r, end }
  if (rangeIssue(grown) !== 'long') return grown
  return { ...grown, start: new Date(addDays(startOfDay(end.getTime()), -(MAX_RANGE_DAYS - 1))) }
}

/**
 * The window one period earlier (`-1`) or later (`1`), the arrows of the filter bar. A window of days (`ofDays`: from
 * midnight to a midnight, or to now: today so far, the last 7 days) moves by the days it spans (a partial last day gives
 * way to the whole days before; later it is cut at now); any other window (a rolling one, some hours, a part of a past
 * day) moves by its own length, back to its comparison (`previousWindow`); one that runs to now, back by its length up
 * to whole hours. Later than now there is nothing: null (the arrow is disabled).
 */
export function shiftRange(r: DashRange, dir: -1 | 1, now = new Date()): DashRange | null {
  const s = r.start.getTime()
  const e = r.end.getTime()
  const nowMinute = minuteOf(now).getTime()
  if (ofDays(r)) {
    const days = Math.max(1, bucketKeys(r, 'day').length)
    if (dir < 0) return pickedRange(new Date(addDays(s, -days)), new Date(s), now)
    const start = addDays(s, days)
    if (start >= nowMinute) return null
    const end = Math.min(addDays(start, days), nowMinute)
    return pickedRange(new Date(start), new Date(end), now, end === nowMinute)
  }
  // Back from a window that runs to now (some hours picked by hand: 09:00 ~ now 14:37), by its length up to whole hours:
  // 03:00 ~ 09:00, on the hours the hand picks, not 03:23 ~ 09:00. Its comparison keeps the exact length (the same
  // minutes on either side of 环比).
  const len = r.open && dir < 0 ? Math.ceil((e - s) / HOUR) * HOUR : e - s
  if (dir < 0) return pickedRange(new Date(s - len), new Date(s), now)
  if (e >= nowMinute) return null
  const end = Math.min(e + len, nowMinute)
  return pickedRange(new Date(e), new Date(end), now, end === nowMinute)
}

/** The window as text: `2026-11-20 14:30 ~ 2026-11-21 14:30`. */
export const rangeText = (r: Pick<DashRange, 'start' | 'end'>): string => `${localInput(r.start).replace('T', ' ')} ~ ${localInput(r.end).replace('T', ' ')}`
