<template>
  <div class="flex flex-col gap-4">
    <!--
      The filter bar of the list: it edits `list.filters` and calls search / apply / reset. `exportAction` is the
      export (导出, its progress and cancel): a page action, which the bar puts at the far right of its row.
    -->
    <slot name="filters" :list="list" :export-action="exportAction" />
    <!-- A list without a filter bar keeps its export above the table. -->
    <div v-if="!$slots.filters" class="flex items-center justify-end gap-2"><component :is="exportAction" /></div>

    <!-- The totals of every record the applied filters match (all pages), from the source's summary of the same rows. -->
    <section v-if="source.stats" class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4" :aria-busy="statsState === 'loading'" data-test="usage-stats">
      <template v-if="stats">
        <GxStatCard :title="t('usage.stat.requests')" :value="formatNumber(stats.requests)" :icon="icon('chartBar')" data-test="stat-requests" />
        <GxStatCard :title="t('usage.stat.tokens')" :value="formatNumber(stats.tokens)" :help="t('usage.stat.tokensHelp')" :icon="icon('grid')" icon-variant="success" data-test="stat-tokens" />
        <GxStatCard :title="t('usage.stat.cost')" :value="totalCost(stats.cost)" :icon="icon('wallet')" icon-variant="warning" data-test="stat-cost" />
        <GxStatCard :title="t('usage.stat.duration')" :value="stats.durationMs === null ? '-' : durationLabel(stats.durationMs)" :icon="icon('clock')" data-test="stat-duration" />
      </template>
      <GxAlert v-else-if="statsError" type="warning" class="col-span-full" data-test="usage-stats-error">
        <span>{{ t('usage.stat.failed', { message: statsError }) }}</span>
        <template #action><GxButton size="sm" @click="loadStats">{{ t('house.list.retry') }}</GxButton></template>
      </GxAlert>
      <template v-else>
        <div v-for="i in 4" :key="i" class="gx-card flex h-[74px] items-center gap-3 p-4"><GxSkeleton height="20px" width="60%" /></div>
      </template>
    </section>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-test="usage-table">
      <!-- The export's progress is said here, not beside its button: the filter row keeps its width while it runs. -->
      <p v-if="exporting" class="border-b border-border bg-canvas px-4 py-2 text-body text-fg-muted tabular-nums" role="status" data-test="export-progress">{{ progressText }}</p>
      <p v-if="exportNote" class="border-b border-border bg-canvas px-4 py-2 text-body text-fg-muted" data-test="export-note">{{ exportNote }}</p>
      <GxAlert v-if="partial" type="warning" banner class="px-4" data-test="export-partial">
        <span>{{ partial.rateLimited ? t('usage.export.partial', { n: formatNumber(partial.rows.length) }) : t('usage.export.partialError', { message: partial.message, n: formatNumber(partial.rows.length) }) }}</span>
        <template #action><GxButton size="sm" data-test="export-partial-download" @click="downloadPartial">{{ t('usage.export.partialDownload') }}</GxButton></template>
      </GxAlert>
      <!-- The platform list could not read who its upstream users are: said, so the addresses are not taken for the whole truth. -->
      <p v-if="list.items.value.some((r) => r.whoFailed)" class="border-b border-border bg-canvas px-4 py-2 text-body text-fg-muted" data-test="usage-who-failed">{{ t('usage.resolveFailed') }}</p>
      <!-- The own list's response ids and status codes could not be looked up: their — is not "none". -->
      <p v-if="enrichFailed" class="border-b border-border bg-canvas px-4 py-2 text-body text-fg-muted" data-test="usage-extras-failed">{{ t('usage.extrasFailed') }}</p>
      <!-- The list is narrowed to one conversation: offered as one, every call of it oldest first. -->
      <p v-if="source.session && appliedSession" class="flex flex-wrap items-center gap-x-2 border-b border-border bg-canvas px-4 py-2 text-body text-fg-muted" data-test="session-filter-note">
        <span class="min-w-0 break-all">{{ t('usage.session.filtered', { id: appliedSession }) }}</span>
        <button type="button" class="gx-link" data-test="session-filter-open" @click="openSession(appliedSession)">{{ t('usage.session.viewConversation') }}</button>
      </p>
      <UsageRecordsTable
        :rows="rows"
        :loading="initialLoading"
        :api="columns"
        :order="list.sort.value.order"
        :session-view="!!source.session"
        @sort="(o) => list.setSort('created_at', o)"
        @detail="openDetail"
        @session="openSession"
      >
        <template #empty><component :is="emptyState" /></template>
      </UsageRecordsTable>
      <!--
        AIStack's footer: 共 N 条, the pages, the page size. A keyset list reaches the pages it has visited and the next
        one; without a count from the server it has only 上一页 / 下一页.
      -->
      <GxPagination
        v-if="list.total.value > 0 && (source.paging === 'page' || counted)"
        :total="list.total.value"
        :page="list.page.value"
        :page-size="list.pageSize.value"
        :max-page="source.paging === 'cursor' ? list.page.value + (list.hasNext.value ? 1 : 0) : undefined"
        :disabled="source.paging === 'cursor' && list.loading.value"
        data-test="usage-pagination"
        @update:page="list.setPage"
        @update:page-size="list.setPageSize"
      />
      <div v-else-if="source.paging === 'cursor' && (list.hasPrev.value || list.hasNext.value)" class="flex items-center justify-between border-t border-border px-4 py-3" data-test="cursor-pager">
        <!-- A cursor is only known once its page has arrived: no move while a page is loading. -->
        <GxButton size="sm" :disabled="!list.hasPrev.value || list.loading.value" data-test="pager-prev" @click="list.prevPage">{{ t('usage.prev') }}</GxButton>
        <span class="text-body text-fg-muted">{{ t('usage.pageOf', { page: list.page.value }) }}</span>
        <GxButton size="sm" :disabled="!list.hasNext.value || list.loading.value" data-test="pager-next" @click="list.nextPage">{{ t('usage.next') }}</GxButton>
      </div>
    </div>

    <UsageDetailDrawer
      :show="drawer.open"
      :record="drawerRecord"
      :load="source.detail"
      :show-upstream="source.showUpstream"
      :body-allowed="bodyAllowed()"
      :session-view="!!source.session"
      @close="drawer.open = false"
      @session="(id) => { drawer.open = false; openSession(id) }"
    />
    <UsageSessionDrawer
      v-if="source.session"
      :show="conversation.open"
      :session-id="conversation.id"
      :source="source.session"
      :filters="list.applied.value"
      :body-allowed="bodyAllowed()"
      :show-who="source.scope !== 'mine'"
      :show-upstream="source.showUpstream"
      :load="source.detail"
      @close="conversation.open = false"
    />
  </div>
</template>

<script setup lang="ts" generic="F extends FieldMap">
import { computed, h, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import type { UsageRecord } from '@/api/usageRecords'
import { GxAlert, GxButton, GxPagination, GxSkeleton, GxStatCard, useToast } from '@/components/base'
import { formatNumber, TableEmpty } from '@/components/house'
import { GxIcon, type GxIconName } from '@/components/icons'
import type { FieldMap, FilterValues } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useSessionStore } from '@/stores/session'
import { COLUMNS_STORAGE_KEYS, SCOPE_COLUMNS, useColumnSettings } from './platformColumns'
import UsageDetailDrawer from './UsageDetailDrawer.vue'
import UsageRecordsTable from './UsageRecordsTable.vue'
import UsageSessionDrawer from './UsageSessionDrawer.vue'
import { collectUsageRows, downloadText, EXPORT_ROW_CAP, usageCsv } from './usageExport'
import { durationLabel, totalCost } from './usageLabels'
import type { UsageSource, UsageSummary } from './usageSource'
import { ensurePlanNames } from '@/composables/planNames'

// A key or a call on a plan's group is named by its plan (订阅计费 · Pro).
void ensurePlanNames()

/**
 * A call list: the totals (four cards), table (the scope's columns, with 列设置), paging, CSV export and the detail drawer over
 * a UsageSource. The list's own filters (`fields`, also its URL keys) and filter bar (slot `filters`) come from the
 * page.
 */
const props = withDefaults(
  defineProps<{
    source: UsageSource<FilterValues<F>>
    fields: F
    /** Filters 重置 leaves alone (the team picker of the team list). */
    resetKeep?: Array<keyof F & string>
    /** Rows an export may collect at most (EXPORT_ROW_CAP); a smaller value is for tests. */
    exportCap?: number
  }>(),
  { exportCap: EXPORT_ROW_CAP, resetKeep: () => [] }
)
const { t } = useI18n()
const toast = useToast()
const session = useSessionStore()

const list = useListPage({
  fields: props.fields,
  paging: props.source.paging,
  sort: { allowed: ['created_at'], default: { by: 'created_at', order: 'desc' } },
  fetch: async ({ page, pageSize, cursor, sort, filters, signal, fresh }) => {
    const res = await props.source.list({ page, pageSize, cursor, sort: { by: sort.by, order: sort.order }, filters, signal, fresh })
    // A keyset list knows its total only when the server counted the set.
    return { ...res, extra: { counted: typeof res.total === 'number' } }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)
const counted = computed(() => list.extra.value?.counted === true)

/*
 * ---- what the list endpoint does not carry (`source.enrich`: the own list's response id and status) ----
 * The rows are shown as they arrive and filled in when the lookup answers; a new page (or a reload) aborts the
 * lookup of the one before. What was filled is kept by row id, so a page visited again shows it at once. A lookup
 * that fails is said above the table.
 */
const filled = shallowRef(new Map<number, Pick<UsageRecord, 'response_id' | 'status_code'>>())
const enrichFailed = ref(false)
let enrichController: AbortController | null = null
watch(
  () => list.items.value,
  (items) => {
    enrichController?.abort()
    enrichFailed.value = false
    const enrich = props.source.enrich
    if (!enrich || items.length === 0) return
    const mine = (enrichController = new AbortController())
    enrich(items, mine.signal).then(
      (done) => {
        if (mine.signal.aborted) return
        const next = new Map(filled.value)
        for (const r of done) next.set(r.id, { response_id: r.response_id, status_code: r.status_code })
        filled.value = next
      },
      () => {
        if (!mine.signal.aborted) enrichFailed.value = true
      }
    )
  },
  { immediate: true }
)
const rows = computed(() => {
  const f = filled.value
  return f.size === 0 ? list.items.value : list.items.value.map((r) => (f.has(r.id) ? { ...r, ...f.get(r.id) } : r))
})

/** The table's columns: those the scope has data for, shown, ordered and sized as this browser keeps them. */
const columns = useColumnSettings(COLUMNS_STORAGE_KEYS[props.source.scope], SCOPE_COLUMNS[props.source.scope])

/*
 * ---- the totals of the applied filters: asked again whenever they change, not when paging ----
 * The cost here is a total and shows 4 decimals (totalCost); the rows and the detail show single calls with 6
 * (rowCost). See usageLabels.ts.
 */
const stats = ref<UsageSummary | null>(null)
const statsState = ref<'loading' | 'ok' | 'error'>('loading')
const statsError = ref('')
let statsController: AbortController | null = null

async function loadStats(): Promise<void> {
  if (!props.source.stats) return
  statsController?.abort()
  const mine = (statsController = new AbortController())
  statsError.value = ''
  stats.value = null
  statsState.value = 'loading'
  try {
    const res = await props.source.stats(list.applied.value, mine.signal)
    if (mine.signal.aborted) return
    stats.value = res
    statsState.value = 'ok'
  } catch (e) {
    if (mine.signal.aborted) return
    statsError.value = errorMessage(e)
    statsState.value = 'error'
  }
}
watch(() => JSON.stringify(list.applied.value), loadStats, { immediate: true })

onBeforeUnmount(() => {
  statsController?.abort()
  exportController?.abort()
  enrichController?.abort()
})

/** The table's empty state: an error with retry, "no match" with reset, or plain empty. */
const emptyState = () =>
  h(TableEmpty, { error: list.error.value, filtered: list.filtered.value, title: t('usage.empty'), onRetry: list.reload, onReset: () => list.reset(props.resetKeep) })

/* ---- detail ---- */
const drawer = reactive<{ open: boolean; row: UsageRecord | null }>({ open: false, row: null })
function openDetail(row: UsageRecord): void {
  drawer.row = row
  drawer.open = true
}
/** The row as the table now has it: a drawer opened before the response id and status were filled in gets them. */
const drawerRecord = computed(() => {
  const open = drawer.row
  return open ? (rows.value.find((r) => r.id === open.id) ?? open) : null
})

/*
 * ---- 会话: every call of one conversation (the session id the client sent), from a row, the detail or the filter ----
 */
const conversation = reactive<{ open: boolean; id: string }>({ open: false, id: '' })
function openSession(id: string): void {
  if (!id || !props.source.session) return
  conversation.id = id
  conversation.open = true
}
/** The session id the applied filters narrow the list to ('' = none; the own list has no such filter). */
const appliedSession = computed(() => {
  const v = (list.applied.value as Record<string, unknown>).session
  return typeof v === 'string' ? v.trim() : ''
})

/**
 * Whether the detail drawer reads the stored request and response when it opens (`request_log` of the team
 * context). The request log must be on. In the own list every row is the viewer's, which the server always lets
 * them read. In the team and platform lists the body is read for someone who may read other members' bodies (`can_read_team`), on
 * every row; who may read which one is the server's decision per read, and its typed answer is shown.
 * (No guess from a row's member or user id: the own rows of upstream carry a `user` object too.)
 */
function bodyAllowed(): boolean {
  const caps = session.member?.request_log
  return caps?.enabled === true && (props.source.ownRecords === true || caps.can_read_team === true)
}

/* ---- CSV export of the filtered set ---- */
const exporting = ref(false)
const progress = reactive<{ done: number; total: number | null }>({ done: 0, total: null })
const exportNote = ref('')
/** Seconds of the rate-limit wait in progress (0 = not waiting). */
const waiting = ref(0)
/** What an export had read when it gave up (rate limit, or a failed page): offered as a file that says it is incomplete. */
const partial = shallowRef<{ rows: UsageRecord[]; from: string; to: string; rateLimited: boolean; message: string } | null>(null)
// It belongs to the filters it ran under.
watch(
  () => JSON.stringify(list.applied.value),
  () => (partial.value = null)
)
let exportController: AbortController | null = null
const progressText = computed(() => {
  if (waiting.value > 0) return t('usage.export.waiting', { seconds: waiting.value, done: progress.done })
  return progress.total === null ? t('usage.export.progressUnknown', { done: progress.done }) : t('usage.export.progress', { done: progress.done, total: progress.total })
})

async function runExport(): Promise<void> {
  if (exporting.value) return
  exporting.value = true
  exportNote.value = ''
  partial.value = null
  waiting.value = 0
  progress.done = 0
  progress.total = null
  const mine = (exportController = new AbortController())
  const filters = JSON.parse(JSON.stringify(list.applied.value)) as FilterValues<F>
  try {
    const result = await collectUsageRows(props.source, filters, {
      cap: props.exportCap,
      signal: mine.signal,
      onProgress: (done, total) => {
        waiting.value = 0
        progress.done = done
        progress.total = total
      },
      onWait: (seconds) => (waiting.value = seconds)
    })
    const { rows, capped } = result
    if (rows.length === 0) {
      toast.info(t('usage.export.empty'))
      return
    }
    const range = props.source.range(filters)
    if (result.partial) {
      const rateLimited = (result.error as { status?: number } | null | undefined)?.status === 429
      partial.value = { rows, from: range.from, to: range.to, rateLimited, message: errorMessage(result.error) }
      return
    }
    downloadText(t('usage.export.file', { from: range.from, to: range.to }), usageCsv(rows, props.source.columns))
    toast.success(t('usage.export.done', { n: formatNumber(rows.length) }))
    if (capped) exportNote.value = t('usage.export.capped', { cap: formatNumber(props.exportCap) })
  } catch (e) {
    if ((e as { name?: string })?.name === 'AbortError' || mine.signal.aborted) toast.info(t('usage.export.cancelled'))
    else toast.error(t('usage.export.failed', { message: errorMessage(e) }))
  } finally {
    exporting.value = false
    waiting.value = 0
  }
}

function downloadPartial(): void {
  const p = partial.value
  if (!p) return
  downloadText(t('usage.export.partialFile', { from: p.from, to: p.to }), usageCsv(p.rows, props.source.columns))
}

function cancelExport(): void {
  exportController?.abort()
}

/**
 * 导出, and 取消 in its place while it runs, for the filter bar to place (see the `filters` slot). Both take the same
 * fixed width, so the filter row (which fits its fields to what is left) does not change while an export runs; the
 * progress is said in the table card.
 */
const EXPORT_ACTION_CLASS = 'w-[112px]'
const exportAction = () =>
  exporting.value
    ? h(GxButton, { class: EXPORT_ACTION_CLASS, title: progressText.value, 'data-test': 'export-cancel', onClick: cancelExport }, () => t('usage.export.cancel'))
    : h(
        GxButton,
        {
          class: EXPORT_ACTION_CLASS,
          disabled: list.loading.value || list.items.value.length === 0,
          title: list.items.value.length === 0 ? t('usage.export.empty') : undefined,
          'data-test': 'export',
          onClick: runExport
        },
        { icon: () => h(GxIcon, { name: 'download' }), default: () => t('usage.export.button') }
      )

const icon = (name: GxIconName) => (_p: unknown, { attrs }: { attrs: Record<string, unknown> }) => h(GxIcon, { name, ...attrs })
</script>
