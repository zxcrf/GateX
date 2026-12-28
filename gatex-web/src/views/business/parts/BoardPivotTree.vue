<template>
  <!--
    数据透视 (Issue 154): a 5-dim multi-level tree read one level at a time (backend usage/business_pivot.go). The reader
    picks a preset or builds a 1..4 level hierarchy of 部门 / 用户 / API Key / 模型 / 时间（日）, expands a node to read its
    children with the exact `filter` the parent returned, and sorts one level at a time. Names follow the page's 脱敏
    switch, the money column follows the zero-billing rule, and every figure goes through the shared formatters.
  -->
  <div data-test="board-pivot">
    <div class="flex flex-wrap items-center gap-x-3 gap-y-2 pb-3" data-test="pivot-presets">
      <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.presetLabel') }}</span>
      <Segmented :model-value="currentPreset" :options="presetOptions" :label="t('businessBoard.pivot.presetLabel')" @update:model-value="applyPreset" />
      <span v-if="!currentPreset" class="text-caption text-fg-muted" data-test="pivot-custom">{{ t('businessBoard.pivot.preset.custom') }}</span>
      <GxButton class="ml-auto" size="sm" variant="default" :disabled="!root.result" data-test="pivot-export" @click="exportCsv">
        {{ t('businessBoard.pivot.export') }}
      </GxButton>
    </div>

    <div class="flex flex-wrap items-center gap-2 rounded-md border border-border bg-ink-50 px-2.5 py-1.5" data-test="pivot-dims">
      <template v-for="(dim, i) in dims" :key="dim">
        <span class="inline-flex items-center gap-1 rounded bg-surface px-1.5 py-0.5 text-caption shadow-sm" data-test="pivot-dim-chip" :data-dim="dim">
          <span class="font-medium text-fg">{{ dimLabel(dim) }}</span>
          <span class="text-fg-muted" data-test="pivot-dim-level">{{ i + 1 }}</span>
          <button type="button" class="text-fg-muted hover:text-fg disabled:opacity-30" :disabled="i === 0" :title="t('businessBoard.pivot.up')" :aria-label="t('businessBoard.pivot.up')" data-test="pivot-dim-up" @click="move(i, -1)">↑</button>
          <button type="button" class="text-fg-muted hover:text-fg disabled:opacity-30" :disabled="i === dims.length - 1" :title="t('businessBoard.pivot.down')" :aria-label="t('businessBoard.pivot.down')" data-test="pivot-dim-down" @click="move(i, 1)">↓</button>
          <button type="button" class="text-fg-muted hover:text-danger disabled:opacity-30" :disabled="dims.length <= 1" :title="t('businessBoard.pivot.remove')" :aria-label="t('businessBoard.pivot.remove')" data-test="pivot-dim-remove" @click="removeDim(i)">×</button>
        </span>
      </template>
      <span v-if="dims.length < 4" class="inline-flex flex-wrap items-center gap-1" data-test="pivot-add">
        <span class="text-caption text-fg-muted">{{ t('businessBoard.pivot.add') }}</span>
        <GxButton v-for="dim in addable" :key="dim" size="sm" variant="text" :data-dim="dim" data-test="pivot-add-dim" @click="addDim(dim)">+ {{ dimLabel(dim) }}</GxButton>
      </span>
      <span v-else class="text-caption text-fg-muted">{{ t('businessBoard.pivot.addHint') }}</span>
    </div>

    <div class="mt-3">
      <GxAlert v-if="root.error" type="error" data-test="pivot-error">
        <span class="text-fg">{{ root.error }}</span>
        <template #action><GxButton size="sm" @click="loadRoot">{{ t('businessBoard.pivot.retry') }}</GxButton></template>
      </GxAlert>
      <GxSkeleton v-else-if="root.loading && !root.result" height="200px" />
      <GxEmpty v-else-if="!root.loading && nodes.length === 0" data-test="pivot-empty">{{ t('businessBoard.pivot.empty') }}</GxEmpty>

      <div v-else class="overflow-x-auto">
        <table class="gx-table gx-table-compact gx-table-plain" data-test="pivot-table">
          <thead>
            <tr>
              <th class="min-w-[240px]"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'label'" data-test="pivot-sort-label" @click="toggleSort('label')">{{ t('businessBoard.pivot.col.name') }}<span v-if="sortBy === 'label'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
              <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'requests'" data-test="pivot-sort-requests" @click="toggleSort('requests')">{{ t('businessBoard.col.requests') }}<span v-if="sortBy === 'requests'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
              <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'total_tokens'" data-test="pivot-sort-total_tokens" @click="toggleSort('total_tokens')">{{ t('businessBoard.col.tokens') }}<span v-if="sortBy === 'total_tokens'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
              <th class="text-right">{{ t('businessBoard.col.share') }}</th>
              <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'context_reuse_rate'" data-test="pivot-sort-context_reuse_rate" @click="toggleSort('context_reuse_rate')">{{ t('businessBoard.model.reuseRate') }}<span v-if="sortBy === 'context_reuse_rate'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
              <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'avg_tokens_per_request'" data-test="pivot-sort-avg_tokens_per_request" @click="toggleSort('avg_tokens_per_request')">{{ t('businessBoard.col.avg') }}<span v-if="sortBy === 'avg_tokens_per_request'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
              <th class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'active_users'" data-test="pivot-sort-active_users" @click="toggleSort('active_users')">{{ t('businessBoard.pivot.col.activeUsers') }}<span v-if="sortBy === 'active_users'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
              <th v-if="showCost" class="text-right"><button type="button" class="inline-flex items-center gap-1" :aria-pressed="sortBy === 'cost'" data-test="pivot-sort-cost" @click="toggleSort('cost')">{{ t('businessBoard.col.cost') }}<span v-if="sortBy === 'cost'" aria-hidden="true">{{ sortOrder === 'asc' ? '↑' : '↓' }}</span></button></th>
            </tr>
          </thead>
          <tbody>
            <template v-for="row in visibleRows" :key="`${row.node.level}|${row.node.id}`">
              <tr data-test="pivot-row" :data-level="row.node.level" :data-dim="row.node.item.dim" :data-key="row.node.item.key">
                <td class="min-w-0">
                  <div class="flex min-w-0 items-center gap-1" :style="{ paddingLeft: `${row.depth * 18}px` }">
                    <button v-if="row.node.item.has_children" type="button" class="mr-0.5 inline-flex h-5 w-5 shrink-0 items-center justify-center text-fg-muted hover:text-fg" :aria-expanded="row.node.open" :aria-label="row.node.open ? t('businessBoard.pivot.collapse') : t('businessBoard.pivot.expand')" data-test="pivot-toggle" @click="toggle(row.node)">
                      <GxIcon name="arrowRight" :class="['transition-transform', row.node.open && 'rotate-90']" />
                    </button>
                    <span v-else class="mr-0.5 inline-block h-5 w-5 shrink-0"></span>
                    <span class="truncate font-medium text-fg" :title="displayName(row.node.item)">{{ displayName(row.node.item) }}</span>
                    <GxTag v-if="row.node.item.dim === 'dept' && row.node.item.is_self" tone="neutral">{{ t('businessBoard.rankings.self') }}</GxTag>
                    <GxTag v-else-if="row.node.item.dim === 'user' && row.node.item.is_fallback" tone="neutral">{{ t('businessBoard.rankings.fallback') }}</GxTag>
                    <GxTag tone="neutral" data-test="pivot-dim-tag">{{ dimLabel(row.node.item.dim) }}</GxTag>
                    <GxSpinner v-if="row.node.loading" size="sm" color="brand" data-test="pivot-node-loading" />
                  </div>
                  <span v-if="subText(row.node.item)" class="block max-w-[320px] truncate text-caption text-fg-muted">{{ subText(row.node.item) }}</span>
                  <span v-if="row.node.open && row.node.children && row.node.children.length === 0" class="block text-caption text-fg-muted" data-test="pivot-node-empty">{{ t('businessBoard.pivot.emptyChildren') }}</span>
                  <span v-if="row.node.error" class="mt-0.5 inline-flex items-center gap-2 text-caption text-danger" data-test="pivot-node-error">
                    {{ row.node.error }}
                    <GxButton size="sm" variant="link" data-test="pivot-node-retry" @click="retryNode(row.node)">{{ t('businessBoard.pivot.retry') }}</GxButton>
                  </span>
                </td>
                <td class="text-right tabular-nums">{{ formatNumber(row.node.item.requests) }}</td>
                <td class="text-right tabular-nums font-medium">{{ formatCompact(row.node.item.total_tokens) }}</td>
                <td class="text-right tabular-nums">{{ ratioText(row.node.item.token_share) }}</td>
                <td class="text-right tabular-nums">{{ ratioText(row.node.item.context_reuse_rate) }}</td>
                <td class="text-right tabular-nums">{{ avgText(row.node.item.avg_tokens_per_request) }}</td>
                <td class="text-right tabular-nums">{{ formatNumber(row.node.item.active_users) }}</td>
                <td v-if="showCost" class="text-right tabular-nums">{{ formatMoney(row.node.item.cost, 2) }}</td>
              </tr>
            </template>
          </tbody>
          <tfoot v-if="root.result">
            <tr class="font-medium" data-test="pivot-total">
              <td class="min-w-0">{{ t('businessBoard.pivot.total') }}</td>
              <td class="text-right tabular-nums">{{ formatNumber(root.result.totals.requests) }}</td>
              <td class="text-right tabular-nums">{{ formatCompact(root.result.totals.total_tokens) }}</td>
              <td class="text-right text-fg-muted">{{ DASH }}</td>
              <td class="text-right tabular-nums">{{ ratioText(root.result.totals.context_reuse_rate) }}</td>
              <td class="text-right tabular-nums">{{ avgText(root.result.totals.avg_tokens_per_request) }}</td>
              <td class="text-right tabular-nums">{{ formatNumber(root.result.totals.active_users) }}</td>
              <td v-if="showCost" class="text-right tabular-nums">{{ formatMoney(root.result.totals.cost, 2) }}</td>
            </tr>
          </tfoot>
        </table>
        <p v-if="root.result && root.result.truncated" class="mt-1 text-caption text-fg-muted" data-test="pivot-truncated">
          {{ t('businessBoard.pivot.truncated', { shown: root.result.items.length, total: root.result.total_rows }) }}
        </p>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getBusinessPivot, type BusinessPivotDim, type BusinessPivotItem, type BusinessPivotOrder, type BusinessPivotResult, type BusinessPivotSortBy, type BusinessScope, type BusinessWindowParams } from '@/api/businessBoard'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxEmpty, GxSkeleton, GxSpinner, GxTag } from '@/components/base'
import { formatCompact, formatHitRate, formatMoney, formatNumber, Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'
import copy from '@/i18n/businessBoard-zh-CN'
import { csvText, downloadText } from '@/utils/exportFile'
import { dayText } from '@/utils/zoned'
import { DASH, maskDisplayName, maskEmail } from '../businessBoardState'

/**
 * 数据透视表: one read per expanded level (`getBusinessPivot`), children cached on their node so collapsing and
 * re-expanding never reads again. Every window / scope / hierarchy / sort / search change clears the whole tree and
 * reads its root again (a stale branch would belong to another question).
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
const PRESETS: Array<{ key: string; dims: BusinessPivotDim[] }> = [
  { key: 'deptUserModel', dims: ['dept', 'user', 'model'] },
  { key: 'modelDeptUser', dims: ['model', 'dept', 'user'] },
  { key: 'deptKeyDay', dims: ['dept', 'api_key', 'day'] },
  { key: 'dayDeptModel', dims: ['day', 'dept', 'model'] }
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
const sortBy = ref<BusinessPivotSortBy>('total_tokens')
const sortOrder = ref<BusinessPivotOrder>('desc')
const root = reactive({ loading: false, error: '', result: null as BusinessPivotResult | null })
const nodes = ref<PivotNode[]>([])

const dimLabel = (dim: BusinessPivotDim): string => t(`businessBoard.pivot.dim.${dim}`)
const presetOptions = computed(() => PRESETS.map((p) => ({ value: p.key, label: t(`businessBoard.pivot.preset.${p.key}`) })))
const currentPreset = computed(() => PRESETS.find((p) => p.dims.join(',') === dims.value.join(','))?.key ?? '')
/** 1..4 distinct dims: the ones not in the hierarchy can be added. */
const addable = computed(() => ALL_DIMS.filter((d) => !dims.value.includes(d)))

const showCost = computed(() => props.costVisible ?? (root.result?.totals.cost ?? 0) > 0)

const ratioText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatHitRate(v * 100) || DASH)
const avgText = (v: number | null | undefined): string => (v === null || v === undefined || !Number.isFinite(v) ? DASH : formatCompact(v))

/** A user's label and address, and a key's owner, are the personal fields the 脱敏 switch covers. */
function displayName(item: BusinessPivotItem): string {
  if (item.dim === 'user') return maskDisplayName(item.label, props.mask) || maskEmail(item.email, props.mask) || DASH
  if (item.dim === 'dept') return item.is_fallback ? t('businessBoard.rankings.fallback') : item.label || item.sub_label || DASH
  if (item.dim === 'api_key') return item.label || item.key_name || item.app_name || item.masked_key || DASH
  if (item.dim === 'day') return item.date || item.label || DASH
  return item.label || item.model || DASH
}
function subText(item: BusinessPivotItem): string {
  if (item.dim === 'user') return maskEmail(item.sub_label || item.email, props.mask)
  if (item.dim === 'api_key') return [item.sub_label || item.masked_key, item.owner_name ? maskDisplayName(item.owner_name, props.mask) : ''].filter(Boolean).join(' · ')
  if (item.dim === 'dept') return item.is_fallback ? '' : item.sub_label || ''
  return ''
}

/* ---- presets and the 5-dim orchestrator ---- */
const applyPreset = (key: string): void => {
  const preset = PRESETS.find((p) => p.key === key)
  if (preset) dims.value = [...preset.dims]
}
function addDim(dim: BusinessPivotDim): void {
  if (dims.value.length >= 4 || dims.value.includes(dim)) return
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
  sort_by: sortBy.value,
  sort_order: sortOrder.value,
  q: props.q.trim() || undefined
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
function toggle(node: PivotNode): void {
  if (!node.item.has_children) return
  node.open = !node.open
  if (node.open && node.children === null && !node.loading) void fetchChildren(node)
}
const retryNode = (node: PivotNode): void => {
  if (node.children === null && !node.loading) void fetchChildren(node)
}

function toggleSort(key: BusinessPivotSortBy): void {
  if (sortBy.value === key) sortOrder.value = sortOrder.value === 'desc' ? 'asc' : 'desc'
  else {
    sortBy.value = key
    sortOrder.value = 'desc'
  }
}

/** The rows on screen: each open node followed by its loaded children. */
const visibleRows = computed<Array<{ node: PivotNode; depth: number }>>(() => {
  const out: Array<{ node: PivotNode; depth: number }> = []
  const walk = (list: PivotNode[], depth: number): void => {
    for (const node of list) {
      out.push({ node, depth })
      if (node.open && node.children) walk(node.children, depth + 1)
    }
  }
  walk(nodes.value, 0)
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

/** Every hierarchy / sort / search / window change clears the tree and reads its root again. */
const readKey = (): string => `${dims.value.join(',')}|${sortBy.value}|${sortOrder.value}|${props.q.trim()}|${JSON.stringify(props.window)}|${JSON.stringify(props.scope)}`
watch(readKey, () => void loadRoot(), { immediate: true })
onBeforeUnmount(abortAll)

/* ---- 导出当前透视 (the loaded rows; names masked as on screen) ---- */
const fill = (template: string, vars: Record<string, string | number>): string => template.replace(/\{(\w+)\}/g, (whole, key: string) => (key in vars ? String(vars[key]) : whole))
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
  const dimsText = dims.value.map(dimLabel).join('-')
  const head = copy.csv
  const ph = head.pivotHead
  type Cell = string | number | null | undefined
  const header: Cell[] = [ph.level, ph.dim, ph.name, ph.sub, ph.owner, ph.requests, ph.tokens, ph.share, ph.reuse, ph.avg, ph.active]
  if (showCost.value) header.push(ph.cost)
  const body = allRows().map(({ node, depth }): Cell[] => {
    const item = node.item
    const owner = item.dim === 'api_key' && item.owner_name ? maskDisplayName(item.owner_name, props.mask) : ''
    const row: Cell[] = [
      depth + 1,
      dimLabel(item.dim),
      displayName(item),
      subText(item),
      owner,
      item.requests,
      item.total_tokens,
      ratioText(item.token_share),
      ratioText(item.context_reuse_rate),
      avgText(item.avg_tokens_per_request),
      item.active_users
    ]
    if (showCost.value) row.push(item.cost)
    return row
  })
  const rows: Cell[][] = [
    [fill(head.pivotTitle, { dims: dims.value.map(dimLabel).join(' → ') })],
    [head.rangeLabel, fill(head.range, { start, end, timezone: zone })],
    [],
    header,
    ...body
  ]
  downloadText(fill(head.pivotFilename, { start, end, dims: dimsText }), csvText(rows))
}
</script>
