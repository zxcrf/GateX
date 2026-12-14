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
            <span class="text-body font-semibold text-fg">{{ t('playground.rerank.title') }}</span>
            <span v-if="model" class="rounded-[5px] border border-border bg-canvas px-2 py-0.5 text-caption font-medium text-ink-700">
              {{ model.display_name || model.code }}
            </span>
          </div>

          <div class="flex items-center gap-2.5 text-caption tabular-nums text-fg-muted">
            <span v-if="result" class="font-medium text-ink-700">
              {{ t('playground.rerank.resultsMeta', { s: (result.elapsedMs / 1000).toFixed(2), n: result.results.length }) }}
            </span>
            <code class="hidden font-mono sm:inline">{{ t('playground.rerank.endpoint') }}</code>
          </div>
        </div>

        <!-- 2-Column Split Grid -->
        <div class="grid lg:grid-cols-2 lg:divide-x lg:divide-border">
          <!-- Left Column: Integrated Query Bar + Candidate Docs -->
          <div class="flex flex-col gap-3.5 p-4">
            <div class="space-y-1.5">
              <label for="pg-rerank-query" class="gx-form-label !mb-0">{{ t('playground.rerank.queryLabel') }}</label>
              <div class="flex items-end gap-2.5 rounded-[8px] border border-border bg-canvas p-2.5 transition-colors focus-within:border-brand-500 focus-within:bg-surface">
                <textarea
                  id="pg-rerank-query"
                  :value="query"
                  rows="2"
                  :placeholder="t('playground.rerank.queryPlaceholder')"
                  data-test="pg-rerank-query"
                  class="min-w-0 flex-1 resize-none bg-transparent text-body leading-relaxed text-fg placeholder:text-placeholder focus:outline-none"
                  @input="(e) => emit('update:query', (e.target as HTMLTextAreaElement).value)"
                />
                <GxButton
                  size="sm"
                  variant="primary"
                  :loading="loading"
                  :disabled="!canSubmit"
                  class="shrink-0 !rounded-[7px]"
                  data-test="pg-rerank-submit"
                  @click="submit"
                >
                  {{ loading ? t('playground.rerank.running') : t('playground.rerank.submit') }}
                </GxButton>
              </div>
            </div>

            <div class="flex items-center justify-between gap-2">
              <span class="text-caption font-medium text-secondary">
                {{ t('playground.rerank.docsLabel', { n: documents.length }) }}
              </span>
              <button
                type="button"
                :disabled="documents.length >= 20"
                class="inline-flex h-7 items-center rounded-[6px] border border-border bg-surface px-2.5 text-caption font-medium text-ink-700 transition-colors hover:border-border-strong hover:bg-canvas hover:text-fg disabled:cursor-not-allowed disabled:opacity-50"
                data-test="pg-rerank-add"
                @click="addDoc"
              >
                {{ t('playground.rerank.addDoc') }}
              </button>
            </div>

            <div class="space-y-2">
              <div
                v-for="(doc, idx) in documents"
                :key="idx"
                class="group flex items-start gap-2.5 rounded-[8px] border border-border bg-canvas px-2.5 py-2 transition-colors focus-within:border-brand-500 focus-within:bg-surface"
              >
                <span class="mt-0.5 shrink-0 rounded-[4px] bg-brand-50 px-1.5 py-0.5 text-caption font-semibold tabular-nums text-brand-600">
                  #{{ idx + 1 }}
                </span>
                <textarea
                  :value="doc"
                  rows="2"
                  :placeholder="t('playground.rerank.docPlaceholder')"
                  :data-test="`pg-rerank-doc-${idx}`"
                  class="min-w-0 flex-1 resize-none bg-transparent text-body leading-snug text-fg placeholder:text-placeholder focus:outline-none"
                  @input="(e) => updateDoc(idx, (e.target as HTMLTextAreaElement).value)"
                />
                <button
                  v-if="documents.length > 1"
                  type="button"
                  :aria-label="t('playground.rerank.removeDoc')"
                  class="mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[5px] text-fg-muted opacity-60 transition-all hover:bg-ink-100 hover:text-danger-600 group-hover:opacity-100"
                  @click="removeDoc(idx)"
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

            <GxAlert v-if="error" type="error" data-test="pg-rerank-error">
              {{ error }}
            </GxAlert>
          </div>

          <!-- Right Column: Ranked Relevance Cards -->
          <div class="flex flex-col gap-3 bg-ink-50/70 p-4" data-test="pg-rerank-results">
            <div class="flex items-center justify-between text-caption text-fg-muted">
              <span class="font-medium text-secondary">{{ t('playground.rerank.resultsTitle') }}</span>
              <span class="tabular-nums">{{ t('playground.rerank.docsLabel', { n: documents.length }) }}</span>
            </div>

            <div v-if="loading" class="space-y-2.5">
              <GxSkeleton v-for="i in 3" :key="i" height="76px" />
            </div>

            <div v-else-if="result && result.results.length > 0" class="space-y-2.5">
              <div
                v-for="(item, rank) in result.results"
                :key="`${item.index}-${rank}`"
                class="flex flex-col gap-2 rounded-[9px] border border-border bg-surface p-3.5 shadow-card"
                data-test="pg-rerank-card"
              >
                <div class="flex items-start justify-between gap-2.5">
                  <div class="flex min-w-0 items-start gap-2">
                    <span :class="['grid h-6 w-6 shrink-0 place-items-center rounded-[6px] text-caption font-bold tabular-nums', rankBadgeClass(rank)]">
                      #{{ rank + 1 }}
                    </span>
                    <p class="text-body font-medium leading-snug text-fg">{{ item.document }}</p>
                  </div>
                  <span :class="['shrink-0 text-emphasis font-semibold tabular-nums', scoreTextClass(rank)]">
                    {{ formatScore(item.score) }}
                  </span>
                </div>
                <div class="flex items-center gap-2.5">
                  <div class="h-[5px] flex-1 overflow-hidden rounded-full bg-ink-100">
                    <div :class="['h-full rounded-full transition-all', barColorClass(rank)]" :style="{ width: `${barPercent(item.score)}%` }" />
                  </div>
                  <span class="shrink-0 text-caption tabular-nums text-fg-muted">
                    {{ t('playground.rerank.originalDoc', { n: item.index + 1 }) }}
                  </span>
                </div>
              </div>
            </div>

            <div
              v-else
              class="flex min-h-[260px] flex-1 items-center justify-center rounded-[10px] border border-dashed border-border bg-surface/80 p-6"
            >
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
import { GxAlert, GxButton, GxEmptyState, GxSkeleton } from '@/components/base'
import { vendorBadgeClass, vendorGlyph } from '../models/callExamples'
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

const modelGlyph = computed(() => (props.model ? vendorGlyph(props.model.vendor, props.model.display_name || props.model.code) : 'R'))
const modelBadgeClass = computed(() => (props.model ? vendorBadgeClass(props.model.vendor, props.model.display_name || props.model.code) : 'bg-success-50 text-success-700'))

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

function rankBadgeClass(rank: number): string {
  if (rank === 0) return 'bg-success-50 text-success-600'
  if (rank === 1) return 'bg-brand-50 text-brand-600'
  return 'bg-ink-100 text-fg-muted'
}

function scoreTextClass(rank: number): string {
  if (rank === 0) return 'text-success-600'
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
