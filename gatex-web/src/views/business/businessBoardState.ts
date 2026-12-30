/**
 * The state of 运营报表 and what it computes (docs/gatex/design/business-token-board.md §3, §6, §8.2): the address it
 * lives in and the three pivot slicers it carries (models / task categories / days, issue 200; departments / users / API
 * keys, issue 201), the request a period asks
 * for, the 环比 sentence of a running or a finished period, the availability that
 * leaves client errors out, the purely factual 速览 sentences and the small formatters of the new metrics (ISL / OSL,
 * TTFT, output throughput, price per million). No Vue here: the page's components call these plain functions, and they
 * are what the unit test checks.
 *
 * Figures are null rather than 0 where the server could not divide (no staffed member, no input token, no sample): the
 * page shows `—`, and so does every sentence written here.
 */
import type { BusinessActivity, BusinessScope, BusinessSummary, BusinessWindow, BusinessWindowParams } from '@/api/businessBoard'
import type { ErrorClass } from '@/api/dashboardAdmin'
import { formatCompact, formatHitRate, formatNumber } from '@/components/house/format'
import copy from '@/i18n/businessBoard-zh-CN'
import { dayText, inputText } from '@/utils/zoned'

/** What a figure that could not be computed is shown as (§6.3: never `0%`, `100%`, `0:00`). */
export const DASH = '—'
/** The server's longest window (§3.1: `usage.MaxRange`); a longer custom window is refused before it is asked. */
export const BOARD_MAX_DAYS = 93

export const BOARD_PERIODS = ['month', 'week', 'custom'] as const
export type BoardPeriod = (typeof BOARD_PERIODS)[number]
export type BoardScope = 'platform' | 'team'

/** The four periods the picker offers; `custom` is the two date fields. */
export type BoardPreset = 'mtd' | 'lastMonth' | 'wtd' | 'custom'

/**
 * The page as it lives in the address, so a reload or a shared link replays it:
 *   scope=platform|team  team=<id>  subtree=0  period=month|week|custom  date=YYYY-MM-DD
 *   start=YYYY-MM-DD  end=YYYY-MM-DD  models=a,b  task_categories=x,y  days=YYYY-MM-DD,…
 *   dept_ids=<id>|self|fallback  user_ids=<id>  api_key_ids=<id>|none
 * A custom window's `start` and `end` are DAYS, both included: the server reads the half-open `[start, end + 1 day)`.
 * The lists are the pivot's own slicers (issue 200: models / categories / days, issue 201: departments / users / keys),
 * independent of its hierarchy and never restricted to the rows on screen; each is comma-joined and left out while empty.
 */
export interface BoardState {
  scope: BoardScope
  team: number
  /** A team's subtree or the team's own row only (on by default, as the server's `subtree=1`). */
  subtree: boolean
  period: BoardPeriod
  /** The day a calendar period is anchored in (`YYYY-MM-DD`, the server's zone). */
  date: string
  /** The first day of a custom window (`period=custom`). */
  start: string
  /** The last day of a custom window, included. */
  end: string
  /** The raw model names the pivot is narrowed to (`[]`: every model). */
  models: string[]
  /** The tasktag macro keys the pivot is narrowed to (`[]`: every category). */
  taskCategories: string[]
  /** The days (`YYYY-MM-DD`) the pivot is narrowed to (`[]`: the whole window). */
  days: string[]
  /** The departments the pivot is narrowed to: a team id, `self` or `fallback` (`[]`: every department). */
  deptIds: string[]
  /** The native user ids the pivot is narrowed to (`[]`: every user). */
  userIds: string[]
  /** The API key ids the pivot is narrowed to, or `none` (`[]`: every key). */
  apiKeyIds: string[]
}

type Query = Record<string, unknown>
const DATE = /^\d{4}-\d{2}-\d{2}$/
const first = (v: unknown): string => String(Array.isArray(v) ? (v[0] ?? '') : (v ?? '')).trim()
const oneOf = <T extends string>(allowed: readonly T[], v: string, fallback: T): T => (allowed.includes(v as T) ? (v as T) : fallback)

/** A comma-joined list of the address: trimmed, empty parts and duplicates dropped (a repeated key reads the same way). */
function listOf(v: unknown): string[] {
  const out: string[] = []
  for (const part of (Array.isArray(v) ? v : [v]).flatMap((item) => String(item ?? '').split(','))) {
    const value = part.trim()
    if (value && !out.includes(value)) out.push(value)
  }
  return out
}

/** The values a slicer of the address may carry (anything else is a hand-edited link, dropped rather than sent). */
const ID = /^[1-9]\d*$/
const DEPT = /^[1-9]\d*$|^self$|^fallback$/
const KEY = /^[1-9]\d*$|^none$/

/** A slicer list of the address: `listOf`, keeping only the values the server reads. */
const slicersOf = (v: unknown, allowed: RegExp): string[] => listOf(v).filter((value) => allowed.test(value))

const DAY_MS = 86_400_000
const parseDay = (day: string): number => Date.parse(`${day}T00:00:00Z`)
const monthOf = (day: string): string => day.slice(0, 7)

/** The day `n` days from `day` (`YYYY-MM-DD`, on the calendar: no clock change moves it). */
export function addDays(day: string, n: number): string {
  const [y, m, d] = day.split('-').map(Number)
  return new Date(Date.UTC(y, m - 1, d + n)).toISOString().slice(0, 10)
}

/** The first day of the month of `day`. */
export const firstOfMonth = (day: string): string => `${monthOf(day)}-01`

/** The first day of the month before the one of `day`. */
export function firstOfPreviousMonth(day: string): string {
  const [y, m] = day.split('-').map(Number)
  return new Date(Date.UTC(y, m - 2, 1)).toISOString().slice(0, 10)
}

/**
 * The state of an address; what is absent or invalid takes its default. `platform` is whether the actor may look at the
 * whole platform (a team administrator is always on a team), `ownTeam` the team they are on, `today` the server's day.
 */
export function readBoardState(q: Query, opts: { platform: boolean; ownTeam: number; today: string }): BoardState {
  const team = Number(first(q.team)) > 0 ? Math.floor(Number(first(q.team))) : opts.ownTeam
  const scope: BoardScope = opts.platform && first(q.scope) !== 'team' ? 'platform' : 'team'
  const period = oneOf(BOARD_PERIODS, first(q.period), 'month')
  const date = DATE.test(first(q.date)) ? first(q.date) : opts.today
  const start = DATE.test(first(q.start)) ? first(q.start) : firstOfMonth(opts.today)
  const end = DATE.test(first(q.end)) ? first(q.end) : opts.today
  const dayList = listOf(q.days)
  // A link shared before the slicers (issue 200) narrowed the pivot to the one day a trend chart was clicked on.
  const legacyDay = DATE.test(first(q.day)) ? first(q.day) : ''
  const days = legacyDay && !dayList.includes(legacyDay) ? [...dayList, legacyDay] : dayList
  return {
    scope,
    team,
    subtree: !['0', 'false'].includes(first(q.subtree)),
    period,
    date,
    start,
    end,
    models: listOf(q.models),
    taskCategories: listOf(q.task_categories),
    // A malformed value is dropped like every other day parameter, so a
    // hand-edited address narrows nothing instead of failing the whole read.
    days: days.filter((d) => DATE.test(d)),
    deptIds: slicersOf(q.dept_ids, DEPT),
    userIds: slicersOf(q.user_ids, ID),
    apiKeyIds: slicersOf(q.api_key_ids, KEY)
  }
}

/** The address of a state; the defaults are left out (except the period, which is what the page opens on). */
export function writeBoardState(s: BoardState): Record<string, string> {
  const q: Record<string, string> = {}
  if (s.scope === 'team') {
    q.scope = 'team'
    if (s.team) q.team = String(s.team)
    if (!s.subtree) q.subtree = '0'
  }
  q.period = s.period
  if (s.period === 'custom') {
    q.start = s.start
    q.end = s.end
  } else {
    q.date = s.date
  }
  if (s.models.length) q.models = s.models.join(',')
  if (s.taskCategories.length) q.task_categories = s.taskCategories.join(',')
  if (s.days.length) q.days = s.days.join(',')
  if (s.deptIds.length) q.dept_ids = s.deptIds.join(',')
  if (s.userIds.length) q.user_ids = s.userIds.join(',')
  if (s.apiKeyIds.length) q.api_key_ids = s.apiKeyIds.join(',')
  return q
}

/** The state a preset opens on: 本月至今 and 上月 are calendar months anchored on a day, 本周至今 a calendar week. */
export function applyPreset(s: BoardState, preset: BoardPreset, today: string): BoardState {
  // A new window is a new question: the days of a previous chart click belong to the old one, while the models and the
  // categories are the reader's own choice and follow them.
  const base = { ...s, days: [] }
  if (preset === 'mtd') return { ...base, period: 'month', date: today }
  if (preset === 'lastMonth') return { ...base, period: 'month', date: firstOfPreviousMonth(today) }
  if (preset === 'wtd') return { ...base, period: 'week', date: today }
  return { ...base, period: 'custom', start: firstOfMonth(today), end: today }
}

/** Which preset a state is on, or null when it is a period of its own (an old month, a week that is not this one). */
export function presetOf(s: BoardState, today: string): BoardPreset | null {
  if (s.period === 'custom') return 'custom'
  if (s.period === 'month') {
    if (monthOf(s.date) === monthOf(today)) return 'mtd'
    if (monthOf(s.date) === monthOf(firstOfPreviousMonth(today))) return 'lastMonth'
    return null
  }
  return s.date === today ? 'wtd' : null
}

/**
 * The request the server reads for a state: a calendar month or week anchored on `date`, or the custom days as the
 * half-open window `[start, end + 1 day)` — the end day the operator picked is included in the figures.
 */
export function windowParams(s: Pick<BoardState, 'period' | 'date' | 'start' | 'end'>): BusinessWindowParams {
  if (s.period === 'custom') return { period: 'custom', start_time: s.start, end_time: addDays(s.end, 1) }
  return { period: s.period, date: s.date }
}

/** What is wrong with a custom window before it is asked: `order` (an empty or backwards range) or `long` (over 93 days). */
export type BoardWindowIssue = '' | 'order' | 'long'

export function customWindowIssue(start: string, end: string): BoardWindowIssue {
  if (!DATE.test(start) || !DATE.test(end) || end < start) return 'order'
  const days = Math.round((parseDay(end) - parseDay(start)) / DAY_MS) + 1
  return days > BOARD_MAX_DAYS ? 'long' : ''
}

/** Where a state reads: the whole platform, or one team and (unless switched off) its subtree. */
export function scopeOf(s: BoardState): BusinessScope {
  return s.scope === 'platform' ? { platform: true } : { platform: false, teamId: s.team, subtree: s.subtree }
}

export type BoardCompareDirection = 'up' | 'down' | 'flat'

export interface BoardCompare {
  /** 较上月同期 / 较上月 / 较上周同期 / 较上周 / 较上期. */
  label: string
  /** Signed, one decimal; null when the previous window has nothing to compare with (`prev <= 0`). */
  percent: number | null
  direction: BoardCompareDirection | null
}

/** The 环比 wording: 同期 while the period still runs (the server compares an equally long prefix), else the whole one. */
export function compareLabel(period: BoardPeriod, isPartial: boolean): string {
  if (period === 'month') return isPartial ? copy.compare.monthPartial : copy.compare.month
  if (period === 'week') return isPartial ? copy.compare.weekPartial : copy.compare.week
  return copy.compare.custom
}

export function compareOf(now: number | null | undefined, prev: number | null | undefined, period: BoardPeriod, isPartial: boolean): BoardCompare {
  const label = compareLabel(period, isPartial)
  if (now === null || now === undefined || prev === null || prev === undefined) return { label, percent: null, direction: null }
  if (!(prev > 0) || !Number.isFinite(now)) return { label, percent: null, direction: null }
  const raw = ((now - prev) / prev) * 100
  return { label, percent: Math.round(raw * 10) / 10, direction: raw > 0 ? 'up' : raw < 0 ? 'down' : 'flat' }
}

/** §3.8: whether the page shows any money at all — only when a figure of either window is above zero. */
export function hasCost(totals: { cost: number } | null | undefined, prev: { cost: number } | null | undefined): boolean {
  return (totals?.cost ?? 0) > 0 || (prev?.cost ?? 0) > 0
}

/** 日均: the window's tokens over the natural days it has passed (§3.1: never over the days it does not have yet). */
export function dailyAverage(totalTokens: number, elapsedDays: number): number | null {
  return elapsedDays > 0 && Number.isFinite(totalTokens) ? totalTokens / elapsedDays : null
}

/**
 * §3.9: the availability of the platform view, client errors left out.
 *
 * `service_failed = upstream + upstream_429 + upstream_529 + platform`, the denominator is the window's requests plus
 * those failures, and the answer is null whenever the error log could not answer (`errors.available === false`) or has
 * nothing to divide: the page then says 可用率暂不可用 and never 100%.
 */
export interface AvailabilityErrors {
  errors: { available: boolean } | null
  /** The error classes of the window (api/dashboardAdmin.ts `ErrorClass`); only the four service ones are counted. */
  classes: Partial<Record<ErrorClass, number | null>> | null
}

export function availability(requests: number | null | undefined, summary: AvailabilityErrors | null): number | null {
  if (!summary || summary.errors?.available !== true) return null
  const c = summary.classes
  const serviceFailed = (c?.upstream ?? 0) + (c?.upstream_429 ?? 0) + (c?.upstream_529 ?? 0) + (c?.platform ?? 0)
  const ok = requests ?? 0
  const denominator = ok + serviceFailed
  return denominator > 0 ? ok / denominator : null
}

const fill = (template: string, vars: Record<string, string | number>): string =>
  template.replace(/\{(\w+)\}/g, (whole, key: string) => (key in vars ? String(vars[key]) : whole))

/** A 0..1 share or rate as the page writes it (one decimal, `—` when it could not be computed). */
export const ratioText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatHitRate(v * 100))

/**
 * 环比 of a share is a difference in percentage points (`+3.1pt`), not a relative change; `—` when either side is
 * unknown (a zero-sample window, or a slice the server had not backfilled yet).
 */
export function shareDeltaText(now: number | null | undefined, prev: number | null | undefined): string {
  if (now === null || now === undefined || prev === null || prev === undefined || !Number.isFinite(now) || !Number.isFinite(prev)) return DASH
  const d = Math.round((now - prev) * 1000) / 10
  return `${d > 0 ? '+' : ''}${d.toFixed(1)}pt`
}

/** A signed one-decimal percent of a 环比, `—` when there is no previous figure. */
function changeText(c: BoardCompare): string {
  if (c.percent === null) return DASH
  const sign = c.percent > 0 ? '+' : c.percent < 0 ? '-' : ''
  return `${sign}${Math.abs(c.percent).toFixed(1)}%`
}

/** A latency: `780 ms` under a second, `1.92 s` above it (§6.2's own unit, never a bare number). */
export function msText(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return DASH
  return ms >= 1000 ? `${(ms / 1000).toFixed(2)} s` : `${Math.round(ms)} ms`
}

/** Tokens per request (ISL / OSL), through the page's K/M scaling. */
export const tokenText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatCompact(v))

/** Output throughput, tokens per second of decoding. */
export const tpsText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : `${v.toFixed(1)} tok/s`)

/** The mean price of a million tokens (§3.8: only written when money is on). */
export const perMillionText = (v: number | null | undefined): string =>
  v === null || v === undefined || !Number.isFinite(v) ? DASH : `¥${v.toFixed(2)}/M`

export interface BriefingInput {
  summary: BusinessSummary
  /** Absent or failed: the facts that need it say `—`, never a zero. */
  activity?: BusinessActivity | null
}

/**
 * 速览: the sentences a reader can check against the figures on the page — the totals and their 环比 with the request
 * shape, the model experience (the mean TTFT and the output throughput) and the organisation's activity under real names.
 * Every one is computed from a field of the response: no judgement about whether the usage is healthy, heavy or growing
 * (§1.3), and `—` where a figure is null.
 */
export function briefingLines(input: BriefingInput): string[] {
  const { summary, activity } = input
  const t = summary.totals
  if (!(t.requests > 0)) return [copy.brief.empty]

  const tokens = compareOf(t.total_tokens, summary.prev_totals.total_tokens, summary.window.period, summary.window.is_partial)
  const adoption = summary.adoption
  const peakDau = activity ? formatNumber(activity.peak_dau) : DASH
  // 达标率 facts: the two rates and their 环比 in percentage points; a window without a sample (or a slice the server
  // had not backfilled) reads `—`, never 0%.
  const fastDelta = shareDeltaText(t.ttft_fast_rate, summary.prev_totals.ttft_fast_rate)
  const slowDelta = shareDeltaText(t.ttft_slow_rate, summary.prev_totals.ttft_slow_rate)
  const slaChange =
    fastDelta === DASH || slowDelta === DASH ? DASH : `${copy.kpi.fastRateShort} ${fastDelta}，${copy.kpi.slowRateShort} ${slowDelta}`
  const lines = [
    fill(copy.brief.total, {
      tokens: formatCompact(t.total_tokens),
      input: formatCompact(t.prompt_tokens),
      output: formatCompact(t.output_tokens),
      reuse: ratioText(t.context_reuse_rate),
      compare: `${tokens.label} ${changeText(tokens)}`,
      calls: formatNumber(t.requests),
      isl: tokenText(t.isl),
      osl: tokenText(t.osl)
    }),
    fill(copy.brief.experience, {
      ttft: msText(t.ttft_ms),
      tps: tpsText(t.output_tps),
      samples: formatNumber(t.ttft_samples)
    }),
    fill(copy.brief.sla, {
      fast: ratioText(t.ttft_fast_rate),
      slow: ratioText(t.ttft_slow_rate),
      compare: `${tokens.label} ${slaChange}`
    }),
    fill(copy.brief.adoption, {
      active: formatNumber(adoption.active_members),
      total: formatNumber(adoption.total_members),
      penetration: ratioText(adoption.penetration),
      teams: formatNumber(adoption.covered_teams),
      peak: peakDau
    })
  ]
  if (hasCost(summary.totals, summary.prev_totals)) {
    lines.push(
      fill(copy.brief.cost, {
        cost: `¥${t.cost.toFixed(2)}`,
        perMillion: perMillionText(t.cost_per_million_tokens),
        daily: summary.window.elapsed_days > 0 ? `¥${(t.cost / summary.window.elapsed_days).toFixed(2)}` : DASH
      })
    )
  }
  return lines
}

/** One day of an instant on the clock of the window's zone (the response carries it; the browser's may differ). */
export function zoneDay(iso: string | null | undefined, zone: string): string {
  const ms = Date.parse(String(iso ?? ''))
  return Number.isNaN(ms) ? '' : dayText(ms, zone)
}

/**
 * The hour the running period is complete through, on the window's own clock (`11-16 10:00`), or '' when the window
 * is not an hourly rollup cut. #197: the read stops at the last closed hour, so the page states the watermark instead
 * of implying "now".
 */
export function watermarkText(w: BusinessWindow | null | undefined, zone: string): string {
  if (!w?.rollup_only || !w.is_partial) return ''
  const at = Date.parse(w.effective_end)
  // An empty first hour has no watermark to state: the page says 汇总生成中 instead.
  if (Number.isNaN(at) || at <= Date.parse(w.start)) return ''
  return inputText(at, zone).replace('T', ' ').slice(5)
}

/**
 * A running period whose first hour has no summary yet: the window is empty (`effective_end` at `start`) and the page
 * shows 本周期首小时汇总生成中 rather than a error or a zero figure it cannot explain.
 */
export function firstHourEmpty(w: BusinessWindow | null | undefined): boolean {
  if (!w?.rollup_only || !w.is_partial) return false
  const start = Date.parse(w.start)
  const end = Date.parse(w.effective_end)
  return Number.isFinite(start) && Number.isFinite(end) && end <= start
}
