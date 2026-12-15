<template>
  <Page>
    <PageHeader>
      <template #scope>
        <span class="truncate text-caption text-secondary" data-test="finops-scope">{{ scope }}</span>
        <GxTag tone="warning" :title="t('finops.demoNote')" data-test="finops-demo">{{ t('finops.demoTag') }}</GxTag>
      </template>
      <template #actions>
        <GxButton data-test="finops-assumptions" @click="showAssumptions = true">
          <template #icon><GxIcon name="information" /></template>
          {{ t('finops.assumptionsButton') }}
        </GxButton>
      </template>
    </PageHeader>

    <!-- The month at a glance: one card, four cells parted by hairlines (as the dashboards). -->
    <section class="gx-card min-w-0 overflow-hidden" data-test="finops-kpis">
      <div class="grid grid-cols-1 gap-px bg-border sm:grid-cols-2 xl:grid-cols-4">
        <GxStatCard cell :title="t('finops.kpi.total')" :value="wan(bill.total)" :hint="t('finops.kpi.totalHint', { change: change(bill.total, bill.prevTotal), gpuHour: money(bill.costPerGpuHour, 2) })" data-test="finops-kpi-total" />
        <GxStatCard cell :title="t('finops.kpi.util')" :value="pct(report.util.avg)" :help="t('finops.kpi.utilHelp')" :hint="t('finops.kpi.utilHint', { change: points(report.util.avg, report.util.prevAvg), p95: pct(report.util.p95) })" data-test="finops-kpi-util" />
        <GxStatCard cell :title="t('finops.kpi.idle')" :value="wan(bill.idleCost)" :help="t('finops.kpi.idleHelp')" :hint="t('finops.kpi.idleHint', { share: pct(1 - report.util.avg) })" data-test="finops-kpi-idle" />
        <GxStatCard cell :title="t('finops.kpi.unit')" :value="t('finops.kpi.unitValue', { cost: money(bill.costPerMTokens, 2) })" :hint="t('finops.kpi.unitHint', { change: change(bill.costPerMTokens, bill.prevCostPerMTokens), tokens: yi(bill.totalTokens) })" data-test="finops-kpi-unit" />
      </div>
    </section>

    <GxAlert type="success" :title="t('finops.potential.title')" data-test="finops-potential">
      {{
        t('finops.potential.body', {
          peak: plan.after.peakNodes,
          night: plan.after.offPeakNodes,
          share: pct(plan.releasedShare),
          value: wan(plan.releasedValue),
          before: money(plan.before.costPerMTokens, 2),
          after: money(plan.after.costPerMTokens, 2),
          change: change(plan.after.costPerMTokens, plan.before.costPerMTokens)
        })
      }}
    </GxAlert>

    <FinOpsBill :report="report" />
    <FinOpsUtilization :report="report" />
    <FinOpsAdvice :report="report" />

    <GxDrawer :show="showAssumptions" :title="t('finops.assumptions.title')" size="md" @close="showAssumptions = false">
      <FinOpsAssumptions :report="report" />
    </GxDrawer>
  </Page>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxAlert, GxButton, GxDrawer, GxStatCard, GxTag } from '@/components/base'
import { Page, PageHeader } from '@/components/house'
import { GxIcon } from '@/components/icons'
import FinOpsAdvice from './FinOpsAdvice.vue'
import FinOpsAssumptions from './FinOpsAssumptions.vue'
import FinOpsBill from './FinOpsBill.vue'
import FinOpsUtilization from './FinOpsUtilization.vue'
import { buildFinOpsReport, money, pct, wan, yi } from './finopsModel'
import { useChange } from './useChange'

const props = defineProps<{ /** The clock the bill month is taken from (tests pin it). */ now?: Date }>()

const { t } = useI18n()
const { change, points } = useChange()

// The last calendar month, generated once: the demo has no backend, so there is nothing to load or poll.
const report = buildFinOpsReport(props.now ?? new Date())
const bill = report.bill
const plan = report.plan
const a = report.assumptions
const showAssumptions = ref(false)

const scope = computed(() =>
  t('finops.scope', { start: report.month.start, end: report.month.end, nodes: a.nodes, gpus: a.gpusPerNode, gpu: a.gpuModel, total: a.nodes * a.gpusPerNode, model: a.modelName })
)
</script>
