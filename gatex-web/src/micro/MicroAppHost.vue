<template>
  <div class="micro-host">
    <div v-if="loading" class="micro-status">正在加载 {{ registration.label }} 页面…</div>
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
import { createTicketProvider } from './ssoTicket'
import { useSessionStore } from '@/stores/session'

const props = withDefaults(defineProps<{
  app?: MicroAppName
  navigate?: (path: string) => unknown
}>(), { app: 'gatex' })
const registration = computed(() => resolveMicroApp(props.app))
const { locale } = useI18n()
const session = useSessionStore()
const teamSelection = computed(() => session.member?.member_id)
// AIStack signs in with a GateX ticket for the selected team (gatex.sso, handlers_sso.go).
const getAccessToken = createTicketProvider(() => teamSelection.value)
const container = ref<HTMLElement>()
const loading = ref(true)
const error = ref('')
let currentApp: MicroApp | undefined
let generation = 0
let destroyed = false

async function start(): Promise<void> {
  const currentGeneration = ++generation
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
    ...(props.app === 'gatex'
      ? { sandbox: { globals: { __POWERED_BY_QIANKUN__: true, __GATEX_MICRO_APP_NAME__: config.name } } }
      : { sandbox: { globals: { __POWERED_BY_QIANKUN__: true, __AISTACK_MICRO_APP_NAME__: config.name } } }),
    props: {
      basename: config.basename,
      ...(config.apiBaseURL !== undefined ? { apiBaseURL: config.apiBaseURL } : {}),
      ...(props.app === 'aistack' ? {
        getAccessToken,
        locale: locale.value,
        ...(config.apiBaseURL !== undefined ? { contextPath, requestBasePath: contextPath } : {})
      } : {}),
      ...(props.navigate ? { navigate: props.navigate } : {})
    }
  })
  currentApp = current

  try {
    await current.mountPromise
    if (!destroyed && currentGeneration === generation) loading.value = false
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
  const current = currentApp
  currentApp = undefined
  if (current) await current.unmount()
}

watch(() => props.app, () => void start())
// A team switch in another tab: remount AIStack so nothing of the previous identity stays cached.
watch(teamSelection, (now, before) => {
  if (props.app === 'aistack' && before !== undefined && now !== before) void start()
})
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
  min-height: 240px;
  place-content: center;
  justify-items: center;
  gap: 8px;
  color: var(--color-text-secondary);
  font-size: var(--font-size);
  text-align: center;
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
