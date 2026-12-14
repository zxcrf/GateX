<template>
  <Page>
    <section v-if="catalog.error.value" class="rounded-lg border border-border bg-surface" data-test="catalog-error">
      <TableEmpty :error="catalog.error.value" @retry="catalog.reload" />
    </section>

    <template v-else>
      <!-- Top Utility & Anchor Strip -->
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            :class="[
              'inline-flex h-7 items-center rounded border px-2.5 text-body font-medium transition-colors',
              activeAnchor === 'list' ? 'border-border-strong bg-canvas-hover text-fg' : 'border-border bg-surface text-secondary hover:bg-canvas'
            ]"
            data-test="anchor-list"
            @click="scrollToSection('list')"
          >
            {{ t('models.anchorList') }}
          </button>
          <button
            type="button"
            :class="[
              'inline-flex h-7 items-center rounded border px-2.5 text-body font-medium transition-colors',
              activeAnchor === 'compare' ? 'border-border-strong bg-canvas-hover text-fg' : 'border-border bg-surface text-secondary hover:bg-canvas'
            ]"
            data-test="anchor-compare"
            @click="scrollToSection('compare')"
          >
            {{ t('models.anchorCompare') }}
          </button>
          <span v-if="catalog.data.value" class="ml-1 text-caption tabular-nums text-fg-muted" data-test="catalog-count">
            {{
              hasActiveFilters
                ? t('models.filteredCount', { shown: filtered.length, total: items.length })
                : t('models.summaryCounts', { total: items.length, available: availableCount })
            }}
          </span>
        </div>

        <div class="flex items-center gap-2">
          <RouterLink to="/keys" class="gx-btn gx-btn-md gx-btn-default" data-test="catalog-keys-link">
            <GxIcon name="key" size="14px" />
            <span>{{ t('models.apiKeysBtn') }}</span>
          </RouterLink>
          <RouterLink to="/playground" class="gx-btn gx-btn-md gx-btn-primary" data-test="catalog-playground-link">
            <GxIcon name="message2" size="14px" />
            <span>{{ t('models.playgroundBtn') }}</span>
          </RouterLink>
        </div>
      </div>

      <!-- Filter Strip: Type Pills + Search & Status / Vendor -->
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-border pb-3.5">
        <div class="flex flex-wrap items-center gap-1.5" role="tablist" :aria-label="t('models.allTypes')" data-test="catalog-type-pills">
          <button
            v-for="pill in typePills"
            :key="pill.value || 'all'"
            type="button"
            role="tab"
            :aria-selected="selectedType === pill.value"
            :data-test="`catalog-type-${pill.value || 'all'}`"
            :class="[
              'inline-flex h-7 items-center gap-1.5 rounded border px-2.5 text-body transition-colors',
              selectedType === pill.value
                ? 'border-brand-200 bg-brand-50 font-medium text-brand-600'
                : 'border-transparent bg-transparent text-secondary hover:bg-canvas-hover hover:text-fg'
            ]"
            @click="selectedType = pill.value"
          >
            <span>{{ pill.label }}</span>
            <span :class="['text-caption tabular-nums', selectedType === pill.value ? 'text-brand-600' : 'text-fg-muted']">{{ pill.count }}</span>
          </button>
        </div>

        <div class="flex flex-wrap items-center gap-2">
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
      <div v-if="catalog.loading.value && !catalog.data.value" class="grid gap-3.5 sm:grid-cols-2 lg:grid-cols-3" data-test="catalog-loading">
        <GxSkeleton v-for="i in 6" :key="i" height="210px" />
      </div>

      <!-- Empty Catalog -->
      <section v-else-if="items.length === 0" class="rounded-lg border border-border bg-surface" data-test="catalog-empty">
        <GxEmptyState :title="t('models.emptyCatalogTitle')" :description="t('models.emptyCatalogDesc')" />
      </section>

      <!-- Empty Filter Match -->
      <section v-else-if="filtered.length === 0" class="rounded-lg border border-border bg-surface" data-test="catalog-no-match">
        <GxEmptyState :title="t('house.list.noResults')" :description="t('models.noMatchDesc')">
          <template #action>
            <GxButton data-test="catalog-reset-btn" @click="resetFilters">{{ t('models.resetFilter') }}</GxButton>
          </template>
        </GxEmptyState>
      </section>

      <template v-else>
        <!-- Section 1: Vendor-grouped Model Cards -->
        <div id="catalog-list" ref="listSectionRef" class="space-y-6" data-test="catalog-grid">
          <section v-for="group in vendorGroups" :key="group.vendor" class="space-y-3" data-test="vendor-group">
            <div class="flex items-center gap-2">
              <span class="inline-grid h-[22px] w-[22px] shrink-0 place-items-center rounded bg-ink-900 text-caption font-semibold text-white">
                {{ vendorGlyph(group.vendor) }}
              </span>
              <h2 class="text-emphasis font-semibold text-fg">{{ group.vendor }}</h2>
              <span class="text-caption tabular-nums text-fg-muted">{{ t('models.vendorModelCount', { n: group.items.length }) }}</span>
            </div>

            <div class="grid gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
              <ModelCard v-for="item in group.items" :key="item.id" :item="item" />
            </div>
          </section>
        </div>

        <!-- Section 2: In-page Comparison Table -->
        <section id="catalog-compare" ref="compareSectionRef" class="space-y-3 pt-2" data-test="catalog-compare-section">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h2 class="text-base font-semibold text-fg">{{ t('models.compareTitle') }}</h2>
            <span class="text-caption text-fg-muted">{{ t('models.compareNote') }}</span>
          </div>

          <div class="gx-table-frame overflow-x-auto bg-surface shadow-card">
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
                    <RouterLink :to="{ name: 'model-detail', params: { code: item.code } }" class="block font-medium text-fg hover:text-brand-600">
                      {{ item.display_name || item.code }}
                    </RouterLink>
                    <div class="font-mono text-caption text-fg-muted">{{ item.code }}</div>
                  </td>
                  <td class="whitespace-nowrap">{{ item.vendor || '-' }}</td>
                  <td class="whitespace-nowrap">{{ modelTypeLabel(item.model_type) }}</td>
                  <td class="whitespace-nowrap">{{ platformName(item.platform) }}</td>
                  <td class="whitespace-nowrap">{{ formatContextWindow(item.context_window) || '-' }}</td>

                  <template v-if="isTokenModel(item)">
                    <td class="whitespace-nowrap">
                      <span v-if="tokenCellPrice(item, 'input_price') === '0'" class="font-medium text-success-700">{{ t('models.free') }}</span>
                      <span v-else-if="tokenCellPrice(item, 'input_price') === '-'" class="text-fg-muted">-</span>
                      <span v-else>¥{{ tokenCellPrice(item, 'input_price') }}</span>
                    </td>
                    <td class="whitespace-nowrap">
                      <span v-if="tokenCellPrice(item, 'output_price') === '0'" class="font-medium text-success-700">{{ t('models.free') }}</span>
                      <span v-else-if="tokenCellPrice(item, 'output_price') === '-'" class="text-fg-muted">-</span>
                      <span v-else>¥{{ tokenCellPrice(item, 'output_price') }}</span>
                    </td>
                    <td class="whitespace-nowrap">
                      <template v-if="tokenCellPrice(item, 'cache_read_price') === '-' && tokenCellPrice(item, 'cache_write_price') === '-'">
                        <span class="text-fg-muted">-</span>
                      </template>
                      <template v-else>
                        <span v-if="tokenCellPrice(item, 'cache_read_price') === '0'" class="font-medium text-success-700">{{ t('models.free') }}</span>
                        <span v-else-if="tokenCellPrice(item, 'cache_read_price') === '-'" class="text-fg-muted">-</span>
                        <span v-else>¥{{ tokenCellPrice(item, 'cache_read_price') }}</span>
                        <span class="mx-1 text-tertiary">/</span>
                        <span v-if="tokenCellPrice(item, 'cache_write_price') === '0'" class="font-medium text-success-700">{{ t('models.free') }}</span>
                        <span v-else-if="tokenCellPrice(item, 'cache_write_price') === '-'" class="text-fg-muted">-</span>
                        <span v-else>¥{{ tokenCellPrice(item, 'cache_write_price') }}</span>
                      </template>
                    </td>
                  </template>

                  <template v-else>
                    <td colspan="2" class="whitespace-nowrap">
                      <span v-if="nonTokenCellPrice(item) === '0'" class="font-medium text-success-700">{{ t('models.free') }}</span>
                      <span v-else-if="nonTokenCellPrice(item) === '-'" class="text-fg-muted">-</span>
                      <span v-else>¥{{ nonTokenCellPrice(item) }} {{ nonTokenUnit(item.billing_mode) }}</span>
                    </td>
                    <td class="text-fg-muted">-</td>
                  </template>

                  <td class="whitespace-nowrap">
                    <GxTag :tone="item.available ? 'success' : 'neutral'">
                      {{ item.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}
                    </GxTag>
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
    </template>
  </Page>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { getOwnCatalog, type CallableModel } from '@/api/modelPlaza'
import { GxButton, GxEmptyState, GxSearchInput, GxSelect, GxSkeleton, GxTag } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { Page, TableEmpty } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { platformName } from '../platform/providers/labels'
import ModelCard from './ModelCard.vue'
import {
  formatContextWindow,
  formatYuanPerMillion,
  formatYuanPerRequest,
  groupModelsByVendor,
  modelPlaygroundMode,
  vendorGlyph
} from './callExamples'

const { t, te } = useI18n()

const catalog = useAsyncResource((signal) => getOwnCatalog(signal))
const items = computed(() => catalog.data.value?.items ?? [])
const availableCount = computed(() => items.value.filter((m) => m.available).length)

const keyword = ref('')
const selectedType = ref('')
const selectedVendor = ref('')
const selectedStatus = ref('')
const activeAnchor = ref<'list' | 'compare'>('list')
const listSectionRef = ref<HTMLElement | null>(null)
const compareSectionRef = ref<HTMLElement | null>(null)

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

const vendorGroups = computed(() => groupModelsByVendor(filtered.value, t('models.otherVendor')))

function resetFilters() {
  keyword.value = ''
  selectedType.value = ''
  selectedVendor.value = ''
  selectedStatus.value = ''
}

function scrollToSection(target: 'list' | 'compare') {
  activeAnchor.value = target
  const el = target === 'list' ? listSectionRef.value : compareSectionRef.value
  el?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
}

const isTokenModel = (item: CallableModel) => !item.billing_mode || item.billing_mode === 'token'
const tokenCellPrice = (item: CallableModel, field: 'input_price' | 'output_price' | 'cache_read_price' | 'cache_write_price') =>
  formatYuanPerMillion(item.prices?.[field], item.rate_multiplier)
const nonTokenCellPrice = (item: CallableModel) => formatYuanPerRequest(item.prices?.per_request_price, item.rate_multiplier)
const nonTokenUnit = (mode: string) => (mode === 'image' ? t('models.perImageUnit') : t('models.perRequestUnit'))
</script>
