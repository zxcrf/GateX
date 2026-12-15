<template>
  <RouterLink v-if="item.to" v-slot="{ href, navigate, isActive }" :to="item.to" custom>
    <a
      :href="href"
      :class="['nav-link', (isActive || active) && 'nav-link-active', collapsed && rail]"
      :aria-current="isActive || active ? 'page' : undefined"
      :title="collapsed ? label : undefined"
      :aria-label="collapsed ? label : undefined"
      @click="navigate"
    >
      <span class="nav-link-icon flex shrink-0 text-base"><GxIcon :name="item.icon" /></span>
      <span :class="['min-w-0 flex-1 truncate', collapsed && 'md:hidden']">{{ label }}</span>
    </a>
  </RouterLink>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { GxIcon } from '@/components/icons'
import type { MenuItem } from '@/navigation/menu'

/**
 * A menu entry, styled as AIStack's `.nav-link`: 32px row, a grey hover, the current page on the same grey with a
 * medium weight (no colour change). Collapsed (the icon rail of a wide screen): the icon only, the name as the
 * tooltip (title) and the accessible name. `active`: the sidebar's pick of the one entry the current path belongs to
 * (longest activeFor prefix wins, AppSidebar), so a parent path does not light up next to its child page.
 */
const props = defineProps<{ item: MenuItem; collapsed?: boolean; active?: boolean }>()

const { t } = useI18n()
const label = computed(() => props.item.label ?? t(props.item.labelKey))
const rail = 'md:justify-center md:gap-0 md:px-0'
</script>
