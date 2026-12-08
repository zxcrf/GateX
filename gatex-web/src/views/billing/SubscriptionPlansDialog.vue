<template>
  <GxModal :show="show" :title="form ? formTitle : t('billing.plans.title')" size="lg" @close="requestClose">
    <!-- A plan's name and quota. -->
    <form v-if="form" id="plan-form" class="space-y-4" novalidate data-test="plan-form" @submit.prevent="save">
      <GxInput id="plan-name" v-model="form.name" class="gx-form-item" :label="t('billing.plans.name')" :placeholder="t('billing.plans.namePlaceholder')" :error="errors.name" maxlength="32" required autocomplete="off" data-test="plan-name" />
      <div class="grid grid-cols-3 gap-3">
        <GxInput
          v-for="w in WINDOWS"
          :id="`plan-${w}`"
          :key="w"
          v-model="form[w]"
          type="text"
          inputmode="decimal"
          :label="t(`billing.plans.${w}`)"
          :error="errors[w]"
          :placeholder="t('billing.subs.unlimited')"
          autocomplete="off"
          :data-test="`plan-${w}`"
        />
      </div>
      <p class="text-caption text-fg-muted">{{ t('billing.plans.limitHint') }}</p>
      <p v-if="errors.form" class="gx-form-error" data-test="plan-form-error">{{ errors.form }}</p>
    </form>

    <!-- The plans, lowest tier first. -->
    <div v-else class="space-y-3" data-test="plans">
      <p class="text-caption text-fg-muted">{{ t('billing.plans.intro') }}</p>
      <GxSkeleton v-if="loading && !plans.length" height="80px" />
      <p v-else-if="loadError" class="flex items-center gap-2 text-body text-danger-500" data-test="plans-error">
        {{ loadError }}
        <GxButton size="sm" data-test="plans-retry" @click="load">{{ t('billing.plans.retry') }}</GxButton>
      </p>
      <p v-else-if="!plans.length" class="rounded-lg border border-dashed border-border p-4 text-center text-body text-fg-muted" data-test="plans-empty">{{ t('billing.plans.empty') }}</p>
      <ol v-else class="divide-y divide-border rounded-lg border border-border" :aria-busy="busy" data-test="plan-list">
        <li v-for="(p, i) in plans" :key="p.id" class="flex flex-wrap items-center gap-x-4 gap-y-1 px-3 py-2" data-test="plan-row" :data-plan="p.name">
          <span class="w-6 shrink-0 text-center text-caption tabular-nums text-fg-muted">{{ i + 1 }}</span>
          <span class="flex min-w-[120px] flex-1 items-center gap-2">
            <span class="truncate font-medium text-fg" data-test="plan-row-name">{{ p.name }}</span>
            <GxTag v-if="p.disabled" tone="neutral" data-test="plan-row-disabled">{{ t('billing.plans.disabledTag') }}</GxTag>
            <GxTag v-else-if="p.group_id === null" tone="warning" :title="t('billing.plans.notReadyHint')" data-test="plan-row-not-ready">{{ t('billing.plans.notReady') }}</GxTag>
          </span>
          <span class="tabular-nums text-body text-fg-muted" data-test="plan-row-limits">{{ t('billing.subs.groupUnits', planLimitsParts(p, t('billing.subs.unlimited'))) }}</span>
          <span class="w-[120px] text-caption text-fg-muted" data-test="plan-row-holders">
            {{ t('billing.plans.holders', { count: p.active_subscriptions }) }}
            <span v-if="p.pending_downgrades" class="block">{{ t('billing.plans.pending', { count: p.pending_downgrades }) }}</span>
          </span>
          <span class="flex shrink-0 items-center gap-1">
            <GxButton variant="text" size="sm" :disabled="busy || i === 0" :aria-label="t('billing.plans.moveUp')" :title="t('billing.plans.moveUp')" data-test="plan-up" @click="move(i, -1)">
              <template #icon><GxIcon name="arrowUp" /></template>
            </GxButton>
            <GxButton variant="text" size="sm" :disabled="busy || i === plans.length - 1" :aria-label="t('billing.plans.moveDown')" :title="t('billing.plans.moveDown')" data-test="plan-down" @click="move(i, 1)">
              <template #icon><GxIcon name="arrowDown" /></template>
            </GxButton>
            <GxButton variant="text" size="sm" :disabled="busy" :aria-label="t('billing.plans.edit')" :title="t('billing.plans.edit')" data-test="plan-edit" @click="edit(p)">
              <template #icon><GxIcon name="edit" /></template>
            </GxButton>
            <GxButton v-if="p.disabled" variant="link" size="sm" :disabled="busy" data-test="plan-enable" @click="setDisabled(p, false)">{{ t('billing.plans.enable') }}</GxButton>
            <GxButton v-else variant="link" size="sm" :disabled="busy" data-test="plan-disable" @click="confirm = { kind: 'disable', plan: p }">{{ t('billing.plans.disable') }}</GxButton>
            <GxButton v-if="p.group_id === null" variant="link" size="sm" :disabled="busy" data-test="plan-delete" @click="confirm = { kind: 'delete', plan: p }">{{ t('billing.plans.delete') }}</GxButton>
          </span>
        </li>
      </ol>
    </div>

    <template #footer>
      <template v-if="form">
        <GxButton :disabled="saving" data-test="plan-back" @click="form = null">{{ t('billing.plans.back') }}</GxButton>
        <GxButton type="submit" form="plan-form" variant="primary" :loading="saving" data-test="plan-save">{{ form.id ? t('billing.plans.save') : t('billing.plans.create') }}</GxButton>
      </template>
      <template v-else>
        <GxButton :disabled="busy" @click="requestClose">{{ t('common.close') }}</GxButton>
        <GxButton variant="primary" :disabled="busy || !!loadError" data-test="plan-add" @click="add">{{ t('billing.plans.add') }}</GxButton>
      </template>
    </template>
  </GxModal>
  <GxConfirmDialog
    :show="!!confirm"
    :danger="confirm?.kind === 'delete'"
    :title="confirm?.kind === 'delete' ? t('billing.plans.deleteTitle') : t('billing.plans.disableTitle')"
    :message="confirm ? t(confirm.kind === 'delete' ? 'billing.plans.deleteMessage' : 'billing.plans.disableMessage', { name: confirm.plan.name }) : ''"
    :confirm-text="confirm?.kind === 'delete' ? t('billing.plans.delete') : t('billing.plans.disable')"
    :cancel-text="t('common.cancel')"
    @confirm="confirmed"
    @cancel="confirm = null"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { createPlan, deletePlan, listPlans, MAX_PLAN_NAME, reorderPlans, updatePlan, type PlanLimits, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { GxButton, GxConfirmDialog, GxInput, GxModal, GxSkeleton, GxTag, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { sharePlanNames } from '@/composables/planNames'
import { parseLimit, planLimitsParts } from './subscriptionHelpers'

/**
 * 套餐: the subscription plans (Plus, Pro, Max …), lowest tier first. Every plan serves the same model catalog;
 * they differ only in the daily, weekly and monthly quota (yuan; empty is no limit, a limit is more than 0). The
 * order is the rank, which decides whether an assignment is an upgrade (now) or a downgrade (at the end of the
 * term). A plan that was never served (no group yet) can be deleted; one that was is disabled instead (its
 * holders keep it, it is no longer assigned). `changed` after every write: the page reads the plans again.
 */
const props = defineProps<{ show: boolean }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed', plans: SubscriptionPlan[]): void }>()
const { t } = useI18n()
const toast = useToast()

const WINDOWS = ['daily', 'weekly', 'monthly'] as const
type Window = (typeof WINDOWS)[number]
const FIELD: Record<Window, keyof PlanLimits> = { daily: 'daily_limit', weekly: 'weekly_limit', monthly: 'monthly_limit' }

interface Form extends Record<Window, string> {
  id: number | null
  name: string
}

const plans = ref<SubscriptionPlan[]>([])
const loading = ref(false)
const loadError = ref('')
/** A reorder, disable or delete is being answered. */
const busy = ref(false)
const form = ref<Form | null>(null)
const saving = ref(false)
const errors = reactive<Partial<Record<Window | 'name' | 'form', string>>>({})
const confirm = ref<{ kind: 'disable' | 'delete'; plan: SubscriptionPlan } | null>(null)

const editing = computed(() => (form.value?.id ? (plans.value.find((p) => p.id === form.value!.id) ?? null) : null))
const formTitle = computed(() => (editing.value ? t('billing.plans.formEdit', { name: editing.value.name }) : t('billing.plans.formNew')))

function took(list: SubscriptionPlan[]): void {
  plans.value = [...list].sort((a, b) => a.tier - b.tier)
  sharePlanNames(plans.value)
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    took(await listPlans())
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

watch(
  () => props.show,
  (open) => {
    if (!open) return
    form.value = null
    confirm.value = null
    void load()
  },
  { immediate: true }
)

function requestClose(): void {
  if (saving.value || busy.value) return
  emit('close')
}

/** A write is done: the list (with its counts) is read again and the page told. */
async function changed(): Promise<void> {
  await load()
  if (!loadError.value) emit('changed', plans.value)
}

const shown = (v: number | null): string => (v === null ? '' : String(v))

function clearErrors(): void {
  for (const k of Object.keys(errors)) delete errors[k as keyof typeof errors]
}

function add(): void {
  clearErrors()
  form.value = { id: null, name: '', daily: '', weekly: '', monthly: '' }
}

function edit(p: SubscriptionPlan): void {
  clearErrors()
  form.value = { id: p.id, name: p.name, daily: shown(p.daily_limit), weekly: shown(p.weekly_limit), monthly: shown(p.monthly_limit) }
}

async function save(): Promise<void> {
  const f = form.value
  if (!f || saving.value) return
  clearErrors()
  const name = f.name.trim()
  if (!name) errors.name = t('billing.plans.nameRequired')
  else if ([...name].length > MAX_PLAN_NAME) errors.name = t('billing.plans.nameTooLong')
  const limits = { daily_limit: null, weekly_limit: null, monthly_limit: null } as PlanLimits
  for (const w of WINDOWS) {
    const v = parseLimit(f[w])
    if (v === undefined) errors[w] = t('billing.plans.limitInvalid')
    else limits[FIELD[w]] = v
  }
  if (Object.keys(errors).length) return
  saving.value = true
  try {
    if (f.id === null) {
      const res = await createPlan({ name, ...limits })
      if (res.group_error) toast.warning(t('billing.plans.groupPending', { error: res.group_error }))
      else toast.success(t('billing.plans.created', { name }))
    } else {
      const was = editing.value
      const patch: { name?: string; limits?: PlanLimits } = {}
      if (!was || was.name !== name) patch.name = name
      if (!was || WINDOWS.some((w) => was[FIELD[w]] !== limits[FIELD[w]])) patch.limits = limits
      if (!patch.name && !patch.limits) {
        toast.info(t('billing.plans.unchanged'))
        form.value = null
        return
      }
      await updatePlan(f.id, patch)
      toast.success(t('billing.plans.saved', { name }))
    }
    form.value = null
    await changed()
  } catch (e) {
    errors.form = errorMessage(e)
  } finally {
    saving.value = false
  }
}

/** Runs one write of the list, then reads it again (also after a failure: the server may have applied it). */
async function write(run: () => Promise<string>): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    toast.success(await run())
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    await changed()
    busy.value = false
  }
}

function move(i: number, by: -1 | 1): void {
  const ids = plans.value.map((p) => p.id)
  const j = i + by
  if (j < 0 || j >= ids.length) return
  ;[ids[i], ids[j]] = [ids[j], ids[i]]
  void write(async () => {
    await reorderPlans(ids)
    return t('billing.plans.reordered')
  })
}

function setDisabled(p: SubscriptionPlan, disabled: boolean): void {
  void write(async () => {
    await updatePlan(p.id, { disabled })
    return t(disabled ? 'billing.plans.disabledDone' : 'billing.plans.enabledDone', { name: p.name })
  })
}

function confirmed(): void {
  const c = confirm.value
  confirm.value = null
  if (!c) return
  if (c.kind === 'disable') setDisabled(c.plan, true)
  else
    void write(async () => {
      await deletePlan(c.plan.id)
      return t('billing.plans.deleted', { name: c.plan.name })
    })
}
</script>
