<template>
  <!-- AIStack QueryFilter: one row of fields (200-240px each), the actions right after them: 重置 (a brush), 更多/收起, 搜索;
       the page-level actions (the `extra` slot: 新建…) sit in the same row at the far right (AIStack DataTable `extra`). -->
  <!-- `isolate z-10`: the inner z-40 / z-30 only order the row against the 更多 panel; the whole form stays below the sidebar mask. -->
  <!-- 折叠（对齐 AIStack QueryFilter.tsx）：ResizeObserver 量出放得下的字段数，放不下的 Teleport 进 更多 面板；
       展开时主行与面板成为同一个网格（auto-fill/auto-fit 同模板，列对齐），actions 移到面板底部一行，extra 隐藏；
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
             折叠时单行不换、尾字段裁掉；展开时切到共享网格（轨道 auto-fill，与面板 auto-fit 同模板、列对齐） -->
        <div
          ref="zoneRef"
          :class="[
            'min-w-0 flex-1 max-sm:w-full',
            expanded
              ? expandedFlex
                ? 'flex items-start gap-2 sm:flex-nowrap sm:overflow-x-hidden'
                : 'grid grid-cols-1 gap-2 py-1 -my-1 sm:grid-cols-[repeat(auto-fill,minmax(200px,1fr))]'
              : 'flex flex-wrap items-start gap-2'
          ]"
        >
          <template v-for="(vnode, index) in rowFields" :key="fieldKey(vnode, index)">
            <Teleport :to="morePanelRef" :disabled="index < primaryCount">
              <template v-if="expanded && !expandedFlex">
                <!-- 展开网格里每个字段是带轨道跨度的网格项；折叠/内容自适应时直接渲染 -->
                <div :class="['min-w-0', gridSpanClass(hintOf(vnode))]"><VNodeHost :node="vnode" /></div>
              </template>
              <VNodeHost v-else :node="vnode" />
            </Teleport>
          </template>
        </div>
        <!-- 折叠态：actions 紧跟字段末尾（sticky 右缘，窄屏仍可点） -->
        <div v-if="!expanded" ref="actionsRef" class="flex shrink-0 items-center gap-2 max-sm:basis-full" data-test="query-filter-actions">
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
         Teleport 会往 null 目标上 insertBefore 而崩溃。展开时是盖在首行上的共享网格（z-30 低于主行 z-40，
         首行字段仍在网格面上可交互）；visibility 进 transition，收起才有淡出动画。 -->
    <div
      ref="morePanelRef"
      class="gx-popover rounded-none absolute inset-x-0 top-0 z-30 grid grid-flow-dense grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-2 px-3 pt-[54px] pb-3 transition-[opacity,transform,visibility] motion-reduce:transition-none"
      :class="expanded ? 'visible translate-y-0 opacity-100 duration-200 ease-out' : 'pointer-events-none invisible -translate-y-1 opacity-0 duration-[160ms] ease-in'"
      :data-state="expanded ? 'open' : 'closed'"
      data-test="query-filter-more"
    >
      <QueryFilterMore v-if="$slots.more" class="col-span-full"><slot name="more" /></QueryFilterMore>
      <!-- 展开态：actions 搬到面板底部一行（跨全列、右对齐）；与折叠态同内容，故复用 actionsRef 测量 -->
      <div v-if="expanded" ref="actionsRef" class="col-span-full flex items-center justify-end gap-2 max-sm:flex-wrap max-sm:gap-y-2" data-test="query-filter-actions">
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
import { Comment, computed, defineComponent, h, onBeforeUnmount, onMounted, provide, ref, Text, useTemplateRef, watch, type PropType, type Ref, type VNode } from 'vue'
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
  TOGGLE_RESERVE,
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
const actionsRef = useTemplateRef<HTMLElement>('actionsRef')
const morePanelRef = useTemplateRef<HTMLElement>('morePanelRef')
const expanded = ref(false)

/** The default-slot fields (whitespace / comments ignored), in page order. */
const rowFields = computed<VNode[]>(() => {
  const children = slots.default?.() ?? []
  return children.filter((n) => n.type !== Comment && !(n.type === Text && !String(n.children).trim()))
})
const fieldKey = (vnode: VNode, index: number): string | number => (vnode.key ?? index) as string | number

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

// --- collapse measurement (AIStack QueryFilter: zone + actions widths, reserved toggle, floor 1) ---
const measured = ref(false)
const zoneWidth = ref(0)
const actionsWidth = ref(0)
const rootWidth = ref(0)
let ro: ResizeObserver | undefined
onMounted(() => {
  if (typeof ResizeObserver === 'undefined') return
  ro = new ResizeObserver(() => {
    const zone = zoneRef.value
    const actions = actionsRef.value
    if (!zone) return
    // clientWidth stays 0 in layout-less environments (jsdom): the fallback shows every field instead of collapsing.
    if (zone.clientWidth > 0) {
      measured.value = true
      zoneWidth.value = zone.clientWidth
      actionsWidth.value = actions?.offsetWidth ?? 0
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
  // The toggle's width is always reserved: the math does not depend on the toggle being rendered, so it cannot oscillate.
  return countVisibleFields(rowFields.value.map(hintOf), zoneWidth.value, actionsWidth.value + TOGGLE_RESERVE)
})

/** Manual 更多 fields (the `more` slot) or measured overflow make the collapse affordance real. */
const hasManualMore = computed(() => !!slots.more)
const canCollapse = computed(() => hasManualMore.value || visibleCount.value < rowFields.value.length)

// --- expanded grid (AIStack QueryFilter: main row + panel become one shared grid, column edges align) ---
const gridColumns = computed(() => countGridColumns(rootWidth.value - 24))
const gridSplit = computed(() => sliceByColumnUnits(rowFields.value.map(hintOf), gridColumns.value))
/** A content-fit primary field falls back to a natural flex row (back to the old behavior for that case). */
const expandedFlex = computed(() => expanded.value && rowFields.value.slice(0, gridSplit.value).some((f) => hintOf(f).fit === 'content'))
const splitCount = computed(() =>
  expandedFlex.value ? countVisibleFields(rowFields.value.map(hintOf), Math.max(rootWidth.value - 24, 0), 0) : gridSplit.value
)
/** How many fields stay in the main row right now (collapsed: measured; expanded: grid slice). */
const primaryCount = computed(() => (expanded.value ? splitCount.value : visibleCount.value))

// Hidden fields' active flags: manual 更多 fields register theirs, overflow fields carry `active` on the vnode.
const registered = ref<Array<Ref<boolean | undefined>>>([])
const gridMode = computed(() => expanded.value && !expandedFlex.value)
provide(queryFilterKey, {
  register(active) {
    registered.value.push(active)
    return () => {
      registered.value = registered.value.filter((r) => r !== active)
    }
  },
  grid: gridMode
})
const overflowActives = computed(() => rowFields.value.slice(primaryCount.value).filter((v) => !!v.props?.active).length)
const activeCount = computed(() => registered.value.filter((r) => r.value).length + overflowActives.value)

onMounted(() => {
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
