<template>
  <!-- 吞吐趋势: requests per second on the left, tokens per second on the right -->
  <OpsCard :title="title ?? t('ops.chart.throughput')" data-test="ops-throughput-trend">
    <template #action><span v-if="stale" class="text-caption text-warning-700" data-test="ops-stale-throughput-trend">{{ stale }}</span></template>
    <!-- Click a group (or, without groups, a platform) to make it the page's filter. -->
    <div v-if="pickable && chips.length && !empty" class="mb-3 flex flex-wrap gap-2" data-test="ops-chips">
      <button
        v-for="c in chips"
        :key="c.key"
        type="button"
        :title="c.title"
        class="inline-flex items-center justify-center gap-1 rounded-full border border-border px-3 py-1.5 text-xs font-semibold text-ink-600 transition-colors hover:border-brand-300"
        data-test="ops-chip"
        @click="c.pick()"
      >
        <span class="max-w-[160px] truncate">{{ c.label }}</span>
        <span class="tabular-nums text-fg-muted">{{ formatNumber(c.count) }}</span>
      </button>
    </div>
    <GxSkeleton v-if="!snapshot && !error" :height="`${height}px`" />
    <PanelError v-else-if="!snapshot" :message="error" data-test="ops-snapshot-error" @retry="emit('retry')" />
    <GxEmpty v-else-if="empty" :style="{ height: `${height}px` }" data-test="ops-throughput-empty">{{ t('ops.chart.emptyRequests') }}</GxEmpty>
    <LineChart v-else :series="series" area :height="height" :aria-label="t('ops.chart.throughput')" :format-value="rate" />
  </OpsCard>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpsSnapshot } from '@/api/ops'
import { platformLabel } from '@/api/limits'
import { GxSkeleton, GxEmpty } from '@/components/base'
import { LineChart, METRIC_COLOURS as C, type ChartSeries } from '@/components/charts'
import { formatCompact, formatNumber } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import { num } from './loaded'
import { bucketLabel } from './opsFilters'
import OpsCard from './OpsCard.vue'

/**
 * 吞吐趋势 (QPS against TPS, two axes, both as AIStack shows them). On the ops page a chip names a group or platform of the
 * window and makes it the page's filter; a page without that filter (the dashboard) sets `pickable` off.
 */
const props = withDefaults(
  defineProps<{
    snapshot: OpsSnapshot | null
    error: string
    /** The window is longer than a day: the x axis carries the date. */
    longWindow: boolean
    stale: string
    pickable?: boolean
    /** The dashboard calls it 实时吞吐. */
    title?: string
    /** The label of a bucket on the axis: the browser's wall clock unless the page says another. */
    label?: (iso: string, long: boolean) => string
    /** The height of the chart in px. */
    height?: number
  }>(),
  { pickable: true, title: undefined, label: bucketLabel, height: 160 }
)
const emit = defineEmits<{ (e: 'selectPlatform', platform: string): void; (e: 'selectGroup', id: number): void; (e: 'retry'): void }>()
const { t } = useI18n()

const rate = (v: number): string => (v >= 100 ? formatNumber(v) : String(Number(v.toFixed(2))))
/** A tick of an axis: a rate below a thousand as it is (0.25), from a thousand up compact (200K, not 200000). */
const tick = (v: number): string => (v >= 1000 ? formatCompact(v) : String(v))

const trend = computed(() => props.snapshot?.throughput_trend)
const series = computed<ChartSeries[]>(() => {
  const pts = trend.value?.points ?? []
  const label = (p: { bucket_start: string }) => props.label(p.bucket_start, props.longWindow)
  return [
    // The requests' navy and the tokens' blue of every chart (metricColours.ts).
    { key: 'qps', label: t('ops.qps'), colour: C.requests, formatTick: tick, points: pts.map((p) => ({ label: label(p), value: num(p.qps) })) },
    { key: 'tps', label: t('ops.tps'), axis: 'right', colour: C.tokens, formatValue: rate, formatTick: tick, points: pts.map((p) => ({ label: label(p), value: num(p.tps) })) }
  ]
})

/** Nothing was requested (or failed) in the window: an empty chart says so, instead of a flat zero line with a "1" on its axis. */
const empty = computed(() => (trend.value?.points ?? []).reduce((s, p) => s + num(p.request_count), 0) <= 0)

const chips = computed(() => {
  const groups = trend.value?.top_groups ?? []
  if (groups.length > 0) return groups.map((g) => ({ key: `g${g.group_id}`, label: g.group_name || `#${g.group_id}`, count: num(g.request_count), title: t('ops.chart.pickGroup', { name: g.group_name || g.group_id }), pick: () => emit('selectGroup', g.group_id) }))
  return (trend.value?.by_platform ?? []).map((p) => ({ key: `p${p.platform}`, label: platformLabel(p.platform), count: num(p.request_count), title: t('ops.chart.pickPlatform', { name: platformLabel(p.platform) }), pick: () => emit('selectPlatform', p.platform) }))
})
</script>
