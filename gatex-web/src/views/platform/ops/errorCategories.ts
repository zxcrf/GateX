import { ERROR_CLASSES, type DashboardWindow, type ErrorClass, type ErrorClassCounts, type ErrorReasonStat, type ErrorSummary, type ErrorSummaryBucket } from '@/api/dashboardAdmin'
import type { OpsErrorView } from '@/api/ops'
import { bucketLabel, defaultGranularity, spansDays, type Granularity } from '@/views/dashboard/dashboardRange'
import { isCustom, rangeMinutes, type OpsFilters } from './opsFilters'

/**
 * The classes of the errors of a window (api/dashboardAdmin.ts ErrorSummary), in the order they are shown: the five that
 * count against the SLA, then the three that do not.
 */
export const SLA_CLASSES: readonly ErrorClass[] = ['upstream', 'upstream_429', 'upstream_529', 'platform', 'client']

/**
 * Each class keeps its colour (a background class, the same in the legend, the share bar and the columns) whichever
 * others are present. The colour says whose the error is and how bad: what failed is red (the platform's own the
 * deepest, the upstream's the house red, a failure inside a started stream the light red: a failure all the same,
 * never a neutral or a green, though it does not count against the SLA); what was held back by a limit is amber (the
 * upstream's 429 light, its 529 dark); what the caller sent wrong is blue (a stop inside a started stream the light
 * blue); the business limits, working as meant, are grey. No green anywhere: nothing here went well.
 */
export const CLASS_BG: Record<ErrorClass, string> = {
  upstream: 'bg-danger-500',
  upstream_429: 'bg-warning-400',
  upstream_529: 'bg-warning-600',
  platform: 'bg-danger-700',
  client: 'bg-brand-500',
  business_limited: 'bg-ink-400',
  stream_failed: 'bg-danger-300',
  stream_blocked: 'bg-brand-300'
}

export const isSla = (c: ErrorClass): boolean => SLA_CLASSES.includes(c)

export interface ClassRow {
  cls: ErrorClass
  count: number
  /** 0..1 of the errors of the window. */
  share: number
}

/** The classes that have errors, in their fixed order. */
export function classRows(classes: ErrorClassCounts | null | undefined): ClassRow[] {
  if (!classes) return []
  const total = ERROR_CLASSES.reduce((s, c) => s + num(classes[c]), 0)
  return ERROR_CLASSES.filter((c) => num(classes[c]) > 0).map((cls) => ({ cls, count: num(classes[cls]), share: total > 0 ? num(classes[cls]) / total : 0 }))
}

/** Whom every error of a class is on (the error list's owner); the business limits and the stream stops have several. */
const CLASS_OWNER: Partial<Record<ErrorClass, OpsErrorOwner>> = { upstream: 'provider', upstream_429: 'provider', upstream_529: 'provider', platform: 'platform', client: 'client' }
export type OpsErrorOwner = 'provider' | 'platform' | 'client'

/**
 * What the error list opens at for a reason: its status codes, in the view its listed errors are in (all of them count
 * against the SLA: 计入 SLA; none: 不计入 SLA; some: 全部), and their owner when they all have the one (上游 → provider,
 * 平台 → platform, 请求 → client). The list filters on the codes and the owner alone, so it can hold other reasons of
 * the same code too. The failures inside a started stream (`stream_failed`, HTTP 200) are not in the list: a reason of
 * only those opens nothing (null).
 */
export function listOf(r: Pick<ErrorReasonStat, 'codes' | 'count' | 'sla' | 'classes'>): { codes: number[]; view: OpsErrorView; owner?: OpsErrorOwner } | null {
  const listed = r.count - num(r.classes?.stream_failed)
  if (listed <= 0) return null
  const view: OpsErrorView = r.sla >= listed ? 'errors' : r.sla <= 0 ? 'excluded' : 'all'
  const owners = new Set(ERROR_CLASSES.filter((c) => c !== 'stream_failed' && num(r.classes?.[c]) > 0).map((c) => CLASS_OWNER[c]))
  const [owner] = owners
  return { codes: [...r.codes], view, ...(owners.size === 1 && owner ? { owner } : {}) }
}

export interface Column {
  key: string
  /** The key of the last bucket of a column of several (`mergeColumns`). */
  end?: string
  label: string
  total: number
  /** The classes of the bucket that have errors, in their fixed order. */
  parts: Array<{ cls: ErrorClass; count: number }>
}

/**
 * A column a bucket (of the summary's granularity, on the server's wall clock), split by class; labelled like every
 * trend's axis (bucketLabel: minutes carry their day only when the window spans several days).
 */
export function columnsOf(trend: ErrorSummaryBucket[], granularity?: Granularity): Column[] {
  const multiDay = spansDays(trend.map((b) => b.start))
  return trend.map((b) => ({
    key: b.start,
    label: bucketLabel(b.start, granularity, multiDay),
    total: num(b.total),
    parts: ERROR_CLASSES.filter((c) => num(b.classes?.[c]) > 0).map((cls) => ({ cls, count: num(b.classes[cls]) }))
  }))
}

/**
 * At most `max` columns: up to `max` each bucket is its own; past it (a day by the minute) a column is the same number
 * of buckets in a row, their errors summed by class, keyed and labelled by its first and ending at its last, as the
 * time bar merges its cells (southMetrics.mergeBuckets).
 */
export function mergeColumns(cols: Column[], max: number): Column[] {
  if (cols.length <= max) return cols
  const size = Math.ceil(cols.length / max)
  const out: Column[] = []
  for (let i = 0; i < cols.length; i += size) {
    const group = cols.slice(i, i + size)
    const counts = new Map<ErrorClass, number>()
    for (const c of group) for (const p of c.parts) counts.set(p.cls, (counts.get(p.cls) ?? 0) + p.count)
    const last = group[group.length - 1]
    const end = last.end ?? (group.length > 1 ? last.key : undefined)
    out.push({
      key: group[0].key,
      ...(end ? { end } : {}),
      label: group[0].label,
      total: group.reduce((s, c) => s + c.total, 0),
      parts: ERROR_CLASSES.filter((c) => counts.has(c)).map((cls) => ({ cls, count: counts.get(cls)! }))
    })
  }
  return out
}

/**
 * What the ops page asks the error summary for: its window as a start and an end (a custom one as it is, a preset
 * the last so many minutes up to `now` rounded up to the minute, so that the reads of one minute are one, cached,
 * answer), its platform and group, its columns by the dashboard's default for a window of its length
 * (`defaultGranularity`: a minute up to 6 hours, an hour up to 2 days, a day beyond).
 */
export function summaryQuery(f: OpsFilters, now = new Date()): DashboardWindow & { granularity: Granularity; platform?: string; group_id?: number; model?: string } {
  const end = isCustom(f) ? Date.parse(f.end!) : Math.ceil(now.getTime() / 60_000) * 60_000
  const start = isCustom(f) ? Date.parse(f.start!) : end - rangeMinutes(f) * 60_000
  return {
    start_time: new Date(start).toISOString(),
    end_time: new Date(end).toISOString(),
    granularity: defaultGranularity({ start: new Date(start), end: new Date(end) }),
    ...(f.platform ? { platform: f.platform } : {}),
    ...(f.groupId ? { group_id: f.groupId } : {}),
    ...(f.model ? { model: f.model } : {})
  }
}

/** The figures of a summary the page can rely on; null while there are none (unavailable, or not read yet). */
export function totalsOf(s: ErrorSummary | null | undefined): { total: number; sla: number; recovered: number } | null {
  if (!s || !s.errors?.available || s.total === null || s.total === undefined) return null
  return { total: num(s.total), sla: num(s.sla), recovered: num(s.recovered?.total) }
}

const num = (v: unknown): number => {
  const n = Number(v)
  return Number.isFinite(n) ? n : 0
}
