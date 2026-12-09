<template>
  <Page>
    <KeyTabs />
    <PageHeader>
      <template #scope>
        <div class="w-[260px] max-w-full">
          <TeamPicker id="team-keys-team" :model-value="teamId" :teams="scope.teams.value" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
        </div>
      </template>
      <!-- The platform administrator creates a key for the member the filter picked (a generated value is shown once). -->
      <template v-if="session.isPlatformAdmin" #actions>
        <GxButton variant="primary" :disabled="!!createBlocked" :title="createBlocked" :loading="editor.busy.value" data-test="team-key-create" @click="createKey">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('keys.create') }}
        </GxButton>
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
        <template #cell-models="{ row }">
          <span :class="modelsOf(row as TeamKey).scoped ? 'text-fg' : 'text-fg-muted'" :title="modelsOf(row as TeamKey).title" data-test="key-models-cell">{{ modelsOf(row as TeamKey).text }}</span>
        </template>
        <template #cell-status="{ row }">
          <div class="flex flex-wrap items-center gap-2">
            <GxStatusBadge :status="badge(row.status)" :label="statusText(row.status)" />
            <GxStatusBadge v-if="row.admin_locked" status="warning" :label="t('teamKeys.adminLocked')" data-test="admin-locked" />
          </div>
        </template>
        <template #cell-quota="{ row }">
          <span class="tabular-nums" data-test="key-quota">{{ keyQuotaText(row as TeamKey) }}</span>
        </template>
        <template #cell-windows="{ row }">
          <!-- The three cost windows: usage of the running window against its limit; a window without a limit is not listed. -->
          <ul v-if="windowsOf(row as TeamKey).length" class="space-y-0.5 tabular-nums" data-test="key-windows">
            <li v-for="w in windowsOf(row as TeamKey)" :key="w.key" class="whitespace-nowrap">
              <span class="text-fg-muted">{{ w.label }}</span> {{ formatMoney(w.usage) }} / {{ formatMoney(w.limit) }}
            </li>
          </ul>
          <!-- Upstream counts window usage only for a key that has a window limit: without one there is no number, not a zero. -->
          <span v-else class="text-fg-muted" data-test="key-windows-none">{{ t('keys.notCounted') }}</span>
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
            <!-- The platform administrator also edits (name, billing, quota, expiry, IP lists, rate limits) and deletes. -->
            <template v-if="session.isPlatformAdmin">
              <GxButton
                variant="text"
                size="sm"
                :disabled="row.member_status === 'removed'"
                :aria-label="t('keys.action.edit')"
                :title="row.member_status === 'removed' ? `${t('keys.action.edit')}（${t('teamKeys.blocked.removedMember')}）` : t('keys.action.edit')"
                data-test="key-edit"
                @click="editor.openEdit(row as TeamKey, row.team_id, row.member_id)"
              >
                <template #icon><GxIcon name="edit" /></template>
              </GxButton>
              <GxButton variant="text" size="sm" :aria-label="t('keys.action.delete')" :title="t('keys.action.delete')" data-test="key-delete" @click="editor.askDelete(row as TeamKey, memberLabel(row as TeamKey))">
                <template #icon><GxIcon name="trash" /></template>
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

    <template v-if="session.isPlatformAdmin">
      <KeyFormDrawer
        admin
        :show="editor.form.open"
        :editing="editor.form.editing"
        :groups="editor.form.groups"
        :member-id="editor.form.memberId"
        :model-options="editor.form.models"
        @close="editor.form.open = false"
        @admin-saved="editor.onSaved"
      />
      <OneTimeSecretDialog
        :show="!!editor.secret.value"
        :title="t('keys.created.title')"
        :warning="t('adminKeys.createdWarning')"
        :value="editor.secret.value?.value ?? ''"
        :copy-label="t('keys.created.copy')"
        :items="editor.secret.value?.items"
        @done="editor.secret.value = null"
      />
      <GxConfirmDialog
        :show="!!editor.removing.value"
        danger
        :title="t('keys.deleteTitle')"
        :message="editor.removing.value ? t('adminKeys.deleteMessage', { name: editor.removing.value.name, member: editor.removing.value.member }) : ''"
        :confirm-text="t('keys.action.delete')"
        :cancel-text="t('common.cancel')"
        @confirm="editor.confirmDelete"
        @cancel="editor.removing.value = null"
      />
    </template>
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { listTeamKeys, setTeamKeyStatus, type TeamKey } from '@/api/teamKeys'
import { GxButton, GxConfirmDialog, GxDataTable, GxInput, GxPagination, GxSelect, GxStatusBadge, useToast, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { decodeEntities, formatDateTime, formatDay, formatMoney, OneTimeSecretDialog, Page, PageHeader, QueryField, QueryFilter, TableEmpty, TeamPicker } from '@/components/house'
import { boolField, enumField, idField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import { groupNameLabel } from '@/utils/groupLabel'
import MemberFilter from '@/views/team/MemberFilter.vue'
import { useAdminKeyEditor } from './adminKeyEditor'
import KeyFormDrawer from './KeyFormDrawer.vue'
import { keyModelsLabel } from './keyModels'
import KeyTabs from './KeyTabs.vue'

/**
 * API 密钥 · 团队 (team administrators; the platform administrator at any team): the keys of the members of a
 * team, values masked by the server. A team administrator switches a member's key off and on again; switching
 * it off locks it: the member can neither switch it on nor delete it. Only the platform administrator also
 * creates a key for a member (the member filter picks whom; a generated value is shown once), edits a member's
 * key (name, billing, quota, expiry, IP whitelist / blacklist, rate limits, the models it is limited to) and deletes it. The administrator's
 * own keys are managed under 我的.
 */
const { t, te } = useI18n()
const toast = useToast()
const session = useSessionStore()
const scope = useTeamScope()

const STATUSES = ['active', 'inactive', 'disabled', 'quota_exhausted', 'expired'] as const
type StatusFilter = (typeof STATUSES)[number] | ''

const ownTeamId = computed(() => session.member?.team.id ?? 0)
const selfMemberId = computed(() => session.member?.member_id ?? 0)

const list = useListPage({
  fields: {
    team: idField(),
    subtree: boolField(),
    status: enumField(STATUSES),
    member: idField(),
    search: textField('', { maxLength: 100 })
  },
  // Everything is server side: q (key name, member e-mail / name), status, member, subtree and paging.
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listTeamKeys(
      filters.team ?? ownTeamId.value,
      { subtree: filters.subtree, q: filters.search.trim(), status: filters.status, member_id: filters.member, page, page_size: pageSize },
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
  return !!a.search || !!a.status || a.member !== null || a.subtree
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('keys.col.name') },
  { key: 'masked_key', label: t('keys.col.key') },
  { key: 'member', label: t('usage.col.member') },
  ...(list.applied.value.subtree ? [{ key: 'team', label: t('team.members.team') }] : []),
  { key: 'group', label: t('keys.col.group') },
  { key: 'models', label: t('adminKeys.models.label') },
  { key: 'status', label: t('keys.col.status') },
  { key: 'quota', label: t('keys.col.usage') },
  { key: 'windows', label: t('teamKeys.windows') },
  { key: 'last_used_at', label: t('keys.col.lastUsedAt') },
  { key: 'expires_at', label: t('keys.col.expiresAt') },
  { key: 'actions', label: t('keys.col.actions') }
])

const statusText = (s: string): string => (te(`keys.status.${s}`) ? t(`keys.status.${s}`) : s)
const statusOptions = computed(() => [{ value: '', label: t('keys.filter.all') }, ...STATUSES.map((s) => ({ value: s, label: statusText(s) }))])
const badge = (s: string): string => (s === 'active' ? 'active' : s === 'quota_exhausted' ? 'warning' : s === 'expired' ? 'error' : 'inactive')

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
  if (k.member_id === selfMemberId.value) {
    if (k.admin_locked) return t('teamKeys.blocked.ownLocked')
    // 平台托管模式: not under 我的 either; the platform administrator manages it.
    return session.selfServiceHeld ? t('teamKeys.blocked.ownManaged') : t('teamKeys.blocked.own')
  }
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

const modelsOf = (k: TeamKey) => keyModelsLabel(k.models, t)

/** `quota_used` is counted only for a key that has a quota; without one the cell says so instead of showing $0. */
const keyQuotaText = (k: TeamKey): string => (k.quota > 0 ? `${formatMoney(k.quota_used)} / ${formatMoney(k.quota)}` : `${t('keys.notCounted')} / ${t('keys.unlimited')}`)

/* ---- the platform administrator's writes ---- */

const editor = useAdminKeyEditor(() => list.reload())
const memberLabel = (k: TeamKey): string => k.member_display_name || k.member_email

/**
 * The member and team a new key is created for: the member the filter picked, in the team the list shows
 * (without 含下级团队 the filter only offers that team's members), or, with the subtree, in the team a listed
 * key of that member names. A string is the reason there is none.
 */
const createTarget = computed<{ memberId: number; teamId: number } | string>(() => {
  const memberId = list.applied.value.member
  if (memberId === null) return t('adminKeys.createPickMember')
  const listed = list.items.value.find((k) => k.member_id === memberId)
  if (listed?.member_status === 'removed') return t('teamKeys.blocked.removedMember')
  if (listed) return { memberId, teamId: listed.team_id }
  if (!list.applied.value.subtree) return { memberId, teamId: teamId.value }
  return t('adminKeys.createPickTeam')
})
const createBlocked = computed(() => (typeof createTarget.value === 'string' ? createTarget.value : undefined))

function createKey(): void {
  const target = createTarget.value
  if (typeof target !== 'string') void editor.openCreate(target.memberId, target.teamId)
}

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
