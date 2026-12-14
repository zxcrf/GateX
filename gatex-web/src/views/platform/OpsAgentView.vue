<template>
  <div class="flex h-full min-h-[540px] flex-col p-3 md:p-4" data-test="ops-agent-page">
    <GxAlert v-if="authWarning" type="warning" class="mb-3 shrink-0" data-test="ops-agent-auth-warning">
      <span>{{ authWarning }}</span>
      <template #action>
        <GxButton size="sm" data-test="ops-agent-reauth-retry" @click="initAgent">{{ t('platform.opsAgent.retry') }}</GxButton>
      </template>
    </GxAlert>

    <div v-if="state === 'loading'" class="gx-card space-y-3 p-6" data-test="ops-agent-loading">
      <p class="text-body text-fg-muted">{{ t('platform.opsAgent.loading') }}</p>
      <GxSkeleton height="320px" />
    </div>

    <div v-else-if="state === 'disabled'" class="mx-auto mt-4 w-full max-w-3xl" data-test="ops-agent-disabled">
      <section class="gx-card space-y-4 p-6">
        <CardHeader :title="t('platform.opsAgent.disabledTitle')" :subtitle="disabledMessage" class="!mb-0">
          <template #action>
            <GxButton variant="primary" data-test="ops-agent-retry" @click="initAgent">
              <GxIcon name="refresh" :size="14" class="mr-1.5" />
              {{ t('platform.opsAgent.retry') }}
            </GxButton>
          </template>
        </CardHeader>
        <div class="space-y-2 rounded-lg border border-border bg-canvas p-4">
          <div class="text-caption font-medium text-fg">{{ t('platform.opsAgent.configExampleTitle') }}</div>
          <pre class="overflow-x-auto font-mono text-caption leading-6 text-fg-muted" data-test="ops-agent-env-hints">{{ envConfigExample }}</pre>
        </div>
      </section>
    </div>

    <div v-else-if="state === 'error'" class="mx-auto mt-4 w-full max-w-2xl" data-test="ops-agent-error">
      <GxAlert type="warning">
        <span>{{ t('platform.opsAgent.loadFailed', { message: errorMessage }) }}</span>
        <template #action>
          <GxButton size="sm" data-test="ops-agent-error-retry" @click="initAgent">{{ t('platform.opsAgent.retry') }}</GxButton>
        </template>
      </GxAlert>
    </div>

    <div
      v-show="state === 'ready'"
      ref="containerRef"
      class="min-h-0 flex-1 overflow-hidden rounded-lg border border-border bg-white shadow-sm"
      data-test="ops-agent-container"
    ></div>
  </div>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { refreshAuthTokens } from '@/api/tokenRefresh'
import { getAPIBaseURL } from '@/api/url'
import { GxAlert, GxButton, GxSkeleton } from '@/components/base'
import { CardHeader } from '@/components/house'
import { GxIcon } from '@/components/icons'
import * as storage from '@/session/storage'
import { useSessionStore } from '@/stores/session'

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
  sidebarOpen?: boolean
  theme?: 'light' | 'dark' | 'system'
  height?: string
  context?: Record<string, unknown>
  onUnauthorized?: () => void
  onForbidden?: () => void
  onAction?: (action: string, payload?: unknown) => void
}

interface AgentKitGlobal {
  mountInline: (target: HTMLElement | string, opts: AgentKitMountOptions) => AgentKitWidget
}

const scriptLoadPromises = new Map<string, Promise<AgentKitGlobal>>()

function getWindowAgentKit(): AgentKitGlobal | undefined {
  return (window as unknown as { AgentKit?: AgentKitGlobal }).AgentKit
}

function loadAgentKit(baseUrl: string): Promise<AgentKitGlobal> {
  const existingGlobal = getWindowAgentKit()
  if (existingGlobal?.mountInline) {
    return Promise.resolve(existingGlobal)
  }
  const src = `${baseUrl}/embed.js`
  const pending = scriptLoadPromises.get(src)
  if (pending) return pending

  const promise = new Promise<AgentKitGlobal>((resolve, reject) => {
    const script = document.createElement('script')
    script.src = src
    script.async = true
    script.onload = () => {
      const loaded = getWindowAgentKit()
      if (loaded?.mountInline) {
        resolve(loaded)
      } else {
        scriptLoadPromises.delete(src)
        reject(new Error('AgentKit widget did not register on window'))
      }
    }
    script.onerror = () => {
      scriptLoadPromises.delete(src)
      reject(new Error(`Failed to load ${src}`))
    }
    document.head.appendChild(script)
  })
  scriptLoadPromises.set(src, promise)
  return promise
}

const { t } = useI18n()
const router = useRouter()
const session = useSessionStore()

const opsAgentBase = `${getAPIBaseURL()}/gatex/ops-agent`
const envConfigExample = [
  'GATEX_OPS_AGENT_ENABLED=true',
  'GATEX_OPS_AGENT_LLM_BASE_URL=https://llm.example.com/v1',
  'GATEX_OPS_AGENT_LLM_API_KEY=<your-api-key>',
  'GATEX_OPS_AGENT_LLM_MODEL=<model-name>',
  'GATEX_OPS_AGENT_WORKSPACE_DIR=/etc/gatex/ops-workspace # 可选：挂载环境专属 AGENTS.md 与运行手册'
].join('\n')

const state = ref<'loading' | 'disabled' | 'error' | 'ready'>('loading')
const disabledMessage = ref('')
const errorMessage = ref('')
const authWarning = ref('')
const containerRef = ref<HTMLElement | null>(null)

let widget: AgentKitWidget | null = null
let mounted = false
let recoveringToken: Promise<void> | null = null
let lastNativeUserId: number | null = session.member?.native_user_id ?? null

function destroyWidget(): void {
  if (widget) {
    widget.destroy()
    widget = null
  }
}

function currentContext(): Record<string, unknown> {
  return {
    platform: 'GateX',
    route: '/platform/ops-agent',
    role: 'platform_admin',
    team: session.member?.team?.code ?? ''
  }
}

async function handleUnauthorized(): Promise<void> {
  if (recoveringToken) return recoveringToken
  recoveringToken = (async () => {
    const failedToken = storage.getAuthToken()
    if (storage.getRefreshToken()) {
      try {
        await refreshAuthTokens({ failedAccessToken: failedToken })
      } catch {
        await session.recoverUpstreamSession()
      }
    } else {
      await session.recoverUpstreamSession()
    }
    const freshToken = storage.getAuthToken()
    if (freshToken && widget) {
      authWarning.value = ''
      widget.setToken(freshToken)
      return
    }
    authWarning.value = t('platform.opsAgent.unauthorized')
  })()
  try {
    await recoveringToken
  } finally {
    recoveringToken = null
  }
}

function handleForbidden(): void {
  authWarning.value = t('platform.opsAgent.forbidden')
}

function handleHostAction(action: string, payload?: unknown): void {
  let target: unknown
  if (typeof action === 'string' && action.startsWith('navigate:')) {
    target = action.slice('navigate:'.length)
  } else if ((action === 'navigate' || action === 'host:navigate') && payload && typeof payload === 'object') {
    target = (payload as { path?: unknown }).path
  }
  if (typeof target === 'string' && target.startsWith('/') && !target.startsWith('//')) {
    void router.push(target)
  }
}

function onStorageChange(ev: StorageEvent): void {
  if (!widget) return
  if (ev.key === storage.UPSTREAM_KEYS.token) {
    widget.setToken(ev.newValue ?? '')
  }
}

async function initAgent(): Promise<void> {
  state.value = 'loading'
  authWarning.value = ''
  errorMessage.value = ''
  destroyWidget()

  try {
    const res = await fetch(`${opsAgentBase}/api/health`, { credentials: 'same-origin' })
    if (res.status === 503) {
      let msg = ''
      try {
        const body = (await res.json()) as { message?: string }
        msg = body.message ?? ''
      } catch {
        // fallback to translated description
      }
      disabledMessage.value = msg || t('platform.opsAgent.disabledDesc')
      if (mounted) state.value = 'disabled'
      return
    }
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}`)
    }

    const ak = await loadAgentKit(opsAgentBase)
    if (!mounted) return

    state.value = 'ready'
    await nextTick()
    if (!mounted || !containerRef.value) return

    lastNativeUserId = session.member?.native_user_id ?? null
    widget = ak.mountInline(containerRef.value, {
      baseUrl: opsAgentBase,
      token: storage.getAuthToken() ?? '',
      layout: 'console',
      sidebarOpen: true,
      theme: 'light',
      height: '100%',
      context: currentContext(),
      onUnauthorized: () => {
        void handleUnauthorized()
      },
      onForbidden: handleForbidden,
      onAction: handleHostAction
    })
  } catch (err) {
    if (!mounted) return
    errorMessage.value = err instanceof Error ? err.message : String(err)
    state.value = 'error'
  }
}

watch(
  () => session.member?.native_user_id ?? null,
  (nextId) => {
    if (!widget) {
      lastNativeUserId = nextId
      return
    }
    if (nextId !== lastNativeUserId) {
      lastNativeUserId = nextId
      widget.resetSession?.()
      widget.setToken(storage.getAuthToken() ?? '')
      widget.setContext?.(currentContext())
    }
  }
)

onMounted(() => {
  mounted = true
  window.addEventListener('storage', onStorageChange)
  void initAgent()
})

onBeforeUnmount(() => {
  mounted = false
  window.removeEventListener('storage', onStorageChange)
  destroyWidget()
})
</script>
