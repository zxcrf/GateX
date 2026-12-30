<template>
  <div v-if="hasHeaderRow || (tabs && tabs.length)" class="flex flex-col gap-2">
    <div v-if="hasHeaderRow" class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      <div class="flex min-w-0 items-center gap-3">
        <!-- AIStack PageHeaderBack: an icon-only 32px button; its name is the label and the tooltip -->
        <RouterLink
          v-if="backTo"
          :to="backTo"
          class="gx-btn gx-btn-text h-8 w-8 min-w-0 p-0 text-secondary hover:text-heading"
          :aria-label="backLabel ?? t('house.page.back')"
          :title="backLabel ?? t('house.page.back')"
          data-test="page-back"
        >
          <GxIcon name="goBack" size="16px" />
        </RouterLink>
        <span v-if="scope" class="truncate text-caption text-secondary" data-test="page-scope">{{ scope }}</span>
        <slot name="scope" />
      </div>
      <div v-if="$slots.actions" class="flex shrink-0 items-center gap-2" data-test="page-actions">
        <slot name="actions" />
      </div>
    </div>
    <!-- antd Tabs (AIStack: the selected tab and its ink bar in brand-600) -->
    <div v-if="tabs && tabs.length" ref="tabsRef" role="tablist" :class="['gx-tabs gx-tabs-ink-mode', !hasHeaderRow && 'gx-tabs-first']" data-test="page-tabs" @keydown="onKeydown">
      <button
        v-for="tab in tabs"
        :key="tab.key"
        :id="`tab-${tab.key}`"
        type="button"
        role="tab"
        :aria-selected="tab.key === current"
        :aria-controls="`tabpanel-${tab.key}`"
        :tabindex="tab.key === current ? 0 : -1"
        :class="['gx-tab transition-colors', tab.key === current && 'is-selected']"
        @click="select(tab.key)"
      >
        {{ tab.label }}
      </button>
      <!-- antd ink bar: 独立元素按选中页签滑动(width/left 动画 0.3s),此处用 transform 达到同等滑动、避免 layout thrash -->
      <span class="gx-tabs-ink" aria-hidden="true" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, nextTick, ref, useSlots } from 'vue'
import { useI18n } from 'vue-i18n'
import { routeLocationKey, routerKey, type RouteLocationRaw } from 'vue-router'
import { useTabsInk } from '@/composables/useTabsInk'
import { GxIcon } from '@/components/icons'

export interface PageTab {
  key: string
  label: string
}

const props = defineProps<{
  /** Scope / description text shown next to the back link. */
  scope?: string
  backTo?: RouteLocationRaw
  backLabel?: string
  tabs?: PageTab[]
  /** Controlled active tab (ignored when `tabQuery` is set). Defaults to the first tab. */
  activeTab?: string
  /** Mirror the active tab into this query key (e.g. `tab`); the first tab is the default and is omitted. */
  tabQuery?: string
}>()

const emit = defineEmits<{ (e: 'update:activeTab', key: string): void }>()
const slots = useSlots()
/** 页头行不渲染时页签就是页面第一行：`gx-tabs-first` 收起它自带的顶部 12px，间距交给外层容器（Page py-5 / drawer-body） */
const hasHeaderRow = computed(() => Boolean(props.backTo || props.scope || slots.scope || slots.actions))
const { t } = useI18n()
const route = inject(routeLocationKey, null)
const router = inject(routerKey, null)

const current = computed(() => {
  const keys = (props.tabs ?? []).map((x) => x.key)
  const wanted = props.tabQuery && route ? String(route.query[props.tabQuery] ?? '') : props.activeTab
  return wanted && keys.includes(wanted) ? wanted : keys[0]
})

function select(key: string) {
  if (props.tabQuery && route && router) {
    const query = { ...route.query }
    if (key === props.tabs?.[0]?.key) delete query[props.tabQuery]
    else query[props.tabQuery] = key
    void router.replace({ query })
  }
  emit('update:activeTab', key)
}

/* antd Tabs ink bar: 测量选中页签的 left/width,滑动条平滑跟进(0.3s,同 antd ink-bar 动画时长) */
const tabsRef = ref<HTMLElement | null>(null)
useTabsInk(tabsRef, [() => props.tabs, current])

/** Roving tabindex: Left/Right (wrapping), Home, End move focus and activate. */
async function onKeydown(e: KeyboardEvent) {
  const keys = (props.tabs ?? []).map((x) => x.key)
  const i = keys.indexOf(current.value ?? '')
  let next = -1
  if (e.key === 'ArrowRight') next = (i + 1) % keys.length
  else if (e.key === 'ArrowLeft') next = (i - 1 + keys.length) % keys.length
  else if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = keys.length - 1
  if (next < 0) return
  e.preventDefault()
  select(keys[next])
  await nextTick()
  document.getElementById(`tab-${keys[next]}`)?.focus()
}
</script>
