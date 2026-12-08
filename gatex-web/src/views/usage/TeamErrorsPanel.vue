<template>
  <div class="flex flex-col gap-4">
    <TeamUsageFilterBar
      mode="errors"
      :filters="list.filters"
      :teams="scope.teams.value"
      :own-team-id="ownTeamId"
      @search="list.search"
      @reset="list.reset(['team'])"
      @apply="(p) => list.apply(p)"
      @draft="(p) => Object.assign(list.filters, p)"
    />

    <!-- The ops error log is the only source: say when it is not being written, or has been cleaned for this range. -->
    <div v-if="errorLog?.reason === 'ops_disabled'" class="rounded-lg border border-border bg-surface px-4 py-4" role="status" data-test="team-errors-ops-disabled">
      <p class="text-body font-medium text-fg">{{ t('usage.teamErrors.opsDisabled') }}</p>
      <p class="mt-1 text-body text-fg-muted">{{ t('usage.teamErrors.opsDisabledHint') }}</p>
    </div>
    <GxAlert v-else-if="errorLog?.reason === 'before_retention'" type="info" data-test="team-errors-retention">
      {{ errorLog.retention_days === null ? t('usage.teamErrors.beforeRetentionNoDays') : t('usage.teamErrors.beforeRetention', { days: errorLog.retention_days }) }}
    </GxAlert>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-test="team-errors-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-time="{ row }"><span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span></template>
        <template #cell-member="{ row }">
          <span class="block truncate" :title="row.member_email" data-test="error-member">{{ memberText(row) }}</span>
          <span v-if="row.team_name" class="block truncate text-caption text-fg-muted">{{ row.team_name }}</span>
        </template>
        <template #cell-model="{ row }"><span class="font-medium text-fg">{{ row.model || '-' }}</span></template>
        <template #cell-key="{ row }">{{ keyText(row) }}</template>
        <template #cell-status="{ row }"><GxTag :tone="row.status_code >= 500 ? 'danger' : row.status_code >= 400 ? 'warning' : 'neutral'" data-test="error-status">{{ row.status_code }}</GxTag></template>
        <template #cell-category="{ row }">{{ categoryText(row.category) }}</template>
        <template #cell-message="{ row }"><span class="block max-w-[320px] truncate text-fg-muted" :title="row.message">{{ row.message || '-' }}</span></template>
        <template #cell-actions="{ row }">
          <RowDetailButton data-test="error-detail" @click="openDetail(row.id)" />
        </template>
        <template #empty><TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('usage.errorsEmpty')" @retry="list.reload" @reset="list.reset(['team'])" /></template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>
    <p class="text-caption text-fg-muted" data-test="team-errors-scope-hint">{{ t('usage.teamErrors.scopeHint') }}</p>

    <GxDrawer :show="drawer.open" :title="t('usage.errorDetailTitle')" size="lg" @close="closeDetail">
      <div class="space-y-4" data-test="error-detail-body">
        <GxSkeleton v-if="drawer.loading" height="160px" />
        <p v-else-if="drawer.error" class="gx-form-error" data-test="error-detail-failed">{{ drawer.error }}</p>
        <KeyValue v-else-if="drawer.data" label-width="112px" :items="detailItems" />
        <!-- The stored request and response of the failed call (the request log), for whoever may read members' bodies. -->
        <div v-if="bodyShown" class="border-t border-border pt-4" data-test="error-call-body">
          <CallBodySections :state="body.state" @retry="body.retry" />
        </div>
      </div>
    </GxDrawer>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { getErrorRecordBody, getTeamUsageError, listTeamUsageErrors, type ErrorLogInfo, type TeamUsageError } from '@/api/usageRecords'
import { GxAlert, GxDataTable, GxDrawer, GxPagination, GxSkeleton, GxTag, type Column } from '@/components/base'
import { decodeEntities, formatDateTime, KeyValue, RowDetailButton, TableEmpty, type KeyValueItem } from '@/components/house'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import { useCallBody } from './callBody'
import CallBodySections from './CallBodySections.vue'
import TeamUsageFilterBar from './TeamUsageFilterBar.vue'
import { teamErrorFields } from './usageFilters'
import { toTeamErrorParams } from './usageSource'

/**
 * 错误请求 of a team (team administrators; the platform administrator at any team): the failed requests of the
 * members (GET /gatex/team/teams/:id/usage-errors), from the ops error log. The server returns a whitelist of fields
 * (nothing about the serving account or the upstream's own answer). Not subject to 成员查看错误请求: that switch is
 * about a member's own failures. A row opens its detail; the stored request opens with it for whoever may read
 * other members' bodies.
 */
const { t, te } = useI18n()
const session = useSessionStore()
const scope = useTeamScope()
const ownTeamId = computed(() => session.member?.team.id ?? 0)

/** What the last answer said about the error log (null until one arrived). */
const errorLog = ref<ErrorLogInfo | null>(null)

const list = useListPage({
  fields: teamErrorFields,
  fetch: async ({ page, pageSize, filters, signal }) => {
    try {
      // A range the server would refuse (a deep link) is refused here, before any request.
      const params = toTeamErrorParams(filters)
      const res = await listTeamUsageErrors(filters.team ?? ownTeamId.value, { ...params, page, page_size: Math.min(pageSize, 100) }, signal)
      errorLog.value = res.error_log ?? null
      return { items: res.items, total: Number(res.total) || 0 }
    } catch (e) {
      // A failed read says nothing about the log: the table shows the error instead.
      errorLog.value = null
      throw e
    }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

const columns = computed<Column[]>(() => [
  { key: 'time', label: t('usage.col.time') },
  { key: 'member', label: t('usage.col.member') },
  { key: 'model', label: t('usage.col.model') },
  { key: 'key', label: t('usage.col.key') },
  { key: 'status', label: t('usage.col.status') },
  { key: 'category', label: t('usage.col.category') },
  { key: 'message', label: t('usage.col.message') },
  { key: 'actions', label: t('usage.col.actions'), width: 80 }
])
const categoryText = (c: string): string => (te(`usage.category.${c}`) ? t(`usage.category.${c}`) : c || '-')
const memberText = (r: Pick<TeamUsageError, 'member_display_name' | 'member_email'>): string => r.member_display_name || r.member_email || '-'
/** Key names are stored html-escaped (entities.ts); a key deleted since keeps its id. */
function keyText(r: Pick<TeamUsageError, 'api_key_id' | 'api_key_name'>): string {
  const name = decodeEntities(r.api_key_name ?? '')
  if (name) return name
  return r.api_key_id ? t('usage.filter.keyId', { id: r.api_key_id }) : '-'
}

/* ---- detail (GET /gatex/team/usage-errors/:id) ---- */
const drawer = reactive<{ open: boolean; loading: boolean; error: string; data: TeamUsageError | null }>({ open: false, loading: false, error: '', data: null })
let seq = 0

/*
 * The stored request and response of the failed call (GET /gatex/team/error-records/:id/body, `:id` = this row's id),
 * read as the drawer opens while the request log is on and the caller may read other members' bodies (the platform
 * administrator; a team administrator while the operator allows it). Every successful read is audited.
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
  const caps = session.member?.request_log
  bodyShown.value = caps?.enabled === true && caps.can_read_team === true
  if (bodyShown.value) body.open((signal) => getErrorRecordBody(id, signal))
  else body.close()
  try {
    const data = await getTeamUsageError(id)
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
    row('member', d.member_email ? (d.member_display_name ? `${d.member_display_name}（${d.member_email}）` : d.member_email) : ''),
    row('team', d.team_name),
    row('key', keyText(d)),
    row('model', d.model),
    row('statusCode', d.status_code),
    row('category', categoryText(d.category)),
    row('message', d.message),
    row('requestId', d.request_id),
    row('stream', d.stream ? t('common.yes') : t('common.no')),
    row('ip', d.client_ip)
  ]
})
</script>
