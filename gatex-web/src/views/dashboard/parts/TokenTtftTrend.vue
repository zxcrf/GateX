<template>
  <section class="gx-card min-w-0 p-4" data-test="dash-token-ttft-trend">
    <CardHeader :title="t('dash.trend.tokenTtft')" :subtitle="t('dash.trend.tokenTtftSubtitle')">
      <template #help>
        <GxTooltip trigger="click" :content="t('dash.trend.tokenTtftHelp')">
          <template #trigger>
            <button type="button" :title="t('dash.trend.tokenTtftHelp')" :aria-label="t('dash.trend.tokenTtft')" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption font-normal text-tertiary hover:text-brand-500" data-test="token-ttft-help-trigger"><GxIcon name="info" /></button>
          </template>
        </GxTooltip>
      </template>
    </CardHeader>
    <GxSkeleton v-if="state.loading && !state.data" height="268px" />
    <PanelError v-else-if="state.error" :message="state.error" data-test="dash-token-ttft-trend-error" @retry="emit('retry')" />
    <template v-else>
      <LineChart :series="series" :height="220" :aria-label="t('dash.trend.tokenTtft')" />
      <PanelError v-if="latencyError" class="mt-2" :message="latencyError" data-test="dash-token-ttft-latency-error" @retry="emit('retry-latency')" />
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxSkeleton, GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { LineChart, METRIC_COLOURS as C } from '@/components/charts'
import type { ChartSeries } from '@/components/charts/scale'
import { CardHeader, formatCompact } from '@/components/house'
import { formatTokens, msText, msTick, type TrendRow } from '../dashboardMetrics'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * 总 Token 与 TTFT 趋势: upstream's tokens per bucket (left axis) with GateX's mean first-token time per bucket
 * (right axis), merged by the bucket key. A bucket without a streamed sample is a gap in the TTFT line, not a zero.
 * When only the latency read fails the tokens are still drawn, with the error and its retry under the chart.
 */
const props = defineProps<{ state: PanelView<TrendRow[]>; latencyError: string }>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'retry-latency'): void }>()
const { t } = useI18n()

const series = computed<ChartSeries[]>(() => {
  const rows = props.state.data ?? []
  const nonEmpty = rows.some((r) => r.totalTokens > 0 || r.avgTtft !== null)
  if (!nonEmpty) return []
  const out: ChartSeries[] = [{ key: 'tokens', label: t('dash.trend.totalTokens'), colour: C.tokens, points: rows.map((r) => ({ label: r.label, value: r.totalTokens })), formatValue: formatCompact, formatTick: formatTokens }]
  if (!props.latencyError) out.push({ key: 'ttft', label: t('dash.trend.avgTtft'), axis: 'right', colour: C.ttft, points: rows.map((r) => ({ label: r.label, value: r.avgTtft ?? Number.NaN })), formatValue: msText, formatTick: msTick })
  return out
})
</script>
