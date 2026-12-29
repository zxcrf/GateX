<template>
  <GxEmpty v-if="empty" :style="{ height: `${height}px` }" data-test="chart-empty">{{ t('chart.noData') }}</GxEmpty>

  <!-- Several series: a dot legend at the left under the card's title (the dot carries the colour, the name is plain
       text), value ticks on both sides, dashed grid, smooth lines, a tooltip card at the pointer. -->
  <figure v-else-if="multi" class="relative m-0" data-test="chart-multi">
    <ul class="mb-2 flex min-h-[16px] flex-wrap items-center gap-x-4 gap-y-1 text-caption text-fg-muted" data-test="chart-legend">
      <li v-for="(s, i) in series" :key="s.key" class="flex items-center gap-1.5" :data-test="`chart-legend-${s.key}`">
        <span :class="['h-2 w-2 shrink-0 rounded-full', colour(s, i).text, s.dashed ? 'border-2 border-current' : colour(s, i).bg]" aria-hidden="true"></span>
        <span>{{ s.label }}</span>
      </li>
    </ul>
    <!-- What is under the finger or the pointer, in words (the card below is visual only). -->
    <p class="sr-only" aria-live="polite" data-test="chart-readout">{{ active === null ? '' : hoverText(active) }}</p>
    <div class="relative" :style="{ height: `${height + X_AXIS}px` }">
      <!-- the value ticks -->
      <span
        v-for="(tk, i) in leftTicks"
        :key="`l${i}`"
        class="pointer-events-none absolute left-0 -translate-y-1/2 pr-2 text-right text-caption tabular-nums text-ink-500"
        :style="{ top: `${tk.y}px`, width: `${GUTTER_L}px` }"
        :data-test="i === leftTicks.length - 1 ? 'chart-axis-left' : 'chart-tick-left'"
      >{{ format(tk.v) }}</span>
      <template v-if="hasRight">
        <span
          v-for="(tk, i) in rightTicks"
          :key="`r${i}`"
          :class="['pointer-events-none absolute right-0 -translate-y-1/2 pl-2 text-left text-caption tabular-nums', rightText]"
          :style="{ top: `${tk.y}px`, width: `${GUTTER_R}px` }"
          :data-test="i === rightTicks.length - 1 ? 'chart-axis-right' : 'chart-tick-right'"
        >{{ format(tk.v, 'right') }}</span>
      </template>
      <!-- the plot -->
      <div ref="plot" class="absolute top-0" :style="{ left: `${GUTTER_L}px`, right: `${hasRight ? GUTTER_R : 8}px`, height: `${height}px` }" @mouseleave="active = null">
        <svg
          :viewBox="`0 0 ${W} ${height}`"
          preserveAspectRatio="none"
          class="block h-full w-full overflow-visible"
          role="img"
          :aria-label="ariaLabel || t('chart.line')"
        >
          <line v-for="(tk, i) in leftTicks" :key="i" x1="0" :x2="W" :y1="tk.y" :y2="tk.y" stroke="var(--border)" stroke-width="1" stroke-dasharray="2 4" vector-effect="non-scaling-stroke" data-test="chart-grid" />
          <template v-for="(s, i) in drawn" :key="s.key">
            <path v-if="area && s.cs.length > 1 && i === 0" :d="s.shape.area" :class="['opacity-10', colour(s, i).fill]" />
            <path
              v-if="s.cs.length > 1"
              :d="s.shape.line"
              fill="none"
              :class="colour(s, i).stroke"
              stroke-width="2"
              stroke-linejoin="round"
              :stroke-linecap="s.dashed ? undefined : 'round'"
              :stroke-dasharray="s.dashed ? '6 4' : undefined"
              vector-effect="non-scaling-stroke"
              :data-test="`chart-path-${s.key}`"
            />
            <!-- One point is not a line: draw it, so a one-day window does not read as an empty chart. -->
            <circle v-if="s.cs.length === 1" :cx="s.cs[0].x" :cy="s.cs[0].y" r="4" :class="colour(s, i).fill" :data-test="`chart-dot-${s.key}`" />
          </template>
        </svg>
        <!-- the cursor at the active position -->
        <span v-if="active !== null" class="pointer-events-none absolute inset-y-0 w-px bg-ink-200" :style="{ left: `${xPct(active)}%` }" aria-hidden="true"></span>
        <!-- A column per x position, centred on its point: hovering or touching it names the time and every series' value there.
             Past DENSE positions (a day by the minute) one band finds the position under the pointer instead. -->
        <div class="absolute inset-0" aria-hidden="true">
          <span v-if="dense" class="absolute inset-0" data-test="chart-hover-band" @mousemove="pointAt" @click="pickAt"></span>
          <template v-else>
            <span
              v-for="(_label, i) in labels"
              :key="i"
              class="absolute top-0 h-full"
              :style="column(i)"
              :title="hoverText(i)"
              data-test="chart-hover"
              @mouseenter="active = i"
              @click="select(i)"
            ></span>
          </template>
        </div>
        <div
          v-if="active !== null"
          class="pointer-events-none absolute top-2 z-10 min-w-[140px] rounded-md border border-border bg-white p-3 text-caption shadow-card"
          :style="tipStyle(active)"
          aria-hidden="true"
          data-test="chart-tooltip"
        >
          <p class="font-medium text-ink-900">{{ labels[active] }}</p>
          <p v-for="(s, i) in series" :key="s.key" class="mt-1 flex items-center gap-1.5 whitespace-nowrap text-ink-500">
            <span :class="['h-2 w-2 shrink-0 rounded-full', colour(s, i).bg]"></span>
            {{ s.label }}：<span class="tabular-nums text-ink-900">{{ valueOf(s, active) }}</span>
          </p>
        </div>
      </div>
      <!-- the time ticks -->
      <div class="pointer-events-none absolute bottom-0 h-5" :style="{ left: `${GUTTER_L}px`, right: `${hasRight ? GUTTER_R : 8}px` }" aria-hidden="true" data-test="chart-x-ticks">
        <span
          v-for="x in xTicks"
          :key="x.i"
          class="absolute top-0 whitespace-nowrap text-caption tabular-nums text-ink-500"
          :style="x.style"
        >{{ labels[x.i] }}</span>
      </div>
    </div>
  </figure>

  <figure v-else class="m-0" data-test="chart-line">
    <svg
      :viewBox="`0 0 ${W} ${height}`"
      preserveAspectRatio="none"
      class="block w-full overflow-visible"
      :style="{ height: `${height}px` }"
      role="img"
      :aria-label="ariaLabel || t('chart.line')"
    >
      <line v-for="g in grid" :key="g" x1="0" :x2="W" :y1="g" :y2="g" stroke="var(--border)" stroke-width="1" stroke-dasharray="2 4" vector-effect="non-scaling-stroke" />
      <path v-if="area && cs.length > 1" :d="shape.area" :class="[one.fill, 'opacity-10']" data-test="chart-area" />
      <path v-if="cs.length > 1" :d="shape.line" fill="none" :class="one.stroke" stroke-width="2" stroke-linejoin="round" vector-effect="non-scaling-stroke" data-test="chart-line-path" />
      <!-- One point is not a line: draw it, so a one-day window does not read as an empty chart. -->
      <circle v-if="cs.length === 1" :cx="cs[0].x" :cy="cs[0].y" r="4" :class="one.fill" data-test="chart-line-dot" />
    </svg>
    <!-- Dots are HTML so they stay round while the SVG stretches; shown on hover (recharts activeDot). -->
    <div class="pointer-events-none relative -mt-[var(--h)]" :style="{ '--h': `${height}px`, height: `${height}px` }" aria-hidden="true">
      <span
        v-for="(c, i) in cs"
        :key="i"
        :class="['pointer-events-auto absolute h-2 w-2 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-surface transition-opacity', one.bg, cs.length > 1 ? 'opacity-0 hover:opacity-100' : '']"
        :style="{ left: `${(c.x / W) * 100}%`, top: `${c.y}px` }"
        :title="`${c.label} · ${format(c.value)}`"
        data-test="chart-point"
      ></span>
    </div>
    <figcaption class="mt-1 flex justify-between text-caption text-ink-500">
      <span class="truncate">{{ points[0].label }}</span>
      <span v-if="points.length > 1" class="truncate">{{ points[points.length - 1].label }}</span>
    </figcaption>
  </figure>
</template>

<script setup lang="ts">
import GxEmpty from '../base/GxEmpty.vue'
import { computed, ref } from 'vue'
import { useResizeObserver } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { coords, dataMax, niceTicks, seriesClasses, smoothPaths, type ChartPoint, type ChartSeries, type SeriesClasses } from './scale'

const props = withDefaults(
  defineProps<{
    /** One series, drawn with dots (the simple chart). */
    points?: ChartPoint[]
    /** Several series sharing the x positions of the first one: legend, optional right axis, one tooltip per position. */
    series?: ChartSeries[]
    /** Fill under the line (the first series of a multi-series chart). */
    area?: boolean
    /** The colour of the one-series chart (a metric's, metricColours.ts); the brand's when absent. */
    tone?: SeriesClasses
    height?: number
    ariaLabel?: string
    /** Formats a value of the left axis and of a series without its own formatter. */
    formatValue?: (n: number) => string
    /** Formats the ticks of the left axis where the values are written otherwise (a count rounds, a tick 0.25 must not). */
    formatTick?: (n: number) => string
  }>(),
  { points: () => [], series: undefined, area: false, tone: undefined, height: 160, ariaLabel: undefined, formatValue: undefined, formatTick: undefined }
)

/**
 * A click on a position of the multi-series chart (`select`, the index into the first series' points), so a page can
 * drill into what that position stands for. A one-series chart is a picture of one value per slot and emits nothing.
 */
const emit = defineEmits<{ (e: 'select', index: number): void }>()
function select(index: number): void {
  active.value = index
  emit('select', index)
}
function pickAt(e: MouseEvent): void {
  pointAt(e)
  if (active.value !== null) select(active.value)
}

const { t } = useI18n()
const W = 600
const multi = computed(() => (props.series?.length ?? 0) > 0)
const empty = computed(() => (multi.value ? (props.series ?? []).every((s) => s.points.length === 0) : props.points.length === 0))

/* ---- one series ---- */
const one = computed(() => props.tone ?? seriesClasses(undefined, 0))
const cs = computed(() => coords(props.points, W, props.height))
const shape = computed(() => smoothPaths(cs.value, props.height))
const grid = computed(() => [6, props.height / 2, props.height - 6])

/* ---- the frame of a multi-series chart ---- */
const GUTTER_L = 56
const GUTTER_R = 60
const X_AXIS = 24
/** The height `coords` draws a value `v` of an axis ending at `top` at. */
const yOf = (v: number, top: number): number => 6 + (props.height - 12) * (1 - v / top)
/** A value that is not a number (a gap in the series) reads `-`, never `NaN`. */
const format = (n: number, axis: 'left' | 'right' = 'left'): string => {
  if (!Number.isFinite(n)) return '-'
  const f = axis === 'right' ? rightFormat.value : leftFormat.value
  return f ? f(n) : String(n)
}

/* ---- several series ---- */
const series = computed(() => props.series ?? [])
const labels = computed(() => (series.value[0]?.points ?? []).map((p) => p.label))
/** Each axis has AIStack's ticks of its own (scale.ts niceTicks: zero and four steps), so the right ticks sit on the left grid lines. */
const leftAxis = computed(() => niceTicks(dataMax(series.value.filter((s) => s.axis !== 'right').flatMap((s) => s.points.map((p) => p.value)))))
const hasRight = computed(() => series.value.some((s) => s.axis === 'right'))
const rightAxis = computed(() => niceTicks(series.value.find((s) => s.axis === 'right' && s.max)?.max ?? dataMax(series.value.filter((s) => s.axis === 'right').flatMap((s) => s.points.map((p) => p.value)))))
const leftMax = computed(() => leftAxis.value.max)
const rightMax = computed(() => rightAxis.value.max)
const leftTicks = computed(() => leftAxis.value.ticks.map((v) => ({ v, y: yOf(v, leftAxis.value.max) })))
const rightTicks = computed(() => rightAxis.value.ticks.map((v) => ({ v, y: yOf(v, rightAxis.value.max) })))
/** The left axis is formatted by the chart's formatter, else by the first left series' own (a chart whose series each know their unit). */
const leftFormat = computed(() => series.value.find((s) => s.axis !== 'right' && s.formatTick)?.formatTick ?? props.formatTick ?? props.formatValue ?? series.value.find((s) => s.axis !== 'right' && s.formatValue)?.formatValue)
const rightFormat = computed(() => series.value.find((s) => s.axis === 'right')?.formatTick ?? series.value.find((s) => s.axis === 'right')?.formatValue)
const drawn = computed(() =>
  series.value.map((s) => {
    const list = coords(s.points, W, props.height, 6, s.axis === 'right' ? rightMax.value : leftMax.value)
    return { ...s, cs: list, shape: smoothPaths(list, props.height) }
  })
)
const colour = (s: ChartSeries, i: number) => seriesClasses(s.colour, i)
const valueOf = (s: ChartSeries, i: number): string => {
  const v = s.points[i]?.value
  if (v === undefined || !Number.isFinite(v)) return '-'
  const f = s.formatValue ?? props.formatValue
  return f ? f(v) : String(v)
}
const active = ref<number | null>(null)
/** Past this many positions there is no column per position (each with its own text): one band reads the pointer. */
const DENSE = 240
const dense = computed(() => labels.value.length > DENSE)
/** The position under the pointer on the band: the nearest point (`coords` places position i at 6 + (W - 12) i / (n - 1)). */
function pointAt(e: MouseEvent): void {
  const n = labels.value.length
  const box = (e.currentTarget as HTMLElement).getBoundingClientRect()
  if (n === 0 || box.width <= 0) return
  const x = ((e.clientX - box.left) / box.width) * W
  active.value = Math.min(n - 1, Math.max(0, Math.round(((x - 6) / (W - 12)) * (n - 1))))
}
/** The box of the hover column of position `i`: centred on the point the chart draws there (see `coords`). */
function column(i: number): { left: string; width: string } {
  const n = labels.value.length
  if (n <= 1) return { left: '0%', width: '100%' }
  const step = ((W - 12) / (n - 1) / W) * 100
  const x = ((6 + ((W - 12) * i) / (n - 1)) / W) * 100
  // The end columns stop at the edges of the chart.
  const left = Math.max(0, x - step / 2)
  const right = Math.min(100, x + step / 2)
  return { left: `${left.toFixed(3)}%`, width: `${(right - left).toFixed(3)}%` }
}
/** The x of position `i` in percent of the plot (as `coords` places it). */
function xPct(i: number): number {
  const n = labels.value.length
  if (n <= 1) return 50
  return ((6 + ((W - 12) * i) / (n - 1)) / W) * 100
}
/** The tooltip card sits right of the cursor, or left of it past the middle. */
function tipStyle(i: number): Record<string, string> {
  const x = xPct(i)
  return x > 55 ? { right: `calc(${(100 - x).toFixed(3)}% + 12px)` } : { left: `calc(${x.toFixed(3)}% + 12px)` }
}
/** The plot's width, so the time ticks keep their distance (recharts minTickGap) on a narrow card. */
const plot = ref<HTMLElement | null>(null)
const plotWidth = ref(0)
useResizeObserver(plot, (entries) => {
  plotWidth.value = entries[0]?.contentRect.width ?? 0
})
/** Up to five time ticks, evenly spread and at least ~100px apart; the first starts at the left edge, the last ends at the right one. */
const xTicks = computed(() => {
  const n = labels.value.length
  if (n === 0) return []
  const room = plotWidth.value > 0 ? Math.max(2, Math.floor(plotWidth.value / 100)) : 5
  const count = Math.min(n, 5, room)
  const idx = count === 1 ? [0] : Array.from({ length: count }, (_, k) => Math.round(((n - 1) * k) / (count - 1)))
  return [...new Set(idx)].map((i, k, all) => {
    const x = xPct(i)
    const style: Record<string, string> =
      k === 0 && all.length > 1 ? { left: '0' } : k === all.length - 1 && all.length > 1 ? { right: '0' } : { left: `${x.toFixed(3)}%`, transform: 'translateX(-50%)' }
    return { i, style }
  })
})
/** The right axis is written in the colour of its series (AIStack: the TTFT ticks in the TTFT colour). */
const rightText = computed(() => {
  const i = series.value.findIndex((s) => s.axis === 'right')
  return i < 0 ? 'text-ink-500' : colour(series.value[i], i).text
})
const hoverText = (i: number): string => `${labels.value[i] ?? ''} · ${series.value.map((s) => `${s.label} ${valueOf(s, i)}`).join(' · ')}`
</script>
