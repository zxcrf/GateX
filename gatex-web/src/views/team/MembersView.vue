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

    <!-- Batch action bar (Option B: white/light-blue outline buttons, red outline for disable) -->
    <div
      v-if="selectedMembers.length > 0"
      class="gx-batch-bar flex flex-wrap items-center justify-between gap-2 px-3.5 py-2"
      data-test="batch-bar"
    >
      <div class="flex items-center gap-2 text-body text-brand-700">
        <span>
          {{ t('team.batch.selected') }}
          <span class="mx-1 inline-flex min-w-5 items-center justify-center rounded-full bg-brand-500 px-1.5 text-caption font-semibold text-surface tabular-nums" data-test="batch-count">
            {{ selectedMembers.length }}
          </span>
          {{ t('team.batch.membersUnit') }}
        </span>
        <span class="text-caption text-fg-muted">{{ t('team.batch.maxHint') }}</span>
      </div>
      <div class="flex flex-wrap items-center gap-1.5">
        <GxButton v-if="session.isPlatformAdmin" variant="primary-outline" size="sm" data-test="batch-move" @click="openMove(selectedMembers)">
          <template #icon><GxIcon name="folderShare" /></template>
          {{ t('team.batch.actions.move') }}
        </GxButton>
        <GxButton v-if="session.isPlatformAdmin" variant="primary-outline" size="sm" data-test="batch-mint" @click="openBatchBalance('mint')">
          <template #icon><GxIcon name="addCircle" /></template>
          {{ t('team.batch.actions.mint') }}
        </GxButton>
        <GxButton variant="primary-outline" size="sm" data-test="batch-transfer" @click="openBatchBalance('transfer')">
          <template #icon><GxIcon name="wallet" /></template>
          {{ t('team.batch.actions.transfer') }}
        </GxButton>
        <GxButton variant="primary-outline" size="sm" data-test="batch-limits" @click="batchLimitsOpen = true">
          <template #icon><GxIcon name="clock" /></template>
          {{ t('team.batch.actions.limits') }}
        </GxButton>
        <GxButton
          variant="primary-outline"
          size="sm"
          :disabled="selectedDisabledCount === 0"
          :title="selectedDisabledCount === 0 ? t('team.batch.disabledHint.noDisabledSelected') : undefined"
          data-test="batch-enable"
          @click="openBatchStatus('enable')"
        >
          <template #icon><GxIcon name="play" /></template>
          {{ t('team.batch.actions.enable') }}
        </GxButton>
        <GxButton
          danger
          size="sm"
          :disabled="selectedActiveCount === 0"
          :title="selectedActiveCount === 0 ? t('team.batch.disabledHint.noActiveSelected') : undefined"
          data-test="batch-disable"
          @click="openBatchStatus('disable')"
        >
          <template #icon><GxIcon name="stop" /></template>
          {{ t('team.batch.actions.disable') }}
        </GxButton>
        <span class="mx-1 h-4 w-px bg-brand-200" aria-hidden="true"></span>
        <GxButton variant="text" size="sm" data-test="batch-clear" @click="selectedKeys = []">
          {{ t('team.batch.clearSelection') }}
        </GxButton>
      </div>
    </div>

    <RowActionsProvider>
      <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="members-table">
        <GxDataTable
          :columns="columns"
          :data="list.items.value"
          :loading="initialLoading"
          row-key="id"
          selectable
          :selected-keys="selectedKeys"
          :row-selectable="isRowSelectable"
          :row-select-disabled-title="rowSelectDisabledTitle"
          @update:selected-keys="onSelectionChange"
        >
          <template #cell-email="{ row }"><span class="font-medium text-fg" data-test="member-email">{{ row.person.email }}</span></template>
          <template #cell-name="{ row }">{{ row.person.display_name || '-' }}</template>
          <template #cell-team="{ row }">{{ row.team.name }}</template>
          <template #cell-role="{ row }"><GxStatusBadge :status="row.role === 'team_admin' ? 'error' : 'default'" :label="t(`role.${row.role}`)" /></template>
          <template #cell-status="{ row }">
            <GxStatusBadge :status="badge(displayStatus(row as MemberView))" :label="t(`team.memberStatus.${displayStatus(row as MemberView)}`)" />
          </template>
          <!-- Four decimals, as the removal confirmation states the amount: the two must read the same. -->
          <template #cell-balance="{ row }"><span class="tabular-nums" data-test="member-balance">{{ formatMoney(row.balance, 4) }}</span></template>
          <template #cell-concurrency_rpm="{ row }">
            <span class="tabular-nums text-fg-muted" data-test="member-limits">
              {{ formatLimit(row.concurrency ?? 0) }} / {{ formatLimit(row.rpm_limit ?? 0) }}
            </span>
          </template>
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
    <MemberKeysDrawer :show="keys.open" :member-id="keys.row?.id ?? null" :label="keys.row?.person.email ?? ''" @close="keys.open = false" />
    <MemberRoleDialog :show="role.open" :member-id="role.row?.id ?? null" :label="role.row?.person.email ?? ''" :current="role.row?.role ?? 'team_member'" @close="role.open = false" @saved="onSaved(() => (role.open = false))" />
    <BalanceDialog :show="balance.open" :mode="balance.mode" :member-id="balance.row?.id ?? null" :label="balance.row?.person.email ?? ''" :member-balance="balance.row?.balance ?? null" @close="balance.open = false" @done="onBalanceDone" />
    <LimitsDialog :show="limits.open" :member-id="limits.row?.id ?? null" :label="limits.row?.person.email ?? ''" @close="limits.open = false" @saved="limits.open = false" />
    <TransfersDrawer :show="transfers.open" :member-id="transfers.row?.id ?? null" :team-id="transfers.row?.team_id ?? teamId" :team-name="transfers.row?.team.name ?? ''" :native-label="nativeLabel" @close="transfers.open = false" />

    <!-- Batch & Move Dialogs -->
    <MemberMoveDialog :show="moveModal.open" :members="moveModal.members" :teams="scope.teams.value" @close="moveModal.open = false" @single-done="onSingleMoveDone" @batch-done="onBatchDone" />
    <BatchBalanceDialog :show="batchBalance.open" :mode="batchBalance.mode" :members="selectedMembers" @close="batchBalance.open = false" @done="onBatchDone" />
    <BatchLimitsDialog :show="batchLimitsOpen" :members="selectedMembers" @close="batchLimitsOpen = false" @done="onBatchDone" />
    <BatchStatusDialog :show="batchStatus.open" :action="batchStatus.action" :members="selectedMembers" @close="batchStatus.open = false" @done="onBatchDone" />
    <BatchResultDialog :show="batchResult.open" :title="batchResult.title" :result="batchResult.data" :finished-at="batchResult.finishedAt" @close="batchResult.open = false" />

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
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { forceLogoutMember, listMembers, removeMember, setMemberStatus } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { BatchResult, CreateMemberResult, MemberView } from '@/api/types'
import { GxButton, GxDataTable, GxInput, GxPagination, GxSelect, GxStatusBadge, useToast, type Column } from '@/components/base'
import {
  displayStatus, formatDateTime, formatMoney, formatNumber, OneTimeSecretDialog, OutcomeDialog, Page, PageHeader, provideOutcome, QueryField, QueryFilter, RowActions, RowActionsProvider,
  TableEmpty, TeamPicker, type KeyValueItem, type RowMenuItem
} from '@/components/house'
import { GxIcon } from '@/components/icons'
import { boolField, enumField, idField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import BalanceDialog from './BalanceDialog.vue'
import BatchBalanceDialog from './BatchBalanceDialog.vue'
import BatchLimitsDialog from './BatchLimitsDialog.vue'
import BatchResultDialog from './BatchResultDialog.vue'
import BatchStatusDialog from './BatchStatusDialog.vue'
import LimitsDialog from './LimitsDialog.vue'
import MemberAddDrawer from './MemberAddDrawer.vue'
import MemberKeysDrawer from './MemberKeysDrawer.vue'
import MemberMoveDialog from './MemberMoveDialog.vue'
import MemberRoleDialog from './MemberRoleDialog.vue'
import TeamTabs from './TeamTabs.vue'
import TransfersDrawer from './TransfersDrawer.vue'

const MAX_BATCH = 50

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
    const res = await listMembers(
      filters.team ?? ownTeamId.value,
      { subtree: filters.subtree, status: filters.status, q: filters.search.trim(), role: filters.role, page, page_size: pageSize },
      signal
    )
    return { items: res.items, total: res.total }
  }
})

const hasFilters = computed(() => {
  const a = list.applied.value
  return !!a.search || !!a.role || !!a.status || a.subtree
})
const teamId = computed(() => list.applied.value.team ?? ownTeamId.value)
const onTeam = (id: number | null) => {
  selectedKeys.value = []
  list.apply({ team: id === null || id === ownTeamId.value ? null : id })
}

const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'email', label: t('team.members.email') },
  { key: 'name', label: t('team.members.name') },
  ...(list.applied.value.subtree ? [{ key: 'team', label: t('team.members.team') }] : []),
  { key: 'role', label: t('team.members.role') },
  { key: 'status', label: t('team.members.status') },
  { key: 'balance', label: t('team.members.balanceCol'), class: 'text-right' },
  { key: 'concurrency_rpm', label: t('team.members.concurrencyRpmCol'), class: 'text-right' },
  { key: 'last_login_at', label: t('team.members.lastLogin') },
  { key: 'actions', label: t('team.col.actions'), width: 80 }
])

const roleOptions = computed(() => [{ value: '', label: t('keys.filter.all') }, ...ROLES.map((r) => ({ value: r, label: t(`role.${r}`) }))])
const statusOptions = computed(() => [
  { value: '', label: t('team.members.statusDefault') },
  ...STATUSES.map((s) => ({ value: s, label: s === 'all' ? t('keys.filter.all') : t(`team.memberStatus.${s}`) }))
])

const badge = (s: string) => (s === 'active' ? 'active' : s === 'removed' ? 'error' : 'inactive')
const formatLimit = (v: number): string => (v > 0 ? formatNumber(v) : t('team.members.unlimited'))

const selectedKeys = ref<Array<string | number>>([])
const isRowSelectable = (row: MemberView): boolean =>
  row.id !== selfMemberId.value && row.team.kind !== 'root' && row.status !== 'removed'
const rowSelectDisabledTitle = (row: MemberView): string | undefined => {
  if (row.id === selfMemberId.value) return t('team.members.selectDisabledSelf')
  if (row.team.kind === 'root') return t('team.members.selectDisabledRoot')
  if (row.status === 'removed') return t('team.members.selectDisabledRemoved')
  return undefined
}
const onSelectionChange = (keys: Array<string | number>) => {
  if (keys.length > MAX_BATCH) {
    toast.warning(t('team.batch.maxExceeded'))
    selectedKeys.value = keys.slice(0, MAX_BATCH)
    return
  }
  selectedKeys.value = keys
}

const selectedMembers = computed<MemberView[]>(() => {
  const keySet = new Set(selectedKeys.value.map(Number))
  return list.items.value.filter((m) => keySet.has(m.id) && isRowSelectable(m))
})
const selectedActiveCount = computed(() => selectedMembers.value.filter((m) => m.status === 'active').length)
const selectedDisabledCount = computed(() => selectedMembers.value.filter((m) => m.status === 'disabled').length)

watch(
  () => list.items.value,
  (items) => {
    const valid = new Set(items.filter(isRowSelectable).map((m) => m.id))
    selectedKeys.value = selectedKeys.value.filter((k) => valid.has(Number(k)))
  }
)

const nativeLabel = (nativeId: number): string | null => list.items.value.find((m) => m.native_user_id === nativeId)?.person.email ?? null
const inactiveReason = (row: MemberView): string | undefined => (row.status === 'active' ? undefined : row.status === 'removed' ? t('team.members.removedRow') : t('team.members.inactiveRow'))

function menuItems(row: MemberView): RowMenuItem[] {
  const isSelf = row.id === selfMemberId.value
  const removed = row.status === 'removed'
  const blocked = isSelf ? (session.isPlatformAdmin ? t('team.members.platformSelf') : t('team.members.selfTarget')) : removed ? t('team.members.removedRow') : undefined
  const active = row.status === 'active'
  const items: RowMenuItem[] = [
    { key: 'role', label: t('team.members.changeRole'), icon: 'pencil', disabled: !!blocked, title: blocked }
  ]
  if (session.isPlatformAdmin) {
    const moveBlocked = blocked ?? (row.team.kind === 'root' ? t('team.members.moveDisabledRoot') : undefined)
    items.push({ key: 'move', label: t('team.members.moveTeam'), icon: 'folderShare', disabled: !!moveBlocked, title: moveBlocked })
  }
  items.push(
    { key: 'balance', label: t('team.members.balance'), icon: 'wallet', disabled: isSelf || !active, title: isSelf ? t('team.members.selfTarget') : inactiveReason(row) },
    { key: 'limits', label: t('limits.menu'), icon: 'clock', disabled: (isSelf && !session.isPlatformAdmin) || removed, title: isSelf && !session.isPlatformAdmin ? t('limits.blocked.self') : removed ? t('team.members.removedRow') : undefined },
    { key: 'transfers', label: t('team.members.transfers'), icon: 'history' }
  )
  if (session.isPlatformAdmin) {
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
const secret = ref<{ value: string; items: KeyValueItem[] } | null>(null)

const moveModal = reactive<{ open: boolean; members: MemberView[] }>({ open: false, members: [] })
const batchBalance = reactive<{ open: boolean; mode: 'mint' | 'transfer' }>({ open: false, mode: 'mint' })
const batchLimitsOpen = ref(false)
const batchStatus = reactive<{ open: boolean; action: 'disable' | 'enable' }>({ open: false, action: 'disable' })
const batchResult = reactive<{ open: boolean; title: string; data: BatchResult | null; finishedAt: string }>({
  open: false, title: '', data: null, finishedAt: ''
})

const nowTime = (): string => {
  const d = new Date()
  return [d.getHours(), d.getMinutes(), d.getSeconds()].map((x) => String(x).padStart(2, '0')).join(':')
}

function openMove(members: MemberView[]): void {
  moveModal.members = [...members]
  moveModal.open = true
}
function openBatchBalance(mode: 'mint' | 'transfer'): void {
  batchBalance.mode = mode
  batchBalance.open = true
}
function openBatchStatus(action: 'disable' | 'enable'): void {
  batchStatus.action = action
  batchStatus.open = true
}

async function onSingleMoveDone(msg: string, pending: boolean): Promise<void> {
  moveModal.open = false
  selectedKeys.value = []
  outcome.done(pending ? { warning: { reason: 'GATEX_PROJECTION_PENDING', message: '' } } : {}, msg)
  await list.reload()
}

async function onBatchDone(title: string, res: BatchResult): Promise<void> {
  moveModal.open = false
  batchBalance.open = false
  batchLimitsOpen.value = false
  batchStatus.open = false
  selectedKeys.value = []
  batchResult.title = title
  batchResult.data = res
  batchResult.finishedAt = nowTime()
  batchResult.open = true
  await list.reload()
}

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
    } else if (key === 'move') {
      openMove([row])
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
        outcome.failed(e, { title: t('team.outcome.removeTitle'), memberLabel: (id) => list.items.value.find((m) => m.id === id)?.person.email ?? t('house.outcome.member', { id }) })
      }
      await list.reload()
    }
  } catch (e) {
    toast.error(errorMessage(e))
  }
}
</script>
