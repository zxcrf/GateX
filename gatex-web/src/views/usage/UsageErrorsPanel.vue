<template>
  <div class="flex flex-col gap-4">
    <UsageFilterBar mode="errors" :filters="list.filters" :key-options="keyOptions" @search="list.search" @reset="list.reset()" @apply="(p) => list.apply(p)" @draft="(p) => Object.assign(list.filters, p)" />

    <p v-if="disabled" class="rounded-lg border border-border bg-surface px-4 py-6 text-center text-body text-fg-muted" data-test="errors-disabled">{{ t('usage.errorsDisabled') }}</p>
    <div v-else class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-test="errors-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-time="{ row }"><span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span></template>
        <template #cell-model="{ row }"><span class="font-medium text-fg">{{ row.model || '-' }}</span></template>
        <template #cell-key="{ row }">{{ keyText(row) }}</template>
        <template #cell-status="{ row }"><GxTag :tone="row.status_code >= 500 ? 'danger' : 'warning'" data-test="error-status">{{ row.status_code }}</GxTag></template>
        <template #cell-category="{ row }">{{ categoryText(row.category) }}</template>
        <template #cell-message="{ row }"><span class="block max-w-[320px] truncate text-fg-muted" :title="row.message">{{ row.message }}</span></template>
        <template #cell-actions="{ row }">
          <div class="inline-flex items-center gap-0.5">
            <RowDetailButton data-test="error-detail" @click="openDetail(row.id)" />
            <GxButton
              v-if="canViewTrace && (row.request_id ?? '').trim()"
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
        <template #empty><TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('usage.errorsEmpty')" @retry="list.reload" @reset="list.reset()" /></template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <GxDrawer :show="drawer.open" :title="t('usage.errorDetailTitle')" size="lg" @close="closeDetail">
      <div class="space-y-4" data-test="error-detail-body">
        <GxSkeleton v-if="drawer.loading" height="160px" />
        <p v-else-if="drawer.error" class="gx-form-error" data-test="error-detail-failed">{{ drawer.error }}</p>
        <template v-else-if="drawer.data">
          <KeyValue label-width="112px" :items="detailItems" />
          <section v-if="drawer.data.error_body" class="space-y-1">
            <h4 class="gx-card-title">{{ t('usage.field.errorBody') }}</h4>
            <pre class="max-h-[320px] overflow-auto whitespace-pre-wrap break-all rounded border border-border bg-canvas p-3 font-mono text-caption text-fg" data-test="error-body">{{ drawer.data.error_body }}</pre>
          </section>
        </template>
        <!-- The stored request and response of the failed call (the request log), read when the drawer opens. -->
        <div v-if="bodyShown" class="border-t border-border pt-4" data-test="error-call-body">
          <CallBodySections :state="body.state" @retry="body.retry" />
        </div>
      </div>
    </GxDrawer>
    <CallTraceDrawer
      :show="traceDrawer.open"
      :request-id="traceDrawer.requestId"
      :scope="traceScope"
      :meta="traceDrawer.meta"
      @close="traceDrawer.open = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CallTraceRowMeta } from '@/api/callTrace'
import { errorMessage } from '@/api/errors'
import { getErrorRecordBody, getUsageError, isErrorViewDisabled, listUsageErrors, type UsageErrorDetail, type UsageErrorRow } from '@/api/usageRecords'
import { GxButton, GxDataTable, GxDrawer, GxPagination, GxSkeleton, GxTag, type Column } from '@/components/base'
import { decodeEntities, formatDateTime, KeyValue, RowDetailButton, TableEmpty, type KeyValueItem } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useListPage } from '@/composables/useListPage'
import { useSessionStore } from '@/stores/session'
import { useCallBody } from './callBody'
import CallBodySections from './CallBodySections.vue'
import CallTraceDrawer from './CallTraceDrawer.vue'
import UsageFilterBar from './UsageFilterBar.vue'
import { errorFields, toErrorParams } from './usageFilters'

defineProps<{ keyOptions: Array<{ value: number; label: string }> }>()
const { t, te } = useI18n()
const session = useSessionStore()

/**
 * The administrator switched the error view off (allow_user_view_error_requests). UsageView hides this tab
 * when the public settings say so; this is the fallback for when they could not be read or changed since:
 * the endpoint's own "view is disabled" 403. Any other 403 is an ordinary error of the list.
 */
const disabled = ref(false)

const list = useListPage({
  fields: errorFields,
  fetch: async ({ page, pageSize, filters, signal }) => {
    try {
      // The endpoint serves at most 100 per page; the table's page sizes stop there.
      const res = await listUsageErrors({ ...toErrorParams(filters), page, page_size: Math.min(pageSize, 100) }, signal)
      disabled.value = false
      return { items: res.items, total: res.total }
    } catch (e) {
      if (isErrorViewDisabled(e)) {
        disabled.value = true
        return { items: [], total: 0 }
      }
      throw e
    }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'time', label: t('usage.col.time') },
  { key: 'model', label: t('usage.col.model') },
  { key: 'key', label: t('usage.col.key') },
  { key: 'status', label: t('usage.col.status') },
  { key: 'category', label: t('usage.col.category') },
  { key: 'message', label: t('usage.col.message') },
  { key: 'actions', label: t('usage.col.actions'), width: 80 }
])
const categoryText = (c: string): string => (te(`usage.category.${c}`) ? t(`usage.category.${c}`) : c)
/** Key names are stored html-escaped (entities.ts). */
function keyText(r: { key_name: string; key_deleted: boolean }): string {
  const name = decodeEntities(r.key_name ?? '')
  if (r.key_deleted) return t('usage.keyDeleted', { name })
  return name || '-'
}

const canViewTrace = computed(() => session.isPlatformAdmin || session.member?.role === 'team_admin')
const traceScope = computed<'platform' | 'team'>(() => (session.isPlatformAdmin ? 'platform' : 'team'))
const traceDrawer = reactive<{ open: boolean; requestId: string; meta: CallTraceRowMeta | null }>({
  open: false,
  requestId: '',
  meta: null
})
function openTrace(row: UsageErrorRow): void {
  const rid = (row.request_id ?? '').trim()
  if (!rid) return
  traceDrawer.requestId = rid
  traceDrawer.meta = {
    createdAt: row.created_at,
    apiKey: row.key_name ? decodeEntities(row.key_name) : '',
    stream: row.stream,
    model: row.model,
    statusCode: row.status_code
  }
  traceDrawer.open = true
}

/* ---- detail (GET /usage/errors/:id) ---- */
const drawer = reactive<{ open: boolean; loading: boolean; error: string; data: UsageErrorDetail | null }>({ open: false, loading: false, error: '', data: null })
let seq = 0

/*
 * The stored request and response of the failed call (GET /gatex/team/error-records/:id/body, `:id` = this row's id),
 * read as the drawer opens while the request log is on: these rows are the caller's own requests, which the server
 * always lets them read. Every successful read is audited; closing the drawer drops it.
 */
const body = useCallBody()
const bodyShown = ref(false)

function closeDetail(): void {
  seq++
  drawer.open = false
  bodyShown.value = false
  body.close()
}

async function openDetail(id: number): Promise<void> {
  const mine = ++seq
  Object.assign(drawer, { open: true, loading: true, error: '', data: null })
  bodyShown.value = session.member?.request_log?.enabled === true
  if (bodyShown.value) body.open((signal) => getErrorRecordBody(id, signal))
  else body.close()
  try {
    const data = await getUsageError(id)
    if (mine === seq) drawer.data = data
  } catch (e) {
    if (mine === seq) drawer.error = errorMessage(e, t('usage.detailFailed'))
  } finally {
    if (mine === seq) drawer.loading = false
  }
}

const detailItems = computed<KeyValueItem[]>(() => {
  const d = drawer.data
  if (!d) return []
  const row = (key: string, value: string | number | null | undefined): KeyValueItem => ({ key, label: t(`usage.field.${key}`), value: value === undefined || value === null || value === '' ? '-' : value })
  return [
    row('time', formatDateTime(d.created_at)),
    row('model', d.model),
    row('key', keyText(d)),
    row('group', d.group_name),
    row('endpoint', d.inbound_endpoint),
    row('statusCode', d.status_code),
    row('upstreamStatus', d.upstream_status_code),
    row('category', categoryText(d.category)),
    row('platform', d.platform),
    row('message', d.message),
    row('ip', d.client_ip),
    row('userAgent', d.user_agent)
  ]
})
</script>
