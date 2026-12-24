<template>
  <div class="flex flex-col gap-4">
    <FitFilterBar :fields="fields" data-test="errors-filter" @search="list.search" @reset="list.reset()">
      <template #field-time>
        <InstantRangePicker :model-value="draft.time" @update:model-value="(v) => (draft.time = v)" />
      </template>
      <template #field-q>
        <GxInput v-model="draft.q" :placeholder="t('usageAll.filter.keyword')" :aria-label="t('usageAll.filter.keyword')" autocomplete="off" data-test="errors-q" />
      </template>
      <template #field-user>
        <GxSelect
          :model-value="draft.user"
          :options="withPicked(users, draft.user, 'userId')"
          :placeholder="t('usageAll.filter.userAll')"
          :search-placeholder="t('usageAll.filter.userSearch')"
          :empty-text="t('usageAll.filter.userSearch')"
          :aria-label="t('usageAll.filter.user')"
          :loading="users.loading"
          remote
          clearable
          data-test="errors-user"
          @search="searchUsers"
          @update:model-value="(v) => Object.assign(draft, { user: num(v), key: null })"
        />
      </template>
      <template #field-key>
        <GxSelect
          :model-value="draft.key"
          :options="withPicked(keys, draft.key, 'keyId')"
          :placeholder="t('usageAll.filter.keyAll')"
          :aria-label="t('usageAll.filter.key')"
          :loading="keys.loading"
          remote
          clearable
          data-test="errors-key"
          @search="(q: string) => searchKeys(draft.user, q)"
          @update:model-value="(v) => (draft.key = num(v))"
        />
      </template>
      <template #field-status>
        <GxSelect :model-value="draft.status" :options="statusOptions" :placeholder="t('usageAll.filter.clientStatus')" :aria-label="t('usageAll.filter.clientStatus')" :searchable="false" clearable data-test="errors-status" @update:model-value="(v) => (draft.status = typeof v === 'number' ? v : null)" />
      </template>
      <template #field-phase>
        <GxSelect :model-value="draft.phase || null" :options="phaseOptions" :placeholder="t('usageAll.filter.phase')" :aria-label="t('usageAll.filter.phase')" :searchable="false" clearable data-test="errors-phase" @update:model-value="(v) => (draft.phase = choice<F['phase']>(v))" />
      </template>
      <template #field-owner>
        <GxSelect :model-value="draft.owner || null" :options="ownerOptions" :placeholder="t('usageAll.filter.owner')" :aria-label="t('usageAll.filter.owner')" :searchable="false" clearable data-test="errors-owner" @update:model-value="(v) => (draft.owner = choice<F['owner']>(v))" />
      </template>
      <template #field-group>
        <GxSelect :model-value="draft.group" :options="groupOptions" :placeholder="t('usageAll.filter.group')" :aria-label="t('usageAll.filter.group')" searchable="auto" clearable data-test="errors-group" @update:model-value="(v) => (draft.group = typeof v === 'number' ? v : null)" />
      </template>
      <template #field-view>
        <GxSelect :model-value="draft.view || 'errors'" :options="viewOptions" :aria-label="t('usageAll.filter.view')" :searchable="false" data-test="errors-view" @update:model-value="(v) => (draft.view = v === 'excluded' || v === 'all' ? v : '')" />
      </template>
    </FitFilterBar>

    <!-- 运维监控 is off: the list cannot exist, so the page says so instead of showing an empty or failed table. -->
    <div v-if="disabled" class="rounded-lg border border-border bg-surface px-4 py-10 text-center" role="status" data-test="errors-disabled">
      <p class="text-body font-medium text-fg">{{ t('usageAll.errors.disabled') }}</p>
      <p class="mt-1 text-body text-fg-muted">{{ t('usageAll.errors.disabledHint') }}</p>
    </div>
    <template v-else>
      <GxAlert v-if="people.failed.value" type="warning" data-test="ops-who-failed">{{ t('usage.resolveFailed') }}</GxAlert>

      <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-test="errors-table">
        <GxDataTable
          :columns="columns"
          :data="list.items.value"
          :loading="initialLoading"
          row-key="id"
          server-side-sort
          :default-sort-key="list.sort.value.by"
          :default-sort-order="list.sort.value.order"
          @sort="(by: string, order: 'asc' | 'desc') => list.setSort(by, order)"
        >
          <template #cell-created_at="{ row }"><span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span></template>
          <!-- What the client got (the list sorts and filters on it), and beside it what the upstream answered, when it did. -->
          <template #cell-status_code="{ row }"><GxTag :tone="statusTone(row.status_code)" data-test="error-client-status">{{ row.status_code }}</GxTag></template>
          <template #cell-upstream_status_code="{ row }">
            <GxTag v-if="row.upstream_status_code" :tone="statusTone(row.upstream_status_code)" data-test="error-upstream-status">{{ row.upstream_status_code }}</GxTag>
            <span v-else class="text-fg-muted">-</span>
          </template>
          <template #cell-who="{ row }"><PersonCell :id="row.user_id" :email="row.user_email" :people="people.people.value" /></template>
          <template #cell-model="{ row }">{{ row.model || '-' }}</template>
          <template #cell-account="{ row }"><span class="block truncate" :title="row.account_name">{{ row.account_name || '-' }}</span></template>
          <template #cell-group="{ row }"><span class="block truncate" :title="row.group_name">{{ row.group_name || '-' }}</span></template>
          <!-- The error type is the detail of the phase: on hover, not a second line. -->
          <template #cell-phase="{ row }"><span class="block truncate" :title="row.type ? `${t('usageAll.errors.type')}：${row.type}` : undefined" data-test="error-phase">{{ phaseText(row.phase) }}</span></template>
          <template #cell-message="{ row }"><span class="block max-w-[320px] truncate text-fg-muted" :title="row.message">{{ row.message }}</span></template>
          <template #cell-actions="{ row }">
            <div class="inline-flex items-center gap-0.5">
              <RowDetailButton data-test="error-detail" @click="openId = row.id" />
              <GxButton
                v-if="traceRequestIdOf(row)"
                variant="text"
                size="sm"
                :aria-label="t('callTrace.entry.label')"
                :title="t('callTrace.entry.label')"
                data-test="error-trace"
                @click="openTrace(row)"
              >
                <template #icon><GxIcon name="branch" /></template>
              </GxButton>
            </div>
          </template>
          <template #empty><TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('usageAll.errors.empty')" @retry="list.reload" @reset="list.reset()" /></template>
        </GxDataTable>
        <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
      </div>
    </template>

    <OpsErrorDetailDrawer :show="openId !== null" kind="request" :id="openId" @close="openId = null" @refused="onRefused" />

    <CallTraceDrawer
      :show="traceDrawer.open"
      :request-id="traceDrawer.requestId"
      scope="platform"
      :meta="traceDrawer.meta"
      @close="traceDrawer.open = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CallTraceRowMeta } from '@/api/callTrace'
import { errorKey } from '@/api/errors'
import { listOpsErrors, type OpsRequestError } from '@/api/ops'
import { listAllGroups } from '@/api/team'
import { GxAlert, GxButton, GxDataTable, GxInput, GxPagination, GxSelect, GxTag, type Column } from '@/components/base'
import { formatDateTime, RowDetailButton, TableEmpty } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { resolvedName } from '@/composables/nativeUsers'
import { ensurePlanNames } from '@/composables/planNames'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useListPage } from '@/composables/useListPage'
import { CLOCK_RESYNC_THRESHOLD_MS, hasServerClock, serverNow } from '@/utils/serverClock'
import OpsErrorDetailDrawer from '@/views/platform/ops/OpsErrorDetailDrawer.vue'
import PersonCell from '@/views/platform/ops/PersonCell.vue'
import { useOpsPeople } from '@/views/platform/ops/people'
import CallTraceDrawer from './CallTraceDrawer.vue'
import FitFilterBar from './FitFilterBar.vue'
import type { FitField } from './fitFilter'
import InstantRangePicker from './InstantRangePicker.vue'
import { usePlatformLookups } from './platformLookup'
import { OPS_OWNERS, OPS_PHASES, platformErrorFields, type PlatformErrorFilterValues } from './usageFilters'
import { groupFilterOptions } from './usageLabels'
import { checkedWindow } from './usageSource'

/**
 * 错误请求 of the whole platform: the failed requests of the ops error log (GET /admin/ops/request-errors, the list
 * the ops page reads), with the call list's filter bar and window (the last 24 hours by default). One user (found by
 * the person's e-mail or name) and one API key narrow it like the call list's. The filters, the page and the sort
 * are in the URL like the call list's. The person behind each upstream user is resolved per page;
 * a row opens the ops error detail.
 */
const { t } = useI18n()
const people = useOpsPeople()

type F = PlatformErrorFilterValues
const USUAL_CODES = [400, 401, 403, 404, 409, 413, 422, 429, 500, 502, 503, 504, 529]
const choice = <T extends string>(v: unknown): T => (v === null || v === undefined ? '' : String(v)) as T
const num = (v: unknown): number | null => (typeof v === 'number' ? v : null)
const statusTone = (code: number | null | undefined): 'danger' | 'warning' | 'neutral' => ((code ?? 0) >= 500 ? 'danger' : (code ?? 0) >= 400 ? 'warning' : 'neutral')

/** The ops log is off (OPS_DISABLED), from the list or from the detail. */
const disabled = ref(false)
const openId = ref<number | null>(null)
const traceDrawer = reactive<{ open: boolean; requestId: string; meta: CallTraceRowMeta | null }>({
  open: false,
  requestId: '',
  meta: null
})
const traceRequestIdOf = (row: { client_request_id?: string; request_id?: string }): string => (row.client_request_id || row.request_id || '').trim()
function openTrace(row: OpsRequestError): void {
  const rid = traceRequestIdOf(row)
  if (!rid) return
  const who = typeof row.user_id === 'number' ? people.people.value.get(row.user_id) : undefined
  const caller = who
    ? who.team.name
      ? `${resolvedName(who)}（${who.team.name}）`
      : resolvedName(who)
    : row.user_email || ''
  traceDrawer.requestId = rid
  traceDrawer.meta = {
    createdAt: row.created_at,
    caller,
    apiKey: row.api_key_name || '',
    model: row.model,
    statusCode: row.status_code
  }
  traceDrawer.open = true
}

/**
 * The instant the open window ends at, frozen when the query is applied (`fresh`, or filters not seen before) and
 * kept for its other pages: recomputed per page, the window would slide and rows would fall between pages.
 */
let frozen: { key: string; now: Date } | null = null

const list = useListPage({
  fields: platformErrorFields,
  sort: { allowed: ['created_at', 'model', 'status_code'], default: { by: 'created_at', order: 'desc' } },
  fetch: async ({ page, pageSize, filters: f, sort, signal, fresh }) => {
    const key = JSON.stringify(f)
    const hadClock = hasServerClock()
    const openEnd = !f.time.to
    let now = fresh || frozen?.key !== key ? serverNow() : frozen!.now
    frozen = { key, now }
    const fetchPage = (w: { from: Date; to: Date }) =>
      listOpsErrors(
        'request',
        {
          start_time: w.from.toISOString(),
          end_time: w.to.toISOString(),
          group_id: f.group ?? undefined,
          q: f.q.trim() || undefined,
          user_id: f.user ?? undefined,
          api_key_id: f.key ?? undefined,
          status_codes: f.status === null ? undefined : String(f.status),
          phase: f.phase || undefined,
          error_owner: f.owner || undefined,
          view: f.view || 'errors',
          sort_by: sort.by,
          sort_order: sort.order,
          page,
          page_size: Math.min(pageSize, 100)
        },
        signal
      )
    // An inverted or too long window (a hand-written URL) is refused here, before any request.
    let w = checkedWindow(f.time, now)
    try {
      let res = await fetchPage(w)
      if (fresh && !hadClock && openEnd && hasServerClock()) {
        const synced = serverNow()
        if (Math.abs(synced.getTime() - now.getTime()) > CLOCK_RESYNC_THRESHOLD_MS) {
          now = synced
          frozen = { key, now }
          w = checkedWindow(f.time, now)
          res = await fetchPage(w)
        }
      }
      disabled.value = false
      void people.resolve(res.items.map((r) => r.user_id), signal)
      return { items: res.items, total: Number(res.total) || 0 }
    } catch (e) {
      if (errorKey(e) === 'OPS_DISABLED') {
        disabled.value = true
        return { items: [], total: 0 }
      }
      throw e
    }
  }
})
const draft = list.filters
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

function onRefused(): void {
  openId.value = null
  disabled.value = true
}

// What is in force is the applied query: the 更多筛选 count follows it, not what is being typed.
const fields = computed<FitField[]>(() => {
  const a = list.applied.value
  return [
    { key: 'time', span: 2, active: !!(a.time.from || a.time.to) },
    { key: 'q', active: a.q.trim() !== '' },
    { key: 'user', active: a.user !== null },
    { key: 'key', active: a.key !== null },
    { key: 'status', active: a.status !== null },
    { key: 'phase', active: a.phase !== '' },
    { key: 'owner', active: a.owner !== '' },
    { key: 'group', active: a.group !== null },
    { key: 'view', active: a.view !== '' }
  ]
})

// The user is looked up by the person's e-mail or name; a picked user narrows the keys offered (anyone's while none is).
const { withPicked, users, keys, searchUsers, searchKeys } = usePlatformLookups()
watch(() => draft.user, (u) => void searchKeys(u, ''), { immediate: true })

const groups = useAsyncResource((signal) => listAllGroups(signal))
// 分组 names a plan's group by its plan (订阅计费 · Pro), as the call list's does: the plans are read once per session.
void ensurePlanNames()
const groupOptions = computed(() => groupFilterOptions(groups.data.value ?? []))
const statusOptions = computed(() => USUAL_CODES.map((c) => ({ value: c, label: String(c) })))
const phaseOptions = computed(() => OPS_PHASES.map((p) => ({ value: p, label: t(`ops.errors.phases.${p}`) })))
const ownerOptions = computed(() => OPS_OWNERS.map((o) => ({ value: o, label: t(`ops.errors.owners.${o}`) })))
const viewOptions = computed(() => [
  { value: 'errors', label: t('ops.errors.viewErrors') },
  { value: 'excluded', label: t('ops.errors.viewExcluded') },
  { value: 'all', label: t('ops.errors.viewAll') }
])
const phaseText = (p: string): string => ((OPS_PHASES as readonly string[]).includes(p) ? t(`ops.errors.phases.${p}`) : p || '-')

const columns = computed<Column[]>(() => [
  { key: 'created_at', label: t('usageAll.col.time'), sortable: true },
  { key: 'who', label: t('usageAll.col.user') },
  { key: 'model', label: t('usageAll.col.model'), sortable: true },
  { key: 'status_code', label: t('usageAll.col.clientStatus'), sortable: true },
  { key: 'upstream_status_code', label: t('usageAll.col.upstreamStatus') },
  { key: 'account', label: t('usageAll.col.account') },
  { key: 'group', label: t('usageAll.col.group') },
  { key: 'phase', label: t('usageAll.filter.phase') },
  { key: 'message', label: t('usage.col.message') },
  { key: 'actions', label: t('usageAll.col.actions'), width: 80 }
])
</script>
