<template>
  <GxDrawer :show="show" :title="model ? (model.display_name || model.code) : ''" :width="680" @close="emit('close')">
    <div v-if="model" class="space-y-5" data-test="model-detail-body">
      <!-- Header tags: model type, protocol platform, live availability, access scope -->
      <div class="flex flex-wrap items-center gap-2">
        <GxTag v-if="model.model_type" tone="brand">{{ modelTypeLabel(model.model_type) }}</GxTag>
        <GxTag tone="neutral">{{ platformName(model.platform) }}</GxTag>
        <span class="inline-flex items-center gap-1.5 text-caption text-fg-muted" data-test="model-detail-status">
          <span :class="['h-2 w-2 rounded-full', model.available ? 'bg-success-500' : 'bg-fg-muted/40']" />
          {{ model.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}
        </span>
        <GxTag :tone="model.access === 'granted' ? 'brand' : 'neutral'" data-test="model-detail-access">
          {{ model.access === 'granted' ? t('models.accessGrantedFull') : t('models.accessAll') }}
        </GxTag>
      </div>

      <!-- Model code & aliases -->
      <div class="space-y-2.5">
        <div class="flex items-center justify-between gap-2 rounded-lg border border-border bg-surface-2 px-3 py-2">
          <div class="min-w-0 flex items-center gap-2">
            <span class="shrink-0 text-caption text-fg-muted">{{ t('models.modelCode') }}</span>
            <code class="font-mono text-sm text-fg break-all" data-test="model-detail-code-id">{{ model.code }}</code>
          </div>
          <CopyButton :value="model.code" />
        </div>

        <div v-if="model.aliases.length" class="flex flex-wrap items-center gap-1.5" data-test="model-detail-aliases">
          <span class="text-caption text-fg-muted">{{ t('models.aliases') }}</span>
          <span
            v-for="alias in model.aliases"
            :key="alias"
            class="inline-flex items-center gap-1 rounded border border-border bg-surface-2 pl-2 pr-0.5 py-0.5 font-mono text-xs text-fg"
          >
            <span>{{ alias }}</span>
            <CopyButton :value="alias" />
          </span>
        </div>
      </div>

      <!-- Metadata grid -->
      <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <div class="rounded-lg border border-border bg-surface-2/60 p-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.vendor') }}</p>
          <p class="mt-0.5 truncate text-body font-medium text-fg">{{ model.vendor || '-' }}</p>
        </div>
        <div class="rounded-lg border border-border bg-surface-2/60 p-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.contextWindow') }}</p>
          <p class="mt-0.5 tabular-nums text-body font-medium text-fg">{{ formatContextWindow(model.context_window) || '-' }}</p>
        </div>
        <div class="rounded-lg border border-border bg-surface-2/60 p-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.platform') }}</p>
          <p class="mt-0.5 truncate text-body font-medium text-fg">{{ platformName(model.platform) }}</p>
        </div>
        <div class="rounded-lg border border-border bg-surface-2/60 p-2.5">
          <p class="text-caption text-fg-muted">{{ t('models.serviceStatus') }}</p>
          <p class="mt-0.5 text-body font-medium text-fg">{{ model.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}</p>
        </div>
      </div>

      <!-- Description -->
      <div v-if="model.description" class="space-y-1">
        <h4 class="text-caption font-medium text-fg-muted">{{ t('models.description') }}</h4>
        <p class="whitespace-pre-line text-body text-fg-muted">{{ model.description }}</p>
      </div>

      <!-- Pricing card -->
      <section class="space-y-3 rounded-lg border border-border bg-surface-2/60 p-3.5" data-test="model-detail-pricing">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-baseline gap-2">
            <h4 class="text-body font-medium text-fg">{{ t('models.pricingTitle') }}</h4>
            <span v-if="isTokenBilling" class="text-caption text-fg-muted">¥ {{ t('models.perMillionUnit') }}</span>
          </div>
          <GxTag v-if="model.rate_multiplier !== 1" tone="neutral" data-test="model-detail-rate">
            {{ t('models.rate', { rate: model.rate_multiplier }) }}
          </GxTag>
        </div>

        <template v-if="isTokenBilling">
          <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
            <div v-for="item in tokenPriceRows" :key="item.key" class="rounded-md border border-border bg-surface p-2.5">
              <p class="text-caption text-fg-muted">{{ item.label }}</p>
              <p class="mt-1 flex items-center gap-1.5 text-body font-medium tabular-nums text-fg">
                <template v-if="item.formatted === '0'">
                  <GxTag tone="success">{{ t('models.free') }}</GxTag>
                  <span class="text-caption font-normal text-fg-muted">¥0</span>
                </template>
                <template v-else-if="item.formatted === '-'">-</template>
                <template v-else>¥{{ item.formatted }}</template>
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

        <div v-else class="flex items-center justify-between rounded-md border border-border bg-surface px-3 py-2.5">
          <span class="text-caption text-fg-muted">{{ nonTokenPriceLabel }}</span>
          <span class="flex items-center gap-1.5 text-body font-medium tabular-nums text-fg">
            <template v-if="nonTokenFormatted === '0'">
              <GxTag tone="success">{{ t('models.free') }}</GxTag>
              <span class="text-caption font-normal text-fg-muted">¥0</span>
            </template>
            <template v-else-if="nonTokenFormatted === '-'">-</template>
            <template v-else>¥{{ nonTokenFormatted }} {{ nonTokenUnit }}</template>
          </span>
        </div>
      </section>

      <!-- Call examples -->
      <section class="space-y-2.5" data-test="model-detail-examples">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex flex-wrap items-center gap-2.5">
            <h4 class="text-body font-medium text-fg">{{ t('models.callExampleTitle') }}</h4>
            <Segmented v-model="lang" :options="langOptions" :label="t('models.callExampleTitle')" data-test="model-detail-lang" />
          </div>
          <GxButton size="sm" variant="default" data-test="model-detail-copy-code" @click="copySnippet">
            {{ t('models.copyCode') }}
          </GxButton>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-2" data-test="model-detail-key-row">
          <div class="flex flex-wrap items-center gap-2">
            <label for="model-detail-key-select" class="text-caption text-fg-muted">{{ t('models.apiKeyLabel') }}</label>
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

        <pre class="overflow-x-auto rounded-lg border border-border bg-surface-2 p-3 font-mono text-xs leading-relaxed text-fg" data-test="model-detail-code"><code>{{ currentSnippet }}</code></pre>

        <p class="text-caption text-fg-muted" data-test="model-detail-base-url-hint">
          {{
            selectedKey
              ? t('models.apiKeySelectedHint', { url: apiBaseUrl, name: decodeEntities(selectedKey.name) })
              : t('models.apiBaseUrlHint', { url: apiBaseUrl })
          }}
        </p>
      </section>
    </div>

    <template #footer>
      <RouterLink to="/keys" class="gx-btn gx-btn-md gx-btn-primary" data-test="model-detail-keys-link">
        {{ t('models.manageKeys') }}
      </RouterLink>
      <GxButton variant="default" @click="emit('close')">{{ t('models.close') }}</GxButton>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { listKeys } from '@/api/keys'
import type { CallableModel } from '@/api/modelPlaza'
import type { ApiKey } from '@/api/types'
import { GxButton, GxDrawer, GxSelect, GxTag, useToast } from '@/components/base'
import { CopyButton, Segmented, copyText, decodeEntities, maskSecret } from '@/components/house'
import { platformName } from '../platform/providers/labels'
import { buildCallExamples, formatContextWindow, formatYuanPerMillion, formatYuanPerRequest, type CallExampleLang } from './callExamples'

const props = defineProps<{
  show: boolean
  model: CallableModel | null
  apiBaseUrl: string
}>()

const emit = defineEmits<{ (e: 'close'): void }>()

const { t, te } = useI18n()
const toast = useToast()
const lang = ref<CallExampleLang>('curl')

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

watch(
  [() => props.show, () => props.model?.code],
  ([show], [prevShow]) => {
    if (show) {
      lang.value = 'curl'
      if (!prevShow || !keysLoaded.value) void loadActiveKeys()
    }
  }
)

const selectedKey = computed(() => activeKeys.value.find((k) => String(k.id) === selectedKeyId.value) ?? null)

const keyOptions = computed(() => [
  { value: '', label: t('models.apiKeyPlaceholder') },
  ...activeKeys.value.map((k) => ({
    value: String(k.id),
    label: `${decodeEntities(k.name)} (${maskSecret(k.key)})`
  }))
])

const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt)

const isTokenBilling = computed(() => {
  const mode = props.model?.billing_mode
  return !mode || mode === 'token'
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

// Screen display always keeps selected keys masked to avoid plaintext exposure in the DOM.
const examples = computed(() => {
  const m = props.model
  if (!m) return null
  return buildCallExamples({
    code: m.code,
    platform: m.platform,
    modelType: m.model_type,
    baseUrl: props.apiBaseUrl,
    apiKey: selectedKey.value ? maskSecret(selectedKey.value.key) : 'YOUR_API_KEY'
  })
})

const currentSnippet = computed(() => examples.value?.[lang.value] ?? '')

async function copySnippet() {
  const m = props.model
  if (!m) return
  const payload = buildCallExamples({
    code: m.code,
    platform: m.platform,
    modelType: m.model_type,
    baseUrl: props.apiBaseUrl,
    apiKey: selectedKey.value ? selectedKey.value.key : 'YOUR_API_KEY'
  })[lang.value]
  if (await copyText(payload)) {
    toast.success(selectedKey.value ? t('models.copiedWithKey') : t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}
</script>
