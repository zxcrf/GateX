<template>
  <GxModal :show="show" :title="target ? t('ops.rules.editTitle') : t('ops.rules.createTitle')" size="lg" @close="emit('close')">
    <form id="ops-rule-form" class="space-y-5" novalidate data-test="ops-rule-form" @submit.prevent="submit">
      <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-2">
        <GxInput id="ops-rule-name" v-model="draft.name" :label="t('ops.rules.form.name')" :error="shown.name" required :maxlength="RULE_NAME_MAX" autocomplete="off" data-test="ops-rule-name" />
        <GxInput id="ops-rule-description" v-model="draft.description" :label="t('ops.rules.form.description')" :maxlength="500" autocomplete="off" data-test="ops-rule-description" />
      </div>

      <div>
        <label for="ops-rule-metric" class="gx-form-label">{{ t('ops.rules.form.metric') }}</label>
        <GxSelect id="ops-rule-metric" :model-value="draft.metric_type" :options="metricOptions" :aria-label="t('ops.rules.form.metric')" :error="!!shown.metric" data-test="ops-rule-metric" @update:model-value="(v) => pickMetric(String(v))" />
        <p v-if="def" class="gx-form-help" data-test="ops-rule-metric-help">{{ t(`ops.rules.metricHelp.${def.key}`) }} {{ t('ops.rules.form.recommended', { operator: def.operator, threshold: def.threshold + (def.percent ? '%' : '') }) }}</p>
        <p v-if="shown.metric" class="gx-form-error">{{ shown.metric }}</p>
      </div>

      <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
        <div>
          <label for="ops-rule-operator" class="gx-form-label">{{ t('ops.rules.form.operator') }}</label>
          <GxSelect id="ops-rule-operator" v-model="draft.operator" :options="operatorOptions" :searchable="false" :aria-label="t('ops.rules.form.operator')" data-test="ops-rule-operator" />
        </div>
        <GxInput id="ops-rule-threshold" v-model="draft.threshold" :label="def?.percent ? t('ops.rules.form.thresholdPercent') : t('ops.rules.form.threshold')" :error="shown.threshold" inputmode="decimal" autocomplete="off" data-test="ops-rule-threshold" />
        <div>
          <label for="ops-rule-severity" class="gx-form-label">{{ t('ops.rules.form.severity') }}</label>
          <GxSelect id="ops-rule-severity" v-model="draft.severity" :options="severityOptions" :searchable="false" :aria-label="t('ops.rules.form.severity')" data-test="ops-rule-severity" />
        </div>
      </div>

      <div class="grid grid-cols-1 gap-x-4 gap-y-5 sm:grid-cols-3">
        <div>
          <label for="ops-rule-window" class="gx-form-label">{{ t('ops.rules.form.window') }}</label>
          <GxSelect id="ops-rule-window" v-model="draft.window_minutes" :options="windowOptions" :searchable="false" :aria-label="t('ops.rules.form.window')" data-test="ops-rule-window" />
        </div>
        <GxInput id="ops-rule-sustained" v-model="draft.sustained_minutes" :label="t('ops.rules.form.sustained')" :hint="t('ops.rules.form.sustainedHint')" :error="shown.sustained" inputmode="numeric" autocomplete="off" data-test="ops-rule-sustained" />
        <GxInput id="ops-rule-cooldown" v-model="draft.cooldown_minutes" :label="t('ops.rules.form.cooldown')" :hint="t('ops.rules.form.cooldownHint')" :error="shown.cooldown" inputmode="numeric" autocomplete="off" data-test="ops-rule-cooldown" />
      </div>

      <div v-if="def?.group !== 'none'">
        <label for="ops-rule-group" class="gx-form-label">{{ t('ops.rules.form.group') }}</label>
        <GxSelect id="ops-rule-group" v-model="draft.group_id" :options="groupOptions" :placeholder="t('ops.rules.form.groupPlaceholder')" :aria-label="t('ops.rules.form.group')" :error="!!shown.group" data-test="ops-rule-group" />
        <p class="gx-form-help">{{ def?.group === 'required' ? t('ops.rules.form.groupRequiredHint') : t('ops.rules.form.groupOptionalHint') }}</p>
        <p v-if="shown.group" class="gx-form-error">{{ shown.group }}</p>
      </div>

      <div class="flex flex-wrap gap-x-8 gap-y-3">
        <label class="flex items-center gap-2 text-body text-fg">
          <GxToggle v-model="draft.enabled" :aria-label="t('ops.rules.form.enabled')" data-test="ops-rule-enabled" />
          {{ t('ops.rules.form.enabled') }}
        </label>
        <label class="flex items-center gap-2 text-body text-fg">
          <GxToggle v-model="draft.notify_email" :aria-label="t('ops.rules.form.notifyEmail')" data-test="ops-rule-email" />
          {{ t('ops.rules.form.notifyEmail') }}
        </label>
      </div>

      <p v-if="formError" class="gx-form-error" data-test="ops-rule-error">{{ formError }}</p>
    </form>
    <template #footer>
      <GxButton :disabled="submitting" @click="emit('close')">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="ops-rule-form" variant="primary" :loading="submitting" data-test="ops-rule-save">{{ t('common.save') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { createOpsAlertRule, OPS_ALERT_OPERATORS, OPS_ALERT_SEVERITIES, OPS_ALERT_WINDOWS, updateOpsAlertRule, type OpsAlertRuleDetail } from '@/api/ops'
import type { GroupOption } from '@/api/types'
import { GxButton, GxInput, GxModal, GxSelect, GxToggle, useToast, type SelectOption } from '@/components/base'
import { checkDraft, draftOf, inputOf, metricDef, METRICS, RULE_NAME_MAX, type RuleDraft } from './alertRules'

/**
 * Create or edit an alert rule (POST / PUT /admin/ops/alert-rules): what is watched, the condition, how long it must
 * hold, how long a fired rule stays quiet, its level, the group it is narrowed to and whether it is e-mailed.
 * Picking another metric puts its suggested operator and threshold in the form. Upstream validates again; its
 * refusal is shown under the form.
 */
const props = defineProps<{ show: boolean; target: OpsAlertRuleDetail | null; groups: GroupOption[] }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved', rule: OpsAlertRuleDetail): void }>()
const { t } = useI18n()
const toast = useToast()

const draft = reactive<RuleDraft>(draftOf())
const tried = ref(false)
const submitting = ref(false)
const formError = ref('')

watch(
  () => props.show,
  (open) => {
    if (!open) return
    Object.assign(draft, draftOf(props.target))
    tried.value = false
    formError.value = ''
  },
  { immediate: true }
)

const def = computed(() => metricDef(draft.metric_type))
const errors = computed(() => checkDraft(draft, props.target?.metric_type))
/** The errors, in words, once 保存 was pressed. */
const shown = computed(() => {
  const out: Record<string, string | undefined> = {}
  if (!tried.value) return out
  for (const [k, key] of Object.entries(errors.value)) out[k] = t(`ops.rules.error.${key}`, { max: RULE_NAME_MAX })
  return out
})

const metricOptions = computed<SelectOption[]>(() => {
  const out: SelectOption[] = []
  for (const scope of ['system', 'group', 'account'] as const) {
    out.push({ value: `__${scope}`, label: t(`ops.rules.scope.${scope}`), disabled: true, kind: 'group' })
    for (const m of METRICS.filter((x) => x.scope === scope)) out.push({ value: m.key, label: t(`ops.rules.metric.${m.key}`) })
  }
  // A metric set elsewhere that this page does not offer stays selectable as it is.
  if (!def.value) out.push({ value: draft.metric_type, label: t('ops.rules.unknownMetric', { key: draft.metric_type }) })
  return out
})
const operatorOptions = OPS_ALERT_OPERATORS.map((o) => ({ value: o, label: o }))
const severityOptions = OPS_ALERT_SEVERITIES.map((s) => ({ value: s, label: s }))
const windowOptions = computed(() => OPS_ALERT_WINDOWS.map((m) => ({ value: m, label: t('ops.rules.minutes', { n: m }) })))
const groupOptions = computed<SelectOption[]>(() => [
  ...(def.value?.group === 'required' ? [] : [{ value: null, label: t('ops.rules.allGroups') }]),
  ...props.groups.map((g) => ({ value: g.id, label: g.name }))
])

function pickMetric(key: string): void {
  if (key === draft.metric_type || key.startsWith('__')) return
  draft.metric_type = key
  const d = metricDef(key)
  if (!d) return
  draft.operator = d.operator
  draft.threshold = String(d.threshold)
  if (d.group === 'none') draft.group_id = null
}

async function submit(): Promise<void> {
  tried.value = true
  if (submitting.value || Object.keys(errors.value).length > 0) return
  submitting.value = true
  formError.value = ''
  try {
    const body = inputOf(draft, props.target)
    const saved = props.target ? await updateOpsAlertRule(props.target.id, body) : await createOpsAlertRule(body)
    toast.success(t(props.target ? 'ops.rules.saved' : 'ops.rules.created'))
    emit('saved', saved)
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    submitting.value = false
  }
}
</script>
