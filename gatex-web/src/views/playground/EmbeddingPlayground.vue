<template>
  <div class="min-h-0 flex-1 overflow-y-auto px-5 py-5">
    <div class="mx-auto flex w-full max-w-[1040px] flex-col gap-4">
      <div class="overflow-hidden rounded-lg border border-border bg-surface shadow-card">
        <!-- Header Bar -->
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-canvas px-4 py-2.5">
          <div class="flex items-center gap-2">
            <span class="text-body font-semibold text-fg">{{ t('playground.embedding.title') }}</span>
            <GxTag v-if="model" tone="neutral">{{ model.display_name || model.code }}</GxTag>
          </div>
          <code class="font-mono text-caption text-fg-muted">{{ t('playground.embedding.endpoint') }}</code>
        </div>

        <!-- Text Rows -->
        <div class="space-y-3 p-4">
          <div class="space-y-2">
            <div v-for="(txt, idx) in texts" :key="idx" class="flex items-center gap-2">
              <span class="inline-grid h-6 w-6 shrink-0 place-items-center rounded bg-canvas text-caption font-semibold tabular-nums text-fg-muted">
                {{ idx + 1 }}
              </span>
              <GxInput
                :model-value="txt"
                class="flex-1"
                :placeholder="t('playground.embedding.placeholder')"
                :data-test="`pg-embed-input-${idx}`"
                @update:model-value="(v) => updateRow(idx, String(v ?? ''))"
              />
              <GxButton
                v-if="texts.length > 1"
                size="sm"
                variant="text"
                :aria-label="t('playground.embedding.removeRow')"
                @click="removeRow(idx)"
              >
                <GxIcon name="close" size="13px" />
              </GxButton>
            </div>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-2">
            <GxButton size="sm" variant="default" :disabled="texts.length >= 10" data-test="pg-embed-add" @click="addRow">
              {{ t('playground.embedding.addRow') }}
            </GxButton>
            <div class="flex items-center gap-3">
              <span v-if="blockedReason" class="inline-flex items-center gap-1.5 text-caption text-warning-700" data-test="pg-action-blocked-hint">
                <GxIcon name="information" size="13px" />
                <span>{{ blockedReason }}</span>
              </span>
              <GxButton variant="primary" :loading="loading" :disabled="!canSubmit" data-test="pg-embed-submit" @click="submit">
                {{ loading ? t('playground.embedding.computing') : t('playground.embedding.submit') }}
              </GxButton>
            </div>
          </div>

          <GxAlert v-if="error" type="error" data-test="pg-embed-error">
            {{ error }}
          </GxAlert>
        </div>
      </div>

      <!-- Result Card -->
      <template v-if="result">
        <div class="space-y-3 rounded-lg border border-border bg-surface p-4" data-test="pg-embed-summary">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-body font-semibold text-fg">
              {{ t('playground.embedding.summaryTitle', { dims: result.dimensions }) }}
            </span>
            <span class="text-caption tabular-nums text-fg-muted">
              {{
                result.totalTokens !== null
                  ? t('playground.embedding.summaryMeta', { s: (result.elapsedMs / 1000).toFixed(2), tokens: result.totalTokens })
                  : t('playground.embedding.summaryMetaNoTokens', { s: (result.elapsedMs / 1000).toFixed(2) })
              }}
            </span>
          </div>

          <div class="space-y-1.5 rounded-lg bg-canvas p-3">
            <div v-for="(vec, idx) in result.vectors" :key="idx" class="truncate font-mono text-caption text-secondary">
              #{{ idx + 1 }}: [{{ vec.slice(0, 8).map((n) => n.toFixed(4)).join(', ') }}{{ vec.length > 8 ? ', …' : '' }}]
            </div>
          </div>

          <!-- Cosine Similarity Matrix -->
          <div v-if="matrix.length >= 2" class="space-y-2 pt-1" data-test="pg-embed-matrix">
            <div class="gx-table-frame overflow-x-auto bg-surface">
              <table class="gx-table gx-table-compact tabular-nums">
                <thead>
                  <tr>
                    <th>{{ t('playground.embedding.matrixTitle') }}</th>
                    <th v-for="(_, idx) in matrix" :key="idx" class="text-center">
                      {{ t('playground.embedding.rowPrefix', { n: idx + 1 }) }}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(row, rIdx) in matrix" :key="rIdx">
                    <th class="bg-canvas text-left font-medium text-fg-muted">
                      {{ t('playground.embedding.rowPrefix', { n: rIdx + 1 }) }}
                    </th>
                    <td v-for="(score, cIdx) in row" :key="cIdx" :class="['text-center', simCellClass(score)]">
                      {{ score.toFixed(2) }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </template>

      <section v-else class="rounded-lg border border-border bg-surface">
        <GxEmptyState :title="t('playground.embedding.title')" :description="t('playground.embedding.emptyHint')" />
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CallableModel } from '@/api/modelPlaza'
import { GxAlert, GxButton, GxEmptyState, GxInput, GxTag } from '@/components/base'
import { GxIcon } from '@/components/icons'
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

const loading = ref(false)
const error = ref('')
const result = ref<EmbeddingResult | null>(null)
let controller: AbortController | null = null

const nonEmptyTexts = computed(() => props.texts.map((s) => s.trim()).filter(Boolean))
const canSubmit = computed(() => Boolean(props.model?.available && props.apiKey && !props.blockedReason && nonEmptyTexts.value.length > 0 && !loading.value))
const matrix = computed(() => (result.value ? cosineSimilarityMatrix(result.value.vectors) : []))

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

function simCellClass(val: number): string {
  if (val >= 0.99) return 'bg-brand-500/20 font-semibold text-fg'
  if (val >= 0.75) return 'bg-brand-500/15 font-semibold text-brand-600'
  if (val >= 0.45) return 'bg-brand-500/10 text-fg'
  if (val >= 0.2) return 'bg-brand-500/5 text-secondary'
  return 'bg-surface text-fg-muted'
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

onBeforeUnmount(() => controller?.abort())
</script>
