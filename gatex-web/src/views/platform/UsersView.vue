<template>
  <Page fill>
    <!-- AIStack /admin/users: four figures above the toolbar (the list total; the balance figures of the current page). -->
    <div class="grid grid-cols-2 gap-4 lg:grid-cols-4" :class="refreshing && 'opacity-60'" data-test="user-stats">
      <MetricCard data-test="stat-total" :title="t('platform.users.stats.total')" :value="statsReady ? list.total.value.toLocaleString() : '-'" icon="group" />
      <MetricCard data-test="stat-balance" :title="t('platform.users.stats.balance')" :value="statsReady ? formatMoney(stats.balance, 4) : '-'" icon="wallet" />
      <MetricCard data-test="stat-funded" :title="t('platform.users.stats.funded')" :value="statsReady ? stats.funded.toLocaleString() : '-'" icon="addCircle" />
      <MetricCard data-test="stat-debt" :title="t('platform.users.stats.debt')" :value="statsReady ? stats.debt.toLocaleString() : '-'" icon="subtractCircle" />
    </div>

    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('platform.users.keyword')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('platform.users.keywordPlaceholder')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('platform.users.status')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('platform.users.status')" :model-value="list.filters.status" :options="statusOptions" :searchable="false" @update:model-value="(v) => list.apply({ status: v as StatusFilter })" />
        </template>
      </QueryField>
      <template #extra>
        <GxButton variant="primary" data-test="user-create" @click="createOpen = true">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('platform.users.create') }}
        </GxButton>
      </template>
    </QueryFilter>

    <Pane>
      <RowActionsProvider>
        <div class="flex min-h-0 max-h-full flex-col overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="users-table">
        <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
          <!-- AIStack 用户 column: a round avatar and the name (the e-mail when there is none); 联系方式 carries the e-mail. -->
          <template #cell-user="{ row }">
            <div class="flex min-w-0 items-center gap-3">
              <span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-brand-50 text-brand-600" data-test="user-avatar"><GxIcon name="human" /></span>
              <span class="min-w-0 truncate font-medium text-fg" data-test="user-name">{{ row.display_name || row.email.split('@')[0] }}</span>
            </div>
          </template>
          <template #cell-email="{ row }"><span data-test="user-email">{{ row.email }}</span></template>
          <template #cell-status="{ row }">
            <div class="flex flex-wrap items-center gap-2">
              <!-- A person who is in no team yet is "disabled" on the server with the reason no_team: shown as what it is, not as 已停用. -->
              <GxStatusBadge v-if="row.status !== 'active' && row.disabled_reason === 'no_team'" status="inactive" :label="t('platform.users.noTeam')" data-test="no-team" />
              <template v-else>
                <GxStatusBadge :status="row.status === 'active' ? 'active' : 'error'" :label="t(`platform.users.state.${row.status}`)" data-test="user-state" />
                <span v-if="row.disabled_reason" class="text-caption text-fg-muted" data-test="disabled-reason">{{ reasonText(row.disabled_reason) }}</span>
              </template>
              <GxStatusBadge v-if="row.must_change_password" status="warning" :label="t('platform.users.mustChange')" data-test="must-change" />
            </div>
          </template>
          <template #cell-membership_count="{ row }"><span class="tabular-nums" data-test="membership-count">{{ (row as PersonListItem).membership_count }}</span></template>
          <!-- The sum over the person's live memberships (each is its own upstream account); four decimals, as every balance column. -->
          <template #cell-balance="{ row }">
            <span class="tabular-nums" data-test="user-balance">{{ typeof (row as PersonListItem).balance === 'number' ? formatMoney((row as PersonListItem).balance, 4) : '-' }}</span>
          </template>
          <template #cell-last_login_at="{ row }">
            <span v-if="row.last_login_at" class="tabular-nums">{{ formatDateTime(row.last_login_at) }}</span>
            <span v-else class="text-fg-muted">{{ t('team.members.neverLoggedIn') }}</span>
          </template>
          <template #cell-actions="{ row }">
            <RowActions :inline="{ key: 'memberships', label: t('platform.users.memberships'), icon: 'group' }" :items="menuItems(row)" :handler="(k) => onAction(k, row)" />
          </template>
          <template #empty>
            <TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('platform.users.empty')" @retry="list.reload" @reset="list.reset()" />
          </template>
        </GxDataTable>
        <GxPagination v-if="list.total.value > 0" class="shrink-0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
        </div>
      </RowActionsProvider>
    </Pane>

    <OutcomeDialog :state="outcome.state.value" @close="outcome.close" />
    <PersonMembershipsDrawer :show="drawer.open" :person="drawer.row" @close="drawer.open = false" @changed="list.reload" />
    <BalanceDialog
      :show="balance.open"
      :mode="balance.mode"
      :member-id="null"
      :label="balance.person?.email ?? ''"
      :memberships="balance.memberships"
      top-up
      @close="balance.open = false"
      @done="onBalanceDone"
    />
    <TransfersDrawer
      :show="history.open"
      :member-id="null"
      :team-id="null"
      team-name=""
      :title="t('platform.users.balanceHistoryTitle', { name: history.person?.email ?? '' })"
      :memberships="history.memberships"
      :native-label="historyLabel"
      @close="history.open = false"
    />
    <LimitsDialog
      :show="limits.open"
      :member-id="null"
      :label="limits.person?.email ?? ''"
      :memberships="limits.memberships"
      @close="limits.open = false"
      @saved="limits.open = false"
    />
    <UserCreateDialog :show="createOpen" @close="createOpen = false" @created="onCreated" />

    <OneTimeSecretDialog
      :show="!!secret"
      :title="t('platform.users.secretTitle')"
      :warning="t('platform.users.secretWarning')"
      :value="secret?.value ?? ''"
      :copy-label="t('team.members.copyPassword')"
      :items="secret?.items"
      @done="secret = null"
    />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { deleteUser, forceLogoutPerson, listPersonMemberships, listUsers, resetUserPassword, setUserStatus } from '@/api/admin'
import { errorMessage } from '@/api/errors'
import type { CreateMemberResult, MemberView, PersonInfo, PersonListItem } from '@/api/types'
import { GxButton, GxDataTable, GxInput, GxPagination, GxSelect, GxStatusBadge, useToast, type Column } from '@/components/base'
import {
  formatDateTime, formatMoney, MetricCard, OneTimeSecretDialog, OutcomeDialog, Page, Pane, provideOutcome, QueryField, QueryFilter, RowActions, RowActionsProvider, TableEmpty, type KeyValueItem, type RowMenuItem
} from '@/components/house'
import { GxIcon } from '@/components/icons'
import { enumField, textField } from '@/composables/listFields'
import { createNativeResolver } from '@/composables/nativeUsers'
import { useListPage } from '@/composables/useListPage'
import { useSessionStore } from '@/stores/session'
import BalanceDialog from '@/views/team/BalanceDialog.vue'
import LimitsDialog from '@/views/team/LimitsDialog.vue'
import TransfersDrawer from '@/views/team/TransfersDrawer.vue'
import PersonMembershipsDrawer from './PersonMembershipsDrawer.vue'
import { heldLabels, settleHeld } from './settle'
import UserCreateDialog from './UserCreateDialog.vue'
import { pageBalanceStats } from './userStats'

const { t, te } = useI18n()
const toast = useToast()
const session = useSessionStore()
const outcome = provideOutcome()

const STATUSES = ['active', 'disabled'] as const
type StatusFilter = (typeof STATUSES)[number] | ''

const list = useListPage({
  fields: { search: textField('', { maxLength: 100 }), status: enumField(STATUSES) },
  // Server side: search (e-mail / name substring), status, page, page_size.
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listUsers({ page, page_size: pageSize, search: filters.search.trim(), status: filters.status }, signal)
    return { items: res.items, total: res.total }
  }
})

const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

/** No figures before the first load and after a failed one (the list is then empty, not zero). */
const statsReady = computed(() => !initialLoading.value && !list.error.value)
const stats = computed(() => pageBalanceStats(list.items.value))
const columns = computed<Column[]>(() => [
  { key: 'user', label: t('platform.users.col.user') },
  { key: 'email', label: t('platform.users.col.contact') },
  { key: 'status', label: t('team.members.status') },
  { key: 'membership_count', label: t('platform.users.membershipCount'), class: 'text-right' },
  { key: 'balance', label: t('platform.users.balance'), class: 'text-right' },
  { key: 'last_login_at', label: t('team.members.lastLogin') },
  { key: 'actions', label: t('team.col.actions'), width: 80 }
])

const statusOptions = computed(() => [{ value: '', label: t('keys.filter.all') }, ...STATUSES.map((s) => ({ value: s, label: t(`platform.users.state.${s}`) }))])
const reasonText = (r: string): string => (te(`platform.users.reason.${r}`) ? t(`platform.users.reason.${r}`) : r)

/**
 * The signed-in platform administrator's own person: the server refuses to disable a platform-admin holder
 * (409 GATEX_PLATFORM_ADMIN_HOLDER). Reset password and forced logout are allowed (they end the administrator's own sessions).
 */
const isSelf = (row: PersonInfo) => row.id === session.gatex?.user.id

function menuItems(row: PersonListItem): RowMenuItem[] {
  const self = isSelf(row)
  const active = row.status === 'active'
  const reason = self ? t('platform.users.selfLocked') : undefined
  // A person without a team is "disabled" only because there is nothing to sign in to: enabling is not the
  // way out (the server keeps the reason), joining a team is.
  const noTeam = !active && row.disabled_reason === 'no_team'
  // Money goes to / comes from one membership (its own upstream account): none left, nothing to pick.
  const noAccount = row.membership_count === 0 ? t('platform.users.noTeamBalance') : undefined
  return [
    { key: 'topUp', label: t('platform.users.topUp'), icon: 'addCircle', disabled: !!noAccount, title: noAccount },
    { key: 'deduct', label: t('platform.users.deduct'), icon: 'subtractCircle', disabled: !!noAccount, title: noAccount },
    // Removed memberships keep their ledger: the history is always there to read.
    { key: 'balanceHistory', label: t('platform.users.balanceHistory'), icon: 'history' },
    // 并发、每分钟请求数和平台费用限额, per membership (each is its own upstream account).
    { key: 'limits', label: t('limits.menu'), icon: 'clock', disabled: !!noAccount, title: noAccount },
    { key: 'sep0', label: '', divider: true },
    {
      key: 'reset',
      label: t('platform.users.resetPassword'),
      icon: 'key',
      confirm: { title: t('platform.users.resetPassword'), message: t('platform.users.resetMessage', { name: row.email }) }
    },
    {
      key: 'logout',
      label: t('team.members.forceLogout'),
      icon: 'logoutRight',
      confirm: { title: t('team.members.forceLogout'), message: t('platform.users.logoutMessage', { name: row.email }) }
    },
    {
      key: 'status',
      label: active ? t('team.members.disable') : t('team.members.enable'),
      icon: active ? 'stop' : 'play',
      disabled: self || noTeam,
      title: noTeam ? t('platform.users.noTeamEnable') : reason,
      confirm: {
        title: active ? t('team.members.disable') : t('team.members.enable'),
        message: active ? t('platform.users.disableMessage', { name: row.email }) : t('team.members.enableMessage', { name: row.email })
      }
    },
    { key: 'sep', label: '', divider: true },
    {
      // The server decides whether it can be done (memberships left, balance held, a platform-admin holder).
      key: 'delete',
      label: t('platform.users.delete'),
      icon: 'trash',
      danger: true,
      disabled: self,
      title: reason,
      confirm: { title: t('platform.users.delete'), message: t('platform.users.deleteMessage', { name: row.email }) }
    }
  ]
}

const createOpen = ref(false)
const resolver = createNativeResolver()
function onCreated(res: CreateMemberResult, pending: boolean): void {
  createOpen.value = false
  if (res.temp_password) secret.value = { value: res.temp_password, items: [{ key: 'email', label: t('team.members.email'), value: res.person.email }] }
  outcome.done(pending ? { warning: { reason: 'GATEX_PROJECTION_PENDING', message: '' } } : {}, t('platform.users.created'))
  void list.reload()
}

const drawer = reactive<{ open: boolean; row: PersonInfo | null }>({ open: false, row: null })

/* ---- 充值 / 扣减余额 / 余额记录: on one of the person's memberships (GET /gatex/admin/users/:id/memberships) ---- */
const balance = reactive<{ open: boolean; mode: 'mint' | 'deduct'; person: PersonInfo | null; memberships: MemberView[] }>({ open: false, mode: 'mint', person: null, memberships: [] })
const history = reactive<{ open: boolean; person: PersonInfo | null; memberships: MemberView[] }>({ open: false, person: null, memberships: [] })
const limits = reactive<{ open: boolean; person: PersonInfo | null; memberships: MemberView[] }>({ open: false, person: null, memberships: [] })
let membershipsSeq = 0

/** The person's memberships, or null when another row was clicked meanwhile (its answer wins). */
async function membershipsOf(row: PersonInfo): Promise<MemberView[] | null> {
  const seq = ++membershipsSeq
  const ms = await listPersonMemberships(row.id)
  return seq === membershipsSeq ? ms : null
}

/** A party of the history that is one of the person's own accounts: the e-mail and the team. */
const historyLabel = (nativeId: number): string | null => {
  const m = history.memberships.find((x) => x.native_user_id === nativeId)
  return m ? `${history.person?.email ?? ''}（${m.team.name}）` : null
}

async function onBalanceDone() {
  balance.open = false
  await list.reload()
}
/** The one-time temporary password; dropped when the administrator confirms. */
const secret = ref<{ value: string; items: KeyValueItem[] } | null>(null)

async function onAction(key: string, row: PersonListItem): Promise<void> {
  try {
    if (key === 'memberships') {
      drawer.row = row
      drawer.open = true
    } else if (key === 'topUp' || key === 'deduct') {
      const ms = await membershipsOf(row)
      if (!ms) return
      Object.assign(balance, { mode: key === 'topUp' ? 'mint' : 'deduct', person: row, memberships: ms, open: true })
    } else if (key === 'limits') {
      const ms = await membershipsOf(row)
      if (!ms) return
      Object.assign(limits, { person: row, memberships: ms, open: true })
    } else if (key === 'balanceHistory') {
      const ms = await membershipsOf(row)
      if (!ms) return
      Object.assign(history, { person: row, memberships: ms, open: true })
    } else if (key === 'reset') {
      const res = await resetUserPassword(row.id)
      secret.value = { value: res.temp_password, items: [{ key: 'email', label: t('team.members.email'), value: row.email }] }
      await list.reload()
    } else if (key === 'logout') {
      try {
        const res = await forceLogoutPerson(row.id)
        toast.success(res.admin_row_untouched ? t('platform.users.loggedOutAdminRow') : t('platform.users.loggedOut'))
      } catch (e) {
        // 500 GATEX_LOGOUT_INCOMPLETE: failed[] says which memberships still hold credentials.
        outcome.failed(e, { title: t('platform.users.logoutIncomplete') })
      }
    } else if (key === 'status') {
      const next = row.status === 'active' ? 'disabled' : 'active'
      try {
        const res = await setUserStatus(row.id, next)
        toast.success(next === 'active' ? t('platform.users.enabled') : t('platform.users.disabled'))
        if (res.skipped_protected > 0) toast.info(t('team.toast.skippedProtected', { n: res.skipped_protected }))
      } catch (e) {
        toast.error(errorMessage(e))
      }
      // Applied, partly applied or refused: the list shows what is true now.
      await list.reload()
    } else if (key === 'delete') {
      try {
        await deleteUser(row.id)
        toast.success(t('platform.users.deleted'))
      } catch (e) {
        // 409 GATEX_PERSON_HAS_BALANCE (held[]: settle each row, then delete again) and 500
        // GATEX_PURGE_INCOMPLETE (failed[]) open the dialog; the other refusals are a translated toast.
        outcome.failed(e, {
          title: t('platform.users.deleteFailed'),
          heldLabels: (rows) => heldLabels(resolver, rows),
          settle: settleHeld,
          // The shared text of this reason speaks of a team; here it is a person's memberships.
          summary: (reason, n) => (reason === 'GATEX_PURGE_INCOMPLETE' ? t('platform.users.purgeIncomplete', { n }) : undefined)
        })
      }
      await list.reload()
    }
  } catch (e) {
    toast.error(errorMessage(e))
  }
}
</script>
