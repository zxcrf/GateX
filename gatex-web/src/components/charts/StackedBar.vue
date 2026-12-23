<template>
  <!--
    A row's composition in one horizontal bar, without a chart library: a track of `ratio` (the row's total against the
    largest row's, so the ranking stays readable) divided among the parts (`value` of their sum). Colours are the caller's
    Tailwind classes — the model ring's palette for a model breakdown, the reader's metric colours for anything else — and
    the bar is never only colours: the parts are in its `aria-label` and in the sr-only line under it, so the composition
    is readable without a hover and by a screen reader.
  -->
  <div class="min-w-0" data-test="stacked-bar">
    <div
      class="w-full overflow-hidden rounded-full bg-ink-100"
      :style="{ height: `${height}px` }"
      :role="ariaLabel || spoken ? 'img' : 'presentation'"
      :aria-label="ariaLabel || spoken || undefined"
      data-test="stacked-bar-track"
    >
      <div class="flex h-full overflow-hidden rounded-full" :style="{ width: `${fill}%` }">
        <span
          v-for="s in drawn"
          :key="s.key"
          :class="['block h-full', s.colorClass ?? 'bg-ink-300']"
          :style="{ width: `${s.width}%` }"
          :title="s.title"
          aria-hidden="true"
          data-test="stacked-bar-segment"
        ></span>
      </div>
    </div>
    <p class="sr-only" data-test="stacked-bar-text">{{ spoken }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'

interface Segment {
  /** The identity of the part (a model name, `new_input`, `__other__`): the key of its segment. */
  key: string
  /** The name in words (the sr-only line and the title when there is no `labelText`). */
  label: string
  /** The part's share is this over the sum of the parts (§3.5: the three parts of 总 Token). */
  value: number
  /** The Tailwind background class of the part (charts/scale.ts SERIES_CLASSES, metricColours.ts). */
  colorClass?: string
  /** The part as it is written where it is read (`输入 44.3%`): the sr-only line's text for it. */
  labelText?: string
  /** The tooltip of the part (`模型 A · 1.2M（44.3%）`). */
  title?: string
}

const props = withDefaults(
  defineProps<{
    segments: Segment[]
    /** 0..1 of the track the whole bar fills: the row's total against the largest row's (sqrt or linear, the caller's). */
    ratio: number
    height?: number
    /** What the bar as a whole is (a row's models, the window's read / write split), where `segments` alone would not say it. */
    ariaLabel?: string
  }>(),
  { height: 8, ariaLabel: undefined }
)

/** A part counts with its positive share only: a missing or negative figure draws nothing. */
const positive = (n: number): number => (Number.isFinite(n) && n > 0 ? n : 0)
const total = computed(() => props.segments.reduce((sum, s) => sum + positive(s.value), 0))
const drawn = computed(() =>
  props.segments
    .filter((s) => positive(s.value) > 0)
    .map((s) => ({ ...s, width: (positive(s.value) / total.value) * 100 }))
)
const fill = computed(() => Math.min(100, Math.max(0, Number.isFinite(props.ratio) ? props.ratio * 100 : 0)))
const spoken = computed(() => drawn.value.map((s) => s.title ?? s.labelText ?? s.label).join(' · '))
</script>
