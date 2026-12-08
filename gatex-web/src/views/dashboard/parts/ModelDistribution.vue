<template>
  <section class="gx-card min-w-0 p-4" data-test="dash-models">
    <CardHeader :title="t('dash.models.title')" :subtitle="t('dash.models.subtitle')">
      <template v-if="options" #action>
        <div class="w-44 max-w-full">
          <GxSelect id="dash-model" :model-value="selected" :options="modelOptions" :placeholder="t('team.dashboard.model')" :aria-label="t('team.dashboard.model')" clearable data-test="dash-model-filter" @update:model-value="(v) => emit('update:selected', typeof v === 'string' ? v : '')" />
        </div>
      </template>
    </CardHeader>
    <GxSkeleton v-if="state.loading && !state.data" :height="`${BODY}px`" />
    <PanelError v-else-if="state.error" :message="state.error" data-test="dash-models-error" @retry="emit('retry')" />
    <GxEmpty v-else-if="rows.length === 0" :style="{ height: `${BODY}px` }" data-test="dash-models-empty">{{ t('chart.noData') }}</GxEmpty>
    <!-- A small ring and its table, together as high as the trend chart of the same row (BODY); past that the table scrolls. Beside each other
         where the card is wide (alone on its row, or a third of the widest screens); the ring above in a narrow third and on a phone. -->
    <div v-else class="grid content-center items-center gap-4 sm:grid-cols-[120px_minmax(0,1fr)] sm:gap-5 xl:grid-cols-1 xl:gap-4 2xl:grid-cols-[120px_minmax(0,1fr)] 2xl:gap-5" :style="{ minHeight: `${BODY}px` }">
      <div class="justify-self-center">
        <DonutChart :slices="slices" :size="120" :legend="false" :aria-label="t('dash.models.title')" />
      </div>
      <div class="max-h-[132px] min-w-0 overflow-y-auto overflow-x-hidden sm:max-h-[268px] xl:max-h-[132px] 2xl:max-h-[268px]">
        <table class="gx-table gx-table-compact gx-table-plain gx-table-sticky table-fixed" data-test="dash-models-table">
          <thead>
            <tr>
              <th class="text-left">{{ t('team.dashboard.model') }}</th>
              <th class="w-16 whitespace-nowrap text-right">{{ t('team.usage.requests') }}</th>
              <th class="w-16 whitespace-nowrap text-right">Token</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(r, i) in rows" :key="r.model">
              <td>
                <span class="flex min-w-0 items-center gap-2">
                  <span :class="['h-2 w-2 shrink-0 rounded-full', SERIES_CLASSES[i % SERIES_CLASSES.length].bg]" aria-hidden="true"></span>
                  <button type="button" class="min-w-0 truncate text-left gx-link" :title="r.model" data-test="dash-model-link" @click="emit('open', r.model)">{{ r.model }}</button>
                </span>
              </td>
              <td class="text-right tabular-nums">{{ formatNumber(r.requests) }}</td>
              <td class="text-right tabular-nums">{{ formatCompact(r.total_tokens) }}</td>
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
import type { PlatformModelStat } from '@/api/adminDashboard'
import { GxEmpty, GxSelect, GxSkeleton } from '@/components/base'
import { DonutChart } from '@/components/charts'
import { SERIES_CLASSES } from '@/components/charts/scale'
import { CardHeader, formatCompact, formatNumber } from '@/components/house'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * 模型分布: the share of each model in the window's tokens (top ten), a ring and a table; a model's name opens its
 * page. The filter narrows the page to one model: upstream's model split does not read it, so it is applied here.
 */
const props = defineProps<{ state: PanelView<PlatformModelStat[]>; selected: string; /** Every model of the window, for the filter; null hides the filter (a page already about one model). */ options?: string[] | null }>()
const emit = defineEmits<{ (e: 'update:selected', model: string): void; (e: 'retry'): void; (e: 'open', model: string): void }>()
const { t } = useI18n()

const TOP = 10
/** The height of the card's body: what a trend chart of the row takes (its legend line, a 220px plot, the time axis). */
const BODY = 268
const rows = computed(() =>
  (props.state.data ?? [])
    .filter((m) => m.total_tokens > 0 && (!props.selected || m.model === props.selected))
    .sort((a, b) => b.total_tokens - a.total_tokens)
    .slice(0, TOP)
)
const slices = computed(() => rows.value.map((m) => ({ label: m.model, value: m.total_tokens })))
// The chosen model stays an option even when the window has none of it (an address can carry any).
const modelOptions = computed(() => [...new Set([...(props.options ?? []), ...(props.selected ? [props.selected] : [])])].sort().map((m) => ({ value: m, label: m })))
</script>
