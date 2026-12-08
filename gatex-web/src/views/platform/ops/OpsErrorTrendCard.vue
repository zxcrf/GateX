<template>
  <!-- 错误趋势: the three counts, with their totals in the legend -->
  <OpsCard :title="t('ops.chart.errors')" data-test="ops-error-trend">
    <template #action><span v-if="stale" class="text-caption text-warning-700" data-test="ops-stale-error-trend">{{ stale }}</span></template>
    <GxSkeleton v-if="!snapshot && !error" :height="`${height}px`" />
    <PanelError v-else-if="!snapshot" :message="error" data-test="ops-error-trend-error" @retry="emit('retry')" />
    <GxEmpty v-else-if="empty" :style="{ height: `${height}px` }" data-test="ops-error-trend-empty">{{ t('ops.chart.emptyErrors') }}</GxEmpty>
    <LineChart v-else :series="series" :height="height" :aria-label="t('ops.chart.errors')" :format-value="formatNumber" :format-tick="String" />
  </OpsCard>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpsSnapshot } from '@/api/ops'
import { GxSkeleton, GxEmpty } from '@/components/base'
import { LineChart, METRIC_COLOURS as C, type ChartSeries } from '@/components/charts'
import { formatNumber } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import { num } from './loaded'
import { bucketLabel } from './opsFilters'
import OpsCard from './OpsCard.vue'

/** 错误趋势: the errors on their SLA basis (requests that count, upstream without 429/529, business-limited). */
const props = withDefaults(
  defineProps<{
    snapshot: OpsSnapshot | null
    error: string
    longWindow: boolean
    stale: string
    /** The label of a bucket on the axis: the browser's wall clock unless the page says another. */
    label?: (iso: string, long: boolean) => string
    /** The height of the chart in px. */
    height?: number
  }>(),
  { label: bucketLabel, height: 160 }
)
const emit = defineEmits<{ (e: 'retry'): void }>()
const { t } = useI18n()

const points = computed(() => props.snapshot?.error_trend?.points ?? [])
const empty = computed(() => points.value.reduce((s, p) => s + num(p.error_count_sla) + num(p.upstream_error_count_excl_429_529) + num(p.business_limited_count), 0) <= 0)

const series = computed<ChartSeries[]>(() => {
  const pts = points.value
  const one = (key: string, text: string, pick: (p: (typeof pts)[number]) => number, extra: Partial<ChartSeries> = {}): ChartSeries => {
    const rows = pts.map((p) => ({ label: props.label(p.bucket_start, props.longWindow), value: num(pick(p)) }))
    return { key, label: `${text} ${formatNumber(rows.reduce((s, p) => s + p.value, 0))}`, points: rows, ...extra }
  }
  return [
    // Red is errors only (metricColours.ts): dark the SLA errors; the upstream's, a part of them, the 错误分布 card's
    // 上游 red, dashed; 业务限制 (not an SLA error) the grey it has in 错误分布.
    one('sla', t('ops.chart.errorsSla'), (p) => p.error_count_sla, { colour: C.slaErrors }),
    one('upstream', t('ops.chart.upstreamExcl'), (p) => p.upstream_error_count_excl_429_529, { colour: C.errors, dashed: true }),
    one('limited', t('ops.chart.businessLimited'), (p) => p.business_limited_count, { colour: C.neutral })
  ]
})
</script>
