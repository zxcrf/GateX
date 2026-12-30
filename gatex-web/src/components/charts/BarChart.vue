<template>
  <GxEmpty v-if="items.length === 0" :style="{ height: `${height}px` }" data-test="chart-empty">{{ t('chart.noData') }}</GxEmpty>
  <div v-else ref="root" class="flex flex-col" :style="{ height: `${height}px` }" role="img" :aria-label="ariaLabel || t('chart.bar')" data-test="chart-bar">
    <!-- The bars have the track to themselves: 100% of it is the largest value, whatever the labels below need. -->
    <div class="flex min-h-0 flex-1" aria-hidden="true">
      <!-- the value ticks (round ones, scale.ts niceTicks) -->
      <div class="relative shrink-0" :style="{ width: `${GUTTER}px` }" data-test="chart-bar-axis">
        <span
          v-for="(tk, i) in ticks"
          :key="i"
          class="absolute right-0 translate-y-1/2 pr-2 text-right text-caption leading-none tabular-nums text-ink-500"
          :style="{ bottom: `${tk.f * 100}%` }"
          data-test="chart-bar-tick"
        >{{ tk.text }}</span>
      </div>
      <div class="relative min-w-0 flex-1">
        <div v-for="(tk, i) in ticks" :key="i" class="absolute inset-x-0 border-t border-dashed border-border" :style="{ bottom: `${tk.f * 100}%` }" data-test="chart-grid"></div>
        <div class="absolute inset-0 flex" :style="{ gap: `${gap}px` }" data-test="chart-bar-track">
          <div v-for="(it, i) in items" :key="i" class="relative h-full min-w-0 flex-1 cursor-pointer" :data-test="`chart-bar-slot-${i}`" @click="emit('select', i)">
            <div
              v-if="it.missing"
              class="absolute bottom-0 left-1/2 h-full w-full max-w-[48px] -translate-x-1/2 rounded-t border border-dashed border-ink-300"
              :title="`${it.label} · ${t('chart.missing')}`"
              data-test="chart-bar-missing"
            ></div>
            <div
              v-else-if="share(it.value) > 0"
              :class="['absolute bottom-0 left-1/2 w-full max-w-[48px] -translate-x-1/2 rounded-t', tone ? [tone.bg, 'hover:opacity-80'] : 'bg-brand-500 hover:bg-brand-400']"
              :style="{ height: `${share(it.value) * 100}%` }"
              :title="`${it.label} · ${format(it.value)}`"
              data-test="chart-bar-item"
            ></div>
          </div>
        </div>
      </div>
    </div>
    <div class="mt-1 flex shrink-0 overflow-hidden text-caption tabular-nums text-ink-500" :style="{ gap: `${gap}px`, paddingLeft: `${GUTTER}px` }" aria-hidden="true" data-test="chart-bar-labels">
      <!-- Every bar keeps its slot so a label stays under its bar; a thinned row lets the label run over the empty slots after it. -->
      <span v-for="(it, i) in items" :key="i" :class="['min-w-0 flex-1', wrapLabels ? 'text-center leading-tight' : labelEvery === 1 ? 'truncate text-center' : 'whitespace-nowrap']" data-test="chart-bar-label">
        <!-- A bucket's label breaks before its hyphen only (100 / -200), never inside a number. Where a bar has less room
             than a label needs, only the lower ends are written (0 100 200 … 2k+): they read as the axis; the whole range is the bar's title. -->
        <template v-if="wrapLabels"><span v-for="(part, j) in hyphenParts(it.label).slice(0, lowerEndsOnly ? 1 : undefined)" :key="j" :class="['inline-block whitespace-nowrap', j > 0 && 'text-ink-400']">{{ part }}</span></template>
        <template v-else>{{ i % labelEvery === 0 ? it.label : '' }}</template>
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import GxEmpty from '../base/GxEmpty.vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { dataMax, niceTicks, type ChartPoint, type SeriesClasses } from './scale'

const props = withDefaults(
  defineProps<{
    items: ChartPoint[]
    height?: number
    ariaLabel?: string
    formatValue?: (n: number) => string
    /** Formats the ticks where the values are written otherwise (a count rounds to whole numbers, a tick of 0.25 must not). */
    formatTick?: (n: number) => string
    /** Few bars with short, fixed labels (buckets): every label is written whole, on two lines where it must (at the hyphen), never cut. */
    wrapLabels?: boolean
    /** The colour of the bars (a metric's, metricColours.ts); the brand's when absent. */
    tone?: SeriesClasses
  }>(),
  { height: 140, ariaLabel: undefined, formatValue: undefined, formatTick: undefined, wrapLabels: false, tone: undefined }
)
/** A click on a bar (`select`, its index), so a page can drill into what that bar stands for. */
const emit = defineEmits<{ (e: 'select', index: number): void }>()

const { t } = useI18n()
/** The bars share an axis of round ticks; 100% of the track is its last tick, not the largest bar. */
const axis = computed(() => niceTicks(dataMax(props.items.map((i) => i.value))))
const max = computed(() => axis.value.max)
const tickText = (n: number): string => (!Number.isFinite(n) ? '-' : (props.formatTick ?? props.formatValue)?.(n) ?? String(n))
const ticks = computed(() => axis.value.ticks.map((v) => ({ v, f: v / axis.value.max, text: tickText(v) })))
/** The gutter of the labels is as wide as the widest of them (¥1,400.0000, 1,200,000), with a floor of 48px. */
const GUTTER = computed(() => Math.max(48, Math.ceil(Math.max(...ticks.value.map((tk) => tk.text.length)) * 7) + 12))
/** 0..1 of the track; a negative or non-finite value draws nothing. */
const share = (n: number): number => (Number.isFinite(n) && n > 0 ? Math.min(n / max.value, 1) : 0)
const format = (n: number): string => (!Number.isFinite(n) ? '-' : props.formatValue ? props.formatValue(n) : String(n))

/*
 * Many bars in a narrow box: the gap shrinks before the bars do, and only every nth label is written.
 * The width is measured; until it is known (and where it cannot be) the narrowest content box the
 * layout has, a 390px phone, is assumed.
 */
const FALLBACK_WIDTH = 320
/** Room one label needs to be readable (a `MM-DD` day and some air). */
const LABEL_WIDTH = 44
const root = ref<HTMLElement | null>(null)
const width = ref(0)
let observer: ResizeObserver | null = null
// The box only exists while there is data.
watch(
  root,
  (el) => {
    observer?.disconnect()
    observer = null
    if (!el) return
    width.value = el.clientWidth
    if (typeof ResizeObserver === 'undefined') return
    observer = new ResizeObserver(() => (width.value = el.clientWidth))
    observer.observe(el)
  },
  { flush: 'post', immediate: true }
)
onBeforeUnmount(() => observer?.disconnect())

/** Width one bar has, gap included. */
const slot = computed(() => ((width.value > 0 ? width.value : FALLBACK_WIDTH) - GUTTER.value) / Math.max(props.items.length, 1))
const gap = computed(() => (slot.value >= 36 ? 12 : slot.value >= 14 ? 4 : slot.value >= 6 ? 2 : 1))
const labelEvery = computed(() => (props.wrapLabels ? 1 : Math.max(1, Math.ceil(LABEL_WIDTH / slot.value))))
/** `100-200` → `100`, `-200`: the pieces a bucket's label may be broken into. */
const hyphenParts = (label: string): string[] => label.split(/(?=-)/)
/** Bucket labels in bars narrower than a label: the upper ends would run into each other, so only the lower ends are written. */
const lowerEndsOnly = computed(() => props.wrapLabels && slot.value < LABEL_WIDTH)
</script>
