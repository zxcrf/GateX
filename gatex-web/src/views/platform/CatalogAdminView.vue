<template>
  <Page fill>
    <GxAlert v-if="gatewayError" type="warning" class="mb-4" role="alert" data-test="catalog-gateway-error">
      <p class="min-w-0 font-medium">{{ t('catalogAdmin.gateway.loadFailed') }}</p>
      <template #action><GxButton size="sm" data-test="catalog-gateway-retry" @click="loadGateway">{{ t('house.list.retry') }}</GxButton></template>
    </GxAlert>

    <GxAlert v-else-if="gatewayIssue" type="warning" class="mb-4" role="alert" data-test="catalog-drift">
      <div class="min-w-0">
        <p class="font-medium" data-test="drift-title">{{ gatewayIssue }}</p>
        <ul v-if="gateway?.drift.length" class="mt-1 space-y-0.5 text-caption">
          <li v-for="(d, i) in gateway.drift.slice(0, 5)" :key="i" class="truncate" :title="d.detail" data-test="drift-item">{{ t(`catalogAdmin.gateway.kind.${d.kind}`) }} {{ d.ref }} · {{ d.detail }}</li>
        </ul>
      </div>
      <template #action><GxButton size="sm" :loading="reconciling" data-test="catalog-reconcile" @click="onReconcile">{{ t('catalogAdmin.gateway.reconcile') }}</GxButton></template>
    </GxAlert>

    <GxAlert v-if="sharedProviderWarnings.length" type="warning" class="mb-4" role="alert" data-test="catalog-shared-provider-warning">
      {{
        t('catalogAdmin.qosDrawer.sharedProviderListAlert', {
          n: sharedProviderWarnings.length,
          names: sharedProviderWarnings.map((w) => w.account_name).join('、')
        })
      }}
    </GxAlert>

    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('catalogAdmin.filter.search')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.search" :placeholder="t('catalogAdmin.filter.searchPlaceholder')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('catalogAdmin.filter.platform')">
        <template #default="{ id }">
          <GxSelect :id="id" :model-value="list.filters.platform" :options="platformOptions" :searchable="false" @update:model-value="(v) => list.apply({ platform: v as PlatformFilter })" />
        </template>
      </QueryField>
      <QueryField :label="t('catalogAdmin.filter.status')">
        <template #default="{ id }">
          <GxSelect :id="id" :model-value="list.filters.status" :options="statusOptions" :searchable="false" @update:model-value="(v) => list.apply({ status: v as StatusFilter })" />
        </template>
      </QueryField>
      <QueryField :label="t('catalogAdmin.filter.kind')">
        <template #default="{ id }">
          <GxSelect :id="id" :model-value="list.filters.kind" :options="kindOptions" :searchable="false" data-test="catalog-kind-filter" @update:model-value="(v) => list.apply({ kind: v as KindFilter })" />
        </template>
      </QueryField>
      <template #extra>
        <GxButton data-test="catalog-alias-create" @click="openAlias(null)">{{ t('catalogAdmin.alias.create') }}</GxButton>
        <GxButton variant="primary" data-test="catalog-create" @click="openCreate">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('catalogAdmin.create') }}
        </GxButton>
      </template>
    </QueryFilter>

    <div class="flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted" data-test="catalog-summary-bar">
      <span class="tabular-nums">{{ t('catalogAdmin.summaryTotal', { total: list.total.value }) }}</span>
      <span v-if="gateway?.available && !gatewayIssue" class="inline-flex items-center gap-1.5 text-secondary">
        <span class="inline-block h-1.5 w-1.5 rounded-full bg-success-500"></span>
        <span>{{ t('catalogAdmin.gatewaySynced') }}</span>
      </span>
    </div>

    <Pane>
      <RowActionsProvider>
        <div class="flex min-h-0 max-h-full flex-col overflow-hidden rounded-lg border border-border bg-surface shadow-card" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="catalog-table">
        <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" :row-key="rowKey">
          <template #cell-model="{ row }">
            <span v-if="row.kind === 'alias'" class="flex max-w-[300px] items-center gap-1.5" data-test="row-alias">
              <span class="truncate font-mono font-semibold text-fg" :title="row.alias" data-test="row-code">{{ row.alias }}</span>
              <span class="shrink-0 text-fg-muted" aria-hidden="true">→</span>
              <span class="truncate font-mono text-fg-muted" :title="row.target.code" data-test="row-target">{{ row.target.code }}</span>
            </span>
            <template v-else>
              <span class="block max-w-[260px] truncate font-mono font-semibold text-fg" :title="row.code" data-test="row-code">{{ row.code }}</span>
              <span v-if="modelMetaLine(row)" class="mt-0.5 block max-w-[280px] truncate text-caption text-secondary">{{ modelMetaLine(row) }}</span>
            </template>
          </template>
          <template #cell-kind="{ row }">
            <GxTag :tone="row.kind === 'alias' ? 'brand' : 'neutral'" data-test="row-kind">{{ t(`catalogAdmin.kind.${row.kind}`) }}</GxTag>
          </template>
          <template #cell-platform="{ row }">
            <span class="whitespace-nowrap font-medium text-fg">{{ platformName(row.kind === 'alias' ? row.target.platform : row.platform) }}</span>
          </template>
          <template #cell-price="{ row }">
            <span v-if="row.kind === 'alias'" class="text-fg-muted" data-test="row-price">—</span>
            <span v-else class="whitespace-nowrap font-medium tabular-nums text-fg" data-test="row-price">
              <template v-if="priceOf(row).kind === 'token'">
                {{ t('catalogAdmin.price.token', { input: priceOf(row).input, output: priceOf(row).output }) }}
                <GxTag v-if="priceOf(row).peak" class="ml-1" :title="t('catalogAdmin.price.peakHint')" data-test="row-peak">{{ t('catalogAdmin.price.peak', { rate: priceOf(row).peak }) }}</GxTag>
              </template>
              <template v-else-if="priceOf(row).kind === 'request'">{{ t('catalogAdmin.price.request', { price: priceOf(row).request }) }}</template>
              <span v-else class="font-normal text-fg-muted">{{ t('catalogAdmin.price.none') }}</span>
            </span>
          </template>
          <template #cell-sources="{ row }">
            <span v-if="row.kind === 'alias'" class="text-fg-muted" data-test="row-sources">—</span>
            <span v-else-if="sourcesOf(row).length" class="inline-flex items-center gap-1.5 whitespace-nowrap tabular-nums" :title="sourcesTitle(row)" data-test="row-sources">
              <span :class="['inline-block h-2 w-2 rounded-full', sourcesDot(row)]"></span>
              {{ t('catalogAdmin.sourcesTitle', { healthy: healthyCount(row), total: sourcesOf(row).length }) }}
            </span>
            <span v-else class="text-fg-muted" data-test="row-sources">{{ t('catalogAdmin.noSources') }}</span>
            <span v-if="row.kind !== 'alias' && (fallbackSourceCount(row) > 0 || (row.fallback_models?.length ?? 0) > 0)" class="mt-0.5 block text-caption text-fg-muted" data-test="row-fallback-summary">
              {{ fallbackSummary(row) }}
            </span>
          </template>
          <template #cell-concurrencyQoS="{ row }">
            <span v-if="row.kind === 'alias'" class="text-fg-muted" data-test="row-concurrency-qos">—</span>
            <div v-else class="flex flex-wrap items-center gap-1.5" data-test="row-concurrency-qos">
              <GxTag v-if="row.passthrough" tone="neutral">{{ t('catalogAdmin.passthrough') }}</GxTag>
              <span v-else class="tabular-nums font-medium text-fg">{{ t('catalogAdmin.cmValue', { cm: effectiveCmOf(row) }) }}</span>
              <GxTag :tone="row.qos_mode === 'enforce' ? 'brand' : row.qos_mode === 'shadow' ? 'warning' : 'neutral'" data-test="row-qos-mode">
                {{ t(`catalogAdmin.qosMode.${row.qos_mode || 'inherit'}`) }}
              </GxTag>
              <GxTag v-if="modelQoSWarnings.get(row.id)?.shared" tone="danger" data-test="row-shared-warning">
                {{ t('qos.panorama.detail.sharedProviderOversubBadge') }}
              </GxTag>
              <GxTag v-if="modelQoSWarnings.get(row.id)?.isolation" tone="warning" data-test="row-isolation-warning">
                {{ t('catalogAdmin.qosDrawer.isolationBadge') }}
              </GxTag>
            </div>
          </template>
          <template #cell-status="{ row }">
            <template v-if="row.kind === 'alias'">
              <div class="flex items-center gap-1.5" data-test="row-status">
                <GxStatusBadge :status="aliasBadge(row.state)" :label="t(`catalogAdmin.alias.state.${row.state}`)" data-test="row-alias-state" />
                <GxTag v-if="row.target.access === 'granted'" data-test="row-access">{{ t('catalogAdmin.access.granted') }}</GxTag>
              </div>
              <span v-if="row.state !== 'active'" class="mt-0.5 block text-caption text-fg-muted" data-test="row-alias-reason">{{ t(`catalogAdmin.alias.reason.${row.state}`) }}</span>
            </template>
            <div v-else class="flex items-center gap-1.5" data-test="row-status">
              <GxStatusBadge :status="statusBadge(row.status)" :label="t(`catalogAdmin.status.${row.status}`)" />
              <GxStatusBadge v-if="row.pending_action && row.last_publish_error" status="error" :label="t(row.pending_action === 'delist' ? 'catalogAdmin.delistFailed' : 'catalogAdmin.publishFailed')" data-test="row-failed" />
              <GxStatusBadge v-else-if="row.pending_action" status="warning" :label="t('catalogAdmin.unreconciled')" data-test="row-unreconciled" />
              <GxStatusBadge v-else-if="row.pending_draft" status="brand" :label="t('catalogAdmin.pending')" data-test="row-pending" />
              <GxTag v-if="row.access === 'granted'" data-test="row-access">{{ t('catalogAdmin.access.granted') }}</GxTag>
            </div>
            <span v-if="row.kind !== 'alias' && row.last_publish_error" class="mt-0.5 block max-w-[280px] truncate text-caption text-danger-700" :title="row.last_publish_error" data-test="row-error">{{ row.last_publish_error }}</span>
          </template>
          <template #cell-updated="{ row }">
            <span class="whitespace-nowrap text-caption tabular-nums text-fg-muted">{{ formatDateTime(row.updated_at) }}</span>
          </template>
          <template #cell-actions="{ row }">
            <RowActions
              :inline="row.kind === 'alias' ? { key: 'retarget', label: t('catalogAdmin.alias.retarget'), icon: 'pencil' } : { key: 'edit', label: t('catalogAdmin.edit'), icon: 'pencil' }"
              :items="menuItems(row)"
              :handler="(k) => onAction(k, row)"
            />
          </template>
          <template #empty>
            <TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('catalogAdmin.empty')" @retry="list.reload" @reset="list.reset()" />
          </template>
        </GxDataTable>
        <GxPagination v-if="list.total.value > 0" class="shrink-0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
      </div>
      </RowActionsProvider>
    </Pane>

    <CatalogModelDrawer :show="drawerOpen" :editing-id="editingId" :published-models="publishedModelChoices" @close="drawerOpen = false" @saved="onSaved" />
    <CatalogQoSDrawer :show="qosDrawerOpen" :model="qosTarget" @close="qosDrawerOpen = false" @saved="onQoSSaved" />
    <CatalogAliasDialog :show="aliasOpen" :editing="aliasEditing" @close="aliasOpen = false" @saved="onAliasSaved" />
    <ModelDetailDrawer :show="exampleOpen" :model="exampleModel" :api-base-url="resolvedBaseUrl" @close="exampleOpen = false" />
  </Page>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import {
  deleteCatalogAlias,
  deleteCatalogModel,
  delistCatalogModel,
  getCatalogGateway,
  listCatalogModels,
  publishCatalogModel,
  reconcileCatalog,
  setCatalogAccess,
  type CatalogAccess,
  type CatalogAliasRow,
  type CatalogAliasState,
  type CatalogGateway,
  type CatalogListItem,
  type CatalogRow,
  type CatalogSource,
  type CatalogStatus
} from '@/api/catalog'
import type { CallableModel } from '@/api/modelPlaza'
import { getQoSMetrics, type QoSMetricsSnapshot, type QoSSharedProviderWarning } from '@/api/qos'
import { errorKey, errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxDataTable, GxInput, GxPagination, GxSelect, GxStatusBadge, GxTag, useToast, type Column } from '@/components/base'
import { formatDateTime, Page, Pane, QueryField, QueryFilter, RowActions, RowActionsProvider, TableEmpty, type RowMenuItem } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { enumField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useFeaturesStore } from '@/stores/features'
import ModelDetailDrawer from '../models/ModelDetailDrawer.vue'
import { formatContextWindow, resolveApiBaseUrl } from '../models/callExamples'
import CatalogAliasDialog from './catalog/CatalogAliasDialog.vue'
import CatalogModelDrawer from './catalog/CatalogModelDrawer.vue'
import CatalogQoSDrawer from './catalog/CatalogQoSDrawer.vue'
import { priceSummary } from './catalog/catalogForm'
import { PLATFORMS, platformName } from './providers/labels'

const { t, te } = useI18n()
const toast = useToast()
const router = useRouter()
const features = useFeaturesStore()
const resolvedBaseUrl = computed(() => resolveApiBaseUrl(features.apiBaseURL, typeof window !== 'undefined' ? window.location.origin : ''))

const STATUSES = ['draft', 'published', 'delisted'] as const
const KINDS = ['standard', 'alias'] as const
type PlatformFilter = (typeof PLATFORMS)[number] | ''
type StatusFilter = CatalogStatus | ''
type KindFilter = (typeof KINDS)[number] | ''

const list = useListPage({
  fields: {
    search: textField('', { maxLength: 100 }),
    platform: enumField(PLATFORMS),
    status: enumField(STATUSES),
    kind: enumField(KINDS)
  },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listCatalogModels({ page, page_size: pageSize, search: filters.search.trim(), platform: filters.platform, status: filters.status, kind: filters.kind }, signal)
    return { items: res.items, total: res.total }
  }
})

/** Models and aliases have their own ids. */
const rowKey = (row: CatalogRow): string => `${row.kind}-${row.id}`

const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'model', label: t('catalogAdmin.col.model') },
  { key: 'kind', label: t('catalogAdmin.col.kind') },
  { key: 'platform', label: t('catalogAdmin.col.platform') },
  { key: 'price', label: t('catalogAdmin.col.price') },
  { key: 'sources', label: t('catalogAdmin.col.sources') },
  { key: 'concurrencyQoS', label: t('catalogAdmin.col.concurrencyQoS') },
  { key: 'status', label: t('catalogAdmin.col.status') },
  { key: 'updated', label: t('catalogAdmin.col.updated') },
  { key: 'actions', label: t('catalogAdmin.col.actions'), width: 80 }
])

function effectiveCmOf(row: CatalogListItem): number {
  const primaryUnlimited = (row.version?.sources ?? []).some(
    (s) => s.enabled && (s.source_role || 'primary') === 'primary' && s.health === 'healthy' && (s.concurrency ?? 0) <= 0
  )
  const capped = row.capped_cm ?? 0
  const primary = row.primary_cm ?? 0
  if (capped > 0) {
    if (primaryUnlimited) return capped
    return primary <= 0 ? 0 : Math.min(capped, primary)
  }
  return primary
}

const all = computed(() => ({ value: '', label: t('keys.filter.all') }))
const platformOptions = computed(() => [all.value, ...PLATFORMS.map((p) => ({ value: p, label: platformName(p) }))])
const statusOptions = computed(() => [all.value, ...STATUSES.map((s) => ({ value: s, label: t(`catalogAdmin.status.${s}`) }))])
const kindOptions = computed(() => [all.value, ...KINDS.map((k) => ({ value: k, label: t(`catalogAdmin.kind.${k}`) }))])

function aliasBadge(s: CatalogAliasState): string {
  // 待对账 waits for an action (warning); 未生效 (its model not served, a draft or delisted) is neutral.
  return s === 'active' ? 'success' : s === 'pending' ? 'warning' : 'neutral'
}

const priceOf = (row: CatalogListItem) => priceSummary(row.version)
const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt)
function modelMetaLine(row: CatalogListItem): string {
  const v = row.version
  if (!v) return ''
  const parts: string[] = []
  if (v.display_name && v.display_name !== row.code) parts.push(v.display_name)
  if (v.vendor) parts.push(v.vendor)
  if (v.model_type) parts.push(modelTypeLabel(v.model_type))
  const ctx = v.context_window ? formatContextWindow(v.context_window) : ''
  if (ctx) parts.push(ctx)
  return parts.join(' · ')
}
const sourcesOf = (row: CatalogListItem): CatalogSource[] => row.version?.sources ?? []
const healthyCount = (row: CatalogListItem): number => sourcesOf(row).filter((s) => s.enabled && s.health === 'healthy').length
const fallbackSourceCount = (row: CatalogListItem): number => sourcesOf(row).filter((s) => s.source_role === 'fallback').length

function fallbackSummary(row: CatalogListItem): string {
  const parts: string[] = []
  const fbSrc = fallbackSourceCount(row)
  if (fbSrc > 0) parts.push(t('catalogAdmin.fallbackCount', { n: fbSrc }))
  const fbModels = row.fallback_models?.length ?? 0
  if (fbModels > 0) parts.push(t('catalogAdmin.fallbackModelCount', { n: fbModels }))
  return parts.join(' · ')
}

const publishedModelChoices = computed(() =>
  list.items.value
    .filter((x): x is CatalogListItem => x.kind !== 'alias' && x.status === 'published')
    .map((x) => ({
      id: x.id,
      code: x.code,
      display_name: x.version?.display_name,
      platform: x.platform
    }))
)

function sourcesDot(row: CatalogListItem): string {
  const n = healthyCount(row)
  if (n === 0) return 'bg-danger-500'
  return n === sourcesOf(row).length ? 'bg-success-500' : 'bg-warning-500'
}

/** One line per source: account, upstream model, health. */
function sourcesTitle(row: CatalogListItem): string {
  return sourcesOf(row)
    .map((s) => `${s.account_name || `#${s.account_id}`} · ${s.upstream_model} · ${t(`catalogAdmin.health.${s.health}`)}${s.enabled ? '' : ` · ${t('catalogAdmin.sourceOff')}`}`)
    .join('\n')
}

function statusBadge(s: CatalogStatus): string {
  return s === 'published' ? 'success' : s === 'delisted' ? 'inactive' : 'neutral'
}

/** Which publish action a row offers: none when its published version is current. */
function publishKind(row: CatalogListItem): 'first' | 'update' | 'again' | 'retry' | null {
  if (row.pending_action === 'publish') return 'retry'
  if (row.status === 'draft') return 'first'
  if (row.status === 'delisted') return 'again'
  return row.pending_draft ? 'update' : null
}

/** Access is the model's, applied at once (not a draft change): its own action, confirmed. Publication needs the gateway. */
function menuItems(row: CatalogRow): RowMenuItem[] {
  if (row.kind === 'alias') {
    return [{ key: 'alias-delete', label: t('catalogAdmin.alias.delete'), icon: 'trash', danger: true, confirm: { title: t('catalogAdmin.alias.delete'), message: t('catalogAdmin.alias.deleteMessage', { alias: row.alias }) } }]
  }
  const next: CatalogAccess = row.access === 'granted' ? 'all' : 'granted'
  const items: RowMenuItem[] = []
  const pk = publishKind(row)
  if (gateway.value?.available && pk) {
    items.push({ key: 'publish', label: t(`catalogAdmin.publish.${pk}`), icon: 'rocket', confirm: { title: t(`catalogAdmin.publish.${pk}`), message: t(`catalogAdmin.publishMessage.${pk}`, { code: row.code }) } })
  }
  // Back to 仅授权成员: the grants kept from before come back into force.
  const accessMessage =
    next === 'granted' && row.grant_count > 0
      ? t('catalogAdmin.accessMessage.grantedRestore', { code: row.code, n: row.grant_count })
      : t(`catalogAdmin.accessMessage.${next}`, { code: row.code })
  items.push({ key: `access-${next}`, label: t(`catalogAdmin.setAccess.${next}`), icon: next === 'granted' ? 'lock' : 'unlock', confirm: { title: t(`catalogAdmin.setAccess.${next}`), message: accessMessage } })
  // Who holds a 仅授权成员 model is managed on 模型授权 (团队), opened on this model.
  if (row.access === 'granted') items.push({ key: 'grants', label: t('catalogAdmin.grantMembers'), icon: 'shieldCheck' })
  items.push({ key: 'qos', label: t('catalogAdmin.qosConfig'), icon: 'cluster' })
  if (row.status === 'published') items.push({ key: 'example', label: t('catalogAdmin.callExample'), icon: 'api' })
  if (gateway.value?.available && row.status === 'published') {
    items.push({ key: 'delist', label: t('catalogAdmin.delist'), icon: 'stop', danger: true, confirm: { title: t('catalogAdmin.delist'), message: t('catalogAdmin.delistMessage', { code: row.code }) } })
  }
  if (gateway.value?.available && (row.status === 'draft' || row.status === 'delisted') && row.pending_action === 'publish') {
    items.push({ key: 'cancel', label: t('catalogAdmin.cancelPublish'), icon: 'closeCircle', confirm: { title: t('catalogAdmin.cancelPublish'), message: t('catalogAdmin.cancelPublishMessage', { code: row.code }) } })
  }
  if (deletable(row)) {
    items.push({ key: 'delete', label: t('catalogAdmin.delete'), icon: 'trash', danger: true, confirm: { title: t('catalogAdmin.delete'), message: deleteMessage(row) } })
  }
  return items
}

/** catalog.Deletable: a never-published draft or a delisted model, with no publication or delist left to apply. */
function deletable(row: CatalogListItem): boolean {
  if (row.pending_action) return false
  return (row.status === 'draft' && !row.code_locked) || row.status === 'delisted'
}

/** What goes with the model (the server deletes it in the same transaction): its 映射, and for a delisted one its versions and kept grants. */
function deleteMessage(row: CatalogListItem): string {
  if (row.status === 'delisted') {
    const what = [t('catalogAdmin.deleteParts.versions')]
    if (row.aliases.length > 0) what.push(t('catalogAdmin.deleteParts.aliases', { n: row.aliases.length }))
    if (row.grant_count > 0) what.push(t('catalogAdmin.deleteParts.grants', { n: row.grant_count }))
    return t('catalogAdmin.deleteDelistedMessage', { code: row.code, what: what.join('、') })
  }
  return row.aliases.length > 0
    ? t('catalogAdmin.deleteWithAliasesMessage', { code: row.code, n: row.aliases.length })
    : t('catalogAdmin.deleteMessage', { code: row.code })
}

/* ---------------- the public gateway ---------------- */

const gateway = ref<CatalogGateway | null>(null)
const qosMetrics = ref<QoSMetricsSnapshot | null>(null)
const reconciling = ref(false)

const sharedProviderWarnings = computed<QoSSharedProviderWarning[]>(() => qosMetrics.value?.shared_provider_warnings ?? [])
const modelQoSWarnings = computed(() => {
  const map = new Map<number, { shared: boolean; isolation: boolean }>()
  for (const m of qosMetrics.value?.models ?? []) {
    const shared = (m.shared_provider_warnings?.length ?? 0) > 0
    const isolation = (m.isolation_warnings?.length ?? 0) > 0
    if (shared || isolation) map.set(m.model_id, { shared, isolation })
  }
  return map
})

const gatewayIssue = computed(() => {
  const g = gateway.value
  if (!g?.available) return ''
  if (g.drift.length) return t('catalogAdmin.gateway.drift', { n: g.drift.length })
  if (g.last_error) return t('catalogAdmin.gateway.lastError', { error: g.last_error })
  return ''
})

/** Publication actions depend on the gateway: a failed read says so (with a retry) instead of hiding them silently. */
const gatewayError = ref(false)

async function loadGateway(): Promise<void> {
  try {
    gateway.value = await getCatalogGateway()
    gatewayError.value = false
  } catch {
    gatewayError.value = true
  }
}

async function loadQoSWarnings(): Promise<void> {
  try {
    qosMetrics.value = await getQoSMetrics()
  } catch {
    // Best-effort warning fetch; never blocks catalog management.
  }
}

onMounted(() => {
  void loadGateway()
  void loadQoSWarnings()
})

async function refresh(): Promise<void> {
  await Promise.all([list.reload(), loadGateway(), loadQoSWarnings()])
}

async function onReconcile(): Promise<void> {
  reconciling.value = true
  try {
    await reconcileCatalog()
    toast.success(t('catalogAdmin.toast.reconciled'))
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    reconciling.value = false
    await refresh()
  }
}

const drawerOpen = ref(false)
const editingId = ref<number | null>(null)

function openCreate(): void {
  editingId.value = null
  drawerOpen.value = true
}

async function onSaved(): Promise<void> {
  drawerOpen.value = false
  await list.reload()
}

const qosDrawerOpen = ref(false)
const qosTarget = ref<CatalogListItem | null>(null)
const exampleOpen = ref(false)
const exampleModel = ref<CallableModel | null>(null)

function openExample(row: CatalogListItem): void {
  void features.ensure().catch(() => undefined)
  exampleModel.value = {
    id: row.id,
    code: row.code,
    platform: row.platform,
    access: row.access,
    display_name: row.version?.display_name || row.code,
    vendor: row.version?.vendor ?? '',
    model_type: row.version?.model_type ?? 'chat',
    context_window: row.version?.context_window ?? 0,
    description: row.version?.description ?? '',
    billing_mode: row.version?.billing_mode ?? 'token',
    prices: row.version?.prices ?? {},
    aliases: row.aliases ?? [],
    available: healthyCount(row) > 0,
    rate_multiplier: 1
  }
  exampleOpen.value = true
}

function onQoSSaved(): void {
  qosDrawerOpen.value = false
  void refresh()
}

/* ---------------- 映射 ---------------- */

const aliasOpen = ref(false)
const aliasEditing = ref<CatalogAliasRow | null>(null)

function openAlias(editing: CatalogAliasRow | null): void {
  aliasEditing.value = editing
  aliasOpen.value = true
}

async function onAliasSaved(res: { count: number; pending: boolean }): Promise<void> {
  const editing = aliasEditing.value
  aliasOpen.value = false
  if (res.pending) toast.warning(t('catalogAdmin.alias.toast.pending'))
  else toast.success(editing ? t('catalogAdmin.alias.toast.saved') : t('catalogAdmin.alias.toast.created', { n: res.count }))
  await refresh()
}

async function onAliasAction(key: string, row: CatalogAliasRow): Promise<void> {
  if (key === 'retarget') {
    openAlias(row)
    return
  }
  try {
    await deleteCatalogAlias(row.id, row.row_version)
    toast.success(t('catalogAdmin.alias.toast.deleted'))
  } catch (e) {
    if (errorKey(e) === 'GATEX_MODEL_PUBLISH_FAILED') toast.warning(t('catalogAdmin.alias.toast.pending'))
    else toast.error(errorMessage(e))
  }
  await refresh()
}

async function onAction(key: string, row: CatalogRow): Promise<void> {
  if (row.kind === 'alias') return onAliasAction(key, row)
  try {
    if (key === 'edit') {
      editingId.value = row.id
      drawerOpen.value = true
    } else if (key === 'qos') {
      qosTarget.value = row
      qosDrawerOpen.value = true
    } else if (key === 'example') {
      openExample(row)
    } else if (key === 'grants') {
      await router.push({ path: '/team/model-grants', query: { model: String(row.id) } })
    } else if (key === 'publish') {
      await publishCatalogModel(row.id, row.row_version)
      toast.success(t('catalogAdmin.toast.published'))
      await refresh()
    } else if (key === 'delist' || key === 'cancel') {
      await delistCatalogModel(row.id, row.row_version)
      toast.success(t(key === 'cancel' ? 'catalogAdmin.toast.cancelled' : 'catalogAdmin.toast.delisted'))
      await refresh()
    } else if (key === 'access-all' || key === 'access-granted') {
      const want: CatalogAccess = key === 'access-all' ? 'all' : 'granted'
      try {
        await setCatalogAccess(row.id, row.row_version, want)
        toast.success(t('catalogAdmin.toast.access'))
      } catch (e) {
        // The access is in force once committed; only the group's fallback allowlist waits for a reconciliation.
        const applied = (e as { data?: { model?: { access?: string } } }).data?.model?.access === want
        if (errorKey(e) !== 'GATEX_MODEL_PUBLISH_FAILED' || !applied) throw e
        toast.warning(t('catalogAdmin.toast.accessPending'))
      }
      await refresh()
    } else if (key === 'delete') {
      await deleteCatalogModel(row.id, row.row_version)
      toast.success(t('catalogAdmin.toast.deleted'))
      await list.reload()
    }
  } catch (e) {
    // A failed reconciliation keeps the change: the row shows the error, the banner offers 重新对账.
    toast.error(errorKey(e) === 'GATEX_MODEL_CHANGED' ? t('catalogAdmin.toast.stale') : errorMessage(e))
    await refresh()
  }
}
</script>
