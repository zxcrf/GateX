<template>
  <div
    ref="root"
    class="table-wrapper gx-table-root"
    :class="{ 'is-scrollable': scrollable }"
    data-test="tree-table"
  >
    <table class="gx-table min-w-max" :aria-busy="loading || undefined">
      <thead>
        <tr>
          <th
            v-for="(col, ci) in columns"
            :key="col.key"
            scope="col"
            :class="['sticky-header-cell', stickyClass(col, ci), col.class]"
            :style="stickyStyle(col)"
          >
            {{ col.label }}
          </th>
        </tr>
      </thead>
      <tbody>
        <template v-if="loading && flat.length === 0">
          <tr v-for="i in 4" :key="i">
            <td v-for="col in columns" :key="col.key"><div class="gx-skeleton h-4 w-3/4"></div></td>
          </tr>
        </template>
        <tr v-else-if="flat.length === 0">
          <td :colspan="columns.length" class="h-[180px] text-center align-middle text-description">
            <slot name="empty">{{ t('empty.noData') }}</slot>
          </td>
        </tr>
        <tr
          v-for="item in flat"
          :key="item.row.id"
          :data-level="item.depth + 1"
          data-test="tree-row"
          :data-id="item.row.id"
        >
          <td
            v-for="(col, ci) in columns"
            :key="col.key"
            :class="['whitespace-nowrap', stickyClass(col, ci), col.class]"
            :style="stickyStyle(col)"
          >
            <div v-if="ci === 0" class="flex items-center" :style="{ paddingLeft: `${item.depth * 20}px` }">
              <button
                v-if="item.hasChildren"
                type="button"
                class="gx-btn gx-btn-text mr-1 h-5 w-5 min-w-0 p-0 text-icon"
                :aria-label="item.open ? t('house.tree.collapse') : t('house.tree.expand')"
                :aria-expanded="item.open"
                data-test="tree-toggle"
                @click="toggle(item.row.id)"
              >
                <GxIcon name="chevronRight" :class="['transition-transform', item.open && 'rotate-90']" />
              </button>
              <span v-else class="mr-1 inline-block h-5 w-5 shrink-0"></span>
              <slot :name="`cell-${col.key}`" :row="item.row" :depth="item.depth">{{ (item.row as Record<string, unknown>)[col.key] }}</slot>
            </div>
            <slot v-else :name="`cell-${col.key}`" :row="item.row" :depth="item.depth">{{ (item.row as Record<string, unknown>)[col.key] }}</slot>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts" generic="T extends TreeRow">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Column } from '@/components/base'
import { GxIcon } from '@/components/icons'

export interface TreeRow {
  id: number | string
  children?: TreeRow[]
}

const props = withDefaults(
  defineProps<{
    columns: Column[]
    /** Root rows; each row carries its `children`. */
    rows: T[]
    /** Open rows (v-model). Absent = managed here, everything open at first. */
    expanded?: Array<number | string>
    loading?: boolean
    /** Pin the first column left and the `actions` column right, with the same contract GxDataTable/QoS use. */
    stickyFirstColumn?: boolean
    stickyActionsColumn?: boolean
  }>(),
  { expanded: undefined, stickyFirstColumn: true, stickyActionsColumn: true }
)

const emit = defineEmits<{ (e: 'update:expanded', ids: Array<number | string>): void }>()
const { t } = useI18n()

const allIds = (rows: TreeRow[]): Array<number | string> => rows.flatMap((r) => [r.id, ...allIds(r.children ?? [])])

const local = ref<Array<number | string>>(props.expanded ?? allIds(props.rows))
let seen = new Set(allIds(props.rows))
const open = computed(() => new Set(props.expanded ?? local.value))

// New rows (e.g. a team just created) start open; rows the user closed stay closed.
watch(
  () => props.rows,
  (rows) => {
    const now = allIds(rows)
    const fresh = now.filter((id) => !seen.has(id))
    seen = new Set(now)
    if (props.expanded === undefined && fresh.length) local.value = [...local.value.filter((id) => seen.has(id)), ...fresh]
  }
)

function toggle(id: number | string) {
  const next = open.value.has(id) ? [...open.value].filter((x) => x !== id) : [...open.value, id]
  if (props.expanded === undefined) local.value = next
  emit('update:expanded', next)
}

interface Flat {
  row: T
  depth: number
  hasChildren: boolean
  open: boolean
}

const flat = computed<Flat[]>(() => {
  const out: Flat[] = []
  const walk = (rows: TreeRow[], depth: number) => {
    for (const r of rows) {
      const hasChildren = (r.children?.length ?? 0) > 0
      const isOpen = open.value.has(r.id)
      out.push({ row: r as T, depth, hasChildren, open: isOpen })
      if (hasChildren && isOpen) walk(r.children!, depth + 1)
    }
  }
  walk(props.rows, 0)
  return out
})

/** The QoS/GxDataTable contract: the first column pins left, the last (actions) right. */
const stickyClass = (col: Column, ci: number): string => {
  if (props.stickyFirstColumn && ci === 0) return 'sticky-col sticky-col-left'
  if (props.stickyActionsColumn && col.key === 'actions') return 'sticky-col sticky-col-right'
  return ''
}

const stickyStyle = (col: Column): Record<string, string> | undefined =>
  props.stickyActionsColumn && col.key === 'actions' ? { width: '72px', minWidth: '72px', maxWidth: '72px' } : undefined

// The right-edge shadow shows only while the table can actually scroll horizontally.
const root = ref<HTMLElement | null>(null)
const scrollable = ref(false)
let observer: ResizeObserver | undefined

function updateScrollable(): void {
  const el = root.value
  if (el) scrollable.value = el.scrollWidth > el.clientWidth + 1
}

onMounted(() => {
  updateScrollable()
  if (typeof ResizeObserver !== 'undefined' && root.value) {
    observer = new ResizeObserver(() => updateScrollable())
    observer.observe(root.value)
  }
})

onBeforeUnmount(() => observer?.disconnect())

watch(() => props.rows, () => void nextTick(updateScrollable))
watch(() => props.columns, () => void nextTick(updateScrollable))
</script>

<style scoped>
.table-wrapper {
  position: relative;
  height: 100%;
  min-height: 0;
  overflow-x: auto;
  overflow-y: auto;
  isolation: isolate;
}

/* The QoS/GxDataTable header cells: pinned top, above the body. */
.sticky-header-cell {
  position: sticky;
  top: 0;
  z-index: 210;
  background-color: var(--table-header-bg);
}

.sticky-col {
  position: sticky;
  z-index: 20;
}

.sticky-col-right {
  right: 0;
}

.sticky-col-left {
  left: 0;
}

/* Header sticky columns sit above both ordinary header cells and body fixed cells. */
.sticky-header-cell.sticky-col {
  z-index: 220;
}

tbody .sticky-col {
  background-color: var(--surface);
}

/* A compact default row: GxDataTable's `.gx-td` is 48px; the tree table pins rows at 40px. */
.gx-table td {
  height: 40px;
  vertical-align: middle;
}

tr:hover .sticky-col {
  background-color: var(--table-row-hover-bg);
}

/* The QoS right-edge shadow appears only while the table scrolls. */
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
