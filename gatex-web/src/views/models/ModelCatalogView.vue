<template>
  <Page>
    <section v-if="catalog.error.value" class="rounded-lg border border-border bg-surface" data-test="catalog-error">
      <TableEmpty :error="catalog.error.value" @retry="catalog.reload" />
    </section>

    <template v-else>
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-wrap items-center gap-2.5">
          <GxSearchInput v-model="keyword" class="w-full sm:w-72" :placeholder="t('models.searchPlaceholder')" data-test="catalog-search" />
          <GxSelect
            id="catalog-filter-type"
            v-model="selectedType"
            class="w-36"
            :options="typeOptions"
            :searchable="false"
            :aria-label="t('models.allTypes')"
            data-test="catalog-filter-type"
          />
          <GxSelect
            v-if="vendorOptions.length > 1"
            id="catalog-filter-vendor"
            v-model="selectedVendor"
            class="w-36"
            :options="vendorOptions"
            :searchable="false"
            :aria-label="t('models.allVendors')"
            data-test="catalog-filter-vendor"
          />
          <GxSelect
            id="catalog-filter-status"
            v-model="selectedStatus"
            class="w-32"
            :options="statusOptions"
            :searchable="false"
            :aria-label="t('models.allStatus')"
            data-test="catalog-filter-status"
          />
        </div>

        <div class="flex items-center gap-3">
          <span v-if="catalog.data.value" class="text-body text-fg-muted tabular-nums" data-test="catalog-count">
            {{
              hasActiveFilters
                ? t('models.filteredCount', { shown: filtered.length, total: items.length })
                : t('models.totalCount', { n: items.length })
            }}
          </span>
          <RouterLink to="/keys" class="gx-btn gx-btn-sm gx-btn-default" data-test="catalog-keys-link">
            {{ t('models.apiKeysBtn') }}
          </RouterLink>
        </div>
      </div>

      <div v-if="catalog.loading.value && !catalog.data.value" class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4" data-test="catalog-loading">
        <GxSkeleton v-for="i in 4" :key="i" height="220px" />
      </div>

      <section v-else-if="items.length === 0" class="rounded-lg border border-border bg-surface" data-test="catalog-empty">
        <GxEmptyState :title="t('models.emptyCatalogTitle')" :description="t('models.emptyCatalogDesc')" />
      </section>

      <section v-else-if="filtered.length === 0" class="rounded-lg border border-border bg-surface" data-test="catalog-no-match">
        <GxEmptyState :title="t('house.list.noResults')" :description="t('models.noMatchDesc')">
          <template #action>
            <GxButton data-test="catalog-reset-btn" @click="resetFilters">{{ t('models.resetFilter') }}</GxButton>
          </template>
        </GxEmptyState>
      </section>

      <div v-else class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4" data-test="catalog-grid">
        <article
          v-for="item in filtered"
          :key="item.id"
          :data-test="`catalog-card-${item.code}`"
          class="flex flex-col rounded-lg border border-border bg-surface p-4 transition-colors hover:border-brand-500"
        >
          <!-- Title + Model Type -->
          <div class="flex items-start justify-between gap-2">
            <button
              type="button"
              class="min-w-0 flex-1 truncate text-left text-body font-semibold text-fg hover:text-brand-600"
              data-test="card-title"
              @click="openDetail(item)"
            >
              {{ item.display_name || item.code }}
            </button>
            <GxTag v-if="item.model_type" tone="brand" class="shrink-0">{{ modelTypeLabel(item.model_type) }}</GxTag>
          </div>

          <!-- Model Code + Copy -->
          <div class="mt-2 flex items-center gap-1.5" data-test="card-code">
            <span class="shrink-0 text-caption text-fg-muted">{{ t('models.modelCode') }}</span>
            <code class="min-w-0 truncate rounded bg-surface-2 px-1.5 py-0.5 font-mono text-xs text-fg">{{ item.code }}</code>
            <CopyButton :value="item.code" />
          </div>

          <!-- Aliases -->
          <div v-if="item.aliases.length" class="mt-1.5 flex flex-wrap items-center gap-1" data-test="card-aliases">
            <span class="text-caption text-fg-muted">{{ t('models.aliases') }}</span>
            <GxTag v-for="alias in item.aliases" :key="alias">{{ alias }}</GxTag>
          </div>

          <!-- Description -->
          <p v-if="item.description" class="mt-2 line-clamp-2 text-caption text-fg-muted" data-test="card-desc">
            {{ item.description }}
          </p>

          <!-- Metadata chips -->
          <div class="mt-2.5 flex flex-wrap items-center gap-1.5" data-test="card-meta">
            <GxTag v-if="item.vendor" tone="neutral">{{ item.vendor }}</GxTag>
            <GxTag v-if="formatContextWindow(item.context_window)" tone="neutral">{{ formatContextWindow(item.context_window) }}</GxTag>
            <GxTag tone="neutral">{{ platformName(item.platform) }}</GxTag>
          </div>

          <!-- Pricing block -->
          <div class="mt-3 rounded-md border border-border bg-surface-2/60 p-2.5 text-caption" data-test="card-pricing">
            <template v-if="isTokenModel(item)">
              <div class="mb-1.5 flex flex-wrap items-center justify-between gap-1">
                <span class="text-fg-muted">¥ {{ t('models.perMillionUnit') }}</span>
                <div class="flex flex-wrap items-center gap-1">
                  <GxTag v-if="peakMaxMultiplier(item.prices) > 1" tone="warning" data-test="card-peak">
                    {{ t('models.peakBadge', { rate: peakMaxMultiplier(item.prices) }) }}
                  </GxTag>
                  <GxTag v-if="item.rate_multiplier !== 1" tone="neutral" data-test="card-rate">
                    {{ t('models.rate', { rate: item.rate_multiplier }) }}
                  </GxTag>
                </div>
              </div>
              <div class="grid grid-cols-2 gap-x-3 gap-y-1 tabular-nums">
                <div v-for="row in tokenPriceEntries(item)" :key="row.key" class="flex items-center justify-between gap-1">
                  <span class="text-fg-muted">{{ row.label }}</span>
                  <span v-if="row.value === '0'" class="font-medium text-success-600">{{ t('models.free') }}</span>
                  <span v-else-if="row.value === '-'" class="text-fg-muted">-</span>
                  <span v-else class="font-medium text-fg">¥{{ row.value }}</span>
                </div>
              </div>
            </template>

            <div v-else class="flex items-center justify-between gap-2 tabular-nums">
              <span class="text-fg-muted">{{ nonTokenLabel(item.billing_mode) }}</span>
              <span class="flex items-center gap-1.5 font-medium text-fg">
                <template v-if="nonTokenValue(item) === '0'">
                  <span class="text-success-600">{{ t('models.free') }}</span>
                </template>
                <template v-else-if="nonTokenValue(item) === '-'">-</template>
                <template v-else>¥{{ nonTokenValue(item) }} {{ nonTokenUnit(item.billing_mode) }}</template>
              </span>
            </div>
          </div>

          <!-- Footer: status + access + call examples -->
          <div class="mt-auto pt-3">
            <div class="flex items-center justify-between gap-2 border-t border-border pt-3">
              <span class="inline-flex min-w-0 items-center gap-1.5 text-caption text-fg-muted" data-test="card-status">
                <span :class="['h-2 w-2 shrink-0 rounded-full', item.available ? 'bg-success-500' : 'bg-fg-muted/40']" />
                <span class="truncate">
                  {{ item.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}
                  ·
                  <span data-test="card-access">{{ item.access === 'granted' ? t('models.accessGranted') : t('models.accessAll') }}</span>
                </span>
              </span>
              <GxButton size="sm" variant="default" data-test="card-detail-btn" @click="openDetail(item)">
                {{ t('models.callExample') }}
              </GxButton>
            </div>
          </div>
        </article>
      </div>
    </template>

    <ModelDetailDrawer :show="detailOpen" :model="activeModel" :api-base-url="resolvedBaseUrl" @close="detailOpen = false" />
  </Page>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { getOwnCatalog, type CallableModel } from '@/api/modelPlaza'
import { GxButton, GxEmptyState, GxSearchInput, GxSelect, GxSkeleton, GxTag } from '@/components/base'
import { CopyButton, Page, TableEmpty } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useFeaturesStore } from '@/stores/features'
import { platformName } from '../platform/providers/labels'
import ModelDetailDrawer from './ModelDetailDrawer.vue'
import { formatContextWindow, formatYuanPerMillion, formatYuanPerRequest, peakMaxMultiplier, resolveApiBaseUrl } from './callExamples'

const { t, te } = useI18n()
const features = useFeaturesStore()

// Passively read public settings to pick up configured api_base_url without blocking catalog rendering on failure.
void features.ensure().catch(() => undefined)

const catalog = useAsyncResource((signal) => getOwnCatalog(signal))
const items = computed(() => catalog.data.value?.items ?? [])

const resolvedBaseUrl = computed(() => resolveApiBaseUrl(features.apiBaseURL, typeof window !== 'undefined' ? window.location.origin : ''))

const keyword = ref('')
const selectedType = ref('')
const selectedVendor = ref('')
const selectedStatus = ref('')

const detailOpen = ref(false)
const activeModel = ref<CallableModel | null>(null)

const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt)

const typeOptions = computed(() => {
  const unique = [...new Set(items.value.map((m) => m.model_type).filter(Boolean))].sort((a, b) => a.localeCompare(b))
  return [{ value: '', label: t('models.allTypes') }, ...unique.map((v) => ({ value: v, label: modelTypeLabel(v) }))]
})

const vendorOptions = computed(() => {
  const unique = [...new Set(items.value.map((m) => m.vendor).filter(Boolean))].sort((a, b) => a.localeCompare(b))
  return [{ value: '', label: t('models.allVendors') }, ...unique.map((v) => ({ value: v, label: v }))]
})

const statusOptions = computed(() => [
  { value: '', label: t('models.allStatus') },
  { value: 'available', label: t('models.statusAvailable') },
  { value: 'unavailable', label: t('models.statusUnavailable') }
])

const hasActiveFilters = computed(
  () => keyword.value.trim() !== '' || selectedType.value !== '' || selectedVendor.value !== '' || selectedStatus.value !== ''
)

const filtered = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  return items.value.filter((item) => {
    if (selectedType.value && item.model_type !== selectedType.value) return false
    if (selectedVendor.value && item.vendor !== selectedVendor.value) return false
    if (selectedStatus.value === 'available' && !item.available) return false
    if (selectedStatus.value === 'unavailable' && item.available) return false
    if (!q) return true
    const haystack = [item.display_name, item.code, item.vendor, item.description, ...item.aliases]
    return haystack.some((text) => text && text.toLowerCase().includes(q))
  })
})

function resetFilters() {
  keyword.value = ''
  selectedType.value = ''
  selectedVendor.value = ''
  selectedStatus.value = ''
}

function openDetail(item: CallableModel) {
  activeModel.value = item
  detailOpen.value = true
}

const isTokenModel = (item: CallableModel) => !item.billing_mode || item.billing_mode === 'token'

function tokenPriceEntries(item: CallableModel) {
  const p = item.prices
  const r = item.rate_multiplier
  return [
    { key: 'input', label: t('models.priceInput'), value: formatYuanPerMillion(p?.input_price, r) },
    { key: 'output', label: t('models.priceOutput'), value: formatYuanPerMillion(p?.output_price, r) },
    { key: 'cache_read', label: t('models.priceCacheRead'), value: formatYuanPerMillion(p?.cache_read_price, r) },
    { key: 'cache_write', label: t('models.priceCacheWrite'), value: formatYuanPerMillion(p?.cache_write_price, r) }
  ]
}

const nonTokenLabel = (mode: string) => {
  if (mode === 'image') return t('models.perImageLabel')
  if (mode === 'video') return t('models.perVideoLabel')
  return t('models.perRequestLabel')
}

const nonTokenUnit = (mode: string) => (mode === 'image' ? t('models.perImageUnit') : t('models.perRequestUnit'))

const nonTokenValue = (item: CallableModel) => formatYuanPerRequest(item.prices?.per_request_price, item.rate_multiplier)
</script>
