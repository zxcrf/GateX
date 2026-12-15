<template>
  <table class="gx-table gx-table-compact gx-table-plain text-caption tabular-nums" data-test="percentile-grid">
    <thead>
      <tr>
        <th scope="col" class="text-left">{{ t('dash.range.pctTitle') }}</th>
        <th v-for="name in ['P50', 'P90', 'P95']" :key="name" scope="col" class="text-right">
          {{ name }}
        </th>
      </tr>
    </thead>
    <tbody>
      <tr v-for="row in rows" :key="row.key">
        <td
          class="text-left font-medium text-secondary"
          :title="row.key === 'rate' ? t('dash.range.rateRowHelp') : undefined"
          :data-test="`pct-${row.key}`"
        >
          {{ row.label }}
        </td>
        <td v-for="(cell, i) in row.cells" :key="i" class="text-right font-medium text-fg">
          {{ cell }}
        </td>
      </tr>
    </tbody>
  </table>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { PercentileRow } from '../dashboardMetrics'

/** A compact percentile table, one row per metric, for the inference performance card. */
defineProps<{ rows: PercentileRow[] }>()

const { t } = useI18n()
</script>
