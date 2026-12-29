<template>
  <div class="flex flex-col gap-4" data-test="balance-overview">
    <QueryFilter @search="list.search" @reset="list.reset(['team'])">
      <QueryField :label="t('team.members.team')">
        <template #default="{ id }">
          <TeamPicker :id="id" :model-value="teamId" :teams="scope.teams.value" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
        </template>
      </QueryField>
      <QueryField label-hidden>
        <template #default="{ id }">
          <label class="gx-check-label h-ctl">
            <input :id="id" type="checkbox" :checked="list.filters.subtree" class="gx-checkbox" data-test="subtree" @change="list.apply({ subtree: ($event.target as HTMLInputElement).checked })" />
            {{ t('team.members.subtreeHint') }}
          </label>
        </template>
      </QueryField>
    </QueryFilter>

    <!-- The sum of the whole scope: it does not move with the page. -->
    <div v-if="totals" class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5" :class="refreshing && 'opacity-60'" data-test="balance-totals">
      <GxStatCard data-test="total-balance" :title="t('billing.col.balance')" :value="totals.balance" :format-value="money" />
      <GxStatCard data-test="total-frozen" :title="t('billing.col.frozen')" :value="totals.frozen" :format-value="money" />
      <GxStatCard data-test="total-members" :title="t('billing.col.members')" :value="totals.members" />
      <GxStatCard data-test="total-negative" :title="t('billing.col.negative')" :value="totals.negative" />
      <GxStatCard data-test="total-removed" :title="t('billing.col.removed')" :value="totals.removed_with_balance" />
    </div>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="balance-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" :row-key="(r: TeamBalance) => r.team.id">
        <template #cell-team="{ row }">
          <p class="truncate font-medium text-fg">{{ (row as TeamBalance).team.name }}</p>
          <p class="truncate text-caption text-fg-muted">{{ (row as TeamBalance).team.code }}</p>
        </template>
        <template #cell-member_count="{ row }"><span class="tabular-nums">{{ (row as TeamBalance).member_count }}</span></template>
        <template #cell-balance_total="{ row }"><span class="tabular-nums">{{ formatMoney((row as TeamBalance).balance_total) }}</span></template>
        <template #cell-frozen_total="{ row }"><span class="tabular-nums">{{ formatMoney((row as TeamBalance).frozen_total) }}</span></template>
        <template #cell-negative_count="{ row }">
          <span :class="['tabular-nums', (row as TeamBalance).negative_count > 0 && 'text-danger-500']" data-test="row-negative">{{ (row as TeamBalance).negative_count }}</span>
        </template>
        <template #cell-removed_with_balance="{ row }">
          <span :class="['tabular-nums', (row as TeamBalance).removed_with_balance > 0 && 'text-warning-700']" data-test="row-removed">{{ (row as TeamBalance).removed_with_balance }}</span>
        </template>
        <template #cell-actions="{ row }">
          <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
          <div class="flex items-center justify-start gap-1">
            <GxButton variant="text" size="sm" :aria-label="t('billing.overview.transfers')" :title="t('billing.overview.transfers')" data-test="row-transfers" @click="opened = (row as TeamBalance).team">
              <template #icon><GxIcon name="wallet" /></template>
            </GxButton>
          </div>
        </template>
        <template #empty><TableEmpty :error="list.error.value" :title="t('billing.overview.empty')" @retry="list.reload" /></template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <!-- The server's team ledger covers the team and every team below it, whatever 含下级 says here. -->
    <TransfersDrawer :show="!!opened" :member-id="null" :team-id="opened?.id ?? null" :team-name="opened?.name ?? ''" :title="t('billing.overview.transfersTitle')" :native-label="noLabel" @close="opened = null" />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { teamBalances, type BalanceTeam, type BalanceTotals, type TeamBalance } from '@/api/billing'
import { GxButton, GxDataTable, GxPagination, GxStatCard, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { formatMoney, QueryField, QueryFilter, TableEmpty, TeamPicker } from '@/components/house'
import { boolField, idField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import TransfersDrawer from '@/views/team/TransfersDrawer.vue'

/**
 * 余额总览: one row per team of the scope (the members of the team itself), plus the totals of the whole scope.
 * A team administrator picks a team of their subtree, the platform administrator any team (the root to begin with).
 */
const props = withDefaults(defineProps<{ /** 含下级 is on until it is switched off (the platform-wide view starts from the root and shows every team). */ defaultSubtree?: boolean }>(), { defaultSubtree: false })
const { t } = useI18n()
const session = useSessionStore()
const scope = useTeamScope()

const ownTeamId = computed(() => session.member?.team.id ?? 0)

const list = useListPage({
  fields: { team: idField(), subtree: boolField(props.defaultSubtree) },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await teamBalances(filters.team ?? ownTeamId.value, { subtree: filters.subtree, page, page_size: pageSize }, signal)
    return { items: res.items, total: res.total, extra: res.totals }
  }
})

const teamId = computed(() => list.applied.value.team ?? ownTeamId.value)
const onTeam = (id: number | null) => list.apply({ team: id === null || id === ownTeamId.value ? null : id })
const totals = computed<BalanceTotals | null>(() => list.extra.value)
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)
const money = (v: number | string): string => formatMoney(Number(v))

const columns = computed<Column[]>(() => [
  { key: 'team', label: t('billing.col.team') },
  { key: 'member_count', label: t('billing.col.members') },
  { key: 'balance_total', label: t('billing.col.balance') },
  { key: 'frozen_total', label: t('billing.col.frozen') },
  { key: 'negative_count', label: t('billing.col.negative') },
  { key: 'removed_with_balance', label: t('billing.col.removed') },
  { key: 'actions', label: t('billing.col.actions'), width: 80 }
])

/** The team whose ledger is open (the same drawer as under 团队管理, without a member). */
const opened = ref<BalanceTeam | null>(null)
const noLabel = (): string | null => null
</script>
