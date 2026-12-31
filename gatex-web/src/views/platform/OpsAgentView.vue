<template>
  <div class="flex h-full min-h-0 flex-col bg-surface" data-test="ops-agent-page">
    <!-- Top 52px workspace toolbar, aligned with PlaygroundView -->
    <div
      v-if="state === 'ready'"
      class="flex min-h-[52px] shrink-0 flex-wrap items-center justify-between gap-3 border-b border-border bg-surface px-5 py-2"
      data-test="ops-agent-toolbar"
    >
      <div class="flex min-w-0 flex-wrap items-center gap-2.5">
        <div class="flex items-center gap-1.5" data-test="ops-agent-key-group">
          <label for="ops-agent-key-select" class="gx-form-label !pb-0 whitespace-nowrap text-fg-muted">{{ t('opsAgent.keyLabel') }}</label>
          <GxSelect
            v-if="keyOptions.length > 0"
            id="ops-agent-key-select"
            :model-value="selectedKeyId"
            class="w-48 sm:w-56"
            :options="keyOptions"
            :searchable="keyOptions.length > 8"
            :placeholder="t('opsAgent.keyPlaceholder')"
            :aria-label="t('opsAgent.keyLabel')"
            data-test="ops-agent-key-select"
            @update:model-value="onKeyChange"
          />
          <RouterLink
            v-else
            to="/keys"
            class="inline-flex h-ctl items-center gap-1.5 rounded-[7px] border border-dashed border-border-strong bg-canvas px-2.5 text-caption font-medium text-brand-600 transition-colors hover:border-brand-300 hover:bg-surface"
            data-test="ops-agent-create-key"
          >
            {{ t('opsAgent.createKey') }}
          </RouterLink>
        </div>

        <span class="hidden h-5 w-px bg-border sm:block" aria-hidden="true" />

        <div class="flex items-center gap-1.5" data-test="ops-agent-model-group">
          <label for="ops-agent-model-select" class="gx-form-label !pb-0 whitespace-nowrap text-fg-muted">{{ t('opsAgent.modelLabel') }}</label>
          <GxSelect
            id="ops-agent-model-select"
            v-model="selectedModelCode"
            class="w-48 sm:w-56"
            :options="modelOptions"
            :searchable="modelOptions.length > 5"
            :disabled="!selectedKey || availableModelOptions.length === 0"
            :placeholder="modelPlaceholder"
            :aria-label="t('opsAgent.modelLabel')"
            data-test="ops-agent-model-select"
          />
        </div>
      </div>

      <div class="flex shrink-0 flex-wrap items-center gap-2">
        <span
          v-if="selectedKey && selectedModel"
          class="inline-flex items-center rounded-full border border-border bg-canvas px-2.5 py-1 text-caption tabular-nums text-fg-muted"
          data-test="ops-agent-context-pill"
        >
          {{ t('opsAgent.contextWindow', { window: contextWindowLabel }) }}
        </span>
      </div>
    </div>

    <GxAlert v-if="prereqVisible" type="warning" banner class="shrink-0" data-test="ops-agent-prereq-alert">
      <div class="flex flex-wrap items-center gap-1.5 text-caption">
        <span v-if="missingKey" data-test="ops-agent-no-key">
          {{ t('opsAgent.missingKey') }}
          <RouterLink to="/keys" class="gx-link ml-1 font-medium" data-test="ops-agent-go-keys">{{ t('opsAgent.goKeys') }}</RouterLink>
        </span>
        <span v-else-if="missingModel" data-test="ops-agent-no-model">
          {{ t('opsAgent.missingModel') }}
          <RouterLink to="/platform/models" class="gx-link ml-1 font-medium">{{ t('opsAgent.goModels') }}</RouterLink>
        </span>
      </div>
    </GxAlert>

    <GxAlert v-if="authWarning" type="warning" class="m-3 shrink-0" data-test="ops-agent-auth-warning">
      <span>{{ authWarning }}</span>
      <template #action>
        <GxButton size="sm" data-test="ops-agent-reauth-retry" @click="initAgent">{{ t('opsAgent.retry') }}</GxButton>
      </template>
    </GxAlert>

    <div v-if="state === 'loading'" class="gx-card m-3 space-y-3 p-6" data-test="ops-agent-loading">
      <p class="text-body text-fg-muted">{{ t('opsAgent.loading') }}</p>
      <GxSkeleton height="320px" />
    </div>

    <div v-else-if="state === 'disabled'" class="mx-auto mt-4 w-full max-w-3xl px-3" data-test="ops-agent-disabled">
      <section class="gx-card p-6">
        <CardHeader :title="t('opsAgent.disabledTitle')" :subtitle="disabledMessage || t('opsAgent.disabledDesc')" class="!mb-0">
          <template #action>
            <GxButton variant="primary" data-test="ops-agent-retry" @click="initAgent">
              <GxIcon name="refresh" :size="14" class="mr-1.5" />
              {{ t('opsAgent.retry') }}
            </GxButton>
          </template>
        </CardHeader>
      </section>
    </div>

    <div v-else-if="state === 'error'" class="mx-auto mt-4 w-full max-w-2xl px-3" data-test="ops-agent-error">
      <GxAlert type="warning">
        <span>{{ t('opsAgent.loadFailed', { message: errorMessage }) }}</span>
        <template #action>
          <GxButton size="sm" data-test="ops-agent-error-retry" @click="initAgent">{{ t('opsAgent.retry') }}</GxButton>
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
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import { loadOpsAgentOptions, type OpsAgentKeyOption, type OpsAgentOptionsResponse } from '@/api/opsAgent'
import { refreshAuthTokens } from '@/api/tokenRefresh'
import { getAPIBaseURL } from '@/api/url'
import { GxAlert, GxButton, GxSelect, GxSkeleton } from '@/components/base'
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

const state = ref<'loading' | 'disabled' | 'error' | 'ready'>('loading')
const disabledMessage = ref('')
const errorMessage = ref('')
const authWarning = ref('')
const containerRef = ref<HTMLElement | null>(null)

const optionsData = ref<OpsAgentOptionsResponse | null>(null)
const selectedModelCode = ref('')
const selectedKeyId = ref('')

const models = computed(() => optionsData.value?.models ?? [])
const keys = computed(() => optionsData.value?.keys ?? [])
const availableModelOptions = computed(() => models.value.filter((m) => m.available))
const selectedModel = computed(() => models.value.find((m) => m.code === selectedModelCode.value && m.available) ?? null)
const selectedKey = computed(() => keys.value.find((k) => String(k.id) === selectedKeyId.value) ?? null)

const modelOptions = computed(() =>
  models.value.map((m) => ({
    value: m.code,
    label: m.display_name && m.display_name !== m.code ? `${m.display_name} (${m.code})` : m.code,
    disabled: !m.available
  }))
)

function keyLabel(k: OpsAgentKeyOption): string {
  const parts = [k.name, k.masked_key, k.group_name].filter((x) => x && x.trim())
  return parts.join(' · ')
}

const keyOptions = computed(() => keys.value.map((k) => ({ value: String(k.id), label: keyLabel(k) })))

const contextWindowLabel = computed(() => {
  const n = selectedModel.value?.context_window ?? 0
  if (!n || n <= 0) return '—'
  return n >= 1000 ? `${Number((n / 1000).toFixed(1))}K` : String(n)
})

const modelPlaceholder = computed(() => {
  if (!selectedKey.value) return t('opsAgent.selectKeyFirst')
  if (availableModelOptions.value.length === 0) return t('opsAgent.missingModel')
  return t('opsAgent.modelPlaceholder')
})

const missingKey = computed(() => state.value === 'ready' && !selectedKey.value)
const missingModel = computed(() => state.value === 'ready' && !!selectedKey.value && !selectedModel.value)
const prereqVisible = computed(() => missingKey.value || missingModel.value)

let widget: AgentKitWidget | null = null
let mounted = false
let recoveringToken: Promise<void> | null = null
let optionsLoaded = false
let requestSeq = 0

function ownerId(): number | null {
  return session.member?.native_user_id ?? null
}

function identityKey(): string {
  const m = session.member
  return m ? `${m.native_user_id}:${m.member_id ?? ''}:${m.team?.code ?? ''}` : ''
}

let lastIdentity = identityKey()

function destroyWidget(): void {
  if (widget) {
    widget.destroy()
    widget = null
  }
}

function buildContext(): Record<string, unknown> {
  const ctx: Record<string, unknown> = {
    platform: 'GateX',
    route: '/platform/ops-agent',
    role: 'platform_admin',
    team: session.member?.team?.code ?? ''
  }
  if (selectedModelCode.value) ctx.model = selectedModelCode.value
  const keyId = Number(selectedKeyId.value)
  if (Number.isFinite(keyId) && keyId > 0) ctx.api_key_id = keyId
  return ctx
}

function persistSelection(): void {
  const owner = ownerId()
  if (owner === null || !optionsLoaded) return
  storage.setOpsAgentSelection(owner, {
    model: selectedModelCode.value,
    keyId: selectedKey.value ? selectedKey.value.id : null
  })
}

function pickDefaultModel(data: OpsAgentOptionsResponse, preferred?: string): string {
  const list = data.models ?? []
  const kept = preferred ? list.find((m) => m.code === preferred && m.available) : undefined
  const fallback = list.find((m) => m.code === data.default_model && m.available) ?? list.find((m) => m.available)
  return kept?.code ?? fallback?.code ?? ''
}

// Key-first restore: prefer the remembered key when still offered, fetch that
// key's models when it differs from the server default, then restore the model.
async function applyServerOptions(data: OpsAgentOptionsResponse, seq: number): Promise<'ok' | 'stale' | 'disabled'> {
  const owner = ownerId()
  const stored = owner === null ? null : storage.getOpsAgentSelection(owner)
  const keyList = data.keys ?? []
  const storedKey = stored && stored.keyId !== null ? keyList.find((k) => k.id === stored.keyId) : undefined
  const serverSelected =
    data.selected_key_id !== null && data.selected_key_id !== undefined
      ? keyList.find((k) => k.id === data.selected_key_id)?.id ?? null
      : null
  const defaultKey = data.default_key_id !== null ? keyList.find((k) => k.id === data.default_key_id)?.id ?? null : null
  const initialKeyId = storedKey?.id ?? serverSelected ?? defaultKey ?? keyList[0]?.id ?? null

  let effective = data
  if (initialKeyId !== null && initialKeyId !== data.selected_key_id) {
    const fetched = await loadOpsAgentOptions(initialKeyId)
    if (seq !== requestSeq) return 'stale'
    if (fetched.kind === 'disabled') return 'disabled'
    if (fetched.data.enabled) effective = fetched.data
  }
  optionsData.value = effective
  optionsLoaded = true
  selectedKeyId.value = initialKeyId !== null ? String(initialKeyId) : ''
  selectedModelCode.value = pickDefaultModel(effective, stored?.model)
  return 'ok'
}

async function onKeyChange(value: string | number | boolean | null): Promise<void> {
  const keyId = typeof value === 'string' || typeof value === 'number' ? String(value) : ''
  if (state.value !== 'ready' || !optionsLoaded || !keyId || keyId === selectedKeyId.value) return
  const seq = ++requestSeq
  const previousModel = selectedModelCode.value
  try {
    const result = await loadOpsAgentOptions(Number(keyId))
    if (!mounted || seq !== requestSeq || state.value !== 'ready') return
    if (result.kind === 'disabled' || !result.data.enabled) return
    const data = result.data
    optionsData.value = data
    selectedKeyId.value = keyId
    selectedModelCode.value = pickDefaultModel(data, previousModel)
  } catch (err) {
    if (!mounted || seq !== requestSeq) return
    errorMessage.value = err instanceof Error ? err.message : String(err)
    state.value = 'error'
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
    authWarning.value = t('opsAgent.unauthorized')
  })()
  try {
    await recoveringToken
  } finally {
    recoveringToken = null
  }
}

function handleForbidden(): void {
  authWarning.value = t('opsAgent.forbidden')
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
  optionsLoaded = false
  const seq = ++requestSeq
  destroyWidget()

  try {
    const result = await loadOpsAgentOptions()
    if (!mounted || seq !== requestSeq) return
    if (result.kind === 'disabled') {
      disabledMessage.value = result.message
      state.value = 'disabled'
      return
    }
    if (!result.data.enabled) {
      disabledMessage.value = ''
      state.value = 'disabled'
      return
    }

    const applied = await applyServerOptions(result.data, seq)
    if (!mounted || seq !== requestSeq || applied === 'stale') return
    if (applied === 'disabled') {
      disabledMessage.value = ''
      state.value = 'disabled'
      return
    }

    const ak = await loadAgentKit(opsAgentBase)
    if (!mounted || seq !== requestSeq) return

    state.value = 'ready'
    await nextTick()
    if (!mounted || !containerRef.value) return

    lastIdentity = identityKey()
    widget = ak.mountInline(containerRef.value, {
      baseUrl: opsAgentBase,
      token: storage.getAuthToken() ?? '',
      layout: 'console',
      sidebarOpen: true,
      theme: 'light',
      height: '100%',
      context: buildContext(),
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

async function onIdentityChanged(): Promise<void> {
  if (!mounted) return
  authWarning.value = ''
  const seq = ++requestSeq
  try {
    const result = await loadOpsAgentOptions()
    if (!mounted || seq !== requestSeq) return
    if (result.kind === 'disabled' || !result.data.enabled) {
      disabledMessage.value = result.kind === 'disabled' ? result.message : ''
      destroyWidget()
      state.value = 'disabled'
      return
    }
    if (state.value !== 'ready') {
      void initAgent()
      return
    }
    const applied = await applyServerOptions(result.data, seq)
    if (!mounted || seq !== requestSeq || applied !== 'ok') return
    if (widget) {
      widget.resetSession?.()
      widget.setToken(storage.getAuthToken() ?? '')
      widget.setContext?.(buildContext())
    }
  } catch (err) {
    if (!mounted || seq !== requestSeq) return
    errorMessage.value = err instanceof Error ? err.message : String(err)
    state.value = 'error'
  }
}

watch(
  [selectedModelCode, selectedKeyId],
  () => {
    if (state.value !== 'ready' || !optionsLoaded) return
    persistSelection()
    if (widget) widget.setContext?.(buildContext())
  }
)

watch(
  () => identityKey(),
  (next) => {
    if (next === lastIdentity) return
    lastIdentity = next
    void onIdentityChanged()
  }
)

onMounted(() => {
  mounted = true
  lastIdentity = identityKey()
  window.addEventListener('storage', onStorageChange)
  void initAgent()
})

onBeforeUnmount(() => {
  mounted = false
  window.removeEventListener('storage', onStorageChange)
  destroyWidget()
})
</script>
