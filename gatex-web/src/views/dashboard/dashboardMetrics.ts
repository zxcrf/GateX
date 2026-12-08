/**
 * The figures of the platform dashboard, computed from what the backends return. The definitions are
 * AIStack's (lib/admin-dashboard-token-metrics.ts):
 *  - total input = uncached input + cache creation + cache read (upstream records `input_tokens` without the cache);
 *  - total tokens = total input + output; cache hit rate = cache read / total input;
 *  - ISL = total input / requests; OSL = output / requests (the front end divides: no endpoint returns them).
 * GateX shows 输入 on every dashboard as the total input, cache included, like the call list (user decision
 * 2026-11-30; it overrides the earlier AIStack alignment where 输入 was the uncached figure).
 */
import type { PlatformModelStat, PlatformTrendPoint } from '@/api/adminDashboard'
import type { LatencyBucket, LatencyStats, ThroughputStats } from '@/api/dashboardAdmin'
import { bucketLabel, bucketLabels, type Granularity } from './dashboardRange'

export interface TokenTotals {
  requests: number
  /** Uncached input, as upstream records it. */
  input: number
  cacheCreation: number
  cacheRead: number
  output: number
  totalInput: number
  total: number
  /** Percent, 0 when there is no input. */
  cacheHitRate: number
  /** Undefined without requests. */
  isl?: number
  osl?: number
}

/** One row of a distribution card (a model, a plan, an API key). */
export interface DistRow {
  key: string | number
  name: string
  requests: number
  tokens: number
}

const n = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)

export function totalsOf(c: { requests: number; input: number; cacheCreation: number; cacheRead: number; output: number }): TokenTotals {
  const totalInput = c.input + c.cacheCreation + c.cacheRead
  return {
    ...c,
    totalInput,
    total: totalInput + c.output,
    cacheHitRate: totalInput > 0 ? (c.cacheRead / totalInput) * 100 : 0,
    isl: c.requests > 0 ? totalInput / c.requests : undefined,
    osl: c.requests > 0 ? c.output / c.requests : undefined
  }
}

/**
 * The figures of the window: the sum of the rows of the model split (GateX's /models, which reads the window to the
 * minute, so these are exactly the window's). A chosen model is that row alone.
 */
export function sumModels(rows: PlatformModelStat[], model = ''): TokenTotals {
  const sum = { requests: 0, input: 0, cacheCreation: 0, cacheRead: 0, output: 0 }
  for (const m of rows) {
    if (model && m.model !== model) continue
    sum.requests += n(m.requests)
    sum.input += n(m.input_tokens)
    sum.cacheCreation += n(m.cache_creation_tokens)
    sum.cacheRead += n(m.cache_read_tokens)
    sum.output += n(m.output_tokens)
  }
  return totalsOf(sum)
}

/** One point of a trend chart: the tokens of the bucket and the first-token time that GateX measured in it. */
export interface TrendRow {
  key: string
  label: string
  requests: number
  /** Uncached input, as upstream records it. */
  input: number
  output: number
  cacheCreation: number
  cacheRead: number
  /** All the input: uncached + cache write + cache read (what the 输入 series plots). */
  totalInput: number
  /** Input including the cache, plus output. */
  totalTokens: number
  /** Percent. */
  hitRate: number
  /** Null when the bucket has no streamed sample (NaN on a chart: a gap, not a zero). */
  avgTtft: number | null
  ttftSamples: number
  avgDuration: number | null
  /** The first-token P50 and P90, and the mean prefill input (uncached + cache write) of the same samples; null without one. */
  ttftP50: number | null
  ttftP90: number | null
  prefillInput: number | null
}

/**
 * The grid of the window with upstream's tokens and GateX's latency laid on it, by bucket key (both use the same
 * key, `YYYY-MM-DD`, `YYYY-MM-DD HH:00` or `YYYY-MM-DD HH:mm`). A key the grid does not have is dropped; a bucket
 * neither side has is an empty one (zero tokens, no latency), so the axis is the whole window. With the granularity a
 * minute is labelled `14:05` (`11-20 14:05` when the window spans days), see `bucketLabels`.
 */
export function trendRows(keys: string[], trend: PlatformTrendPoint[], latency: LatencyBucket[], granularity?: Granularity): TrendRow[] {
  const tokens = new Map(trend.map((p) => [p.date, p]))
  const lat = new Map(latency.map((b) => [b.date, b]))
  const labels = granularity ? bucketLabels(keys, granularity) : keys.map((k) => bucketLabel(k))
  return keys.map((key, i) => {
    const p = tokens.get(key)
    const l = lat.get(key)
    const input = n(p?.input_tokens)
    const cacheCreation = n(p?.cache_creation_tokens)
    const cacheRead = n(p?.cache_read_tokens)
    const output = n(p?.output_tokens)
    const totalInput = input + cacheCreation + cacheRead
    const samples = n(l?.ttft_sample_count)
    const ttft = l?.average_ttft_ms
    const dur = l?.average_duration_ms
    /** A figure of the bucket's TTFT samples: null without one. */
    const ofSamples = (v: number | null | undefined): number | null => (samples > 0 && typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : null)
    return {
      key,
      label: labels[i],
      requests: n(p?.requests),
      input,
      output,
      cacheCreation,
      cacheRead,
      totalInput,
      totalTokens: totalInput + output,
      hitRate: totalInput > 0 ? (cacheRead / totalInput) * 100 : 0,
      avgTtft: samples > 0 && typeof ttft === 'number' && ttft > 0 ? ttft : null,
      ttftSamples: samples,
      avgDuration: typeof dur === 'number' && dur > 0 ? dur : null,
      ttftP50: ofSamples(l?.ttft_p50_ms),
      ttftP90: ofSamples(l?.ttft_p90_ms),
      prefillInput: ofSamples(l?.prefill_input_avg)
    }
  })
}

/** AIStack's axis label of a token count (dashboard-new/page.tsx formatTokens): `650.00K`, `1.30M`, `2.00B`; below a thousand a whole number. */
export function formatTokens(v: number): string {
  if (!Number.isFinite(v)) return '-'
  if (v >= 1e9) return `${(v / 1e9).toFixed(2)}B`
  if (v >= 1e6) return `${(v / 1e6).toFixed(2)}M`
  if (v >= 1e3) return `${(v / 1e3).toFixed(2)}K`
  return Math.round(v).toLocaleString()
}

/** A latency axis label as AIStack writes it: `0ms`, `250ms`, `750ms`, `1s`, `1.8s` (seconds from a thousand ms, trailing zeros dropped). */
export function msTick(v: number): string {
  if (!Number.isFinite(v)) return '-'
  return v >= 1000 ? `${Number((v / 1000).toFixed(2))}s` : `${Math.round(v)}ms`
}

/** `—` for a figure the backend left null (no sample). */
export const DASH = '—'

/** `850ms`, `1.2s`. */
export function msText(v: number | null | undefined): string {
  if (typeof v !== 'number' || !Number.isFinite(v)) return DASH
  return v >= 1000 ? `${(v / 1000).toFixed(1)}s` : `${Math.round(v)}ms`
}

/** `18.3`, `120`: a rate in tokens per second. */
export function rateText(v: number | null | undefined): string {
  if (typeof v !== 'number' || !Number.isFinite(v) || v <= 0) return DASH
  return v >= 100 ? String(Math.round(v)) : v.toFixed(1)
}

export interface PercentileRow {
  key: string
  label: string
  /** P50, P90, P95. */
  cells: [string, string, string]
}

/**
 * Tokens per second as the reciprocal of the time per output token: `1000 / TPOT(ms)` (25ms is 40 Token/s). Every
 * rate of the range cards is derived this way from the same TPOT statistic, so the cards never disagree. Null while
 * there is no TPOT (no sample, or zero).
 */
export function tokensPerSecond(tpotMs: number | null | undefined): number | null {
  return typeof tpotMs === 'number' && Number.isFinite(tpotMs) && tpotMs > 0 ? 1000 / tpotMs : null
}

/**
 * The TPOT as it is written: one decimal below ten milliseconds, whole milliseconds from ten up. The one place the
 * rounding is done: the rate beside a TPOT is computed from THIS value, so what is shown always reads back
 * (3.25ms is written 3.3ms and gives 303 Token/s; 25.4ms is written 25ms and gives 40). Null while there is none.
 */
export function tpotShown(ms: number | null | undefined): number | null {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return null
  const r = ms < 10 ? Math.round(ms * 10) / 10 : Math.round(ms)
  return r > 0 ? r : null
}

/** `3.3ms`, `25ms`, `1.2s`; `—` without a TPOT. */
export function tpotText(ms: number | null | undefined): string {
  const r = tpotShown(ms)
  if (r === null) return DASH
  return (ms as number) < 10 ? `${r.toFixed(1)}ms` : msText(r)
}

/** The rate of a TPOT as written: 1000 / the rounded TPOT. */
export const rateOfTpot = (ms: number | null | undefined): number | null => tokensPerSecond(tpotShown(ms))

/** TTFT, TPOT, the rate (1000 / the TPOT as written, column by column) and request time, one row each; a metric without a sample has no row. */
export function latencyRows(s: { ttft: LatencyStats; tpot: LatencyStats; duration: LatencyStats }, labels: { ttft: string; tpot: string; rate: string; duration: string }): PercentileRow[] {
  const row = (key: 'ttft' | 'duration', g: LatencyStats): PercentileRow[] =>
    g.sample_count > 0 ? [{ key, label: labels[key], cells: [msText(g.p50_ms), msText(g.p90_ms), msText(g.p95_ms)] }] : []
  const t = s.tpot
  const tpot: PercentileRow[] = t.sample_count > 0 ? [{ key: 'tpot', label: labels.tpot, cells: [tpotText(t.p50_ms), tpotText(t.p90_ms), tpotText(t.p95_ms)] }] : []
  const rate: PercentileRow[] = t.sample_count > 0 ? [{ key: 'rate', label: labels.rate, cells: [rateText(rateOfTpot(t.p50_ms)), rateText(rateOfTpot(t.p90_ms)), rateText(rateOfTpot(t.p95_ms))] }] : []
  return [...row('ttft', s.ttft), ...tpot, ...rate, ...row('duration', s.duration)]
}

/** The output rate row: P90 is the rate 90% of the requests reach (the percentiles run descending). */
export function rateRow(g: ThroughputStats, label: string): PercentileRow | null {
  return g.sample_count > 0 ? { key: 'rate', label, cells: [rateText(g.p50), rateText(g.p90), rateText(g.p95)] } : null
}
