import type { LatencyStats, LiveCounts, LiveDashboard, LiveLatency, LiveModel, LivePhase } from '@/api/dashboardAdmin'
import { DASH } from './dashboardMetrics'

/**
 * 实时在途: the helpers of the live block (LiveInflight.vue). The figures are the server's (GET
 * /gatex/admin/dashboard/live); here they are only turned into text and tones.
 */

/** How often the live block asks (the instances publish every 2s). */
export const LIVE_POLL_MS = 5000

const pad = (n: number): string => String(n).padStart(2, '0')

/** An age: `850ms`, `12.3s`, `4m05s`, `1h02m`. */
export function ageText(ms: number | null | undefined): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) return DASH
  if (ms < 1000) return `${Math.round(ms)}ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`
  const s = Math.floor(ms / 1000)
  if (s < 3600) return `${Math.floor(s / 60)}m${pad(s % 60)}s`
  return `${Math.floor(s / 3600)}h${pad(Math.floor((s % 3600) / 60))}m`
}

export type LiveTone = 'ok' | 'warn' | 'bad'

/** The gateway's stall time when the answer does not say it (live.StallAfter). */
export const LIVE_STALL_MS = 60_000

/** A wait for the first output is slow from half the stall time on (30s of 60s): before it counts as stuck. */
export const slowAfter = (stallMs: number = LIVE_STALL_MS): number => stallMs / 2

/**
 * The state of a set of in-flight requests: `bad` when any has been without output for the stall time (queued or
 * waiting that long, or stalled after output); `warn` when any waits for a slot or an account (排队), or has waited
 * for its first output for half the stall time; else `ok`. How long a request has run says nothing here: a long
 * answer that is still producing output is fine (`over_1m` and the like are shown, never judged).
 */
export function liveTone(c: LiveCounts | null | undefined, stallMs: number = LIVE_STALL_MS): LiveTone {
  if (!c) return 'ok'
  if (c.silent > 0 || c.stalled > 0) return 'bad'
  if (c.queued > 0 || (c.oldest_without_output_ms !== null && c.oldest_without_output_ms >= slowAfter(stallMs))) return 'warn'
  return 'ok'
}

/** The in-flight requests lift a P99 at least twofold: the finished ones no longer tell how long a request takes. */
export const isLifted = (lift: number | null): boolean => lift !== null && lift >= 2

/** What the block says first: `stale` when what is shown could not be refreshed, `idle` with nothing in flight, else the tone. */
export type LiveHealth = 'stale' | 'idle' | LiveTone

/**
 * The verdict of the block: the tone of the totals, raised to `warn` when the in-flight requests lift a P99 of the
 * last minutes twofold (the same rule that marks the row of the table); `idle` with nothing in flight; `stale`
 * when the figures on screen are old (the refresh failed), whatever they say.
 */
export function liveHealth(d: Pick<LiveDashboard, 'totals' | 'latency' | 'stall_after_ms'> | null | undefined, stale = false): LiveHealth {
  if (stale) return 'stale'
  if (!d || d.totals.in_flight <= 0) return 'idle'
  const tone = liveTone(d.totals, d.stall_after_ms || LIVE_STALL_MS)
  if (tone === 'ok' && latencyCompare(d.latency).some((r) => isLifted(r.lift))) return 'warn'
  return tone
}

/** The place of each phase in the order a request passes through them (停滞 before 收尾: it is the one to see). A phase the API adds must be given a place here. */
const PHASE_ORDER: Record<LivePhase, number> = { queued: 0, waiting: 1, streaming: 2, stalled: 3, finishing: 4 }
export const LIVE_PHASES: readonly LivePhase[] = (Object.keys(PHASE_ORDER) as LivePhase[]).sort((a, b) => PHASE_ORDER[a] - PHASE_ORDER[b])

/** The in-flight requests by phase: the segments of the bar and the figures under it. */
export function livePhases(c: LiveCounts): Array<{ key: LivePhase; value: number }> {
  return LIVE_PHASES.map((key) => ({ key, value: Math.max(0, c[key] || 0) }))
}

export const TONE_TEXT: Record<LiveTone, string> = { ok: 'text-fg', warn: 'text-warning-700', bad: 'text-danger-500' }

/** A count that is a problem when above zero: its tone. */
export const countTone = (n: number, bad = true): string => (n > 0 ? (bad ? TONE_TEXT.bad : TONE_TEXT.warn) : TONE_TEXT.ok)

/** `P50 / P99` of one metric, as ages (`889ms`, `2.4s`, `32m19s`): with the in-flight requests folded in they reach minutes. */
export function pairText(s: LatencyStats | null | undefined): string {
  if (!s || s.sample_count === 0) return DASH
  return `${ageText(s.p50_ms)} / ${ageText(s.p99_ms)}`
}

/** A P99 lift as written: `×1.3`, `×12`, `×2,181`. */
export function liftText(lift: number | null): string {
  if (lift === null) return DASH
  return `×${lift >= 9.95 ? Math.round(lift).toLocaleString('en-US') : lift.toFixed(1)}`
}

/**
 * How much the in-flight requests lift a metric's P99: the factor (≥ 1) when both are known, else null. A backlog
 * shows here first: the finished requests may still look fine while the waiting ones already took minutes.
 */
export function p99Lift(completed: LatencyStats | null | undefined, all: LatencyStats | null | undefined): number | null {
  const a = completed?.p99_ms
  const b = all?.p99_ms
  if (typeof a !== 'number' || typeof b !== 'number' || a <= 0) return null
  return b / a
}

/** The rows of the latency comparison. */
export function latencyCompare(l: LiveLatency | null | undefined): Array<{ key: 'ttft' | 'tpot' | 'duration'; completed: LatencyStats; all: LatencyStats; lift: number | null }> {
  if (!l) return []
  return (['ttft', 'tpot', 'duration'] as const).map((key) => ({ key, completed: l.completed[key], all: l.with_in_flight[key], lift: p99Lift(l.completed[key], l.with_in_flight[key]) }))
}

/** The in-flight requests of one model on one account (0: not yet assigned); null when it has none. */
export function accountLive(d: LiveDashboard | null | undefined, model: string, accountId: number): LiveCounts | null {
  const m = d?.models.find((x) => x.model === model)
  return m?.accounts.find((a) => a.account_id === accountId)?.counts ?? null
}

/**
 * The accounts of a model with requests in flight that are not among `known` (the south table's rows): an account
 * whose every request hangs has no finished row in the window. The requests not yet given an account are the live
 * block's (排队), not an account's.
 */
export function liveOnlyAccounts(d: LiveDashboard | null | undefined, model: string, known: number[]): LiveModel['accounts'] {
  const m = d?.models.find((x) => x.model === model)
  if (!m) return []
  const seen = new Set(known)
  return m.accounts.filter((a) => a.account_id > 0 && !seen.has(a.account_id))
}

/** `x / y` with the share, or a dash: how many of `of` a figure covers. */
export function coverageText(n: number | undefined, of: number | undefined): string {
  if (typeof n !== 'number' || typeof of !== 'number' || of <= 0) return DASH
  return `${n}/${of} (${Math.round((n / of) * 100)}%)`
}
