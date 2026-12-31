<template>
  <div class="grid grid-cols-1 gap-4 xl:grid-cols-3" data-test="board-trends">
    <!-- 增长：每日 Token 或每日费用（费用 only while money is on, §3.8），一条主折线 + 一条 `dashed` 的日均（§6.2） -->
    <section class="min-w-0 rounded-lg border border-border bg-surface p-4" data-test="trend-tokens">
      <!-- 标题与 [Token | 费用] 同一行，副标题独占下方全宽一行 (issue 208)：窄卡里两者挤在一行会把「已过 N 天」挤成孤字 -->
      <div class="mb-4">
        <div class="flex items-start justify-between gap-3">
          <h3 class="gx-card-title min-w-0 truncate">{{ t(metric === 'cost' ? 'businessBoard.trends.cost' : 'businessBoard.trends.tokens') }}</h3>
          <div v-if="costVisible" class="shrink-0">
            <Segmented v-model="metric" :options="modeOptions" :label="t('businessBoard.trends.tokens')" />
          </div>
        </div>
        <p v-if="growthSubtitle" class="gx-card-subtitle" data-test="card-subtitle">{{ growthSubtitle }}</p>
      </div>
      <GxSkeleton v-if="loading && !data" height="200px" />
      <GxAlert v-else-if="error" type="error" data-test="trend-tokens-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxEmpty v-else-if="empty" data-test="trend-tokens-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
      <LineChart v-else :series="growthSeries" :height="190" :aria-label="t(metric === 'cost' ? 'businessBoard.trends.cost' : 'businessBoard.trends.tokens')" @select="selectDay" />
    </section>

    <!-- 体验：TTFT 均值左轴、输出吞吐右轴，两个口径同时在看，没有一天的样本则该点断开（gap），不是 0 -->
    <section class="min-w-0 rounded-lg border border-border bg-surface p-4" data-test="trend-qoe">
      <CardHeader :title="t('businessBoard.trends.experience')" :subtitle="t('businessBoard.trends.experienceSub')" />
      <GxSkeleton v-if="loading && !data" height="200px" />
      <GxAlert v-else-if="error" type="error" data-test="trend-qoe-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxEmpty v-else-if="empty" data-test="trend-qoe-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
      <LineChart v-else :series="qoeSeries" :height="190" :aria-label="t('businessBoard.trends.experience')" @select="selectDay" />
    </section>

    <!-- 粘性：每日活跃人数（DAU）+ 活跃频率三档，三档之和 = 在编活跃成员（§3.7） -->
    <section class="flex min-w-0 flex-col rounded-lg border border-border bg-surface p-4" data-test="trend-dau">
      <CardHeader :title="t('businessBoard.trends.dau')" :subtitle="dauSubtitle" />
      <GxSkeleton v-if="loading && !data" height="200px" />
      <GxAlert v-else-if="error" type="error" data-test="trend-dau-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxEmpty v-else-if="empty" data-test="trend-dau-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
      <template v-else>
        <BarChart :items="dauItems" :height="110" :tone="METRIC_COLOURS.tokens" :aria-label="t('businessBoard.trends.dau')" :format-value="formatNumber" :format-tick="formatNumber" @select="selectDay" />
        <ul class="mt-auto grid grid-cols-3 gap-2 pt-3" data-test="trend-tiers">
          <li v-for="tier in tiers" :key="tier.key" class="rounded border border-border px-2 py-1.5" data-test="trend-tier">
            <p class="gx-kpi-label">{{ tier.label }}</p>
            <p class="gx-kpi-value-md tabular-nums">{{ formatNumber(tier.users) }}</p>
            <p class="gx-kpi-hint">{{ tier.share }} · {{ tier.days }}</p>
          </li>
        </ul>
      </template>
    </section>

    <!-- 未完整汇总的日期 (issue 198): a missing/partial day is named once under the three panels; a missing day breaks the line
         and any unsummarized DAU bar is a dashed placeholder, so it never reads as a genuine zero-traffic day. -->
    <p
      v-if="gapDays.length"
      class="rounded-lg border border-dashed border-border bg-surface px-4 py-2 text-caption text-fg-muted xl:col-span-3"
      data-test="trend-coverage-note"
    >
      {{ t('businessBoard.coverage.trendNote', { days: gapDaysText }) }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BusinessActivity, BusinessActivityTier, BusinessCoverageDay, BusinessDailyPoint } from '@/api/businessBoard'
import { GxAlert, GxButton, GxEmpty, GxSkeleton } from '@/components/base'
import { BarChart, LineChart, METRIC_COLOURS, type ChartPoint, type ChartSeries } from '@/components/charts'
import { CardHeader, Segmented, formatCompact, formatHitRate, formatMoney, formatNumber } from '@/components/house'
import { DASH, dailyAverage, msText, tpsText } from '../businessBoardState'

const props = defineProps<{
  data: BusinessActivity | null
  /** The window's calls (§6.3): 0 draws the one empty sentence instead of a chart of nothing. */
  requests: number | null
  loading: boolean
  error: string
  /** §3.8: the 费用 view of the growth chart is offered only while money is on. */
  costVisible: boolean
  /** Days the coverage report could not fully summarize (issue 198): never drawn as a zero. */
  gaps?: BusinessCoverageDay[]
}>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'select-day', day: string): void }>()

const { t } = useI18n()

const empty = computed(() => props.requests === 0 || (props.data?.daily.length ?? 0) === 0)
const daily = computed(() => props.data?.daily ?? [])
/** `YYYY-MM-DD` → missing|partial (issue 198). A complete day is absent, so a real zero day keeps its zero. */
const gapOf = computed(() => new Map((props.gaps ?? []).map((g) => [g.date, g.status])))
const gapDays = computed(() => props.gaps ?? [])
const gapDaysText = computed(() =>
  gapDays.value.map((g) => t(g.status === 'missing' ? 'businessBoard.coverage.dayMissing' : 'businessBoard.coverage.dayPartial', { date: g.date.slice(5) })).join('、')
)
/** A day without a summary is a break, never a zero: only a "missing" day hides its figure; a partial one keeps what it has. */
const valueOrGap = (d: BusinessDailyPoint, v: number): number => (gapOf.value.get(d.date) === 'missing' ? Number.NaN : v)
/** `MM-DD` of the window's own days (the response's `date` is a day of the server's zone; no time zone is applied twice). */
const label = (date: string): string => date.slice(5)

/** A click on a point or a bar: the day it stands for, for the pivot's 联动下钻. */
function selectDay(index: number): void {
  const day = daily.value[index]
  if (day) emit('select-day', day.date)
}

/* ---- 增长：Token 或费用, each with its 日均 ---- */

type GrowthMetric = 'tokens' | 'cost'
const chosen = ref<GrowthMetric>('tokens')
/** A window that has no money reads tokens even where 费用 was picked before (§3.8 hides the switch, not its effect). */
const metric = computed<GrowthMetric>({
  get: () => (props.costVisible ? chosen.value : 'tokens'),
  set: (v) => (chosen.value = v)
})
const modeOptions = computed(() => [
  { value: 'tokens' as GrowthMetric, label: t('businessBoard.trends.modeToken') },
  { value: 'cost' as GrowthMetric, label: t('businessBoard.trends.modeCost') }
])
const valueOfDay = (d: BusinessDailyPoint): number => (metric.value === 'cost' ? d.cost : d.total_tokens)
/** The figure in the chart's own unit: a count through K / M, money in yuan. */
const valueText = (v: number | null | undefined): string =>
  v === null || v === undefined || !Number.isFinite(v) ? DASH : metric.value === 'cost' ? formatMoney(v, 2) : formatCompact(v)

/**
 * The peak day the server named (`peak_date`, the same basis as `peak_hour`), and the figure it holds in `daily`. The page
 * never picks the largest day itself: a window whose requests all recorded zero tokens has no peak (`null` → `—`), and a
 * day missing from `daily` is still the server's peak, with `0`.
 */
const peak = computed(() => {
  const date = props.data?.peak_date
  if (!date) return null
  const day = daily.value.find((d) => d.date === date)
  return { label: label(date), value: day ? valueOfDay(day) : 0 }
})
/** 日均: the window's figure over the days it has passed (§3.1); null when it has passed none. */
const average = computed(() => (props.data ? dailyAverage(daily.value.reduce((s, d) => s + valueOfDay(d), 0), props.data.window.elapsed_days) : null))
/** 日均 · 峰值 MM-DD（figure）· 已过 N 天, all of the metric the switch is on. */
const growthSubtitle = computed(() => {
  // A window with no call says so once, under the title: a subtitle of 0 / — would only repeat it.
  if (!props.data || empty.value) return ''
  const peakText = t('businessBoard.trends.peakDay', { day: peak.value ? `${peak.value.label}（${valueText(peak.value.value)}）` : DASH })
  return [`${t('businessBoard.trends.dailyAverageShort')} ${valueText(average.value)}`, peakText, t('businessBoard.trends.elapsed', { days: props.data.window.elapsed_days })].join(' · ')
})

/** The selected metric as a solid line, its 日均 as a `dashed` second series on the same axis (LineChart's own convention). */
const growthSeries = computed<ChartSeries[]>(() => {
  const cost = metric.value === 'cost'
  const points: ChartPoint[] = daily.value.map((d) => ({ label: label(d.date), value: valueOrGap(d, valueOfDay(d)), missing: gapOf.value.get(d.date) === 'missing' }))
  const format = cost ? (n: number): string => formatMoney(n, 2) : formatCompact
  const out: ChartSeries[] = [
    { key: metric.value, label: t(cost ? 'businessBoard.trends.modeCost' : 'businessBoard.trends.modeToken'), points, colour: cost ? METRIC_COLOURS.cost : METRIC_COLOURS.tokens, formatValue: format }
  ]
  const averageValue = average.value
  if (averageValue !== null) {
    out.push({
      key: 'average',
      label: t('businessBoard.trends.dailyAverage'),
      points: points.map((p) => ({ label: p.label, value: averageValue })),
      dashed: true,
      colour: METRIC_COLOURS.neutral,
      formatValue: format
    })
  }
  return out
})

/* ---- 体验：TTFT 均值左轴, 输出吞吐右轴 ---- */

/** A day without a sample is a gap (`NaN`), never a zero: the line breaks instead of diving to the baseline. */
const finiteOrGap = (v: number | null): number => (typeof v === 'number' && Number.isFinite(v) ? v : Number.NaN)
const qoeValue = (d: BusinessDailyPoint, v: number | null): number => (gapOf.value.get(d.date) === 'missing' ? Number.NaN : finiteOrGap(v))
const qoeSeries = computed<ChartSeries[]>(() => [
  {
    key: 'ttft',
    label: t('businessBoard.trends.ttft'),
    points: daily.value.map((d) => ({ label: label(d.date), value: qoeValue(d, d.ttft_ms), missing: gapOf.value.get(d.date) === 'missing' })),
    colour: METRIC_COLOURS.ttft,
    formatValue: msText,
    formatTick: (n: number): string => String(Math.round(n))
  },
  {
    key: 'tps',
    label: t('businessBoard.trends.tps'),
    axis: 'right',
    points: daily.value.map((d) => ({ label: label(d.date), value: qoeValue(d, d.output_tps), missing: gapOf.value.get(d.date) === 'missing' })),
    colour: METRIC_COLOURS.output,
    formatValue: tpsText,
    formatTick: (n: number): string => n.toFixed(1)
  }
])

/* ---- 粘性：DAU 与三档活跃频率 ---- */

const dauItems = computed<ChartPoint[]>(() =>
  daily.value.map((d) => ({ label: label(d.date), value: d.dau, missing: gapOf.value.has(d.date) }))
)
const dauSubtitle = computed(() => {
  if (!props.data || empty.value) return ''
  return [t('businessBoard.trends.peakDau', { n: formatNumber(props.data.peak_dau) }), t('businessBoard.trends.elapsed', { days: props.data.window.elapsed_days })].join(' · ')
})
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
