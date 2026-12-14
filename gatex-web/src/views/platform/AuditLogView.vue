<template>
  <Page fill>
    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('usage.filter.range')">
        <template #default>
          <GxDateRangePicker :start-date="range.from" :end-date="range.to" @change="(r) => list.apply({ range: { from: r.startDate, to: r.endDate } })" />
        </template>
      </QueryField>
      <QueryField :label="t('audit.action')">
        <template #default="{ id }">
          <!-- The named actions, or any action string typed in (the server matches it exactly). -->
          <GxSelect :id="id" :aria-label="t('audit.action')" :model-value="list.filters.action" :options="actionOptions" :placeholder="t('usage.filter.all')" creatable clearable data-test="audit-action" @update:model-value="(v) => list.apply({ action: typeof v === 'string' ? v : '' })" />
        </template>
      </QueryField>
      <QueryField :label="t('audit.actor')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="list.filters.actor" :placeholder="t('audit.actorHint')" autocomplete="off">
            <template #prefix><GxIcon name="magnifier" /></template>
          </GxInput>
        </template>
      </QueryField>
      <QueryField :label="t('audit.result')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('audit.result')" :model-value="list.filters.result" :options="resultOptions" :searchable="false" @update:model-value="(v) => list.apply({ result: v as ResultFilter })" />
        </template>
      </QueryField>
      <template #more>
        <QueryField :label="t('platform.users.keyword')" :active="list.filters.q !== ''">
          <template #default="{ id }">
            <GxInput :id="id" v-model="list.filters.q" :placeholder="t('audit.keywordHint')" autocomplete="off">
              <template #prefix><GxIcon name="magnifier" /></template>
            </GxInput>
          </template>
        </QueryField>
        <QueryField :label="t('audit.method')" :active="list.filters.method !== ''">
          <template #default="{ id }">
            <GxSelect :id="id" :aria-label="t('audit.method')" :model-value="list.filters.method" :options="methodOptions" :searchable="false" @update:model-value="(v) => list.apply({ method: v as MethodFilter })" />
          </template>
        </QueryField>
        <QueryField :label="t('audit.ip')" :active="list.filters.ip !== ''">
          <template #default="{ id }">
            <GxInput :id="id" v-model="list.filters.ip" autocomplete="off" />
          </template>
        </QueryField>
      </template>
    </QueryFilter>

    <Pane>
      <div class="flex min-h-0 max-h-full flex-col overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-test="audit-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-created_at="{ row }"><span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span></template>
        <template #cell-actor="{ row }">
          <p class="truncate text-fg">{{ row.actor_email || '-' }}</p>
          <p class="truncate text-caption text-fg-muted">{{ row.actor_role }} · {{ row.auth_method }}</p>
        </template>
        <template #cell-action="{ row }">
          <p class="font-medium text-fg" data-test="audit-action-label">{{ actionLabel(row.action) ?? row.action }}</p>
          <p v-if="actionLabel(row.action)" class="break-all font-mono text-caption text-fg-muted">{{ row.action }}</p>
        </template>
        <template #cell-path="{ row }"><span class="break-all font-mono text-caption text-fg-muted">{{ row.method }} {{ row.path }}</span></template>
        <template #cell-status="{ row }"><GxTag :tone="row.status_code < 400 ? 'success' : row.status_code >= 500 ? 'danger' : 'warning'" data-test="audit-status">{{ row.status_code }}</GxTag></template>
        <template #cell-actions="{ row }">
          <RowDetailButton data-test="audit-detail" @click="openDetail(row.id)" />
        </template>
        <template #empty><TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('audit.empty')" @retry="list.reload" @reset="list.reset()" /></template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" class="shrink-0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
      </div>
    </Pane>

    <GxDrawer :show="drawer.open" :title="t('audit.detailTitle')" size="lg" @close="drawer.open = false">
      <div class="space-y-4" data-test="audit-detail-body">
        <GxSkeleton v-if="drawer.loading" height="200px" />
        <p v-else-if="drawer.error" class="gx-form-error" data-test="audit-detail-error">{{ drawer.error }}</p>
        <template v-else-if="drawer.data">
          <KeyValue label-width="112px" :items="detailItems" />
          <section v-if="drawer.data.extraText" class="space-y-1">
            <div class="flex items-center justify-between gap-2">
              <h4 class="gx-card-title">{{ t('audit.extra') }}</h4>
              <!-- The copy is what the server sent, not the indented view. -->
              <CopyButton :value="drawer.data.extraText" />
            </div>
            <pre class="max-h-[360px] overflow-auto whitespace-pre-wrap break-all rounded border border-border bg-canvas p-3 font-mono text-caption text-fg" data-test="audit-extra">{{ formatJson(drawer.data.extraText) ?? drawer.data.extraText }}</pre>
          </section>
          <section v-if="drawer.data.request_body" class="space-y-1">
            <h4 class="gx-card-title">{{ t('audit.requestBody') }}</h4>
            <pre class="max-h-[360px] overflow-auto whitespace-pre-wrap break-all rounded border border-border bg-canvas p-3 font-mono text-caption text-fg" data-test="audit-request-body">{{ formatJson(drawer.data.request_body) ?? drawer.data.request_body }}</pre>
          </section>
        </template>
      </div>
    </GxDrawer>
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { getAuditLog, listAuditLogs, type AuditLogDetail } from '@/api/audit'
import { errorMessage } from '@/api/errors'
import { GxDataTable, GxDateRangePicker, GxDrawer, GxInput, GxPagination, GxSelect, GxSkeleton, GxTag, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { CopyButton, formatDate, formatDateTime, KeyValue, Page, Pane, QueryField, QueryFilter, RowDetailButton, TableEmpty, type KeyValueItem } from '@/components/house'
import { dateRangeField, enumField, textField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { formatJson } from '@/views/usage/payload'
import { actionLabel, KNOWN_ACTIONS } from './auditActions'

/**
 * 审计日志 (platform administrator, read only): upstream's audit log, which also holds the GateX team and
 * admin operations and every read of a stored request body. Filters are the server's; a row opens the
 * entry with its `extra` shown as the server sent it (re-indented without touching a value). Clearing the
 * log is not offered here (console only, behind a TOTP code).
 */
const { t } = useI18n()

const RESULTS = ['ok', 'failed'] as const
type ResultFilter = (typeof RESULTS)[number] | ''
const METHODS = ['POST', 'PUT', 'PATCH', 'DELETE', 'GET'] as const
type MethodFilter = (typeof METHODS)[number] | ''

const DEFAULT_DAYS = 7
/** The range in use: the URL's, or the last seven days. */
function effective(r: { from: string; to: string }): { from: string; to: string } {
  if (r.from && r.to) return r
  const end = new Date()
  return { from: r.from || formatDate(new Date(end.getFullYear(), end.getMonth(), end.getDate() - (DEFAULT_DAYS - 1))), to: r.to || formatDate(end) }
}
/** RFC 3339 instants of the browser's days: the first moment of `from` and the first moment after `to`. */
function bounds(r: { from: string; to: string }): { start_time: string; end_time: string } {
  const [fy, fm, fd] = r.from.split('-').map(Number)
  const [ty, tm, td] = r.to.split('-').map(Number)
  return { start_time: new Date(fy, fm - 1, fd).toISOString(), end_time: new Date(ty, tm - 1, td + 1).toISOString() }
}

const list = useListPage({
  fields: {
    range: dateRangeField(),
    action: textField('', { maxLength: 200 }),
    actor: textField('', { maxLength: 200 }),
    result: enumField(RESULTS),
    q: textField('', { maxLength: 200 }),
    method: enumField(METHODS),
    ip: textField('', { maxLength: 64 })
  },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listAuditLogs(
      {
        page,
        page_size: Math.min(pageSize, 200),
        ...bounds(effective(filters.range)),
        action: filters.action.trim(),
        actor_email: filters.actor.trim(),
        success: filters.result === '' ? undefined : filters.result === 'ok' ? 'true' : 'false',
        q: filters.q.trim(),
        method: filters.method,
        client_ip: filters.ip.trim()
      },
      signal
    )
    return { items: res.items, total: res.total }
  }
})
const range = computed(() => effective(list.filters.range))
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

/** The named actions; an action picked from a deep link or typed in stays selectable as itself. */
const actionOptions = computed(() => {
  const named = KNOWN_ACTIONS.map((a) => ({ value: a.value, label: a.label, description: a.value }))
  const picked = list.filters.action
  return picked && !named.some((a) => a.value === picked) ? [{ value: picked, label: picked, description: picked }, ...named] : named
})
const all = { value: '', label: t('usage.filter.all') }
const resultOptions = computed(() => [all, { value: 'ok', label: t('audit.ok') }, { value: 'failed', label: t('audit.failed') }])
const methodOptions = computed(() => [all, ...METHODS.map((m) => ({ value: m, label: m }))])

const columns = computed<Column[]>(() => [
  { key: 'created_at', label: t('usage.col.time') },
  { key: 'actor', label: t('audit.actor') },
  { key: 'action', label: t('audit.action') },
  { key: 'path', label: t('audit.path') },
  { key: 'status', label: t('audit.result') },
  { key: 'actions', label: t('usage.col.actions'), width: 80 }
])

/* ---- detail (GET /admin/audit-logs/:id) ---- */
const drawer = reactive<{ open: boolean; loading: boolean; error: string; data: AuditLogDetail | null }>({ open: false, loading: false, error: '', data: null })
let seq = 0
async function openDetail(id: number): Promise<void> {
  const mine = ++seq
  Object.assign(drawer, { open: true, loading: true, error: '', data: null })
  try {
    const data = await getAuditLog(id)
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
  const row = (key: string, value: string | number | null | undefined): KeyValueItem => ({ key, label: t(`audit.field.${key}`), value: value === undefined || value === null || value === '' ? '-' : value })
  const named = actionLabel(d.action)
  return [
    row('time', formatDateTime(d.created_at)),
    row('action', named ? `${named}（${d.action}）` : d.action),
    row('actor', d.actor_email),
    row('actorId', d.actor_user_id),
    row('role', d.actor_role),
    row('auth', d.auth_method),
    row('credential', d.credential_masked),
    row('request', `${d.method} ${d.path}`),
    row('status', d.status_code),
    row('latency', `${d.latency_ms} ms`),
    row('ip', d.client_ip),
    row('userAgent', d.user_agent),
    row('requestId', d.request_id)
  ]
})
</script>
