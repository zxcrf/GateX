<template>
  <!-- Four cards of one height on a wide screen: 3 + 2 + 2 + 5 of twelve columns. The last is the widest so that its
       percentiles stand beside its figure down to 1280px; under them the neighbours would be left with empty bottoms. -->
  <section class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-12" data-test="dash-range-cards">
    <!-- 区间请求 / Token -->
    <PanelError v-if="tokens.error" class="sm:col-span-2 xl:col-span-7" :message="tokens.error" data-test="dash-tokens-error" @retry="emit('retry-tokens')" />
    <template v-else-if="!tokens.data">
      <div v-for="i in 3" :key="i" :class="['gx-card flex h-[124px] flex-col justify-center gap-3 p-4', i === 1 ? 'xl:col-span-3' : 'xl:col-span-2']"><GxSkeleton height="14px" width="40%" /><GxSkeleton height="28px" width="55%" /></div>
    </template>
    <template v-else>
      <!-- Total Token first, the request count beside it, the same size; the parts of the total below. -->
      <GxStatCard plain class="xl:col-span-3" :title="t('dash.range.requestsTokens')" value="" :help="t('dash.range.requestsTokensHelp')" data-test="dash-card-requests">
        <template #value>
          <span class="tabular-nums" data-test="dash-total">{{ formatCompact(tokens.data.total) }}</span>
          <span class="tabular-nums" data-test="dash-requests">{{ formatNumber(tokens.data.requests) }}</span>
        </template>
        <template #hint>
          <div class="flex flex-wrap gap-x-3 tabular-nums" data-test="dash-token-parts">
            <span v-for="r in tokenRows" :key="r.label">{{ r.label }} {{ formatCompact(r.value) }}</span>
          </div>
          <p v-if="cmp?.tokens" class="tabular-nums" data-test="dash-cmp-tokens">{{ t('dash.cmp.tokens') }} {{ cmp.tokens }}</p>
          <p v-if="cmp?.requests" class="tabular-nums" data-test="dash-cmp-requests">{{ t('dash.cmp.requests') }} {{ cmp.requests }}</p>
        </template>
      </GxStatCard>
      <!-- ISL / OSL and the average rate (1000 / the average TPOT of the TTFT / TPOT card), the same size. -->
      <GxStatCard plain class="xl:col-span-2" :title="t('dash.range.isl')" value="" :help="t('dash.range.islHelp')" data-test="dash-card-isl">
        <template #value>
          <span class="tabular-nums" data-test="dash-sequence">{{ sequence }}</span>
          <span class="tabular-nums" data-test="dash-rate-avg">{{ averageRate }}<span v-if="averageRate !== DASH" class="ml-1 text-caption font-normal tracking-normal text-fg-muted">Token/s</span></span>
        </template>
        <template #hint>
          <p v-if="latency.error" class="text-danger-500" data-test="dash-rate-error">{{ latency.error }}</p>
          <p v-else-if="latency.data && averageRate === DASH" data-test="dash-rate-none">{{ t('dash.range.noStream') }}</p>
          <p v-if="cmp?.sequence" class="tabular-nums" data-test="dash-cmp-sequence">{{ cmp.sequence }}</p>
        </template>
      </GxStatCard>
      <GxStatCard plain class="xl:col-span-2" :title="t('dash.range.cacheHit')" :value="formatHitRate(tokens.data.cacheHitRate)" :help="t('dash.range.cacheHitHelp')" data-test="dash-card-cache">
        <template #hint>
          <p>{{ t('dash.range.cacheDetail', { read: formatCompact(tokens.data.cacheRead), input: formatCompact(tokens.data.totalInput) }) }}</p>
          <p v-if="cmp?.cache" class="tabular-nums" data-test="dash-cmp-cache">{{ cmp.cache }}</p>
        </template>
      </GxStatCard>
    </template>

    <!-- 区间 TTFT / TPOT -->
    <PanelError v-if="latency.error" class="xl:col-span-5" :message="latency.error" data-test="dash-latency-error" @retry="emit('retry-latency')" />
    <div v-else-if="!latency.data" class="gx-card flex h-[124px] flex-col justify-center gap-3 p-4 xl:col-span-5"><GxSkeleton height="14px" width="40%" /><GxSkeleton height="28px" width="55%" /></div>
    <GxStatCard v-else plain class="xl:col-span-5" :title="t('dash.range.latency')" :value="latencyValue" :help="t('dash.range.latencyHelp')" data-test="dash-card-latency">
      <template #hint>
        <p v-if="latencyRowsList.length === 0" data-test="dash-latency-none">{{ t('dash.range.noStream') }}</p>
        <!-- Which requests the figures cover: one line, whole in its title where the card is too narrow for it. -->
        <p v-if="population" class="truncate" :title="population" data-test="dash-latency-population">{{ population }}</p>
        <p v-if="cmp?.latency" data-test="dash-cmp-latency">{{ cmp.latency }}</p>
      </template>
      <!-- The percentiles stand beside the two averages, not under them: the card stays as high as its neighbours. -->
      <template v-if="latencyRowsList.length > 0" #aside><PercentileGrid :rows="latencyRowsList" /></template>
    </GxStatCard>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { LatencySummary } from '@/api/dashboardAdmin'
import { GxSkeleton, GxStatCard } from '@/components/base'
import { formatCompact, formatHitRate, formatNumber } from '@/components/house'
import { pairChangeHint, percentChangeHint, rateChangeHint } from '../dashboardCompare'
import { DASH, latencyRows, msText, rateOfTpot, rateText, tpotText, type TokenTotals } from '../dashboardMetrics'
import type { PreviousWindow } from '../dashboardRange'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'
import PercentileGrid from './PercentileGrid.vue'

/**
 * 区间卡: the figures of the window. Requests and tokens are summed from upstream's trend; ISL / OSL and the
 * cache hit rate are computed from those sums (AIStack's definitions); the output rate, TTFT, TPOT and request
 * time with their percentiles come from GateX's latency-summary. The two sources fail on their own.
 */
const props = defineProps<{
  tokens: PanelView<TokenTotals>
  latency: PanelView<LatencySummary>
  /** What the previous window read (null while it reads or when it failed: no hint). `sameTime`: today so far against yesterday up to the same time. */
  previous?: { tokens: TokenTotals | null; latency: LatencySummary | null; label: PreviousWindow['label'] } | null
}>()
const emit = defineEmits<{ (e: 'retry-tokens'): void; (e: 'retry-latency'): void }>()
const { t } = useI18n()

/**
 * The comparison under each card, in AIStack's words (dashboardCompare.ts). Compared: the total Token and the request count
 * (the two figures of the first card), ISL and OSL, the cache hit rate, TTFT and TPOT (the two figures of the last card).
 * The output rate is 1000 / TPOT, so its change is the TPOT's, and has no line of its own.
 */
const cmp = computed(() => {
  const p = props.previous
  if (!p) return null
  const label = t(`dash.cmp.${p.label}`)
  const c = props.tokens.data
  const l = props.latency.data
  const avg = (v: number | null | undefined): number => (typeof v === 'number' && v > 0 ? v : Number.NaN)
  return {
    tokens: p.tokens && c ? percentChangeHint(c.total, p.tokens.total, label, formatCompact, t) : '',
    requests: p.tokens && c ? percentChangeHint(c.requests, p.tokens.requests, label, formatNumber, t) : '',
    sequence: p.tokens && c ? pairChangeHint(withUsage(c, l), withUsage(p.tokens, p.latency), label, formatCompact, t) : '',
    cache: p.tokens && c ? rateChangeHint(c.cacheHitRate, p.tokens.cacheHitRate, p.tokens.requests, label, t) : '',
    latency: p.latency && l ? pairChangeHint([avg(l.ttft.avg_ms), avg(l.tpot.avg_ms)], [avg(p.latency.ttft.avg_ms), avg(p.latency.tpot.avg_ms)], label, [msText, tpotText], t) : ''
  }
})

const tokenRows = computed(() => {
  const d = props.tokens.data
  // The whole input (cache included) and the output; they add up to the total, which is the headline.
  return d ? [{ label: t('dash.range.input'), value: d.totalInput }, { label: t('dash.range.output'), value: d.output }] : []
})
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
const sequence = computed(() => {
  const d = props.tokens.data
  if (d?.isl === undefined) return `${DASH} / ${DASH}`
  const [isl, osl] = withUsage(d, props.latency.data)
  return `${formatCompact(isl)} / ${formatCompact(osl)}`
})
/** Which requests the latency figures cover (an older server does not say). */
const population = computed(() => {
  const l = props.latency.data
  if (!l || l.requests === undefined || l.stream_requests === undefined) return ''
  const coverage = l.stream_requests > 0 ? `${Math.round((l.tpot.sample_count / l.stream_requests) * 100)}%` : DASH
  return t('dash.range.population', {
    requests: formatNumber(l.requests),
    streams: formatNumber(l.stream_requests),
    coverage,
    censored: formatNumber(l.ttft_censored ?? 0),
    incomplete: formatNumber(l.incomplete ?? 0)
  })
})
/** The average rate: 1000 / the average TPOT (the one the TTFT / TPOT card shows), so the two cards agree; a dash without a TPOT, `…` while it is read. */
const averageRate = computed(() => (props.latency.data ? rateText(rateOfTpot(props.latency.data.tpot.avg_ms)) : props.latency.error ? DASH : '…'))
const latencyRowsList = computed(() => (props.latency.data ? latencyRows(props.latency.data, { ttft: 'TTFT', tpot: 'TPOT', rate: 'Token/s', duration: t('dash.range.duration') }) : []))
const latencyValue = computed(() => `${msText(props.latency.data?.ttft.avg_ms)} / ${tpotText(props.latency.data?.tpot.avg_ms)}`)
</script>
