<template>
  <!-- 平均上游切换趋势: the last five hours, whatever the page's window is -->
  <OpsCard :title="t('ops.chart.switchTrend')" data-test="ops-switch-trend">
    <template #action>
      <span v-if="stale" class="text-caption text-warning-700" data-test="ops-stale-switch-trend">{{ stale }}</span>
      <!-- Its own window, not the page's: said where the other cards say what is theirs. -->
      <span v-else class="text-caption text-fg-muted" data-test="ops-switch-window">{{ t('ops.chart.switchWindow') }}</span>
    </template>
    <GxSkeleton v-if="loading && !trend" :height="`${height}px`" />
    <PanelError v-else-if="error && !trend" :message="error" data-test="ops-switch-error" @retry="emit('retry')" />
    <GxEmpty v-else-if="empty" :style="{ height: `${height}px` }" data-test="ops-switch-empty">{{ t('ops.chart.emptyRequests') }}</GxEmpty>
    <LineChart v-else :series="series" area :height="height" :aria-label="t('ops.chart.switchTrend')" :format-value="(n) => n.toFixed(3)" />
  </OpsCard>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpsThroughputTrend } from '@/api/ops'
import { GxSkeleton, GxEmpty } from '@/components/base'
import { LineChart, METRIC_COLOURS as C, type ChartSeries } from '@/components/charts'
import PanelError from '@/views/dashboard/PanelError.vue'
import { num } from './loaded'
import { bucketLabel } from './opsFilters'
import OpsCard from './OpsCard.vue'

/** 平均上游切换趋势: the upstream switches per request in each bucket of the last five hours (the throughput trend read, switch counts). */
const props = withDefaults(defineProps<{ trend: OpsThroughputTrend | null; loading: boolean; error: string; stale: string; height?: number }>(), { height: 160 })
const emit = defineEmits<{ (e: 'retry'): void }>()
const { t } = useI18n()

const empty = computed(() => (props.trend?.points ?? []).reduce((s, p) => s + num(p.request_count), 0) <= 0)

/** Account switches per request in each bucket (0 for a bucket without requests). */
const series = computed<ChartSeries[]>(() => [
  {
    key: 'switch',
    label: t('ops.chart.switchRate'),
    // A ratio, no count of its own: the grey of every chart (metricColours.ts).
    colour: C.neutral,
    points: (props.trend?.points ?? []).map((p) => ({ label: bucketLabel(p.bucket_start, false), value: num(p.request_count) > 0 ? num(p.switch_count) / num(p.request_count) : 0 }))
  }
])
</script>
