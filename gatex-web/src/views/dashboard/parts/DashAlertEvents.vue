<template>
  <section class="gx-card min-w-0 p-4" data-test="dash-alerts">
    <!-- No alert in the window: the card is its title and that, on one line. -->
    <div class="flex min-h-[24px] flex-wrap items-center justify-between gap-x-3 gap-y-1">
      <h3 class="gx-card-title">{{ t('ops.alerts') }}</h3>
      <span v-if="none" class="text-caption text-fg-muted" data-test="dash-alerts-empty">{{ t('ops.noAlerts') }}</span>
    </div>
    <GxSkeleton v-if="state.loading && !state.data" class="mt-4" height="96px" />
    <PanelError v-else-if="state.error" class="mt-4" :message="state.error" data-test="dash-alerts-error" @retry="emit('retry')" />
    <div v-else-if="!none" class="mt-4 max-h-[296px] gx-table-frame overflow-auto">
      <table class="gx-table gx-table-compact gx-table-sticky min-w-[720px]" data-test="dash-alerts-table">
        <thead>
          <tr>
            <th class="w-44 text-left">{{ t('dash.alerts.time') }}</th>
            <th class="w-44 text-left">{{ t('ops.alertSeverity') }}</th>
            <th class="w-44 text-left">{{ t('dash.alerts.rule') }}</th>
            <th class="text-left">{{ t('dash.alerts.title') }}</th>
            <th class="w-28 text-right">{{ t('dash.alerts.life') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in state.data" :key="r.event.id" data-test="dash-alert">
            <td class="whitespace-nowrap tabular-nums">{{ timeOf(r.event) }}</td>
            <td>
              <span class="flex flex-wrap items-center gap-1.5">
                <GxTag :tone="severityTone(r.event.severity)" data-test="dash-alert-severity">{{ severityText(r.event.severity) }}</GxTag>
                <GxTag :tone="r.event.status === 'firing' ? 'danger' : 'neutral'" data-test="dash-alert-status">{{ statusText(r.event.status) }}</GxTag>
              </span>
            </td>
            <td class="truncate text-fg" :title="r.rule">{{ r.rule }}</td>
            <td class="max-w-[360px]">
              <div class="truncate text-fg" :title="r.event.title">{{ r.event.title || '-' }}</div>
              <div v-if="r.event.description" class="truncate text-fg-muted" :title="r.event.description">{{ r.event.description }}</div>
            </td>
            <td class="text-right tabular-nums">{{ lifeOf(r.event) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpsAlertEvent } from '@/api/ops'
import { GxSkeleton, GxTag } from '@/components/base'
import { getZone } from '@/utils/serverZone'
import { secondText } from '@/utils/zoned'
import { lifeSeconds, severityText, severityTone, spanText } from '@/views/platform/ops/alerts'
import type { AlertRow } from '../dashboardOps'
import PanelError from '../PanelError.vue'
import type { PanelView } from '../panel'

/** 告警事件: the alerts of the window, newest first (read only; what to do about them is the ops page's). */
const props = defineProps<{ state: PanelView<AlertRow[]> }>()
const emit = defineEmits<{ (e: 'retry'): void }>()
const { t, te } = useI18n()

/** Read, and nothing fired in the window. */
const none = computed(() => !props.state.error && !(props.state.loading && !props.state.data) && (props.state.data ?? []).length === 0)

const statusText = (s: string): string => (te(`ops.alertStatus.${s}`) ? t(`ops.alertStatus.${s}`) : s)
/** The time on the SERVER's wall clock, like every time of the dashboard, to the second. */
const timeOf = (e: OpsAlertEvent): string => {
  const ms = Date.parse(e.fired_at || e.created_at || '')
  return Number.isNaN(ms) ? '-' : secondText(ms, getZone())
}
const lifeOf = (e: OpsAlertEvent): string => {
  const s = lifeSeconds(e)
  return s === null ? '-' : spanText(s)
}
</script>
