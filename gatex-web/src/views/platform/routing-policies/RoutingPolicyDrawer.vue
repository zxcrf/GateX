<template>
  <GxDrawer
    :show="show"
    :title="editing ? t('routingPolicies.form.editTitle', { name: editing.name }) : t('routingPolicies.form.createTitle')"
    :width="720"
    :close-on-click-outside="false"
    @close="requestClose"
  >
    <form id="routing-policy-form" class="space-y-4" novalidate autocomplete="off" @submit.prevent="submit">
      <DrawerSection :title="t('routingPolicies.form.basicSection')">
        <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
          <GxInput
            id="rp-name"
            v-model="form.name"
            :label="t('routingPolicies.form.name')"
            :placeholder="t('routingPolicies.form.namePlaceholder')"
            :error="msg('name')"
            required
            maxlength="100"
            data-test="rp-name"
          />
          <GxInput
            id="rp-code"
            v-model="form.code"
            :label="t('routingPolicies.form.code')"
            :placeholder="t('routingPolicies.form.codePlaceholder')"
            :hint="t('routingPolicies.form.codeHint')"
            :error="msg('code')"
            :disabled="!!editing?.is_builtin"
            required
            maxlength="64"
            data-test="rp-code"
          />
          <div class="sm:col-span-2">
            <GxTextArea
              id="rp-desc"
              v-model="form.description"
              :label="t('routingPolicies.form.description')"
              :placeholder="t('routingPolicies.form.descriptionPlaceholder')"
              :error="msg('description')"
              rows="2"
              data-test="rp-desc"
            />
          </div>
        </div>
        <label v-if="!editing" class="gx-check-label mt-4">
          <GxToggle v-model="form.is_default" data-test="rp-is-default" />
          <span>{{ t('routingPolicies.form.isDefault') }}</span>
        </label>
      </DrawerSection>

      <DrawerSection
        :title="t('routingPolicies.form.sensitiveSection')"
        :help="t('routingPolicies.form.sensitiveSectionHelp')"
        :collapsed="!form.sensitive_hard_filter_enabled"
        data-test="rp-sensitive-section"
      >
        <template #extra>
          <GxToggle
            v-model="form.sensitive_hard_filter_enabled"
            :aria-label="t('routingPolicies.form.sensitiveHardFilter')"
            data-test="rp-sensitive-hard"
          />
        </template>
        <div class="rounded-md border border-border bg-surface-2 px-3 py-2.5 text-caption leading-5 text-fg-muted" data-test="rp-sensitive-desc">
          {{ t('routingPolicies.form.sensitiveHardDesc') }}
        </div>
      </DrawerSection>

      <DrawerSection
        :title="t('routingPolicies.form.filterSection')"
        :help="t('routingPolicies.form.filterSectionHelp')"
        data-test="rp-filter-section"
      >
        <template #extra>
          <GxTag :tone="filterEnabledCount > 0 ? 'brand' : 'neutral'" data-test="rp-filter-count">
            {{ t('routingPolicies.form.enabledCount', { n: filterEnabledCount }) }}
          </GxTag>
        </template>
        <div class="divide-y divide-border overflow-hidden rounded-lg border border-border bg-surface">
          <div :class="['px-3.5 py-3 transition-colors', form.vip_fast_tier_enabled && 'bg-surface-2']">
            <div class="flex flex-wrap items-start justify-between gap-3">
              <div class="flex min-w-0 flex-1 items-start gap-2.5">
                <div class="pt-0.5">
                  <GxToggle
                    v-model="form.vip_fast_tier_enabled"
                    :aria-label="t('routingPolicies.form.vipFastTier')"
                    data-test="rp-vip-fast"
                  />
                </div>
                <div class="min-w-0 flex-1">
                  <div class="inline-flex items-center gap-1.5 text-body font-semibold text-fg">
                    <span>{{ t('routingPolicies.form.vipFastTitle') }}</span>
                    <GxTooltip :content="t('routingPolicies.form.vipFastHelp')">
                      <template #trigger>
                        <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                      </template>
                    </GxTooltip>
                  </div>
                  <p class="mt-0.5 mb-0 text-caption leading-5 text-fg-muted">
                    {{ t('routingPolicies.form.vipFastDesc') }}
                  </p>
                  <p
                    v-if="form.vip_fast_tier_enabled"
                    :class="[
                      'mt-0.5 mb-0 text-caption leading-5',
                      form.vip_fast_tier_action === 'hard_filter' ? 'text-warning-600' : 'text-info-600'
                    ]"
                    data-test="rp-vip-effect"
                  >
                    {{
                      form.vip_fast_tier_action === 'hard_filter'
                        ? t('routingPolicies.form.vipHardEffect')
                        : t('routingPolicies.form.vipPreferEffect')
                    }}
                  </p>
                </div>
              </div>
              <div class="shrink-0 pt-0.5">
                <Segmented
                  v-if="form.vip_fast_tier_enabled"
                  v-model="form.vip_fast_tier_action"
                  :options="vipActionOptions"
                  :label="t('routingPolicies.form.vipActionLabel')"
                  data-test="rp-vip-action"
                />
                <span v-else class="text-caption text-fg-muted" data-test="rp-vip-inactive">
                  {{ t('routingPolicies.form.notEnabled') }}
                </span>
              </div>
            </div>
          </div>
        </div>
      </DrawerSection>

      <DrawerSection
        :title="t('routingPolicies.form.modeSection')"
        :help="t('routingPolicies.form.modeSectionHelp')"
        data-test="rp-mode-section"
      >
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <button
            v-for="mode in SELECTION_MODES"
            :key="mode"
            type="button"
            :aria-pressed="form.selection_mode === mode"
            :data-test="`rp-mode-${mode}`"
            :class="[
              'flex flex-col items-start gap-1 rounded-lg border p-3 text-left transition',
              form.selection_mode === mode ? 'border-brand-600 bg-surface-2 ring-1 ring-brand-600' : 'border-border bg-surface hover:border-ink-300'
            ]"
            @click="form.selection_mode = mode"
          >
            <div class="flex w-full items-center justify-between gap-2">
              <span class="font-medium text-fg">{{ t(`routingPolicies.mode.${mode}.title`) }}</span>
              <GxTag :tone="form.selection_mode === mode ? 'brand' : 'neutral'">{{ t(`routingPolicies.mode.${mode}.short`) }}</GxTag>
            </div>
            <p class="text-caption text-fg-muted">{{ t(`routingPolicies.mode.${mode}.desc`) }}</p>
          </button>
        </div>

        <div v-if="form.selection_mode !== 'default'" class="mt-4 space-y-3 border-t border-border pt-3">
          <button
            type="button"
            class="flex w-full items-center justify-between rounded-lg border border-border bg-surface-2 px-3 py-2 text-left transition hover:border-ink-300"
            :aria-expanded="showParams"
            data-test="rp-params-toggle"
            @click="showParams = !showParams"
          >
            <div class="min-w-0 pr-3">
              <span class="block text-body font-medium text-fg">{{ t('routingPolicies.form.paramsSection') }}</span>
              <span class="block text-caption text-fg-muted">{{ t('routingPolicies.form.paramsHint') }}</span>
            </div>
            <GxIcon :name="showParams ? 'chevronDown' : 'chevronRight'" class="h-4 w-4 shrink-0 text-fg-muted" />
          </button>

          <div v-if="showParams" class="pt-1" data-test="rp-params-panel">
            <div v-if="form.selection_mode === 'ttft' || form.selection_mode === 'tpot'" class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
              <GxInput
                id="rp-tie-epsilon"
                v-model="form.tie_epsilon_ratio"
                :label="t('routingPolicies.form.tieEpsilonRatio')"
                :hint="t('routingPolicies.form.tieEpsilonHint')"
                :error="msg('strategy_params.tie_epsilon_ratio')"
                inputmode="decimal"
                data-test="rp-tie-epsilon"
              />
              <GxInput
                id="rp-stale-probe"
                v-model="form.stale_probe_sec"
                :label="t('routingPolicies.form.staleProbeSec')"
                :hint="t('routingPolicies.form.staleProbeHint')"
                :error="msg('strategy_params.stale_probe_sec')"
                inputmode="numeric"
                data-test="rp-stale-probe"
              />
            </div>
            <div v-else-if="form.selection_mode === 'weight'" class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
              <GxInput
                id="rp-weight-tol"
                v-model="form.weight_affinity_tolerance"
                :label="t('routingPolicies.form.weightAffinityTolerance')"
                :hint="t('routingPolicies.form.weightAffinityHint')"
                :error="msg('strategy_params.weight_affinity_tolerance')"
                inputmode="numeric"
                data-test="rp-weight-tol"
              />
            </div>
          </div>
        </div>
      </DrawerSection>

      <DrawerSection
        :title="t('routingPolicies.form.fallbackSection')"
        :help="t('routingPolicies.form.fallbackSectionHelp')"
        :body-hidden="!showFallback && !showIsolationNote"
        data-test="rp-fallback-section"
      >
        <template #extra>
          <GxTag :tone="fallbackEnabledCount > 0 ? 'warning' : 'neutral'" data-test="rp-fallback-count">
            {{ t('routingPolicies.form.enabledCount', { n: fallbackEnabledCount }) }}
          </GxTag>
          <GxButton size="sm" variant="link" data-test="rp-fallback-toggle" @click="showFallback = !showFallback">
            {{ showFallback ? t('routingPolicies.form.collapseSettings') : t('routingPolicies.form.expandSettings') }}
          </GxButton>
        </template>

        <div class="space-y-3">
          <GxAlert v-if="showIsolationNote" type="info" data-test="rp-isolation-note">
            {{ t('routingPolicies.form.isolationNote') }}
          </GxAlert>

          <div v-if="showFallback" class="grid grid-cols-1 gap-3 sm:grid-cols-2" data-test="rp-fallback-panel">
            <div class="rounded-lg border border-border bg-surface-2 p-3">
              <div class="flex items-start justify-between gap-3">
                <div class="min-w-0">
                  <div class="inline-flex items-center gap-1.5 text-body font-semibold text-fg">
                    <span>{{ t('routingPolicies.form.modelFallbackTitle') }}</span>
                    <GxTooltip :content="t('routingPolicies.form.modelFallbackHelp')">
                      <template #trigger>
                        <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                      </template>
                    </GxTooltip>
                  </div>
                  <p class="mt-1 mb-0 text-caption leading-5 text-fg-muted">
                    {{ t('routingPolicies.form.modelFallbackDesc') }}
                  </p>
                </div>
                <GxToggle
                  v-model="form.model_fallback_enabled"
                  :aria-label="t('routingPolicies.form.modelFallbackTitle')"
                  data-test="rp-model-fallback"
                />
              </div>
            </div>

            <div class="rounded-lg border border-border bg-surface-2 p-3">
              <div class="flex items-start justify-between gap-3">
                <div class="min-w-0">
                  <div class="inline-flex items-center gap-1.5 text-body font-semibold text-fg">
                    <span>{{ t('routingPolicies.form.ttftP99Title') }}</span>
                    <GxTooltip :content="t('routingPolicies.form.ttftP99Help')">
                      <template #trigger>
                        <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                      </template>
                    </GxTooltip>
                  </div>
                  <p class="mt-1 mb-0 text-caption leading-5 text-fg-muted">
                    {{ t('routingPolicies.form.ttftP99Desc') }}
                    <RouterLink to="/platform/models" class="gx-link ml-1">{{ t('routingPolicies.form.ttftP99CatalogLink') }}</RouterLink>
                  </p>
                </div>
                <GxToggle
                  v-model="form.ttft_p99_fallback_enabled"
                  :aria-label="t('routingPolicies.form.ttftP99Title')"
                  data-test="rp-ttft-p99"
                />
              </div>
            </div>
          </div>
        </div>
      </DrawerSection>
    </form>

    <template #footer>
      <GxButton :disabled="submitting" data-test="rp-cancel" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="routing-policy-form" variant="primary" :loading="submitting" :disabled="submitting" data-test="rp-save">{{ t('common.save') }}</GxButton>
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
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { errorKey, errorMessage } from '@/api/errors'
import {
  createRoutingPolicy,
  ROUTING_POLICY_CODE_RE,
  ROUTING_POLICY_LIMITS,
  SELECTION_MODES,
  VIP_FAST_TIER_ACTIONS,
  updateRoutingPolicy,
  type RoutingPolicy,
  type SelectionMode,
  type VIPFastTierAction
} from '@/api/routingPolicies'
import type { ApiError } from '@/api/types'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxInput, GxTag, GxTextArea, GxToggle, GxTooltip, useToast } from '@/components/base'
import { DrawerSection, Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'

const props = defineProps<{ show: boolean; editing: RoutingPolicy | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', policy: RoutingPolicy): void }>()

const { t } = useI18n()
const toast = useToast()

interface PolicyForm {
  name: string
  code: string
  description: string
  selection_mode: SelectionMode
  tie_epsilon_ratio: string
  stale_probe_sec: string
  weight_affinity_tolerance: string
  vip_fast_tier_enabled: boolean
  vip_fast_tier_action: VIPFastTierAction
  ttft_p99_fallback_enabled: boolean
  model_fallback_enabled: boolean
  sensitive_hard_filter_enabled: boolean
  is_default: boolean
}

const normalizeVipAction = (v?: string): VIPFastTierAction =>
  v === 'hard_filter' ? 'hard_filter' : 'prefer_only'

const blankForm = (): PolicyForm => ({
  name: '',
  code: '',
  description: '',
  selection_mode: 'default',
  tie_epsilon_ratio: '0.15',
  stale_probe_sec: '300',
  weight_affinity_tolerance: '10',
  vip_fast_tier_enabled: false,
  vip_fast_tier_action: 'prefer_only',
  ttft_p99_fallback_enabled: false,
  model_fallback_enabled: true,
  sensitive_hard_filter_enabled: false,
  is_default: false
})

const formFrom = (p: RoutingPolicy): PolicyForm => ({
  name: p.name,
  code: p.code,
  description: p.description ?? '',
  selection_mode: p.selection_mode,
  tie_epsilon_ratio: String(p.strategy_params?.tie_epsilon_ratio || 0.15),
  stale_probe_sec: String(p.strategy_params?.stale_probe_sec || 300),
  weight_affinity_tolerance: String(p.strategy_params?.weight_affinity_tolerance ?? 10),
  vip_fast_tier_enabled: p.vip_fast_tier_enabled,
  vip_fast_tier_action: normalizeVipAction(p.strategy_params?.vip_fast_tier_action),
  ttft_p99_fallback_enabled: p.ttft_p99_fallback_enabled,
  model_fallback_enabled: p.model_fallback_enabled,
  sensitive_hard_filter_enabled: p.sensitive_hard_filter_enabled,
  is_default: p.is_default
})

const form = reactive<PolicyForm>(blankForm())
let initial = ''
const errors = ref<Record<string, string>>({})
const submitting = ref(false)
const confirmDiscard = ref(false)
const showParams = ref(false)
const showFallback = ref(false)

const vipActionOptions = computed(() =>
  VIP_FAST_TIER_ACTIONS.map((value) => ({
    value,
    label: t(`routingPolicies.form.vipAction.${value}`)
  }))
)

const filterEnabledCount = computed(() => (form.vip_fast_tier_enabled ? 1 : 0))
const fallbackEnabledCount = computed(
  () => (form.model_fallback_enabled ? 1 : 0) + (form.ttft_p99_fallback_enabled ? 1 : 0)
)
const showIsolationNote = computed(
  () => form.sensitive_hard_filter_enabled && (form.model_fallback_enabled || form.ttft_p99_fallback_enabled)
)

function hasCustomStrategyParams(f: PolicyForm): boolean {
  return (
    Number(f.tie_epsilon_ratio) !== 0.15 ||
    Number(f.stale_probe_sec) !== 300 ||
    Number(f.weight_affinity_tolerance) !== 10
  )
}

const snapshot = () => JSON.stringify(form)

function reset(next: PolicyForm): void {
  Object.assign(form, next)
  initial = snapshot()
  errors.value = {}
  confirmDiscard.value = false
  showParams.value = !!props.editing && hasCustomStrategyParams(next)
  showFallback.value = false
}

watch(
  () => [props.show, props.editing?.id] as const,
  ([open]) => {
    if (!open) return
    reset(props.editing ? formFrom(props.editing) : blankForm())
  },
  { immediate: true }
)

watch(
  () => snapshot(),
  () => {
    if (Object.keys(errors.value).length) errors.value = {}
  },
  { flush: 'sync' }
)

const msg = (field: string): string | undefined => {
  const k = errors.value[field]
  return k ? t(`routingPolicies.error.${k}`) : undefined
}

function validate(): Record<string, string> {
  const e: Record<string, string> = {}
  const name = form.name.trim()
  const code = form.code.trim().toLowerCase()
  if (!name) e.name = 'nameRequired'
  else if (name.length > ROUTING_POLICY_LIMITS.name) e.name = 'nameTooLong'
  if (!code) e.code = 'codeRequired'
  else if (!ROUTING_POLICY_CODE_RE.test(code)) e.code = 'codeInvalid'
  if (form.description.trim().length > ROUTING_POLICY_LIMITS.description) e.description = 'descTooLong'

  if (form.selection_mode === 'ttft' || form.selection_mode === 'tpot') {
    const tie = Number(form.tie_epsilon_ratio.trim())
    if (!Number.isFinite(tie) || tie <= 0 || tie >= 1) e['strategy_params.tie_epsilon_ratio'] = 'tieEpsilonInvalid'
    const probe = form.stale_probe_sec.trim()
    if (!/^\d+$/.test(probe) || Number(probe) < 1 || Number(probe) > ROUTING_POLICY_LIMITS.maxStaleProbeSec) {
      e['strategy_params.stale_probe_sec'] = 'staleProbeInvalid'
    }
  }
  if (form.selection_mode === 'weight') {
    const tol = form.weight_affinity_tolerance.trim()
    if (!/^\d+$/.test(tol) || Number(tol) < 0 || Number(tol) > ROUTING_POLICY_LIMITS.maxWeightAffinityTol) {
      e['strategy_params.weight_affinity_tolerance'] = 'weightTolInvalid'
    }
  }
  if (Object.keys(e).some((k) => k.startsWith('strategy_params.'))) {
    showParams.value = true
  }
  return e
}

async function submit(): Promise<void> {
  if (submitting.value) return
  const e = validate()
  if (Object.keys(e).length) {
    errors.value = e
    return
  }
  const strategy_params = {
    tie_epsilon_ratio: Number(form.tie_epsilon_ratio.trim()) || 0.15,
    stale_probe_sec: Number(form.stale_probe_sec.trim()) || 300,
    weight_affinity_tolerance: form.weight_affinity_tolerance.trim() === '' ? 10 : Number(form.weight_affinity_tolerance.trim()),
    vip_fast_tier_action: form.vip_fast_tier_action,
    vip_cross_priority: false
  }
  submitting.value = true
  try {
    let saved: RoutingPolicy
    if (props.editing) {
      saved = await updateRoutingPolicy(props.editing.id, {
        ...(props.editing.is_builtin ? {} : { code: form.code.trim().toLowerCase() }),
        name: form.name.trim(),
        description: form.description.trim(),
        selection_mode: form.selection_mode,
        strategy_params,
        ttft_p99_fallback_enabled: form.ttft_p99_fallback_enabled,
        model_fallback_enabled: form.model_fallback_enabled,
        vip_fast_tier_enabled: form.vip_fast_tier_enabled,
        sensitive_hard_filter_enabled: form.sensitive_hard_filter_enabled
      })
      toast.success(t('routingPolicies.toast.saved'))
    } else {
      saved = await createRoutingPolicy({
        code: form.code.trim().toLowerCase(),
        name: form.name.trim(),
        description: form.description.trim(),
        selection_mode: form.selection_mode,
        strategy_params,
        ttft_p99_fallback_enabled: form.ttft_p99_fallback_enabled,
        model_fallback_enabled: form.model_fallback_enabled,
        vip_fast_tier_enabled: form.vip_fast_tier_enabled,
        sensitive_hard_filter_enabled: form.sensitive_hard_filter_enabled,
        enabled: true,
        is_default: form.is_default
      })
      toast.success(t('routingPolicies.toast.created'))
    }
    emit('saved', saved)
  } catch (err) {
    const reason = errorKey(err)
    const field = ((err as ApiError).data as { field?: string } | undefined)?.field ?? ''
    if (reason === 'GATEX_ROUTING_POLICY_CODE_TAKEN') errors.value = { code: 'server' }
    else if (reason === 'GATEX_ROUTING_POLICY_NAME_TAKEN') errors.value = { name: 'server' }
    else if (reason === 'GATEX_INVALID_INPUT' && field) errors.value = { [field]: 'server' }
    else toast.error(errorMessage(err))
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
