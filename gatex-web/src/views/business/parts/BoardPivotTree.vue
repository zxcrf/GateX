<template>
  <!--
    多维运营透视 (issue 168): a 6-dim hierarchy read one level at a time (backend usage/business_pivot.go): every metric is a
    column, no column axis. The hierarchy, its order, the sort, the column view and the search live here; the page owns
    the window, the scope and the six slicers (issue 200: models / task categories / days; issue 201: departments / users /
    API keys) the tree is narrowed by. Names are shown real (the key stays masked).
  -->
  <section class="rounded-lg border border-border bg-surface p-4" data-test="board-pivot">
    <!-- 第 1 层：卡片顶栏（标题 + 列视图 + 表级动作） -->
    <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
      <div class="flex min-w-0 items-center">
        <h3 class="gx-card-title">{{ t('businessBoard.pivot.title') }}</h3>
        <GxTooltip :content="t('businessBoard.pivot.subtitle')" width-class="w-80" data-test="pivot-subtitle" />
      </div>
      <div class="flex flex-wrap items-center gap-1.5">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.colsetLabel') }}</span>
        <Segmented :model-value="colSet" :options="colsetOptions" :label="t('businessBoard.pivot.colsetLabel')" data-test="pivot-colsets" @update:model-value="colSet = $event" />
        <span class="h-4 w-px bg-border" aria-hidden="true"></span>
        <GxButton v-if="dims.length > 1" size="sm" variant="text" :disabled="!root.result" :title="t('businessBoard.pivot.expandFirstTitle')" data-test="pivot-expand-first" @click="expandFirst">
          {{ t('businessBoard.pivot.expandFirst') }}
        </GxButton>
        <GxButton v-if="dims.length > 1" size="sm" variant="text" :disabled="!root.result" data-test="pivot-collapse-all" @click="collapseAll">{{ t('businessBoard.pivot.collapseAll') }}</GxButton>
        <GxButton size="sm" variant="default" :loading="exporting" data-test="pivot-export" @click="exportPivot">{{ t('businessBoard.actions.exportPivot') }}</GxButton>
      </div>
    </div>

    <!-- 第 2 层：维度编排槽（快捷预设 / 下钻层级 + 芯片 + 添加维度） -->
    <div class="mt-3 flex flex-col gap-2 rounded-md border border-border bg-ink-50 px-3 py-2">
      <div class="flex flex-wrap items-center gap-1.5">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.presetLabel') }}</span>
        <Segmented :model-value="currentPreset" :options="presetOptions" :label="t('businessBoard.pivot.presetLabel')" data-test="pivot-presets" @update:model-value="applyPreset" />
      </div>
      <div class="flex w-full flex-wrap items-center gap-1.5">
        <span class="shrink-0 text-caption text-fg-muted">{{ t('businessBoard.pivot.hierarchyLabel') }}</span>
        <div class="flex min-w-0 flex-wrap items-center gap-1" data-test="pivot-dims">
          <template v-for="(dim, i) in dims" :key="dim">
            <span class="inline-flex items-center gap-1 rounded bg-surface px-1.5 py-0.5 text-caption shadow-sm" data-test="pivot-dim-chip" :data-dim="dim">
              <span class="text-fg-muted" data-test="pivot-dim-level">{{ i + 1 }}</span>
              <span class="font-medium text-fg">{{ dimLabel(dim) }}</span>
              <button
                type="button"
                class="text-fg-muted hover:text-fg disabled:opacity-30"
                :disabled="i === 0"
                :title="t('businessBoard.pivot.left')"
                :aria-label="t('businessBoard.pivot.left')"
                data-test="pivot-dim-left"
                @click="move(i, -1)"
              >
                ←
              </button>
              <button
                type="button"
                class="text-fg-muted hover:text-fg disabled:opacity-30"
                :disabled="i === dims.length - 1"
                :title="t('businessBoard.pivot.right')"
                :aria-label="t('businessBoard.pivot.right')"
                data-test="pivot-dim-right"
                @click="move(i, 1)"
              >
                →
              </button>
              <button
                type="button"
                class="text-fg-muted hover:text-danger disabled:opacity-30"
                :disabled="!removable(i)"
                :title="t('businessBoard.pivot.remove')"
                :aria-label="t('businessBoard.pivot.remove')"
                data-test="pivot-dim-remove"
                @click="removeDim(i)"
              >
                ×
              </button>
            </span>
          </template>
          <GxButton v-for="dim in addable" :key="dim" size="sm" variant="text" :data-dim="dim" data-test="pivot-add-dim" @click="addDim(dim)">+ {{ dimLabel(dim) }}</GxButton>
        </div>
        <span v-if="addable.length === 0" class="ml-auto shrink-0 text-caption text-fg-muted" data-test="pivot-add-hint">{{ t('businessBoard.pivot.addHint') }}</span>
      </div>
    </div>

    <!-- 第 3 层：数据筛选与搜索（紧贴表头） -->
    <div class="mt-3 flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-border pb-3">
      <div class="flex flex-wrap items-center gap-1.5">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.slicer.label') }}</span>
        <BoardSlicer
          :label="t('businessBoard.pivot.slicer.model')"
          :options="modelOptions"
          :model-value="slicers.models"
          :empty="t('businessBoard.pivot.slicer.empty')"
          @update:model-value="setSlicer('models', $event)"
        />
        <BoardSlicer
          :label="t('businessBoard.pivot.slicer.taskCategory')"
          :options="taskOptions"
          :model-value="slicers.taskCategories"
          :empty="t('businessBoard.pivot.slicer.empty')"
          @update:model-value="setSlicer('taskCategories', $event)"
        />
        <BoardSlicer
          :label="t('businessBoard.pivot.slicer.day')"
          :options="daySlicerOptions"
          :model-value="slicers.days"
          :empty="t('businessBoard.pivot.slicer.empty')"
          @update:model-value="setSlicer('days', $event)"
        />
        <BoardSlicer
          :label="t('businessBoard.pivot.slicer.department')"
          :options="deptOptions"
          :model-value="slicers.deptIds"
          :empty="t('businessBoard.pivot.slicer.empty')"
          @update:model-value="setSlicer('deptIds', $event)"
        />
        <BoardSlicer
          :label="t('businessBoard.pivot.slicer.user')"
          :options="userOptions"
          :model-value="slicers.userIds"
          :empty="t('businessBoard.pivot.slicer.empty')"
          @update:model-value="setSlicer('userIds', $event)"
        />
        <BoardSlicer
          :label="t('businessBoard.pivot.slicer.apiKey')"
          :options="keyOptions"
          :model-value="slicers.apiKeyIds"
          :empty="t('businessBoard.pivot.slicer.empty')"
          @update:model-value="setSlicer('apiKeyIds', $event)"
        />
        <GxButton v-if="sliced" size="sm" variant="text" data-test="pivot-slicer-clear" @click="clearSlicers">{{ t('businessBoard.pivot.slicer.clearAll') }}</GxButton>
      </div>
      <div class="w-64 shrink-0 sm:w-72" data-test="pivot-search">
        <GxInput v-model="search" type="search" :placeholder="t('businessBoard.pivot.search')" />
      </div>
    </div>

    <div class="pt-2">
      <GxAlert v-if="root.error" type="error" data-test="pivot-error">
        <span class="text-fg">{{ root.error }}</span>
        <template #action><GxButton size="sm" @click="loadRoot()">{{ t('businessBoard.pivot.retry') }}</GxButton></template>
      </GxAlert>
      <GxSkeleton v-else-if="root.loading && !root.result" height="200px" />
      <GxEmpty v-else-if="!root.loading && nodes.length === 0" data-test="pivot-empty">{{ t('businessBoard.pivot.empty') }}</GxEmpty>

      <div v-else>
        <p v-if="root.result && root.result.totals.requests === 0" class="pb-1 text-caption text-fg-muted" data-test="pivot-zero-note">{{ t('businessBoard.pivot.zeroNote') }}</p>

        <div class="overflow-x-auto">
          <table class="gx-table gx-table-compact gx-table-plain" data-test="pivot-table">
            <thead>
              <tr>
                <th class="pivot-pin-left w-[240px] min-w-[240px] max-w-[240px]" rowspan="2" :title="rowHeader">
                  <button
                    type="button"
                    class="flex w-full min-w-0 items-center gap-1 text-left"
                    :aria-pressed="sortBy === 'label'"
                    :title="rowHeader"
                    data-test="pivot-sort-label"
                    @click="toggleSort('label')"
                  >
                    <span class="min-w-0 truncate">{{ rowHeader }}</span>
                    <span v-if="sortBy === 'label'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span>
                  </button>
                </th>
                <th v-for="g in groups" :key="g.key" :colspan="g.span" class="whitespace-nowrap text-center" :data-test="`pivot-group-${g.key}`">
                  {{ t(`businessBoard.pivot.group.${g.key}`) }}
                </th>
              </tr>
              <tr>
                <th v-for="col in columns" :key="col.key" class="whitespace-nowrap text-right align-bottom" :class="metricMinWidth(col)" :data-col="col.key">
                  <button
                    v-if="col.sort"
                    type="button"
                    class="inline-flex items-center gap-1"
                    :aria-pressed="sortBy === col.sort"
                    :data-test="`pivot-sort-${col.sort}`"
                    @click="toggleSort(col.sort)"
                  >
                    {{ t(col.label) }}<span v-if="sortBy === col.sort" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span>
                  </button>
                  <span v-else data-test="pivot-col-share">{{ t(col.label) }}</span>
                  <span v-if="col.sub" class="block text-caption font-normal text-fg-muted">{{ t(col.sub) }}</span>
                </th>
              </tr>
            </thead>

            <tbody>
              <template v-for="row in rows" :key="row.key">
                <tr
                  data-test="pivot-row"
                  :data-level="row.node.level"
                  :data-dim="row.node.item.dim"
                  :data-key="row.node.item.key"
                  :class="row.node.item.has_children && 'cursor-pointer'"
                  @click="toggle(row.node)"
                >
                  <td class="pivot-pin-left min-w-0">
                    <div class="relative">
                      <span
                        v-for="g in row.depth"
                        :key="g"
                        class="pointer-events-none absolute inset-y-0 border-l border-border"
                        :style="{ left: `${(g - 1) * 18 + 8}px` }"
                        aria-hidden="true"
                      />
                      <div class="flex min-w-0 items-center gap-1" :style="{ paddingLeft: `${row.depth * 18}px` }">
                        <button
                          v-if="row.node.item.has_children"
                          type="button"
                          class="mr-0.5 inline-flex h-5 w-5 shrink-0 items-center justify-center text-fg-muted hover:text-fg"
                          :aria-expanded="row.node.open"
                          :aria-label="row.node.open ? t('businessBoard.pivot.collapse') : t('businessBoard.pivot.expand')"
                          data-test="pivot-toggle"
                          @click.stop="toggle(row.node)"
                        >
                          <GxIcon name="chevronRight" :class="['transition-transform', row.node.open && 'rotate-90']" />
                        </button>
                        <span v-else class="mr-0.5 inline-block h-5 w-5 shrink-0"></span>
                        <span class="truncate font-medium text-fg" :title="labelOf(row.node.item)">{{ labelOf(row.node.item) }}</span>
                        <GxTag v-if="row.node.item.is_fallback && row.node.item.dim !== 'api_key'" tone="neutral" data-test="pivot-node-tag">{{ t('businessBoard.pivot.special.fallback') }}</GxTag>
                        <GxSpinner v-if="row.node.loading" size="sm" color="brand" data-test="pivot-node-loading" />
                      </div>
                      <span v-if="subOf(row.node.item)" class="block max-w-[320px] truncate text-caption text-fg-muted" :style="{ paddingLeft: `${row.depth * 18 + 24}px` }" data-test="pivot-sub">
                        {{ subOf(row.node.item) }}
                      </span>
                      <span v-if="row.node.open && row.node.children && row.node.children.length === 0" class="block text-caption text-fg-muted" :style="{ paddingLeft: `${row.depth * 18 + 24}px` }" data-test="pivot-node-empty">
                        {{ t('businessBoard.pivot.emptyChildren') }}
                      </span>
                      <span v-if="row.node.error" class="mt-0.5 inline-flex items-center gap-2 text-caption text-danger" data-test="pivot-node-error">
                        {{ row.node.error }}
                        <GxButton size="sm" variant="link" data-test="pivot-node-retry" @click.stop="retryNode(row.node)">{{ t('businessBoard.pivot.retry') }}</GxButton>
                      </span>
                    </div>
                  </td>
                  <td
                    v-for="col in columns"
                    :key="col.key"
                    class="whitespace-nowrap text-right tabular-nums"
                    :class="[metricMinWidth(col), col.key === 'total' && 'font-medium', col.key === 'ttft' ? ttftTone(row.node.item.ttft_ms) : '']"
                    :data-col="col.key"
                    :title="col.key === 'share' ? shareTitle(row) : undefined"
                    data-test="pivot-cell"
                  >
                    {{ cellText(row.node.item, col) }}
                  </td>
                </tr>
                <tr v-if="row.more">
                  <td class="pivot-pin-left" :colspan="columns.length + 1">
                    <GxButton size="sm" variant="text" :loading="row.more.busy" data-test="pivot-load-more" @click.stop="onMore(row)">{{ moreLabel(row.more) }}</GxButton>
                  </td>
                </tr>
              </template>
              <tr v-if="rootMore">
                <td class="pivot-pin-left" :colspan="columns.length + 1">
                  <GxButton size="sm" variant="text" :loading="rootMore.busy" data-test="pivot-load-more" @click.stop="loadRoot(true)">{{ moreLabel(rootMore) }}</GxButton>
                </td>
              </tr>
            </tbody>

            <tfoot v-if="root.result">
              <tr class="font-medium" data-test="pivot-total">
                <td class="pivot-pin-left">{{ t('businessBoard.pivot.totalRow') }}</td>
                <td
                  v-for="col in columns"
                  :key="col.key"
                  class="whitespace-nowrap text-right tabular-nums"
                  :class="[metricMinWidth(col), col.key === 'ttft' ? ttftTone(root.result.totals.ttft_ms) : '', col.key === 'share' && 'text-fg-muted']"
                >
                  {{ cellText(root.result.totals, col) }}
                </td>
              </tr>
            </tfoot>
          </table>

          <p v-if="root.truncated && !root.hasMore" class="mt-1 text-caption text-fg-muted" data-test="pivot-truncated">
            {{ t('businessBoard.pivot.truncated', { shown: nodes.length, total: root.total }) }}
          </p>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  getBusinessPivot,
  getBusinessPivotExport,
  type BusinessFacets,
  type BusinessPivotDim,
  type BusinessPivotItem,
  type BusinessPivotOrder,
  type BusinessPivotResult,
  type BusinessPivotSortBy,
  type BusinessScope,
  type BusinessWindowParams
} from '@/api/businessBoard'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxEmpty, GxInput, GxSkeleton, GxSpinner, GxTag, GxTooltip, useToast } from '@/components/base'
import { formatCompact, formatHitRate, formatMoney, formatNumber, Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { downloadBlob } from '@/utils/exportFile'
import { DASH, msText, tokenText, tpsText } from '../businessBoardState'
import BoardSlicer from './BoardSlicer.vue'

/** The six independent slicers of the tree: never part of the hierarchy, never restricted to the rows on screen. */
interface PivotSlicers {
  models: string[]
  taskCategories: string[]
  days: string[]
  deptIds: string[]
  userIds: string[]
  apiKeyIds: string[]
}

const props = defineProps<{
  window: BusinessWindowParams
  scope: BusinessScope
  slicers: PivotSlicers
  /** The window's slicer options; null while /facets has not answered (the panels then offer nothing). */
  facets: BusinessFacets | null
  /** The natural days of the window, newest first. */
  dayOptions: string[]
  /** §3.8: the page decides once (both windows) whether the money column exists. */
  costVisible?: boolean
}>()

const emit = defineEmits<{ (e: 'slicers', next: PivotSlicers): void }>()

const { t, te } = useI18n()
const toast = useToast()

const ALL_DIMS: BusinessPivotDim[] = ['day', 'dept', 'user', 'api_key', 'model', 'task_category']
/** 一页 50 行：服务端 default 也是 50，显式传同值，翻页与首屏同一口径。 */
const PAGE = 50

/** The six presets of the prototype: the hierarchy each one opens on. */
const PRESETS: Array<{ key: string; dims: BusinessPivotDim[] }> = [
  { key: 'default', dims: ['day', 'dept', 'user', 'api_key', 'model', 'task_category'] },
  { key: 'dept', dims: ['dept', 'user', 'model', 'task_category'] },
  { key: 'key', dims: ['api_key', 'model', 'task_category'] },
  { key: 'user', dims: ['user', 'model', 'task_category'] },
  { key: 'model', dims: ['model', 'task_category', 'dept'] },
  { key: 'task', dims: ['task_category', 'model', 'dept'] }
]

type ColSet = 'all' | 'usage' | 'qoe'
type ColGroup = 'usage' | 'shape' | 'qoe'
interface Col {
  key: string
  /** The i18n key of the header, and of the tfoot's same column. */
  label: string
  group: ColGroup
  /** The server's sort key; absent means the column cannot be sorted (占比). */
  sort?: BusinessPivotSortBy
  /** A second header line (tok/req). */
  sub?: string
}

/** Every metric is a column: 用量与成本, 请求形态, 体验与速度 (the prototype's visibleCols). */
const COLS: Col[] = [
  { key: 'requests', label: 'businessBoard.pivot.col.requests', group: 'usage', sort: 'requests' },
  { key: 'prompt', label: 'businessBoard.pivot.col.prompt', group: 'usage', sort: 'prompt_tokens' },
  { key: 'output', label: 'businessBoard.pivot.col.output', group: 'usage', sort: 'output_tokens' },
  { key: 'total', label: 'businessBoard.pivot.col.total', group: 'usage', sort: 'total_tokens' },
  { key: 'share', label: 'businessBoard.pivot.col.share', group: 'usage' },
  { key: 'reuse', label: 'businessBoard.pivot.col.reuse', group: 'usage', sort: 'context_reuse_rate' },
  { key: 'active_users', label: 'businessBoard.pivot.col.activeUsers', group: 'usage', sort: 'active_users' },
  { key: 'cost', label: 'businessBoard.pivot.col.cost', group: 'usage', sort: 'cost' },
  { key: 'isl', label: 'businessBoard.pivot.col.isl', group: 'shape', sort: 'isl', sub: 'businessBoard.pivot.tokenUnit' },
  { key: 'osl', label: 'businessBoard.pivot.col.osl', group: 'shape', sort: 'osl', sub: 'businessBoard.pivot.tokenUnit' },
  { key: 'ttft', label: 'businessBoard.pivot.col.ttft', group: 'qoe', sort: 'ttft_ms' },
  { key: 'tps', label: 'businessBoard.pivot.col.tps', group: 'qoe', sort: 'output_tps' }
]

interface PivotNode {
  /** Unique within the tree: its level, the exact filter that produced it and its key. */
  id: string
  item: BusinessPivotItem
  level: number
  open: boolean
  /** Reading this node's children for the first time. */
  loading: boolean
  /** Reading the next page of its children. */
  busy: boolean
  error: string
  children: PivotNode[] | null
  /** Of the children level: the last answer's `has_more` / `total_rows`. */
  hasMore: boolean
  total: number
}

const dims = ref<BusinessPivotDim[]>([...PRESETS[0].dims])
const colSet = ref<ColSet>('all')
const sortBy = ref<BusinessPivotSortBy>('label')
const sortOrder = ref<BusinessPivotOrder>('desc')
const search = ref('')
/** The keyword the current read answers (300 ms after the last keystroke). */
const appliedQ = ref('')

const dimLabel = (dim: BusinessPivotDim): string => t(`businessBoard.pivot.dim.${dim}`)
/** The first column holds the whole hierarchy: say so, instead of naming only the root level. */
const rowHeader = computed(() => dims.value.map(dimLabel).join(' / '))
const presetOptions = computed(() => PRESETS.map((p) => ({ value: p.key, label: t(`businessBoard.pivot.preset.${p.key}`) })))
const currentPreset = computed(() => PRESETS.find((p) => p.dims.join(',') === dims.value.join(','))?.key ?? '')
const addable = computed(() => ALL_DIMS.filter((d) => !dims.value.includes(d)))
const colsetOptions = computed(() => (['all', 'usage', 'qoe'] as ColSet[]).map((v) => ({ value: v, label: t(`businessBoard.pivot.colset.${v}`) })))
/** The slicer panels: what /facets answered, and the window's own days, newest first. */
const modelOptions = computed(() => (props.facets?.models ?? []).map((m) => ({ value: m, label: m })))
const taskOptions = computed(() => (props.facets?.task_categories ?? []).map((k) => ({ value: k, label: taskLabel(k) })))
const daySlicerOptions = computed(() => props.dayOptions.map((d) => ({ value: d, label: d })))
/** 部门 / 用户 / API Key 的选项由服务端给出名字与副行（团队编码、邮箱、掩码），原样使用。 */
const deptOptions = computed(() => (props.facets?.depts ?? []).map((o) => ({ value: o.value, label: o.label, sub: o.sub })))
const userOptions = computed(() => (props.facets?.users ?? []).map((o) => ({ value: o.value, label: o.label, sub: o.sub })))
const keyOptions = computed(() => (props.facets?.api_keys ?? []).map((o) => ({ value: o.value, label: o.label, sub: o.sub })))
const sliced = computed(() => {
  const s = props.slicers
  return s.models.length + s.taskCategories.length + s.days.length + s.deptIds.length + s.userIds.length + s.apiKeyIds.length > 0
})

const showCost = computed(() => props.costVisible ?? (root.result?.totals.cost ?? 0) > 0)
const columns = computed<Col[]>(() => {
  const all = COLS.filter((c) => c.key !== 'cost' || showCost.value)
  if (colSet.value === 'usage') return all.filter((c) => c.group === 'usage')
  // 体验与形态: the request count, then the request shape and the experience.
  if (colSet.value === 'qoe') return all.filter((c) => c.group !== 'usage' || c.key === 'requests')
  return all
})
/** The group header row: consecutive columns of one group share a cell. */
const groups = computed(() => {
  const out: Array<{ key: ColGroup; span: number }> = []
  for (const c of columns.value) {
    const last = out[out.length - 1]
    if (last && last.key === c.group) last.span++
    else out.push({ key: c.group, span: 1 })
  }
  return out
})

const ratioText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatHitRate(v * 100) || DASH)
/** A latency under 1 s is comfortable, under 1.5 s a warning, above it a problem: the value's colour only. */
const ttftTone = (ms: number | null | undefined): string => {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return ''
  return ms < 1000 ? 'text-success-600' : ms < 1500 ? 'text-warning-600' : 'text-danger-600'
}

/**
 * The narrowest a metric column may be: a rate stays on one line, and `24.5 tok/s` / `¥12,345.67` are never broken
 * mid-value (whitespace-nowrap on the cell keeps them whole and the table scrolls sideways instead).
 */
const metricMinWidth = (col: Col): string => {
  if (col.key === 'isl' || col.key === 'osl') return 'min-w-[92px]'
  if (col.key === 'ttft') return 'min-w-[84px]'
  if (col.key === 'tps') return 'min-w-[96px]'
  if (col.key === 'cost') return 'min-w-[96px]'
  if (col.key === 'reuse') return 'min-w-[96px]'
  return ''
}

/** What a metric column of one row or of the level's totals reads. */
type MetricLike = Pick<
  BusinessPivotItem,
  'requests' | 'prompt_tokens' | 'output_tokens' | 'total_tokens' | 'cost' | 'context_reuse_rate' | 'active_users' | 'isl' | 'osl' | 'ttft_ms' | 'output_tps'
> & { token_share?: number }

function cellText(v: MetricLike, col: Col): string {
  switch (col.key) {
    case 'requests':
      return formatNumber(v.requests)
    case 'prompt':
      return formatCompact(v.prompt_tokens)
    case 'output':
      return formatCompact(v.output_tokens)
    case 'total':
      return formatCompact(v.total_tokens)
    case 'share':
      return ratioText(v.token_share)
    case 'reuse':
      return ratioText(v.context_reuse_rate)
    case 'active_users':
      return formatNumber(v.active_users)
    case 'cost':
      return formatMoney(v.cost, 2)
    case 'isl':
      return tokenText(v.isl)
    case 'osl':
      return tokenText(v.osl)
    case 'ttft':
      return msText(v.ttft_ms)
    default:
      return tpsText(v.output_tps)
  }
}

/** 业务分类 reads the tasktag macro's Chinese name; an unmapped key falls back to the key itself. */
const taskLabel = (key: string): string => {
  const k = `businessBoard.pivot.task.${key}`
  return te(k) ? t(k) : key || DASH
}

function labelOf(item: BusinessPivotItem): string {
  switch (item.dim) {
    case 'day':
      return item.date || item.label || DASH
    case 'dept':
      return item.is_fallback ? t('businessBoard.pivot.special.fallback') : item.label || item.sub_label || DASH
    case 'user':
      return item.display_name || item.email || item.label || DASH
    case 'api_key':
      return item.key_name || item.app_name || item.masked_key || item.label || DASH
    case 'model':
      return item.model || item.label || DASH
    default:
      return taskLabel(item.task_category || item.label)
  }
}

/** The second line: a user's address, a key's mask and owner, a department's code. */
function subOf(item: BusinessPivotItem): string {
  if (item.dim === 'user') {
    const mail = item.email || item.sub_label
    return mail === labelOf(item) ? '' : mail
  }
  if (item.dim === 'api_key') return [item.masked_key || item.sub_label, item.owner_name].filter(Boolean).join(' · ')
  if (item.dim === 'dept') return item.is_fallback ? '' : item.sub_label
  return ''
}

/** Which total the share is of: the whole scope at the root, the parent row below it. */
function shareTitle(row: PivotRow): string {
  if (!row.parent) return t('businessBoard.pivot.shareTotal', { pct: ratioText(row.node.item.token_share) })
  return t('businessBoard.pivot.shareParentOf', { parent: labelOf(row.parent.item), pct: ratioText(row.node.item.token_share) })
}

/* ---- presets, chips ---- */
const applyPreset = (key: string): void => {
  const preset = PRESETS.find((p) => p.key === key)
  if (preset) dims.value = [...preset.dims]
}
/** A slicer is set: the tree reads the same hierarchy narrowed by it, on every level. */
const setSlicer = (key: keyof PivotSlicers, next: string[]): void => emit('slicers', { ...props.slicers, [key]: next })
const clearSlicers = (): void => emit('slicers', { models: [], taskCategories: [], days: [], deptIds: [], userIds: [], apiKeyIds: [] })
const addDim = (dim: BusinessPivotDim): void => {
  if (dims.value.length >= ALL_DIMS.length || dims.value.includes(dim)) return
  dims.value = [...dims.value, dim]
}
const removeDim = (i: number): void => {
  if (!removable(i)) return
  dims.value = dims.value.filter((_, j) => j !== i)
}
/** The hierarchy keeps at least one level; every one of them is the reader's own. */
const removable = (i: number): boolean => dims.value.filter((_, j) => j !== i).length > 0
const move = (i: number, step: number): void => {
  const j = i + step
  if (j < 0 || j >= dims.value.length) return
  const next = [...dims.value]
  ;[next[i], next[j]] = [next[j], next[i]]
  dims.value = next
}
function toggleSort(key: BusinessPivotSortBy): void {
  if (sortBy.value === key) sortOrder.value = sortOrder.value === 'desc' ? 'asc' : 'desc'
  else {
    sortBy.value = key
    sortOrder.value = 'desc'
  }
}

/* ---- one level at a time ---- */
const root = reactive({
  loading: false,
  /** Reading the next page of the root level. */
  busy: false,
  error: '',
  result: null as BusinessPivotResult | null,
  hasMore: false,
  total: 0,
  truncated: false
})
const nodes = ref<PivotNode[]>([])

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
const isAbort = (e: unknown): boolean => (e as { name?: string })?.name === 'AbortError' || (e as { code?: string })?.code === 'ERR_CANCELED'

const nodeOf = (item: BusinessPivotItem, level: number): PivotNode => ({
  id: `${level}|${JSON.stringify(item.filter)}|${item.key}`,
  item,
  level,
  open: false,
  loading: false,
  busy: false,
  error: '',
  children: null,
  hasMore: false,
  total: 0
})

/**
 * The query of one level. `dims` is the reader's own hierarchy at every level, `filter` the parent node's own filter (a
 * root read has none), and the six slicers ride along on every level: they are not dimensions, so they are never
 * restricted to an ancestor.
 */
function queryOf(level: number, filter: Record<string, string> | undefined, offset: number) {
  return {
    dims: dims.value,
    level,
    filter,
    sort_by: sortBy.value,
    sort_order: sortOrder.value,
    limit: PAGE,
    offset: offset || undefined,
    q: appliedQ.value || undefined,
    models: props.slicers.models,
    task_categories: props.slicers.taskCategories,
    days: props.slicers.days,
    dept_ids: props.slicers.deptIds,
    user_ids: props.slicers.userIds,
    api_key_ids: props.slicers.apiKeyIds
  }
}

/** Appending a page keeps the nodes already on screen (and their expanded subtrees), skipping a duplicate key. */
function withItems(existing: PivotNode[], items: BusinessPivotItem[], level: number): PivotNode[] {
  const seen = new Set(existing.map((n) => n.item.key))
  return [...existing, ...items.filter((i) => !seen.has(i.key)).map((i) => nodeOf(i, level))]
}

async function loadRoot(append = false): Promise<void> {
  if (!append) {
    abortAll()
    generation++
    root.error = ''
    root.result = null
    root.hasMore = false
    root.total = 0
    root.truncated = false
    nodes.value = []
    root.loading = true
  } else {
    root.busy = true
  }
  const mine = generation
  try {
    const r = await getBusinessPivot(props.window, props.scope, queryOf(0, undefined, append ? nodes.value.length : 0), newSignal())
    if (mine !== generation) return
    if (!append) root.result = r
    nodes.value = append ? withItems(nodes.value, r.items, 0) : r.items.map((i) => nodeOf(i, 0))
    root.hasMore = r.has_more
    root.total = r.total_rows
    root.truncated = r.truncated
    if (!append) expandDefaultRoot()
  } catch (e) {
    if (mine !== generation || isAbort(e)) return
    root.error = errorMessage(e, t('businessBoard.error.panel'))
  } finally {
    if (mine === generation) {
      root.loading = false
      root.busy = false
    }
  }
}

async function fetchChildren(node: PivotNode, append = false): Promise<void> {
  const mine = generation
  if (append) node.busy = true
  else {
    node.loading = true
    node.error = ''
  }
  try {
    const r = await getBusinessPivot(props.window, props.scope, queryOf(node.level + 1, node.item.filter, append ? (node.children?.length ?? 0) : 0), newSignal())
    if (mine !== generation) return
    node.children = append ? withItems(node.children ?? [], r.items, node.level + 1) : r.items.map((i) => nodeOf(i, node.level + 1))
    node.hasMore = r.has_more
    node.total = r.total_rows
    node.error = ''
  } catch (e) {
    if (mine !== generation || isAbort(e)) return
    node.error = errorMessage(e, t('businessBoard.error.panel'))
  } finally {
    if (mine === generation) {
      node.loading = false
      node.busy = false
    }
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
  if (node.loading) return
  // A page that failed after rows were on screen reads that page again; a first read starts from the top.
  void fetchChildren(node, node.children !== null)
}
/** The first screen says something at once: the first root row with children and usage opens by itself (one read). */
function expandDefaultRoot(): void {
  if (!root.result || root.result.totals.requests === 0) return
  const first = nodes.value.find((n) => n.item.has_children && n.item.requests > 0)
  if (first) openNode(first)
}
/** 展开首层: the first ten root rows that have children, one read each. */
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

/** A level's next page: the button asks for the rows loaded so far as its offset. */
interface MoreState {
  busy: boolean
  shown: number
  total: number
  /** The node whose children the page extends; null for the root level. */
  owner: PivotNode | null
}

interface PivotRow {
  key: string
  node: PivotNode
  depth: number
  parent: PivotNode | null
  /** The next-page row of this node's children, if it has one: it follows the level's last rendered row. */
  more: MoreState | null
}

/** The rows on screen: each open node followed by its loaded children (and who they hang under). */
const rows = computed<PivotRow[]>(() => {
  const out: PivotRow[] = []
  const walk = (list: PivotNode[], depth: number, parent: PivotNode | null): void => {
    for (const node of list) {
      out.push({ key: `n|${node.id}`, node, depth, parent, more: null })
      if (node.open && node.children && node.children.length > 0) {
        walk(node.children, depth + 1, node)
        if (node.hasMore) out[out.length - 1].more = { busy: node.busy, shown: node.children.length, total: node.total, owner: node }
      }
    }
  }
  walk(nodes.value, 0, null)
  return out
})

const rootMore = computed<MoreState | null>(() => (root.hasMore ? { busy: root.busy, shown: nodes.value.length, total: root.total, owner: null } : null))

const moreLabel = (m: MoreState): string => (m.busy ? t('businessBoard.pivot.loadMoreBusy') : t('businessBoard.pivot.loadMore', { shown: m.shown, total: m.total }))
function onMore(row: PivotRow): void {
  const m = row.more
  if (!m || m.busy) return
  if (m.owner) void fetchChildren(m.owner, true)
  else void loadRoot(true)
}

/* ---- search (300 ms), and every new question reads its root again ---- */
let searchTimer: ReturnType<typeof setTimeout> | undefined
watch(search, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    appliedQ.value = search.value.trim()
  }, 300)
})

// The default order follows the first row dimension: a date level newest first, anything else its tokens.
watch(
  () => dims.value[0],
  (dim) => {
    sortBy.value = dim === 'day' ? 'label' : 'total_tokens'
    sortOrder.value = 'desc'
  },
  { immediate: true }
)

/** Every new question reads its root again: the hierarchy, the six slices, the column view, the sort and the keyword. */
const readKey = computed(() =>
  [dims.value.join(','), JSON.stringify(props.slicers), colSet.value, sortBy.value, sortOrder.value, appliedQ.value, JSON.stringify(props.window), JSON.stringify(props.scope)].join('|')
)
watch(readKey, () => void loadRoot(), { immediate: true })
onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer)
  abortAll()
})

/* ---- 服务端全量导出 (#168): one .zip of every row of the window ---- */
const exporting = ref(false)
async function exportPivot(): Promise<void> {
  if (exporting.value) return
  exporting.value = true
  try {
    const { blob, filename } = await getBusinessPivotExport(props.window, props.scope, {
      dims: dims.value,
      models: props.slicers.models,
      task_categories: props.slicers.taskCategories,
      days: props.slicers.days,
      dept_ids: props.slicers.deptIds,
      user_ids: props.slicers.userIds,
      api_key_ids: props.slicers.apiKeyIds,
      q: appliedQ.value || undefined
    })
    downloadBlob(filename, blob)
  } catch {
    toast.error(t('businessBoard.actions.exportFailed'))
  } finally {
    exporting.value = false
  }
}
</script>

<style scoped>
/* 冻结首列：名称列贴左，横向滚动时压在滚动的列之上（gx-table 给 th 的 relative 需要覆盖） */
.pivot-pin-left {
  position: sticky !important;
  left: 0;
  z-index: 10;
  background: var(--surface) !important;
  padding-right: 1rem !important;
  /* border-collapse 会把边框画在表格网格上、不随 sticky 单元格滚动，用内阴影画这条分隔线 */
  box-shadow: inset -1px 0 0 var(--border-primary);
}
/* 表头压住滚动过来的单元格，滚动列永远钻不到表头下面 */
thead > .pivot-pin-left {
  z-index: 20;
}
tbody > tr:hover > .pivot-pin-left {
  background: var(--table-row-hover-bg) !important;
}
</style>
