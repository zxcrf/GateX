<template>
  <Page>
    <KeyTabs />
    <PageHeader :scope="t('keys.scope')" />

    <!-- 平台托管模式: the keys are the platform administrator's to assign; the member only uses them. -->
    <GxAlert v-if="held" type="info" data-test="keys-managed">{{ t('keys.managed') }}</GxAlert>

    <GxAlert v-if="groups.error.value && !held" type="warning" data-test="groups-error">
      <span>{{ t('keys.groupsFailed', { message: groups.error.value }) }}</span>
      <template #action><GxButton size="sm" @click="groups.reload">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>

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
      <template #more>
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
      </template>
      <template v-if="!held" #extra>
        <GxButton variant="primary" :disabled="!canCreate" :title="createHint" data-test="create-key" @click="openCreate">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('keys.create') }}
        </GxButton>
      </template>
    </QueryFilter>

    <RowActionsProvider>
      <div class="overflow-hidden rounded-lg border border-border bg-surface outline-none" :class="refreshing && 'opacity-60'" data-focus-fallback tabindex="-1" :aria-busy="list.loading.value" data-test="keys-table">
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
          <template #cell-key="{ row }"><MaskedSecret :value="row.key" /></template>
          <template #cell-group="{ row }">
            <GroupTag v-if="row.group" :group="row.group" />
            <span v-else class="text-fg-muted">{{ t('keys.noGroup') }}</span>
          </template>
          <template #cell-models="{ row }">
            <span :class="modelsOf(row).scoped ? 'text-fg' : 'text-fg-muted'" :title="modelsOf(row).title" data-test="key-models-cell">{{ modelsOf(row).text }}</span>
          </template>
          <template #cell-status="{ row }"><GxStatusBadge :status="badgeStatus(row.status)" :label="t(`keys.status.${row.status}`)" /></template>
          <template #cell-usage="{ row }">
            <!-- Upstream counts a key's usage only when the key has a quota: without one there is no number, not a zero. -->
            <span class="tabular-nums">{{ row.quota > 0 ? formatMoney(row.quota_used) : t('keys.notCounted') }} / {{ row.quota > 0 ? formatMoney(row.quota) : t('keys.unlimited') }}</span>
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
            <RowActions :inline="held ? undefined : { key: 'edit', label: t('keys.action.edit'), icon: 'pencil' }" :items="menuItems(row)" :handler="(k) => onAction(k, row)" />
          </template>
          <template #empty>
            <TableEmpty
              :error="list.error.value"
              :filtered="list.filtered.value"
              :title="noGroups && !held ? t('keys.noGroupTitle') : t('keys.emptyTitle')"
              :description="held ? t('keys.managedEmptyDesc') : noGroups ? noGroupDesc : t('keys.emptyDesc')"
              @retry="list.reload"
              @reset="list.reset"
            />
          </template>
        </GxDataTable>
        <GxPagination
          v-if="list.total.value > 0"
          :total="list.total.value"
          :page="list.page.value"
          :page-size="list.pageSize.value"
          @update:page="list.setPage"
          @update:page-size="list.setPageSize"
        />
      </div>
    </RowActionsProvider>

    <KeyFormDrawer :show="drawerOpen" :editing="editing" :groups="groups.data.value ?? []" @close="drawerOpen = false" @saved="onSaved" />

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
import { errorMessage, isManagedRefusal } from '@/api/errors'
import { deleteKey, listKeys, toggleKeyStatus } from '@/api/keys'
import { getAvailableGroups } from '@/api/groups'
import { ownKeyModels } from '@/api/teamKeys'
import type { ApiKey, ApiKeyStatus } from '@/api/types'
import { GxAlert, GxButton, GxDataTable, GxInput, GxModal, GxPagination, GxSelect, GxStatusBadge, useToast, type Column } from '@/components/base'
import {
  copyText, decodeEntities, formatDateTime, formatDay, formatMoney, KeyValue, MaskedSecret, Page, PageHeader, QueryField, QueryFilter, RowActions,
  RowActionsProvider, TableEmpty, type KeyValueItem, type RowMenuItem
} from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { enumField, idField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useSessionStore } from '@/stores/session'
import { groupLabel } from '@/utils/groupLabel'
import GroupTag from './GroupTag.vue'
import KeyFormDrawer from './KeyFormDrawer.vue'
import { keyModelsLabel } from './keyModels'
import KeyTabs from './KeyTabs.vue'

const { t } = useI18n()
const toast = useToast()
const session = useSessionStore()

const STATUSES = ['active', 'inactive', 'quota_exhausted', 'expired'] as const
type StatusFilter = (typeof STATUSES)[number] | ''
/** Sort fields the backend accepts (api_key_repo.go apiKeyListOrder); anything else falls back to id. */
const SORTABLE = ['name', 'group', 'status', 'expires_at', 'last_used_at', 'created_at'] as const

const groups = useAsyncResource((signal) => getAvailableGroups(signal))
const noGroups = computed(() => !groups.loading.value && !groups.error.value && (groups.data.value?.length ?? 0) === 0)
const canCreate = computed(() => !groups.loading.value && !groups.error.value && (groups.data.value?.length ?? 0) > 0)
const createHint = computed(() => (noGroups.value ? t('keys.noGroupHint') : groups.error.value ? t('keys.groupsFailedHint') : undefined))
const isTeamAdmin = computed(() => session.member?.role === 'team_admin' || session.isPlatformAdmin)
const noGroupDesc = computed(() => (isTeamAdmin.value ? t('keys.noGroupDescAdmin') : t('keys.noGroupDesc')))
/**
 * 平台托管模式 (#59): the member (team administrators included) only uses their keys. Creating, editing, switching
 * and deleting are not offered; copying the value stays. The server refuses those writes either way.
 */
const held = computed(() => session.selfServiceHeld)

/**
 * The models each of the member's keys is limited to, set by the platform administrator (#58); a key not listed
 * reaches every model the member can call. The column appears once any key is limited.
 */
const keyScopes = ref<Record<number, string[]>>({})
const scoped = computed(() => Object.keys(keyScopes.value).length > 0)
const modelsOf = (k: ApiKey) => keyModelsLabel(keyScopes.value[k.id], t)

const list = useListPage({
  fields: {
    search: textField('', { maxLength: 100 }),
    status: enumField(STATUSES),
    /** 0 = keys without a group (backend `group_id=0`). */
    group_id: idField({ allowZero: true })
  },
  sort: { allowed: SORTABLE, default: { by: 'created_at', order: 'desc' } },
  fetch: async ({ page, pageSize, filters, sort, signal }) => {
    const [res, scopes] = await Promise.all([
      listKeys(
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
      ),
      // Read-only and informative: the gateway enforces a scope whether or not it is shown, so a failure only hides the column.
      ownKeyModels(signal).catch(() => ({}))
    ])
    keyScopes.value = scopes
    return { items: res.items, total: res.total }
  }
})

/** No layout jump: the first load shows skeleton rows, later refetches keep (and dim) the old rows. */
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('keys.col.name'), sortable: true },
  { key: 'key', label: t('keys.col.key') },
  { key: 'group', label: t('keys.col.group'), sortable: true },
  ...(scoped.value ? [{ key: 'models', label: t('adminKeys.models.label') }] : []),
  { key: 'status', label: t('keys.col.status'), sortable: true },
  { key: 'usage', label: t('keys.col.usage') },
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
  if (held.value) return [{ key: 'copy', label: t('keys.action.copy'), icon: 'copy' }]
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
  if (!canCreate.value || held.value) return
  editing.value = null
  drawerOpen.value = true
}

async function onAction(action: string, row: ApiKey): Promise<void> {
  if (busy.has(row.id) || (held.value && action !== 'copy')) return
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
    // Switched on since the context was read: take it again, so the page stops offering what is refused.
    if (isManagedRefusal(e)) void session.refreshTeamContext()
  } finally {
    busy.delete(row.id)
  }
}

function onSaved(key: ApiKey, wasCreated: boolean) {
  drawerOpen.value = false
  if (wasCreated) created.value = key
  void list.reload()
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
