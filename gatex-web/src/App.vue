<template>
  <div :class="embedded ? 'relative h-full' : undefined">
    <div
      v-if="feedback === 'loading'"
      :class="['z-50 flex items-center justify-center bg-white', embedded ? 'absolute inset-0' : 'fixed inset-0']"
      data-test="gatex-route-loading"
      role="status"
    >
      <span class="flex items-center gap-2" aria-hidden="true">
        <span
          v-for="i in 3"
          :key="i"
          class="gatex-route-loading-dot"
          :style="{ animationDelay: `${(i - 1) * 0.15}s` }"
        />
      </span>
      <span class="sr-only">{{ t('common.loading') }}</span>
    </div>
    <div
      v-else-if="feedback === 'error'"
      :class="['z-50 flex items-center justify-center bg-canvas', embedded ? 'absolute inset-0' : 'fixed inset-0']"
      data-test="gatex-route-error"
      role="alert"
    >
      <div class="flex flex-col items-center gap-4 rounded-lg border border-border bg-surface px-8 py-6 text-center shadow-popover">
        <p class="text-body text-fg-muted">{{ t('common.noticeError') }}</p>
        <GxButton variant="primary" @click="retry">{{ t('common.retry') }}</GxButton>
      </div>
    </div>
    <AppLayout v-if="layout === 'app' && !embedded"><RouterView /></AppLayout>
    <AuthLayout v-else-if="layout === 'auth' && !embedded"><RouterView /></AuthLayout>
    <RouterView v-else />
    <GxToastHost />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { GxButton, GxToastHost } from '@/components/base'
import AppLayout from '@/layouts/AppLayout.vue'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { routeFeedback } from '@/router/routeFeedback'

defineProps<{ embedded?: boolean }>()

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const layout = computed(() => route.meta.layout)
const feedback = routeFeedback.state

function retry() {
  void router.replace({ path: route.fullPath, force: true })
}
</script>

<style scoped>
/* Three 8px dots deepening left→right (--brand + color-mix), breathing in a staggered scale+opacity
   wave (0 / 0.15 / 0.3s) so the trio reads as one gradient that swells and settles. Scoped keyframes
   are rewritten by Vue together with the animation reference, so the name stays in sync. */
.gatex-route-loading-dot {
  width: 8px;
  height: 8px;
  border-radius: 9999px;
  background-color: var(--brand);
  animation: gatex-loading-dot-breathe 1.6s ease-in-out infinite;
}
.gatex-route-loading-dot:first-child {
  background-color: color-mix(in srgb, var(--brand) 45%, white);
}
.gatex-route-loading-dot:last-child {
  background-color: color-mix(in srgb, var(--brand) 80%, black);
}
@keyframes gatex-loading-dot-breathe {
  0%,
  100% {
    transform: scale(1);
    opacity: 0.5;
  }
  40% {
    transform: scale(1.4);
    opacity: 1;
  }
}
@media (prefers-reduced-motion: reduce) {
  .gatex-route-loading-dot {
    animation: none;
  }
}
</style>
