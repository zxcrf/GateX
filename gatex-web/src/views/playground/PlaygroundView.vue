<template>
  <div class="flex h-full min-h-0 flex-col bg-surface">
    <!-- Top 52px Workspace Toolbar -->
    <div class="flex min-h-[52px] shrink-0 flex-wrap items-center justify-between gap-3 border-b border-border bg-surface px-5 py-2">
      <div class="flex min-w-0 flex-wrap items-center gap-2.5">
        <!-- Modality Switcher -->
        <div
          class="inline-flex items-center rounded-[8px] border border-border bg-ink-100 p-[3px]"
          role="group"
          :aria-label="t('nav.modelPlayground')"
          data-test="pg-mode-switch"
        >
          <button
            v-for="opt in modeOptions"
            :key="opt.value"
            type="button"
            :aria-pressed="mode === opt.value"
            :class="[
              'inline-flex h-[26px] items-center rounded-[6px] px-2.5 text-caption transition-[background-color,color,box-shadow]',
              mode === opt.value ? 'bg-surface font-semibold text-fg shadow-card' : 'font-medium text-secondary hover:text-fg'
            ]"
            @click="mode = opt.value"
          >
            {{ opt.label }}
          </button>
        </div>

        <span class="hidden h-5 w-px bg-border sm:block" aria-hidden="true" />

        <!-- Model Picker -->
        <div class="flex items-center gap-1.5">
          <label for="pg-model-select" class="gx-form-label !pb-0 whitespace-nowrap text-fg-muted">{{ t('playground.modelLabel') }}</label>
          <GxSelect
            id="pg-model-select"
            v-model="selectedModelCode"
            class="w-48 sm:w-56"
            :options="modelOptions"
            :searchable="modelOptions.length > 5"
            :disabled="modelOptions.length === 0"
            :placeholder="modelOptions.length === 0 ? t('playground.modelEmptyPlaceholder') : t('playground.modelPlaceholder')"
            :aria-label="t('playground.modelLabel')"
            data-test="pg-model-select"
          />
        </div>

        <!-- API Key Picker -->
        <div class="flex items-center gap-1.5">
          <label for="pg-key-select" class="gx-form-label !pb-0 whitespace-nowrap text-fg-muted">{{ t('playground.keyLabel') }}</label>
          <GxSelect
            v-if="activeKeys.length > 0"
            id="pg-key-select"
            v-model="selectedKeyId"
            class="w-48 sm:w-56"
            :options="keyOptions"
            :searchable="activeKeys.length > 8"
            :placeholder="t('playground.keyPlaceholder')"
            :aria-label="t('playground.keyLabel')"
            data-test="pg-key-select"
          />
          <RouterLink
            v-else-if="keysLoaded && !keysLoading"
            to="/keys"
            class="inline-flex h-ctl items-center gap-1.5 rounded-[7px] border border-dashed border-border-strong bg-canvas px-2.5 text-caption font-medium text-brand-600 transition-colors hover:border-brand-300 hover:bg-surface"
            data-test="pg-toolbar-create-key"
          >
            <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <circle cx="7.5" cy="15.5" r="4.5" />
              <path d="m21 2-9.6 9.6" />
              <path d="m15.5 7.5 3 3L22 7l-3-3" />
            </svg>
            <span>{{ t('playground.toolbarCreateKey') }}</span>
          </RouterLink>
        </div>
      </div>

      <!-- Right Billing Pill & Workspace Tools -->
      <div class="flex shrink-0 flex-wrap items-center gap-2">
        <span
          class="hidden items-center rounded-full border border-border bg-canvas px-2.5 py-1 text-caption tabular-nums text-fg-muted xl:inline-flex"
          :title="t('playground.billingNotice')"
          data-test="pg-billing-pill"
        >
          {{ billingPillText }}
        </span>

        <button
          type="button"
          :disabled="!selectedModel"
          class="inline-flex h-[30px] items-center gap-1.5 rounded-[7px] border border-border bg-surface px-2.5 text-caption font-medium text-ink-700 transition-colors hover:border-border-strong hover:text-fg disabled:cursor-not-allowed disabled:opacity-50"
          data-test="pg-view-code"
          @click="codeModalOpen = true"
        >
          <svg class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <polyline points="16 18 22 12 16 6" />
            <polyline points="8 6 2 12 8 18" />
          </svg>
          <span>{{ t('playground.viewCode') }}</span>
        </button>

        <button
          v-if="mode === 'chat'"
          type="button"
          :class="[
            'inline-flex h-[30px] items-center gap-1.5 rounded-[7px] border px-2.5 text-caption font-medium transition-colors',
            showParams
              ? 'border-brand-200 bg-brand-50 text-brand-600'
              : 'border-border bg-surface text-ink-700 hover:border-border-strong hover:text-fg'
          ]"
          data-test="pg-toggle-params"
          @click="showParams = !showParams"
        >
          <svg class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <line x1="4" y1="21" x2="4" y2="14" />
            <line x1="4" y1="10" x2="4" y2="3" />
            <line x1="12" y1="21" x2="12" y2="12" />
            <line x1="12" y1="8" x2="12" y2="3" />
            <line x1="20" y1="21" x2="20" y2="16" />
            <line x1="20" y1="12" x2="20" y2="3" />
          </svg>
          <span>{{ t('playground.paramsBtn') }}</span>
        </button>

        <button
          v-if="mode === 'chat'"
          type="button"
          :disabled="chatMessages.length === 0"
          class="inline-flex h-[30px] items-center gap-1.5 rounded-[7px] border border-border bg-surface px-2.5 text-caption font-medium text-ink-700 transition-colors hover:border-border-strong hover:text-fg disabled:cursor-not-allowed disabled:opacity-50"
          data-test="pg-clear-chat"
          @click="clearChat"
        >
          <svg class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M3 6h18" />
            <path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6" />
            <path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2" />
          </svg>
          <span>{{ t('playground.clearChat') }}</span>
        </button>
      </div>
    </div>

    <!-- Explicit Missing Model / Missing Key Prerequisite Banner -->
    <GxAlert v-if="prereqVisible" type="warning" banner class="shrink-0" data-test="pg-prereq-alert">
      <div class="flex flex-wrap items-center gap-1.5 text-caption">
        <template v-if="missingAvailableModel && missingKey">
          <span data-test="pg-no-models-hint">
            {{ t('playground.prereqBoth', { mode: t(`playground.modes.${mode}`) }) }}
            <RouterLink to="/catalog" class="gx-link font-medium">{{ t('playground.goCatalog') }}</RouterLink>
          </span>
          <span class="text-fg-muted">·</span>
          <span data-test="pg-no-keys-hint">
            <RouterLink to="/keys" class="gx-link font-medium" data-test="pg-create-key-link">{{ t('playground.createKeyLink') }}</RouterLink>
          </span>
        </template>
        <template v-else-if="missingAvailableModel">
          <span data-test="pg-no-models-hint">
            {{ t('playground.prereqNoModel', { mode: t(`playground.modes.${mode}`) }) }}
            <RouterLink to="/catalog" class="gx-link ml-1 font-medium">{{ t('playground.goCatalog') }}</RouterLink>
          </span>
        </template>
        <template v-else>
          <span data-test="pg-no-keys-hint">
            {{ t('playground.prereqNoKey') }}
            <RouterLink to="/keys" class="gx-link ml-1 font-medium" data-test="pg-create-key-link">{{ t('playground.createKeyLink') }}</RouterLink>
          </span>
        </template>
      </div>
    </GxAlert>

    <!-- Catalog Error / Loading -->
    <div v-if="catalog.error.value" class="p-5" data-test="pg-catalog-error">
      <section class="rounded-[10px] border border-border bg-surface shadow-card">
        <TableEmpty :error="catalog.error.value" @retry="catalog.reload" />
      </section>
    </div>

    <div v-else-if="catalog.loading.value && !catalog.data.value" class="space-y-4 p-5" data-test="pg-loading">
      <GxSkeleton height="120px" />
      <GxSkeleton height="260px" />
    </div>

    <!-- Active Modality Canvas -->
    <template v-else>
      <ChatPlayground
        v-if="mode === 'chat'"
        :model="selectedModel"
        :has-key="Boolean(selectedKey)"
        :blocked-reason="blockedReason"
        :show-params="showParams"
        :messages="chatMessages"
        :params="chatParams"
        :streaming="chatStreaming"
        @send="onSendChat"
        @stop="stopChat"
        @regenerate="regenerateChat"
        @update:params="(next) => (chatParams = next)"
        @reset-params="resetChatParams"
        @toggle-params="showParams = !showParams"
      />
      <ImagePlayground
        v-else-if="mode === 'image'"
        v-model:prompt="imageState.prompt"
        v-model:size="imageState.size"
        v-model:count="imageState.n"
        :model="selectedModel"
        :api-key="selectedKey?.key ?? ''"
        :blocked-reason="blockedReason"
      />
      <EmbeddingPlayground
        v-else-if="mode === 'embedding'"
        v-model:texts="embeddingTexts"
        :model="selectedModel"
        :api-key="selectedKey?.key ?? ''"
        :blocked-reason="blockedReason"
      />
      <RerankPlayground
        v-else
        v-model:query="rerankState.query"
        v-model:documents="rerankState.documents"
        :model="selectedModel"
        :api-key="selectedKey?.key ?? ''"
        :blocked-reason="blockedReason"
      />
    </template>

    <!-- Live Code Modal with Integrated Dark Terminal -->
    <GxModal :show="codeModalOpen" :title="t('playground.codeModalTitle')" size="lg" data-test="pg-code-modal" @close="codeModalOpen = false">
      <div class="space-y-3">
        <div class="overflow-hidden rounded-[10px] border border-ink-800 bg-ink-950 shadow-popover">
          <div class="flex flex-wrap items-center justify-between gap-2 border-b border-ink-800 bg-ink-900 px-3 py-2">
            <div class="flex items-center gap-1" role="tablist" :aria-label="t('playground.codeModalTitle')" data-test="pg-code-lang">
              <button
                v-for="opt in langOptions"
                :key="opt.value"
                type="button"
                role="tab"
                :aria-selected="codeLang === opt.value"
                :class="[
                  'rounded-[6px] px-2.5 py-1 text-caption font-medium transition-colors',
                  codeLang === opt.value ? 'bg-ink-800 text-white' : 'text-ink-300 hover:bg-ink-800 hover:text-white'
                ]"
                @click="codeLang = opt.value"
              >
                {{ opt.label }}
              </button>
            </div>

            <button
              type="button"
              :class="[
                'inline-flex h-7 items-center gap-1.5 rounded-[6px] px-2.5 text-caption font-medium text-white transition-colors',
                copiedModalCode ? 'bg-success-500' : 'bg-brand-500 hover:bg-brand-600'
              ]"
              data-test="pg-code-copy"
              @click="copyCodeSnippet"
            >
              <svg v-if="copiedModalCode" class="h-3 w-3 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polyline points="20 6 9 17 4 12" />
              </svg>
              <svg v-else class="h-3 w-3 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <rect x="9" y="9" width="13" height="13" rx="2" />
                <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
              </svg>
              <span>{{ copiedModalCode ? t('models.copiedShort') : t('playground.copyCode') }}</span>
            </button>
          </div>
          <pre class="overflow-x-auto p-4 font-mono text-caption leading-relaxed text-ink-100" data-test="pg-code-preview"><code><span v-for="(tok, idx) in highlightedCodeTokens" :key="idx" :class="tok.cls">{{ tok.text }}</span></code></pre>
        </div>
        <p class="text-caption text-fg-muted">{{ t('playground.codeModalHint') }}</p>
      </div>
    </GxModal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { listKeys } from '@/api/keys'
import { getOwnCatalog } from '@/api/modelPlaza'
import type { ApiKey } from '@/api/types'
import { GxAlert, GxModal, GxSelect, GxSkeleton, useToast } from '@/components/base'
import { TableEmpty, copyText, decodeEntities, maskSecret } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useFeaturesStore } from '@/stores/features'
import {
  formatYuanPerMillion,
  formatYuanPerRequest,
  modelPlaygroundMode,
  resolveApiBaseUrl,
  tokenizeCodeSnippet,
  type CallExampleLang,
  type PlaygroundMode
} from '../models/callExamples'
import ChatPlayground, { type ChatMessage } from './ChatPlayground.vue'
import EmbeddingPlayground from './EmbeddingPlayground.vue'
import ImagePlayground from './ImagePlayground.vue'
import RerankPlayground from './RerankPlayground.vue'
import { buildPlaygroundSnippet, streamChatCompletion, type ChatParams } from './playgroundApi'

const { t, tm } = useI18n()
const route = useRoute()
const toast = useToast()
const features = useFeaturesStore()

void features.ensure().catch(() => undefined)

const catalog = useAsyncResource((signal) => getOwnCatalog(signal))
const allModels = computed(() => catalog.data.value?.items ?? [])
const resolvedBaseUrl = computed(() => resolveApiBaseUrl(features.apiBaseURL, typeof window !== 'undefined' ? window.location.origin : ''))

const MODES: PlaygroundMode[] = ['chat', 'image', 'embedding', 'rerank']
const mode = ref<PlaygroundMode>('chat')
const modeOptions = computed(() => MODES.map((m) => ({ value: m, label: t(`playground.modes.${m}`) })))

const availableModeModels = computed(() =>
  allModels.value.filter((m) => m.available && modelPlaygroundMode(m) === mode.value)
)
const fallbackModeModels = computed(() =>
  availableModeModels.value.length > 0 ? availableModeModels.value : allModels.value.filter((m) => modelPlaygroundMode(m) === mode.value)
)

const selectedModelCode = ref('')
const modelOptions = computed(() =>
  fallbackModeModels.value.map((m) => ({
    value: m.code,
    label: m.display_name && m.display_name !== m.code ? `${m.display_name} (${m.code})` : m.code,
    disabled: !m.available
  }))
)
const selectedModel = computed(() => allModels.value.find((m) => m.code === selectedModelCode.value) ?? null)

const billingPillText = computed(() => {
  const m = selectedModel.value
  if (!m) return t('playground.billingShortFallback')
  if (!m.billing_mode || m.billing_mode === 'token') {
    const inp = formatYuanPerMillion(m.prices?.input_price, m.rate_multiplier)
    const out = formatYuanPerMillion(m.prices?.output_price, m.rate_multiplier)
    if (inp !== '-' && out !== '-') return t('playground.billingShortToken', { in: inp, out })
    if (inp !== '-') return t('playground.billingShortInputOnly', { in: inp })
    return t('playground.billingShortFallback')
  }
  const single = formatYuanPerRequest(m.prices?.per_request_price, m.rate_multiplier)
  if (single !== '-') {
    const unit = m.billing_mode === 'image' ? t('models.perImageUnit') : t('models.perRequestUnit')
    return t('playground.billingShortSingle', { price: single, unit })
  }
  return t('playground.billingShortFallback')
})

const activeKeys = ref<ApiKey[]>([])
const keysLoading = ref(false)
const keysLoaded = ref(false)
const selectedKeyId = ref('')
let keysReqSeq = 0

async function loadActiveKeys() {
  const seq = ++keysReqSeq
  keysLoading.value = true
  try {
    const res = await listKeys({ page: 1, page_size: 50, status: 'active' })
    if (seq !== keysReqSeq) return
    activeKeys.value = res.items ?? []
    if (!selectedKeyId.value && activeKeys.value.length > 0) {
      selectedKeyId.value = String(activeKeys.value[0].id)
    }
  } catch {
    if (seq !== keysReqSeq) return
    activeKeys.value = []
  } finally {
    if (seq === keysReqSeq) {
      keysLoading.value = false
      keysLoaded.value = true
    }
  }
}

onMounted(() => {
  void loadActiveKeys()
})

const selectedKey = computed(() => activeKeys.value.find((k) => String(k.id) === selectedKeyId.value) ?? null)
const missingAvailableModel = computed(() => Boolean(catalog.data.value) && (!selectedModel.value || !selectedModel.value.available))
const missingKey = computed(() => keysLoaded.value && !keysLoading.value && !selectedKey.value)
const prereqVisible = computed(() => missingAvailableModel.value || missingKey.value)
const blockedReason = computed(() => {
  if (missingAvailableModel.value) return t('playground.blockedNoModel')
  if (missingKey.value) return t('playground.blockedNoKey')
  return ''
})
const keyOptions = computed(() =>
  activeKeys.value.map((k) => ({
    value: String(k.id),
    label: `${decodeEntities(k.name)} (${maskSecret(k.key)})`
  }))
)

function applyQuerySelection() {
  const qModel = typeof route.query.model === 'string' ? route.query.model.trim() : ''
  const qMode = typeof route.query.mode === 'string' ? route.query.mode.trim() : ''

  if (qModel && allModels.value.length > 0) {
    const found = allModels.value.find((m) => m.code === qModel) ?? allModels.value.find((m) => m.aliases.includes(qModel))
    if (found) {
      const mMode = modelPlaygroundMode(found)
      if (mMode) mode.value = mMode
      selectedModelCode.value = found.code
      return
    }
  }
  if ((MODES as string[]).includes(qMode)) {
    mode.value = qMode as PlaygroundMode
  }
}

watch([() => allModels.value.length, () => route.query.model, () => route.query.mode], applyQuerySelection, { immediate: true })

watch(
  [mode, fallbackModeModels],
  () => {
    const list = fallbackModeModels.value
    if (list.length === 0) {
      selectedModelCode.value = ''
      return
    }
    if (!list.some((m) => m.code === selectedModelCode.value)) {
      const preferred = list.find((m) => m.available) ?? list[0]
      selectedModelCode.value = preferred.code
    }
  },
  { immediate: true }
)

// Chat state
const DEFAULT_CHAT_PARAMS = (): ChatParams => ({
  systemPrompt: '',
  temperature: 0.7,
  maxTokens: 2048,
  topP: 1,
  stream: true
})
const showParams = ref(true)
const chatParams = ref<ChatParams>(DEFAULT_CHAT_PARAMS())
const chatMessages = ref<ChatMessage[]>([])
const chatStreaming = ref(false)
let chatController: AbortController | null = null
let msgSeq = 0

function resetChatParams() {
  chatParams.value = DEFAULT_CHAT_PARAMS()
}

function nowHHMM(): string {
  const d = new Date()
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

function stopChat() {
  chatController?.abort()
}

function clearChat() {
  stopChat()
  chatMessages.value = []
}

async function runAssistantTurn(historyMessages: ChatMessage[]) {
  const model = selectedModel.value
  const key = selectedKey.value
  if (!model || !key) return

  chatController?.abort()
  chatController = new AbortController()
  const assistantId = `msg-${++msgSeq}`
  const assistantMsg = reactive<ChatMessage>({
    id: assistantId,
    role: 'assistant',
    content: '',
    reasoning: '',
    thinking: false,
    createdAt: nowHHMM()
  })
  chatMessages.value = [...historyMessages, assistantMsg]
  chatStreaming.value = true

  try {
    const result = await streamChatCompletion({
      model: model.code,
      platform: model.platform,
      apiKey: key.key,
      messages: historyMessages.map((m) => ({ role: m.role, content: m.content })),
      params: chatParams.value,
      signal: chatController.signal,
      onUpdate: (u) => {
        assistantMsg.content = u.content
        assistantMsg.reasoning = u.reasoning
        assistantMsg.thinking = u.thinking
        assistantMsg.ttftMs = u.ttftMs
        assistantMsg.thinkingMs = u.thinkingMs
      }
    })
    assistantMsg.content = result.content
    assistantMsg.reasoning = result.reasoning
    assistantMsg.thinking = false
    assistantMsg.ttftMs = result.ttftMs
    assistantMsg.thinkingMs = result.thinkingMs
    assistantMsg.totalMs = result.totalMs
    assistantMsg.tokensPerSec = result.tokensPerSec
    assistantMsg.promptTokens = result.promptTokens
    assistantMsg.completionTokens = result.completionTokens
    assistantMsg.totalTokens = result.totalTokens
  } catch (e) {
    assistantMsg.thinking = false
    if (e instanceof DOMException && e.name === 'AbortError') {
      assistantMsg.aborted = true
    } else {
      assistantMsg.error = e instanceof Error ? e.message : String(e)
    }
  } finally {
    chatStreaming.value = false
    chatController = null
  }
}

function onSendChat(text: string) {
  if (!selectedModel.value || !selectedModel.value.available || !selectedKey.value || chatStreaming.value) return
  const userMsg: ChatMessage = {
    id: `msg-${++msgSeq}`,
    role: 'user',
    content: text,
    createdAt: nowHHMM()
  }
  void runAssistantTurn([...chatMessages.value, userMsg])
}

function regenerateChat() {
  if (chatStreaming.value || chatMessages.value.length === 0) return
  const last = chatMessages.value[chatMessages.value.length - 1]
  const history = last.role === 'assistant' ? chatMessages.value.slice(0, -1) : [...chatMessages.value]
  if (history.length === 0) return
  void runAssistantTurn(history)
}

// Multimodal shared inputs (live-synced with Code Modal)
const imageState = reactive({
  prompt: t('playground.image.defaultPrompt'),
  size: '1024x1024',
  n: 1
})

const defaultEmbed = tm('playground.embedding.defaultTexts')
const embeddingTexts = ref<string[]>(Array.isArray(defaultEmbed) ? [...(defaultEmbed as string[])] : [''])

const defaultRerankDocs = tm('playground.rerank.defaultDocs')
const rerankState = reactive({
  query: t('playground.rerank.defaultQuery'),
  documents: Array.isArray(defaultRerankDocs) ? [...(defaultRerankDocs as string[])] : ['']
})

// Live Code Modal
const codeModalOpen = ref(false)
const codeLang = ref<CallExampleLang>('curl')
const langOptions = computed<Array<{ value: CallExampleLang; label: string }>>(() => [
  { value: 'curl', label: t('models.langCurl') },
  { value: 'python', label: t('models.langPython') },
  { value: 'node', label: t('models.langNode') }
])

function buildSnippetWithKey(apiKeyValue: string): string {
  const m = selectedModel.value
  if (!m) return ''
  return buildPlaygroundSnippet({
    mode: mode.value,
    lang: codeLang.value,
    model: m.code,
    platform: m.platform,
    baseUrl: resolvedBaseUrl.value,
    apiKey: apiKeyValue,
    chat: {
      messages: chatMessages.value.filter((x) => x.content.trim()).map((x) => ({ role: x.role, content: x.content })),
      params: chatParams.value
    },
    image: imageState,
    embedding: { texts: embeddingTexts.value },
    rerank: rerankState
  })
}

const maskedCodeSnippet = computed(() =>
  buildSnippetWithKey(selectedKey.value ? maskSecret(selectedKey.value.key) : 'YOUR_API_KEY')
)
const highlightedCodeTokens = computed(() => tokenizeCodeSnippet(maskedCodeSnippet.value, codeLang.value))

const copiedModalCode = ref(false)
let modalCopyTimer: ReturnType<typeof setTimeout> | undefined

async function copyCodeSnippet() {
  const payload = buildSnippetWithKey(selectedKey.value ? selectedKey.value.key : 'YOUR_API_KEY')
  if (!payload) return
  if (await copyText(payload)) {
    copiedModalCode.value = true
    clearTimeout(modalCopyTimer)
    modalCopyTimer = setTimeout(() => {
      copiedModalCode.value = false
    }, 1500)
    toast.success(selectedKey.value ? t('models.copiedWithKey') : t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}

onBeforeUnmount(() => {
  chatController?.abort()
  clearTimeout(modalCopyTimer)
})
</script>
