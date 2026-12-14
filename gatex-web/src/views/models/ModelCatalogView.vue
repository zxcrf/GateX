<template>
  <Page class="min-h-full bg-canvas">
    <section v-if="catalog.error.value" class="rounded-[10px] border border-border bg-surface shadow-card" data-test="catalog-error">
      <TableEmpty :error="catalog.error.value" @retry="catalog.reload" />
    </section>

    <template v-else>
      <!-- Top Status Pill & Real View Switcher / Quick Links -->
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-wrap items-center gap-2.5">
          <span
            v-if="catalog.data.value"
            class="inline-flex items-center gap-2 rounded-full border border-border bg-surface px-3 py-1 text-caption tabular-nums text-secondary shadow-card"
            data-test="catalog-count"
          >
            <span class="h-1.5 w-1.5 rounded-full bg-success-500" />
            <span>
              {{
                hasActiveFilters
                  ? t('models.filteredCount', { shown: filtered.length, total: items.length })
                  : t('models.summaryCounts', { total: items.length, available: availableCount })
              }}
            </span>
          </span>
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <!-- Segmented View Switcher: Cards | Comparison Table -->
          <div
            class="inline-flex items-center rounded-[7px] border border-border bg-ink-100 p-[2px]"
            role="group"
            :aria-label="t('models.viewModeLabel')"
            data-test="catalog-view-switch"
          >
            <button
              type="button"
              :aria-pressed="viewMode === 'cards'"
              :class="[
                'inline-flex h-[26px] items-center gap-1.5 rounded-[5px] px-2.5 text-caption font-medium transition-all',
                viewMode === 'cards' ? 'bg-surface text-fg shadow-card' : 'text-secondary hover:text-fg'
              ]"
              data-test="view-switch-cards"
              @click="viewMode = 'cards'"
            >
              <svg class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <rect x="3" y="3" width="7" height="7" rx="1" />
                <rect x="14" y="3" width="7" height="7" rx="1" />
                <rect x="3" y="14" width="7" height="7" rx="1" />
                <rect x="14" y="14" width="7" height="7" rx="1" />
              </svg>
              <span>{{ t('models.viewCards') }}</span>
            </button>
            <button
              type="button"
              :aria-pressed="viewMode === 'table'"
              :class="[
                'inline-flex h-[26px] items-center gap-1.5 rounded-[5px] px-2.5 text-caption font-medium transition-all',
                viewMode === 'table' ? 'bg-surface text-fg shadow-card' : 'text-secondary hover:text-fg'
              ]"
              data-test="view-switch-table"
              @click="viewMode = 'table'"
            >
              <svg class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <line x1="3" y1="6" x2="21" y2="6" />
                <line x1="3" y1="12" x2="21" y2="12" />
                <line x1="3" y1="18" x2="21" y2="18" />
              </svg>
              <span>{{ t('models.viewTable') }}</span>
            </button>
          </div>

          <RouterLink
            to="/keys"
            class="inline-flex h-8 items-center gap-1.5 rounded-[7px] border border-border bg-surface px-3 text-body font-medium text-ink-700 shadow-card transition-colors hover:border-border-strong hover:text-fg"
            data-test="catalog-keys-link"
          >
            <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <circle cx="7.5" cy="15.5" r="4.5" />
              <path d="m21 2-9.6 9.6" />
              <path d="m15.5 7.5 3 3L22 7l-3-3" />
            </svg>
            <span>{{ t('models.apiKeysBtn') }}</span>
          </RouterLink>
          <RouterLink
            to="/playground"
            class="inline-flex h-8 items-center gap-1.5 rounded-[7px] bg-brand-500 px-3 text-body font-medium text-white shadow-card transition-colors hover:bg-brand-600"
            data-test="catalog-playground-link"
          >
            <svg class="h-3.5 w-3.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
            </svg>
            <span>{{ t('models.playgroundBtn') }}</span>
          </RouterLink>
        </div>
      </div>

      <!-- Integrated Category + Search Filter Bar Card -->
      <div class="flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-border bg-surface px-4 shadow-card">
        <div class="flex flex-wrap items-stretch gap-5" role="tablist" :aria-label="t('models.allTypes')" data-test="catalog-type-pills">
          <button
            v-for="pill in typePills"
            :key="pill.value || 'all'"
            type="button"
            role="tab"
            :aria-selected="selectedType === pill.value"
            :data-test="`catalog-type-${pill.value || 'all'}`"
            :class="[
              'relative inline-flex h-12 items-center gap-1.5 px-0.5 text-body transition-colors',
              selectedType === pill.value ? 'font-semibold text-brand-600' : 'font-medium text-fg-muted hover:text-fg'
            ]"
            @click="selectedType = pill.value"
          >
            <span>{{ pill.label }}</span>
            <span
              :class="[
                'rounded-full px-1.5 py-0.5 text-caption tabular-nums leading-none',
                selectedType === pill.value ? 'bg-brand-50 text-brand-600' : 'bg-ink-100 text-fg-muted'
              ]"
            >
              {{ pill.count }}
            </span>
            <span v-if="selectedType === pill.value" class="absolute inset-x-0 bottom-0 h-0.5 rounded-t bg-brand-500" aria-hidden="true" />
          </button>
        </div>

        <div class="flex flex-wrap items-center gap-2 py-2">
          <GxSearchInput
            v-model="keyword"
            class="w-full sm:w-64"
            :placeholder="t('models.searchPlaceholder')"
            data-test="catalog-search"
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
        </div>
      </div>

      <!-- Loading -->
      <div v-if="catalog.loading.value && !catalog.data.value" class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3" data-test="catalog-loading">
        <GxSkeleton v-for="i in 6" :key="i" height="232px" />
      </div>

      <!-- Empty Catalog -->
      <section v-else-if="items.length === 0" class="rounded-[10px] border border-border bg-surface shadow-card" data-test="catalog-empty">
        <GxEmptyState :title="t('models.emptyCatalogTitle')" :description="t('models.emptyCatalogDesc')" />
      </section>

      <!-- Empty Filter Match -->
      <section v-else-if="filtered.length === 0" class="rounded-[10px] border border-border bg-surface shadow-card" data-test="catalog-no-match">
        <GxEmptyState :title="t('house.list.noResults')" :description="t('models.noMatchDesc')">
          <template #action>
            <GxButton data-test="catalog-reset-btn" @click="resetFilters">{{ t('models.resetFilter') }}</GxButton>
          </template>
        </GxEmptyState>
      </section>

      <!-- Active View 1: Flat 3-Column Card Grid -->
      <div v-else-if="viewMode === 'cards'" class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3" data-test="catalog-grid">
        <ModelCard v-for="item in filtered" :key="item.id" :item="item" />
      </div>

      <!-- Active View 2: Pricing & Capabilities Comparison Table -->
      <section v-else class="space-y-2.5" data-test="catalog-compare-section">
        <div class="flex flex-wrap items-baseline justify-between gap-2">
          <span class="text-caption text-fg-muted">{{ t('models.compareNote') }}</span>
        </div>

        <div class="gx-table-frame overflow-x-auto rounded-[10px] bg-surface shadow-card">
          <table class="gx-table tabular-nums" data-test="catalog-compare-table">
            <thead>
              <tr>
                <th>{{ t('models.compareColModel') }}</th>
                <th>{{ t('models.compareColVendor') }}</th>
                <th>{{ t('models.compareColType') }}</th>
                <th>{{ t('models.compareColPlatform') }}</th>
                <th>{{ t('models.compareColContext') }}</th>
                <th>{{ t('models.compareColInput') }}</th>
                <th>{{ t('models.compareColOutput') }}</th>
                <th>{{ t('models.compareColCache') }}</th>
                <th>{{ t('models.compareColStatus') }}</th>
                <th class="text-right">{{ t('models.compareColActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="item in filtered" :key="item.id" :data-test="`compare-row-${item.code}`">
                <td>
                  <div class="flex items-center gap-2.5">
                    <span
                      :class="[
                        'grid h-7 w-7 shrink-0 place-items-center rounded-[6px] text-caption font-bold',
                        vendorBadgeClass(item.vendor, item.display_name || item.code)
                      ]"
                    >
                      {{ vendorGlyph(item.vendor, item.display_name || item.code) }}
                    </span>
                    <div class="min-w-0">
                      <RouterLink :to="{ name: 'model-detail', params: { code: item.code } }" class="block truncate font-medium text-fg hover:text-brand-600">
                        {{ item.display_name || item.code }}
                      </RouterLink>
                      <div class="truncate font-mono text-caption text-fg-muted">{{ item.code }}</div>
                    </div>
                  </div>
                </td>
                <td class="whitespace-nowrap">{{ item.vendor || '-' }}</td>
                <td class="whitespace-nowrap">{{ modelTypeLabel(item.model_type) }}</td>
                <td class="whitespace-nowrap">{{ platformName(item.platform) }}</td>
                <td class="whitespace-nowrap">{{ formatContextWindow(item.context_window) || '-' }}</td>

                <template v-if="isTokenModel(item)">
                  <td class="whitespace-nowrap">
                    <span v-if="tokenCellPrice(item, 'input_price') === '0'" class="font-medium text-success-600">{{ t('models.free') }}</span>
                    <span v-else-if="tokenCellPrice(item, 'input_price') === '-'" class="text-fg-muted">-</span>
                    <span v-else>¥{{ tokenCellPrice(item, 'input_price') }}</span>
                  </td>
                  <td class="whitespace-nowrap">
                    <span v-if="tokenCellPrice(item, 'output_price') === '0'" class="font-medium text-success-600">{{ t('models.free') }}</span>
                    <span v-else-if="tokenCellPrice(item, 'output_price') === '-'" class="text-fg-muted">-</span>
                    <span v-else>¥{{ tokenCellPrice(item, 'output_price') }}</span>
                  </td>
                  <td class="whitespace-nowrap">
                    <template v-if="tokenCellPrice(item, 'cache_read_price') === '-' && tokenCellPrice(item, 'cache_write_price') === '-'">
                      <span class="text-fg-muted">-</span>
                    </template>
                    <template v-else>
                      <span v-if="tokenCellPrice(item, 'cache_read_price') === '0'" class="font-medium text-success-600">{{ t('models.free') }}</span>
                      <span v-else-if="tokenCellPrice(item, 'cache_read_price') === '-'" class="text-fg-muted">-</span>
                      <span v-else>¥{{ tokenCellPrice(item, 'cache_read_price') }}</span>
                      <span class="mx-1 text-tertiary">/</span>
                      <span v-if="tokenCellPrice(item, 'cache_write_price') === '0'" class="font-medium text-success-600">{{ t('models.free') }}</span>
                      <span v-else-if="tokenCellPrice(item, 'cache_write_price') === '-'" class="text-fg-muted">-</span>
                      <span v-else>¥{{ tokenCellPrice(item, 'cache_write_price') }}</span>
                    </template>
                  </td>
                </template>

                <template v-else>
                  <td colspan="2" class="whitespace-nowrap">
                    <span v-if="nonTokenCellPrice(item) === '0'" class="font-medium text-success-600">{{ t('models.free') }}</span>
                    <span v-else-if="nonTokenCellPrice(item) === '-'" class="text-fg-muted">-</span>
                    <span v-else>¥{{ nonTokenCellPrice(item) }} {{ nonTokenUnit(item.billing_mode) }}</span>
                  </td>
                  <td class="text-fg-muted">-</td>
                </template>

                <td class="whitespace-nowrap">
                  <span
                    :class="[
                      'inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-caption font-medium',
                      item.available ? 'bg-success-50 text-success-600' : 'bg-ink-100 text-fg-muted'
                    ]"
                  >
                    <span :class="['h-1.5 w-1.5 rounded-full', item.available ? 'bg-success-500' : 'bg-ink-400']" />
                    <span>{{ item.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}</span>
                  </span>
                </td>

                <td class="whitespace-nowrap text-right">
                  <RouterLink :to="{ name: 'model-detail', params: { code: item.code } }" class="gx-link text-caption font-medium">
                    {{ t('models.actionDetail') }}
                  </RouterLink>
                  <span class="mx-1.5 text-border">·</span>
                  <RouterLink
                    v-if="item.available && modelPlaygroundMode(item)"
                    :to="{ path: '/playground', query: { model: item.code } }"
                    class="gx-link text-caption font-medium"
                  >
                    {{ t('models.actionTry') }}
                  </RouterLink>
                  <span v-else class="text-caption text-tertiary">
                    {{ !item.available ? t('models.statusUnavailable') : t('models.apiOnly') }}
                  </span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>
  </Page>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { getOwnCatalog, type CallableModel } from '@/api/modelPlaza'
import { GxButton, GxEmptyState, GxSearchInput, GxSelect, GxSkeleton } from '@/components/base'
import { Page, TableEmpty } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { platformName } from '../platform/providers/labels'
import ModelCard from './ModelCard.vue'
import {
  formatContextWindow,
  formatYuanPerMillion,
  formatYuanPerRequest,
  modelPlaygroundMode,
  vendorBadgeClass,
  vendorGlyph
} from './callExamples'

const { t, te } = useI18n()

const catalog = useAsyncResource((signal) => getOwnCatalog(signal))
const items = computed(() => catalog.data.value?.items ?? [])
const availableCount = computed(() => items.value.filter((m) => m.available).length)

const viewMode = ref<'cards' | 'table'>('cards')
const keyword = ref('')
const selectedType = ref('')
const selectedVendor = ref('')
const selectedStatus = ref('')

const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt)

const TYPE_ORDER = ['chat', 'image', 'embedding', 'rerank', 'audio', 'video']

const typePills = computed(() => {
  const counts = new Map<string, number>()
  for (const m of items.value) {
    if (m.model_type) counts.set(m.model_type, (counts.get(m.model_type) ?? 0) + 1)
  }
  const ordered = [
    ...TYPE_ORDER.filter((tp) => counts.has(tp)),
    ...[...counts.keys()].filter((tp) => !TYPE_ORDER.includes(tp)).sort((a, b) => a.localeCompare(b))
  ]
  return [
    { value: '', label: t('models.allTypesPill'), count: items.value.length },
    ...ordered.map((tp) => ({ value: tp, label: modelTypeLabel(tp), count: counts.get(tp) ?? 0 }))
  ]
})

const vendorOptions = computed(() => {
  const unique = [...new Set(items.value.map((m) => m.vendor).filter(Boolean))].sort((a, b) => a.localeCompare(b, 'zh-CN'))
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

const isTokenModel = (item: CallableModel) => !item.billing_mode || item.billing_mode === 'token'
const tokenCellPrice = (item: CallableModel, field: 'input_price' | 'output_price' | 'cache_read_price' | 'cache_write_price') =>
  formatYuanPerMillion(item.prices?.[field], item.rate_multiplier)
const nonTokenCellPrice = (item: CallableModel) => formatYuanPerRequest(item.prices?.per_request_price, item.rate_multiplier)
const nonTokenUnit = (mode: string) => (mode === 'image' ? t('models.perImageUnit') : t('models.perRequestUnit'))
</script>
