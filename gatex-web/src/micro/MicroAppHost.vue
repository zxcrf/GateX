<template>
  <div class="micro-host">
    <div v-if="loading" class="micro-status" role="status">
      <span class="micro-loading-dots" aria-hidden="true">
        <span
          v-for="i in 3"
          :key="i"
          class="micro-loading-dot"
          :style="{ animationDelay: `${(i - 1) * 0.15}s` }"
        />
      </span>
      <span class="micro-sr-only">{{ t('common.loading') }}</span>
    </div>
    <div v-else-if="error" class="micro-status" role="alert">
      <p class="micro-error-title">{{ registration.label }} 页面加载失败</p>
      <p class="micro-error-detail">{{ error }}</p>
      <button type="button" class="micro-retry" @click="start">重试</button>
    </div>
    <div ref="container" data-test="micro-container" class="micro-container"></div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { loadMicroApp, type MicroApp } from 'qiankun'
import { resolveMicroApp, type MicroAppName } from './apps'

const props = withDefaults(defineProps<{
  app?: MicroAppName
  navigate?: (path: string) => unknown
}>(), { app: 'gatex' })
const registration = computed(() => resolveMicroApp(props.app))
const { locale, t } = useI18n()
const container = ref<HTMLElement>()
const loading = ref(true)
const error = ref('')
let currentApp: MicroApp | undefined
let generation = 0
let destroyed = false

// GateX keeps the host dots up until its first route settles; a lost onReady signal must not pin the
// loader forever, so the wait also resolves after this long. The timer lives per-start but is
// registered here so stop() can clear it on remount/unmount.
const GATEX_READY_TIMEOUT_MS = 5000
const pendingReadyTimers = new Set<ReturnType<typeof setTimeout>>()

async function start(): Promise<void> {
  const currentGeneration = ++generation
  const isGatex = props.app === 'gatex'
  let readyTimer: ReturnType<typeof setTimeout> | undefined
  let readyResolve: (() => void) | undefined
  const markReady = (): void => {
    if (readyTimer !== undefined) {
      clearTimeout(readyTimer)
      pendingReadyTimers.delete(readyTimer)
      readyTimer = undefined
    }
    if (readyResolve) {
      readyResolve()
      readyResolve = undefined
    }
  }
  const readySignal = new Promise<void>((resolve) => { readyResolve = resolve })
  const config = registration.value
  const contextPath = config.basename.replace(/\/$/, '')
  loading.value = true
  error.value = ''

  const previous = currentApp
  currentApp = undefined
  if (previous) await previous.unmount().catch(() => undefined)
  await nextTick()
  if (destroyed || currentGeneration !== generation) return

  const current = loadMicroApp({
    name: config.name,
    entry: config.entry,
    container: container.value!,
    ...(isGatex
      ? { sandbox: { globals: { __POWERED_BY_QIANKUN__: true, __GATEX_MICRO_APP_NAME__: config.name } } }
      : { sandbox: { globals: { __POWERED_BY_QIANKUN__: true, __AISTACK_MICRO_APP_NAME__: config.name } } }),
    props: {
      basename: config.basename,
      ...(isGatex ? { onReady: markReady } : {}),
      ...(config.apiBaseURL !== undefined ? { apiBaseURL: config.apiBaseURL } : {}),
      // AIStack follows the Portal's language instead of its own stored one (micro.tsx setHostLocale).
      ...(props.app === 'aistack' ? {
        locale: locale.value,
        // AIStack's routes are found by the path after this prefix: without it every page of its own is a 404.
        contextPath,
        ...(config.apiBaseURL !== undefined ? { requestBasePath: contextPath } : {})
      } : {}),
      ...(props.navigate ? { navigate: props.navigate } : {})
    }
  })
  currentApp = current

  try {
    await current.mountPromise
    if (!destroyed && currentGeneration === generation) {
      if (isGatex) {
        // The mount finished but GateX's first route has not: keep the dots so its own route loading
        // layer never shows; wait for onReady (or the timeout) before revealing the page.
        if (readyResolve) {
          readyTimer = setTimeout(markReady, GATEX_READY_TIMEOUT_MS)
          pendingReadyTimers.add(readyTimer)
        }
        await readySignal
      }
      if (!destroyed && currentGeneration === generation) loading.value = false
    }
  } catch (cause) {
    if (!destroyed && currentGeneration === generation) {
      error.value = cause instanceof Error ? cause.message : String(cause)
      loading.value = false
      if (currentApp === current) currentApp = undefined
      await current.unmount().catch(() => undefined)
    }
  }
}

async function stop(): Promise<void> {
  destroyed = true
  generation++
  for (const timer of pendingReadyTimers) clearTimeout(timer)
  pendingReadyTimers.clear()
  const current = currentApp
  currentApp = undefined
  if (current) await current.unmount()
}

watch(() => props.app, () => void start())
onMounted(() => {
  void start()
})
onBeforeUnmount(() => {
  void stop()
})
</script>

<style scoped>
.micro-host {
  position: relative;
  height: 100%;
  min-height: 100%;
}

.micro-container {
  height: 100%;
  min-height: 100%;
}

.micro-container :deep(#app),
.micro-container :deep(.ant-app) {
  height: 100%;
  min-height: 100%;
}

.micro-status {
  display: grid;
  height: 100%;
  min-height: 240px;
  place-content: center;
  justify-items: center;
  align-items: center;
  color: var(--color-text-secondary);
  font-size: var(--font-size);
  text-align: center;
}

.micro-loading-dots {
  display: flex;
  gap: 8px;
}

/* Three 8px dots deepening left→right (--brand + color-mix), breathing in a staggered scale+opacity
   wave (0 / 0.15 / 0.3s), the same animation as the GateX route loading state. */
.micro-loading-dot {
  width: 8px;
  height: 8px;
  border-radius: 9999px;
  background-color: var(--brand);
  animation: micro-loading-dot-breathe 1.6s ease-in-out infinite;
}
.micro-loading-dot:first-child {
  background-color: color-mix(in srgb, var(--brand) 45%, white);
}
.micro-loading-dot:last-child {
  background-color: color-mix(in srgb, var(--brand) 80%, black);
}
@keyframes micro-loading-dot-breathe {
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
  .micro-loading-dot {
    animation: none;
  }
}

/* Visually hidden label for the role=status live region. */
.micro-sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

.micro-error-title {
  margin: 0;
  color: var(--text);
  font-weight: 600;
}

.micro-error-detail {
  max-width: 560px;
  margin: 0;
  overflow-wrap: anywhere;
}

.micro-retry {
  min-height: 32px;
  margin-top: 8px;
  padding: 0 16px;
  border: 1px solid var(--border);
  border-radius: var(--border-radius);
  background: var(--surface);
  color: var(--text);
  cursor: pointer;
}
</style>
