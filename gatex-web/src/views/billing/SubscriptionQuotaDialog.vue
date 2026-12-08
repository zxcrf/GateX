<template>
  <GxModal :show="show" :title="t('billing.subs.quotaTitle')" size="md" @close="requestClose">
    <form id="sub-quota-form" class="space-y-4" novalidate @submit.prevent="submit">
      <p class="text-caption text-fg-muted">{{ t('billing.subs.quotaIntro') }}</p>
      <div class="gx-form-item min-w-0" data-test="quota-group">
        <label for="sub-quota-group" class="gx-form-label">{{ t('billing.subs.group') }}</label>
        <GxSelect id="sub-quota-group" :model-value="group" :options="groupOptions" :searchable="false" :placeholder="t('billing.subs.pickGroup')" :aria-label="t('billing.subs.group')" :disabled="groups.length < 2 || submitting" @update:model-value="pick" />
        <p v-if="groups.length === 0" class="mt-1 text-caption text-fg-muted" data-test="quota-no-groups">{{ t('billing.subs.groupNone') }}</p>
      </div>
      <div class="grid grid-cols-3 gap-3">
        <GxInput v-for="w in WINDOWS" :id="`sub-quota-${w}`" :key="w" v-model="values[w]" type="text" inputmode="decimal" :label="t(LABELS[w])" :error="errors[w]" :placeholder="t('billing.subs.unlimited')" :disabled="!selected || submitting" autocomplete="off" :data-test="`quota-${w}`" />
      </div>
      <p class="text-caption text-fg-muted">{{ t('billing.subs.quotaHint') }}</p>
      <p v-if="formError" class="gx-form-error" data-test="quota-error">{{ formError }}</p>
    </form>
    <template #footer>
      <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="sub-quota-form" variant="primary" :loading="submitting" :disabled="!selected" data-test="quota-save">{{ t('billing.subs.quotaSave') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { updateGroupLimits, type AdminGroup, type GroupLimits } from '@/api/subscriptions'
import { GxButton, GxInput, GxModal, GxSelect, useToast } from '@/components/base'
import { SUBSCRIPTION_GROUP_NAME, subscriptionGroupLabel } from '@/utils/groupLabel'

/**
 * 订阅额度: a subscription group's daily, weekly and monthly quota in yuan (upstream keeps them on the group, as
 * `*_limit_usd`; the platform's currency is yuan). Empty is unlimited, 0 allows nothing in that period. Each
 * subscription of the group counts against it on its own. Only what changed is sent.
 */
const props = defineProps<{ show: boolean; groups: AdminGroup[] }>()
const emit = defineEmits<{ (e: 'close', dirty: boolean): void; (e: 'done', group: AdminGroup): void }>()
const { t } = useI18n()
const toast = useToast()

const WINDOWS = ['daily', 'weekly', 'monthly'] as const
type Window = (typeof WINDOWS)[number]
const LABELS: Record<Window, string> = { daily: 'billing.subs.quotaDaily', weekly: 'billing.subs.quotaWeekly', monthly: 'billing.subs.quotaMonthly' }
const FIELD: Record<Window, keyof GroupLimits> = { daily: 'daily_limit_usd', weekly: 'weekly_limit_usd', monthly: 'monthly_limit_usd' }

const group = ref<number | null>(null)
const values = reactive<Record<Window, string>>({ daily: '', weekly: '', monthly: '' })
const errors = reactive<Partial<Record<Window, string>>>({})
const formError = ref('')
const submitting = ref(false)
let dirty = false

/** The catalog's subscription group first. */
const ordered = computed(() => [...props.groups].sort((a, b) => Number(b.name === SUBSCRIPTION_GROUP_NAME) - Number(a.name === SUBSCRIPTION_GROUP_NAME)))
const groupOptions = computed(() => ordered.value.map((g) => ({ value: g.id, label: subscriptionGroupLabel(g.name) })))
const selected = computed(() => props.groups.find((g) => g.id === group.value) ?? null)

const shown = (v: number | null | undefined): string => (v === null || v === undefined || v < 0 ? '' : String(v))

function pick(id: unknown): void {
  group.value = typeof id === 'number' ? id : null
  const g = selected.value
  for (const w of WINDOWS) {
    values[w] = shown(g?.[FIELD[w]])
    delete errors[w]
  }
  formError.value = ''
}

watch(
  () => props.show,
  (open) => {
    if (!open) return
    dirty = false
    pick(ordered.value[0]?.id ?? null)
  },
  { immediate: true }
)

function requestClose(): void {
  if (submitting.value) return
  emit('close', dirty)
}

/** '' is unlimited (null); anything else a finite amount of at least 0; undefined when it is not one. */
function parse(s: string): number | null | undefined {
  const v = s.trim()
  if (v === '') return null
  const n = Number(v)
  return Number.isFinite(n) && n >= 0 ? n : undefined
}

async function submit(): Promise<void> {
  const g = selected.value
  if (submitting.value || !g) return
  formError.value = ''
  const patch: Partial<GroupLimits> = {}
  for (const w of WINDOWS) {
    delete errors[w]
    const v = parse(values[w])
    if (v === undefined) {
      errors[w] = t('billing.subs.quotaInvalid')
      continue
    }
    const was = g[FIELD[w]]
    const before = was === null || was === undefined || was < 0 ? null : was
    if (v !== before) patch[FIELD[w]] = v
  }
  if (Object.keys(errors).length > 0) return
  if (Object.keys(patch).length === 0) {
    toast.info(t('billing.subs.quotaUnchanged'))
    emit('close', dirty)
    return
  }
  submitting.value = true
  try {
    const saved = await updateGroupLimits(g.id, patch)
    toast.success(t('billing.subs.quotaSaved'))
    emit('done', saved)
  } catch (e) {
    formError.value = errorMessage(e)
    dirty = true
  } finally {
    submitting.value = false
  }
}
</script>
