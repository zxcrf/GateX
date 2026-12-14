<template>
  <Page class="min-h-full bg-canvas">
    <div class="mx-auto flex w-full max-w-[1080px] flex-col gap-5">
      <!-- Breadcrumb -->
      <div>
        <RouterLink to="/catalog" class="gx-link inline-flex items-center gap-1 text-body text-fg-muted hover:text-fg" data-test="detail-back-link">
          <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <polyline points="15 18 9 12 15 6" />
          </svg>
          <span>{{ t('models.backToPlaza') }}</span>
        </RouterLink>
      </div>

      <!-- Loading -->
      <div v-if="catalog.loading.value && !catalog.data.value" class="space-y-4" data-test="model-detail-loading">
        <GxSkeleton height="180px" />
        <GxSkeleton height="140px" />
        <GxSkeleton height="240px" />
      </div>

      <!-- Error -->
      <section v-else-if="catalog.error.value" class="rounded-[10px] border border-border bg-surface shadow-card" data-test="model-detail-error">
        <TableEmpty :error="catalog.error.value" @retry="catalog.reload" />
      </section>

      <!-- Not Found -->
      <section v-else-if="!model" class="rounded-[10px] border border-border bg-surface shadow-card" data-test="model-detail-not-found">
        <GxEmptyState :title="t('models.detailNotFoundTitle')" :description="t('models.detailNotFoundDesc', { code: rawCode })">
          <template #action>
            <RouterLink to="/catalog" class="inline-flex h-8 items-center gap-1.5 rounded-[7px] bg-brand-500 px-3.5 text-body font-medium text-white shadow-card hover:bg-brand-600">
              {{ t('models.backToPlaza') }}
            </RouterLink>
          </template>
        </GxEmptyState>
      </section>

      <!-- Detail Body -->
      <div v-else class="flex flex-col gap-5" data-test="model-detail-body">
        <!-- Hero & Identity Card -->
        <section class="space-y-4 rounded-[10px] border border-border bg-surface p-5 shadow-card">
          <div class="flex flex-wrap items-start justify-between gap-4">
            <div class="flex min-w-0 items-center gap-3">
              <span
                :class="[
                  'grid h-10 w-10 shrink-0 place-items-center rounded-[8px] text-base font-bold',
                  vendorBadgeClass(model.vendor, model.display_name || model.code)
                ]"
                data-test="detail-vendor-badge"
              >
                {{ vendorGlyph(model.vendor, model.display_name || model.code) }}
              </span>
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-2">
                  <h2 class="text-lg font-semibold text-fg" data-test="detail-title">{{ model.display_name || model.code }}</h2>
                  <span
                    :class="[
                      'inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-caption font-medium',
                      model.available ? 'bg-success-50 text-success-600' : 'bg-ink-100 text-fg-muted'
                    ]"
                    data-test="model-detail-status"
                  >
                    <span :class="['h-1.5 w-1.5 rounded-full', model.available ? 'bg-success-500' : 'bg-ink-400']" />
                    <span>{{ model.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}</span>
                  </span>
                  <span
                    :class="[
                      'rounded-full px-2 py-0.5 text-caption font-medium',
                      model.access === 'granted' ? 'bg-brand-50 text-brand-600' : 'bg-ink-100 text-secondary'
                    ]"
                    data-test="model-detail-access"
                  >
                    {{ model.access === 'granted' ? t('models.accessGrantedFull') : t('models.accessAll') }}
                  </span>
                </div>
                <p class="mt-0.5 text-caption text-fg-muted">{{ heroSubtitle }}</p>
              </div>
            </div>

            <div class="flex shrink-0 items-center gap-2">
              <RouterLink
                to="/keys"
                class="inline-flex h-8 items-center gap-1.5 rounded-[7px] border border-border bg-surface px-3 text-body font-medium text-ink-700 shadow-card transition-colors hover:border-border-strong hover:text-fg"
                data-test="model-detail-keys-link"
              >
                <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <circle cx="7.5" cy="15.5" r="4.5" />
                  <path d="m21 2-9.6 9.6" />
                  <path d="m15.5 7.5 3 3L22 7l-3-3" />
                </svg>
                <span>{{ t('models.manageKeys') }}</span>
              </RouterLink>
              <RouterLink
                v-if="canTryOnline"
                :to="{ path: '/playground', query: { model: model.code } }"
                class="inline-flex h-8 items-center gap-1.5 rounded-[7px] bg-brand-500 px-3.5 text-body font-medium text-white shadow-card transition-colors hover:bg-brand-600"
                data-test="detail-playground-btn"
              >
                <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
                </svg>
                <span>{{ t('models.tryOnline') }}</span>
              </RouterLink>
              <button
                v-else
                type="button"
                disabled
                class="inline-flex h-8 cursor-not-allowed items-center gap-1.5 rounded-[7px] border border-border bg-ink-100 px-3.5 text-body font-medium text-ink-400"
                :title="tryDisabledHint"
                data-test="detail-playground-btn"
              >
                <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
                </svg>
                <span>{{ t('models.tryOnline') }}</span>
              </button>
            </div>
          </div>

          <!-- Unified Code & Aliases Box -->
          <div class="space-y-2 rounded-[9px] border border-border bg-canvas px-3.5 py-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex min-w-0 items-center gap-2.5">
                <span class="w-16 shrink-0 text-caption text-fg-muted">{{ t('models.modelCode') }}</span>
                <code class="break-all font-mono text-emphasis font-semibold text-fg" data-test="model-detail-code-id">{{ model.code }}</code>
              </div>
              <button
                type="button"
                :class="[
                  'inline-flex h-7 items-center gap-1.5 rounded-[6px] border px-2.5 text-caption font-medium transition-colors',
                  copiedCodeId
                    ? 'border-border bg-success-50 text-success-600'
                    : 'border-border bg-surface text-ink-700 hover:border-border-strong hover:text-fg'
                ]"
                data-test="model-detail-copy-code-id"
                @click="copyModelCode"
              >
                <svg v-if="copiedCodeId" class="h-3 w-3 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
                <svg v-else class="h-3 w-3 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <rect x="9" y="9" width="13" height="13" rx="2" />
                  <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                </svg>
                <span>{{ copiedCodeId ? t('models.copiedShort') : t('models.copyCodeId') }}</span>
              </button>
            </div>

            <div v-if="model.aliases.length" class="flex flex-wrap items-center gap-2" data-test="model-detail-aliases">
              <span class="w-16 shrink-0 text-caption text-fg-muted">{{ t('models.aliases') }}</span>
              <span
                v-for="alias in model.aliases"
                :key="alias"
                class="inline-flex items-center gap-1.5 rounded-[6px] border border-border bg-surface px-2 py-0.5 font-mono text-caption text-ink-800"
              >
                <span>{{ alias }}</span>
                <button
                  type="button"
                  :aria-label="alias"
                  class="inline-flex items-center text-fg-muted transition-colors hover:text-brand-600"
                  @click="copyAlias(alias)"
                >
                  <svg v-if="copiedAlias === alias" class="h-[11px] w-[11px] text-success-600" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <polyline points="20 6 9 17 4 12" />
                  </svg>
                  <svg v-else class="h-[11px] w-[11px]" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <rect x="9" y="9" width="13" height="13" rx="2" />
                    <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                  </svg>
                </button>
              </span>
            </div>
          </div>

          <!-- 5-Tile Spec Strip -->
          <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-5" data-test="model-detail-kpis">
            <div class="rounded-[8px] bg-canvas px-3.5 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('models.vendorLabel') }}</div>
              <div class="mt-0.5 truncate text-emphasis font-semibold text-fg">{{ model.vendor || '-' }}</div>
            </div>
            <div class="rounded-[8px] bg-canvas px-3.5 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('models.contextWindow') }}</div>
              <div class="mt-0.5 text-emphasis font-semibold tabular-nums text-fg">{{ formatContextWindow(model.context_window) || '-' }}</div>
              <div v-if="model.context_window > 0" class="text-caption tabular-nums text-fg-muted">
                {{ model.context_window.toLocaleString('en-US') }} tokens
              </div>
            </div>
            <div class="rounded-[8px] bg-canvas px-3.5 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('models.platform') }}</div>
              <div class="mt-0.5 truncate text-emphasis font-semibold text-fg">{{ platformName(model.platform) }}</div>
            </div>
            <div class="rounded-[8px] bg-canvas px-3.5 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('models.compareColType') }}</div>
              <div class="mt-0.5 text-emphasis font-semibold text-fg">{{ modelTypeLabel(model.model_type) }}</div>
            </div>
            <div class="rounded-[8px] bg-canvas px-3.5 py-2.5">
              <div class="text-caption text-fg-muted">{{ t('models.specRateLabel') }}</div>
              <div class="mt-0.5 text-emphasis font-semibold tabular-nums text-fg">×{{ model.rate_multiplier }}</div>
              <div class="text-caption text-fg-muted">{{ hasPeakPricing ? t('models.specRateWithPeak') : t('models.specRateStandard') }}</div>
            </div>
          </div>

          <!-- Description -->
          <p v-if="model.description" class="max-w-3xl whitespace-pre-line text-body leading-relaxed text-secondary" data-test="model-detail-desc">
            {{ model.description }}
          </p>
        </section>

        <!-- 4-Cell Pricing Tray Card -->
        <section class="space-y-3 rounded-[10px] border border-border bg-surface p-5 shadow-card" data-test="model-detail-pricing">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-emphasis font-semibold text-fg">{{ t('models.pricingTitle') }}</h3>
            <span class="text-caption text-fg-muted">{{ pricingUnitHeader }}</span>
          </div>

          <div v-if="isTokenBilling" class="grid grid-cols-2 gap-2 rounded-[9px] bg-canvas p-2 tabular-nums sm:grid-cols-4">
            <div v-for="row in tokenPriceRows" :key="row.key" class="rounded-[7px] border border-border bg-surface px-3.5 py-3">
              <div class="text-caption text-fg-muted">{{ row.label }}</div>
              <div class="mt-1 flex items-center gap-1.5 text-base font-semibold text-fg">
                <template v-if="row.formatted === '0'">
                  <span class="rounded-[4px] bg-success-50 px-1.5 py-0.5 text-caption font-semibold text-success-600">{{ t('models.free') }}</span>
                  <span class="text-caption font-normal text-tertiary">¥0</span>
                </template>
                <span v-else-if="row.formatted === '-'" class="text-fg-muted">-</span>
                <span v-else>¥{{ row.formatted }}</span>
              </div>
            </div>
          </div>

          <div v-else class="rounded-[9px] bg-canvas p-2 tabular-nums">
            <div class="flex items-center justify-between rounded-[7px] border border-border bg-surface px-4 py-3">
              <span class="text-body text-secondary">{{ nonTokenPriceLabel }}</span>
              <span class="flex items-center gap-1.5 text-base font-semibold text-fg">
                <template v-if="nonTokenFormatted === '0'">
                  <span class="rounded-[4px] bg-success-50 px-1.5 py-0.5 text-caption font-semibold text-success-600">{{ t('models.free') }}</span>
                  <span class="text-caption font-normal text-tertiary">¥0</span>
                </template>
                <span v-else-if="nonTokenFormatted === '-'" class="text-fg-muted">-</span>
                <span v-else>¥{{ nonTokenFormatted }} <span class="text-caption font-normal text-fg-muted">{{ nonTokenUnitShort }}</span></span>
              </span>
            </div>
          </div>

          <GxAlert v-if="model.prices?.time_pricing?.periods?.length" type="warning" data-test="model-detail-time-pricing">
            <div class="space-y-0.5 text-caption">
              <p v-for="(period, idx) in model.prices.time_pricing.periods" :key="idx">
                {{
                  t(model.prices.time_pricing.weekdays_only ? 'models.timeWeekdays' : 'models.time', {
                    start: period.start_time,
                    end: period.end_time,
                    rate: period.multiplier,
                    tz: model.prices.time_pricing.timezone
                  })
                }}
              </p>
            </div>
          </GxAlert>
        </section>

        <!-- Integrated Dark Terminal Code Panel (Placeholder API Key Only) -->
        <section class="space-y-3 rounded-[10px] border border-border bg-surface p-5 shadow-card" data-test="model-detail-examples">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-emphasis font-semibold text-fg">{{ t('models.callExampleQuickTitle') }}</h3>
            <span class="font-mono text-caption text-fg-muted">{{ t('models.examplesEndpointLabel', { url: resolvedBaseUrl }) }}</span>
          </div>

          <div class="overflow-hidden rounded-[10px] border border-ink-800 bg-ink-950 shadow-popover">
            <div class="flex flex-wrap items-center justify-between gap-2 border-b border-ink-800 bg-ink-900 px-3 py-2">
              <div class="flex items-center gap-1" role="tablist" :aria-label="t('models.callExampleTitle')" data-test="model-detail-lang">
                <button
                  v-for="opt in langOptions"
                  :key="opt.value"
                  type="button"
                  role="tab"
                  :aria-selected="lang === opt.value"
                  :class="[
                    'rounded-[6px] px-2.5 py-1 text-caption font-medium transition-colors',
                    lang === opt.value ? 'bg-ink-800 text-white' : 'text-ink-300 hover:bg-ink-800 hover:text-white'
                  ]"
                  @click="lang = opt.value"
                >
                  {{ opt.label }}
                </button>
              </div>

              <button
                type="button"
                :class="[
                  'inline-flex h-7 items-center gap-1.5 rounded-[6px] px-2.5 text-caption font-medium text-white transition-colors',
                  copiedSnippet ? 'bg-success-500' : 'bg-brand-500 hover:bg-brand-600'
                ]"
                data-test="model-detail-copy-code"
                @click="copySnippet"
              >
                <svg v-if="copiedSnippet" class="h-3 w-3 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
                <svg v-else class="h-3 w-3 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <rect x="9" y="9" width="13" height="13" rx="2" />
                  <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                </svg>
                <span>{{ copiedSnippet ? t('models.copiedShort') : t('models.copyCode') }}</span>
              </button>
            </div>

            <pre class="overflow-x-auto p-4 font-mono text-caption leading-relaxed text-ink-100" data-test="model-detail-code"><code><span v-for="(tok, idx) in highlightedTokens" :key="idx" :class="tok.cls">{{ tok.text }}</span></code></pre>
          </div>

          <p class="flex items-center gap-1.5 text-caption text-fg-muted" data-test="model-detail-base-url-hint">
            <svg class="h-3.5 w-3.5 shrink-0 text-brand-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <circle cx="12" cy="12" r="10" />
              <line x1="12" y1="16" x2="12" y2="12" />
              <line x1="12" y1="8" x2="12.01" y2="8" />
            </svg>
            <span>{{ t('models.apiBaseUrlHint', { url: resolvedBaseUrl }) }}</span>
          </p>
        </section>

        <!-- Endpoint Support List -->
        <section class="space-y-3 rounded-[10px] border border-border bg-surface p-5 shadow-card" data-test="model-detail-endpoints">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-emphasis font-semibold text-fg">{{ t('models.endpointsSectionTitle') }}</h3>
            <span class="text-caption text-fg-muted">{{ t('models.endpointsSectionNote') }}</span>
          </div>

          <div class="divide-y divide-border overflow-hidden rounded-[8px] border border-border bg-surface">
            <div v-for="ep in endpoints" :key="ep.path" class="flex flex-wrap items-center justify-between gap-3 px-4 py-2.5">
              <div class="flex min-w-0 flex-wrap items-center gap-3">
                <GxTag :tone="ep.supported ? 'brand' : 'neutral'" class="w-12 justify-center font-mono">
                  {{ ep.method }}
                </GxTag>
                <code :class="['min-w-[190px] font-mono text-caption', ep.supported ? 'text-fg' : 'text-fg-muted']">{{ ep.path }}</code>
                <span class="text-body text-fg-muted">{{ t(ep.descKey) }}</span>
              </div>
              <GxTag :tone="ep.supported ? 'success' : 'neutral'">
                {{ ep.supported ? t('models.endpointSupported') : t('models.endpointUnsupported') }}
              </GxTag>
            </div>
          </div>
        </section>

        <!-- Same-vendor Sibling Models -->
        <section v-if="siblingModels.length > 0" class="space-y-3" data-test="model-detail-siblings">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-emphasis font-semibold text-fg">{{ t('models.siblingsTitle') }}</h3>
            <span class="text-caption text-fg-muted">
              {{ t('models.siblingsNote', { vendor: model.vendor || t('models.otherVendor'), n: siblingModels.length }) }}
            </span>
          </div>
          <div class="grid gap-3.5 sm:grid-cols-2">
            <ModelCard v-for="sib in siblingModels" :key="sib.id" :item="sib" :show-pricing="false" :show-actions="false" />
          </div>
        </section>
      </div>
    </div>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { getOwnCatalog } from '@/api/modelPlaza'
import { GxAlert, GxEmptyState, GxSkeleton, GxTag, useToast } from '@/components/base'
import { Page, TableEmpty, copyText } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useFeaturesStore } from '@/stores/features'
import { platformName } from '../platform/providers/labels'
import ModelCard from './ModelCard.vue'
import {
  buildCallExamples,
  formatContextWindow,
  formatYuanPerMillion,
  formatYuanPerRequest,
  modelPlaygroundMode,
  peakMaxMultiplier,
  resolveApiBaseUrl,
  supportedEndpoints,
  tokenizeCodeSnippet,
  vendorBadgeClass,
  vendorGlyph,
  type CallExampleLang
} from './callExamples'

const { t, te } = useI18n()
const route = useRoute()
const toast = useToast()
const features = useFeaturesStore()

void features.ensure().catch(() => undefined)

const catalog = useAsyncResource((signal) => getOwnCatalog(signal))
const items = computed(() => catalog.data.value?.items ?? [])
const resolvedBaseUrl = computed(() => resolveApiBaseUrl(features.apiBaseURL, typeof window !== 'undefined' ? window.location.origin : ''))

const rawCode = computed(() => {
  const param = route.params.code
  const raw = Array.isArray(param) ? param.join('/') : String(param ?? '')
  try {
    return decodeURIComponent(raw)
  } catch {
    return raw
  }
})

const model = computed(() => {
  const target = rawCode.value
  if (!target) return null
  return items.value.find((m) => m.code === target) ?? items.value.find((m) => m.aliases.includes(target)) ?? null
})

const siblingModels = computed(() => {
  const cur = model.value
  if (!cur) return []
  return items.value.filter((m) => m.id !== cur.id && m.vendor.trim() === cur.vendor.trim()).slice(0, 4)
})

const playgroundMode = computed(() => (model.value ? modelPlaygroundMode(model.value) : null))
const canTryOnline = computed(() => Boolean(model.value?.available && playgroundMode.value))
const tryDisabledHint = computed(() => {
  if (!model.value) return ''
  if (!model.value.available) return t('models.tryUnavailableHint')
  return t('models.tryUnsupportedHint')
})

const lang = ref<CallExampleLang>('curl')
watch(rawCode, () => {
  lang.value = 'curl'
})

const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt || '-')
const heroSubtitle = computed(() => {
  const m = model.value
  if (!m) return ''
  const parts = [m.vendor, modelTypeLabel(m.model_type), m.platform ? t('models.specPlatformCompat', { platform: platformName(m.platform) }) : '']
  return parts.filter(Boolean).join(' · ')
})

const hasPeakPricing = computed(() => (model.value ? peakMaxMultiplier(model.value.prices) > 1 : false))
const isTokenBilling = computed(() => {
  const mode = model.value?.billing_mode
  return !mode || mode === 'token'
})

const pricingUnitHeader = computed(() => {
  if (isTokenBilling.value) return t('models.pricingSectionUnitToken')
  if (model.value?.billing_mode === 'image') return t('models.pricingSectionUnitImage')
  return t('models.pricingSectionUnitRequest')
})

const tokenPriceRows = computed(() => {
  const m = model.value
  const p = m?.prices
  const r = m?.rate_multiplier ?? 1
  return [
    { key: 'input', label: t('models.priceInput'), formatted: formatYuanPerMillion(p?.input_price, r) },
    { key: 'output', label: t('models.priceOutput'), formatted: formatYuanPerMillion(p?.output_price, r) },
    { key: 'cache_read', label: t('models.priceCacheRead'), formatted: formatYuanPerMillion(p?.cache_read_price, r) },
    { key: 'cache_write', label: t('models.priceCacheWrite'), formatted: formatYuanPerMillion(p?.cache_write_price, r) }
  ]
})

const nonTokenPriceLabel = computed(() => {
  const mode = model.value?.billing_mode
  if (mode === 'image') return t('models.perImageLabel')
  if (mode === 'video') return t('models.perVideoLabel')
  return t('models.perRequestLabel')
})
const nonTokenUnitShort = computed(() => (model.value?.billing_mode === 'image' ? t('models.perImageUnit') : t('models.perRequestUnit')))
const nonTokenFormatted = computed(() => formatYuanPerRequest(model.value?.prices?.per_request_price, model.value?.rate_multiplier ?? 1))

const endpoints = computed(() => (model.value ? supportedEndpoints(model.value) : []))

const langOptions = computed<Array<{ value: CallExampleLang; label: string }>>(() => [
  { value: 'curl', label: t('models.langCurl') },
  { value: 'python', label: t('models.langPython') },
  { value: 'node', label: t('models.langNode') }
])

const examples = computed(() => {
  const m = model.value
  if (!m) return null
  return buildCallExamples({
    code: m.code,
    platform: m.platform,
    modelType: m.model_type,
    baseUrl: resolvedBaseUrl.value,
    apiKey: 'YOUR_API_KEY'
  })
})

const currentSnippet = computed(() => examples.value?.[lang.value] ?? '')
const highlightedTokens = computed(() => tokenizeCodeSnippet(currentSnippet.value, lang.value))

const copiedCodeId = ref(false)
const copiedAlias = ref('')
const copiedSnippet = ref(false)
let codeTimer: ReturnType<typeof setTimeout> | undefined
let aliasTimer: ReturnType<typeof setTimeout> | undefined
let snippetTimer: ReturnType<typeof setTimeout> | undefined

async function copyModelCode() {
  if (!model.value) return
  if (await copyText(model.value.code)) {
    copiedCodeId.value = true
    clearTimeout(codeTimer)
    codeTimer = setTimeout(() => {
      copiedCodeId.value = false
    }, 1500)
    toast.success(t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}

async function copyAlias(alias: string) {
  if (await copyText(alias)) {
    copiedAlias.value = alias
    clearTimeout(aliasTimer)
    aliasTimer = setTimeout(() => {
      copiedAlias.value = ''
    }, 1500)
    toast.success(t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}

async function copySnippet() {
  const payload = currentSnippet.value
  if (!payload) return
  if (await copyText(payload)) {
    copiedSnippet.value = true
    clearTimeout(snippetTimer)
    snippetTimer = setTimeout(() => {
      copiedSnippet.value = false
    }, 1500)
    toast.success(t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}

onBeforeUnmount(() => {
  clearTimeout(codeTimer)
  clearTimeout(aliasTimer)
  clearTimeout(snippetTimer)
})
</script>
