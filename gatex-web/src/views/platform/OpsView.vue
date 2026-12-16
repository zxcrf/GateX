<template>
  <Page>
    <!-- The upstream switch is off: nothing is collected, and where to turn it on (系统设置). -->
    <section v-if="disabled" class="gx-card" data-test="ops-disabled">
      <GxEmptyState :title="t('ops.disabledTitle')" :description="t('ops.disabledDesc')">
        <template #action>
          <RouterLink to="/platform/settings" class="gx-btn gx-btn-md gx-btn-default" data-test="ops-settings-link">
            {{ t('models.openSettings') }}
          </RouterLink>
        </template>
      </GxEmptyState>
    </section>

    <template v-else>
      <!-- One card holds what to look at first: health and the rate now, the seven figures of the window, the system. -->
      <OpsOverviewCard>
        <template #header>
          <OpsFilterBar :filters="filters" :groups="groups" :models="models" @update:filters="setFilters" />
          <!-- A model is picked: the server that ignored it is named (its figures are every model's), and what the model does not narrow. -->
          <span v-if="modelIgnored" class="text-caption text-warning-700" data-test="ops-model-unsupported">{{ t('ops.modelUnsupported') }}</span>
          <span v-else-if="filters.model" class="text-caption text-fg-muted max-sm:hidden" data-test="ops-model-scope">{{ t('ops.modelScopeNote') }}</span>
          <div class="flex items-center gap-2">
            <!-- The overview (health, diagnosis, the tiles) is the snapshot's: when its refresh fails what is shown is old, and says so where the time of the data is written. -->
            <span v-if="staleOf(snapshot, stale)" class="text-caption text-warning-700 tabular-nums" data-test="ops-stale-overview">{{ staleOf(snapshot, stale) }}</span>
            <span v-else-if="updatedAt" class="text-caption text-fg-muted tabular-nums max-sm:hidden" data-test="ops-updated">{{ t('ops.updatedAt', { time: updatedAt }) }}</span>
            <GxButton size="md" :loading="refreshing" :aria-label="t('ops.refresh')" :title="t('ops.refresh')" data-test="ops-refresh" @click="refreshAll">
              <template #icon><GxIcon name="refresh" /></template>
            </GxButton>
          </div>
        </template>
        <template #live>
          <OpsHealthPanel :overview="overview" />
          <OpsRealtimePanel
            class="min-w-[170px]"
            :realtime="realtime.data"
            :window="realtimeWindow"
            :windows="realtimeWindows"
            :stale="staleOf(realtime, stale)"
            :error="realtime.error"
            :trend="qpsTrend"
            @update:window="setRealtimeWindow"
            @retry="loadRealtime"
          />
        </template>
        <template #tiles>
          <OpsMetricCards :overview="overview" :thresholds="thresholds.data">
            <template #requests><GxButton size="sm" variant="link" data-test="ops-open-requests" @click="openRequests('all')">{{ t('ops.details') }}</GxButton></template>
            <template #sla><GxButton size="sm" variant="link" data-test="ops-open-sla" @click="openRequests('error')">{{ t('ops.details') }}</GxButton></template>
            <template #duration><GxButton size="sm" variant="link" data-test="ops-open-duration" @click="openRequests('duration')">{{ t('ops.details') }}</GxButton></template>
            <template #ttft><GxButton size="sm" variant="link" data-test="ops-open-ttft" @click="openRequests('ttft')">{{ t('ops.details') }}</GxButton></template>
            <template #errors><GxButton size="sm" variant="link" data-test="ops-open-errors" @click="openErrors('request')">{{ t('ops.details') }}</GxButton></template>
            <template #upstream><GxButton size="sm" variant="link" data-test="ops-open-upstream" @click="openErrors('upstream')">{{ t('ops.details') }}</GxButton></template>
          </OpsMetricCards>
        </template>
        <template #system><OpsSystemCards :overview="overview" /></template>
      </OpsOverviewCard>
    </template>

    <!-- The gateway's requests in flight now (every model; not narrowed by the filters): the backlog the windowed figures only count once it ends.
         GateX's own read (/gatex/admin/dashboard/live), not an ops endpoint: it is here whether ops monitoring is on or off. -->
    <LiveInflight :state="live.state" breakdown @retry="live.read" />

    <template v-if="!disabled">
      <!-- Who is loaded, beside the throughput of the window. -->
      <div class="grid grid-cols-1 gap-4 xl:grid-cols-12" data-test="ops-trends">
        <!-- The panels that read on their own wait until the switch is known: a page that turns out to be off asks nothing. -->
        <OpsConcurrencyCard
          v-if="ready"
          class="xl:col-span-4"
          :platform="filters.platform"
          :group-id="filters.groupId"
          :refresh-token="refreshToken"
          @select-platform="(p) => setFilters({ ...filters, platform: p, groupId: null })"
          @select-group="(id) => setFilters({ ...filters, groupId: id })"
          @refused="refused = true"
        />
        <OpsThroughputCard
          class="xl:col-span-8"
          :snapshot="snapshot.data"
          :error="snapshot.error"
          :long-window="longWindow"
          :stale="staleOf(snapshot, stale)"
          :height="TREND_HEIGHT"
          @select-platform="(p) => setFilters({ ...filters, platform: p, groupId: null })"
          @select-group="(id) => setFilters({ ...filters, groupId: id })"
          @retry="loadSnapshot"
        />
      </div>

      <!-- Three small charts on one line, their plots level: how often the upstream is switched, how many errors, how long. -->
      <div class="grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,3fr)_minmax(0,5fr)_minmax(0,4fr)]" data-test="ops-charts">
        <OpsSwitchTrendCard :trend="switchTrend.data" :loading="switchTrend.loading" :error="switchTrend.error" :stale="staleOf(switchTrend, stale)" :height="TREND_HEIGHT" @retry="loadSwitch" />
        <OpsErrorTrendCard :snapshot="snapshot.data" :error="snapshot.error" :long-window="longWindow" :stale="staleOf(snapshot, stale)" :height="TREND_HEIGHT" @retry="loadSnapshot" />
        <OpsLatencyCard :latency="latency.data" :loading="latency.loading" :error="latency.error" :stale="staleOf(latency, stale)" :height="TREND_HEIGHT + CHART_FRAME" @retry="loadLatency" />
      </div>

      <!-- Which errors: by class and reason, an hour a column; a reason opens the list at its status codes. -->
      <OpsErrorDistCard :state="dist" :stale="staleOf(dist, stale)" selectable @open="(at) => openErrors('request', at.codes, at.view, at.owner)" @retry="loadDist" />

      <OpsAlertEvents v-if="ready" :refresh-token="refreshToken" @refused="refused = true" @configure="alertSettings = true" />
    </template>

    <template v-if="!disabled">
      <OpsErrorList :show="errors.open" :kind="errors.kind" :filters="filters" :open-codes="errors.codes" :open-view="errors.view" :open-owner="errors.owner" @close="errors.open = false" @update:kind="(k) => (errors.kind = k)" @open-detail="(id) => openDetail(errors.kind, id)" @refused="refused = true" />
      <OpsRequestList :show="requests.open" :open="requests.preset" :filters="filters" @close="requests.open = false" @open-error="(id) => openDetail('request', id)" @refused="refused = true" />
      <OpsErrorDetailDrawer :show="detail.open" :kind="detail.kind" :id="detail.id" @close="detail.open = false" @refused="refused = true" />
      <OpsAlertSettings :show="alertSettings" :groups="groups" @close="alertSettings = false" />
    </template>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { errorKey, errorMessage } from '@/api/errors'
import { getErrorSummary, type ErrorSummary } from '@/api/dashboardAdmin'
import {
  getOpsDashboardModels,
  getOpsLatency,
  getOpsMetricThresholds,
  getOpsRealtime,
  getOpsSnapshot,
  getOpsThroughputTrend,
  modelFilterIgnored,
  OPS_TIME_RANGES,
  type OpsErrorKind,
  type OpsErrorView,
  type OpsLatencyHistogram,
  type OpsMetricThresholds,
  type OpsRealtime,
  type OpsRealtimeWindow,
  type OpsSnapshot,
  type OpsThroughputTrend
} from '@/api/ops'
import { listAllGroups } from '@/api/team'
import type { GroupOption } from '@/api/types'
import { GxButton, GxEmptyState } from '@/components/base'
import { Page } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { usePolling } from '@/composables/usePolling'
import LiveInflight from '@/views/dashboard/parts/LiveInflight.vue'
import { useLiveDashboard } from '@/views/dashboard/useLiveDashboard'
import { useFeaturesStore } from '@/stores/features'
import { summaryQuery } from './ops/errorCategories'
import { loaded, num, staleOf as staleOfLoaded, type Loaded } from './ops/loaded'
import { defaultFilters, isCustom, queryOf, rangeMinutes, realtimeWindowsFor, switchQuery, type OpsFilters, type OpsRangeKey } from './ops/opsFilters'
import OpsAlertEvents from './ops/OpsAlertEvents.vue'
import OpsAlertSettings from './ops/OpsAlertSettings.vue'
import OpsConcurrencyCard from './ops/OpsConcurrencyCard.vue'
import OpsErrorDetailDrawer from './ops/OpsErrorDetailDrawer.vue'
import OpsErrorDistCard from './ops/OpsErrorDistCard.vue'
import OpsErrorList from './ops/OpsErrorList.vue'
import OpsErrorTrendCard from './ops/OpsErrorTrendCard.vue'
import OpsFilterBar from './ops/OpsFilterBar.vue'
import OpsLatencyCard from './ops/OpsLatencyCard.vue'
import OpsHealthPanel from './ops/OpsHealthPanel.vue'
import OpsMetricCards from './ops/OpsMetricCards.vue'
import OpsOverviewCard from './ops/OpsOverviewCard.vue'
import OpsRealtimePanel from './ops/OpsRealtimePanel.vue'
import OpsRequestList from './ops/OpsRequestList.vue'
import OpsSwitchTrendCard from './ops/OpsSwitchTrendCard.vue'
import OpsSystemCards from './ops/OpsSystemCards.vue'
import OpsThroughputCard from './ops/OpsThroughputCard.vue'
import type { RequestPreset } from './ops/requestPresets'

/**
 * 运维监控 (platform administrator) over upstream's ops endpoints: read only, but for 告警设置 (the alert rules and
 * who gets the alert e-mails, OpsAlertSettings). Silences, runtime settings and system logs have no GateX page (the
 * upstream console is hidden).
 *
 * Filters (platform, group, model, window) reach every windowed read and the URL. The model does not narrow the
 * realtime rate and the concurrency (their endpoints have no model), and the page says so; a server that ignores
 * the model (no `filter_applied` in its answer) is named, since its figures are every model's. Refresh: the realtime rate every
 * POLL_MS, the other panels every second tick; nothing is asked while the tab is hidden (usePolling). A
 * refresh that fails keeps what is on screen and marks that panel with the time its data is from; a panel only
 * shows an error box when it has nothing to show. The time in the header is the last moment the windowed
 * panels were all fresh. When the server stops answering, the pace slows (usePolling). Numbers a server leaves
 * out read as 0 or `-`, never `NaN`.
 *
 * Deep links: `?open_error_details=1&error_type=request|upstream` opens the error list at that kind.
 */
const { t } = useI18n()
const features = useFeaturesStore()
const route = useRoute()
const router = useRouter()

const POLL_MS = 15000

/* ---- the filters, and the URL they live in ---- */
const KEYS = { range: 'tr', platform: 'platform', group: 'group_id', model: 'model', start: 'start', end: 'end' } as const
const one = (v: unknown): string => (Array.isArray(v) ? String(v[0] ?? '') : typeof v === 'string' ? v : '')

function readFilters(): OpsFilters {
  const f = defaultFilters()
  const q = route.query
  const range = one(q[KEYS.range])
  if (range === 'custom') {
    const start = Date.parse(one(q[KEYS.start]))
    const end = Date.parse(one(q[KEYS.end]))
    // A window the server would refuse (longer than 30 days) is the default window, like any other nonsense.
    if (Number.isFinite(start) && Number.isFinite(end) && end > start && end - start <= 30 * 86400000) Object.assign(f, { range: 'custom', start: new Date(start).toISOString(), end: new Date(end).toISOString() })
  } else if ((OPS_TIME_RANGES as readonly string[]).includes(range)) {
    f.range = range as OpsRangeKey
  }
  f.platform = one(q[KEYS.platform])
  const group = Number.parseInt(one(q[KEYS.group]), 10)
  f.groupId = Number.isFinite(group) && group > 0 ? group : null
  f.model = one(q[KEYS.model]).trim()
  return f
}

const filters = ref<OpsFilters>(readFilters())

function writeUrl(): void {
  const next: Record<string, unknown> = { ...route.query }
  for (const k of Object.values(KEYS)) delete next[k]
  const f = filters.value
  if (f.range !== '1h') next[KEYS.range] = f.range
  if (isCustom(f)) Object.assign(next, { [KEYS.start]: f.start, [KEYS.end]: f.end })
  if (f.platform) next[KEYS.platform] = f.platform
  if (f.groupId) next[KEYS.group] = String(f.groupId)
  if (f.model) next[KEYS.model] = f.model
  void router.replace({ query: next as Record<string, string> })
}

function setFilters(next: OpsFilters): void {
  const cur = filters.value
  // The realtime window must lie inside the window of the page: another window starts over at one minute.
  if (next.range !== cur.range || next.start !== cur.start || next.end !== cur.end) realtimeWindow.value = '1min'
  filters.value = next
}

const realtimeWindow = ref<OpsRealtimeWindow>('1min')
const realtimeWindows = computed(() => realtimeWindowsFor(filters.value))
/** From a day up the x axis carries the date (a day of buckets spans midnight). */
const longWindow = computed(() => rangeMinutes(filters.value) >= 24 * 60)

const realtime = reactive(loaded<OpsRealtime>())
const snapshot = reactive(loaded<OpsSnapshot>())
const switchTrend = reactive(loaded<OpsThroughputTrend>())
const latency = reactive(loaded<OpsLatencyHistogram>())
/** 错误分布: GateX's error summary of the page's window, platform and group. */
const dist = reactive(loaded<ErrorSummary>())
const thresholds = reactive(loaded<OpsMetricThresholds>())
const groups = ref<GroupOption[]>([])
/** The models with traffic in the window, platform and group: the options of the model filter. */
const models = ref<string[]>([])
let modelsController: AbortController | null = null
/** 告警设置 is open. */
const alertSettings = ref(false)
const overview = computed(() => snapshot.data?.overview ?? null)
/** A model is picked and the server's snapshot does not echo it: it ignored the parameter. */
const modelIgnored = computed(() => modelFilterIgnored(filters.value.model, snapshot.data) || modelFilterIgnored(filters.value.model, latency.data))
/** The QPS of each bucket of the window: the line under the realtime figures. */
const qpsTrend = computed(() => (snapshot.data?.throughput_trend?.points ?? []).map((p) => num(p.qps)))
/** The height of the plots of the trend charts, the same on every row. */
const TREND_HEIGHT = 160
/** What a trend chart adds around its plot (the legend line and the time axis): a chart without them (the bars) is given it, to stand level. */
const CHART_FRAME = 48

/** The endpoints answered 404 OPS_DISABLED (the switch is off, whatever the settings read said). */
const refused = ref(false)
const disabled = computed(() => refused.value || features.flags.ops_monitoring_enabled === false)
/** The last moment every windowed panel held fresh data (none failing): while one is stale this does not move. */
const updatedAt = ref('')
const refreshing = ref(false)
/** Bumped to make the panels that read on their own (concurrency, alerts) read again, on the page's cadence. */
const refreshToken = ref(0)
const clock = (seconds: boolean): string => new Date().toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', ...(seconds ? { second: '2-digit' } : {}) })
const sources = (): Array<Loaded<unknown>> => [realtime, snapshot, switchTrend, latency, dist]
const stale = (time: string): string => t('ops.stale', { time })
const staleOf = (s: Loaded<unknown>, text: (time: string) => string): string => staleOfLoaded(s, text)

/** One read of one panel. True unless it failed (a read that was superseded is not a failure). */
async function run<T>(state: Loaded<T>, fetch: (signal: AbortSignal) => Promise<T>): Promise<boolean> {
  state.controller?.abort()
  const mine = (state.controller = new AbortController())
  state.loading = true
  let ok = true
  try {
    const data = await fetch(mine.signal)
    if (mine.signal.aborted) return true
    ;(state as Loaded<unknown>).data = data
    state.error = ''
    state.at = clock(false)
    if (sources().every((s) => s.data !== null && !s.error)) updatedAt.value = clock(true)
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return true
    if (errorKey(e) === 'OPS_DISABLED') refused.value = true
    // `data` stays: the panel keeps showing it, marked with the time it is from.
    state.error = errorMessage(e, t('house.list.loadFailed'))
    ok = false
  }
  if (!mine.signal.aborted) state.loading = false
  return ok
}
const scope = () => ({ platform: filters.value.platform || undefined, group_id: filters.value.groupId })
const loadRealtime = () => run(realtime, (s) => getOpsRealtime(realtimeWindow.value, scope(), s))
const loadSnapshot = () => run(snapshot, (s) => getOpsSnapshot(queryOf(filters.value), s))
const loadSwitch = () => run(switchTrend, (s) => getOpsThroughputTrend(switchQuery(filters.value), s))
const loadLatency = () => run(latency, (s) => getOpsLatency(queryOf(filters.value), s))
const loadDist = () => run(dist, (s) => getErrorSummary(summaryQuery(filters.value), s))
/** The model options: a read that fails (or a server without the endpoint) leaves the picked model alone as an option. */
async function loadModels(): Promise<void> {
  modelsController?.abort()
  const mine = (modelsController = new AbortController())
  try {
    const list = await getOpsDashboardModels(queryOf({ ...filters.value, model: '' }), mine.signal)
    if (!mine.signal.aborted) models.value = list.map((m) => m.model)
  } catch {
    if (!mine.signal.aborted) models.value = []
  }
}
/** The thresholds only colour the cards: a read that fails leaves them as "none known". */
const loadThresholds = async (): Promise<void> => {
  try {
    thresholds.data = await getOpsMetricThresholds()
  } catch {
    thresholds.data = null
  }
}
/** The panels of the page's own window. */
const loadPanels = () => Promise.all([loadSnapshot(), loadSwitch(), loadLatency(), loadDist()])

async function loadGroups(): Promise<void> {
  try {
    groups.value = await listAllGroups()
  } catch {
    groups.value = []
  }
}

/** The button: everything again, now. */
async function refreshAll(): Promise<void> {
  refreshing.value = true
  refreshToken.value++
  try {
    await Promise.all([loadRealtime(), loadPanels(), loadThresholds(), loadModels()])
  } finally {
    refreshing.value = false
  }
}

/**
 * While the page says "switched off": is it still? The admin settings are read again; when they no longer
 * say off, the endpoint itself is asked, and only its answer brings the panels back (no flash of empty
 * panels for a switch that is still off).
 */
let recovering = false
async function recover(): Promise<void> {
  if (recovering) return
  recovering = true
  try {
    await features.refreshAdmin()
    if (features.flags.ops_monitoring_enabled === false) return
    if (refused.value) {
      const live = await getOpsRealtime(realtimeWindow.value, scope())
      Object.assign(realtime, { data: live, error: '', at: clock(false), loading: false })
      refused.value = false
    } else {
      void loadRealtime()
    }
    // The panels that read on their own start with the page coming back: they are not asked twice.
    void loadPanels()
    void loadThresholds()
    void loadModels()
  } catch {
    // still refused (or unreachable): the next check asks again
  } finally {
    recovering = false
  }
}

/** While switched off, the switch is looked at again on coming back to the tab and once a minute. */
const RECHECK_EVERY = 4
let ticks = 0
/** False when every read of the tick failed (the server is not answering): usePolling then slows down. */
async function tick(resumed: boolean): Promise<boolean> {
  ticks++
  if (disabled.value) {
    if (resumed || ticks % RECHECK_EVERY === 0) await recover()
    return true
  }
  // Back from a hidden tab everything on screen may be old: all panels at once.
  const all = resumed || ticks % 2 === 0
  if (all) {
    refreshToken.value++
    void loadModels()
  }
  const results = await Promise.all([loadRealtime(), ...(all ? [loadPanels().then((r) => r.some(Boolean))] : [])])
  return results.some(Boolean)
}
usePolling(tick, POLL_MS)

/** The switch is known (the settings were read): the panels that read on their own may start. */
const ready = ref(false)
/**
 * The live in-flight block, read at once and on its own cadence: it is GateX's own read, not an ops endpoint, so the
 * ops monitoring switch does not hold it back (the page shows it under the switched-off notice too).
 */
const live = useLiveDashboard()

onMounted(async () => {
  void loadGroups()
  await features.ensure({ admin: true })
  ready.value = true
  if (disabled.value) return
  // A link into the lists is followed only now that the switch is known (a page that is off opens nothing and asks nothing).
  applyDeepLink()
  void loadRealtime()
  void loadPanels()
  void loadThresholds()
  void loadModels()
})

// Another window, platform or group: the panels that depend on it are emptied and asked again, and the URL says it
// (the lists that are open follow it themselves).
watch(
  filters,
  () => {
    if (!realtimeWindows.value.includes(realtimeWindow.value)) realtimeWindow.value = '1min'
    writeUrl()
    // Another scope is not a refresh of the old one: its data is dropped (never marked "from 11:42"), and an
    // error of the old scope does not stand in for the skeleton of the new.
    for (const s of [realtime, snapshot, switchTrend, latency, dist] as Array<Loaded<unknown>>) {
      s.data = null
      s.error = ''
    }
    void loadRealtime()
    void loadSnapshot()
    void loadSwitch()
    void loadLatency()
    void loadDist()
    void loadModels()
  },
  { deep: true }
)

function setRealtimeWindow(w: OpsRealtimeWindow): void {
  realtimeWindow.value = w
  void loadRealtime()
}

onBeforeUnmount(() => {
  sources().forEach((s) => s.controller?.abort())
  modelsController?.abort()
})

/* ---- the lists behind the figures ---- */
const errors = reactive<{ open: boolean; kind: OpsErrorKind; codes: number[] | null; view: OpsErrorView; owner: string }>({ open: false, kind: 'request', codes: null, view: 'errors', owner: '' })
const requests = reactive<{ open: boolean; preset: RequestPreset }>({ open: false, preset: 'all' })
const detail = reactive<{ open: boolean; kind: OpsErrorKind; id: number | null }>({ open: false, kind: 'request', id: null })

function openErrors(kind: OpsErrorKind, codes: number[] | null = null, view: OpsErrorView = 'errors', owner = ''): void {
  Object.assign(errors, { open: true, kind, codes, view, owner })
}
function openRequests(preset: RequestPreset): void {
  Object.assign(requests, { open: true, preset })
}
function openDetail(kind: OpsErrorKind, id: number): void {
  Object.assign(detail, { open: true, kind, id })
}

/** `?open_error_details=1&error_type=upstream`: opens the error list at that kind, once, and takes the link out of the URL. */
function applyDeepLink(): void {
  if (!ready.value || disabled.value) return
  const open = one(route.query.open_error_details)
  if (open !== '1' && open !== 'true') return
  openErrors(one(route.query.error_type) === 'upstream' ? 'upstream' : 'request')
  const next = { ...route.query }
  delete next.open_error_details
  delete next.error_type
  void router.replace({ query: next as Record<string, string> })
}
watch(() => route.query.open_error_details, applyDeepLink)
</script>
