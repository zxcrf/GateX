<template>
  <div class="flex flex-col gap-4" data-test="leftovers">
    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="leftovers-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="member_id">
        <template #cell-person="{ row }">
          <p class="truncate text-fg">{{ (row as Leftover).person.display_name || (row as Leftover).person.email }}</p>
          <p v-if="(row as Leftover).person.display_name" class="truncate text-caption text-fg-muted">{{ (row as Leftover).person.email }}</p>
        </template>
        <template #cell-team="{ row }">
          <span class="flex items-center gap-2">
            {{ (row as Leftover).team.name }}
            <GxStatusBadge v-if="(row as Leftover).team.deleted" status="warning" :label="t('billing.leftovers.teamDeleted')" />
          </span>
        </template>
        <template #cell-state="{ row }">
          <span class="flex flex-wrap items-center gap-2">
            <GxStatusBadge status="error" :label="t('team.memberStatus.removed')" />
            <GxStatusBadge v-if="(row as Leftover).claimed" status="warning" :label="t('billing.leftovers.claimed')" data-test="claimed" />
          </span>
        </template>
        <template #cell-balance="{ row }"><span class="tabular-nums" data-test="row-balance">{{ formatMoney((row as Leftover).balance, 4) }}</span></template>
        <template #cell-frozen="{ row }"><span class="tabular-nums" data-test="row-frozen">{{ formatMoney((row as Leftover).frozen, 4) }}</span></template>
        <template #cell-actions="{ row }">
          <div class="flex flex-wrap items-center justify-start gap-2">
            <!-- A hold that has not settled blocks the settling: say why instead of a dead button. -->
            <span v-if="(row as Leftover).frozen !== 0" class="max-w-[200px] text-caption text-fg-muted" data-test="settle-blocked">{{ t('billing.leftovers.frozenBlocked') }}</span>
            <!-- AIStack DataTableActions: an icon-only text button, its label the tooltip -->
            <GxButton v-else-if="(row as Leftover).balance !== 0" variant="text" size="sm" :loading="busy === (row as Leftover).member_id" :disabled="busy !== 0" :aria-label="t('billing.leftovers.settle')" :title="t('billing.leftovers.settle')" data-test="settle" @click="ask = row as Leftover">
              <template #icon><GxIcon name="success" /></template>
            </GxButton>
            <!-- An unfinished purge, or a row left behind by a deleted team with nothing to settle, is finished by deleting again or by the reconcile run, not by settling. -->
            <span v-if="finishHint(row as Leftover)" class="flex max-w-[260px] flex-col items-start gap-1 text-caption text-fg-muted" data-test="claimed-hint">
              {{ t('billing.leftovers.claimedHint') }}
              <span class="flex gap-3">
                <RouterLink to="/platform/users" class="gx-link">{{ t('billing.leftovers.goUsers') }}</RouterLink>
                <RouterLink to="/platform/system" class="gx-link">{{ t('billing.leftovers.goSystem') }}</RouterLink>
              </span>
            </span>
          </div>
        </template>
        <template #empty><TableEmpty :error="list.error.value" :title="t('billing.leftovers.empty')" @retry="list.reload" /></template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <GxConfirmDialog
      :show="!!ask"
      :title="t('house.outcome.settle')"
      :message="ask ? t(ask.balance < 0 ? 'house.outcome.settleNegative' : 'house.outcome.settleMessage', { name: ask.person.email, amount: formatMoney(Math.abs(ask.balance), 4) }) : ''"
      :confirm-text="t('house.outcome.settle')"
      :cancel-text="t('common.cancel')"
      @confirm="settle"
      @cancel="ask = null"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { listLeftovers, type Leftover } from '@/api/billing'
import { GxButton, GxConfirmDialog, GxDataTable, GxPagination, GxStatusBadge, useToast, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { formatMoney, TableEmpty } from '@/components/house'
import { useListPage } from '@/composables/useListPage'
import { settleHeld } from '@/views/platform/settle'

/**
 * 余留: removed members (any team, deleted ones too) whose upstream row still holds a balance or a hold, or
 * whose purge did not finish. A balance is settled here (the same call and the same confirmation as in the
 * outcome dialog of a refused deletion); an unfinished purge is pointed at the page that finishes it.
 */
const { t } = useI18n()
const toast = useToast()

const list = useListPage({
  fields: {},
  fetch: async ({ page, pageSize, signal }) => {
    const res = await listLeftovers({ page, page_size: pageSize }, signal)
    return { items: res.items, total: res.total }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'person', label: t('billing.col.person') },
  { key: 'team', label: t('billing.col.team') },
  { key: 'state', label: t('billing.col.state') },
  { key: 'balance', label: t('billing.col.balance') },
  { key: 'frozen', label: t('billing.col.frozen') },
  { key: 'actions', label: t('billing.col.actions'), width: 80 }
])

/** The server lists a removed member for an unfinished purge, a balance, a hold, or a deleted team (store/leftovers.go). */
const finishHint = (r: Leftover): boolean => r.claimed || (r.team.deleted && r.balance === 0 && r.frozen === 0)

const ask = ref<Leftover | null>(null)
/** The member id being settled (0 = none). */
const busy = ref(0)

async function settle(): Promise<void> {
  const row = ask.value
  ask.value = null
  if (!row || busy.value) return
  busy.value = row.member_id
  try {
    try {
      toast.success(await settleHeld(row))
    } catch (e) {
      toast.error(errorMessage(e))
    }
    // Settled or refused: the list shows what is true now. The other rows stay locked until it does,
    // so nobody settles a row from a list that is about to change.
    await list.reload()
  } finally {
    busy.value = 0
  }
}
</script>
