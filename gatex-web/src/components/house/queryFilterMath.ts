/**
 * The collapse math of QueryFilter, ported from AIStack's QueryFilter.tsx: given each field's width
 * (declared, not measured — a ReactNode / slot vnode width is not introspectable), how many fit the
 * main row before the rest overflow into the 更多 panel.
 *
 * GateX field cells are 200-240px tracks with an 8px gap, same as the source, so the constants carry
 * over unchanged (span:2 = 408px double track, floor estimate 200px).
 */

export interface QueryFilterFieldHint {
  /** Double-track width: sm:min-w-[408px], the whole estimate is 408. */
  span?: 1 | 2
  /** Content-fit control (switch/checkbox group): escapes the 200-240px track system. */
  fit?: 'content'
  /** Declared width for content-fit fields (the only way the collapse math can know their width). */
  estimateWidth?: number
  /** Fill the remaining row width (non-collapsing filter bands, e.g. dashboards). */
  grow?: boolean
}

const TRACK = 200
const DOUBLE_TRACK = 408
const GAP = 8
/** The collapse toggle's own width, always reserved so the measurement cannot feed back into itself. */
export const TOGGLE_RESERVE = 38

/** The width the collapse math assumes for a field (over-estimates deliberately — "宁少勿溢出"). */
export function estimateFieldWidth(hint: QueryFilterFieldHint): number {
  if (hint.span === 2) return DOUBLE_TRACK
  if (hint.fit === 'content') return hint.estimateWidth ?? TRACK
  if (hint.grow) return TRACK
  return TRACK
}

/**
 * How many of `fields` fit the main row. `zoneWidth` is the fields zone, `actionsWidth` the actions
 * cluster (both measured). Floored at 1: a narrow row always keeps one field + 更多筛选, never stacks rows.
 */
export function countVisibleFields(fields: QueryFilterFieldHint[], zoneWidth: number, actionsWidth: number): number {
  const available = zoneWidth - actionsWidth - GAP
  let used = 0
  let count = 0
  for (const field of fields) {
    const step = estimateFieldWidth(field) + (count > 0 ? GAP : 0)
    if (used + step > available) break
    used += step
    count++
  }
  return Math.max(count, 1)
}

// --- expanded grid (AIStack QueryFilter.tsx: main row and panel become one shared grid) ---

/** How many columns the shared expanded grid holds (`auto-fill minmax(200px,1fr)` track math). */
export function countGridColumns(contentWidth: number, minColumn = 200, gap = 8): number {
  return Math.max(1, Math.floor((contentWidth + gap) / (minColumn + gap)))
}

/** Expanded grid: how many track units a field spans — 1, 2 (span:2), or "full" (a >240px content-fit field). */
export function effectiveGridSpan(field: QueryFilterFieldHint): 1 | 2 | 'full' {
  if (field.span === 2) return 2
  if (field.fit === 'content' && (field.estimateWidth ?? 200) > 240) return 'full'
  return 1
}

/**
 * Expanded grid: how many leading fields fill the first row by track units (a span:2 eats two tracks,
 * an over-wide content-fit field owns the whole row or, not first, all goes to the panel).
 */
export function sliceByColumnUnits(fields: QueryFilterFieldHint[], columns: number): number {
  let units = 0
  let count = 0
  for (const field of fields) {
    const span = effectiveGridSpan(field)
    if (span === 'full') {
      if (count > 0) break
      return 1
    }
    if (count > 0 && units + span > columns) break
    units += span
    count++
  }
  return count
}
