<template>
  <Page>
    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('routing.keyword')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('routing.keywordPlaceholder')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('routing.platform')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('routing.platform')" :model-value="list.filters.platform" :options="platformOptions" :searchable="false" @update:model-value="(v) => list.apply({ platform: String(v ?? '') })" />
        </template>
      </QueryField>
    </QueryFilter>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="groups-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-name="{ row }">
          <div class="flex flex-wrap items-center gap-2">
            <span class="font-medium text-fg">{{ row.name }}</span>
            <GxStatusBadge v-if="row.status !== 'active'" status="warning" :label="t('routing.inactive')" />
          </div>
        </template>
        <template #cell-platform="{ row }">{{ platformLabel(row.platform) }}</template>
        <template #cell-rate_multiplier="{ row }"><span class="tabular-nums">×{{ row.rate_multiplier }}</span></template>
        <template #cell-type="{ row }">{{ t(`routing.type.${row.subscription_type === 'subscription' ? 'subscription' : 'standard'}`) }}</template>
        <template #cell-rpm_limit="{ row }">
          <span v-if="row.rpm_limit > 0" class="tabular-nums">{{ row.rpm_limit }}</span>
          <span v-else class="text-fg-muted">{{ t('routing.unlimited') }}</span>
        </template>
        <template #cell-routing="{ row }">
          <span v-if="!supportsRouting(row.platform) && row.platform !== COMPOSITE_PLATFORM" class="text-fg-muted" data-test="routing-state">-</span>
          <GxStatusBadge v-else :status="row.model_routing_enabled ? 'active' : 'inactive'" :label="routingText(row)" data-test="routing-state" />
        </template>
        <template #cell-fallback="{ row }">
          <div v-if="row.fallback_group_id !== null || row.fallback_group_id_on_invalid_request !== null" class="space-y-0.5" data-test="fallback-cell">
            <div v-if="row.fallback_group_id !== null">{{ groupName(row.fallback_group_id) }}</div>
            <div v-if="row.fallback_group_id_on_invalid_request !== null" class="flex items-center gap-1">
              <GxTag>{{ t('routing.invalidFallbackTag') }}</GxTag>
              {{ groupName(row.fallback_group_id_on_invalid_request) }}
            </div>
          </div>
          <span v-else class="text-fg-muted">-</span>
        </template>
        <template #cell-accounts="{ row }"><span class="tabular-nums">{{ row.account_count ?? 0 }}</span></template>
        <template #cell-actions="{ row }">
          <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
          <div class="flex items-center justify-start gap-1">
            <GxButton variant="text" size="sm" :aria-label="t('routing.editRouting')" :title="t('routing.editRouting')" data-test="edit-routing" @click="routingFor = row.id">
              <template #icon><GxIcon name="branch" /></template>
            </GxButton>
            <GxButton variant="text" size="sm" :aria-label="t('routing.accounts')" :title="t('routing.accounts')" data-test="edit-accounts" @click="accountsFor = { id: row.id, name: row.name }">
              <template #icon><GxIcon name="human" /></template>
            </GxButton>
          </div>
        </template>
        <template #empty>
          <TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('routing.empty')" @retry="list.reload" @reset="list.reset()" />
        </template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <PanelError v-if="groupsError" :message="`${t('routing.groupsLoadFailed')}：${groupsError}`" data-test="groups-error" @retry="loadAll" />

    <GroupRoutingDrawer :show="routingFor !== null" :group-id="routingFor" :groups="allGroups" @close="routingFor = null" @saved="onSaved" />
    <GroupAccountsDrawer :show="accountsFor !== null" :group="accountsFor" @close="closeAccounts" />
  </Page>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { platformLabel, QUOTA_PLATFORMS } from '@/api/limits'
import { listRoutingGroups, MAX_PAGE_SIZE, type RoutingGroup } from '@/api/routing'
import { GxButton, GxDataTable, GxInput, GxPagination, GxSelect, GxStatusBadge, GxTag, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { Page, QueryField, QueryFilter, TableEmpty } from '@/components/house'
import { enumField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import PanelError from '@/views/dashboard/PanelError.vue'
import GroupAccountsDrawer from './routing/GroupAccountsDrawer.vue'
import GroupRoutingDrawer from './routing/GroupRoutingDrawer.vue'
import { COMPOSITE_PLATFORM, supportsRouting } from './routing/routingRules'

const { t } = useI18n()

const PLATFORMS = QUOTA_PLATFORMS.map((p) => p.id)

const list = useListPage({
  fields: { search: textField('', { maxLength: 100 }), platform: enumField(PLATFORMS) },
  // Server side: search (name substring), platform, page, page_size.
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listRoutingGroups({ page, page_size: pageSize, search: filters.search.trim(), platform: filters.platform }, signal)
    return { items: res.items, total: res.total }
  }
})

const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('routing.col.name') },
  { key: 'platform', label: t('routing.col.platform') },
  { key: 'rate_multiplier', label: t('routing.col.rate'), class: 'text-right' },
  { key: 'type', label: t('routing.col.type') },
  { key: 'rpm_limit', label: t('routing.col.rpm'), class: 'text-right' },
  { key: 'routing', label: t('routing.col.routing') },
  { key: 'fallback', label: t('routing.col.fallback') },
  { key: 'accounts', label: t('routing.col.accounts'), class: 'text-right' },
  { key: 'actions', label: t('routing.col.actions'), width: 80 }
])

const platformOptions = computed(() => [{ value: '', label: t('keys.filter.all') }, ...QUOTA_PLATFORMS.map((p) => ({ value: p.id, label: p.label }))])

/** Every group, for the names of the fallbacks and the candidates in the editor (the list itself is paged). */
const allGroups = ref<RoutingGroup[]>([])
const groupsError = ref('')
let allSeq = 0
/** Only the latest request may write (answers can arrive out of order). A failed read is said, and the list read before stays. */
async function loadAll(): Promise<void> {
  const mine = ++allSeq
  try {
    const items = (await listRoutingGroups({ page: 1, page_size: MAX_PAGE_SIZE })).items
    if (mine !== allSeq) return
    allGroups.value = items
    groupsError.value = ''
  } catch (e) {
    if (mine === allSeq) groupsError.value = errorMessage(e, t('routing.groupsLoadFailed'))
  }
}
onMounted(() => void loadAll())

const groupName = (id: number): string => allGroups.value.find((g) => g.id === id)?.name ?? t('routing.group.unknown', { id })

function routingText(g: RoutingGroup): string {
  const n = Object.keys(g.model_routing ?? {}).length
  if (g.model_routing_enabled) return t('routing.routingOn', { n })
  return n > 0 ? t('routing.routingOffRules', { n }) : t('routing.routingNone')
}

const routingFor = ref<number | null>(null)
// The candidates are read again each time the editor opens: the other groups may have changed since the list was.
watch(routingFor, (id) => {
  if (id !== null) void loadAll()
})
const accountsFor = ref<{ id: number; name: string } | null>(null)

async function onSaved(): Promise<void> {
  routingFor.value = null
  await Promise.all([list.reload(), loadAll()])
}
/** Scheduling edits change the account counts nowhere, but the numbers shown elsewhere are the server's: nothing to refresh. */
const closeAccounts = (): void => {
  accountsFor.value = null
}
</script>
