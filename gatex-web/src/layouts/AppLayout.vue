<template>
  <!-- AIStack (admin)/layout: grey sidebar, white content column; the layout gives the scroll box, the page its gutter. -->
  <!-- `relative` here too: what is absolute in the sidebar or the top bar is laid out against the shell, never the document. -->
  <div class="relative flex h-dvh overflow-hidden bg-surface text-fg">
    <div v-if="menuOpen" class="fixed inset-0 z-20 bg-ink-900/40 md:hidden" @click="menuOpen = false"></div>
    <AppSidebar :open="menuOpen" />
    <div class="flex min-w-0 flex-1 flex-col overflow-hidden bg-surface">
      <TopBar @toggle-menu="menuOpen = !menuOpen" />
      <!-- `relative`: the scroll box is the containing block of everything absolute inside a page (`sr-only` texts, chart
           overlays). Without it they are laid out against the document, do not scroll with the page and make the
           document itself taller than the window: a second scroll below the shell, blank, where the sidebar ends. -->
      <main class="relative min-h-0 flex-1 overflow-auto"><slot /></main>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, provide, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { recheckCurrentRoute } from '@/router/guards'
import { useSessionStore } from '@/stores/session'
import AppSidebar from './AppSidebar.vue'
import TopBar from './TopBar.vue'
import { TOP_BAR_SLOT } from './topBarSlot'

const route = useRoute()
const router = useRouter()
const session = useSessionStore()
const menuOpen = ref(false)
/** Where a page puts a control of its own in the top bar (TopBarSlot.vue); TopBar sets it. */
provide(TOP_BAR_SLOT, ref<HTMLElement | null>(null))

// Off-canvas sidebar (< 768px) closes on navigation.
watch(() => route.fullPath, () => (menuOpen.value = false))

// Role, identity or a configuration switch changed in place (poll / cross-tab / team context): re-evaluate guards
// for the current route.
watch(
  () => [session.roles.join(','), session.hasMember, session.higressImport],
  () => recheckCurrentRoute(router)
)

onMounted(() => {
  void session.refreshProfile()
  void session.refreshTeamContext()
  session.startUserPolling()
})
onBeforeUnmount(() => session.stopUserPolling())
</script>
