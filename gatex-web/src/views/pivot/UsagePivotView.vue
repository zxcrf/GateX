<template>
  <Page>
    <section class="gx-card flex flex-col gap-3 p-4" data-test="pivot-controls">
      <div class="flex flex-wrap items-center gap-3">
        <h2 class="gx-card-title mr-2">{{ t('pivot.title') }}</h2>
        <Segmented v-if="session.isPlatformAdmin" :model-value="state.scope" :options="scopeOptions" :label="t('pivot.scope.label')" data-test="pivot-scope" @update:model-value="setScope" />
        <template v-if="state.scope === 'team'">
          <div class="w-56 max-w-full">
            <TeamPicker id="pivot-team" :model-value="state.team || null" :teams="teams.teams.value" :aria-label="t('pivot.team')" @update:model-value="(id) => update({ team: id ?? 0, filters: {}, page: 1 })" />
          </div>
          <label class="gx-check-label h-ctl">
            <input type="checkbox" :checked="state.subtree" class="gx-checkbox" data-test="pivot-subtree" @change="update({ subtree: ($event.target as HTMLInputElement).checked, page: 1 })" />
            {{ t('pivot.subtree') }}
          </label>
        </template>
      </div>

      <div class="flex flex-wrap items-center gap-3">
        <Segmented :model-value="state.period" :options="periodOptions" :label="t('pivot.period.label')" data-test="pivot-period" @update:model-value="setPeriod" />
        <div class="flex items-center gap-1">
          <GxButton size="sm" :aria-label="nav.prev" data-test="pivot-prev" @click="step(-1)"><GxIcon name="chevronLeft" /></GxButton>
          <span class="min-w-[180px] px-2 text-center text-body tabular-nums text-fg" data-test="pivot-window">{{ windowText }}</span>
          <GxButton size="sm" :aria-label="nav.next" :disabled="!canNext" data-test="pivot-next" @click="step(1)"><GxIcon name="chevronRight" /></GxButton>
          <GxButton size="sm" :disabled="!canNext" data-test="pivot-today" @click="stepToday">{{ nav.current }}</GxButton>
        </div>
        <template v-if="state.period === 'custom'">
          <label class="gx-form-label flex items-center gap-1 whitespace-nowrap !pb-0">
            {{ t('pivot.custom.start') }}
            <input type="date" class="gx-input h-ctl w-[150px]" :value="state.start" data-test="pivot-custom-start" @change="setCustom('start', ($event.target as HTMLInputElement).value)" />
          </label>
          <label class="gx-form-label flex items-center gap-1 whitespace-nowrap !pb-0">
            {{ t('pivot.custom.end') }}
            <input type="date" class="gx-input h-ctl w-[150px]" :value="state.end" data-test="pivot-custom-end" @change="setCustom('end', ($event.target as HTMLInputElement).value)" />
          </label>
        </template>
        <span v-if="partialText" class="text-caption text-fg-muted" data-test="pivot-cutoff">{{ partialText }}</span>
        <span v-if="compareText" class="text-caption text-fg-muted" data-test="pivot-compare">{{ compareText }}</span>
      </div>
      <p v-if="rangeProblem" class="text-caption text-danger-500" data-test="pivot-custom-problem">{{ t(rangeProblem) }}</p>

      <div class="flex flex-wrap items-center gap-2">
        <span class="text-caption text-fg-muted">{{ t('pivot.facet.label') }}</span>
        <template v-if="activeFacets.length === 0">
          <span class="text-caption text-fg-muted" data-test="pivot-facet-empty">{{ t('pivot.facet.empty') }}</span>
        </template>
        <span v-for="dim in activeFacets" :key="dim" class="inline-flex items-center gap-1 rounded border border-border px-2 py-0.5" :data-test="`pivot-chip-${dim}`">
          <span class="text-caption text-fg-muted">{{ t(`pivot.dim.${dim}`) }}：</span>
          <span class="max-w-[220px] truncate">{{ facetLabel(dim) }}</span>
          <button type="button" class="text-fg-muted hover:text-danger-500" :aria-label="t('pivot.facet.remove', { label: facetLabel(dim) })" :data-test="`pivot-chip-remove-${dim}`" @click="clearFacet(dim)">×</button>
        </span>
      </div>

      <div class="flex flex-wrap items-center gap-3">
        <Segmented v-if="dimOptions.length" :model-value="state.dim" :options="dimOptions" :label="t('pivot.dim.label')" data-test="pivot-dim" @update:model-value="(d) => update({ dim: d, page: 1 })" />
        <span v-else class="text-caption text-fg-muted" data-test="pivot-dim-empty">{{ t('pivot.facet.noMore') }}</span>
        <div class="w-56 max-w-full">
          <GxSearchInput :model-value="qDraft" :placeholder="t('pivot.search.placeholder', { dim: t(`pivot.dim.${state.dim}`) })" :debounce-ms="250" data-test="pivot-q" @update:model-value="(v) => (qDraft = v)" @search="commitQ" />
        </div>
        <Segmented :model-value="state.presence" :options="presenceOptions" :label="t('pivot.presence.label')" data-test="pivot-presence" @update:model-value="(p) => update({ presence: p, page: 1 })" />
        <span class="text-caption text-fg-muted" data-test="pivot-hint">{{ drillHint }}</span>
      </div>
    </section>

    <section class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4" data-test="pivot-stats">
      <template v-if="!data">
        <div v-for="i in 4" :key="i" class="flex h-[74px] items-center gap-3 rounded-lg border border-border bg-surface p-4"><GxSkeleton height="20px" width="60%" /></div>
      </template>
      <template v-else>
        <GxStatCard plain :title="t('pivot.stats.requests')" :value="formatNumber(data.totals.requests)" v-bind="changeOf(data.totals.requests, data.prev_totals.requests)" data-test="pivot-stat-requests" />
        <GxStatCard plain :title="t('pivot.stats.tokens')" :value="formatCompact(data.totals.total_tokens)" v-bind="changeOf(data.totals.total_tokens, data.prev_totals.total_tokens)" data-test="pivot-stat-tokens" />
        <GxStatCard v-if="!zeroCost" plain :title="t('pivot.stats.cost')" :value="formatMoney(data.totals.cost, 2)" v-bind="changeOf(data.totals.cost, data.prev_totals.cost)" data-test="pivot-stat-cost" />
        <GxStatCard plain :title="t('pivot.stats.rows', { dim: t(`pivot.dim.${state.dim}`) })" :value="formatNumber(data.total)" data-test="pivot-stat-rows" />
      </template>
    </section>

    <section class="overflow-hidden rounded-lg border border-border bg-surface" data-test="pivot-table-card" :data-state="loading ? 'loading' : error ? 'error' : 'ready'">
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
        <h3 class="gx-card-title">{{ t('pivot.dim.' + state.dim) }}</h3>
        <div class="flex flex-wrap items-center gap-2">
          <span v-if="exportNote" class="text-caption text-fg-muted" data-test="pivot-export-note">{{ exportNote }}</span>
          <span v-if="exporting" class="text-caption text-fg-muted" data-test="pivot-export-progress">{{ progressText }}</span>
          <GxButton v-if="exporting" size="sm" data-test="pivot-export-cancel" @click="cancelExport">{{ t('pivot.exportCancel') }}</GxButton>
          <GxButton size="sm" :disabled="!data || data.total === 0 || exporting" data-test="pivot-export" @click="exportCsv">
            <GxIcon name="download" />{{ exporting ? t('pivot.exporting') : t('pivot.export') }}
          </GxButton>
        </div>
      </div>
      <p v-if="state.presence === 'dropped'" class="border-b border-border px-4 py-2 text-caption text-fg-muted" data-test="pivot-dropped-note">{{ t('pivot.droppedNote') }}</p>
      <TableEmpty v-if="error" :error="error" data-test="pivot-error" @retry="load" />
      <GxDataTable
        v-else
        :columns="columns"
        :data="data?.items ?? []"
        :loading="loading && !data"
        row-key="key"
        server-side-sort
        :default-sort-key="tableSort"
        :default-sort-order="state.order"
        :clickable-rows="canDrill"
        :column-settings="true"
        data-test="pivot-table"
        @sort="onSort"
        @row-click="onRowClick"
      >
        <template #cell-rank="{ row }">
          <span v-if="row.dropped" class="text-fg-muted" :title="row.prev.rank === null ? t('pivot.rankDropped') : t('pivot.rankDroppedAt', { n: row.prev.rank })" data-test="pivot-rank-dropped">—</span>
          <span v-else class="inline-flex items-center gap-1 tabular-nums">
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
              <GxTag v-if="row.dropped" tone="neutral" data-test="pivot-dropped-tag">{{ t('pivot.dropped') }}</GxTag>
              <GxTag v-if="row.deleted" tone="danger">{{ t('pivot.deleted') }}</GxTag>
            </span>
            <span v-if="subOf(row)" class="truncate text-caption text-fg-muted" :title="subOf(row)">{{ subOf(row) }}</span>
          </div>
        </template>
        <template #cell-requests="{ row }"><span class="tabular-nums">{{ formatNumber(row.requests) }}</span></template>
        <template #cell-total_input_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.total_input_tokens) }}</span></template>
        <template #cell-input_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.input_tokens) }}</span></template>
        <template #cell-cache_creation_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.cache_creation_tokens) }}</span></template>
        <template #cell-cache_read_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.cache_read_tokens) }}</span></template>
        <template #cell-output_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.output_tokens) }}</span></template>
        <template #cell-total_tokens="{ row }"><span class="tabular-nums font-medium">{{ formatNumber(row.total_tokens) }}</span></template>
        <template #cell-share="{ row }">
          <span class="flex items-center gap-2">
            <span class="h-1.5 w-16 overflow-hidden rounded-full bg-ink-100" aria-hidden="true"><span class="block h-full rounded-full bg-brand-500" :style="{ width: `${Math.min(100, shareOf(row) * 100)}%` }"></span></span>
            <span class="tabular-nums text-caption" data-test="pivot-share">{{ percent(shareOf(row)) }}</span>
          </span>
        </template>
        <template #cell-change="{ row }">
          <span class="flex flex-col items-end tabular-nums" data-test="pivot-change">
            <span :class="deltaClass(row)" data-test="pivot-change-delta">{{ deltaText(row) }}</span>
            <span v-if="percentText(row)" class="text-caption" :class="percentClass(row)" data-test="pivot-change-percent">{{ percentText(row) }}</span>
          </span>
        </template>
        <template #cell-cost="{ row }"><span class="tabular-nums">{{ formatMoney(row.cost, 4) }}</span></template>
        <template #cell-cost_per_million_tokens="{ row }"><span class="tabular-nums">{{ ratioText(row.cost_per_million_tokens, 4) }}</span></template>
        <template #cell-context_reuse_rate="{ row }"><span class="tabular-nums">{{ rateText(row.context_reuse_rate) }}</span></template>
        <template #cell-avg_tokens_per_request="{ row }"><span class="tabular-nums">{{ ratioText(row.avg_tokens_per_request, 1) }}</span></template>
        <template #cell-contribution="{ row }">
          <span class="tabular-nums" data-test="pivot-contribution">{{ contributionText(row) }}</span>
        </template>
        <template #cell-actions="{ row }">
          <div class="flex items-center gap-0.5 whitespace-nowrap" @click.stop>
            <GxDropdown align="right" :min-width="180">
              <template #trigger="{ triggerAttrs }">
                <button type="button" class="inline-flex h-7 w-7 items-center justify-center rounded-md text-fg-muted hover:bg-surface-2 hover:text-fg" :aria-label="t('pivot.row.actions')" data-test="pivot-row-more" v-bind="triggerAttrs">
                  <GxIcon name="moreHorizontal" size="15px" />
                </button>
              </template>
              <GxDropdownItem v-for="next in rowDims(row)" :key="next" :disabled="!canDrillRow(row)" :title="!canDrillRow(row) ? t('pivot.drillBlocked.dropped') : undefined" :data-test="`pivot-drill-${next}`" @click="drill(row, state.dim, next)">
                {{ t('pivot.row.drillTo', { dim: t(`pivot.dim.${next}`) }) }}
              </GxDropdownItem>
              <div role="separator" class="my-1 h-px bg-border"></div>
              <GxDropdownItem :disabled="!!drillBlock(row)" :title="drillBlock(row) ? t(String(drillBlock(row))) : undefined" data-test="pivot-row-calls" @click="openCalls(row)">
                {{ t('pivot.row.calls') }}
              </GxDropdownItem>
            </GxDropdown>
          </div>
        </template>
      </GxDataTable>
      <div v-if="data && data.total > pageSize" class="border-t border-border px-4 py-3">
        <GxPagination :total="data.total" :page="state.page" :page-size="pageSize" :show-page-size-selector="false" @update:page="(p: number) => update({ page: p })" />
      </div>
    </section>
    <p v-if="state.dim === 'team' || state.filters.team !== undefined" class="text-caption text-fg-muted" data-test="pivot-team-note">{{ t('pivot.teamNote') }}</p>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { getPlatformPivot, getTeamPivot, PIVOT_EXPORT_ROWS, PIVOT_QUERY_MAX, type PivotDim, type PivotItem, type PivotPresence, type PivotQuery, type PivotSortBy, type UsagePivot } from '@/api/usagePivot'
import { GxButton, GxDataTable, GxDropdown, GxDropdownItem, GxPagination, GxSearchInput, GxSkeleton, GxStatCard, GxTag, type Column } from '@/components/base'
import { decodeEntities, formatCompact, formatMoney, formatNumber, Page, Segmented, TableEmpty, TeamPicker } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import { getZone } from '@/utils/serverZone'
import { browserZone, dayText, wallOf } from '@/utils/zoned'
import { useServerZone } from '@/views/dashboard/useServerZone'
import { wallSeconds } from '@/views/usage/usageFilters'
import { pivotCsv, pivotFileName, readPivotExport, savePivotCsv, signature, exportTruncated, type PivotExportProgress } from './pivotExport'
import {
  addDays,
  COST_SORTS,
  customRangeProblem,
  FACET_PARAM,
  fallbackSort,
  familyDelta,
  isDeltaSort,
  percentChange,
  presenceForSort,
  queryOf,
  rangeDays,
  readState,
  remainingDims,
  shiftDate,
  sortFamily,
  writeState,
  zeroCostWindow,
  type PivotFacets,
  type PivotScope,
  type PivotState
} from './pivotState'

/**
 * 用量透视 (docs/gatex/design/usage-pivot.md): the usage of a window grouped by one of six dimensions and narrowed by
 * any combination of the others, each row with its place in the window before, its deltas and its contribution. The
 * facets are independent (pivotState.ts): a click on a row drills into another dimension, a chip takes one facet back,
 * a facet can be set without ever drilling. The platform administrator reads the whole platform or any team; a team
 * administrator their own teams. Everything is in the address.
 */
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()
const teams = useTeamScope()
const { ready } = useServerZone()
const pageSize = 20

/** Today in the zone the page reads in: the UTC fallback until the server's zone is known (the read waits for it). */
const today = computed(() => (ready.value ? dayText(Date.now(), getZone()) : dayText(Date.now(), 'UTC')))
const state = computed<PivotState>(() => readState(route.query, { platform: session.isPlatformAdmin, ownTeam: session.member?.team.id ?? 0, today: today.value }))

function update(patch: Partial<PivotState>): void {
  void router.replace({ query: writeState({ ...state.value, ...patch }) })
}

const scopeOptions = computed(() => [
  { value: 'all' as PivotScope, label: t('pivot.scope.all') },
  { value: 'team' as PivotScope, label: t('pivot.scope.team') }
])
const periodOptions = computed(() => (['day', 'week', 'month', 'custom'] as const).map((p) => ({ value: p, label: t(`pivot.period.${p}`) })))
const periodName = computed(() => t(`pivot.period.${state.value.period}`))
/** The three window steps: a calendar period is named after itself, a custom window steps by its own span. */
const nav = computed(() =>
  state.value.period === 'custom'
    ? { prev: t('pivot.custom.prev'), next: t('pivot.custom.next'), current: t('pivot.custom.current') }
    : { prev: t('pivot.prev', { period: periodName.value }), next: t('pivot.next', { period: periodName.value }), current: t('pivot.current', { period: periodName.value }) }
)
const dimOptions = computed(() => remainingDims(state.value.filters).map((d) => ({ value: d, label: t(`pivot.dim.${d}`) })))

/** The facets in force, in the dimensions' order. */
const activeFacets = computed(() => (Object.keys(state.value.filters) as PivotDim[]).sort((a, b) => dimIndex(a) - dimIndex(b)))
const dimIndex = (dim: PivotDim): number => ['model', 'team', 'app', 'user', 'api_key', 'group'].indexOf(dim)

function setScope(s: PivotScope): void {
  update({ scope: s, filters: {}, page: 1 })
}
function setPeriod(p: PivotState['period']): void {
  // A custom window opens on the week before the day the calendar period was showing.
  if (p === 'custom' && state.value.period !== 'custom') update({ period: p, start: addDays(state.value.date, -6), end: state.value.date, page: 1 })
  else update({ period: p, page: 1 })
}
function setCustom(which: 'start' | 'end', value: string): void {
  update(which === 'start' ? { start: value, page: 1 } : { end: value, page: 1 })
}
function step(n: number): void {
  const s = state.value
  if (s.period === 'custom') {
    const span = Math.max(1, rangeDays(s.start, s.end)) * n
    update({ start: addDays(s.start, span), end: addDays(s.end, span), page: 1 })
    return
  }
  const next = shiftDate(s.date, s.period, n)
  update({ date: next > today.value ? today.value : next, page: 1 })
}
function stepToday(): void {
  const s = state.value
  if (s.period === 'custom') {
    const span = Math.max(1, rangeDays(s.start, s.end))
    update({ end: today.value, start: addDays(today.value, -(span - 1)), page: 1 })
    return
  }
  update({ date: today.value, page: 1 })
}
const canNext = computed(() => (state.value.period === 'custom' ? state.value.end < today.value : state.value.date < today.value))

/** What is wrong with a custom window: the read waits while there is a problem, and the message says it inline. */
const rangeProblem = computed(() => (state.value.period === 'custom' ? customRangeProblem({ start: state.value.start, end: state.value.end, today: today.value }) : null))

function clearFacet(dim: PivotDim): void {
  const filters: PivotFacets = { ...state.value.filters }
  delete filters[dim]
  update({ filters, page: 1 })
}

/** The chip's label: the server's own when it names the facet, the label captured at the click, else the key. */
const clickedLabels = ref<Partial<Record<PivotDim, string>>>({})
function facetLabel(dim: PivotDim): string {
  const key = state.value.filters[dim]
  if (key === undefined) return ''
  const labels = data.value?.filter_labels ?? {}
  const fromServer = labels[FACET_PARAM[dim]] ?? labels[dim]
  if (fromServer) return decodeEntities(fromServer)
  if (key === '0') return dim === 'app' ? t('pivot.facet.unnamed') : dim === 'team' ? t('pivot.unassigned') : t('pivot.facet.noGroup')
  return clickedLabels.value[dim] || key
}

// The keyword: the address changes once the typing has settled.
const qDraft = ref(state.value.q)
watch(
  () => state.value.q,
  (v) => {
    if (v !== qDraft.value) qDraft.value = v
  }
)
function commitQ(value: string): void {
  const q = value.slice(0, PIVOT_QUERY_MAX)
  if (q.trim() !== state.value.q.trim()) update({ q, page: 1 })
}

const presenceOptions = computed(() => [
  { value: 'active' as PivotPresence, label: t('pivot.presence.active') },
  { value: 'all' as PivotPresence, label: t('pivot.presence.all') },
  { value: 'dropped' as PivotPresence, label: t('pivot.presence.dropped', { n: data.value?.dropped_count ?? 0 }) }
])

/** The dimensions a drill-down from `dim` still offers (its own facet taken by the clicked row). */
const nextDims = (dim: PivotDim, key = '0'): PivotDim[] => remainingDims({ ...state.value.filters, [dim]: key })
const canDrill = computed(() => nextDims(state.value.dim).length > 0)
const canDrillRow = (row: PivotItem): boolean => !row.dropped && nextDims(state.value.dim, row.key).length > 0
const drillHint = computed(() => (canDrill.value ? t('pivot.drillHint', { dim: t(`pivot.dim.${nextDims(state.value.dim)[0]}`) }) : t('pivot.noDrill')))
const rowDims = (row: PivotItem): PivotDim[] => nextDims(state.value.dim, row.key)

/** The facets a click on `row` of `dim` adds, and the dimension it lists next. */
function drill(row: PivotItem, dim: PivotDim, to?: PivotDim): void {
  if (row.dropped) return
  const filters: PivotFacets = { ...state.value.filters, [dim]: row.key }
  const left = remainingDims(filters)
  const next = to ?? left[0]
  if (!next) return
  clickedLabels.value = { ...clickedLabels.value, [dim]: nameOf(row) }
  update({ filters, dim: next, page: 1 })
}
function onRowClick(row: PivotItem): void {
  drill(row, state.value.dim)
}

// A name comes from upstream, which escapes HTML entities on write (a key's name): decode it for display.
function nameOf(row: PivotItem): string {
  if (row.name) return decodeEntities(row.name)
  if (row.key === '0') return state.value.dim === 'team' ? t('pivot.unassigned') : state.value.dim === 'app' ? t('pivot.facet.unnamed') : t('pivot.facet.noGroup')
  return decodeEntities(row.detail) || `#${row.key}`
}
function subOf(row: PivotItem): string {
  const parts: string[] = []
  const detail = decodeEntities(row.detail)
  if (detail && detail !== nameOf(row)) parts.push(detail)
  const app = decodeEntities(row.app_name ?? '')
  if (app) parts.push(app)
  if ((state.value.dim === 'api_key' || state.value.dim === 'user') && row.team_name) parts.push(row.team_name)
  return parts.join(' · ')
}

// The table's order: a change column sorts by the delta of the metric family in force.
const sort = computed(() => fallbackSort(state.value.sort, zeroCost.value))
const tableSort = computed(() => (isDeltaSort(state.value.sort) ? 'change' : sort.value))
function onSort(key: string, dir: 'asc' | 'desc'): void {
  const next = key === 'change' ? familyDelta(sortFamily(state.value.sort)) : (key as PivotSortBy)
  update({ sort: next, order: dir, presence: presenceForSort(next, state.value.presence), page: 1 })
}

const columns = computed<Column[]>(() => {
  const num = (key: string, label: string, extra: Partial<Column> = {}): Column => ({ key, label, sortable: true, firstSort: 'desc', class: 'text-right', width: 76, ...extra })
  const cols: Column[] = [
    { key: 'rank', label: t('pivot.col.rank'), width: 64 },
    { key: 'name', label: t(`pivot.dim.${state.value.dim}`), width: 168 },
    num('requests', t('pivot.col.requests'), { width: 84 }),
    num('total_input_tokens', t('pivot.col.input'), { width: 80, help: t('pivot.colHelp.input') }),
    num('input_tokens', t('pivot.col.inputUncached'), { defaultHidden: true }),
    num('cache_creation_tokens', t('pivot.col.cacheCreation'), { defaultHidden: true }),
    num('cache_read_tokens', t('pivot.col.cacheRead'), { defaultHidden: true }),
    num('output_tokens', t('pivot.col.output')),
    num('total_tokens', t('pivot.col.tokens'), { width: 96 }),
    { key: 'share', label: t('pivot.col.share'), width: 104, help: t('pivot.colHelp.share') },
    // the two lines of the change need their own width: a flexible column loses them to the
    // numbers on either side as soon as the window is narrow
    { ...num('change', t('pivot.col.change')), width: 112, help: t('pivot.colHelp.change') },
    num('context_reuse_rate', t('pivot.col.contextReuseRate'), { defaultHidden: true, help: t('pivot.colHelp.contextReuseRate') }),
    num('avg_tokens_per_request', t('pivot.col.avgTokensPerRequest'), { defaultHidden: true }),
    num('cost_per_million_tokens', t('pivot.col.costPer1m'), { defaultHidden: true, help: t('pivot.colHelp.costPer1m') }),
    num('contribution', t('pivot.col.contribution'), { defaultHidden: true, help: t('pivot.colHelp.contribution'), sortable: false }),
    { key: 'actions', label: t('pivot.col.actions'), width: 72 }
  ]
  // the spend sits with the token figures it is derived from
  cols.splice(9, 0, num('cost', t('pivot.col.cost')))
  return zeroCost.value ? cols.filter((c) => c.key !== 'cost' && c.key !== 'cost_per_million_tokens') : cols
})

const percent = (v: number): string => `${(v * 100).toFixed(v >= 0.1 || v === 0 ? 1 : 2)}%`
const shareOf = (row: PivotItem): number => (sortFamily(sort.value) === 'requests' ? row.request_share : sortFamily(sort.value) === 'cost' ? row.cost_share : row.token_share)
const changeOf = (now: number, prev: number): { change?: number; changeType?: 'up' | 'down' | 'neutral' } => {
  const c = percentChange(now, prev)
  if (c === null) return {}
  return { change: c, changeType: c > 0 ? 'up' : c < 0 ? 'down' : 'neutral' }
}
/** The row's change in the metric family of the order: the absolute delta, and its percent when there was a base. */
const rowDelta = (row: PivotItem): number => {
  const family = sortFamily(sort.value)
  return family === 'requests' ? row.delta_requests : family === 'cost' ? row.delta_cost : row.delta_tokens
}
const rowPercent = (row: PivotItem): number | null => {
  const family = sortFamily(sort.value)
  const now = family === 'requests' ? row.requests : family === 'cost' ? row.cost : row.total_tokens
  const prev = family === 'requests' ? row.prev.requests : family === 'cost' ? row.prev.cost : row.prev.total_tokens
  return percentChange(now, prev)
}
const signed = (v: number): string => (v > 0 ? '+' : '')
/** The delta in the family's own unit: `+1,204` requests, `+12.4M` tokens, `-¥12.34`. Shown even with no percentage (a NEW row). */
function deltaText(row: PivotItem): string {
  const family = sortFamily(sort.value)
  const d = rowDelta(row)
  const text = family === 'cost' ? formatMoney(d, 2) : family === 'requests' ? formatNumber(d) : formatCompact(d)
  return `${signed(d)}${text}`
}
function percentText(row: PivotItem): string {
  const p = rowPercent(row)
  return p === null ? '' : `${signed(p)}${p}%`
}
const toneOf = (v: number): string => (v === 0 ? 'text-fg-muted' : v > 0 ? 'text-success-600' : 'text-danger-500')
const deltaClass = (row: PivotItem): string => toneOf(rowDelta(row))
const percentClass = (row: PivotItem): string => toneOf(rowPercent(row) ?? 0)
const ratioText = (v: number | null, digits: number): string => (v === null ? '—' : formatNumber(Math.round(v * 10 ** digits) / 10 ** digits))
const rateText = (v: number | null): string => (v === null ? '—' : percent(v))
const contributionText = (row: PivotItem): string => {
  const c = sortFamily(sort.value) === 'cost' ? row.cost_contribution : row.token_contribution
  return c === null ? '—' : `${c > 0 ? '+' : ''}${percent(c)}`
}

// The read: one at a time, the last one wins.
const data = ref<UsagePivot | null>(null)
const loading = ref(false)
const error = ref('')
let ctrl: AbortController | null = null
let context = ''
const zeroCost = computed(() => (data.value ? zeroCostWindow(data.value.totals.cost, data.value.prev_totals.cost) : false))

function read(q: PivotQuery, signal?: AbortSignal): Promise<UsagePivot> {
  const s = state.value
  return s.scope === 'all' ? getPlatformPivot(q, signal) : getTeamPivot(s.team, { ...q, subtree: s.subtree }, signal)
}
const readKey = computed(() => (ready.value ? JSON.stringify(writeState(state.value)) + session.isPlatformAdmin + String(rangeProblem.value) : ''))

async function load(): Promise<void> {
  const s = state.value
  if (!ready.value || rangeProblem.value || (s.scope === 'team' && !s.team)) return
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
    const res = await read(queryOf({ ...s, sort: sort.value }, s.page, pageSize), mine.signal)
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
// Nothing was billed in either window: the cost column has nothing to order by, so the address falls back to tokens.
watch(zeroCost, (zero) => {
  if (zero && COST_SORTS.includes(state.value.sort)) update({ sort: 'total_tokens', page: 1 })
})
onBeforeUnmount(() => {
  ctrl?.abort()
  exportCtrl?.abort()
})

const zoneDay = (iso: string, endExclusive = false): string => dayText(Date.parse(iso) - (endExclusive ? 1 : 0), getZone())
const windowText = computed(() => (data.value ? t('pivot.windowText', { start: zoneDay(data.value.window.start), end: zoneDay(data.value.window.end, true) }) : state.value.period === 'custom' ? t('pivot.windowText', { start: state.value.start, end: state.value.end }) : state.value.date))
/** A window still running is cut at a snapshot: the table says when. */
const partialText = computed(() => {
  const w = data.value?.window
  if (!w?.is_partial) return ''
  const at = wallOf(Date.parse(w.effective_end), getZone())
  return t('pivot.windowPartial', { time: `${String(at.h).padStart(2, '0')}:${String(at.mi).padStart(2, '0')}` })
})
const compareText = computed(() => {
  const w = data.value?.window
  if (!w) return ''
  return w.is_partial
    ? t('pivot.compareTextPartial', { start: zoneDay(w.prev_start), end: zoneDay(w.prev_effective_end, true) })
    : t('pivot.compareText', { start: zoneDay(w.prev_start), end: zoneDay(w.prev_end, true) })
})

// 调用明细: the same facets where the call list can express them 1:1, else the action says why not.
function drillBlock(row: PivotItem): string | null {
  const s = state.value
  if (row.dropped) return 'pivot.drillBlocked.dropped'
  // any application facet, the row's own included: the call list has no such dimension
  if (s.dim === 'app' || s.filters.app !== undefined) return 'pivot.drillBlocked.app'
  if ((s.dim === 'team' ? row.key : s.filters.team) === '0') return 'pivot.drillBlocked.unassigned'
  if ((s.dim === 'group' ? row.key : s.filters.group) === '0') return 'pivot.drillBlocked.noGroup'
  if (s.scope === 'team') {
    // the team call list has no group filter: neither a group row nor an active group facet can be carried over
    if (s.dim === 'group') return 'pivot.drillBlocked.teamGroup'
    if (s.filters.group !== undefined) return 'pivot.drillBlocked.teamGroupFacet'
    // a person is narrowed by the member, which only a user row (and a key row, whose owner it is) gives: any other
    // listing would drop the user condition silently
    if (s.filters.user !== undefined && s.dim !== 'user' && s.dim !== 'api_key') return 'pivot.drillBlocked.teamUserFacet'
    // only a user row needs the member; a model or a key row is expressible as it is
    if (s.dim === 'user' && !row.member_id) return 'pivot.drillBlocked.noMember'
  }
  return null
}
/** The call list on a row: the platform list by instants, a team's by whole days; both narrowed by the same facets. */
function callTarget(row: PivotItem): { path: string; query: Record<string, string> } | null {
  const d = data.value
  if (!d || drillBlock(row)) return null
  const s = state.value
  const facets: PivotFacets = { ...s.filters, [s.dim]: row.key }
  const start = Date.parse(d.window.start)
  const last = Date.parse(d.window.effective_end) - 1000
  if (s.scope === 'team') {
    // a team row is that team itself, a narrowed page its facet's team: neither is the page's subtree
    const team = s.dim === 'team' ? row.key : (s.filters.team ?? String(s.team))
    const query: Record<string, string> = { team, range_from: dayText(start, browserZone()), range_to: dayText(last, browserZone()) }
    if (s.dim !== 'team' && s.filters.team === undefined && s.subtree) query.subtree = '1'
    if (facets.model) query.model = facets.model
    if (facets.api_key) query.key = facets.api_key
    if (s.dim === 'user' && row.member_id) query.member = String(row.member_id)
    return { path: '/usage/team', query }
  }
  const query: Record<string, string> = { time_from: wallSeconds(new Date(start)), time_to: wallSeconds(new Date(last)) }
  if (facets.model) query.model = facets.model
  if (facets.team && facets.team !== '0') query.team = facets.team
  if (facets.user) query.user = facets.user
  if (facets.api_key) query.key = facets.api_key
  if (facets.group && facets.group !== '0') query.group = facets.group
  return { path: '/usage/all', query }
}
function openCalls(row: PivotItem): void {
  const target = callTarget(row)
  if (target) void router.push(target)
}

// The CSV export: the whole filtered set, one page (pivotExport.ts).
const exporting = ref(false)
const exportProgress = ref<PivotExportProgress>({ rows: 0, total: null, wait: 0 })
const exportNote = ref('')
let exportCtrl: AbortController | null = null
const progressText = computed(() =>
  exportProgress.value.total === null ? t('pivot.exportProgressNoTotal', { done: formatNumber(exportProgress.value.rows) }) : t('pivot.exportProgress', { done: formatNumber(exportProgress.value.rows), total: formatNumber(exportProgress.value.total) })
)
const exportSig = computed(() => signature(state.value))

async function exportCsv(): Promise<void> {
  const s = state.value
  if (!data.value || data.value.total === 0 || exporting.value) return
  const mine = (exportCtrl = new AbortController())
  exporting.value = true
  exportNote.value = ''
  exportProgress.value = { rows: 0, total: null, wait: 0 }
  try {
    const res = await readPivotExport((q, signal) => read(q, signal), queryOf({ ...s, sort: sort.value }, 1, PIVOT_EXPORT_ROWS), {
      signal: mine.signal,
      onProgress: (p) => {
        if (mine === exportCtrl) exportProgress.value = p
      },
      onWait: (seconds: number) => {
        // a 0 says the wait is over and the retry is on its way: the countdown goes with it
        if (mine === exportCtrl) exportNote.value = seconds > 0 ? t('pivot.exportWaiting', { n: seconds }) : ''
      }
    })
    if (mine !== exportCtrl) return
    savePivotCsv(pivotFileName(s, res, activeFacets.value.map((d) => facetLabel(d))), pivotCsv(res))
    exportNote.value = exportTruncated(res) ? t('pivot.exportTruncated', { n: res.items.length }) : ''
  } catch (e) {
    exportNote.value = mine.signal.aborted ? t('pivot.exportCancelled') : t('pivot.exportFailed', { message: errorMessage(e) })
  } finally {
    if (mine === exportCtrl) {
      exporting.value = false
      exportCtrl = null
    }
  }
}
function cancelExport(): void {
  exportCtrl?.abort()
}
// The export was made for one view: the address moving under it ends it (the page's paging does not).
watch(exportSig, () => {
  if (exporting.value) cancelExport()
})
</script>
