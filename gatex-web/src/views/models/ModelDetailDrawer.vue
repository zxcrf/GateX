<template>
  <GxDrawer :show="show" :title="model ? (model.display_name || model.code) : ''" :width="680" @close="emit('close')">
    <div v-if="model" class="space-y-5" data-test="model-detail-body">
      <!-- Identity Strip: Vendor Badge + Status/Access Pills + Protocol Summary -->
      <div class="flex items-start gap-3">
        <span
          :class="[
            'grid h-10 w-10 shrink-0 place-items-center rounded-[8px] text-base font-bold',
            vendorBadgeClass(model.vendor, model.display_name || model.code)
          ]"
        >
          {{ vendorGlyph(model.vendor, model.display_name || model.code) }}
        </span>
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-2">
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
          <p class="mt-1 text-caption text-fg-muted">{{ headerSubtitle }}</p>
        </div>
      </div>

      <!-- Unified Code & Aliases Card -->
      <div class="space-y-2 rounded-[9px] border border-border bg-canvas px-3.5 py-3">
        <div class="flex items-center justify-between gap-2">
          <div class="flex min-w-0 items-center gap-2.5">
            <span class="w-16 shrink-0 text-caption text-fg-muted">{{ t('models.modelCode') }}</span>
            <code class="break-all font-mono text-emphasis font-semibold text-fg" data-test="model-detail-code-id">{{ model.code }}</code>
          </div>
          <button
            type="button"
            :class="[
              'inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[6px] border px-2.5 text-caption font-medium transition-colors',
              copiedCodeId
                ? 'border-border bg-success-50 text-success-600'
                : 'border-border bg-surface text-ink-700 hover:border-border-strong hover:text-fg'
            ]"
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

        <div v-if="model.aliases.length" class="flex flex-wrap items-center gap-1.5" data-test="model-detail-aliases">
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

      <!-- 4-Tile Metadata Grid -->
      <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
        <div class="rounded-[8px] bg-canvas px-3 py-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.vendorLabel') }}</p>
          <p class="mt-0.5 truncate text-emphasis font-semibold text-fg">{{ model.vendor || '-' }}</p>
        </div>
        <div class="rounded-[8px] bg-canvas px-3 py-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.contextWindow') }}</p>
          <p class="mt-0.5 tabular-nums text-emphasis font-semibold text-fg">{{ formatContextWindow(model.context_window) || '-' }}</p>
        </div>
        <div class="rounded-[8px] bg-canvas px-3 py-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.platform') }}</p>
          <p class="mt-0.5 truncate text-emphasis font-semibold text-fg">{{ platformName(model.platform) }}</p>
        </div>
        <div class="rounded-[8px] bg-canvas px-3 py-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.compareColType') }}</p>
          <p class="mt-0.5 truncate text-emphasis font-semibold text-fg">{{ modelTypeLabel(model.model_type) }}</p>
        </div>
      </div>

      <!-- Description -->
      <p v-if="model.description" class="whitespace-pre-line text-body leading-relaxed text-secondary">
        {{ model.description }}
      </p>

      <!-- 4-Cell Pricing Tray -->
      <section class="space-y-2.5" data-test="model-detail-pricing">
        <div class="flex flex-wrap items-baseline justify-between gap-2">
          <div class="flex items-center gap-2">
            <h4 class="text-emphasis font-semibold text-fg">{{ t('models.pricingTitle') }}</h4>
            <GxTag v-if="model.rate_multiplier !== 1" tone="neutral" data-test="model-detail-rate">
              {{ t('models.rate', { rate: model.rate_multiplier }) }}
            </GxTag>
          </div>
          <span class="text-caption text-fg-muted">{{ pricingUnitHeader }}</span>
        </div>

        <template v-if="isTokenBilling">
          <div class="grid grid-cols-2 gap-2 rounded-[9px] bg-canvas p-2 tabular-nums sm:grid-cols-4">
            <div v-for="item in tokenPriceRows" :key="item.key" class="rounded-[7px] border border-border bg-surface p-2.5">
              <p class="text-caption text-fg-muted">{{ item.label }}</p>
              <p class="mt-1 flex items-center gap-1.5 text-emphasis font-semibold text-fg">
                <template v-if="item.formatted === '0'">
                  <span class="rounded-[4px] bg-success-50 px-1.5 py-0.5 text-caption font-semibold text-success-600">{{ t('models.free') }}</span>
                  <span class="text-caption font-normal text-tertiary">¥0</span>
                </template>
                <span v-else-if="item.formatted === '-'" class="text-fg-muted">-</span>
                <span v-else>¥{{ item.formatted }}</span>
              </p>
            </div>
          </div>
          <div v-if="model.prices?.time_pricing?.periods?.length" class="space-y-1 text-caption text-fg-muted">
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
        </template>

        <div v-else class="rounded-[9px] bg-canvas p-2 tabular-nums">
          <div class="flex items-center justify-between rounded-[7px] border border-border bg-surface px-3 py-2.5">
            <span class="text-caption text-fg-muted">{{ nonTokenPriceLabel }}</span>
            <span class="flex items-center gap-1.5 text-emphasis font-semibold text-fg">
              <template v-if="nonTokenFormatted === '0'">
                <span class="rounded-[4px] bg-success-50 px-1.5 py-0.5 text-caption font-semibold text-success-600">{{ t('models.free') }}</span>
                <span class="text-caption font-normal text-tertiary">¥0</span>
              </template>
              <span v-else-if="nonTokenFormatted === '-'" class="text-fg-muted">-</span>
              <span v-else>¥{{ nonTokenFormatted }} <span class="text-caption font-normal text-fg-muted">{{ nonTokenUnit }}</span></span>
            </span>
          </div>
        </div>
      </section>

      <!-- Integrated Dark Terminal Code Block (Placeholder API Key Only) -->
      <section class="space-y-2.5" data-test="model-detail-examples">
        <div class="flex flex-wrap items-baseline justify-between gap-2">
          <h4 class="text-emphasis font-semibold text-fg">{{ t('models.callExampleQuickTitle') }}</h4>
          <span class="font-mono text-caption text-fg-muted">{{ t('models.examplesEndpointLabel', { url: apiBaseUrl }) }}</span>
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

          <pre class="overflow-x-auto p-3.5 font-mono text-caption leading-relaxed text-ink-100" data-test="model-detail-code"><code><span v-for="(tok, idx) in highlightedTokens" :key="idx" :class="tok.cls">{{ tok.text }}</span></code></pre>
        </div>

        <p class="flex items-center gap-1.5 text-caption text-fg-muted" data-test="model-detail-base-url-hint">
          <svg class="h-3.5 w-3.5 shrink-0 text-brand-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="10" />
            <line x1="12" y1="16" x2="12" y2="12" />
            <line x1="12" y1="8" x2="12.01" y2="8" />
          </svg>
          <span>{{ t('models.apiBaseUrlHint', { url: apiBaseUrl }) }}</span>
        </p>
      </section>
    </div>

    <template #footer>
      <RouterLink
        to="/keys"
        class="inline-flex h-8 items-center gap-1.5 rounded-[7px] bg-brand-500 px-3 text-body font-medium text-white shadow-card transition-colors hover:bg-brand-600"
        data-test="model-detail-keys-link"
      >
        <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <circle cx="7.5" cy="15.5" r="4.5" />
          <path d="m21 2-9.6 9.6" />
          <path d="m15.5 7.5 3 3L22 7l-3-3" />
        </svg>
        <span>{{ t('models.manageKeys') }}</span>
      </RouterLink>
      <button
        type="button"
        class="inline-flex h-8 items-center rounded-[7px] border border-border bg-surface px-3 text-body font-medium text-ink-700 transition-colors hover:border-border-strong hover:text-fg"
        @click="emit('close')"
      >
        {{ t('models.close') }}
      </button>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import type { CallableModel } from '@/api/modelPlaza'
import { GxDrawer, GxTag, useToast } from '@/components/base'
import { copyText } from '@/components/house'
import { platformName } from '../platform/providers/labels'
import {
  buildCallExamples,
  formatContextWindow,
  formatYuanPerMillion,
  formatYuanPerRequest,
  tokenizeCodeSnippet,
  vendorBadgeClass,
  vendorGlyph,
  type CallExampleLang
} from './callExamples'

const props = defineProps<{
  show: boolean
  model: CallableModel | null
  apiBaseUrl: string
}>()

const emit = defineEmits<{ (e: 'close'): void }>()

const { t, te } = useI18n()
const toast = useToast()
const lang = ref<CallExampleLang>('curl')

watch(
  [() => props.show, () => props.model?.code],
  ([show]) => {
    if (show) lang.value = 'curl'
  }
)

const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt || '-')

const headerSubtitle = computed(() => {
  const m = props.model
  if (!m) return ''
  const parts = [m.vendor, modelTypeLabel(m.model_type), m.platform ? t('models.specPlatformCompat', { platform: platformName(m.platform) }) : '']
  return parts.filter(Boolean).join(' · ')
})

const isTokenBilling = computed(() => {
  const mode = props.model?.billing_mode
  return !mode || mode === 'token'
})

const pricingUnitHeader = computed(() => {
  if (isTokenBilling.value) return t('models.pricingSectionUnitToken')
  if (props.model?.billing_mode === 'image') return t('models.pricingSectionUnitImage')
  return t('models.pricingSectionUnitRequest')
})

const tokenPriceRows = computed(() => {
  const m = props.model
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
  const mode = props.model?.billing_mode
  if (mode === 'image') return t('models.perImageLabel')
  if (mode === 'video') return t('models.perVideoLabel')
  return t('models.perRequestLabel')
})

const nonTokenUnit = computed(() => (props.model?.billing_mode === 'image' ? t('models.perImageUnit') : t('models.perRequestUnit')))
const nonTokenFormatted = computed(() => formatYuanPerRequest(props.model?.prices?.per_request_price, props.model?.rate_multiplier ?? 1))

const langOptions = computed<Array<{ value: CallExampleLang; label: string }>>(() => [
  { value: 'curl', label: t('models.langCurl') },
  { value: 'python', label: t('models.langPython') },
  { value: 'node', label: t('models.langNode') }
])

const examples = computed(() => {
  const m = props.model
  if (!m) return null
  return buildCallExamples({
    code: m.code,
    platform: m.platform,
    modelType: m.model_type,
    baseUrl: props.apiBaseUrl,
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
  if (!props.model) return
  if (await copyText(props.model.code)) {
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
