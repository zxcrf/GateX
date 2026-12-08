<template>
  <GxModal :show="show" :title="target ? t('rate.editTitle') : t('rate.createTitle')" size="lg" @close="emit('close')">
    <form id="rate-policy-form" novalidate data-test="rate-policy-form" @submit.prevent="submit">
      <div class="gx-form-item grid grid-cols-1 gap-x-4 gap-y-6 sm:grid-cols-2">
        <GxInput id="rate-name" v-model="form.name" :label="t('rate.name')" :error="tried ? nameError : undefined" required :maxlength="POLICY_NAME_MAX" autocomplete="off" />
        <GxInput id="rate-description" v-model="form.description" :label="t('rate.description')" :maxlength="POLICY_DESCRIPTION_MAX" autocomplete="off" />
      </div>
      <!-- The rule behind 默认策略 is on hover (and read to assistive tech), not a second line under the label. -->
      <div class="gx-form-item flex items-center justify-between gap-4">
        <div class="flex items-center gap-1.5">
          <span id="rate-default-label" class="text-body text-fg">{{ t('rate.isDefault') }}</span>
          <GxTooltip width-class="w-64">
            <template #trigger>
              <span tabindex="0" class="inline-flex text-icon outline-none hover:text-brand-500 focus-visible:text-brand-500" :aria-label="t('rate.defaultHint')" data-test="rate-default-hint"><GxIcon name="infoCircle" size="14px" /></span>
            </template>
            {{ t('rate.defaultHint') }}
          </GxTooltip>
          <span id="rate-default-desc" class="sr-only">{{ t('rate.defaultHint') }}</span>
        </div>
        <GxToggle v-model="form.is_default" aria-labelledby="rate-default-label" aria-describedby="rate-default-desc" data-test="rate-default" />
      </div>
      <RuleEditor v-for="kind in KINDS" :key="kind" class="gx-form-item" :kind="kind" :rules="form[kind]" :errors="tried ? errorsOf[kind] : []" @add="form[kind].push(emptyRule())" @remove="(i) => form[kind].splice(i, 1)" @patch="(i, p) => Object.assign(form[kind][i], p)" />
      <ScheduleEditor
        class="gx-form-item"
        :schedules="form.schedules"
        :errors="scheduleErrors"
        :timezone="form.timezone"
        :timezone-ok="timezoneOk"
        :tried="tried"
        @add="form.schedules.push(emptySchedule(form.request, form.token))"
        @remove="(i) => form.schedules.splice(i, 1)"
        @move="move"
        @patch="(i, p) => Object.assign(form.schedules[i], p)"
        @rules="applyRuleOp"
        @update:timezone="(v) => (form.timezone = v)"
      />
      <p v-if="formError" class="gx-form-error" data-test="rate-form-error">{{ formError }}</p>
    </form>
    <template #footer>
      <GxButton :disabled="submitting" @click="emit('close')">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="rate-policy-form" variant="primary" :loading="submitting" data-test="rate-save">{{ t('common.save') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { createRatePolicy, POLICY_DESCRIPTION_MAX, POLICY_NAME_MAX, TIMEZONE_MAX, updateRatePolicy, type RatePolicy } from '@/api/ratePolicies'
import { errorMessage } from '@/api/errors'
import { GxButton, GxInput, GxModal, GxToggle, GxTooltip, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { useFeaturesStore } from '@/stores/features'
import RuleEditor from './RuleEditor.vue'
import ScheduleEditor from './ScheduleEditor.vue'
import { checkRules, draftOf, emptyRule, rulesOf, type RuleDraft, type RuleError, type RuleKind } from './rules'
import { checkSchedule, emptySchedule, scheduleDraftOf, scheduleOf, scheduleValid, type RuleOp, type ScheduleDraft } from './schedules'

/**
 * Create or edit a rate-limit policy: its name, whether it is the default, its request and token windows, and its
 * scheduled periods (时段调度) with the zone they are read in. The periods and zone are always sent: the form owns them.
 */
const props = defineProps<{ show: boolean; target: RatePolicy | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved'): void }>()
const { t } = useI18n()
const toast = useToast()

const features = useFeaturesStore()
/** A new policy's zone: the server's (what the backend would store anyway), else Shanghai, the server's default. */
const defaultZone = () => features.serverTimezone || 'Asia/Shanghai'

const form = reactive<{ name: string; description: string; is_default: boolean; request: RuleDraft[]; token: RuleDraft[]; schedules: ScheduleDraft[]; timezone: string }>({
  name: '',
  description: '',
  is_default: false,
  request: [],
  token: [],
  schedules: [],
  timezone: ''
})
const tried = ref(false)
const submitting = ref(false)
const formError = ref('')

watch(
  () => props.show,
  (open) => {
    if (!open) return
    const p = props.target
    Object.assign(form, {
      name: p?.name ?? '',
      description: p?.description ?? '',
      is_default: p?.is_default ?? false,
      request: (p?.request_rules ?? []).map(draftOf),
      token: (p?.token_rules ?? []).map(draftOf),
      schedules: (p?.schedules ?? []).map(scheduleDraftOf),
      timezone: p?.timezone || defaultZone()
    })
    tried.value = false
    formError.value = ''
  },
  { immediate: true }
)

const nameError = computed(() => {
  const n = [...form.name.trim()].length
  if (n === 0) return t('rate.nameRequired')
  return n > POLICY_NAME_MAX ? t('rate.nameTooLong', { max: POLICY_NAME_MAX }) : undefined
})
const KINDS: readonly RuleKind[] = ['request', 'token']
const errorsOf = computed<Record<RuleKind, RuleError[]>>(() => ({ request: checkRules(form.request, 'request'), token: checkRules(form.token, 'token') }))
const scheduleErrors = computed(() => form.schedules.map(checkSchedule))
/** An IANA name the browser knows; "Local" would mean each replica's own TZ, which the server refuses. */
const timezoneOk = computed(() => {
  const z = form.timezone.trim()
  if (!z || z === 'Local' || z.length > TIMEZONE_MAX) return false
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: z })
    return true
  } catch {
    return false
  }
})
const valid = computed(
  () => !nameError.value && [...errorsOf.value.request, ...errorsOf.value.token].every((e) => !e.limit && !e.window) && scheduleErrors.value.every(scheduleValid) && (form.schedules.length === 0 || timezoneOk.value)
)

function move(i: number, delta: -1 | 1): void {
  const j = i + delta
  if (j < 0 || j >= form.schedules.length) return
  const [s] = form.schedules.splice(i, 1)
  form.schedules.splice(j, 0, s)
}
function applyRuleOp(i: number, kind: RuleKind, op: RuleOp): void {
  const list = form.schedules[i][kind]
  if (op.op === 'add') list.push(emptyRule())
  else if (op.op === 'remove') list.splice(op.index, 1)
  else Object.assign(list[op.index], op.change)
}

async function submit(): Promise<void> {
  tried.value = true
  if (submitting.value || !valid.value) return
  submitting.value = true
  formError.value = ''
  const body = {
    name: form.name.trim(),
    description: form.description.trim(),
    is_default: form.is_default,
    request_rules: rulesOf(form.request),
    token_rules: rulesOf(form.token),
    schedules: form.schedules.map(scheduleOf),
    timezone: form.timezone.trim()
  }
  try {
    if (props.target) await updateRatePolicy(props.target.id, body)
    else await createRatePolicy(body)
    toast.success(t(props.target ? 'rate.saved' : 'rate.created'))
    emit('saved')
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    submitting.value = false
  }
}
</script>
