<template>
  <section class="rounded-lg border border-border bg-surface" data-test="my-limits-strip">
    <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-5 py-3">
      <div class="flex min-w-0 items-center gap-2">
        <h2 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.userStrip.title') }}</h2>
        <GxTag v-if="limits?.active_schedule_name" tone="warning" data-test="limits-strip-peak">
          {{ t('limitsView.userStrip.peakBanner') }}
        </GxTag>
      </div>
      <div class="flex items-center gap-2">
        <GxButton
          variant="text"
          size="sm"
          class="h-7 w-7"
          :loading="loading"
          :aria-label="t('limitsView.userStrip.refresh')"
          :title="t('limitsView.userStrip.refresh')"
          data-test="limits-strip-refresh"
          @click="emit('refresh')"
        >
          <template #icon><GxIcon name="refresh" size="14px" /></template>
        </GxButton>
        <GxButton size="sm" :auto-insert-space="false" class="text-caption" data-test="limits-strip-detail" @click="emit('open-account')">
          {{ t('limitsView.userStrip.detailBtn') }}
        </GxButton>
      </div>
    </div>

    <div class="grid grid-cols-1 divide-y divide-border sm:grid-cols-[0.9fr_1.5fr_1.05fr] sm:divide-x sm:divide-y-0">
      <div class="px-5 py-4">
        <div class="text-caption text-fg-muted">{{ t('limitsView.userStrip.concurrency') }}</div>
        <div class="mt-1 flex items-baseline gap-1 text-2xl font-semibold leading-7 tracking-tight text-fg tabular-nums" data-test="strip-concurrency">
          <template v-if="limits && limits.effective_concurrency > 0">
            <span>{{ formatNumber(limits.effective_concurrency) }}</span>
            <span class="text-body font-normal tracking-normal text-fg-muted">{{ t('limitsView.userStrip.requestsSuffix') }}</span>
          </template>
          <span v-else-if="limits">{{ t('limitsView.userStrip.unlimited') }}</span>
          <span v-else class="text-fg-muted">-</span>
        </div>
        <div class="mt-1 text-caption text-fg-muted">{{ t('limitsView.userStrip.concurrencySub') }}</div>
      </div>

      <div class="px-5 py-4">
        <div class="flex items-center justify-between gap-2 text-caption text-fg-muted">
          <span>{{ rateTitle }}</span>
          <span class="tabular-nums" data-test="strip-reset">{{ rateResetText }}</span>
        </div>
        <div class="mt-2 grid grid-cols-2 gap-3.5">
          <div class="min-w-0">
            <template v-if="shortestReq">
              <div class="flex items-baseline justify-between gap-1 text-caption tabular-nums">
                <span class="font-semibold text-fg">
                  {{ shortestReq.unavailable ? t('limitsView.userStrip.reqCapOnly', { limit: shortestReq.limit }) : `${shortestReq.used} / ${shortestReq.limit}` }}
                </span>
                <span class="shrink-0 text-fg-muted">{{ t('limitsView.userStrip.reqUnit') }}</span>
              </div>
              <div class="mt-1 h-1 w-full overflow-hidden rounded-full" :class="shortestReq.unavailable ? 'gx-bar-unavailable' : 'bg-canvas'">
                <div
                  v-if="!shortestReq.unavailable"
                  class="h-full rounded-full transition-all"
                  :class="barClass(shortestReq.pct)"
                  :style="{ width: `${shortestReq.pct}%` }"
                />
              </div>
            </template>
            <div v-else class="text-caption text-fg-muted">{{ t('limitsView.userStrip.reqUnlimited') }}</div>
          </div>

          <div class="min-w-0">
            <template v-if="shortestTok">
              <div class="flex items-baseline justify-between gap-1 text-caption tabular-nums">
                <span class="font-semibold text-fg">
                  {{ shortestTok.unavailable
                    ? t('limitsView.userStrip.reqCapOnly', { limit: formatUserTokens(shortestTok.limit) })
                    : `${formatUserTokens(shortestTok.used)} / ${formatUserTokens(shortestTok.limit)}` }}
                </span>
                <span class="shrink-0 text-fg-muted">{{ t('limitsView.userStrip.tokenUnit') }}</span>
              </div>
              <div class="mt-1 h-1 w-full overflow-hidden rounded-full" :class="shortestTok.unavailable ? 'gx-bar-unavailable' : 'bg-canvas'">
                <div
                  v-if="!shortestTok.unavailable"
                  class="h-full rounded-full transition-all"
                  :class="barClass(shortestTok.pct)"
                  :style="{ width: `${shortestTok.pct}%` }"
                />
              </div>
            </template>
            <div v-else class="text-caption text-fg-muted">{{ t('limitsView.userStrip.tokenUnlimited') }}</div>
          </div>
        </div>
      </div>

      <div class="px-5 py-4">
        <div class="text-caption text-fg-muted">{{ t('limitsView.userStrip.balance') }}</div>
        <div class="mt-1 text-2xl font-semibold leading-7 tracking-tight text-fg tabular-nums" data-test="strip-balance">
          {{ balance !== null ? formatMoney(balance) : '-' }}
        </div>
        <div class="mt-1 text-caption text-fg-muted tabular-nums" data-test="strip-balance-sub">
          <template v-if="todaySpent !== null">{{ t('limitsView.userStrip.todaySpent', { amount: formatMoney(todaySpent) }) }}</template>
          <span v-if="hasSubscription">{{ todaySpent !== null ? ' · ' : '' }}{{ t('limitsView.userStrip.hasSubscription') }}</span>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { MyLimitsResponse } from '@/api/limitsGovernance'
import { GxButton, GxTag } from '@/components/base'
import { formatMoney, formatNumber } from '@/components/house'
import { GxIcon } from '@/components/icons'
import {
  applyBaseRPMToWindows,
  formatResetCountdown,
  formatUserTokens,
  formatWindowLabel,
  meterTone,
  normalizeTokenWindows
} from './limitsBottleneck'

const props = defineProps<{
  limits: MyLimitsResponse | null
  loading: boolean
  balance: number | null
  todaySpent: number | null
  hasSubscription: boolean
}>()

const emit = defineEmits<{ (e: 'refresh'): void; (e: 'open-account'): void }>()
const { t } = useI18n()

const reqWindows = computed(() => {
  if (!props.limits) return []
  return applyBaseRPMToWindows(
    props.limits.request_usage,
    props.limits.base_rpm,
    props.limits.base_rpm_used,
    props.limits.base_rpm_unavailable,
    props.limits.usage_unavailable
  ).windows
})

const tokWindows = computed(() => {
  if (!props.limits) return []
  return normalizeTokenWindows(props.limits.token_usage, props.limits.usage_unavailable)
})

const shortestReq = computed(() => reqWindows.value[0] ?? null)
const shortestTok = computed(() => tokWindows.value[0] ?? null)

const rateTitle = computed(() =>
  shortestReq.value
    ? t('limitsView.userStrip.rateTitle', { window: formatWindowLabel(shortestReq.value.window_seconds) })
    : t('limitsView.userStrip.rateTitleDefault')
)

const rateResetText = computed(() => {
  const ref = shortestReq.value ?? shortestTok.value
  if (!ref) return ''
  if (ref.unavailable) return t('limitsView.userStrip.usageUnavailable')
  const cd = formatResetCountdown(ref.reset_at)
  return cd ? t('limitsView.userStrip.resetIn', { time: cd }) : ''
})

function barClass(pct: number): string {
  const tone = meterTone(pct)
  if (tone === 'danger') return 'bg-danger-500'
  if (tone === 'warn') return 'bg-warning-500'
  return 'bg-brand-500'
}
</script>

<style scoped>
.gx-bar-unavailable {
  background: repeating-linear-gradient(-45deg, var(--bg), var(--bg) 6px, var(--border) 6px, var(--border) 12px);
}
</style>
