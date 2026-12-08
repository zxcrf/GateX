<template>
  <section class="gx-card min-w-0 p-4" data-test="dash-south">
    <div class="mb-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      <h3 ref="heading" tabindex="-1" class="gx-card-title rounded outline-none" data-test="dash-south-title">{{ t('dash.south.title') }}</h3>
      <div class="flex flex-wrap items-center gap-2">
        <GxSelect v-if="!fixedModel" id="dash-south-model" class="w-[220px]" :model-value="model" :options="options" :placeholder="t('team.dashboard.model')" :aria-label="t('team.dashboard.model')" :searchable="options.length > 8" data-test="dash-south-model" @update:model-value="(v) => (chosen = typeof v === 'string' ? v : '')" />
        <Segmented v-model="percentile" :options="percentileOptions" :label="t('dash.south.percentile')" data-test="dash-south-percentile" />
      </div>
    </div>

    <!-- Accounts of the model that have requests in flight but none finished in the window: no row below can show them. -->
    <p v-if="!tooLong && liveOnly.length > 0" class="mb-3 text-body text-danger-500 tabular-nums" data-test="dash-south-live-only">
      {{ t('dash.south.liveOnly') }}
      <span v-for="(a, i) in liveOnly" :key="a.account_id" data-test="south-live-only-item"><template v-if="i > 0">；</template>{{ t('dash.south.liveOnlyItem', { name: a.account_id === 0 ? t('dash.live.unassigned') : a.name || `#${a.account_id}`, n: formatNumber(a.counts.in_flight), silent: formatNumber(a.counts.silent), age: ageText(a.counts.oldest_without_output_ms) }) }}</span>
    </p>
    <p v-if="tooLong" class="flex h-[120px] items-center justify-center text-body text-fg-muted" data-test="dash-south-toolong">{{ t('dash.south.tooLong', { days: SOUTH_MAX_DAYS }) }}</p>
    <GxSkeleton v-else-if="(state.loading && !state.data) || (!model && modelsLoading)" height="160px" />
    <PanelError v-else-if="state.error" :message="state.error" data-test="dash-south-error" @retry="load" />
    <!-- Without a model there is nothing to say here: when the split failed it says so itself. -->
    <template v-else-if="!model || !state.data || state.data.providers.length === 0">
      <GxEmpty v-if="model || models" class="h-[160px]" data-test="dash-south-empty">{{ t('dash.south.empty') }}</GxEmpty>
    </template>
    <template v-else>
      <p class="mb-3 flex flex-wrap items-center gap-x-3 text-body text-fg-muted tabular-nums" data-test="dash-south-availability">
        <span>{{ t('dash.south.availability') }}</span>
        <span class="font-semibold text-fg" :title="why" data-test="dash-south-availability-rate">{{ pctText(state.data.model_availability.rate, 2) }}</span>
        <span :title="why">{{ t('dash.south.recovered') }} <span class="font-medium text-fg" data-test="dash-south-recovered">{{ state.data.model_availability.recovered === null ? DASH : formatNumber(state.data.model_availability.recovered) }}</span></span>
      </p>
      <div class="gx-table-frame overflow-x-auto">
        <!-- Seventeen columns scroll sideways; the provider's name stays at the left edge while they do. -->
        <table class="gx-table gx-table-compact gx-table-pin min-w-[1600px]" data-test="dash-south-table">
          <thead>
            <tr>
              <th class="text-left">{{ t('dash.south.provider') }}</th>
              <th class="w-40 text-left">{{ t('dash.south.timeBar') }}</th>
              <th v-for="c in numeric" :key="c.key" class="whitespace-nowrap text-right" :title="c.help">{{ c.label }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in state.data.providers" :key="p.account_id" tabindex="0" role="button" :aria-label="providerName(p)" class="cursor-pointer focus-visible:outline focus-visible:outline-2 focus-visible:outline-brand-500" data-test="south-row" @click="openRow(p, $event)" @keydown.enter.prevent="openRow(p, $event)" @keydown.space.prevent="openRow(p, $event)">
              <!-- 200px: at 1280px the four percentile columns still end inside the frame (names truncate, with a title) -->
              <td class="max-w-[200px]">
                <div class="flex min-w-0 items-center gap-1.5">
                  <span class="truncate font-medium text-fg" :title="providerName(p)" data-test="south-name">{{ providerName(p) }}</span>
                  <span class="shrink-0 text-fg-muted">{{ platformLabel(p.platform) }}</span>
                  <GxTag v-if="p.deleted" tone="neutral" data-test="south-deleted">{{ t('dash.south.deleted') }}</GxTag>
                </div>
                <div v-if="p.upstream_model && p.upstream_model !== model" class="truncate text-fg-muted" :title="p.upstream_model" data-test="south-upstream">→ {{ p.upstream_model }}<span v-if="p.other_upstream_models > 0"> +{{ p.other_upstream_models }}</span></div>
                <div v-else-if="p.other_upstream_models > 0" class="text-fg-muted" data-test="south-upstream">+{{ p.other_upstream_models }}</div>
              </td>
              <!-- (the bar's cells have no width of their own: without a minimum the column shrinks to its heading) -->
              <td class="w-40"><div class="min-w-[9rem]"><TimeBar :buckets="p.bar" /></div></td>
              <td v-for="c in numeric" :key="c.key" class="whitespace-nowrap text-right tabular-nums text-fg" :data-test="`south-${c.key}`">
                <template v-if="c.key === 'share'">
                  <span class="inline-flex items-center justify-end gap-2">
                    <span>{{ pctText(p.token_share) }}</span>
                    <span class="h-1.5 w-12 overflow-hidden rounded-full bg-border"><span class="block h-full bg-brand-500" :style="{ width: `${barWidth(p.token_share)}%` }" /></span>
                  </span>
                </template>
                <span v-else :class="c.tone?.(p)" :title="c.key === 'success' ? why : undefined">{{ c.cell(p) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <ProviderDrawer :provider="open" :model="model" :range="range" :granularity="granularity" :errors="state.data?.errors ?? null" :percentile="percentile" @close="open = null" />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getModelProviders, type LiveDashboard, type ModelProviders, type PercentileKey, type ProviderStat } from '@/api/dashboardAdmin'
import { errorKey } from '@/api/errors'
import { platformLabel } from '@/api/limits'
import { GxSelect, GxSkeleton, GxTag, GxEmpty } from '@/components/base'
import { formatCompact, formatMoney, formatNumber, Segmented } from '@/components/house'
import { loaded } from '@/views/platform/ops/loaded'
import { DASH } from '../dashboardMetrics'
import { gatexWindow, type DashRange, type Granularity } from '../dashboardRange'
import { accountLive, ageText, coverageText, liveOnlyAccounts } from '../liveMetrics'
import { runPanel } from '../panel'
import PanelError from '../PanelError.vue'
import { barWidth, durationText, errorsReasonKey, outputRateText, PERCENTILES, pctText, providerName, SOUTH_MAX_DAYS, SOUTH_RANGE_REASON, southTooLong, successText, topModel, tpotText, ttftText } from '../southMetrics'
import ProviderDrawer from './ProviderDrawer.vue'
import TimeBar from './TimeBar.vue'

/**
 * The cells of a row's time bar the server merges the buckets into: a day by the minute is 1440 buckets a row; 360
 * keep what the bar draws (the table's 72 cells of 20 minutes, the drawer's 180 of 8: each a run of the server's
 * 4-minute cells) at a quarter of the size. Six hours by the minute and less are not merged.
 */
const BAR_CELLS = 360

/**
 * 南向 Provider 分布: for one model, the upstream accounts that served it and how each did: requests, success rate,
 * tokens and their share, cache hits, ISL / OSL, TTFT / TPOT / output rate / request time (at the chosen percentile:
 * the answer holds them all, so the switch reads nothing), the time bar and the cost. A row opens the account's
 * drawer. The model is chosen here, or fixed by the page (`fixedModel`: the model drill-down). To begin with it is
 * the page's own model filter (`preferred`) when the window has it, else the model with the most tokens. It follows
 * the window and the granularity, and is read again with `refreshToken`. A window longer than the server answers
 * (31 days) is not asked: the block says so instead.
 */
const props = defineProps<{
  range: DashRange
  granularity: Granularity
  refreshToken: number
  /** The models of the window, most tokens first (the choices and the default); null while unknown (being read, or failed). */
  models?: Array<{ model: string; total_tokens: number }> | null
  modelsLoading?: boolean
  /** The model the page itself is filtered to: where the choice begins. */
  preferred?: string
  /** The page's model: nothing to choose. */
  fixedModel?: string
  /** The in-flight requests (the page's live read, of every model or of this one); absent: no live column figures. */
  live?: LiveDashboard | null
}>()
const { t } = useI18n()

const heading = ref<HTMLElement | null>(null)
const chosen = ref('')
const percentile = ref<PercentileKey>('p50')
const open = ref<ProviderStat | null>(null)
const options = computed(() => (props.models ?? []).map((m) => ({ value: m.model, label: m.model })))
const has = (m: string): boolean => !!m && (props.models ?? []).some((x) => x.model === m)
/** The model on show: the page's, else the one picked (while the window still has it), else the page's filter, else the one with the most tokens. */
const model = computed(() => props.fixedModel || (has(chosen.value) ? chosen.value : has(props.preferred ?? '') ? (props.preferred as string) : topModel(props.models)))
// A change of the page's own filter is a new beginning: the choice made here no longer stands.
watch(
  () => props.preferred,
  () => (chosen.value = '')
)

const tooLongWindow = computed(() => southTooLong(props.range))
/** The server refused the window (the same line as when it is known to be too long). */
const refused = ref(false)
const tooLong = computed(() => tooLongWindow.value || refused.value)
const state = reactive(loaded<ModelProviders>())
const load = (): Promise<void> => {
  const m = model.value
  open.value = null
  refused.value = false
  // A window the server refuses (more than 31 days) is not asked: the block says so instead.
  if (!m || tooLongWindow.value) {
    state.controller?.abort()
    state.loading = !tooLongWindow.value && !!props.modelsLoading
    state.error = ''
    state.data = null
    return Promise.resolve()
  }
  return runPanel(
    state,
    async (s) => {
      try {
        return await getModelProviders({ ...gatexWindow(props.range), model: m, granularity: props.granularity, bar_cells: BAR_CELLS }, s)
      } catch (e) {
        if (errorKey(e) === SOUTH_RANGE_REASON) refused.value = true
        throw e
      }
    },
    t('house.list.loadFailed')
  )
}
watch(() => [model.value, props.range, props.granularity, props.refreshToken, tooLongWindow.value], () => void load(), { immediate: true })
// Without a model (the split is still being read, or failed) the block waits for the split, and shows nothing once it is over.
watch(
  () => props.modelsLoading,
  (l) => {
    if (!model.value) state.loading = !!l
  }
)
onBeforeUnmount(() => state.controller?.abort())

/** Focus goes back to the row that opened the drawer; where the table has been drawn again meanwhile (a read) it goes to the heading. */
let opener: HTMLElement | null = null
function openRow(p: ProviderStat, e: Event): void {
  opener = e.currentTarget as HTMLElement
  open.value = p
}
watch(open, async (now, was) => {
  if (now || !was) return
  await nextTick()
  setTimeout(() => {
    const active = document.activeElement
    if (active && active !== document.body && document.body.contains(active)) return
    if (opener?.isConnected) opener.focus()
    else heading.value?.focus()
  }, 0)
})

const why = computed(() => (errorsReasonKey(state.data?.errors) ? t(errorsReasonKey(state.data?.errors)) : undefined))
const percentileOptions = PERCENTILES.map((k) => ({ value: k, label: k.toUpperCase() }))

/** The in-flight requests of the model on one account: `在途 · 停滞或无输出`; a dash without the live read. */
/** The live read when it covers the model on show (it may be of another model: the page's filter). */
const live = computed(() => (props.live && (!props.live.model || props.live.model === model.value) ? props.live : null))
const liveOf = (p: ProviderStat) => (live.value ? accountLive(live.value, model.value, p.account_id) : null)
const liveCell = (p: ProviderStat): string => {
  if (!live.value) return DASH
  const c = liveOf(p)
  return c ? `${formatNumber(c.in_flight)} · ${formatNumber(c.silent)}` : '0 · 0'
}
const liveOnly = computed(() => (state.data && model.value ? liveOnlyAccounts(live.value, model.value, state.data.providers.map((p) => p.account_id)) : []))
/** TPOT samples of the streams, the streams without a first token, the streams cut before their usage. */
const coverageCell = (p: ProviderStat): string =>
  p.stream_requests === undefined ? DASH : t('dash.south.coverageCell', { tpot: coverageText(p.tpot.samples, p.stream_requests), censored: formatNumber(p.ttft_censored ?? 0), incomplete: formatNumber(p.incomplete ?? 0) })

const numeric = computed<Array<{ key: string; label: string; help?: string; cell: (p: ProviderStat) => string; tone?: (p: ProviderStat) => string }>>(() => {
  const k = percentile.value
  // The four columns the switch changes say which percentile they show, and come right after the success rate: at
  // 1280px the table scrolls sideways, and the switch has to change something in sight.
  const at = (label: string): string => `${label} ${k.toUpperCase()}`
  const c = (v: number | null): string => (v === null ? DASH : formatCompact(v))
  const errors = state.data?.errors
  return [
    { key: 'requests', label: t('dash.south.requests'), cell: (p) => formatNumber(p.requests) },
    { key: 'live', label: t('dash.south.live'), help: t('dash.south.liveHelp'), cell: liveCell, tone: (p) => ((liveOf(p)?.silent ?? 0) > 0 ? 'font-semibold text-danger-500' : '') },
    { key: 'success', label: t('dash.south.successRate'), cell: (p) => successText(p.success_rate, errors) },
    { key: 'ttft', label: at('TTFT'), cell: (p) => ttftText(p, k) },
    { key: 'tpot', label: at('TPOT'), cell: (p) => tpotText(p, k) },
    { key: 'rate', label: at(t('dash.south.rate')), cell: (p) => outputRateText(p, k) },
    { key: 'duration', label: at(t('dash.south.duration')), cell: (p) => durationText(p, k) },
    { key: 'input', label: t('dash.south.input'), cell: (p) => formatCompact(p.prompt_tokens) },
    { key: 'output', label: t('dash.south.output'), cell: (p) => formatCompact(p.output_tokens) },
    { key: 'total', label: t('dash.south.total'), cell: (p) => formatCompact(p.total_tokens) },
    { key: 'share', label: t('dash.south.share'), cell: (p) => pctText(p.token_share) },
    { key: 'cache', label: t('dash.south.cacheHit'), cell: (p) => pctText(p.cache_hit_rate) },
    { key: 'islosl', label: 'ISL / OSL', cell: (p) => `${c(p.isl)} / ${c(p.osl)}` },
    { key: 'coverage', label: t('dash.south.coverage'), help: t('dash.south.coverageHelp'), cell: coverageCell, tone: (p) => ((p.ttft_censored ?? 0) + (p.incomplete ?? 0) > 0 ? 'text-warning-700' : '') },
    { key: 'cost', label: t('dash.south.cost'), cell: (p) => formatMoney(p.actual_cost) }
  ]
})
</script>
