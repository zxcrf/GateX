<template>
  <div class="pano-page flex h-full min-h-0 flex-col gap-3 overflow-hidden px-5 py-3">
    <!-- Compact Top Header (avoids duplicating TopBar title) -->
    <header class="flex shrink-0 flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 flex-wrap items-center gap-2">
        <RouterLink
          to="/platform/qos-queues"
          class="gx-btn gx-btn-text gx-btn-sm text-secondary hover:text-heading"
          data-test="page-back"
        >
          <GxIcon name="goBack" size="15px" />
          <span>{{ t('qos.panorama.backToQueues') }}</span>
        </RouterLink>
        <GxTag :tone="modeTagTone" data-test="panorama-global-mode">{{ modeTagLabel }}</GxTag>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <div class="pano-refresh-pill" data-test="panorama-refresh-group">
          <button
            type="button"
            :aria-pressed="autoRefresh"
            :aria-label="t('qos.panorama.autoRefresh')"
            :title="t('qos.panorama.autoRefreshToggleHint')"
            :class="['pano-refresh-toggle', autoRefresh && 'is-active']"
            data-test="panorama-auto-refresh"
            @click="autoRefresh = !autoRefresh"
          >
            <span :class="['h-1.5 w-1.5 shrink-0 rounded-full', autoRefresh ? 'bg-success-500' : 'bg-ink-300']" aria-hidden="true" />
            <span>{{ autoRefresh ? t('qos.panorama.autoRefreshOn') : t('qos.panorama.autoRefreshPaused') }}</span>
            <span
              v-if="updatedAt"
              class="text-caption tabular-nums text-fg-muted max-sm:hidden"
              data-test="panorama-updated-at"
            >
              · {{ updatedAt }}
            </span>
          </button>
          <span class="my-1 mx-0.5 w-px bg-border" aria-hidden="true" />
          <button
            type="button"
            :disabled="manualRefreshing"
            :title="t('qos.panorama.refresh')"
            :aria-label="t('qos.panorama.refresh')"
            class="pano-refresh-btn"
            data-test="panorama-refresh"
            @click="manualReload"
          >
            <GxSpinner v-if="manualRefreshing" size="sm" color="current" />
            <GxIcon v-else name="refresh" size="14px" />
          </button>
        </div>

        <Segmented
          v-model="viewMode"
          size="md"
          :options="viewOptions"
          :label="t('qos.panorama.title')"
          data-test="panorama-view-switch"
          @update:model-value="userPickedView = true"
        />
      </div>
    </header>

    <GxAlert v-if="fatalError && !bundleData" type="error" class="shrink-0" data-test="panorama-error">
      <span>{{ fatalError }}</span>
      <template #action>
        <GxButton variant="primary" size="sm" @click="manualReload">{{ t('house.list.retry') }}</GxButton>
      </template>
    </GxAlert>

    <GxAlert v-else-if="staleError" type="warning" class="shrink-0" data-test="panorama-stale-warning">
      <span>{{ t('qos.panorama.staleWarning', { time: updatedAt || '--:--:--', error: staleError }) }}</span>
      <template #action>
        <GxButton variant="filled" size="sm" @click="manualReload">{{ t('qos.panorama.refresh') }}</GxButton>
      </template>
    </GxAlert>

    <GxAlert v-else-if="providersError" type="warning" class="shrink-0" data-test="panorama-providers-warning">
      {{ t('qos.panorama.providersLoadWarning') }}
    </GxAlert>

    <GxAlert
      v-else-if="bundleData && currentMode === 'off'"
      type="info"
      class="shrink-0"
      data-test="panorama-off-banner"
    >
      {{ allModelsOff || data.models.length === 0 ? t('qos.panorama.offBannerAll') : t('qos.panorama.offBannerPartial') }}
    </GxAlert>

    <!-- 4 Compact KPI Metric Cards -->
    <section class="pano-kpis grid shrink-0 grid-cols-2 gap-3 sm:grid-cols-4" data-test="panorama-kpis">
      <MetricCard
        :title="t('qos.panorama.kpi.physicalTitle')"
        :value="physicalCapText"
        :sub="physicalSubText"
        icon="serverNode"
      />
      <MetricCard
        :title="t('qos.panorama.kpi.waitingTitle')"
        :value="String(data.summary.totalWaiting)"
        :sub="
          data.summary.totalWaiting > 0
            ? t('qos.panorama.kpi.waitingSubActive', { queues: data.summary.enabledQueueCount })
            : t('qos.panorama.kpi.waitingSubIdle', { queues: data.summary.enabledQueueCount })
        "
        icon="clock"
      />
      <button
        type="button"
        :class="['pano-kpi-btn block w-full text-left', hotOnly && 'pano-kpi-active']"
        data-test="panorama-kpi-hot"
        @click="hotOnly = !hotOnly"
      >
        <MetricCard
          :title="t('qos.panorama.kpi.hotTitle')"
          :value="`${data.summary.hotModelCount} / ${data.summary.logicalModelCount}`"
          :sub="
            data.summary.hotModelCount > 0
              ? t('qos.panorama.kpi.hotSubActive', { n: data.summary.hotModelCount })
              : t('qos.panorama.kpi.hotSubIdle')
          "
          icon="lightning"
        />
      </button>
      <MetricCard
        :title="t(isLocalStats ? 'qos.panorama.kpi.blockedTitleLocal' : 'qos.panorama.kpi.blockedTitle')"
        :value="`${data.summary.overflowTotal} / ${data.summary.rejectedTotal}`"
        :sub="
          t(blockedSubKey, {
            overflow: data.summary.overflowTotal,
            timeout: data.summary.timeoutRejectedTotal,
            queueFull: data.summary.queueFullTotal,
            busy: data.summary.busyRejectedTotal,
            noCap: data.summary.noCapacityRejectedTotal
          })
        "
        icon="warning"
      />
    </section>

    <!-- Main Interactive Workspace (Single Scroll Area, supports Fullscreen) -->
    <div
      :class="[
        'flex min-h-0 flex-1 flex-col overflow-hidden bg-surface',
        isFullscreen ? 'fixed inset-0 z-40 rounded-none border-0' : 'rounded-lg border border-border shadow-card'
      ]"
      :data-fullscreen="isFullscreen || undefined"
      data-test="panorama-workspace"
    >
      <!-- Unified Toolbar -->
      <div class="flex shrink-0 flex-wrap items-center justify-between gap-2.5 border-b border-border px-4 py-2.5">
        <div class="flex flex-wrap items-center gap-2">
          <div class="w-60 max-w-full">
            <GxInput
              v-model="search"
              :placeholder="t('qos.panorama.toolbar.searchPlaceholder')"
              data-test="panorama-search"
            >
              <template #prefix>
                <GxIcon name="search" size="14px" class="text-fg-muted" />
              </template>
            </GxInput>
          </div>

          <button
            type="button"
            :aria-pressed="hotOnly"
            :class="['pano-filter-chip', hotOnly && 'is-active']"
            data-test="panorama-hot-toggle"
            @click="hotOnly = !hotOnly"
          >
            <span>{{ t('qos.panorama.toolbar.hotOnly') }}</span>
            <span
              v-if="data.summary.hotModelCount > 0"
              :class="['pano-chip-count tabular-nums', hotOnly && 'is-active']"
            >
              {{ data.summary.hotModelCount }}
            </span>
          </button>

          <div
            v-if="viewMode === 'topology' && pinned"
            class="pano-focus-pill flex flex-wrap items-center gap-1.5 rounded px-2.5 py-1 text-caption"
            data-test="panorama-focus-pill"
          >
            <span>{{ t('qos.panorama.toolbar.pinnedPrefix') }}<strong>{{ pinnedLabel }}</strong></span>
            <span class="h-3 w-px bg-brand-200" aria-hidden="true" />
            <button
              type="button"
              :class="['pano-pill-action', onlyConnected && 'is-active']"
              :aria-pressed="onlyConnected"
              data-test="panorama-only-connected"
              @click="onlyConnected = !onlyConnected"
            >
              {{ t('qos.panorama.toolbar.onlyConnectedShort') }}
            </button>
            <button
              type="button"
              class="pano-pill-action is-primary"
              data-test="panorama-open-detail"
              @click="openDetail(pinned)"
            >
              {{ t('qos.panorama.toolbar.openDetail') }}
            </button>
            <button
              type="button"
              class="pano-pill-action"
              data-test="panorama-clear-focus"
              @click="clearPin"
            >
              {{ t('qos.panorama.toolbar.clearFocus') }} ×
            </button>
          </div>
        </div>

        <!-- Inline Legends & Workspace Actions -->
        <div class="flex flex-wrap items-center gap-3">
          <div v-if="viewMode === 'topology'" class="flex flex-wrap items-center gap-3 text-caption text-fg-muted">
            <span class="inline-flex items-center gap-1.5"><span class="pano-legend-primary" />{{ t('qos.panorama.toolbar.legendPrimary') }}</span>
            <span class="inline-flex items-center gap-1.5"><span class="pano-legend-waiting" />{{ t('qos.panorama.toolbar.legendWaiting') }}</span>
            <span class="inline-flex items-center gap-1.5"><span class="pano-legend-fallback" />{{ t('qos.panorama.toolbar.legendFallback') }}</span>
            <span class="inline-flex items-center gap-1.5"><span class="pano-legend-cross" />{{ t('qos.panorama.toolbar.legendCrossFallback') }}</span>
            <span class="inline-flex items-center gap-1.5"><span class="pano-legend-idle" />{{ t('qos.panorama.toolbar.legendIdle') }}</span>
          </div>
          <div v-else class="flex flex-wrap items-center gap-2 text-caption">
            <GxTag tone="neutral">{{ t('qos.panorama.toolbar.heatIdle') }}</GxTag>
            <GxTag tone="brand">{{ t('qos.panorama.toolbar.heatActive') }}</GxTag>
            <GxTag tone="warning">{{ t('qos.panorama.toolbar.heatWarn') }}</GxTag>
            <GxTag tone="danger">{{ t('qos.panorama.toolbar.heatDanger') }}</GxTag>
          </div>

          <div v-if="isFullscreen || viewMode === 'matrix'" class="flex items-center gap-2">
            <template v-if="isFullscreen">
              <Segmented
                v-model="viewMode"
                :options="viewOptions"
                :label="t('qos.panorama.title')"
                @update:model-value="userPickedView = true"
              />
              <GxButton
                variant="filled"
                size="sm"
                :loading="manualRefreshing"
                :title="t('qos.panorama.refresh')"
                :aria-label="t('qos.panorama.refresh')"
                @click="manualReload"
              >
                <template #icon><GxIcon name="refresh" /></template>
              </GxButton>
              <GxButton
                variant="filled"
                size="sm"
                :title="t('qos.panorama.fullscreenExitHint')"
                data-test="panorama-fullscreen-exit"
                @click="toggleFullscreen"
              >
                <template #icon>
                  <svg class="gx-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M6 2.5V6H2.5M10 2.5V6h3.5M6 13.5V10H2.5M10 13.5V10h3.5" />
                  </svg>
                </template>
                {{ t('qos.panorama.fullscreenExit') }}
              </GxButton>
            </template>
            <GxButton
              v-else
              variant="filled"
              size="sm"
              :title="t('qos.panorama.fullscreenEnter')"
              :aria-label="t('qos.panorama.fullscreenEnter')"
              data-test="panorama-fullscreen"
              @click="toggleFullscreen"
            >
              <template #icon>
                <svg class="gx-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M2.5 6V2.5H6M13.5 6V2.5H10M2.5 10v3.5H6M13.5 10v3.5H10" />
                </svg>
              </template>
            </GxButton>
          </div>
        </div>
      </div>

      <!-- Canvas / Matrix Body -->
      <div class="relative min-h-0 flex-1 overflow-hidden">
        <div v-if="initialLoading && !bundleData" class="p-6">
          <GxSkeleton class="h-64 w-full" />
        </div>

        <QoSPanoramaTopology
          v-else-if="viewMode === 'topology'"
          ref="topologyRef"
          :queues="data.queues"
          :models="filteredModels"
          :providers="data.providers"
          :total-model-count="data.models.length"
          :total-provider-count="data.providers.length"
          :pinned="pinned"
          :hovered="hovered"
          :only-connected="onlyConnected"
          :has-active-filter="hasActiveFilter"
          :is-fullscreen="isFullscreen"
          @pin="onPin"
          @hover="(t) => (hovered = t)"
          @open-detail="openDetail"
          @reset-filter="resetFilters"
          @toggle-fullscreen="toggleFullscreen"
        />

        <QoSPanoramaMatrix
          v-else
          :queues="data.queues"
          :models="filteredModels"
          :providers="data.providers"
          :has-active-filter="hasActiveFilter"
          @inspect="onMatrixInspect"
          @reset-filter="resetFilters"
        />
      </div>
    </div>

    <QoSPanoramaDetail
      :show="detailOpen"
      :target="detailTarget"
      :queues="data.queues"
      :models="data.models"
      :providers="data.providers"
      :stats-scope="data.statsScope"
      :show-locate="viewMode === 'matrix'"
      @select="onDetailSelect"
      @locate="onDetailLocate"
      @close="detailOpen = false"
    />
  </div>
</template>

<script setup lang="ts">
import axios from 'axios'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import type { CatalogListItem } from '@/api/catalog'
import { errorMessage } from '@/api/errors'
import type { ProviderItem } from '@/api/providers'
import { getQoSMetrics, getQoSSettings, listQoSQueues, type QoSGlobalMode, type QoSMetricsSnapshot, type QoSQueue } from '@/api/qos'
import { GxAlert, GxButton, GxInput, GxSkeleton, GxSpinner, GxTag } from '@/components/base'
import { MetricCard, Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { usePolling } from '@/composables/usePolling'
import QoSPanoramaDetail from './qos/QoSPanoramaDetail.vue'
import QoSPanoramaMatrix from './qos/QoSPanoramaMatrix.vue'
import QoSPanoramaTopology from './qos/QoSPanoramaTopology.vue'
import {
  AUTO_MATRIX_THRESHOLD,
  buildPanoramaData,
  fetchAllPublishedCatalogModels,
  fetchAllProviders,
  type PanoramaFocusTarget,
  type PanoramaModel
} from './qos/panoramaModel'

type ViewMode = 'topology' | 'matrix'

interface LoadedBundle {
  settings: { global_mode: QoSGlobalMode }
  metrics: QoSMetricsSnapshot
  queues: QoSQueue[]
  catalogModels: CatalogListItem[]
  providers: ProviderItem[]
  providersError: string | null
}

const POLL_MS = 10_000
const isCanceled = (e: unknown): boolean => axios.isCancel(e) || (e as { code?: string } | null)?.code === 'ERR_CANCELED'

const { t } = useI18n()
const route = useRoute()

const initialQueryView = route.query.view === 'matrix' || route.query.view === 'topology' ? (route.query.view as ViewMode) : null
const initialQueryModelId = Number(route.query.model || 0) || null

const viewMode = ref<ViewMode>(initialQueryView ?? 'topology')
const userPickedView = ref(!!initialQueryView || !!initialQueryModelId)
const search = ref('')
const hotOnly = ref(false)
const onlyConnected = ref(false)
const autoRefresh = ref(true)
const isFullscreen = ref(false)
const pinned = ref<PanoramaFocusTarget | null>(initialQueryModelId ? { type: 'model', id: initialQueryModelId } : null)
const hovered = ref<PanoramaFocusTarget | null>(null)
const detailOpen = ref(false)
const detailTarget = ref<PanoramaFocusTarget | null>(null)
const topologyRef = ref<InstanceType<typeof QoSPanoramaTopology> | null>(null)

const bundleData = ref<LoadedBundle | null>(null)
const initialLoading = ref(true)
const manualRefreshing = ref(false)
const fatalError = ref<string | null>(null)
const staleError = ref<string | null>(null)
const updatedAt = ref('')

let seq = 0
let controller: AbortController | null = null

function nowClock(): string {
  return new Date().toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

async function fetchBundle(silent: boolean): Promise<boolean> {
  const id = ++seq
  controller?.abort()
  controller = new AbortController()
  if (!silent) {
    if (!bundleData.value) initialLoading.value = true
    fatalError.value = null
  }
  try {
    const signal = controller.signal
    const [settingsRes, metricsRes, queuesRes, catalogRes, provSettled] = await Promise.all([
      getQoSSettings(signal),
      getQoSMetrics(signal),
      listQoSQueues(signal),
      fetchAllPublishedCatalogModels(signal),
      fetchAllProviders(signal).then(
        (items) => ({ ok: true as const, items }),
        (err) => {
          if (isCanceled(err)) throw err
          return { ok: false as const, error: errorMessage(err) }
        }
      )
    ])
    if (id !== seq) return true
    bundleData.value = {
      settings: settingsRes,
      metrics: metricsRes,
      queues: queuesRes,
      catalogModels: catalogRes,
      providers: provSettled.ok ? provSettled.items : [],
      providersError: provSettled.ok ? null : provSettled.error
    }
    fatalError.value = null
    staleError.value = null
    updatedAt.value = nowClock()
    return true
  } catch (err) {
    if (id !== seq || isCanceled(err)) return true
    const msg = errorMessage(err, String(err))
    if (!bundleData.value) {
      fatalError.value = msg
    } else {
      staleError.value = msg
    }
    return false
  } finally {
    if (id === seq) {
      initialLoading.value = false
    }
  }
}

async function manualReload() {
  if (manualRefreshing.value) return
  manualRefreshing.value = true
  try {
    await fetchBundle(false)
  } finally {
    manualRefreshing.value = false
  }
}

usePolling(async () => {
  if (!autoRefresh.value) return true
  return await fetchBundle(true)
}, POLL_MS)

const providersError = computed(() => bundleData.value?.providersError ?? null)
const currentMode = computed<QoSGlobalMode>(() => bundleData.value?.settings.global_mode ?? 'off')
const modeTagTone = computed(() => (currentMode.value === 'enforce' ? 'success' : currentMode.value === 'shadow' ? 'warning' : 'neutral'))
const modeTagLabel = computed(() => {
  if (currentMode.value === 'enforce') return t('qos.panorama.modeEnabledTag')
  if (currentMode.value === 'shadow') return t('qos.panorama.modeLegacyShadowTag')
  return t('qos.panorama.modeDisabledTag')
})

const data = computed(() => {
  const b = bundleData.value
  if (!b) {
    return buildPanoramaData({ metrics: [], queues: [], catalogModels: [], providers: [] })
  }
  return buildPanoramaData({
    metrics: b.metrics.models ?? [],
    queues: b.queues ?? [],
    catalogModels: b.catalogModels ?? [],
    providers: b.providers ?? [],
    statsScope: b.metrics.stats_scope,
    statsDate: b.metrics.stats_date,
    sharedProviderWarnings: b.metrics.shared_provider_warnings
  })
})

const isLocalStats = computed(() => data.value.statsScope === 'node_local')
const blockedSubKey = computed(() => {
  const hasNoCap = data.value.summary.noCapacityRejectedTotal > 0
  if (isLocalStats.value) {
    return hasNoCap ? 'qos.panorama.kpi.blockedSubWithNoCapLocal' : 'qos.panorama.kpi.blockedSubLocal'
  }
  return hasNoCap ? 'qos.panorama.kpi.blockedSubWithNoCap' : 'qos.panorama.kpi.blockedSub'
})

const offModelCount = computed(() => data.value.models.filter((m) => m.effective_mode === 'off').length)
const allModelsOff = computed(() => data.value.models.length > 0 && offModelCount.value === data.value.models.length)

watch(
  () => data.value.models.length,
  (count) => {
    if (!userPickedView.value && count > AUTO_MATRIX_THRESHOLD) {
      viewMode.value = 'matrix'
    }
    if (initialQueryModelId && pinned.value?.id === initialQueryModelId && count > 0) {
      if (count > AUTO_MATRIX_THRESHOLD) {
        onlyConnected.value = true
      }
      void nextTick(() => topologyRef.value?.scrollToCard({ type: 'model', id: initialQueryModelId }))
    }
  },
  { immediate: true }
)

const viewOptions = computed(() => [
  { value: 'topology' as const, label: t('qos.panorama.viewTopology') },
  { value: 'matrix' as const, label: t('qos.panorama.viewMatrix') }
])

const hasActiveFilter = computed(() => search.value.trim().length > 0 || hotOnly.value)

const filteredModels = computed<PanoramaModel[]>(() => {
  const q = search.value.trim().toLowerCase()
  const matchedProviders = new Set(
    data.value.providers.filter((p) => !q || p.name.toLowerCase().includes(q)).map((p) => p.account_id)
  )
  return data.value.models.filter((m) => {
    if (hotOnly.value && !m.isHot) return false
    if (!q) return true
    if (m.model_code.toLowerCase().includes(q)) return true
    return m.primarySources.some((s) => matchedProviders.has(s.account_id)) || m.fallbackSources.some((s) => matchedProviders.has(s.account_id))
  })
})

const physicalCapText = computed(() => {
  const s = data.value.summary
  if (s.totalProviderCount === 0) return String(s.totalInflightLogical)
  if (s.physicalCapacity > 0) {
    return s.unlimitedProviderCount > 0 ? `${s.physicalInflight} / ${s.physicalCapacity}+` : `${s.physicalInflight} / ${s.physicalCapacity}`
  }
  return t('qos.panorama.card.inflightInline', { n: s.physicalInflight })
})

const physicalSubText = computed(() => {
  const s = data.value.summary
  if (s.totalProviderCount === 0) {
    return t('qos.summary.capacitySubFallback', { models: s.logicalModelCount })
  }
  if (s.unhealthyProviderCount > 0) {
    return t('qos.panorama.kpi.physicalSubUnhealthy', {
      healthy: s.healthyProviderCount,
      total: s.totalProviderCount,
      unhealthy: s.unhealthyProviderCount,
      models: s.logicalModelCount
    })
  }
  if (s.unlimitedProviderCount > 0) {
    return t('qos.panorama.kpi.physicalSubUnlimited', {
      healthy: s.healthyProviderCount,
      total: s.totalProviderCount,
      unlimited: s.unlimitedProviderCount,
      models: s.logicalModelCount
    })
  }
  return t('qos.panorama.kpi.physicalSub', {
    healthy: s.healthyProviderCount,
    total: s.totalProviderCount,
    models: s.logicalModelCount
  })
})

const pinnedLabel = computed(() => {
  if (!pinned.value) return ''
  if (pinned.value.type === 'queue') {
    return data.value.queues.find((q) => q.queue.id === pinned.value?.id)?.queue.name ?? ''
  }
  if (pinned.value.type === 'model') {
    return data.value.models.find((m) => m.model_id === pinned.value?.id)?.model_code ?? ''
  }
  return data.value.providers.find((p) => p.account_id === pinned.value?.id)?.name ?? ''
})

function onPin(target: PanoramaFocusTarget | null) {
  hovered.value = null
  pinned.value = target
  if (!target) onlyConnected.value = false
}

function clearPin() {
  hovered.value = null
  pinned.value = null
  onlyConnected.value = false
}

function openDetail(target: PanoramaFocusTarget) {
  hovered.value = null
  pinned.value = target
  detailTarget.value = target
  detailOpen.value = true
}

function onDetailSelect(target: PanoramaFocusTarget) {
  hovered.value = null
  pinned.value = target
  detailTarget.value = target
}

function onMatrixInspect(target: PanoramaFocusTarget) {
  hovered.value = null
  detailTarget.value = target
  detailOpen.value = true
}

function onDetailLocate(target: PanoramaFocusTarget) {
  detailOpen.value = false
  userPickedView.value = true
  viewMode.value = 'topology'
  pinned.value = target
  void nextTick(() => {
    topologyRef.value?.scrollToCard(target)
    topologyRef.value?.scheduleDraw()
  })
}

function resetFilters() {
  search.value = ''
  hotOnly.value = false
  onlyConnected.value = false
}

function toggleFullscreen() {
  isFullscreen.value = !isFullscreen.value
  void nextTick(() => topologyRef.value?.scheduleDraw())
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && !e.defaultPrevented && !detailOpen.value && isFullscreen.value) {
    isFullscreen.value = false
    void nextTick(() => topologyRef.value?.scheduleDraw())
  }
}

onMounted(() => {
  void fetchBundle(false)
  window.addEventListener('keydown', onKeydown)
})

onBeforeUnmount(() => {
  seq++
  controller?.abort()
  window.removeEventListener('keydown', onKeydown)
})
</script>

<style scoped>
.pano-refresh-pill {
  display: inline-flex;
  align-items: stretch;
  height: var(--control-height);
  padding: 2px;
  border-radius: var(--border-radius);
  background: var(--segmented-track-bg);
}

.pano-refresh-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0 9px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size);
  line-height: calc(var(--control-height) - 4px);
  color: var(--color-text-secondary);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background-color 0.14s ease,
    color 0.14s ease,
    box-shadow 0.14s ease;
}

.pano-refresh-toggle:hover:not(.is-active) {
  color: var(--color-text);
  background: var(--segmented-item-hover-bg);
}

.pano-refresh-toggle.is-active {
  color: var(--color-text);
  background: var(--segmented-item-selected-bg);
  box-shadow: var(--box-shadow-tertiary);
}

.pano-refresh-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(var(--control-height) - 4px);
  border-radius: var(--border-radius-sm);
  color: var(--icon);
  cursor: pointer;
  transition:
    background-color 0.14s ease,
    color 0.14s ease,
    box-shadow 0.14s ease;
}

.pano-refresh-btn:hover:not(:disabled) {
  color: var(--color-text);
  background: var(--segmented-item-selected-bg);
  box-shadow: var(--box-shadow-tertiary);
}

.pano-refresh-btn:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}

.pano-kpis :deep(.gx-card) {
  padding: 10px 14px;
  gap: 10px;
}

.pano-kpis :deep(.gx-card > span) {
  width: 34px;
  height: 34px;
}

.pano-kpi-btn :deep(.gx-card) {
  transition:
    border-color 0.16s ease,
    background-color 0.16s ease;
}

.pano-kpi-btn:hover :deep(.gx-card) {
  border-color: var(--color-primary-hover);
}

.pano-kpi-active :deep(.gx-card) {
  border-color: var(--color-warning);
  background: var(--color-warning-bg);
}

.pano-filter-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: var(--control-height);
  padding: 0 10px;
  border-radius: var(--border-radius);
  border: 1px solid transparent;
  background: var(--color-fill-tertiary);
  color: var(--color-text);
  font-size: var(--font-size);
  line-height: 20px;
  cursor: pointer;
  transition:
    background-color 0.15s ease,
    border-color 0.15s ease,
    color 0.15s ease;
}

.pano-filter-chip:hover {
  background: var(--bg-hover);
}

.pano-filter-chip.is-active {
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
  color: var(--color-warning-text);
}

.pano-chip-count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9999px;
  background: var(--surface);
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-strong);
}

.pano-chip-count.is-active {
  background: var(--color-warning-border);
  color: var(--color-warning-text);
}

.pano-focus-pill {
  background: var(--color-primary-bg);
  border: 1px solid var(--color-primary-border);
  color: var(--color-link);
}

.pano-pill-action {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 7px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size-sm);
  color: var(--color-link);
  cursor: pointer;
  transition: background-color 0.14s ease, color 0.14s ease;
}

.pano-pill-action:hover {
  background: var(--color-primary-bg-hover);
}

.pano-pill-action.is-active {
  background: var(--color-primary-bg-hover);
  font-weight: var(--font-weight-strong);
}

.pano-pill-action.is-primary {
  background: var(--color-primary);
  color: var(--btn-primary-color);
  font-weight: var(--font-weight-strong);
}

.pano-pill-action.is-primary:hover {
  background: var(--color-primary-hover);
}

.pano-legend-primary {
  display: inline-block;
  width: 16px;
  border-top: 2px solid var(--color-primary);
}

.pano-legend-waiting {
  display: inline-block;
  width: 16px;
  border-top: 2.5px solid var(--color-warning);
}

.pano-legend-fallback {
  display: inline-block;
  width: 16px;
  border-top: 2px dashed var(--color-warning);
}

.pano-legend-cross {
  display: inline-block;
  width: 16px;
  border-top: 2px dotted var(--color-primary-hover);
}

.pano-legend-idle {
  display: inline-block;
  width: 16px;
  border-top: 2px solid var(--color-text-quaternary);
}
</style>
