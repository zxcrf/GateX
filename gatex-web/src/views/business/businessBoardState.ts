/**
 * The state of 业务用量看板 and everything it computes (docs/gatex/design/business-token-board.md §3, §6, §8.2): the
 * address it lives in, the request a period asks for, the 环比 sentence of a running or a finished period, the masked
 * names, the availability that leaves client errors out, the purely factual 速览 sentences and the CSV of the three
 * rankings. No Vue here: the page's components call these plain functions, and they are what the unit test checks.
 *
 * Figures are null rather than 0 where the server could not divide (no staffed member, no input token, no sample): the
 * page shows `—`, and so does every sentence and cell written here.
 */
import type { BusinessActivity, BusinessRankings, BusinessRankingsQuery, BusinessScope, BusinessSummary, BusinessWindowParams } from '@/api/businessBoard'
import type { ErrorClass } from '@/api/dashboardAdmin'
import { formatCompact, formatHitRate, formatNumber } from '@/components/house/format'
import copy from '@/i18n/businessBoard-zh-CN'
import { csvText } from '@/utils/exportFile'
import { dayText } from '@/utils/zoned'

/** What a figure that could not be computed is shown as (§6.3: never `0%`, `100%`, `0:00`). */
export const DASH = '—'
/** The server's longest window (§3.1: `usage.MaxRange`); a longer custom window is refused before it is asked. */
export const BOARD_MAX_DAYS = 93

export const BOARD_PERIODS = ['month', 'week', 'custom'] as const
export type BoardPeriod = (typeof BOARD_PERIODS)[number]
export const BOARD_TABS = ['dept', 'key', 'user', 'pivot'] as const
export type BoardTab = (typeof BOARD_TABS)[number]
export const BOARD_DEPT_SORTS = ['tokens', 'low_penetration'] as const
export type BoardDeptSort = (typeof BOARD_DEPT_SORTS)[number]
export const BOARD_KEY_MODES = ['key', 'app'] as const
export type BoardKeyMode = (typeof BOARD_KEY_MODES)[number]
export const BOARD_SCALES = ['sqrt', 'linear'] as const
export type BoardScale = (typeof BOARD_SCALES)[number]
export type BoardScope = 'platform' | 'team'

/** The four periods the picker offers; `custom` is the two date fields. */
export type BoardPreset = 'mtd' | 'lastMonth' | 'wtd' | 'custom'

/**
 * The page as it lives in the address, so a reload or a shared link replays it:
 *   scope=platform|team  team=<id>  subtree=0  period=month|week|custom  date=YYYY-MM-DD
 *   start=YYYY-MM-DD  end=YYYY-MM-DD  tab=dept|key|user  dept_sort=tokens|low_penetration
 *   key_mode=key|app  scale=sqrt|linear  mask=1
 * A custom window's `start` and `end` are DAYS, both included: the server reads the half-open `[start, end + 1 day)`.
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
  tab: BoardTab
  deptSort: BoardDeptSort
  keyMode: BoardKeyMode
  scale: BoardScale
  /** 姓名脱敏: the page and the CSV show masked names. */
  mask: boolean
}

type Query = Record<string, unknown>
const DATE = /^\d{4}-\d{2}-\d{2}$/
const first = (v: unknown): string => String(Array.isArray(v) ? (v[0] ?? '') : (v ?? '')).trim()
const oneOf = <T extends string>(allowed: readonly T[], v: string, fallback: T): T => (allowed.includes(v as T) ? (v as T) : fallback)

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

/** ISO Monday of the week containing `day` (1 = Monday, matching the server's week windows). */
export function mondayOf(day: string): string {
  const jsDow = new Date(`${day}T00:00:00Z`).getUTCDay() // 0 = Sunday
  return addDays(day, -((jsDow + 6) % 7))
}

/** The last day of the month of `day`. */
export function lastDayOfMonth(day: string): string {
  const [y, m] = day.split('-').map(Number)
  return new Date(Date.UTC(y, m, 0)).toISOString().slice(0, 10)
}

/** The last day of the month before the one of `day`. */
export const lastDayOfPreviousMonth = (day: string): string => lastDayOfMonth(firstOfPreviousMonth(day))

/**
 * The concrete days one of the fixed presets covers (both included): 本月至今 and 本周至今 run to `today`,
 * 上月 is its whole month. Used both by the range picker's presets and `windowOf`.
 */
export function presetRange(preset: Exclude<BoardPreset, 'custom'>, today: string): { start: string; end: string } {
  if (preset === 'mtd') return { start: firstOfMonth(today), end: today }
  if (preset === 'lastMonth') return { start: firstOfPreviousMonth(today), end: lastDayOfPreviousMonth(today) }
  return { start: mondayOf(today), end: today }
}

/** The concrete days a state's window covers, for the range picker's display (`today` is the server's day). */
export function windowOf(s: Pick<BoardState, 'period' | 'date' | 'start' | 'end'>, today: string): { start: string; end: string } {
  if (s.period === 'custom') return { start: s.start, end: s.end }
  if (s.period === 'month') {
    if (monthOf(s.date) === monthOf(today)) return presetRange('mtd', today)
    if (monthOf(s.date) === monthOf(firstOfPreviousMonth(today))) return presetRange('lastMonth', today)
    return { start: firstOfMonth(s.date), end: lastDayOfMonth(s.date) }
  }
  if (s.date === today) return presetRange('wtd', today)
  return { start: mondayOf(s.date), end: addDays(mondayOf(s.date), 6) }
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
  return {
    scope,
    team,
    subtree: !['0', 'false'].includes(first(q.subtree)),
    period,
    date,
    start,
    end,
    tab: oneOf(BOARD_TABS, first(q.tab), 'dept'),
    deptSort: oneOf(BOARD_DEPT_SORTS, first(q.dept_sort), 'tokens'),
    keyMode: oneOf(BOARD_KEY_MODES, first(q.key_mode), 'key'),
    scale: oneOf(BOARD_SCALES, first(q.scale), 'sqrt'),
    mask: ['1', 'true'].includes(first(q.mask))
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
  if (s.tab !== 'dept') q.tab = s.tab
  if (s.deptSort !== 'tokens') q.dept_sort = s.deptSort
  if (s.keyMode !== 'key') q.key_mode = s.keyMode
  if (s.scale !== 'sqrt') q.scale = s.scale
  if (s.mask) q.mask = '1'
  return q
}

/** The state a preset opens on: 本月至今 and 上月 are calendar months anchored on a day, 本周至今 a calendar week. */
export function applyPreset(s: BoardState, preset: BoardPreset, today: string): BoardState {
  if (preset === 'mtd') return { ...s, period: 'month', date: today }
  if (preset === 'lastMonth') return { ...s, period: 'month', date: firstOfPreviousMonth(today) }
  if (preset === 'wtd') return { ...s, period: 'week', date: today }
  return { ...s, period: 'custom', start: firstOfMonth(today), end: today }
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

/** The rankings' own query a state asks with (the limits and the search box belong to the panels). */
export function rankingsQuery(s: Pick<BoardState, 'deptSort' | 'keyMode'>): BusinessRankingsQuery {
  return { dept_sort: s.deptSort, key_mode: s.keyMode }
}

/**
 * 姓名脱敏: the first and the last character stay, the rest becomes `*`; a name of one or two characters keeps its first
 * one and a `*`. The page and the exported CSV both go through this, so a name is never masked in only one of them.
 */
export function maskDisplayName(name: string, enabled: boolean): string {
  const text = String(name ?? '')
  if (!enabled || text.length === 0) return text
  // A nameless account falls back to its address (the server fills display_name with it): mask it as an address, so the
  // domain stays and the hint "邮箱保留域名" holds.
  if (text.includes('@')) return maskEmail(text, true)
  const chars = [...text]
  if (chars.length <= 2) return `${chars[0]}*`
  return `${chars[0]}${'*'.repeat(chars.length - 2)}${chars[chars.length - 1]}`
}

/**
 * 邮箱脱敏: the local part follows the same first-and-last rule as a name, the `@domain` is kept (`z**g@example.com`), so a
 * reader still sees the domain while the address no longer names the person. Empty stays empty (the page then writes `—`).
 */
export function maskEmail(email: string, enabled: boolean): string {
  const text = String(email ?? '')
  if (!enabled || text === '') return text
  const at = text.lastIndexOf('@')
  if (at <= 0) return maskDisplayName(text, true)
  return `${maskDisplayName(text.slice(0, at), true)}${text.slice(at)}`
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

export function compareOf(now: number, prev: number, period: BoardPeriod, isPartial: boolean): BoardCompare {
  const label = compareLabel(period, isPartial)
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
const ratioText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatHitRate(v * 100))

/** The signed one-decimal percent of a 环比, `—` when there is no previous figure. */
function changeText(c: BoardCompare): string {
  if (c.percent === null) return DASH
  const sign = c.percent > 0 ? '+' : c.percent < 0 ? '-' : ''
  return `${sign}${Math.abs(c.percent).toFixed(1)}%`
}

const hourText = (h: number | null | undefined): string => (h === null || h === undefined || !Number.isFinite(h) ? DASH : `${String(h).padStart(2, '0')}:00`)

export interface BriefingInput {
  summary: BusinessSummary
  /** Absent or failed: the facts that need it say `—`, never a zero. */
  activity?: BusinessActivity | null
  rankings?: BusinessRankings | null
}

/**
 * 速览: the sentences a reader can check against the figures on the page — the totals and their 环比, the calls and the
 * average request, the staffed members and their penetration, the departments covered, the peak day, the reuse rates, the
 * Top 5 share, the keys still unnamed and the busiest hour. Every one is computed from a field of the response: no
 * judgement about whether the usage is healthy, heavy or growing (§1.3), and `—` where a figure is null.
 */
export function briefingLines(input: BriefingInput): string[] {
  const { summary, activity, rankings } = input
  const t = summary.totals
  if (!(t.requests > 0)) return [copy.brief.empty]

  const compare = compareOf(t.total_tokens, summary.prev_totals.total_tokens, summary.window.period, summary.window.is_partial)
  const avg = formatCompact(t.total_tokens / t.requests)
  const adoption = summary.adoption
  const peakDau = activity ? formatNumber(activity.peak_dau) : DASH

  return [
    fill(copy.brief.total, {
      tokens: formatCompact(t.total_tokens),
      compare: `${compare.label} ${changeText(compare)}`,
      calls: formatNumber(t.requests),
      avg
    }),
    fill(copy.brief.adoption, {
      active: formatNumber(adoption.active_members),
      total: formatNumber(adoption.total_members),
      penetration: ratioText(adoption.penetration),
      teams: formatNumber(adoption.covered_teams),
      peak: peakDau
    }),
    fill(copy.brief.reuse, { rate: ratioText(t.context_reuse_rate), share: ratioText(t.context_reuse_share) }),
    fill(copy.brief.concentration, {
      top5: rankings ? ratioText(rankings.users.top5_token_share) : DASH,
      unnamed: rankings ? formatNumber(rankings.keys.unnamed_key_count) : DASH
    }),
    fill(copy.brief.peakHour, { hour: hourText(activity?.peak_hour) })
  ]
}

/** One day of an instant on the clock of the window's zone (the response carries it; the browser's may differ). */
function zoneDay(iso: string | null | undefined, zone: string): string {
  const ms = Date.parse(String(iso ?? ''))
  return Number.isNaN(ms) ? '' : dayText(ms, zone)
}

/** The last day a half-open window covers: its end is the first instant of the day after it. */
function zoneLastDay(iso: string | null | undefined, zone: string): string {
  const ms = Date.parse(String(iso ?? ''))
  return Number.isNaN(ms) ? '' : dayText(ms - 1, zone)
}

type Cell = string | number | null | undefined

export interface BoardCsvInput {
  summary: BusinessSummary
  rankings: BusinessRankings
  /** 姓名脱敏 on: the names of the file are masked as on the page. */
  mask: boolean
}

export interface BoardCsv {
  filename: string
  /** The whole file already: BOM, CRLF and the three tables (utils/exportFile.ts csvText). */
  text: string
}

/**
 * The exported summary: a header (the window in the window's own zone and the snapshot), then the three rankings with
 * their fixed columns. Counts and tokens stay numbers (a spreadsheet can add them up), a share is a one-decimal percent,
 * and a figure that could not be computed is `—`. Names go through `maskDisplayName` when masking is on.
 */
export function boardCsv(input: BoardCsvInput): BoardCsv {
  const { summary, rankings, mask } = input
  const zone = summary.timezone
  const start = zoneDay(summary.window.start, zone)
  const end = zoneLastDay(summary.window.effective_end, zone)
  const snapshot = zoneDay(summary.snapshot_at, zone)
  const head = copy.csv
  const dh = head.deptHead
  const kh = head.keyHead
  const uh = head.userHead

  const rows: Cell[][] = [
    [head.title],
    [head.rangeLabel, fill(head.range, { start, end, timezone: zone })],
    [head.periodLabel, summary.window.is_partial ? fill(head.partial, { days: summary.window.elapsed_days }) : head.complete],
    [head.snapshotLabel, snapshot],
    [],
    [head.deptSection],
    [dh.code, dh.name, dh.requests, dh.tokens, dh.share, dh.cost, dh.active, dh.members, dh.penetration, dh.type],
    ...rankings.departments.items.map((d): Cell[] => [
      d.team_code,
      d.team_name,
      d.requests,
      d.total_tokens,
      ratioText(d.token_share),
      d.cost,
      d.active_members,
      d.total_members,
      ratioText(d.penetration),
      d.is_fallback ? head.fallback : head.staffed
    ]),
    [],
    [head.keySection],
    [kh.app, kh.keyName, kh.keyCount, kh.owner, kh.team, kh.requests, kh.tokens, kh.cost, kh.masked],
    ...rankings.keys.items.map((k): Cell[] => [
      k.app_name || copy.rankings.unnamed,
      (k.key_names.length ? k.key_names : [k.key_name]).filter(Boolean).join(' / ') || DASH,
      k.key_count,
      k.owner_count > 1 ? fill(head.people, { n: k.owner_count }) : maskDisplayName(k.owner_name, mask) || maskEmail(k.owner_email, mask) || DASH,
      k.team_count > 1 ? fill(head.teams, { n: k.team_count }) : k.team_name || DASH,
      k.requests,
      k.total_tokens,
      k.cost,
      k.masked_key || DASH
    ]),
    [],
    [head.userSection],
    [uh.name, uh.email, uh.team, uh.requests, uh.tokens, uh.avg, uh.activeDays, uh.models, uh.cost, uh.type],
    ...rankings.users.items.map((u): Cell[] => [
      maskDisplayName(u.display_name, mask) || maskEmail(u.email, mask) || DASH,
      maskEmail(u.email, mask),
      u.team_name || DASH,
      u.requests,
      u.total_tokens,
      u.avg_tokens_per_request === null ? DASH : Math.round(u.avg_tokens_per_request * 10) / 10,
      u.active_days,
      u.model_count,
      u.cost,
      u.is_fallback ? head.fallback : head.staffed
    ])
  ]

  return { filename: fill(head.filename, { start, end, snapshot }), text: csvText(rows) }
}
