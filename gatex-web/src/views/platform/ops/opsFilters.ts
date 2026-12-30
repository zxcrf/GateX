import { OPS_REALTIME_WINDOWS, type OpsQuery, type OpsRealtimeWindow, type OpsTimeRange } from '@/api/ops'

/** The window of the page: one of the presets, or an explicit start and end. */
export type OpsRangeKey = OpsTimeRange | 'custom'

export interface OpsFilters {
  range: OpsRangeKey
  platform: string
  groupId: number | null
  /** One model ('' for every model): the model the caller asked for (the actual one when it named none). */
  model: string
  /** ISO instants of a custom window (both or neither). */
  start: string | null
  end: string | null
}

export const defaultFilters = (): OpsFilters => ({ range: '1h', platform: '', groupId: null, model: '', start: null, end: null })

/** Minutes of a window (used to keep the realtime window inside it). */
export const RANGE_MINUTES: Record<OpsTimeRange, number> = { '5m': 5, '30m': 30, '1h': 60, '6h': 360, '24h': 1440 }
const REALTIME_MINUTES: Record<OpsRealtimeWindow, number> = { '1min': 1, '5min': 5, '30min': 30, '1h': 60 }

/** A custom window without both bounds is the default window, never a request with `time_range=custom`. */
export const isCustom = (f: OpsFilters): boolean => f.range === 'custom' && !!f.start && !!f.end

export function rangeMinutes(f: OpsFilters): number {
  if (isCustom(f)) return Math.max(0, (Date.parse(f.end!) - Date.parse(f.start!)) / 60000)
  return RANGE_MINUTES[f.range === 'custom' ? '1h' : f.range]
}

/** The query every windowed read is asked with. */
export function queryOf(f: OpsFilters): OpsQuery {
  const scope = { platform: f.platform || undefined, group_id: f.groupId, model: f.model || undefined }
  if (isCustom(f)) return { start_time: f.start!, end_time: f.end!, ...scope }
  return { time_range: f.range === 'custom' ? '1h' : f.range, ...scope }
}

/** The realtime windows that fit inside the window of the page (the smallest always does). */
export const realtimeWindowsFor = (f: OpsFilters): OpsRealtimeWindow[] => OPS_REALTIME_WINDOWS.filter((w, i) => i === 0 || REALTIME_MINUTES[w] <= rangeMinutes(f))

/** The window of the five-hour switch-rate chart: always the last five hours, whatever the page says. */
export function switchQuery(f: OpsFilters, now = new Date()): OpsQuery {
  return { start_time: new Date(now.getTime() - 5 * 3600_000).toISOString(), end_time: now.toISOString(), platform: f.platform || undefined, group_id: f.groupId, model: f.model || undefined }
}

const pad = (x: number) => String(x).padStart(2, '0')

/** The label of a bucket on the x axis: the time of day, with the date for a window longer than a day. */
export function bucketLabel(iso: string, longWindow: boolean): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return String(iso ?? '')
  const time = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  return longWindow ? `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${time}` : time
}

/** `<input type="datetime-local">` value (local time, minutes) of an instant. */
export function toLocalInput(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}
