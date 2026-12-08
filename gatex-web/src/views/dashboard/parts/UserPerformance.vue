<template>
  <section class="gx-card min-w-0 p-4" data-test="user-perf">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      <h3 class="gx-card-title" :title="t('dash.userPerf.help')" data-test="user-perf-title">{{ t('dash.userPerf.title') }}</h3>
      <Segmented v-model="percentile" :options="percentileOptions" :label="t('dash.south.percentile')" data-test="user-perf-percentile" />
    </div>

    <p v-if="tooLong" class="flex h-[120px] items-center justify-center text-body text-fg-muted" data-test="user-perf-toolong">{{ t('dash.userPerf.tooLong', { days: SOUTH_MAX_DAYS }) }}</p>
    <GxSkeleton v-else-if="state.loading && !state.data" height="200px" />
    <PanelError v-else-if="state.error" :message="state.error" data-test="user-perf-error" @retry="load" />
    <GxEmpty v-else-if="!state.data || (state.data.overall.requests === 0 && state.data.routes.length === 0)" class="h-[140px]" data-test="user-perf-empty">{{ t('dash.userPerf.empty') }}</GxEmpty>
    <template v-else>
      <p class="mb-3 flex flex-wrap items-center gap-x-3 text-body text-fg-muted tabular-nums" data-test="user-perf-availability">
        <span>{{ t('dash.south.availability') }}</span>
        <span class="font-semibold text-fg" :title="why" data-test="user-perf-availability-rate">{{ pctText(state.data.availability.rate, 2) }}</span>
        <span :title="why">{{ t('dash.south.recovered') }} <span class="font-medium text-fg" data-test="user-perf-recovered">{{ orNum(state.data.availability.recovered) }}</span></span>
        <span :title="why">{{ t('dash.userPerf.finalFailed') }} <span class="font-medium text-fg" data-test="user-perf-final-failed">{{ orNum(state.data.availability.final_failed) }}</span></span>
        <span v-if="why" class="text-caption">{{ why }}</span>
      </p>

      <div class="grid grid-cols-2 gap-3 lg:grid-cols-4" data-test="user-perf-cards">
        <GxStatCard plain :title="t('dash.south.requests')" :value="formatNumber(o.requests)" :hint="t('dash.userPerf.streams', { n: formatNumber(o.stream_requests) })" data-test="user-perf-card-requests" />
        <GxStatCard plain title="ISL / Prefill ISL / OSL" :help="shapeHelp" :value="`${tok(o.isl)} / ${tok(o.prefill_isl)} / ${tok(o.osl)}`" :hint="t('ranking.shapeTitle', { n: formatNumber(o.usage_requests) })" data-test="user-perf-card-shape" />
        <GxStatCard plain :title="t('dash.south.cacheHit')" :value="pctText(o.cache_hit_rate)" :hint="`${t('dash.userPerf.prefillTokens')} ${formatCompact(o.prefill_tokens)} / ${t('dash.south.input')} ${formatCompact(o.prompt_tokens)}`" data-test="user-perf-card-cache" />
        <GxStatCard plain :title="t('dash.south.coverage')" :help="t('dash.south.coverageHelp')" :value="coverageText(o.tpot.samples, o.stream_requests)" :hint="t('dash.userPerf.coverageHint', { censored: formatNumber(o.ttft_censored), incomplete: formatNumber(o.incomplete) })" data-test="user-perf-card-coverage" />
      </div>

      <section class="mt-4">
        <h4 class="gx-card-title mb-2">{{ t('dash.userPerf.distribution') }}</h4>
        <div class="gx-table-frame overflow-x-auto">
          <table class="gx-table gx-table-compact min-w-[640px]" data-test="user-perf-dist">
            <thead>
              <tr>
                <th class="text-left" />
                <th v-for="c in COLUMNS" :key="c.key" class="text-right" :class="c.key === percentile ? 'is-current text-brand-600' : ''" :data-selected="c.key === percentile ? 'true' : undefined">{{ c.label }}</th>
                <th class="text-right">{{ t('dash.south.samples') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in distRows" :key="r.key" :data-test="`user-perf-dist-${r.key}`">
                <td class="whitespace-nowrap text-fg" :title="r.help">{{ r.label }}</td>
                <td v-for="c in COLUMNS" :key="c.key" class="text-right tabular-nums text-fg" :class="c.key === percentile ? 'is-current font-medium' : ''">{{ r.show(r.dist[c.key]) }}</td>
                <td class="text-right tabular-nums">{{ formatNumber(r.dist.samples) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-if="state.data.routes.length" class="mt-4">
        <h4 class="gx-card-title mb-2" :title="t('dash.userPerf.routesHelp')">{{ t('dash.userPerf.routes') }}</h4>
        <div class="gx-table-frame overflow-x-auto">
          <table class="gx-table gx-table-compact gx-table-pin min-w-[1400px]" data-test="user-perf-routes">
            <thead>
              <tr>
                <th class="text-left">{{ fixedModel ? t('dash.south.provider') : t('dash.userPerf.route') }}</th>
                <th v-for="c in routeCols" :key="c.key" class="whitespace-nowrap text-right" :title="c.help">{{ c.label }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in state.data.routes" :key="`${r.model}|${r.account_id}`" data-test="user-perf-route">
                <td class="max-w-[260px]">
                  <div v-if="!fixedModel" class="truncate font-medium text-fg" :title="r.model" data-test="user-perf-route-model">{{ r.model }}</div>
                  <div class="flex min-w-0 items-center gap-1.5">
                    <span class="truncate" :class="fixedModel ? 'font-medium text-fg' : 'text-fg-muted'" :title="providerName(r)" data-test="user-perf-route-account">{{ providerName(r) }}</span>
                    <span class="shrink-0 text-fg-muted">{{ platformLabel(r.platform) }}</span>
                    <GxTag v-if="r.deleted" tone="neutral">{{ t('dash.south.deleted') }}</GxTag>
                  </div>
                  <div v-if="r.upstream_model && r.upstream_model !== r.model" class="truncate text-fg-muted" :title="r.upstream_model">→ {{ r.upstream_model }}<span v-if="r.other_upstream_models > 0"> +{{ r.other_upstream_models }}</span></div>
                </td>
                <td v-for="c in routeCols" :key="c.key" class="whitespace-nowrap text-right tabular-nums text-fg" :data-test="`user-perf-route-${c.key}`">
                  <span :class="c.tone?.(r)" :title="c.title?.(r)">{{ c.cell(r) }}</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getUserPerformance, type Dist, type PercentileKey, type PerfStat, type UserPerformance, type UserPerfRoute } from '@/api/dashboardAdmin'
import { errorKey } from '@/api/errors'
import { platformLabel } from '@/api/limits'
import { GxEmpty, GxSkeleton, GxStatCard, GxTag } from '@/components/base'
import { formatCompact, formatMoney, formatNumber, Segmented } from '@/components/house'
import { loaded } from '@/views/platform/ops/loaded'
import { DASH, msText, rateText } from '../dashboardMetrics'
import { gatexWindow, type DashRange } from '../dashboardRange'
import { coverageText } from '../liveMetrics'
import { runPanel } from '../panel'
import PanelError from '../PanelError.vue'
import { errorsReasonKey, PERCENTILES, pctText, providerName, SOUTH_MAX_DAYS, SOUTH_RANGE_REASON, southTooLong, successText, tpotMs } from '../southMetrics'

/**
 * 用户体验 (a user's page): how one upstream user's requests did, read the way 南向 Provider 分布 reads a model: the
 * availability after routing (attempts that failed and were not recovered), the first token, the time per output
 * token, the output rate and the request time at P50 to P99, with the input and output lengths behind them (ISL,
 * Prefill ISL: the input without cache hits, OSL), overall and per route (a model and the upstream account that
 * served it). The answer holds every percentile: the switch reads nothing. Narrowed to the page's API key (`keyId`)
 * or model (`fixedModel`); a window longer than the server answers (31 days) is not asked.
 */
const props = defineProps<{ userId: number; range: DashRange; refreshToken: number; keyId?: number; fixedModel?: string }>()
const { t } = useI18n()

const percentile = ref<PercentileKey>('p90')
const percentileOptions = PERCENTILES.map((k) => ({ value: k, label: k.toUpperCase() }))

const tooLongWindow = computed(() => southTooLong(props.range))
/** The server refused the window (the same line as when it is known to be too long). */
const refused = ref(false)
const tooLong = computed(() => tooLongWindow.value || refused.value)
const state = reactive(loaded<UserPerformance>())
const load = (): Promise<void> => {
  refused.value = false
  if (tooLongWindow.value) {
    state.controller?.abort()
    state.loading = false
    state.error = ''
    state.data = null
    return Promise.resolve()
  }
  const scope = { ...(props.keyId ? { api_key_id: props.keyId } : {}), ...(props.fixedModel ? { model: props.fixedModel } : {}) }
  return runPanel(
    state,
    async (s) => {
      try {
        return await getUserPerformance(props.userId, { ...gatexWindow(props.range), ...scope }, s)
      } catch (e) {
        if (errorKey(e) === SOUTH_RANGE_REASON) refused.value = true
        throw e
      }
    },
    t('house.list.loadFailed')
  )
}
watch(() => [props.userId, props.range, props.refreshToken, props.keyId, props.fixedModel], () => void load(), { immediate: true })
onBeforeUnmount(() => state.controller?.abort())

const EMPTY: Dist = { samples: 0, avg: null, p50: null, p75: null, p90: null, p95: null, p99: null }
const o = computed<PerfStat>(
  () =>
    state.data?.overall ?? {
      requests: 0,
      input_tokens: 0,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      output_tokens: 0,
      prompt_tokens: 0,
      prefill_tokens: 0,
      total_tokens: 0,
      cache_hit_rate: null,
      actual_cost: 0,
      isl: null,
      prefill_isl: null,
      osl: null,
      isl_dist: EMPTY,
      prefill_isl_dist: EMPTY,
      osl_dist: EMPTY,
      stream_requests: 0,
      ttft_censored: 0,
      incomplete: 0,
      usage_requests: 0,
      ttft: EMPTY,
      tpot: EMPTY,
      output_rate: EMPTY,
      duration: EMPTY
    }
)
/** Tokens a request: `3.2K`; a dash without a request with usage. */
const tok = (v: number | null): string => (v === null ? DASH : formatCompact(v))
const orNum = (v: number | null): string => (v === null ? DASH : formatNumber(v))
/** Why the rates are a dash, said where the dash is. */
const why = computed(() => (errorsReasonKey(state.data?.errors) ? t(errorsReasonKey(state.data?.errors)) : undefined))
const shapeHelp = computed(() => [t('ranking.islHelp'), t('ranking.prefillIslHelp'), t('ranking.oslHelp')].join(' '))

const COLUMNS = computed<Array<{ key: 'avg' | PercentileKey; label: string }>>(() => [{ key: 'avg', label: t('dash.south.avg') }, ...PERCENTILES.map((k) => ({ key: k, label: k.toUpperCase() }))])
const distRows = computed<Array<{ key: string; label: string; help?: string; dist: Dist; show: (v: number | null) => string }>>(() => [
  { key: 'ttft', label: 'TTFT', help: t('dash.userPerf.ttftHelp'), dist: o.value.ttft, show: msText },
  { key: 'tpot', label: 'TPOT', help: t('dash.userPerf.tpotHelp'), dist: o.value.tpot, show: tpotMs },
  { key: 'rate', label: t('dash.south.rateTokens'), dist: o.value.output_rate, show: rateText },
  { key: 'duration', label: t('dash.south.duration'), dist: o.value.duration, show: msText },
  { key: 'prefill_isl', label: 'Prefill ISL', help: t('ranking.prefillIslHelp'), dist: o.value.prefill_isl_dist, show: tok },
  { key: 'isl', label: 'ISL', help: t('ranking.islHelp'), dist: o.value.isl_dist, show: tok },
  { key: 'osl', label: 'OSL', help: t('ranking.oslHelp'), dist: o.value.osl_dist, show: tok }
])

const routeCols = computed<Array<{ key: string; label: string; help?: string; cell: (r: UserPerfRoute) => string; title?: (r: UserPerfRoute) => string | undefined; tone?: (r: UserPerfRoute) => string }>>(() => {
  const k = percentile.value
  const at = (label: string): string => `${label} ${k.toUpperCase()}`
  const errors = state.data?.errors
  return [
    { key: 'requests', label: t('dash.south.requests'), cell: (r) => formatNumber(r.requests) },
    {
      key: 'success',
      label: t('dash.south.successRate'),
      cell: (r) => successText(r.success_rate, errors),
      title: (r) => (r.failed_attempts === null ? why.value : t('dash.userPerf.failedTitle', { n: formatNumber(r.failed_attempts) })),
      tone: (r) => (r.success_rate !== null && r.success_rate < 0.95 ? 'font-semibold text-danger-500' : '')
    },
    { key: 'ttft', label: at('TTFT'), cell: (r) => msText(r.ttft[k]) },
    { key: 'tpot', label: at('TPOT'), cell: (r) => tpotMs(r.tpot[k]) },
    { key: 'rate', label: at(t('dash.south.rate')), cell: (r) => rateText(r.output_rate[k]) },
    { key: 'duration', label: at(t('dash.south.duration')), cell: (r) => msText(r.duration[k]) },
    { key: 'prefill_isl', label: 'Prefill ISL', help: t('ranking.prefillIslHelp'), cell: (r) => tok(r.prefill_isl) },
    { key: 'isl', label: 'ISL', help: t('ranking.islHelp'), cell: (r) => tok(r.isl) },
    { key: 'osl', label: 'OSL', help: t('ranking.oslHelp'), cell: (r) => tok(r.osl) },
    { key: 'cache', label: t('dash.south.cacheHit'), cell: (r) => pctText(r.cache_hit_rate) },
    {
      key: 'coverage',
      label: t('dash.south.coverage'),
      help: t('dash.south.coverageHelp'),
      cell: (r) => t('dash.south.coverageCell', { tpot: coverageText(r.tpot.samples, r.stream_requests), censored: formatNumber(r.ttft_censored), incomplete: formatNumber(r.incomplete) }),
      tone: (r) => (r.ttft_censored + r.incomplete > 0 ? 'text-warning-700' : '')
    },
    { key: 'cost', label: t('dash.south.cost'), cell: (r) => formatMoney(r.actual_cost) }
  ]
})
</script>
