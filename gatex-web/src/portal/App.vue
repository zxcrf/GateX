<template>
  <AppLayout v-if="layout === 'app'" :menu-items="menu.items" :menu-loading="menu.loading">
    <RouterView v-slot="{ Component, route }">
      <component :is="Component" :key="String(route.meta.app ?? 'gatex')" />
    </RouterView>
  </AppLayout>
  <AuthLayout v-else-if="layout === 'auth'">
    <RouterView v-slot="{ Component, route }">
      <component :is="Component" :key="String(route.meta.app ?? 'gatex')" />
    </RouterView>
  </AuthLayout>
  <RouterView v-else v-slot="{ Component, route }">
    <component :is="Component" :key="String(route.meta.app ?? 'gatex')" />
  </RouterView>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { RouterView, useRoute } from 'vue-router'
import AppLayout from '@/layouts/AppLayout.vue'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { useSessionStore } from '@/stores/session'
import { usePortalMenuStore } from './menuStore'
import { applyMenuRoutes } from './router'

const route = useRoute()
const session = useSessionStore()
const menu = usePortalMenuStore()
const layout = computed(() => route.meta.layout)

// Logging in and out happens in the embedded GateX, which has its own session store: take over what it stored when
// the login pages are entered or left (the `storage` event only reaches other tabs).
watch(layout, () => session.resync())

// One menu per identity and role.
const identity = computed(() => (session.hasMember ? `${session.member?.member_id}:${session.roles.join(',')}` : ''))
watch(identity, (now) => (now ? void menu.load() : menu.clear()), { immediate: true })
watch(() => menu.items, (items) => void applyMenuRoutes(items))
</script>
