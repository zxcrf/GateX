<template>
  <Page fill>
    <KeyTabs />
    <PageHeader :scope="t('keys.scope')" />

    <GxAlert v-if="groups.error.value" type="warning" data-test="groups-error">
      <span>{{ t('keys.groupsFailed', { message: groups.error.value }) }}</span>
      <template #action><GxButton size="sm" @click="groups.reload">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>

    <MyLimitsStrip
      :limits="myLimits"
      :loading="stripLoading"
      :balance="ownBalance"
      :today-spent="todaySpent"
      :has-subscription="activeSubCount > 0"
      @refresh="loadStrip"
      @open-account="openAccountLimits"
    />

    <QueryFilter @search="list.search" @reset="list.reset">
      <QueryField :label="t('keys.filter.search')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('keys.filter.searchPlaceholder')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('keys.filter.status')">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :model-value="list.filters.status"
            :options="statusOptions"
            :searchable="false"
            @update:model-value="(v) => list.apply({ status: v as StatusFilter })"
          />
        </template>
      </QueryField>
      <QueryField :label="t('keys.filter.group')" :active="list.applied.value.group_id !== null">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :model-value="list.filters.group_id"
            :options="groupFilterOptions"
            :searchable="false"
            @update:model-value="(v) => list.apply({ group_id: v === null || v === '' ? null : Number(v) })"
          />
        </template>
      </QueryField>
      <template #extra>
        <GxButton variant="primary" :disabled="!canCreate" :title="createHint" data-test="create-key" @click="openCreate">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('keys.create') }}
        </GxButton>
      </template>
    </QueryFilter>

    <Pane>
      <RowActionsProvider>
        <div class="flex min-h-0 max-h-full flex-col overflow-hidden rounded-lg border border-border bg-surface outline-none" :class="refreshing && 'opacity-60'" data-focus-fallback tabindex="-1" :aria-busy="list.loading.value" data-test="keys-table">
        <GxDataTable
          :columns="columns"
          :data="list.items.value"
          :loading="initialLoading"
          row-key="id"
          server-side-sort
          :default-sort-key="list.sort.value.by"
          :default-sort-order="list.sort.value.order"
          @sort="(k, o) => list.setSort(k, o)"
        >
          <template #cell-name="{ row }">
            <span class="block max-w-[160px] truncate font-medium text-fg" :title="decodeEntities(row.name)">{{ decodeEntities(row.name) }}</span>
          </template>
          <template #cell-app="{ row }">
            <KeyAppCell :key-id="row.id" :key-name="decodeEntities(row.name)" :name="apps.get(row.id) ?? ''" editable @saved="(n) => setApp(row.id, n)" />
          </template>
          <template #cell-key="{ row }"><MaskedSecret :value="row.key" /></template>
          <template #cell-group="{ row }">
            <GroupTag v-if="row.group" :group="row.group" />
            <span v-else class="text-fg-muted">{{ t('keys.noGroup') }}</span>
          </template>
          <template #cell-status="{ row }"><GxStatusBadge :status="badgeStatus(row.status)" :label="t(`keys.status.${row.status}`)" /></template>
          <template #cell-usage="{ row }">
            <!-- Upstream counts a key's usage only when the key has a quota: without one there is no number, not a zero. -->
            <span v-if="row.quota > 0" class="tabular-nums">{{ formatMoney(row.quota_used) }} / {{ formatMoney(row.quota) }}</span>
            <span v-else class="cursor-help border-b border-dotted border-fg-muted/60 tabular-nums" :title="t('limitsView.userCol.noQuotaHint')">{{ t('keys.notCounted') }} / {{ t('keys.unlimited') }}</span>
          </template>
          <template #cell-rate_limits="{ row }">
            <div v-if="keyCapOf(row.id)" class="tabular-nums" data-test="key-rate-limits">
              <div class="flex flex-wrap items-center gap-1.5 whitespace-nowrap text-body font-medium text-fg">
                <span>{{ keyCapLine(row.id) }}</span>
                <GxTag v-if="keyCapOf(row.id)!.extraWindowCount > 0" tone="neutral">
                  {{ t('limitsView.userCol.extraWindows', { n: keyCapOf(row.id)!.extraWindowCount }) }}
                </GxTag>
              </div>
              <div class="text-caption text-fg-muted">{{ keyCapSub(row.id) }}</div>
            </div>
            <span v-else class="text-fg-muted">-</span>
          </template>
          <template #cell-expires_at="{ row }">
            <span v-if="row.expires_at" class="tabular-nums">{{ formatDay(row.expires_at) }}</span>
            <span v-else class="text-fg-muted">{{ t('keys.neverExpires') }}</span>
          </template>
          <template #cell-last_used_at="{ row }">
            <span v-if="row.last_used_at" class="tabular-nums">{{ formatDateTime(row.last_used_at) }}</span>
            <span v-else class="text-fg-muted">{{ t('keys.neverUsed') }}</span>
          </template>
          <template #cell-created_at="{ row }"><span class="tabular-nums">{{ formatDay(row.created_at) }}</span></template>
          <template #cell-actions="{ row }">
            <div class="flex items-center justify-start gap-1">
              <GxButton
                variant="text"
                size="sm"
                :aria-label="t('limitsView.userCol.viewAction')"
                :title="t('limitsView.userCol.viewAction')"
                data-test="key-view-limits"
                @click="openKeyLimits(row.id)"
              >
                <template #icon><GxIcon name="eye" /></template>
              </GxButton>
              <RowActions :inline="{ key: 'edit', label: t('keys.action.edit'), icon: 'pencil' }" :items="menuItems(row)" :handler="(k) => onAction(k, row)" />
            </div>
          </template>
          <template #empty>
            <TableEmpty
              :error="list.error.value"
              :filtered="list.filtered.value"
              :title="noGroups ? t('keys.noGroupTitle') : t('keys.emptyTitle')"
              :description="noGroups ? noGroupDesc : t('keys.emptyDesc')"
              @retry="list.reload"
              @reset="list.reset"
            />
          </template>
        </GxDataTable>
        <GxPagination
          v-if="list.total.value > 0"
          class="shrink-0"
          :total="list.total.value"
          :page="list.page.value"
          :page-size="list.pageSize.value"
          @update:page="list.setPage"
          @update:page-size="list.setPageSize"
        />
      </div>
      </RowActionsProvider>
    </Pane>

    <KeyFormDrawer :show="drawerOpen" :editing="editing" :groups="groups.data.value ?? []" @close="drawerOpen = false" @saved="onSaved" />

    <UserLimitsDrawer
      :show="limitsDrawer.open"
      :mode="limitsDrawer.mode"
      :key-id="limitsDrawer.keyId"
      :limits="myLimits"
      :balance="ownBalance"
      :today-spent="todaySpent"
      :active-sub-count="activeSubCount"
      @close="limitsDrawer.open = false"
      @refresh-account="loadStrip"
    />

    <GxModal :show="!!created" :title="t('keys.created.title')" size="md" :close-on-escape="false" :show-close-button="false" @close="closeCreated">
      <div v-if="created" class="space-y-3">
        <GxAlert type="warning" data-test="store-now">{{ t('keys.created.warning') }}</GxAlert>
        <KeyValue :items="createdItems">
          <template #value-key>
            <code class="block break-all rounded bg-canvas px-2 py-1.5 font-mono text-body text-fg" data-test="created-key">{{ created.key }}</code>
          </template>
        </KeyValue>
      </div>
      <template #footer>
        <GxButton data-test="created-copy" @click="copyCreated">
          <template #icon><GxIcon name="copy" /></template>
          {{ t('keys.created.copy') }}
        </GxButton>
        <GxButton variant="primary" data-test="created-done" @click="closeCreated">{{ t('keys.created.done') }}</GxButton>
      </template>
    </GxModal>
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { deleteKey, listKeys, toggleKeyStatus } from '@/api/keys'
import { getAvailableGroups } from '@/api/groups'
import type { ApiKey, ApiKeyStatus } from '@/api/types'
import { ownAccount, subscriptionSummary } from '@/api/billing'
import { getMyLimits, type MyKeyLimitSummary, type MyLimitsResponse } from '@/api/limitsGovernance'
import { getDashboardStats } from '@/api/usage'
import { GxAlert, GxButton, GxDataTable, GxInput, GxModal, GxPagination, GxSelect, GxStatusBadge, GxTag, useToast, type Column } from '@/components/base'
import {
  copyText, decodeEntities, formatDateTime, formatDay, formatMoney, KeyValue, MaskedSecret, Page, Pane, PageHeader, QueryField, QueryFilter, RowActions,
  RowActionsProvider, TableEmpty, type KeyValueItem, type RowMenuItem
} from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { enumField, idField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useSessionStore } from '@/stores/session'
import { groupLabel } from '@/utils/groupLabel'
import GroupTag from './GroupTag.vue'
import KeyAppCell from './KeyAppCell.vue'
import { getOwnKeyApps } from '@/api/teamKeys'
import KeyFormDrawer from './KeyFormDrawer.vue'
import KeyTabs from './KeyTabs.vue'
import MyLimitsStrip from './MyLimitsStrip.vue'
import UserLimitsDrawer from './UserLimitsDrawer.vue'
import { computeStaticKeyCaps, formatUserTokens, formatWindowUnitUser } from './limitsBottleneck'
import { ensurePlanNames } from '@/composables/planNames'

// A key or a call on a plan's group is named by its plan (订阅计费 · Pro).
void ensurePlanNames()

const { t } = useI18n()
const toast = useToast()
const session = useSessionStore()

const STATUSES = ['active', 'inactive', 'quota_exhausted', 'expired'] as const
type StatusFilter = (typeof STATUSES)[number] | ''
/** Sort fields the backend accepts (api_key_repo.go apiKeyListOrder); anything else falls back to id. */
const SORTABLE = ['name', 'group', 'status', 'expires_at', 'last_used_at', 'created_at'] as const

const groups = useAsyncResource((signal) => getAvailableGroups(signal))
/** Key 应用名 of the caller's keys (GateX's; the keys themselves are upstream's). A failed read shows none. */
const apps = ref(new Map<number, string>())
void getOwnKeyApps()
  .then((m) => (apps.value = m))
  .catch(() => undefined)
function setApp(id: number, name: string): void {
  const next = new Map(apps.value)
  if (name) next.set(id, name)
  else next.delete(id)
  apps.value = next
}
const myLimits = ref<MyLimitsResponse | null>(null)
const stripLoading = ref(false)
const ownBalance = ref<number | null>(null)
const todaySpent = ref<number | null>(null)
const activeSubCount = ref(0)

async function loadStrip(): Promise<void> {
  stripLoading.value = true
  try {
    const [lim, acc, stats, subs] = await Promise.allSettled([getMyLimits(), ownAccount(), getDashboardStats(), subscriptionSummary()])
    if (lim.status === 'fulfilled') myLimits.value = lim.value
    if (acc.status === 'fulfilled') ownBalance.value = acc.value.balance
    if (stats.status === 'fulfilled') todaySpent.value = stats.value.today_actual_cost ?? stats.value.today_cost
    if (subs.status === 'fulfilled') activeSubCount.value = subs.value.active_count ?? 0
  } finally {
    stripLoading.value = false
  }
}
void loadStrip()

const keySummaryMap = computed(() => {
  const map = new Map<number, MyKeyLimitSummary>()
  for (const k of myLimits.value?.keys ?? []) map.set(k.api_key_id, k)
  return map
})

function keyCapOf(keyId: number) {
  const summary = keySummaryMap.value.get(keyId)
  return summary ? computeStaticKeyCaps(summary) : null
}

function keyCapLine(keyId: number): string {
  const cap = keyCapOf(keyId)
  if (!cap) return '-'
  const conc = cap.effectiveConc && cap.effectiveConc > 0
    ? t('limitsView.userCol.concCount', { n: cap.effectiveConc })
    : t('limitsView.userCol.unlimitedConc')
  const req = cap.shortestReq
    ? `${cap.shortestReq.limit} ${formatWindowUnitUser(cap.shortestReq.window_seconds, false)}`
    : t('limitsView.userCol.unlimitedRate')
  return `${conc} · ${req}`
}

function keyCapSub(keyId: number): string {
  const summary = keySummaryMap.value.get(keyId)
  const cap = keyCapOf(keyId)
  if (!cap) return ''
  const tok = cap.shortestTok
    ? `${formatUserTokens(cap.shortestTok.limit)} ${formatWindowUnitUser(cap.shortestTok.window_seconds, true)}`
    : t('limitsView.userCol.tokenUnlimited')
  return summary?.active_schedule_name ? `${tok} · ${t('limitsView.userCol.peakHint')}` : tok
}

const limitsDrawer = reactive<{ open: boolean; mode: 'key' | 'account'; keyId: number | null }>({ open: false, mode: 'key', keyId: null })
function openAccountLimits(): void {
  limitsDrawer.mode = 'account'
  limitsDrawer.keyId = null
  limitsDrawer.open = true
}
function openKeyLimits(keyId: number): void {
  limitsDrawer.mode = 'key'
  limitsDrawer.keyId = keyId
  limitsDrawer.open = true
}

const noGroups = computed(() => !groups.loading.value && !groups.error.value && (groups.data.value?.length ?? 0) === 0)
const canCreate = computed(() => !groups.loading.value && !groups.error.value && (groups.data.value?.length ?? 0) > 0)
const createHint = computed(() => (noGroups.value ? t('keys.noGroupHint') : groups.error.value ? t('keys.groupsFailedHint') : undefined))
const isTeamAdmin = computed(() => session.member?.role === 'team_admin' || session.isPlatformAdmin)
const noGroupDesc = computed(() => (isTeamAdmin.value ? t('keys.noGroupDescAdmin') : t('keys.noGroupDesc')))

const list = useListPage({
  fields: {
    search: textField('', { maxLength: 100 }),
    status: enumField(STATUSES),
    /** 0 = keys without a group (backend `group_id=0`). */
    group_id: idField({ allowZero: true })
  },
  sort: { allowed: SORTABLE, default: { by: 'created_at', order: 'desc' } },
  fetch: async ({ page, pageSize, filters, sort, signal }) => {
    const res = await listKeys(
      {
        page,
        page_size: pageSize,
        ...(filters.search.trim() ? { search: filters.search.trim() } : {}),
        ...(filters.status ? { status: filters.status } : {}),
        ...(filters.group_id !== null ? { group_id: filters.group_id } : {}),
        sort_by: sort.by,
        sort_order: sort.order
      },
      signal
    )
    return { items: res.items, total: res.total }
  }
})

/** No layout jump: the first load shows skeleton rows, later refetches keep (and dim) the old rows. */
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('keys.col.name'), sortable: true },
  { key: 'app', label: t('keys.col.app') },
  { key: 'key', label: t('keys.col.key') },
  { key: 'group', label: t('keys.col.group'), sortable: true },
  { key: 'status', label: t('keys.col.status'), sortable: true },
  { key: 'usage', label: t('keys.col.usage') },
  { key: 'rate_limits', label: t('limitsView.userCol.rateLimits') },
  { key: 'expires_at', label: t('keys.col.expiresAt'), sortable: true },
  { key: 'last_used_at', label: t('keys.col.lastUsedAt'), sortable: true },
  { key: 'created_at', label: t('keys.col.createdAt'), sortable: true },
  { key: 'actions', label: t('keys.col.actions') }
])

const statusOptions = computed(() => [
  { value: '', label: t('keys.filter.all') },
  ...STATUSES.map((s) => ({ value: s, label: t(`keys.status.${s}`) }))
])
const groupFilterOptions = computed(() => [
  { value: null, label: t('keys.filter.all') },
  { value: 0, label: t('keys.noGroup') },
  ...(groups.data.value ?? []).map((g) => ({ value: g.id, label: groupLabel(g) }))
])

const BADGE: Record<ApiKeyStatus, string> = { active: 'active', inactive: 'inactive', quota_exhausted: 'warning', expired: 'error' }
const badgeStatus = (s: ApiKeyStatus): string => BADGE[s] ?? 'inactive'

/** Rows with a status request in flight (guards double submit). */
const busy = reactive(new Set<number>())

function menuItems(row: ApiKey): RowMenuItem[] {
  const toggleable = (row.status === 'active' || row.status === 'inactive') && !busy.has(row.id)
  return [
    { key: 'toggle', label: row.status === 'active' ? t('keys.action.disable') : t('keys.action.enable'), icon: row.status === 'active' ? 'stop' : 'play', disabled: !toggleable },
    { key: 'copy', label: t('keys.action.copy'), icon: 'copy' },
    {
      key: 'delete',
      label: t('keys.action.delete'),
      icon: 'trash',
      danger: true,
      confirm: { title: t('keys.deleteTitle'), message: t('keys.deleteMessage', { name: decodeEntities(row.name) }) }
    }
  ]
}

const drawerOpen = ref(false)
const editing = ref<ApiKey | null>(null)
const created = ref<ApiKey | null>(null)

function openCreate() {
  if (!canCreate.value) return
  editing.value = null
  drawerOpen.value = true
}

async function onAction(action: string, row: ApiKey): Promise<void> {
  if (busy.has(row.id)) return
  busy.add(row.id)
  try {
    if (action === 'edit') {
      editing.value = row
      drawerOpen.value = true
    } else if (action === 'copy') {
      if (await copyText(row.key)) toast.success(t('house.copy.copied'), 1500)
      else toast.error(t('house.copy.failed'))
    } else if (action === 'toggle') {
      const next = row.status === 'active' ? 'inactive' : 'active'
      await toggleKeyStatus(row.id, next)
      toast.success(next === 'active' ? t('keys.toast.enabled') : t('keys.toast.disabled'))
      await list.reload()
    } else if (action === 'delete') {
      await deleteKey(row.id)
      toast.success(t('keys.toast.deleted'))
      await list.reload()
    }
  } catch (e) {
    // A key an administrator switched off answers 403 GATEX_KEY_ADMIN_LOCKED to being switched on and to
    // being deleted. Upstream's own key list does not say which keys are locked, so the member learns it
    // here, on the action that was refused. Other reasons are translated when known, else the server's text.
    toast.error(errorMessage(e, t('keys.toast.actionFailed')))
  } finally {
    busy.delete(row.id)
  }
}

function onSaved(key: ApiKey, wasCreated: boolean) {
  drawerOpen.value = false
  if (wasCreated) created.value = key
  void list.reload()
  void loadStrip()
}

const createdItems = computed<KeyValueItem[]>(() => [
  { key: 'name', label: t('keys.col.name'), value: created.value ? decodeEntities(created.value.name) : '' },
  { key: 'group', label: t('keys.col.group'), value: created.value?.group ? groupLabel(created.value.group) : t('keys.noGroup') },
  { key: 'key', label: t('keys.col.key') }
])

async function copyCreated() {
  if (created.value && (await copyText(created.value.key))) toast.success(t('house.copy.copied'), 1500)
  else toast.error(t('house.copy.failed'))
}

/** The full key lives only in this ref; dropping it removes it from memory and DOM. */
function closeCreated() {
  created.value = null
}
</script>
