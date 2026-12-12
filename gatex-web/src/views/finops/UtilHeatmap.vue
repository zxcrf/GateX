<template>
  <div class="min-w-0" data-test="finops-heatmap">
    <!-- What is under the pointer, in words; the cells' titles say the same on hover. -->
    <p class="mb-2 h-5 truncate text-caption tabular-nums text-fg-muted" aria-live="polite" data-test="finops-heat-readout">
      {{ active ? t('finops.util.heatCell', { day: dayLabel(active.d), hour: pad(active.h), value: pct(grid[active.d][active.h]) }) : '' }}
    </p>
    <div class="overflow-x-auto">
      <div class="min-w-[560px]" role="img" :aria-label="t('finops.util.heatAria')" @mouseleave="active = null">
        <div v-for="(row, d) in grid" :key="d" class="flex items-center gap-[2px] py-[1px]">
          <span class="w-10 shrink-0 text-caption text-fg-muted">{{ dayLabel(d) }}</span>
          <span
            v-for="(v, h) in row"
            :key="h"
            :class="['h-6 min-w-0 flex-1 rounded-sm', shade(v), active && active.d === d && active.h === h && 'ring-2 ring-ink-900 ring-offset-1']"
            :title="t('finops.util.heatCell', { day: dayLabel(d), hour: pad(h), value: pct(v) })"
            data-test="finops-heat-cell"
            @mouseenter="active = { d, h }"
            @click="active = { d, h }"
          ></span>
        </div>
        <!-- the hours, and the window the tidal advice works in -->
        <div class="mt-1 flex gap-[2px] text-caption tabular-nums text-fg-muted" aria-hidden="true">
          <span class="w-10 shrink-0"></span>
          <span v-for="h in 24" :key="h" class="min-w-0 flex-1 text-center">{{ (h - 1) % 3 === 0 ? h - 1 : '' }}</span>
        </div>
        <div v-if="window" class="mt-1 flex gap-[2px]" aria-hidden="true">
          <span class="w-10 shrink-0"></span>
          <span class="relative h-4 flex-1">
            <span class="absolute inset-y-0 border-t-2 border-ink-400 pt-0.5 text-caption leading-none text-fg-muted" :style="{ left: `${(window.start / 24) * 100}%`, width: `${((window.end - window.start) / 24) * 100}%` }">
              <span class="whitespace-nowrap">{{ window.label }}</span>
            </span>
          </span>
        </div>
      </div>
    </div>
    <!-- The scale: one hue, light to dark, with the bin edges written out. -->
    <div class="mt-3 flex flex-wrap items-center gap-2 text-caption text-fg-muted" data-test="finops-heat-legend">
      <span>{{ t('finops.util.heatLow') }}</span>
      <span class="flex items-end gap-[2px]">
        <span v-for="(b, i) in BINS" :key="i" class="flex flex-col items-center gap-0.5">
          <span :class="['h-3 w-12 rounded-sm', b.cls]"></span>
          <span class="tabular-nums">{{ i === 0 ? `<${b.lt * 100}%` : i === BINS.length - 1 ? `≥${BINS[i - 1].lt * 100}%` : `${BINS[i - 1].lt * 100}–${b.lt * 100}%` }}</span>
        </span>
      </span>
      <span>{{ t('finops.util.heatHigh') }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { pct } from './finopsModel'

defineProps<{
  /** grid[weekday 周一..周日][hour 0..23], 0..1. */
  grid: number[][]
  /** A span of hours to mark under the axis (the off-peak window). */
  window?: { start: number; end: number; label: string }
}>()

const { t } = useI18n()
const active = ref<{ d: number; h: number } | null>(null)
const pad = (n: number) => String(n).padStart(2, '0')
const dayLabel = (d: number) => t(`finops.util.weekdays.d${d + 1}`)

/** Sequential: the brand hue only, light to dark; the upper edge of each bin (the last has none). */
const BINS = [
  { lt: 0.2, cls: 'bg-brand-50 ring-1 ring-inset ring-brand-100' },
  { lt: 0.3, cls: 'bg-brand-100' },
  { lt: 0.4, cls: 'bg-brand-200' },
  { lt: 0.5, cls: 'bg-brand-300' },
  { lt: 0.6, cls: 'bg-brand-400' },
  { lt: Infinity, cls: 'bg-brand-600' }
]
const shade = (v: number) => (BINS.find((b) => v < b.lt) ?? BINS[BINS.length - 1]).cls
</script>
