<template>
  <section class="gx-card min-w-0 p-4" :data-test="testId">
    <CardHeader :title="title" :subtitle="t('dash.trend.tokensSubtitle')" />
    <GxSkeleton v-if="state.loading && !state.data" height="268px" />
    <PanelError v-else-if="state.error" :message="state.error" :data-test="`${testId}-error`" @retry="emit('retry')" />
    <LineChart v-else :series="series" :height="220" :aria-label="title" :format-value="formatCompact" />
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxSkeleton } from '@/components/base'
import { LineChart, METRIC_COLOURS as C } from '@/components/charts'
import type { ChartSeries } from '@/components/charts/scale'
import { CardHeader, formatCompact, formatHitRate } from '@/components/house'
import { formatTokens, type TrendRow } from '../dashboardMetrics'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * Token 使用趋势: input, output and cache read per bucket (left axis) and the cache hit rate (right axis, dashed,
 * 0 to 100%). Input is all the input, cache included (uncached + cache write + cache read); the hit rate is
 * cache read / input. Each series wears its metric's colour (metricColours.ts), as on every other chart.
 */
const props = defineProps<{ state: PanelView<TrendRow[]>; title: string; testId: string; /** Also the cache write line (the member's chart has it). */ cacheWrite?: boolean }>()
const emit = defineEmits<{ (e: 'retry'): void }>()
const { t } = useI18n()

const series = computed<ChartSeries[]>(() => {
  const rows = props.state.data ?? []
  if (!rows.some((r) => r.totalTokens > 0)) return []
  const pick = (f: (r: TrendRow) => number) => rows.map((r) => ({ label: r.label, value: f(r) }))
  return [
    { key: 'input', label: t('dash.trend.input'), points: pick((r) => r.totalInput), colour: C.tokens, formatTick: formatTokens },
    { key: 'output', label: t('dash.trend.output'), points: pick((r) => r.output), colour: C.output },
    ...(props.cacheWrite ? [{ key: 'cacheWrite', label: t('dash.trend.cacheWrite'), points: pick((r) => r.cacheCreation), colour: C.cache, dashed: true }] : []),
    { key: 'cacheRead', label: t('dash.trend.cacheRead'), points: pick((r) => r.cacheRead), colour: C.cache },
    { key: 'hitRate', label: t('dash.trend.hitRate'), points: pick((r) => r.hitRate), axis: 'right', dashed: true, colour: C.neutral, max: 100, formatValue: formatHitRate, formatTick: (v) => `${Math.round(v)}%` }
  ]
})
</script>
