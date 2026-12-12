<template>
  <section class="gx-card min-w-0 overflow-hidden" data-test="finops-util">
    <div class="px-4 pt-4">
      <CardHeader :title="t('finops.util.title')" :subtitle="t('finops.util.subtitle', { month: report.month.label, gpus: a.nodes * a.gpusPerNode })" class="!mb-3" />
    </div>
    <!-- Five figures in one strip, parted by hairlines. -->
    <div class="grid grid-cols-2 gap-px border-y border-border bg-border sm:grid-cols-3 xl:grid-cols-5" data-test="finops-util-kpis">
      <GxStatCard cell :title="t('finops.util.avg')" :value="pct(u.avg)" :help="t('finops.kpi.utilHelp')" />
      <GxStatCard cell :title="t('finops.util.p95')" :value="pct(u.p95)" :help="t('finops.util.p95Help')" />
      <GxStatCard cell :title="t('finops.util.offPeak', { start: pad(a.offPeakStart), end: pad(a.offPeakEnd) })" :value="pct(u.offPeakAvg)" />
      <GxStatCard cell :title="t('finops.util.memory')" :value="pct(u.memoryAvg)" :help="t('finops.util.memoryHelp')" />
      <GxStatCard cell :title="t('finops.util.power')" :value="t('finops.util.powerValue', { w: Math.round(u.avgGpuPowerW) })" :hint="t('finops.util.powerHint', { tdp: a.gpuTdpW })" />
    </div>

    <div class="grid grid-cols-1 gap-6 p-4 xl:grid-cols-2">
      <div class="min-w-0" data-test="finops-util-trend">
        <h4 class="gx-section-title">{{ t('finops.util.trendTitle') }}</h4>
        <p class="gx-card-subtitle mb-3">{{ t('finops.util.trendSubtitle') }}</p>
        <LineChart :series="trend" :height="200" :format-value="(n: number) => pct(n)" :format-tick="(n: number) => pct(n, 0)" :aria-label="t('finops.util.trendAria')" />
      </div>
      <div class="min-w-0">
        <h4 class="gx-section-title">{{ t('finops.util.heatTitle') }}</h4>
        <p class="gx-card-subtitle">{{ t('finops.util.heatSubtitle') }}</p>
        <UtilHeatmap :grid="u.heatmap" :window="{ start: a.offPeakStart, end: a.offPeakEnd, label: t('finops.util.heatWindow', { start: pad(a.offPeakStart), end: pad(a.offPeakEnd) }) }" />
      </div>
    </div>

    <div class="border-t border-border p-4" data-test="finops-nodes">
      <h4 class="gx-section-title">{{ t('finops.util.nodesTitle') }}</h4>
      <p class="gx-card-subtitle mb-3">{{ t('finops.util.nodesSubtitle', { busiest: `${u.busiest.name} ${pct(u.busiest.avg)}`, idlest: `${u.idlest.name} ${pct(u.idlest.avg)}` }) }}</p>
      <div class="gx-table-frame overflow-x-auto">
        <table class="gx-table gx-table-compact min-w-[860px]" data-test="finops-nodes-table">
          <thead>
            <tr>
              <th>{{ t('finops.util.colNode') }}</th>
              <th>{{ t('finops.util.colAvg') }}</th>
              <th class="text-right">{{ t('finops.util.colP95') }}</th>
              <th class="text-right">{{ t('finops.util.colMemory') }}</th>
              <th class="text-right">{{ t('finops.util.colPower') }}</th>
              <th class="text-right">{{ t('finops.util.colCost') }}</th>
              <th class="text-right">{{ t('finops.util.colIdle') }}</th>
              <th>{{ t('finops.util.colRole') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="n in report.nodes" :key="n.name" data-test="finops-node-row">
              <td class="whitespace-nowrap font-mono text-caption">{{ n.name }}</td>
              <td>
                <span class="flex items-center gap-2">
                  <!-- the bar is drawn on the whole scale (0–100%), so the room left on each machine shows -->
                  <span class="h-1.5 w-28 shrink-0 overflow-hidden rounded-full bg-ink-100" aria-hidden="true">
                    <span class="block h-full rounded-full bg-brand-500" :style="{ width: pct(n.avg) }"></span>
                  </span>
                  <span class="tabular-nums">{{ pct(n.avg) }}</span>
                </span>
              </td>
              <td class="text-right tabular-nums">{{ pct(n.p95) }}</td>
              <td class="text-right tabular-nums">{{ pct(n.memory) }}</td>
              <td class="whitespace-nowrap text-right tabular-nums">{{ Math.round(n.powerW) }} W</td>
              <td class="whitespace-nowrap text-right tabular-nums">{{ money(n.cost) }}</td>
              <td class="whitespace-nowrap text-right tabular-nums">{{ money(n.idleCost) }}</td>
              <td><GxTag :tone="ROLE_TONE[n.role]" :data-test="`finops-role-${n.role}`">{{ t(`finops.util.role.${n.role}`) }}</GxTag></td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxStatCard, GxTag } from '@/components/base'
import { LineChart, type ChartSeries } from '@/components/charts'
import { CardHeader } from '@/components/house'
import { money, pct, type FinOpsReport, type NodeRole } from './finopsModel'
import UtilHeatmap from './UtilHeatmap.vue'

const props = defineProps<{ report: FinOpsReport }>()
const { t } = useI18n()

const u = computed(() => props.report.util)
const a = computed(() => props.report.assumptions)
const pad = (n: number) => String(n).padStart(2, '0')

/** One metric, two readings: the daily average solid and the day's P95 dashed, in the same colour (as P50 / P90 elsewhere). */
const trend = computed<ChartSeries[]>(() => [
  { key: 'avg', label: t('finops.util.trendAvg'), points: u.value.daily.map((d) => ({ label: d.label, value: d.avg })), colour: 0 },
  { key: 'p95', label: t('finops.util.trendP95'), points: u.value.daily.map((d) => ({ label: d.label, value: d.p95 })), colour: 0, dashed: true }
])

const ROLE_TONE: Record<NodeRole, 'brand' | 'neutral' | 'success'> = { always: 'brand', tidal: 'neutral', release: 'success' }
</script>
