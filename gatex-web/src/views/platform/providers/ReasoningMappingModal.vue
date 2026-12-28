<template>
  <GxModal :show="show" :title="t('platform.providers.onboard.reasoningMapping.modalTitle')" size="xl" :close-on-click-outside="false" @close="requestClose">
    <div class="flex flex-col gap-3">
      <!-- Top bar: upstream model tag + template picker + clear all -->
      <div class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-surface-2 px-3 py-2">
        <div class="flex min-w-0 flex-wrap items-center gap-2">
          <GxTag tone="brand">
            <span class="font-mono">{{ t('platform.providers.onboard.reasoningMapping.upstreamTag', { model: upstreamModel || '—' }) }}</span>
          </GxTag>
          <GxTag :tone="activeCount > 0 ? 'success' : 'neutral'" data-test="rm-modal-count">
            {{ activeCount > 0 ? t('platform.providers.onboard.reasoningMapping.configuredCount', { n: activeCount }) : t('platform.providers.onboard.reasoningMapping.notConfigured') }}
          </GxTag>
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <div class="w-60">
            <GxSelect
              v-model="selectedPreset"
              :options="presetOptions"
              :placeholder="t('platform.providers.onboard.reasoningMapping.presetPlaceholder')"
              :searchable="false"
              :aria-label="t('platform.providers.onboard.reasoningMapping.presetLabel')"
              data-test="rm-preset-select"
            />
          </div>
          <GxButton size="sm" :disabled="!selectedPreset" data-test="rm-apply-preset" @click="requestApplyPreset">
            {{ t('platform.providers.onboard.reasoningMapping.applyPreset') }}
          </GxButton>
          <GxButton size="sm" :disabled="activeCount === 0" data-test="rm-clear-all" @click="clearAll">
            {{ t('platform.providers.onboard.reasoningMapping.clearAll') }}
          </GxButton>
        </div>
      </div>

      <!-- Fixed-height two-column workspace with independent internal scrollbars -->
      <div class="grid h-[500px] max-h-[64vh] min-h-0 grid-cols-1 grid-rows-[auto_minmax(0,1fr)] overflow-hidden rounded-lg border border-border bg-surface md:grid-cols-[208px_minmax(0,1fr)] md:grid-rows-[minmax(0,1fr)]">
        <!-- Left condition rail -->
        <aside class="flex min-h-0 flex-col gap-3 overflow-y-auto border-b border-border bg-surface-2 p-2 md:border-b-0 md:border-r" data-test="rm-condition-list">
          <div class="flex flex-col gap-1">
            <p class="px-2 pt-1 text-caption font-medium text-tertiary">{{ t('platform.providers.onboard.reasoningMapping.groupSwitch') }}</p>
            <button
              v-for="cond in SWITCH_CONDITIONS"
              :key="cond"
              type="button"
              :data-test="`rm-cond-${cond}`"
              :class="condBtnClass(cond)"
              @click="selectCondition(cond)"
            >
              <span class="min-w-0 truncate text-body font-medium">{{ t(`platform.providers.onboard.reasoningMapping.conditionShort.${cond}`) }}</span>
              <span :class="condBadgeClass(cond)">{{ condBadgeText(cond) }}</span>
            </button>
          </div>

          <div class="flex flex-col gap-1">
            <p class="px-2 pt-1 text-caption font-medium text-tertiary">{{ t('platform.providers.onboard.reasoningMapping.groupEffort') }}</p>
            <button
              v-for="cond in EFFORT_CONDITIONS"
              :key="cond"
              type="button"
              :data-test="`rm-cond-${cond}`"
              :class="condBtnClass(cond)"
              @click="selectCondition(cond)"
            >
              <span class="flex min-w-0 items-baseline gap-1.5">
                <span class="truncate text-body font-medium">{{ cond }}</span>
                <span class="shrink-0 text-caption text-tertiary">{{ t(`platform.providers.onboard.reasoningMapping.conditionDepth.${cond}`) }}</span>
              </span>
              <span :class="condBadgeClass(cond)">{{ condBadgeText(cond) }}</span>
            </button>
          </div>
        </aside>

        <!-- Right rule editor -->
        <section class="flex min-h-0 flex-col gap-4 overflow-y-auto p-4" data-test="rm-editor-pane">
          <div class="shrink-0 space-y-1 border-b border-border pb-3">
            <div class="flex flex-wrap items-center gap-2">
              <h4 class="text-emphasis font-semibold text-fg">{{ t(`platform.providers.onboard.reasoningMapping.condition.${activeCond}`) }}</h4>
              <GxTag :tone="currentMode === 'default' ? 'neutral' : currentMode === 'strip' ? 'warning' : 'brand'">
                {{ condBadgeText(activeCond) }}
              </GxTag>
            </div>
            <p class="text-body text-fg-muted">{{ t(`platform.providers.onboard.reasoningMapping.conditionTrigger.${activeCond}`) }}</p>
          </div>

          <!-- 3-way mode selector -->
          <div class="shrink-0 space-y-2">
            <p class="gx-form-label mb-0">{{ t('platform.providers.onboard.reasoningMapping.modeTitle') }}</p>
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <button
                v-for="mode in RULE_MODES"
                :key="mode"
                type="button"
                :data-test="`rm-mode-${mode}`"
                :class="[
                  'flex flex-col items-start gap-1 rounded-lg border px-3 py-2.5 text-left transition-colors',
                  currentMode === mode ? 'border-brand-400 bg-brand-50 text-fg ring-1 ring-brand-500/20' : 'border-border bg-surface text-fg hover:bg-surface-2'
                ]"
                @click="setMode(mode)"
              >
                <span class="text-body font-medium">{{ t(`platform.providers.onboard.reasoningMapping.mode.${mode}.label`) }}</span>
                <span class="text-caption leading-snug text-fg-muted">{{ t(`platform.providers.onboard.reasoningMapping.mode.${mode}.desc`) }}</span>
              </button>
            </div>
          </div>

          <!-- Strip mode explanation -->
          <GxAlert v-if="currentMode === 'strip'" type="warning" class="shrink-0">
            {{ t('platform.providers.onboard.reasoningMapping.stripDetail') }}
          </GxAlert>

          <!-- Replace mode parameter rows -->
          <div v-if="currentMode === 'replace'" class="shrink-0 space-y-3">
            <div class="flex items-center justify-between gap-2">
              <p class="gx-form-label mb-0">{{ t('platform.providers.onboard.reasoningMapping.paramsTitle') }}</p>
              <GxButton size="sm" :disabled="currentParams.length >= REASONING_LIMITS.maxParams" data-test="rm-add-param" @click="addParam">
                <template #icon><GxIcon name="plus" /></template>
                {{ t('platform.providers.onboard.reasoningMapping.addParam') }}
              </GxButton>
            </div>

            <GxAlert v-if="ruleLevelError" type="error" class="shrink-0">
              {{ ruleLevelError }}
            </GxAlert>

            <div v-for="(param, idx) in currentParams" :key="idx" class="rounded-lg border border-border bg-surface-2 p-3" :data-test="`rm-param-row-${idx}`">
              <div class="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1.6fr)_150px_minmax(0,1fr)_auto] sm:items-start">
                <div>
                  <label class="gx-form-label">{{ t('platform.providers.onboard.reasoningMapping.paramPath') }}</label>
                  <GxInput
                    :model-value="param.path"
                    :placeholder="t('platform.providers.onboard.reasoningMapping.paramPathPlaceholder')"
                    :error="paramError(idx, 'path')"
                    maxlength="128"
                    :data-test="`rm-param-path-${idx}`"
                    @update:model-value="(v) => updateParamPath(idx, v)"
                  />
                </div>
                <div>
                  <label class="gx-form-label">{{ t('platform.providers.onboard.reasoningMapping.paramType') }}</label>
                  <GxSelect
                    :model-value="param.type"
                    :options="typeOptions"
                    :searchable="false"
                    :data-test="`rm-param-type-${idx}`"
                    @update:model-value="(v) => updateParamType(idx, String(v ?? 'string') as ReasoningParamType)"
                  />
                </div>
                <div>
                  <label class="gx-form-label">{{ t('platform.providers.onboard.reasoningMapping.paramValue') }}</label>
                  <GxSelect
                    v-if="param.type === 'boolean'"
                    :model-value="String(param.value)"
                    :options="boolOptions"
                    :searchable="false"
                    :data-test="`rm-param-val-${idx}`"
                    @update:model-value="(v) => updateParamBool(idx, v === 'true')"
                  />
                  <GxInput
                    v-else-if="param.type === 'number'"
                    :model-value="rawNumberInput(idx, param.value)"
                    :error="paramError(idx, 'value')"
                    :placeholder="t('platform.providers.onboard.reasoningMapping.paramValuePlaceholder')"
                    inputmode="decimal"
                    :data-test="`rm-param-val-${idx}`"
                    @update:model-value="(v) => updateParamNumber(idx, v)"
                  />
                  <GxInput
                    v-else
                    :model-value="String(param.value ?? '')"
                    :error="paramError(idx, 'value')"
                    :placeholder="t('platform.providers.onboard.reasoningMapping.paramValuePlaceholder')"
                    :data-test="`rm-param-val-${idx}`"
                    @update:model-value="(v) => updateParamString(idx, v)"
                  />
                </div>
                <div class="sm:pt-6">
                  <GxButton
                    variant="text"
                    size="sm"
                    :aria-label="t('platform.providers.onboard.reasoningMapping.paramRemove')"
                    :data-test="`rm-param-remove-${idx}`"
                    @click="removeParam(idx)"
                  >
                    <template #icon><GxIcon name="trash" size="14px" /></template>
                  </GxButton>
                </div>
              </div>
            </div>
          </div>

          <!-- Live before/after JSON preview -->
          <div class="shrink-0 space-y-2 rounded-lg border border-border bg-surface-2 p-3">
            <p class="text-body font-medium text-fg">{{ t('platform.providers.onboard.reasoningMapping.previewTitle') }}</p>
            <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
              <div class="flex min-w-0 flex-col gap-1">
                <span class="text-caption font-medium text-tertiary">{{ t('platform.providers.onboard.reasoningMapping.previewBefore') }}</span>
                <pre class="overflow-x-auto rounded border border-border bg-surface p-2.5 font-mono text-caption leading-relaxed text-fg-muted" data-test="rm-preview-before">{{ prettyBefore }}</pre>
              </div>
              <div class="flex min-w-0 flex-col gap-1">
                <span class="text-caption font-medium text-brand-600">{{ t('platform.providers.onboard.reasoningMapping.previewAfter') }}</span>
                <pre class="overflow-x-auto rounded border border-border bg-surface p-2.5 font-mono text-caption leading-relaxed text-fg" data-test="rm-preview-after">{{ prettyAfter }}</pre>
              </div>
            </div>
          </div>
        </section>
      </div>
    </div>

    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-between gap-2">
        <span v-if="issues.length > 0" class="text-body text-danger-500" data-test="rm-footer-error">
          {{ t('platform.providers.onboard.reasoningMapping.issueCount', { n: issues.length }) }}
        </span>
        <span v-else></span>
        <div class="flex items-center gap-2">
          <GxButton data-test="rm-cancel" @click="requestClose">{{ t('common.cancel') }}</GxButton>
          <GxButton variant="primary" :disabled="issues.length > 0" data-test="rm-confirm" @click="confirm">
            {{ t('platform.providers.onboard.reasoningMapping.confirmApply') }}
          </GxButton>
        </div>
      </div>
    </template>
  </GxModal>

  <GxConfirmDialog
    :show="confirmPreset"
    :title="t('platform.providers.onboard.reasoningMapping.presetConfirmTitle')"
    :message="t('platform.providers.onboard.reasoningMapping.presetConfirmMessage', { name: selectedPresetLabel })"
    :confirm-text="t('platform.providers.onboard.reasoningMapping.presetConfirmAction')"
    :cancel-text="t('common.cancel')"
    @confirm="applySelectedPreset"
    @cancel="confirmPreset = false"
  />
  <GxConfirmDialog
    :show="confirmDiscard"
    :title="t('platform.providers.onboard.reasoningMapping.discardTitle')"
    :message="t('platform.providers.onboard.reasoningMapping.discardMessage')"
    :confirm-text="t('platform.providers.onboard.reasoningMapping.discardConfirm')"
    :cancel-text="t('house.form.keepEditing')"
    danger
    @confirm="discardAndClose"
    @cancel="confirmDiscard = false"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ReasoningCondition, ReasoningModelConfig, ReasoningParameter, ReasoningParamType, ReasoningRuleMode } from '@/api/providers'
import { GxAlert, GxButton, GxConfirmDialog, GxInput, GxModal, GxSelect, GxTag } from '@/components/base'
import { GxIcon } from '@/components/icons'
import {
  activeRuleCount,
  cloneConfig,
  EFFORT_CONDITIONS,
  pruneConfig,
  REASONING_LIMITS,
  REASONING_PRESETS,
  simulateRequest,
  SWITCH_CONDITIONS,
  validateConfig,
  type ReasoningPresetId,
  type ValidationIssue
} from './reasoningMapping'

const RULE_MODES: readonly ReasoningRuleMode[] = ['default', 'strip', 'replace']

const props = defineProps<{
  show: boolean
  upstreamModel: string
  config?: ReasoningModelConfig | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'apply', config: ReasoningModelConfig | null): void
}>()

const { t } = useI18n()

const draft = reactive<ReasoningModelConfig>({ schema_version: 1, rules: {} })
const activeCond = ref<ReasoningCondition>('disabled')
const selectedPreset = ref<ReasoningPresetId | ''>('')
const confirmPreset = ref(false)
const confirmDiscard = ref(false)
/** Raw text for number inputs keyed by `${cond}:${idx}` so typing `0.` or `-` doesn't get clobbered. */
const numberText = reactive<Record<string, string>>({})
let initialSnap = ''

const presetOptions = computed(() =>
  REASONING_PRESETS.map((p) => ({
    value: p.id,
    label: t(`platform.providers.onboard.reasoningMapping.preset.${p.id}`)
  }))
)
const selectedPresetLabel = computed(() =>
  selectedPreset.value ? t(`platform.providers.onboard.reasoningMapping.preset.${selectedPreset.value}`) : ''
)
const typeOptions = computed(() =>
  (['boolean', 'string', 'number'] as const).map((tp) => ({
    value: tp,
    label: t(`platform.providers.onboard.reasoningMapping.typeName.${tp}`)
  }))
)
const boolOptions = [
  { value: 'true', label: 'true' },
  { value: 'false', label: 'false' }
]

const snapshot = (): string => JSON.stringify(pruneConfig(draft))

function clearNumberText(): void {
  for (const k of Object.keys(numberText)) delete numberText[k]
}

watch(
  () => [props.show, props.upstreamModel] as const,
  ([open]) => {
    if (!open) return
    const next = cloneConfig(props.config)
    draft.schema_version = 1
    draft.rules = next.rules
    activeCond.value = 'disabled'
    selectedPreset.value = ''
    confirmPreset.value = false
    confirmDiscard.value = false
    clearNumberText()
    initialSnap = snapshot()
  },
  { immediate: true }
)

const activeCount = computed(() => activeRuleCount(draft))
const currentRule = computed(() => draft.rules[activeCond.value])
const currentMode = computed<ReasoningRuleMode>(() => currentRule.value?.mode ?? 'default')
const currentParams = computed<ReasoningParameter[]>(() => currentRule.value?.params ?? [])

const issues = computed<ValidationIssue[]>(() => validateConfig(draft))

function condIssueCount(cond: ReasoningCondition): number {
  return issues.value.filter((x) => x.condition === cond).length
}

const ruleLevelError = computed(() => {
  const issue = issues.value.find((x) => x.condition === activeCond.value && x.paramIndex === undefined)
  return issue ? t(`platform.providers.onboard.reasoningMapping.err.${issue.key}`, issue.detail ?? {}) : undefined
})

function paramError(idx: number, kind: 'path' | 'value'): string | undefined {
  const match = issues.value.find((x) => {
    if (x.condition !== activeCond.value || x.paramIndex !== idx) return false
    const isPath = x.key.startsWith('path')
    return kind === 'path' ? isPath : !isPath
  })
  return match ? t(`platform.providers.onboard.reasoningMapping.err.${match.key}`, match.detail ?? {}) : undefined
}

function condBadgeText(cond: ReasoningCondition): string {
  const rule = draft.rules[cond]
  if (!rule || rule.mode === 'default') return t('platform.providers.onboard.reasoningMapping.badgeDefault')
  if (rule.mode === 'strip') return t('platform.providers.onboard.reasoningMapping.badgeStrip')
  return t('platform.providers.onboard.reasoningMapping.badgeReplace', { n: rule.params?.length ?? 0 })
}

function condBtnClass(cond: ReasoningCondition): string[] {
  const selected = activeCond.value === cond
  const hasErr = condIssueCount(cond) > 0
  return [
    'flex w-full shrink-0 items-center justify-between gap-2 rounded-md border px-2.5 py-2 text-left transition-colors',
    selected
      ? 'border-brand-400 bg-brand-50 text-brand-700 ring-1 ring-brand-500/20'
      : hasErr
        ? 'border-danger-300 bg-surface text-danger-600'
        : 'border-transparent bg-transparent text-fg hover:bg-surface'
  ]
}

function condBadgeClass(cond: ReasoningCondition): string[] {
  const mode = draft.rules[cond]?.mode ?? 'default'
  if (condIssueCount(cond) > 0) return ['shrink-0 rounded bg-danger-50 px-1.5 py-0.5 text-caption text-danger-600']
  if (mode === 'strip') return ['shrink-0 rounded bg-warning-50 px-1.5 py-0.5 text-caption text-warning-700']
  if (mode === 'replace') return ['shrink-0 rounded bg-brand-100 px-1.5 py-0.5 text-caption text-brand-700']
  return ['shrink-0 text-caption text-tertiary']
}

function selectCondition(cond: ReasoningCondition): void {
  activeCond.value = cond
}

function setMode(mode: ReasoningRuleMode): void {
  if (mode === 'default') {
    delete draft.rules[activeCond.value]
  } else if (mode === 'strip') {
    draft.rules[activeCond.value] = { mode: 'strip' }
  } else {
    const existing = draft.rules[activeCond.value]?.params
    draft.rules[activeCond.value] = {
      mode: 'replace',
      params: existing && existing.length > 0 ? existing : [{ path: '', type: 'boolean', value: false }]
    }
  }
}

function ensureReplaceParams(): ReasoningParameter[] {
  if (!draft.rules[activeCond.value] || draft.rules[activeCond.value]!.mode !== 'replace') {
    draft.rules[activeCond.value] = { mode: 'replace', params: [] }
  }
  if (!draft.rules[activeCond.value]!.params) {
    draft.rules[activeCond.value]!.params = []
  }
  return draft.rules[activeCond.value]!.params!
}

function addParam(): void {
  const params = ensureReplaceParams()
  if (params.length >= REASONING_LIMITS.maxParams) return
  params.push({ path: '', type: 'boolean', value: false })
}

function removeParam(idx: number): void {
  const params = draft.rules[activeCond.value]?.params
  if (!params) return
  params.splice(idx, 1)
  clearNumberText()
}

function updateParamPath(idx: number, path: string): void {
  ensureReplaceParams()[idx].path = path
}

function updateParamType(idx: number, nextType: ReasoningParamType): void {
  const p = ensureReplaceParams()[idx]
  p.type = nextType
  delete numberText[`${activeCond.value}:${idx}`]
  if (nextType === 'boolean') p.value = false
  else if (nextType === 'number') p.value = 0
  else p.value = ''
}

function updateParamBool(idx: number, val: boolean): void {
  ensureReplaceParams()[idx].value = val
}

function updateParamString(idx: number, val: string): void {
  ensureReplaceParams()[idx].value = val
}

function rawNumberInput(idx: number, val: unknown): string {
  const key = `${activeCond.value}:${idx}`
  if (key in numberText) return numberText[key]
  return typeof val === 'number' && Number.isFinite(val) ? String(val) : ''
}

function updateParamNumber(idx: number, raw: string): void {
  const key = `${activeCond.value}:${idx}`
  numberText[key] = raw
  const trimmed = raw.trim()
  if (!trimmed) {
    ensureReplaceParams()[idx].value = Number.NaN
    return
  }
  const parsed = Number(trimmed)
  ensureReplaceParams()[idx].value = Number.isFinite(parsed) ? parsed : Number.NaN
}

function requestApplyPreset(): void {
  if (!selectedPreset.value) return
  if (activeCount.value > 0) {
    confirmPreset.value = true
    return
  }
  applySelectedPreset()
}

function applySelectedPreset(): void {
  confirmPreset.value = false
  const preset = REASONING_PRESETS.find((p) => p.id === selectedPreset.value)
  if (!preset) return
  const cloned = cloneConfig({ schema_version: 1, rules: preset.rules })
  draft.rules = cloned.rules
  clearNumberText()
  const firstCond = Object.keys(cloned.rules)[0] as ReasoningCondition | undefined
  if (firstCond) activeCond.value = firstCond
}

function clearAll(): void {
  draft.rules = {}
  clearNumberText()
}

const preview = computed(() => simulateRequest(props.upstreamModel, activeCond.value, currentMode.value, currentParams.value))
const prettyBefore = computed(() => JSON.stringify(preview.value.before, null, 2))
const prettyAfter = computed(() => JSON.stringify(preview.value.after, null, 2))

function confirm(): void {
  if (issues.value.length > 0) return
  emit('apply', pruneConfig(draft))
}

function requestClose(): void {
  if (snapshot() !== initialSnap) {
    confirmDiscard.value = true
    return
  }
  emit('close')
}

function discardAndClose(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
