<template>
  <section class="gx-card p-4" data-test="finops-bill">
    <CardHeader :title="t('finops.bill.title')" :subtitle="t('finops.bill.subtitle', { month: report.month.label })" />
    <div class="grid grid-cols-1 gap-6 xl:grid-cols-3">
      <!-- The bill: what was charged and on what basis. A dot names each item's colour in the ring beside it. -->
      <div class="gx-table-frame min-w-0 overflow-x-auto xl:col-span-2">
        <table class="gx-table gx-table-compact min-w-[640px]" data-test="finops-bill-table">
          <thead>
            <tr>
              <th>{{ t('finops.bill.colItem') }}</th>
              <th>{{ t('finops.bill.colBasis') }}</th>
              <th class="text-right">{{ t('finops.bill.colAmount') }}</th>
              <th class="text-right">{{ t('finops.bill.colShare') }}</th>
              <th class="text-right">{{ t('finops.bill.colChange') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(it, i) in bill.items" :key="it.key" :data-test="`finops-bill-${it.key}`">
              <td class="whitespace-nowrap">
                <span class="inline-flex items-center gap-2">
                  <span :class="['h-2.5 w-2.5 shrink-0 rounded-full', SERIES_CLASSES[ITEM_COLOUR[i]].bg]" aria-hidden="true"></span>
                  {{ t(`finops.bill.item.${it.key}`) }}
                </span>
              </td>
              <td class="text-fg-muted">{{ basis(it) }}</td>
              <td class="whitespace-nowrap text-right tabular-nums">{{ money(it.amount) }}</td>
              <td class="text-right tabular-nums">{{ pct(it.amount / bill.total) }}</td>
              <td class="whitespace-nowrap text-right tabular-nums text-fg-muted">{{ change(it.amount, it.prevAmount) }}</td>
            </tr>
            <tr class="font-semibold" data-test="finops-bill-total">
              <td>{{ t('finops.bill.total') }}</td>
              <td></td>
              <td class="whitespace-nowrap text-right tabular-nums">{{ money(bill.total) }}</td>
              <td class="text-right tabular-nums">100%</td>
              <td class="whitespace-nowrap text-right tabular-nums">{{ change(bill.total, bill.prevTotal) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="flex min-w-0 items-center justify-center">
        <!-- the ring, with the month's total in its hole -->
        <div class="relative">
          <DonutChart :slices="slices" :size="176" :legend="false" :aria-label="t('finops.bill.compositionAria')" />
          <div class="pointer-events-none absolute inset-0 flex flex-col items-center justify-center" aria-hidden="true">
            <span class="text-caption text-fg-muted">{{ t('finops.bill.total') }}</span>
            <span class="text-emphasis font-semibold tabular-nums text-heading">{{ wan(bill.total) }}</span>
          </div>
        </div>
      </div>
    </div>

    <!-- How much of the money was doing work: the bill split by the fleet's average utilisation. -->
    <div class="mt-6" data-test="finops-useful">
      <h4 class="gx-section-title mb-2">{{ t('finops.bill.usefulTitle') }}</h4>
      <div class="flex h-6 gap-[2px] overflow-hidden rounded" role="img" :aria-label="t('finops.bill.usefulAria', { useful: pct(report.util.avg), idle: pct(1 - report.util.avg) })">
        <div class="h-full rounded-l bg-brand-500" :style="{ width: pct(report.util.avg) }"></div>
        <div class="h-full flex-1 rounded-r bg-ink-200"></div>
      </div>
      <div class="mt-2 flex flex-wrap gap-x-6 gap-y-1 text-body">
        <span class="inline-flex items-center gap-1.5">
          <span class="h-2.5 w-2.5 rounded-full bg-brand-500" aria-hidden="true"></span>
          {{ t('finops.bill.useful') }}
          <span class="font-semibold tabular-nums">{{ wan(bill.effectiveCost) }}</span>
          <span class="tabular-nums text-fg-muted">{{ pct(report.util.avg) }}</span>
        </span>
        <span class="inline-flex items-center gap-1.5">
          <span class="h-2.5 w-2.5 rounded-full bg-ink-200" aria-hidden="true"></span>
          {{ t('finops.bill.idle') }}
          <span class="font-semibold tabular-nums">{{ wan(bill.idleCost) }}</span>
          <span class="tabular-nums text-fg-muted">{{ pct(1 - report.util.avg) }}</span>
        </span>
      </div>
    </div>

    <dl class="mt-5 grid grid-cols-1 gap-x-6 gap-y-2 border-t border-border pt-4 text-body sm:grid-cols-2 xl:grid-cols-[1fr_1fr_2fr_1fr]" data-test="finops-unit">
      <div v-for="u in units" :key="u.key" class="flex min-w-0 items-baseline gap-2">
        <dt class="shrink-0 text-fg-muted">{{ u.label }}</dt>
        <dd class="min-w-0 tabular-nums text-fg">{{ u.value }}</dd>
      </div>
    </dl>

    <p class="mt-4 flex items-start gap-2 rounded-lg bg-brand-50 px-3 py-2.5 text-body text-fg" data-test="finops-bill-insight">
      <GxIcon name="information" class="mt-0.5 shrink-0 text-brand-500" />
      <span>{{ t('finops.bill.insight', { share: pct(depreciationShare) }) }}</span>
    </p>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { DonutChart, type Slice } from '@/components/charts'
import { SERIES_CLASSES } from '@/components/charts/scale'
import { CardHeader, formatNumber } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { money, pct, wan, yi, type BillItem, type FinOpsReport } from './finopsModel'
import { useChange } from './useChange'

const props = defineProps<{ report: FinOpsReport }>()
const { t } = useI18n()
const { change } = useChange()

const bill = computed(() => props.report.bill)
/**
 * The colour of each item (house categorical slots, fixed per item, never by rank): 折旧 brand, 电费 orange (energy),
 * 机柜 green, 维保 light blue, 带宽 grey.
 */
const ITEM_COLOUR = [0, 2, 1, 4, 8]
const slices = computed<Slice[]>(() => bill.value.items.map((it, i) => ({ label: t(`finops.bill.item.${it.key}`), value: it.amount, colour: ITEM_COLOUR[i] })))
const depreciationShare = computed(() => (bill.value.items.find((i) => i.key === 'depreciation')?.amount ?? 0) / bill.value.total)

function basis(it: BillItem): string {
  const b = it.basis
  const n = (k: string) => Number(b[k])
  switch (it.key) {
    case 'depreciation':
      return t('finops.bill.basis.depreciation', { hardware: wan(n('hardware'), 0), nodes: n('nodes'), price: wan(n('price'), 0), months: n('months') })
    case 'electricity':
      return t('finops.bill.basis.electricity', { kwh: formatNumber(n('kwh')), price: n('price').toFixed(2), pue: n('pue') })
    case 'colocation':
      return t('finops.bill.basis.colocation', { racks: n('racks'), price: money(n('price')) })
    case 'maintenance':
      return t('finops.bill.basis.maintenance', { hardware: wan(n('hardware'), 0), rate: n('rate') })
    case 'bandwidth':
      return t('finops.bill.basis.bandwidth', { mbps: n('mbps'), price: money(n('price')) })
  }
  return ''
}

const units = computed(() => [
  { key: 'gpuHour', label: t('finops.bill.unitGpuHour'), value: money(bill.value.costPerGpuHour, 2) },
  { key: 'node', label: t('finops.bill.unitNode'), value: money(bill.value.costPerNodeMonth) },
  {
    key: 'tokens',
    label: t('finops.bill.unitTokens'),
    value: t('finops.bill.unitTokensValue', { total: yi(bill.value.totalTokens), input: yi(bill.value.inputTokens), output: yi(bill.value.outputTokens) })
  },
  { key: 'energy', label: t('finops.bill.unitEnergy'), value: `${formatNumber(bill.value.energyKWh)} kWh` }
])
</script>
