export interface ChartPoint {
  label: string
  value: number
  /** The bucket could not be fully summarized (issue 198): a bar draws a dashed placeholder, never a zero. */
  missing?: boolean
}

export interface Coord {
  x: number
  y: number
  label: string
  value: number
  /** The value is not a number: the line breaks here (a gap, not a zero). */
  gap?: boolean
}

/** One line of a multi-series chart. */
export interface ChartSeries {
  key: string
  label: string
  points: ChartPoint[]
  /** `right`: scaled to its own maximum, which the right edge of the chart names. */
  axis?: 'left' | 'right'
  dashed?: boolean
  /**
   * The series' colour: an index into SERIES_CLASSES (default: the series' own position), or the classes of a metric
   * (metricColours.ts METRIC_COLOURS: a metric wears one colour on every chart).
   */
  colour?: number | SeriesClasses
  /** Formats this series' values in the tooltip (and the right axis). */
  formatValue?: (n: number) => string
  /** Formats the ticks of this series' axis where they are written otherwise than the tooltip's values (AIStack: `200.00K` on the axis). */
  formatTick?: (n: number) => string
  /** The fixed top of this series' axis (a percentage: 100) instead of its own maximum. */
  max?: number
}

const finite = (n: number): number => (Number.isFinite(n) && n > 0 ? n : 0)

/**
 * The top of the value axis: the largest value, whatever its magnitude (costs are often far below 1), and 1
 * when nothing is positive (an all-zero series still has a baseline).
 */
export function axisMax(values: number[]): number {
  const max = Math.max(0, ...values.map(finite))
  return max > 0 ? max : 1
}

/** The largest positive value, 0 when there is none (the axis then is the original's 0..4, see niceTicks). */
export const dataMax = (values: number[]): number => Math.max(0, ...values.map(finite))

export interface NiceAxis {
  /** The top of the axis: the last tick, never below the largest value. */
  max: number
  step: number
  /** 0, step, 2 step ... max. */
  ticks: number[]
}

const round12 = (n: number): number => Number(n.toPrecision(12))

/**
 * AIStack's axis: recharts-scale 0.4.5 `getNiceTickValues([0, max], 5, true)` (calculateStep / getFormatStep), in plain
 * numbers (the original uses decimal.js: every product is rounded to 12 digits instead, so 0.15 stays 0.15).
 * Zero and four equal steps; the step is max / 4 with its ratio to the next power of ten rounded UP to a multiple of
 * 0.05 (0.1 when the power has one digit, so whole units): 0.57 gives 0 / 0.15 ... 0.6, 76,000 gives 0 / 20,000 ... 80,000.
 * Where the steps would still need more than five ticks to cover the data the step is bumped by one unit of that
 * multiple (the original's correction factor). An axis with nothing positive is the original's single-value case: 0..4.
 */
export function niceTicks(top: number): NiceAxis {
  if (!(Number.isFinite(top) && top > 0)) return { max: 4, step: 1, ticks: [0, 1, 2, 3, 4] }
  const rough = top / 4
  const digits = Math.floor(Math.log10(rough)) + 1
  const power = 10 ** digits
  const scale = digits === 1 ? 0.1 : 0.05
  const ratio = round12(rough / power / scale)
  let step = 0
  for (let correction = 0; correction < 100; correction++) {
    step = round12((Math.ceil(ratio) + correction) * scale * power)
    // (the original's recursion: more ticks needed than five, bump the step; the top tick must not be below the data either, as with a tail like 0.6000000000000001)
    if (Math.ceil(round12(top / step)) + 1 <= 5 && step * 4 >= top) break
  }
  return { max: round12(step * 4), step, ticks: [0, 1, 2, 3, 4].map((i) => round12(i * step)) }
}

/**
 * Screen coordinates of an evenly spaced series inside a `w` x `h` box with `pad` on every side.
 * One point sits in the middle so it can still be drawn.
 */
export function coords(points: ChartPoint[], w: number, h: number, pad = 6, top?: number): Coord[] {
  const max = top ?? axisMax(points.map((p) => p.value))
  const inner = { w: w - pad * 2, h: h - pad * 2 }
  return points.map((p, i) => ({
    x: points.length === 1 ? w / 2 : pad + (inner.w * i) / (points.length - 1),
    y: pad + inner.h - (finite(p.value) / max) * inner.h,
    label: p.label,
    value: p.value,
    ...(Number.isFinite(p.value) ? {} : { gap: true })
  }))
}

/**
 * `M x y L x y ...` for the line, and the same path closed down to the baseline for the area fill.
 * A gap (a value that is not a number) breaks the line: it restarts after the gap, and a point alone between
 * gaps is drawn as a zero-length stroke (a dot, with round caps). The area is drawn over the points that exist.
 */
export function paths(cs: Coord[], h: number, pad = 6): { line: string; area: string } {
  // The runs of points between gaps.
  const runs: Coord[][] = []
  for (const c of cs) {
    if (c.gap) runs.push([])
    else if (runs.length === 0) runs.push([c])
    else runs[runs.length - 1].push(c)
  }
  const drawn = runs.filter((r) => r.length > 0)
  if (drawn.length === 0) return { line: '', area: '' }
  const at = (c: Coord): string => `${c.x.toFixed(1)} ${c.y.toFixed(1)}`
  const base = h - pad
  // A run alone is a zero-length stroke (a dot, with round caps).
  const lineOf = (r: Coord[]): string => (r.length === 1 ? `M${at(r[0])} L${at(r[0])}` : r.map((c, i) => `${i === 0 ? 'M' : 'L'}${at(c)}`).join(' '))
  // Each run is closed down to the baseline on its own: the fill never spans a gap.
  const areaOf = (r: Coord[]): string => `${lineOf(r)} L${r[r.length - 1].x.toFixed(1)} ${base} L${r[0].x.toFixed(1)} ${base} Z`
  return { line: drawn.map(lineOf).join(' '), area: drawn.map(areaOf).join(' ') }
}

/**
 * The same runs as `paths`, drawn as monotone cubic curves (recharts `type="monotone"`, as AIStack's charts are):
 * `M x y C ...` per run; the curve never overshoots between two points, so a flat stretch stays flat.
 */
export function smoothPaths(cs: Coord[], h: number, pad = 6): { line: string; area: string } {
  const runs: Coord[][] = []
  for (const c of cs) {
    if (c.gap) runs.push([])
    else if (runs.length === 0) runs.push([c])
    else runs[runs.length - 1].push(c)
  }
  const drawn = runs.filter((r) => r.length > 0)
  if (drawn.length === 0) return { line: '', area: '' }
  const n = (v: number): string => v.toFixed(1)
  const at = (c: Coord): string => `${n(c.x)} ${n(c.y)}`
  const base = h - pad
  const lineOf = (r: Coord[]): string => {
    if (r.length === 1) return `M${at(r[0])} L${at(r[0])}`
    if (r.length === 2) return `M${at(r[0])} L${at(r[1])}`
    // Fritsch-Carlson tangents.
    const k = r.length
    const dx: number[] = []
    const m: number[] = []
    for (let i = 0; i < k - 1; i++) {
      dx.push(r[i + 1].x - r[i].x)
      m.push(dx[i] === 0 ? 0 : (r[i + 1].y - r[i].y) / dx[i])
    }
    const tangent: number[] = [m[0]]
    for (let i = 1; i < k - 1; i++) tangent.push(m[i - 1] * m[i] <= 0 ? 0 : (m[i - 1] + m[i]) / 2)
    tangent.push(m[k - 2])
    for (let i = 0; i < k - 1; i++) {
      if (m[i] === 0) {
        tangent[i] = 0
        tangent[i + 1] = 0
        continue
      }
      const a = tangent[i] / m[i]
      const b = tangent[i + 1] / m[i]
      const q = a * a + b * b
      if (q > 9) {
        const t = 3 / Math.sqrt(q)
        tangent[i] = t * a * m[i]
        tangent[i + 1] = t * b * m[i]
      }
    }
    let d = `M${at(r[0])}`
    for (let i = 0; i < k - 1; i++) {
      const h3 = dx[i] / 3
      d += ` C${n(r[i].x + h3)} ${n(r[i].y + tangent[i] * h3)} ${n(r[i + 1].x - h3)} ${n(r[i + 1].y - tangent[i + 1] * h3)} ${at(r[i + 1])}`
    }
    return d
  }
  const areaOf = (r: Coord[]): string => `${lineOf(r)} L${n(r[r.length - 1].x)} ${base} L${n(r[0].x)} ${base} Z`
  return { line: drawn.map(lineOf).join(' '), area: drawn.map(areaOf).join(' ') }
}

export interface Slice {
  label: string
  value: number
  /** Index into SERIES_CLASSES (default: the slice's own position): a category keeps its colour whichever others are present. */
  colour?: number
}

/** Share (0..1) of each slice; non-positive values count as 0, an empty total gives all 0. */
export function shares(slices: Slice[]): number[] {
  const total = slices.reduce((s, x) => s + finite(x.value), 0)
  return slices.map((x) => (total > 0 ? finite(x.value) / total : 0))
}

/** The Tailwind classes that colour one series: its line, its legend dot, its area and its axis text. */
export interface SeriesClasses {
  readonly stroke: string
  readonly bg: string
  readonly fill: string
  readonly text: string
}

/** Categorical colours of the house palette, in order of use (Tailwind classes, light theme). */
export const SERIES_CLASSES: readonly SeriesClasses[] = [
  // AIStack dashboard CHART_COLORS / TOKEN_TREND_COLORS shades, keeping the house order (brand, success, warning, danger, …).
  { stroke: 'stroke-brand-500', bg: 'bg-brand-500', fill: 'fill-brand-500', text: 'text-brand-500' },
  { stroke: 'stroke-success-400', bg: 'bg-success-400', fill: 'fill-success-400', text: 'text-success-400' },
  { stroke: 'stroke-warning-400', bg: 'bg-warning-400', fill: 'fill-warning-400', text: 'text-warning-500' },
  { stroke: 'stroke-danger-400', bg: 'bg-danger-400', fill: 'fill-danger-400', text: 'text-danger-400' },
  { stroke: 'stroke-brand-300', bg: 'bg-brand-300', fill: 'fill-brand-300', text: 'text-brand-300' },
  { stroke: 'stroke-success-600', bg: 'bg-success-600', fill: 'fill-success-600', text: 'text-success-600' },
  { stroke: 'stroke-warning-600', bg: 'bg-warning-600', fill: 'fill-warning-600', text: 'text-warning-600' },
  { stroke: 'stroke-danger-300', bg: 'bg-danger-300', fill: 'fill-danger-300', text: 'text-danger-300' },
  /** Index 8: grey, for "the rest" (never reached by cycling in order of use for fewer than nine series). */
  { stroke: 'stroke-ink-400', bg: 'bg-ink-400', fill: 'fill-ink-400', text: 'text-ink-400' }
]

/** The classes of a series: its metric's own, else the categorical slot of its index (or of its position). */
export const seriesClasses = (colour: number | SeriesClasses | undefined, position: number): SeriesClasses =>
  typeof colour === 'object' ? colour : SERIES_CLASSES[(colour ?? position) % SERIES_CLASSES.length]
