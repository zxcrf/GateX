<template>
  <OpsCard :title="t('ops.latency')" data-test="ops-latency">
    <template #action>
      <span v-if="stale" class="text-caption text-warning-700" data-test="ops-stale-latency">{{ stale }}</span>
      <!-- The unit of the buckets below, beside the title rather than in it. -->
      <span v-else class="text-caption text-fg-muted" aria-hidden="true">ms</span>
    </template>
    <GxSkeleton v-if="loading && !latency" :height="`${height}px`" />
    <PanelError v-else-if="error && !latency" :message="error" data-test="ops-latency-error" @retry="emit('retry')" />
    <!-- The requests by how long they took: the request duration's colour of every chart (metricColours.ts). -->
    <BarChart v-else :items="bars" :height="height" wrap-labels :tone="C.duration" :aria-label="t('ops.latency')" :format-value="formatNumber" :format-tick="tick" />
  </OpsCard>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpsLatencyHistogram } from '@/api/ops'
import { GxSkeleton } from '@/components/base'
import { BarChart, METRIC_COLOURS as C } from '@/components/charts'
import { formatCompact, formatNumber } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import { latencyLabel } from './latency'
import { num } from './loaded'
import OpsCard from './OpsCard.vue'

/**
 * 延迟分布: the requests of the window by how long they took (the server's buckets). The chart with its labels is as
 * high as the trends beside it (their plot and time axis); a label that has no room is left out, never broken in two.
 */
const props = withDefaults(defineProps<{ latency: OpsLatencyHistogram | null; loading: boolean; error: string; stale: string; height?: number }>(), { height: 180 })
const emit = defineEmits<{ (e: 'retry'): void }>()
const { t } = useI18n()

const bars = computed(() => (props.latency?.buckets ?? []).map((b) => ({ label: latencyLabel(String(b.range)), value: num(b.count) })))
const tick = (v: number): string => (v >= 1000 ? formatCompact(v) : String(v))
</script>
