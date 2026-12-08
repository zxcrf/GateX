<template>
  <!-- AIStack QueryFilter: one row of fields (200-240px each), the actions right after them: 重置 (a brush), 更多/收起, 搜索;
       the page-level actions (the `extra` slot: 新建…) sit in the same row at the far right (AIStack DataTable `extra`). -->
  <!-- `isolate z-10`: the inner z-40 / z-30 only order the row against the 更多 panel; the whole form stays below the sidebar mask. -->
  <form ref="root" class="relative isolate z-10" data-test="query-filter" @submit.prevent="emit('search')" @keydown.enter="onEnter" @keydown.esc="expanded = false">
    <div class="relative z-40 flex flex-wrap items-start gap-x-2 gap-y-2">
      <!-- fields and the reset / more / 搜索 group wrap together (AIStack): when space runs out the actions go below the fields, `extra` stays top right -->
      <div class="flex min-w-0 flex-1 flex-wrap items-start gap-2 max-sm:basis-full">
      <div class="flex min-w-0 flex-wrap items-start gap-2 max-sm:w-full">
        <slot />
      </div>
      <div class="flex shrink-0 items-center gap-2 max-sm:basis-full" data-test="query-filter-actions">
        <button type="button" class="gx-btn gx-btn-md gx-btn-icon-only gx-btn-filled" :aria-label="t('house.filter.reset')" :title="t('house.filter.reset')" data-test="qf-reset" @click="emit('reset')">
          <GxIcon name="brush" class="rotate-[135deg] text-icon" />
        </button>
        <span v-if="hasMore" class="relative inline-flex">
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
      <div v-if="$slots.extra" class="ml-auto flex shrink-0 flex-wrap items-center gap-2 max-sm:ml-0 max-sm:basis-full" data-test="query-filter-extra">
        <slot name="extra" />
      </div>
    </div>
    <div
      v-if="hasMore"
      v-show="expanded"
      class="gx-popover absolute inset-x-0 top-full z-30 mt-2 flex flex-wrap items-start gap-2 p-3"
      data-test="query-filter-more"
    >
      <QueryFilterMore><slot name="more" /></QueryFilterMore>
    </div>
  </form>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, provide, ref, watch, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { queryFilterKey } from './queryFilterContext'
import QueryFilterMore from './QueryFilterMore.vue'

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

const root = ref<HTMLElement | null>(null)
const hasMore = computed(() => !!slots.more)
const expanded = ref(false)

// Hidden fields register their `active` flag; the badge and auto-open derive from them.
const registered = ref<Array<Ref<boolean | undefined>>>([])
provide(queryFilterKey, {
  register(active) {
    registered.value.push(active)
    return () => {
      registered.value = registered.value.filter((r) => r !== active)
    }
  }
})
const activeCount = computed(() => registered.value.filter((r) => r.value).length)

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
</script>
