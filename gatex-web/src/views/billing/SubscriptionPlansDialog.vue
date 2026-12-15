<template>
  <GxModal :show="show" :title="form ? formTitle : t('billing.plans.title')" size="lg" @close="requestClose">
    <!-- A plan's name and quota. -->
    <SubscriptionPlanForm v-if="form" v-model="form" :errors="errors" @submit="save" />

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
import { watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { SubscriptionPlan } from '@/api/subscriptionPlans'
import { GxButton, GxConfirmDialog, GxModal, GxSkeleton, GxTag } from '@/components/base'
import { GxIcon } from '@/components/icons'
import SubscriptionPlanForm from './SubscriptionPlanForm.vue'
import { planLimitsParts } from './subscriptionHelpers'
import { usePlanEditor } from './usePlanEditor'

/**
 * 套餐: the subscription plans (Plus, Pro, Max …), lowest tier first. Every plan serves the same model catalog;
 * they differ only in the daily, weekly and monthly quota (yuan; empty is no limit, a limit is more than 0). The
 * order is the rank, which decides whether an assignment is an upgrade (now) or a downgrade (at the end of the
 * term). A plan that was never served (no group yet) can be deleted; one that was is disabled instead (its
 * holders keep it, it is no longer assigned). `changed` after every write: the page reads the plans again.
 * The same editor (usePlanEditor) is the 套餐管理 tab of 套餐订购.
 */
const props = defineProps<{ show: boolean }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed', plans: SubscriptionPlan[]): void }>()
const { t } = useI18n()

const { plans, loading, loadError, busy, form, saving, errors, confirm, formTitle, load, restart, add, edit, save, move, setDisabled, confirmed } = usePlanEditor((next) => emit('changed', next))

watch(
  () => props.show,
  (open) => {
    if (open) restart()
  },
  { immediate: true }
)

function requestClose(): void {
  if (saving.value || busy.value) return
  emit('close')
}
</script>
