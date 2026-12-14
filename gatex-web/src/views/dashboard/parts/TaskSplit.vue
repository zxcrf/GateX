<template>
  <section class="gx-card min-w-0 p-4" data-test="dash-tasks">
    <CardHeader :title="t('dash.tasks.title')" :subtitle="t('dash.tasks.subtitle')">
      <template #help>
        <GxTooltip trigger="click" :content="t('dash.tasks.help')">
          <template #trigger>
            <button type="button" :title="t('dash.tasks.help')" :aria-label="t('dash.tasks.title')" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption font-normal text-tertiary hover:text-brand-500" data-test="dash-tasks-help"><GxIcon name="info" /></button>
          </template>
        </GxTooltip>
      </template>
    </CardHeader>
    <GxSkeleton v-if="state.loading && !state.data" height="220px" />
    <PanelError v-else-if="state.error" :message="state.error" data-test="dash-tasks-error" @retry="emit('retry')" />
    <template v-else-if="state.data">
      <!-- How far the rules got: what decides whether stage 2 (the LLM classifier) is worth turning on. -->
      <div class="mb-4 grid grid-cols-1 gap-3 sm:grid-cols-3" data-test="dash-tasks-coverage">
        <div class="rounded-md border border-border px-3 py-2" data-test="dash-tasks-sub-unknown">
          <div class="text-caption text-secondary">{{ t('dash.tasks.subUnknown') }}</div>
          <div class="text-lg font-semibold tabular-nums">{{ pct(unknown.sub.requests) }}</div>
          <div class="text-caption text-tertiary">{{ t('dash.tasks.ofCost', { p: pct(unknown.sub.cost) }) }}</div>
        </div>
        <div class="rounded-md border border-border px-3 py-2" data-test="dash-tasks-macro-unknown">
          <div class="text-caption text-secondary">{{ t('dash.tasks.macroUnknown') }}</div>
          <div class="text-lg font-semibold tabular-nums">{{ pct(unknown.macro.requests) }}</div>
          <div class="text-caption text-tertiary">{{ t('dash.tasks.ofCost', { p: pct(unknown.macro.cost) }) }}</div>
        </div>
        <div class="rounded-md border border-border px-3 py-2" data-test="dash-tasks-labelled">
          <div class="text-caption text-secondary">{{ t('dash.tasks.labelled') }}</div>
          <div class="text-lg font-semibold tabular-nums">{{ pct(labelledShare) }}</div>
          <div class="text-caption text-tertiary">{{ t('dash.tasks.labelledDetail', { n: formatNumber(state.data.labelled.requests), total: formatNumber(state.data.total.requests) }) }}</div>
        </div>
      </div>
      <GxEmpty v-if="state.data.tags.length === 0" style="height: 120px" data-test="dash-tasks-empty">{{ t('dash.tasks.empty') }}</GxEmpty>
      <div v-else class="max-h-[360px] overflow-y-auto">
        <table class="gx-table gx-table-compact gx-table-plain gx-table-sticky table-fixed" data-test="dash-tasks-table">
          <thead>
            <tr>
              <th class="w-[28%] text-left">{{ t('dash.tasks.task') }}</th>
              <th class="w-20 whitespace-nowrap text-right">{{ t('team.usage.requests') }}</th>
              <th class="w-24 whitespace-nowrap text-right">{{ t('dash.tasks.cost') }}</th>
              <th class="w-28 whitespace-nowrap text-right">{{ t('dash.tasks.costShare') }}</th>
              <th class="text-left">{{ t('dash.tasks.models') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in state.data.tags" :key="r.tag" :class="{ 'text-tertiary': isUnknown(r.tag) }" data-test="dash-tasks-row">
              <td class="truncate" :title="r.tag">
                <span class="font-medium">{{ macroName(r.macro) }}</span>
                <span class="text-secondary"> · {{ subName(r.tag) }}</span>
              </td>
              <td class="text-right tabular-nums">{{ formatNumber(r.requests) }}</td>
              <td class="text-right tabular-nums">{{ formatMoney(r.actual_cost) }}</td>
              <td class="text-right tabular-nums">{{ pct(share(r.actual_cost, state.data.labelled.actual_cost)) }}</td>
              <td class="truncate" :title="modelsText(r)">{{ modelsText(r) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TaskStats, TaskTagStat } from '@/api/dashboardAdmin'
import { GxEmpty, GxSkeleton, GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { CardHeader, formatMoney, formatNumber } from '@/components/house'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * 任务类型: the window's spend by the task label of each call (tasktag rules), each task with its leading models, and
 * how much the rules could not tell. The unknown shares are of the labelled calls; the calls without a label (before
 * tagging, or without a client request id) are only counted in the coverage tile.
 */
const props = defineProps<{ state: PanelView<TaskStats> }>()
const emit = defineEmits<{ (e: 'retry'): void }>()
const { t, te } = useI18n()

/** part / whole, null without a whole. */
const share = (part: number, whole: number): number | null => (whole > 0 ? part / whole : null)
const pct = (v: number | null): string => (v === null ? '-' : `${(v * 100).toFixed(1)}%`)

const labelledShare = computed(() => (props.state.data ? share(props.state.data.labelled.requests, props.state.data.total.requests) : null))
const unknown = computed(() => {
  const d = props.state.data
  const of = (f: { requests: number; actual_cost: number }) => ({
    requests: d ? share(f.requests, d.labelled.requests) : null,
    cost: d ? share(f.actual_cost, d.labelled.actual_cost) : null
  })
  return { sub: of(d?.unknown.sub_unknown ?? { requests: 0, actual_cost: 0 }), macro: of(d?.unknown.macro_unknown ?? { requests: 0, actual_cost: 0 }) }
})

const isUnknown = (tag: string): boolean => tag.endsWith(':unknown')
/** A label the page has no name for (a newer server's) shows as it is. */
const macroName = (m: string): string => (te(`dash.tasks.macro.${m}`) ? t(`dash.tasks.macro.${m}`) : m)
const subName = (tag: string): string => {
  const sub = tag.slice(tag.indexOf(':') + 1)
  return te(`dash.tasks.sub.${sub}`) ? t(`dash.tasks.sub.${sub}`) : sub
}
/** The task's leading models with their share of the task's cost. */
const modelsText = (r: TaskTagStat): string =>
  r.models
    .slice(0, 3)
    .map((m) => `${m.model} ${pct(share(m.actual_cost, r.actual_cost))}`)
    .join('、')
</script>
