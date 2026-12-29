<template>
  <div class="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3" data-test="jobs-bulkheads">
    <GxAlert v-if="!queues.length" type="info" class="md:col-span-2 xl:col-span-3">{{ t('jobs.noQueue') }}</GxAlert>
    <section
      v-for="q in queues"
      :key="q.name"
      class="gx-card space-y-3 p-4"
      :class="q.paused && 'opacity-80'"
      data-test="jobs-bulkhead"
    >
      <div class="flex items-start justify-between gap-2">
        <div class="flex min-w-0 flex-wrap items-center gap-1.5">
          <span class="truncate font-mono text-caption font-semibold text-heading" data-test="jobs-bulkhead-name">{{ q.name }}</span>
          <GxTag :tone="q.paused ? 'warning' : 'success'" data-test="jobs-bulkhead-state">
            {{ q.paused ? t('jobs.bulkheadTagPaused') : t('jobs.bulkheadTagRunning') }}
          </GxTag>
        </div>
        <div class="flex shrink-0 items-center gap-1.5">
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

      <p v-if="q.paused && q.paused_at" class="text-caption text-warning-700" data-test="jobs-bulkhead-paused-at">
        {{ t('jobs.bulkheadPausedAt', { time: formatDateTime(q.paused_at) }) }}
      </p>
    </section>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { JobQueue } from '@/api/jobs'
import { GxAlert, GxTag, GxToggle } from '@/components/base'
import { formatDateTime, formatNumber } from '@/components/house'

/**
 * 三条舱壁（default / maintenance / catchup）的并发占用、各状态计数与暂停开关。
 * 计数来自 GET /queues 的 river_job 聚合；暂停/恢复本身带确认，由父级执行。
 */
defineProps<{ queues: JobQueue[] }>()
const emit = defineEmits<{ (e: 'pause', q: JobQueue): void; (e: 'resume', q: JobQueue): void }>()
const { t } = useI18n()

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
