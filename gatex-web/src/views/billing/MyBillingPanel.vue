<template>
  <div class="flex flex-col gap-4" data-test="my-billing">
    <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
      <div data-test="own-balance">
        <GxStatCard :title="t('billing.balance')" :value="account.data.value?.balance ?? '-'" :format-value="money" />
      </div>
      <div data-test="own-frozen">
        <GxStatCard :title="t('billing.frozen')" :value="account.data.value?.frozen ?? '-'" :format-value="money" />
      </div>
      <div data-test="own-consumption" class="relative">
        <GxStatCard :title="t('billing.consumption')" :value="usage.data.value?.total_actual_cost ?? '-'" :format-value="money" />
        <RouterLink to="/usage" class="absolute right-3 top-2 text-caption gx-link" data-test="to-usage">{{ t('billing.toUsage') }}</RouterLink>
      </div>
    </div>
    <p v-if="account.error.value || usage.error.value" class="flex items-center gap-2 text-body text-danger-500" data-test="cards-error">
      {{ account.error.value || usage.error.value }}
      <GxButton size="sm" data-test="cards-retry" @click="retryCards">{{ t('billing.retry') }}</GxButton>
    </p>

    <section class="rounded-lg border border-border bg-surface p-4" data-test="subscriptions">
      <h2 class="gx-card-title mb-2">{{ t('billing.subscriptions') }}</h2>
      <GxSkeleton v-if="subs.loading.value && !subs.data.value" height="40px" />
      <p v-else-if="subs.error.value" class="flex items-center gap-2 text-body text-danger-500" data-test="subscriptions-error">
        {{ subs.error.value }}
        <GxButton size="sm" data-test="subscriptions-retry" @click="subs.reload">{{ t('billing.retry') }}</GxButton>
      </p>
      <p v-else-if="!subs.data.value?.subscriptions.length" class="text-body text-fg-muted" data-test="subscriptions-empty">{{ t('billing.subscriptionsEmpty') }}</p>
      <ul v-else class="divide-y divide-border">
        <li v-for="s in subs.data.value.subscriptions" :key="s.id" class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 py-2 text-body" data-test="subscription-row">
          <span class="font-medium text-fg">{{ subscriptionGroupLabel(s.group_name) }}</span>
          <span class="flex flex-wrap gap-x-4 gap-y-1 tabular-nums text-fg-muted">
            <span v-for="w in windows(s)" :key="w.key">{{ w.label }} {{ formatMoney(w.used) }} / {{ formatMoney(w.limit) }}</span>
            <span v-if="s.expires_at">{{ t('billing.expires', { date: formatDay(s.expires_at) }) }}</span>
          </span>
          <span v-if="pendingFor(s.id)" class="w-full text-caption text-warning-700" data-test="subscription-change">{{ t('billing.planChange', { date: formatDay(pendingFor(s.id)!.effective_at), plan: planName(pendingFor(s.id)!.to_plan_id) }) }}</span>
        </li>
      </ul>
    </section>

    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('billing.kind')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('billing.kind')" :model-value="list.filters.kind" :options="kindOptions" :searchable="false" data-test="kind-filter" @update:model-value="(v) => list.apply({ kind: v as KindFilter })" />
        </template>
      </QueryField>
    </QueryFilter>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="own-transfers">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-created_at="{ row }"><span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span></template>
        <template #cell-kind="{ row }">{{ transferKindLabel(row.kind, t, te) }}</template>
        <template #cell-amount="{ row }">
          <span :class="['tabular-nums', row.direction === 'in' ? 'text-success-700' : 'text-fg']" :data-direction="row.direction" data-test="transfer-amount">
            {{ row.direction === 'in' ? '+' : '-' }}{{ formatMoney(row.amount, 4) }}
          </span>
        </template>
        <template #cell-counterparty="{ row }">
          <!-- The platform administrator sees every side and can name it; a member's view is masked by the server. -->
          <PartyCell v-if="session.isPlatformAdmin" :id="otherSide(row as OwnTransfer)" :who="who" />
          <template v-else>{{ counterparty(row as OwnTransfer) }}</template>
        </template>
        <template #cell-notes="{ row }"><span data-test="transfer-note">{{ transferNote(row.notes, t) }}</span></template>
        <template #empty>
          <TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('billing.transfersEmpty')" @retry="list.reload" @reset="list.reset()" />
        </template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { subscriptionGroupLabel } from '@/utils/groupLabel'
import { RouterLink } from 'vue-router'
import type { ResolvedNativeUser } from '@/api/admin'
import { ownAccount, ownTransfers, subscriptionSummary, type OwnTransfer, type SubscriptionItem } from '@/api/billing'
import { listTeamPlans, myPlanChange, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { sharePlanNames } from '@/composables/planNames'
import { getUsageStats } from '@/api/usageRecords'
import { GxButton, GxDataTable, GxPagination, GxSelect, GxSkeleton, GxStatCard, type Column } from '@/components/base'
import { formatDate, formatDateTime, formatDay, formatMoney, QueryField, QueryFilter, TableEmpty } from '@/components/house'
import { enumField } from '@/composables/listFields'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { createNativeResolver } from '@/composables/nativeUsers'
import { useListPage } from '@/composables/useListPage'
import { useSessionStore } from '@/stores/session'
import { TRANSFER_KINDS, transferKindLabel, transferNote } from '@/views/team/transferNotes'
import PartyCell from './PartyCell.vue'

/**
 * 我的账单: the own balance and hold (upstream `GET /auth/me`), what was spent in the last 30 days (the
 * numbers 调用明细 shows, not a second tally), the active subscriptions (read only) and the own ledger: the
 * quota received and the quota taken back. There is no top-up here: a member's balance comes from the team.
 */
const { t, te } = useI18n()
const session = useSessionStore()

const KINDS = TRANSFER_KINDS
type KindFilter = (typeof KINDS)[number] | ''

const account = useAsyncResource((signal) => ownAccount(signal))
const usage = useAsyncResource((signal) => {
  const today = new Date()
  const from = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 29)
  return getUsageStats({ start_date: formatDate(from), end_date: formatDate(today) }, signal)
})
const subs = useAsyncResource((signal) => subscriptionSummary(signal))

/**
 * The plans (names; best effort: without them a plan's subscription reads 订阅套餐) and the member's own
 * scheduled downgrade, shown on the subscription it replaces.
 */
const plans = ref<SubscriptionPlan[]>([])
const change = useAsyncResource(async (signal) => {
  const [list, pending] = await Promise.all([listTeamPlans(signal).catch(() => null), myPlanChange(signal).catch(() => null)])
  if (list) {
    plans.value = list
    sharePlanNames(list)
  }
  return pending
})
const pendingFor = (subId: number) => (change.data.value && change.data.value.from_subscription_id === subId ? change.data.value : null)
const planName = (id: number): string => plans.value.find((p) => p.id === id)?.name ?? `#${id}`
const retryCards = () => {
  if (account.error.value) void account.reload()
  if (usage.error.value) void usage.reload()
}
const money = (v: number | string): string => (typeof v === 'number' ? formatMoney(v) : '-')

const windows = (s: SubscriptionItem) =>
  (
    [
      ['daily', s.daily_used_usd, s.daily_limit_usd],
      ['weekly', s.weekly_used_usd, s.weekly_limit_usd],
      ['monthly', s.monthly_used_usd, s.monthly_limit_usd]
    ] as const
  )
    // A window the group sets no limit for is not listed (upstream leaves the field out).
    .filter(([, , limit]) => (limit ?? 0) > 0)
    .map(([key, used, limit]) => ({ key, label: t(`billing.window.${key}`), used: used ?? 0, limit: limit ?? 0 }))

/** Native id -> who it is (platform administrator only: the resolver is theirs; one request per page). */
const who = ref(new Map<number, ResolvedNativeUser>())
const resolver = createNativeResolver()

async function lookUp(items: OwnTransfer[]): Promise<void> {
  if (!session.isPlatformAdmin) return
  try {
    const found = await resolver.resolve(items.map(otherSide))
    const next = new Map(who.value)
    for (const [id, r] of found) if (r) next.set(id, r)
    who.value = next
  } catch {
    // Best effort: the neutral "账号 #id" stays.
  }
}

const list = useListPage({
  fields: { kind: enumField(KINDS) },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await ownTransfers({ kind: filters.kind, page, page_size: pageSize }, signal)
    void lookUp(res.items)
    return { items: res.items, total: res.total }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)
const kindOptions = computed(() => [{ value: '', label: t('billing.allKinds') }, ...KINDS.map((k) => ({ value: k, label: transferKindLabel(k, t, te) }))])

const columns = computed<Column[]>(() => [
  { key: 'created_at', label: t('billing.col.time') },
  { key: 'kind', label: t('billing.col.kind') },
  { key: 'amount', label: t('billing.col.amount') },
  { key: 'counterparty', label: t('billing.col.counterparty') },
  { key: 'notes', label: t('billing.col.notes') }
])

/**
 * The other side of a row: the sender of what came in, the receiver of what went out. A masked side (outside
 * the member's reach) is "团队外账号"; an account the page cannot name is "账号 #id" (a member may not look
 * other people up); no side at all (a mint has no sender, a deduct no receiver: the money left the system) is "-".
 */
const otherSide = (r: OwnTransfer): number | null => (r.direction === 'in' ? r.from : r.to)

function counterparty(r: OwnTransfer): string {
  const id = otherSide(r)
  const external = r.direction === 'in' ? r.from_external : r.to_external
  if (id === null && external) {
    // Masked, but the server may still say who: "name · role", or the role alone.
    const name = (r.direction === 'in' ? r.from_name : r.to_name) || ''
    const role = (r.direction === 'in' ? r.from_role : r.to_role) || ''
    const roleText = role && te(`role.${role}`) ? t(`role.${role}`) : ''
    if (name && roleText) return `${name} · ${roleText}`
    if (roleText) return roleText
    return t('team.transfers.external')
  }
  if (id === null) return '-'
  return t('team.transfers.unknownAccount', { id })
}
</script>
