<template>
  <div class="flex min-h-0 flex-1 overflow-hidden">
    <!-- Center Reading & Composer Column -->
    <section class="flex min-w-0 flex-1 flex-col bg-surface">
      <div ref="scrollRef" class="min-h-0 flex-1 overflow-y-auto px-5 py-6" data-test="pg-chat-stream">
        <div class="mx-auto flex w-full max-w-[740px] flex-col gap-5">
          <!-- Empty State -->
          <div v-if="messages.length === 0" class="flex flex-col items-center justify-center py-8 text-center" data-test="pg-chat-empty">
            <span class="inline-grid h-10 w-10 place-items-center rounded-lg bg-ink-900 text-base font-semibold text-white">
              {{ model ? vendorGlyph(model.vendor, model.display_name || model.code) : 'M' }}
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
                class="group flex items-start justify-between gap-2 rounded-lg border border-border bg-canvas px-3.5 py-2.5 text-left text-body text-secondary transition-all hover:border-brand-300 hover:bg-surface hover:text-fg hover:shadow-card"
                data-test="pg-starter-prompt"
                @click="sendQuickPrompt(prompt)"
              >
                <span class="min-w-0 flex-1 leading-relaxed">{{ prompt }}</span>
                <GxIcon name="arrowRight" size="13px" class="mt-1 shrink-0 text-fg-muted opacity-0 transition-opacity group-hover:opacity-100" />
              </button>
            </div>
          </div>

          <!-- Message Stream -->
          <template v-else>
            <template v-for="(msg, idx) in messages" :key="msg.id">
              <!-- User Message -->
              <div v-if="msg.role === 'user'" class="flex justify-end" data-test="pg-msg-user">
                <div class="max-w-[82%] whitespace-pre-wrap break-words rounded-lg bg-surface-2 px-3.5 py-2.5 text-body leading-relaxed text-fg">
                  {{ msg.content }}
                </div>
              </div>

              <!-- Assistant Message -->
              <article v-else class="flex flex-col gap-2.5" data-test="pg-msg-assistant">
                <div class="flex items-center gap-2">
                  <span class="inline-grid h-[22px] w-[22px] shrink-0 place-items-center rounded bg-ink-900 text-caption font-semibold text-white">
                    {{ model ? vendorGlyph(model.vendor, model.display_name || model.code) : 'A' }}
                  </span>
                  <span class="text-body font-semibold text-fg">{{ model?.display_name || model?.code || 'Assistant' }}</span>
                  <span class="text-caption tabular-nums text-tertiary">{{ msg.createdAt }}</span>
                </div>

                <!-- Collapsible Reasoning Block -->
                <div v-if="msg.reasoning || msg.thinking" class="pl-[30px]">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 rounded border border-border bg-canvas px-2.5 py-1 text-caption text-fg-muted hover:text-fg"
                    data-test="pg-thinking-toggle"
                    @click="toggleThinking(msg)"
                  >
                    <GxIcon :name="isThinkingOpen(msg) ? 'chevronDown' : 'chevronRight'" size="12px" />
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
                    class="mt-2 whitespace-pre-wrap rounded border border-border bg-canvas px-3 py-2 text-caption leading-relaxed text-fg-muted"
                    data-test="pg-thinking-body"
                  >
                    {{ msg.reasoning }}
                  </div>
                </div>

                <!-- Answer Content -->
                <div class="pl-[30px]">
                  <div v-if="streaming && idx === messages.length - 1 && !msg.content && !msg.reasoning && !msg.error" class="py-1">
                    <GxSpinner size="sm" />
                  </div>
                  <MarkdownLite v-if="msg.content" :source="msg.content" />
                  <GxAlert v-if="msg.error" type="error" class="mt-2" data-test="pg-msg-error">
                    {{ msg.error }}
                  </GxAlert>
                  <p v-else-if="msg.aborted && !msg.content" class="text-caption text-fg-muted">
                    {{ t('playground.chat.aborted') }}
                  </p>
                </div>

                <!-- Metrics & Per-Message Actions -->
                <div
                  v-if="!(streaming && idx === messages.length - 1)"
                  class="flex flex-wrap items-center justify-between gap-2 pl-[30px] text-caption tabular-nums text-tertiary"
                  data-test="pg-msg-meta"
                >
                  <span>{{ formatMetrics(msg) }}</span>
                  <div class="flex items-center gap-3">
                    <button
                      v-if="msg.content"
                      type="button"
                      class="inline-flex items-center gap-1 text-fg-muted hover:text-fg"
                      data-test="pg-msg-copy"
                      @click="copyMessage(msg.content)"
                    >
                      <GxIcon name="copy" size="12px" />
                      <span>{{ t('playground.chat.copyMsg') }}</span>
                    </button>
                    <button
                      v-if="idx === messages.length - 1"
                      type="button"
                      class="inline-flex items-center gap-1 text-fg-muted hover:text-fg"
                      data-test="pg-msg-regenerate"
                      @click="emit('regenerate')"
                    >
                      <GxIcon name="refresh" size="12px" />
                      <span>{{ t('playground.chat.regenerate') }}</span>
                    </button>
                  </div>
                </div>
              </article>
            </template>
          </template>
        </div>
      </div>

      <!-- Docked Composer -->
      <div class="shrink-0 px-5 pb-4 pt-2">
        <div class="mx-auto flex w-full max-w-[740px] flex-col gap-2 rounded-lg border border-border-strong bg-surface px-3.5 py-2.5 shadow-card transition-colors focus-within:border-brand-600">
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
              <GxIcon name="information" size="13px" />
              <span>{{ blockedReason }}</span>
            </span>
            <span v-else class="text-caption tabular-nums text-fg-muted">{{ composerMeta }} · {{ t('playground.chat.composerShortcut') }}</span>
            <GxButton v-if="streaming" variant="danger" size="sm" data-test="pg-chat-stop" @click="emit('stop')">
              <template #icon><GxIcon name="stop" size="12px" /></template>
              {{ t('playground.chat.stop') }}
            </GxButton>
            <GxButton v-else variant="primary" size="sm" :disabled="!canSubmit" data-test="pg-chat-send" @click="submit">
              <template #icon><GxIcon name="play" size="12px" /></template>
              {{ t('playground.chat.send') }}
            </GxButton>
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
          <GxIcon name="close" size="14px" />
        </button>
      </div>

      <div class="flex flex-col gap-1.5">
        <div class="flex items-center gap-1">
          <label for="pg-system-prompt" class="gx-form-label !mb-0">{{ t('playground.chat.systemPrompt') }}</label>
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
            <label for="pg-temp-range" class="gx-form-label !mb-0">{{ t('playground.chat.temperature') }}</label>
            <GxTooltip :content="t('playground.chat.temperatureHelp')" width-class="w-64" />
          </div>
          <span class="rounded border border-border bg-surface px-1.5 py-0.5 font-mono text-caption font-medium tabular-nums text-fg">{{ params.temperature.toFixed(1) }}</span>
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
          <label for="pg-max-tokens" class="gx-form-label !mb-0">{{ t('playground.chat.maxTokens') }}</label>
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
            <label for="pg-topp-range" class="gx-form-label !mb-0">{{ t('playground.chat.topP') }}</label>
            <GxTooltip :content="t('playground.chat.topPHelp')" width-class="w-64" />
          </div>
          <span class="rounded border border-border bg-surface px-1.5 py-0.5 font-mono text-caption font-medium tabular-nums text-fg">{{ params.topP.toFixed(2) }}</span>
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

      <div class="flex items-center justify-between border-t border-border pt-3">
        <div class="flex items-center">
          <span class="text-body text-secondary">{{ t('playground.chat.streamSwitch') }}</span>
          <GxTooltip :content="t('playground.chat.streamHelp')" width-class="w-60" />
        </div>
        <GxToggle :model-value="params.stream" @update:model-value="(v) => patchParams({ stream: v })" />
      </div>

      <div class="mt-auto pt-2">
        <GxButton variant="default" class="w-full justify-center" @click="emit('reset-params')">
          {{ t('playground.chat.resetParams') }}
        </GxButton>
      </div>
    </aside>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CallableModel } from '@/api/modelPlaza'
import { GxAlert, GxButton, GxInput, GxSpinner, GxTag, GxTextArea, GxToggle, GxTooltip, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { MarkdownLite, copyText } from '@/components/house'
import { platformName } from '../platform/providers/labels'
import { formatContextWindow, vendorGlyph } from '../models/callExamples'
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
