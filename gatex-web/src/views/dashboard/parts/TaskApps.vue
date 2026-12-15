<template>
  <section class="gx-card min-w-0 p-4" data-test="dash-task-apps">
    <CardHeader :title="t('dash.tasks.apps.title')" :subtitle="t('dash.tasks.apps.subtitle')">
      <template #help>
        <GxTooltip trigger="click" :content="t('dash.tasks.apps.help', { n: state.data?.min_samples ?? 30 })">
          <template #trigger>
            <button type="button" :title="t('dash.tasks.apps.title')" :aria-label="t('dash.tasks.apps.title')" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption font-normal text-tertiary hover:text-brand-500" data-test="dash-task-apps-help"><GxIcon name="info" /></button>
          </template>
        </GxTooltip>
      </template>
    </CardHeader>
    <GxSkeleton v-if="state.loading && !state.data" height="160px" />
    <PanelError v-else-if="state.error" :message="state.error" data-test="dash-task-apps-error" @retry="emit('retry')" />
    <template v-else-if="state.data">
      <GxEmpty v-if="state.data.apps.length === 0" style="height: 120px" data-test="dash-task-apps-empty">{{ t('dash.tasks.apps.empty') }}</GxEmpty>
      <div v-else class="gx-table-frame max-h-[420px] overflow-auto">
        <table class="gx-table gx-table-compact gx-table-sticky table-fixed">
          <thead>
            <tr>
              <th class="w-[22%]">{{ t('dash.tasks.apps.app') }}</th>
              <th class="w-24 text-right">{{ t('dash.tasks.apps.cost') }}</th>
              <th>{{ t('dash.tasks.apps.rules') }}</th>
              <th class="w-16 text-right">{{ t('dash.tasks.apps.samples') }}</th>
              <th>{{ t('dash.tasks.apps.estimate') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="a in state.data.apps" :key="`${a.source}:${a.name}`" data-test="dash-task-apps-row" :data-app="a.name">
              <td class="truncate" :title="a.name">
                <span :class="{ 'text-secondary': a.source === 'none' }">{{ a.name }}</span>
                <span class="text-caption text-tertiary"> · {{ t(`dash.tasks.apps.source.${a.source}`) }}</span>
              </td>
              <td class="text-right tabular-nums">{{ formatMoney(a.actual_cost) }}</td>
              <td class="truncate" :title="shares(a.rules, a.requests, false)" data-test="dash-task-apps-rules">{{ shares(a.rules, a.requests, false) }}</td>
              <td class="text-right tabular-nums" data-test="dash-task-apps-samples">{{ formatNumber(a.samples) }}</td>
              <td class="truncate" :title="a.insufficient ? '' : shares(a.estimate, a.requests, true)" data-test="dash-task-apps-estimate">
                <span v-if="a.insufficient" class="text-secondary" data-test="dash-task-apps-insufficient">{{ t('dash.tasks.apps.insufficient') }}</span>
                <template v-else>{{ shares(a.estimate, a.requests, true) }}</template>
              </td>
            </tr>
            <tr v-if="state.data.other_apps > 0" class="text-secondary" data-test="dash-task-apps-others">
              <td>{{ t('dash.tasks.apps.others', { n: state.data.other_apps }) }}</td>
              <td class="text-right tabular-nums">{{ formatMoney(state.data.others.actual_cost) }}</td>
              <td />
              <td class="text-right tabular-nums">{{ formatNumber(state.data.other_samples) }}</td>
              <td />
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { TaskApps, TaskShare } from '@/api/dashboardAdmin'
import { GxEmpty, GxSkeleton, GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { CardHeader, formatMoney, formatNumber } from '@/components/house'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * 按应用 (usage.TaskApps): each application's labelled calls, what the rules say they do (share of its calls) and, with enough
 * classified samples, what the sample says (each label's share of the samples, which spreads the application's cost);
 * below the minimum the estimate reads 样本不足. The top three labels of each are written out.
 */
defineProps<{ state: PanelView<TaskApps> }>()
const emit = defineEmits<{ (e: 'retry'): void }>()
const { t, te } = useI18n()

const macroName = (m: string): string => (te(`dash.tasks.macro.${m}`) ? t(`dash.tasks.macro.${m}`) : m)
const subName = (sub: string): string => (te(`dash.tasks.sub.${sub}`) ? t(`dash.tasks.sub.${sub}`) : sub)
const taskName = (tag: string): string => {
  const i = tag.indexOf(':')
  return `${macroName(tag.slice(0, i))} · ${subName(tag.slice(i + 1))}`
}
const pct = (v: number): string => `${(v * 100).toFixed(0)}%`
/** "编程 · 调试排错 60%，写作 · 翻译 30% …": rules by their share of the calls, the estimate by its share of the samples. */
const shares = (list: TaskShare[], requests: number, sampled: boolean): string => {
  const top = list.slice(0, 3).map((s) => `${taskName(s.tag)} ${pct(sampled ? (s.share ?? 0) : requests > 0 ? s.requests / requests : 0)}`)
  return list.length > 3 ? `${top.join('，')} …` : top.join('，')
}
</script>
