<template>
  <!--
    The figures of the window, one card of tiles parted by hairlines (KpiTile): the use on the first row (requests, Token,
    the cache hit rate, ISL / OSL), the waiting on the second (TTFT, TPOT, the output rate, the response time). Each says
    its change against the comparison window as a coloured arrow, and what that window read; the definitions are behind ⓘ.
    The two sources fail on their own: a row is then its error and its retry.
  -->
  <section class="gx-card min-w-0 overflow-hidden" data-test="dash-range-cards">
    <div class="grid grid-cols-2 gap-px bg-border lg:grid-cols-4">
      <!-- 用量: the model split -->
      <div v-if="tokens.error" class="col-span-2 bg-surface p-3 lg:col-span-4"><PanelError :message="tokens.error" data-test="dash-tokens-error" @retry="emit('retry-tokens')" /></div>
      <template v-else-if="!tokens.data">
        <div v-for="i in 4" :key="`t${i}`" class="flex h-[132px] flex-col justify-center gap-3 bg-surface px-4" data-test="dash-tile-skeleton"><GxSkeleton height="14px" width="45%" /><GxSkeleton height="26px" width="60%" /></div>
      </template>
      <template v-else>
        <KpiTile v-for="tile in usageTiles" :key="tile.key" v-bind="tileProps(tile)" :data-test="`dash-card-${tile.key}`">
          <template #value>
            <span class="truncate" :data-test="tile.valueTest">{{ tile.value }}</span>
            <span v-if="tile.unit" class="text-caption font-normal tracking-normal text-fg-muted">{{ tile.unit }}</span>
          </template>
          <template v-if="tile.detail" #default>
            <p class="truncate" :data-test="tile.detailTest">{{ tile.detail }}</p>
          </template>
        </KpiTile>
      </template>

      <!-- 延迟: GateX's latency summary -->
      <div v-if="latency.error" class="col-span-2 bg-surface p-3 lg:col-span-4"><PanelError :message="latency.error" data-test="dash-latency-error" @retry="emit('retry-latency')" /></div>
      <template v-else-if="!latency.data">
        <div v-for="i in 4" :key="`l${i}`" class="flex h-[132px] flex-col justify-center gap-3 bg-surface px-4" data-test="dash-tile-skeleton"><GxSkeleton height="14px" width="45%" /><GxSkeleton height="26px" width="60%" /></div>
      </template>
      <template v-else>
        <KpiTile v-for="tile in latencyTiles" :key="tile.key" v-bind="tileProps(tile)" :data-test="`dash-card-${tile.key}`">
          <template #value>
            <span class="truncate" :data-test="tile.valueTest">{{ tile.value }}</span>
            <span v-if="tile.unit" class="text-caption font-normal tracking-normal text-fg-muted">{{ tile.unit }}</span>
          </template>
          <template v-if="tile.key === 'ttft' && population" #help>
            <p>{{ tile.help }}</p>
            <p class="mt-2 tabular-nums opacity-80" data-test="dash-latency-population">{{ population }}</p>
          </template>
          <template v-if="tile.detail" #default>
            <p class="truncate" :title="tile.detailTitle" :data-test="tile.detailTest">{{ tile.detail }}</p>
          </template>
        </KpiTile>
      </template>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { LatencyStats, LatencySummary } from '@/api/dashboardAdmin'
import { GxSkeleton } from '@/components/base'
import { formatCompact, formatHitRate, formatNumber } from '@/components/house'
import type { GxIconName } from '@/components/icons'
import { deltaOf, type Delta } from '../dashboardCompare'
import { DASH, msText, rateOfTpot, rateText, tpotText, type TokenTotals } from '../dashboardMetrics'
import type { PreviousWindow } from '../dashboardRange'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'
import KpiTile, { type TileTone } from './KpiTile.vue'

/**
 * 区间指标: the figures of the window. Requests and tokens are the model split summed; ISL / OSL and the cache hit rate are
 * computed from those sums (AIStack's definitions); TTFT, TPOT, the output rate and the response time come from GateX's
 * latency summary. Each is compared with the window before (`previous`, read by the same reads; dashboardRange.ts
 * previousWindow): the pill is the change in percent (dashboardCompare.ts), green where that way is better, the line under
 * it what the window before read. The comparison fails on its own: then there is no pill and no line, never an error.
 */
const props = defineProps<{
  tokens: PanelView<TokenTotals>
  latency: PanelView<LatencySummary>
  /** What the previous window read (null while it reads or when it failed). `sameTime`: today so far against yesterday up to the same time. */
  previous?: { tokens: TokenTotals | null; latency: LatencySummary | null; label: PreviousWindow['label'] } | null
}>()
const emit = defineEmits<{ (e: 'retry-tokens'): void; (e: 'retry-latency'): void }>()
const { t } = useI18n()

interface Tile {
  key: string
  title: string
  value: string
  unit?: string
  help: string
  icon: GxIconName
  tone: TileTone
  /** One pill, two (a pair of figures), or null: nothing to compare with. */
  delta: Delta | Array<Delta | null> | null
  compare: string
  valueTest?: string
  detail?: string
  detailTitle?: string
  detailTest?: string
}
const tileProps = (x: Tile) => ({ title: x.title, help: x.help, icon: x.icon, tone: x.tone, delta: x.delta, compare: x.compare, compareTest: `dash-cmp-${x.key}` })

const label = computed(() => (props.previous ? t(`dash.cmp.${props.previous.label}`) : ''))
const prevTokens = computed(() => props.previous?.tokens ?? null)
const prevLatency = computed(() => props.previous?.latency ?? null)
/** A comparison line, or none (nothing read, or nothing to say). */
const line = (ok: boolean, text: () => string): string => (ok && label.value ? `${label.value} ${text()}` : '')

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

const usageTiles = computed<Tile[]>(() => {
  const d = props.tokens.data
  if (!d) return []
  const p = prevTokens.value
  const [isl, osl] = withUsage(d, props.latency.data)
  const [pIsl, pOsl] = p ? withUsage(p, prevLatency.value) : [0, 0]
  const pairShown = (a: number, b: number) => `${formatCompact(a)} / ${formatCompact(b)}`
  return [
    {
      key: 'requests',
      title: t('dash.range.requests'),
      value: formatNumber(d.requests),
      valueTest: 'dash-requests',
      help: t('dash.range.requestsHelp'),
      icon: 'lightning',
      tone: 'brand',
      delta: p ? deltaOf(d.requests, p.requests, 'up') : null,
      compare: line(!!p, () => formatNumber(p!.requests))
    },
    {
      key: 'tokens',
      title: 'Token',
      value: formatCompact(d.total),
      valueTest: 'dash-total',
      help: t('dash.range.tokensHelp'),
      icon: 'databaseSeal',
      tone: 'warning',
      delta: p ? deltaOf(d.total, p.total, 'up') : null,
      compare: line(!!p, () => formatCompact(p!.total)),
      detail: t('dash.range.tokenParts', { input: formatCompact(d.totalInput), output: formatCompact(d.output) }),
      detailTest: 'dash-token-parts'
    },
    {
      key: 'cache',
      title: t('dash.range.cacheHit'),
      value: formatHitRate(d.cacheHitRate),
      help: t('dash.range.cacheHitHelp'),
      icon: 'databaseSeal',
      tone: 'success',
      // a rate of 0 WITH traffic is a real value to compare with in words, not in percent
      delta: p && p.cacheHitRate > 0 ? deltaOf(d.cacheHitRate, p.cacheHitRate, 'up') : null,
      compare: line(!!p && p.requests > 0, () => formatHitRate(p!.cacheHitRate))
    },
    {
      key: 'isl',
      title: 'ISL / OSL',
      value: d.isl === undefined ? `${DASH} / ${DASH}` : pairShown(isl, osl),
      valueTest: 'dash-sequence',
      help: t('dash.range.islHelp'),
      icon: 'sort',
      tone: 'ink',
      // the length of the requests is neither good nor bad: grey arrows
      delta: p && p.requests > 0 && d.isl !== undefined ? [deltaOf(isl, pIsl, 'none'), deltaOf(osl, pOsl, 'none')] : null,
      compare: line(!!p && p.requests > 0, () => pairShown(pIsl, pOsl))
    }
  ]
})

/** An average above 0, or nothing (a missing or zero average is not compared). */
const avg = (v: number | null | undefined): number | null => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? v : null)
/** `P90 763ms · P95 802ms` under the average (P50 in its title too); nothing without a sample. */
const tail = (g: LatencyStats, f: (v: number | null) => string) =>
  g.sample_count > 0 ? { detail: `P90 ${f(g.p90_ms)} · P95 ${f(g.p95_ms)}`, detailTitle: `P50 ${f(g.p50_ms)} · P90 ${f(g.p90_ms)} · P95 ${f(g.p95_ms)}` } : {}

const latencyTiles = computed<Tile[]>(() => {
  const l = props.latency.data
  if (!l) return []
  const p = prevLatency.value
  const noStream = l.tpot.sample_count === 0
  const rate = (ms: number | null | undefined): number | null => avg(rateOfTpot(ms))
  const rateTail = (v: number | null) => rateText(rateOfTpot(v))
  return [
    {
      key: 'ttft',
      title: t('dash.range.ttft'),
      value: msText(l.ttft.avg_ms),
      help: t('dash.range.ttftHelp'),
      icon: 'clock',
      tone: 'brand',
      delta: p ? deltaOf(avg(l.ttft.avg_ms), avg(p.ttft.avg_ms), 'down') : null,
      compare: line(!!avg(p?.ttft.avg_ms), () => msText(p!.ttft.avg_ms)),
      ...tail(l.ttft, msText),
      detailTest: 'dash-pct-ttft'
    },
    {
      key: 'tpot',
      title: t('dash.range.tpot'),
      value: tpotText(l.tpot.avg_ms),
      help: t('dash.range.tpotHelp'),
      icon: 'history',
      tone: 'brand',
      delta: p ? deltaOf(avg(l.tpot.avg_ms), avg(p.tpot.avg_ms), 'down') : null,
      compare: line(!!avg(p?.tpot.avg_ms), () => tpotText(p!.tpot.avg_ms)),
      ...(noStream ? { detail: t('dash.range.noStream'), detailTest: 'dash-latency-none' } : { ...tail(l.tpot, tpotText), detailTest: 'dash-pct-tpot' })
    },
    {
      // 1000 / the average TPOT: the rate of the TPOT shown, so the two tiles agree
      key: 'rate',
      title: t('dash.range.rate'),
      value: rateText(rateOfTpot(l.tpot.avg_ms)),
      unit: rateText(rateOfTpot(l.tpot.avg_ms)) === DASH ? '' : 'Token/s',
      valueTest: 'dash-rate-avg',
      help: t('dash.range.rateHelp'),
      icon: 'rocket',
      tone: 'success',
      delta: p ? deltaOf(rate(l.tpot.avg_ms), rate(p.tpot.avg_ms), 'up') : null,
      compare: line(!!rate(p?.tpot.avg_ms), () => `${rateText(rateOfTpot(p!.tpot.avg_ms))} Token/s`),
      ...(noStream ? { detail: t('dash.range.noStream'), detailTest: 'dash-rate-none' } : { ...tail(l.tpot, rateTail), detailTest: 'dash-pct-rate' })
    },
    {
      key: 'duration',
      title: t('dash.range.duration'),
      value: msText(l.duration.avg_ms),
      help: t('dash.range.durationHelp'),
      icon: 'clock',
      tone: 'danger',
      delta: p ? deltaOf(avg(l.duration.avg_ms), avg(p.duration.avg_ms), 'down') : null,
      compare: line(!!avg(p?.duration.avg_ms), () => msText(p!.duration.avg_ms)),
      ...tail(l.duration, msText),
      detailTest: 'dash-pct-duration'
    }
  ]
})

/** Which requests the latency figures cover (an older server does not say): in the TTFT tile's ⓘ. */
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
</script>
