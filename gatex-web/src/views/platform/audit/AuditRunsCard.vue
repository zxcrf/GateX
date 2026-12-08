<template>
  <!-- 发起审计 and 审计记录: a window to audit, and every run with how far it got. -->
  <section class="gx-card space-y-4 p-4" data-test="audit-runs">
    <CardHeader :title="t('usageAudit.runs.title')" :subtitle="t('usageAudit.runs.subtitle')" class="!mb-0" />

    <form class="flex flex-wrap items-end gap-3" novalidate data-test="audit-start" @submit.prevent="start">
      <div class="w-[180px]"><GxInput id="audit-from" v-model="from" type="date" :label="t('usageAudit.runs.from')" :disabled="!available" data-test="audit-from" /></div>
      <div class="w-[180px]"><GxInput id="audit-to" v-model="to" type="date" :label="t('usageAudit.runs.to')" :disabled="!available" data-test="audit-to" /></div>
      <div class="flex gap-2 pb-0.5">
        <GxButton size="sm" variant="link" :disabled="!available" data-test="audit-yesterday" @click="preset(1)">{{ t('usageAudit.runs.yesterday') }}</GxButton>
        <GxButton size="sm" variant="link" :disabled="!available" data-test="audit-7d" @click="preset(7)">{{ t('usageAudit.runs.last7') }}</GxButton>
      </div>
      <GxButton type="submit" variant="primary" :loading="starting" :disabled="!available" data-test="audit-start-btn">{{ t('usageAudit.runs.start') }}</GxButton>
      <p v-if="windowError" class="gx-form-error w-full" data-test="audit-window-error">{{ windowError }}</p>
      <p v-else-if="available && !reviewable" class="gx-form-help w-full" data-test="audit-no-model">{{ t('usageAudit.runs.noModel') }}</p>
    </form>

    <PanelError v-if="listError && !runs" :message="listError" data-test="audit-runs-error" @retry="reload" />
    <GxSkeleton v-else-if="!runs" height="120px" />
    <GxEmpty v-else-if="runs.length === 0" class="py-8" data-test="audit-runs-empty">{{ t('usageAudit.runs.empty') }}</GxEmpty>
    <div v-else class="gx-table-frame overflow-x-auto">
      <table class="gx-table" data-test="audit-runs-table">
        <thead>
          <tr>
            <th class="text-left">{{ t('usageAudit.runs.col.window') }}</th>
            <th class="text-left">{{ t('usageAudit.runs.col.trigger') }}</th>
            <th class="text-left">{{ t('usageAudit.runs.col.status') }}</th>
            <th class="text-right">{{ t('usageAudit.runs.col.read') }}</th>
            <th class="text-right">{{ t('usageAudit.runs.col.sources') }}</th>
            <th class="text-right">{{ t('usageAudit.runs.col.findings') }}</th>
            <th class="text-left">{{ t('usageAudit.runs.col.created') }}</th>
            <th class="text-left">{{ t('usageAudit.runs.col.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in runs" :key="r.id" :data-id="r.id" data-test="audit-run">
            <td class="tabular-nums" data-test="audit-run-window">{{ windowText(r.window_start, r.window_end, formatDateTime) }}</td>
            <td class="whitespace-nowrap">{{ t(`usageAudit.runs.trigger.${r.trigger}`) }}</td>
            <td>
              <GxTag :tone="STATUS_TONE[r.status]" data-test="audit-run-status">{{ t(`usageAudit.runs.status.${r.status}`) }}</GxTag>
              <p v-if="r.status === 'running' && r.cancel_requested" class="text-caption text-fg-muted">{{ t('usageAudit.runs.cancelling') }}</p>
              <p v-if="r.error" class="max-w-[260px] text-caption text-danger-600" data-test="audit-run-error">{{ r.error }}</p>
              <p v-if="r.truncated" class="text-caption text-warning-700" data-test="audit-run-truncated">{{ t('usageAudit.runs.truncated', { n: formatNumber(r.settings.max_docs) }) }}</p>
            </td>
            <td class="text-right tabular-nums" data-test="audit-run-read">{{ formatNumber(r.docs_read) }}</td>
            <td class="text-right tabular-nums" data-test="audit-run-sources">{{ r.status === 'done' ? t('usageAudit.runs.sourcesValue', { sources: formatNumber(r.sources), candidates: r.candidates, reviewed: r.reviewed }) : '—' }}</td>
            <td class="text-right" data-test="audit-run-findings">
              <template v-if="r.status === 'done' && r.settings.review">
                <span class="inline-flex flex-wrap justify-end gap-1">
                  <GxTag v-if="r.farming" tone="danger">{{ t('usageAudit.runs.farming', { n: r.farming }) }}</GxTag>
                  <GxTag v-if="r.suspicious" tone="warning">{{ t('usageAudit.runs.suspicious', { n: r.suspicious }) }}</GxTag>
                </span>
                <span v-if="!r.farming && !r.suspicious && !r.review_errors" class="text-fg-muted">{{ t('usageAudit.runs.clean') }}</span>
                <p v-if="r.review_errors" class="text-caption text-warning-700" data-test="audit-run-review-errors">{{ t('usageAudit.runs.reviewErrors', { n: r.review_errors }) }}</p>
              </template>
              <span v-else-if="r.status === 'done'" class="text-fg-muted">{{ t('usageAudit.runs.notReviewed') }}</span>
              <span v-else class="text-fg-muted">—</span>
            </td>
            <td class="tabular-nums text-fg-muted">{{ formatDateTime(r.created_at) }}</td>
            <td class="whitespace-nowrap">
              <GxButton size="sm" variant="link" :disabled="r.status !== 'done' && r.status !== 'cancelled'" data-test="audit-run-open" @click="emit('open', r)">{{ t('usageAudit.runs.open') }}</GxButton>
              <GxButton v-if="unfinished(r) && !r.cancel_requested" size="sm" variant="link" danger data-test="audit-run-cancel" @click="cancel(r)">{{ t('usageAudit.runs.cancel') }}</GxButton>
            </td>
          </tr>
        </tbody>
      </table>
      <div v-if="hasMore" class="flex justify-center border-t border-border p-3">
        <GxButton size="sm" :loading="loadingMore" data-test="audit-runs-more" @click="more">{{ t('usageAudit.runs.more') }}</GxButton>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { cancelAuditRun, createAuditRun, listAuditRuns, type AuditRun } from '@/api/usageAudit'
import { GxButton, GxEmpty, GxInput, GxSkeleton, GxTag, useToast } from '@/components/base'
import { CardHeader, formatDateTime, formatNumber } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import { addDays, auditPoll, dayOf, dayStartMs, STATUS_TONE, unfinished, windowText } from './auditLabels'

/**
 * 发起审计 (POST …/runs) over whole days of the browser's clock (the last one up to now), at most 31; the server
 * queues the run and one GateX instance carries it out. 审计记录 lists the runs newest first, 20 at a time, and reads
 * them again every auditPoll.ms while one is queued or running. A finished run opens its sources (emit `open`).
 */
defineProps<{ available: boolean; reviewable: boolean }>()
const emit = defineEmits<{ (e: 'open', run: AuditRun): void }>()
const { t } = useI18n()
const toast = useToast()

const DAY = 86400000
const MAX_DAYS = 31
const today = () => dayOf(Date.now())
const from = ref(addDays(today(), -1))
const to = ref(addDays(today(), -1))
const starting = ref(false)
const windowError = ref('')

function preset(days: number): void {
  to.value = addDays(today(), -1)
  from.value = addDays(today(), -days)
  windowError.value = ''
}

async function start(): Promise<void> {
  windowError.value = ''
  if (!/^\d{4}-\d{2}-\d{2}$/.test(from.value) || !/^\d{4}-\d{2}-\d{2}$/.test(to.value)) {
    windowError.value = t('usageAudit.runs.windowRequired')
    return
  }
  const startMs = dayStartMs(from.value)
  // The last day whole, or up to now when it is today.
  const endMs = Math.min(dayStartMs(addDays(to.value, 1)), Date.now())
  if (startMs >= endMs) {
    windowError.value = t('usageAudit.runs.windowInverted')
    return
  }
  if (endMs - startMs > MAX_DAYS * DAY) {
    windowError.value = t('usageAudit.runs.windowTooLong', { max: MAX_DAYS })
    return
  }
  starting.value = true
  try {
    const run = await createAuditRun(new Date(startMs).toISOString(), new Date(endMs).toISOString())
    runs.value = [run, ...(runs.value ?? []).filter((r) => r.id !== run.id)]
    toast.success(t('usageAudit.runs.started'))
    schedule()
  } catch (e) {
    toast.error(t('usageAudit.runs.startFailed', { message: errorMessage(e) }))
  } finally {
    starting.value = false
  }
}

/* ---- the list ---- */
const runs = ref<AuditRun[] | null>(null)
const listError = ref('')
const hasMore = ref(false)
const loadingMore = ref(false)
let timer: ReturnType<typeof setTimeout> | null = null
let controller: AbortController | null = null
/** The card is gone: an answer still on its way schedules nothing. */
let disposed = false

async function reload(): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  listError.value = ''
  try {
    // The pages already shown are read again as one (their runs may have moved on).
    const shown = Math.max(20, runs.value?.length ?? 0)
    const res = await listAuditRuns({ limit: Math.min(shown, 100) }, mine.signal)
    if (mine.signal.aborted) return
    runs.value = res.runs
    hasMore.value = res.has_more
  } catch (e) {
    if (mine.signal.aborted) return
    listError.value = t('usageAudit.runs.loadFailed', { message: errorMessage(e) })
  }
  schedule()
}

async function more(): Promise<void> {
  const last = runs.value?.[runs.value.length - 1]
  if (!last || loadingMore.value) return
  loadingMore.value = true
  try {
    const res = await listAuditRuns({ limit: 20, before_id: last.id })
    runs.value = [...(runs.value ?? []), ...res.runs]
    hasMore.value = res.has_more
  } catch (e) {
    toast.error(t('usageAudit.runs.loadFailed', { message: errorMessage(e) }))
  } finally {
    loadingMore.value = false
  }
}

/** While a run moves, the list is read again (once the page is visible). */
function schedule(): void {
  if (timer) clearTimeout(timer)
  timer = null
  if (disposed || !(runs.value ?? []).some(unfinished)) return
  timer = setTimeout(() => void reload(), auditPoll.ms)
}

async function cancel(r: AuditRun): Promise<void> {
  try {
    const next = await cancelAuditRun(r.id)
    runs.value = (runs.value ?? []).map((x) => (x.id === next.id ? next : x))
    toast.success(t('usageAudit.runs.cancelled'))
  } catch (e) {
    toast.error(t('usageAudit.runs.cancelFailed', { message: errorMessage(e) }))
  }
}

onMounted(reload)
onBeforeUnmount(() => {
  disposed = true
  if (timer) clearTimeout(timer)
  controller?.abort()
})
defineExpose({ reload })
</script>
