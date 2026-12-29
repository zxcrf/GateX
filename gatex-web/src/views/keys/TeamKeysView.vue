<template>
  <Page>
    <KeyTabs />
    <PageHeader>
      <template #scope>
        <div class="w-[260px] max-w-full">
          <TeamPicker id="team-keys-team" :model-value="teamId" :teams="scope.teams.value" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
        </div>
      </template>
    </PageHeader>

    <QueryFilter @search="list.search" @reset="list.reset(['team'])">
      <QueryField :label="t('team.members.keyword')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('teamKeys.searchHint')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('keys.filter.status')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('keys.filter.status')" :model-value="list.filters.status" :options="statusOptions" :searchable="false" @update:model-value="(v) => list.apply({ status: v as StatusFilter })" />
        </template>
      </QueryField>
      <QueryField :label="t('usage.filter.member')">
        <template #default="{ id }">
          <MemberFilter :id="id" :model-value="list.filters.member" :team-id="teamId" :subtree="list.filters.subtree" @update:model-value="(v) => list.apply({ member: v })" />
        </template>
      </QueryField>
      <QueryField :label="t('limitsView.teamKeys.filterLabel')">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :aria-label="t('limitsView.teamKeys.filterLabel')"
            :model-value="list.filters.governance"
            :options="governanceOptions"
            :searchable="false"
            data-test="team-keys-governance-filter"
            @update:model-value="(v) => list.apply({ governance: v as TeamKeyGovernanceFilter })"
          />
        </template>
      </QueryField>
      <QueryField label-hidden>
        <template #default="{ id }">
          <label class="gx-check-label h-ctl">
            <input :id="id" type="checkbox" :checked="list.filters.subtree" class="gx-checkbox" data-test="subtree" @change="list.apply({ subtree: ($event.target as HTMLInputElement).checked, member: null })" />
            {{ t('team.members.subtreeHint') }}
          </label>
        </template>
      </QueryField>
    </QueryFilter>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="team-keys-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-name="{ row }">
          <span class="block max-w-[180px] truncate font-medium text-fg" :title="decodeEntities(row.name)">{{ decodeEntities(row.name) }}</span>
        </template>
        <template #cell-app="{ row }">
          <KeyAppCell :key-id="row.id" :key-name="decodeEntities(row.name)" :name="row.app_name" editable @saved="(n) => (row.app_name = n)" />
        </template>
        <template #cell-masked_key="{ row }"><code class="font-mono text-body">{{ row.masked_key }}</code></template>
        <template #cell-member="{ row }">
          <div class="flex items-center gap-2">
            <div class="min-w-0">
              <p class="truncate text-fg">{{ row.member_display_name || row.member_email }}</p>
              <p v-if="row.member_display_name" class="truncate text-caption text-fg-muted">{{ row.member_email }}</p>
            </div>
            <GxStatusBadge v-if="row.member_status !== 'active' && te(`team.memberStatus.${row.member_status}`)" :status="row.member_status === 'removed' ? 'error' : 'warning'" :label="t(`team.memberStatus.${row.member_status}`)" />
          </div>
        </template>
        <template #cell-team="{ row }">{{ row.team_name }}</template>
        <template #cell-group="{ row }">
          <span v-if="row.group_name">{{ groupNameLabel(row.group_name) }}</span>
          <span v-else class="text-fg-muted">{{ t('keys.noGroup') }}</span>
        </template>
        <template #cell-status="{ row }">
          <div class="flex flex-wrap items-center gap-2">
            <GxStatusBadge :status="badge(row.status)" :label="statusText(row.status)" />
            <GxStatusBadge v-if="row.admin_locked" status="warning" :label="t('teamKeys.adminLocked')" data-test="admin-locked" />
          </div>
        </template>
        <template #cell-governance="{ row }">
          <div v-if="(row as TeamKey).governance" class="space-y-0.5" data-test="key-governance-cell">
            <div class="flex flex-wrap items-center gap-1.5 whitespace-nowrap">
              <span class="font-medium text-fg">{{ govPolicyName((row as TeamKey).governance!) }}</span>
              <span v-if="(row as TeamKey).governance!.key_policy || (row as TeamKey).governance!.member_policy" class="text-caption text-fg-muted">
                {{ (row as TeamKey).governance!.key_policy ? t('limitsView.teamKeys.policyCustom') : t('limitsView.teamKeys.policyInherited') }}
              </span>
              <GxTag v-if="govExtraWindows((row as TeamKey).governance!) > 0" tone="neutral">
                {{ t('limitsView.teamKeys.extraWindows', { n: govExtraWindows((row as TeamKey).governance!) }) }}
              </GxTag>
            </div>
            <div class="flex flex-wrap items-center gap-1.5 whitespace-nowrap text-caption text-fg-muted tabular-nums">
              <span>{{ govQueueLine((row as TeamKey).governance!) }}</span>
              <GxTag v-if="session.isPlatformAdmin && (row as TeamKey).governance!.qos_enabled && (row as TeamKey).governance!.is_vip" tone="warning">VIP</GxTag>
            </div>
          </div>
          <span v-else class="text-fg-muted">-</span>
        </template>
        <template #cell-quota="{ row }">
          <span v-if="(row as TeamKey).quota > 0" class="tabular-nums" data-test="key-quota">{{ keyQuotaText(row as TeamKey) }}</span>
          <span v-else class="cursor-help tabular-nums" :title="t('limitsView.teamKeys.notCountedHint')" data-test="key-quota">{{ keyQuotaText(row as TeamKey) }}</span>
        </template>
        <template #cell-windows="{ row }">
          <!-- The three cost windows: usage of the running window against its limit; a window without a limit is not listed. -->
          <ul v-if="windowsOf(row as TeamKey).length" class="space-y-0.5 tabular-nums" data-test="key-windows">
            <li v-for="w in windowsOf(row as TeamKey)" :key="w.key" class="whitespace-nowrap">
              <span class="text-fg-muted">{{ w.label }}</span> {{ formatMoney(w.usage) }} / {{ formatMoney(w.limit) }}
            </li>
          </ul>
          <!-- Upstream counts window usage only for a key that has a window limit: without one there is no number, not a zero. -->
          <span v-else class="cursor-help text-fg-muted" :title="t('limitsView.teamKeys.windowNotCountedHint')" data-test="key-windows-none">{{ t('keys.notCounted') }}</span>
        </template>
        <template #cell-last_used_at="{ row }">
          <span v-if="row.last_used_at" class="tabular-nums">{{ formatDateTime(row.last_used_at) }}</span>
          <span v-else class="text-fg-muted">{{ t('keys.neverUsed') }}</span>
        </template>
        <template #cell-expires_at="{ row }">
          <span v-if="row.expires_at" class="tabular-nums">{{ formatDay(row.expires_at) }}</span>
          <span v-else class="text-fg-muted">{{ t('keys.neverExpires') }}</span>
        </template>
        <template #cell-actions="{ row }">
          <!-- AIStack DataTableActions: icon-only text buttons, their label the tooltip -->
          <div class="flex items-center justify-start gap-1">
            <GxButton
              variant="text"
              size="sm"
              :aria-label="viewGovLabel"
              :title="viewGovLabel"
              data-test="key-governance"
              @click="govDrawerKeyId = row.id"
            >
              <template #icon><GxIcon name="eye" /></template>
            </GxButton>
            <!-- AIStack: an action that cannot run is a disabled button whose tooltip says why (and the reason is read out) -->
            <template v-if="blocked(row as TeamKey)">
              <GxButton variant="text" size="sm" disabled :aria-label="toggleLabel(row as TeamKey)" :title="`${toggleLabel(row as TeamKey)}（${blocked(row as TeamKey)}）`" data-test="key-toggle-blocked">
                <template #icon><GxIcon :name="row.status === 'active' ? 'stop' : 'play'" /></template>
              </GxButton>
              <span class="sr-only" data-test="key-blocked">{{ blocked(row as TeamKey) }}</span>
            </template>
            <template v-else>
              <!-- A key its owner switched off themselves is not locked: the owner could switch it on again. 锁定 makes it stick. -->
              <GxButton v-if="lockable(row as TeamKey)" variant="text" size="sm" :loading="busy.has(row.id)" :aria-label="t('teamKeys.lock')" :title="t('teamKeys.lock')" data-test="key-lock" @click="ask = { key: row as TeamKey, next: 'inactive' }">
                <template #icon><GxIcon name="lock" /></template>
              </GxButton>
              <GxButton variant="text" size="sm" :loading="busy.has(row.id)" :aria-label="toggleLabel(row as TeamKey)" :title="toggleLabel(row as TeamKey)" data-test="key-toggle" @click="ask = { key: row as TeamKey, next: row.status === 'active' ? 'inactive' : 'active' }">
                <template #icon><GxIcon :name="row.status === 'active' ? 'stop' : 'play'" /></template>
              </GxButton>
            </template>
          </div>
        </template>
        <template #empty>
          <TableEmpty :error="list.error.value" :filtered="hasFilters" :title="t('teamKeys.empty')" @retry="list.reload" @reset="list.reset(['team'])" />
        </template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <AdminKeyGovernanceDrawer :show="govDrawerKeyId !== null" :key-id="govDrawerKeyId" @close="govDrawerKeyId = null" />

    <GxConfirmDialog
      :show="!!ask"
      :danger="ask?.next === 'inactive'"
      :title="confirmTitle"
      :message="confirmMessage"
      :confirm-text="confirmVerb"
      :cancel-text="t('common.cancel')"
      @confirm="toggle"
      @cancel="ask = null"
    />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import KeyAppCell from './KeyAppCell.vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import type { KeyGovernanceSummary, TeamKeyGovernanceFilter } from '@/api/limitsGovernance'
import { listTeamKeys, setTeamKeyStatus, type TeamKey } from '@/api/teamKeys'
import { GxButton, GxConfirmDialog, GxDataTable, GxInput, GxPagination, GxSelect, GxStatusBadge, GxTag, useToast, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { decodeEntities, formatDateTime, formatDay, formatMoney, Page, PageHeader, QueryField, QueryFilter, TableEmpty, TeamPicker } from '@/components/house'
import { boolField, enumField, idField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import { groupNameLabel } from '@/utils/groupLabel'
import MemberFilter from '@/views/team/MemberFilter.vue'
import AdminKeyGovernanceDrawer from './AdminKeyGovernanceDrawer.vue'
import { formatConcCap } from './limitsBottleneck'
import KeyTabs from './KeyTabs.vue'
import { ensurePlanNames } from '@/composables/planNames'

// A key or a call on a plan's group is named by its plan (订阅计费 · Pro).
void ensurePlanNames()

/**
 * API 密钥 · 团队 (team administrators; the platform administrator at any team): the keys of the members of a
 * team, values masked by the server. The one thing an administrator does here is switch a member's key off
 * and on again. Switching it off locks it: the member can neither switch it on nor delete it. There is no
 * edit and no delete for somebody else's key; the administrator's own keys are managed under 我的.
 */
const { t, te } = useI18n()
const toast = useToast()
const session = useSessionStore()
const scope = useTeamScope()

const STATUSES = ['active', 'inactive', 'disabled', 'quota_exhausted', 'expired'] as const
type StatusFilter = (typeof STATUSES)[number] | ''
const GOV_FILTERS = ['key_policy', 'vip', 'key_queue'] as const

const ownTeamId = computed(() => session.member?.team.id ?? 0)
const selfMemberId = computed(() => session.member?.member_id ?? 0)
const govDrawerKeyId = ref<number | null>(null)

const list = useListPage({
  fields: {
    team: idField(),
    subtree: boolField(),
    status: enumField(STATUSES),
    governance: enumField(GOV_FILTERS),
    member: idField(),
    search: textField('', { maxLength: 100 })
  },
  // Everything is server side: q (key name, member e-mail / name), status, governance, member, subtree and paging.
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listTeamKeys(
      filters.team ?? ownTeamId.value,
      {
        subtree: filters.subtree,
        q: filters.search.trim(),
        status: filters.status,
        ...(filters.governance ? { governance: filters.governance } : {}),
        member_id: filters.member,
        page,
        page_size: pageSize
      },
      signal
    )
    return { items: res.items, total: res.total }
  }
})

const teamId = computed(() => list.applied.value.team ?? ownTeamId.value)
// A member belongs to one team: another team starts without a member filter.
const onTeam = (id: number | null) => list.apply({ team: id === null || id === ownTeamId.value ? null : id, member: null })
const hasFilters = computed(() => {
  const a = list.applied.value
  return !!a.search || !!a.status || !!a.governance || a.member !== null || a.subtree
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('keys.col.name') },
  { key: 'app', label: t('keys.col.app') },
  { key: 'masked_key', label: t('keys.col.key') },
  { key: 'member', label: t('usage.col.member') },
  ...(list.applied.value.subtree ? [{ key: 'team', label: t('team.members.team') }] : []),
  { key: 'group', label: t('keys.col.group') },
  { key: 'status', label: t('keys.col.status') },
  { key: 'governance', label: session.isPlatformAdmin ? t('limitsView.teamKeys.colGovernance') : t('limitsView.teamKeys.colRateConcurrency') },
  { key: 'quota', label: t('keys.col.usage') },
  { key: 'windows', label: t('teamKeys.windows') },
  { key: 'last_used_at', label: t('keys.col.lastUsedAt') },
  { key: 'expires_at', label: t('keys.col.expiresAt') },
  { key: 'actions', label: t('keys.col.actions') }
])

const statusText = (s: string): string => (te(`keys.status.${s}`) ? t(`keys.status.${s}`) : s)
const statusOptions = computed(() => [{ value: '', label: t('keys.filter.all') }, ...STATUSES.map((s) => ({ value: s, label: statusText(s) }))])
const viewGovLabel = computed(() => (session.isPlatformAdmin ? t('limitsView.teamKeys.viewGovernance') : t('limitsView.teamKeys.viewRateConcurrency')))
const governanceOptions = computed(() =>
  session.isPlatformAdmin
    ? [
        { value: '', label: t('limitsView.teamKeys.filterAll') },
        { value: 'key_policy', label: t('limitsView.teamKeys.filterKeyPolicy') },
        { value: 'vip', label: t('limitsView.teamKeys.filterVip') },
        { value: 'key_queue', label: t('limitsView.teamKeys.filterKeyQueue') }
      ]
    : [
        { value: '', label: t('limitsView.teamKeys.filterAll') },
        { value: 'key_policy', label: t('limitsView.teamKeys.filterKeyPolicy') }
      ]
)
const badge = (s: string): string => (s === 'active' ? 'active' : s === 'quota_exhausted' ? 'warning' : s === 'expired' ? 'error' : 'inactive')

const govPolicyName = (g: KeyGovernanceSummary): string => g.key_policy?.name ?? g.member_policy?.name ?? t('limitsView.teamKeys.noPolicy')
function govExtraWindows(g: KeyGovernanceSummary): number {
  const reqSecs = new Set([...(g.key_policy?.request_rules ?? []), ...(g.member_policy?.request_rules ?? [])].map((r) => r.window_seconds))
  const tokSecs = new Set([...(g.key_policy?.token_rules ?? []), ...(g.member_policy?.token_rules ?? [])].map((r) => r.window_seconds))
  return Math.max(0, reqSecs.size - 1) + Math.max(0, tokSecs.size - 1)
}
function govQueueLine(g: KeyGovernanceSummary): string {
  const conc = t('limitsView.teamKeys.concShort', { val: formatConcCap(g.effective_concurrency) })
  if (!session.isPlatformAdmin || !g.qos_enabled) return conc
  return `${g.queue_name || g.queue_code || '-'} · ${conc}`
}

function windowsOf(k: TeamKey): Array<{ key: string; label: string; usage: number; limit: number }> {
  return (
    [
      ['5h', k.usage_5h, k.rate_limit_5h],
      ['1d', k.usage_1d, k.rate_limit_1d],
      ['7d', k.usage_7d, k.rate_limit_7d]
    ] as const
  )
    .filter(([, , limit]) => limit > 0)
    .map(([key, usage, limit]) => ({ key, label: t(`teamKeys.window.${key}`), usage, limit }))
}

/**
 * Why this key cannot be switched here (shown in place of the button), by the server's own rules
 * (teamsvc/keys.go SetKeyStatus): the owner never lifts a lock; a removed member's keys are inert; upstream
 * closed a quota_exhausted / expired key itself; a stored `disabled` is the platform administrator's.
 */
function blocked(k: TeamKey): string | undefined {
  if (k.member_id === selfMemberId.value) return k.admin_locked ? t('teamKeys.blocked.ownLocked') : t('teamKeys.blocked.own')
  if (k.member_status === 'removed') return t('teamKeys.blocked.removedMember')
  if (k.status === 'quota_exhausted' || k.status === 'expired') return t('teamKeys.blocked.closed')
  if (k.status === 'disabled' && !session.isPlatformAdmin) return t('teamKeys.blocked.upstreamDisabled')
  if (k.status !== 'active' && k.status !== 'inactive' && k.status !== 'disabled') return t('teamKeys.blocked.closed')
  return undefined
}

/** An inactive key that carries no lock (its owner switched it off): sending `inactive` again records the lock. */
const lockable = (k: TeamKey): boolean => k.status === 'inactive' && !k.admin_locked

/** 停用 / 启用: the name of the switch button (its tooltip and accessible name). */
const toggleLabel = (k: TeamKey): string => (k.status === 'active' ? t('keys.action.disable') : t('keys.action.enable'))

/** `quota_used` is counted only for a key that has a quota; without one the cell says so instead of showing $0. */
const keyQuotaText = (k: TeamKey): string => (k.quota > 0 ? `${formatMoney(k.quota_used)} / ${formatMoney(k.quota)}` : `${t('keys.notCounted')} / ${t('keys.unlimited')}`)

/** The key and the status the confirmed action sends. */
const ask = ref<{ key: TeamKey; next: 'active' | 'inactive' } | null>(null)
const busy = reactive(new Set<number>())
/** Locking an already inactive key (`inactive` sent for an inactive key). */
const locking = computed(() => ask.value?.next === 'inactive' && ask.value.key.status !== 'active')
const confirmTitle = computed(() => (locking.value ? t('teamKeys.lockTitle') : ask.value?.next === 'inactive' ? t('teamKeys.disableTitle') : t('teamKeys.enableTitle')))
const confirmVerb = computed(() => (locking.value ? t('teamKeys.lock') : ask.value?.next === 'inactive' ? t('keys.action.disable') : t('keys.action.enable')))
const confirmMessage = computed(() => {
  const a = ask.value
  if (!a) return ''
  const who = { name: decodeEntities(a.key.name), member: a.key.member_display_name || a.key.member_email }
  // Locking says what disabling says: the consequences are the same.
  return a.next === 'inactive' ? t('teamKeys.disableMessage', who) : t('teamKeys.enableMessage', who)
})

async function toggle(): Promise<void> {
  const a = ask.value
  const wasLocking = locking.value
  ask.value = null
  if (!a || busy.has(a.key.id)) return
  const { key: k, next } = a
  busy.add(k.id)
  try {
    await setTeamKeyStatus(k.id, next)
    toast.success(next === 'active' ? t('teamKeys.enabled') : wasLocking ? t('teamKeys.locked') : t('teamKeys.disabled'))
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    busy.delete(k.id)
  }
  // Applied or refused: the list shows what is true now (the status and the lock).
  await list.reload()
}
</script>
