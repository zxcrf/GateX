<template>
  <!-- 审计设置: the private model that reviews, how much it is shown, and the daily run. -->
  <section class="gx-card space-y-3 p-4" data-test="audit-settings">
    <CardHeader :title="t('usageAudit.settings.title')" :subtitle="t('usageAudit.settings.subtitle')" class="!mb-0" />
    <form class="space-y-4" novalidate data-test="audit-settings-form" @submit.prevent="save">
      <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
        <GxInput id="audit-llm-url" v-model="draft.llm_base_url" class="md:col-span-2" :label="t('usageAudit.settings.llmUrl')" :hint="t('usageAudit.settings.llmUrlHint')" :error="errors.llm_base_url" placeholder="http://10.0.0.5:8000/v1" autocomplete="off" data-test="audit-llm-url" />
        <GxInput id="audit-llm-model" v-model="draft.llm_model" :label="t('usageAudit.settings.llmModel')" :error="errors.llm_model" placeholder="qwen3-32b" autocomplete="off" data-test="audit-llm-model" />
        <GxInput
          id="audit-llm-key"
          v-model="draft.llm_api_key"
          type="password"
          class="md:col-span-2"
          :label="t('usageAudit.settings.llmKey')"
          :placeholder="keyKept ? t('usageAudit.settings.llmKeyKeep') : t('usageAudit.settings.llmKeyNone')"
          :hint="keyDropped ? t('usageAudit.settings.llmKeyMoved') : current.llm_api_key_set ? t('usageAudit.settings.llmKeySet') : undefined"
          autocomplete="new-password"
          data-test="audit-llm-key"
        />
        <div>
          <span class="gx-form-label">{{ t('usageAudit.settings.llmKeyClear') }}</span>
          <div class="flex min-h-ctl items-center">
            <GxToggle v-model="draft.clearKey" :disabled="!current.llm_api_key_set" :aria-label="t('usageAudit.settings.llmKeyClear')" data-test="audit-llm-key-clear" />
          </div>
        </div>
        <GxInput id="audit-samples" v-model="draft.samples" :label="t('usageAudit.settings.samples')" :hint="t('usageAudit.settings.samplesHint')" :error="errors.samples" inputmode="numeric" data-test="audit-samples" />
        <GxInput id="audit-top" v-model="draft.top" :label="t('usageAudit.settings.top')" :hint="t('usageAudit.settings.topHint')" :error="errors.top" inputmode="numeric" data-test="audit-top" />
        <GxInput id="audit-min-score" v-model="draft.min_score" :label="t('usageAudit.settings.minScore')" :hint="t('usageAudit.settings.minScoreHint')" :error="errors.min_score" inputmode="numeric" data-test="audit-min-score" />
        <GxInput id="audit-biggest" v-model="draft.biggest" :label="t('usageAudit.settings.biggest')" :hint="t('usageAudit.settings.biggestHint')" :error="errors.biggest" inputmode="numeric" data-test="audit-biggest" />
        <GxInput id="audit-max-docs" v-model="draft.max_docs" :label="t('usageAudit.settings.maxDocs')" :hint="t('usageAudit.settings.maxDocsHint')" :error="errors.max_docs" inputmode="numeric" data-test="audit-max-docs" />
        <GxInput id="audit-keep-days" v-model="draft.keep_days" :label="t('usageAudit.settings.keepDays')" :hint="t('usageAudit.settings.keepDaysHint')" :error="errors.keep_days" inputmode="numeric" data-test="audit-keep-days" />
        <GxInput id="audit-keep-request-days" v-model="draft.keep_request_days" :label="t('usageAudit.settings.keepRequestDays')" :hint="t('usageAudit.settings.keepRequestDaysHint')" :error="errors.keep_request_days" inputmode="numeric" data-test="audit-keep-request-days" />
        <div>
          <span class="gx-form-label">{{ t('usageAudit.settings.schedule') }}</span>
          <div class="flex min-h-ctl flex-wrap items-center gap-3">
            <GxToggle v-model="draft.schedule_enabled" :aria-label="t('usageAudit.settings.schedule')" data-test="audit-schedule" />
            <div class="w-[120px]">
              <GxSelect :model-value="draft.schedule_hour" :options="hourOptions" :disabled="!draft.schedule_enabled" :searchable="false" :aria-label="t('usageAudit.settings.scheduleHour')" data-test="audit-schedule-hour" @update:model-value="(v) => (draft.schedule_hour = Number(v))" />
            </div>
          </div>
          <p class="gx-form-help">{{ t('usageAudit.settings.scheduleHint') }}</p>
        </div>
      </div>
      <div class="flex flex-wrap justify-end gap-2">
        <GxButton :loading="testing" :disabled="busy" data-test="audit-test" @click="test">{{ t('usageAudit.settings.test') }}</GxButton>
        <GxButton type="submit" variant="primary" :loading="saving" :disabled="busy" data-test="audit-save">{{ t('usageAudit.settings.save') }}</GxButton>
      </div>
    </form>
  </section>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import { sameOrigin, setUsageAuditSettings, testUsageAuditModel, type UsageAuditSettings, type UsageAuditSettingsInput, type UsageAuditState } from '@/api/usageAudit'
import { GxButton, GxInput, GxSelect, GxToggle, useToast } from '@/components/base'
import { CardHeader } from '@/components/house'

/**
 * The audit's settings (PUT /gatex/admin/usage-audit/settings): the private OpenAI-compatible model (its address,
 * name and key; the key is write-only: left empty it stays, 清除 removes it), how many requests of a source it is
 * shown, which sources it reviews (the top ones scoring at least the minimum, and the biggest), the cap of requests a
 * run reads, and the daily run of the day before. 测试模型 tries the form's model without saving. The stored key goes
 * only to the scheme and host it was saved with: an address moved elsewhere drops it unless a new one is typed.
 */
const props = defineProps<{ current: UsageAuditSettings }>()
const emit = defineEmits<{ (e: 'saved', state: UsageAuditState): void }>()
const { t } = useI18n()
const toast = useToast()

const draft = reactive({ llm_base_url: '', llm_model: '', llm_api_key: '', clearKey: false, samples: '', top: '', min_score: '', biggest: '', max_docs: '', keep_days: '', keep_request_days: '', schedule_enabled: false, schedule_hour: 3 })
const saving = ref(false)
const testing = ref(false)
const busy = computed(() => saving.value || testing.value)
const tried = ref(false)
/** A field the server refused (its data.field). */
const refused = ref('')

function fill(s: UsageAuditSettings): void {
  Object.assign(draft, {
    llm_base_url: s.llm_base_url,
    llm_model: s.llm_model,
    llm_api_key: '',
    clearKey: false,
    samples: String(s.samples),
    top: String(s.top),
    min_score: String(s.min_score),
    biggest: String(s.biggest),
    max_docs: String(s.max_docs),
    keep_days: String(s.keep_days),
    keep_request_days: String(s.keep_request_days),
    schedule_enabled: s.schedule_enabled,
    schedule_hour: s.schedule_hour
  })
  tried.value = false
  refused.value = ''
}
watch(() => props.current, fill, { immediate: true })

/** The stored key stays with the address in the form (same scheme and host, nothing typed, not cleared). */
const keyKept = computed(() => props.current.llm_api_key_set && !draft.clearKey && sameOrigin(props.current.llm_base_url, draft.llm_base_url))
/** The address moved to another host: the stored key will not go with it. */
const keyDropped = computed(() => props.current.llm_api_key_set && !draft.clearKey && !draft.llm_api_key.trim() && !keyKept.value)

const hourOptions = Array.from({ length: 24 }, (_x, h) => ({ value: h, label: `${String(h).padStart(2, '0')}:00` }))

const LIMITS: Record<'samples' | 'top' | 'min_score' | 'biggest' | 'max_docs' | 'keep_days' | 'keep_request_days', [number, number]> = {
  samples: [1, 10],
  top: [1, 50],
  min_score: [0, 100],
  biggest: [0, 20],
  max_docs: [1000, 1000000],
  keep_days: [1, 3650],
  keep_request_days: [1, 3650]
}
const errorsNow = computed(() => {
  const out: Record<string, string> = {}
  const url = draft.llm_base_url.trim()
  if (url && !/^https?:\/\/[^/\s@?#]+(\/[^\s?#]*)?$/.test(url)) out.llm_base_url = t('usageAudit.settings.llmUrlInvalid')
  for (const [k, [lo, hi]] of Object.entries(LIMITS)) {
    const v = draft[k as keyof typeof LIMITS].trim()
    if (!/^\d+$/.test(v) || Number(v) < lo || Number(v) > hi) out[k] = t('usageAudit.settings.range', { lo, hi })
  }
  // The request ids are kept at most as long as the runs.
  if (!out.keep_days && !out.keep_request_days && Number(draft.keep_request_days) > Number(draft.keep_days)) out.keep_request_days = t('usageAudit.settings.keepRequestTooLong')
  return out
})
const errors = computed<Record<string, string | undefined>>(() => {
  const out: Record<string, string | undefined> = tried.value ? { ...errorsNow.value } : {}
  if (refused.value && !out[refused.value]) out[refused.value] = t('usageAudit.settings.refused')
  return out
})

function input(): UsageAuditSettingsInput {
  const key = draft.llm_api_key.trim()
  return {
    llm_base_url: draft.llm_base_url.trim(),
    llm_model: draft.llm_model.trim(),
    samples: Number(draft.samples),
    top: Number(draft.top),
    min_score: Number(draft.min_score),
    biggest: Number(draft.biggest),
    max_docs: Number(draft.max_docs),
    keep_days: Number(draft.keep_days),
    keep_request_days: Number(draft.keep_request_days),
    schedule_enabled: draft.schedule_enabled,
    schedule_hour: draft.schedule_hour,
    ...(key ? { llm_api_key: key } : draft.clearKey ? { llm_api_key: '' } : {})
  }
}

async function save(): Promise<void> {
  tried.value = true
  refused.value = ''
  if (busy.value || Object.keys(errorsNow.value).length > 0) return
  saving.value = true
  try {
    const state = await setUsageAuditSettings(input())
    toast.success(t('usageAudit.settings.saved'))
    emit('saved', state)
  } catch (e) {
    refused.value = String((e as { data?: { field?: string } }).data?.field ?? '')
    toast.error(t('usageAudit.settings.saveFailed', { message: errorMessage(e) }))
  } finally {
    saving.value = false
  }
}

async function test(): Promise<void> {
  tried.value = true
  if (busy.value || errorsNow.value.llm_base_url) return
  testing.value = true
  try {
    await testUsageAuditModel(input())
    toast.success(t('usageAudit.settings.testOk'))
  } catch (e) {
    const cause = (e as { data?: { cause?: string } }).data?.cause
    if (errorKey(e) === 'GATEX_AUDIT_NO_MODEL') toast.error(t('usageAudit.settings.testNoModel'))
    else toast.error(t('usageAudit.settings.testFailed', { message: cause || errorMessage(e) }))
  } finally {
    testing.value = false
  }
}
</script>
