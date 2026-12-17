<template>
  <Page>
    <section class="gx-card flex flex-col gap-3 p-4" data-test="pivot-controls">
      <div class="flex flex-wrap items-center gap-3">
        <h2 class="gx-card-title mr-2">{{ t('pivot.title') }}</h2>
        <Segmented v-if="session.isPlatformAdmin" :model-value="state.scope" :options="scopeOptions" :label="t('pivot.scope.label')" data-test="pivot-scope" @update:model-value="setScope" />
        <template v-if="state.scope === 'team'">
          <div class="w-56 max-w-full">
            <TeamPicker id="pivot-team" :model-value="state.team || null" :teams="teams.teams.value" :aria-label="t('pivot.team')" @update:model-value="(id) => update({ team: id ?? 0, path: [], page: 1 })" />
          </div>
          <label class="gx-check-label h-ctl">
            <input type="checkbox" :checked="state.subtree" class="gx-checkbox" data-test="pivot-subtree" @change="update({ subtree: ($event.target as HTMLInputElement).checked, page: 1 })" />
            {{ t('pivot.subtree') }}
          </label>
        </template>
      </div>
      <div class="flex flex-wrap items-center gap-3">
        <Segmented :model-value="state.period" :options="periodOptions" :label="t('pivot.period.label')" data-test="pivot-period" @update:model-value="(p) => update({ period: p, page: 1 })" />
        <div class="flex items-center gap-1">
          <GxButton size="sm" :aria-label="t('pivot.prev', { period: periodName })" data-test="pivot-prev" @click="step(-1)"><GxIcon name="chevronLeft" /></GxButton>
          <span class="min-w-[180px] px-2 text-center text-body tabular-nums text-fg" data-test="pivot-window">{{ windowText }}</span>
          <GxButton size="sm" :aria-label="t('pivot.next', { period: periodName })" :disabled="atToday" data-test="pivot-next" @click="step(1)"><GxIcon name="chevronRight" /></GxButton>
          <GxButton size="sm" :disabled="atToday" data-test="pivot-today" @click="update({ date: today, page: 1 })">{{ t('pivot.current', { period: periodName }) }}</GxButton>
        </div>
        <span v-if="compareText" class="text-caption text-fg-muted" data-test="pivot-compare">{{ compareText }}</span>
      </div>
      <nav class="flex flex-wrap items-center gap-1 text-body" :aria-label="t('pivot.path.label')" data-test="pivot-path">
        <button type="button" class="gx-link" :class="state.path.length === 0 && 'font-semibold text-fg'" data-test="pivot-crumb" @click="back(0)">{{ t('pivot.path.root') }}</button>
        <template v-for="(s, i) in state.path" :key="s.dim">
          <GxIcon name="chevronRight" class="text-fg-muted" />
          <button type="button" class="gx-link max-w-[240px] truncate" :title="stepLabel(s)" data-test="pivot-crumb" @click="back(i + 1)">{{ stepLabel(s) }}</button>
        </template>
      </nav>
      <div class="flex flex-wrap items-center gap-3">
        <Segmented :model-value="state.dim" :options="dimOptions" :label="t('pivot.dim.label')" data-test="pivot-dim" @update:model-value="(d) => update({ dim: d, page: 1 })" />
        <span class="text-caption text-fg-muted" data-test="pivot-hint">{{ drillHint }}</span>
      </div>
    </section>

    <section class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4" data-test="pivot-stats">
      <template v-if="!data">
        <div v-for="i in 4" :key="i" class="flex h-[74px] items-center gap-3 rounded-lg border border-border bg-surface p-4"><GxSkeleton height="20px" width="60%" /></div>
      </template>
      <template v-else>
        <GxStatCard plain :title="t('pivot.stats.requests')" :value="formatNumber(data.totals.requests)" v-bind="changeOf(data.totals.requests, data.prev_totals.requests)" />
        <GxStatCard plain :title="t('pivot.stats.tokens')" :value="formatCompact(data.totals.total_tokens)" v-bind="changeOf(data.totals.total_tokens, data.prev_totals.total_tokens)" />
        <GxStatCard plain :title="t('pivot.stats.cost')" :value="formatMoney(data.totals.cost, 2)" v-bind="changeOf(data.totals.cost, data.prev_totals.cost)" />
        <GxStatCard plain :title="t('pivot.stats.rows', { dim: t(`pivot.dim.${state.dim}`) })" :value="formatNumber(data.total)" />
      </template>
    </section>

    <section class="overflow-hidden rounded-lg border border-border bg-surface" data-test="pivot-table-card" :data-state="loading ? 'loading' : error ? 'error' : 'ready'">
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
        <h3 class="gx-card-title">{{ t('pivot.dim.' + state.dim) }}</h3>
        <div class="flex items-center gap-2">
          <span v-if="exportNote" class="text-caption text-fg-muted" data-test="pivot-export-note">{{ exportNote }}</span>
          <GxButton size="sm" :disabled="!data || data.total === 0 || exporting" data-test="pivot-export" @click="exportCsv">
            <GxIcon name="download" />{{ exporting ? t('pivot.exporting') : t('pivot.export') }}
          </GxButton>
        </div>
      </div>
      <TableEmpty v-if="error" :error="error" data-test="pivot-error" @retry="load" />
      <GxDataTable
        v-else
        :columns="columns"
        :data="data?.items ?? []"
        :loading="loading && !data"
        row-key="key"
        server-side-sort
        :default-sort-key="state.sort"
        :default-sort-order="state.order"
        :clickable-rows="canDrill"
        :column-settings="false"
        data-test="pivot-table"
        @sort="onSort"
        @row-click="drill"
      >
        <template #cell-rank="{ row }">
          <span class="inline-flex items-center gap-1 tabular-nums">
            <span class="font-semibold text-fg">{{ row.rank }}</span>
            <span v-if="row.prev.rank === null" class="text-caption text-brand-500" :title="t('pivot.rankNew')" data-test="pivot-rank-new">NEW</span>
            <span v-else-if="row.prev.rank > row.rank" class="inline-flex items-center text-caption text-success-600" :title="t('pivot.rankUp', { n: row.prev.rank - row.rank })" data-test="pivot-rank-up"><GxIcon name="caretUp" />{{ row.prev.rank - row.rank }}</span>
            <span v-else-if="row.prev.rank < row.rank" class="inline-flex items-center text-caption text-danger-500" :title="t('pivot.rankDown', { n: row.rank - row.prev.rank })" data-test="pivot-rank-down"><GxIcon name="caretDown" />{{ row.rank - row.prev.rank }}</span>
            <span v-else class="text-caption text-fg-muted" :title="t('pivot.rankSame')">–</span>
          </span>
        </template>
        <template #cell-name="{ row }">
          <div class="flex min-w-0 flex-col">
            <span class="flex min-w-0 items-center gap-2">
              <span class="truncate font-medium text-fg" :title="nameOf(row)" data-test="pivot-name">{{ nameOf(row) }}</span>
              <GxTag v-if="row.deleted" tone="danger">{{ t('pivot.deleted') }}</GxTag>
            </span>
            <span v-if="subOf(row)" class="truncate text-caption text-fg-muted" :title="subOf(row)">{{ subOf(row) }}</span>
          </div>
        </template>
        <template #cell-requests="{ row }"><span class="tabular-nums">{{ formatNumber(row.requests) }}</span></template>
        <template #cell-input_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.input_tokens) }}</span></template>
        <template #cell-output_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.output_tokens) }}</span></template>
        <template #cell-cache_read_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.cache_read_tokens) }}</span></template>
        <template #cell-total_tokens="{ row }"><span class="tabular-nums font-medium">{{ formatNumber(row.total_tokens) }}</span></template>
        <template #cell-share="{ row }">
          <span class="flex items-center gap-2">
            <span class="h-1.5 w-16 overflow-hidden rounded-full bg-ink-100" aria-hidden="true"><span class="block h-full rounded-full bg-brand-500" :style="{ width: `${Math.min(100, row.token_share * 100)}%` }"></span></span>
            <span class="tabular-nums text-caption">{{ percent(row.token_share) }}</span>
          </span>
        </template>
        <template #cell-cost="{ row }"><span class="tabular-nums">{{ formatMoney(row.cost, 4) }}</span></template>
        <template #cell-change="{ row }">
          <span :class="['tabular-nums', changeClass(row)]" data-test="pivot-change">{{ changeText(row) }}</span>
        </template>
      </GxDataTable>
      <div v-if="data && data.total > pageSize" class="border-t border-border px-4 py-3">
        <GxPagination :total="data.total" :page="state.page" :page-size="pageSize" :show-page-size-selector="false" @update:page="(p: number) => update({ page: p })" />
      </div>
    </section>
    <p v-if="state.dim === 'team' || state.path.some((s) => s.dim === 'team')" class="text-caption text-fg-muted" data-test="pivot-team-note">{{ t('pivot.teamNote') }}</p>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { getPlatformPivot, getTeamPivot, PIVOT_EXPORT_ROWS, type PivotDim, type PivotItem, type PivotQuery, type PivotSortBy, type UsagePivot } from '@/api/usagePivot'
import { GxButton, GxDataTable, GxPagination, GxSkeleton, GxStatCard, GxTag, type Column } from '@/components/base'
import { formatCompact, formatMoney, formatNumber, Page, Segmented, TableEmpty, TeamPicker } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import { csvText, downloadText } from '@/utils/exportFile'
import { getZone } from '@/utils/serverZone'
import { dayText } from '@/utils/zoned'
import { useServerZone } from '@/views/dashboard/useServerZone'
import { pathFilter, percentChange, readState, remainingDims, shiftDate, writeState, type CalendarPeriod, type PivotScope, type PivotState, type PivotStep } from './pivotState'

/**
 * 用量透视 (docs/gatex/design/usage-pivot.md): the usage of a calendar day, week or month grouped by model, team,
 * user or API key, each row with its rank and the change from the period before. A click on a row drills down: the
 * row joins the path (a filter) and the next dimension is listed; the path's steps lead back. The platform
 * administrator reads the whole platform or any team; a team administrator their own teams. Everything is in the
 * address (pivotState.ts).
 */
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()
const teams = useTeamScope()
const { ready } = useServerZone()
const pageSize = 20

const today = computed(() => (ready.value ? dayText(Date.now(), getZone()) : dayText(Date.now(), 'UTC')))
const state = computed<PivotState>(() => readState(route.query, { platform: session.isPlatformAdmin, ownTeam: session.member?.team.id ?? 0, today: today.value }))

function update(patch: Partial<PivotState>): void {
  void router.replace({ query: writeState({ ...state.value, ...patch }) })
}

const scopeOptions = computed(() => [
  { value: 'all' as PivotScope, label: t('pivot.scope.all') },
  { value: 'team' as PivotScope, label: t('pivot.scope.team') }
])
const periodOptions = computed(() => (['day', 'week', 'month'] as CalendarPeriod[]).map((p) => ({ value: p, label: t(`pivot.period.${p}`) })))
const periodName = computed(() => t(`pivot.period.${state.value.period}`))
const dimOptions = computed(() => remainingDims(state.value.path).map((d) => ({ value: d, label: t(`pivot.dim.${d}`) })))

function setScope(s: PivotScope): void {
  update({ scope: s, path: [], page: 1 })
}
function step(n: number): void {
  const next = shiftDate(state.value.date, state.value.period, n)
  update({ date: next > today.value ? today.value : next, page: 1 })
}

/** The steps a click adds: none left after this one, no drill-down. */
const nextDims = (dim: PivotDim): PivotDim[] => remainingDims([...state.value.path, { dim, key: '', label: '' }])
const canDrill = computed(() => nextDims(state.value.dim).length > 0)
const drillHint = computed(() => (canDrill.value ? t('pivot.drillHint', { dim: t(`pivot.dim.${nextDims(state.value.dim)[0]}`) }) : t('pivot.noDrill')))

function drill(row: PivotItem): void {
  const s = state.value
  const left = nextDims(s.dim)
  if (left.length === 0) return
  update({ path: [...s.path, { dim: s.dim, key: row.key, label: nameOf(row) }], dim: left[0], page: 1 })
}
/** Back to the listing of step `i` (0: the top). */
function back(i: number): void {
  const s = state.value
  if (i >= s.path.length + 1) return
  const dim = i < s.path.length ? s.path[i].dim : s.dim
  update({ path: s.path.slice(0, i), dim, page: 1 })
}
const stepLabel = (s: PivotStep): string => t('pivot.path.step', { dim: t(`pivot.dim.${s.dim}`), label: s.label || (s.dim === 'team' && s.key === '0' ? t('pivot.unassigned') : `#${s.key}`) })

function nameOf(row: PivotItem): string {
  if (row.name) return row.name
  if (state.value.dim === 'team' && row.key === '0') return t('pivot.unassigned')
  return row.detail || `#${row.key}`
}
function subOf(row: PivotItem): string {
  const parts: string[] = []
  if (row.detail && row.detail !== nameOf(row)) parts.push(row.detail)
  if (state.value.dim === 'api_key' && row.owner_email) parts.push(row.owner_email)
  if ((state.value.dim === 'api_key' || state.value.dim === 'user') && row.team_name) parts.push(row.team_name)
  return parts.join(' · ')
}

const columns = computed<Column[]>(() => {
  const num = (key: string, label: string, sortable = true): Column => ({ key, label, sortable, firstSort: 'desc', class: 'text-right' })
  return [
    { key: 'rank', label: t('pivot.col.rank'), width: 96 },
    { key: 'name', label: t(`pivot.dim.${state.value.dim}`), width: 280 },
    num('requests', t('pivot.col.requests')),
    num('input_tokens', t('pivot.col.input')),
    num('output_tokens', t('pivot.col.output')),
    num('cache_read_tokens', t('pivot.col.cacheRead')),
    num('total_tokens', t('pivot.col.tokens')),
    { key: 'share', label: t('pivot.col.share'), width: 150 },
    num('cost', t('pivot.col.cost')),
    { ...num('change', t('pivot.col.change'), false), help: t('pivot.changeHelp') }
  ]
})
function onSort(key: string, order: 'asc' | 'desc'): void {
  update({ sort: key as PivotSortBy, order, page: 1 })
}

const percent = (v: number): string => `${(v * 100).toFixed(v >= 0.1 || v === 0 ? 1 : 2)}%`
function changeOf(now: number, prev: number): { change?: number; changeType?: 'up' | 'down' | 'neutral' } {
  const c = percentChange(now, prev)
  if (c === null) return {}
  return { change: c, changeType: c > 0 ? 'up' : c < 0 ? 'down' : 'neutral' }
}
function changeText(row: PivotItem): string {
  const c = percentChange(row.total_tokens, row.prev.total_tokens)
  if (c === null) return '—'
  return `${c > 0 ? '+' : ''}${c}%`
}
function changeClass(row: PivotItem): string {
  const c = percentChange(row.total_tokens, row.prev.total_tokens)
  return c === null || c === 0 ? 'text-fg-muted' : c > 0 ? 'text-success-600' : 'text-danger-500'
}

// The read: one at a time, the last one wins.
const data = ref<UsagePivot | null>(null)
const loading = ref(false)
const error = ref('')
let ctrl: AbortController | null = null
let context = ''

function query(s: PivotState, page: number, size: number): PivotQuery {
  return { period: s.period, date: s.date, dim: s.dim, ...pathFilter(s.path), sort_by: s.sort, sort_order: s.order, page, page_size: size }
}
function read(q: PivotQuery, signal?: AbortSignal): Promise<UsagePivot> {
  const s = state.value
  return s.scope === 'all' ? getPlatformPivot(q, signal) : getTeamPivot(s.team, { ...q, subtree: s.subtree }, signal)
}
const readKey = computed(() => (ready.value ? JSON.stringify(writeState(state.value)) + session.isPlatformAdmin : ''))

async function load(): Promise<void> {
  const s = state.value
  if (!ready.value || (s.scope === 'team' && !s.team)) return
  // A pivot context switch (scope, team, period, date, path or dimension) must
  // not keep the previous context's rows on screen while it loads; page and
  // sort changes keep the data they belong to.
  const nextContext = JSON.stringify([s.scope, s.team, s.subtree, s.period, s.date, s.path, s.dim])
  if (nextContext !== context) data.value = null
  context = nextContext
  ctrl?.abort()
  const mine = (ctrl = new AbortController())
  loading.value = true
  error.value = ''
  try {
    const res = await read(query(s, s.page, pageSize), mine.signal)
    if (mine !== ctrl) return
    data.value = res
  } catch (e) {
    if (axios.isCancel(e) || mine !== ctrl) return
    data.value = null
    error.value = errorMessage(e)
  } finally {
    if (mine === ctrl) loading.value = false
  }
}
watch(readKey, () => void load(), { immediate: true })
onBeforeUnmount(() => ctrl?.abort())

const zoneDay = (iso: string, endExclusive = false): string => dayText(Date.parse(iso) - (endExclusive ? 1 : 0), getZone())
const windowText = computed(() => (data.value ? t('pivot.windowText', { start: zoneDay(data.value.window.start), end: zoneDay(data.value.window.end, true) }) : state.value.date))
const compareText = computed(() => (data.value ? t('pivot.compareText', { start: zoneDay(data.value.window.prev_start), end: zoneDay(data.value.window.prev_end, true) }) : ''))
const atToday = computed(() => (data.value ? Date.parse(data.value.window.end) > Date.now() : state.value.date >= today.value))

// The CSV export: one read of up to PIVOT_EXPORT_ROWS rows, in the table's order.
const exporting = ref(false)
const exportNote = ref('')
async function exportCsv(): Promise<void> {
  const s = state.value
  exporting.value = true
  exportNote.value = ''
  try {
    const res = await read(query(s, 1, PIVOT_EXPORT_ROWS))
    const head = ['rank', 'key', 'name', 'detail', 'requests', 'input', 'output', 'cacheCreation', 'cacheRead', 'tokens', 'tokenShare', 'cost', 'costShare', 'prevRank', 'prevTokens', 'prevCost'].map((k) => t(`pivot.csv.${k}`))
    const rows = res.items.map((r) => [r.rank, r.key, nameOf(r), subOf(r), r.requests, r.input_tokens, r.output_tokens, r.cache_creation_tokens, r.cache_read_tokens, r.total_tokens, r.token_share.toFixed(6), r.cost, r.cost_share.toFixed(6), r.prev.rank, r.prev.total_tokens, r.prev.cost])
    const where = s.path.map((p) => p.label || p.key).join('-')
    downloadText(`用量透视-${t(`pivot.dim.${s.dim}`)}-${zoneDay(res.window.start)}至${zoneDay(res.window.end, true)}${where ? `-${where}` : ''}.csv`, csvText([head, ...rows]))
    if (res.items.length < res.total) exportNote.value = t('pivot.exportCut', { n: res.items.length })
  } catch (e) {
    exportNote.value = errorMessage(e)
  } finally {
    exporting.value = false
  }
}
</script>
