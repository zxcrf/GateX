<template>
  <!--
    数据透视 v2 (Issue 162): a 5-dim multi-level tree read one level at a time (backend usage/business_pivot.go), crossed
    with one optional column dimension (business_pivot_matrix.go) to make a 2D heat matrix. Without a column dimension it
    is the multi-metric tree. Rows expand by their exact parent `filter`; a child row reuses the root header's `col_keys`
    so its cells line up with the header. Names follow the page's 脱敏 switch, the money column follows the zero-billing
    rule, and every figure goes through the shared formatters.
  -->
  <div data-test="board-pivot">
    <div class="flex flex-wrap items-center gap-x-3 gap-y-2 pb-3" data-test="pivot-presets">
      <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.presetLabel') }}</span>
      <Segmented :model-value="currentPreset" :options="presetOptions" :label="t('businessBoard.pivot.presetLabel')" @update:model-value="applyPreset" />
      <span v-if="!currentPreset" class="text-caption text-fg-muted" data-test="pivot-custom">{{ t('businessBoard.pivot.preset.custom') }}</span>
      <div class="ml-auto flex flex-wrap items-center gap-1">
        <GxButton v-if="dims.length > 1" size="sm" variant="text" :disabled="!root.result" :title="t('businessBoard.pivot.expandFirstTitle')" data-test="pivot-expand-first" @click="expandFirst">{{ t('businessBoard.pivot.expandFirst') }}</GxButton>
        <GxButton v-if="dims.length > 1" size="sm" variant="text" :disabled="!root.result" data-test="pivot-collapse-all" @click="collapseAll">{{ t('businessBoard.pivot.collapseAll') }}</GxButton>
        <GxButton size="sm" variant="default" :disabled="!root.result" data-test="pivot-export" @click="exportCsv">{{ t('businessBoard.pivot.export') }}</GxButton>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-md border border-border bg-ink-50 px-2.5 py-1.5" data-test="pivot-config">
      <div class="flex flex-wrap items-center gap-1" data-test="pivot-dims">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.rowLabel') }}</span>
        <template v-for="(dim, i) in dims" :key="dim">
          <span class="inline-flex items-center gap-1 rounded bg-surface px-1.5 py-0.5 text-caption shadow-sm" data-test="pivot-dim-chip" :data-dim="dim">
            <span class="font-medium text-fg">{{ dimLabel(dim) }}</span>
            <span class="text-fg-muted" data-test="pivot-dim-level">{{ i + 1 }}</span>
            <button type="button" class="text-fg-muted hover:text-fg disabled:opacity-30" :disabled="i === 0" :title="t('businessBoard.pivot.left')" :aria-label="t('businessBoard.pivot.left')" data-test="pivot-dim-left" @click="move(i, -1)">←</button>
            <button type="button" class="text-fg-muted hover:text-fg disabled:opacity-30" :disabled="i === dims.length - 1" :title="t('businessBoard.pivot.right')" :aria-label="t('businessBoard.pivot.right')" data-test="pivot-dim-right" @click="move(i, 1)">→</button>
            <button type="button" class="text-fg-muted hover:text-danger disabled:opacity-30" :disabled="dims.length <= 1" :title="t('businessBoard.pivot.remove')" :aria-label="t('businessBoard.pivot.remove')" data-test="pivot-dim-remove" @click="removeDim(i)">×</button>
          </span>
        </template>
        <span v-if="addable.length > 0" class="inline-flex flex-wrap items-center gap-1" data-test="pivot-add">
          <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.add') }}</span>
          <GxButton v-for="dim in addable" :key="dim" size="sm" variant="text" :data-dim="dim" data-test="pivot-add-dim" @click="addDim(dim)">+ {{ dimLabel(dim) }}</GxButton>
        </span>
        <span v-else class="text-caption text-fg-muted" data-test="pivot-add-hint">{{ t('businessBoard.pivot.addHint') }}</span>
      </div>

      <div class="flex flex-wrap items-center gap-2" data-test="pivot-coldim">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.columnLabel') }}</span>
        <Segmented :model-value="colDim" :options="colDimOptions" :label="t('businessBoard.pivot.columnLabel')" @update:model-value="setColDim" />
      </div>

      <div v-if="colDim" class="flex flex-wrap items-center gap-2" data-test="pivot-metric">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.metricLabel') }}</span>
        <Segmented :model-value="metric" :options="metricOptions" :label="t('businessBoard.pivot.metricLabel')" @update:model-value="metric = $event" />
      </div>
    </div>

    <div class="mt-3">
      <GxAlert v-if="root.error" type="error" data-test="pivot-error">
        <span class="text-fg">{{ root.error }}</span>
        <template #action><GxButton size="sm" @click="loadRoot">{{ t('businessBoard.pivot.retry') }}</GxButton></template>
      </GxAlert>
      <GxSkeleton v-else-if="root.loading && !root.result" height="200px" />
      <GxEmpty v-else-if="!root.loading && nodes.length === 0" data-test="pivot-empty">{{ t('businessBoard.pivot.empty') }}</GxEmpty>

      <div v-else>
        <p v-if="root.result && root.result.totals.requests === 0" class="pb-1 text-caption text-fg-muted" data-test="pivot-zero-note">{{ t('businessBoard.pivot.zeroNote') }}</p>
        <div class="overflow-x-auto">
        <table class="gx-table gx-table-compact gx-table-plain" data-test="pivot-table" :data-mode="colDim ? 'matrix' : 'tree'">
          <thead>
            <tr>
              <th class="pivot-pin-left w-[220px] min-w-[220px] max-w-[220px]" :title="rowHeader">
                <button v-if="!colDim" type="button" class="flex w-full min-w-0 items-center gap-1" :aria-pressed="sortBy === 'label'" :title="rowHeader" data-test="pivot-sort-label" @click="toggleSort('label')">
                  <span class="min-w-0 truncate">{{ rowHeader }}</span>
                  <span v-if="sortBy === 'label'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span>
                </button>
                <span v-else class="block truncate" :title="rowHeader">{{ rowHeader }}</span>
              </th>
              <template v-if="colDim">
                <th v-for="col in columns" :key="col.key" class="text-right align-bottom" :class="columnAxis === 'day' ? 'min-w-[74px] !px-2.5' : 'max-w-[150px]'" :data-col="col.key" :title="columnTitle(col)">
                  <span class="block truncate text-caption font-medium text-fg">{{ columnLabel(col) }}</span>
                </th>
                <th class="pivot-pin-right text-right">{{ t('businessBoard.pivot.total') }}</th>
              </template>
              <template v-else>
                <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'requests'" data-test="pivot-sort-requests" @click="toggleSort('requests')">{{ t('businessBoard.col.requests') }}<span v-if="sortBy === 'requests'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
                <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'total_tokens'" data-test="pivot-sort-total_tokens" @click="toggleSort('total_tokens')">{{ t('businessBoard.col.tokens') }}<span v-if="sortBy === 'total_tokens'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
                <th class="text-right">
                  <span data-test="pivot-col-share">{{ t('businessBoard.col.share') }}</span>
                  <span class="block text-caption font-normal text-fg-muted">{{ t('businessBoard.pivot.shareParent') }}</span>
                </th>
                <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'context_reuse_rate'" data-test="pivot-sort-context_reuse_rate" @click="toggleSort('context_reuse_rate')">{{ t('businessBoard.model.reuseRate') }}<span v-if="sortBy === 'context_reuse_rate'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
                <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'avg_tokens_per_request'" data-test="pivot-sort-avg_tokens_per_request" @click="toggleSort('avg_tokens_per_request')">{{ t('businessBoard.col.avg') }}<span v-if="sortBy === 'avg_tokens_per_request'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
                <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'active_users'" data-test="pivot-sort-active_users" @click="toggleSort('active_users')">{{ t('businessBoard.pivot.col.activeUsers') }}<span v-if="sortBy === 'active_users'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
                <th v-if="showCost" class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'cost'" data-test="pivot-sort-cost" @click="toggleSort('cost')">{{ t('businessBoard.col.cost') }}<span v-if="sortBy === 'cost'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
              </template>
            </tr>
          </thead>
          <tbody>
            <template v-for="row in visibleRows" :key="`${row.node.level}|${row.node.id}`">
              <tr data-test="pivot-row" :data-level="row.node.level" :data-dim="row.node.item.dim" :data-key="row.node.item.key" :class="row.node.item.has_children && 'cursor-pointer'" @click="toggle(row.node)">
                <td class="pivot-pin-left min-w-0">
                  <div class="relative">
                    <span v-for="g in row.depth" :key="g" class="pointer-events-none absolute inset-y-0 border-l border-border" :style="{ left: `${(g - 1) * 18 + 8}px` }" aria-hidden="true" />
                    <div class="flex min-w-0 items-center gap-1" :style="{ paddingLeft: `${row.depth * 18}px` }">
                      <button v-if="row.node.item.has_children" type="button" class="mr-0.5 inline-flex h-5 w-5 shrink-0 items-center justify-center text-fg-muted hover:text-fg" :aria-expanded="row.node.open" :aria-label="row.node.open ? t('businessBoard.pivot.collapse') : t('businessBoard.pivot.expand')" data-test="pivot-toggle" @click.stop="toggle(row.node)">
                        <GxIcon name="chevronRight" :class="['transition-transform', row.node.open && 'rotate-90']" />
                      </button>
                      <span v-else class="mr-0.5 inline-block h-5 w-5 shrink-0"></span>
                      <span class="truncate font-medium text-fg" :title="displayName(row.node.item)">{{ displayName(row.node.item) }}</span>
                      <GxTag v-if="row.node.item.dim === 'dept' && row.node.item.is_self" tone="neutral" data-test="pivot-node-tag">{{ t('businessBoard.rankings.self') }}</GxTag>
                      <GxTag v-else-if="row.node.item.dim !== 'api_key' && row.node.item.is_fallback" tone="neutral" data-test="pivot-node-tag">{{ t('businessBoard.rankings.fallback') }}</GxTag>
                      <GxSpinner v-if="row.node.loading" size="sm" color="brand" data-test="pivot-node-loading" />
                    </div>
                    <span v-if="subText(row.node.item)" class="block max-w-[320px] truncate text-caption text-fg-muted" :style="{ paddingLeft: `${row.depth * 18 + 24}px` }" data-test="pivot-sub">{{ subText(row.node.item) }}</span>
                    <span v-if="row.node.open && row.node.children && row.node.children.length === 0" class="block text-caption text-fg-muted" :style="{ paddingLeft: `${row.depth * 18 + 24}px` }" data-test="pivot-node-empty">{{ t('businessBoard.pivot.emptyChildren') }}</span>
                    <span v-if="row.node.error" class="mt-0.5 inline-flex items-center gap-2 text-caption text-danger" data-test="pivot-node-error">
                      {{ row.node.error }}
                      <GxButton size="sm" variant="link" data-test="pivot-node-retry" @click.stop="retryNode(row.node)">{{ t('businessBoard.pivot.retry') }}</GxButton>
                    </span>
                  </div>
                </td>
                <template v-if="colDim">
                  <td v-for="col in columns" :key="col.key" class="text-right tabular-nums" :class="[heatClass(cellOf(row.node, col)), columnAxis === 'day' && 'min-w-[74px] !px-2.5']" :data-col="col.key" :title="cellTitle(cellOf(row.node, col))" data-test="pivot-cell">
                    {{ cellText(row.node, col) }}
                  </td>
                  <td class="pivot-pin-right text-right tabular-nums font-medium" data-test="pivot-row-total">{{ metricText(row.node.item) }}</td>
                </template>
                <template v-else>
                  <td class="text-right tabular-nums">{{ formatNumber(row.node.item.requests) }}</td>
                  <td class="text-right tabular-nums font-medium">{{ formatCompact(row.node.item.total_tokens) }}</td>
                  <td class="text-right tabular-nums" :title="shareTitle(row)">{{ ratioText(row.node.item.token_share) }}</td>
                  <td class="text-right tabular-nums">{{ ratioText(row.node.item.context_reuse_rate) }}</td>
                  <td class="text-right tabular-nums">{{ avgText(row.node.item.avg_tokens_per_request) }}</td>
                  <td class="text-right tabular-nums">{{ formatNumber(row.node.item.active_users) }}</td>
                  <td v-if="showCost" class="text-right tabular-nums">{{ formatMoney(row.node.item.cost, 2) }}</td>
                </template>
              </tr>
            </template>
          </tbody>
          <tfoot v-if="root.result">
            <tr class="font-medium" data-test="pivot-total">
              <td class="pivot-pin-left">{{ t('businessBoard.pivot.totalRow') }}</td>
              <template v-if="colDim">
                <td v-for="col in columns" :key="col.key" class="text-right tabular-nums">{{ metricText(col) }}</td>
                <td class="pivot-pin-right text-right tabular-nums">{{ metricText(root.result.totals) }}</td>
              </template>
              <template v-else>
                <td class="text-right tabular-nums">{{ formatNumber(root.result.totals.requests) }}</td>
                <td class="text-right tabular-nums">{{ formatCompact(root.result.totals.total_tokens) }}</td>
                <td class="text-right text-fg-muted">{{ DASH }}</td>
                <td class="text-right tabular-nums">{{ ratioText(root.result.totals.context_reuse_rate) }}</td>
                <td class="text-right tabular-nums">{{ avgText(root.result.totals.avg_tokens_per_request) }}</td>
                <td class="text-right tabular-nums">{{ formatNumber(root.result.totals.active_users) }}</td>
                <td v-if="showCost" class="text-right tabular-nums">{{ formatMoney(root.result.totals.cost, 2) }}</td>
              </template>
            </tr>
          </tfoot>
        </table>
        <p v-if="colsTruncatedText" class="mt-1 text-caption text-fg-muted" data-test="pivot-cols-truncated">{{ colsTruncatedText }}</p>
        <p v-if="root.result && root.result.truncated" class="mt-1 text-caption text-fg-muted" data-test="pivot-truncated">
          {{ t('businessBoard.pivot.truncated', { shown: root.result.items.length, total: root.result.total_rows }) }}
        </p>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  getBusinessPivot,
  type BusinessPivotCell,
  type BusinessPivotColDim,
  type BusinessPivotColumn,
  type BusinessPivotDim,
  type BusinessPivotItem,
  type BusinessPivotOrder,
  type BusinessPivotResult,
  type BusinessPivotSortBy,
  type BusinessScope,
  type BusinessWindowParams
} from '@/api/businessBoard'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxEmpty, GxSkeleton, GxSpinner, GxTag } from '@/components/base'
import { formatCompact, formatHitRate, formatMoney, formatNumber, Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'
import copy from '@/i18n/businessBoard-zh-CN'
import { csvText, downloadText } from '@/utils/exportFile'
import { dayText } from '@/utils/zoned'
import { DASH, maskDisplayName, maskEmail } from '../businessBoardState'

/**
 * 数据透视: one read per expanded level (`getBusinessPivot`), children cached on their node so collapsing and
 * re-expanding never reads again. Every window / scope / hierarchy / column dimension / metric / sort / search change
 * clears the whole tree and reads its root again (a stale branch would belong to another question).
 */
const props = defineProps<{
  window: BusinessWindowParams
  scope: BusinessScope
  /** 姓名脱敏: user labels and addresses, and the key owner, are masked on screen and in the CSV. */
  mask: boolean
  /** 搜索 (the level's `q`), owned by the page's one search box. */
  q: string
  /** §3.8: the page decides once (both windows) whether the money column exists. */
  costVisible?: boolean
}>()

const { t } = useI18n()

const ALL_DIMS: BusinessPivotDim[] = ['dept', 'user', 'api_key', 'model', 'day']
type ColDim = '' | BusinessPivotColDim
interface PivotPreset {
  key: string
  dims: BusinessPivotDim[]
  colDim: ColDim
  metric: BusinessPivotSortBy
}
/** The four presets (#162 §1): the first two are the 2D matrix, the last two the multi-metric tree. */
const PRESETS: PivotPreset[] = [
  { key: 'deptModel', dims: ['dept', 'user'], colDim: 'model', metric: 'total_tokens' },
  { key: 'deptDay', dims: ['dept', 'user'], colDim: 'day', metric: 'total_tokens' },
  { key: 'deptUserModel', dims: ['dept', 'user', 'model'], colDim: '', metric: 'total_tokens' },
  { key: 'modelDeptUser', dims: ['model', 'dept', 'user'], colDim: '', metric: 'total_tokens' }
]

interface PivotNode {
  /** Unique within the tree: its level and the exact filter that produced it. */
  id: string
  item: BusinessPivotItem
  level: number
  open: boolean
  loading: boolean
  error: string
  children: PivotNode[] | null
}

const dims = ref<BusinessPivotDim[]>([...PRESETS[0].dims])
const colDim = ref<ColDim>(PRESETS[0].colDim)
const metric = ref<BusinessPivotSortBy>(PRESETS[0].metric)
const sortBy = ref<BusinessPivotSortBy>('total_tokens')
const sortOrder = ref<BusinessPivotOrder>('desc')
const root = reactive({ loading: false, error: '', result: null as BusinessPivotResult | null })
const nodes = ref<PivotNode[]>([])

const dimLabel = (dim: BusinessPivotDim): string => t(`businessBoard.pivot.dim.${dim}`)
/** The first column holds the whole hierarchy: say so, instead of naming only the root level. */
const rowHeader = computed(() => dims.value.map(dimLabel).join(' / '))
const presetOptions = computed(() => PRESETS.map((p) => ({ value: p.key, label: t(`businessBoard.pivot.preset.${p.key}`) })))
const currentPreset = computed(
  () => PRESETS.find((p) => p.dims.join(',') === dims.value.join(',') && p.colDim === colDim.value && (!p.colDim || p.metric === metric.value))?.key ?? ''
)
/** The dims that are neither in the hierarchy nor the column axis: the ones still addable. */
const addable = computed(() => ALL_DIMS.filter((d) => !dims.value.includes(d) && d !== colDim.value))
const colDimOptions = computed(() => [
  { value: '' as ColDim, label: t('businessBoard.pivot.column.none') },
  { value: 'model' as ColDim, label: t('businessBoard.pivot.column.model') },
  { value: 'day' as ColDim, label: t('businessBoard.pivot.column.day') },
  { value: 'dept' as ColDim, label: t('businessBoard.pivot.column.dept') }
])

const showCost = computed(() => props.costVisible ?? (root.result?.totals.cost ?? 0) > 0)
const METRICS: BusinessPivotSortBy[] = ['total_tokens', 'requests', 'context_reuse_rate', 'avg_tokens_per_request', 'active_users', 'cost']
const metricOptions = computed(() =>
  METRICS.filter((m) => m !== 'cost' || showCost.value).map((m) => ({ value: m, label: t(`businessBoard.pivot.metric.${m}`) }))
)
watch(showCost, (visible) => {
  if (!visible && metric.value === 'cost') metric.value = 'total_tokens'
})

/** The matrix header comes from the root read; a child row reuses its keys so its cells never shift. */
const columns = computed<BusinessPivotColumn[]>(() => root.result?.columns ?? [])
/** The axis the header belongs to: the answer's own, so a slow read never relabels another axis's columns. */
const columnAxis = computed<ColDim>(() => root.result?.col_dim ?? colDim.value)
const rootColKeys = computed(() => columns.value.map((c) => c.key))
const colsTruncatedText = computed(() => {
  const r = root.result
  if (!r?.cols_truncated || !r.total_cols) return ''
  const bucket = r.col_dim === 'day' ? t('businessBoard.pivot.special.earlier') : r.col_dim === 'dept' ? t('businessBoard.pivot.special.fallback') : t('businessBoard.pivot.special.other')
  return t('businessBoard.pivot.columnsTruncated', { folded: Math.max(r.total_cols - (r.columns?.length ?? 0) + 1, 0), bucket })
})

const ratioText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatHitRate(v * 100) || DASH)
const avgText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatCompact(v))

/** The value of the chosen metric, whatever shape it comes from (a row, a cell or the level's totals). */
type MetricSource = Pick<BusinessPivotCell, 'requests' | 'total_tokens' | 'cost' | 'context_reuse_rate' | 'avg_tokens_per_request' | 'active_users'>
function metricText(v: MetricSource): string {
  switch (metric.value) {
    case 'requests':
      return formatNumber(v.requests)
    case 'context_reuse_rate':
      return ratioText(v.context_reuse_rate)
    case 'avg_tokens_per_request':
      return avgText(v.avg_tokens_per_request)
    case 'active_users':
      return formatNumber(v.active_users)
    case 'cost':
      return formatMoney(v.cost, 2)
    default:
      return formatCompact(v.total_tokens)
  }
}

/** A day column is named by its short date; the synthetic and the dept-fallback columns by the page's own words. */
function columnLabel(col: BusinessPivotColumn): string {
  if (col.key === '__other__') return t('businessBoard.pivot.special.other')
  if (col.key === '__earlier__') return t('businessBoard.pivot.special.earlier')
  if (columnAxis.value === 'dept' && col.key === 'fallback') return t('businessBoard.pivot.special.fallback')
  if (columnAxis.value === 'day' && /^\d{4}-\d{2}-\d{2}$/.test(col.key)) return col.key.slice(5)
  return col.label || col.key
}
function columnTitle(col: BusinessPivotColumn): string {
  if (col.key === '__other__') return t('businessBoard.pivot.special.other')
  if (col.key === '__earlier__') return t('businessBoard.pivot.special.earlier')
  if (columnAxis.value === 'dept' && col.key === 'fallback') return t('businessBoard.pivot.special.fallback')
  if (columnAxis.value === 'dept' && col.key === 'self') return t('businessBoard.pivot.special.selfHint')
  if (columnAxis.value === 'day' && /^\d{4}-\d{2}-\d{2}$/.test(col.key)) return col.key
  return col.sub_label ? `${col.label} · ${col.sub_label}` : col.label || col.key
}

const cellOf = (node: PivotNode, col: BusinessPivotColumn): BusinessPivotCell | undefined => node.item.cells?.[col.key]
const cellText = (node: PivotNode, col: BusinessPivotColumn): string => {
  const cell = cellOf(node, col)
  return cell ? metricText(cell) : DASH
}

/** The strongest cell of the root level scales the four tints; a zero or absent cell reads as —. */
const heatMax = computed(() => {
  let max = 0
  for (const node of nodes.value) for (const cell of Object.values(node.item.cells ?? {})) max = Math.max(max, Math.abs(metricValue(cell)))
  return max
})
function metricValue(v: MetricSource): number {
  let raw: number | null | undefined
  switch (metric.value) {
    case 'requests':
      raw = v.requests
      break
    case 'context_reuse_rate':
      raw = v.context_reuse_rate
      break
    case 'avg_tokens_per_request':
      raw = v.avg_tokens_per_request
      break
    case 'active_users':
      raw = v.active_users
      break
    case 'cost':
      raw = v.cost
      break
    default:
      raw = v.total_tokens
  }
  return typeof raw === 'number' && Number.isFinite(raw) ? raw : 0
}
const HEAT_CLASSES = ['', 'bg-brand-50', 'bg-brand-100', 'bg-brand-200', 'bg-brand-300']
function heatClass(cell: BusinessPivotCell | undefined): string {
  if (!cell || heatMax.value <= 0) return ''
  const v = metricValue(cell)
  if (v <= 0) return ''
  return HEAT_CLASSES[Math.min(4, Math.max(1, Math.ceil((v / heatMax.value) * 4)))]
}
function cellTitle(cell: BusinessPivotCell | undefined): string {
  if (!cell) return ''
  return t('businessBoard.pivot.cellTitle', {
    value: metricText(cell),
    requests: formatNumber(cell.requests),
    tokens: formatCompact(cell.total_tokens),
    avg: avgText(cell.avg_tokens_per_request),
    reuse: ratioText(cell.context_reuse_rate),
    users: formatNumber(cell.active_users)
  })
}

/** A user's label and address, and a key's owner, are the personal fields the 脱敏 switch covers. */
function displayName(item: BusinessPivotItem): string {
  if (item.dim === 'user') return maskDisplayName(item.label, props.mask) || maskEmail(item.email, props.mask) || DASH
  if (item.dim === 'dept') return item.is_fallback ? t('businessBoard.rankings.fallback') : item.label || item.sub_label || DASH
  if (item.dim === 'api_key') return item.label || item.key_name || item.app_name || item.masked_key || DASH
  if (item.dim === 'day') return item.date || item.label || DASH
  return item.label || item.model || DASH
}
/** Which total the share is of: the whole scope at the root, the parent row below it. */
function shareTitle(row: { node: PivotNode; parent: PivotNode | null }): string {
  const pct = ratioText(row.node.item.token_share)
  return row.parent
    ? t('businessBoard.pivot.shareParentOf', { parent: displayName(row.parent.item), pct })
    : t('businessBoard.pivot.shareTotal', { pct })
}
function subText(item: BusinessPivotItem): string {
  if (item.dim === 'user') {
    // A fallback account has no name: its address already reads as the row's name.
    const mail = maskEmail(item.sub_label || item.email, props.mask)
    return mail === displayName(item) ? '' : mail
  }
  if (item.dim === 'api_key') return [item.sub_label || item.masked_key, item.owner_name ? maskDisplayName(item.owner_name, props.mask) : ''].filter(Boolean).join(' · ')
  if (item.dim === 'dept') return item.is_fallback ? '' : item.sub_label || ''
  return ''
}

/* ---- presets and the 5-dim orchestrator ---- */
const applyPreset = (key: string): void => {
  const preset = PRESETS.find((p) => p.key === key)
  if (!preset) return
  dims.value = [...preset.dims]
  colDim.value = preset.colDim
  if (preset.colDim) metric.value = preset.metric
}
/** The column axis and the row hierarchy are mutually exclusive: picking one takes it out of the other. */
function setColDim(next: ColDim): void {
  colDim.value = next
  if (!next) return
  const without = dims.value.filter((d) => d !== next)
  dims.value = without.length > 0 ? without : [ALL_DIMS.find((d) => d !== next)!]
}
function addDim(dim: BusinessPivotDim): void {
  if (dims.value.length >= ALL_DIMS.length || dims.value.includes(dim)) return
  if (colDim.value === dim) colDim.value = ''
  dims.value = [...dims.value, dim]
}
function removeDim(i: number): void {
  if (dims.value.length <= 1) return
  dims.value = dims.value.filter((_, j) => j !== i)
}
function move(i: number, step: number): void {
  const j = i + step
  if (j < 0 || j >= dims.value.length) return
  const next = [...dims.value]
  ;[next[i], next[j]] = [next[j], next[i]]
  dims.value = next
}

/* ---- reading one level at a time ---- */
let generation = 0
const controllers = new Set<AbortController>()
const newSignal = (): AbortSignal => {
  const c = new AbortController()
  controllers.add(c)
  return c.signal
}
const abortAll = (): void => {
  controllers.forEach((c) => c.abort())
  controllers.clear()
}
const nodeOf = (item: BusinessPivotItem, level: number): PivotNode => ({
  id: `${level}|${JSON.stringify(item.filter)}|${item.key}`,
  item,
  level,
  open: false,
  loading: false,
  error: '',
  children: null
})
const queryOf = (level: number, filter?: Record<string, string>) => ({
  dims: dims.value,
  level,
  filter,
  sort_by: colDim.value ? metric.value : sortBy.value,
  sort_order: colDim.value ? ('desc' as BusinessPivotOrder) : sortOrder.value,
  q: props.q.trim() || undefined,
  col_dim: colDim.value || undefined,
  col_keys: colDim.value && level > 0 ? rootColKeys.value : undefined
})

async function loadRoot(): Promise<void> {
  abortAll()
  const mine = ++generation
  root.loading = true
  root.error = ''
  root.result = null
  nodes.value = []
  try {
    const result = await getBusinessPivot(props.window, props.scope, queryOf(0), newSignal())
    if (mine !== generation) return
    root.result = result
    nodes.value = result.items.map((i) => nodeOf(i, 0))
    expandTopRoot()
  } catch (e) {
    if (mine !== generation || (e as { name?: string })?.name === 'AbortError' || (e as { code?: string })?.code === 'ERR_CANCELED') return
    root.error = errorMessage(e, t('businessBoard.error.panel'))
  } finally {
    if (mine === generation) root.loading = false
  }
}

async function fetchChildren(node: PivotNode): Promise<void> {
  const mine = generation
  node.loading = true
  node.error = ''
  try {
    const result = await getBusinessPivot(props.window, props.scope, queryOf(node.level + 1, node.item.filter), newSignal())
    if (mine !== generation) return
    node.children = result.items.map((i) => nodeOf(i, node.level + 1))
  } catch (e) {
    if (mine !== generation || (e as { name?: string })?.name === 'AbortError' || (e as { code?: string })?.code === 'ERR_CANCELED') return
    node.error = errorMessage(e, t('businessBoard.error.panel'))
  } finally {
    if (mine === generation) node.loading = false
  }
}
function openNode(node: PivotNode): void {
  if (!node.item.has_children) return
  node.open = true
  if (node.children === null && !node.loading) void fetchChildren(node)
}
function toggle(node: PivotNode): void {
  if (!node.item.has_children) return
  if (node.open) node.open = false
  else openNode(node)
}
const retryNode = (node: PivotNode): void => {
  if (node.children === null && !node.loading) void fetchChildren(node)
}
/** The first screen says something at once: the heaviest root row with children opens by itself. */
function expandTopRoot(): void {
  // An empty window has nothing under any row: opening one would only say so.
  if (!root.result || root.result.totals.requests === 0) return
  const first = nodes.value.find((n) => n.item.has_children)
  if (first) openNode(first)
}
/** 展开首层（前 10）: the first ten root rows that have children, one read each. */
function expandFirst(): void {
  for (const node of nodes.value.slice(0, 10)) if (node.item.has_children && !node.open) openNode(node)
}
function collapseAll(): void {
  const walk = (list: PivotNode[]): void => {
    for (const node of list) {
      node.open = false
      if (node.children) walk(node.children)
    }
  }
  walk(nodes.value)
}

function toggleSort(key: BusinessPivotSortBy): void {
  if (sortBy.value === key) sortOrder.value = sortOrder.value === 'desc' ? 'asc' : 'desc'
  else {
    sortBy.value = key
    sortOrder.value = 'desc'
  }
}

/** The rows on screen: each open node followed by its loaded children (and who they hang under). */
const visibleRows = computed<Array<{ node: PivotNode; depth: number; parent: PivotNode | null }>>(() => {
  const out: Array<{ node: PivotNode; depth: number; parent: PivotNode | null }> = []
  const walk = (list: PivotNode[], depth: number, parent: PivotNode | null): void => {
    for (const node of list) {
      out.push({ node, depth, parent })
      if (node.open && node.children) walk(node.children, depth + 1, node)
    }
  }
  walk(nodes.value, 0, null)
  return out
})
/** Every loaded row, open or not: what 导出当前透视 writes. */
function allRows(): Array<{ node: PivotNode; depth: number }> {
  const out: Array<{ node: PivotNode; depth: number }> = []
  const walk = (list: PivotNode[], depth: number): void => {
    for (const node of list) {
      out.push({ node, depth })
      if (node.children) walk(node.children, depth + 1)
    }
  }
  walk(nodes.value, 0)
  return out
}

/** Every hierarchy / column dimension / metric / sort / search / window change clears the tree and reads its root. */
const readKey = (): string =>
  `${dims.value.join(',')}|${colDim.value}|${colDim.value ? metric.value : `${sortBy.value}:${sortOrder.value}`}|${props.q.trim()}|${JSON.stringify(props.window)}|${JSON.stringify(props.scope)}`
watch(readKey, () => void loadRoot(), { immediate: true })
onBeforeUnmount(abortAll)

/* ---- 导出当前透视 (the loaded rows; names masked as on screen) ---- */
function fill(template: string, vars: Record<string, string | number>): string {
  return template.replace(/\{(\w+)\}/g, (whole, key: string) => (key in vars ? String(vars[key]) : whole))
}
const zoneDay = (iso: string, zone: string): string => {
  const ms = Date.parse(iso)
  return Number.isNaN(ms) ? '' : dayText(ms, zone)
}
const zoneLastDay = (iso: string, zone: string): string => {
  const ms = Date.parse(iso)
  return Number.isNaN(ms) ? '' : dayText(ms - 1, zone)
}

function exportCsv(): void {
  const result = root.result
  if (!result) return
  const zone = result.timezone
  const start = zoneDay(result.window.start, zone)
  const end = zoneLastDay(result.window.effective_end, zone)
  const hierarchy = dims.value.map(dimLabel).join(' → ')
  const dimsText = colDim.value ? `${hierarchy} × ${dimLabel(colDim.value)}` : hierarchy
  const head = copy.csv
  const ph = head.pivotHead
  type Cell = string | number | null | undefined
  const matrix = colDim.value !== ''
  const header: Cell[] = matrix
    ? [ph.level, ph.name, ph.sub, ...columns.value.map((c) => columnLabel(c)), ph.rowTotal]
    : [ph.level, ph.dim, ph.name, ph.sub, ph.owner, ph.requests, ph.tokens, ph.share, ph.reuse, ph.avg, ph.active]
  if (!matrix && showCost.value) header.push(ph.cost)
  const body = allRows().map(({ node, depth }): Cell[] => {
    const item = node.item
    const row: Cell[] = matrix
      ? [depth + 1, displayName(item), subText(item), ...columns.value.map((c) => {
          const cell = item.cells?.[c.key]
          return cell ? metricText(cell) : DASH
        }), metricText(item)]
      : [depth + 1, dimLabel(item.dim), displayName(item), subText(item), item.dim === 'api_key' && item.owner_name ? maskDisplayName(item.owner_name, props.mask) : '', item.requests, item.total_tokens, ratioText(item.token_share), ratioText(item.context_reuse_rate), avgText(item.avg_tokens_per_request), item.active_users]
    if (!matrix && showCost.value) row.push(item.cost)
    return row
  })
  if (matrix) body.push([t('businessBoard.pivot.totalRow'), '', '', ...columns.value.map((c) => metricText(c)), metricText(result.totals)])
  const rows: Cell[][] = [
    [fill(matrix ? head.pivotMetricTitle : head.pivotTitle, { dims: hierarchy, column: colDim.value ? dimLabel(colDim.value) : '', metric: t(`businessBoard.pivot.metric.${metric.value}`) })],
    [head.rangeLabel, fill(head.range, { start, end, timezone: zone })],
    [],
    header,
    ...body
  ]
  downloadText(fill(head.pivotFilename, { start, end, dims: dimsText }), csvText(rows))
}
</script>

<style scoped>
/* 冻结列：名称列贴左、合计列贴右，横向滚动时压在滚动的列之上（gx-table 给 th 的 relative 需要覆盖） */
.pivot-pin-left,
.pivot-pin-right {
  position: sticky !important;
  z-index: 10;
  background: var(--surface) !important;
}
.pivot-pin-left {
  left: 0;
  padding-right: 1rem !important;
  /* border-collapse 会把边框画在表格网格上、不随 sticky 单元格滚动，用内阴影画这条分隔线 */
  box-shadow: inset -1px 0 0 var(--border-primary);
}
.pivot-pin-right {
  right: 0;
  min-width: 88px;
  padding-left: 1rem !important;
  box-shadow: inset 1px 0 0 var(--border-primary);
}
/* 表头压住滚动过来的单元格，滚动列永远钻不到表头下面 */
thead > .pivot-pin-left,
thead > .pivot-pin-right {
  z-index: 20;
}
tbody > tr:hover > .pivot-pin-left,
tbody > tr:hover > .pivot-pin-right {
  background: var(--table-row-hover-bg) !important;
}
</style>
