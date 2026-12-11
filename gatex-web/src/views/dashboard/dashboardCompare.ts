/**
 * The comparison of the dashboard's tiles with the window before, after AIStack's dashboard
 * (lib/admin-dashboard-token-metrics.ts periodOverPercentChange, formatPercentChange): the change in percent, shown as a
 * coloured pill with an arrow (`deltaOf`). The caller reads the previous window (dashboardRange.ts previousWindow).
 */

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

/** Which way a figure is better: more requests, a higher hit rate (`up`); less waiting (`down`); neither (`none`: ISL / OSL). */
export type Better = 'up' | 'down' | 'none'

/**
 * The change of a figure as the cards show it, a pill with an arrow: its text (`+12.3%`, formatPercentChange), the way it
 * went, and whether that is good (green), bad (red) or neither (grey: no change once rounded, or a figure with no better
 * way). Null where there is nothing to compare with (no previous figure above 0): the card then shows no pill.
 */
export interface Delta {
  text: string
  dir: 'up' | 'down' | 'flat'
  tone: 'good' | 'bad' | 'flat'
}

export function deltaOf(current: number | null | undefined, previous: number | null | undefined, better: Better): Delta | null {
  const change = periodOverPercentChange(current, previous)
  if (change === null) return null
  const text = formatPercentChange(change)
  const rounded = Number(change.toFixed(1))
  if (rounded === 0) return { text, dir: 'flat', tone: 'flat' }
  const dir = rounded > 0 ? 'up' : 'down'
  return { text, dir, tone: better === 'none' ? 'flat' : dir === better ? 'good' : 'bad' }
}
