<template>
  <section class="gx-card min-w-0 p-4" data-test="usage-ranking" :data-state="loading ? 'loading' : error ? 'error' : 'ready'">
    <CardHeader :title="t('ranking.title')" :subtitle="summary">
      <template #action>
        <Segmented :model-value="dim" :options="dimOptions" :label="t('ranking.dim')" data-test="ranking-dim" @update:model-value="setDim" />
      </template>
    </CardHeader>
    <div class="mb-3 flex flex-wrap items-center gap-2">
      <div class="w-64 max-w-full">
        <GxSearchInput v-model="keyword" :placeholder="dim === 'key' ? t('ranking.searchKey') : t('ranking.searchUser')" data-test="ranking-search" @search="onSearch" />
      </div>
      <Segmented :model-value="usage" :options="usageOptions" :label="t('ranking.usage')" size="sm" data-test="ranking-usage" @update:model-value="setUsage" />
      <!-- The percentile of the 首 Token and TPOT columns (the answer holds them all: a switch reads again only to sort by it). -->
      <Segmented :model-value="pct" :options="pctOptions" :label="t('ranking.percentile')" size="sm" data-test="ranking-percentile" @update:model-value="setPct" />
      <!-- 导出 and 取消 take the same width: the row does not move while an export runs. -->
      <template v-if="exportLabel !== undefined">
        <GxButton v-if="exporting" class="ml-auto w-[112px]" data-test="ranking-export-cancel" @click="cancelExport">{{ t('ranking.export.cancel') }}</GxButton>
        <GxButton v-else class="ml-auto w-[112px]" :disabled="loading || !data || data.total === 0" :title="data && data.total === 0 ? t('ranking.export.empty') : undefined" data-test="ranking-export" @click="runExport">
          <template #icon><GxIcon name="download" /></template>
          {{ t('ranking.export.button') }}
        </GxButton>
      </template>
    </div>
    <!-- (said above the table's states: a card read refused while the export runs must not hide it) -->
    <p v-if="exporting" class="mb-3 text-body text-fg-muted tabular-nums" role="status" data-test="ranking-export-progress">{{ waiting > 0 ? t('ranking.export.waiting', { seconds: waiting }) : t('ranking.export.reading') }}</p>
    <p v-else-if="exportNote" class="mb-3 text-body text-fg-muted" data-test="ranking-export-note">{{ exportNote }}</p>
    <PanelError v-if="error && !data" :message="error" data-test="ranking-error" @retry="read" />
    <template v-else>
      <!-- (the old rows, dimmed while the next answer is read, are not clickable: they belong to the old filters) -->
      <div :class="loading && data ? 'pointer-events-none opacity-60' : ''" :aria-busy="loading">
        <!-- One table per dimension, kept while the other shows: each keeps its own 列设置. -->
        <GxDataTable
          v-for="d in DIMS"
          v-show="d === dim"
          :key="d"
          :columns="d === 'key' ? keyColumns : userColumns"
          :data="d === dim ? (data?.items ?? []) : []"
          :loading="d === dim && loading && !data"
          :row-key="rowKey"
          :row-class="rowClass"
          server-side-sort
          :default-sort-key="tableSort"
          :default-sort-order="sortOrder"
          dense
          :data-test="d === dim ? 'ranking-table' : undefined"
          @sort="onSort"
        >
          <template #empty>
            <GxEmpty class="h-[120px]" data-test="ranking-empty">{{ t('ranking.empty') }}</GxEmpty>
          </template>
          <template #cell-rank="{ row }"><span class="tabular-nums">{{ row.rank }}</span></template>
          <template #cell-member="{ row }">
            <span class="flex min-w-0 items-center gap-2">
              <button type="button" class="min-w-0 max-w-[220px] truncate text-left gx-link" :class="dim === 'user' && 'font-medium'" :title="row.email" data-test="ranking-open-user" @click="emit('open', row, 'user')">{{ nameOf(row) }}</button>
              <GxTag v-if="!row.known" tone="neutral" data-test="ranking-unknown">{{ formerTag(row) }}</GxTag>
              <GxTag v-else-if="row.member_status && row.member_status !== 'active'" :tone="row.member_status === 'removed' ? 'danger' : 'warning'" data-test="member-status">{{ t(`team.memberStatus.${row.member_status}`) }}</GxTag>
            </span>
          </template>
          <template #cell-key="{ row }">
            <span class="flex min-w-0 items-center gap-2">
              <button type="button" class="min-w-0 max-w-[180px] truncate text-left font-medium gx-link" :title="decodeEntities(row.key_name ?? '')" data-test="ranking-open-key" @click="emit('open', row, 'key')">{{ decodeEntities(row.key_name ?? '') }}</button>
              <code v-if="row.masked_key" class="shrink-0 font-mono text-caption text-fg-muted">{{ row.masked_key }}</code>
              <GxTag v-if="row.key_deleted" tone="neutral" data-test="ranking-deleted">{{ t('ranking.deleted') }}</GxTag>
            </span>
          </template>
          <template #cell-team="{ row }"><code v-if="row.team_code" class="font-mono" :title="row.team_name">{{ row.team_code }}</code><span v-else class="text-fg-muted">{{ DASH }}</span></template>
          <template #cell-group="{ row }"><span v-if="row.group_name">{{ row.group_name }}</span><span v-else class="text-fg-muted">{{ t('ranking.noGroup') }}</span></template>
          <template #cell-key_status="{ row }"><span v-if="row.key_deleted" class="text-fg-muted">{{ DASH }}</span><GxStatusBadge v-else-if="row.key_status" :status="badgeStatus(row.key_status)" :label="t(`keys.status.${row.key_status}`)" /></template>
          <template #cell-requests="{ row }"><span class="tabular-nums">{{ formatNumber(row.requests) }}</span></template>
          <template #cell-total_input_tokens="{ row }"><span class="tabular-nums" :title="formatNumber(inputOf(row))" data-test="ranking-input">{{ formatCompact(inputOf(row)) }}</span></template>
          <template #cell-output_tokens="{ row }"><span class="tabular-nums" :title="formatNumber(row.output_tokens)">{{ formatCompact(row.output_tokens) }}</span></template>
          <template #cell-total_tokens="{ row }"><span class="tabular-nums" :title="formatNumber(row.total_tokens)" data-test="ranking-total">{{ formatCompact(row.total_tokens) }}</span></template>
          <template #cell-cost="{ row }"><span class="tabular-nums">{{ formatMoney(row.cost, 4) }}</span></template>
          <template #cell-cache_hit_rate="{ row }"><span class="tabular-nums">{{ row.cache_hit_rate === null ? DASH : formatHitRate(row.cache_hit_rate * 100) }}</span></template>
          <template #cell-last_used_at="{ row }"><span class="tabular-nums">{{ row.last_used_at ? formatDateTime(row.last_used_at) : DASH }}</span></template>
          <template #cell-key_created_at="{ row }"><span class="tabular-nums">{{ formatDay(row.key_created_at) || DASH }}</span></template>
          <template #cell-ttft="{ row }"><span class="tabular-nums" :title="t('ranking.samplesTitle', { n: formatNumber(row.latency.ttft_samples) })" data-test="ranking-ttft">{{ msText(latencyAt(row, 'ttft')) }}</span></template>
          <template #cell-tpot="{ row }"><span class="tabular-nums" :title="tpotTitle(row)" data-test="ranking-tpot">{{ tpotMs(latencyAt(row, 'tpot')) }}</span></template>
          <template #cell-isl="{ row }"><span class="tabular-nums" :title="shapeTitle(row)" data-test="ranking-isl">{{ tokens(row.isl) }}</span></template>
          <template #cell-prefill_isl="{ row }"><span class="tabular-nums" :title="shapeTitle(row)" data-test="ranking-prefill-isl">{{ tokens(row.prefill_isl) }}</span></template>
          <template #cell-osl="{ row }"><span class="tabular-nums" :title="shapeTitle(row)" data-test="ranking-osl">{{ tokens(row.osl) }}</span></template>
        </GxDataTable>
      </div>
      <GxPagination
        v-if="(data?.total ?? 0) > PAGE_SIZES[0]"
        class="mt-3"
        :total="data?.total ?? 0"
        :page="page"
        :page-size="pageSize"
        :page-size-options="PAGE_SIZES"
        :disabled="loading"
        data-test="ranking-pagination"
        @update:page="setPage"
        @update:page-size="setPageSize"
      />
      <!-- What the page adds under the table (the team's 未列出 usage); `data` is the answer shown. -->
      <slot name="footer" :data="data" />
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import type { PercentileKey } from '@/api/dashboardAdmin'
import { RANK_KEY_SORT_KEYS, RANK_SORT_ALIAS, RANK_SORT_KEYS, type RankDim, type RankingItem, type RankingQuery, type RankOrder, type RankSortBy, type RankUsage, type UsageRanking } from '@/api/usageRanking'
import { errorMessage } from '@/api/errors'
import { GxButton, GxDataTable, GxEmpty, GxPagination, GxSearchInput, GxStatusBadge, GxTag, useToast } from '@/components/base'
import type { Column } from '@/components/base/types'
import { CardHeader, decodeEntities, formatCompact, formatDateTime, formatDay, formatHitRate, formatMoney, formatNumber, Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { csvText, downloadText, exportCancelled } from '@/utils/exportFile'
import { browserZone } from '@/utils/zoned'
import { DASH, msText } from '../dashboardMetrics'
import { PERCENTILES, tpotMs } from '../southMetrics'
import PanelError from '../PanelError.vue'
import { exportCut, exportFileName, rankingRows, readRankingExport } from './rankingExport'

/**
 * 用量排行 (docs/gatex/design/usage-ranking.md), shared by the platform and the team dashboards: every member row, or
 * every API key of one, of the window, zero usage included, sorted by the server on any column in both directions and
 * paged. The dimension and the order live in the address (`rank` and `sortKeys`: `sort_by` / `sort_order` on the
 * platform, `rank_sort` / `rank_order` on the team page; the old `sort_by=tokens|ttft` still reads), and the card follows
 * an address that changes under it; the search, the usage filter and the page do not. `load` reads one page; a new
 * `reloadKey` (the parent's window and filters) reads page 1 again.
 */
const props = withDefaults(
  defineProps<{
    load: (q: RankingQuery, signal: AbortSignal) => Promise<UsageRanking>
    reloadKey: string
    showTeam?: boolean
    /** The address keys of the order (a page whose list owns `sort_by` names its own, e.g. `rank_sort`). */
    sortKeys?: { by: string; order: string }
    /** What the CSV file name says of the parent's window and filters; without it the card has no 导出. */
    exportLabel?: string
    /** The zone the file's times are written in: the zone of the window `exportLabel` names (the browser's by default). */
    exportZone?: string
  }>(),
  { showTeam: true, sortKeys: () => ({ by: 'sort_by', order: 'sort_order' }) }
)
/** `open`: a member's name (`user`) or a key's name (`key`) was picked; `busy`: a read starts or ends. */
const emit = defineEmits<{ (e: 'open', row: RankingItem, target: 'user' | 'key'): void; (e: 'busy', busy: boolean): void }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const PAGE_SIZES = [10, 20, 50, 100]
const first = (v: unknown): string => String(Array.isArray(v) ? v[0] : (v ?? '')).trim()

/** A latency order (`ttft_p95`): its column and percentile; null for any other order. */
function latencySort(s: string): { metric: 'ttft' | 'tpot'; pct: PercentileKey } | null {
  const m = /^(ttft|tpot)_(p50|p75|p90|p95|p99)$/.exec(s)
  return m ? { metric: m[1] as 'ttft' | 'tpot', pct: m[2] as PercentileKey } : null
}
const validSort = (s: string, d: RankDim): RankSortBy | null => {
  const name = (RANK_SORT_ALIAS[s] ?? s) as RankSortBy
  return RANK_SORT_KEYS.includes(name) || (d === 'key' && RANK_KEY_SORT_KEYS.includes(name)) ? name : null
}
const SK = props.sortKeys
/** The dimension and the order an address names (the defaults for what it leaves out or gets wrong). */
function fromAddress(q: typeof route.query): { dim: RankDim; by: RankSortBy; order: RankOrder } {
  const d: RankDim = first(q.rank) === 'keys' ? 'key' : 'user'
  return { dim: d, by: validSort(first(q[SK.by]), d) ?? 'total_tokens', order: first(q[SK.order]) === 'asc' ? 'asc' : 'desc' }
}
const addressKey = (q: Record<string, unknown>): string => [q.rank, q[SK.by], q[SK.order]].map(first).join('|')
const ownWrites: string[] = []
const at = fromAddress(route.query)
const dim = ref<RankDim>(at.dim)
const sortBy = ref<RankSortBy>(at.by)
const sortOrder = ref<RankOrder>(at.order)
/**
 * The percentile the 首 Token and TPOT columns show (P90 to begin with, the column the card always had). The address
 * keeps it only through the order: sorting by a latency column sorts by it at this percentile (`sort_by=ttft_p95`), and
 * such an address sets it.
 */
const pct = ref<PercentileKey>(latencySort(at.by)?.pct ?? 'p90')
const usage = ref<RankUsage>('all')
const keyword = ref('')
const search = ref('')
const page = ref(1)
const pageSize = ref(PAGE_SIZES[0])

// Written on a change only: the page writes its own parameters as it opens, and two writers at once would race.
watch([dim, sortBy, sortOrder], () => {
  const next: Record<string, unknown> = { ...route.query, rank: dim.value === 'key' ? 'keys' : 'users', [SK.by]: sortBy.value, [SK.order]: sortOrder.value }
  if (dim.value === 'user') delete next.rank
  if (sortBy.value === 'total_tokens' && sortOrder.value === 'desc') {
    delete next[SK.by]
    delete next[SK.order]
  }
  if (addressKey(next) === addressKey(route.query)) return
  // (its own writes, still on their way, are not changes under the card)
  ownWrites.push(addressKey(next))
  void router.replace({ query: next as Record<string, string> })
})
// An address that changes under the card (a tab link, back and forward) is followed: the card reads it again.
watch(
  () => addressKey(route.query),
  (key) => {
    const own = ownWrites.indexOf(key)
    if (own !== -1) {
      ownWrites.splice(0, own + 1)
      return
    }
    const a = fromAddress(route.query)
    if (a.dim === dim.value && a.by === sortBy.value && a.order === sortOrder.value) return
    if (a.dim !== dim.value) data.value = null
    dim.value = a.dim
    sortBy.value = a.by
    sortOrder.value = a.order
    pct.value = latencySort(a.by)?.pct ?? pct.value
    restart()
  }
)

const data = ref<UsageRanking | null>(null)
const loading = ref(false)
const error = ref('')
let controller: AbortController | null = null
watch(loading, (b) => emit('busy', b))

/* the CSV export's state (runExport below; declared before the first read, which resets it) */
const toast = useToast()
const exporting = ref(false)
/** Seconds of the rate-limit wait in progress (0 = not waiting). */
const waiting = ref(0)
/** The file holds fewer rows than matched: said under the filters until the card changes. */
const exportNote = ref('')
let exportController: AbortController | null = null

/** What the card lists (the applied search, not what is still being typed), without the page. */
const currentQuery = (): RankingQuery => ({
  dim: dim.value,
  q: search.value || undefined,
  usage: usage.value === 'all' ? undefined : usage.value,
  sort_by: sortBy.value,
  sort_order: sortOrder.value
})

async function read(): Promise<void> {
  controller?.abort()
  const c = new AbortController()
  controller = c
  loading.value = true
  error.value = ''
  try {
    const res = await props.load({ ...currentQuery(), page: page.value, page_size: pageSize.value }, c.signal)
    if (c.signal.aborted) return
    data.value = res
  } catch (e) {
    if (c.signal.aborted) return
    // the server's reason (a 429 of the Heavy limit says to wait), else the generic one
    error.value = errorMessage(e, t('house.list.loadFailed'))
    data.value = null
  } finally {
    if (controller === c) loading.value = false
  }
}
/**
 * Reads page 1 again (a new window, filter, order or dimension). An export in progress belongs to what the card
 * listed when it started, and `load` reads the parent's window as it is now: it is stopped, and its note dropped.
 */
function restart(): void {
  if (exporting.value) cancelExport()
  exportNote.value = ''
  page.value = 1
  void read()
}
watch(() => props.reloadKey, restart, { immediate: true })
onBeforeUnmount(() => {
  controller?.abort()
  exportController?.abort()
})

/* ---- CSV export: the card's rows in its order, one read (rankingExport.ts) ---- */
async function runExport(): Promise<void> {
  if (exporting.value || props.exportLabel === undefined) return
  const mine = (exportController = new AbortController())
  exporting.value = true
  try {
    waiting.value = 0
    exportNote.value = ''
    // The name and the query as they are now: a later change cancels the export (restart).
    const d = dim.value
    const scoped = !search.value && usage.value === 'all'
    const zone = props.exportZone ?? browserZone()
    const name = exportFileName(t(d === 'key' ? 'ranking.export.dimKey' : 'ranking.export.dimUser'), props.exportLabel)
    const res = await readRankingExport(props.load, currentQuery(), { signal: mine.signal, onWait: (s) => (waiting.value = s) })
    // (a load that answers although it was cancelled must not write the old file)
    if (mine.signal.aborted) throw exportCancelled()
    if (res.items.length === 0) {
      toast.info(t('ranking.export.empty'))
      return
    }
    downloadText(name, csvText(rankingRows(d, res, scoped, zone)))
    toast.success(t('ranking.export.done', { n: formatNumber(res.items.length) }))
    if (exportCut(res)) exportNote.value = t('ranking.export.cut', { total: formatNumber(res.total), n: formatNumber(res.items.length) })
  } catch (e) {
    if (mine.signal.aborted || (e as { name?: string })?.name === 'AbortError') toast.info(t('ranking.export.cancelled'))
    else toast.error(t('ranking.export.failed', { message: errorMessage(e) }))
  } finally {
    if (exportController === mine) {
      exporting.value = false
      waiting.value = 0
      exportController = null
    }
  }
}
function cancelExport(): void {
  exportController?.abort()
  exporting.value = false
  waiting.value = 0
}

function setDim(d: RankDim): void {
  if (d === dim.value) return
  // A key-only order has no meaning for people.
  if (!validSort(sortBy.value, d)) {
    sortBy.value = 'total_tokens'
    sortOrder.value = 'desc'
  }
  dim.value = d
  data.value = null
  restart()
}
function setUsage(u: RankUsage): void {
  usage.value = u
  restart()
}
function onSearch(v: string): void {
  if (v.trim() === search.value) return
  search.value = v.trim()
  restart()
}
function onSort(key: string, order: 'asc' | 'desc'): void {
  // The latency columns sort at the percentile they show.
  sortBy.value = (key === 'ttft' || key === 'tpot' ? `${key}_${pct.value}` : key) as RankSortBy
  sortOrder.value = order
  restart()
}
/** Another percentile: the columns show it from the answer in hand; an order by one of them is read again at it. */
function setPct(p: PercentileKey): void {
  if (p === pct.value) return
  pct.value = p
  const s = latencySort(sortBy.value)
  if (!s) return
  sortBy.value = `${s.metric}_${p}` as RankSortBy
  restart()
}
function setPage(p: number): void {
  page.value = p
  void read()
}
/** Page 1 at the new size; not a change of what is listed, so an export runs on. */
function setPageSize(s: number): void {
  pageSize.value = s
  page.value = 1
  void read()
}

// The population the search picks; the usage filter only chooses which part of it is listed.
const summary = computed(() => {
  if (!data.value) return ''
  const n = { total: formatNumber(data.value.all), active: formatNumber(data.value.active) }
  return dim.value === 'key' ? t('ranking.summaryKey', n) : t('ranking.summaryUser', n)
})
const dimOptions = computed<Array<{ value: RankDim; label: string }>>(() => [
  { value: 'user', label: t('ranking.byUser') },
  { value: 'key', label: t('ranking.byKey') }
])
const pctOptions = PERCENTILES.map((k) => ({ value: k, label: k.toUpperCase() }))
const usageOptions = computed<Array<{ value: RankUsage; label: string }>>(() => [
  { value: 'all', label: t('ranking.usageAll') },
  { value: 'active', label: t('ranking.usageActive') },
  { value: 'idle', label: t('ranking.usageIdle') }
])

const DIMS: readonly RankDim[] = ['user', 'key']
/** A number column: right-aligned, largest first on the first click. */
const col = (key: string, label: string, more: Partial<Column> = {}): Column => ({ key, label, sortable: true, class: 'text-right', firstSort: 'desc', ...more })
/** A text column: left-aligned, A to Z first. */
const text = (key: string, label: string, more: Partial<Column> = {}): Column => col(key, label, { class: '', firstSort: 'asc', ...more })
/** The column the table sorts by: a latency order (`ttft_p95`) is its column (`ttft`). */
const tableSort = computed(() => latencySort(sortBy.value)?.metric ?? sortBy.value)
/** Hidden until shown, unless the address sorts by it (a hidden sort column would leave no arrow to read the order by). */
const extra = (key: string, label: string, more: Partial<Column> = {}): Column => col(key, label, { defaultHidden: key !== tableSort.value, ...more })
const rankCol = computed<Column>(() => ({ key: 'rank', label: t('ranking.col.rank'), hideable: false, width: 56 }))
const teamCols = computed<Column[]>(() => (props.showTeam ? [text('team', t('ranking.col.team'))] : []))
const usageCols = computed<Column[]>(() => [
  col('requests', t('ranking.col.requests')),
  col('total_input_tokens', t('ranking.col.input'), { help: t('ranking.inputHelp') }),
  col('output_tokens', t('ranking.col.output')),
  col('total_tokens', t('ranking.col.total'), { help: t('ranking.totalHelp') }),
  col('cost', t('ranking.col.cost')),
  col('last_used_at', t('ranking.col.lastUsed'), { help: t('ranking.lastUsedHelp') })
])
const latency = (): Partial<Column> => ({ help: t('ranking.latencyHelp') })
const P = computed(() => pct.value.toUpperCase())
const ttftCol = (more: Partial<Column> = {}) => col('ttft', `${t('ranking.col.ttft')} ${P.value}`, { ...latency(), ...more })
const tpotCol = (more: Partial<Column> = {}) => col('tpot', `TPOT ${P.value}`, { ...latency(), ...more })
/** The request shape: what the first token waits on (Prefill ISL) and what the output takes (OSL), beside the latency. */
const shapeCols = (): Column[] => [
  extra('isl', 'ISL', { help: t('ranking.islHelp') }),
  extra('prefill_isl', 'Prefill ISL', { help: t('ranking.prefillIslHelp') }),
  extra('osl', 'OSL', { help: t('ranking.oslHelp') })
]
const userColumns = computed<Column[]>(() => [
  rankCol.value,
  text('member', t('ranking.col.member'), { hideable: false }),
  ...teamCols.value,
  ...usageCols.value,
  ttftCol(),
  tpotCol(),
  extra('cache_hit_rate', t('ranking.col.hitRate')),
  ...shapeCols()
])
const keyColumns = computed<Column[]>(() => [
  rankCol.value,
  text('key', t('ranking.col.key'), { hideable: false }),
  text('member', t('ranking.col.owner')),
  ...teamCols.value,
  text('group', t('ranking.col.group')),
  text('key_status', t('ranking.col.status')),
  ...usageCols.value,
  ttftCol({ defaultHidden: tableSort.value !== 'ttft' }),
  tpotCol({ defaultHidden: tableSort.value !== 'tpot' }),
  ...shapeCols(),
  extra('key_created_at', t('ranking.col.createdAt'))
])

/** In dim key the `member` column (the sort key the server knows) is the key's owner. */
const rowKey = (r: RankingItem): string => (dim.value === 'key' ? `k${r.key_id}` : `u${r.native_user_id}`)
const rowClass = (r: RankingItem): string | undefined => (r.requests === 0 ? 'text-fg-muted' : undefined)
const nameOf = (r: RankingItem): string => r.display_name || r.email || `#${r.native_user_id}`
/** 输入 is the whole input, cache included, as on every dashboard. */
const inputOf = (r: RankingItem): number => r.input_tokens + r.cache_creation_tokens + r.cache_read_tokens
/** A row no live member row owns: a removed member, a member of a deleted team, or an account outside GateX. */
const formerTag = (r: RankingItem): string =>
  !r.member_id ? t('usage.upstreamUser') : r.team_deleted ? t('ranking.teamDeleted') : t('ranking.removed')
/** The latency of a row at the percentile on show. */
const latencyAt = (r: RankingItem, m: 'ttft' | 'tpot'): number | null => r.latency[`${m}_${pct.value}_ms`] ?? null
const tpotTitle = (r: RankingItem): string => t('ranking.tpotTitle', { n: formatNumber(r.latency.tpot_samples), streams: formatNumber(r.latency.stream_requests ?? 0) })
const shapeTitle = (r: RankingItem): string => t('ranking.shapeTitle', { n: formatNumber(r.usage_requests ?? 0) })
const tokens = (v: number | null | undefined): string => (v == null ? DASH : formatCompact(v))
const BADGE: Record<string, string> = { active: 'active', inactive: 'inactive', quota_exhausted: 'warning', expired: 'error' }
const badgeStatus = (s: string): string => BADGE[s] ?? 'inactive'
</script>
