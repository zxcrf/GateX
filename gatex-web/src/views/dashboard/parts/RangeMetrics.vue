<template>
  <!-- Two-layer range summary: Layer 1 (4 equal usage cells parted by hairlines) + Layer 2 (full-width inference performance, percentiles, and population footer). -->
  <section class="flex flex-col gap-3" data-test="dash-range-cards">
    <!-- Layer 1: 区间用量概览 -->
    <PanelError v-if="tokens.error" :message="tokens.error" data-test="dash-tokens-error" @retry="emit('retry-tokens')" />
    <div v-else-if="!tokens.data" class="gx-card overflow-hidden" data-test="dash-usage-skeleton">
      <div class="grid grid-cols-1 gap-px bg-border sm:grid-cols-2 xl:grid-cols-4">
        <div v-for="i in 4" :key="i" class="flex h-[118px] flex-col justify-center gap-3 bg-surface px-4 py-3.5">
          <GxSkeleton height="14px" width="42%" />
          <GxSkeleton height="28px" width="58%" />
          <GxSkeleton height="12px" width="70%" />
        </div>
      </div>
    </div>
    <div v-else class="gx-card overflow-hidden" data-test="dash-usage-strip">
      <div class="grid grid-cols-1 gap-px bg-border sm:grid-cols-2 xl:grid-cols-4">
        <div
          v-for="cell in usageCells"
          :key="cell.key"
          class="flex min-w-0 flex-col justify-between gap-2 bg-surface px-4 py-3.5"
          :data-test="cell.cardTest"
        >
          <div class="flex flex-col gap-1.5">
            <div class="gx-kpi-label flex min-w-0 items-center gap-1" data-test="stat-title">
              <span class="truncate">{{ cell.title }}</span>
              <GxTooltip trigger="click" :content="cell.help" data-test="stat-help">
                <template #trigger>
                  <button
                    type="button"
                    :title="cell.help"
                    :aria-label="cell.title"
                    class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption text-tertiary hover:text-brand-500"
                    data-test="stat-help-trigger"
                  >
                    <GxIcon name="info" />
                  </button>
                </template>
              </GxTooltip>
            </div>

            <div class="flex flex-wrap items-baseline justify-start gap-2">
              <span
                v-if="cell.valuePair"
                class="gx-kpi-value gx-kpi-value-md whitespace-nowrap tabular-nums"
                :data-test="cell.valueTest"
              >
                {{ cell.valuePair[0] }}<span class="font-normal text-ink-300"> / </span>{{ cell.valuePair[1] }}
              </span>
              <span
                v-else
                class="gx-kpi-value gx-kpi-value-md whitespace-nowrap tabular-nums"
                :data-test="cell.valueTest"
              >
                {{ cell.value }}
              </span>

              <span
                v-if="cell.deltaPair"
                class="whitespace-nowrap text-caption font-medium text-secondary tabular-nums"
                :title="cell.baselineTitle"
                :data-test="cell.deltaTest"
              >
                {{ cell.deltaPair[0] }}<span class="font-normal text-ink-300"> / </span>{{ cell.deltaPair[1] }}
              </span>
              <span
                v-else-if="cell.deltaText !== null"
                :class="['whitespace-nowrap text-caption font-medium tabular-nums', deltaToneClass(cell.deltaTone)]"
                :title="cell.baselineTitle"
                :data-test="cell.deltaTest"
              >
                {{ cell.deltaText }}
              </span>
            </div>

            <div
              v-if="cell.tokenParts"
              class="flex flex-wrap items-center gap-x-1.5 text-caption text-secondary tabular-nums"
              data-test="dash-token-parts"
            >
              <template v-for="(part, idx) in cell.tokenParts" :key="part.label">
                <span v-if="idx > 0" class="text-ink-300" aria-hidden="true">·</span>
                <span>{{ part.label }} {{ formatCompact(part.value) }}</span>
              </template>
            </div>
            <p v-else class="text-caption text-secondary tabular-nums">{{ cell.subText }}</p>
          </div>

          <div
            v-if="cell.previousText && cmp"
            class="mt-auto flex items-center justify-between gap-2 border-t border-dashed border-border pt-1.5 text-caption text-tertiary tabular-nums"
            :data-test="cell.baseTest"
          >
            <span>{{ cmp.label }}</span>{{ ' ' }}<span>{{ cell.previousText }}</span>
          </div>
        </div>
      </div>
    </div>

    <!-- Layer 2: 推理性能与延迟 -->
    <PanelError v-if="latency.error" :message="latency.error" data-test="dash-latency-error" @retry="emit('retry-latency')" />
    <div v-else-if="!latency.data" class="gx-card flex h-[172px] flex-col justify-center gap-3 p-4" data-test="dash-latency-skeleton">
      <GxSkeleton height="14px" width="24%" />
      <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <GxSkeleton height="44px" width="85%" />
        <GxSkeleton height="84px" width="100%" />
      </div>
    </div>
    <div v-else class="gx-card overflow-hidden" data-test="dash-card-latency">
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2.5">
        <div class="flex min-w-0 items-center gap-1">
          <span class="gx-card-title" data-test="stat-title">{{ t('dash.range.perfTitle') }}</span>
          <GxTooltip trigger="click" :content="t('dash.range.latencyHelp')" data-test="stat-help">
            <template #trigger>
              <button
                type="button"
                :title="t('dash.range.latencyHelp')"
                :aria-label="t('dash.range.perfTitle')"
                class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption text-tertiary hover:text-brand-500"
                data-test="stat-help-trigger"
              >
                <GxIcon name="info" />
              </button>
            </template>
          </GxTooltip>
        </div>
        <span
          v-if="cmp && (cmp.ttft || cmp.tpot)"
          class="rounded border border-border bg-canvas px-2 py-0.5 text-caption text-tertiary"
          data-test="dash-latency-cmp-label"
        >
          {{ t('dash.cmp.baseline', { label: cmp.label }) }}
        </span>
      </div>

      <div class="grid grid-cols-1 gap-px bg-border lg:grid-cols-[minmax(0,1.05fr)_minmax(0,1fr)]">
        <!-- Left Zone: TTFT, TPOT, Average Output Rate -->
        <div class="flex flex-col justify-center bg-surface p-4">
          <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
            <div v-for="kpi in latencyKpis" :key="kpi.key" class="flex min-w-0 flex-col gap-1.5">
              <span class="gx-kpi-label whitespace-nowrap">{{ kpi.label }}</span>
              <div class="flex flex-wrap items-baseline gap-1.5">
                <span class="gx-kpi-value gx-kpi-value-md whitespace-nowrap tabular-nums" :data-test="kpi.valueTest">
                  {{ kpi.value }}
                </span>
                <span
                  v-if="kpi.delta"
                  :class="['whitespace-nowrap text-caption font-medium tabular-nums', deltaToneClass(kpi.delta.tone)]"
                  :title="cmp ? baselineTitle(cmp.label, kpi.delta.previousText) : undefined"
                  :data-test="kpi.cmpTest"
                >
                  {{ kpi.delta.text }}
                </span>
              </div>
              <p
                v-if="kpi.delta?.previousText && cmp"
                class="text-caption text-tertiary tabular-nums"
                :data-test="kpi.baseTest"
              >
                {{ cmp.label }} {{ kpi.delta.previousText }}
              </p>
            </div>

            <div class="flex min-w-0 flex-col gap-1.5">
              <span class="gx-kpi-label whitespace-nowrap">{{ t('dash.range.rateLabel') }}</span>
              <div class="flex flex-wrap items-baseline gap-1.5">
                <span class="gx-kpi-value gx-kpi-value-md whitespace-nowrap tabular-nums" data-test="dash-rate-avg">
                  {{ averageRate }}<span v-if="averageRate !== DASH" class="ml-1 text-caption font-medium tracking-normal text-tertiary">Token/s</span>
                </span>
              </div>
              <p v-if="averageRate === DASH" class="text-caption text-tertiary" data-test="dash-rate-none">
                {{ t('dash.range.noStream') }}
              </p>
              <p v-else class="text-caption text-tertiary" :title="t('dash.range.rateSubHelp')">
                {{ t('dash.range.rateSub') }}
              </p>
            </div>
          </div>
        </div>

        <!-- Right Zone: Structured Percentile Table -->
        <div class="flex flex-col justify-center bg-surface px-4 py-3">
          <PercentileGrid v-if="latencyRowsList.length > 0" :rows="latencyRowsList" />
          <p v-else class="py-4 text-center text-caption text-tertiary" data-test="dash-latency-none">
            {{ t('dash.range.noStream') }}
          </p>
        </div>
      </div>

      <!-- Footer: Full Sample Population -->
      <div
        v-if="populationItems.length > 0"
        class="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-border bg-canvas px-4 py-2 text-caption text-secondary tabular-nums"
        data-test="dash-latency-population"
      >
        <span class="border-r border-border pr-2.5 font-semibold text-ink-700">{{ t('dash.range.popLabel') }}</span>
        <template v-for="(item, idx) in populationItems" :key="item.key">
          <span v-if="idx > 0" class="text-ink-300" aria-hidden="true">·</span>
          <span class="inline-flex items-center gap-1">
            {{ item.label }}
            <strong class="font-semibold text-fg">{{ item.value }}</strong>
          </span>
        </template>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { LatencySummary } from '@/api/dashboardAdmin'
import { GxSkeleton, GxTooltip } from '@/components/base'
import { formatCompact, formatHitRate, formatNumber } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { metricDelta, rateDelta, type DeltaTone, type MetricDelta } from '../dashboardCompare'
import { DASH, latencyRows, msText, rateOfTpot, rateText, tpotText, type TokenTotals } from '../dashboardMetrics'
import type { PreviousWindow } from '../dashboardRange'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'
import PercentileGrid from './PercentileGrid.vue'

/**
 * 区间指标: two semantic layers covering the selected window.
 *  - Layer 1 (4 equal usage cells): total tokens, request count, cache hit rate, average ISL / OSL (summed from upstream's trend / models).
 *  - Layer 2 (inference performance): TTFT, TPOT, output rate (1000 / TPOT), percentile table, and full population strip (from GateX's latency-summary).
 */
const props = defineProps<{
  tokens: PanelView<TokenTotals>
  latency: PanelView<LatencySummary>
  /** What the previous window read (null while it reads or when it failed: no hint). `sameTime`: today so far against yesterday up to the same time. */
  previous?: { tokens: TokenTotals | null; latency: LatencySummary | null; label: PreviousWindow['label'] } | null
}>()
const emit = defineEmits<{ (e: 'retry-tokens'): void; (e: 'retry-latency'): void }>()
const { t } = useI18n()

function deltaToneClass(tone: DeltaTone): string {
  if (tone === 'good') return 'text-success-600'
  if (tone === 'bad') return 'text-danger-500'
  return 'text-secondary'
}

function baselineTitle(label: string, previousText: string): string | undefined {
  return previousText ? `${label} ${previousText}` : undefined
}

/**
 * ISL / OSL per request that reported usage: the window's requests less the streams cut before their final chunk (the
 * latency summary's `incomplete`, of the same rows). Such a stream has no tokens; counting it would shrink both, and
 * hide exactly the requests that failed. Without the summary yet: per request.
 */
function withUsage(d: TokenTotals, l: LatencySummary | null | undefined): [number, number] {
  const n = d.requests - (l?.incomplete ?? 0)
  if (n <= 0) return [d.isl ?? 0, d.osl ?? 0]
  return [d.totalInput / n, d.output / n]
}

const cmp = computed(() => {
  const p = props.previous
  if (!p) return null
  const label = t(`dash.cmp.${p.label}`)
  const c = props.tokens.data
  const l = props.latency.data
  const avg = (v: number | null | undefined): number | null => (typeof v === 'number' && v > 0 ? v : null)

  let sequence: { isl: MetricDelta; osl: MetricDelta; previousText: string } | null = null
  if (p.tokens && c) {
    const [curIsl, curOsl] = withUsage(c, l)
    const [prevIsl, prevOsl] = withUsage(p.tokens, p.latency)
    const isl = metricDelta(c.isl === undefined ? null : curIsl, p.tokens.isl === undefined ? null : prevIsl, formatCompact, 'neutral')
    const osl = metricDelta(c.osl === undefined ? null : curOsl, p.tokens.osl === undefined ? null : prevOsl, formatCompact, 'neutral')
    const previousText = p.tokens.isl !== undefined && (prevIsl > 0 || prevOsl > 0) ? `${formatCompact(prevIsl)} / ${formatCompact(prevOsl)}` : ''
    sequence = { isl, osl, previousText }
  }

  const ttftCur = avg(l?.ttft.avg_ms)
  const ttftPrev = avg(p.latency?.ttft.avg_ms)
  const tpotCur = avg(l?.tpot.avg_ms)
  const tpotPrev = avg(p.latency?.tpot.avg_ms)

  return {
    label,
    tokens: p.tokens && c ? metricDelta(c.total, p.tokens.total, formatCompact, 'neutral') : null,
    requests: p.tokens && c ? metricDelta(c.requests, p.tokens.requests, formatNumber, 'neutral') : null,
    sequence,
    cache: p.tokens && c ? rateDelta(c.cacheHitRate, p.tokens.cacheHitRate, p.tokens.requests, 'higherGood') : null,
    ttft: p.latency && l && (ttftCur !== null || ttftPrev !== null) ? metricDelta(ttftCur, ttftPrev, msText, 'lowerGood') : null,
    tpot: p.latency && l && (tpotCur !== null || tpotPrev !== null) ? metricDelta(tpotCur, tpotPrev, tpotText, 'lowerGood') : null
  }
})

const sequenceParts = computed(() => {
  const d = props.tokens.data
  if (d?.isl === undefined) return { isl: DASH, osl: DASH }
  const [isl, osl] = withUsage(d, props.latency.data)
  return { isl: formatCompact(isl), osl: formatCompact(osl) }
})

interface UsageCellItem {
  key: string
  cardTest: string
  title: string
  help: string
  valueTest: string
  value?: string
  valuePair?: [string, string]
  deltaTest: string
  deltaText: string | null
  deltaPair?: [string, string]
  deltaTone: DeltaTone
  previousText: string
  baselineTitle?: string
  baseTest: string
  subText?: string
  tokenParts?: Array<{ label: string; value: number }>
}

const usageCells = computed<UsageCellItem[]>(() => {
  const d = props.tokens.data
  if (!d) return []
  const c = cmp.value
  return [
    {
      key: 'tokens',
      cardTest: 'dash-card-tokens',
      title: t('dash.range.totalTokens'),
      help: t('dash.range.totalTokensHelp'),
      valueTest: 'dash-total',
      value: formatCompact(d.total),
      deltaTest: 'dash-cmp-tokens',
      deltaText: c?.tokens ? c.tokens.text : null,
      deltaTone: c?.tokens?.tone ?? 'neutral',
      previousText: c?.tokens?.previousText ?? '',
      baselineTitle: c?.tokens ? baselineTitle(c.label, c.tokens.previousText) : undefined,
      baseTest: 'dash-base-tokens',
      tokenParts: [
        { label: t('dash.range.input'), value: d.totalInput },
        { label: t('dash.range.output'), value: d.output }
      ]
    },
    {
      key: 'requests',
      cardTest: 'dash-card-requests',
      title: t('dash.range.requests'),
      help: t('dash.range.requestsHelp'),
      valueTest: 'dash-requests',
      value: formatNumber(d.requests),
      deltaTest: 'dash-cmp-requests',
      deltaText: c?.requests ? c.requests.text : null,
      deltaTone: c?.requests?.tone ?? 'neutral',
      previousText: c?.requests?.previousText ?? '',
      baselineTitle: c?.requests ? baselineTitle(c.label, c.requests.previousText) : undefined,
      baseTest: 'dash-base-requests',
      subText: t('dash.range.requestsSub')
    },
    {
      key: 'cache',
      cardTest: 'dash-card-cache',
      title: t('dash.range.cacheHit'),
      help: t('dash.range.cacheHitHelp'),
      valueTest: 'stat-value',
      value: formatHitRate(d.cacheHitRate),
      deltaTest: 'dash-cmp-cache',
      deltaText: c?.cache ? c.cache.text : null,
      deltaTone: c?.cache?.tone ?? 'neutral',
      previousText: c?.cache?.previousText ?? '',
      baselineTitle: c?.cache ? baselineTitle(c.label, c.cache.previousText) : undefined,
      baseTest: 'dash-base-cache',
      subText: t('dash.range.cacheDetail', { read: formatCompact(d.cacheRead), input: formatCompact(d.totalInput) })
    },
    {
      key: 'isl',
      cardTest: 'dash-card-isl',
      title: t('dash.range.isl'),
      help: t('dash.range.islHelp'),
      valueTest: 'dash-sequence',
      valuePair: [sequenceParts.value.isl, sequenceParts.value.osl],
      deltaTest: 'dash-cmp-sequence',
      deltaText: null,
      deltaPair: c?.sequence ? [c.sequence.isl.text, c.sequence.osl.text] : undefined,
      deltaTone: 'neutral',
      previousText: c?.sequence?.previousText ?? '',
      baselineTitle: c?.sequence && c ? baselineTitle(c.label, c.sequence.previousText) : undefined,
      baseTest: 'dash-base-sequence',
      subText: t('dash.range.islSub')
    }
  ]
})

const ttftAvg = computed(() => msText(props.latency.data?.ttft.avg_ms))
const tpotAvg = computed(() => tpotText(props.latency.data?.tpot.avg_ms))
/** The average rate: 1000 / the average TPOT shown, so average rate and average TPOT always agree. */
const averageRate = computed(() => (props.latency.data ? rateText(rateOfTpot(props.latency.data.tpot.avg_ms)) : props.latency.error ? DASH : '…'))

const latencyKpis = computed(() => [
  {
    key: 'ttft',
    label: t('dash.range.ttftLabel'),
    value: ttftAvg.value,
    valueTest: 'dash-ttft-avg',
    delta: cmp.value?.ttft ?? null,
    cmpTest: 'dash-cmp-ttft',
    baseTest: 'dash-base-ttft'
  },
  {
    key: 'tpot',
    label: t('dash.range.tpotLabel'),
    value: tpotAvg.value,
    valueTest: 'dash-tpot-avg',
    delta: cmp.value?.tpot ?? null,
    cmpTest: 'dash-cmp-tpot',
    baseTest: 'dash-base-tpot'
  }
])

const populationItems = computed(() => {
  const l = props.latency.data
  if (!l || l.requests === undefined || l.stream_requests === undefined) return []
  const coverage = l.stream_requests > 0 ? `${Math.round((l.tpot.sample_count / l.stream_requests) * 100)}%` : DASH
  return [
    { key: 'requests', label: t('dash.range.popRequests'), value: formatNumber(l.requests) },
    { key: 'streams', label: t('dash.range.popStreams'), value: formatNumber(l.stream_requests) },
    { key: 'coverage', label: t('dash.range.popCoverage'), value: coverage },
    { key: 'censored', label: t('dash.range.popCensored'), value: formatNumber(l.ttft_censored ?? 0) },
    { key: 'incomplete', label: t('dash.range.popIncomplete'), value: formatNumber(l.incomplete ?? 0) }
  ]
})

const latencyRowsList = computed(() => (props.latency.data ? latencyRows(props.latency.data, { ttft: 'TTFT', tpot: 'TPOT', rate: 'Token/s', duration: t('dash.range.duration') }) : []))
</script>
