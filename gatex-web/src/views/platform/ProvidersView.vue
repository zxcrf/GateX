<template>
  <Page fill>
    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('platform.providers.filter.search')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('platform.providers.filter.searchPlaceholder')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('platform.providers.filter.platform')">
        <template #default="{ id }">
          <GxSelect :id="id" :model-value="list.filters.platform" :options="platformOptions" :searchable="false" @update:model-value="(v) => list.apply({ platform: v as PlatformFilter })" />
        </template>
      </QueryField>
      <QueryField :label="t('platform.providers.filter.status')">
        <template #default="{ id }">
          <GxSelect :id="id" :model-value="list.filters.status" :options="statusOptions" :searchable="false" @update:model-value="(v) => list.apply({ status: v as StatusFilter })" />
        </template>
      </QueryField>
      <QueryField :label="t('platform.providers.filter.group')">
        <template #default="{ id }">
          <GxSelect :id="id" :model-value="list.filters.group" :options="groupOptions" :searchable="false" @update:model-value="(v) => list.apply({ group: v === null ? '' : String(v) })" />
        </template>
      </QueryField>
      <template #extra>
        <GxDropdown align="right" :items="createItems" @select="(k) => openCreate(k as OnboardKind)">
          <template #trigger="{ open }">
            <GxButton variant="primary" data-test="provider-create">
              <template #icon><GxIcon name="plus" /></template>
              {{ t('platform.providers.create') }}
              <GxIcon name="chevronDown" :class="['ml-1', open && 'rotate-180']" />
            </GxButton>
          </template>
        </GxDropdown>
      </template>
    </QueryFilter>

    <div class="flex flex-wrap items-center justify-between gap-2" data-test="kind-filter">
      <Segmented size="md" :model-value="list.applied.value.kind" :options="kindOptions" :label="t('platform.providers.col.access')" @update:model-value="(v) => list.apply({ kind: v as KindFilter })" />
      <div v-if="list.total.value > 0" class="flex items-center gap-3 text-caption tabular-nums text-fg-muted" data-test="providers-summary">
        <span>{{ t('platform.providers.summaryTotal', { total: list.total.value }) }}</span>
        <span class="inline-flex items-center gap-1.5 text-secondary">
          <span class="inline-block h-1.5 w-1.5 rounded-full bg-success-500" aria-hidden="true" />
          <span>{{ t('platform.providers.summarySchedulable', { n: schedulablePageCount }) }}</span>
        </span>
      </div>
    </div>

    <Pane>
      <RowActionsProvider>
        <div class="flex min-h-0 max-h-full flex-col overflow-hidden rounded-lg border border-border bg-surface shadow-card" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="providers-table">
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
              <span class="block max-w-[180px] truncate font-semibold text-fg" :title="row.name">{{ row.name }}</span>
            </template>
            <template #cell-access="{ row }">
              <div class="whitespace-nowrap" data-test="row-access" :data-kind="row.provider.kind">
                <GxTag :tone="row.provider.kind === 'vendor' ? 'brand' : 'neutral'">{{ t(`platform.providers.kind.${row.provider.kind}`) }}</GxTag>
                <span v-if="row.provider.kind === 'vendor' && row.provider.vendor_name" class="mt-1 block max-w-[140px] truncate text-caption text-secondary" :title="row.provider.vendor_name">{{ row.provider.vendor_name }}</span>
              </div>
            </template>
            <template #cell-models="{ row }">
              <div v-if="row.provider.models.length" class="flex max-w-[230px] flex-wrap items-center gap-1" data-test="row-models">
                <code v-for="m in row.provider.models.slice(0, 2)" :key="m.code" class="inline-flex h-[22px] items-center rounded border border-border bg-canvas px-1.5 font-mono text-caption text-fg">{{ m.code }}</code>
                <GxTooltip
                  v-if="row.provider.models.length > 2"
                  class="!ml-0"
                  :content="row.provider.models.slice(2).map((m: ProviderModel) => m.code).join('、')"
                  width-class="max-w-xs w-max"
                >
                  <template #trigger>
                    <span class="inline-flex h-[22px] items-center rounded border border-border bg-canvas px-1.5 font-mono text-caption font-medium text-fg-muted" :title="row.provider.models.slice(2).map((m: ProviderModel) => m.code).join('、')">+{{ row.provider.models.length - 2 }}</span>
                  </template>
                </GxTooltip>
              </div>
              <span v-else class="text-fg-muted">-</span>
            </template>
            <template #cell-kind="{ row }">
              <span class="whitespace-nowrap font-medium text-fg">{{ platformName(row.platform) }}</span>
              <span class="mt-0.5 block text-caption text-fg-muted">{{ typeName(row.type) }}</span>
            </template>
            <template #cell-status="{ row }">
              <div class="space-y-0.5" data-test="row-status" :title="statusTip(row)">
                <div><GxStatusBadge :status="badgeOf(runtimeOf(row).kind)" :label="t(`platform.providers.runtime.${runtimeOf(row).kind}`)" /></div>
                <span v-if="runtimeOf(row).until" class="block text-caption tabular-nums text-fg-muted" data-test="row-until">{{ t('platform.providers.until', { time: formatDateTime(runtimeOf(row).until) }) }}</span>
                <span v-if="row.temp_unschedulable_reason && runtimeOf(row).kind === 'temp_unschedulable'" class="block max-w-[200px] truncate text-caption text-fg-muted" :title="row.temp_unschedulable_reason">{{ row.temp_unschedulable_reason }}</span>
                <GxStatusBadge v-for="m in modelLimits(row)" :key="m.model" status="warning" :label="m.model" class="mr-1" data-test="model-limit" :title="t('platform.providers.until', { time: formatDateTime(m.until) })" />
                <span v-if="row.error_message" class="block max-w-[220px] truncate text-caption text-danger-700" :title="row.error_message" data-test="row-error">{{ row.error_message }}</span>
              </div>
            </template>
            <template #cell-schedulable="{ row }">
              <GxToggle :model-value="row.schedulable" :disabled="busy.has(row.id)" :aria-label="t('platform.providers.schedulableOf', { name: row.name })" data-test="row-schedulable" @update:model-value="(v) => toggleSchedulable(row, v)" />
            </template>
            <template #cell-groups="{ row }">
              <div v-if="row.groups?.length" class="flex max-w-[200px] flex-wrap items-center gap-1" data-test="row-groups">
                <span v-for="g in row.groups.slice(0, 2)" :key="g.id" class="inline-flex h-[22px] items-center rounded bg-surface-2 px-1.5 text-caption font-medium text-secondary">{{ g.name }}</span>
                <GxTooltip
                  v-if="row.groups.length > 2"
                  class="!ml-0"
                  :content="row.groups.slice(2).map((g: AccountGroup) => g.name).join('、')"
                  width-class="max-w-xs w-max"
                >
                  <template #trigger>
                    <span class="inline-flex h-[22px] items-center rounded bg-surface-2 px-1.5 text-caption text-fg-muted" :title="row.groups.slice(2).map((g: AccountGroup) => g.name).join('、')">+{{ row.groups.length - 2 }}</span>
                  </template>
                </GxTooltip>
              </div>
              <span v-else class="text-caption text-fg-muted" data-test="row-no-group">{{ t('platform.providers.noGroup') }}</span>
            </template>
            <template #cell-routing="{ row }">
              <div class="flex flex-wrap items-center gap-1.5 whitespace-nowrap" data-test="row-routing">
                <GxTag v-if="(row.provider.region || 'internal') === 'external'" tone="warning">{{ t('platform.providers.region.external') }}</GxTag>
                <span v-else class="inline-flex items-center gap-1.5 text-caption text-secondary">
                  <span class="inline-block h-1.5 w-1.5 rounded-full bg-ink-300" aria-hidden="true" />
                  <span>{{ t('platform.providers.region.internal') }}</span>
                </span>
                <GxTag v-if="row.provider.performance_tier === 'fast'" tone="brand">{{ t('platform.providers.tier.fast') }}</GxTag>
              </div>
            </template>
            <template #cell-priority="{ row }"><span class="font-medium tabular-nums text-fg">{{ row.priority }}</span></template>
            <template #cell-concurrency="{ row }">
              <span class="whitespace-nowrap tabular-nums">
                <span class="font-medium text-fg">{{ row.current_concurrency ?? 0 }}</span><span class="text-fg-muted"> / </span><span class="text-secondary">{{ row.concurrency }}</span>
              </span>
            </template>
            <template #cell-actions="{ row }">
              <RowActions :inline="{ key: 'edit', label: t('platform.providers.edit'), icon: 'pencil' }" :items="menuItems(row)" :handler="(k) => onAction(k, row)" />
            </template>
            <template #empty>
              <TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('platform.providers.empty')" @retry="list.reload" @reset="list.reset()" />

            </template>
          </GxDataTable>
          <GxPagination v-if="list.total.value > 0" class="shrink-0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
        </div>
      </RowActionsProvider>
    </Pane>

    <SelfHostedDrawer :show="drawer === 'self_hosted'" :editing="editing" @close="closeDrawer" @saved="onSaved" />
    <VendorDrawer :show="drawer === 'vendor'" :editing="editing" @close="closeDrawer" @saved="onSaved" />
    <ProviderTestDialog :show="!!testing" :account="testing" @close="testing = null" @done="list.reload" />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ACCOUNT_SORTS, deleteAccount, setAccountSchedulable, type AccountGroup, type ProviderAccount } from '@/api/accounts'
import { errorMessage } from '@/api/errors'
import { listProviders, PROVIDER_KINDS, PROVIDER_PLATFORMS, recoverProvider, type ProviderItem, type ProviderKind, type ProviderModel, type ProviderPlatform } from '@/api/providers'
import { listAllGroups } from '@/api/team'
import { GxButton, GxDataTable, GxDropdown, GxInput, GxPagination, GxSelect, GxStatusBadge, GxTag, GxToggle, GxTooltip, useToast, type Column } from '@/components/base'
import { formatDateTime, Page, Pane, QueryField, QueryFilter, RowActions, RowActionsProvider, Segmented, TableEmpty, type RowMenuItem } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { enumField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { platformName, STATUS_FILTERS, typeName } from './providers/labels'
import ProviderTestDialog from './providers/ProviderTestDialog.vue'
import { badgeOf, isDisabled, modelLimits, needsRecovery, runtimeOf, statusTip } from './providers/providerStatus'
import SelfHostedDrawer from './providers/SelfHostedDrawer.vue'
import VendorDrawer from './providers/VendorDrawer.vue'

const { t } = useI18n()
const toast = useToast()

type PlatformFilter = ProviderPlatform | ''
type StatusFilter = (typeof STATUS_FILTERS)[number] | ''
type KindFilter = ProviderKind | ''
type OnboardKind = 'self_hosted' | 'vendor'

const groups = useAsyncResource((signal) => listAllGroups(signal))

const list = useListPage({
  fields: {
    search: textField('', { maxLength: 100 }),
    kind: enumField(PROVIDER_KINDS),
    platform: enumField(PROVIDER_PLATFORMS),
    status: enumField(STATUS_FILTERS),
    group: textField('', { maxLength: 12 })
  },
  sort: { allowed: ACCOUNT_SORTS, default: { by: 'name', order: 'asc' } },
  // Server side, all of it: the account filters of upstream's list plus the kind, sort, page, page_size.
  fetch: async ({ page, pageSize, filters, sort, signal }) => {
    const group = /^(\d+|ungrouped)$/.test(filters.group) ? filters.group : ''
    const res = await listProviders(
      { page, page_size: pageSize, kind: filters.kind, search: filters.search.trim(), platform: filters.platform, status: filters.status, group, sort_by: sort.by, sort_order: sort.order },
      signal
    )
    return { items: res.items, total: res.total }
  }
})

const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)
const schedulablePageCount = computed(() => list.items.value.filter((x) => x.schedulable).length)

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('platform.providers.col.name'), sortable: true },
  { key: 'access', label: t('platform.providers.col.access') },
  { key: 'models', label: t('platform.providers.col.models') },
  { key: 'kind', label: t('platform.providers.col.kind') },
  { key: 'status', label: t('platform.providers.col.status'), sortable: true },
  { key: 'schedulable', label: t('platform.providers.col.schedulable') },
  { key: 'groups', label: t('platform.providers.col.groups') },
  { key: 'routing', label: t('platform.providers.col.routing') },
  { key: 'priority', label: t('platform.providers.col.priority'), sortable: true, class: 'text-right' },
  { key: 'concurrency', label: t('platform.providers.col.concurrency'), class: 'text-right' },
  { key: 'actions', label: t('team.col.actions'), width: 96 }
])

const all = computed(() => ({ value: '', label: t('keys.filter.all') }))
const kindOptions = computed(() => [{ value: '' as KindFilter, label: t('keys.filter.all') }, ...PROVIDER_KINDS.map((k) => ({ value: k as KindFilter, label: t(`platform.providers.kind.${k}`) }))])
const platformOptions = computed(() => [all.value, ...PROVIDER_PLATFORMS.map((p) => ({ value: p, label: platformName(p) }))])
const statusOptions = computed(() => [all.value, ...STATUS_FILTERS.map((s) => ({ value: s, label: t(`platform.providers.runtime.${s}`) }))])
const groupOptions = computed(() => [all.value, { value: 'ungrouped', label: t('platform.providers.noGroup') }, ...(groups.data.value ?? []).map((g) => ({ value: String(g.id), label: g.name }))])
const createItems = computed(() => [
  { key: 'self_hosted', label: t('platform.providers.kind.self_hosted') },
  { key: 'vendor', label: t('platform.providers.onboard.vendorTitle') }
])

/** Rows whose schedulable switch is waiting for its answer. */
const busy = reactive(new Set<number>())

/**
 * The server's answer is the account as it is now. Upstream's answers (the schedulable switch) carry no provider
 * fields: the row keeps its own and recomputes whether it needs recovery.
 */
function patchRow(a: ProviderAccount | ProviderItem): void {
  const i = list.items.value.findIndex((x) => x.id === a.id)
  if (i === -1) return
  const old = list.items.value[i]
  const provider = 'provider' in a ? a.provider : { ...old.provider, needs_recovery: needsRecovery(a) }
  list.items.value[i] = { ...old, ...a, provider }
}

async function toggleSchedulable(row: ProviderItem, on: boolean): Promise<void> {
  if (busy.has(row.id)) return
  busy.add(row.id)
  try {
    patchRow(await setAccountSchedulable(row.id, on))
  } catch (e) {
    toast.error(errorMessage(e))
    // Whatever happened, the switch shows what the server holds.
    await list.reload()
  } finally {
    busy.delete(row.id)
  }
}

function menuItems(row: ProviderItem): RowMenuItem[] {
  const disabled = isDisabled(row)
  const recoverable = row.provider.needs_recovery && !disabled
  const n = row.groups?.length ?? 0
  const items: RowMenuItem[] = [
    { key: 'test', label: t('platform.providers.test.action'), icon: 'lightning', confirm: false },
    { key: 'recover', label: t('platform.providers.recover'), icon: 'refresh', confirm: false, disabled: !recoverable, title: recoverable ? undefined : t(disabled ? 'platform.providers.recoverDisabled' : 'platform.providers.nothingToClear') }
  ]
  items.push(
    { key: 'sep', label: '', divider: true },
    {
      key: 'delete',
      label: t('platform.providers.delete'),
      icon: 'trash',
      danger: true,
      confirm: {
        title: t('platform.providers.delete'),
        message: [n > 0 ? t('platform.providers.deleteMessage', { name: row.name, n }) : t('platform.providers.deleteMessageNoGroup', { name: row.name }), t('platform.providers.deleteAsk')].join('')
      }
    }
  )
  return items
}

const drawer = ref<ProviderKind | null>(null)
const editing = ref<ProviderItem | null>(null)
const testing = ref<ProviderItem | null>(null)

function openCreate(kind: OnboardKind): void {
  editing.value = null
  drawer.value = kind
}

function closeDrawer(): void {
  drawer.value = null
}

/**
 * A drawer saved (it may stay open, to test what was saved): the list shows what is true now. The row takes the
 * answer at once, so an edit opened again before the reload carries the new version.
 */
async function onSaved(item: ProviderItem): Promise<void> {
  patchRow(item)
  await list.reload()
}

async function onAction(key: string, row: ProviderItem): Promise<void> {
  try {
    if (key === 'edit') {
      editing.value = row
      drawer.value = row.provider.kind
    } else if (key === 'test') {
      testing.value = row
    } else if (key === 'recover') {
      patchRow(await recoverProvider(row.id))
      toast.success(t('platform.providers.recovered'))
    } else if (key === 'delete') {
      await deleteAccount(row.id)
      toast.success(t('platform.providers.deleted'))
      await list.reload()
    }
  } catch (e) {
    toast.error(errorMessage(e))
    await list.reload()
  }
}
</script>
