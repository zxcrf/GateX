<template>
  <!-- At the right of the top bar (TopBarSlot), where it takes no row of the page. -->
  <TopBarSlot v-if="tabs.length > 1">
    <ScopeTabs :scopes="tabs" :current="current" :label="t('nav.dashboard')" compact data-test="dashboard-tabs" />
  </TopBarSlot>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { ScopeTabs } from '@/components/house'
import type { ScopeKey } from '@/components/house/ScopeTabs.vue'
import TopBarSlot from '@/layouts/TopBarSlot.vue'
import { MY_DASHBOARD } from '@/navigation/home'
import { useSessionStore } from '@/stores/session'

/**
 * 仪表盘 has up to three views, each a route with its own role guard, and these tabs switch between them: 全平台 for the
 * platform administrator, 团队 for a team or platform administrator, 我的 for everybody; in that order, the first is where
 * the dashboard opens. A member has only 我的, and a single view has no tabs. They stand at the right of the top bar, so
 * the page opens on its time filter.
 */
const { t } = useI18n()
const route = useRoute()
const session = useSessionStore()
const tabs = computed<Array<{ key: ScopeKey; to: string; label: string }>>(() => [
  ...(session.isPlatformAdmin ? [{ key: 'all' as const, to: '/platform/dashboard', label: t('usage.scope.all') }] : []),
  ...(session.isPlatformAdmin || session.roles.includes('team_admin') ? [{ key: 'team' as const, to: '/team/dashboard', label: t('usage.scope.team') }] : []),
  { key: 'mine', to: MY_DASHBOARD, label: t('usage.scope.mine') }
])
const current = computed(() => tabs.value.find((x) => x.to === route.path)?.key ?? '')
</script>
