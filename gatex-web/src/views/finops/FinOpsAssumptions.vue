<template>
  <div class="space-y-5 text-body" data-test="finops-assumptions-body">
    <p class="text-fg-muted">{{ t('finops.assumptions.intro') }}</p>
    <GxAlert type="warning">{{ t('finops.demoNote') }}</GxAlert>
    <section v-for="g in groups" :key="g.key">
      <h4 class="gx-section-title mb-2">{{ g.title }}</h4>
      <KeyValue :items="g.items" label-width="132px" />
      <p v-if="g.note" class="mt-1 text-caption text-fg-muted">{{ g.note }}</p>
    </section>
    <section>
      <h4 class="gx-section-title mb-2">{{ t('finops.assumptions.formulas') }}</h4>
      <ul class="list-disc space-y-1 pl-5 text-fg">
        <li>{{ t('finops.assumptions.formulaUtil') }}</li>
        <li>{{ t('finops.assumptions.formulaIdle') }}</li>
        <li>{{ t('finops.assumptions.formulaNodes') }}</li>
        <li>{{ t('finops.assumptions.formulaValue') }}</li>
      </ul>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxAlert } from '@/components/base'
import { formatNumber, KeyValue, type KeyValueItem } from '@/components/house'
import { money, pct, wan, type FinOpsReport } from './finopsModel'

const props = defineProps<{ report: FinOpsReport }>()
const { t } = useI18n()
const pad = (n: number) => String(n).padStart(2, '0')

const groups = computed<Array<{ key: string; title: string; items: KeyValueItem[]; note?: string }>>(() => {
  const a = props.report.assumptions
  const k = (key: string, value: string): KeyValueItem => ({ key, label: t(`finops.assumptions.${key}`), value })
  return [
    {
      key: 'hardware',
      title: t('finops.assumptions.groupHardware'),
      note: t('finops.assumptions.gpuNote'),
      items: [
        k('gpu', t('finops.assumptions.gpuValue', { gpu: a.gpuModel, mem: a.gpuMemoryGB, tdp: a.gpuTdpW })),
        k('fleet', t('finops.assumptions.fleetValue', { nodes: a.nodes, gpus: a.gpusPerNode, total: a.nodes * a.gpusPerNode })),
        k('deploy', t('finops.assumptions.deployValue', { model: a.modelName, tp: a.gpusPerReplica })),
        k('power', t('finops.assumptions.powerValue', { idle: a.gpuIdlePowerW, busy: a.gpuBusyPowerW, host: a.hostPowerW })),
        k('throughput', t('finops.assumptions.throughputValue', { input: formatNumber(a.inputTpsAtFull), output: formatNumber(a.outputTpsAtFull) }))
      ]
    },
    {
      key: 'cost',
      title: t('finops.assumptions.groupCost'),
      items: [
        k('server', t('finops.assumptions.serverValue', { price: wan(a.serverPrice, 0) })),
        k('depreciation', t('finops.assumptions.depreciationValue', { months: a.depreciationMonths })),
        k('maintenance', t('finops.assumptions.maintenanceValue', { rate: a.maintenanceRate * 100 })),
        k('electricity', t('finops.assumptions.electricityValue', { price: a.electricityPrice.toFixed(2), pue: a.pue })),
        k('rack', t('finops.assumptions.rackValue', { racks: a.racks, price: money(a.rackPrice) })),
        k('bandwidth', t('finops.assumptions.bandwidthValue', { mbps: a.bandwidthMbps, price: money(a.bandwidthPrice) }))
      ]
    },
    {
      key: 'model',
      title: t('finops.assumptions.groupModel'),
      items: [
        k('peakTarget', pct(a.peakTarget, 0)),
        k('redundancy', t('finops.assumptions.redundancyValue', { n: a.redundancy })),
        k('engineGain', t('finops.assumptions.engineGainValue', { gain: pct(a.engineGain, 0) })),
        k('offPeak', t('finops.assumptions.offPeakValue', { start: pad(a.offPeakStart), end: pad(a.offPeakEnd) })),
        k('powerCap', t('finops.assumptions.powerCapValue', { cap: a.powerCapW, saving: pct(a.powerCapSaving, 0) }))
      ]
    }
  ]
})
</script>
