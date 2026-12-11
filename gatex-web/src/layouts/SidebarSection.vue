<template>
  <div class="flex flex-col" data-test="sidebar-section">
    <!-- The whole row is the target; colour only on hover (AIStack SidebarSection). Collapsed rail: hidden. -->
    <button
      type="button"
      :title="description || undefined"
      :class="['sidebar-section-toggle flex w-full text-left text-xs font-normal', rail && 'md:hidden']"
      :aria-expanded="!closed"
      :aria-controls="bodyId"
      data-test="sidebar-section-title"
      @click="toggle"
    >
      <span class="sidebar-section-toggle-content flex min-w-0 items-center gap-1.5 rounded-md px-3 py-1">
        <span class="min-w-0 truncate">{{ title }}</span>
        <GxIcon name="chevronRight" :class="['shrink-0', motion && 'transition-transform duration-200 ease-out', !closed && 'rotate-90']" />
      </span>
    </button>
    <div :id="bodyId" class="sidebar-section-body" :data-state="closed && !rail ? 'closed' : 'open'" :data-motion="motion || undefined">
      <div class="sidebar-section-inner flex flex-col gap-1 pt-1">
        <slot />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { nextTick, onMounted, ref, useId, watch } from 'vue'
import { GxIcon } from '@/components/icons'
import { readCollapsedSections, writeSectionCollapsed } from './sidebarState'

/**
 * A collapsible group of the sidebar (AIStack components/layout/SidebarSection): the title row toggles it, the
 * state is kept per group, and a group that holds the current page opens when the route enters it.
 * On the icon rail every group is open and has no title.
 */
const props = defineProps<{ title: string; sectionKey: string; containsActive: boolean; path: string; rail?: boolean; description?: string }>()

const bodyId = `sidebar-section-${useId()}`
const closed = ref(readCollapsedSections()[props.sectionKey] === true)
// No animation for the state read on load; only for a toggle afterwards.
const motion = ref(false)
onMounted(() => void nextTick(() => requestAnimationFrame(() => (motion.value = true))))

watch(
  () => [props.path, props.containsActive] as const,
  () => {
    if (props.containsActive && closed.value) {
      closed.value = false
      writeSectionCollapsed(props.sectionKey, false)
    }
  },
  { immediate: true }
)

function toggle(): void {
  closed.value = !closed.value
  writeSectionCollapsed(props.sectionKey, closed.value)
}
</script>
