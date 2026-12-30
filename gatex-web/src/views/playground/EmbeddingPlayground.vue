<template>
  <div class="min-h-0 flex-1 overflow-y-auto px-5 py-5">
    <div class="flex w-full min-w-0 flex-col gap-4">
      <div class="overflow-hidden rounded-[12px] border border-border bg-surface shadow-card">
        <!-- Studio Header Bar -->
        <div class="flex h-11 flex-wrap items-center justify-between gap-2 border-b border-border bg-surface px-4">
          <div class="flex items-center gap-2.5">
            <span
              class="grid h-5 w-5 shrink-0 place-items-center rounded-[5px] bg-brand-50 text-brand-600 ring-1 ring-inset ring-brand-200"
              aria-hidden="true"
            >
              <svg class="h-3 w-3" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="m12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83Z" />
                <path d="m22 17.65-9.17 4.16a2 2 0 0 1-1.66 0L2 17.65" />
                <path d="m22 12.65-9.17 4.16a2 2 0 0 1-1.66 0L2 12.65" />
              </svg>
            </span>
            <span class="text-body font-semibold text-fg">{{ t('playground.embedding.title') }}</span>
            <span v-if="model" class="rounded-[5px] border border-border bg-canvas px-2 py-0.5 text-caption font-medium text-ink-700">
              {{ model.display_name || model.code }}
            </span>
          </div>

          <div class="flex items-center gap-3 text-caption tabular-nums text-fg-muted">
            <span v-if="result" class="font-medium text-ink-700" data-test="pg-embed-summary">
              {{ t('playground.embedding.summaryTitle', { dims: result.dimensions }) }} ·
              {{
                result.totalTokens !== null
                  ? t('playground.embedding.summaryMeta', { s: (result.elapsedMs / 1000).toFixed(2), tokens: result.totalTokens })
                  : t('playground.embedding.summaryMetaNoTokens', { s: (result.elapsedMs / 1000).toFixed(2) })
              }}
            </span>
            <code class="hidden font-mono text-fg-muted sm:inline">{{ t('playground.embedding.endpoint') }}</code>
          </div>
        </div>

        <!-- 2-Column Studio Body -->
        <div class="grid lg:grid-cols-[minmax(0,1fr)_minmax(0,1.08fr)] lg:divide-x lg:divide-border">
          <!-- Left Column: Multi-Text Editor & Trigger -->
          <div class="flex flex-col gap-3 p-4">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-body font-medium text-fg">{{ t('playground.embedding.inputsTitle') }}</span>
              <div class="flex items-center gap-2">
                <button
                  type="button"
                  :disabled="texts.length >= 10"
                  class="inline-flex h-7 items-center rounded-[6px] border border-border bg-surface px-2.5 text-caption font-medium text-ink-700 transition-colors hover:border-border-strong hover:bg-canvas hover:text-fg disabled:cursor-not-allowed disabled:opacity-50"
                  data-test="pg-embed-add"
                  @click="addRow"
                >
                  {{ t('playground.embedding.addRow') }}
                </button>
                <GxButton
                  size="sm"
                  variant="primary"
                  :loading="loading"
                  :disabled="!canSubmit"
                  data-test="pg-embed-submit"
                  @click="submit"
                >
                  {{ loading ? t('playground.embedding.computing') : t('playground.embedding.submitShort') }}
                </GxButton>
              </div>
            </div>

            <!-- Sleek Indexed Input Rows -->
            <div class="space-y-2">
              <div
                v-for="(txt, idx) in texts"
                :key="idx"
                class="group flex items-center gap-2.5 rounded-[8px] border border-border bg-canvas px-2.5 py-1.5 transition-colors focus-within:border-brand-500 focus-within:bg-surface"
              >
                <span class="shrink-0 rounded-[4px] bg-brand-50 px-1.5 py-0.5 text-caption font-semibold tabular-nums text-brand-600">
                  #{{ idx + 1 }}
                </span>
                <input
                  type="text"
                  :value="txt"
                  :placeholder="t('playground.embedding.placeholder')"
                  :data-test="`pg-embed-input-${idx}`"
                  class="min-w-0 flex-1 bg-transparent text-body text-fg placeholder:text-placeholder focus:outline-none"
                  @input="(e) => updateRow(idx, (e.target as HTMLInputElement).value)"
                />
                <button
                  v-if="texts.length > 1"
                  type="button"
                  :aria-label="t('playground.embedding.removeRow')"
                  class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[5px] text-fg-muted opacity-60 transition-[opacity,background-color,color] hover:bg-ink-100 hover:text-danger-600 group-hover:opacity-100"
                  @click="removeRow(idx)"
                >
                  <svg class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <line x1="18" y1="6" x2="6" y2="18" />
                    <line x1="6" y1="6" x2="18" y2="18" />
                  </svg>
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

            <GxAlert v-if="error" type="error" data-test="pg-embed-error">
              {{ error }}
            </GxAlert>
          </div>

          <!-- Right Column: Dark Vector Preview & Similarity Heatmap Tiles -->
          <div class="flex flex-col gap-3.5 bg-ink-50/70 p-4">
            <template v-if="result">
              <!-- Dark Terminal Vector Preview -->
              <div class="overflow-hidden rounded-[9px] border border-ink-800 bg-ink-950">
                <div class="flex flex-wrap items-center justify-between gap-2 border-b border-ink-800 bg-ink-900 px-3 py-1.5">
                  <div class="flex flex-wrap items-center gap-1">
                    <button
                      v-for="(_, vIdx) in result.vectors"
                      :key="vIdx"
                      type="button"
                      :class="[
                        'rounded-[5px] px-2 py-0.5 text-caption font-medium tabular-nums transition-colors',
                        activeVecIdx === vIdx ? 'bg-ink-800 text-white' : 'text-ink-300 hover:bg-ink-800 hover:text-white'
                      ]"
                      @click="activeVecIdx = vIdx"
                    >
                      #{{ vIdx + 1 }}
                    </button>
                  </div>
                  <button
                    type="button"
                    class="inline-flex items-center gap-1 rounded-[5px] bg-ink-800 px-2 py-0.5 text-caption text-ink-200 transition-colors hover:text-white"
                    @click="copyActiveVector"
                  >
                    <svg class="h-[11px] w-[11px]" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <rect x="9" y="9" width="13" height="13" rx="2" />
                      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                    </svg>
                    <span>{{ copiedVec ? t('models.copiedShort') : t('models.copyShort') }}</span>
                  </button>
                </div>
                <div class="truncate px-3 py-2 font-mono text-caption tabular-nums text-brand-200">
                  {{ t('playground.embedding.vectorPreviewLabel', { n: activeVecIdx + 1 }) }}: [{{
                    activeVector.slice(0, 8).map((n) => n.toFixed(4)).join(', ')
                  }}{{ activeVector.length > 8 ? ', ...' : '' }}]
                </div>
              </div>

              <!-- Rounded-Tile Cosine Similarity Matrix -->
              <div v-if="matrix.length >= 2" class="space-y-2.5 rounded-[10px] border border-border bg-surface p-3.5 shadow-card" data-test="pg-embed-matrix">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <span class="text-body font-semibold text-fg">{{ t('playground.embedding.matrixFullTitle') }}</span>
                  <div class="flex items-center gap-2.5 text-caption text-fg-muted">
                    <span class="inline-flex items-center gap-1">
                      <span class="h-2 w-2 rounded-[2px] bg-success-100 ring-1 ring-inset ring-success-200" />
                      {{ t('playground.embedding.legendHigh') }}
                    </span>
                    <span class="inline-flex items-center gap-1">
                      <span class="h-2 w-2 rounded-[2px] bg-brand-50 ring-1 ring-inset ring-brand-200" />
                      {{ t('playground.embedding.legendMid') }}
                    </span>
                    <span class="inline-flex items-center gap-1">
                      <span class="h-2 w-2 rounded-[2px] bg-surface ring-1 ring-inset ring-border" />
                      {{ t('playground.embedding.legendLow') }}
                    </span>
                  </div>
                </div>

                <div class="overflow-x-auto">
                  <div class="inline-grid min-w-full gap-1.5 tabular-nums" :style="{ gridTemplateColumns: `72px repeat(${matrix.length}, minmax(64px, 1fr))` }">
                    <!-- Header row -->
                    <div />
                    <div
                      v-for="(_, cIdx) in matrix"
                      :key="`h-${cIdx}`"
                      class="py-1 text-center text-caption font-medium text-fg-muted"
                    >
                      {{ t('playground.embedding.rowPrefix', { n: cIdx + 1 }) }}
                    </div>

                    <!-- Matrix rows -->
                    <template v-for="(row, rIdx) in matrix" :key="`r-${rIdx}`">
                      <div class="flex items-center text-caption font-medium text-fg-muted">
                        {{ t('playground.embedding.rowPrefix', { n: rIdx + 1 }) }}
                      </div>
                      <div
                        v-for="(score, cIdx) in row"
                        :key="`c-${rIdx}-${cIdx}`"
                        :class="['rounded-[7px] py-2 text-center text-caption transition-colors', simTileClass(score, rIdx === cIdx)]"
                      >
                        {{ score.toFixed(3) }}
                      </div>
                    </template>
                  </div>
                </div>
              </div>
            </template>

            <div
              v-else
              class="flex min-h-[260px] flex-1 items-center justify-center rounded-[10px] border border-dashed border-border bg-surface/80 p-6"
            >
              <GxEmptyState :title="t('playground.embedding.title')" :description="t('playground.embedding.emptyHint')" />
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CallableModel } from '@/api/modelPlaza'
import { GxAlert, GxButton, GxEmptyState, useToast } from '@/components/base'
import { copyText } from '@/components/house'
import { cosineSimilarityMatrix, createEmbeddings, type EmbeddingResult } from './playgroundApi'

const props = defineProps<{
  model: CallableModel | null
  apiKey: string
  blockedReason?: string
  texts: string[]
}>()

const emit = defineEmits<{
  (e: 'update:texts', value: string[]): void
}>()

const { t } = useI18n()
const toast = useToast()

const loading = ref(false)
const error = ref('')
const result = ref<EmbeddingResult | null>(null)
const activeVecIdx = ref(0)
const copiedVec = ref(false)
let vecTimer: ReturnType<typeof setTimeout> | undefined
let controller: AbortController | null = null

const nonEmptyTexts = computed(() => props.texts.map((s) => s.trim()).filter(Boolean))
const canSubmit = computed(() => Boolean(props.model?.available && props.apiKey && !props.blockedReason && nonEmptyTexts.value.length > 0 && !loading.value))
const matrix = computed(() => (result.value ? cosineSimilarityMatrix(result.value.vectors) : []))
const activeVector = computed(() => result.value?.vectors[activeVecIdx.value] ?? result.value?.vectors[0] ?? [])

function updateRow(idx: number, val: string) {
  const next = [...props.texts]
  next[idx] = val
  emit('update:texts', next)
}

function addRow() {
  if (props.texts.length >= 10) return
  emit('update:texts', [...props.texts, ''])
}

function removeRow(idx: number) {
  if (props.texts.length <= 1) return
  emit(
    'update:texts',
    props.texts.filter((_, i) => i !== idx)
  )
}

function simTileClass(val: number, isDiag: boolean): string {
  if (isDiag) return 'bg-ink-100 font-semibold text-fg-muted'
  if (val >= 0.75) return 'bg-success-50 font-semibold text-success-600 ring-1 ring-inset ring-success-100'
  if (val >= 0.45) return 'bg-brand-50 font-semibold text-brand-600 ring-1 ring-inset ring-brand-100'
  return 'bg-surface font-medium text-fg-muted ring-1 ring-inset ring-border'
}

async function copyActiveVector() {
  if (activeVector.value.length === 0) return
  if (await copyText(JSON.stringify(activeVector.value))) {
    copiedVec.value = true
    clearTimeout(vecTimer)
    vecTimer = setTimeout(() => {
      copiedVec.value = false
    }, 1500)
    toast.success(t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}

async function submit() {
  if (!props.model) {
    error.value = t('playground.error.noModel')
    return
  }
  if (!props.apiKey) {
    error.value = t('playground.error.noKey')
    return
  }
  if (nonEmptyTexts.value.length === 0) {
    error.value = t('playground.embedding.inputRequired')
    return
  }
  controller?.abort()
  controller = new AbortController()
  loading.value = true
  error.value = ''
  activeVecIdx.value = 0
  try {
    result.value = await createEmbeddings({
      model: props.model.code,
      apiKey: props.apiKey,
      input: nonEmptyTexts.value,
      signal: controller.signal
    })
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') return
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

onBeforeUnmount(() => {
  controller?.abort()
  clearTimeout(vecTimer)
})
</script>
