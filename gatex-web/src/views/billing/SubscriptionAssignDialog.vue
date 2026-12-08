<template>
  <GxModal :show="show" :title="t('billing.subs.assign')" size="md" @close="requestClose">
    <form id="sub-assign-form" class="space-y-4" novalidate @submit.prevent="submit">
      <div class="gx-form-item min-w-0" data-test="assign-member">
        <label for="sub-assign-member" class="gx-form-label">{{ t('billing.subs.member') }}</label>
        <MemberSelect id="sub-assign-member" v-model="member" :root-id="rootId" :placeholder="t('billing.subs.pickMember')" :aria-label="t('billing.subs.member')" :error="!!errors.member" />
        <p v-if="errors.member" class="gx-form-error">{{ errors.member }}</p>
      </div>
      <div class="gx-form-item min-w-0" data-test="assign-plan">
        <label for="sub-assign-plan" class="gx-form-label">{{ t('billing.subs.group') }}</label>
        <GxSelect id="sub-assign-plan" v-model="plan" :options="planOptions" :searchable="false" :placeholder="t('billing.subs.pickPlan')" :aria-label="t('billing.subs.group')" :disabled="!anyAssignable" :error="!!errors.plan" />
        <p v-if="errors.plan" class="gx-form-error">{{ errors.plan }}</p>
        <p v-if="!anyAssignable" class="mt-1 text-caption text-fg-muted" data-test="assign-no-plans">{{ t('billing.subs.planNone') }}</p>
        <p v-else-if="selected" class="mt-1 text-caption tabular-nums text-fg-muted" data-test="assign-plan-limits">{{ t('billing.subs.groupUnits', planLimitsParts(selected, t('billing.subs.unlimited'))) }}</p>
      </div>
      <p class="text-caption text-fg-muted" data-test="assign-rule">{{ t('billing.subs.planRule') }}</p>
      <GxInput id="sub-assign-days" v-model="days" class="gx-form-item" type="text" inputmode="numeric" :label="t('billing.subs.validity')" :error="errors.days" required autocomplete="off" />
      <GxInput id="sub-assign-notes" v-model="notes" class="gx-form-item" :label="t('billing.subs.notes')" :error="errors.notes" maxlength="500" autocomplete="off" />
      <p v-if="errors.form" class="gx-form-error" data-test="assign-error">{{ errors.form }}</p>
    </form>
    <template #footer>
      <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="sub-assign-form" variant="primary" :loading="submitting" data-test="assign-save">{{ t('billing.subs.assignConfirm') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { assignPlan, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { GxButton, GxInput, GxModal, GxSelect, useToast } from '@/components/base'
import { formatDateTime } from '@/components/house'
import MemberSelect from './MemberSelect.vue'
import { assignable, assignErrorText, planLimitsParts } from './subscriptionHelpers'

/**
 * 分配订阅: one member row (a person in a team), one plan, a term in days and a note. What happens is the
 * server's rule, told back per member: no plan → opened; the same plan → extended; a higher plan → upgraded now
 * (the old plan ends); a lower plan → scheduled for the end of the current subscription.
 */
const props = defineProps<{ show: boolean; rootId: number | null; plans: SubscriptionPlan[] }>()
/** `close(true)`: a submission failed in this dialog, so the server may have applied it: the page reads the list again. */
const emit = defineEmits<{ (e: 'close', dirty: boolean): void; (e: 'done'): void }>()
const { t } = useI18n()
const toast = useToast()

const member = ref<number | null>(null)
const plan = ref<number | null>(null)
const days = ref('30')
const notes = ref('')
const submitting = ref(false)
const errors = reactive<Record<string, string>>({})

const anyAssignable = computed(() => props.plans.some(assignable))
/** Every plan by tier; one that cannot be given (disabled, not ready) is listed off, with why. */
const planOptions = computed(() =>
  props.plans.map((p) => ({
    value: p.id,
    label: assignable(p) ? p.name : t('billing.subs.planOff', { name: p.name, why: p.disabled ? t('billing.subs.planOffDisabled') : t('billing.subs.planOffNotReady') }),
    disabled: !assignable(p)
  }))
)
const selected = computed(() => props.plans.find((p) => p.id === plan.value) ?? null)
const nameOf = (id: number | undefined): string => props.plans.find((p) => p.id === id)?.name ?? `#${id}`

const clear = () => {
  for (const k of Object.keys(errors)) delete errors[k]
}

watch(
  () => props.show,
  (open) => {
    if (!open) return
    clear()
    dirty = false
    member.value = null
    const usable = props.plans.filter(assignable)
    plan.value = usable.length === 1 ? usable[0].id : null
    days.value = '30'
    notes.value = ''
  },
  { immediate: true }
)

let dirty = false
function requestClose(): void {
  if (submitting.value) return
  emit('close', dirty)
}

async function submit(): Promise<void> {
  if (submitting.value) return
  clear()
  if (member.value === null) errors.member = t('billing.subs.pickMember')
  if (plan.value === null || !selected.value || !assignable(selected.value)) errors.plan = t('billing.subs.pickPlan')
  const n = Number(days.value.trim())
  if (!/^\d+$/.test(days.value.trim()) || n < 1 || n > 36500) errors.days = t('billing.subs.validityInvalid')
  if (notes.value.length > 500) errors.notes = t('billing.subs.notesTooLong')
  if (Object.keys(errors).length) return
  submitting.value = true
  try {
    const res = await assignPlan(plan.value!, { user_ids: [member.value!], validity_days: n, ...(notes.value.trim() ? { notes: notes.value.trim() } : {}) })
    const r = res.items[0]
    if (!r || r.action === 'failed') {
      errors.form = assignErrorText(r?.error, t)
      return
    }
    const name = nameOf(plan.value!)
    const date = formatDateTime(r.action === 'scheduled' ? (r.effective_at ?? '') : (r.expires_at ?? ''))
    toast.success(t(`billing.subs.result.${r.action}`, { plan: name, date }))
    // An upgrade that is in place but left a step undone (a key not moved, the old plan not ended) says so.
    if (r.error) toast.warning(t('billing.subs.upgradeLeftover', { error: r.error }))
    emit('done')
  } catch (e) {
    errors.form = errorMessage(e)
    // An answer that did not come (or a 5xx) may still have been applied: the list is read again on close.
    dirty = true
  } finally {
    submitting.value = false
  }
}
</script>
