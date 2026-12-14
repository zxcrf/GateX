<template>
  <Page>
    <div class="mx-auto flex w-full max-w-[1080px] flex-col gap-5">
      <!-- Breadcrumb -->
      <div>
        <RouterLink to="/catalog" class="gx-link inline-flex items-center gap-1 text-body text-fg-muted hover:text-fg" data-test="detail-back-link">
          <GxIcon name="chevronLeft" size="14px" />
          <span>{{ t('models.backToPlaza') }}</span>
        </RouterLink>
      </div>

      <!-- Loading -->
      <div v-if="catalog.loading.value && !catalog.data.value" class="space-y-4" data-test="model-detail-loading">
        <GxSkeleton height="96px" />
        <GxSkeleton height="84px" />
        <GxSkeleton height="240px" />
      </div>

      <!-- Error -->
      <section v-else-if="catalog.error.value" class="rounded-lg border border-border bg-surface" data-test="model-detail-error">
        <TableEmpty :error="catalog.error.value" @retry="catalog.reload" />
      </section>

      <!-- Not Found -->
      <section v-else-if="!model" class="rounded-lg border border-border bg-surface" data-test="model-detail-not-found">
        <GxEmptyState :title="t('models.detailNotFoundTitle')" :description="t('models.detailNotFoundDesc', { code: rawCode })">
          <template #action>
            <RouterLink to="/catalog" class="gx-btn gx-btn-md gx-btn-primary">{{ t('models.backToPlaza') }}</RouterLink>
          </template>
        </GxEmptyState>
      </section>

      <!-- Detail Body -->
      <div v-else class="flex flex-col gap-6" data-test="model-detail-body">
        <!-- Hero Header -->
        <section class="flex flex-col gap-3">
          <div class="flex flex-wrap items-center justify-between gap-4">
            <div class="flex flex-wrap items-center gap-2.5">
              <h2 class="text-xl font-semibold text-fg" data-test="detail-title">{{ model.display_name || model.code }}</h2>
              <GxTag :tone="model.available ? 'success' : 'neutral'" data-test="model-detail-status">
                {{ model.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}
              </GxTag>
              <GxTag :tone="model.access === 'granted' ? 'brand' : 'neutral'" data-test="model-detail-access">
                {{ model.access === 'granted' ? t('models.accessGrantedFull') : t('models.accessAll') }}
              </GxTag>
              <span v-if="model.vendor" class="ml-1 inline-flex items-center gap-1.5 text-body font-medium text-secondary">
                <span class="inline-grid h-5 w-5 shrink-0 place-items-center rounded bg-ink-900 text-caption font-semibold text-white">
                  {{ vendorGlyph(model.vendor, model.display_name || model.code) }}
                </span>
                <span>{{ model.vendor }}</span>
              </span>
            </div>

            <div class="flex items-center gap-2">
              <RouterLink to="/keys" class="gx-btn gx-btn-md gx-btn-default" data-test="model-detail-keys-link">
                <GxIcon name="key" size="14px" />
                <span>{{ t('models.manageKeys') }}</span>
              </RouterLink>
              <RouterLink
                v-if="canTryOnline"
                :to="{ path: '/playground', query: { model: model.code } }"
                class="gx-btn gx-btn-md gx-btn-primary"
                data-test="detail-playground-btn"
              >
                <GxIcon name="message2" size="14px" />
                <span>{{ t('models.tryOnline') }}</span>
              </RouterLink>
              <GxButton
                v-else
                variant="primary"
                disabled
                :title="tryDisabledHint"
                data-test="detail-playground-btn"
              >
                <template #icon><GxIcon name="message2" size="14px" /></template>
                {{ t('models.tryOnline') }}
              </GxButton>
            </div>
          </div>

          <!-- Code & Aliases Chips -->
          <div class="flex flex-wrap items-center gap-2.5">
            <div class="inline-flex items-center gap-1.5 rounded border border-border bg-canvas px-2.5 py-0.5">
              <code class="font-mono text-caption text-fg" data-test="model-detail-code-id">{{ model.code }}</code>
              <CopyButton :value="model.code" :label="t('models.modelCode')" />
            </div>

            <template v-if="model.aliases.length">
              <span class="h-4 w-px bg-border" aria-hidden="true" />
              <div class="flex flex-wrap items-center gap-1.5" data-test="model-detail-aliases">
                <span class="text-caption text-fg-muted">{{ t('models.aliases') }}</span>
                <span
                  v-for="alias in model.aliases"
                  :key="alias"
                  class="inline-flex items-center gap-1 rounded border border-border bg-surface px-2 py-0.5 font-mono text-caption text-fg"
                >
                  <span>{{ alias }}</span>
                  <CopyButton :value="alias" :label="alias" />
                </span>
              </div>
            </template>
          </div>

          <!-- Description -->
          <p v-if="model.description" class="max-w-3xl whitespace-pre-line text-body leading-relaxed text-secondary" data-test="model-detail-desc">
            {{ model.description }}
          </p>
        </section>

        <!-- 5-column KPI Spec Strip -->
        <section class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5" data-test="model-detail-kpis">
          <div class="flex flex-col gap-1 rounded-lg border border-border bg-canvas px-4 py-3">
            <span class="text-caption text-fg-muted">{{ t('models.contextWindow') }}</span>
            <span class="text-base font-semibold tabular-nums text-fg">{{ formatContextWindow(model.context_window) || '-' }}</span>
            <span class="text-caption tabular-nums text-fg-muted">
              {{ model.context_window > 0 ? `${model.context_window.toLocaleString('en-US')} tokens` : '-' }}
            </span>
          </div>
          <div class="flex flex-col gap-1 rounded-lg border border-border bg-canvas px-4 py-3">
            <span class="text-caption text-fg-muted">{{ t('models.compareColType') }}</span>
            <span class="text-base font-semibold text-fg">{{ modelTypeLabel(model.model_type) }}</span>
            <span class="text-caption uppercase text-fg-muted">{{ model.model_type || 'chat' }}</span>
          </div>
          <div class="flex flex-col gap-1 rounded-lg border border-border bg-canvas px-4 py-3">
            <span class="text-caption text-fg-muted">{{ t('models.platform') }}</span>
            <span class="truncate text-base font-semibold text-fg">{{ platformName(model.platform) }}</span>
            <span class="text-caption text-fg-muted">{{ t('models.specPlatformCompat', { platform: platformName(model.platform) }) }}</span>
          </div>
          <div class="flex flex-col gap-1 rounded-lg border border-border bg-canvas px-4 py-3">
            <span class="text-caption text-fg-muted">{{ t('catalogAdmin.col.status') }}</span>
            <span class="text-base font-semibold text-fg">{{ model.access === 'granted' ? t('models.accessGrantedFull') : t('models.accessAll') }}</span>
            <span class="text-caption text-fg-muted">{{ model.access === 'granted' ? t('models.specAccessGrantedHint') : t('models.specAccessPublicHint') }}</span>
          </div>
          <div class="flex flex-col gap-1 rounded-lg border border-border bg-canvas px-4 py-3">
            <span class="text-caption text-fg-muted">{{ t('models.specRateLabel') }}</span>
            <span class="text-base font-semibold tabular-nums text-fg">×{{ model.rate_multiplier }}</span>
            <span class="text-caption text-fg-muted">{{ hasPeakPricing ? t('models.specRateWithPeak') : t('models.specRateStandard') }}</span>
          </div>
        </section>

        <!-- Pricing Table -->
        <section class="space-y-2.5" data-test="model-detail-pricing">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-base font-semibold text-fg">{{ t('models.pricingSectionTitle') }}</h3>
            <span class="text-caption text-fg-muted">{{ t('models.pricingSectionNote') }}</span>
          </div>

          <div class="gx-table-frame bg-surface shadow-card">
            <table class="gx-table tabular-nums">
              <thead>
                <tr>
                  <th class="w-1/3">{{ t('models.pricingColItem') }}</th>
                  <th class="w-1/3">{{ t('models.pricingColPrice') }}</th>
                  <th class="w-1/3">{{ t('models.pricingColUnit') }}</th>
                </tr>
              </thead>
              <tbody>
                <template v-if="isTokenBilling">
                  <tr v-for="row in tokenPriceRows" :key="row.key">
                    <td>{{ row.label }}</td>
                    <td>
                      <template v-if="row.formatted === '0'">
                        <GxTag tone="success">{{ t('models.free') }}</GxTag>
                        <span class="ml-1.5 text-caption text-tertiary">¥0</span>
                      </template>
                      <span v-else-if="row.formatted === '-'" class="text-fg-muted">-</span>
                      <strong v-else class="font-semibold text-fg">¥{{ row.formatted }}</strong>
                    </td>
                    <td class="text-fg-muted">{{ t('models.perMillionTokensShort') }}</td>
                  </tr>
                </template>
                <tr v-else>
                  <td>{{ nonTokenPriceLabel }}</td>
                  <td>
                    <template v-if="nonTokenFormatted === '0'">
                      <GxTag tone="success">{{ t('models.free') }}</GxTag>
                      <span class="ml-1.5 text-caption text-tertiary">¥0</span>
                    </template>
                    <span v-else-if="nonTokenFormatted === '-'" class="text-fg-muted">-</span>
                    <strong v-else class="font-semibold text-fg">¥{{ nonTokenFormatted }}</strong>
                  </td>
                  <td class="text-fg-muted">{{ nonTokenUnitFull }}</td>
                </tr>
              </tbody>
            </table>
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

        <!-- Endpoint Support List -->
        <section class="space-y-2.5" data-test="model-detail-endpoints">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-base font-semibold text-fg">{{ t('models.endpointsSectionTitle') }}</h3>
            <span class="text-caption text-fg-muted">{{ t('models.endpointsSectionNote') }}</span>
          </div>

          <div class="divide-y divide-border overflow-hidden rounded-lg border border-border bg-surface shadow-card">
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

        <!-- Call Examples -->
        <section class="space-y-3" data-test="model-detail-examples">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-base font-semibold text-fg">{{ t('models.callExampleTitle') }}</h3>
            <span class="font-mono text-caption text-fg-muted">{{ t('models.examplesEndpointLabel', { url: resolvedBaseUrl }) }}</span>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="flex flex-wrap items-center gap-3">
              <Segmented v-model="lang" :options="langOptions" :label="t('models.callExampleTitle')" data-test="model-detail-lang" />

              <div class="flex flex-wrap items-center gap-2" data-test="model-detail-key-row">
                <label for="model-detail-key-select" class="gx-form-label !mb-0">{{ t('models.apiKeyLabel') }}</label>
                <GxSelect
                  v-if="activeKeys.length > 0"
                  id="model-detail-key-select"
                  v-model="selectedKeyId"
                  class="w-full sm:w-72"
                  :options="keyOptions"
                  :searchable="activeKeys.length > 8"
                  :aria-label="t('models.apiKeyLabel')"
                  data-test="model-detail-key-select"
                />
                <span v-else-if="keysLoaded && !keysLoading" class="text-caption text-fg-muted" data-test="model-detail-key-empty">
                  {{ t('models.apiKeyEmpty') }} ·
                  <RouterLink to="/keys" class="gx-link" data-test="model-detail-create-key-link">{{ t('models.apiKeyCreateLink') }}</RouterLink>
                </span>
              </div>
            </div>

            <GxButton variant="default" data-test="model-detail-copy-code" @click="copySnippet">
              <template #icon><GxIcon name="copy" size="13px" /></template>
              {{ t('models.copyCode') }}
            </GxButton>
          </div>

          <pre class="overflow-x-auto rounded-lg bg-ink-950 p-4 font-mono text-caption leading-relaxed text-ink-100" data-test="model-detail-code"><code>{{ currentSnippet }}</code></pre>

          <p class="text-caption text-fg-muted" data-test="model-detail-base-url-hint">
            {{
              selectedKey
                ? t('models.apiKeySelectedHint', { url: resolvedBaseUrl, name: decodeEntities(selectedKey.name) })
                : t('models.apiBaseUrlHint', { url: resolvedBaseUrl })
            }}
          </p>
        </section>

        <!-- Same-vendor Sibling Models -->
        <section v-if="siblingModels.length > 0" class="space-y-3" data-test="model-detail-siblings">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="text-base font-semibold text-fg">{{ t('models.siblingsTitle') }}</h3>
            <span class="text-caption text-fg-muted">
              {{ t('models.siblingsNote', { vendor: model.vendor || t('models.otherVendor'), n: siblingModels.length }) }}
            </span>
          </div>
          <div class="grid gap-3.5 sm:grid-cols-2">
            <ModelCard v-for="sib in siblingModels" :key="sib.id" :item="sib" :show-pricing="false" />
          </div>
        </section>
      </div>
    </div>
  </Page>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { listKeys } from '@/api/keys'
import { getOwnCatalog } from '@/api/modelPlaza'
import type { ApiKey } from '@/api/types'
import { GxAlert, GxButton, GxEmptyState, GxSelect, GxSkeleton, GxTag, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { CopyButton, Page, Segmented, TableEmpty, copyText, decodeEntities, maskSecret } from '@/components/house'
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

const activeKeys = ref<ApiKey[]>([])
const keysLoading = ref(false)
const keysLoaded = ref(false)
const selectedKeyId = ref('')
let keysReqSeq = 0

async function loadActiveKeys() {
  const seq = ++keysReqSeq
  keysLoading.value = true
  try {
    const res = await listKeys({ page: 1, page_size: 50, status: 'active' })
    if (seq !== keysReqSeq) return
    activeKeys.value = res.items ?? []
  } catch {
    if (seq !== keysReqSeq) return
    activeKeys.value = []
  } finally {
    if (seq === keysReqSeq) {
      keysLoading.value = false
      keysLoaded.value = true
      if (selectedKeyId.value && !activeKeys.value.some((k) => String(k.id) === selectedKeyId.value)) {
        selectedKeyId.value = ''
      }
    }
  }
}

onMounted(() => {
  void loadActiveKeys()
})

const lang = ref<CallExampleLang>('curl')
watch(rawCode, () => {
  lang.value = 'curl'
})

const selectedKey = computed(() => activeKeys.value.find((k) => String(k.id) === selectedKeyId.value) ?? null)

const keyOptions = computed(() => [
  { value: '', label: t('models.apiKeyPlaceholder') },
  ...activeKeys.value.map((k) => ({
    value: String(k.id),
    label: `${decodeEntities(k.name)} (${maskSecret(k.key)})`
  }))
])

const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt || '-')
const hasPeakPricing = computed(() => (model.value ? peakMaxMultiplier(model.value.prices) > 1 : false))
const isTokenBilling = computed(() => {
  const mode = model.value?.billing_mode
  return !mode || mode === 'token'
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
const nonTokenUnitFull = computed(() => (model.value?.billing_mode === 'image' ? t('models.perImageUnitFull') : t('models.perRequestUnitFull')))
const nonTokenFormatted = computed(() => formatYuanPerRequest(model.value?.prices?.per_request_price, model.value?.rate_multiplier ?? 1))

const endpoints = computed(() => (model.value ? supportedEndpoints(model.value) : []))

const langOptions = computed<Array<{ value: CallExampleLang; label: string }>>(() => [
  { value: 'curl', label: t('models.langCurl') },
  { value: 'python', label: t('models.langPython') },
  { value: 'node', label: t('models.langNode') }
])

// DOM snippet always stays masked; only clipboard writes the real secret key.
const examples = computed(() => {
  const m = model.value
  if (!m) return null
  return buildCallExamples({
    code: m.code,
    platform: m.platform,
    modelType: m.model_type,
    baseUrl: resolvedBaseUrl.value,
    apiKey: selectedKey.value ? maskSecret(selectedKey.value.key) : 'YOUR_API_KEY'
  })
})

const currentSnippet = computed(() => examples.value?.[lang.value] ?? '')

async function copySnippet() {
  const m = model.value
  if (!m) return
  const payload = buildCallExamples({
    code: m.code,
    platform: m.platform,
    modelType: m.model_type,
    baseUrl: resolvedBaseUrl.value,
    apiKey: selectedKey.value ? selectedKey.value.key : 'YOUR_API_KEY'
  })[lang.value]
  if (await copyText(payload)) {
    toast.success(selectedKey.value ? t('models.copiedWithKey') : t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}
</script>
