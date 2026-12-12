<template>
  <div class="flex flex-col gap-4" data-test="plans-panel">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <p class="max-w-3xl text-body text-fg-muted">{{ t('billing.plans.intro') }}</p>
      <GxButton variant="primary" :disabled="busy || !!loadError" data-test="plan-add" @click="add">
        <template #icon><GxIcon name="plus" /></template>
        {{ t('billing.plans.add') }}
      </GxButton>
    </div>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="busy || loading" data-test="plan-table">
      <GxDataTable :columns="columns" :data="rows" :loading="loading && !plans.length" row-key="id">
        <template #cell-tier="{ row }">
          <span class="tabular-nums text-fg-muted" data-test="plan-row-tier">{{ (row as Row).rank }}</span>
        </template>
        <template #cell-name="{ row }">
          <span class="flex min-w-[120px] items-center gap-2">
            <span class="truncate font-medium text-fg" data-test="plan-row-name">{{ (row as Row).plan.name }}</span>
            <GxTag v-if="(row as Row).plan.disabled" tone="neutral" data-test="plan-row-disabled">{{ t('billing.plans.disabledTag') }}</GxTag>
            <GxTag v-else-if="(row as Row).plan.group_id === null" tone="warning" :title="t('billing.plans.notReadyHint')" data-test="plan-row-not-ready">{{ t('billing.plans.notReady') }}</GxTag>
          </span>
        </template>
        <template #cell-limits="{ row }">
          <span class="tabular-nums text-fg" data-test="plan-row-limits">{{ t('billing.subs.groupUnits', planLimitsParts((row as Row).plan, t('billing.subs.unlimited'))) }}</span>
        </template>
        <template #cell-holders="{ row }">
          <span class="block text-fg" data-test="plan-row-holders">
            <!-- The holders are 订购关系 filtered to the plan (active only); a plan without a group has none to show. -->
            <GxButton
              v-if="(row as Row).plan.group_id !== null && (row as Row).plan.active_subscriptions > 0"
              variant="link"
              size="sm"
              :title="t('billing.planSubs.showHolders')"
              data-test="plan-holders-link"
              @click="emit('showHolders', (row as Row).plan)"
            >
              {{ t('billing.plans.holders', { count: (row as Row).plan.active_subscriptions }) }}
            </GxButton>
            <template v-else>{{ t('billing.plans.holders', { count: (row as Row).plan.active_subscriptions }) }}</template>
          </span>
          <span v-if="(row as Row).plan.pending_downgrades" class="block text-caption text-fg-muted" data-test="plan-row-pending">{{ t('billing.plans.pending', { count: (row as Row).plan.pending_downgrades }) }}</span>
        </template>
        <template #cell-updated="{ row }">
          <span class="tabular-nums text-fg-muted" data-test="plan-row-updated">{{ formatDateTime((row as Row).plan.updated_at) }}</span>
        </template>
        <template #cell-actions="{ row }">
          <span class="flex items-center gap-1">
            <GxButton variant="text" size="sm" :disabled="busy || (row as Row).index === 0" :aria-label="t('billing.plans.moveUp')" :title="t('billing.plans.moveUp')" data-test="plan-up" @click="move((row as Row).index, -1)">
              <template #icon><GxIcon name="arrowUp" /></template>
            </GxButton>
            <GxButton variant="text" size="sm" :disabled="busy || (row as Row).index === plans.length - 1" :aria-label="t('billing.plans.moveDown')" :title="t('billing.plans.moveDown')" data-test="plan-down" @click="move((row as Row).index, 1)">
              <template #icon><GxIcon name="arrowDown" /></template>
            </GxButton>
            <GxButton variant="text" size="sm" :disabled="busy" :aria-label="t('billing.plans.edit')" :title="t('billing.plans.edit')" data-test="plan-edit" @click="edit((row as Row).plan)">
              <template #icon><GxIcon name="edit" /></template>
            </GxButton>
            <GxButton v-if="(row as Row).plan.disabled" variant="link" size="sm" :disabled="busy" data-test="plan-enable" @click="setDisabled((row as Row).plan, false)">{{ t('billing.plans.enable') }}</GxButton>
            <GxButton v-else variant="link" size="sm" :disabled="busy" data-test="plan-disable" @click="confirm = { kind: 'disable', plan: (row as Row).plan }">{{ t('billing.plans.disable') }}</GxButton>
            <GxButton v-if="(row as Row).plan.group_id === null" variant="link" size="sm" :disabled="busy" data-test="plan-delete" @click="confirm = { kind: 'delete', plan: (row as Row).plan }">{{ t('billing.plans.delete') }}</GxButton>
          </span>
        </template>
        <template #empty>
          <TableEmpty :error="loadError" :title="t('billing.plans.emptyTitle')" :description="t('billing.plans.empty')" :action-text="t('billing.plans.add')" @retry="load" @action="add" />
        </template>
      </GxDataTable>
    </div>

    <GxModal :show="!!form" :title="formTitle" size="md" @close="closeForm">
      <SubscriptionPlanForm v-if="form" v-model="form" :errors="errors" @submit="save" />
      <template #footer>
        <GxButton :disabled="saving" data-test="plan-back" @click="closeForm">{{ t('common.cancel') }}</GxButton>
        <GxButton type="submit" form="plan-form" variant="primary" :loading="saving" data-test="plan-save">{{ form?.id ? t('billing.plans.save') : t('billing.plans.create') }}</GxButton>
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
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import type { SubscriptionPlan } from '@/api/subscriptionPlans'
import { GxButton, GxConfirmDialog, GxDataTable, GxModal, GxTag, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { formatDateTime, TableEmpty } from '@/components/house'
import SubscriptionPlanForm from './SubscriptionPlanForm.vue'
import { planLimitsParts } from './subscriptionHelpers'
import { usePlanEditor } from './usePlanEditor'

/**
 * 套餐管理 of 套餐订购: the 套餐 dialog of 账单 & 充值 as a page (the same editor, usePlanEditor). The plans lowest tier
 * first, each with its quota, its holders (a link to them in 订购关系) and the members scheduled to move down to it;
 * a plan is created and edited in a dialog, moved up and down (the rank decides upgrade or downgrade), disabled
 * (its holders keep it) or, never served, deleted.
 */
const emit = defineEmits<{ (e: 'showHolders', plan: SubscriptionPlan): void }>()
const { t } = useI18n()

const { plans, loading, loadError, busy, form, saving, errors, confirm, formTitle, load, add, edit, save, move, setDisabled, confirmed } = usePlanEditor()
onMounted(load)

interface Row {
  id: number
  /** 1 is the lowest tier. */
  rank: number
  index: number
  plan: SubscriptionPlan
}
const rows = computed<Row[]>(() => plans.value.map((plan, index) => ({ id: plan.id, rank: index + 1, index, plan })))
const refreshing = computed(() => (loading.value || busy.value) && plans.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'tier', label: t('billing.plans.col.tier'), width: 72 },
  { key: 'name', label: t('billing.plans.col.name') },
  { key: 'limits', label: t('billing.plans.col.limits') },
  { key: 'holders', label: t('billing.plans.col.holders') },
  { key: 'updated', label: t('billing.plans.col.updated') },
  { key: 'actions', label: t('billing.plans.col.actions'), width: 240 }
])

function closeForm(): void {
  if (saving.value) return
  form.value = null
}
</script>
