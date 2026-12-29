<template>
  <!--
    模型与形态 (§6.2): on the left the models (Top 4 + 其他 in the ring, then the table: 模型 / 调用数 / Token / 单次均耗 /
    输入复用率 / 费用 where money exists — no "适用定位"); on the right the shape of the usage — the four request sizes
    (§3.6), the three parts of the window's tokens (§3.5, exactly 100% of 总 Token), and the week and the day (§3.1's own
    time zone).
  -->
  <div class="grid grid-cols-1 gap-4 xl:grid-cols-12" data-test="board-model">
    <section class="min-w-0 rounded-lg border border-border bg-surface p-4 xl:col-span-7" data-test="model-panel">
      <CardHeader :title="t('businessBoard.model.title')" :subtitle="data ? t('businessBoard.model.count', { n: data.models.length }) : ''" />
      <GxAlert v-if="error" type="error" data-test="model-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxSkeleton v-else-if="loading && !data" height="240px" />
      <GxEmpty v-else-if="empty" data-test="model-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
      <template v-else-if="data">
        <div class="flex flex-wrap items-center gap-4">
          <DonutChart :slices="slices" :size="132" :legend="false" :aria-label="t('businessBoard.model.title')" :format-value="formatCompact" />
          <ul class="min-w-0 flex-1 space-y-1 text-body" data-test="model-legend">
            <li v-for="(s, i) in slices" :key="s.label" class="flex items-center gap-2">
              <span :class="['h-2.5 w-2.5 shrink-0 rounded-full', SERIES_CLASSES[(s.colour ?? i) % SERIES_CLASSES.length].bg]" aria-hidden="true"></span>
              <span class="min-w-0 flex-1 truncate text-fg">{{ s.label }}</span>
              <span class="shrink-0 tabular-nums text-fg-muted">{{ formatHitRate(shareOf(s.value, totalTokens) * 100) || DASH }}</span>
            </li>
          </ul>
        </div>

        <div class="mt-3 overflow-x-auto">
          <table class="gx-table gx-table-compact gx-table-plain" data-test="model-table">
            <thead>
              <tr>
                <th>{{ t('businessBoard.col.model') }}</th>
                <th class="text-right">{{ t('businessBoard.col.requests') }}</th>
                <th class="text-right">{{ t('businessBoard.col.tokens') }}</th>
                <th class="text-right">{{ t('businessBoard.col.avg') }}</th>
                <th class="text-right">{{ t('businessBoard.model.reuseRate') }}</th>
                <th v-if="showCost" class="text-right">{{ t('businessBoard.col.cost') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="m in data.models" :key="m.model" data-test="model-row">
                <td class="max-w-[260px] truncate font-medium text-fg" :title="m.model">{{ m.model }}</td>
                <td class="text-right tabular-nums">{{ formatNumber(m.requests) }}</td>
                <td class="text-right tabular-nums font-medium">{{ formatCompact(m.total_tokens) }}</td>
                <td class="text-right tabular-nums">{{ m.avg_tokens_per_request === null ? DASH : formatCompact(m.avg_tokens_per_request) }}</td>
                <td class="text-right tabular-nums" data-test="model-reuse">{{ m.context_reuse_rate === null ? DASH : formatHitRate(m.context_reuse_rate * 100) || DASH }}</td>
                <td v-if="showCost" class="text-right tabular-nums">{{ formatMoney(m.cost, 2) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </section>

    <section class="min-w-0 rounded-lg border border-border bg-surface p-4 xl:col-span-5" data-test="profile-panel">
      <CardHeader :title="t('businessBoard.model.sizeTitle')" :subtitle="t('businessBoard.model.profileSubtitle')" />

      <!-- 请求规模与读写构成同属 summary：它失败时这一栏也清空旧数据、说明原因并给独立重试 (§6.3) -->
      <GxAlert v-if="error" type="error" data-test="profile-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxSkeleton v-else-if="loading && !data" height="180px" />
      <template v-else-if="data">
        <!-- §3.6: 1..2000 / 2001..10000 / 10001..50000 / > 50000, no-token requests counted apart -->
        <div class="space-y-2" data-test="size-buckets">
          <div v-for="b in sizes" :key="b.key" class="grid grid-cols-[72px_1fr_52px] items-center gap-2 text-caption" data-test="size-bucket">
            <span class="text-fg-muted">{{ b.label }}</span>
            <span class="h-1.5 overflow-hidden rounded-full bg-ink-100" aria-hidden="true">
              <span :class="['block h-full rounded-full', b.colorClass]" :style="{ width: `${b.percent}%` }"></span>
            </span>
            <span class="text-right tabular-nums font-medium text-fg">{{ b.text }}</span>
          </div>
          <p v-if="zeroToken > 0" class="pt-1 text-caption text-fg-muted" data-test="size-zero">
            {{ t('businessBoard.model.size.zero') }} · {{ formatNumber(zeroToken) }}
          </p>
        </div>

        <!-- §3.5: 新输入内容 / 复用 Token / 模型生成输出 = 100% of 总 Token (reuse share, not the input-side rate) -->
        <div class="mt-3 border-t border-border pt-3" data-test="read-write">
          <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
            <span class="gx-card-section">{{ t('businessBoard.model.readWriteTitle') }}</span>
            <span class="text-caption tabular-nums text-fg-muted">{{ t('businessBoard.model.reuseRate') }} {{ reuseRateText }}</span>
          </div>
          <StackedBar :segments="readWriteSegments" :ratio="1" :height="10" :aria-label="t('businessBoard.model.readWriteTitle')" data-test="read-write-bar" />
          <ul class="mt-2 flex flex-wrap gap-x-3 gap-y-1 text-caption text-fg-muted">
            <li v-for="p in readWriteSegments" :key="p.key" class="flex items-center gap-1.5 tabular-nums">
              <span :class="['h-2 w-2 shrink-0 rounded-full', p.colorClass]" aria-hidden="true"></span>
              {{ p.label }} <strong class="font-medium text-fg">{{ p.shareText }}</strong>
            </li>
          </ul>
          <p class="mt-1.5 text-caption text-fg-muted">{{ t('businessBoard.model.readWriteNote') }}</p>
        </div>
      </template>
      <GxEmpty v-else data-test="profile-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>

      <!-- 周几 & 24h（activity 面板的数据；未就绪时这里不猜 0） -->
      <div class="mt-3 border-t border-border pt-3" data-test="week-and-hour">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div data-test="weekdays">
            <p class="gx-card-section mb-1">{{ t('businessBoard.trends.weekdays') }}</p>
            <GxSkeleton v-if="activityLoading && !activity" height="96px" />
            <div v-else-if="activityError" class="flex items-center gap-2 text-caption text-fg-muted" data-test="weekdays-error">
              <span>{{ t('businessBoard.error.panel') }}</span>
              <GxButton size="sm" variant="link" @click="emit('retry-activity')">{{ t('businessBoard.error.retry') }}</GxButton>
            </div>
            <GxEmpty v-else-if="!activity || requests === 0" data-test="weekdays-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
            <BarChart v-else :items="weekdayItems" :height="96" :tone="METRIC_COLOURS.tokens" :aria-label="t('businessBoard.trends.weekdays')" :format-value="formatCompact" :format-tick="formatCompact" />
          </div>
          <div data-test="hours">
            <p class="gx-card-section mb-1">{{ t('businessBoard.trends.hours') }} · {{ t('businessBoard.trends.peakHourShort') }} {{ peakHourText }}</p>
            <GxSkeleton v-if="activityLoading && !activity" height="96px" />
            <div v-else-if="activityError" class="flex items-center gap-2 text-caption text-fg-muted" data-test="hours-error">
              <span>{{ t('businessBoard.error.panel') }}</span>
              <GxButton size="sm" variant="link" @click="emit('retry-activity')">{{ t('businessBoard.error.retry') }}</GxButton>
            </div>
            <GxEmpty v-else-if="!activity || requests === 0" data-test="hours-empty">{{ t('businessBoard.empty.panel') }}</GxEmpty>
            <BarChart v-else :items="hourItems" :height="96" :tone="METRIC_COLOURS.requests" :aria-label="t('businessBoard.trends.hours')" :format-value="formatCompact" :format-tick="formatCompact" />
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BusinessActivity, BusinessSummary } from '@/api/businessBoard'
import { GxAlert, GxButton, GxEmpty, GxSkeleton } from '@/components/base'
import { BarChart, DonutChart, METRIC_COLOURS, StackedBar, type ChartPoint, type Slice } from '@/components/charts'
import { SERIES_CLASSES } from '@/components/charts/scale'
import { CardHeader, formatCompact, formatHitRate, formatMoney, formatNumber } from '@/components/house'
import { DASH, hasCost } from '../businessBoardState'

const props = defineProps<{
  data: BusinessSummary | null
  /** 周几 / 24h: the activity panel's read (this card shows them, the trend card keeps the days). */
  activity: BusinessActivity | null
  activityLoading: boolean
  /** The activity panel's failure: the week / day section then says so and offers its own retry (§6.3). */
  activityError: string
  requests: number | null
  /** rankings.model_palette_order: a model's colour is its index in it, as in the user rows' bars. */
  palette: string[]
  otherLabel: string
  loading: boolean
  error: string
}>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'retry-activity'): void }>()

const { t } = useI18n()

const showCost = computed(() => hasCost(props.data?.totals, props.data?.prev_totals))
const totalTokens = computed(() => props.data?.totals.total_tokens ?? 0)
const empty = computed(() => props.requests === 0 || (props.data?.models.length ?? 0) === 0)
const shareOf = (value: number, total: number): number => (total > 0 ? value / total : 0)

const colourIndex = (model: string): number => {
  const i = props.palette.indexOf(model)
  return i >= 0 ? i : 0
}

/** Top 4 models by tokens, then everything else as one neutral slice (`__other__`'s own colour). */
const slices = computed<Slice[]>(() => {
  const models = props.data?.models ?? []
  const top = models.slice(0, 4).map((m, i) => ({ label: m.model, value: m.total_tokens, colour: props.palette.length > 0 ? colourIndex(m.model) : i }))
  const rest = models.slice(4)
  if (rest.length > 0) top.push({ label: props.otherLabel, value: rest.reduce((s, m) => s + m.total_tokens, 0), colour: 8 })
  return top
})

/** §3.6: the four sizes; a request that recorded no token is counted apart, outside their denominator. */
const sizes = computed(() => {
  const b = props.data?.request_size_buckets
  const list: Array<{ key: string; label: string; value: number; colorClass: string }> = [
    { key: 'light', label: t('businessBoard.model.size.light'), value: b?.light ?? 0, colorClass: 'bg-brand-300' },
    { key: 'medium', label: t('businessBoard.model.size.medium'), value: b?.medium ?? 0, colorClass: 'bg-brand-500' },
    { key: 'heavy', label: t('businessBoard.model.size.heavy'), value: b?.heavy ?? 0, colorClass: 'bg-brand-700' },
    { key: 'ultra', label: t('businessBoard.model.size.ultra'), value: b?.ultra ?? 0, colorClass: 'bg-ink-400' }
  ]
  const total = list.reduce((s, x) => s + x.value, 0)
  return list.map((x) => ({ ...x, percent: total > 0 ? (x.value / total) * 100 : 0, text: total > 0 ? formatHitRate((x.value / total) * 100) || DASH : DASH }))
})
const zeroToken = computed(() => props.data?.request_size_buckets.zero_token_requests ?? 0)

/** §3.5: the three parts of 总 Token — 新输入内容 / 复用 Token / 模型生成输出, exactly 100%. */
const readWriteSegments = computed(() => {
  const totals = props.data?.totals
  if (!totals) return []
  const parts = [
    { key: 'new_input', label: t('businessBoard.model.readWrite.newInput'), value: totals.new_input_tokens, share: totals.new_input_share, colorClass: 'bg-brand-500' },
    { key: 'reuse', label: t('businessBoard.model.readWrite.reuse'), value: totals.context_reuse_tokens, share: totals.context_reuse_share, colorClass: 'bg-brand-300' },
    { key: 'output', label: t('businessBoard.model.readWrite.output'), value: totals.output_tokens, share: totals.output_share, colorClass: 'bg-success-500' }
  ]
  return parts.map((p) => {
    const text = formatHitRate(p.share * 100) || DASH
    return { ...p, shareText: text, labelText: `${p.label} ${text}`, title: `${p.label} · ${formatCompact(p.value)}（${text}）` }
  })
})
/** 输入复用率: the input-side rate (context_reuse_rate), never the read / write bar's shares. */
const reuseRateText = computed(() => {
  const rate = props.data?.totals.context_reuse_rate
  return rate === null || rate === undefined ? DASH : formatHitRate(rate * 100) || DASH
})

/** 周几: ISODOW 1..7 of the server's zone, as the catalogue names them. */
const weekdayItems = computed<ChartPoint[]>(() =>
  (props.activity?.weekdays ?? []).map((d) => ({ label: t(`businessBoard.trends.weekday.d${d.dow}`), value: d.total_tokens }))
)
const hourItems = computed<ChartPoint[]>(() => (props.activity?.hours ?? []).map((h) => ({ label: String(h.hour), value: h.total_tokens })))
/** The busiest hour the server answered (`peak_hour`); null is `—`, never 0:00. */
const peakHourText = computed(() => {
  const h = props.activity?.peak_hour
  return h === null || h === undefined ? DASH : `${String(h).padStart(2, '0')}:00`
})
</script>
