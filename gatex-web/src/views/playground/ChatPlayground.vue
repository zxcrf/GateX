<template>
  <div class="flex min-h-0 flex-1 overflow-hidden">
    <!-- Center Reading & Composer Column -->
    <section class="flex min-w-0 flex-1 flex-col bg-surface">
      <div ref="scrollRef" class="min-h-0 flex-1 overflow-y-auto px-5 py-6" data-test="pg-chat-stream">
        <div class="mx-auto flex w-full max-w-[740px] flex-col gap-5">
          <!-- Empty State -->
          <div v-if="messages.length === 0" class="flex flex-col items-center justify-center py-8 text-center" data-test="pg-chat-empty">
            <span
              class="grid h-11 w-11 place-items-center rounded-[10px] bg-brand-50 text-brand-600 ring-1 ring-inset ring-brand-200"
              data-test="pg-chat-empty-icon"
              aria-hidden="true"
            >
              <svg class="h-[22px] w-[22px]" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
                <path d="M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .964L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z" />
                <path d="M20 3v4" />
                <path d="M22 5h-4" />
                <path d="M4 17v2" />
                <path d="M5 18H3" />
              </svg>
            </span>
            <h2 class="mt-3 text-base font-semibold text-fg">
              {{ model ? (model.display_name || model.code) : t('playground.modelPlaceholder') }}
            </h2>
            <div v-if="model" class="mt-2 flex flex-wrap items-center justify-center gap-1.5">
              <GxTag v-if="model.vendor" tone="neutral">{{ model.vendor }}</GxTag>
              <GxTag tone="neutral">{{ platformName(model.platform) }}</GxTag>
              <GxTag v-if="contextWindowLabel" tone="neutral">{{ contextWindowLabel }}</GxTag>
            </div>
            <p class="mt-2 max-w-md text-body text-secondary">
              {{ model?.description || t('playground.chat.emptyDesc') }}
            </p>
            <div class="mt-6 grid w-full max-w-2xl gap-2.5 sm:grid-cols-2">
              <button
                v-for="(prompt, idx) in starterPrompts"
                :key="idx"
                type="button"
                class="group flex items-start justify-between gap-2 rounded-[9px] border border-border bg-canvas px-3.5 py-2.5 text-left text-body text-secondary transition-[border-color,background-color,color,box-shadow] hover:border-brand-300 hover:bg-surface hover:text-fg hover:shadow-card"
                data-test="pg-starter-prompt"
                @click="sendQuickPrompt(prompt)"
              >
                <span class="min-w-0 flex-1 leading-relaxed">{{ prompt }}</span>
                <svg class="mt-1 h-[13px] w-[13px] shrink-0 text-fg-muted opacity-0 transition-opacity group-hover:opacity-100" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <line x1="5" y1="12" x2="19" y2="12" />
                  <polyline points="12 5 19 12 12 19" />
                </svg>
              </button>
            </div>
          </div>

          <!-- Message Stream -->
          <template v-else>
            <template v-for="(msg, idx) in messages" :key="msg.id">
              <!-- User Bubble -->
              <div v-if="msg.role === 'user'" class="flex justify-end" data-test="pg-msg-user">
                <div class="max-w-[82%] whitespace-pre-wrap break-words rounded-[14px] rounded-br-[4px] border border-brand-100 bg-brand-50 px-4 py-2.5 text-body leading-relaxed text-fg">
                  {{ msg.content }}
                </div>
              </div>

              <!-- Assistant Editorial Block -->
              <article v-else class="flex items-start gap-3" data-test="pg-msg-assistant">
                <span
                  class="grid h-7 w-7 shrink-0 place-items-center rounded-[7px] bg-brand-50 text-brand-600 ring-1 ring-inset ring-brand-200"
                  data-test="pg-msg-assistant-avatar"
                  aria-hidden="true"
                >
                  <svg class="h-[15px] w-[15px]" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                    <path d="M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .964L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z" />
                    <path d="M20 3v4" />
                    <path d="M22 5h-4" />
                    <path d="M4 17v2" />
                    <path d="M5 18H3" />
                  </svg>
                </span>

                <div class="flex min-w-0 flex-1 flex-col gap-2.5">
                  <!-- Collapsible Reasoning Block -->
                  <div v-if="msg.reasoning || msg.thinking" class="flex flex-col items-start gap-1.5">
                    <button
                      type="button"
                      class="inline-flex h-7 items-center gap-1.5 rounded-[6px] border border-border bg-canvas px-2.5 text-caption font-medium text-fg-muted transition-colors hover:text-fg"
                      data-test="pg-thinking-toggle"
                      @click="toggleThinking(msg)"
                    >
                      <svg
                        :class="['h-3 w-3 shrink-0 transition-transform', isThinkingOpen(msg) && 'rotate-90']"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="2"
                        stroke-linecap="round"
                        stroke-linejoin="round"
                        aria-hidden="true"
                      >
                        <polyline points="9 18 15 12 9 6" />
                      </svg>
                      <span class="tabular-nums">
                        {{
                          msg.thinking
                            ? t('playground.chat.thinkingStreaming')
                            : msg.thinkingMs
                              ? t('playground.chat.thinkingDone', { s: (msg.thinkingMs / 1000).toFixed(1) })
                              : t('playground.chat.thinkingDoneNoTime')
                        }}
                      </span>
                    </button>
                    <div
                      v-if="isThinkingOpen(msg)"
                      class="w-full whitespace-pre-wrap rounded-r-[8px] border-l-2 border-brand-300 bg-canvas px-3 py-2 text-caption leading-relaxed text-fg-muted"
                      data-test="pg-thinking-body"
                    >
                      {{ msg.reasoning }}
                    </div>
                  </div>

                  <!-- Answer Content -->
                  <div v-if="hasAnswerContent(msg, idx)" :class="!(msg.reasoning || msg.thinking) && msg.content && 'pt-1'" data-test="pg-msg-answer">
                    <div v-if="isInitialLoading(msg, idx)" class="flex h-7 items-center">
                      <GxSpinner size="sm" />
                    </div>
                    <MarkdownLite v-if="msg.content" :source="msg.content" />
                    <GxAlert v-if="msg.error" type="error" :class="msg.content && 'mt-2'" data-test="pg-msg-error">
                      {{ msg.error }}
                    </GxAlert>
                    <p v-else-if="msg.aborted && !msg.content" class="flex h-7 items-center text-caption text-fg-muted">
                      {{ t('playground.chat.aborted') }}
                    </p>
                  </div>

                  <!-- Metrics & Action Chips -->
                  <div
                    v-if="!(streaming && idx === messages.length - 1)"
                    class="flex flex-wrap items-center justify-between gap-2 text-caption tabular-nums text-tertiary"
                    data-test="pg-msg-meta"
                  >
                    <span>{{ formatMetrics(msg) }}</span>
                    <div class="flex items-center gap-1.5">
                      <button
                        v-if="msg.content"
                        type="button"
                        class="inline-flex items-center gap-1 rounded-[5px] bg-canvas px-2 py-0.5 text-secondary transition-colors hover:bg-ink-100 hover:text-fg"
                        data-test="pg-msg-copy"
                        @click="copyMessage(msg.content)"
                      >
                        <svg class="h-[11px] w-[11px]" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                          <rect x="9" y="9" width="13" height="13" rx="2" />
                          <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                        </svg>
                        <span>{{ t('playground.chat.copyMsg') }}</span>
                      </button>
                      <button
                        v-if="idx === messages.length - 1"
                        type="button"
                        class="inline-flex items-center gap-1 rounded-[5px] bg-canvas px-2 py-0.5 text-secondary transition-colors hover:bg-ink-100 hover:text-fg"
                        data-test="pg-msg-regenerate"
                        @click="emit('regenerate')"
                      >
                        <svg class="h-[11px] w-[11px]" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                          <polyline points="23 4 23 10 17 10" />
                          <path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
                        </svg>
                        <span>{{ t('playground.chat.regenerate') }}</span>
                      </button>
                    </div>
                  </div>
                </div>
              </article>
            </template>
          </template>
        </div>
      </div>

      <!-- Docked Composer -->
      <div class="shrink-0 px-5 pb-4 pt-2">
        <div class="mx-auto flex w-full max-w-[740px] flex-col gap-2.5 rounded-[12px] border border-border-strong bg-surface px-3.5 py-2.5 shadow-card transition-colors focus-within:border-brand-500">
          <textarea
            v-model="draft"
            rows="2"
            :placeholder="t('playground.chat.composerPlaceholder')"
            class="w-full resize-none bg-transparent text-body text-fg placeholder:text-placeholder focus:outline-none"
            data-test="pg-chat-input"
            @keydown="onComposerKeydown"
          />
          <div class="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-2">
            <span v-if="blockedReason" class="inline-flex items-center gap-1.5 text-caption text-warning-700" data-test="pg-chat-blocked-hint">
              <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="10" />
                <line x1="12" y1="16" x2="12" y2="12" />
                <line x1="12" y1="8" x2="12.01" y2="8" />
              </svg>
              <span>{{ blockedReason }}</span>
            </span>
            <span v-else class="text-caption tabular-nums text-fg-muted">{{ composerMeta }} · {{ t('playground.chat.composerShortcut') }}</span>

            <button
              v-if="streaming"
              type="button"
              class="inline-flex h-8 items-center gap-1.5 rounded-full bg-danger-500 px-3 text-caption font-medium text-white transition-colors hover:bg-danger-600"
              data-test="pg-chat-stop"
              @click="emit('stop')"
            >
              <svg class="h-3 w-3 shrink-0" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
                <rect x="5" y="5" width="14" height="14" rx="2" />
              </svg>
              <span>{{ t('playground.chat.stop') }}</span>
            </button>
            <button
              v-else
              type="button"
              :disabled="!canSubmit"
              :title="t('playground.chat.send')"
              :aria-label="t('playground.chat.send')"
              class="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-brand-500 text-white transition-colors hover:bg-brand-600 disabled:cursor-not-allowed disabled:bg-ink-200 disabled:text-ink-400"
              data-test="pg-chat-send"
              @click="submit"
            >
              <svg class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <line x1="12" y1="19" x2="12" y2="5" />
                <polyline points="5 12 12 5 19 12" />
              </svg>
            </button>
          </div>
        </div>
      </div>
    </section>

    <!-- Collapsible Right Parameters Panel -->
    <aside
      v-if="showParams"
      class="flex w-[272px] shrink-0 flex-col gap-4 overflow-y-auto border-l border-border bg-canvas p-4 sm:w-[292px]"
      data-test="pg-params-panel"
    >
      <div class="flex items-center justify-between border-b border-border pb-2.5">
        <span class="text-body font-semibold text-fg">{{ t('playground.chat.paramsTitle') }}</span>
        <button
          type="button"
          class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-fg-muted hover:text-fg"
          :aria-label="t('playground.collapseParams')"
          @click="emit('toggle-params')"
        >
          <svg class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <polyline points="9 18 15 12 9 6" />
          </svg>
        </button>
      </div>

      <div class="flex flex-col gap-1.5">
        <div class="flex items-center gap-1">
          <label for="pg-system-prompt" class="gx-form-label !pb-0">{{ t('playground.chat.systemPrompt') }}</label>
          <GxTooltip :content="t('playground.chat.systemPromptHelp')" width-class="w-60" />
        </div>
        <GxTextArea
          id="pg-system-prompt"
          :model-value="params.systemPrompt"
          :placeholder="t('playground.chat.systemPromptPlaceholder')"
          :rows="3"
          @update:model-value="(v) => patchParams({ systemPrompt: v })"
        />
      </div>

      <div class="flex flex-col gap-1.5">
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center">
            <label for="pg-temp-range" class="gx-form-label !pb-0">{{ t('playground.chat.temperature') }}</label>
            <GxTooltip :content="t('playground.chat.temperatureHelp')" width-class="w-64" />
          </div>
          <span class="rounded-[5px] border border-border bg-surface px-2 py-0.5 font-mono text-caption font-semibold tabular-nums text-fg">
            {{ params.temperature.toFixed(1) }}
          </span>
        </div>
        <input
          id="pg-temp-range"
          type="range"
          min="0"
          max="2"
          step="0.1"
          :value="params.temperature"
          class="gx-range"
          @input="(e) => patchParams({ temperature: Number((e.target as HTMLInputElement).value) })"
        />
        <div class="flex items-center justify-between text-caption text-fg-muted">
          <span>{{ t('playground.chat.temperatureLow') }}</span>
          <span>{{ t('playground.chat.temperatureHigh') }}</span>
        </div>
        <p class="text-caption leading-snug text-fg-muted">{{ t('playground.chat.temperatureNote') }}</p>
      </div>

      <div class="flex flex-col gap-1.5">
        <div class="flex items-center">
          <label for="pg-max-tokens" class="gx-form-label !pb-0">{{ t('playground.chat.maxTokens') }}</label>
          <GxTooltip :content="t('playground.chat.maxTokensHelp')" width-class="w-60" />
        </div>
        <GxInput
          id="pg-max-tokens"
          type="number"
          :min="1"
          :max="maxContextCap"
          :model-value="params.maxTokens"
          @update:model-value="onMaxTokensChange"
        />
        <span v-if="contextWindowLabel" class="text-caption tabular-nums text-fg-muted">
          {{ t('playground.chat.maxTokensHint', { ctx: contextWindowLabel }) }}
        </span>
      </div>

      <div class="flex flex-col gap-1.5" data-test="pg-param-topp">
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center">
            <label for="pg-topp-range" class="gx-form-label !pb-0">{{ t('playground.chat.topP') }}</label>
            <GxTooltip :content="t('playground.chat.topPHelp')" width-class="w-64" />
          </div>
          <span class="rounded-[5px] border border-border bg-surface px-2 py-0.5 font-mono text-caption font-semibold tabular-nums text-fg">
            {{ params.topP.toFixed(2) }}
          </span>
        </div>
        <input
          id="pg-topp-range"
          type="range"
          min="0"
          max="1"
          step="0.05"
          :value="params.topP"
          class="gx-range"
          @input="(e) => patchParams({ topP: Number((e.target as HTMLInputElement).value) })"
        />
        <div class="flex items-center justify-between text-caption text-fg-muted">
          <span>{{ t('playground.chat.topPLow') }}</span>
          <span>{{ t('playground.chat.topPHigh') }}</span>
        </div>
        <p class="text-caption leading-snug text-fg-muted">{{ t('playground.chat.topPNote') }}</p>
      </div>

      <div class="flex items-center justify-between rounded-[8px] border border-border bg-surface px-3 py-2">
        <div class="flex items-center">
          <span class="text-body font-medium text-ink-700">{{ t('playground.chat.streamSwitch') }}</span>
          <GxTooltip :content="t('playground.chat.streamHelp')" width-class="w-60" />
        </div>
        <GxToggle :model-value="params.stream" @update:model-value="(v) => patchParams({ stream: v })" />
      </div>

      <div class="mt-auto pt-2">
        <button
          type="button"
          class="inline-flex h-8 w-full items-center justify-center rounded-[7px] border border-border bg-surface text-caption font-medium text-secondary transition-colors hover:border-border-strong hover:text-fg"
          @click="emit('reset-params')"
        >
          {{ t('playground.chat.resetParams') }}
        </button>
      </div>
    </aside>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CallableModel } from '@/api/modelPlaza'
import { GxAlert, GxInput, GxSpinner, GxTag, GxTextArea, GxToggle, GxTooltip, useToast } from '@/components/base'
import { MarkdownLite, copyText } from '@/components/house'
import { platformName } from '../platform/providers/labels'
import { formatContextWindow } from '../models/callExamples'
import type { ChatParams } from './playgroundApi'

export interface ChatMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  reasoning?: string
  thinking?: boolean
  thinkingMs?: number | null
  ttftMs?: number | null
  totalMs?: number | null
  tokensPerSec?: number | null
  promptTokens?: number | null
  completionTokens?: number | null
  totalTokens?: number | null
  error?: string
  aborted?: boolean
  createdAt: string
}

const props = defineProps<{
  model: CallableModel | null
  hasKey: boolean
  blockedReason?: string
  showParams: boolean
  messages: ChatMessage[]
  params: ChatParams
  streaming: boolean
}>()

const emit = defineEmits<{
  (e: 'send', text: string): void
  (e: 'stop'): void
  (e: 'regenerate'): void
  (e: 'update:params', value: ChatParams): void
  (e: 'reset-params'): void
  (e: 'toggle-params'): void
}>()

const { t, tm } = useI18n()
const toast = useToast()

const draft = ref('')
const scrollRef = ref<HTMLElement | null>(null)
const openThinkingMap = reactive<Record<string, boolean>>({})

const starterPrompts = computed(() => {
  const raw = tm('playground.chat.prompts')
  return Array.isArray(raw) ? (raw as string[]) : []
})

const contextWindowLabel = computed(() => (props.model ? formatContextWindow(props.model.context_window) : ''))
const maxContextCap = computed(() => (props.model && props.model.context_window > 0 ? props.model.context_window : 200000))

const composerMeta = computed(() => {
  const code = props.model?.code || '-'
  const stream = props.params.stream ? t('playground.chat.streamOnLabel') : t('playground.chat.streamOffLabel')
  return contextWindowLabel.value
    ? t('playground.chat.composerMetaContext', { code, ctx: contextWindowLabel.value, stream })
    : t('playground.chat.composerMeta', { code, stream })
})

const canSubmit = computed(() => Boolean(draft.value.trim() && props.model?.available && props.hasKey && !props.blockedReason && !props.streaming))

watch(
  () => props.messages.map((m) => `${m.id}:${m.content.length}:${m.reasoning?.length ?? 0}`).join('|'),
  () => {
    void nextTick(() => {
      if (scrollRef.value) {
        scrollRef.value.scrollTop = scrollRef.value.scrollHeight
      }
    })
  }
)

function isInitialLoading(msg: ChatMessage, idx: number): boolean {
  return props.streaming && idx === props.messages.length - 1 && !msg.content && !msg.reasoning && !msg.error
}

function hasAnswerContent(msg: ChatMessage, idx: number): boolean {
  return isInitialLoading(msg, idx) || Boolean(msg.content) || Boolean(msg.error) || Boolean(msg.aborted && !msg.content)
}

function isThinkingOpen(msg: ChatMessage): boolean {
  if (msg.id in openThinkingMap) return openThinkingMap[msg.id]
  return Boolean(msg.thinking)
}

function toggleThinking(msg: ChatMessage) {
  openThinkingMap[msg.id] = !isThinkingOpen(msg)
}

function patchParams(patch: Partial<ChatParams>) {
  emit('update:params', { ...props.params, ...patch })
}

function onMaxTokensChange(value: string | number | null) {
  const n = Number(value)
  if (!Number.isFinite(n) || n <= 0) return
  patchParams({ maxTokens: Math.min(maxContextCap.value, Math.round(n)) })
}

function submit() {
  const text = draft.value.trim()
  if (!text || props.streaming) return
  if (props.blockedReason) {
    toast.warning(props.blockedReason)
    return
  }
  if (!props.model?.available || !props.hasKey) return
  draft.value = ''
  emit('send', text)
}

function sendQuickPrompt(prompt: string) {
  if (props.streaming) return
  if (props.blockedReason || !props.model?.available || !props.hasKey) {
    draft.value = prompt
    toast.warning(props.blockedReason || t('playground.blockedNoKey'))
    return
  }
  emit('send', prompt)
}

function onComposerKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229) {
    e.preventDefault()
    submit()
  }
}

function formatMetrics(msg: ChatMessage): string {
  const parts: string[] = []
  if (msg.ttftMs !== null && msg.ttftMs !== undefined) {
    parts.push(t('playground.chat.metricsTtft', { s: (msg.ttftMs / 1000).toFixed(2) }))
  }
  if (msg.tokensPerSec !== null && msg.tokensPerSec !== undefined) {
    parts.push(t('playground.chat.metricsTps', { tps: msg.tokensPerSec.toFixed(1) }))
  }
  if (msg.promptTokens !== null && msg.promptTokens !== undefined && msg.completionTokens !== null && msg.completionTokens !== undefined) {
    parts.push(t('playground.chat.metricsTokens', { in: msg.promptTokens, out: msg.completionTokens }))
  } else if (msg.totalTokens !== null && msg.totalTokens !== undefined) {
    parts.push(t('playground.chat.metricsTotalTokens', { total: msg.totalTokens }))
  }
  return parts.join(' · ')
}

async function copyMessage(content: string) {
  if (await copyText(content)) {
    toast.success(t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}
</script>
