<template>
  <div class="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3" data-test="jobs-bulkheads">
    <GxAlert v-if="!queues.length" type="info" class="md:col-span-2 xl:col-span-3">{{ t('jobs.noQueue') }}</GxAlert>
    <section
      v-for="q in queues"
      :key="q.name"
      role="button"
      tabindex="0"
      :aria-pressed="selectedQueue === q.name"
      :data-selected="selectedQueue === q.name ? 'true' : undefined"
      class="gx-card cursor-pointer space-y-3 p-4 transition-colors hover:border-brand-300"
      :class="[
        q.paused && 'opacity-80',
        selectedQueue === q.name && 'border-brand-400 bg-brand-50/30 ring-1 ring-brand-200'
      ]"
      data-test="jobs-bulkhead"
      @click="emit('select', q.name)"
      @keydown.enter.self.prevent="emit('select', q.name)"
      @keydown.space.self.prevent="emit('select', q.name)"
    >
      <div class="flex items-start justify-between gap-2">
        <div class="min-w-0">
          <div class="flex min-w-0 flex-wrap items-center gap-1.5">
            <span class="truncate text-body font-semibold text-heading" data-test="jobs-bulkhead-title">
              {{ queueTitle(q.name) }}
            </span>
            <span
              class="rounded bg-surface-2 px-1.5 py-0.5 font-mono text-caption text-fg-muted"
              data-test="jobs-bulkhead-name"
            >{{ q.name }}</span>
            <GxTag :tone="q.paused ? 'warning' : 'success'" data-test="jobs-bulkhead-state">
              {{ q.paused ? t('jobs.bulkheadTagPaused') : t('jobs.bulkheadTagRunning') }}
            </GxTag>
          </div>
          <p v-if="queueDesc(q.name)" class="mt-0.5 text-caption leading-snug text-fg-muted" data-test="jobs-bulkhead-desc">
            {{ queueDesc(q.name) }}
          </p>
        </div>
        <div class="flex shrink-0 items-center gap-1.5" @click.stop>
          <span class="text-caption text-fg-muted">{{ q.paused ? t('jobs.bulkheadResume') : t('jobs.bulkheadPause') }}</span>
          <GxToggle
            :model-value="!q.paused"
            :aria-label="`${q.name} ${q.paused ? t('jobs.bulkheadResume') : t('jobs.bulkheadPause')}`"
            data-test="jobs-bulkhead-toggle"
            @update:model-value="(next) => toggle(q, next)"
          />
        </div>
      </div>

      <div>
        <div class="mb-1 flex items-center justify-between gap-2 text-caption">
          <span class="text-secondary">{{ t('jobs.bulkheadRunning') }}</span>
          <span class="font-mono tabular-nums text-fg">
            <strong>{{ running(q) }}</strong> / {{ q.max_workers }}
          </span>
        </div>
        <div class="h-2 w-full overflow-hidden rounded-full bg-surface-2">
          <div
            class="h-full rounded-full transition-[width] duration-300"
            :class="fillClass(q)"
            :style="{ width: `${fill(q)}%` }"
            data-test="jobs-bulkhead-meter"
          />
        </div>
      </div>

      <div class="grid grid-cols-3 gap-x-3 gap-y-1 text-caption">
        <span class="text-secondary">
          {{ t('jobs.stateAvailable') }} <strong class="tabular-nums text-fg">{{ count(q, 'available') }}</strong>
        </span>
        <span :class="count(q, 'retryable') > 0 ? 'text-warning-700' : 'text-secondary'">
          {{ t('jobs.stateRetryable') }} <strong class="tabular-nums">{{ count(q, 'retryable') }}</strong>
        </span>
        <span :class="count(q, 'discarded') > 0 ? 'text-danger-700' : 'text-secondary'" data-test="jobs-bulkhead-dead">
          {{ t('jobs.stateDiscarded') }} <strong class="tabular-nums">{{ count(q, 'discarded') }}</strong>
        </span>
        <span class="text-secondary">
          {{ t('jobs.stateScheduled') }} <strong class="tabular-nums text-fg">{{ count(q, 'scheduled') }}</strong>
        </span>
        <span class="text-secondary">
          {{ t('jobs.stateCompleted') }}
          <strong class="tabular-nums text-fg">{{ formatNumber(count(q, 'completed')) }}</strong>
        </span>
      </div>

      <div class="border-t border-border pt-2 text-caption" data-test="jobs-bulkhead-bindings">
        <template v-if="boundSchedules(q.name).length">
          <div class="flex flex-wrap items-center gap-1">
            <span class="text-fg-muted">{{ t('jobs.bulkheadBoundCount', { n: boundSchedules(q.name).length }) }}：</span>
            <span
              v-for="s in boundSchedules(q.name)"
              :key="s.id"
              class="rounded bg-surface-2 px-1.5 py-0.5 text-fg"
              :title="s.id"
            >{{ scheduleTitle(s.id) }}</span>
          </div>
        </template>
        <p v-else-if="q.name === 'catchup'" class="text-fg-muted">{{ t('jobs.bulkheadCatchupSource') }}</p>
        <p v-else class="text-fg-muted">{{ t('jobs.bulkheadNoScheduleBound') }}</p>
      </div>

      <p v-if="q.paused && q.paused_at" class="text-caption text-warning-700" data-test="jobs-bulkhead-paused-at">
        {{ t('jobs.bulkheadPausedAt', { time: formatDateTime(q.paused_at) }) }}
      </p>
    </section>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { JobQueue, JobSchedule } from '@/api/jobs'
import { GxAlert, GxTag, GxToggle } from '@/components/base'
import { formatDateTime, formatNumber } from '@/components/house'
import { knownQueueMeta, knownScheduleMeta } from './model'

/**
 * 三条执行队列（default / maintenance / catchup）的并发占用、各状态计数、承接调度与暂停开关。
 * 计数来自 GET /queues 的 river_job 聚合；点击卡片筛选下方调度/作业，暂停/恢复本身带确认。
 */
const props = withDefaults(defineProps<{ queues: JobQueue[]; schedules?: JobSchedule[]; selectedQueue?: string }>(), {
  schedules: () => [],
  selectedQueue: ''
})
const emit = defineEmits<{ (e: 'pause', q: JobQueue): void; (e: 'resume', q: JobQueue): void; (e: 'select', queueName: string): void }>()
const { t } = useI18n()

const queueTitle = (name: string): string => {
  const meta = knownQueueMeta(name)
  return meta ? t(meta.titleKey) : name
}

const queueDesc = (name: string): string => {
  const meta = knownQueueMeta(name)
  return meta ? t(meta.descKey) : ''
}

const scheduleTitle = (id: string): string => {
  const meta = knownScheduleMeta(id)
  return meta ? t(meta.titleKey) : id
}

const boundSchedules = (name: string): JobSchedule[] => props.schedules.filter((s) => s.queue === name)

const count = (q: JobQueue, state: string): number => q.state_counts?.[state] ?? 0
const running = (q: JobQueue): number => count(q, 'running')

const fill = (q: JobQueue): number => {
  if (q.max_workers <= 0) return 0
  return Math.min(100, Math.round((running(q) / q.max_workers) * 100))
}

const fillClass = (q: JobQueue): string => {
  if (q.paused) return 'bg-ink-300'
  return fill(q) >= 80 ? 'bg-warning-500' : 'bg-brand-500'
}

function toggle(q: JobQueue, next: boolean): void {
  if (next) emit('resume', q)
  else emit('pause', q)
}
</script>
