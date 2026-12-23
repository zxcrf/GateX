<template>
  <div class="grid grid-cols-1 gap-4 xl:grid-cols-12" data-test="board-trends">
    <!-- 每日 Token 走势：一条主折线 + 一条 `dashed` 的日均（§6.2），峰值与日均放在卡的副标题里 -->
    <section class="min-w-0 rounded-lg border border-border bg-surface p-4 xl:col-span-7" data-test="trend-tokens">
      <CardHeader :title="t('businessBoard.trends.tokens')" :subtitle="tokenSubtitle" />
      <GxSkeleton v-if="loading && !data" height="200px" />
      <GxAlert v-else-if="error" type="error" data-test="trend-tokens-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxEmpty v-else-if="empty" data-test="trend-tokens-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
      <LineChart v-else :series="series" :height="190" :aria-label="t('businessBoard.trends.tokens')" :format-value="formatCompact" :format-tick="formatCompact" />
    </section>

    <!-- 右侧：每日活跃人数（DAU）+ 活跃频率三档，三档之和 = 在编活跃成员（§3.7） -->
    <section class="min-w-0 rounded-lg border border-border bg-surface p-4 xl:col-span-5" data-test="trend-dau">
      <CardHeader :title="t('businessBoard.trends.dau')" :subtitle="dauSubtitle" />
      <GxSkeleton v-if="loading && !data" height="200px" />
      <GxAlert v-else-if="error" type="error" data-test="trend-dau-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxEmpty v-else-if="empty" data-test="trend-dau-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
      <template v-else>
        <BarChart :items="dauItems" :height="110" :tone="METRIC_COLOURS.tokens" :aria-label="t('businessBoard.trends.dau')" :format-value="formatNumber" :format-tick="formatNumber" />
        <ul class="mt-3 grid grid-cols-3 gap-2" data-test="trend-tiers">
          <li v-for="tier in tiers" :key="tier.key" class="rounded border border-border px-2 py-1.5" data-test="trend-tier">
            <p class="gx-kpi-label">{{ tier.label }}</p>
            <p class="gx-kpi-value-md tabular-nums">{{ formatNumber(tier.users) }}</p>
            <p class="gx-kpi-hint">{{ tier.share }} · {{ tier.days }}</p>
          </li>
        </ul>
      </template>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BusinessActivity, BusinessActivityTier } from '@/api/businessBoard'
import { GxAlert, GxButton, GxEmpty, GxSkeleton } from '@/components/base'
import { BarChart, LineChart, METRIC_COLOURS, type ChartPoint, type ChartSeries } from '@/components/charts'
import { CardHeader, formatCompact, formatHitRate, formatNumber } from '@/components/house'
import { DASH, dailyAverage } from '../businessBoardState'

const props = defineProps<{
  data: BusinessActivity | null
  /** The window's calls (§6.3): 0 draws the one empty sentence instead of a chart of nothing. */
  requests: number | null
  loading: boolean
  error: string
}>()
const emit = defineEmits<{ (e: 'retry'): void }>()

const { t } = useI18n()

const empty = computed(() => props.requests === 0 || (props.data?.daily.length ?? 0) === 0)
const daily = computed(() => props.data?.daily ?? [])
/** `MM-DD` of the window's own days (the response's `date` is a day of the server's zone; no time zone is applied twice). */
const label = (date: string): string => date.slice(5)

/**
 * The peak day the server named (`peak_date`, the same basis as `peak_hour`), and the tokens it holds in `daily`. The page
 * never picks the largest day itself: a window whose requests all recorded zero tokens has no peak (`null` → `—`), and a
 * day missing from `daily` is still the server's peak, with `0`.
 */
const peak = computed(() => {
  const date = props.data?.peak_date
  if (!date) return null
  const day = daily.value.find((d) => d.date === date)
  return { label: label(date), value: day?.total_tokens ?? 0 }
})
/** 峰值: the busiest day of the trend and its tokens, in the card's subtitle (§6.2). */
const peakText = computed(() => t('businessBoard.trends.peakDay', { day: peak.value ? `${peak.value.label}（${formatCompact(peak.value.value)}）` : DASH }))
/** 日均: the window's tokens over the days it has passed (§3.1); null when it has passed none. */
const average = computed(() => (props.data ? dailyAverage(daily.value.reduce((s, d) => s + d.total_tokens, 0), props.data.window.elapsed_days) : null))
const tokenSubtitle = computed(() => {
  // A window with no call says so once, under the title: a subtitle of 0 / — would only repeat it.
  if (!props.data || empty.value) return ''
  return [`${t('businessBoard.trends.dailyAverageShort')} ${average.value === null ? DASH : formatCompact(average.value)}`, peakText.value, t('businessBoard.trends.elapsed', { days: props.data.window.elapsed_days })].join(' · ')
})
const dauSubtitle = computed(() => {
  if (!props.data || empty.value) return ''
  return [t('businessBoard.trends.peakDau', { n: formatNumber(props.data.peak_dau) }), t('businessBoard.trends.elapsed', { days: props.data.window.elapsed_days })].join(' · ')
})

/** The main line, and the 日均 as a `dashed` second series on the same axis (LineChart's own convention). */
const series = computed<ChartSeries[]>(() => {
  const points: ChartPoint[] = daily.value.map((d) => ({ label: label(d.date), value: d.total_tokens }))
  const out: ChartSeries[] = [{ key: 'tokens', label: t('businessBoard.trends.tokens'), points, colour: METRIC_COLOURS.tokens, formatValue: formatCompact }]
  if (average.value !== null) {
    out.push({
      key: 'average',
      label: t('businessBoard.trends.dailyAverage'),
      points: points.map((p) => ({ label: p.label, value: average.value as number })),
      dashed: true,
      colour: METRIC_COLOURS.neutral,
      formatValue: formatCompact
    })
  }
  return out
})

// Day numbers, not MM-DD: 23 slots of a month are too narrow for the full date and the row's last tick would be cut.
const dauItems = computed<ChartPoint[]>(() => daily.value.map((d) => ({ label: String(Number(d.date.slice(8, 10))), value: d.dau })))

/** §3.7: low / regular / high, with the bounds the server chose for the window's own length and each one's share. */
const tiers = computed(() =>
  (props.data?.activity_tiers.tiers ?? []).map((tier: BusinessActivityTier) => ({
    key: tier.key,
    label: t(`businessBoard.trends.tiers.${tier.key}`),
    users: tier.users,
    share: formatHitRate(tier.share * 100) || DASH,
    days: tier.max_days === null ? t('businessBoard.trends.tierDaysOpen', { min: tier.min_days }) : tier.min_days === tier.max_days ? t('businessBoard.trends.tierDaysOne', { min: tier.min_days }) : t('businessBoard.trends.tierDays', { min: tier.min_days, max: tier.max_days })
  }))
)
</script>
