<template>
  <GxDrawer :show="show" :title="t('ops.errors.title')" size="xl" @close="emit('close')">
    <div class="space-y-3" data-test="ops-errors-drawer">
      <Segmented :model-value="kind" :options="kindOptions" :label="t('ops.errors.title')" data-test="ops-errors-kind" @update:model-value="(k) => emit('update:kind', k)" />

      <!-- AIStack QueryFilter (as every list page): the fields in one row, 阶段 / 归属 under 更多, then 重置 / 搜索.
           The owner a reason opens the list at is a preset: counted on the filter button, the panel stays closed. -->
      <QueryFilter :auto-open="false" data-test="ops-errors-filters" @search="reload(1)" @reset="reset">
        <QueryField v-slot="{ id }" :label="t('ops.errors.search')" :active="search.trim() !== ''">
          <GxSearchInput :id="id" v-model="search" :placeholder="t('ops.errors.search')" data-test="ops-errors-search" @search="reload(1)" />
        </QueryField>
        <QueryField :label="t('usage.col.status')" :active="status !== ''">
          <GxSelect :model-value="status" :options="statusOptions" :aria-label="t('usage.col.status')" :searchable="false" data-test="ops-errors-status" @update:model-value="(v) => ((status = String(v ?? '')), reload(1))" />
        </QueryField>
        <QueryField :label="t('ops.errors.view')" :active="view !== 'errors'">
          <GxSelect :model-value="view" :options="viewOptions" :aria-label="t('ops.errors.view')" :searchable="false" data-test="ops-errors-view" @update:model-value="(v) => ((view = v as OpsErrorView), reload(1))" />
        </QueryField>
        <!-- Only the request-error list reads these: the upstream list is fixed to the provider's upstream failures. -->
        <template v-if="kind === 'request'" #more>
          <QueryField :label="t('ops.errors.phase')" :active="phase !== ''">
            <GxSelect :model-value="phase" :options="phaseOptions" :aria-label="t('ops.errors.phase')" :searchable="false" data-test="ops-errors-phase" @update:model-value="(v) => ((phase = String(v ?? '')), reload(1))" />
          </QueryField>
          <QueryField :label="t('ops.errors.owner')" :active="owner !== ''">
            <GxSelect :model-value="owner" :options="ownerOptions" :aria-label="t('ops.errors.owner')" :searchable="false" data-test="ops-errors-owner" @update:model-value="(v) => ((owner = String(v ?? '')), reload(1))" />
          </QueryField>
        </template>
      </QueryFilter>

      <!-- Opened from a category of the distribution: the codes behind it, and a way to drop them. -->
      <p v-if="codes && codes.length" class="flex items-center gap-2 text-body text-fg-muted" data-test="ops-errors-codes">
        {{ t('ops.errors.codes', { codes: codes.join(', ') }) }}
        <GxButton size="sm" variant="link" data-test="ops-errors-codes-clear" @click="clearCodes">{{ t('ops.errors.clearCodes') }}</GxButton>
      </p>

      <GxAlert v-if="people.failed.value" type="warning" data-test="ops-who-failed">{{ t('usage.resolveFailed') }}</GxAlert>

      <!-- A page change keeps the rows on screen, dimmed, until the next page is there. -->
      <div :class="loading && items.length > 0 && 'opacity-60'" :aria-busy="loading" data-test="ops-errors-table">
      <GxDataTable :columns="columns" :data="items" :loading="loading && items.length === 0" row-key="id" server-side-sort default-sort-key="created_at" default-sort-order="desc" @sort="onSort">
        <template #cell-created_at="{ row }"><span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span></template>
        <!-- A call that failed but was recovered by a retry (status under 400) is not painted as a failure. -->
        <template #cell-status_code="{ row }"><GxTag :tone="row.status_code >= 500 ? 'danger' : row.status_code >= 400 ? 'warning' : 'neutral'">{{ row.status_code }}</GxTag></template>
        <template #cell-model="{ row }">{{ row.model || '-' }}</template>
        <template #cell-who="{ row }">
          <template v-if="kind === 'request'">
            <PersonCell :id="row.user_id" :email="row.user_email" :people="people.people.value" />
            <p class="truncate text-caption text-fg-muted">{{ row.account_name || row.group_name || '' }}</p>
          </template>
          <template v-else>
            <p class="truncate text-fg">{{ row.account_name || (row.account_id ? `#${row.account_id}` : '-') }}</p>
            <p class="truncate text-caption text-fg-muted">{{ row.group_name || '' }}</p>
          </template>
        </template>
        <template #cell-type="{ row }">
          <p class="truncate text-fg">{{ phaseText(row.phase) }}</p>
          <p class="truncate font-mono text-caption text-fg-muted">{{ row.type }}</p>
        </template>
        <template #cell-message="{ row }"><span class="block max-w-[260px] truncate text-fg-muted" :title="row.message">{{ row.message }}</span></template>
        <template #cell-actions="{ row }">
          <RowDetailButton data-test="ops-error-open" @click="emit('openDetail', row.id)" />
        </template>
        <template #empty><TableEmpty :error="error" :filtered="filtered" :title="t('ops.noErrors')" @retry="reload(page)" @reset="reset" /></template>
      </GxDataTable>
      </div>
      <GxPagination v-if="total > 0" :total="total" :page="page" :page-size="pageSize" @update:page="(p) => reload(p)" @update:page-size="(s) => ((pageSize = s), reload(1))" />
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import { listOpsErrors, type OpsErrorKind, type OpsErrorView, type OpsRequestError } from '@/api/ops'
import { GxAlert, GxButton, GxDataTable, GxDrawer, GxPagination, GxSearchInput, GxSelect, GxTag, type Column } from '@/components/base'
import { formatDateTime, QueryField, QueryFilter, RowDetailButton, Segmented, TableEmpty } from '@/components/house'
import { num } from './loaded'
import { queryOf, type OpsFilters } from './opsFilters'
import PersonCell from './PersonCell.vue'
import { useOpsPeople } from './people'

/**
 * 错误明细: the failed requests the client saw (请求错误) or the upstream calls that failed (上游错误), in the
 * window and for the platform and group of the page. Search, status code, phase, owner, view (the ones that
 * count against the SLA, the ones left out, or all), sort and paging are the server's. A row opens the detail.
 */
const props = defineProps<{
  show: boolean
  kind: OpsErrorKind
  filters: OpsFilters
  /** The status codes the list opened at (a reason of the error distribution); null = none. */
  openCodes: number[] | null
  /** The view the list opens at (a reason whose errors do not count against the SLA: 不计入 SLA); 计入 SLA by default. */
  openView?: OpsErrorView
  /** The owner the list opens at (a reason whose errors are all on one); every owner by default. */
  openOwner?: string
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'update:kind', k: OpsErrorKind): void; (e: 'openDetail', id: number): void; (e: 'refused'): void }>()
const { t } = useI18n()
const people = useOpsPeople()

const USUAL_CODES = [400, 401, 403, 404, 409, 422, 429, 500, 502, 503, 504, 529]
const PHASES = ['request', 'auth', 'account_auth', 'routing', 'upstream', 'network', 'internal']
const OWNERS = ['provider', 'client', 'platform']

const search = ref('')
const status = ref('')
const phase = ref('')
const owner = ref('')
const view = ref<OpsErrorView>('errors')
const codes = ref<number[] | null>(null)
const sort = ref<{ by: string; order: 'asc' | 'desc' }>({ by: 'created_at', order: 'desc' })
const page = ref(1)
const pageSize = ref(20)
const items = ref<OpsRequestError[]>([])
const total = ref(0)
const loading = ref(false)
const error = ref('')

const kindOptions = computed(() => [
  { value: 'request' as const, label: t('ops.errors.request') },
  { value: 'upstream' as const, label: t('ops.errors.upstream') }
])
const statusOptions = computed(() => [{ value: '', label: t('ops.errors.allStatus') }, ...USUAL_CODES.map((c) => ({ value: String(c), label: String(c) }))])
const phaseOptions = computed(() => [{ value: '', label: t('ops.errors.allPhases') }, ...PHASES.map((p) => ({ value: p, label: t(`ops.errors.phases.${p}`) }))])
const ownerOptions = computed(() => [{ value: '', label: t('ops.errors.allOwners') }, ...OWNERS.map((o) => ({ value: o, label: t(`ops.errors.owners.${o}`) }))])
const viewOptions = computed(() => [
  { value: 'errors', label: t('ops.errors.viewErrors') },
  { value: 'excluded', label: t('ops.errors.viewExcluded') },
  { value: 'all', label: t('ops.errors.viewAll') }
])
const phaseText = (p: string): string => (PHASES.includes(p) ? t(`ops.errors.phases.${p}`) : p || '-')

const columns = computed<Column[]>(() => [
  { key: 'created_at', label: t('usage.col.time'), sortable: true },
  { key: 'status_code', label: t('usage.col.status'), sortable: true },
  { key: 'model', label: t('usage.col.model'), sortable: true },
  { key: 'who', label: props.kind === 'request' ? t('usage.col.user') : t('usage.col.account') },
  { key: 'type', label: t('ops.errors.phase') },
  { key: 'message', label: t('usage.col.message') },
  { key: 'actions', label: t('usage.col.actions'), width: 80 }
])

/** Anything but the default view and sort narrows the list. */
const filtered = computed(() => !!search.value.trim() || !!status.value || (props.kind === 'request' && (!!phase.value || !!owner.value)) || view.value !== 'errors' || !!codes.value?.length)

let controller: AbortController | null = null
async function reload(next = page.value): Promise<void> {
  if (!props.show) return
  page.value = next
  controller?.abort()
  const mine = (controller = new AbortController())
  loading.value = true
  error.value = ''
  try {
    const res = await listOpsErrors(
      props.kind,
      {
        ...queryOf(props.filters),
        q: search.value.trim() || undefined,
        status_codes: codes.value?.length ? codes.value.join(',') : status.value || undefined,
        // Read by the request-error list only (the upstream list has its own fixed phase and owner).
        phase: props.kind === 'request' ? phase.value || undefined : undefined,
        error_owner: props.kind === 'request' ? owner.value || undefined : undefined,
        view: view.value,
        sort_by: sort.value.by,
        sort_order: sort.value.order,
        page: page.value,
        page_size: pageSize.value
      },
      mine.signal
    )
    if (mine.signal.aborted) return
    items.value = res.items
    total.value = num(res.total)
    if (props.kind === 'request') void people.resolve(res.items.map((r) => r.user_id), mine.signal)
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    // The page's own switch is off after all: the page goes to its off state.
    if (errorKey(e) === 'OPS_DISABLED') emit('refused')
    items.value = []
    total.value = 0
    error.value = errorMessage(e)
  }
  if (!mine.signal.aborted) loading.value = false
}

function onSort(by: string, order: 'asc' | 'desc'): void {
  sort.value = { by, order }
  void reload(1)
}

/** Back to what the list opens at: the SLA view, every owner (or the ones it was opened at), no search, no phase. */
function reset(): void {
  search.value = ''
  status.value = ''
  phase.value = ''
  owner.value = props.kind === 'request' ? (props.openOwner ?? '') : ''
  view.value = props.openView ?? 'errors'
  codes.value = props.openCodes?.length ? [...props.openCodes] : null
  sort.value = { by: 'created_at', order: 'desc' }
  void reload(1)
}
function clearCodes(): void {
  codes.value = null
  void reload(1)
}

// Opening starts from the defaults (and the codes it was opened at), and so does the other kind of list: one
// read for the one change; the window, the platform and the group change the list under it (below).
watch(
  () => [props.show, props.openCodes, props.kind, props.openView, props.openOwner] as const,
  ([open]) => {
    if (!open) return
    items.value = []
    reset()
  },
  // A link can open the list before the page is up.
  { immediate: true }
)
watch(
  () => props.filters,
  () => void reload(1),
  { deep: true }
)
onBeforeUnmount(() => controller?.abort())
</script>
