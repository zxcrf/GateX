<template>
  <GxDrawer :show="!!run" :title="run ? t('usageAudit.result.title', { id: run.id }) : ''" size="xl" @close="emit('close')">
    <div v-if="run" class="space-y-4" data-test="audit-result">
      <p class="text-body text-fg" data-test="audit-result-summary">
        {{ t('usageAudit.result.summary', { window: windowText(run.window_start, run.window_end, formatDateTime), read: formatNumber(run.docs_read), sources: formatNumber(run.sources), candidates: run.candidates }) }}
        <span v-if="run.settings.review">{{ t('usageAudit.result.model', { model: run.settings.model }) }}</span>
        <span v-else class="text-warning-700">{{ t('usageAudit.result.noModel') }}</span>
      </p>
      <p v-if="run.requests_purged_at" class="text-body text-fg-muted" data-test="audit-result-purged">{{ t('usageAudit.result.requestsPurged', { at: formatDateTime(run.requests_purged_at) }) }}</p>
      <p v-else-if="run.farming + run.suspicious > 0" class="text-body">
        <RouterLink :to="verdictCallsLink(run)" class="gx-link" data-test="audit-result-calls" @click="emit('close')">{{ t('usageAudit.result.calls') }}</RouterLink>
      </p>
      <GxAlert v-if="run.truncated" type="warning" data-test="audit-result-truncated">{{ t('usageAudit.runs.truncated', { n: formatNumber(run.settings.max_docs) }) }}</GxAlert>

      <Segmented :model-value="view" :options="viewOptions" :label="t('usageAudit.result.view')" data-test="audit-result-view" @update:model-value="(v) => setView(v as AuditSourceView)" />

      <PanelError v-if="error && !sources" :message="error" data-test="audit-sources-error" @retry="load" />
      <GxSkeleton v-else-if="!sources" height="160px" />
      <GxEmpty v-else-if="sources.length === 0" class="py-8" data-test="audit-sources-empty">{{ t('usageAudit.result.empty') }}</GxEmpty>
      <ul v-else class="divide-y divide-border rounded-lg border border-border">
        <li v-for="s in sources" :key="s.id" class="space-y-2 px-4 py-3" :data-fp="s.fingerprint" data-test="audit-source">
          <div class="flex flex-wrap items-center gap-2">
            <GxTag v-if="s.verdict" :tone="VERDICT_TONE[s.verdict]" data-test="audit-source-verdict">{{ verdictLabel(s) }}</GxTag>
            <GxTag v-else-if="s.candidate" tone="neutral" data-test="audit-source-verdict">{{ t('usageAudit.verdict.none') }}</GxTag>
            <GxTag v-if="s.allowlisted" tone="brand" data-test="audit-source-allowed">{{ t('usageAudit.result.allowed') }}</GxTag>
            <code class="font-mono text-caption text-fg-muted" data-test="audit-source-fp">{{ s.fingerprint }}</code>
            <span class="text-body text-fg">{{ s.client }}</span>
            <span class="text-body text-fg-muted">{{ s.model }}</span>
            <span class="ml-auto text-body tabular-nums text-fg" data-test="audit-source-score">{{ t('usageAudit.result.score', { n: s.score }) }}</span>
          </div>
          <p class="text-body tabular-nums text-fg" data-test="audit-source-figures">
            {{ t('usageAudit.result.figures', { requests: formatNumber(s.requests), share: shareText(s.out_share), avg: formatNumber(s.avg_out), from: formatDateTime(s.first_at), to: formatDateTime(s.last_at) }) }}
          </p>
          <div v-if="s.flags.length" class="flex flex-wrap gap-1" data-test="audit-source-flags">
            <GxTag v-for="f in s.flags" :key="f" :tone="f === '工具调用循环' ? 'success' : 'warning'">{{ f }}</GxTag>
          </div>
          <ul v-if="s.reasons.length" class="list-disc space-y-0.5 pl-5 text-body text-fg" data-test="audit-source-reasons">
            <li v-for="r in s.reasons" :key="r">{{ r }}</li>
          </ul>
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-caption">
            <span class="text-fg-muted">{{ t('usageAudit.result.samples') }}</span>
            <RouterLink v-for="x in s.samples" :key="x.id" :to="callLink(x)" class="font-mono gx-link" data-test="audit-source-sample" @click="emit('close')">{{ x.id }}</RouterLink>
          </div>
          <div class="flex flex-wrap justify-end gap-2">
            <GxButton v-if="s.candidate || s.verdict" size="sm" :loading="reviewing.has(s.id)" :disabled="!canReview" :title="canReview ? undefined : t('usageAudit.result.reviewUnavailable')" data-test="audit-source-review" @click="review(s)">{{ t('usageAudit.result.review') }}</GxButton>
            <GxButton v-if="!s.allowlisted" size="sm" data-test="audit-source-allow" @click="askAllow(s)">{{ t('usageAudit.result.allow') }}</GxButton>
            <GxButton v-else size="sm" data-test="audit-source-disallow" @click="disallow(s)">{{ t('usageAudit.result.disallow') }}</GxButton>
          </div>
        </li>
      </ul>
    </div>

    <GxModal :show="!!allowing" :title="t('usageAudit.result.allowTitle')" size="sm" @close="allowing = null">
      <form id="audit-allow-form" class="space-y-3" novalidate data-test="audit-allow-form" @submit.prevent="allow">
        <p class="text-body text-fg">{{ t('usageAudit.result.allowHint', { fp: allowing?.fingerprint ?? '' }) }}</p>
        <GxInput id="audit-allow-note" v-model="note" :label="t('usageAudit.result.allowNote')" :maxlength="200" autocomplete="off" data-test="audit-allow-note" />
      </form>
      <template #footer>
        <GxButton @click="allowing = null">{{ t('common.cancel') }}</GxButton>
        <GxButton type="submit" form="audit-allow-form" variant="primary" :loading="allowBusy" data-test="audit-allow-save">{{ t('usageAudit.result.allow') }}</GxButton>
      </template>
    </GxModal>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { allowAuditFingerprint, disallowAuditFingerprint, listAuditSources, reviewAuditSource, type AuditRun, type AuditSource, type AuditSourceView } from '@/api/usageAudit'
import { GxAlert, GxButton, GxDrawer, GxEmpty, GxInput, GxModal, GxSkeleton, GxTag, useToast } from '@/components/base'
import { formatDateTime, formatNumber, Segmented } from '@/components/house'
import PanelError from '@/views/dashboard/PanelError.vue'
import { callLink, shareText, VERDICT_TONE, verdictCallsLink, windowText } from './auditLabels'

/**
 * The sources of a finished run (GET …/runs/:id/sources), highest score first: the ones the model reviewed (or would
 * have), the ones it judged farming or suspicious, or every stored one. Each shows its figures, signals, the verdict
 * with its reasons, and its sampled requests, each a link to the call list on that request. 重新复核 asks the model
 * again with the stored samples; 标记为已知业务 keeps the fingerprint out of every later review.
 */
const props = defineProps<{ run: AuditRun | null; canReview: boolean }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed'): void }>()
const { t } = useI18n()
const toast = useToast()

const view = ref<AuditSourceView>('candidates')
const sources = ref<AuditSource[] | null>(null)
const error = ref('')
let controller: AbortController | null = null

const viewOptions = computed(() => (['candidates', 'farming', 'suspicious', 'all'] as const).map((v) => ({ value: v, label: t(`usageAudit.result.views.${v}`) })))

async function load(): Promise<void> {
  const run = props.run
  if (!run) return
  controller?.abort()
  const mine = (controller = new AbortController())
  error.value = ''
  sources.value = null
  try {
    const list = await listAuditSources(run.id, view.value, mine.signal)
    if (!mine.signal.aborted) sources.value = list
  } catch (e) {
    if (!mine.signal.aborted) error.value = t('usageAudit.result.loadFailed', { message: errorMessage(e) })
  }
}
function setView(v: AuditSourceView): void {
  view.value = v
  void load()
}
watch(
  () => props.run?.id,
  (id) => {
    if (id === undefined) return
    view.value = 'candidates'
    void load()
  },
  { immediate: true }
)

/** `刷量 92%`: the verdict, with the model's confidence unless the review failed. */
const verdictLabel = (s: AuditSource): string => {
  const name = t(`usageAudit.verdict.${s.verdict}`)
  return s.confidence !== null && s.verdict !== 'error' ? `${name} ${Math.round(s.confidence * 100)}%` : name
}

const replace = (s: AuditSource) => {
  sources.value = (sources.value ?? []).map((x) => (x.id === s.id ? s : x))
}

const reviewing = reactive(new Set<number>())
async function review(s: AuditSource): Promise<void> {
  if (!props.run || reviewing.has(s.id)) return
  reviewing.add(s.id)
  try {
    replace(await reviewAuditSource(props.run.id, s.id))
    toast.success(t('usageAudit.result.reviewed'))
    emit('changed')
  } catch (e) {
    toast.error(t('usageAudit.result.reviewFailed', { message: errorMessage(e) }))
  } finally {
    reviewing.delete(s.id)
  }
}

const allowing = ref<AuditSource | null>(null)
const note = ref('')
const allowBusy = ref(false)
function askAllow(s: AuditSource): void {
  allowing.value = s
  note.value = ''
}
async function allow(): Promise<void> {
  const s = allowing.value
  if (!s || allowBusy.value) return
  allowBusy.value = true
  try {
    await allowAuditFingerprint(s.fingerprint, note.value.trim())
    replace({ ...s, allowlisted: true })
    allowing.value = null
    toast.success(t('usageAudit.result.allowed'))
    emit('changed')
  } catch (e) {
    toast.error(t('usageAudit.result.allowFailed', { message: errorMessage(e) }))
  } finally {
    allowBusy.value = false
  }
}
async function disallow(s: AuditSource): Promise<void> {
  try {
    await disallowAuditFingerprint(s.fingerprint)
    replace({ ...s, allowlisted: false })
    toast.success(t('usageAudit.result.disallowed'))
    emit('changed')
  } catch (e) {
    toast.error(t('usageAudit.result.allowFailed', { message: errorMessage(e) }))
  }
}
</script>
