<template>
  <Page>
    <TeamTabs />
    <PageHeader>
      <template #scope>
        <div class="w-[260px] max-w-full">
          <TeamPicker id="members-team" :model-value="teamId" :teams="scope.teams.value" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
        </div>
      </template>
    </PageHeader>

    <QueryFilter @search="list.search" @reset="list.reset(['team'])">
      <QueryField :label="t('team.members.keyword')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('team.members.keywordPlaceholder')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('team.members.role')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('team.members.role')" :model-value="list.filters.role" :options="roleOptions" :searchable="false" @update:model-value="(v) => list.apply({ role: v as RoleFilter })" />
        </template>
      </QueryField>
      <QueryField :label="t('team.members.status')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('team.members.status')" :model-value="list.filters.status" :options="statusOptions" :searchable="false" @update:model-value="(v) => list.apply({ status: v as StatusFilter })" />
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
      <template #extra>
        <GxButton variant="primary" :disabled="scope.teams.value.length === 0" data-test="add-member" @click="addOpen = true">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('team.members.add') }}
        </GxButton>
      </template>
    </QueryFilter>

    <RowActionsProvider>
      <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="members-table">
        <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
          <template #cell-email="{ row }"><span class="font-medium text-fg">{{ row.person.email }}</span></template>
          <template #cell-name="{ row }">{{ row.person.display_name || '-' }}</template>
          <template #cell-team="{ row }">{{ row.team.name }}</template>
          <template #cell-role="{ row }"><GxStatusBadge :status="row.role === 'team_admin' ? 'error' : 'default'" :label="t(`role.${row.role}`)" /></template>
          <template #cell-status="{ row }">
            <GxStatusBadge :status="badge(displayStatus(row as MemberView))" :label="t(`team.memberStatus.${displayStatus(row as MemberView)}`)" />
          </template>
          <!-- Four decimals, as the removal confirmation states the amount: the two must read the same. -->
          <template #cell-balance="{ row }"><span class="tabular-nums" data-test="member-balance">{{ formatMoney(row.balance, 4) }}</span></template>
          <template #cell-last_login_at="{ row }">
            <span v-if="row.person.last_login_at" class="tabular-nums">{{ formatDateTime(row.person.last_login_at) }}</span>
            <span v-else class="text-fg-muted">{{ t('team.members.neverLoggedIn') }}</span>
          </template>
          <template #cell-actions="{ row }">
            <RowActions :inline="{ key: 'keys', label: t('team.members.viewKeys'), icon: 'key' }" :items="menuItems(row)" :handler="(k) => onAction(k, row)" />
          </template>
          <template #empty>
            <TableEmpty :error="list.error.value" :filtered="hasFilters" :title="t('team.members.empty')" @retry="list.reload" @reset="list.reset(['team'])" />
          </template>
        </GxDataTable>
        <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
      </div>
    </RowActionsProvider>

    <MemberAddDrawer :show="addOpen" :teams="scope.teams.value" :default-team-id="teamId" @close="addOpen = false" @added="onAdded" />
    <MemberKeysDrawer :show="keys.open" :member-id="keys.row?.id ?? null" :team-id="keys.row?.team.id ?? null" :label="keys.row?.person.email ?? ''" @close="keys.open = false" />
    <MemberRoleDialog :show="role.open" :member-id="role.row?.id ?? null" :label="role.row?.person.email ?? ''" :current="role.row?.role ?? 'team_member'" @close="role.open = false" @saved="onSaved(() => (role.open = false))" />
    <BalanceDialog :show="balance.open" :mode="balance.mode" :member-id="balance.row?.id ?? null" :label="balance.row?.person.email ?? ''" :member-balance="balance.row?.balance ?? null" @close="balance.open = false" @done="onBalanceDone" />
    <LimitsDialog :show="limits.open" :member-id="limits.row?.id ?? null" :label="limits.row?.person.email ?? ''" @close="limits.open = false" @saved="limits.open = false" />
    <TransfersDrawer :show="transfers.open" :member-id="transfers.row?.id ?? null" :team-id="transfers.row?.team_id ?? teamId" :team-name="transfers.row?.team.name ?? ''" :native-label="nativeLabel" @close="transfers.open = false" />

    <OneTimeSecretDialog
      :show="!!secret"
      :title="t('team.members.secretTitle')"
      :warning="t('team.members.secretWarning')"
      :value="secret?.value ?? ''"
      :copy-label="t('team.members.copyPassword')"
      :items="secret?.items"
      @done="secret = null"
    />
    <OutcomeDialog :state="outcome.state.value" @close="outcome.close" />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { forceLogoutMember, listMembers, removeMember, setMemberStatus } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { CreateMemberResult, MemberView } from '@/api/types'
import { GxButton, GxDataTable, GxInput, GxPagination, GxSelect, GxStatusBadge, useToast, type Column } from '@/components/base'
import {
  displayStatus, formatDateTime, formatMoney, OneTimeSecretDialog, OutcomeDialog, Page, PageHeader, provideOutcome, QueryField, QueryFilter, RowActions, RowActionsProvider,
  TableEmpty, TeamPicker, type KeyValueItem, type RowMenuItem
} from '@/components/house'
import { GxIcon } from '@/components/icons'
import { boolField, enumField, idField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import BalanceDialog from './BalanceDialog.vue'
import LimitsDialog from './LimitsDialog.vue'
import MemberAddDrawer from './MemberAddDrawer.vue'
import MemberKeysDrawer from './MemberKeysDrawer.vue'
import MemberRoleDialog from './MemberRoleDialog.vue'
import TeamTabs from './TeamTabs.vue'
import TransfersDrawer from './TransfersDrawer.vue'

const { t } = useI18n()
const toast = useToast()
const session = useSessionStore()
const outcome = provideOutcome()
const scope = useTeamScope()

const STATUSES = ['active', 'disabled', 'removed', 'all'] as const
const ROLES = ['team_admin', 'team_member'] as const
type StatusFilter = (typeof STATUSES)[number] | ''
type RoleFilter = (typeof ROLES)[number] | ''

const ownTeamId = computed(() => session.member?.team.id ?? 0)
const selfMemberId = computed(() => session.member?.member_id ?? 0)

const list = useListPage({
  fields: {
    team: idField(),
    subtree: boolField(),
    status: enumField(STATUSES),
    role: enumField(ROLES),
    search: textField('', { maxLength: 100 })
  },
  fetch: async ({ page, pageSize, filters, signal }) => {
    // Everything is server side: q (e-mail / name substring), role, status, subtree and paging.
    const res = await listMembers(
      filters.team ?? ownTeamId.value,
      { subtree: filters.subtree, status: filters.status, q: filters.search.trim(), role: filters.role, page, page_size: pageSize },
      signal
    )
    return { items: res.items, total: res.total }
  }
})

/** Filters of the bar (the team picker is not one: 重置 leaves it alone). */
const hasFilters = computed(() => {
  const a = list.applied.value
  return !!a.search || !!a.role || !!a.status || a.subtree
})
const teamId = computed(() => list.applied.value.team ?? ownTeamId.value)
const onTeam = (id: number | null) => list.apply({ team: id === null || id === ownTeamId.value ? null : id })

const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'email', label: t('team.members.email') },
  { key: 'name', label: t('team.members.name') },
  ...(list.applied.value.subtree ? [{ key: 'team', label: t('team.members.team') }] : []),
  { key: 'role', label: t('team.members.role') },
  { key: 'status', label: t('team.members.status') },
  { key: 'balance', label: t('team.members.balanceCol') },
  { key: 'last_login_at', label: t('team.members.lastLogin') },
  { key: 'actions', label: t('team.col.actions') }
])

const roleOptions = computed(() => [{ value: '', label: t('keys.filter.all') }, ...ROLES.map((r) => ({ value: r, label: t(`role.${r}`) }))])
const statusOptions = computed(() => [
  { value: '', label: t('team.members.statusDefault') },
  ...STATUSES.map((s) => ({ value: s, label: s === 'all' ? t('keys.filter.all') : t(`team.memberStatus.${s}`) }))
])

const badge = (s: string) => (s === 'active' ? 'active' : s === 'removed' ? 'error' : 'inactive')

/** E-mail of a NATIVE (upstream) user id among the loaded rows: transfer history keys its parties by native id. */
const nativeLabel = (nativeId: number): string | null => list.items.value.find((m) => m.native_user_id === nativeId)?.person.email ?? null

/** Why money cannot move to / from this member: only an active member takes part (the server refuses otherwise). */
const inactiveReason = (row: MemberView): string | undefined => (row.status === 'active' ? undefined : row.status === 'removed' ? t('team.members.removedRow') : t('team.members.inactiveRow'))

function menuItems(row: MemberView): RowMenuItem[] {
  const isSelf = row.id === selfMemberId.value
  const removed = row.status === 'removed'
  const blocked = isSelf ? (session.isPlatformAdmin ? t('team.members.platformSelf') : t('team.members.selfTarget')) : removed ? t('team.members.removedRow') : undefined
  const active = row.status === 'active'
  const items: RowMenuItem[] = [
    { key: 'role', label: t('team.members.changeRole'), icon: 'pencil', disabled: !!blocked, title: blocked },
    { key: 'balance', label: t('team.members.balance'), icon: 'wallet', disabled: isSelf || !active, title: isSelf ? t('team.members.selfTarget') : inactiveReason(row) },
    // 并发、每分钟请求数和平台费用限额; a team administrator's own limits are set by the one above them.
    { key: 'limits', label: t('limits.menu'), icon: 'clock', disabled: (isSelf && !session.isPlatformAdmin) || removed, title: isSelf && !session.isPlatformAdmin ? t('limits.blocked.self') : removed ? t('team.members.removedRow') : undefined },
    { key: 'transfers', label: t('team.members.transfers'), icon: 'history' }
  ]
  if (session.isPlatformAdmin) {
    // Platform only: create balance on the row, or take it off (the money leaves the system).
    items.push(
      { key: 'mint', label: t('team.members.mint'), icon: 'addCircle', disabled: !active, title: inactiveReason(row) },
      { key: 'deduct', label: t('team.members.deduct'), icon: 'subtractCircle', disabled: !active, title: inactiveReason(row) }
    )
  }
  items.push(
    { key: 'sep1', label: '', divider: true },
    {
      key: 'status',
      label: active ? t('team.members.disable') : t('team.members.enable'),
      icon: active ? 'stop' : 'play',
      disabled: !!blocked,
      title: blocked,
      confirm: { title: active ? t('team.members.disable') : t('team.members.enable'), message: active ? t('team.members.disableMessage', { name: row.person.email }) : t('team.members.enableMessage', { name: row.person.email }) }
    },
    {
      key: 'logout',
      label: t('team.members.forceLogout'),
      icon: 'logoutRight',
      disabled: !!blocked,
      title: blocked,
      confirm: { title: t('team.members.forceLogout'), message: t('team.members.forceLogoutMessage', { name: row.person.email }) }
    },
    { key: 'sep2', label: '', divider: true },
    {
      key: 'remove',
      label: t('team.members.remove'),
      icon: 'humanSubtract',
      danger: true,
      disabled: !!blocked,
      title: blocked,
      // Removal moves whatever balance the member still has to the administrator who removes them; a debt
      // is not taken over, it stays on the closed row until the platform administrator settles it.
      confirm: {
        title: t('team.members.remove'),
        message:
          row.balance > 0
            ? t('team.members.removeMessageBalance', { name: row.person.email, amount: formatMoney(row.balance, 4) })
            : row.balance < 0
              ? t('team.members.removeMessageDebt', { name: row.person.email, amount: formatMoney(-row.balance, 4) })
              : t('team.members.removeMessage', { name: row.person.email })
      }
    }
  )
  return items
}

const addOpen = ref(false)
const keys = reactive<{ open: boolean; row: MemberView | null }>({ open: false, row: null })
const role = reactive<{ open: boolean; row: MemberView | null }>({ open: false, row: null })
const balance = reactive<{ open: boolean; mode: 'transfer' | 'mint' | 'deduct'; row: MemberView | null }>({ open: false, mode: 'transfer', row: null })
const transfers = reactive<{ open: boolean; row: MemberView | null }>({ open: false, row: null })
const limits = reactive<{ open: boolean; row: MemberView | null }>({ open: false, row: null })
/** The one-time temporary password; dropped from memory when the user confirms. */
const secret = ref<{ value: string; items: KeyValueItem[] } | null>(null)

async function onBalanceDone() {
  balance.open = false
  await list.reload()
}

async function onSaved(close: () => void) {
  close()
  await list.reload()
}

function onAdded(res: CreateMemberResult, pending: boolean) {
  addOpen.value = false
  const message = res.reactivated ? t('team.toast.memberRestored') : t('team.toast.memberAdded')
  // The temporary password is shown once, also when the answer was 202 (the member is recorded).
  if (res.temp_password) {
    secret.value = { value: res.temp_password, items: [{ key: 'email', label: t('team.members.email'), value: res.person.email }] }
    if (pending) outcome.done({ warning: { reason: 'GATEX_PROJECTION_PENDING', message: '' } }, message)
  } else outcome.done(pending ? { warning: { reason: 'GATEX_PROJECTION_PENDING', message: '' } } : {}, message)
  void list.reload()
}

async function onAction(key: string, row: MemberView): Promise<void> {
  try {
    if (key === 'keys') {
      keys.row = row
      keys.open = true
    } else if (key === 'role') {
      role.row = row
      role.open = true
    } else if (key === 'balance' || key === 'mint' || key === 'deduct') {
      balance.row = row
      balance.mode = key === 'balance' ? 'transfer' : key
      balance.open = true
    } else if (key === 'limits') {
      limits.row = row
      limits.open = true
    } else if (key === 'transfers') {
      transfers.row = row
      transfers.open = true
    } else if (key === 'status') {
      const next = row.status === 'active' ? 'disabled' : 'active'
      await setMemberStatus(row.id, next)
      toast.success(next === 'active' ? t('team.toast.memberEnabled') : t('team.toast.memberDisabled'))
      await list.reload()
    } else if (key === 'logout') {
      await forceLogoutMember(row.id)
      toast.success(t('team.toast.loggedOut'))
    } else if (key === 'remove') {
      try {
        const res = await removeMember(row.id)
        const reclaimed = res.data?.reclaimed_amount ?? 0
        outcome.done(res, reclaimed > 0 ? t('team.toast.memberRemovedReclaimed', { amount: formatMoney(reclaimed, 4) }) : t('team.toast.memberRemoved'))
      } catch (e) {
        // 409 GATEX_MEMBER_HAS_FROZEN_BALANCE carries held[] (a hold that has not settled): shown, not just a toast.
        outcome.failed(e, { title: t('team.outcome.removeTitle'), memberLabel: (id) => list.items.value.find((m) => m.id === id)?.person.email ?? t('house.outcome.member', { id }) })
      }
      await list.reload()
    }
  } catch (e) {
    toast.error(errorMessage(e))
  }
}
</script>
