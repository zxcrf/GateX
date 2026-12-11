<template>
  <!-- AIStack TopBar: 48px, frosted white, hairline bottom border; the page title with its description behind ⓘ. -->
  <header class="glass sticky top-0 z-10 flex h-topbar shrink-0 items-center gap-3 border-b border-border px-5 md:gap-4">
    <button
      type="button"
      class="gx-btn gx-btn-text gx-btn-md gx-btn-icon-only text-icon md:hidden"
      :aria-label="t('shell.openMenu')"
      @click="emit('toggle-menu')"
    >
      <GxIcon name="menu" size="18px" />
    </button>
    <div class="flex min-w-0 items-center gap-1.5">
      <h1 class="truncate text-emphasis font-medium text-ink-900">{{ title }}</h1>
      <GxTooltip v-if="description" width-class="max-w-[280px] w-max" data-test="topbar-desc">
        <template #trigger>
          <GxIcon name="information" size="15px" class="shrink-0 cursor-help text-tertiary hover:text-brand-500" :aria-label="description" />
        </template>
        {{ description }}
      </GxTooltip>
    </div>
    <div class="flex-1"></div>
    <!-- A page's own control (TopBarSlot.vue): 仪表盘's 全平台 / 团队 / 我的. -->
    <div :ref="setSlot" class="flex min-w-0 shrink items-center empty:hidden" data-test="topbar-slot"></div>
    <div class="flex min-w-0 shrink items-center gap-3">
      <AnnouncementBell />
      <UserMenu />
    </div>
  </header>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import AnnouncementBell from './AnnouncementBell.vue'
import UserMenu from './UserMenu.vue'
import { useTopBarSlot } from './topBarSlot'

const emit = defineEmits<{ (e: 'toggle-menu'): void }>()

const { t, te } = useI18n()
const route = useRoute()
const slot = useTopBarSlot()
const setSlot = (el: unknown): void => {
  if (slot) slot.value = el instanceof HTMLElement ? el : null
}

const title = computed(() => (route.meta.titleKey ? t(route.meta.titleKey) : ''))
/** The page's one-line description (AIStack TITLES subtitle), shown as the ⓘ tooltip next to the title. */
const description = computed(() => {
  const key = route.meta.descKey ?? (route.meta.titleKey ? route.meta.titleKey.replace(/^nav\./, 'navDesc.') : '')
  return key && te(key) ? t(key) : ''
})
</script>
