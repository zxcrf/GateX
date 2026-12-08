<template>
  <div class="flex min-w-0 flex-1 flex-col" data-test="ops-throughput">
    <div class="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
      <h3 class="gx-kpi-label">{{ t('ops.throughput') }}</h3>
      <span v-if="stale" class="text-caption text-warning-700" data-test="ops-stale-throughput">{{ stale }}</span>
    </div>
    <Segmented class="mt-1.5" :model-value="window" :options="windowOptions" :label="t('ops.realtimeWindow')" data-test="ops-realtime-window" @update:model-value="(w) => emit('update:window', w)" />
    <!-- A read that failed is told as that, never as "the monitor is off". -->
    <PanelError v-if="error && !realtime" class="mt-3" :message="error" data-test="ops-realtime-error" @retry="emit('retry')" />
    <template v-else>
      <!-- Every figure has its name (`dt`, hidden where the unit beside it says it already). -->
      <dl class="mt-2 flex flex-wrap items-baseline gap-x-5 gap-y-1" data-test="ops-rates">
        <div class="flex items-baseline gap-1">
          <dt class="sr-only">{{ t('ops.current') }} {{ t('ops.qps') }}</dt>
          <dd class="flex items-baseline gap-1"><span class="gx-kpi-value gx-kpi-value-lg" data-test="ops-rate-qps">{{ show(qps?.current) }}</span><span class="text-caption text-fg-muted" aria-hidden="true">{{ t('ops.qps') }}</span></dd>
        </div>
        <div class="flex items-baseline gap-1">
          <dt class="sr-only">{{ t('ops.current') }} {{ t('ops.tps') }}</dt>
          <dd class="flex items-baseline gap-1"><span class="gx-kpi-value gx-kpi-value-lg" data-test="ops-rate-tps">{{ show(tps?.current) }}</span><span class="text-caption text-fg-muted" aria-hidden="true">{{ t('ops.tps') }}</span></dd>
        </div>
      </dl>
      <dl class="mt-2 grid grid-cols-2 gap-x-5 text-body tabular-nums text-fg">
        <div>
          <dt class="text-caption text-fg-muted">{{ t('ops.peak') }}</dt>
          <dd><span data-test="ops-rate-qpsPeak">{{ show(peakOf(qps)) }}</span> <span class="text-caption text-fg-muted">{{ t('ops.qps') }}</span></dd>
          <dd><span data-test="ops-rate-tpsPeak">{{ show(peakOf(tps)) }}</span> <span class="text-caption text-fg-muted">{{ t('ops.tps') }}</span></dd>
        </div>
        <div>
          <dt class="text-caption text-fg-muted">{{ t('ops.average') }}</dt>
          <dd><span data-test="ops-rate-qpsAvg">{{ show(qps?.avg) }}</span> <span class="text-caption text-fg-muted">{{ t('ops.qps') }}</span></dd>
          <dd><span data-test="ops-rate-tpsAvg">{{ show(tps?.avg) }}</span> <span class="text-caption text-fg-muted">{{ t('ops.tps') }}</span></dd>
        </div>
      </dl>
      <!-- The QPS of the page's window as a line: where the figure above sits in it. -->
      <div v-if="spark" class="mt-3 min-h-[56px] flex-1">
        <svg class="h-full min-h-[56px] w-full text-brand-500" viewBox="0 0 120 32" preserveAspectRatio="none" aria-hidden="true" data-test="ops-spark">
          <polygon :points="spark.area" class="fill-current opacity-10" />
          <polyline :points="spark.line" fill="none" stroke="currentColor" stroke-width="1.5" vector-effect="non-scaling-stroke" stroke-linejoin="round" />
        </svg>
      </div>
    </template>
    <p v-if="realtime && !realtime.enabled" class="mt-2 text-caption text-fg-muted" data-test="ops-realtime-off">{{ t('ops.realtimeOff') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpsRate, OpsRealtime, OpsRealtimeWindow } from '@/api/ops'
import { formatNumber, Segmented } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import { num } from './loaded'

/**
 * 实时吞吐: the current, peak and average QPS and TPS of a short window (1 / 5 / 30 minutes or an hour, never
 * longer than the window of the page), from the realtime read alone. While the realtime monitor is switched off
 * in the ops settings the server answers zeros and says so; that is shown (0, with the note). A read that failed
 * is an error (with a retry) while there is nothing to show, and a stale mark once there is.
 */
const props = defineProps<{
  realtime: OpsRealtime | null
  window: OpsRealtimeWindow
  windows: OpsRealtimeWindow[]
  /** Of the realtime read only: the other panels have their own. */
  stale: string
  error: string
  /** The QPS of the page's window (the snapshot's throughput buckets), for the line under the figures. */
  trend?: number[]
}>()
const emit = defineEmits<{ (e: 'update:window', w: OpsRealtimeWindow): void; (e: 'retry'): void }>()
const { t } = useI18n()

const qps = computed<OpsRate | undefined>(() => props.realtime?.summary?.qps)
const tps = computed<OpsRate | undefined>(() => props.realtime?.summary?.tps)
const rate = (v: number): string => (v >= 100 ? formatNumber(v) : String(Number(v.toFixed(2))))
/** Nothing read yet: a dash. Read (even with no summary, as when the monitor is off): the figure, 0 for what is missing. */
const show = (v: unknown): string => (props.realtime ? rate(num(v)) : '-')
/**
 * The server's peak and current come from different statistics, so a peak below the current figure does happen
 * (observed: current 7.9, peak 7.8). The peak is never shown lower than what is happening now.
 */
const peakOf = (r: OpsRate | undefined): number | undefined => (props.realtime ? Math.max(num(r?.current), num(r?.peak)) : undefined)
/** A line needs two points and some traffic: a flat zero line says nothing. */
const spark = computed(() => {
  const v = (props.trend ?? []).filter((x) => Number.isFinite(x))
  const max = Math.max(0, ...v)
  if (v.length < 2 || max <= 0) return null
  const pts = v.map((y, i) => `${((i / (v.length - 1)) * 120).toFixed(1)},${(30 - (y / max) * 28).toFixed(1)}`)
  return { line: pts.join(' '), area: `0,32 ${pts.join(' ')} 120,32` }
})
const windowOptions = computed(() => props.windows.map((w) => ({ value: w, label: w })))
</script>
