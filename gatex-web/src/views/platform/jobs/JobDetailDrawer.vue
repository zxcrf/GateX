<template>
  <GxDrawer :show="show" :title="t('jobs.detailTitle')" size="lg" @close="emit('close')">
    <div v-if="job" class="space-y-4" data-test="jobs-detail-drawer">
      <div class="flex flex-wrap items-center gap-2">
        <span class="font-mono text-emphasis font-semibold text-heading" data-test="jobs-detail-id">#{{ job.id }}</span>
        <GxTag :tone="stateTone(job.state)" data-test="jobs-detail-state">{{ t(stateLabelKey(job.state)) }}</GxTag>
        <GxTag v-if="isPoison" tone="danger" data-test="jobs-detail-poison">{{ t('jobs.detailPoison') }}</GxTag>
      </div>
      <p class="text-caption text-fg-muted" data-test="jobs-detail-kind">
        {{ formatKindLabel(job.kind, t) }} · {{ formatQueueLabel(job.queue, t) }} · {{ t('jobs.jobPriority', { priority: job.priority }) }}
      </p>

      <GxAlert v-if="gone" type="warning" data-test="jobs-detail-gone">{{ t('jobs.detailGone') }}</GxAlert>
      <GxAlert v-if="isCancelling" type="warning" data-test="jobs-detail-cancelling">{{ t('jobs.detailCancelling') }}</GxAlert>
      <GxAlert v-if="conflict" type="warning" data-test="jobs-detail-conflict">{{ t('jobs.detailConflict') }}</GxAlert>

      <div class="rounded border border-border bg-surface-2 p-3">
        <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
          <div>
            <span class="text-caption text-fg-muted">{{ t('jobs.detailAttemptLabel') }}</span>
            <div class="font-mono tabular-nums text-fg">{{ job.attempt }} / {{ job.max_attempts }}</div>
          </div>
          <div>
            <span class="text-caption text-fg-muted">{{ t('jobs.detailUnique') }}</span>
            <div class="font-mono text-caption text-fg">{{ job.unique ? t('jobs.detailUniqueYes') : t('jobs.detailUniqueNo') }}</div>
          </div>
          <div>
            <span class="text-caption text-fg-muted">{{ t('jobs.detailCreated') }}</span>
            <div class="font-mono text-caption tabular-nums text-fg">{{ formatDateTime(job.created_at) }}</div>
          </div>
          <div>
            <span class="text-caption text-fg-muted">{{ t('jobs.detailFinished') }}</span>
            <div class="font-mono text-caption tabular-nums text-fg">{{ formatDateTime(job.finalized_at || job.scheduled_at) }}</div>
          </div>
        </div>
        <div v-if="job.tags?.length" class="mt-2.5">
          <span class="text-caption text-fg-muted">{{ t('jobs.detailTags') }}</span>
          <div class="mt-1 flex flex-wrap gap-1">
            <GxTag v-for="tag in job.tags" :key="tag" tone="neutral" class="font-mono">{{ tag }}</GxTag>
          </div>
        </div>
      </div>

      <div>
        <span class="text-body font-medium text-fg">{{ t('jobs.detailWindow') }}</span>
        <div
          v-if="job.window"
          class="mt-1 rounded border border-border bg-surface-2 p-3"
          data-test="jobs-detail-window"
        >
          <dl class="grid grid-cols-1 gap-2.5 text-caption sm:grid-cols-2">
            <div>
              <dt class="text-fg-muted">{{ t('jobs.detailWindowSchedule') }}</dt>
              <dd class="text-fg">{{ formatScheduleLabel(job.window.schedule_id, t) }}</dd>
            </div>
            <div>
              <dt class="text-fg-muted">{{ t('jobs.detailWindowKind') }}</dt>
              <dd class="text-fg">{{ formatKindLabel(job.window.job_kind, t) }}</dd>
            </div>
            <div>
              <dt class="text-fg-muted">{{ t('jobs.detailWindowStart') }}</dt>
              <dd class="font-mono tabular-nums text-fg">{{ formatDateTime(job.window.start) }}</dd>
            </div>
            <div>
              <dt class="text-fg-muted">{{ t('jobs.detailWindowEnd') }}</dt>
              <dd class="font-mono tabular-nums text-fg">{{ formatDateTime(job.window.end) }}</dd>
            </div>
            <div>
              <dt class="text-fg-muted">{{ t('jobs.detailWindowTrigger') }}</dt>
              <dd class="text-fg">{{ job.window.manual ? t('jobs.detailWindowManual') : t('jobs.detailWindowAuto') }}</dd>
            </div>
          </dl>
        </div>
        <p v-else class="mt-1 rounded border border-border p-2.5 text-caption text-fg-muted" data-test="jobs-detail-no-window">
          {{ t('jobs.detailWindowNone') }}
        </p>
      </div>

      <div>
        <div class="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <span class="text-body font-medium text-fg">{{ t('jobs.detailErrors', { n: entries.length }) }}</span>
          <GxButton v-if="entries.length" size="sm" data-test="jobs-detail-copy-all" @click="copyAll">{{ t('jobs.detailCopyAll') }}</GxButton>
        </div>
        <p v-if="!entries.length" class="rounded border border-border p-3 text-caption text-fg-muted" data-test="jobs-detail-errors-empty">
          {{ t('jobs.detailErrorsEmpty') }}
        </p>
        <div v-else class="space-y-2">
          <div v-for="(entry, index) in entries" :key="`${entry.attempt}-${index}`" class="rounded border border-border" data-test="jobs-detail-error">
            <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-2.5 py-1.5 text-caption">
              <span class="text-fg">
                <template v-if="entry.attempt > 0">{{ t('jobs.detailErrorAttempt', { n: entry.attempt }) }}</template>
                <span v-if="index === 0" class="ml-1 text-danger-700">{{ t('jobs.detailErrorLatest') }}</span>
              </span>
              <span class="flex items-center gap-2">
                <span v-if="entry.at" class="font-mono tabular-nums text-fg-muted">{{ formatDateTime(entry.at) }}</span>
                <GxButton size="sm" variant="text" data-test="jobs-detail-error-copy" @click="copyOne(entry.error)">
                  {{ t('jobs.detailErrorCopy') }}
                </GxButton>
              </span>
            </div>
            <pre class="max-h-48 overflow-auto whitespace-pre-wrap break-all p-2.5 font-mono text-caption text-danger-700">{{ entry.error }}</pre>
          </div>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex w-full items-center justify-end gap-2">
        <GxButton data-test="jobs-detail-close" @click="emit('close')">{{ t('jobs.detailClose') }}</GxButton>
        <GxButton v-if="cancellable" variant="danger" :loading="busy" data-test="jobs-detail-cancel" @click="cancel">
          {{ t('jobs.jobCancel') }}
        </GxButton>
        <GxButton v-if="retryable" variant="primary" :loading="busy" data-test="jobs-detail-retry" @click="retry">
          {{ t('jobs.jobRetry') }}
        </GxButton>
      </div>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { cancelJobItem, retryJobItem, type JobItem } from '@/api/jobs'
import { GxAlert, GxButton, GxDrawer, GxTag, useToast } from '@/components/base'
import { copyText, formatDateTime } from '@/components/house'
import { formatKindLabel, formatQueueLabel, formatScheduleLabel, stateLabelKey, stateTone } from './model'

/**
 * 作业详情 / Poison 排障：优先用 error_entries（逐次尝试带时间），为空时退回 errors[]（倒序）。
 * 重试 / 取消走 API 后交给父级重读列表并把这条作业重新找出来。
 */
const props = defineProps<{ show: boolean; job: JobItem | null; gone: boolean }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed'): void }>()
const { t } = useI18n()
const toast = useToast()

const busy = ref(false)
const cancelling = ref(false)
const conflict = ref(false)

// 换一条作业就清掉上一条留下的提示。
watch(
  () => props.job?.id,
  () => {
    cancelling.value = false
    conflict.value = false
  }
)

// 作业落到终态（或不再是 running）时，取消中的过渡提示就该收回。
watch(
  () => props.job?.state,
  (state) => {
    if (state && state !== 'running' && (state as string) !== 'cancelling') cancelling.value = false
  }
)

const retryable = computed(() => !!props.job && (props.job.state === 'discarded' || props.job.state === 'cancelled'))
const cancellable = computed(
  () => !!props.job && ['available', 'scheduled', 'retryable', 'running'].includes(props.job.state)
)
const isCancelling = computed(() => cancelling.value || (props.job?.state as string | undefined) === 'cancelling')
const isPoison = computed(() => !!props.job && props.job.state === 'discarded' && props.job.attempt >= props.job.max_attempts)

interface ErrorEntry {
  attempt: number
  at: string
  error: string
}

const entries = computed<ErrorEntry[]>(() => {
  const job = props.job
  if (!job) return []
  if (job.error_entries?.length) {
    return [...job.error_entries].sort((a, b) => b.attempt - a.attempt).map((e) => ({ attempt: e.attempt, at: e.at, error: e.error }))
  }
  return [...(job.errors ?? [])].reverse().map((error) => ({ attempt: 0, at: '', error }))
})

const isConflict = (err: unknown): boolean => (err as { status?: number } | null)?.status === 409

async function retry(): Promise<void> {
  const job = props.job
  if (!job || busy.value) return
  busy.value = true
  conflict.value = false
  try {
    await retryJobItem(job.id)
    cancelling.value = false
    toast.success(t('jobs.detailRetryDone', { id: job.id }))
    emit('changed')
  } catch (err) {
    if (isConflict(err)) conflict.value = true
    else toast.error(errorMessage(err))
    emit('changed')
  } finally {
    busy.value = false
  }
}

async function cancel(): Promise<void> {
  const job = props.job
  if (!job || busy.value) return
  busy.value = true
  conflict.value = false
  try {
    await cancelJobItem(job.id)
    if (job.state === 'running') cancelling.value = true
    toast.success(t('jobs.detailCancelDone', { id: job.id }))
    emit('changed')
  } catch (err) {
    if (isConflict(err)) conflict.value = true
    else toast.error(errorMessage(err))
    emit('changed')
  } finally {
    busy.value = false
  }
}

async function copy(text: string): Promise<void> {
  const ok = await copyText(text)
  if (ok) toast.success(t('jobs.detailErrorCopied'))
  else toast.error(t('jobs.detailErrorCopyFailed'))
}

async function copyOne(text: string): Promise<void> {
  await copy(text)
}

async function copyAll(): Promise<void> {
  const text = entries.value.map((e) => `[attempt ${e.attempt || '-'}${e.at ? ` @ ${e.at}` : ''}]\n${e.error}`).join('\n\n')
  await copy(text)
}
</script>
