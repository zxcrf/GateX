<template>
  <Page>
    <DashboardTabs />

    <SystemMetrics :state="stats" :active="active" @retry="loadStats" @retry-active="loadActive" />

    <!-- Above this line is "now"; everything below follows the window. The filters stay at the top of the content while it scrolls
         (above the cards and their chart tooltips, below drawers and popovers); the line under them is the divide. -->
    <div class="sticky top-0 z-20 -mx-5 border-b border-border bg-surface px-5 py-2" data-test="dash-filter-dock">
      <DashFilterBar :range="range" :granularity="granularity" :busy="busy" @update:range="onRange" @update:granularity="(g) => (granularity = g)" @refresh="refresh" />
    </div>

    <RangeMetrics :tokens="totals" :latency="summary" :previous="previous" @retry-tokens="loadModels" @retry-latency="loadSummary" />

    <!-- The errors of the window come first under its figures; the usage charts stand between them and the ops charts (the slot). -->
    <OpsPanels :range="range" :refresh-token="opsToken" :granularity="granularity" :model="model">
      <div class="grid grid-cols-1 gap-4 xl:grid-cols-12">
        <ModelDistribution class="xl:col-span-4" :state="models" :selected="model" :options="modelNames" @update:selected="(m) => (model = m)" @retry="loadModels" @open="openModel" />
        <TokenTrend class="xl:col-span-8" :state="trendView" :title="t('dash.trend.tokens')" test-id="dash-token-trend" @retry="loadTrend" />
      </div>
      <!-- The two charts that carry the first-token time, side by side to be read against each other. -->
      <div class="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <TtftPrefillTrend :state="latView" @retry="loadLatTrend" />
        <TokenTtftTrend :state="trendView" :latency-error="latTrend.error" @retry="loadTrend" @retry-latency="loadLatTrend" />
      </div>
    </OpsPanels>

    <TaskSplit :state="tasks" :selected="taskTag" @retry="loadTasks" @select="(tag) => (taskTag = tag)" />
    <TaskDrill v-if="taskTag" :tag="taskTag" :task-name="taskTitle" :params="taskParams" @open-model="openModel" @open-user="openUser" />
    <TaskApps :state="taskApps" @retry="loadTaskApps" />

    <UsageRanking :load="loadRanking" :reload-key="rankKey" :export-label="rankExportLabel" :export-zone="getZone()" @open="openRanked" @busy="(b: boolean) => !b && (rankRefreshing = false)" />

    <SouthSection :range="range" :granularity="granularity" :refresh-token="opsToken" :models="models.data" :models-loading="models.loading" :preferred="model" :live="live.state.data" />
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { getPlatformStats, type PlatformModelStat, type PlatformStats, type PlatformTrendPoint } from '@/api/adminDashboard'
import { getActiveMembers, getLatencySummary, getLatencyTrend, getTaskApps, getTaskStats, type ActiveMembers, type LatencySummary, type LatencyTrend, type TaskApps as TaskAppsData, type TaskStats } from '@/api/dashboardAdmin'
import { getPlatformRanking, type RankingItem, type RankingQuery } from '@/api/usageRanking'
import { Page } from '@/components/house'
import { loaded, type Loaded } from '@/views/platform/ops/loaded'
import { sumModels, trendRows, type TokenTotals, type TrendRow } from './dashboardMetrics'
import { bucketKeys, drillRangeQuery, fitGranularity, gatexWindow, granularityFromQuery, localInput, previousWindow, rangeFromQuery, rangeQuery, refreshedRange, windowTrend, type DashRange, type Granularity, type PreviousWindow } from './dashboardRange'
import { readModels, readTrend } from './dashboardSources'
import DashboardTabs from './DashboardTabs.vue'
import { runPanel, type PanelView } from './panel'
import { useLiveDashboard } from './useLiveDashboard'
import DashFilterBar from './parts/DashFilterBar.vue'
import ModelDistribution from './parts/ModelDistribution.vue'
import TaskApps from './parts/TaskApps.vue'
import TaskDrill from './parts/TaskDrill.vue'
import TaskSplit from './parts/TaskSplit.vue'
import OpsPanels from './parts/OpsPanels.vue'
import SouthSection from './parts/SouthSection.vue'
import RangeMetrics from './parts/RangeMetrics.vue'
import SystemMetrics from './parts/SystemMetrics.vue'
import TokenTrend from './parts/TokenTrend.vue'
import TokenTtftTrend from './parts/TokenTtftTrend.vue'
import TtftPrefillTrend from './parts/TtftPrefillTrend.vue'
import UsageRanking from './parts/UsageRanking.vue'
// (the window, and so the export's file name and times, are in the dashboard's zone)
import { getZone } from '@/utils/serverZone'

/**
 * 仪表盘 · 全平台 (platform administrator), after AIStack's admin dashboard. The window (to the minute, in the
 * SERVER's zone), the granularity, the model and the ranking order live in the address. Every block reads and fails
 * on its own. The figures of the window are the sum of the model split (GateX reads it to the minute); the trend is
 * upstream's whole days, cut to the window's hours (dashboardRange.ts).
 */
const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()

const first = (v: unknown): string => String(Array.isArray(v) ? v[0] : (v ?? '')).trim()
const range = ref<DashRange>(rangeFromQuery(route.query))
// The address's granularity where the window allows it; else the window's default (`defaultGranularity`).
const granularity = ref<Granularity>(granularityFromQuery(route.query.granularity, range.value))
const model = ref(first(route.query.model))
/** The ranking's own address parameters (UsageRanking writes them); the page keeps them when it rewrites its own. */
const RANK_QUERY = ['rank', 'sort_by', 'sort_order'] as const
const rankQuery = (): Record<string, string> => Object.fromEntries(RANK_QUERY.filter((k) => first(route.query[k])).map((k) => [k, first(route.query[k])]))

watch(
  [range, granularity, model],
  () => void router.replace({ query: { ...rangeQuery(range.value), granularity: granularity.value, ...(model.value ? { model: model.value } : {}), ...rankQuery() } }),
  { immediate: true }
)

/**
 * The requests in flight now (every few seconds; of the page's model, else of every model), for the south table's
 * 在途 · 停滞 column and its note of accounts busy outside the window. The 实时在途 block itself is on 运维监控 alone,
 * so the latency of the last minutes is not asked for (`latency=0`).
 */
const live = useLiveDashboard(() => model.value, () => true, { latency: false })
const stats = reactive(loaded<PlatformStats>())
const active = reactive(loaded<ActiveMembers>())
const trend = reactive(loaded<PlatformTrendPoint[]>())
const summary = reactive(loaded<LatencySummary>())
const latTrend = reactive(loaded<LatencyTrend>())
const models = reactive(loaded<PlatformModelStat[]>())
const tasks = reactive(loaded<TaskStats>())
const taskApps = reactive(loaded<TaskAppsData>())
/** Bumped to make the ops panels (which read on their own) read again with a fixed window. */
const opsToken = ref(0)
/** Bumped by a refresh to make the ranking (which reads on its own) read again. */
const rankToken = ref(0)
/** A refresh is waiting for the ranking's read (its own searches and pages do not spin the refresh button). */
const rankRefreshing = ref(false)
const panels = (): Array<Loaded<unknown>> => [stats, active, trend, summary, latTrend, models, tasks, taskApps]
const busy = computed(() => rankRefreshing.value || panels().some((p) => p.loading))
const failed = (): string => t('house.list.loadFailed')

/** Trend answers kept until a refresh: a switch from hours to days and back asks nothing. */
const trendCache = new Map<string, PlatformTrendPoint[]>()
const latCache = new Map<string, LatencyTrend>()
const memoKey = (): string => `${range.value.start.getTime()}~${range.value.end.getTime()}|${model.value}|${granularity.value}`

/**
 * The window the cards are compared with, read with the very same reads (the model split, the latency summary). Those two answers
 * are kept by window until a refresh (which keeps only the comparison window, lying in the past): going one period back (‹) then
 * finds the window it moves to already read as the comparison. The trends are kept the same way, by window and granularity.
 * A comparison fails on its own and shows no hint, never an error card.
 */
const prevModels = reactive(loaded<PlatformModelStat[]>())
const prevSummary = reactive(loaded<LatencySummary>())
const modelsCache = new Map<string, PlatformModelStat[]>()
const summaryCache = new Map<string, LatencySummary>()
const windowKey = (w: Pick<DashRange, 'start' | 'end'>): string => `${w.start.getTime()}~${w.end.getTime()}`
const prevWindow = computed(() => previousWindow(range.value))

const scope = () => (model.value ? { model: model.value } : {})
const loadStats = () => runPanel(stats, (s) => getPlatformStats(s), failed())
/** Yesterday and this month's active members: "now" like the cards (the window does not move them). */
const loadActive = () => runPanel(active, (s) => getActiveMembers(s), failed())
const loadTrend = () => runPanel(trend, (s) => readTrend(range.value, scope(), granularity.value, s), failed(), { cache: trendCache, key: memoKey() })
const readSummary = (w: Pick<DashRange, 'start' | 'end'>, s: AbortSignal): Promise<LatencySummary> => getLatencySummary({ ...gatexWindow(w), ...scope() }, s)
const summaryKey = (w: Pick<DashRange, 'start' | 'end'>): string => `${windowKey(w)}|${model.value}`
const loadSummary = () => runPanel(summary, (s) => readSummary(range.value, s), failed(), { cache: summaryCache, key: summaryKey(range.value) })
const loadPrevSummary = () => runPanel(prevSummary, (s) => readSummary(prevWindow.value, s), failed(), { cache: summaryCache, key: summaryKey(prevWindow.value) })
const loadLatTrend = () => runPanel(latTrend, (s) => getLatencyTrend({ ...gatexWindow(range.value), ...scope(), granularity: granularity.value }, s), failed(), { cache: latCache, key: memoKey() })
/** The split of every model: the window's figures, the distribution and the candidates of the model filter. */
const loadModels = () => runPanel(models, (s) => readModels(range.value, {}, s), failed(), { cache: modelsCache, key: windowKey(range.value) })
const loadPrevModels = () => runPanel(prevModels, (s) => readModels(prevWindow.value, {}, s), failed(), { cache: modelsCache, key: windowKey(prevWindow.value) })
/** 任务类型: the window's task split, narrowed by the model. */
const loadTasks = () => runPanel(tasks, (s) => getTaskStats({ ...gatexWindow(range.value), ...scope() }, s), failed())
/** 按应用: the window's labelled calls by application, narrowed by the model. */
const loadTaskApps = () => runPanel(taskApps, (s) => getTaskApps({ ...gatexWindow(range.value), ...scope() }, s), failed())
/** The task opened below the treemap ('' none); it stays open across windows while the window still has it. */
const taskTag = ref('')
watch(
  () => tasks.data,
  (d) => {
    if (d && taskTag.value && !d.tags.some((x) => x.tag === taskTag.value)) taskTag.value = ''
  }
)
const taskParams = computed(() => ({ ...gatexWindow(range.value), ...scope() }))
const taskTitle = computed(() => {
  const [macro, sub] = taskTag.value.split(':')
  const name = (k: string, v: string) => (te(k) ? t(k) : v)
  return `${name(`dash.tasks.macro.${macro}`, macro)} · ${name(`dash.tasks.sub.${sub}`, sub)}`
})
/** 用量排行 reads on its own (UsageRanking); the window and the model narrow it, and a change of either reads page 1 again. */
const loadRanking = (q: RankingQuery, s: AbortSignal) => getPlatformRanking({ ...gatexWindow(range.value), ...scope(), ...q }, s)
const rankKey = computed(() => `${windowKey(range.value)}|${model.value}|${rankToken.value}`)
/** The export's file names the window to the minute (a rolling hour is not a day) and the model that narrows it. */
const rankExportLabel = computed(() => {
  const at = (d: Date) => localInput(d).replace('T', ' ')
  return `${at(range.value.start)}至${at(range.value.end)}${model.value ? `-${model.value}` : ''}`
})
/** Everything that follows the window (the cards of the system are "now" and do not). */
function loadWindow(): void {
  void loadTrend()
  void loadSummary()
  void loadLatTrend()
  void loadModels()
  void loadPrevModels()
  void loadPrevSummary()
  void loadTasks()
  void loadTaskApps()
}

void loadStats()
void loadActive()
loadWindow()
watch([range, granularity, model], ([r, g, m], [pr, pg, pm]) => {
  if (r !== pr) return loadWindow()
  if (g !== pg || m !== pm) {
    void loadTrend()
    void loadLatTrend()
  }
  // The model narrows the summary (and the ranking, through rankKey); the model split is of every model.
  if (m !== pm) {
    void loadSummary()
    void loadPrevSummary()
    void loadTasks()
    void loadTaskApps()
  }
})
onBeforeUnmount(() => [...panels(), prevModels, prevSummary].forEach((p) => (p as Loaded<unknown>).controller?.abort()))

/** A window the granularity cannot be read for (minutes past 24 hours, hours past 7 days) takes the window's default. */
function onRange(r: DashRange): void {
  granularity.value = fitGranularity(granularity.value, r)
  range.value = r
}
/** Empties a cache but keeps one answer: the comparison window, which lies in the past and cannot have changed. */
function clearExcept<T>(cache: Map<string, T>, keep: string): void {
  const kept = cache.get(keep)
  cache.clear()
  if (kept !== undefined && prevWindow.value.end.getTime() <= Date.now()) cache.set(keep, kept)
}
/** A rolling window or a quick range moves with the clock (which re-reads every block); a fixed one re-reads. 系统指标 is read either way. */
function refresh(): void {
  trendCache.clear()
  latCache.clear()
  clearExcept(modelsCache, windowKey(prevWindow.value))
  clearExcept(summaryCache, summaryKey(prevWindow.value))
  void loadStats()
  void loadActive()
  // (a rolling window moved within the same minute keeps its key: the ranking is asked again either way)
  rankToken.value++
  rankRefreshing.value = true
  const next = refreshedRange(range.value)
  // (through the path of any change of window: a window that grew past 7 days is read by day)
  if (next !== range.value) onRange(next)
  else {
    loadWindow()
    opsToken.value++
  }
}

/** The figures of the window: the sum of the model split (a chosen model: its row). */
const totals = computed<PanelView<TokenTotals>>(() => ({ loading: models.loading, error: models.error, data: models.data ? sumModels(models.data, model.value) : null }))
const rowsOf = computed<TrendRow[] | null>(() => (trend.data ? trendRows(bucketKeys(range.value, granularity.value), windowTrend(trend.data, range.value), latTrend.data?.buckets ?? [], granularity.value) : null))
const trendView = computed<PanelView<TrendRow[]>>(() => ({ loading: trend.loading, error: trend.error, data: rowsOf.value }))
/** The first-token chart's rows: GateX's latency trend alone on the window's grid (upstream's tokens play no part). */
const latView = computed<PanelView<TrendRow[]>>(() => ({
  loading: latTrend.loading,
  error: latTrend.error,
  data: latTrend.data ? trendRows(bucketKeys(range.value, granularity.value), [], latTrend.data.buckets, granularity.value) : null
}))
/** The comparison of the range cards: what the previous window read, and how to name it. Failed or still reading: no hint. */
const previous = computed<{ tokens: TokenTotals | null; latency: LatencySummary | null; label: PreviousWindow['label'] }>(() => ({
  tokens: prevModels.data ? sumModels(prevModels.data, model.value) : null,
  latency: prevSummary.data,
  label: prevWindow.value.label
}))
const modelNames = computed(() => (models.data ?? []).map((m) => m.model))

/** A drill-down is asked for the window the page is on: the rolling one stays rolling (`range=24h`), a fixed one is named. */
const drillQuery = () => ({ ...drillRangeQuery(range.value), granularity: granularity.value })
const openModel = (m: string): void => void router.push({ path: '/platform/dashboard/models', query: { ...drillQuery(), model: m } })
/** A caller of a task opens their page. */
const openUser = (id: string): void => void router.push({ path: `/platform/dashboard/users/${id}`, query: drillQuery() })
/** A ranked member (or upstream user) opens their page; a ranked key opens it narrowed to that key. */
const openRanked = (r: RankingItem, target: 'user' | 'key'): void =>
  void router.push({ path: `/platform/dashboard/users/${r.native_user_id}`, query: { ...drillQuery(), ...(target === 'key' && r.key_id ? { key: String(r.key_id) } : {}) } })
</script>
