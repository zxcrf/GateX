<template>
  <GxDrawer :show="show" :title="title" :width="920" :close-on-click-outside="false" @close="requestClose">
    <div class="space-y-5">
      <ol v-if="!current" class="flex flex-wrap items-center gap-2 text-body" data-test="vd-steps">
        <li v-for="s in STEPS" :key="s" class="flex items-center gap-2" :aria-current="s === step ? 'step' : undefined">
          <span :class="['flex h-6 w-6 items-center justify-center rounded-full text-caption tabular-nums', s === step ? 'bg-brand-600 text-white' : s < step ? 'bg-brand-50 text-brand-600' : 'bg-surface-2 text-fg-muted']">{{ s }}</span>
          <span :class="s === step ? 'font-medium text-fg' : 'text-fg-muted'">{{ t(`platform.providers.onboard.step.${s}`) }}</span>
          <span v-if="s < STEPS.length" class="mx-1 h-px w-8 bg-border" aria-hidden="true"></span>
        </li>
      </ol>

      <div v-if="drafts.length" class="rounded border border-border px-3 py-2" data-test="vd-drafts">
        <p class="mb-1 text-body font-medium text-fg">{{ t('platform.providers.onboard.draftsTitle') }}</p>
        <ul class="space-y-0.5 text-body">
          <li v-for="d in drafts" :key="d.code" :data-code="d.code" :class="d.model_id ? 'text-fg' : 'text-danger-500'">
            <span class="font-mono">{{ d.code }}</span>
            {{ d.model_id ? t('platform.providers.onboard.draftMade') : t('platform.providers.onboard.draftFailed', { error: errorMessage({ reason: d.reason, message: d.message ?? '' }) }) }}
          </li>
        </ul>
      </div>

      <form id="vendor-form" class="space-y-5" novalidate autocomplete="off" @submit.prevent="next">
        <section v-show="current || step === 1" class="space-y-6" data-test="vd-step-1">
          <div class="space-y-4">
            <h4 class="gx-section-title">{{ t('platform.providers.onboard.sectionVendorAuth') }}</h4>
            <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <div>
                <label for="vd-preset" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('platform.providers.onboard.preset') }}</label>
                <GxSelect id="vd-preset" :model-value="form.preset || null" :options="presetOptions" :error="!!msg('preset')" searchable data-test="vd-preset" @update:model-value="(v) => onPreset(String(v ?? ''))" />
                <p v-if="msg('preset')" class="gx-form-error">{{ msg('preset') }}</p>
              </div>
              <GxInput id="vd-name" :model-value="form.name" :label="t('platform.providers.form.name')" :error="msg('name')" required maxlength="100" data-test="vd-name" @update:model-value="onName" />
              <GxInput id="vd-base-url" v-model="form.base_url" class="sm:col-span-2" :label="t('platform.providers.onboard.baseUrl')" :error="msg('base_url')" required maxlength="500" data-test="vd-base-url" />
              <GxInput
                id="vd-api-key"
                v-model="form.api_key"
                class="sm:col-span-2"
                type="password"
                autocomplete="new-password"
                :label="t('platform.providers.form.apiKey')"
                :placeholder="current ? t('platform.providers.form.apiKeyKeep') : undefined"
                :error="msg('api_key')"
                :required="!current"
                maxlength="2000"
                data-test="vd-api-key"
              />
              <div v-if="form.preset && platform === 'openai'">
                <label for="vd-protocol" class="gx-form-label">{{ t('platform.providers.onboard.protocol') }}</label>
                <GxSelect id="vd-protocol" v-model="form.openai_protocol" :options="protocolOptions" :searchable="false" data-test="vd-protocol" />
              </div>
              <div v-if="form.preset && takesFillMissingUser(platform, form.openai_protocol)" class="flex items-center gap-1 sm:col-span-2">
                <label class="gx-check-label">
                  <GxToggle v-model="form.fill_missing_user" data-test="vd-fill-user" />
                  {{ t('platform.providers.onboard.fillMissingUser') }}
                </label>
                <GxTooltip :content="t('platform.providers.onboard.fillMissingUserTooltip')">
                  <template #trigger>
                    <button
                      type="button"
                      :aria-label="t('platform.providers.onboard.fillMissingUserTooltip')"
                      class="inline-flex cursor-help items-center text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500"
                      data-test="vd-fill-user-tip"
                    >
                      <GxIcon name="questionCircle" size="14px" />
                    </button>
                  </template>
                </GxTooltip>
              </div>
            </div>
          </div>

          <div class="space-y-4 border-t border-border pt-4">
            <h4 class="gx-section-title">{{ t('platform.providers.onboard.sectionVendorRouting') }}</h4>
            <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
              <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:col-span-2 sm:grid-cols-3">
                <GxInput id="vd-priority" v-model="form.priority" :label="t('platform.providers.form.priority')" :error="msg('priority')" inputmode="numeric" required data-test="vd-priority" />
                <GxInput id="vd-load-factor" v-model="form.load_factor" :label="t('platform.providers.form.loadFactor')" :error="msg('load_factor')" :placeholder="t('platform.providers.onboard.weightDefault')" inputmode="numeric" data-test="vd-load-factor" />
                <GxInput id="vd-concurrency" v-model="form.concurrency" :label="t('platform.providers.form.concurrency')" :error="msg('concurrency')" inputmode="numeric" required data-test="vd-concurrency" />
              </div>
              <div>
                <label for="vd-region" class="gx-form-label">{{ t('platform.providers.onboard.region') }}</label>
                <GxSelect id="vd-region" v-model="form.region" :options="regionOptions" :searchable="false" data-test="vd-region" />
              </div>
              <div>
                <label for="vd-tier" class="gx-form-label">{{ t('platform.providers.onboard.performanceTier') }}</label>
                <GxSelect id="vd-tier" v-model="form.performance_tier" :options="tierOptions" :searchable="false" data-test="vd-tier" />
              </div>
              <GxInput id="vd-ttft-p99" v-model="form.ttft_p99_threshold_ms" :label="t('platform.providers.onboard.ttftP99ThresholdMs')" :error="msg('ttft_p99_threshold_ms')" :placeholder="t('platform.providers.onboard.ttftP99Placeholder')" inputmode="numeric" data-test="vd-ttft-p99" />
              <GxInput id="vd-data-level" v-model="form.max_data_level" :label="t('platform.providers.onboard.maxDataLevel')" :error="msg('max_data_level')" :placeholder="t('platform.providers.onboard.maxDataLevelPlaceholder')" inputmode="numeric" data-test="vd-data-level" />
            </div>
          </div>
        </section>

        <section v-show="current || step === 2" :class="['space-y-3', current && 'border-t border-border pt-4']" data-test="vd-step-2">
          <h4 v-if="current" class="gx-section-title">{{ t('platform.providers.onboard.models') }}</h4>
          <div class="gx-table-frame overflow-x-auto bg-surface">
            <table class="gx-table">
              <thead class="text-left">
                <tr>
                  <th class="w-10"><span class="sr-only">{{ t('platform.providers.onboard.pick') }}</span></th>
                  <th>{{ t('platform.providers.onboard.upstream') }}</th>
                  <th>{{ t('platform.providers.onboard.code') }}</th>
                  <th class="w-[130px]">{{ t('catalogAdmin.form.modelType') }}</th>
                  <th class="w-[130px]">{{ t('catalogAdmin.form.contextWindow') }}</th>
                  <th v-if="showReasoningCol" class="w-[116px]" data-test="vd-rm-col">
                    <span class="inline-flex items-center gap-1">
                      {{ t('platform.providers.onboard.reasoningMapping.col') }}
                      <GxTooltip :content="t('platform.providers.onboard.reasoningMapping.tooltip')" width-class="w-72">
                        <template #trigger>
                          <button
                            type="button"
                            :aria-label="t('platform.providers.onboard.reasoningMapping.tooltip')"
                            class="inline-flex cursor-help items-center text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500"
                            data-test="vd-rm-tip"
                          >
                            <GxIcon name="questionCircle" size="14px" />
                          </button>
                        </template>
                      </GxTooltip>
                    </span>
                  </th>
                  <th class="w-10"><span class="sr-only">{{ t('team.col.actions') }}</span></th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(m, i) in form.models" :key="i" :data-row="i" :data-locked="m.locked || undefined" :class="!m.on && 'opacity-60'">
                  <td class="align-top">
                    <input v-if="!m.manual" v-model="m.on" type="checkbox" class="gx-checkbox mt-2 accent-brand-600" :disabled="m.locked" :aria-label="t('platform.providers.onboard.pickOf', { name: m.upstream })" data-test="vd-pick" />
                  </td>
                  <td class="align-top">
                    <GxInput :model-value="m.upstream" :aria-label="t('platform.providers.onboard.upstream')" :error="msg(`models.${i}.upstream`)" :disabled="!m.on || m.locked" maxlength="200" data-test="vd-upstream" @update:model-value="(v) => onUpstream(m, v)" />
                  </td>
                  <td class="align-top">
                    <GxInput :model-value="m.code" :aria-label="t('platform.providers.onboard.code')" :error="msg(`models.${i}.code`)" :disabled="!m.on || m.locked" maxlength="128" data-test="vd-code" @update:model-value="(v) => onCode(m, v)" />
                  </td>
                  <td class="align-top">
                    <GxSelect v-model="m.model_type" :options="typeOptions" :searchable="false" :disabled="!m.on" :aria-label="t('catalogAdmin.form.modelType')" />
                  </td>
                  <td class="align-top">
                    <GxInput v-model="m.context_window" :aria-label="t('catalogAdmin.form.contextWindow')" :error="msg(`models.${i}.context_window`)" :disabled="!m.on" inputmode="numeric" data-test="vd-context" />
                  </td>
                  <td v-if="showReasoningCol" class="align-top">
                    <GxButton
                      v-if="m.on && m.model_type === 'chat' && m.upstream.trim()"
                      size="sm"
                      :variant="rowMappingCount(m) > 0 ? 'default' : 'text'"
                      :data-test="`vd-rm-btn-${i}`"
                      @click="openMappingModal(m)"
                    >
                      <span :class="rowMappingCount(m) > 0 ? 'font-medium text-brand-600' : 'text-fg-muted'">
                        {{ rowMappingCount(m) > 0 ? t('platform.providers.onboard.reasoningMapping.shortCount', { n: rowMappingCount(m) }) : t('platform.providers.onboard.reasoningMapping.notConfigured') }}
                      </span>
                    </GxButton>
                    <span
                      v-else
                      class="mt-2 inline-block px-2 text-caption text-tertiary"
                      :title="m.model_type !== 'chat' ? t('platform.providers.onboard.reasoningMapping.nonChatHint') : t('platform.providers.onboard.reasoningMapping.needUpstream')"
                    >—</span>
                  </td>
                  <td class="align-top">
                    <span v-if="m.locked" class="mt-2 inline-flex px-1 text-fg-muted" role="img" :title="t('platform.providers.onboard.locked')" :aria-label="t('platform.providers.onboard.locked')" data-test="vd-locked"><GxIcon name="lock" size="14px" /></span>
                    <button v-else-if="m.manual" type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only mt-1 text-tertiary hover:text-fg" :aria-label="t('platform.providers.form.remove', { name: m.upstream || m.code })" data-test="vd-remove" @click="form.models.splice(i, 1)">×</button>
                  </td>
                </tr>
                <tr v-if="form.models.length === 0">
                  <td :colspan="showReasoningCol ? 7 : 6" class="py-3" data-test="vd-no-models">{{ t('platform.providers.onboard.noModels') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p v-if="msg('models')" class="gx-form-error" data-test="vd-models-error">{{ msg('models') }}</p>
          <div class="flex flex-wrap gap-2">
            <GxButton size="sm" data-test="vd-add-model" @click="form.models.push(blankModel())">
              <template #icon><GxIcon name="plus" /></template>
              {{ t('platform.providers.onboard.addModel') }}
            </GxButton>
            <DiscoverModels size="sm" :body="discoverBody" :existing="pickedUpstreams" @pick="onDiscovered" />
          </div>
          <label v-if="!current" class="gx-check-label">
            <GxToggle v-model="form.create_drafts" data-test="vd-drafts-toggle" />
            {{ t('platform.providers.onboard.createDrafts') }}
          </label>
        </section>
      </form>

      <ConnectionTest v-if="current" :key="current.id" :autorun="created" :account-id="current.id" :models="current.provider.models.map((m) => m.code)" :needs-recovery="current.provider.needs_recovery" @changed="onChanged" />
    </div>

    <template #footer>
      <GxButton :disabled="submitting" data-test="vd-cancel" @click="requestClose">{{ created ? t('common.close') : t('common.cancel') }}</GxButton>
      <GxButton v-if="!current && step > 1" :disabled="submitting" data-test="vd-back" @click="step = 1">{{ t('platform.providers.onboard.back') }}</GxButton>
      <GxButton type="submit" form="vendor-form" variant="primary" :loading="submitting" :disabled="submitting" data-test="vd-next">
        {{ current ? t('common.save') : step < 2 ? t('platform.providers.onboard.next') : t('platform.providers.onboard.saveAndTest') }}
      </GxButton>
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
    :show="!!mappingTargetUpstream"
    :upstream-model="mappingTargetUpstream"
    :config="mappingTargetUpstream ? form.reasoning_mappings[mappingTargetUpstream] : undefined"
    @close="mappingTargetUpstream = ''"
    @apply="onApplyMapping"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import { createProvider, getProvider, MODEL_TYPES, OPENAI_PROTOCOLS, PROVIDER_REGIONS, PROVIDER_TIERS, updateProvider, type DiscoverModelsBody, type ProviderDraft, type ProviderItem, type ReasoningModelConfig } from '@/api/providers'
import type { ApiError } from '@/api/types'
import { GxButton, GxConfirmDialog, GxDrawer, GxInput, GxSelect, GxToggle, GxTooltip, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'
import ConnectionTest from './ConnectionTest.vue'
import DiscoverModels from './DiscoverModels.vue'
import ReasoningMappingModal from './ReasoningMappingModal.vue'
import { activeRuleCount, takesReasoningMapping } from './reasoningMapping'
import {
  applyPreset,
  blankModel,
  blankVendor,
  changesCredentials,
  groupCount,
  stepOf,
  switchPreset,
  takesFillMissingUser,
  validateVendor,
  validateVendorStep,
  vendorCreate,
  vendorField,
  vendorFrom,
  vendorTarget,
  vendorUpdate,
  type FormErrors,
  type ModelRow,
  type VendorForm
} from './onboardForm'
import { codeOf, presetOf, VENDOR_PRESETS } from './presets'

/**
 * 接供应商: one vendor credential serving many models (one model_mapping entry each). A create walks two steps
 * (where to connect and how to schedule; which models, then save and test) and may make one catalog draft per
 * model; an edit shows everything at once. Upstream tests a stored account only, so the second step saves first
 * and the test of the new account starts at once. The platform of a saved account cannot change: an edit offers the presets of that platform only. A model
 * published from the account is locked: its code and upstream model stay, and it cannot be removed.
 */
const props = defineProps<{ show: boolean; editing: ProviderItem | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', item: ProviderItem): void }>()
const { t } = useI18n()
const toast = useToast()

type Step = 1 | 2
const STEPS: Step[] = [1, 2]

const form = reactive<VendorForm>(blankVendor())
let initial = ''
const step = ref<Step>(1)
const current = ref<ProviderItem | null>(null)
const created = ref(false)
const drafts = ref<ProviderDraft[]>([])
const errors = ref<FormErrors>({})
const submitting = ref(false)
const confirmDiscard = ref(false)
const confirmLive = ref(false)
const mappingTargetUpstream = ref('')
let nameTouched = false

const showReasoningCol = computed(() => takesReasoningMapping(platform.value, form.openai_protocol))

function rowMappingCount(m: ModelRow): number {
  const key = m.upstream.trim()
  return key ? activeRuleCount(form.reasoning_mappings[key]) : 0
}

function openMappingModal(m: ModelRow): void {
  const key = m.upstream.trim()
  if (!key) return
  mappingTargetUpstream.value = key
}

function onApplyMapping(cfg: ReasoningModelConfig | null): void {
  const key = mappingTargetUpstream.value
  if (key) {
    if (cfg) form.reasoning_mappings[key] = cfg
    else delete form.reasoning_mappings[key]
  }
  mappingTargetUpstream.value = ''
}

const title = computed(() => (current.value ? t('platform.providers.form.editTitle', { name: current.value.name }) : t('platform.providers.onboard.vendorTitle')))
const platform = computed(() => vendorTarget(form, current.value).platform)
const presetOptions = computed(() => {
  const list = current.value ? VENDOR_PRESETS.filter((p) => p.platform === current.value!.platform) : VENDOR_PRESETS
  const opts = list.map((p) => ({ value: p.id, label: p.label }))
  if (form.preset && !presetOf(form.preset)) opts.unshift({ value: form.preset, label: current.value?.provider.vendor_name || form.preset })
  return opts
})
const typeOptions = computed(() => MODEL_TYPES.map((m) => ({ value: m, label: t(`catalogAdmin.modelType.${m}`) })))
const protocolOptions = computed(() => OPENAI_PROTOCOLS.map((p) => ({ value: p, label: t(`platform.providers.onboard.protocolName.${p}`) })))
const regionOptions = computed(() => PROVIDER_REGIONS.map((r) => ({ value: r, label: t(`platform.providers.region.${r}`) })))
const tierOptions = computed(() => PROVIDER_TIERS.map((v) => ({ value: v, label: t(`platform.providers.tier.${v}`) })))

/** 从上游获取: a saved account is read as stored; a new one from the connection typed so far. */
const discoverBody = computed<DiscoverModelsBody | null>(() => {
  if (current.value) return { account_id: current.value.id }
  const base = form.base_url.trim()
  const key = form.api_key.trim()
  if (!form.preset || !base || !key) return null
  return { platform: platform.value, base_url: base, api_key: key, ...(platform.value === 'openai' && form.openai_protocol ? { openai_protocol: form.openai_protocol } : {}) }
})
const pickedUpstreams = computed(() => form.models.filter((m) => m.on).map((m) => m.upstream))

/** The upstream's ids become rows: a row left off is switched on again, an untouched blank row makes room, the preset's type and window are kept. */
function onDiscovered(ids: string[]): void {
  const known = presetOf(form.preset)?.models ?? []
  form.models = form.models.filter((m) => m.upstream.trim() || m.code.trim() || m.codeTouched || !m.manual)
  for (const id of ids) {
    const off = form.models.find((m) => !m.on && m.upstream.trim() === id)
    if (off) {
      off.on = true
      continue
    }
    if (form.models.some((m) => m.on && m.upstream.trim() === id)) continue
    const p = known.find((k) => k.upstream === id)
    form.models.push({ ...blankModel(), upstream: id, code: codeOf(id), model_type: p?.model_type ?? 'chat', context_window: p?.context_window ? String(p.context_window) : '' })
  }
}

/** Server fields with no place on the form: their refusal is a toast. */
const NOT_SHOWN = ['kind', 'platform', 'vendor_name', 'account_mode', 'openai_protocol', 'version']

const snapshot = (): string => JSON.stringify(form)

function reset(next: VendorForm): void {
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
    drafts.value = []
    step.value = 1
    nameTouched = !!props.editing
    reset(props.editing ? vendorFrom(props.editing) : blankVendor())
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

function onPreset(id: string): void {
  if (!id || id === form.preset) return
  if (current.value) switchPreset(form, id)
  else applyPreset(form, id, nameTouched)
}

function onName(v: string): void {
  form.name = v
  nameTouched = true
}

function onUpstream(m: ModelRow, v: string): void {
  const prev = m.upstream.trim()
  const next = v.trim()
  if (prev && next && prev !== next && form.reasoning_mappings[prev] && !form.reasoning_mappings[next]) {
    const usedElsewhere = form.models.some((row) => row !== m && row.upstream.trim() === prev)
    if (!usedElsewhere) {
      form.reasoning_mappings[next] = form.reasoning_mappings[prev]
      delete form.reasoning_mappings[prev]
    }
  }
  m.upstream = v
  if (!m.codeTouched) m.code = codeOf(v)
}

function onCode(m: ModelRow, v: string): void {
  m.code = v
  m.codeTouched = true
}

const msg = (field: string): string | undefined => {
  const key = errors.value[field]
  return key ? t(`platform.providers.onboard.error.${key}`) : undefined
}

function onChanged(item: ProviderItem): void {
  current.value = item
  emit('saved', item)
}

/** Enter or 下一步: step 1 is checked, then step 2 opens; step 2 saves (and tests). */
async function next(): Promise<void> {
  if (submitting.value) return
  if (!current.value && step.value === 1) {
    const e = validateVendorStep(form, 1, false, platform.value)
    if (Object.keys(e).length) {
      errors.value = e
      return
    }
    step.value = 2
    return
  }
  const e = validateVendor(form, !!current.value, platform.value)
  if (Object.keys(e).length) {
    errors.value = e
    if (!current.value) step.value = stepOf(Object.keys(e)[0])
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
    nameTouched = true
    reset(vendorFrom(item))
    emit('saved', item)
  } catch {
    /* the toast already says what happened */
  }
}

async function save(): Promise<void> {
  submitting.value = true
  try {
    if (current.value) {
      const item = await updateProvider(current.value.id, vendorUpdate(form, current.value))
      toast.success(t('platform.providers.toast.saved'))
      emit('saved', item)
      if (created.value) {
        current.value = item
        nameTouched = true
        reset(vendorFrom(item))
      } else emit('close')
    } else {
      const res = await createProvider(vendorCreate(form))
      const { drafts: made, ...item } = res
      drafts.value = made ?? []
      toast.success(t('platform.providers.onboard.createdTest'))
      current.value = item
      created.value = true
      nameTouched = true
      reset(vendorFrom(item))
      emit('saved', item)
    }
  } catch (err) {
    const raw = ((err as ApiError).data as { field?: string } | undefined)?.field ?? ''
    if (errorKey(err) === 'GATEX_PROVIDER_INVALID' && raw && !NOT_SHOWN.includes(raw)) {
      const field = vendorField(form, raw)
      errors.value = { [field]: 'server' }
      if (!current.value) step.value = stepOf(field === 'vendor' ? 'preset' : field)
      if (field === 'vendor') errors.value = { preset: 'server' }
    } else {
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
