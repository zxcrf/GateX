<template>
  <div class="h-full w-full overflow-auto" data-test="panorama-matrix">
    <div v-if="models.length === 0" class="p-10 text-center">
      <p class="m-0 text-body text-fg-muted">{{ t('qos.panorama.matrix.empty') }}</p>
      <GxButton v-if="hasActiveFilter" variant="primary" size="sm" class="mt-3" @click="emit('resetFilter')">
        {{ t('qos.panorama.scale.resetFilter') }}
      </GxButton>
    </div>

    <table v-else class="gx-table min-w-[920px]" data-test="panorama-matrix-table">
      <thead class="sticky top-0 z-10 bg-canvas shadow-[0_1px_0_0_var(--border)]">
          <tr>
            <th class="min-w-[220px] text-left">{{ t('qos.panorama.matrix.modelCol') }}</th>
            <th v-for="q in queues" :key="q.queue.id" class="min-w-[148px] text-left">
              <button
                type="button"
                class="flex flex-col items-start gap-0.5 text-left"
                :title="t('qos.panorama.matrix.thTitle', { name: q.queue.name })"
                :data-test="`matrix-col-queue-${q.queue.id}`"
                @click="emit('inspect', { type: 'queue', id: q.queue.id })"
              >
                <span class="inline-flex items-center gap-1.5 text-body font-semibold text-fg hover:text-brand-600">
                  <span :class="['pano-prio', q.queue.priority >= 3 && 'is-low']">
                    {{ t('qos.panorama.card.priority', { n: q.queue.priority }) }}
                  </span>
                  <span>{{ q.queue.name }}</span>
                </span>
                <span class="text-caption font-normal tabular-nums text-fg-muted">
                  {{ t('qos.panorama.matrix.thMeta', { min: q.queue.min_pct, max: q.queue.max_pct }) }}
                  <template v-if="q.queue.hard_reserve"> · {{ t('qos.panorama.matrix.thHard') }}</template>
                </span>
                <GxTag v-if="hasSoftenedHardReserve(q.queue.id)" tone="neutral" data-test="matrix-hard-softened">
                  {{ t('qos.hardReserveSoftenedTag') }}
                </GxTag>
              </button>
            </th>
            <th class="min-w-[200px] text-left">{{ t('qos.panorama.matrix.supplyCol') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="m in models" :key="m.model_id" :data-test="`matrix-row-${m.model_id}`">
            <td>
              <button
                type="button"
                class="gx-link font-mono text-body font-semibold text-fg"
                :data-test="`matrix-model-btn-${m.model_id}`"
                @click="emit('inspect', { type: 'model', id: m.model_id })"
              >
                {{ m.model_code }}
              </button>
              <div class="mt-1 flex flex-wrap items-center gap-2">
                <span
                  :class="['text-caption font-semibold tabular-nums', m.effective_mode === 'off' ? 'text-fg-muted' : 'text-fg']"
                  :title="m.effective_mode === 'off' ? t('qos.panorama.card.offInflightHint') : undefined"
                >
                  {{
                    m.effective_mode === 'off'
                      ? m.passthrough
                        ? '—'
                        : `— / ${m.effective_cm}`
                      : m.passthrough
                        ? t('qos.panorama.card.inflightInline', { n: m.inflight_total })
                        : `${m.inflight_total} / ${m.effective_cm}`
                  }}
                </span>
                <div v-if="!m.passthrough" class="pano-progress-track w-16">
                  <div :class="['pano-progress-fill', modelBarTone(m)]" :style="{ width: `${modelBarPct(m)}%` }" />
                </div>
                <GxTag v-else tone="neutral">{{ t('qos.panorama.matrix.unlimitedShort') }}</GxTag>
                <span v-if="m.waiting_total > 0" class="pano-wait-pill tabular-nums">
                  {{ t('qos.panorama.card.waitingPill', { n: m.waiting_total }) }}
                </span>
              </div>
            </td>

            <td v-for="q in queues" :key="q.queue.id">
              <button
                v-if="m.effective_mode === 'off'"
                type="button"
                class="pano-matrix-cell is-off"
                :data-test="`matrix-cell-${m.model_id}-${q.queue.id}`"
                @click="emit('inspect', { type: 'model', id: m.model_id })"
              >
                <span class="block text-caption font-medium">{{ t('qos.panorama.matrix.offTitle') }}</span>
                <span class="mt-0.5 block text-caption text-fg-muted">{{ t('qos.panorama.matrix.offSub') }}</span>
              </button>
              <button
                v-else
                type="button"
                :class="['pano-matrix-cell', cellHeatClass(m, q.queue.id)]"
                :data-test="`matrix-cell-${m.model_id}-${q.queue.id}`"
                @click="emit('inspect', { type: 'model', id: m.model_id })"
              >
                <div class="flex items-center justify-between gap-1.5 text-caption font-semibold text-fg">
                  <span class="tabular-nums">{{ cellValueText(m, q.queue.id) }}</span>
                  <span v-if="queueStats(m, q.queue.id).waiting > 0" class="pano-wait-pill tabular-nums">
                    {{ t('qos.panorama.card.waitingShort', { n: queueStats(m, q.queue.id).waiting }) }}
                  </span>
                </div>
                <div class="mt-1 flex items-center justify-between gap-1.5 text-caption tabular-nums text-fg-muted">
                  <span>
                    {{
                      m.passthrough
                        ? t('qos.panorama.matrix.cellUnlimitedSub')
                        : t('qos.panorama.matrix.cellMinSlots', { min: queueStats(m, q.queue.id).min_slots })
                    }}
                  </span>
                  <span>
                    {{
                      queueStats(m, q.queue.id).overflow_total > 0
                        ? t('qos.panorama.matrix.cellOverflow', { n: queueStats(m, q.queue.id).overflow_total })
                        : `${queueStats(m, q.queue.id).min_pct}%`
                    }}
                  </span>
                </div>
              </button>
            </td>

            <td class="text-caption text-secondary">
              <div class="max-w-[240px] truncate" :title="primarySummary(m)">
                {{ t('qos.panorama.matrix.primarySummary', { list: primarySummary(m) || '—' }) }}
              </div>
              <div class="mt-0.5 text-fg-muted tabular-nums">
                {{ t('qos.panorama.matrix.fallbackSummary', { fb: m.fallbackSources.length, cross: m.crossModelFallbacks.length }) }}
              </div>
            </td>
          </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { GxButton, GxTag } from '@/components/base'
import type { PanoramaFocusTarget, PanoramaModel, PanoramaProvider, PanoramaQueueSummary } from './panoramaModel'

const props = defineProps<{
  queues: PanoramaQueueSummary[]
  models: PanoramaModel[]
  providers: PanoramaProvider[]
  hasActiveFilter: boolean
}>()

const emit = defineEmits<{
  (e: 'inspect', target: PanoramaFocusTarget): void
  (e: 'resetFilter'): void
}>()

const { t } = useI18n()

function hasSoftenedHardReserve(queueId: number): boolean {
  return props.models.some(
    (m) => m.effective_mode !== 'off' && m.queues.some((q) => q.queue_id === queueId && q.hard_reserve_configured && !q.hard_reserve)
  )
}

function queueStats(m: PanoramaModel, queueId: number) {
  return (
    m.queues.find((q) => q.queue_id === queueId) ?? {
      inflight: 0,
      waiting: 0,
      min_slots: 0,
      max_slots: 0,
      min_pct: 0,
      overflow_total: 0
    }
  )
}

function cellHeatClass(m: PanoramaModel, queueId: number): string {
  const qm = queueStats(m, queueId)
  if (qm.waiting > 0 || (!m.passthrough && qm.max_slots > 0 && qm.inflight >= qm.max_slots)) return 'is-danger'
  if (!m.passthrough && qm.max_slots > 0 && qm.inflight / qm.max_slots >= 0.8) return 'is-warn'
  if (qm.inflight > 0) return 'is-active'
  return ''
}

function cellValueText(m: PanoramaModel, queueId: number): string {
  const qm = queueStats(m, queueId)
  if (m.passthrough) return t('qos.panorama.matrix.cellUnlimited', { inflight: qm.inflight })
  return t('qos.panorama.matrix.cellSlots', { inflight: qm.inflight, max: qm.max_slots })
}

function primarySummary(m: PanoramaModel): string {
  return m.primarySources
    .map((s) => {
      const p = props.providers.find((x) => x.account_id === s.account_id)
      const cap = p ? (p.cap > 0 ? `${p.cur}/${p.cap}` : t('qos.panorama.matrix.unlimitedShort')) : String(s.concurrency || t('qos.panorama.matrix.unlimitedShort'))
      return `${s.account_name}(${cap})`
    })
    .join('、')
}

function modelBarPct(m: PanoramaModel): number {
  if (m.effective_mode === 'off' || m.effective_cm <= 0) return 0
  return Math.max(0, Math.min(100, Math.round((m.inflight_total * 100) / m.effective_cm)))
}

function modelBarTone(m: PanoramaModel): string {
  if (m.effective_mode === 'off' || m.effective_cm <= 0) return 'is-idle'
  const r = m.inflight_total / m.effective_cm
  if (r >= 1) return 'is-danger'
  if (r >= 0.8) return 'is-warning'
  return m.inflight_total > 0 ? 'is-brand' : 'is-idle'
}
</script>

<style scoped>
.pano-prio {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-strong);
  background: var(--color-primary-bg);
  color: var(--color-link);
  border: 1px solid var(--color-primary-border);
}

.pano-prio.is-low {
  background: var(--surface-2);
  color: var(--color-text-secondary);
  border-color: var(--border);
}

.pano-wait-pill {
  display: inline-flex;
  align-items: center;
  height: 18px;
  padding: 0 6px;
  border-radius: 9999px;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-strong);
  background: var(--color-warning-bg);
  color: var(--color-warning-text);
  border: 1px solid var(--color-warning-border);
}

.pano-progress-track {
  height: 5px;
  border-radius: 9999px;
  background: var(--surface-2);
  overflow: hidden;
}

.pano-progress-fill {
  height: 100%;
  border-radius: 9999px;
}

.pano-progress-fill.is-idle { background: var(--color-text-quaternary); }
.pano-progress-fill.is-brand { background: var(--color-primary); }
.pano-progress-fill.is-warning { background: var(--color-warning); }
.pano-progress-fill.is-danger { background: var(--color-error); }

.pano-matrix-cell {
  display: block;
  width: 100%;
  padding: 7px 9px;
  border-radius: var(--border-radius-sm);
  border: 1px solid var(--border);
  background: var(--bg);
  text-align: left;
  cursor: pointer;
  transition: border-color 0.15s ease;
}

.pano-matrix-cell:hover {
  border-color: var(--color-primary-hover);
}

.pano-matrix-cell.is-active {
  background: var(--color-primary-bg);
  border-color: var(--color-primary-border);
}

.pano-matrix-cell.is-warn {
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
}

.pano-matrix-cell.is-danger {
  background: var(--color-error-bg);
  border-color: var(--color-error-border);
}

.pano-matrix-cell.is-off {
  background: var(--surface-2);
  border-color: var(--border);
}
</style>
