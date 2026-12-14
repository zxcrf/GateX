<template>
  <div class="min-h-0 flex-1 overflow-y-auto px-5 py-5">
    <div class="mx-auto flex w-full max-w-[1040px] flex-col gap-4">
      <div class="overflow-hidden rounded-lg border border-border bg-surface shadow-card">
        <!-- Header Bar -->
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-canvas px-4 py-2.5">
          <div class="flex items-center gap-2">
            <span class="text-body font-semibold text-fg">{{ t('playground.rerank.title') }}</span>
            <GxTag v-if="model" tone="neutral">{{ model.display_name || model.code }}</GxTag>
          </div>
          <code class="font-mono text-caption text-fg-muted">{{ t('playground.rerank.endpoint') }}</code>
        </div>

        <!-- Split Grid: Left Query + Docs, Right Ranked Results -->
        <div class="grid gap-5 p-4 lg:grid-cols-2">
          <!-- Left Column -->
          <div class="flex flex-col gap-3">
            <GxTextArea
              id="pg-rerank-query"
              :model-value="query"
              :label="t('playground.rerank.queryLabel')"
              :placeholder="t('playground.rerank.queryPlaceholder')"
              :rows="2"
              data-test="pg-rerank-query"
              @update:model-value="(v) => emit('update:query', v)"
            />

            <div class="flex items-center justify-between">
              <span class="text-caption font-medium text-fg-muted">
                {{ t('playground.rerank.docsLabel', { n: documents.length }) }}
              </span>
              <GxButton size="sm" variant="text" :disabled="documents.length >= 20" data-test="pg-rerank-add" @click="addDoc">
                {{ t('playground.rerank.addDoc') }}
              </GxButton>
            </div>

            <div class="space-y-2">
              <div v-for="(doc, idx) in documents" :key="idx" class="flex items-start gap-2">
                <span class="mt-1.5 inline-grid h-5 w-5 shrink-0 place-items-center rounded bg-canvas text-caption font-semibold tabular-nums text-fg-muted">
                  {{ idx + 1 }}
                </span>
                <GxTextArea
                  :model-value="doc"
                  class="flex-1"
                  :placeholder="t('playground.rerank.docPlaceholder')"
                  :rows="2"
                  :data-test="`pg-rerank-doc-${idx}`"
                  @update:model-value="(v) => updateDoc(idx, v)"
                />
                <GxButton
                  v-if="documents.length > 1"
                  size="sm"
                  variant="text"
                  class="mt-1"
                  :aria-label="t('playground.rerank.removeDoc')"
                  @click="removeDoc(idx)"
                >
                  <GxIcon name="close" size="13px" />
                </GxButton>
              </div>
            </div>

            <GxAlert v-if="error" type="error" data-test="pg-rerank-error">
              {{ error }}
            </GxAlert>

            <div class="flex flex-wrap items-center justify-end gap-3 pt-1">
              <span v-if="blockedReason" class="inline-flex items-center gap-1.5 text-caption text-warning-700" data-test="pg-action-blocked-hint">
                <GxIcon name="information" size="13px" />
                <span>{{ blockedReason }}</span>
              </span>
              <GxButton variant="primary" :loading="loading" :disabled="!canSubmit" data-test="pg-rerank-submit" @click="submit">
                {{ loading ? t('playground.rerank.running') : t('playground.rerank.submit') }}
              </GxButton>
            </div>
          </div>

          <!-- Right Column -->
          <div class="flex flex-col gap-3" data-test="pg-rerank-results">
            <div class="flex items-center justify-between text-caption text-fg-muted">
              <span class="font-medium">{{ t('playground.rerank.resultsTitle') }}</span>
              <span v-if="result" class="tabular-nums">
                {{ t('playground.rerank.resultsMeta', { s: (result.elapsedMs / 1000).toFixed(2), n: result.results.length }) }}
              </span>
            </div>

            <div v-if="loading" class="space-y-2.5">
              <GxSkeleton v-for="i in 3" :key="i" height="72px" />
            </div>

            <div v-else-if="result && result.results.length > 0" class="space-y-2.5">
              <div
                v-for="(item, rank) in result.results"
                :key="`${item.index}-${rank}`"
                class="flex flex-col gap-2 rounded-lg border border-border bg-surface p-3"
                data-test="pg-rerank-card"
              >
                <div class="flex items-start justify-between gap-2">
                  <div class="flex min-w-0 items-start gap-2">
                    <GxTag :tone="rankTone(rank)" class="shrink-0 tabular-nums">#{{ rank + 1 }}</GxTag>
                    <p class="text-body leading-snug text-fg">{{ item.document }}</p>
                  </div>
                  <span :class="['shrink-0 font-semibold tabular-nums', scoreTextClass(rank)]">
                    {{ formatScore(item.score) }}
                  </span>
                </div>
                <div class="flex items-center gap-2.5">
                  <div class="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-2">
                    <div :class="['h-full rounded-full', barColorClass(rank)]" :style="{ width: `${barPercent(item.score)}%` }" />
                  </div>
                  <span class="shrink-0 text-caption tabular-nums text-tertiary">
                    {{ t('playground.rerank.originalDoc', { n: item.index + 1 }) }}
                  </span>
                </div>
              </div>
            </div>

            <div v-else class="flex flex-1 items-center justify-center rounded-lg border border-border bg-canvas">
              <GxEmptyState :title="t('playground.rerank.title')" :description="t('playground.rerank.emptyHint')" />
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
import { GxAlert, GxButton, GxEmptyState, GxSkeleton, GxTag, GxTextArea } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { rerankDocuments, type RerankResult } from './playgroundApi'

const props = defineProps<{
  model: CallableModel | null
  apiKey: string
  blockedReason?: string
  query: string
  documents: string[]
}>()

const emit = defineEmits<{
  (e: 'update:query', value: string): void
  (e: 'update:documents', value: string[]): void
}>()

const { t } = useI18n()

const loading = ref(false)
const error = ref('')
const result = ref<RerankResult | null>(null)
let controller: AbortController | null = null

const nonEmptyDocs = computed(() => props.documents.map((d) => d.trim()).filter(Boolean))
const canSubmit = computed(() => Boolean(props.model?.available && props.apiKey && !props.blockedReason && props.query.trim() && nonEmptyDocs.value.length > 0 && !loading.value))

function updateDoc(idx: number, val: string) {
  const next = [...props.documents]
  next[idx] = val
  emit('update:documents', next)
}

function addDoc() {
  if (props.documents.length >= 20) return
  emit('update:documents', [...props.documents, ''])
}

function removeDoc(idx: number) {
  if (props.documents.length <= 1) return
  emit(
    'update:documents',
    props.documents.filter((_, i) => i !== idx)
  )
}

function rankTone(rank: number): 'success' | 'brand' | 'neutral' {
  if (rank === 0) return 'success'
  if (rank === 1) return 'brand'
  return 'neutral'
}

function scoreTextClass(rank: number): string {
  if (rank === 0) return 'text-success-700'
  if (rank === 1) return 'text-brand-600'
  return 'text-fg-muted'
}

function barColorClass(rank: number): string {
  if (rank === 0) return 'bg-success-500'
  if (rank === 1) return 'bg-brand-500'
  return 'bg-ink-400'
}

function formatScore(score: number): string {
  if (!Number.isFinite(score)) return '0%'
  if (score >= 0 && score <= 1) return `${(score * 100).toFixed(1)}%`
  return score.toFixed(3)
}

function barPercent(score: number): number {
  if (!Number.isFinite(score)) return 0
  if (score >= 0 && score <= 1) return Math.max(2, Math.min(100, Math.round(score * 1000) / 10))
  return Math.max(5, Math.min(100, Math.round(score * 10)))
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
  if (!props.query.trim() || nonEmptyDocs.value.length === 0) {
    error.value = t('playground.rerank.validationRequired')
    return
  }
  controller?.abort()
  controller = new AbortController()
  loading.value = true
  error.value = ''
  try {
    result.value = await rerankDocuments({
      model: props.model.code,
      apiKey: props.apiKey,
      query: props.query.trim(),
      documents: nonEmptyDocs.value,
      signal: controller.signal
    })
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') return
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

onBeforeUnmount(() => controller?.abort())
</script>
