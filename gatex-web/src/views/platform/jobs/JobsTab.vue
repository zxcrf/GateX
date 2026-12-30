<template>
  <div class="space-y-3" data-test="jobs-tab">
    <div class="space-y-2" data-test="jobs-filters">
      <div class="flex flex-wrap items-center gap-1.5" role="group" :aria-label="t('jobs.filterState')" data-test="jobs-state-chips">
        <button
          v-for="chip in STATE_CHIPS"
          :key="chip.value || 'all'"
          type="button"
          :aria-pressed="filters.state === chip.value"
          :title="globalCounts ? undefined : t('jobs.filterChipHint')"
          :class="chipClass(chip.value, filters.state === chip.value)"
          :data-test="`jobs-chip-${chip.value || 'all'}`"
          @click="setFilter({ state: chip.value })"
        >
          <span>{{ t(chip.labelKey) }}</span>
          <span v-if="globalCounts" class="tabular-nums opacity-70" data-test="jobs-chip-count">{{ chipCount(chip.value) }}</span>
        </button>
      </div>

      <div class="flex flex-wrap items-center gap-1.5" data-test="jobs-filter-controls">
        <div class="w-48">
          <GxSelect
            :model-value="filters.queue"
            :options="queueOptions"
            :searchable="false"
            :aria-label="t('jobs.filterQueue')"
            data-test="jobs-filter-queue"
            @update:model-value="(v) => setFilter({ queue: String(v ?? '') })"
          />
        </div>
        <div class="w-56">
          <GxSelect
            :model-value="filters.kind"
            :options="kindOptions"
            :searchable="false"
            :aria-label="t('jobs.filterKind')"
            data-test="jobs-filter-kind"
            @update:model-value="(v) => setFilter({ kind: String(v ?? '') })"
          />
        </div>
        <div class="w-60">
          <GxSelect
            :model-value="filters.schedule"
            :options="scheduleOptions"
            :searchable="false"
            :aria-label="t('jobs.filterSchedule')"
            data-test="jobs-filter-schedule"
            @update:model-value="(v) => setFilter({ schedule: String(v ?? '') })"
          />
        </div>
        <div class="w-32">
          <GxInput
            v-model="tagDraft"
            :placeholder="t('jobs.filterTag')"
            :aria-label="t('jobs.filterTag')"
            data-test="jobs-filter-tag"
            @change="commitTag"
            @enter="commitTag"
          />
        </div>
        <GxButton v-if="hasFilters" size="sm" variant="text" data-test="jobs-filter-clear" @click="clearFilters">
          {{ t('jobs.filterClear') }}
        </GxButton>
      </div>
    </div>

    <div
      v-if="filters.schedule"
      class="flex flex-wrap items-center justify-between gap-2 rounded bg-brand-50 px-3 py-1.5 text-caption text-brand-700"
      data-test="jobs-schedule-filter"
    >
      <span>{{ t('jobs.filterScheduleChip', { id: formatScheduleLabel(filters.schedule, t) }) }}</span>
      <GxButton size="sm" variant="text" data-test="jobs-schedule-filter-remove" @click="setFilter({ schedule: '' })">
        {{ t('jobs.filterScheduleRemove') }}
      </GxButton>
    </div>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :aria-busy="loading" data-test="jobs-table">
      <GxDataTable
        :columns="columns"
        :data="items"
        :loading="loading && items.length === 0"
        row-key="id"
        dense
        clickable-rows
        @row-click="(row) => emit('open', row as JobItem)"
      >
        <template #cell-job="{ row }">
          <div class="font-mono font-semibold text-fg">#{{ row.id }}</div>
          <div v-if="kindLabel(row.kind)" class="text-caption text-fg">{{ kindLabel(row.kind) }}</div>
          <div class="font-mono text-caption text-fg-muted">{{ row.kind }}</div>
        </template>

        <template #cell-state="{ row }">
          <GxTag :tone="stateTone(row.state)" :title="row.state" data-test="jobs-row-state">{{ t(stateLabelKey(row.state)) }}</GxTag>
          <div class="mt-0.5 font-mono text-caption tabular-nums text-fg-muted">
            {{ t('jobs.jobAttempt', { attempt: row.attempt, max: row.max_attempts }) }}
          </div>
        </template>

        <template #cell-queue="{ row }">
          <div class="text-caption font-medium text-fg">{{ queueTitle(row.queue) }}</div>
          <div class="font-mono text-caption text-fg-muted">
            {{ row.queue }} · {{ t('jobs.jobPriority', { priority: row.priority }) }}
          </div>
        </template>

        <template #cell-window="{ row }">
          <template v-if="row.window">
            <div class="font-mono text-caption tabular-nums text-fg">
              {{ shortTime(row.window.start) }} → {{ shortTime(row.window.end) }}
            </div>
            <div class="text-caption text-fg-muted">
              <span>{{ scheduleTitle(row.window.schedule_id) }}</span>
              <span v-if="scheduleTitle(row.window.schedule_id) !== row.window.schedule_id" class="ml-1 font-mono">
                ({{ row.window.schedule_id }})
              </span>
              <span v-if="row.window.manual" class="ml-1 rounded border border-border px-1">{{ t('jobs.jobManual') }}</span>
            </div>
          </template>
          <div v-else class="text-caption text-fg-muted">{{ t('jobs.jobNoWindow') }}</div>
          <p
            v-if="lastError(row)"
            class="mt-0.5 max-w-[240px] truncate text-caption text-danger-700"
            :title="lastError(row)"
            data-test="jobs-row-error"
          >
            {{ lastError(row) }}
          </p>
        </template>

        <template #cell-times="{ row }">
          <div class="font-mono text-caption tabular-nums text-fg-muted">
            {{ t('jobs.jobCreatedAt', { time: shortTime(row.created_at) }) }}
          </div>
          <div class="font-mono text-caption tabular-nums text-fg-muted">
            {{
              row.finalized_at
                ? t('jobs.jobFinalizedAt', { time: shortTime(row.finalized_at) })
                : t('jobs.jobScheduledAt', { time: shortTime(row.scheduled_at) })
            }}
          </div>
        </template>

        <template #cell-actions="{ row }">
          <div class="flex items-center justify-end gap-0.5 whitespace-nowrap" @click.stop>
            <GxButton size="sm" variant="text" data-test="jobs-row-open" @click="emit('open', row as JobItem)">
              {{ t('jobs.jobDetail') }}
            </GxButton>
            <GxButton
              v-if="row.state === 'discarded' || row.state === 'cancelled'"
              size="sm"
              variant="text"
              data-test="jobs-row-retry"
              @click="emit('retry', row as JobItem)"
            >
              {{ t('jobs.jobRetry') }}
            </GxButton>
            <GxButton
              v-if="cancellable(row)"
              size="sm"
              variant="text"
              danger
              data-test="jobs-row-cancel"
              @click="emit('cancel', row as JobItem)"
            >
              {{ t('jobs.jobCancel') }}
            </GxButton>
          </div>
        </template>

        <template #empty>
          <TableEmpty
            :error="error"
            :filtered="hasFilters"
            :title="hasFilters ? t('house.list.noResults') : t('jobs.emptyJobs')"
            :description="t('jobs.emptyJobsHint')"
            @retry="emit('refetch')"
            @reset="clearFilters"
          />
        </template>
      </GxDataTable>
    </div>

    <!-- Keyset 游标分页：没有 OK 总数、没有页码，只有上一页 / 下一页与当前游标。 -->
    <div class="flex flex-wrap items-center justify-between gap-2" data-test="jobs-pager">
      <div class="flex flex-wrap items-center gap-2 text-caption text-fg-muted">
        <GxTag tone="neutral">{{ t('jobs.pagerKeyset') }}</GxTag>
        <span>{{ t('jobs.pagerPageSize', { n: items.length }) }}</span>
        <span v-if="cursorIndex > 0" class="text-warning-700" data-test="jobs-pager-paused">{{ t('jobs.pagerPaused') }}</span>
      </div>
      <div class="flex items-center gap-2">
        <GxButton size="sm" :disabled="cursorIndex === 0" data-test="jobs-pager-prev" @click="emit('prev')">
          {{ t('jobs.pagerPrev') }}
        </GxButton>
        <span
          class="max-w-[220px] truncate font-mono text-caption text-fg-muted"
          :title="cursor ?? t('jobs.cursorHead')"
          data-test="jobs-pager-cursor"
        >
          {{ t('jobs.pagerCursor', { value: cursor ?? t('jobs.cursorHead') }) }}
        </span>
        <GxButton size="sm" :disabled="!nextCursor" data-test="jobs-pager-next" @click="emit('next')">
          {{ t('jobs.pagerNext') }}
        </GxButton>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { JobItem, JobQueue, JobSchedule, JobState } from '@/api/jobs'
import { GxButton, GxDataTable, GxInput, GxSelect, GxTag, type Column } from '@/components/base'
import { TableEmpty } from '@/components/house'
import {
  formatKindLabel,
  formatQueueLabel,
  formatScheduleLabel,
  knownKindLabelKey,
  knownQueueMeta,
  knownScheduleMeta,
  showsGlobalCounts,
  shortTime,
  stateLabelKey,
  stateTone,
  type JobFilters
} from './model'

/**
 * 作业明细与死信：状态 chip、队列/类型/调度/标签筛选、Keyset 游标分页。
 * 计数只在没有收窄筛选时显示，且来自 GET /queues 聚合 —— 当前页不是全量，不能拿它计数。
 */
const props = defineProps<{
  items: JobItem[]
  loading: boolean
  error: string
  queues: JobQueue[]
  schedules: JobSchedule[]
  filters: JobFilters
  counts: Record<string, number>
  cursorIndex: number
  nextCursor: string
  cursor: string | null
}>()
const emit = defineEmits<{
  (e: 'update:filters', f: JobFilters): void
  (e: 'prev'): void
  (e: 'next'): void
  (e: 'refetch'): void
  (e: 'open', job: JobItem): void
  (e: 'retry', job: JobItem): void
  (e: 'cancel', job: JobItem): void
}>()
const { t } = useI18n()

const STATE_CHIPS: Array<{ value: JobState | ''; labelKey: string }> = [
  { value: '', labelKey: 'jobs.filterAll' },
  { value: 'discarded', labelKey: 'jobs.jobStateDiscarded' },
  { value: 'cancelled', labelKey: 'jobs.jobStateCancelled' },
  { value: 'retryable', labelKey: 'jobs.jobStateRetryable' },
  { value: 'running', labelKey: 'jobs.jobStateRunning' },
  { value: 'available', labelKey: 'jobs.jobStateAvailable' },
  { value: 'completed', labelKey: 'jobs.jobStateCompleted' }
]

const globalCounts = computed(() => showsGlobalCounts(props.filters))
const totalCount = computed(() => Object.values(props.counts).reduce((sum, n) => sum + n, 0))
const chipCount = (state: JobState | ''): number => (state ? (props.counts[state] ?? 0) : totalCount.value)

const hasFilters = computed(() => Boolean(props.filters.state || props.filters.queue || props.filters.kind || props.filters.schedule || props.filters.tag.trim()))

const queueOptions = computed(() => [
  { value: '', label: t('jobs.filterAllQueues') },
  ...props.queues.map((q) => ({ value: q.name, label: formatQueueLabel(q.name, t) }))
])

const kindOptions = computed(() => {
  const kinds = new Set<string>(['gatex_schedule_window'])
  for (const job of props.items) kinds.add(job.kind)
  return [
    { value: '', label: t('jobs.filterAllKinds') },
    ...[...kinds].sort().map((kind) => ({ value: kind, label: formatKindLabel(kind, t) }))
  ]
})

const scheduleOptions = computed(() => [
  { value: '', label: t('jobs.filterAllSchedules') },
  ...props.schedules.map((s) => ({ value: s.id, label: formatScheduleLabel(s.id, t) }))
])

const queueTitle = (name: string): string => {
  const meta = knownQueueMeta(name)
  return meta ? t(meta.titleKey) : name
}

const scheduleTitle = (id: string): string => {
  const meta = knownScheduleMeta(id)
  return meta ? t(meta.titleKey) : id
}

const kindLabel = (kind: string): string => {
  const key = knownKindLabelKey(kind)
  return key ? t(key) : ''
}

const columns = computed<Column[]>(() => [
  { key: 'job', label: t('jobs.jobId'), width: 210 },
  { key: 'state', label: t('jobs.jobState'), width: 130 },
  { key: 'queue', label: t('jobs.jobQueue'), width: 140 },
  { key: 'window', label: t('jobs.jobWindow') },
  { key: 'times', label: t('jobs.jobTimes'), width: 150 },
  { key: 'actions', label: t('jobs.jobActions'), width: 150 }
])

const tagDraft = ref(props.filters.tag)
watch(
  () => props.filters.tag,
  (value) => {
    tagDraft.value = value
  }
)

function commitTag(): void {
  const next = tagDraft.value.trim()
  if (next !== props.filters.tag) setFilter({ tag: next })
}

function setFilter(patch: Partial<JobFilters>): void {
  emit('update:filters', { ...props.filters, ...patch })
}

function clearFilters(): void {
  emit('update:filters', { state: '', queue: '', kind: '', schedule: '', tag: '' })
  tagDraft.value = ''
}

function chipClass(value: JobState | '', active: boolean): string {
  const base = 'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-caption transition-colors'
  if (value === 'discarded') {
    return active
      ? `${base} border-danger-300 bg-danger-50 text-danger-700`
      : `${base} border-border text-fg-muted hover:border-danger-300 hover:text-danger-700`
  }
  return active
    ? `${base} border-brand-300 bg-brand-50 text-brand-700`
    : `${base} border-border text-fg-muted hover:border-ink-300 hover:text-fg`
}

function lastError(row: JobItem): string {
  const errors = row.errors ?? []
  return errors.length ? errors[errors.length - 1].split('\n')[0] : ''
}

function cancellable(row: JobItem): boolean {
  return ['available', 'scheduled', 'retryable', 'running'].includes(row.state)
}
</script>
