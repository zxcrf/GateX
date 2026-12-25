<template>
  <nav v-if="isAdmin" class="flex gap-1 border-b border-border" :aria-label="t('nav.keys')" data-test="key-tabs">
    <div v-for="tab in tabs" :key="tab.to" class="relative flex items-center">
      <RouterLink v-slot="{ href, navigate }" :to="tab.to" custom>
        <a
          :href="href"
          :aria-current="route.path === tab.to ? 'page' : undefined"
          :class="['-mb-px border-b-2 px-3 py-2 text-body transition-colors', route.path === tab.to ? 'border-brand-500 text-brand-600' : 'border-transparent text-fg-muted hover:text-fg']"
          :data-test="`key-tab-${tab.key}`"
          @click="navigate"
        >
          <span>{{ tab.label }}</span>
          <GxTooltip v-if="tab.key === 'mine'" :content="t('keys.scope')">
            <template #trigger>
              <span class="cursor-help text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500"><GxIcon name="information" size="14px" /></span>
            </template>
          </GxTooltip>
        </a>
      </RouterLink>
    </div>
  </nav>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { useSessionStore } from '@/stores/session'

/**
 * API 密钥 has two views for an administrator: the own keys and the keys of the team's members, each a
 * route with its own role guard. A member has only the own keys, and no tabs.
 */
const { t } = useI18n()
const route = useRoute()
const session = useSessionStore()
const isAdmin = computed(() => session.roles.includes('team_admin') || session.isPlatformAdmin)
const tabs = computed(() => [
  { key: 'mine', to: '/keys', label: t('usage.scope.mine') },
  { key: 'team', to: '/keys/team', label: t('usage.scope.team') }
])
</script>
