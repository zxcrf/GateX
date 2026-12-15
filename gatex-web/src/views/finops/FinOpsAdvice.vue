<template>
  <section class="gx-card p-4" data-test="finops-advice">
    <CardHeader :title="t('finops.advice.title')" :subtitle="t('finops.advice.subtitle')" />

    <!-- Before and after: the whole plan in six rows. -->
    <div class="grid grid-cols-1 gap-4 xl:grid-cols-3" data-test="finops-plan">
      <div class="gx-table-frame min-w-0 overflow-x-auto xl:col-span-2">
        <table class="gx-table gx-table-compact min-w-[520px]">
          <thead>
            <tr>
              <th>{{ t('finops.advice.planTitle') }}</th>
              <th class="text-right">{{ t('finops.advice.planBefore') }}</th>
              <th class="text-right">{{ t('finops.advice.planAfter') }}</th>
              <th class="text-right">{{ t('finops.bill.colChange') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in planRows" :key="r.key" :data-test="`finops-plan-${r.key}`">
              <td>{{ t(`finops.advice.planRow.${r.key}`) }}</td>
              <td class="whitespace-nowrap text-right tabular-nums text-fg-muted">{{ r.before }}</td>
              <td class="whitespace-nowrap text-right font-semibold tabular-nums">{{ r.after }}</td>
              <td class="whitespace-nowrap text-right tabular-nums text-fg-muted">{{ r.change }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="flex min-w-0 flex-col justify-center gap-2 rounded-lg bg-success-50 p-4" data-test="finops-released">
        <div class="flex items-center gap-2 text-body font-medium text-success-700">
          <GxIcon name="success" />{{ t('finops.advice.kind.capacity') }}
        </div>
        <div class="gx-kpi-value gx-kpi-value-md tabular-nums">{{ t('finops.advice.perMonth', { v: wan(plan.releasedValue) }) }}</div>
        <p class="text-body text-fg">
          {{ t('finops.advice.planReleased', { hours: formatNumber(plan.releasedGpuHours), share: pct(plan.releasedShare), value: wan(plan.releasedValue) }) }}
        </p>
      </div>
    </div>

    <!-- The advice, in the order to carry it out: each figure is what it adds on top of the ones before it. -->
    <ol class="mt-5 grid grid-cols-1 gap-4 xl:grid-cols-2" data-test="finops-advice-list">
      <li v-for="(ad, i) in report.advice" :key="ad.key" class="flex min-w-0 flex-col rounded-lg border border-border p-4" :data-test="`finops-advice-${ad.key}`">
        <div class="flex items-start gap-3">
          <span class="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-brand-500 text-caption font-semibold text-white" aria-hidden="true">{{ i + 1 }}</span>
          <div class="min-w-0 flex-1">
            <h4 class="gx-section-title">{{ t(`finops.advice.item.${ad.key}.title`, ad.params) }}</h4>
            <div class="mt-1.5 flex flex-wrap gap-1.5">
              <GxTag :tone="KIND_TONE[ad.kind]">{{ t(`finops.advice.kind.${ad.kind}`) }}</GxTag>
              <GxTag>{{ t(`finops.advice.effort.${ad.effort}`) }}</GxTag>
            </div>
          </div>
          <div class="shrink-0 text-right">
            <div class="text-emphasis font-semibold tabular-nums text-heading" data-test="finops-advice-value">{{ value(ad) }}</div>
          </div>
        </div>
        <dl class="mt-3 flex-1 space-y-2 text-body">
          <div>
            <dt class="text-caption text-fg-muted">{{ t('finops.advice.evidence') }}</dt>
            <dd class="text-fg">{{ t(`finops.advice.item.${ad.key}.evidence`, ad.params) }}</dd>
          </div>
          <div>
            <dt class="text-caption text-fg-muted">{{ t('finops.advice.actions') }}</dt>
            <dd>
              <ul class="list-disc space-y-1 pl-5 text-fg">
                <li v-for="k in actionKeys(ad.key)" :key="k">{{ t(`finops.advice.item.${ad.key}.actions.${k}`, ad.params) }}</li>
              </ul>
            </dd>
          </div>
        </dl>
        <div class="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-border pt-2 text-caption text-fg-muted">
          <span>{{ t('finops.advice.basis') }}：{{ t(`finops.advice.item.${ad.key}.basis`, ad.params) }}</span>
          <RouterLink v-if="ad.key === 'showback'" to="/usage/all" class="gx-link" data-test="finops-showback-link">{{ t('finops.advice.showbackLink') }}</RouterLink>
        </div>
      </li>
    </ol>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxTag } from '@/components/base'
import { CardHeader, formatNumber } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { money, pct, wan, type Advice, type AdviceKey, type AdviceKind, type FinOpsReport } from './finopsModel'
import { useChange } from './useChange'

const props = defineProps<{ report: FinOpsReport }>()
const { t, te } = useI18n()
const { change, points } = useChange()

const plan = computed(() => props.report.plan)

const KIND_TONE: Record<AdviceKind, 'brand' | 'success' | 'neutral'> = { capacity: 'brand', cash: 'success', governance: 'neutral', capex: 'neutral' }

/** The steps of an advice: a1, a2, … as many as its messages have. */
function actionKeys(key: AdviceKey): string[] {
  const out: string[] = []
  for (let i = 1; te(`finops.advice.item.${key}.actions.a${i}`); i++) out.push(`a${i}`)
  return out
}

function value(ad: Advice): string {
  if (ad.kind === 'capex') return t('finops.advice.capexValue', { v: ad.params.gain })
  if (ad.monthly === null) return t('finops.advice.noAmount')
  return t('finops.advice.perMonth', { v: ad.monthly >= 1e4 ? wan(ad.monthly) : money(ad.monthly) })
}

const planRows = computed(() => {
  const { before: b, after: f } = plan.value
  const nodes = (n: number) => t('finops.advice.nodesUnit', { n })
  return [
    { key: 'peakNodes', before: nodes(b.peakNodes), after: nodes(f.peakNodes), change: change(f.peakNodes, b.peakNodes) },
    { key: 'offPeakNodes', before: nodes(b.offPeakNodes), after: nodes(f.offPeakNodes), change: change(f.offPeakNodes, b.offPeakNodes) },
    { key: 'apiGpuHours', before: formatNumber(b.apiGpuHours), after: formatNumber(f.apiGpuHours), change: change(f.apiGpuHours, b.apiGpuHours) },
    { key: 'apiCost', before: wan(b.apiCost), after: wan(f.apiCost), change: change(f.apiCost, b.apiCost) },
    { key: 'costPerMTokens', before: money(b.costPerMTokens, 2), after: money(f.costPerMTokens, 2), change: change(f.costPerMTokens, b.costPerMTokens) },
    { key: 'avgUtil', before: pct(b.avgUtil), after: pct(f.avgUtil), change: points(f.avgUtil, b.avgUtil) }
  ]
})
</script>
