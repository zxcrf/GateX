<template>
  <div class="min-h-0 flex-1 overflow-y-auto bg-canvas px-5 py-5">
    <div class="mx-auto flex w-full max-w-[1160px] flex-col gap-4">
      <div class="overflow-hidden rounded-[12px] border border-border bg-surface shadow-card">
        <!-- Studio Header Bar -->
        <div class="flex h-11 flex-wrap items-center justify-between gap-2 border-b border-border bg-surface px-4">
          <div class="flex items-center gap-2.5">
            <span
              :class="['grid h-5 w-5 shrink-0 place-items-center rounded-[5px] text-caption font-bold', modelBadgeClass]"
            >
              {{ modelGlyph }}
            </span>
            <span class="text-body font-semibold text-fg">{{ t('playground.image.title') }}</span>
            <span v-if="model" class="rounded-[5px] border border-border bg-canvas px-2 py-0.5 text-caption font-medium text-ink-700">
              {{ model.display_name || model.code }}
            </span>
          </div>

          <div class="flex items-center gap-2.5 text-caption tabular-nums text-fg-muted">
            <code class="hidden font-mono sm:inline">{{ t('playground.image.endpoint') }}</code>
            <span v-if="elapsedMs > 0 && items.length > 0" class="text-ink-700">
              · {{ (elapsedMs / 1000).toFixed(1) }}s
            </span>
          </div>
        </div>

        <!-- 2-Column Studio Body: Left Controls, Right Gallery -->
        <div class="grid lg:grid-cols-[360px_minmax(0,1fr)] lg:divide-x lg:divide-border">
          <!-- Left Form Column -->
          <div class="flex flex-col gap-4 p-4">
            <div class="space-y-1.5">
              <label for="pg-image-prompt" class="gx-form-label !mb-0">{{ t('playground.image.promptLabel') }}</label>
              <div class="rounded-[8px] border border-border bg-canvas px-3 py-2 transition-colors focus-within:border-brand-500 focus-within:bg-surface">
                <textarea
                  id="pg-image-prompt"
                  :value="prompt"
                  rows="4"
                  :placeholder="t('playground.image.promptPlaceholder')"
                  data-test="pg-image-prompt"
                  class="w-full resize-none bg-transparent text-body leading-relaxed text-fg placeholder:text-placeholder focus:outline-none"
                  @input="(e) => emit('update:prompt', (e.target as HTMLTextAreaElement).value)"
                />
              </div>
            </div>

            <!-- Clickable Size Chips -->
            <div class="space-y-1.5">
              <span class="block text-caption font-medium text-secondary">{{ t('playground.image.sizeLabel') }}</span>
              <div class="flex flex-wrap gap-1.5">
                <button
                  v-for="opt in sizeOptions"
                  :key="opt.value"
                  type="button"
                  :aria-pressed="size === opt.value"
                  :class="[
                    'rounded-[7px] border px-2.5 py-1 text-caption tabular-nums transition-colors',
                    size === opt.value
                      ? 'border-brand-200 bg-brand-50 font-semibold text-brand-600'
                      : 'border-border bg-surface font-medium text-secondary hover:border-border-strong hover:text-fg'
                  ]"
                  @click="emit('update:size', opt.value)"
                >
                  {{ opt.label }}
                </button>
              </div>
            </div>

            <!-- Clickable Count Chips -->
            <div class="space-y-1.5">
              <span class="block text-caption font-medium text-secondary">{{ t('playground.image.countLabel') }}</span>
              <div class="flex flex-wrap gap-1.5">
                <button
                  v-for="n in COUNT_VALUES"
                  :key="n"
                  type="button"
                  :aria-pressed="count === n"
                  :class="[
                    'rounded-[7px] border px-3 py-1 text-caption tabular-nums transition-colors',
                    count === n
                      ? 'border-brand-200 bg-brand-50 font-semibold text-brand-600'
                      : 'border-border bg-surface font-medium text-secondary hover:border-border-strong hover:text-fg'
                  ]"
                  @click="emit('update:count', n)"
                >
                  {{ t('playground.image.countOption', { n }) }}
                </button>
              </div>
            </div>

            <div v-if="blockedReason" class="flex items-center gap-1.5 text-caption text-warning-700" data-test="pg-action-blocked-hint">
              <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="10" />
                <line x1="12" y1="16" x2="12" y2="12" />
                <line x1="12" y1="8" x2="12.01" y2="8" />
              </svg>
              <span>{{ blockedReason }}</span>
            </div>

            <GxAlert v-if="error" type="error" data-test="pg-image-error">
              {{ error }}
            </GxAlert>

            <div class="mt-auto pt-1">
              <GxButton
                variant="primary"
                :loading="loading"
                :disabled="!canSubmit"
                class="w-full justify-center !rounded-[8px]"
                data-test="pg-image-submit"
                @click="submit"
              >
                <template #icon>
                  <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <rect x="3" y="3" width="18" height="18" rx="2" />
                    <circle cx="9" cy="9" r="2" />
                    <path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21" />
                  </svg>
                </template>
                {{ loading ? t('playground.image.generating') : t('playground.image.generateNow') }}
              </GxButton>
            </div>
          </div>

          <!-- Right Gallery Column -->
          <div class="flex min-h-[360px] flex-col bg-ink-50/70 p-4">
            <div v-if="loading" class="grid flex-1 gap-4 sm:grid-cols-2" data-test="pg-image-loading">
              <GxSkeleton v-for="i in count" :key="i" height="280px" />
            </div>

            <div
              v-else-if="items.length > 0"
              :class="['grid gap-4', items.length === 1 ? 'grid-cols-1 max-w-[520px]' : 'sm:grid-cols-2']"
              data-test="pg-image-results"
            >
              <div
                v-for="(item, idx) in items"
                :key="idx"
                class="group relative overflow-hidden rounded-[10px] border border-border bg-surface shadow-card"
                data-test="pg-image-card"
              >
                <button
                  type="button"
                  class="block w-full bg-canvas"
                  :aria-label="t('playground.image.previewBtn')"
                  @click="previewIndex = idx"
                >
                  <img
                    :src="imageSrcOf(item)"
                    :alt="item.revised_prompt || prompt"
                    class="aspect-square w-full object-cover transition-transform duration-200 group-hover:scale-[1.01]"
                  />
                </button>

                <!-- Floating Top-Right Overlay Actions -->
                <div class="absolute right-2.5 top-2.5 flex items-center gap-1.5">
                  <button
                    type="button"
                    class="rounded-[6px] border border-white/20 bg-ink-950/70 px-2.5 py-1 text-caption font-medium text-white backdrop-blur-sm transition-colors hover:bg-ink-950/85"
                    @click="previewIndex = idx"
                  >
                    {{ t('playground.image.previewBtn') }}
                  </button>
                  <a
                    :href="imageSrcOf(item)"
                    :download="`gatex-image-${idx + 1}.png`"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="rounded-[6px] border border-white/20 bg-ink-950/70 px-2.5 py-1 text-caption font-medium text-white backdrop-blur-sm transition-colors hover:bg-ink-950/85"
                  >
                    {{ t('playground.image.downloadPng') }}
                  </a>
                </div>

                <!-- Floating Bottom-Left Index & Spec Caption -->
                <span class="absolute bottom-2.5 left-2.5 rounded-[5px] bg-ink-950/65 px-2 py-0.5 text-caption tabular-nums text-ink-100 backdrop-blur-sm">
                  {{ t('playground.image.itemMeta', { index: idx + 1, s: (elapsedMs / 1000).toFixed(1), size }) }}
                </span>
              </div>
            </div>

            <div
              v-else
              class="flex flex-1 items-center justify-center rounded-[10px] border border-dashed border-border bg-surface/80 p-6"
            >
              <GxEmptyState :title="t('playground.image.title')" :description="t('playground.image.emptyHint')" />
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Lightbox Modal -->
    <GxModal
      :show="previewIndex !== null && !!activePreviewItem"
      :title="previewIndex !== null ? t('playground.image.previewTitle', { index: previewIndex + 1 }) : ''"
      size="xl"
      @close="previewIndex = null"
    >
      <div v-if="activePreviewItem" class="flex flex-col items-center gap-3">
        <img
          :src="imageSrcOf(activePreviewItem)"
          :alt="activePreviewItem.revised_prompt || prompt"
          class="max-h-[70vh] w-auto rounded-[8px] border border-border object-contain"
        />
        <p v-if="activePreviewItem.revised_prompt" class="text-caption text-fg-muted">
          {{ activePreviewItem.revised_prompt }}
        </p>
      </div>
    </GxModal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CallableModel } from '@/api/modelPlaza'
import { GxAlert, GxButton, GxEmptyState, GxModal, GxSkeleton } from '@/components/base'
import { vendorBadgeClass, vendorGlyph } from '../models/callExamples'
import { generateImages, imageSrcOf, type ImageResultItem } from './playgroundApi'

const props = defineProps<{
  model: CallableModel | null
  apiKey: string
  blockedReason?: string
  prompt: string
  size: string
  count: number
}>()

const emit = defineEmits<{
  (e: 'update:prompt', value: string): void
  (e: 'update:size', value: string): void
  (e: 'update:count', value: number): void
}>()

const { t } = useI18n()

const COUNT_VALUES = [1, 2, 4] as const
const sizeOptions = [
  { value: '1024x1024', label: '1024×1024' },
  { value: '1792x1024', label: '1792×1024' },
  { value: '1024x1792', label: '1024×1792' },
  { value: '512x512', label: '512×512' }
]

const loading = ref(false)
const error = ref('')
const items = ref<ImageResultItem[]>([])
const elapsedMs = ref(0)
const previewIndex = ref<number | null>(null)
let controller: AbortController | null = null

const modelGlyph = computed(() => (props.model ? vendorGlyph(props.model.vendor, props.model.display_name || props.model.code) : 'I'))
const modelBadgeClass = computed(() => (props.model ? vendorBadgeClass(props.model.vendor, props.model.display_name || props.model.code) : 'bg-ink-100 text-fg'))

const activePreviewItem = computed(() => (previewIndex.value !== null ? items.value[previewIndex.value] ?? null : null))
const canSubmit = computed(() => Boolean(props.model?.available && props.apiKey && !props.blockedReason && props.prompt.trim() && !loading.value))

async function submit() {
  if (!props.model) {
    error.value = t('playground.error.noModel')
    return
  }
  if (!props.apiKey) {
    error.value = t('playground.error.noKey')
    return
  }
  if (!props.prompt.trim()) {
    error.value = t('playground.image.promptRequired')
    return
  }
  controller?.abort()
  controller = new AbortController()
  loading.value = true
  error.value = ''
  try {
    const res = await generateImages({
      model: props.model.code,
      apiKey: props.apiKey,
      prompt: props.prompt.trim(),
      size: props.size,
      n: props.count,
      signal: controller.signal
    })
    items.value = res.items
    elapsedMs.value = res.elapsedMs
    if (res.items.length === 0) error.value = t('playground.error.emptyResponse')
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') return
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

onBeforeUnmount(() => controller?.abort())
</script>
