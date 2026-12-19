<template>
  <div class="space-y-3" data-test="ar-agent-tab">
    <!-- Not enabled: say why and never fetch embed.js. -->
    <section v-if="!enabled" class="mx-auto w-full max-w-2xl" data-test="ar-agent-disabled">
      <div class="gx-card space-y-3 p-6">
        <CardHeader :title="t('autoRouter.sandbox.agent.disabledTitle')" :subtitle="t('autoRouter.sandbox.agent.disabledDesc')" class="!mb-0" />
        <p class="text-body text-fg" data-test="ar-agent-reason">{{ reasonText }}</p>
        <p class="font-mono text-caption text-fg-muted">{{ t('autoRouter.sandbox.agent.hint') }}</p>
      </div>
    </section>

    <template v-else>
      <GxAlert v-if="authWarning" type="warning" data-test="ar-agent-auth-warning">
        <span>{{ authWarning }}</span>
        <template #action>
          <GxButton size="sm" :disabled="reauthing" :loading="reauthing" data-test="ar-agent-reauth-retry" @click="reauth">
            {{ t('autoRouter.sandbox.agent.reauthRetry') }}
          </GxButton>
        </template>
      </GxAlert>

      <GxAlert v-if="forbidden" type="warning" data-test="ar-agent-forbidden">{{ t('autoRouter.sandbox.agent.forbidden') }}</GxAlert>

      <div v-if="state === 'loading'" class="flex items-center justify-center gap-2 py-10" data-test="ar-agent-loading">
        <GxSpinner size="sm" />
        <span class="text-body text-fg-muted">{{ t('autoRouter.sandbox.agent.loading') }}</span>
      </div>

      <GxAlert v-else-if="state === 'error'" type="warning" data-test="ar-agent-error">
        <span>{{ t('autoRouter.sandbox.agent.loadFailed', { message: loadError }) }}</span>
        <template #action>
          <GxButton size="sm" data-test="ar-agent-retry" @click="initAgent">{{ t('autoRouter.sandbox.agent.retry') }}</GxButton>
        </template>
      </GxAlert>

      <!-- Kept in the DOM so the widget keeps its height across tab switches. -->
      <div
        v-show="state === 'ready'"
        ref="containerRef"
        class="h-[calc(100vh-210px)] min-h-[520px] overflow-hidden rounded-lg border border-border bg-white"
        data-test="ar-agent-container"
      ></div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { refreshAuthTokens } from '@/api/tokenRefresh'
import { getAPIBaseURL } from '@/api/url'
import { GxAlert, GxButton, GxSpinner } from '@/components/base'
import { CardHeader } from '@/components/house'
import * as storage from '@/session/storage'
import { useSessionStore } from '@/stores/session'

/** The widget agentkit's embed.js registers on window (gatex/internal/gatex/autorouter/sandbox). */
interface AgentKitWidget {
  setToken: (token: string | null) => void
  setContext?: (ctx: Record<string, unknown>) => void
  resetSession?: () => void
  destroy: () => void
}

interface AgentKitMountOptions {
  baseUrl: string
  token?: string
  layout?: 'console' | 'centered' | 'compact'
  theme?: 'light' | 'dark' | 'system'
  height?: string
  context?: Record<string, unknown>
  onUnauthorized?: () => void
  onForbidden?: () => void
}

interface AgentKitGlobal {
  mountInline: (target: HTMLElement | string, opts: AgentKitMountOptions) => AgentKitWidget
}

/**
 * Tab B · AI 调优助手：挂载 agentkit 的 embed.js。关闭时只说明原因（disabled / no_llm / init_failed），
 * 不请求脚本；启用时才加载，并把窗口卸载或关闭时销毁实例。
 */
const props = defineProps<{
  enabled: boolean
  reason: string
  /** A small summary (mode, counts, last dry-run choice) — never the whole draft. */
  context: Record<string, unknown>
}>()

const { t, te } = useI18n()
const session = useSessionStore()

const baseUrl = `${getAPIBaseURL()}/gatex/auto-router/sandbox-agent`

/** One load per src: reopening the drawer reuses the registered global. */
const scriptLoads = new Map<string, Promise<AgentKitGlobal>>()

function windowAgentKit(): AgentKitGlobal | undefined {
  return (window as unknown as { AgentKit?: AgentKitGlobal }).AgentKit
}

function loadAgentKit(): Promise<AgentKitGlobal> {
  const existing = windowAgentKit()
  if (existing?.mountInline) return Promise.resolve(existing)

  const src = `${baseUrl}/embed.js`
  const pending = scriptLoads.get(src)
  if (pending) return pending

  const promise = new Promise<AgentKitGlobal>((resolve, reject) => {
    const script = document.createElement('script')
    script.src = src
    script.async = true
    script.onload = () => {
      const loaded = windowAgentKit()
      if (loaded?.mountInline) {
        resolve(loaded)
        return
      }
      scriptLoads.delete(src)
      reject(new Error('AgentKit widget did not register on window'))
    }
    script.onerror = () => {
      scriptLoads.delete(src)
      reject(new Error(`HTTP ${src}`))
    }
    document.head.appendChild(script)
  })
  scriptLoads.set(src, promise)
  return promise
}

const state = ref<'loading' | 'error' | 'ready'>('loading')
const loadError = ref('')
const authWarning = ref('')
const forbidden = ref(false)
const reauthing = ref(false)
const containerRef = ref<HTMLElement | null>(null)

let widget: AgentKitWidget | null = null
let mounted = false
let reauthing_promise: Promise<void> | null = null
/** One automatic token refresh per mount: a still-401 token must not loop setToken → onUnauthorized. */
let autoRetried = false

const reasonText = computed(() => {
  const key = `autoRouter.sandbox.agent.reason.${props.reason}`
  return te(key) ? t(key) : props.reason
})

function destroyWidget(): void {
  if (widget) {
    widget.destroy()
    widget = null
  }
}

async function initAgent(): Promise<void> {
  if (!props.enabled) return
  state.value = 'loading'
  loadError.value = ''
  authWarning.value = ''
  forbidden.value = false
  destroyWidget()
  try {
    const ak = await loadAgentKit()
    if (!mounted || !props.enabled) return
    state.value = 'ready'
    autoRetried = false
    await nextTick()
    if (!mounted || !props.enabled || !containerRef.value) return
    widget = ak.mountInline(containerRef.value, {
      baseUrl,
      token: storage.getAuthToken() ?? '',
      layout: 'compact',
      theme: 'light',
      height: '100%',
      context: { ...props.context },
      onUnauthorized: () => {
        void handleUnauthorized()
      },
      onForbidden: handleForbidden
    })
  } catch (err) {
    if (!mounted) return
    loadError.value = err instanceof Error ? err.message : String(err)
    state.value = 'error'
  }
}

function handleForbidden(): void {
  forbidden.value = true
}

async function handleUnauthorized(): Promise<void> {
  if (reauthing_promise) return reauthing_promise
  if (autoRetried) {
    authWarning.value = t('autoRouter.sandbox.agent.unauthorized')
    return
  }
  autoRetried = true
  reauthing_promise = (async () => {
    const failed = storage.getAuthToken()
    try {
      if (storage.getRefreshToken()) {
        try {
          await refreshAuthTokens({ failedAccessToken: failed })
        } catch {
          await session.recoverUpstreamSession()
        }
      } else {
        await session.recoverUpstreamSession()
      }
    } catch {
      // handled below: without a fresh token the operator sees the banner
    }
    const fresh = storage.getAuthToken()
    if (fresh && widget) {
      authWarning.value = ''
      widget.setToken(fresh)
      return
    }
    authWarning.value = t('autoRouter.sandbox.agent.unauthorized')
  })()
  try {
    await reauthing_promise
  } finally {
    reauthing_promise = null
  }
}

async function reauth(): Promise<void> {
  if (reauthing.value) return
  reauthing.value = true
  autoRetried = false
  try {
    await handleUnauthorized()
  } finally {
    reauthing.value = false
  }
}

// The summary follows the page: the widget only needs the delta, never a remount.
watch(
  () => props.context,
  (ctx) => widget?.setContext?.({ ...ctx }),
  { deep: true }
)

// Enabled later (a reload of the page config): mount then.
watch(
  () => props.enabled,
  (on) => {
    if (!on) {
      destroyWidget()
      state.value = 'loading'
      authWarning.value = ''
      forbidden.value = false
      return
    }
    if (mounted && state.value !== 'ready') void initAgent()
  }
)

onMounted(() => {
  mounted = true
  if (props.enabled) void initAgent()
})

onBeforeUnmount(() => {
  mounted = false
  destroyWidget()
})
</script>
