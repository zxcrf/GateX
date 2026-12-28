<template>
  <div v-if="!isDesktopViewport" class="space-y-3">
    <template v-if="loading">
      <div v-for="i in 5" :key="i" class="rounded-lg border border-border bg-surface p-4">
        <div class="space-y-3">
          <div v-for="column in dataColumns" :key="column.key" class="flex justify-between">
            <div class="gx-skeleton h-4 w-20"></div>
            <div class="gx-skeleton h-4 w-32"></div>
          </div>
          <div v-if="hasActionsColumn" class="border-t border-border pt-3">
            <div class="gx-skeleton h-8 w-full"></div>
          </div>
        </div>
      </div>
    </template>

    <template v-else-if="!data || data.length === 0">
      <div class="rounded-lg border border-border bg-surface p-12 text-center">
        <slot name="empty">
          <div class="flex flex-col items-center gap-2 text-body text-description">
            <GxEmptyImage />
            <p>{{ t('empty.noData') }}</p>
          </div>
        </slot>
      </div>
    </template>

    <template v-else>
      <div v-if="selectable" class="flex items-center justify-end gap-2 px-1">
        <label class="flex items-center gap-2 text-body text-fg-muted">
          <input
            type="checkbox"
            class="gx-checkbox"
            :checked="allVisibleSelected"
            :indeterminate="someVisibleSelected"
            data-test="select-all-mobile"
            @change="onAllCheckboxChange($event)"
          />
          <span>{{ t('common.selectAll') }}</span>
        </label>
      </div>
      <div
        v-for="(row, index) in sortedData"
        :key="resolveRowKey(row, index)"
        class="rounded-lg border border-border bg-surface p-4"
        :class="[{
          'cursor-pointer': clickableRows,
          'border-brand-300 bg-[var(--table-row-selected-bg)]': selectable && isRowSelected(row, index)
        }, rowClass?.(row)]"
        @click="clickableRows && emit('rowClick', row)"
      >
        <div class="space-y-3">
          <div v-if="selectable" class="flex justify-end">
            <input
              type="checkbox"
              class="gx-checkbox"
              :checked="isRowSelected(row, index)"
              :disabled="!isRowSelectable(row)"
              :title="getRowSelectDisabledTitle(row)"
              :aria-label="getRowSelectionLabel(row, index)"
              data-test="select-row"
              @click.stop
              @change="onRowCheckboxChange(row, index, $event)"
            />
          </div>
          <div
            v-for="column in dataColumns"
            :key="column.key"
            :data-field="column.key"
            class="flex min-w-0 items-start justify-between gap-4"
          >
            <span class="text-caption text-fg-muted">
              {{ column.label }}
            </span>
            <div class="min-w-0 max-w-full text-right text-body text-fg">
              <slot :name="`cell-${column.key}`" :row="row" :value="row[column.key]" :expanded="actionsExpanded">
                {{ column.formatter ? column.formatter(row[column.key], row) : row[column.key] }}
              </slot>
            </div>
          </div>
          <div v-if="hasActionsColumn" class="border-t border-border pt-3">
            <slot name="cell-actions" :row="row" :value="row['actions']" :expanded="actionsExpanded"></slot>
          </div>
        </div>
      </div>
    </template>
  </div>

  <div
    v-else
    ref="tableWrapperRef"
    class="table-wrapper gx-table-root"
    :style="{ '--select-col-width': `${SELECT_COL_WIDTH}px` }"
    :class="{
      'actions-expanded': actionsExpanded,
      'is-scrollable': isScrollable
    }"
  >
    <table class="w-full min-w-max divide-y divide-border">
      <thead class="table-header">
        <tr>
          <th
            v-if="selectable"
            scope="col"
            :class="['sticky-header-cell gx-th px-4 text-center', selectStickyClass]"
            :style="selectColStyle"
          >
            <input
              type="checkbox"
              class="gx-checkbox"
              :checked="allVisibleSelected"
              :indeterminate="someVisibleSelected"
              :aria-label="t('common.selectAll')"
              data-test="select-all"
              @change="onAllCheckboxChange($event)"
            />
          </th>
          <th
            v-for="(column, index) in visibleColumns"
            :key="column.key"
            scope="col"
            :aria-sort="column.sortable ? getColumnAriaSort(column.key) : undefined"
            :class="[
              // antd Table header (AIStack: 36px, ink-50 fill, 13px semibold ink-500, a short divider between cells)
              'sticky-header-cell gx-th text-left',
              getAdaptivePaddingClass(),
              { 'gx-th-sortable cursor-pointer': column.sortable },
              getStickyColumnClass(column, index),
              column.class
            ]"
            :style="columnStyle(column, index)"
            @click="column.sortable && handleSort(column.key)"
          >
            <!-- AIStack DataTable: the 列设置 gear sits in the last header cell, after its title -->
            <div :class="settingsAt(index) ? 'flex min-w-0 items-center gap-1' : 'contents'">
            <div :class="['flex items-center space-x-1', settingsAt(index) && 'min-w-0 flex-1', getHeaderContentAlignmentClass(column)]">
              <slot
                :name="`header-${column.key}`"
                :column="column"
                :sort-key="sortKey"
                :sort-order="sortOrder"
              >
                <span v-if="column.help" class="cursor-help underline decoration-dotted underline-offset-4" :title="column.help">{{ column.label }}</span>
                <span v-else>{{ column.label }}</span>
              </slot>
              <span
                v-if="column.sortable"
                class="inline-flex h-5 w-4 flex-col items-center justify-center"
                aria-hidden="true"
              >
                <svg
                  class="h-2.5 w-2.5"
                  :class="getSortIndicatorClass(column.key, 'asc')"
                  fill="currentColor"
                  viewBox="0 0 10 10"
                >
                  <path d="M5 2L1.5 6.5h7L5 2z" />
                </svg>
                <svg
                  class="-mt-0.5 h-2.5 w-2.5"
                  :class="getSortIndicatorClass(column.key, 'desc')"
                  fill="currentColor"
                  viewBox="0 0 10 10"
                >
                  <path d="M5 8L1.5 3.5h7L5 8z" />
                </svg>
              </span>
            </div>
            <span v-if="settingsAt(index)" :ref="setSettingsAnchor" class="inline-flex shrink-0" @click.stop>
              <GxButton
                variant="text"
                size="sm"
                class="h-8 min-w-8 text-ink-500"
                :aria-label="t('common.columnSettings')"
                :title="t('common.columnSettings')"
                aria-haspopup="dialog"
                :aria-expanded="settingsOpen"
                data-test="column-settings"
                @click="settingsOpen = !settingsOpen"
              >
                <template #icon><GxIcon name="gear" /></template>
              </GxButton>
              <Teleport :to="settingsPortal">
                <div
                  v-if="settingsOpen"
                  :ref="setSettingsPanel"
                  role="dialog"
                  :aria-label="t('common.columnSettings')"
                  class="gx-popover gx-column-settings"
                  :style="settingsStyle"
                  data-test="column-settings-panel"
                >
                  <span class="gx-column-settings-arrow" :style="{ right: `${settingsArrowRight}px` }" aria-hidden="true"></span>
                  <div class="grid max-w-64 gap-2">
                    <label v-for="option in settingOptions" :key="option.key" class="gx-check-label">
                      <input
                        type="checkbox"
                        class="gx-checkbox"
                        :value="option.key"
                        :checked="!hiddenKeys.has(option.key)"
                        :disabled="!hiddenKeys.has(option.key) && shownOptionCount <= 1"
                        :data-test="`column-setting-${option.key}`"
                        @change="setColumnShown(option.key, ($event.target as HTMLInputElement).checked)"
                      />
                      <span>{{ option.label }}</span>
                    </label>
                  </div>
                </div>
              </Teleport>
            </span>
            </div>
          </th>
        </tr>
      </thead>
      <tbody class="table-body divide-y divide-border">
        <!-- Loading skeleton -->
        <tr v-if="loading" v-for="i in 5" :key="i">
          <td v-if="selectable" :class="['h-tr px-3', selectStickyClass]"
            :style="selectColStyle">
            <div class="gx-skeleton mx-auto h-4 w-4"></div>
          </td>
          <td v-for="(column, colIndex) in visibleColumns" :key="column.key" :class="['h-tr whitespace-nowrap', getAdaptivePaddingClass()]" :style="columnStyle(column, colIndex)">
            <div class="gx-skeleton h-4 w-3/4"></div>
          </td>
        </tr>

        <!-- Empty state -->
        <tr v-else-if="!data || data.length === 0">
          <td
            :colspan="tableColumnCount"
            class="h-[180px] p-0 text-center align-middle text-description"
          >
            <div
              class="gx-table-empty-viewport sticky left-0 flex h-full items-center justify-center"
              :style="{ width: tableViewportWidth ? `${tableViewportWidth}px` : undefined }"
            >
              <slot name="empty">
                <div class="flex flex-col items-center gap-3 text-body text-description">
                  <GxEmptyImage />
                  <p>{{ t('empty.noData') }}</p>
                </div>
              </slot>
            </div>
          </td>
        </tr>

        <!-- Data rows: windowed when large, fully rendered when small (shared row/cell template) -->
        <template v-else>
          <tr v-if="virtualPaddingTop > 0" aria-hidden="true">
            <td :colspan="tableColumnCount"
                :style="{ height: virtualPaddingTop + 'px', padding: 0, border: 'none' }">
            </td>
          </tr>
          <tr
            v-for="item in renderRows"
            :key="resolveRowKey(item.row, item.index)"
            :data-row-id="resolveRowKey(item.row, item.index)"
            :data-index="item.index"
            :ref="item.measure ? measureElement : undefined"
            class="gx-tr"
            :class="[{
              'cursor-pointer': clickableRows,
              'is-selected': selectable && isRowSelected(item.row, item.index)
            }, rowClass?.(item.row), rowClass?.(item.row) && 'gx-tr-styled']"
            @click="clickableRows && emit('rowClick', item.row)"
          >
            <td v-if="selectable" :class="['h-tr px-3 text-center', selectStickyClass]"
              :style="selectColStyle">
              <input
                type="checkbox"
                class="gx-checkbox"
                :checked="isRowSelected(item.row, item.index)"
                :disabled="!isRowSelectable(item.row)"
                :title="getRowSelectDisabledTitle(item.row)"
                :aria-label="getRowSelectionLabel(item.row, item.index)"
                data-test="select-row"
                @click.stop
                @change="onRowCheckboxChange(item.row, item.index, $event)"
              />
            </td>
            <td
              v-for="(column, colIndex) in visibleColumns"
              :key="column.key"
              :class="[
                'gx-td whitespace-nowrap',
                getAdaptivePaddingClass(),
                getStickyColumnClass(column, colIndex),
                column.class
              ]"
              :style="columnStyle(column, colIndex)"
            >
              <slot :name="`cell-${column.key}`"
                    :row="item.row"
                    :value="item.row[column.key]"
                    :expanded="actionsExpanded">
                {{ column.formatter
                   ? column.formatter(item.row[column.key], item.row)
                   : item.row[column.key] }}
              </slot>
            </td>
          </tr>
          <tr v-if="virtualPaddingBottom > 0" aria-hidden="true">
            <td :colspan="tableColumnCount"
                :style="{ height: virtualPaddingBottom + 'px', padding: 0, border: 'none' }">
            </td>
          </tr>
        </template>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted, watch, nextTick, type ComponentPublicInstance } from 'vue'
import { useVirtualizer, observeElementRect as observeElementRectDefault } from '@tanstack/vue-virtual'
import { useI18n } from 'vue-i18n'
import { GxIcon } from '@/components/icons'
import type { Column } from './types'
import { SELECT_COL_WIDTH } from './internal/tableLayout'
import { useOverlayLayer } from './internal/overlayStack'
import { useModalPortal } from './internal/modalPortal'
import GxButton from './GxButton.vue'
import GxEmptyImage from './GxEmptyImage.vue'

const { t } = useI18n()

const selectStickyClass = computed(() => (props.stickyFirstColumn ? 'sticky-col sticky-col-left-first' : ''))

const selectColStyle = {
  width: `${SELECT_COL_WIDTH}px`,
  minWidth: `${SELECT_COL_WIDTH}px`,
  maxWidth: `${SELECT_COL_WIDTH}px`
}

const desktopViewportQuery = '(min-width: 768px)'
const isDesktopViewport = ref(
  typeof window === 'undefined' ? true : window.matchMedia(desktopViewportQuery).matches
)

const emit = defineEmits<{
  sort: [key: string, order: 'asc' | 'desc']
  rowClick: [row: any]
  'update:selectedKeys': [keys: Array<string | number>]
  selectionChange: [keys: Array<string | number>]
}>()

// 表格容器引用
const tableWrapperRef = ref<HTMLElement | null>(null)
const tableViewportWidth = ref(0)
const isScrollable = ref(false)
const actionsColumnNeedsExpanding = ref(false)

// --- 虚拟滚动「整表空白」根治 ---
// 根因:本组件根 .table-wrapper 为 flex:1 / min-h-0,高度由父级 flex 链决定。@tanstack 虚拟化器
// 仅在 observeElementRect 回调里写 scrollRect;一旦该回调读到 0 高度(加载瞬间 flex 未结算,或
// 滚动中动态行高校正触发的 reflow),scrollRect 被钉死为 0 → calculateRange 返回 null → 整表空白。
// 对策(见下方 virtualizer 选项):
//   1) 覆写 observeElementRect,直接丢弃 height<=0 的读数,scrollRect 永不被钉成 0;
//   2) initialRect 给一屏兜底高度,首个有效读数到来前也有行可渲染,绝不空白。
// 兜底高度:表格区域大致 = 视口高度 - 顶栏/外边距/筛选/分页 ≈ 320px
const estimatedViewportHeight = () => {
  if (typeof window === 'undefined') return 600
  return Math.max(window.innerHeight - 320, 400)
}

// 覆写默认 observeElementRect:过滤掉 0 高度读数(根治整表空白的关键)
const observeElementRectNonZero = (
  instance: any,
  cb: (rect: { width: number; height: number }) => void
) => observeElementRectDefault(instance, (rect) => {
  if (rect.height > 0) cb(rect)
})

// 检查是否可滚动
const checkScrollable = () => {
  if (tableWrapperRef.value) {
    tableViewportWidth.value = tableWrapperRef.value.clientWidth
    isScrollable.value = tableWrapperRef.value.scrollWidth > tableWrapperRef.value.clientWidth
  }
}

// 检查操作列是否需要展开
const checkActionsColumnWidth = () => {
  if (!props.expandableActions) {
    actionsColumnNeedsExpanding.value = false
    actionsExpanded.value = false
    return
  }
  if (!tableWrapperRef.value) return

  // 查找第一行的操作列单元格
  const firstActionCell = tableWrapperRef.value.querySelector('tbody tr:first-child td:last-child')
  if (!firstActionCell) return

  // 查找操作列内容的容器div
  const actionsContainer = firstActionCell.querySelector('div')
  if (!actionsContainer) return

  // 临时展开以测量完整宽度
  const wasExpanded = actionsExpanded.value
  actionsExpanded.value = true

  // 等待DOM更新
  nextTick(() => {
    // 测量所有按钮的总宽度
    const actionItems = actionsContainer.querySelectorAll('button, a, [role="button"]')
    if (actionItems.length <= 2) {
      actionsColumnNeedsExpanding.value = false
      actionsExpanded.value = wasExpanded
      return
    }

    // 计算所有按钮的总宽度（包括gap）
    let totalWidth = 0
    actionItems.forEach((item, index) => {
      totalWidth += (item as HTMLElement).offsetWidth
      if (index < actionItems.length - 1) {
        totalWidth += 4 // gap-1 = 4px
      }
    })

    // 获取单元格可用宽度（减去padding）
    const cellWidth = (firstActionCell as HTMLElement).clientWidth - 32 // 减去左右padding

    // 如果总宽度超过可用宽度，需要展开功能
    actionsColumnNeedsExpanding.value = totalWidth > cellWidth

    // 恢复原来的展开状态
    actionsExpanded.value = wasExpanded
  })
}

// 监听尺寸变化
let resizeObserver: ResizeObserver | null = null
let resizeHandler: (() => void) | null = null
let desktopViewportMediaQuery: MediaQueryList | null = null
let desktopViewportListener: ((event: MediaQueryListEvent) => void) | null = null

const detachDesktopTableTracking = () => {
  resizeObserver?.disconnect()
  resizeObserver = null
  if (resizeHandler) {
    window.removeEventListener('resize', resizeHandler)
    resizeHandler = null
  }
}

const attachDesktopTableTracking = () => {
  checkScrollable()
  checkActionsColumnWidth()
  if (tableWrapperRef.value && typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(() => {
      checkScrollable()
      checkActionsColumnWidth()
    })
    resizeObserver.observe(tableWrapperRef.value)
  } else {
    // 降级方案：不支持 ResizeObserver 时使用 window resize
    resizeHandler = () => {
      checkScrollable()
      checkActionsColumnWidth()
    }
    window.addEventListener('resize', resizeHandler)
  }
}

onMounted(() => {
  if (typeof window !== 'undefined') {
    desktopViewportMediaQuery = window.matchMedia(desktopViewportQuery)
    isDesktopViewport.value = desktopViewportMediaQuery.matches
    desktopViewportListener = (event: MediaQueryListEvent) => {
      isDesktopViewport.value = event.matches
    }
    if (typeof desktopViewportMediaQuery.addEventListener === 'function') {
      desktopViewportMediaQuery.addEventListener('change', desktopViewportListener)
    } else {
      desktopViewportMediaQuery.addListener(desktopViewportListener)
    }
  }
})

onUnmounted(() => {
  detachDesktopTableTracking()
  if (desktopViewportMediaQuery && desktopViewportListener) {
    if (typeof desktopViewportMediaQuery.removeEventListener === 'function') {
      desktopViewportMediaQuery.removeEventListener('change', desktopViewportListener)
    } else {
      desktopViewportMediaQuery.removeListener(desktopViewportListener)
    }
    desktopViewportListener = null
  }
  desktopViewportMediaQuery = null
})

interface Props {
  columns: Column[]
  data: any[]
  loading?: boolean
  stickyFirstColumn?: boolean
  stickyActionsColumn?: boolean
  expandableActions?: boolean
  actionsCount?: number // 操作按钮总数，用于判断是否需要展开功能
  rowKey?: string | ((row: any) => string | number)
  /**
   * Default sort configuration (only applied when there is no persisted sort state)
   */
  defaultSortKey?: string
  defaultSortOrder?: 'asc' | 'desc'
  /**
   * Persist sort state (key + order) to localStorage using this key.
   * If provided, DataTable will load the stored sort state on mount.
   */
  sortStorageKey?: string
  /**
   * Enable server-side sorting mode. When true, clicking sort headers
   * will emit 'sort' events instead of performing client-side sorting.
   */
  serverSideSort?: boolean
  /** Emit 'rowClick' on row/card click and show pointer cursor (interactive cells should @click.stop) */
  clickableRows?: boolean
  /** Estimated row height in px for the virtualizer (default 48) */
  estimateRowHeight?: number
  /** Number of rows to render beyond the visible area (default 5) */
  overscan?: number
  /**
   * Only virtualize when the row count exceeds this threshold (default 100).
   * Smaller lists render in full, avoiding the scroll-compensation jank caused by
   * estimated-vs-actual row heights when rows have variable height.
   */
  virtualizeThreshold?: number
  /** Enable controlled row selection. Stable row keys are strongly recommended. */
  selectable?: boolean
  /** Selected row keys. Keys outside the current data page are preserved. */
  selectedKeys?: Array<string | number>
  /** Accessible label for a row selection checkbox. */
  selectionLabel?: string | ((row: any) => string)
  /** Optional predicate to disable selection checkboxes for specific rows. */
  rowSelectable?: (row: any) => boolean
  /** Optional tooltip shown when a row's selection checkbox is disabled. */
  rowSelectDisabledTitle?: (row: any) => string | undefined
  /** The tighter cell padding (12px) whatever the column count, for a wide table that must fit its box. */
  dense?: boolean
  /**
   * AIStack DataTable column settings: a 列设置 gear in the last header cell opens a checkbox list that shows / hides
   * the titled columns (kept per table instance). `false` for a table with its own column menu.
   */
  columnSettings?: boolean
  /** Extra classes of a row (desktop row and mobile card), e.g. muted text for a row that is there to be complete. */
  rowClass?: (row: any) => string | undefined
}

const props = withDefaults(defineProps<Props>(), {
  loading: false,
  stickyFirstColumn: true,
  stickyActionsColumn: true,
  expandableActions: true,
  defaultSortOrder: 'asc',
  serverSideSort: false,
  selectable: false,
  selectedKeys: () => [],
  columnSettings: true
})

const sortKey = ref<string>('')
const sortOrder = ref<'asc' | 'desc'>('asc')
const actionsExpanded = ref(false)

type PersistedSortState = {
  key: string
  order: 'asc' | 'desc'
}

const collator = new Intl.Collator(undefined, {
  numeric: true,
  sensitivity: 'base'
})

const getSortableKeys = () => {
  const keys = new Set<string>()
  for (const col of props.columns) {
    if (col.sortable) keys.add(col.key)
  }
  return keys
}

const normalizeSortKey = (candidate: string) => {
  if (!candidate) return ''
  const sortableKeys = getSortableKeys()
  return sortableKeys.has(candidate) ? candidate : ''
}

const normalizeSortOrder = (candidate: any): 'asc' | 'desc' => {
  return candidate === 'desc' ? 'desc' : 'asc'
}

const readPersistedSortState = (): PersistedSortState | null => {
  if (!props.sortStorageKey) return null
  try {
    const raw = localStorage.getItem(props.sortStorageKey)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<PersistedSortState>
    const key = normalizeSortKey(typeof parsed.key === 'string' ? parsed.key : '')
    if (!key) return null
    return { key, order: normalizeSortOrder(parsed.order) }
  } catch {
    // 本地存储不可用或数据损坏：忽略并回退默认排序
    return null
  }
}

const writePersistedSortState = (state: PersistedSortState) => {
  if (!props.sortStorageKey) return
  try {
    localStorage.setItem(props.sortStorageKey, JSON.stringify(state))
  } catch {
    // 本地存储不可用：忽略，排序仅在当前会话生效
  }
}

const resolveInitialSortState = (): PersistedSortState | null => {
  const persisted = readPersistedSortState()
  if (persisted) return persisted

  const key = normalizeSortKey(props.defaultSortKey || '')
  if (!key) return null
  return { key, order: normalizeSortOrder(props.defaultSortOrder) }
}

const applySortState = (state: PersistedSortState | null) => {
  if (!state) return
  sortKey.value = state.key
  sortOrder.value = state.order
}

const getSortIndicatorClass = (key: string, order: 'asc' | 'desc') => {
  return sortKey.value === key && sortOrder.value === order
    ? 'text-brand-500'
    : 'text-ink-300 transition-colors'
}

const getColumnAriaSort = (key: string) => {
  if (sortKey.value !== key) return 'none'
  return sortOrder.value === 'asc' ? 'ascending' : 'descending'
}

const getHeaderContentAlignmentClass = (column: Column) => {
  const className = column.class || ''
  if (className.includes('text-center')) return 'justify-center'
  if (className.includes('text-right')) return 'justify-end'
  return 'justify-start'
}

const isNullishOrEmpty = (value: any) => value === null || value === undefined || value === ''

const toFiniteNumberOrNull = (value: any): number | null => {
  if (typeof value === 'number') return Number.isFinite(value) ? value : null
  if (typeof value === 'boolean') return value ? 1 : 0
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (!trimmed) return null
    const n = Number(trimmed)
    return Number.isFinite(n) ? n : null
  }
  return null
}

const toSortableString = (value: any): string => {
  if (value === null || value === undefined) return ''
  if (typeof value === 'string') return value
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  if (value instanceof Date) return value.toISOString()
  try {
    return JSON.stringify(value)
  } catch {
    return String(value)
  }
}

const compareSortValues = (a: any, b: any): number => {
  const aEmpty = isNullishOrEmpty(a)
  const bEmpty = isNullishOrEmpty(b)
  if (aEmpty && bEmpty) return 0
  if (aEmpty) return 1
  if (bEmpty) return -1

  const aNum = toFiniteNumberOrNull(a)
  const bNum = toFiniteNumberOrNull(b)
  if (aNum !== null && bNum !== null) {
    if (aNum === bNum) return 0
    return aNum < bNum ? -1 : 1
  }

  const aStr = toSortableString(a)
  const bStr = toSortableString(b)
  const res = collator.compare(aStr, bStr)
  if (res === 0) return 0
  return res < 0 ? -1 : 1
}
const resolveStableRowKey = (row: any): string | number | undefined => {
  if (typeof props.rowKey === 'function') {
    const key = props.rowKey(row)
    return key ?? undefined
  }
  if (typeof props.rowKey === 'string' && props.rowKey) {
    const key = row?.[props.rowKey]
    return key ?? undefined
  }
  const key = row?.id
  return key ?? undefined
}

const resolveRowKey = (row: any, index: number) => resolveStableRowKey(row) ?? index

// --- 列设置（AIStack DataTableColumnSettingsControl）---
const hiddenKeys = ref<Set<string>>(new Set())
/** A column's `defaultHidden` applies once, when the column first appears; the user's choice wins afterwards. */
const seenColumnKeys = new Set<string>()
watch(
  () => props.columns.map((c) => c.key).join('\u0000'),
  () => {
    let next: Set<string> | null = null
    for (const column of props.columns) {
      if (seenColumnKeys.has(column.key)) continue
      seenColumnKeys.add(column.key)
      if (column.defaultHidden && column.hideable !== false) (next ??= new Set(hiddenKeys.value)).add(column.key)
    }
    if (next) hiddenKeys.value = next
  },
  { immediate: true }
)
/** The titled columns the settings list; the actions column (操作) always stays. */
const settingOptions = computed(() =>
  props.columns.filter((column) => column.key !== 'actions' && column.key !== 'select' && !!column.label && column.hideable !== false)
)
const shownOptionCount = computed(() => settingOptions.value.filter((column) => !hiddenKeys.value.has(column.key)).length)
const visibleColumns = computed(() => props.columns.filter((column) => !hiddenKeys.value.has(column.key)))
const showColumnSettings = computed(() => props.columnSettings && settingOptions.value.length > 0)
const settingsAt = (index: number) => showColumnSettings.value && index === visibleColumns.value.length - 1

function setColumnShown(key: string, shown: boolean) {
  const next = new Set(hiddenKeys.value)
  if (shown) next.delete(key)
  else next.add(key)
  hiddenKeys.value = next
}

const settingsOpen = ref(false)
const settingsAnchor = ref<HTMLElement | null>(null)
const settingsPanel = ref<HTMLElement | null>(null)
const settingsRect = ref<DOMRect | null>(null)
const setSettingsAnchor = (el: Element | ComponentPublicInstance | null) => {
  settingsAnchor.value = el instanceof HTMLElement ? el : null
}
const setSettingsPanel = (el: Element | ComponentPublicInstance | null) => {
  settingsPanel.value = el instanceof HTMLElement ? el : null
}
const settingsPortal = useModalPortal(settingsAnchor, settingsOpen)

function closeSettings(refocus = false) {
  if (!settingsOpen.value) return
  settingsOpen.value = false
  if (refocus) settingsAnchor.value?.querySelector<HTMLElement>('button')?.focus()
}

const { zIndex: settingsZ } = useOverlayLayer(settingsOpen, {
  close: () => closeSettings(true),
  closeOnOutside: true,
  contains: (target) => !!(settingsAnchor.value?.contains(target) || settingsPanel.value?.contains(target))
})

const measureSettings = () => {
  if (settingsAnchor.value) settingsRect.value = settingsAnchor.value.getBoundingClientRect()
}

// antd Popover placement bottomRight: the panel's right edge on the trigger's, below it with the arrow in between,
// the arrow pointing at the trigger's centre.
const SETTINGS_GAP = 12
const settingsStyle = computed(() => {
  const r = settingsRect.value
  if (!r) return { position: 'fixed' as const, visibility: 'hidden' as const }
  return {
    position: 'fixed' as const,
    top: `${r.bottom + SETTINGS_GAP}px`,
    right: `${Math.max(8, window.innerWidth - r.right)}px`,
    zIndex: String(settingsZ.value)
  }
})
/** The arrow's distance from the panel's right edge: under the trigger's centre. */
const settingsArrowRight = computed(() => {
  const r = settingsRect.value
  if (!r) return 0
  const panelRight = window.innerWidth - Math.max(8, window.innerWidth - r.right)
  return panelRight - (r.left + r.width / 2)
})

watch(settingsOpen, async (open) => {
  if (open) {
    measureSettings()
    window.addEventListener('scroll', measureSettings, { capture: true, passive: true })
    window.addEventListener('resize', measureSettings)
    await nextTick()
    measureSettings()
    settingsPanel.value?.querySelector<HTMLElement>('input:not(:disabled)')?.focus()
  } else {
    window.removeEventListener('scroll', measureSettings, { capture: true })
    window.removeEventListener('resize', measureSettings)
  }
})
onUnmounted(() => {
  window.removeEventListener('scroll', measureSettings, { capture: true })
  window.removeEventListener('resize', measureSettings)
})

// 列宽：操作列默认 120（AIStack withRowActionsColumn）；末列带齿轮时至少容下「标题 + 齿轮」（标题宽 + 72）
const ACTIONS_COLUMN_WIDTH = 120
const SETTINGS_HEADER_EXTRA = 72
const columnStyle = (column: Column, index: number) => {
  let width = column.width === undefined ? (column.key === 'actions' ? ACTIONS_COLUMN_WIDTH : null) : column.width
  if (width === null) return undefined
  if (settingsAt(index)) width = Math.max(width, column.label.length * 12 + SETTINGS_HEADER_EXTRA)
  return { width: `${width}px`, minWidth: `${width}px` }
}

const dataColumns = computed(() => visibleColumns.value.filter((column) => column.key !== 'actions'))
const columnsSignature = computed(() =>
  props.columns.map((column) => `${column.key}:${column.sortable ? '1' : '0'}`).join('|')
)

watch(
  isDesktopViewport,
  async (isDesktop) => {
    detachDesktopTableTracking()
    if (!isDesktop) return
    await nextTick()
    attachDesktopTableTracking()
  },
  { immediate: true, flush: 'post' }
)

// 数据/列变化时重新检查滚动状态
// 注意：不能监听 actionsExpanded，因为 checkActionsColumnWidth 会临时修改它，会导致无限循环
watch(
  [() => props.data.length, columnsSignature],
  async () => {
    await nextTick()
    checkScrollable()
    checkActionsColumnWidth()
  },
  { flush: 'post' }
)

// 单独监听展开状态变化，只更新滚动状态
watch(actionsExpanded, async () => {
  await nextTick()
  checkScrollable()
})

const handleSort = (key: string) => {
  let newOrder: 'asc' | 'desc' = props.columns.find((c) => c.key === key)?.firstSort ?? 'asc'
  if (sortKey.value === key) {
    newOrder = sortOrder.value === 'asc' ? 'desc' : 'asc'
  }

  if (props.serverSideSort) {
    // Server-side sort mode: emit event and update internal state for UI feedback
    sortKey.value = key
    sortOrder.value = newOrder
    emit('sort', key, newOrder)
  } else {
    // Client-side sort mode: just update internal state
    sortKey.value = key
    sortOrder.value = newOrder
  }
}

const sortedData = computed(() => {
  // Server-side sort mode: return data as-is (server handles sorting)
  if (props.serverSideSort || !sortKey.value || !props.data) return props.data

  const key = sortKey.value
  const order = sortOrder.value

  // Stable sort (tie-break with original index) to avoid jitter when values are equal.
  return props.data
    .map((row, index) => ({ row, index }))
    .sort((a, b) => {
      const cmp = compareSortValues(a.row?.[key], b.row?.[key])
      if (cmp !== 0) return order === 'asc' ? cmp : -cmp
      return a.index - b.index
    })
    .map(item => item.row)
})

const isRowSelectable = (row: any): boolean => (props.rowSelectable ? props.rowSelectable(row) : true)
const getRowSelectDisabledTitle = (row: any): string | undefined =>
  isRowSelectable(row) ? undefined : props.rowSelectDisabledTitle?.(row)

const tableColumnCount = computed(() => visibleColumns.value.length + (props.selectable ? 1 : 0))
const liveSelectedKeys = ref<Array<string | number>>([...props.selectedKeys])
watch(
  () => props.selectedKeys,
  (v) => {
    liveSelectedKeys.value = [...v]
  },
  { deep: true }
)
const selectedKeySet = computed(() => new Set(liveSelectedKeys.value))
const visibleRowKeys = computed(() =>
  (sortedData.value ?? [])
    .map((row, index) => ({ row, key: resolveRowKey(row, index) }))
    .filter(({ row }) => isRowSelectable(row))
    .map(({ key }) => key)
)
const allVisibleSelected = computed(() =>
  visibleRowKeys.value.length > 0
  && visibleRowKeys.value.every((key) => selectedKeySet.value.has(key))
)
const someVisibleSelected = computed(() => {
  if (allVisibleSelected.value) return false
  return visibleRowKeys.value.some((key) => selectedKeySet.value.has(key))
})

const emitSelection = (next: Set<string | number>) => {
  const keys = Array.from(next)
  liveSelectedKeys.value = keys
  emit('update:selectedKeys', keys)
  emit('selectionChange', keys)
  void nextTick(() => {
    liveSelectedKeys.value = [...props.selectedKeys]
  })
}

const isRowSelected = (row: any, index: number) =>
  selectedKeySet.value.has(resolveRowKey(row, index))

const getRowSelectionLabel = (row: any, index: number) => {
  if (typeof props.selectionLabel === 'function') return props.selectionLabel(row)
  if (props.selectionLabel) return props.selectionLabel
  return `${t('common.selectOption')} ${resolveRowKey(row, index)}`
}

const toggleRowSelection = (row: any, index: number, checked: boolean) => {
  if (!isRowSelectable(row)) return
  const next = new Set(liveSelectedKeys.value)
  const key = resolveRowKey(row, index)
  if (checked) next.add(key)
  else next.delete(key)
  emitSelection(next)
}

const toggleAllVisible = (checked: boolean) => {
  const next = new Set(liveSelectedKeys.value)
  for (const key of visibleRowKeys.value) {
    if (checked) next.add(key)
    else next.delete(key)
  }
  emitSelection(next)
}

const onRowCheckboxChange = (row: any, index: number, event: Event) => {
  const target = event.target as HTMLInputElement
  toggleRowSelection(row, index, target.checked)
  void nextTick(() => {
    target.checked = isRowSelected(row, index)
  })
}

const onAllCheckboxChange = (event: Event) => {
  const target = event.target as HTMLInputElement
  toggleAllVisible(target.checked)
  void nextTick(() => {
    target.checked = allVisibleSelected.value
    target.indeterminate = someVisibleSelected.value
  })
}

// --- Virtual scrolling ---
// 是否启用虚拟化:仅桌面端且行数超过阈值时开启。小列表全量渲染,彻底绕开虚拟器的
// 估算/测量/滚动补偿链路,消除可变行高导致的滚动抖动。
const shouldVirtualize = computed(() =>
  isDesktopViewport.value && (sortedData.value?.length ?? 0) > (props.virtualizeThreshold ?? 100)
)

const rowVirtualizer = useVirtualizer(computed(() => ({
  count: shouldVirtualize.value ? (sortedData.value?.length ?? 0) : 0,
  getScrollElement: () => tableWrapperRef.value,
  // 用行主键(与模板 :key 一致)而非默认的 index 作为 itemSizeCache 键,
  // 这样排序/筛选/跨阈值来回都能复用正确的已测行高,而不是残留的按 index 缓存 → 消除高度校正抖动。
  getItemKey: (index: number) => {
    const row = sortedData.value?.[index]
    return row != null ? resolveRowKey(row, index) : index
  },
  estimateSize: () => props.estimateRowHeight ?? 48,
  overscan: props.overscan ?? 5,
  // 兜底高度:首个有效高度读数到来前,先按一屏渲染,避免空白帧
  initialRect: { width: 0, height: estimatedViewportHeight() },
  // 关键:过滤 0 高度读数,杜绝 scrollRect 被钉成 0 → calculateRange 返回 null → 整表空白
  observeElementRect: observeElementRectNonZero,
  // 把测量类 ResizeObserver 回调批到 rAF,避免滚动中同步 reflow 风暴导致的校正抖动/空白
  useAnimationFrameWithResizeObserver: true,
})))

const virtualItems = computed(() => rowVirtualizer.value.getVirtualItems())

const virtualPaddingTop = computed(() => {
  const items = virtualItems.value
  return items.length > 0 ? items[0].start : 0
})

const virtualPaddingBottom = computed(() => {
  const items = virtualItems.value
  if (items.length === 0) return 0
  return rowVirtualizer.value.getTotalSize() - items[items.length - 1].end
})

const measureElement = (el: any) => {
  if (el) {
    rowVirtualizer.value.measureElement(el as Element)
  }
}

type RowIdentityToken = string | number | object | symbol

const rowIdentityKeys = computed<RowIdentityToken[]>(() =>
  (sortedData.value ?? []).map((row) => {
    const stableKey = resolveStableRowKey(row)
    if (stableKey !== undefined) return stableKey

    // Object references survive pure reordering but change across page/filter results.
    // Primitive rows have no stable identity, so force conservative invalidation.
    return row !== null && typeof row === 'object' ? row : Symbol('unstable-row')
  })
)

const hasSameRowIdentitySet = (
  current: RowIdentityToken[],
  previous: RowIdentityToken[]
) => {
  if (current.length !== previous.length) return false
  const currentKeys = new Set(current)
  const previousKeys = new Set(previous)
  // Duplicate keys make row-to-cache ownership ambiguous, even when the unique
  // key set looks unchanged (for example [1, 1, 2] -> [1, 2, 2]).
  if (currentKeys.size !== current.length || previousKeys.size !== previous.length) return false
  return [...currentKeys].every(key => previousKeys.has(key))
}

watch(
  rowIdentityKeys,
  (current, previous) => {
    if (hasSameRowIdentitySet(current, previous)) return

    // The virtualizer owns caches across option updates. A new page/filter result
    // must release detached rows and sizes, while pure reordering keeps them.
    rowVirtualizer.value.measureElement(null)
    rowVirtualizer.value.measure()
  },
  { flush: 'post' }
)

// 统一的渲染行列表:虚拟化开启时只取窗口内的行(需 measure 交给虚拟器测量),
// 关闭时取全部行(无需测量)。模板据此渲染,两种模式共用同一套单元格结构。
const renderRows = computed<Array<{ index: number; row: any; measure: boolean }>>(() => {
  const data = sortedData.value ?? []
  if (shouldVirtualize.value) {
    return virtualItems.value.map(vr => ({ index: vr.index, row: data[vr.index], measure: true }))
  }
  return data.map((row, index) => ({ index, row, measure: false }))
})

const hasActionsColumn = computed(() => {
  return props.columns.some(column => column.key === 'actions')
})

const hasSelectColumn = computed(() => {
  return visibleColumns.value.length > 0 && visibleColumns.value[0].key === 'select'
})

// 生成固定列的 CSS 类
const getStickyColumnClass = (column: Column, index: number) => {
  const classes: string[] = []

  if (props.stickyFirstColumn) {
    if (props.selectable) {
      // 内置勾选列固定在最左，第一个数据列紧随其后（偏移量 = --select-col-width）
      if (index === 0) classes.push('sticky-col sticky-col-left-second')
    } else if (hasSelectColumn.value) {
      // 如果第一列是勾选列，固定前两列（勾选+名称）
      if (index === 0) {
        classes.push('sticky-col sticky-col-left-first')
      } else if (index === 1) {
        classes.push('sticky-col sticky-col-left-second')
      }
    } else {
      // 否则只固定第一列
      if (index === 0) {
        classes.push('sticky-col sticky-col-left')
      }
    }
  }

  // 操作列固定（最后一列）
  if (props.stickyActionsColumn && column.key === 'actions') {
    classes.push('sticky-col sticky-col-right')
  }

  return classes.join(' ')
}

// 根据列数自适应调整内边距
const getAdaptivePaddingClass = () => {
  const columnCount = visibleColumns.value.length

  // 列数越多，内边距越小
  // 单元格内边距默认 16px，仅在列数很多时收紧
  return props.dense || columnCount >= 10 ? 'px-3' : 'px-4'
}

// Init + keep persisted sort state consistent with current columns
const didInitSort = ref(false)

onMounted(() => {
  const initial = resolveInitialSortState()
  applySortState(initial)
  didInitSort.value = true
})

watch(
  columnsSignature,
  () => {
    // If current sort key is no longer sortable/visible, fall back to default/persisted.
    const normalized = normalizeSortKey(sortKey.value)
    if (!sortKey.value) {
      const initial = resolveInitialSortState()
      applySortState(initial)
      return
    }

    if (!normalized) {
      const fallback = resolveInitialSortState()
      if (fallback) {
        applySortState(fallback)
      } else {
        sortKey.value = ''
        sortOrder.value = 'asc'
      }
    }
  },
  { flush: 'post' }
)

// A parent that drives the default (a list whose sort is in the URL: Back / Forward) moves the arrow with it.
watch(
  () => [props.defaultSortKey, props.defaultSortOrder] as const,
  ([key, order], [prevKey, prevOrder]) => {
    if (key === prevKey && order === prevOrder) return
    const k = normalizeSortKey(key || '')
    if (k) applySortState({ key: k, order: normalizeSortOrder(order) })
  }
)

watch(
  [sortKey, sortOrder],
  ([nextKey, nextOrder]) => {
    if (!didInitSort.value) return
    if (!props.sortStorageKey) return
    const key = normalizeSortKey(nextKey)
    if (!key) return
    writePersistedSortState({ key, order: normalizeSortOrder(nextOrder) })
  },
  { flush: 'post' }
)

defineExpose({
  virtualizer: rowVirtualizer,
  shouldVirtualize,
  sortedData,
  resolveRowKey,
  tableWrapperEl: tableWrapperRef,
})
</script>

<style scoped>
/* 表格横向滚动 */
.table-wrapper {
  position: relative;
  overflow-x: auto;
  overflow-y: auto;
  flex: 1;
  min-height: 0;
  isolation: isolate;
}

/* 表头容器，确保在滚动时覆盖表体内容 */
.table-wrapper .table-header {
  position: sticky;
  top: 0;
  z-index: 200;
  background-color: var(--table-header-bg);
}

/* 表体保持在表头下方 */
.table-body {
  position: relative;
  z-index: 0;
}

/* 所有表头单元格固定在顶部 */
.sticky-header-cell {
  position: sticky;
  top: 0;
  z-index: 210; /* 必须高于所有表体内容 */
  background-color: var(--table-header-bg);
}

/* Sticky 列基础样式 */
.sticky-col {
  position: sticky;
  z-index: 20; /* 表体固定列 */
}

/* 单列固定（无勾选列时） */
.sticky-col-left {
  left: 0;
}

/* 双列固定（有勾选列时）：第一列（勾选） */
.sticky-col-left-first {
  left: 0;
}

/* 双列固定（有勾选列时）：第二列（名称） */
.sticky-col-left-second {
  left: var(--select-col-width);
}

/* 操作列固定 */
.sticky-col-right {
  right: 0;
}

/* 表头 sticky 列 - 需要比普通表头单元格更高的 z-index */
.sticky-header-cell.sticky-col {
  z-index: 220; /* 高于普通表头单元格和表体固定列 */
}

/* 表体 sticky 列背景 */
tbody .sticky-col {
  background-color: var(--surface);
}

/* antd Table 单元格（antdComponentTokens.Table）：表头 36px / 12px 半粗、--table-header-* 色；单元格 --table-cell-padding-block / 20px 行高 */
.gx-th {
  height: 36px;
  font-size: var(--font-size-sm);
  line-height: 16px;
  font-weight: var(--table-header-weight);
  letter-spacing: 0.01em;
  color: var(--table-header-color);
  background-color: var(--table-header-bg);
}
.gx-th-sortable:hover {
  background-color: var(--table-row-hover-bg);
}
.gx-td {
  height: 48px;
  padding-top: var(--table-cell-padding-block);
  padding-bottom: var(--table-cell-padding-block);
  font-size: var(--font-size);
  line-height: 20px;
  color: var(--color-text);
}
/* A row coloured through `rowClass` colours its cells too. */
.gx-tr.gx-tr-styled > .gx-td {
  color: inherit;
}
.gx-tr {
  background-color: var(--surface);
}
.gx-tr:hover,
.gx-tr:hover .sticky-col {
  background-color: var(--table-row-hover-bg);
}
.gx-tr.is-selected,
.gx-tr.is-selected .sticky-col {
  background-color: var(--table-row-selected-bg);
}

/* 列设置弹层（antd Popover bottomRight：12px 内边距，上沿一个 16×8 的箭头指向齿轮） */
.gx-column-settings {
  padding: 12px;
}
.gx-column-settings-arrow {
  position: absolute;
  top: -5.65px;
  width: 11.3px;
  height: 11.3px;
  border-top-left-radius: 2px;
  background: var(--color-bg-elevated);
  transform: translateX(50%) rotate(45deg);
  pointer-events: none;
}

/* antd 表头单元格分隔线：1.6em 高的竖线，末列与勾选列除外 */
.gx-th {
  position: sticky;
}
.gx-th:not(:last-child)::before {
  content: '';
  position: absolute;
  top: 50%;
  right: 0;
  width: 1px;
  height: 1.6em;
  transform: translateY(-50%);
  background-color: var(--table-header-split);
}

/* 阴影只在可滚动时显示 */
/* 单列固定右侧阴影 */
.is-scrollable .sticky-col-left::after {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  width: 10px;
  transform: translateX(100%);
  background: linear-gradient(to right, var(--table-fixed-shadow), transparent);
  pointer-events: none;
}

/* 双列固定：只在第二列显示阴影 */
.is-scrollable .sticky-col-left-second::after {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  width: 10px;
  transform: translateX(100%);
  background: linear-gradient(to right, var(--table-fixed-shadow), transparent);
  pointer-events: none;
}

/* 操作列左侧阴影 */
.is-scrollable .sticky-col-right::before {
  content: '';
  position: absolute;
  top: 0;
  left: 0;
  bottom: 0;
  width: 10px;
  transform: translateX(-100%);
  background: linear-gradient(to left, var(--table-fixed-shadow), transparent);
  pointer-events: none;
}

</style>

<style>
.table-wrapper {
  scrollbar-width: thin;
  scrollbar-color: var(--scrollbar-thumb) transparent;
}

.table-wrapper::-webkit-scrollbar {
  height: 10px;
  width: 10px;
}

.table-wrapper::-webkit-scrollbar-thumb {
  background-color: var(--scrollbar-thumb);
  border-radius: 6px;
  border: 2px solid transparent;
  background-clip: padding-box;
}

.table-wrapper::-webkit-scrollbar-thumb:hover {
  background-color: var(--scrollbar-thumb-hover);
}
</style>
