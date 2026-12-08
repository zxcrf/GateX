<template>
  <section class="grid grid-cols-1 gap-4 xl:grid-cols-3" data-test="drill-trends">
    <div v-for="c in cards" :key="c.key" class="min-w-0 rounded-lg border border-border bg-surface p-4" :data-test="`drill-trend-${c.key}`">
      <h3 class="gx-card-title mb-4">{{ c.title }}</h3>
      <GxSkeleton v-if="c.source.loading && !c.source.data" height="200px" />
      <PanelError v-else-if="c.source.error" :message="c.source.error" :data-test="`drill-trend-${c.key}-error`" @retry="c.key === 'latency' ? emit('retry-latency') : emit('retry')" />
      <LineChart v-else :series="c.series" :height="180" :aria-label="c.title" :format-value="c.format" />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxSkeleton } from '@/components/base'
import { LineChart, METRIC_COLOURS as C } from '@/components/charts'
import type { ChartSeries } from '@/components/charts/scale'
import { formatCompact, formatNumber } from '@/components/house'
import { formatTokens, msText, msTick, type TrendRow } from '../dashboardMetrics'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * The three trends of a drill-down page: tokens (input, which includes the cache; output; cache write; cache read), requests, and latency
 * (mean first-token time and mean response time, GateX's; a bucket without a sample is a gap). Each series wears its
 * metric's colour (metricColours.ts), as on every other chart.
 */
const props = defineProps<{ /** Tokens and requests (upstream's trend). */ state: PanelView<TrendRow[]>; /** Latency (GateX's trend): its own loading and error. */ latency: PanelView<TrendRow[]> }>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'retry-latency'): void }>()
const { t } = useI18n()

const cards = computed(() => {
  const rows = props.state.data ?? []
  const lat = props.latency.data ?? []
  const pick = (f: (r: TrendRow) => number) => rows.map((r) => ({ label: r.label, value: f(r) }))
  const some = (f: (r: TrendRow) => boolean): boolean => rows.some(f)
  const token: ChartSeries[] = some((r) => r.totalTokens > 0)
    ? [
        { key: 'input', label: t('dash.trend.input'), points: pick((r) => r.totalInput), colour: C.tokens, formatTick: formatTokens },
        { key: 'output', label: t('dash.trend.output'), points: pick((r) => r.output), colour: C.output },
        { key: 'cacheWrite', label: t('dash.trend.cacheWrite'), points: pick((r) => r.cacheCreation), colour: C.cache, dashed: true },
        { key: 'cacheRead', label: t('dash.trend.cacheRead'), points: pick((r) => r.cacheRead), colour: C.cache }
      ]
    : []
  const requests: ChartSeries[] = some((r) => r.requests > 0) ? [{ key: 'requests', label: t('dash.drill.requests'), points: pick((r) => r.requests), colour: C.requests }] : []
  const latency: ChartSeries[] =
    lat.some((r) => r.avgTtft !== null || r.avgDuration !== null)
      ? [
          { key: 'ttft', label: t('dash.trend.avgTtft'), points: lat.map((r) => ({ label: r.label, value: r.avgTtft ?? Number.NaN })), colour: C.ttft, formatTick: msTick },
          { key: 'duration', label: t('dash.trend.avgDuration'), points: lat.map((r) => ({ label: r.label, value: r.avgDuration ?? Number.NaN })), colour: C.duration }
        ]
      : []
  return [
    { key: 'token', title: t('dash.trend.tokens'), series: token, format: formatCompact, source: props.state },
    { key: 'requests', title: t('dash.drill.requestTrend'), series: requests, format: formatNumber, source: props.state },
    { key: 'latency', title: t('dash.drill.latencyTrend'), series: latency, format: msText, source: props.latency }
  ]
})
</script>
