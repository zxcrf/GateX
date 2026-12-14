<template>
  <div class="min-h-0 flex-1 overflow-y-auto px-5 py-5">
    <div class="mx-auto flex w-full max-w-[1040px] flex-col gap-4">
      <div class="overflow-hidden rounded-lg border border-border bg-surface shadow-card">
        <!-- Header Bar -->
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-canvas px-4 py-2.5">
          <div class="flex items-center gap-2">
            <span class="text-body font-semibold text-fg">{{ t('playground.image.title') }}</span>
            <GxTag v-if="model" tone="neutral">{{ model.display_name || model.code }}</GxTag>
          </div>
          <code class="font-mono text-caption text-fg-muted">{{ t('playground.image.endpoint') }}</code>
        </div>

        <!-- Prompt & Options -->
        <div class="space-y-3 p-4">
          <GxTextArea
            id="pg-image-prompt"
            :model-value="prompt"
            :label="t('playground.image.promptLabel')"
            :placeholder="t('playground.image.promptPlaceholder')"
            :rows="3"
            data-test="pg-image-prompt"
            @update:model-value="(v) => emit('update:prompt', v)"
          />

          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="flex flex-wrap items-center gap-3">
              <div class="flex items-center gap-2">
                <label for="pg-image-size" class="gx-form-label !mb-0">{{ t('playground.image.sizeLabel') }}</label>
                <GxSelect
                  id="pg-image-size"
                  :model-value="size"
                  class="w-36"
                  :options="sizeOptions"
                  :searchable="false"
                  @update:model-value="(v) => emit('update:size', String(v || '1024x1024'))"
                />
              </div>
              <div class="flex items-center gap-2">
                <label for="pg-image-count" class="gx-form-label !mb-0">{{ t('playground.image.countLabel') }}</label>
                <GxSelect
                  id="pg-image-count"
                  :model-value="String(count)"
                  class="w-24"
                  :options="countOptions"
                  :searchable="false"
                  @update:model-value="(v) => emit('update:count', Number(v || 1))"
                />
              </div>
            </div>

            <div class="flex items-center gap-3">
              <span v-if="blockedReason" class="inline-flex items-center gap-1.5 text-caption text-warning-700" data-test="pg-action-blocked-hint">
                <GxIcon name="information" size="13px" />
                <span>{{ blockedReason }}</span>
              </span>
              <GxButton
                variant="primary"
                :loading="loading"
                :disabled="!canSubmit"
                data-test="pg-image-submit"
                @click="submit"
              >
                {{ loading ? t('playground.image.generating') : t('playground.image.generate') }}
              </GxButton>
            </div>
          </div>

          <GxAlert v-if="error" type="error" data-test="pg-image-error">
            {{ error }}
          </GxAlert>
        </div>
      </div>

      <!-- Output Grid -->
      <div v-if="loading" class="grid gap-4 sm:grid-cols-2" data-test="pg-image-loading">
        <GxSkeleton v-for="i in count" :key="i" height="240px" />
      </div>

      <div v-else-if="items.length > 0" class="grid gap-4 sm:grid-cols-2" data-test="pg-image-results">
        <div
          v-for="(item, idx) in items"
          :key="idx"
          class="overflow-hidden rounded-lg border border-border bg-surface"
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
              class="aspect-square w-full object-cover"
            />
          </button>
          <div class="flex items-center justify-between gap-2 border-t border-border px-3 py-2 text-caption tabular-nums text-fg-muted">
            <span>{{ t('playground.image.itemMeta', { index: idx + 1, s: (elapsedMs / 1000).toFixed(1), size }) }}</span>
            <div class="flex items-center gap-3">
              <button type="button" class="gx-link" @click="previewIndex = idx">
                {{ t('playground.image.previewBtn') }}
              </button>
              <a
                :href="imageSrcOf(item)"
                :download="`gatex-image-${idx + 1}.png`"
                target="_blank"
                rel="noopener noreferrer"
                class="gx-link"
              >
                {{ t('playground.image.downloadBtn') }}
              </a>
            </div>
          </div>
        </div>
      </div>

      <section v-else class="rounded-lg border border-border bg-surface">
        <GxEmptyState :title="t('playground.image.title')" :description="t('playground.image.emptyHint')" />
      </section>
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
          class="max-h-[70vh] w-auto rounded border border-border object-contain"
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
import { GxAlert, GxButton, GxEmptyState, GxModal, GxSelect, GxSkeleton, GxTag, GxTextArea } from '@/components/base'
import { GxIcon } from '@/components/icons'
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

const sizeOptions = [
  { value: '1024x1024', label: '1024×1024' },
  { value: '1792x1024', label: '1792×1024' },
  { value: '1024x1792', label: '1024×1792' },
  { value: '512x512', label: '512×512' }
]
const countOptions = [1, 2, 4].map((n) => ({ value: String(n), label: t('playground.image.countOption', { n }) }))

const loading = ref(false)
const error = ref('')
const items = ref<ImageResultItem[]>([])
const elapsedMs = ref(0)
const previewIndex = ref<number | null>(null)
let controller: AbortController | null = null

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
