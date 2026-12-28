<template>
  <GxDrawer :show="show" :title="current ? t('platform.providers.form.editTitle', { name: current.name }) : t('platform.providers.onboard.selfHostedTitle')" :width="600" :close-on-click-outside="false" @close="requestClose">
    <form id="self-hosted-form" class="space-y-6" novalidate autocomplete="off" @submit.prevent="submit">
      <section class="space-y-4">
        <h4 class="gx-section-title">{{ t('platform.providers.onboard.sectionConnection') }}</h4>
        <AIStackSource v-if="!current" @pick="onAIStack" />
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <GxInput id="sh-name" v-model="form.name" :label="t('platform.providers.onboard.modelName')" :error="msg('name')" required maxlength="100" data-test="sh-name" />
          <GxInput
            id="sh-upstream"
            :model-value="form.model.upstream"
            :label="t('platform.providers.onboard.upstream')"
            :error="msg('models.0.upstream')"
            :disabled="form.model.locked"
            placeholder="Qwen/Qwen3-32B"
            required
            maxlength="200"
            data-test="sh-upstream"
            @update:model-value="onUpstream"
          >
            <template v-if="form.model.locked" #suffix>
              <span :title="t('platform.providers.onboard.locked')" :aria-label="t('platform.providers.onboard.locked')" role="img" data-test="sh-locked"><GxIcon name="lock" size="14px" /></span>
            </template>
          </GxInput>
          <GxInput id="sh-code" :model-value="form.model.code" :label="t('platform.providers.onboard.code')" :error="msg('models.0.code')" :disabled="form.model.locked" required maxlength="128" data-test="sh-code" @update:model-value="onCode" />
          <div>
            <label for="sh-platform" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('platform.providers.onboard.protocol') }}</label>
            <GxSelect id="sh-platform" :model-value="protocol" :options="protocolOptions" :searchable="false" :disabled="(!!current && current.platform !== 'openai') || !!form.aistack" data-test="sh-platform" @update:model-value="onProtocol" />
          </div>
          <GxInput v-if="!form.aistack" id="sh-base-url" v-model="form.base_url" class="sm:col-span-2" :label="t('platform.providers.onboard.baseUrl')" :error="msg('base_url')" placeholder="http://10.0.0.5:8000/v1" required maxlength="500" data-test="sh-base-url" />
          <GxInput
            v-if="!form.aistack"
            id="sh-api-key"
            v-model="form.api_key"
            class="sm:col-span-2"
            type="password"
            autocomplete="new-password"
            :label="t('platform.providers.form.apiKey')"
            :placeholder="current ? t('platform.providers.form.apiKeyKeep') : undefined"
            :error="msg('api_key')"
            :required="!current && !isPassthrough"
            maxlength="2000"
            data-test="sh-api-key"
          />
        </div>
      </section>

      <section class="space-y-4 border-t border-border pt-4">
        <h4 class="gx-section-title">{{ t('platform.providers.onboard.sectionSpecs') }}</h4>
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <div>
            <label for="sh-type" class="gx-form-label">{{ t('catalogAdmin.form.modelType') }}</label>
            <GxSelect id="sh-type" v-model="form.model.model_type" :options="typeOptions" :searchable="false" />
          </div>
          <GxInput id="sh-context" v-model="form.model.context_window" :label="t('catalogAdmin.form.contextWindow')" :error="msg('models.0.context_window')" inputmode="numeric" placeholder="32768" data-test="sh-context" />
        </div>
      </section>

      <section class="space-y-4 border-t border-border pt-4">
        <h4 class="gx-section-title">{{ t('platform.providers.onboard.sectionScheduling') }}</h4>
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:col-span-2 sm:grid-cols-3">
            <GxInput id="sh-priority" v-model="form.priority" :label="t('platform.providers.form.priority')" :error="msg('priority')" inputmode="numeric" required data-test="sh-priority" />
            <GxInput id="sh-load-factor" v-model="form.load_factor" :label="t('platform.providers.form.loadFactor')" :error="msg('load_factor')" :placeholder="t('platform.providers.onboard.weightDefault')" inputmode="numeric" data-test="sh-load-factor" />
            <GxInput id="sh-concurrency" v-model="form.concurrency" :label="t('platform.providers.form.concurrency')" :error="msg('concurrency')" inputmode="numeric" required data-test="sh-concurrency" />
          </div>
          <div>
            <label for="sh-region" class="gx-form-label">{{ t('platform.providers.onboard.region') }}</label>
            <GxSelect id="sh-region" v-model="form.region" :options="regionOptions" :searchable="false" data-test="sh-region" />
          </div>
          <div>
            <label for="sh-tier" class="gx-form-label">{{ t('platform.providers.onboard.performanceTier') }}</label>
            <GxSelect id="sh-tier" v-model="form.performance_tier" :options="tierOptions" :searchable="false" data-test="sh-tier" />
          </div>
          <GxInput id="sh-ttft-p99" v-model="form.ttft_p99_threshold_ms" :label="t('platform.providers.onboard.ttftP99ThresholdMs')" :error="msg('ttft_p99_threshold_ms')" :placeholder="t('platform.providers.onboard.ttftP99Placeholder')" inputmode="numeric" data-test="sh-ttft-p99" />
          <GxInput id="sh-data-level" v-model="form.max_data_level" :label="t('platform.providers.onboard.maxDataLevel')" :error="msg('max_data_level')" :placeholder="t('platform.providers.onboard.maxDataLevelPlaceholder')" inputmode="numeric" data-test="sh-data-level" />
          <GxInput id="sh-metrics" v-model="form.metrics_url" class="sm:col-span-2" :label="t('platform.providers.onboard.metricsUrl')" :error="msg('metrics_url')" placeholder="http://10.0.0.5:8000/metrics" maxlength="500" data-test="sh-metrics" />
          <div v-if="takesFillMissingUser(form.platform, form.openai_protocol)" class="flex items-center gap-1 sm:col-span-2">
            <label class="gx-check-label">
              <GxToggle v-model="form.fill_missing_user" data-test="sh-fill-user" />
              {{ t('platform.providers.onboard.fillMissingUser') }}
            </label>
            <GxTooltip :content="t('platform.providers.onboard.fillMissingUserTooltip')">
              <template #trigger>
                <button
                  type="button"
                  :aria-label="t('platform.providers.onboard.fillMissingUserTooltip')"
                  class="inline-flex cursor-help items-center text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500"
                  data-test="sh-fill-user-tip"
                >
                  <GxIcon name="questionCircle" size="14px" />
                </button>
              </template>
            </GxTooltip>
          </div>

          <!-- Compact Reasoning Mapping summary card -->
          <div v-if="takesReasoningMapping(form.platform, form.openai_protocol)" class="space-y-2.5 rounded-lg border border-border bg-surface-2 p-3 sm:col-span-2" data-test="sh-rm-card">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="text-body font-medium text-fg">{{ t('platform.providers.onboard.reasoningMapping.title') }}</span>
                <GxTooltip :content="t('platform.providers.onboard.reasoningMapping.tooltip')" width-class="w-72">
                  <template #trigger>
                    <button
                      type="button"
                      :aria-label="t('platform.providers.onboard.reasoningMapping.tooltip')"
                      class="inline-flex cursor-help items-center text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500"
                      data-test="sh-rm-tip"
                    >
                      <GxIcon name="questionCircle" size="14px" />
                    </button>
                  </template>
                </GxTooltip>
                <GxTag :tone="mappingEntries.length > 0 ? 'brand' : 'neutral'" data-test="sh-rm-count">
                  {{ mappingEntries.length > 0 ? t('platform.providers.onboard.reasoningMapping.configuredCount', { n: mappingEntries.length }) : t('platform.providers.onboard.reasoningMapping.notConfigured') }}
                </GxTag>
              </div>
              <div class="flex items-center gap-2">
                <GxButton v-if="mappingEntries.length > 0" variant="text" size="sm" data-test="sh-rm-clear" @click="clearCurrentMapping">
                  <span class="text-danger-500">{{ t('platform.providers.onboard.reasoningMapping.clearAll') }}</span>
                </GxButton>
                <GxButton size="sm" :disabled="!canEditMapping" data-test="sh-rm-edit" @click="showMappingModal = true">
                  {{ mappingEntries.length > 0 ? t('platform.providers.onboard.reasoningMapping.edit') : t('platform.providers.onboard.reasoningMapping.configure') }}
                </GxButton>
              </div>
            </div>

            <p v-if="!canEditMapping" class="text-caption text-fg-muted" data-test="sh-rm-disabled-hint">
              {{ mappingDisabledHint }}
            </p>

            <GxAlert v-if="orphanedMappingKey" type="warning" :title="t('platform.providers.onboard.reasoningMapping.upstreamChangedTitle')" data-test="sh-rm-orphan">
              <span>{{ t('platform.providers.onboard.reasoningMapping.upstreamChangedDesc', { old: orphanedMappingKey, next: currentUpstream }) }}</span>
              <template #action>
                <div class="flex flex-wrap items-center gap-1.5">
                  <GxButton size="sm" data-test="sh-rm-migrate" @click="migrateOrphanMapping">{{ t('platform.providers.onboard.reasoningMapping.migrateRules') }}</GxButton>
                  <GxButton variant="text" size="sm" data-test="sh-rm-drop-orphan" @click="dropOrphanMapping">{{ t('platform.providers.onboard.reasoningMapping.clearOldRules') }}</GxButton>
                </div>
              </template>
            </GxAlert>

            <div v-if="mappingEntries.length > 0" class="flex flex-col gap-2" data-test="sh-rm-summary">
              <div
                v-for="entry in mappingEntries"
                :key="entry.condition"
                class="flex flex-wrap items-start gap-2 rounded border border-border bg-surface px-2.5 py-2"
              >
                <span class="shrink-0 pt-0.5 text-caption font-semibold text-fg">{{ t(`platform.providers.onboard.reasoningMapping.conditionShort.${entry.condition}`) }}</span>
                <span class="shrink-0 pt-0.5 text-caption text-tertiary">→</span>
                <span v-if="entry.rule.mode === 'strip'" class="text-caption text-warning-700">
                  {{ t('platform.providers.onboard.reasoningMapping.summaryModeStrip') }}
                </span>
                <div v-else class="flex min-w-0 flex-1 flex-col gap-1">
                  <span class="text-caption text-fg-muted">{{ t('platform.providers.onboard.reasoningMapping.summaryModeReplace') }}</span>
                  <div class="flex flex-col items-start gap-1">
                    <code
                      v-for="(p, pIdx) in entry.rule.params"
                      :key="pIdx"
                      class="max-w-full overflow-x-auto whitespace-nowrap rounded border border-border bg-surface-2 px-1.5 py-0.5 font-mono text-caption text-fg"
                    >{{ formatParamChip(p) }}</code>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      <ConnectionTest v-if="current && !storedPassthrough" :key="current.id" :autorun="created" :account-id="current.id" :models="current.provider.models.map((m) => m.code)" :needs-recovery="current.provider.needs_recovery" @changed="onChanged" />
    </form>

    <template #footer>
      <GxButton :disabled="submitting" data-test="sh-cancel" @click="requestClose">{{ created ? t('common.close') : t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="self-hosted-form" variant="primary" :loading="submitting" :disabled="submitting" data-test="sh-save">{{ current || isPassthrough ? t('common.save') : t('platform.providers.onboard.saveAndTest') }}</GxButton>
    </template>
  </GxDrawer>

  <GxConfirmDialog
    :show="confirmDiscard"
    :title="t('house.form.unsavedTitle')"
    :message="t('house.form.unsavedMessage')"
    :confirm-text="t('house.form.discard')"
    :cancel-text="t('house.form.keepEditing')"
    danger
    @confirm="discard"
    @cancel="confirmDiscard = false"
  />
  <GxConfirmDialog
    :show="confirmLive"
    :title="t('platform.providers.onboard.liveTitle')"
    :message="current ? t('platform.providers.onboard.liveMessage', { n: groupCount(current) }) : ''"
    :confirm-text="t('common.save')"
    :cancel-text="t('house.form.keepEditing')"
    @confirm="onConfirmLive"
    @cancel="confirmLive = false"
  />
  <ReasoningMappingModal
    :show="showMappingModal"
    :upstream-model="currentUpstream"
    :config="currentMappingConfig"
    @close="showMappingModal = false"
    @apply="onApplyMapping"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import { createProvider, getProvider, MODEL_TYPES, PROVIDER_REGIONS, PROVIDER_TIERS, updateProvider, type ProviderItem, type ReasoningModelConfig } from '@/api/providers'
import type { ApiError } from '@/api/types'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxTag, GxToggle, GxTooltip, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'
import type { AIStackDeployment } from '@/api/aistack'
import AIStackSource from './AIStackSource.vue'
import ConnectionTest from './ConnectionTest.vue'
import ReasoningMappingModal from './ReasoningMappingModal.vue'
import { blankSelfHosted, changesCredentials, groupCount, selfHostedCreate, selfHostedFrom, selfHostedUpdate, takesFillMissingUser, validateSelfHosted, type FormErrors, type SelfHostedForm } from './onboardForm'
import { codeOf } from './presets'
import { activeRuleEntries, formatParamChip, takesReasoningMapping } from './reasoningMapping'

/**
 * 私有化部署: one model served by one OpenAI- (Chat Completions or Responses), Anthropic- or Gemini-compatible
 * endpoint. One screen: fill, 保存并测试 (upstream's test runs against the stored account, so a create saves first
 * and the test starts at once; an edit only saves). A new account joins no group, so saving it before the test affects no traffic. The platform of a saved
 * account is fixed; an OpenAI one can still switch between its two protocols.
 */
const props = defineProps<{ show: boolean; editing: ProviderItem | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', item: ProviderItem): void }>()
const { t } = useI18n()
const toast = useToast()

const form = reactive<SelfHostedForm>(blankSelfHosted())
let initial = ''
const current = ref<ProviderItem | null>(null)
/** Created in this drawer: the footer says 关闭, the account exists already. */
const created = ref(false)
const errors = ref<FormErrors>({})
const submitting = ref(false)
const confirmDiscard = ref(false)
const confirmLive = ref(false)
const showMappingModal = ref(false)

const currentUpstream = computed(() => form.model.upstream.trim())
const currentMappingConfig = computed(() => (currentUpstream.value ? form.reasoning_mappings[currentUpstream.value] : undefined))
const mappingEntries = computed(() => activeRuleEntries(currentMappingConfig.value))
const canEditMapping = computed(() => takesReasoningMapping(form.platform, form.openai_protocol) && form.model.model_type === 'chat' && !!currentUpstream.value)
const mappingDisabledHint = computed(() => {
  if (form.model.model_type !== 'chat') return t('platform.providers.onboard.reasoningMapping.nonChatHint')
  if (!currentUpstream.value) return t('platform.providers.onboard.reasoningMapping.needUpstream')
  return ''
})
const orphanedMappingKey = computed(() => {
  const keys = Object.keys(form.reasoning_mappings).filter((k) => activeRuleEntries(form.reasoning_mappings[k]).length > 0)
  return keys.find((k) => k !== currentUpstream.value) ?? ''
})

function onApplyMapping(cfg: ReasoningModelConfig | null): void {
  const key = currentUpstream.value
  if (key) {
    if (cfg) form.reasoning_mappings[key] = cfg
    else delete form.reasoning_mappings[key]
  }
  showMappingModal.value = false
}

function clearCurrentMapping(): void {
  if (currentUpstream.value) delete form.reasoning_mappings[currentUpstream.value]
}

function migrateOrphanMapping(): void {
  const oldKey = orphanedMappingKey.value
  const nextKey = currentUpstream.value
  if (!oldKey || !nextKey) return
  form.reasoning_mappings[nextKey] = form.reasoning_mappings[oldKey]
  delete form.reasoning_mappings[oldKey]
}

function dropOrphanMapping(): void {
  const oldKey = orphanedMappingKey.value
  if (oldKey) delete form.reasoning_mappings[oldKey]
}

/** One select for platform and OpenAI protocol: chat_completions, responses, passthrough (all openai), anthropic, gemini. */
const PROTOCOLS = ['chat_completions', 'responses', 'passthrough', 'anthropic', 'gemini'] as const
const isOpenAI = (v: string): boolean => v === 'chat_completions' || v === 'responses' || v === 'passthrough'
const isPassthrough = computed(() => form.platform === 'openai' && form.openai_protocol === 'passthrough')
/** The connection test sends a chat request, which a private-protocol upstream cannot answer. */
const storedPassthrough = computed(() => current.value?.provider.openai_protocol === 'passthrough')
const protocol = computed(() => (form.platform === 'openai' ? form.openai_protocol || 'chat_completions' : form.platform))
const protocolOptions = computed(() =>
  PROTOCOLS.map((p) => ({ value: p, label: t(`platform.providers.onboard.protocolName.${p}`), disabled: !!current.value && current.value.platform === 'openai' && !isOpenAI(p) }))
)
const typeOptions = computed(() => MODEL_TYPES.map((m) => ({ value: m, label: t(`catalogAdmin.modelType.${m}`) })))
const regionOptions = computed(() => PROVIDER_REGIONS.map((r) => ({ value: r, label: t(`platform.providers.region.${r}`) })))
const tierOptions = computed(() => PROVIDER_TIERS.map((v) => ({ value: v, label: t(`platform.providers.tier.${v}`) })))

/** Fields a server refusal can be shown on; any other refusal is a toast. */
const SHOWN = [
  'name',
  'models.0.upstream',
  'models.0.code',
  'base_url',
  'api_key',
  'models.0.context_window',
  'priority',
  'load_factor',
  'concurrency',
  'region',
  'performance_tier',
  'ttft_p99_threshold_ms',
  'max_data_level',
  'metrics_url',
  'reasoning_mappings'
]

const snapshot = (): string => JSON.stringify(form)

function reset(next: SelfHostedForm): void {
  Object.assign(form, next)
  initial = snapshot()
  errors.value = {}
  confirmDiscard.value = false
}

watch(
  () => [props.show, props.editing?.id] as const,
  ([open]) => {
    if (!open) return
    current.value = props.editing
    created.value = false
    reset(props.editing ? selfHostedFrom(props.editing) : blankSelfHosted())
  },
  { immediate: true }
)

// The errors go away as soon as the form changes (sync: a change and a save in the same tick keep the save's errors).
watch(
  () => snapshot(),
  () => {
    if (Object.keys(errors.value).length) errors.value = {}
  },
  { flush: 'sync' }
)

function onProtocol(v: unknown): void {
  const p = String(v ?? '')
  if (!p) return
  if (isOpenAI(p)) {
    form.platform = 'openai'
    form.openai_protocol = p as SelfHostedForm['openai_protocol']
  } else if (!current.value) {
    form.platform = p
    form.openai_protocol = ''
  }
}

/** A GPUStack deployment fills the model and the name (while empty); its gateway speaks Chat Completions. */
function onAIStack(d: AIStackDeployment | null): void {
  if (!d) {
    form.aistack = null
    return
  }
  form.aistack = { connection_id: d.connection_id, model_id: d.model_id }
  form.platform = 'openai'
  form.openai_protocol = 'chat_completions'
  if (!form.name.trim()) form.name = d.name
  form.model.codeTouched = false
  onUpstream(d.call_name)
}

function onUpstream(v: string): void {
  form.model.upstream = v
  if (!form.model.codeTouched) form.model.code = codeOf(v)
}

function onCode(v: string): void {
  form.model.code = v
  form.model.codeTouched = true
}

const msg = (field: string): string | undefined => {
  const key = errors.value[field]
  return key ? t(`platform.providers.onboard.error.${key}`) : undefined
}

function onChanged(item: ProviderItem): void {
  current.value = item
  emit('saved', item)
}

async function submit(): Promise<void> {
  if (submitting.value) return
  const e = validateSelfHosted(form, !!current.value)
  if (Object.keys(e).length) {
    errors.value = e
    return
  }
  // An account in groups serves traffic now: a new key, address or protocol is used as soon as it is saved.
  if (current.value && groupCount(current.value) > 0 && changesCredentials(form, current.value)) {
    confirmLive.value = true
    return
  }
  await save()
}

async function onConfirmLive(): Promise<void> {
  confirmLive.value = false
  await save()
}

/** Someone saved the account since it was loaded: the drawer shows what is stored now. */
async function reload(id: number): Promise<void> {
  try {
    const item = await getProvider(id)
    current.value = item
    reset(selfHostedFrom(item))
    emit('saved', item)
  } catch {
    /* the toast already says what happened */
  }
}

async function save(): Promise<void> {
  submitting.value = true
  try {
    if (current.value) {
      const item = await updateProvider(current.value.id, selfHostedUpdate(form, current.value))
      toast.success(t('platform.providers.toast.saved'))
      emit('saved', item)
      if (created.value) {
        current.value = item
        reset(selfHostedFrom(item))
      } else emit('close')
    } else {
      const item = await createProvider(selfHostedCreate(form))
      toast.success(t('platform.providers.onboard.createdTest'))
      current.value = item
      created.value = true
      reset(selfHostedFrom(item))
      emit('saved', item)
    }
  } catch (err) {
    const field = ((err as ApiError).data as { field?: string } | undefined)?.field ?? ''
    if (errorKey(err) === 'GATEX_PROVIDER_INVALID' && SHOWN.includes(field)) errors.value = { [field]: 'server' }
    else {
      toast.error(errorMessage(err))
      if (errorKey(err) === 'GATEX_PROVIDER_CHANGED' && current.value) await reload(current.value.id)
    }
  } finally {
    submitting.value = false
  }
}

function requestClose(): void {
  if (submitting.value) return
  if (snapshot() !== initial) confirmDiscard.value = true
  else emit('close')
}

function discard(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
