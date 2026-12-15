<template>
  <article
    :data-test="`catalog-card-${item.code}`"
    class="group flex cursor-pointer flex-col rounded-[10px] border border-border bg-surface px-[18px] pb-3.5 pt-4 shadow-card transition-all duration-150 hover:-translate-y-0.5 hover:border-brand-200 hover:shadow-popover"
    @click="onCardClick"
  >
    <!-- Header: Vendor badge + Display name & copy chip + Status dot pill -->
    <div class="flex items-start justify-between gap-2.5">
      <div class="flex min-w-0 flex-1 items-center gap-2.5">
        <span
          :class="['grid h-[34px] w-[34px] shrink-0 place-items-center rounded-[8px] text-emphasis font-bold', badgeToneClass]"
          data-test="card-vendor-badge"
        >
          {{ glyph }}
        </span>
        <div class="min-w-0 flex-1">
          <RouterLink
            :to="detailRoute"
            class="block truncate text-base font-semibold tracking-tight text-fg transition-colors group-hover:text-brand-600"
            data-test="card-title"
            @click.stop
          >
            {{ item.display_name || item.code }}
          </RouterLink>
          <div class="mt-0.5 flex items-center gap-1.5" data-test="card-code">
            <code class="truncate font-mono text-caption text-fg-muted">{{ item.code }}</code>
            <button
              type="button"
              :aria-label="t('models.modelCode')"
              :title="t('models.copyCodeId')"
              data-test="copy-button"
              :class="[
                'inline-flex shrink-0 items-center gap-1 rounded-[4px] border px-1.5 py-[1px] text-caption leading-tight transition-colors',
                copied
                  ? 'border-border bg-success-50 text-success-600'
                  : 'border-border bg-canvas text-fg-muted group-hover:border-brand-200 group-hover:bg-brand-50 group-hover:text-brand-600'
              ]"
              @click.stop="copyModelCode"
            >
              <svg
                v-if="copied"
                class="h-[11px] w-[11px] shrink-0"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2.2"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <polyline points="20 6 9 17 4 12" />
              </svg>
              <svg
                v-else
                class="h-[11px] w-[11px] shrink-0"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.9"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <rect x="9" y="9" width="13" height="13" rx="2" />
                <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
              </svg>
              <span :class="[copied ? 'inline' : 'hidden group-hover:inline']">
                {{ copied ? t('models.copiedShort') : t('models.copyShort') }}
              </span>
            </button>
          </div>
        </div>
      </div>

      <span
        :class="[
          'inline-flex shrink-0 items-center gap-1.5 rounded-full px-2 py-0.5 text-caption font-medium',
          item.available ? 'bg-success-50 text-success-600' : 'bg-ink-100 text-fg-muted'
        ]"
        data-test="card-status"
      >
        <span :class="['h-1.5 w-1.5 rounded-full', item.available ? 'bg-success-500' : 'bg-ink-400']" />
        <span>{{ item.available ? t('models.statusAvailable') : t('models.statusUnavailable') }}</span>
      </span>
    </div>

    <!-- Description -->
    <p class="mt-2.5 line-clamp-2 min-h-[38px] text-body text-secondary" data-test="card-desc">
      {{ item.description || t('models.noDesc') }}
    </p>

    <!-- Single-line Specs & Granted Access Pill -->
    <div class="mt-2.5 flex items-center justify-between gap-2 text-caption text-fg-muted" data-test="card-meta">
      <span class="min-w-0 truncate">
        <template v-if="item.vendor">
          <strong class="font-medium text-ink-700">{{ item.vendor }}</strong>
        </template>
        <template v-for="(part, idx) in metaParts" :key="idx">
          <span v-if="item.vendor || idx > 0" class="mx-1 text-border-strong">·</span>
          <span>{{ part }}</span>
        </template>
        <span v-if="item.aliases.length" data-test="card-aliases">
          <span v-if="item.vendor || metaParts.length > 0" class="mx-1 text-border-strong">·</span>
          <span>{{ t('models.aliasPrefix') }} {{ item.aliases.join(' / ') }}</span>
        </span>
      </span>
      <span
        v-if="item.access === 'granted'"
        class="shrink-0 rounded-[4px] bg-brand-50 px-1.5 py-0.5 text-caption font-medium text-brand-600"
        data-test="card-access"
      >
        {{ t('models.accessGranted') }}
      </span>
    </div>

    <!-- Calm Borderless Pricing Surface -->
    <div v-if="showPricing" class="mt-3 flex flex-col gap-2 rounded-[8px] bg-canvas px-3 py-2.5 tabular-nums" data-test="card-pricing">
      <template v-if="isTokenModel">
        <div class="flex items-baseline justify-between gap-2">
          <div class="flex flex-wrap items-baseline gap-x-4 gap-y-0.5">
            <span class="inline-flex items-baseline gap-1">
              <span class="text-caption text-fg-muted">{{ t('models.priceInput') }}</span>
              <span v-if="inputPrice === '0'" class="text-emphasis font-semibold text-success-600">{{ t('models.free') }}</span>
              <span v-else-if="inputPrice === '-'" class="text-emphasis font-medium text-fg-muted">-</span>
              <strong v-else class="text-emphasis font-semibold text-fg">¥{{ inputPrice }}</strong>
            </span>
            <span v-if="outputPrice !== '-'" class="inline-flex items-baseline gap-1">
              <span class="text-caption text-fg-muted">{{ t('models.priceOutput') }}</span>
              <span v-if="outputPrice === '0'" class="text-emphasis font-semibold text-success-600">{{ t('models.free') }}</span>
              <strong v-else class="text-emphasis font-semibold text-fg">¥{{ outputPrice }}</strong>
            </span>
          </div>
          <span
            v-if="peakRate > 1"
            class="shrink-0 rounded-[4px] bg-warning-50 px-1.5 py-0.5 text-caption font-medium text-warning-600"
            data-test="card-peak"
          >
            {{ t('models.peakBadge', { rate: peakRate }) }}
          </span>
          <span v-else class="shrink-0 text-caption text-fg-muted">{{ t('models.perMillionTokensUnit') }}</span>
        </div>

        <div class="h-px bg-border" />

        <div class="flex items-center justify-between gap-2 text-caption text-fg-muted">
          <template v-if="cacheSummary">
            <span class="min-w-0 truncate">
              {{ t('models.priceCacheRead') }}
              <span v-if="cacheReadPrice === '0'" class="font-semibold text-success-600">{{ t('models.free') }}</span>
              <span v-else-if="cacheReadPrice === '-'" class="text-fg-muted">-</span>
              <span v-else class="font-medium text-ink-700">¥{{ cacheReadPrice }}</span>
              <span v-if="item.rate_multiplier !== 1" class="ml-1.5 text-fg-muted" data-test="card-rate">
                · {{ t('models.rate', { rate: item.rate_multiplier }) }}
              </span>
            </span>
            <span class="shrink-0">
              {{ t('models.priceCacheWrite') }}
              <span v-if="cacheWritePrice === '0'" class="font-semibold text-success-600">{{ t('models.free') }}</span>
              <span v-else-if="cacheWritePrice === '-'" class="text-fg-muted">-</span>
              <span v-else class="font-medium text-ink-700">¥{{ cacheWritePrice }}</span>
            </span>
          </template>
          <template v-else>
            <span class="min-w-0 truncate">{{ subHint }}</span>
            <span v-if="item.rate_multiplier !== 1" class="shrink-0 text-fg-muted" data-test="card-rate">
              {{ t('models.rate', { rate: item.rate_multiplier }) }}
            </span>
          </template>
        </div>
      </template>

      <template v-else>
        <div class="flex items-baseline justify-between gap-2">
          <span class="inline-flex items-baseline gap-1.5">
            <span class="text-caption text-fg-muted">{{ nonTokenLabel }}</span>
            <span v-if="nonTokenPrice === '0'" class="text-emphasis font-semibold text-success-600">{{ t('models.free') }}</span>
            <span v-else-if="nonTokenPrice === '-'" class="text-emphasis font-medium text-fg-muted">-</span>
            <strong v-else class="text-emphasis font-semibold text-fg">¥{{ nonTokenPrice }}</strong>
          </span>
          <span class="shrink-0 text-caption text-fg-muted">{{ nonTokenUnit }}</span>
        </div>

        <div class="h-px bg-border" />

        <div class="flex items-center justify-between gap-2 text-caption text-fg-muted">
          <span class="min-w-0 truncate">{{ item.available ? t('models.standardBillingHint') : t('models.unavailableHint') }}</span>
          <span v-if="item.rate_multiplier !== 1" class="shrink-0 text-fg-muted" data-test="card-rate">
            {{ t('models.rate', { rate: item.rate_multiplier }) }}
          </span>
        </div>
      </template>
    </div>

    <!-- 2-Column Action Footer -->
    <div v-if="showActions" class="mt-auto grid grid-cols-2 gap-2 pt-3">
      <RouterLink
        :to="detailRoute"
        class="inline-flex h-8 items-center justify-center gap-1.5 rounded-[7px] border border-border bg-surface text-body font-medium text-ink-700 transition-colors hover:border-border-strong hover:bg-canvas hover:text-fg"
        data-test="card-detail-btn"
        @click.stop
      >
        <svg class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <polyline points="16 18 22 12 16 6" />
          <polyline points="8 6 2 12 8 18" />
        </svg>
        <span>{{ t('models.detailAndCode') }}</span>
      </RouterLink>

      <RouterLink
        v-if="canTryOnline"
        :to="playgroundRoute"
        class="inline-flex h-8 items-center justify-center gap-1.5 rounded-[7px] border border-brand-100 bg-brand-50 text-body font-medium text-brand-600 transition-all group-hover:border-brand-500 group-hover:bg-brand-500 group-hover:text-white hover:border-brand-600 hover:bg-brand-600 hover:text-white"
        data-test="card-try-btn"
        @click.stop
      >
        <svg v-if="mode === 'image'" class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect x="3" y="3" width="18" height="18" rx="2" />
          <circle cx="9" cy="9" r="2" />
          <path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21" />
        </svg>
        <svg v-else-if="mode === 'embedding'" class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <line x1="6" y1="3" x2="6" y2="15" />
          <circle cx="18" cy="6" r="3" />
          <circle cx="6" cy="18" r="3" />
          <path d="M18 9a9 9 0 0 1-9 9" />
        </svg>
        <svg v-else-if="mode === 'rerank'" class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <line x1="3" y1="6" x2="17" y2="6" />
          <line x1="3" y1="12" x2="13" y2="12" />
          <line x1="3" y1="18" x2="9" y2="18" />
          <polyline points="17 15 20 18 23 15" />
        </svg>
        <svg v-else class="h-[13px] w-[13px] shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
        </svg>
        <span>{{ tryLabel }}</span>
      </RouterLink>
      <button
        v-else
        type="button"
        disabled
        class="inline-flex h-8 cursor-not-allowed items-center justify-center gap-1.5 rounded-[7px] border border-border bg-ink-100 text-body font-medium text-ink-400"
        :title="tryDisabledHint"
        data-test="card-try-btn"
        @click.stop
      >
        {{ !item.available ? t('models.statusUnavailable') : t('models.apiOnly') }}
      </button>
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import type { CallableModel } from '@/api/modelPlaza'
import { useToast } from '@/components/base'
import { copyText } from '@/components/house'
import { platformName } from '../platform/providers/labels'
import {
  formatContextWindow,
  formatYuanPerMillion,
  formatYuanPerRequest,
  modelPlaygroundMode,
  peakMaxMultiplier,
  vendorBadgeClass,
  vendorGlyph
} from './callExamples'

const props = withDefaults(
  defineProps<{
    item: CallableModel
    showPricing?: boolean
    showActions?: boolean
  }>(),
  { showPricing: true, showActions: true }
)

const { t, te } = useI18n()
const router = useRouter()
const toast = useToast()

const copied = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | undefined

async function copyModelCode() {
  if (await copyText(props.item.code)) {
    copied.value = true
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      copied.value = false
    }, 1500)
    toast.success(t('house.copy.copied'), 1500)
  } else {
    toast.error(t('house.copy.failed'))
  }
}

onBeforeUnmount(() => clearTimeout(copyTimer))

const detailRoute = computed(() => ({ name: 'model-detail', params: { code: props.item.code } }))
const playgroundRoute = computed(() => ({ path: '/playground', query: { model: props.item.code } }))
const modelTypeLabel = (mt: string) => (te(`catalogAdmin.modelType.${mt}`) ? t(`catalogAdmin.modelType.${mt}`) : mt || '-')

const glyph = computed(() => vendorGlyph(props.item.vendor, props.item.display_name || props.item.code))
const badgeToneClass = computed(() => vendorBadgeClass(props.item.vendor, props.item.display_name || props.item.code))

const metaParts = computed(() => {
  const parts: string[] = []
  const ctx = formatContextWindow(props.item.context_window)
  if (ctx) parts.push(t('models.contextShort', { ctx }))
  if (props.item.model_type) parts.push(modelTypeLabel(props.item.model_type))
  if (props.item.platform) parts.push(platformName(props.item.platform))
  return parts
})

const isTokenModel = computed(() => !props.item.billing_mode || props.item.billing_mode === 'token')
const peakRate = computed(() => peakMaxMultiplier(props.item.prices))

const inputPrice = computed(() => formatYuanPerMillion(props.item.prices?.input_price, props.item.rate_multiplier))
const outputPrice = computed(() => formatYuanPerMillion(props.item.prices?.output_price, props.item.rate_multiplier))
const cacheReadPrice = computed(() => formatYuanPerMillion(props.item.prices?.cache_read_price, props.item.rate_multiplier))
const cacheWritePrice = computed(() => formatYuanPerMillion(props.item.prices?.cache_write_price, props.item.rate_multiplier))
const cacheSummary = computed(() => cacheReadPrice.value !== '-' || cacheWritePrice.value !== '-')

const subHint = computed(() => {
  if (!props.item.available) return t('models.unavailableHint')
  if (outputPrice.value === '-') return t('models.inputOnlyBillingDesc')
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

const mode = computed(() => modelPlaygroundMode(props.item))
const canTryOnline = computed(() => Boolean(props.item.available && mode.value))
const tryDisabledHint = computed(() => (!props.item.available ? t('models.tryUnavailableHint') : t('models.tryUnsupportedHint')))

const tryLabel = computed(() => {
  if (mode.value === 'image') return t('models.tryImage')
  if (mode.value === 'embedding') return t('models.tryEmbedding')
  if (mode.value === 'rerank') return t('models.tryRerank')
  return t('models.tryOnline')
})

function onCardClick(event: MouseEvent) {
  const target = event.target as HTMLElement | null
  if (target?.closest('a, button')) return
  void router.push(detailRoute.value)
}
</script>
