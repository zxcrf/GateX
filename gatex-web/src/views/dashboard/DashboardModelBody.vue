<template>
  <DrillFrame :title="model || t('dash.drill.model')" :meta="rangeText(d.range.value)" :crumbs="[{ label: t('nav.teamDashboard'), to: home }, { label: t('dash.drill.model') }]">
    <p v-if="!model" class="rounded-lg border border-border bg-surface p-6 text-body text-fg-muted" data-test="drill-no-model">{{ t('dash.drill.noModel') }}</p>
    <template v-else>
      <DashFilterBar :range="d.range.value" :granularity="d.granularity.value" :busy="d.busy.value" @update:range="d.setRange" @update:granularity="(g) => (d.granularity.value = g)" @refresh="d.refresh" />
      <DrillStats :tokens="d.totals.value" :latency="d.summary" @retry-tokens="d.loadModels" @retry-latency="d.loadSummary" />
      <DrillTrends :state="d.rows.value" :latency="d.latRows.value" @retry="d.loadChart" @retry-latency="d.loadLatTrend" />
      <SouthSection :range="d.range.value" :granularity="d.granularity.value" :refresh-token="d.readToken.value" :fixed-model="model" :live="live.state.data" />
    </template>
  </DrillFrame>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { rangeText } from './dashboardRange'
import DashFilterBar from './parts/DashFilterBar.vue'
import DrillFrame from './parts/DrillFrame.vue'
import DrillStats from './parts/DrillStats.vue'
import DrillTrends from './parts/DrillTrends.vue'
import SouthSection from './parts/SouthSection.vue'
import { useDrill } from './useDrill'
import { useLiveDashboard } from './useLiveDashboard'

/**
 * 模型详情 (platform administrator): one model over the window. Reached from the model split of the dashboard
 * (`?model=`, the raw model name), with the window it was on; the figures and trends are that model's. The path's first
 * step is the way back to the dashboard.
 */
const { t } = useI18n()
const route = useRoute()
const model = String(Array.isArray(route.query.model) ? route.query.model[0] : (route.query.model ?? '')).trim()
const d = useDrill({ scope: () => ({ model }), enabled: () => !!model, extraQuery: (): Record<string, string> => (model ? { model } : {}) })
/**
 * The model's requests in flight now (every few seconds), for the south table's 在途 · 停滞 column; the 实时在途
 * block itself is on 运维监控 alone, so the latency of the last minutes is not asked for. No model, no read.
 */
const live = useLiveDashboard(() => model, () => !!model, { latency: false })
const home = computed(() => ({ path: '/platform/dashboard', query: d.homeQuery() }))
</script>
