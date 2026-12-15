<template>
  <!--
    任务打标 (tasktag): the headers an application declares itself in, and the sampled classification. Every field shows
    where its value comes from; saving keeps here only what differs from the deployment value.
  -->
  <section class="gx-card space-y-3 p-4" data-test="tasktag-card">
    <CardHeader :title="t('platform.system.taskTag.title')" :subtitle="t('platform.system.taskTag.subtitle')" class="!mb-0" />
    <GxAlert v-if="!current && loadError" type="warning" data-test="tasktag-load-error">
      <span>{{ t('platform.system.taskTag.loadFailed', { message: loadError }) }}</span>
      <template #action><GxButton size="sm" @click="refresh">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>
    <GxSkeleton v-else-if="!current" height="96px" />
    <form v-else class="space-y-4" novalidate data-test="tasktag-form" @submit.prevent="save">
      <div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-body text-fg" data-test="tasktag-status">
        <span data-test="tasktag-model-source">{{ modelLine }}</span>
        <span data-test="tasktag-counters">{{ t('platform.system.taskTag.counters', countersArgs) }}</span>
      </div>

      <div>
        <label for="tasktag-enabled" class="gx-form-label">{{ t('platform.system.taskTag.field.enabled') }}</label>
        <div class="flex min-h-ctl items-center gap-2">
          <GxToggle id="tasktag-enabled" v-model="draft.enabled" :disabled="busy" :aria-label="t('platform.system.taskTag.field.enabled')" data-test="tasktag-enabled" />
          <GxTag :tone="toneOf('enabled')" data-test="tasktag-source-enabled">{{ sourceText('enabled') }}</GxTag>
        </div>
        <p class="gx-form-help">{{ t('platform.system.taskTag.help.enabled') }}</p>
      </div>

      <div class="gx-card-section">{{ t('platform.system.taskTag.attribution') }}</div>
      <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
        <div v-for="k in HEADER_KEYS" :key="k" :data-test="`tasktag-field-${k}`">
          <GxInput :id="`tasktag-${k}`" v-model="draft[k]" :label="t(`platform.system.taskTag.field.${k}`)" :error="errors[k]" :hint="t(`platform.system.taskTag.help.${k}`)" :disabled="busy" :data-test="`tasktag-${k}`" />
          <GxTag class="mt-1" :tone="toneOf(k)" :data-test="`tasktag-source-${k}`">{{ sourceText(k) }}</GxTag>
        </div>
      </div>

      <div class="gx-card-section">{{ t('platform.system.taskTag.sample') }}</div>
      <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
        <div v-for="k in NUMBER_KEYS" :key="k" :data-test="`tasktag-field-${k}`">
          <GxInput
            :id="`tasktag-${k}`"
            v-model="draft[k]"
            type="number"
            :label="t(`platform.system.taskTag.field.${k}`)"
            :error="errors[k]"
            :hint="t(`platform.system.taskTag.help.${k}`)"
            :disabled="busy"
            :data-test="`tasktag-${k}`"
          />
          <GxTag class="mt-1" :tone="toneOf(k)" :data-test="`tasktag-source-${k}`">{{ sourceText(k) }}</GxTag>
        </div>
      </div>

      <div class="gx-card-section">{{ t('platform.system.taskTag.model') }}</div>
      <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
        <div data-test="tasktag-field-llm_base_url">
          <GxInput
            id="tasktag-llm_base_url"
            v-model="draft.llm_base_url"
            :label="t('platform.system.taskTag.field.llm_base_url')"
            :error="errors.llm_base_url"
            :hint="current.base_url_locked ? t('platform.system.taskTag.help.baseUrlLocked') : t('platform.system.taskTag.help.llm_base_url')"
            :disabled="busy || current.base_url_locked"
            :readonly="current.base_url_locked"
            placeholder="https://llm.internal/v1"
            data-test="tasktag-llm_base_url"
          />
          <GxTag class="mt-1" :tone="toneOf('llm_base_url')" data-test="tasktag-source-llm_base_url">{{ sourceText('llm_base_url') }}</GxTag>
        </div>
        <div data-test="tasktag-field-llm_model">
          <GxInput id="tasktag-llm_model" v-model="draft.llm_model" :label="t('platform.system.taskTag.field.llm_model')" :hint="t('platform.system.taskTag.help.llm_model')" :disabled="busy" data-test="tasktag-llm_model" />
          <GxTag class="mt-1" :tone="toneOf('llm_model')" data-test="tasktag-source-llm_model">{{ sourceText('llm_model') }}</GxTag>
        </div>
        <div data-test="tasktag-field-llm_timeout_seconds">
          <GxInput
            id="tasktag-llm_timeout_seconds"
            v-model="draft.llm_timeout_seconds"
            type="number"
            :label="t('platform.system.taskTag.field.llm_timeout_seconds')"
            :error="errors.llm_timeout_seconds"
            :disabled="busy"
            data-test="tasktag-llm_timeout_seconds"
          />
          <GxTag class="mt-1" :tone="toneOf('llm_timeout_seconds')" data-test="tasktag-source-llm_timeout_seconds">{{ sourceText('llm_timeout_seconds') }}</GxTag>
        </div>
      </div>
      <p class="gx-form-help" data-test="tasktag-key">
        {{ current.llm_api_key_set ? t('platform.system.taskTag.keySet') : t('platform.system.taskTag.keyUnset') }}
        {{ t('platform.system.taskTag.billing') }}
      </p>

      <div class="flex flex-wrap justify-end gap-2">
        <GxButton v-if="hasRuntime" :loading="resetting" :disabled="busy" data-test="tasktag-reset" @click="askReset = true">{{ t('platform.system.taskTag.reset') }}</GxButton>
        <GxButton type="submit" variant="primary" :loading="saving" :disabled="busy || hasErrors" data-test="tasktag-save">{{ t('common.save') }}</GxButton>
      </div>
    </form>

    <GxConfirmDialog
      :show="askReset"
      :title="t('platform.system.taskTag.reset')"
      :message="t('platform.system.taskTag.resetMessage')"
      :confirm-text="t('platform.system.taskTag.reset')"
      @confirm="reset"
      @cancel="askReset = false"
    />
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { getTaskTag, resetTaskTag, setTaskTag, type TaskTagInput, type TaskTagKey, type TaskTagView } from '@/api/admin'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxConfirmDialog, GxInput, GxSkeleton, GxTag, GxToggle, useToast } from '@/components/base'
import { CardHeader, formatNumber } from '@/components/house'

/**
 * 系统设置 · 任务打标 (GET / PUT / DELETE /gatex/admin/task-tag), platform administrator only. A save keeps as runtime
 * settings only the fields that differ from the deployment value (the rest keep following the deployment), so every
 * field's tag says truthfully where its value comes from; a change reaches every instance within about 15 s. The
 * sample rate is edited in percent. The classifier's key is never shown or taken here.
 */
const { t } = useI18n()
const toast = useToast()

const HEADER_KEYS = ['title_headers', 'referer_headers'] as const
const NUMBER_KEYS = ['sample_rate', 'sample_max_per_minute', 'sample_min_samples', 'sample_turn_chars', 'sample_total_chars'] as const
type NumberKey = (typeof NUMBER_KEYS)[number] | 'llm_timeout_seconds'
/** Bounds of the server (tasktag/config.go); the rate in percent. */
const BOUNDS: Record<NumberKey, [number, number]> = {
  sample_rate: [0, 100],
  sample_max_per_minute: [0, 6000],
  sample_min_samples: [1, 100000],
  sample_turn_chars: [100, 20000],
  sample_total_chars: [500, 100000],
  llm_timeout_seconds: [1, 120]
}

const current = ref<TaskTagView | null>(null)
const loadError = ref('')
const saving = ref(false)
const resetting = ref(false)
const askReset = ref(false)
const busy = computed(() => saving.value || resetting.value)
let controller: AbortController | null = null

const draft = reactive({
  enabled: true,
  title_headers: '',
  referer_headers: '',
  sample_rate: '',
  sample_max_per_minute: '',
  sample_min_samples: '',
  sample_turn_chars: '',
  sample_total_chars: '',
  llm_base_url: '',
  llm_model: '',
  llm_timeout_seconds: ''
})

const splitList = (s: string): string[] => [...new Set(s.split(',').map((x) => x.trim()).filter(Boolean))]
/** The rate as the server keeps it (a fraction) and as the form shows it (percent, without float noise). */
const toPercent = (v: number): string => String(Number((v * 100).toPrecision(12)))
const fromPercent = (s: string): number => Number((Number(s) / 100).toPrecision(12))

function fill(v: TaskTagView): void {
  const i = v.items
  draft.enabled = i.enabled.value
  draft.title_headers = i.title_headers.value.join(', ')
  draft.referer_headers = i.referer_headers.value.join(', ')
  draft.sample_rate = toPercent(i.sample_rate.value)
  draft.sample_max_per_minute = String(i.sample_max_per_minute.value)
  draft.sample_min_samples = String(i.sample_min_samples.value)
  draft.sample_turn_chars = String(i.sample_turn_chars.value)
  draft.sample_total_chars = String(i.sample_total_chars.value)
  draft.llm_base_url = i.llm_base_url.value
  draft.llm_model = i.llm_model.value
  draft.llm_timeout_seconds = String(i.llm_timeout_seconds.value)
}

const HEADER_NAME = /^[A-Za-z0-9!#$%&'*+\-.^_`|~]{1,64}$/
const errors = computed(() => {
  const e: Partial<Record<TaskTagKey, string>> = {}
  for (const k of HEADER_KEYS) {
    const list = splitList(draft[k])
    if (list.length > 8 || list.some((h) => !HEADER_NAME.test(h))) e[k] = t('platform.system.taskTag.headersInvalid')
  }
  for (const k of [...NUMBER_KEYS, 'llm_timeout_seconds'] as NumberKey[]) {
    const raw = String(draft[k]).trim()
    const n = Number(raw)
    const [lo, hi] = BOUNDS[k]
    if (raw === '' || !Number.isFinite(n) || n < lo || n > hi || (k !== 'sample_rate' && !Number.isInteger(n))) e[k] = t('platform.system.taskTag.range', { lo, hi })
  }
  const url = draft.llm_base_url.trim()
  if (url && !current.value?.base_url_locked && !/^https?:\/\/[^/\s]+(\/\S*)?$/.test(url)) e.llm_base_url = t('platform.system.taskTag.urlInvalid')
  return e
})
const hasErrors = computed(() => Object.keys(errors.value).length > 0)
const hasRuntime = computed(() => !!current.value && Object.values(current.value.items).some((i) => i.source === 'runtime_setting'))

const sourceText = (k: TaskTagKey): string => t(`platform.system.taskTag.source.${current.value?.items[k].source ?? 'default'}`)
const toneOf = (k: TaskTagKey) => (current.value?.items[k].source === 'runtime_setting' ? ('brand' as const) : ('neutral' as const))
const modelLine = computed(() => {
  const src = current.value?.llm_source ?? ''
  return src ? t('platform.system.taskTag.modelFrom', { source: t(`platform.system.taskTag.modelSource.${src}`) }) : t('platform.system.taskTag.noModel')
})
const countersArgs = computed(() => {
  const s = current.value?.status ?? { sampled: 0, classified: 0, dropped: 0, failed: 0 }
  return { sampled: formatNumber(s.sampled), classified: formatNumber(s.classified), dropped: formatNumber(s.dropped), failed: formatNumber(s.failed) }
})

/** The form as the server's values, in the server's units. */
function values(): TaskTagInput {
  return {
    enabled: draft.enabled,
    title_headers: splitList(draft.title_headers),
    referer_headers: splitList(draft.referer_headers),
    sample_rate: fromPercent(draft.sample_rate),
    sample_max_per_minute: Number(draft.sample_max_per_minute),
    sample_min_samples: Number(draft.sample_min_samples),
    sample_turn_chars: Number(draft.sample_turn_chars),
    sample_total_chars: Number(draft.sample_total_chars),
    llm_base_url: draft.llm_base_url.trim(),
    llm_model: draft.llm_model.trim(),
    llm_timeout_seconds: Number(draft.llm_timeout_seconds)
  }
}
const same = (a: unknown, b: unknown): boolean => JSON.stringify(a) === JSON.stringify(b)

async function refresh(): Promise<void> {
  controller?.abort()
  controller = new AbortController()
  try {
    const v = await getTaskTag(controller.signal)
    current.value = v
    loadError.value = ''
    fill(v)
  } catch (e) {
    if (axios.isCancel(e)) return
    loadError.value = errorMessage(e, t('house.list.loadFailed'))
  }
}

async function save(): Promise<void> {
  if (!current.value || hasErrors.value) return
  const all = values()
  const body: TaskTagInput = {}
  for (const k of Object.keys(all) as TaskTagKey[]) {
    if (k === 'llm_base_url' && current.value.base_url_locked) continue
    if (!same(all[k], current.value.items[k].deployment)) (body as Record<string, unknown>)[k] = all[k]
  }
  saving.value = true
  try {
    const v = await setTaskTag(body)
    current.value = v
    fill(v)
    toast.success(t('platform.system.taskTag.saved'))
  } catch (e) {
    toast.error(errorMessage(e, t('platform.system.taskTag.saveFailed')))
  } finally {
    saving.value = false
  }
}

async function reset(): Promise<void> {
  askReset.value = false
  resetting.value = true
  try {
    const v = await resetTaskTag()
    current.value = v
    fill(v)
    toast.success(t('platform.system.taskTag.resetDone'))
  } catch (e) {
    toast.error(errorMessage(e, t('platform.system.taskTag.saveFailed')))
  } finally {
    resetting.value = false
  }
}

onMounted(() => void refresh())
onBeforeUnmount(() => controller?.abort())
</script>
