import type { UsageRecord } from '@/api/usageRecords'

/**
 * 耗时 column of the call list: the first token, the total time and the output rate, as upstream's usage table reads
 * them (frontend/src/utils/latencyHealth.ts: same thresholds and formula, written again here).
 *
 * First token: under 10s is fine, 10-30s slowish, 30-60s slow, 60s and over critical. Total time: a stream is long by
 * nature, so the thresholds are 1min / 3min / 5min.
 */
export type LatencySeverity = 'good' | 'warn' | 'slow' | 'critical'

interface Thresholds {
  warn: number
  slow: number
  critical: number
}

export const FIRST_TOKEN_THRESHOLDS_MS: Thresholds = { warn: 10_000, slow: 30_000, critical: 60_000 }
export const DURATION_THRESHOLDS_MS: Thresholds = { warn: 60_000, slow: 180_000, critical: 300_000 }

const classify = (ms: number, th: Thresholds): LatencySeverity => (ms >= th.critical ? 'critical' : ms >= th.slow ? 'slow' : ms >= th.warn ? 'warn' : 'good')
export const firstTokenSeverity = (ms: number): LatencySeverity => classify(ms, FIRST_TOKEN_THRESHOLDS_MS)
export const durationSeverity = (ms: number): LatencySeverity => classify(ms, DURATION_THRESHOLDS_MS)

/* The palette has three hues: the two middle tiers are two shades of the warning one. Whole class names, for the scanner. */
export const LATENCY_TEXT: Record<LatencySeverity, string> = {
  good: 'text-success-600',
  warn: 'text-warning-700',
  slow: 'text-danger-700',
  critical: 'text-danger-500'
}
/*
 * Text on white needs 4.5:1: success-600 6.1, warning-700 5.9, danger-700 7.7, danger-500 4.7. warning-500 (3.5) and
 * warning-600 (4.1) fail it, so the amber tier is 700 and the "slow" tier moves to the darker red-brown, which is
 * far enough from both amber and the critical red. The bars are graphics (3:1 is enough), so they keep the lighter ones.
 */
/** The bar of a call without a first token: the total time's tier alone. */
export const LATENCY_BAR: Record<LatencySeverity, string> = {
  good: 'bg-success-500',
  warn: 'bg-warning-400',
  slow: 'bg-warning-600',
  critical: 'bg-danger-500'
}
/** The upper end of the gradient bar (the first token's tier) and its lower end (the total time's). */
export const LATENCY_BAR_FROM: Record<LatencySeverity, string> = {
  good: 'from-success-500',
  warn: 'from-warning-400',
  slow: 'from-warning-600',
  critical: 'from-danger-500'
}
export const LATENCY_BAR_TO: Record<LatencySeverity, string> = {
  good: 'to-success-500',
  warn: 'to-warning-400',
  slow: 'to-warning-600',
  critical: 'to-danger-500'
}

/**
 * A duration as upstream's table writes it (UsageTable.vue formatDuration): `850ms`, `1.25s`, `2m 5s`, `1h 3m`; `-`
 * when there is none. For the first-token and total-time figures of the 耗时 cell only; the CSV keeps raw milliseconds.
 */
export function formatDuration(ms: number | null | undefined): string {
  if (ms == null) return '-'
  if (ms < 1000) return `${Math.round(ms)}ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(2)}s`
  const totalSec = Math.round(ms / 1000)
  if (totalSec < 3600) return `${Math.floor(totalSec / 60)}m ${totalSec % 60}s`
  return `${Math.floor(totalSec / 3600)}h ${Math.floor((totalSec % 3600) / 60)}m`
}

/** Request types upstream counts a rate for. */
const RATE_TYPES = ['sync', 'stream', 'ws_v2', 'cyber']

/**
 * Output tokens per second of the generation, the first-token wait left out: output_tokens × 1000 ÷ (duration_ms −
 * first_token_ms), the 口径 of the dashboards' 输出速率 (usage/dashboard.go latencySample: a stream with a first token
 * and a duration past it). The output may include reasoning tokens. Null for a call without a first token (a
 * non-streamed call: its wait cannot be taken out), an image call, another request type, no output, or a duration
 * not past the first token.
 */
export function outputRate(
  r: Pick<UsageRecord, 'output_tokens' | 'duration_ms' | 'first_token_ms' | 'image_count' | 'image_output_tokens' | 'billing_mode' | 'request_type'>
): number | null {
  const out = r.output_tokens
  const ms = r.duration_ms
  const first = r.first_token_ms
  if ((r.image_count ?? 0) > 0 || (r.image_output_tokens ?? 0) > 0 || r.billing_mode === 'image') return null
  if (r.request_type && !RATE_TYPES.includes(r.request_type)) return null
  if (!Number.isFinite(out) || out <= 0 || ms == null || !Number.isFinite(ms) || first == null || !Number.isFinite(first) || first <= 0) return null
  const generation = ms - first
  if (generation <= 0) return null
  return (out * 1000) / generation
}

/** `45.2 tok/s`, or — when there is no rate. */
export function outputRateLabel(r: Parameters<typeof outputRate>[0]): string {
  const v = outputRate(r)
  return v === null ? '—' : `${v.toFixed(1)} tok/s`
}

/** The CSV figure: the rate with one decimal and no unit, empty when there is none. */
export function outputRateCsv(r: Parameters<typeof outputRate>[0]): string {
  const v = outputRate(r)
  return v === null ? '' : v.toFixed(1)
}
