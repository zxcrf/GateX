<template>
  <!-- AIStack QueryFilter: one row of fields (200-240px each), the actions right after them: 重置 (a brush), 更多/收起, 搜索;
       the page-level actions (the `extra` slot: 新建…) sit in the same row at the far right (AIStack DataTable `extra`). -->
  <!-- `isolate z-10`: the inner z-40 / z-30 only order the row against the 更多 panel; the whole form stays below the sidebar mask. -->
  <!-- 折叠（对齐 AIStack QueryFilter.tsx）：ResizeObserver 量出放得下的默认字段数，其余默认字段和 more 字段留在面板；
       展开时默认字段与 more 字段合成一个序列，按同一组显式列轨排满首行，actions 移到面板底部，extra 隐藏；
       全部放得下时按钮/面板不出现；折叠下限 1 个字段。未量到宽度（无布局环境）时全部显示。 -->
  <form ref="root" class="relative isolate z-10" data-test="query-filter" @submit.prevent="emit('search')" @keydown.enter="onEnter" @keydown.esc="expanded = false">
    <div
      class="relative z-40 flex flex-wrap items-start gap-x-2 gap-y-2 transition-[padding,transform] motion-reduce:transition-none"
      :class="expanded && 'px-3 translate-y-3'"
    >
      <!-- fields and the reset / more / 搜索 group wrap together (AIStack): when space runs out the actions go below the fields, `extra` stays top right -->
      <div class="flex min-w-0 flex-1 flex-wrap items-start gap-2 max-sm:basis-full">
        <!-- `flex-1 min-w-0`: the zone grows to the real available width so clientWidth reflects it — a
             content-sized zone would measure the fields' natural width and collapse/overflow wrongly.
             折叠时单行不换、尾字段裁掉；展开时与面板共用显式列轨，保证列边缘对齐。 -->
        <div
          ref="zoneRef"
          data-test="query-filter-zone"
          :style="gridStyle"
          :class="[
            'min-w-0 flex-1 max-sm:w-full',
            expanded
              ? 'grid grid-cols-1 gap-2 py-1 -my-1 sm:grid-cols-[repeat(var(--qf-grid-columns),minmax(0,1fr))]'
              : 'flex flex-nowrap items-start gap-2 overflow-hidden'
          ]"
        >
          <template v-for="(field, index) in fields" :key="field.key">
            <Teleport :to="morePanelRef" :disabled="!teleportReady || index < primaryCount">
              <!-- Stable wrapper/provider: Teleport and expansion must not remount a field or lose its active registration. -->
              <div :class="expanded ? ['min-w-0', gridSpanClass(hintOf(field.vnode))] : 'contents'">
                <QueryFilterMore v-if="field.more"><VNodeHost :node="field.vnode" /></QueryFilterMore>
                <VNodeHost v-else :node="field.vnode" />
              </div>
            </Teleport>
          </template>
        </div>
        <!-- 折叠态：actions 紧跟字段末尾（sticky 右缘，窄屏仍可点） -->
        <div v-if="!expanded" class="flex shrink-0 items-center gap-2 max-sm:basis-full" data-test="query-filter-actions">
          <button type="button" class="gx-btn gx-btn-md gx-btn-icon-only gx-btn-filled" :aria-label="t('house.filter.reset')" :title="t('house.filter.reset')" data-test="qf-reset" @click="emit('reset')">
            <GxIcon name="brush" class="rotate-[135deg] text-icon" />
          </button>
          <span v-if="canCollapse" class="relative inline-flex">
            <button
              type="button"
              class="gx-btn gx-btn-md gx-btn-icon-only gx-btn-filled"
              :aria-label="expanded ? t('house.filter.collapse') : t('house.filter.expand')"
              :title="expanded ? t('house.filter.collapse') : t('house.filter.expand')"
              :aria-expanded="expanded"
              data-test="qf-more"
              @click="expanded = !expanded"
            >
              <GxIcon name="filter" :class="expanded ? 'text-brand-500' : 'text-tertiary'" />
            </button>
            <span
              v-if="!expanded && activeCount > 0"
              class="pointer-events-none absolute -right-1 -top-1 inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-brand-500 px-1 text-caption font-medium leading-4 text-white"
              data-test="qf-badge"
            >
              {{ activeCount }}
            </span>
          </span>
          <GxButton type="submit" variant="primary" :auto-insert-space="false" class="min-w-[72px]" data-test="qf-search">{{ t('house.filter.search') }}</GxButton>
        </div>
      </div>
      <!-- 页面级操作（新建…）只在折叠态显示；展开时筛选面板占满注意力，它们与筛选输入无关 -->
      <div v-if="!expanded && $slots.extra" class="ml-auto flex shrink-0 flex-wrap items-center gap-2 max-sm:ml-0 max-sm:basis-full" data-test="query-filter-extra">
        <slot name="extra" />
      </div>
    </div>
    <!-- 常驻 DOM（不折叠时 invisible opacity-0）：Teleport 目标必须永远存在，否则折叠触发的那次 patch 里
         Teleport 会往 null 目标上 insertBefore 而崩溃。top-0 覆盖首行，pt-[54px] 为平移后的首行和行距留位。 -->
    <div
      ref="morePanelRef"
      :style="gridStyle"
      class="gx-popover rounded-none absolute inset-x-0 top-0 z-30 grid grid-cols-1 gap-2 px-3 pt-[54px] pb-3 transition-[opacity,transform,visibility] motion-reduce:transition-none sm:grid-cols-[repeat(var(--qf-grid-columns),minmax(0,1fr))]"
      :class="expanded ? 'visible translate-y-0 opacity-100 duration-200 ease-out' : 'pointer-events-none invisible -translate-y-1 opacity-0 duration-[160ms] ease-in'"
      :data-state="expanded ? 'open' : 'closed'"
      data-test="query-filter-more"
    >
      <!-- more 字段已在上方合并序列中渲染；这里只保留展开态操作按钮。 -->
      <!-- 展开态：actions 搬到面板底部一行（跨全列、右对齐） -->
      <div v-if="expanded" class="order-last col-span-full flex items-center justify-end gap-2 max-sm:flex-wrap max-sm:gap-y-2" data-test="query-filter-actions">
        <button type="button" class="gx-btn gx-btn-md gx-btn-icon-only gx-btn-filled" :aria-label="t('house.filter.reset')" :title="t('house.filter.reset')" data-test="qf-reset" @click="emit('reset')">
          <GxIcon name="brush" class="rotate-[135deg] text-icon" />
        </button>
        <span v-if="canCollapse" class="relative inline-flex">
          <button
            type="button"
            class="gx-btn gx-btn-md gx-btn-icon-only gx-btn-filled"
            :aria-label="expanded ? t('house.filter.collapse') : t('house.filter.expand')"
            :title="expanded ? t('house.filter.collapse') : t('house.filter.expand')"
            :aria-expanded="expanded"
            data-test="qf-more"
            @click="expanded = !expanded"
          >
            <GxIcon name="filter" :class="expanded ? 'text-brand-500' : 'text-tertiary'" />
          </button>
          <span
            v-if="!expanded && activeCount > 0"
            class="pointer-events-none absolute -right-1 -top-1 inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-brand-500 px-1 text-caption font-medium leading-4 text-white"
            data-test="qf-badge"
          >
            {{ activeCount }}
          </span>
        </span>
        <GxButton type="submit" variant="primary" :auto-insert-space="false" class="min-w-[72px]" data-test="qf-search">{{ t('house.filter.search') }}</GxButton>
      </div>
    </div>
  </form>
</template>

<script setup lang="ts">
import { Comment, computed, defineComponent, Fragment, onBeforeUnmount, onMounted, provide, ref, Text, useTemplateRef, watch, type PropType, type Ref, type VNode } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { queryFilterKey } from './queryFilterContext'
import QueryFilterMore from './QueryFilterMore.vue'
import {
  countGridColumns,
  countVisibleFields,
  effectiveGridSpan,
  sliceByColumnUnits,
  type QueryFilterFieldHint
} from './queryFilterMath'

const props = withDefaults(
  defineProps<{
    /**
     * Open the 更多 panel by itself when a hidden filter is active at mount or turns active (a URL, say). Off where
     * the page sets the hidden filters on entry (a preset the panel would only cover the list with): the count on
     * the filter button says they are there.
     */
    autoOpen?: boolean
  }>(),
  { autoOpen: true }
)
const emit = defineEmits<{ (e: 'search'): void; (e: 'reset'): void }>()
const slots = defineSlots<{ default?: () => unknown; more?: () => unknown; extra?: () => unknown }>()
const { t } = useI18n()

const root = useTemplateRef<HTMLElement>('root')
const zoneRef = useTemplateRef<HTMLElement>('zoneRef')
const morePanelRef = useTemplateRef<HTMLElement>('morePanelRef')
const expanded = ref(false)
const teleportReady = ref(false)

/**
 * Slot fields in page order: fragments are flattened, comments and whitespace ignored. Each field carries its slot
 * position (a `v-if` placeholder comment keeps its place), so a field that appears or goes does not shift the keys
 * of the others: keyed by a plain index, the next field's instance was patched with this one's props (a label on
 * the wrong control, a draft written to the wrong filter).
 */
interface SlotField {
  vnode: VNode
  pos: string
}
function flattenFields(nodes: VNode[], prefix = ''): SlotField[] {
  const fields: SlotField[] = []
  nodes.forEach((node, index) => {
    const pos = prefix + String(index)
    if (node.type === Comment || (node.type === Text && !String(node.children).trim())) return
    if (node.type === Fragment) fields.push(...flattenFields((node.children ?? []) as VNode[], `${pos}.`))
    else fields.push({ vnode: node, pos })
  })
  return fields
}
const rowSlot = computed(() => flattenFields((slots.default?.() ?? []) as VNode[]))
const moreSlot = computed(() => flattenFields((slots.more?.() ?? []) as VNode[]))
const rowFields = computed(() => rowSlot.value.map((f) => f.vnode))
/** One render sequence; source-prefixed keys stay stable as fields Teleport between the row and panel. */
const fields = computed(() => [
  ...rowSlot.value.map(({ vnode, pos }) => ({ vnode, more: false, key: `row:${String(vnode.key ?? pos)}` })),
  ...moreSlot.value.map(({ vnode, pos }) => ({ vnode, more: true, key: `more:${String(vnode.key ?? pos)}` }))
])

/** A field's width hints, read off its vnode props (QueryField declares them; see queryFilterMath.ts). */
function hintOf(vnode: VNode): QueryFilterFieldHint {
  const p = (vnode.props ?? {}) as Record<string, unknown>
  return {
    span: p.span as 1 | 2 | undefined,
    fit: p.fit as 'content' | undefined,
    estimateWidth: p.estimateWidth as number | undefined,
    grow: p.grow as boolean | undefined
  }
}

/** Expanded grid: the col-span class of a field (1 = default, 2 = double track, full = own row). */
function gridSpanClass(hint: QueryFilterFieldHint): string {
  const span = effectiveGridSpan(hint)
  if (span === 2) return 'sm:col-span-2'
  if (span === 'full') return 'sm:col-span-full'
  return ''
}

// --- collapse measurement (the zone's flex layout already excludes the actions) ---
const measured = ref(false)
const zoneWidth = ref(0)
const rootWidth = ref(0)
let ro: ResizeObserver | undefined
onMounted(() => {
  if (typeof ResizeObserver === 'undefined') return
  ro = new ResizeObserver(() => {
    const zone = zoneRef.value
    if (!zone) return
    // clientWidth stays 0 in layout-less environments (jsdom): the fallback shows every field instead of collapsing.
    if (zone.clientWidth > 0) {
      measured.value = true
      zoneWidth.value = zone.clientWidth
      rootWidth.value = root.value?.clientWidth ?? 0
    }
  })
  if (zoneRef.value) ro.observe(zoneRef.value)
})
onBeforeUnmount(() => {
  ro?.disconnect()
  ro = undefined
})

/** How many fields stay in the main row while collapsed (the rest overflow into the 更多 panel). */
const visibleCount = computed(() => {
  if (!measured.value) return rowFields.value.length
  return countVisibleFields(rowFields.value.map(hintOf), zoneWidth.value)
})

/** Manual 更多 fields (the `more` slot) or measured overflow make the collapse affordance real. */
const hasManualMore = computed(() => !!slots.more)
const canCollapse = computed(() => hasManualMore.value || visibleCount.value < rowFields.value.length)

// --- expanded grid (default + more fields fill the first row in slot order) ---
const gridColumns = computed(() => countGridColumns(rootWidth.value - 24))
const gridStyle = computed(() => ({ '--qf-grid-columns': String(gridColumns.value) }))
const gridSplit = computed(() => sliceByColumnUnits(fields.value.map((field) => hintOf(field.vnode)), gridColumns.value))
/** Collapsed: only default fields can lead; expanded: the combined sequence fills the first row. */
const primaryCount = computed(() => (expanded.value ? gridSplit.value : visibleCount.value))

// Hidden fields' active flags: manual 更多 fields register theirs, overflow fields carry `active` on the vnode.
const registered = ref<Array<Ref<boolean | undefined>>>([])
provide(queryFilterKey, {
  register(active) {
    registered.value.push(active)
    return () => {
      registered.value = registered.value.filter((r) => r !== active)
    }
  },
  grid: expanded
})
const overflowActives = computed(() => rowFields.value.slice(primaryCount.value).filter((v) => !!v.props?.active).length)
const activeCount = computed(() => registered.value.filter((r) => r.value).length + overflowActives.value)

onMounted(() => {
  teleportReady.value = true
  if (props.autoOpen && activeCount.value > 0) expanded.value = true
})
// A hidden filter becoming active (also from a later URL change) opens the panel.
watch(activeCount, (now, before) => {
  if (props.autoOpen && now > before) expanded.value = true
})

/** Enter in a text input submits exactly once (the native implicit submit is suppressed). */
function onEnter(e: KeyboardEvent) {
  const el = e.target
  if (e.defaultPrevented || !(el instanceof HTMLInputElement)) return
  if (['button', 'submit', 'checkbox', 'radio'].includes(el.type)) return
  e.preventDefault()
  emit('search')
}

// Click outside closes the floating panel; the Select's teleported listbox counts as inside.
function onPointerDown(e: PointerEvent) {
  if (!expanded.value) return
  const el = e.target
  if (!(el instanceof Element) || root.value?.contains(el) || el.closest('.select-dropdown-portal,[role=listbox],[role=menu]')) return
  expanded.value = false
}
onMounted(() => document.addEventListener('pointerdown', onPointerDown))
onBeforeUnmount(() => document.removeEventListener('pointerdown', onPointerDown))

/** Renders a slot-produced VNode in place (Teleport moves the DOM, the instance stays). */
const VNodeHost = defineComponent({
  props: { node: { type: Object as PropType<VNode>, required: true } },
  render() {
    return this.node
  }
})
</script>
