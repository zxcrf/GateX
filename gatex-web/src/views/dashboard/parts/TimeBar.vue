<template>
  <div ref="root" class="flex w-full min-w-0 items-end" :class="[tall ? 'h-6' : 'h-4', dense ? 'gap-0' : 'gap-px']" role="img" :aria-label="summary" data-test="time-bar">
    <span v-for="b in cells" :key="b.start" class="min-w-0 flex-1" :class="[TONE_CLASS[barTone(b)], tall ? 'h-6' : 'h-4', dense ? '' : 'rounded-[1px]']" :title="titleOf(b)" :data-tone="barTone(b)" data-test="time-bar-cell" />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useResizeObserver } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import type { BarBucket } from '@/api/dashboardAdmin'
import { formatNumber } from '@/components/house'
import { msText } from '../dashboardMetrics'
import { barTone, mergeBuckets, toneCounts, TONE_CLASS, type BarTone } from '../southMetrics'

/**
 * 时间条: a cell per bucket, green / amber / red by the first token, dark red where 20 % of the attempts failed, grey
 * without requests. The cells shrink to the width of the column (it never grows with the number of buckets), and
 * past about 72 of them, or below 4 pixels each, lose their gaps. A cell is at least MIN_CELL_PX wide: past as many
 * buckets as the bar has room for (an hour by the minute in the table's column, a day by the minute anywhere; at
 * most MAX_CELLS) a cell is several buckets in a row, summed (`mergeBuckets`), as a cell of no width shows nothing.
 */
const props = defineProps<{ buckets: BarBucket[]; tall?: boolean }>()
const { t } = useI18n()

const DENSE_AFTER = 72
const MAX_CELLS = 180
const MIN_CELL_PX = 2
/** The width of the bar once laid out (0 before, and where nothing is laid out). */
const root = ref<HTMLElement | null>(null)
const width = ref(0)
useResizeObserver(root, (entries) => {
  width.value = entries[0]?.contentRect.width ?? 0
})
const maxCells = computed(() => (width.value > 0 ? Math.min(MAX_CELLS, Math.max(1, Math.floor(width.value / MIN_CELL_PX))) : MAX_CELLS))
const cells = computed(() => mergeBuckets(props.buckets, maxCells.value))
const dense = computed(() => cells.value.length > DENSE_AFTER || (width.value > 0 && width.value / Math.max(1, cells.value.length) < 4))

const NAMES: Array<[BarTone, string]> = [
  ['ok', 'dash.south.legendOk'],
  ['slow', 'dash.south.legendSlow'],
  ['bad', 'dash.south.legendBad'],
  ['fault', 'dash.south.legendFault'],
  ['nosample', 'dash.south.legendNoSample'],
  ['none', 'dash.south.legendNone']
]
/** `时间条：正常 ≤ 1s 12，偏慢 ≤ 3s 3，…`: the cells of each colour. */
const summary = computed(() => {
  const n = toneCounts(cells.value)
  return `${t('dash.south.timeBar')}: ${NAMES.filter(([tone]) => n[tone] > 0).map(([tone, key]) => `${t(key)} ${n[tone]}`).join(', ')}`
})

const titleOf = (b: BarBucket): string => {
  const lines = [b.end ? `${b.start} ~ ${b.end}` : b.start, `${t('dash.south.requests')} ${formatNumber(b.requests)}`]
  if (b.ttft_ms !== null) lines.push(`TTFT ${msText(b.ttft_ms)}`)
  if (b.errors !== null && b.errors > 0) lines.push(`${t('dash.south.errors')} ${formatNumber(b.errors)}`)
  return lines.join('\n')
}
</script>
