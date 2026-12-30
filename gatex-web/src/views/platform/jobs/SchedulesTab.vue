<template>
  <div class="space-y-2">
    <div
      v-if="selectedQueue"
      class="flex flex-wrap items-center justify-between gap-2 rounded bg-brand-50 px-3 py-1.5 text-caption text-brand-700"
      data-test="jobs-schedules-queue-banner"
    >
      <span>{{ t('jobs.scheduleQueueFilterBanner', { queue: formatQueueLabel(selectedQueue, t) }) }}</span>
      <div class="flex items-center gap-1">
        <GxButton size="sm" variant="text" data-test="jobs-schedules-view-queue-jobs" @click="emit('viewQueueJobs', selectedQueue)">
          {{ t('jobs.scheduleQueueViewJobs') }}
        </GxButton>
        <GxButton size="sm" variant="text" data-test="jobs-schedules-clear-queue" @click="emit('clearQueue')">
          {{ t('jobs.queuesClearFilter') }}
        </GxButton>
      </div>
    </div>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" data-test="jobs-schedules">
      <GxDataTable
        :columns="columns"
        :data="rows"
        :loading="loading"
        row-key="id"
        dense
        :row-class="(row) => (row.last_status === 'blocked' ? 'bg-danger-50' : undefined)"
      >
        <template #cell-schedule="{ row }">
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="text-body font-medium text-fg" data-test="jobs-schedule-title">{{ scheduleTitle(row.id) }}</span>
            <GxTag v-if="row.config_overridden" tone="warning" :title="t('jobs.scheduleOverriddenHint')">
              {{ t('jobs.scheduleOverridden') }}
            </GxTag>
            <GxTag v-if="!row.enabled" tone="neutral">{{ t('jobs.scheduleDisabled') }}</GxTag>
          </div>
          <p v-if="scheduleDesc(row.id)" class="mt-0.5 max-w-[320px] text-caption leading-snug text-fg-muted">
            {{ scheduleDesc(row.id) }}
          </p>
          <div
            class="mt-0.5 font-mono text-caption text-fg-muted"
            :class="!hasMeta(row.id) && 'sr-only'"
            data-test="jobs-schedule-id"
          >{{ row.id }}</div>
        </template>

        <template #cell-status="{ row }">
          <div class="flex flex-wrap items-center gap-1">
            <GxTag :tone="statusTone(row.last_status)" :title="row.last_status" data-test="jobs-schedule-status">
              {{ t(statusLabelKey(row.last_status)) }}
            </GxTag>
            <GxTag v-if="isInFlight(row) && row.last_status !== 'blocked'" tone="brand">{{ t('jobs.scheduleInFlight') }}</GxTag>
          </div>
          <div v-if="row.last_warning" class="mt-1">
            <button
              type="button"
              class="flex items-center gap-1 text-caption text-warning-700 hover:text-warning-800"
              :aria-expanded="expanded.has(row.id)"
              data-test="jobs-schedule-warning-toggle"
              @click="toggleWarning(row.id)"
            >
              <GxIcon name="warning" size="12px" />
              {{ t('jobs.scheduleWarningToggle') }}
              <GxIcon :name="expanded.has(row.id) ? 'caretUp' : 'caretDown'" size="12px" />
            </button>
            <pre
              v-if="expanded.has(row.id)"
              class="mt-1 max-w-[260px] whitespace-pre-wrap break-all rounded border border-border bg-surface-2 p-1.5 font-mono text-caption text-fg-muted"
              data-test="jobs-schedule-warning"
            >{{ row.last_warning }}</pre>
          </div>
          <p
            v-if="row.last_error && row.last_status !== 'succeeded'"
            class="mt-1 max-w-[220px] truncate font-mono text-caption text-danger-700"
            :title="row.last_error"
            data-test="jobs-schedule-error"
          >
            {{ firstLine(row.last_error) }}
          </p>
        </template>

        <template #cell-cadence="{ row }">
          <div class="text-caption text-fg">
            <span class="font-medium">{{ cadence(row) }}</span>
            <span class="ml-1.5 font-mono text-fg-muted">{{ row.timezone }}</span>
          </div>
          <div class="mt-0.5 text-caption">
            <button
              type="button"
              class="cursor-pointer rounded px-1 -mx-1 text-brand-700 transition-colors hover:bg-brand-50 hover:underline"
              data-test="jobs-schedule-queue-btn"
              @click="emit('selectQueue', row.queue)"
            >
              {{ t('jobs.scheduleQueue', { queue: formatQueueLabel(row.queue, t) }) }}
            </button>
          </div>
          <p class="mt-0.5 text-caption text-secondary">{{ t(policyLabelKey(row.catchup_policy)) }}</p>
        </template>

      <template #cell-watermark="{ row }">
        <div class="font-mono text-caption tabular-nums text-fg">
          {{ t('jobs.scheduleCompletedAt', { time: shortTime(row.last_completed_window) }) }}
        </div>
        <div class="font-mono text-caption tabular-nums text-fg-muted">
          {{ t('jobs.scheduleNextAt', { time: shortTime(row.next_run_at) }) }}
        </div>
        <div class="mt-1 text-caption">
          <GxTag v-if="row.lag_seconds > 0" tone="danger" class="tabular-nums" data-test="jobs-schedule-lag">
            {{ t('jobs.scheduleLag', { lag: humanLag(row.lag_seconds) }) }}
          </GxTag>
          <span v-else class="tabular-nums text-success-700">0s</span>
        </div>
      </template>

      <template #cell-history="{ row }">
        <div class="font-mono text-caption tabular-nums text-fg">{{ humanDuration(row.last_duration_ms) }}</div>
        <div
          class="text-caption"
          :class="row.consecutive_failures > 0 ? 'font-semibold text-danger-700' : 'text-fg-muted'"
          data-test="jobs-schedule-failures"
        >
          {{ t('jobs.scheduleFailures', { n: row.consecutive_failures }) }}
        </div>
      </template>

      <template #cell-actions="{ row }">
        <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
          <GxButton v-if="row.last_status === 'blocked'" size="sm" variant="danger" data-test="jobs-schedule-release" @click="emit('release', row)">
            {{ t('jobs.actionRelease') }}
          </GxButton>
          <GxButton size="sm" variant="text" data-test="jobs-schedule-trigger" @click="emit('trigger', row)">
            {{ t('jobs.actionTrigger') }}
          </GxButton>
          <GxButton size="sm" variant="text" data-test="jobs-schedule-backfill" @click="emit('backfill', row)">
            {{ t('jobs.actionBackfill') }}
          </GxButton>
          <GxButton size="sm" variant="text" data-test="jobs-schedule-edit" @click="emit('edit', row)">
            {{ t('jobs.actionEdit') }}
          </GxButton>
          <GxButton size="sm" variant="text" data-test="jobs-schedule-jobs" @click="emit('seeJobs', row)">
            {{ t('jobs.actionJobs') }}
          </GxButton>
        </div>
      </template>

        <template #empty>
          <div v-if="selectedQueue && !error" class="space-y-3 py-8 text-center" data-test="jobs-schedules-queue-empty">
            <p class="text-body text-fg-muted">{{ emptyQueueText }}</p>
            <div class="flex items-center justify-center gap-2">
              <GxButton size="sm" variant="primary" data-test="jobs-schedules-empty-view-jobs" @click="emit('viewQueueJobs', selectedQueue)">
                {{ t('jobs.scheduleQueueViewJobs') }}
              </GxButton>
              <GxButton size="sm" data-test="jobs-schedules-empty-clear" @click="emit('clearQueue')">
                {{ t('jobs.queuesClearFilter') }}
              </GxButton>
            </div>
          </div>
          <TableEmpty v-else :error="error" :title="t('jobs.emptySchedules')" @retry="emit('retry')" />
        </template>
      </GxDataTable>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { JobSchedule } from '@/api/jobs'
import { GxButton, GxDataTable, GxTag, type Column } from '@/components/base'
import { TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'
import {
  formatQueueLabel,
  humanDuration,
  humanLag,
  isInFlight,
  knownScheduleMeta,
  policyLabelKey,
  shortTime,
  sortSchedules,
  statusLabelKey,
  statusTone
} from './model'

/** 定时调度：节奏、补全策略、水位与滞后，以及触发 / 回填 / 编辑 / 解除阻塞。 */
const props = withDefaults(
  defineProps<{ schedules: JobSchedule[]; loading: boolean; error: string; selectedQueue?: string }>(),
  { selectedQueue: '' }
)
const emit = defineEmits<{
  (e: 'retry'): void
  (e: 'trigger', s: JobSchedule): void
  (e: 'backfill', s: JobSchedule): void
  (e: 'edit', s: JobSchedule): void
  (e: 'release', s: JobSchedule): void
  (e: 'seeJobs', s: JobSchedule): void
  (e: 'selectQueue', queueName: string): void
  (e: 'clearQueue'): void
  (e: 'viewQueueJobs', queueName: string): void
}>()
const { t } = useI18n()

const rows = computed(() => sortSchedules(props.schedules))
const expanded = ref<Set<string>>(new Set())

const columns = computed<Column[]>(() => [
  { key: 'schedule', label: t('jobs.scheduleId') },
  { key: 'status', label: t('jobs.scheduleState') },
  { key: 'cadence', label: t('jobs.scheduleCadence') },
  { key: 'watermark', label: t('jobs.scheduleWatermark') },
  { key: 'history', label: t('jobs.scheduleHistory'), width: 168 },
  { key: 'actions', label: t('jobs.scheduleActions'), width: 300 }
])

const emptyQueueText = computed(() => {
  const queue = formatQueueLabel(props.selectedQueue, t)
  return props.selectedQueue === 'catchup'
    ? t('jobs.scheduleQueueCatchupEmpty', { queue })
    : t('jobs.scheduleQueueEmpty', { queue })
})

function toggleWarning(id: string): void {
  const next = new Set(expanded.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expanded.value = next
}

function hasMeta(id: string): boolean {
  return knownScheduleMeta(id) !== null
}

function scheduleTitle(id: string): string {
  const meta = knownScheduleMeta(id)
  return meta ? t(meta.titleKey) : id
}

function scheduleDesc(id: string): string {
  const meta = knownScheduleMeta(id)
  return meta ? t(meta.descKey) : ''
}

function cadence(s: JobSchedule): string {
  return s.schedule_type === 'cron' ? t('jobs.cadenceCron', { expr: s.cron ?? '' }) : t('jobs.cadenceEvery', { n: s.interval_seconds })
}

function firstLine(text: string): string {
  const line = text.split('\n')[0]
  return line.length > 72 ? `${line.slice(0, 72)}…` : line
}
</script>
