<template>
  <!-- AIStack AdminSidebar: grey rail (--bg) with no border, the logo row, then the collapsible groups. -->
  <aside
    :class="[
      'fixed inset-y-0 left-0 z-30 flex w-sidebar shrink-0 flex-col overflow-hidden bg-canvas transition-[transform,width] duration-150 md:!static md:!translate-x-0',
      collapsed && 'md:w-sidebar-rail',
      open ? 'translate-x-0' : '-translate-x-full max-md:invisible'
    ]"
    :data-collapsed="collapsed ? 'true' : 'false'"
  >
    <!-- Collapsed (wide screens): the logo mark only, which expands the sidebar on hover-tooltip / click. -->
    <div :class="['flex h-sidebar-logo shrink-0 items-center gap-2 px-3', collapsed && 'md:flex-col md:justify-center md:gap-1 md:px-0']" data-test="sidebar-logo">
      <RouterLink
        to="/"
        class="flex min-w-0 flex-1 items-center gap-2"
        :class="collapsed && 'md:flex-none'"
        :data-gx-tooltip="collapsed && !transitioning ? t('shell.expandSidebar') : undefined"
        aria-label="AIStack"
        @click="onLogoClick"
      >
        <img v-if="collapsed" :src="logo" alt="" class="h-7 w-7 shrink-0 object-contain" />
        <img v-else :src="expandedLogo" alt="AIStack" class="h-7 w-auto max-w-full shrink-0 object-contain" />
      </RouterLink>
      <button
        type="button"
        :class="['gx-btn gx-btn-text gx-btn-icon-only h-6 w-6 min-w-0 p-0 text-tertiary hover:text-fg max-md:hidden', collapsed && 'md:hidden']"
        :aria-label="collapsed ? t('shell.expandSidebar') : t('shell.collapseSidebar')"
        :aria-expanded="!collapsed"
        data-test="sidebar-toggle"
        @click="toggle"
      >
        <GxIcon name="menu" size="16px" />
      </button>
    </div>
    <nav :class="['sidebar-scroll flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overflow-x-hidden px-3 pb-4 pt-2', collapsed && 'md:px-2']">
      <template v-for="item in items" :key="item.key">
        <SidebarSection
          v-if="item.children"
          :title="item.label ?? t(item.labelKey)"
          :description="item.description"
          :section-key="item.key"
          :contains-active="item.children.some(isActive)"
          :path="route.path"
          :rail="collapsed"
        >
          <SidebarLink v-for="child in item.children" :key="child.key" :item="child" :active="isActive(child)" :collapsed="collapsed" />
        </SidebarSection>
        <SidebarLink v-else :item="item" :active="isActive(item)" :collapsed="collapsed" />
      </template>
    </nav>
  </aside>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { menu, visibleMenu, type MenuItem } from '@/navigation/menu'
import { useFeaturesStore } from '@/stores/features'
import { useSessionStore } from '@/stores/session'
import { GxIcon } from '@/components/icons'
import { useSidebarCollapsed } from './sidebarState'
import SidebarLink from './SidebarLink.vue'
import SidebarSection from './SidebarSection.vue'

const logo = `${import.meta.env.BASE_URL}logo-aistack.png`
const expandedLogo = `${import.meta.env.BASE_URL}aistack-expanded.png`

const props = defineProps<{ open?: boolean; menuItems?: MenuItem[] }>()

const { t } = useI18n()
const { collapsed, toggle } = useSidebarCollapsed()

/** Collapsed, the logo is the expand affordance: clicking it opens the sidebar instead of going home. */
function onLogoClick(e: MouseEvent) {
  if (collapsed.value) {
    e.preventDefault()
    toggle()
  }
}

// The 150 ms width transition slides the logo under a stationary pointer; the expand tooltip on the logo would
// pop during the collapse and linger. Arm it only once the transition is over (an attribute change does not
// fire pointerover, so a pointer already parked on the logo stays tooltip-free until it moves and re-hovers).
const transitioning = ref(false)
let transitionTimer: ReturnType<typeof setTimeout> | undefined
watch(collapsed, () => {
  transitioning.value = true
  clearTimeout(transitionTimer)
  transitionTimer = setTimeout(() => (transitioning.value = false), 180)
})
onBeforeUnmount(() => clearTimeout(transitionTimer))
const session = useSessionStore()
const features = useFeaturesStore()
const items = computed(() => visibleMenu(props.menuItems ?? menu, session.roles, features.flags))

// The public settings for everyone (the 错误请求 tab follows one of them), the admin settings for the
// platform administrator only. Asked again on a navigation while a read is still missing (the store
// spaces the retries out); once read, this sends nothing.
const route = useRoute()
const router = useRouter()
watch(
  () => [route.path, session.isPlatformAdmin] as const,
  () => void features.ensure({ admin: session.isPlatformAdmin }),
  { immediate: true }
)

/**
 * How closely an entry matches the current path: its target exactly beats any prefix, and a longer prefix beats a
 * shorter one, so /admin/models/benchmark lights 压测任务 and not 模型部署 (/admin/models). -1: no match.
 */
function matchScore(item: MenuItem): number {
  const p = route.path
  if (item.to) {
    try {
      if (router.resolve(item.to).path === p) return Number.MAX_SAFE_INTEGER
    } catch {
      // An unresolvable target only loses its exact match.
    }
  }
  let best = -1
  for (const prefix of item.activeFor ?? []) {
    if ((p === prefix || p.startsWith(`${prefix}/`)) && prefix.length > best) best = prefix.length
  }
  return best
}

/** The one entry the current path belongs to: the best match over the whole visible menu. */
const activeKey = computed(() => {
  let key: string | undefined
  let best = -1
  for (const entry of items.value.flatMap((item) => item.children ?? [item])) {
    const score = matchScore(entry)
    if (score > best) {
      best = score
      key = entry.key
    }
  }
  return key
})

function isActive(item: MenuItem): boolean {
  return item.key === activeKey.value
}
</script>
