<template>
  <AppLayout v-if="layout === 'app'" :menu-items="portalMenu">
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
import { computed } from 'vue'
import { RouterView, useRoute } from 'vue-router'
import AppLayout from '@/layouts/AppLayout.vue'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { createPortalMenu } from './menu'

const portalMenu = createPortalMenu()
const route = useRoute()
const layout = computed(() => route.meta.layout)
</script>
