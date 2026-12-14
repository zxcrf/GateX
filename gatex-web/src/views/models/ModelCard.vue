<template>
  <article
    :data-test="`catalog-card-${item.code}`"
    class="group flex cursor-pointer flex-col gap-2.5 rounded-lg border border-border bg-surface p-4 shadow-card transition-all duration-150 hover:border-brand-300"
    @click="onCardClick"
  >
    <!-- Head: Display name + status/peak/access tags -->
    <div class="flex items-start justify-between gap-2">
      <RouterLink
        :to="detailRoute"
        class="min-w-0 flex-1 truncate text-emphasis font-semibold text-fg transition-colors group-hover:text-brand-600"
        data-test="card-title"
        @click.stop
      >
        {{ item.display_name || item.code }}
      </RouterLink>
      <div class="flex shrink-0 items-center gap-1.5">
        <GxTag v-if="peakRate > 1" tone="warning" data-test="card-peak">
          {{ t('models.peakBadge', { rate: peakRate }) }}
        </GxTag>
        <GxTag v-if="item.access === 'granted'" tone="neutral" data-test="card-access">
          {{ t('models.accessGranted') }}
        </GxTag>
        <GxTag :tone="item.available ? 'success' : 'neutral'" data-test="card-status">
          {{ item.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}
        </GxTag>
      </div>
    </div>

    <!-- Code row + copy button + aliases -->
    <div class="flex flex-wrap items-center gap-1.5" data-test="card-code">
      <code class="truncate font-mono text-caption text-secondary">{{ item.code }}</code>
      <CopyButton :value="item.code" :label="t('models.modelCode')" />
      <template v-if="item.aliases.length">
        <div class="flex flex-wrap items-center gap-1" data-test="card-aliases">
          <GxTag v-for="alias in item.aliases" :key="alias" tone="neutral">
            {{ t('models.aliasPrefix') }}: {{ alias }}
          </GxTag>
        </div>
      </template>
    </div>

    <!-- 2-line description -->
    <p class="line-clamp-2 min-h-[40px] text-body text-secondary" data-test="card-desc">
      {{ item.description || t('models.noDesc') }}
    </p>

    <!-- 3-col hairline-separated specs -->
    <div class="grid grid-cols-3 gap-2.5 border-t border-border pt-2.5" data-test="card-meta">
      <div class="min-w-0">
        <div class="text-caption text-fg-muted">{{ t('models.compareColContext') }}</div>
        <div class="mt-0.5 truncate text-body font-semibold tabular-nums text-fg">
          {{ formatContextWindow(item.context_window) || '-' }}
        </div>
      </div>
      <div class="min-w-0">
        <div class="text-caption text-fg-muted">{{ t('models.compareColType') }}</div>
        <div class="mt-0.5 truncate text-body font-semibold text-fg">
          {{ modelTypeLabel(item.model_type) }}
        </div>
      </div>
      <div class="min-w-0">
        <div class="text-caption text-fg-muted">{{ t('models.compareColPlatform') }}</div>
        <div class="mt-0.5 truncate text-body font-semibold text-fg">
          {{ platformName(item.platform) }}
        </div>
      </div>
    </div>

    <!-- Clean text-only pricing block -->
    <div v-if="showPricing" class="mt-auto flex flex-col gap-1 border-t border-border pt-2.5 tabular-nums" data-test="card-pricing">
      <template v-if="isTokenModel">
        <div class="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5 text-caption text-secondary">
          <span class="min-w-0">
            {{ t('models.priceInput') }}
            <span v-if="inputPrice === '0'" class="font-semibold text-success-700">{{ t('models.free') }}</span>
            <span v-else-if="inputPrice === '-'" class="text-fg-muted">-</span>
            <strong v-else class="font-semibold text-fg">¥{{ inputPrice }}</strong>
            <template v-if="outputPrice !== '-'">
              <span class="mx-1 text-fg-muted">·</span>{{ t('models.priceOutput') }}
              <span v-if="outputPrice === '0'" class="font-semibold text-success-700">{{ t('models.free') }}</span>
              <strong v-else class="font-semibold text-fg">¥{{ outputPrice }}</strong>
            </template>
          </span>
          <span class="shrink-0 text-fg-muted">{{ t('models.perMillionTokensUnit') }}</span>
        </div>
        <div class="flex items-center justify-between gap-2 text-caption text-secondary">
          <span class="min-w-0 truncate">
            <template v-if="cacheSummary">
              <span class="mr-1">{{ t('models.cacheReadShort') }}</span>
              <span v-if="cacheReadPrice === '0'" class="font-medium text-success-700">{{ t('models.free') }}</span>
              <span v-else class="font-medium text-fg">{{ cacheReadPrice === '-' ? '-' : `¥${cacheReadPrice}` }}</span>
              <span class="mx-1.5 text-fg-muted">·</span>
              <span class="mr-1">{{ t('models.cacheWriteShort') }}</span>
              <span v-if="cacheWritePrice === '0'" class="font-medium text-success-700">{{ t('models.free') }}</span>
              <span v-else class="font-medium text-fg">{{ cacheWritePrice === '-' ? '-' : `¥${cacheWritePrice}` }}</span>
            </template>
            <template v-else><span class="text-fg-muted">{{ subHint }}</span></template>
            <span v-if="item.rate_multiplier !== 1" class="ml-1.5 text-fg-muted" data-test="card-rate">
              · {{ t('models.rate', { rate: item.rate_multiplier }) }}
            </span>
          </span>
          <span class="shrink-0 font-medium text-brand-600 opacity-90 transition-opacity group-hover:opacity-100">
            {{ t('models.viewDetailArrow') }}
          </span>
        </div>
      </template>

      <template v-else>
        <div class="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5 text-caption text-secondary">
          <span>
            <span v-if="nonTokenPrice === '0'" class="font-semibold text-success-700">{{ t('models.free') }}</span>
            <span v-else-if="nonTokenPrice === '-'" class="text-fg-muted">-</span>
            <strong v-else class="font-semibold text-fg">¥{{ nonTokenPrice }}</strong>
          </span>
          <span class="shrink-0 text-fg-muted">{{ nonTokenUnit }}</span>
        </div>
        <div class="flex items-center justify-between gap-2 text-caption text-fg-muted">
          <span class="min-w-0 truncate">
            {{ nonTokenLabel }}
            <template v-if="!item.available"> · {{ t('models.unavailableHint') }}</template>
            <span v-if="item.rate_multiplier !== 1" class="ml-1.5 text-secondary" data-test="card-rate">
              · {{ t('models.rate', { rate: item.rate_multiplier }) }}
            </span>
          </span>
          <span class="shrink-0 font-medium text-brand-600 opacity-90 transition-opacity group-hover:opacity-100">
            {{ t('models.viewDetailArrow') }}
          </span>
        </div>
      </template>
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import type { CallableModel } from '@/api/modelPlaza'
import { GxTag } from '@/components/base'
import { CopyButton } from '@/components/house'
import { platformName } from '../platform/providers/labels'
import { formatContextWindow, formatYuanPerMillion, formatYuanPerRequest, peakMaxMultiplier } from './callExamples'

const props = withDefaults(
  defineProps<{
    item: CallableModel
    showPricing?: boolean
  }>(),
  { showPricing: true }
)

const { t, te } = useI18n()
const router = useRouter()

const detailRoute = computed(() => ({ name: 'model-detail', params: { code: props.item.code } }))
const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt || '-')

const isTokenModel = computed(() => !props.item.billing_mode || props.item.billing_mode === 'token')
const peakRate = computed(() => peakMaxMultiplier(props.item.prices))

const inputPrice = computed(() => formatYuanPerMillion(props.item.prices?.input_price, props.item.rate_multiplier))
const outputPrice = computed(() => formatYuanPerMillion(props.item.prices?.output_price, props.item.rate_multiplier))
const cacheReadPrice = computed(() => formatYuanPerMillion(props.item.prices?.cache_read_price, props.item.rate_multiplier))
const cacheWritePrice = computed(() => formatYuanPerMillion(props.item.prices?.cache_write_price, props.item.rate_multiplier))
const cacheSummary = computed(() => cacheReadPrice.value !== '-' || cacheWritePrice.value !== '-')

const subHint = computed(() => {
  if (!props.item.available) return t('models.unavailableHint')
  if (outputPrice.value === '-') return t('models.inputOnlyBillingHint')
  return t('models.standardBillingHint')
})

const nonTokenLabel = computed(() => {
  const mode = props.item.billing_mode
  if (mode === 'image') return t('models.perImageLabel')
  if (mode === 'video') return t('models.perVideoLabel')
  return t('models.perRequestLabel')
})
const nonTokenUnit = computed(() => (props.item.billing_mode === 'image' ? t('models.perImageUnit') : t('models.perRequestUnit')))
const nonTokenPrice = computed(() => formatYuanPerRequest(props.item.prices?.per_request_price, props.item.rate_multiplier))

function onCardClick(event: MouseEvent) {
  const target = event.target as HTMLElement | null
  if (target?.closest('a, button')) return
  void router.push(detailRoute.value)
}
</script>
