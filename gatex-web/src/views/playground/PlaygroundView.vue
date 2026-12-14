<template>
  <div class="flex h-full min-h-0 flex-col bg-surface">
    <!-- Top Workspace Toolbar -->
    <div class="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b border-border bg-surface px-5 py-2.5">
      <div class="flex min-w-0 flex-wrap items-center gap-2.5">
        <Segmented
          v-model="mode"
          :options="modeOptions"
          :label="t('nav.modelPlayground')"
          data-test="pg-mode-switch"
        />

        <span class="hidden h-5 w-px bg-border sm:block" aria-hidden="true" />

        <div class="flex items-center gap-1.5">
          <label for="pg-model-select" class="gx-form-label !mb-0 whitespace-nowrap text-fg-muted">{{ t('playground.modelLabel') }}</label>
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

        <div class="flex items-center gap-1.5">
          <label for="pg-key-select" class="gx-form-label !mb-0 whitespace-nowrap text-fg-muted">{{ t('playground.keyLabel') }}</label>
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
            class="inline-flex h-ctl items-center gap-1.5 rounded border border-dashed border-border-strong bg-canvas px-2.5 text-caption font-medium text-brand-600 transition-colors hover:border-brand-300 hover:bg-surface"
            data-test="pg-toolbar-create-key"
          >
            <GxIcon name="key" size="13px" />
            <span>{{ t('playground.toolbarCreateKey') }}</span>
          </RouterLink>
        </div>
      </div>

      <div class="flex shrink-0 items-center gap-2">
        <GxButton variant="default" :disabled="!selectedModel" data-test="pg-view-code" @click="codeModalOpen = true">
          <template #icon><GxIcon name="api" size="14px" /></template>
          {{ t('playground.viewCode') }}
        </GxButton>
        <GxButton v-if="mode === 'chat'" variant="default" :disabled="chatMessages.length === 0" data-test="pg-clear-chat" @click="clearChat">
          {{ t('playground.clearChat') }}
        </GxButton>
        <GxButton
          v-if="mode === 'chat'"
          :variant="showParams ? 'filled' : 'default'"
          data-test="pg-toggle-params"
          @click="showParams = !showParams"
        >
          <template #icon><GxIcon name="gear" size="14px" /></template>
          {{ t('playground.paramsBtn') }}
        </GxButton>
      </div>
    </div>

    <!-- Billing Notice Bar -->
    <div
      class="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border bg-canvas px-5 py-1.5 text-caption text-secondary"
      data-test="pg-notice-bar"
    >
      <div class="flex items-center gap-1.5">
        <GxIcon name="information" size="14px" class="text-fg-muted" />
        <span>{{ t('playground.billingNotice') }}</span>
      </div>
      <div class="flex items-center gap-3">
        <RouterLink to="/catalog" class="gx-link font-medium">{{ t('playground.goCatalog') }}</RouterLink>
        <RouterLink to="/keys" class="gx-link font-medium">{{ t('models.apiKeysBtn') }}</RouterLink>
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
      <section class="rounded-lg border border-border bg-surface">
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

    <!-- Live Code Modal -->
    <GxModal :show="codeModalOpen" :title="t('playground.codeModalTitle')" size="lg" data-test="pg-code-modal" @close="codeModalOpen = false">
      <div class="space-y-3">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <Segmented v-model="codeLang" :options="langOptions" :label="t('playground.codeModalTitle')" data-test="pg-code-lang" />
          <GxButton size="sm" variant="default" data-test="pg-code-copy" @click="copyCodeSnippet">
            <template #icon><GxIcon name="copy" size="13px" /></template>
            {{ t('playground.copyCode') }}
          </GxButton>
        </div>
        <pre class="overflow-x-auto rounded-lg bg-ink-950 p-4 font-mono text-caption leading-relaxed text-ink-100" data-test="pg-code-preview"><code>{{ maskedCodeSnippet }}</code></pre>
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
import { GxAlert, GxButton, GxModal, GxSelect, GxSkeleton, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { Segmented, TableEmpty, copyText, decodeEntities, maskSecret } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useFeaturesStore } from '@/stores/features'
import { modelPlaygroundMode, resolveApiBaseUrl, type CallExampleLang, type PlaygroundMode } from '../models/callExamples'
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

async function copyCodeSnippet() {
  const payload = buildSnippetWithKey(selectedKey.value ? selectedKey.value.key : 'YOUR_API_KEY')
  if (!payload) return
  if (await copyText(payload)) {
    toast.success(selectedKey.value ? t('models.copiedWithKey') : t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}

onBeforeUnmount(() => {
  chatController?.abort()
})
</script>
