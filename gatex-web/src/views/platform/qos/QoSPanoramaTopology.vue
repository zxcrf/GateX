<template>
  <div class="relative flex h-full min-h-0 w-full flex-col" data-test="panorama-topology">
    <div
      ref="viewportRef"
      class="pano-viewport relative min-h-0 flex-1 overflow-auto px-5 pb-14 pt-3"
      @wheel="onWheel"
    >
      <div class="relative mx-auto" :style="zoomSizerStyle">
        <div ref="canvasRef" class="relative" :style="canvasTransformStyle">
          <svg
            class="pointer-events-none absolute left-0 top-0 z-[1] overflow-visible"
            :width="svgSize.width"
            :height="svgSize.height"
            :viewBox="`0 0 ${svgSize.width} ${svgSize.height}`"
            aria-hidden="true"
          >
            <defs>
              <marker id="pano-arrow-brand" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto">
                <path d="M1 1.5L6.5 4L1 6.5" fill="none" stroke="var(--color-primary)" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" />
              </marker>
              <marker id="pano-arrow-warn" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto">
                <path d="M1 1.5L6.5 4L1 6.5" fill="none" stroke="var(--color-warning)" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" />
              </marker>
              <marker id="pano-arrow-danger" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto">
                <path d="M1 1.5L6.5 4L1 6.5" fill="none" stroke="var(--color-error)" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" />
              </marker>
              <marker id="pano-arrow-muted" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="5" markerHeight="5" orient="auto">
                <path d="M1 1.5L6.5 4L1 6.5" fill="none" stroke="var(--color-text-tertiary)" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" />
              </marker>
            </defs>
            <path
              v-for="edge in svgEdges"
              :key="edge.key"
              :d="edge.d"
              fill="none"
              :stroke="edge.stroke"
              :stroke-width="edge.width"
              :stroke-opacity="edge.opacity"
              :stroke-dasharray="edge.dasharray || undefined"
              :stroke-linecap="edge.linecap || undefined"
              :marker-end="edge.marker || undefined"
              :class="edge.animated ? 'pano-edge-animated' : undefined"
            />
            <circle
              v-for="dot in svgDots"
              :key="dot.key"
              :cx="dot.cx"
              :cy="dot.cy"
              :r="dot.r"
              :fill="dot.fill"
              :fill-opacity="dot.opacity"
            />
          </svg>

          <div
            ref="gridRef"
            class="relative z-[2] grid min-w-[880px] grid-cols-[minmax(210px,0.9fr)_minmax(275px,1.15fr)_minmax(240px,1fr)] items-start gap-20"
          >
            <!-- Column 1: Business Queues -->
            <div data-test="panorama-col-queues">
              <div class="mb-2 flex items-baseline justify-between gap-2 px-0.5">
                <span class="text-body font-semibold text-fg">
                  {{ t('qos.panorama.col.queues') }}
                  <span class="font-normal text-fg-muted tabular-nums">({{ queues.length }})</span>
                </span>
                <span class="text-caption text-fg-muted">{{ t('qos.panorama.col.queuesSub') }}</span>
              </div>
              <div class="flex flex-col gap-2">
                <div
                  v-for="q in queues"
                  :key="q.queue.id"
                  :ref="(el) => setCardRef('queue', q.queue.id, el)"
                  role="button"
                  tabindex="0"
                  :class="cardClasses('queue', q.queue.id, q.waiting > 0, false)"
                  :data-test="`panorama-queue-card-${q.queue.id}`"
                  @click="togglePin({ type: 'queue', id: q.queue.id })"
                  @dblclick="openCardDetail({ type: 'queue', id: q.queue.id })"
                  @keydown.enter.self="togglePin({ type: 'queue', id: q.queue.id })"
                  @keydown.space.self.prevent="togglePin({ type: 'queue', id: q.queue.id })"
                  @mouseenter="emit('hover', { type: 'queue', id: q.queue.id })"
                  @mouseleave="emit('hover', null)"
                >
                  <div class="flex items-start justify-between gap-2">
                    <div class="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                      <span :class="['pano-prio', q.queue.priority >= 3 && 'is-low']">
                        {{ t('qos.panorama.card.priority', { n: q.queue.priority }) }}
                      </span>
                      <span class="truncate text-body font-semibold text-fg">{{ q.queue.name }}</span>
                    </div>
                    <div class="flex shrink-0 items-center gap-1.5">
                      <button
                        type="button"
                        :class="['pano-card-detail', isPinned('queue', q.queue.id) && 'is-visible']"
                        data-test="panorama-card-detail-btn"
                        @click.stop="openCardDetail({ type: 'queue', id: q.queue.id })"
                      >
                        {{ t('qos.panorama.card.detailBtn') }}
                      </button>
                      <span v-if="allModelsOff" class="text-caption text-fg-muted" data-test="panorama-queue-unmanaged">
                        {{ t('qos.panorama.card.unmanagedTag') }}
                      </span>
                      <span
                        v-else
                        class="text-caption font-semibold tabular-nums text-fg"
                        :title="queueInflightTitle(q)"
                        data-test="panorama-queue-total-inflight"
                      >
                        {{ t('qos.panorama.card.totalInflightInline', { n: q.inflight }) }}
                      </span>
                    </div>
                  </div>
                  <div class="mt-1 flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="tabular-nums">{{ t('qos.panorama.card.quotaPct', { min: q.queue.min_pct, max: q.queue.max_pct }) }}</span>
                      <GxTag v-if="q.queue.hard_reserve" tone="warning">{{ t('qos.panorama.card.hardReserve') }}</GxTag>
                      <GxTag v-if="q.queue.is_default" tone="neutral">{{ t('qos.panorama.card.defaultTag') }}</GxTag>
                    </div>
                    <span v-if="q.waiting > 0" class="pano-wait-pill tabular-nums">
                      {{ t('qos.panorama.card.waitingPill', { n: q.waiting }) }}
                    </span>
                  </div>

                  <div
                    v-if="pinnedModel"
                    :class="[
                      'pano-ctx-strip',
                      pinnedModel.effective_mode !== 'off' && 'is-stacked',
                      queueLoadOn(pinnedModel, q.queue.id).waiting > 0 && 'is-warn'
                    ]"
                  >
                    <template v-if="pinnedModel.effective_mode === 'off'">
                      <span>{{ t('qos.panorama.card.ctxOff') }}</span>
                      <span>{{ t('qos.panorama.card.ctxMemberCap') }}</span>
                    </template>
                    <template v-else>
                      <span class="w-full truncate font-mono">{{ t('qos.panorama.card.ctxInModel', { code: pinnedModel.model_code }) }}</span>
                      <span class="font-semibold tabular-nums">
                        {{ queueSlotsText(pinnedModel, q.queue.id, false) }}
                      </span>
                    </template>
                  </div>
                </div>
              </div>
            </div>

            <!-- Column 2: Published Models -->
            <div data-test="panorama-col-models">
              <div class="mb-2 flex items-baseline justify-between gap-2 px-0.5">
                <span class="text-body font-semibold text-fg">
                  {{ t('qos.panorama.col.models') }}
                  <span class="font-normal text-fg-muted tabular-nums">
                    ({{ modelCountLabel }})
                  </span>
                </span>
                <span class="text-caption text-fg-muted">{{ t('qos.panorama.col.modelsSub') }}</span>
              </div>

              <div v-if="visibleModels.length === 0" class="rounded-md border border-border bg-surface p-6 text-center">
                <p class="m-0 text-body text-fg-muted">{{ t('qos.panorama.scale.emptyModels') }}</p>
                <GxButton v-if="hasActiveFilter" variant="primary" size="sm" class="mt-3" @click="emit('resetFilter')">
                  {{ t('qos.panorama.scale.resetFilter') }}
                </GxButton>
              </div>

              <div v-else class="flex flex-col gap-2">
                <div
                  v-for="m in visibleModels"
                  :key="m.model_id"
                  :ref="(el) => setCardRef('model', m.model_id, el)"
                  role="button"
                  tabindex="0"
                  :class="cardClasses('model', m.model_id, m.isHot || m.hasUnhealthyPrimary, false)"
                  :data-test="`panorama-model-card-${m.model_id}`"
                  @click="togglePin({ type: 'model', id: m.model_id })"
                  @dblclick="openCardDetail({ type: 'model', id: m.model_id })"
                  @keydown.enter.self="togglePin({ type: 'model', id: m.model_id })"
                  @keydown.space.self.prevent="togglePin({ type: 'model', id: m.model_id })"
                  @mouseenter="emit('hover', { type: 'model', id: m.model_id })"
                  @mouseleave="emit('hover', null)"
                >
                  <div class="flex items-center justify-between gap-2">
                    <span class="min-w-0 flex-1 truncate font-mono text-body font-semibold text-fg" :title="m.model_code">
                      {{ m.model_code }}
                    </span>
                    <div class="flex shrink-0 items-center gap-1.5">
                      <button
                        type="button"
                        :class="['pano-card-detail', isPinned('model', m.model_id) && 'is-visible']"
                        data-test="panorama-card-detail-btn"
                        @click.stop="openCardDetail({ type: 'model', id: m.model_id })"
                      >
                        {{ t('qos.panorama.card.detailBtn') }}
                      </button>
                      <span
                        :class="['text-caption font-semibold tabular-nums', m.effective_mode === 'off' ? 'text-fg-muted' : 'text-fg']"
                        :title="m.effective_mode === 'off' ? t('qos.panorama.card.offInflightHint') : undefined"
                        data-test="panorama-model-load"
                      >
                        {{ modelLoadText(m) }}
                      </span>
                    </div>
                  </div>

                  <div v-if="m.passthrough" class="mt-1 flex items-center justify-between text-caption text-fg-muted">
                    <span>{{ t('qos.panorama.card.unlimited') }}</span>
                  </div>
                  <div v-else class="pano-progress-track mt-1.5">
                    <div :class="['pano-progress-fill', modelBarTone(m)]" :style="{ width: `${modelBarPct(m)}%` }" />
                  </div>

                  <div class="mt-1.5 flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span>{{ t('qos.panorama.card.primaryCount', { n: m.primarySources.length }) }}</span>
                      <span>·</span>
                      <span>{{ t('qos.panorama.card.fallbackCount', { n: m.fallbackSources.length }) }}</span>
                      <button
                        v-if="m.crossModelFallbacks.length > 0"
                        type="button"
                        class="pano-cross-btn font-mono"
                        :title="t('qos.panorama.card.crossJumpTitle', { code: m.crossModelFallbacks[0].code })"
                        @click.stop="jumpToModelById(m.crossModelFallbacks[0].model_id)"
                      >
                        ↪ {{ m.crossModelFallbacks[0].code }}
                      </button>
                    </div>
                    <div class="flex flex-wrap items-center gap-1">
                      <GxTag v-if="m.effective_mode === 'off'" tone="neutral">{{ t('qos.panorama.card.offTag') }}</GxTag>
                      <GxTag v-if="m.capped_cm > 0" tone="neutral">{{ t('qos.panorama.card.cappedTag', { n: m.capped_cm }) }}</GxTag>
                      <GxTag v-if="m.qos_override_enabled" tone="brand">{{ t('qos.panorama.card.overrideTag') }}</GxTag>
                      <GxTag
                        v-if="m.debounce_pending"
                        tone="brand"
                        :title="t('qos.panorama.card.debounceHint', { eff: m.effective_cm, raw: m.raw_cm })"
                      >
                        {{ t('qos.panorama.card.debounceTag') }}
                      </GxTag>
                      <GxTag v-if="isCrossFallbackTarget(m)" tone="brand">{{ t('qos.panorama.card.fallbackTargetTag') }}</GxTag>
                      <span v-if="m.waiting_total > 0" class="pano-wait-pill tabular-nums">
                        {{ t('qos.panorama.card.waitingPill', { n: m.waiting_total }) }}
                      </span>
                      <GxTag v-if="m.overflowTotal > 0" tone="warning">{{ t('qos.panorama.card.overflowTag', { n: m.overflowTotal }) }}</GxTag>
                      <GxTag v-if="m.rejectedTotal > 0" tone="danger">{{ t('qos.panorama.card.rejectedTag', { n: m.rejectedTotal }) }}</GxTag>
                    </div>
                  </div>

                  <div
                    v-if="pinnedQueue && m.effective_mode !== 'off'"
                    :class="['pano-ctx-strip is-stacked', queueLoadOn(m, pinnedQueue.queue.id).waiting > 0 && 'is-warn']"
                  >
                    <span class="w-full truncate">{{ pinnedQueue.queue.name }}</span>
                    <span class="font-semibold tabular-nums">
                      {{ queueSlotsText(m, pinnedQueue.queue.id, true) }}
                    </span>
                  </div>
                </div>
              </div>
            </div>

            <!-- Column 3: Deduplicated Upstream Providers -->
            <div data-test="panorama-col-providers">
              <div class="mb-2 flex items-baseline justify-between gap-2 px-0.5">
                <span class="text-body font-semibold text-fg">
                  {{ t('qos.panorama.col.providers') }}
                  <span class="font-normal text-fg-muted tabular-nums">
                    ({{ providerCountLabel }})
                  </span>
                </span>
                <span class="text-caption text-fg-muted">{{ t('qos.panorama.col.providersSub') }}</span>
              </div>

              <div v-if="visibleProviders.length === 0" class="rounded-md border border-border bg-surface p-6 text-center text-body text-fg-muted">
                {{ t('qos.panorama.scale.emptyProviders') }}
              </div>

              <div v-else class="flex flex-col gap-2">
                <div
                  v-for="p in visibleProviders"
                  :key="p.account_id"
                  :ref="(el) => setCardRef('provider', p.account_id, el)"
                  role="button"
                  tabindex="0"
                  :class="cardClasses('provider', p.account_id, !!p.sharedProviderWarning || (p.cap > 0 && p.cur / p.cap >= 0.8), p.health !== 'healthy')"
                  :data-test="`panorama-provider-card-${p.account_id}`"
                  @click="togglePin({ type: 'provider', id: p.account_id })"
                  @dblclick="openCardDetail({ type: 'provider', id: p.account_id })"
                  @keydown.enter.self="togglePin({ type: 'provider', id: p.account_id })"
                  @keydown.space.self.prevent="togglePin({ type: 'provider', id: p.account_id })"
                  @mouseenter="emit('hover', { type: 'provider', id: p.account_id })"
                  @mouseleave="emit('hover', null)"
                >
                  <div class="flex items-start justify-between gap-2">
                    <div class="flex min-w-0 flex-1 items-center gap-1.5">
                      <span :class="['pano-dot', p.health === 'healthy' ? 'is-ok' : 'is-err']" />
                      <span class="truncate text-body font-semibold text-fg" :title="p.name">{{ p.name }}</span>
                    </div>
                    <div class="flex shrink-0 items-center gap-1.5">
                      <button
                        type="button"
                        :class="['pano-card-detail', isPinned('provider', p.account_id) && 'is-visible']"
                        data-test="panorama-card-detail-btn"
                        @click.stop="openCardDetail({ type: 'provider', id: p.account_id })"
                      >
                        {{ t('qos.panorama.card.detailBtn') }}
                      </button>
                      <span class="text-caption font-semibold tabular-nums text-fg">
                        {{ p.cap > 0 ? `${p.cur} / ${p.cap}` : t('qos.panorama.card.inflightInline', { n: p.cur }) }}
                      </span>
                    </div>
                  </div>

                  <div v-if="p.cap <= 0" class="mt-1 text-caption text-fg-muted">
                    {{ t('qos.panorama.card.unlimited') }}
                  </div>
                  <div v-else class="pano-progress-track mt-1.5">
                    <div :class="['pano-progress-fill', providerBarTone(p)]" :style="{ width: `${providerBarPct(p)}%` }" />
                  </div>

                  <div class="mt-1.5 flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <GxTag :tone="p.region === 'internal' ? 'brand' : 'neutral'">
                        {{ t(p.region === 'internal' ? 'qos.panorama.card.internalTag' : 'qos.panorama.card.externalTag') }}
                      </GxTag>
                      <GxTag v-if="p.tier === 'fast'" tone="success">{{ t('qos.panorama.card.fastTag') }}</GxTag>
                      <GxTag v-if="p.sharedProviderWarning" tone="danger" data-test="panorama-provider-oversub-badge">
                        {{ t('qos.panorama.detail.sharedProviderOversubBadge') }}
                      </GxTag>
                      <GxTag v-if="p.health !== 'healthy'" tone="danger">{{ t('qos.panorama.card.unhealthyTag') }}</GxTag>
                    </div>
                    <span class="tabular-nums">
                      {{ p.sharedModelCount > 1 ? t('qos.panorama.card.sharedModels', { n: p.sharedModelCount }) : t('qos.panorama.card.singleModel', { n: p.sharedModelCount }) }}
                    </span>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Floating Zoom / Fit Controls -->
    <div
      class="pano-zoom-bar absolute bottom-3 right-4 z-10 flex items-center gap-0.5 rounded-md border border-border-strong px-1.5 py-1 shadow-popover"
      data-test="panorama-zoom-controls"
    >
      <GxButton
        variant="text"
        size="sm"
        :disabled="zoom <= MIN_ZOOM"
        :title="t('qos.panorama.zoom.out')"
        :aria-label="t('qos.panorama.zoom.out')"
        data-test="panorama-zoom-out"
        @click="stepZoom(-ZOOM_STEP)"
      >
        <template #icon><GxIcon name="subtractCircle" size="14px" /></template>
      </GxButton>
      <button
        type="button"
        class="min-w-[44px] rounded px-1.5 py-0.5 text-center text-caption font-medium tabular-nums text-fg hover:bg-surface-2"
        :title="t('qos.panorama.zoom.reset')"
        data-test="panorama-zoom-reset"
        @click="resetZoom"
      >
        {{ zoomPctLabel }}
      </button>
      <GxButton
        variant="text"
        size="sm"
        :disabled="zoom >= MAX_ZOOM"
        :title="t('qos.panorama.zoom.in')"
        :aria-label="t('qos.panorama.zoom.in')"
        data-test="panorama-zoom-in"
        @click="stepZoom(ZOOM_STEP)"
      >
        <template #icon><GxIcon name="addCircle" size="14px" /></template>
      </GxButton>
      <span class="mx-1 h-3.5 w-px bg-border-strong" aria-hidden="true" />
      <GxButton
        variant="text"
        size="sm"
        :title="t('qos.panorama.zoom.fit')"
        data-test="panorama-zoom-fit"
        @click="fitToViewport"
      >
        {{ t('qos.panorama.zoom.fitShort') }}
      </GxButton>
      <span class="mx-1 h-3.5 w-px bg-border-strong" aria-hidden="true" />
      <GxButton
        variant="text"
        size="sm"
        :title="isFullscreen ? t('qos.panorama.fullscreenExitHint') : t('qos.panorama.fullscreenEnter')"
        :aria-label="isFullscreen ? t('qos.panorama.fullscreenExit') : t('qos.panorama.fullscreenEnter')"
        data-test="panorama-fullscreen"
        @click="emit('toggleFullscreen')"
      >
        <template #icon>
          <svg v-if="isFullscreen" class="gx-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M6 2.5V6H2.5M10 2.5V6h3.5M6 13.5V10H2.5M10 13.5V10h3.5" />
          </svg>
          <svg v-else class="gx-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M2.5 6V2.5H6M13.5 6V2.5H10M2.5 10v3.5H6M13.5 10v3.5H10" />
          </svg>
        </template>
      </GxButton>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, type ComponentPublicInstance } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, GxTag } from '@/components/base'
import { GxIcon } from '@/components/icons'
import {
  computePanoramaFocus,
  type PanoramaFocusTarget,
  type PanoramaModel,
  type PanoramaProvider,
  type PanoramaQueueSummary
} from './panoramaModel'

interface SvgEdge {
  key: string
  d: string
  stroke: string
  width: number
  opacity: number
  dasharray: string
  linecap?: 'round' | 'butt' | 'square'
  marker: string
  animated: boolean
}

interface SvgDot {
  key: string
  cx: number
  cy: number
  r: number
  fill: string
  opacity: number
}

const MIN_ZOOM = 0.5
const MAX_ZOOM = 1.5
const ZOOM_STEP = 0.1

const props = defineProps<{
  queues: PanoramaQueueSummary[]
  models: PanoramaModel[]
  providers: PanoramaProvider[]
  totalModelCount: number
  totalProviderCount: number
  pinned: PanoramaFocusTarget | null
  hovered: PanoramaFocusTarget | null
  onlyConnected: boolean
  hasActiveFilter: boolean
  isFullscreen?: boolean
}>()

const emit = defineEmits<{
  (e: 'pin', target: PanoramaFocusTarget | null): void
  (e: 'hover', target: PanoramaFocusTarget | null): void
  (e: 'openDetail', target: PanoramaFocusTarget): void
  (e: 'resetFilter'): void
  (e: 'toggleFullscreen'): void
}>()

const { t } = useI18n()

const viewportRef = ref<HTMLElement | null>(null)
const canvasRef = ref<HTMLElement | null>(null)
const gridRef = ref<HTMLElement | null>(null)
const cardEls = new Map<string, HTMLElement>()
const svgSize = ref({ width: 960, height: 440 })
const svgEdges = ref<SvgEdge[]>([])
const svgDots = ref<SvgDot[]>([])

const zoom = ref(1)
const baseSize = ref({ width: 960, height: 440 })

function clampZoom(v: number): number {
  return Math.round(Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, v)) * 100) / 100
}

function stepZoom(delta: number) {
  zoom.value = clampZoom(zoom.value + delta)
}

function resetZoom() {
  zoom.value = 1
}

function fitToViewport() {
  const vp = viewportRef.value
  const grid = gridRef.value
  if (!vp || !grid) return
  const contentW = Math.max(880, grid.offsetWidth, baseSize.value.width)
  const contentH = Math.max(1, grid.offsetHeight, baseSize.value.height)
  const availW = Math.max(320, vp.clientWidth - 40)
  const availH = Math.max(240, vp.clientHeight - 68)
  const raw = Math.min(availW / contentW, availH / contentH, 1)
  const stepped = Math.floor(raw * 20) / 20
  zoom.value = clampZoom(stepped)
  vp.scrollTop = 0
  vp.scrollLeft = 0
}

function onWheel(e: WheelEvent) {
  if (!e.ctrlKey && !e.metaKey) return
  e.preventDefault()
  const delta = e.deltaY < 0 ? 0.08 : -0.08
  zoom.value = clampZoom(zoom.value + delta)
}

const zoomPctLabel = computed(() => `${Math.round(zoom.value * 100)}%`)

const zoomSizerStyle = computed(() => {
  if (zoom.value === 1 || baseSize.value.height <= 0) return {}
  return {
    width: `${Math.ceil(baseSize.value.width * zoom.value)}px`,
    height: `${Math.ceil(baseSize.value.height * zoom.value)}px`
  }
})

const canvasTransformStyle = computed(() => {
  if (zoom.value === 1 || baseSize.value.width <= 0) return {}
  return {
    width: `${baseSize.value.width}px`,
    transform: `scale(${zoom.value})`,
    transformOrigin: 'top left'
  }
})

function setCardRef(type: PanoramaFocusTarget['type'], id: number, el: Element | ComponentPublicInstance | null) {
  const key = `${type}:${id}`
  if (el instanceof HTMLElement) {
    cardEls.set(key, el)
  } else {
    cardEls.delete(key)
  }
}

const pinnedFocusSet = computed(() => computePanoramaFocus(props.pinned, props.queues, props.models))
const activeFocus = computed(() => props.hovered ?? props.pinned)
const activeFocusSet = computed(() => computePanoramaFocus(activeFocus.value, props.queues, props.models))

const pinnedModel = computed(() =>
  props.pinned?.type === 'model' ? props.models.find((m) => m.model_id === props.pinned?.id) ?? null : null
)
const pinnedQueue = computed(() =>
  props.pinned?.type === 'queue' ? props.queues.find((q) => q.queue.id === props.pinned?.id) ?? null : null
)
const hoveredOrPinnedModel = computed(() => {
  const f = activeFocus.value
  return f?.type === 'model' ? props.models.find((m) => m.model_id === f.id) ?? null : null
})

const visibleModels = computed<PanoramaModel[]>(() => {
  if (props.onlyConnected && pinnedFocusSet.value) {
    return props.models.filter((m) => pinnedFocusSet.value!.modelIds.has(m.model_id))
  }
  return props.models
})

const visibleProviders = computed<PanoramaProvider[]>(() => {
  const ids = new Set<number>()
  for (const m of visibleModels.value) {
    for (const s of m.primarySources) ids.add(s.account_id)
    for (const s of m.fallbackSources) ids.add(s.account_id)
  }
  if (props.onlyConnected && pinnedFocusSet.value) {
    return props.providers.filter((p) => ids.has(p.account_id) && pinnedFocusSet.value!.providerIds.has(p.account_id))
  }
  return props.providers.filter((p) => ids.has(p.account_id))
})

const modelCountLabel = computed(() =>
  visibleModels.value.length < props.totalModelCount
    ? `${visibleModels.value.length}/${props.totalModelCount}`
    : String(visibleModels.value.length)
)

const providerCountLabel = computed(() =>
  visibleProviders.value.length < props.totalProviderCount
    ? `${visibleProviders.value.length}/${props.totalProviderCount}`
    : String(visibleProviders.value.length)
)

const allModelsOff = computed(() => props.models.length > 0 && props.models.every((m) => m.effective_mode === 'off'))

function modelLoadText(m: PanoramaModel): string {
  if (m.effective_mode === 'off') {
    return m.passthrough ? '—' : `— / ${m.effective_cm}`
  }
  return m.passthrough ? t('qos.panorama.card.inflightInline', { n: m.inflight_total }) : `${m.inflight_total} / ${m.effective_cm}`
}

function isPinned(type: PanoramaFocusTarget['type'], id: number): boolean {
  return !!(props.pinned && props.pinned.type === type && props.pinned.id === id)
}

function togglePin(target: PanoramaFocusTarget) {
  if (isPinned(target.type, target.id)) {
    emit('pin', null)
  } else {
    emit('pin', target)
  }
}

function openCardDetail(target: PanoramaFocusTarget) {
  emit('openDetail', target)
}

function scrollToCard(target: PanoramaFocusTarget) {
  void nextTick(() => {
    const el = cardEls.get(`${target.type}:${target.id}`)
    el?.scrollIntoView?.({ block: 'nearest', inline: 'nearest', behavior: 'smooth' })
  })
}

function jumpToModelById(modelId: number) {
  const target: PanoramaFocusTarget = { type: 'model', id: modelId }
  emit('pin', target)
  scrollToCard(target)
}

function cardClasses(type: PanoramaFocusTarget['type'], id: number, isWarning: boolean, isError: boolean) {
  const isSel = isPinned(type, id)
  const fs = activeFocusSet.value
  let isRel = false
  if (fs) {
    if (type === 'queue') isRel = fs.queueIds.has(id)
    else if (type === 'model') isRel = fs.modelIds.has(id)
    else isRel = fs.providerIds.has(id)
  }
  return [
    'pano-node-card group cursor-pointer text-left w-full',
    isSel && 'is-selected',
    fs && isRel && !isSel && 'is-related',
    fs && !isRel && 'is-dimmed',
    isError ? 'is-error' : isWarning ? 'is-warning' : ''
  ]
}

function queueLoadOn(model: PanoramaModel, queueId: number) {
  return (
    model.queues.find((q) => q.queue_id === queueId) ?? {
      inflight: 0,
      waiting: 0,
      min_slots: 0,
      max_slots: 0,
      min_pct: 0,
      max_pct: 0,
      overflow_total: 0
    }
  )
}

function queueInflightTitle(q: PanoramaQueueSummary): string {
  if (q.activeModels.length === 0) return t('qos.panorama.card.totalInflightZeroHint')
  const list = q.activeModels.map((x) => `${x.model_code} ${x.inflight}`).join(' · ')
  return t('qos.panorama.card.totalInflightHint', { list })
}

function queueSlotsText(model: PanoramaModel, queueId: number, includePct: boolean): string {
  const qm = queueLoadOn(model, queueId)
  const base = model.passthrough
    ? t('qos.panorama.card.ctxSlotsUnlimited', { inflight: qm.inflight })
    : includePct
      ? t('qos.panorama.card.ctxSlotsRangePct', { inflight: qm.inflight, min: qm.min_slots, max: qm.max_slots, pct: qm.min_pct })
      : t('qos.panorama.card.ctxSlotsRange', { inflight: qm.inflight, min: qm.min_slots, max: qm.max_slots })
  return qm.waiting > 0 ? `${base} · ${t('qos.panorama.card.waitingShort', { n: qm.waiting })}` : base
}

function isCrossFallbackTarget(m: PanoramaModel): boolean {
  const f = hoveredOrPinnedModel.value
  if (!f || f.model_id === m.model_id) return false
  return f.crossModelFallbacks.some((x) => x.model_id === m.model_id)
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

function providerBarPct(p: PanoramaProvider): number {
  if (p.cap <= 0) return 0
  return Math.max(0, Math.min(100, Math.round((p.cur * 100) / p.cap)))
}

function providerBarTone(p: PanoramaProvider): string {
  if (p.health !== 'healthy') return 'is-danger'
  if (p.cap > 0 && p.cur / p.cap >= 1) return 'is-danger'
  if (p.cap > 0 && p.cur / p.cap >= 0.8) return 'is-warning'
  return p.cur > 0 ? 'is-success' : 'is-idle'
}

function drawEdges() {
  const canvas = canvasRef.value
  const grid = gridRef.value
  const vp = viewportRef.value
  if (!canvas || !grid) return

  const scale = zoom.value || 1
  const naturalW = zoom.value === 1
    ? Math.max(880, grid.offsetWidth)
    : Math.max(880, vp ? vp.clientWidth - 40 : grid.offsetWidth)
  const naturalH = Math.max(1, grid.offsetHeight)

  if (baseSize.value.width !== naturalW || baseSize.value.height !== naturalH) {
    baseSize.value = { width: naturalW, height: naturalH }
  }
  svgSize.value = {
    width: Math.max(1, grid.offsetWidth || naturalW),
    height: naturalH
  }

  const cRect = canvas.getBoundingClientRect()
  const boxOf = (type: PanoramaFocusTarget['type'], id: number) => {
    const el = cardEls.get(`${type}:${id}`)
    if (!el) return null
    const r = el.getBoundingClientRect()
    return {
      left: (r.left - cRect.left) / scale,
      right: (r.right - cRect.left) / scale,
      cy: (r.top - cRect.top + r.height / 2) / scale
    }
  }

  const qBoxes = new Map<number, ReturnType<typeof boxOf>>()
  const mBoxes = new Map<number, ReturnType<typeof boxOf>>()
  const pBoxes = new Map<number, ReturnType<typeof boxOf>>()
  props.queues.forEach((q) => { const b = boxOf('queue', q.queue.id); if (b) qBoxes.set(q.queue.id, b) })
  visibleModels.value.forEach((m) => { const b = boxOf('model', m.model_id); if (b) mBoxes.set(m.model_id, b) })
  visibleProviders.value.forEach((p) => { const b = boxOf('provider', p.account_id); if (b) pBoxes.set(p.account_id, b) })

  const fs = activeFocusSet.value
  const out: SvgEdge[] = []
  const dots: SvgDot[] = []

  // 1a. Left -> Center Shared Scheduling Bus (always visible when queued models exist, dimmed during focus)
  const queuedModelsWithBox = visibleModels.value.filter((m) => m.effective_mode !== 'off' && mBoxes.has(m.model_id))
  if (qBoxes.size > 0 && queuedModelsWithBox.length > 0) {
    const qBoxList = Array.from(qBoxes.values()).filter((b): b is NonNullable<typeof b> => b !== null)
    const maxQRight = Math.max(...qBoxList.map((b) => b.right))
    const minMLeft = Math.min(...queuedModelsWithBox.map((m) => mBoxes.get(m.model_id)!.left))
    if (minMLeft > maxQRight + 16) {
      const busX = maxQRight + (minMLeft - maxQRight) * 0.45
      const busYPoints = [
        ...qBoxList.map((b) => b.cy),
        ...queuedModelsWithBox.map((m) => mBoxes.get(m.model_id)!.cy)
      ]
      const trunkTop = Math.min(...busYPoints)
      const trunkBottom = Math.max(...busYPoints)
      const busOpacity = fs ? 0.14 : 0.78

      out.push({
        key: 'BUS:trunk',
        d: `M ${busX} ${trunkTop} L ${busX} ${trunkBottom}`,
        stroke: 'var(--color-text-quaternary)',
        width: 1.6,
        opacity: busOpacity,
        dasharray: '',
        linecap: 'round',
        marker: '',
        animated: false
      })

      props.queues.forEach((q) => {
        const qb = qBoxes.get(q.queue.id)
        if (!qb) return
        out.push({
          key: `BUS:Q:${q.queue.id}`,
          d: `M ${qb.right} ${qb.cy} L ${busX} ${qb.cy}`,
          stroke: 'var(--color-text-quaternary)',
          width: 1.5,
          opacity: busOpacity,
          dasharray: '',
          marker: '',
          animated: false
        })
        dots.push({
          key: `BUS:DOT:${q.queue.id}`,
          cx: busX,
          cy: qb.cy,
          r: 2.6,
          fill: 'var(--color-text-tertiary)',
          opacity: busOpacity
        })
      })

      queuedModelsWithBox.forEach((m) => {
        const mb = mBoxes.get(m.model_id)!
        out.push({
          key: `BUS:M:${m.model_id}`,
          d: `M ${busX} ${mb.cy} L ${mb.left - 1} ${mb.cy}`,
          stroke: 'var(--color-text-quaternary)',
          width: 1.5,
          opacity: busOpacity,
          dasharray: '',
          marker: fs ? '' : 'url(#pano-arrow-muted)',
          animated: false
        })
      })
    }
  }

  // 1b. Left -> Center point-to-point active traffic & focused links (drawn over bus)
  for (const q of props.queues) {
    const qb = qBoxes.get(q.queue.id)
    if (!qb) continue
    for (const m of visibleModels.value) {
      const mb = mBoxes.get(m.model_id)
      if (!mb) continue
      const qm = queueLoadOn(m, q.queue.id)
      const hasTraffic = qm.inflight > 0 || qm.waiting > 0 || qm.overflow_total > 0
      const edgeKey = `${q.queue.id}->${m.model_id}`
      const isFocusedEdge = !!(fs && fs.leftEdges.has(edgeKey))

      if (!hasTraffic && !isFocusedEdge) continue

      const x1 = qb.right
      const y1 = qb.cy
      const x2 = mb.left
      const y2 = mb.cy
      const dx = Math.max(36, (x2 - x1) * 0.48)
      const d = `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`

      let stroke = 'var(--color-primary)'
      let width = 1.8
      let opacity = 0.88
      let marker = 'url(#pano-arrow-brand)'

      if (qm.waiting > 0) {
        stroke = 'var(--color-warning)'
        width = 2.4
        marker = 'url(#pano-arrow-warn)'
      } else if (hasTraffic) {
        stroke = 'var(--color-primary)'
        width = Math.min(3.5, 1.8 + qm.inflight * 0.35)
      } else {
        stroke = 'var(--color-primary-hover)'
        width = 1.7
        opacity = 0.78
      }

      if (fs && !isFocusedEdge) {
        opacity = 0.12
        marker = ''
      }

      out.push({ key: `L:${edgeKey}`, d, stroke, width, opacity, dasharray: '', marker, animated: false })
    }
  }

  // 2. Center -> Right edges (Models -> Deduplicated Providers)
  for (const m of visibleModels.value) {
    const mb = mBoxes.get(m.model_id)
    if (!mb) continue

    const appendRightLink = (accountId: number, role: 'primary' | 'fallback') => {
      const pb = pBoxes.get(accountId)
      const prov = visibleProviders.value.find((p) => p.account_id === accountId)
      if (!pb || !prov) return

      const edgeKey = `${m.model_id}->${accountId}:${role}`
      const isFocusedEdge = !!(fs && fs.rightEdges.has(edgeKey))
      const x1 = mb.right
      const y1 = mb.cy + (role === 'fallback' ? 7 : -4)
      const x2 = pb.left
      const y2 = pb.cy
      const dx = Math.max(36, (x2 - x1) * 0.48)
      const d = `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`

      const isPrimary = role === 'primary'
      let stroke = 'var(--color-text-quaternary)'
      let width = isPrimary ? 1.8 : 1.5
      let opacity = isPrimary ? 0.85 : 0.75
      const dasharray = isPrimary ? '' : '5 4'
      let animated = false
      let marker = 'url(#pano-arrow-muted)'

      const isActivePrimary = isPrimary && (m.inflight_total > 0 || (m.effective_mode === 'off' && prov.cur > 0))
      if (prov.health !== 'healthy') {
        stroke = 'var(--color-error)'
        marker = 'url(#pano-arrow-danger)'
      } else if (!isPrimary && m.overflowTotal > 0) {
        stroke = 'var(--color-warning)'
        width = 2.2
        animated = true
        marker = 'url(#pano-arrow-warn)'
      } else if (isActivePrimary || (isPrimary && isFocusedEdge)) {
        const provFull = prov.cap > 0 && prov.cur / prov.cap >= 1
        stroke = provFull ? 'var(--color-error)' : 'var(--color-primary)'
        width = isFocusedEdge ? 2.4 : 2.1
        marker = provFull ? 'url(#pano-arrow-danger)' : 'url(#pano-arrow-brand)'
      } else if (!isPrimary && isFocusedEdge) {
        stroke = 'var(--color-warning)'
        width = 2
        marker = 'url(#pano-arrow-warn)'
      }

      if (fs && !isFocusedEdge) {
        opacity = 0.1
        animated = false
        marker = ''
      }

      out.push({ key: `R:${edgeKey}`, d, stroke, width, opacity, dasharray, marker, animated })
    }

    m.primarySources.forEach((s) => appendRightLink(s.account_id, 'primary'))
    m.fallbackSources.forEach((s) => appendRightLink(s.account_id, 'fallback'))
  }

  // 3. Cross-model fallback loop arc (drawn ONLY when a model with cross-model fallbacks is focused)
  const fm = hoveredOrPinnedModel.value
  if (fm && fm.crossModelFallbacks.length > 0) {
    const mb1 = mBoxes.get(fm.model_id)
    if (mb1) {
      for (const fb of fm.crossModelFallbacks) {
        const mb2 = mBoxes.get(fb.model_id)
        if (!mb2) continue
        const x = mb1.left - 2
        const y1 = mb1.cy
        const y2 = mb2.cy
        const bulge = Math.min(34, 18 + Math.abs(y2 - y1) * 0.12)
        const d = `M ${x} ${y1} C ${x - bulge} ${y1}, ${x - bulge} ${y2}, ${x} ${y2}`
        out.push({
          key: `C:${fm.model_id}->${fb.model_id}`,
          d,
          stroke: 'var(--color-primary-hover)',
          width: 1.8,
          opacity: 0.9,
          dasharray: '3 3',
          marker: 'url(#pano-arrow-brand)',
          animated: false
        })
      }
    }
  }

  svgEdges.value = out
  svgDots.value = dots
}

function scheduleDraw() {
  void nextTick(() => {
    if (typeof requestAnimationFrame === 'function') {
      requestAnimationFrame(drawEdges)
    } else {
      drawEdges()
    }
  })
}

watch([() => props.queues, visibleModels, visibleProviders, () => props.pinned, () => props.hovered, zoom], scheduleDraw, {
  deep: true
})

let observer: ResizeObserver | null = null
onMounted(() => {
  scheduleDraw()
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(scheduleDraw)
    if (viewportRef.value) observer.observe(viewportRef.value)
    if (gridRef.value) observer.observe(gridRef.value)
  }
  window.addEventListener('resize', scheduleDraw)
})

onBeforeUnmount(() => {
  observer?.disconnect()
  window.removeEventListener('resize', scheduleDraw)
})

defineExpose({
  fitToViewport,
  resetZoom,
  scrollToCard,
  scheduleDraw
})
</script>

<style scoped>
.pano-viewport {
  background: var(--bg);
}

.pano-zoom-bar {
  background: var(--surface);
}

.pano-node-card {
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius-lg);
  background: var(--surface);
  padding: 8px 11px;
  box-shadow: var(--box-shadow-tertiary);
  transition:
    border-color 0.16s ease,
    box-shadow 0.16s ease,
    opacity 0.18s ease,
    background-color 0.16s ease;
}

.pano-node-card:hover {
  border-color: var(--color-primary-hover);
  box-shadow: var(--box-shadow-secondary);
}

.pano-node-card:focus-visible {
  outline: var(--focus-outline);
  outline-offset: 1px;
}

.pano-node-card.is-selected {
  border-color: var(--color-primary);
  box-shadow: 0 0 0 2px var(--color-primary-border);
}

.pano-node-card.is-related {
  border-color: var(--color-primary-border);
}

.pano-node-card.is-dimmed {
  opacity: 0.28;
}

.pano-node-card.is-warning:not(.is-selected) {
  border-color: var(--color-warning-border);
}

.pano-node-card.is-error:not(.is-selected) {
  border-color: var(--color-error-border);
  background: var(--color-error-bg);
}

.pano-card-detail {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: var(--border-radius-sm);
  background: var(--color-primary-bg);
  color: var(--color-link);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-strong);
  opacity: 0;
  transition: opacity 0.14s ease, background-color 0.14s ease;
}

.pano-node-card:hover .pano-card-detail,
.pano-node-card:focus-within .pano-card-detail,
.pano-card-detail.is-visible {
  opacity: 1;
}

.pano-card-detail:hover {
  background: var(--color-primary-bg-hover);
}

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
  flex-shrink: 0;
}

.pano-prio.is-low {
  background: var(--surface-2);
  color: var(--color-text-secondary);
  border-color: var(--border);
}

.pano-wait-pill {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: 9999px;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-strong);
  background: var(--color-warning-bg);
  color: var(--color-warning-text);
  border: 1px solid var(--color-warning-border);
}

.pano-progress-track {
  width: 100%;
  height: 4px;
  border-radius: 9999px;
  background: var(--surface-2);
  overflow: hidden;
}

.pano-progress-fill {
  height: 100%;
  border-radius: 9999px;
  transition: width 0.25s ease;
}

.pano-progress-fill.is-idle {
  background: var(--color-text-quaternary);
}

.pano-progress-fill.is-brand {
  background: var(--color-primary);
}

.pano-progress-fill.is-success {
  background: var(--color-success);
}

.pano-progress-fill.is-warning {
  background: var(--color-warning);
}

.pano-progress-fill.is-danger {
  background: var(--color-error);
}

.pano-ctx-strip {
  margin-top: 6px;
  padding: 4px 8px;
  border-radius: var(--border-radius-sm);
  background: var(--color-primary-bg);
  border: 1px solid var(--color-primary-border);
  color: var(--color-link);
  font-size: var(--font-size-sm);
  line-height: 16px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.pano-ctx-strip.is-stacked {
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}

.pano-ctx-strip.is-warn {
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
  color: var(--color-warning-text);
}

.pano-dot {
  width: 8px;
  height: 8px;
  border-radius: 9999px;
  flex-shrink: 0;
  display: inline-block;
}

.pano-dot.is-ok {
  background: var(--color-success);
}

.pano-dot.is-err {
  background: var(--color-error);
}

.pano-cross-btn {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: var(--border-radius-sm);
  border: 1px solid var(--color-primary-border);
  background: var(--color-primary-bg);
  color: var(--color-link);
  cursor: pointer;
}

.pano-cross-btn:hover {
  border-color: var(--color-primary);
  background: var(--color-primary-bg-hover);
}

@keyframes panoDashFlow {
  to {
    stroke-dashoffset: -16;
  }
}

.pano-edge-animated {
  animation: panoDashFlow 0.9s linear infinite;
}
</style>
