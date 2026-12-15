/**
 * The comparison hints under the range cards, after AIStack's dashboard (dashboard-new/page.tsx percentChangeHint,
 * tokenPairChangeHint, rateChangeHint; lib/admin-dashboard-token-metrics.ts periodOverPercentChange, formatPercentChange):
 * `较昨日同时段 35 · 环比 +1088.6%` (legacy text helpers) and structured `↑ 42.1%` / `↓ 2.4%` deltas for RangeMetrics.
 */
import { formatHitRate } from '@/components/house/format'

/** Translates a key with `{name}` values (vue-i18n's `t`). */
export type Translate = (key: string, values?: Record<string, string | number>) => string

export type DeltaDirection = 'up' | 'down' | 'flat' | 'none'
export type DeltaPreference = 'neutral' | 'higherGood' | 'lowerGood'
export type DeltaTone = 'neutral' | 'good' | 'bad'

export interface MetricDelta {
  text: string
  direction: DeltaDirection
  tone: DeltaTone
  previousText: string
}

/** (current - previous) / previous * 100; null when the previous is missing, not a number or not above 0 (shown as `-`, never Infinity or NaN). */
export function periodOverPercentChange(current: number | null | undefined, previous: number | null | undefined): number | null {
  if (typeof current !== 'number' || !Number.isFinite(current)) return null
  if (typeof previous !== 'number' || !Number.isFinite(previous) || previous <= 0) return null
  return ((current - previous) / previous) * 100
}

/** `+X.X%` / `-X.X%` / `0.0%` / `-` (null); rounded to one decimal, and a change that rounds to zero has no sign. */
export function formatPercentChange(change: number | null): string {
  if (change === null) return '-'
  const rounded = Number(change.toFixed(1))
  if (rounded === 0) return '0.0%'
  return `${rounded > 0 ? '+' : ''}${rounded.toFixed(1)}%`
}

/** `↑ X.X%` / `↓ X.X%` / `0.0%` / `-` (null), rounded to one decimal with direction. */
export function formatArrowDelta(change: number | null): { text: string; direction: DeltaDirection } {
  if (change === null) return { text: '-', direction: 'none' }
  const rounded = Number(change.toFixed(1))
  if (rounded === 0) return { text: '0.0%', direction: 'flat' }
  return rounded > 0
    ? { text: `↑ ${rounded.toFixed(1)}%`, direction: 'up' }
    : { text: `↓ ${Math.abs(rounded).toFixed(1)}%`, direction: 'down' }
}

/** Semantic tone: only performance metrics (`higherGood` / `lowerGood`) get green/red; volume metrics and flat/missing values stay neutral. */
export function deltaTone(direction: DeltaDirection, preference: DeltaPreference): DeltaTone {
  if (preference === 'neutral' || direction === 'flat' || direction === 'none') return 'neutral'
  if (preference === 'higherGood') return direction === 'up' ? 'good' : 'bad'
  return direction === 'down' ? 'good' : 'bad'
}

/** Structured comparison delta for a numeric metric against the previous window. */
export function metricDelta(
  current: number | null | undefined,
  previous: number | null | undefined,
  format: (n: number) => string,
  preference: DeltaPreference = 'neutral'
): MetricDelta {
  const { text, direction } = formatArrowDelta(periodOverPercentChange(current, previous))
  const previousText = typeof previous === 'number' && Number.isFinite(previous) && previous > 0 ? format(previous) : ''
  return { text, direction, tone: deltaTone(direction, preference), previousText }
}

/** Structured comparison delta for a percentage rate (e.g. cache hit rate): 0% with prior traffic keeps `'0%'` as previousText. */
export function rateDelta(
  current: number,
  previous: number | null | undefined,
  previousRequests: number,
  preference: DeltaPreference = 'higherGood'
): MetricDelta {
  const prev = typeof previous === 'number' && Number.isFinite(previous) && previous > 0 ? previous : null
  const { text, direction } = formatArrowDelta(periodOverPercentChange(current, prev))
  const previousText = prev !== null ? formatHitRate(prev) : previousRequests > 0 ? '0%' : ''
  return { text, direction, tone: deltaTone(direction, preference), previousText }
}

/** One figure: `较昨日同时段 35 · 环比 +1088.6%`; with no previous traffic only `环比 -`. */
export function percentChangeHint(current: number, previous: number, label: string, format: (n: number) => string, t: Translate): string {
  const change = formatPercentChange(periodOverPercentChange(current, previous))
  return previous > 0 ? t('dash.cmp.withPrevious', { label, value: format(previous), change }) : t('dash.cmp.change', { change })
}

/**
 * Two figures side by side (input / output, ISL / OSL, TTFT / TPOT): `较昨日同时段 62.7K / 52.2K · 环比 +5.0% / -1.0%`.
 * AIStack compares the sum of the two tokens; here each has its own change, because each is its own figure.
 */
export function pairChangeHint(current: [number, number], previous: [number, number], label: string, format: ((n: number) => string) | [(n: number) => string, (n: number) => string], t: Translate): string {
  const [fa, fb] = Array.isArray(format) ? format : [format, format]
  const changes = current.map((c, i) => formatPercentChange(periodOverPercentChange(c, previous[i]))).join(' / ')
  if (!(previous[0] > 0 || previous[1] > 0)) return t('dash.cmp.change', { change: changes })
  return t('dash.cmp.withPreviousPair', { label, a: fa(previous[0]), b: fb(previous[1]), change: changes })
}

/**
 * A rate in percent (the cache hit rate). A previous rate above 0 reads like any figure; a rate of 0 WITH traffic is a real
 * value, `上期 0% · 环比 -`; with no traffic at all only `环比 -`.
 */
export function rateChangeHint(current: number, previous: number | null | undefined, previousRequests: number, label: string, t: Translate): string {
  const prev = typeof previous === 'number' && Number.isFinite(previous) && previous > 0 ? previous : null
  const change = formatPercentChange(periodOverPercentChange(current, prev))
  if (prev === null) return previousRequests > 0 ? t('dash.cmp.previousRateNone', { label }) : t('dash.cmp.change', { change })
  return t('dash.cmp.withPreviousRate', { label, rate: formatHitRate(prev), change })
}
