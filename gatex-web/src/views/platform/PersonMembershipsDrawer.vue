<template>
  <GxDrawer :show="show" :title="t('platform.users.membershipsTitle', { name: person?.email ?? '' })" :width="920" @close="emit('close')">
    <RowActionsProvider>
      <div class="space-y-3" data-focus-fallback tabindex="-1">
        <div class="flex justify-end">
          <GxButton variant="primary" :loading="joining" data-test="join-team" @click="openJoin">{{ t('platform.users.joinTeam') }}</GxButton>
        </div>
        <GxDataTable :columns="columns" :data="rows" :loading="loading && rows.length === 0" row-key="id">
          <template #cell-team="{ row }">
            <span class="font-medium text-fg">{{ row.team.name }}</span>
            <code class="ml-2 font-mono text-caption text-fg-muted">{{ row.team.code }}</code>
          </template>
          <template #cell-role="{ row }"><GxStatusBadge :status="row.role === 'team_admin' ? 'error' : 'default'" :label="t(`role.${row.role}`)" /></template>
          <template #cell-status="{ row }"><GxStatusBadge :status="shown(row as MemberView) === 'active' ? 'active' : shown(row as MemberView) === 'removed' ? 'error' : 'inactive'" :label="t(`team.memberStatus.${shown(row as MemberView)}`)" data-test="membership-status" /></template>
          <template #cell-balance="{ row }"><span class="tabular-nums" data-test="membership-balance">{{ formatMoney(row.balance, 4) }}</span></template>
          <template #cell-actions="{ row }">
            <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
            <div class="flex flex-wrap items-center justify-start gap-2">
              <!-- A removed membership whose upstream row still holds (or owes) balance: it blocks deleting the person and the team until settled. -->
              <template v-if="row.status === 'removed'">
                <span v-if="settled[row.id]" class="text-caption text-success-700" data-test="settled">{{ settled[row.id] }}</span>
                <GxButton v-else-if="row.balance !== 0" variant="text" size="sm" :loading="busy.has(row.id)" :aria-label="t('house.outcome.settle')" :title="t('house.outcome.settle')" data-test="settle" @click="askSettle = row">
                  <template #icon><GxIcon name="success" /></template>
                </GxButton>
                <span v-else class="text-caption text-fg-muted" data-test="logout-reason">{{ lockReason(row) }}</span>
              </template>
              <!-- A live membership: 充值 inline, 扣减余额 and 强制下线 behind ⋮ (AIStack: three actions or more, the first inline) -->
              <RowActions v-else :items="menuItems(row as MemberView)" :handler="(k) => onAction(k, row as MemberView)" />
            </div>
          </template>
          <template #empty><TableEmpty :error="error" :title="t('platform.users.noMemberships')" @retry="load" /></template>
        </GxDataTable>
      </div>
    </RowActionsProvider>
  </GxDrawer>

  <BalanceDialog
    :show="balance.open"
    :mode="balance.mode"
    :member-id="balance.row?.id ?? null"
    :label="balance.row ? `${person?.email ?? ''}（${balance.row.team.name}）` : ''"
    :member-balance="balance.row?.balance ?? null"
    top-up
    @close="balance.open = false"
    @done="onBalanceDone"
  />
  <MemberAddDrawer :show="join.open" :teams="join.teams" :default-team-id="null" :person="joinPerson" @close="join.open = false" @added="onJoined" />
  <MemberRoleDialog
    :show="role.open"
    :member-id="role.row?.id ?? null"
    :label="role.row ? `${person?.email ?? ''}（${role.row.team.name}）` : ''"
    :current="role.row?.role ?? 'team_member'"
    @close="role.open = false"
    @saved="onRoleSaved"
  />
  <GxConfirmDialog
    :show="!!askSettle"
    :title="t('house.outcome.settle')"
    :message="askSettle ? t(askSettle.balance < 0 ? 'house.outcome.settleNegative' : 'house.outcome.settleMessage', { name: `${person?.email ?? ''}（${askSettle.team.name}）`, amount: formatMoney(Math.abs(askSettle.balance), 4) }) : ''"
    :confirm-text="t('house.outcome.settle')"
    :cancel-text="t('common.cancel')"
    @confirm="settle"
    @cancel="askSettle = null"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { listPersonMemberships } from '@/api/admin'
import { forceLogoutMember, listTeams } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { CreateMemberResult, MemberView, PersonInfo, TeamListItem } from '@/api/types'
import { GxButton, GxConfirmDialog, GxDataTable, GxDrawer, GxStatusBadge, useToast, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { displayStatus, formatMoney, RowActions, RowActionsProvider, TableEmpty, type RowMenuItem } from '@/components/house'
import { useSessionStore } from '@/stores/session'
import BalanceDialog from '@/views/team/BalanceDialog.vue'
import MemberAddDrawer from '@/views/team/MemberAddDrawer.vue'
import MemberRoleDialog from '@/views/team/MemberRoleDialog.vue'
import { settleHeld } from './settle'

const props = defineProps<{ show: boolean; person: PersonInfo | null }>()
/** `changed`: a balance moved (the users list shows the sum of the memberships' balances). */
const emit = defineEmits<{ (e: 'close'): void; (e: 'changed'): void }>()
const { t } = useI18n()
const toast = useToast()
const session = useSessionStore()

const rows = ref<MemberView[]>([])
const loading = ref(false)
const error = ref<string | null>(null)
const busy = reactive(new Set<number>())
let seq = 0

const columns = computed<Column[]>(() => [
  { key: 'team', label: t('team.members.team') },
  { key: 'role', label: t('team.members.role') },
  { key: 'status', label: t('team.members.status') },
  { key: 'balance', label: t('team.members.balanceCol'), class: 'text-right' },
  { key: 'actions', label: t('team.col.actions'), width: 80 }
])

/** The server's `display_status`. */
const shown = displayStatus

/* ---- settle a removed membership (POST /gatex/admin/members/:id/settle) ---- */
const askSettle = ref<MemberView | null>(null)
/** What settling did, by member id. */
const settled = reactive<Record<number, string>>({})
async function settle() {
  const row = askSettle.value
  askSettle.value = null
  if (!row || busy.has(row.id)) return
  busy.add(row.id)
  try {
    const text = await settleHeld({ member_id: row.id })
    await load()
    settled[row.id] = text
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    busy.delete(row.id)
  }
}

/** GET /gatex/admin/users/:id/memberships: every membership of the person, unpaginated. */
async function load() {
  const person = props.person
  if (!person) return
  const id = ++seq
  loading.value = true
  error.value = null
  try {
    const res = await listPersonMemberships(person.id)
    if (id !== seq) return
    rows.value = res
  } catch (e) {
    if (id !== seq) return
    rows.value = []
    error.value = errorMessage(e)
  } finally {
    if (id === seq) loading.value = false
  }
}

watch(
  () => [props.show, props.person?.id] as const,
  ([open]) => {
    if (open) {
      rows.value = []
      for (const k of Object.keys(settled)) delete settled[Number(k)]
      void load()
    } else seq++
  },
  { immediate: true }
)

/** The administrator's own membership and removed rows cannot be forced out. */
function lockReason(row: MemberView): string | undefined {
  if (row.id === session.member?.member_id) return t('team.members.platformSelf')
  if (row.status === 'removed') return t('team.members.removedRow')
  return undefined
}

/**
 * 充值 / 扣减余额 (platform only, POST /gatex/admin/members/:id/mint|deduct) need an active membership: the
 * server refuses the others. 强制下线 is refused for the administrator's own membership.
 */
function menuItems(row: MemberView): RowMenuItem[] {
  const inactive = row.status === 'active' ? undefined : t('platform.users.membershipInactive')
  const locked = lockReason(row)
  return [
    { key: 'topUp', label: t('platform.users.topUp'), icon: 'addCircle', disabled: !!inactive, title: inactive },
    { key: 'deduct', label: t('platform.users.deduct'), icon: 'subtractCircle', disabled: !!inactive, title: inactive },
    { key: 'role', label: t('team.members.changeRole'), icon: 'pencil', disabled: !!locked, title: locked },
    {
      key: 'logout',
      label: t('team.members.forceLogout'),
      icon: 'logoutRight',
      disabled: !!locked,
      title: locked,
      confirm: { title: t('team.members.forceLogout'), message: t('platform.users.forceLogoutMessage', { name: props.person?.email ?? '', team: row.team.name }) }
    }
  ]
}

const balance = reactive<{ open: boolean; mode: 'mint' | 'deduct'; row: MemberView | null }>({ open: false, mode: 'mint', row: null })

async function onAction(key: string, row: MemberView): Promise<void> {
  if (key === 'topUp' || key === 'deduct') {
    balance.row = row
    balance.mode = key === 'topUp' ? 'mint' : 'deduct'
    balance.open = true
  } else if (key === 'role') {
    role.row = row
    role.open = true
  } else if (key === 'logout') {
    try {
      await forceLogoutMember(row.id)
      toast.success(t('team.toast.loggedOut'))
    } catch (e) {
      toast.error(errorMessage(e))
    }
  }
}

async function onBalanceDone() {
  balance.open = false
  emit('changed')
  await load()
}

/* ---- 调整角色 (PATCH /gatex/team/members/:id {role}) ---- */
const role = reactive<{ open: boolean; row: MemberView | null }>({ open: false, row: null })
async function onRoleSaved() {
  role.open = false
  await load()
}

/*
 * ---- 加入团队: the person gets one more membership (POST /gatex/team/teams/:id/members with the person's own
 * e-mail; a removed membership in that team is restored). Their other memberships are not touched. ----
 */
const join = reactive<{ open: boolean; teams: TeamListItem[] }>({ open: false, teams: [] })
const joining = ref(false)
const joinPerson = computed(() =>
  props.person ? { email: props.person.email, takenTeamIds: rows.value.filter((m) => m.status !== 'removed').map((m) => m.team_id) } : null
)
async function openJoin() {
  if (joining.value) return
  joining.value = true
  try {
    join.teams = await listTeams()
    join.open = true
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    joining.value = false
  }
}
async function onJoined(res: CreateMemberResult) {
  join.open = false
  toast.success(res.reactivated ? t('team.toast.memberRestored') : t('platform.users.joined'))
  emit('changed')
  await load()
}
</script>
