import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import type { PlatformModelStat, PlatformTrendPoint } from '@/api/adminDashboard'
import { getLatencySummary, getLatencyTrend, type LatencySummary, type LatencyTrend } from '@/api/dashboardAdmin'
import { loaded, type Loaded } from '@/views/platform/ops/loaded'
import { sumModels, trendRows, type TokenTotals, type TrendRow } from './dashboardMetrics'
import { bucketKeys, drillRangeQuery, fitGranularity, gatexWindow, granularityFromQuery, rangeFromQuery, refreshedRange, windowTrend, type DashRange, type Granularity } from './dashboardRange'
import { readModels, readTrend } from './dashboardSources'
import { idlePanel, runPanel, type PanelView } from './panel'

/** What a drill-down page narrows the whole platform to: a user, a model, or both. */
export interface DrillScope {
  user_id?: number
  model?: string
}

/** The figures of the window with the per-minute rates the overview shows. */
export type DrillTotals = TokenTotals & { rpm: number; tpm: number }

/**
 * The data of a drill-down page (model, user, user x model): the window and granularity (kept in the address with
 * `extraQuery`), the overview figures, the three trends and, for a user, the model split. Every block reads and
 * fails on its own.
 *
 * The overview is the sum of the model split of the scope (GateX's /models, read to the minute: exactly the window's
 * figures; the same read is a user's model split); its per-minute rates are those sums over the minutes from the start
 * to the end of the window, or to now while the end is still ahead. The token and request trends follow the chosen
 * granularity and, for a user, the chosen API key (the key narrows the trends only); the latency trend is its own read,
 * with its own state. A trend asked before and not refreshed since is not asked again.
 * A quick range stays named in the address (`range=today`, `24h` ...; refreshing computes it again from the clock).
 */
export function useDrill(o: { scope: () => DrillScope; keyId?: () => number; enabled?: () => boolean; extraQuery?: () => Record<string, string> }) {
  const { t } = useI18n()
  const route = useRoute()
  const router = useRouter()

  const range = ref<DashRange>(rangeFromQuery(route.query))
  // The address's granularity where the window allows it; else the window's default (`defaultGranularity`).
  const granularity = ref<Granularity>(granularityFromQuery(route.query.granularity, range.value))
  const keyId = (): number => o.keyId?.() ?? 0

  /** The window as every drill-down keeps it in its address. */
  const windowQuery = (): Record<string, string> => ({ ...drillRangeQuery(range.value), granularity: granularity.value }) as Record<string, string>
  /** The window as the dashboard home reads it: the same one, named the same way. */
  const homeQuery = windowQuery
  watch(
    [range, granularity, () => JSON.stringify(o.extraQuery?.() ?? {})],
    () => void router.replace({ query: { ...(o.extraQuery?.() ?? {}), ...windowQuery() } }),
    { immediate: true }
  )

  const models = reactive(loaded<PlatformModelStat[]>())
  const chart = reactive(loaded<PlatformTrendPoint[]>())
  const summary = reactive(loaded<LatencySummary>())
  const latTrend = reactive(loaded<LatencyTrend>())
  const panels = (): Array<Loaded<unknown>> => [models, chart, summary, latTrend]
  const busy = computed(() => panels().some((p) => p.loading))
  const failed = (): string => t('house.list.loadFailed')

  const trendCache = new Map<string, PlatformTrendPoint[]>()
  const latCache = new Map<string, LatencyTrend>()
  const memoKey = (): string => `${range.value.start.getTime()}~${range.value.end.getTime()}|${JSON.stringify(o.scope())}|${keyId()}|${granularity.value}`
  const keyScope = () => (keyId() ? { api_key_id: keyId() } : {})

  const loadModels = () => runPanel(models, (s) => readModels(range.value, o.scope(), s), failed())
  const loadChart = () => runPanel(chart, (s) => readTrend(range.value, { ...o.scope(), ...keyScope() }, granularity.value, s), failed(), { cache: trendCache, key: memoKey() })
  const loadSummary = () => runPanel(summary, (s) => getLatencySummary({ ...gatexWindow(range.value), ...o.scope() }, s), failed())
  const loadLatTrend = () => runPanel(latTrend, (s) => getLatencyTrend({ ...gatexWindow(range.value), ...o.scope(), ...keyScope(), granularity: granularity.value }, s), failed(), { cache: latCache, key: memoKey() })

  /** A page asked about something it does not have (no model in its address) reads nothing. */
  const on = (): boolean => o.enabled?.() ?? true
  function loadAll(): void {
    if (!on()) {
      panels().forEach(idlePanel)
      return
    }
    void loadModels()
    void loadChart()
    void loadSummary()
    void loadLatTrend()
  }
  loadAll()
  // One watcher for the three: a window picked together with a granularity (a long window cannot be hourly) is ONE round of reads.
  watch([range, granularity, keyId], ([r, g, k], [pr, pg, pk]) => {
    if (!on()) return
    if (r !== pr) return loadAll()
    if (g !== pg || k !== pk) {
      void loadChart()
      void loadLatTrend()
    }
  })
  onBeforeUnmount(() => panels().forEach((p) => p.controller?.abort()))

  /** A window the granularity cannot be read for (minutes past 24 hours, hours past 7 days) takes the window's default. */
  function setRange(r: DashRange): void {
    granularity.value = fitGranularity(granularity.value, r)
    range.value = r
  }
  /** A rolling window moves to now, and so does one that runs up to now (today so far); a fixed one is read again (nothing kept from before). */
  function refresh(): void {
    trendCache.clear()
    latCache.clear()
    const next = refreshedRange(range.value)
    if (next !== range.value) setRange(next)
    else {
      loadAll()
      readToken.value++
    }
  }
  /** Bumped by a refresh of a fixed window: what reads on its own (the south-bound split) reads again. */
  const readToken = ref(0)

  const totals = computed<PanelView<DrillTotals>>(() => {
    const d = models.data ? sumModels(models.data) : null
    // From the start to the end of the window; to now while its end is still ahead.
    const minutes = (Math.min(range.value.end.getTime(), Date.now()) - range.value.start.getTime()) / 60_000
    const per = (n: number): number => (minutes > 0 ? n / minutes : 0)
    return { loading: models.loading, error: models.error, data: d ? { ...d, rpm: per(d.requests), tpm: per(d.total) } : null }
  })
  const keys = (): string[] => bucketKeys(range.value, granularity.value)
  /** The token and request trends: the tokens on the window's grid (upstream's by day or hour, GateX's by the minute). */
  const rows = computed<PanelView<TrendRow[]>>(() => ({
    loading: chart.loading,
    error: chart.error,
    data: chart.data ? trendRows(keys(), windowTrend(chart.data, range.value), [], granularity.value) : null
  }))
  /** The latency trend: GateX's, on the same grid, with its own loading and error (it does not wait for, or fail with, the tokens). */
  const latRows = computed<PanelView<TrendRow[]>>(() => ({
    loading: latTrend.loading,
    error: latTrend.error,
    data: latTrend.data ? trendRows(keys(), [], latTrend.data.buckets, granularity.value) : null
  }))

  return { range, granularity, readToken, busy, summary, latTrend, models, totals, rows, latRows, setRange, refresh, windowQuery, homeQuery, loadChart, loadSummary, loadLatTrend, loadModels }
}
