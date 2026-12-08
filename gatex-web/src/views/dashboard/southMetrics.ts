import type { BarBucket, ErrorsInfo, PercentileKey, ProviderStat } from '@/api/dashboardAdmin'
import { DASH, msText, rateText, tpotText as tpotShownText } from './dashboardMetrics'

/** The longest window the south-bound reads answer (the server refuses more with a 400). */
export const SOUTH_MAX_DAYS = 31
export const southTooLong = (r: { start: Date; end: Date }): boolean => r.end.getTime() - r.start.getTime() > SOUTH_MAX_DAYS * 86_400_000
/** What the server says when it refuses such a window. */
export const SOUTH_RANGE_REASON = 'GATEX_PROVIDERS_RANGE_TOO_LARGE'

export const PERCENTILES: PercentileKey[] = ['p50', 'p75', 'p90', 'p95', 'p99']

/** The first token of a bucket: up to a second is normal, up to three seconds slow, beyond that bad. */
export const TTFT_SLOW_MS = 1000
export const TTFT_BAD_MS = 3000
/** A bucket where this share of the attempts failed is a fault, whatever its first-token time. */
export const FAULT_SHARE = 0.2

/** `none`: no requests. `nosample`: requests, but none with a first token (not streamed). */
export type BarTone = 'none' | 'nosample' | 'ok' | 'slow' | 'bad' | 'fault'

/** The colour of a bucket of the time bar: dark red at 20 % errors or more, else grey without requests, else by the first token. */
export function barTone(b: BarBucket): BarTone {
  const errors = b.errors ?? 0
  if (errors > 0 && errors / (b.requests + errors) >= FAULT_SHARE) return 'fault'
  if (b.requests <= 0) return 'none'
  if (b.ttft_ms === null || b.ttft_ms <= 0) return 'nosample'
  if (b.ttft_ms <= TTFT_SLOW_MS) return 'ok'
  if (b.ttft_ms <= TTFT_BAD_MS) return 'slow'
  return 'bad'
}

/** The colours of the tones (the bar and its legend). */
export const TONE_CLASS: Record<BarTone, string> = {
  none: 'bg-border',
  nosample: 'bg-ink-400',
  ok: 'bg-success-500',
  slow: 'bg-warning-500',
  bad: 'bg-danger-400',
  fault: 'bg-danger-800'
}

/**
 * `98.5%`; `—` for a share the server left null. A share below 1 is never written as 100: it stops at the last
 * figure below it (99.9%), so "almost all" does not read as "all".
 */
export function pctText(v: number | null | undefined, digits = 1): string {
  if (typeof v !== 'number' || !Number.isFinite(v)) return DASH
  const text = (v * 100).toFixed(digits)
  if (v < 1 && Number(text) >= 100) return `${(100 - 10 ** -digits).toFixed(digits)}%`
  return `${text}%`
}

/** The share of the model's tokens as a width, 0..100. */
export const barWidth = (share: number): number => Math.max(0, Math.min(100, share * 100))

/** The latency metrics of a row at the chosen percentile. */
export const pick = (d: { p50: number | null; p75: number | null; p90: number | null; p95: number | null; p99: number | null }, k: PercentileKey): number | null => d[k]

/** The time per output token as the range cards write it (`3.3ms`, `25ms`): the one helper of dashboardMetrics.ts. */
export const tpotMs = tpotShownText

export const ttftText = (p: ProviderStat, k: PercentileKey): string => msText(pick(p.ttft, k))
export const tpotText = (p: ProviderStat, k: PercentileKey): string => tpotMs(pick(p.tpot, k))
export const durationText = (p: ProviderStat, k: PercentileKey): string => msText(pick(p.duration, k))
export const outputRateText = (p: ProviderStat, k: PercentileKey): string => rateText(pick(p.output_rate, k))

/** Why the success rates are missing, as an i18n key (the reason the server gave), or '' while they are there. */
export const errorsReasonKey = (e: ErrorsInfo | null | undefined): string => (!e || e.available ? '' : e.reason === 'before_retention' ? 'dash.south.reasonRetention' : 'dash.south.reasonOps')

/** A success rate as the server's count allows: earlier attempts were dropped, so what is shown is an upper bound (`≤ 98.5%`). */
export const successText = (rate: number | null | undefined, e: ErrorsInfo | null | undefined): string => {
  const text = pctText(rate)
  return text !== DASH && e && e.dropped_attempts > 0 ? `≤ ${text}` : text
}

/** The account as the table names it: its name, or `#id` when it has none. */
export const providerName = (p: { name: string; account_id: number }): string => p.name.trim() || `#${p.account_id}`

/**
 * At most `max` cells of a time bar: up to `max` buckets each is its own cell; past it (a day by the minute) a cell is
 * the same number of buckets in a row: their requests, errors and first-token samples summed (errors null only where
 * every bucket's is), the first token the mean of all their samples (each bucket's mean weighted by its samples), the
 * start the first one's key and the end the last one's (its own end where it was already a merged cell); as the
 * server's usage.MergeBar.
 */
export function mergeBuckets(buckets: BarBucket[], max: number): BarBucket[] {
  if (buckets.length <= max) return buckets
  const size = Math.ceil(buckets.length / max)
  const out: BarBucket[] = []
  for (let i = 0; i < buckets.length; i += size) {
    const group = buckets.slice(i, i + size)
    let requests = 0
    let errors: number | null = null
    let weighted = 0
    let samples = 0
    for (const b of group) {
      requests += b.requests
      if (b.errors !== null) errors = (errors ?? 0) + b.errors
      if (b.ttft_ms !== null && b.ttft_samples > 0) {
        weighted += b.ttft_ms * b.ttft_samples
        samples += b.ttft_samples
      }
    }
    const last = group[group.length - 1]
    const end = last.end ?? (group.length > 1 ? last.start : undefined)
    out.push({ start: group[0].start, ...(end ? { end } : {}), requests, errors, ttft_ms: samples > 0 ? weighted / samples : null, ttft_samples: samples })
  }
  return out
}

/** How many buckets of a time bar have each tone, for a reader that does not see the colours. */
export function toneCounts(buckets: BarBucket[]): Record<BarTone, number> {
  const out: Record<BarTone, number> = { none: 0, nosample: 0, ok: 0, slow: 0, bad: 0, fault: 0 }
  for (const b of buckets) out[barTone(b)]++
  return out
}

/** The model of the window with the most tokens (first of the split: it comes most tokens first, but the order is not relied on). */
export function topModel(rows: Array<{ model: string; total_tokens: number }> | null | undefined): string {
  let best = ''
  let tokens = -1
  for (const r of rows ?? []) {
    if (r.total_tokens > tokens) {
      best = r.model
      tokens = r.total_tokens
    }
  }
  return best
}
