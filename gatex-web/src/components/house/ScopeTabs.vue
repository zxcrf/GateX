<template>
  <!--
    The one switch between 我的 / 团队 / 全平台 (AIStack DashboardViewTabs: antd Segmented, an icon and a name).
    Compact equal-width items from sm up; below sm each takes its content's width and the switch never exceeds the screen.
  -->
  <nav class="gx-segmented min-w-0 max-w-full self-start" :aria-label="label">
    <RouterLink
      v-for="s in scopes"
      :key="s.key"
      :to="s.to"
      :aria-current="s.key === current ? 'page' : undefined"
      :class="['gx-segmented-item min-w-0 sm:min-w-[88px]', s.key === current && 'is-selected']"
      :data-test="`scope-${s.key}`"
    >
      <span class="inline-flex min-w-0 items-center justify-center gap-2 px-1" data-test="scope-item">
        <GxIcon :name="ICONS[s.key]" />
        <span class="truncate">{{ s.label }}</span>
      </span>
    </RouterLink>
  </nav>
</template>

<script setup lang="ts">
import { RouterLink, type RouteLocationRaw } from 'vue-router'
import { GxIcon, type GxIconName } from '@/components/icons'

export type ScopeKey = 'mine' | 'team' | 'all'

defineProps<{ scopes: Array<{ key: ScopeKey; label: string; to: RouteLocationRaw }>; current: string; label: string }>()

const ICONS: Record<ScopeKey, GxIconName> = { all: 'earth', team: 'group', mine: 'human' }
</script>
