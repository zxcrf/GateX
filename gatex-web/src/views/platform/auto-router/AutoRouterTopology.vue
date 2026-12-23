<template>
  <div ref="rootRef" class="relative" data-test="ar-topology">
    <AutoRouterTopologyConnectors :width="size.width" :height="size.height" :paths="paths" />

    <div class="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1fr)_104px_minmax(0,1.35fr)]">
      <!-- Left: level-1 entries -->
      <div class="min-w-0">
        <AutoRouterProfiles
          :profiles="profiles"
          :config="config"
          :focus-id="focusId"
          :max-profiles="maxProfiles"
          @focus="emit('focus', $event)"
          @create="emit('create')"
          @edit="emit('edit', $event)"
          @toggle="(id, enabled) => emit('toggle', id, enabled)"
          @delete="emit('delete', $event)"
          @switch-shadow="emit('switch-shadow', $event)"
          @switch-active="emit('switch-active', $event)"
          @reset-follow="emit('reset-follow', $event)"
        />
      </div>

      <!-- Middle: the SVG channel (the connectors overlay the whole topology) -->
      <div class="hidden lg:block" aria-hidden="true"></div>

      <!-- Right: shadow fallback target + three tier pools -->
      <div class="min-w-0 space-y-3">
        <div class="flex items-start justify-between gap-3">
          <div class="min-w-0">
            <h3 class="gx-card-title">{{ t('autoRouter.topology.poolsTitle') }}</h3>
            <p class="gx-card-subtitle">{{ t('autoRouter.topology.poolsSubtitle') }}</p>
          </div>
        </div>

        <section
          v-if="focusState === 'shadow'"
          data-anchor="shadow"
          data-test="ar-shadow-card"
          class="space-y-3 rounded-lg bg-warning-50 p-3 ring-1 ring-warning-400"
        >
          <div class="flex flex-wrap items-start justify-between gap-2">
            <div class="min-w-0">
              <h4 class="text-body font-medium text-fg">{{ t('autoRouter.topology.shadowCardTitle') }}</h4>
              <p class="text-caption text-fg-muted">{{ t('autoRouter.topology.shadowCardHint') }}</p>
            </div>
            <GxTag v-if="shadowChain.effective" tone="warning" data-test="ar-shadow-effective">
              {{ t('autoRouter.topology.shadowChainCurrent', { model: shadowChain.effective }) }}
            </GxTag>
          </div>

          <div class="space-y-1.5 rounded-md border border-warning-200 bg-surface p-2.5 text-caption" data-test="ar-shadow-chain">
            <p class="font-medium text-fg">{{ t('autoRouter.topology.shadowChainTitle') }}</p>
            <div :class="['flex items-baseline gap-2', shadowChain.activeStep === 1 ? 'font-medium text-fg' : 'text-fg-muted']">
              <span :class="['inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[11px] tabular-nums', shadowChain.activeStep === 1 ? 'bg-warning-500 text-white' : 'bg-surface-2 text-fg-muted']">1</span>
              <span class="min-w-0 break-all">
                {{ t('autoRouter.topology.shadowChainOwn') }}：
                <code v-if="shadowChain.own.length" class="font-mono">{{ shadowChain.own.join(' → ') }}</code>
                <template v-else>{{ t('autoRouter.topology.shadowChainUnset') }}</template>
              </span>
            </div>
            <div :class="['flex items-baseline gap-2', shadowChain.activeStep === 2 ? 'font-medium text-fg' : 'text-fg-muted']">
              <span :class="['inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[11px] tabular-nums', shadowChain.activeStep === 2 ? 'bg-warning-500 text-white' : 'bg-surface-2 text-fg-muted']">2</span>
              <span class="min-w-0 break-all">
                {{ t('autoRouter.topology.shadowChainGlobal') }}：
                <code v-if="shadowChain.global.length" class="font-mono">{{ shadowChain.global.join(' → ') }}</code>
                <template v-else>{{ t('autoRouter.topology.shadowChainUnset') }}</template>
              </span>
            </div>
            <div :class="['flex items-baseline gap-2', shadowChain.activeStep === 3 ? 'font-medium text-fg' : 'text-fg-muted']">
              <span :class="['inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[11px] tabular-nums', shadowChain.activeStep === 3 ? 'bg-warning-500 text-white' : 'bg-surface-2 text-fg-muted']">3</span>
              <span class="min-w-0 break-all">
                {{ t('autoRouter.topology.shadowChainBaseline') }}：
                <code class="font-mono">{{ shadowChain.baseline[0] || '—' }}</code>
              </span>
            </div>
          </div>

          <div class="flex flex-wrap items-center gap-2">
            <GxButton size="sm" data-test="ar-shadow-local-toggle" @click="localFallbackOpen = !localFallbackOpen">
              {{ showLocalFallback ? t('autoRouter.topology.shadowLocalToggleClose') : t('autoRouter.topology.shadowLocalToggleOpen') }}
            </GxButton>
            <GxButton variant="primary" size="sm" data-test="ar-shadow-switch-active" @click="emit('switch-active', focusedProfile)">
              {{ t('autoRouter.topology.shadowCardSwitchActive') }}
            </GxButton>
          </div>

          <div v-if="showLocalFallback" class="space-y-1 border-t border-warning-200 pt-2.5">
            <span class="gx-form-label">{{ t('autoRouter.topology.shadowCardFallback') }}</span>
            <OrderedModelPicker
              :model-value="shadowFallbacks ?? []"
              :options="fallbackOptions"
              :placeholder="t('autoRouter.topology.shadowCardFallbackPlaceholder')"
              :empty-label="t('autoRouter.topology.shadowCardOwnEmpty')"
              data-test="ar-shadow-fallback"
              @update:model-value="setFallbacks"
            />
            <p v-if="fallbackError" class="gx-form-error" data-test="ar-shadow-fallback-error">{{ fallbackError }}</p>
            <!-- The entry's list is tried first; the global list is only read here, never copied into it. -->
            <p class="text-caption text-fg-muted" data-test="ar-shadow-inherited">
              {{ inheritedText }}
            </p>
            <p class="text-caption text-fg-muted" data-test="ar-shadow-baseline">
              {{ t('autoRouter.topology.shadowCardBaseline') }}
            </p>
          </div>

          <div class="rounded-md bg-surface p-2" data-test="ar-shadow-observe-summary">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <p class="text-caption text-fg-muted" data-test="ar-shadow-observe-summary-text">
                <template v-if="shadowError && !focusedShadowStats">{{ t('autoRouter.shadowObserve.summaryError') }}</template>
                <template v-else-if="shadowLoading && !focusedShadowStats">{{ t('autoRouter.shadowObserve.summaryLoading') }}</template>
                <template v-else>{{ shadowSummaryText }}</template>
              </p>
              <GxButton variant="text" size="sm" data-test="ar-shadow-summary-open" @click="emit('open-shadow-observe', focusedProfile.model_name)">
                {{ t('autoRouter.shadowObserve.viewResults') }}
              </GxButton>
            </div>
          </div>
        </section>

        <TierPoolsPanel
          :pools="config.tier_pools"
          :overrides="focusedProfile.tier_overrides ?? {}"
          :catalog="catalog"
          :hit-tiers="isPreviewMode ? previewHitTiers : hitTiers"
          :preview-mode="isPreviewMode"
          :dimmed="false"
          :shadow-mode="focusState === 'shadow'"
          :override-tiers="overrideTiers"
          @update:pools="emit('update:pools', $event)"
          @update:override="(tier, models) => emit('update:override', tier, models)"
          @clear-override="emit('clear-override', $event)"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AutoRouterConfig, CatalogModel, Profile, ShadowStats, Tier } from '@/api/autoRouter'
import { GxButton, GxTag } from '@/components/base'
import AutoRouterProfiles from './AutoRouterProfiles.vue'
import AutoRouterTopologyConnectors, { type ConnectorPath } from './AutoRouterTopologyConnectors.vue'
import OrderedModelPicker from './OrderedModelPicker.vue'
import TierPoolsPanel from './TierPoolsPanel.vue'
import { catalogLabel } from './catalog'

/**
 * 主舞台：左列一级路由（对外入口）+ 中间原生 SVG 连线 + 右列二级路由（影子兜底目标 + 三档模型池）。
 * 只绘制当前聚焦入口的连线，避免多入口交叉；锚点坐标在聚焦/模式/档位/模型/尺寸变化后重算。
 */
const props = defineProps<{
  profiles: Profile[]
  /** The draft with the effective global mode (force_off folded into off). */
  config: AutoRouterConfig
  catalog: CatalogModel[]
  focusId: string
  focusState: 'off' | 'disabled' | 'active' | 'shadow'
  hitTiers: Tier[]
  /** Structural hit tiers kept visible as dashed preview wires when off/disabled. */
  previewHitTiers: Tier[]
  /** The focused entry's own shadow fallbacks, in order (the editable list). */
  shadowFallbacks: string[]
  /** The global shadow fallbacks, shown as inherited context and never copied into the entry. */
  globalFallbacks: string[]
  /** Tiers where the focused entry has a local tier_overrides pool. */
  overrideTiers: Tier[]
  maxProfiles: number
  /** Toggling the advanced panel moves the topology: re-measure after it. */
  advancedOpen: boolean
  /** The shadow observation aggregate across all profiles (cluster Redis or instance fallback). */
  shadowStats: ShadowStats | null
  shadowLoading: boolean
  shadowError: string
}>()

const emit = defineEmits<{
  (e: 'focus', id: string): void
  (e: 'create'): void
  (e: 'edit', profile: Profile): void
  (e: 'toggle', id: string, enabled: boolean): void
  (e: 'delete', id: string): void
  (e: 'switch-shadow', profile: Profile): void
  (e: 'switch-active', profile: Profile): void
  (e: 'reset-follow', id: string): void
  (e: 'update:pools', pools: Partial<Record<Tier, string[]>>): void
  (e: 'update:override', tier: Tier, models: string[]): void
  (e: 'clear-override', tier: Tier): void
  (e: 'update:fallbacks', value: string[]): void
  (e: 'open-shadow-observe', profile?: string): void
}>()

const { t } = useI18n()

const rootRef = ref<HTMLElement | null>(null)
const size = reactive({ width: 0, height: 0 })
const paths = ref<ConnectorPath[]>([])

const focusedProfile = computed<Profile>(() => props.profiles.find((p) => p.id === props.focusId) ?? props.profiles[0] ?? ({} as Profile))

const focusedShadowStats = computed(() => {
  const name = focusedProfile.value.model_name
  return props.shadowStats?.profiles.find((p) => p.profile === name) ?? null
})

const shadowSummaryText = computed(() => {
  const s = focusedShadowStats.value
  const total = s?.total ?? 0
  const tiers = s?.tier_counts ?? {}
  const pct = (n: number): number => (total > 0 ? Math.round((n / total) * 100) : 0)
  return t('autoRouter.shadowObserve.summaryBar', {
    total,
    eco: pct(tiers.eco ?? 0),
    balanced: pct(tiers.balanced ?? 0),
    quality: pct(tiers.quality ?? 0),
    degraded: s?.degraded_count ?? 0
  })
})

const isPreviewMode = computed(() => props.focusState === 'off' || props.focusState === 'disabled')
const localFallbackOpen = ref(false)
watch(() => props.focusId, () => {
  localFallbackOpen.value = false
})

const shadowChain = computed(() => {
  const own = (props.shadowFallbacks ?? []).map((s) => s.trim()).filter(Boolean)
  const global = (props.globalFallbacks ?? []).map((s) => s.trim()).filter(Boolean)
  const baseline: string[] = []
  const overrides = focusedProfile.value.tier_overrides ?? {}
  for (const tier of ['quality', 'balanced', 'eco'] as const) {
    const pool = (overrides[tier]?.length ?? 0) > 0 ? overrides[tier]! : (props.config.tier_pools[tier] ?? [])
    for (const code of pool) {
      if (code && !baseline.includes(code)) baseline.push(code)
    }
  }
  const activeStep = own.length ? 1 : global.length ? 2 : 3
  const effective = own[0] || global[0] || baseline[0] || ''
  return { own, global, baseline, activeStep, effective }
})

const showLocalFallback = computed(
  () => localFallbackOpen.value || (props.shadowFallbacks?.length ?? 0) > 0 || !!fallbackError.value
)

const fallbackOptions = computed(() =>
  props.catalog.filter((m) => m.code !== 'auto' && !m.code.startsWith('auto:')).map((m) => ({ value: m.code, label: catalogLabel(m) }))
)

/** The global list the entry would inherit when its own list is empty. */
const inheritedText = computed(() => {
  const list = (props.globalFallbacks ?? []).join('，')
  return list ? t('autoRouter.topology.shadowCardInherited', { list }) : t('autoRouter.topology.shadowCardInheritedEmpty')
})

const fallbackError = computed(() => {
  if (props.focusState !== 'shadow') return ''
  // An empty list is valid: the router then falls back to the tier baseline pool.
  const auto = (props.shadowFallbacks ?? []).some((code) => {
    const value = String(code ?? '').trim()
    return value === 'auto' || value.startsWith('auto:')
  })
  if (auto) return t('autoRouter.topology.shadowCardFallbackAuto')
  return ''
})

function setFallbacks(value: string[]): void {
  emit('update:fallbacks', value)
}

/** A cubic bezier from the entry's right edge to the target's left edge. */
function bezier(x1: number, y1: number, x2: number, y2: number): string {
  const dx = Math.max(24, Math.abs(x2 - x1) * 0.5)
  return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`
}

function anchorPoint(rootRect: DOMRect, el: Element, side: 'left' | 'right'): { x: number; y: number } {
  const r = el.getBoundingClientRect()
  return {
    x: (side === 'right' ? r.right : r.left) - rootRect.left,
    y: r.top + r.height / 2 - rootRect.top
  }
}

function measure(): void {
  const root = rootRef.value
  if (!root) return
  size.width = root.clientWidth
  size.height = root.clientHeight
  const rootRect = root.getBoundingClientRect()
  const next: ConnectorPath[] = []

  const entryEl = root.querySelector(`[data-anchor="entry-${props.focusId}"]`)
  if (!entryEl) {
    paths.value = next
    return
  }
  const from = anchorPoint(rootRect, entryEl, 'right')

  if (isPreviewMode.value) {
    for (const tier of props.previewHitTiers) {
      const tierEl = root.querySelector(`[data-anchor="tier-${tier}"]`)
      if (!tierEl) continue
      const to = anchorPoint(rootRect, tierEl, 'left')
      next.push({
        key: `preview-${tier}`,
        kind: 'preview',
        d: bezier(from.x, from.y, to.x, to.y)
      })
    }
    paths.value = next
    return
  }

  for (const tier of props.hitTiers) {
    const tierEl = root.querySelector(`[data-anchor="tier-${tier}"]`)
    if (!tierEl) continue
    const to = anchorPoint(rootRect, tierEl, 'left')
    next.push({
      key: `${props.focusState === 'shadow' ? 'shadow-log' : 'active'}-${tier}`,
      kind: props.focusState === 'shadow' ? 'shadow-log' : 'active',
      d: bezier(from.x, from.y, to.x, to.y)
    })
  }

  if (props.focusState === 'shadow') {
    const shadowEl = root.querySelector('[data-anchor="shadow"]')
    if (shadowEl) {
      const to = anchorPoint(rootRect, shadowEl, 'left')
      next.push({ key: 'shadow-forward', kind: 'shadow-forward', d: bezier(from.x, from.y, to.x, to.y) })
    }
  }

  paths.value = next
}

let raf = 0
let disposed = false
function scheduleMeasure(): void {
  if (disposed) return
  void nextTick(() => {
    // A nextTick queued just before unmount must not measure a detached tree.
    if (disposed) return
    // Measure once after the DOM update, then again on the next frame so a
    // layout that settles a tick later (fonts, wrapping) is picked up too.
    measure()
    if (typeof requestAnimationFrame === 'function') {
      cancelAnimationFrame(raf)
      raf = requestAnimationFrame(measure)
    }
  })
}

let observer: ResizeObserver | null = null

watch(
  () =>
    [
      props.focusId,
      props.focusState,
      props.hitTiers.join(','),
      props.previewHitTiers.join(','),
      (props.shadowFallbacks ?? []).join(','),
      (props.globalFallbacks ?? []).join(','),
      showLocalFallback.value,
      props.advancedOpen,
      props.profiles.length
    ] as const,
  scheduleMeasure
)
watch(
  () => [props.config.tier_pools, props.profiles] as const,
  scheduleMeasure,
  { deep: true }
)

onMounted(() => {
  scheduleMeasure()
  if (typeof ResizeObserver !== 'undefined' && rootRef.value) {
    observer = new ResizeObserver(scheduleMeasure)
    observer.observe(rootRef.value)
  }
  window.addEventListener('resize', scheduleMeasure)
})

onBeforeUnmount(() => {
  disposed = true
  observer?.disconnect()
  observer = null
  window.removeEventListener('resize', scheduleMeasure)
  if (typeof cancelAnimationFrame === 'function') cancelAnimationFrame(raf)
})
</script>
