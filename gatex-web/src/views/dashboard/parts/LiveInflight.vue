<template>
  <!-- The frame keeps one height whatever the read says: nothing below comes and goes with the figures; only what the
       reader opens (the latency note) makes it taller. While there is nothing to show yet (first read, failed read,
       another model) an empty body of the same layout holds the place, under the skeleton or the error. -->
  <section class="gx-card min-w-0 p-4" data-test="live" :data-tone="health">
    <!-- Is it healthy right now: the verdict sits beside the title, before any figure. One line: what does not fit is cut, never wrapped. -->
    <header class="flex h-6 items-center justify-between gap-4">
      <div class="flex min-w-0 items-center gap-2 overflow-hidden">
        <h3 class="gx-card-title shrink-0" data-test="live-title">{{ t('dash.live.title') }}</h3>
        <GxStatusBadge v-if="data" class="shrink-0" :status="HEALTH_STATUS[health]" :label="t(`dash.live.health.${health}`)" data-test="live-health" />
        <GxTag v-if="data && model" class="min-w-0 truncate" tone="brand" :title="model" data-test="live-model">{{ model }}</GxTag>
        <GxTag v-if="data && data.scope !== 'cluster'" class="shrink-0" tone="warning" data-test="live-scope">{{ t('dash.live.local') }}</GxTag>
        <span v-else-if="data" class="shrink-0 whitespace-nowrap text-caption text-fg-muted tabular-nums" data-test="live-scope">{{ t('dash.live.cluster', { n: data.instances }) }}</span>
        <!-- What is not the whole truth: a tag each, the sentence in its title (it used to be a line of its own, there one read and gone the next). -->
        <GxTag v-if="data?.warning" class="shrink-0 cursor-help" tone="warning" :title="t('dash.live.localWarning')" data-test="live-warning">{{ t('dash.live.localWarningTag') }}</GxTag>
        <GxTag v-if="data && data.unpublished > 0" class="shrink-0 cursor-help" tone="warning" :title="t('dash.live.unpublished', { n: formatNumber(data.unpublished) })" data-test="live-unpublished">{{ t('dash.live.unpublishedTag', { n: formatNumber(data.unpublished) }) }}</GxTag>
      </div>
      <!-- Old figures say so where their time is written: the verdict beside the title already reads 数据过期. -->
      <span v-if="stale" class="shrink-0 whitespace-nowrap text-caption text-warning-700 tabular-nums" :title="state.error" data-test="live-stale">{{ t('dash.live.stale', { time: state.at }) }}</span>
      <span v-else class="shrink-0 whitespace-nowrap text-caption text-fg-muted tabular-nums" data-test="live-updated">
        <template v-if="state.at">{{ t('dash.live.updated', { time: state.at, seconds: LIVE_POLL_MS / 1000 }) }}</template>
      </span>
    </header>

    <div class="relative" data-test="live-body" :data-ghost="ghost ? 'true' : undefined">
      <!-- Side by side from 1280px: 5 / 3 / 4, the latency table never narrower than its three figures need. -->
      <div class="relative mt-4 grid grid-cols-1 xl:grid-cols-[minmax(0,5fr)_minmax(0,3fr)_minmax(356px,4fr)]" v-bind="unseen">
        <!-- How many, and in which phase: the bar is the whole of what is in flight. -->
        <div class="min-w-0 xl:pr-5" data-test="live-counts">
          <div class="flex flex-wrap items-baseline gap-x-2" :title="t('dash.live.inFlightHelp')" data-test="live-in-flight">
            <span class="gx-kpi-value gx-kpi-value-lg" data-test="live-value">{{ formatNumber(totals.in_flight) }}</span>
            <span class="text-body text-fg-muted">{{ t('dash.live.inFlight') }}</span>
            <span class="gx-kpi-hint">{{ t('dash.live.streams', { n: formatNumber(totals.stream) }) }}</span>
          </div>
          <div class="gx-meter mt-2" role="img" :aria-label="phaseSummary" data-test="live-phase-bar">
            <template v-for="p in phases" :key="p.key">
              <span v-if="p.value > 0" :class="PHASE_BAR[p.key]" :style="{ flexGrow: p.value }" :title="`${p.label} ${formatNumber(p.value)}`" :data-test="`live-bar-${p.key}`"></span>
            </template>
          </div>
          <!-- The five phases on one line down to 1280px (the column is about 360px there). -->
          <dl class="mt-3 flex flex-wrap gap-x-4 gap-y-3 2xl:gap-x-6">
            <div v-for="p in phases" :key="p.key" class="min-w-[52px]" :title="p.help" :data-test="`live-${p.key}`">
              <dt class="flex items-center gap-1.5 whitespace-nowrap text-caption text-fg-muted">
                <span :class="['h-2 w-2 shrink-0 rounded-sm', PHASE_BAR[p.key]]" aria-hidden="true"></span>
                {{ p.label }}
              </dt>
              <dd class="mt-0.5 text-md font-semibold tabular-nums" :class="p.tone" data-test="live-value">{{ formatNumber(p.value) }}</dd>
            </div>
          </dl>
          <!-- Two lines at most: the column stays shorter than 卡住与耗时 beside it, whatever the ages say. -->
          <p class="gx-kpi-hint mt-3 line-clamp-2" :title="agesText" data-test="live-ages">{{ agesText }}</p>
        </div>

        <!-- What is stuck or slow: nothing here is a figure of the phases above, each is a count across them. -->
        <div :class="ZONE" class="xl:px-5" data-test="live-attention">
          <h4 class="gx-card-section">{{ t('dash.live.attention') }}</h4>
          <dl class="mt-1.5">
            <div v-for="r in attention" :key="r.key" class="flex items-baseline justify-between gap-3 py-1" :title="r.help" :data-test="`live-${r.key}`">
              <dt class="truncate text-body text-fg-muted">{{ r.label }}</dt>
              <dd class="shrink-0 text-body font-medium tabular-nums" :class="r.tone" data-test="live-value">{{ r.text }}</dd>
            </div>
          </dl>
        </div>

        <!-- The last minutes' percentiles, alone and with the in-flight requests (lower bounds): a backlog lifts the right column first. -->
        <div :class="ZONE" class="xl:pl-5" data-test="live-latency">
          <div class="flex items-center gap-1">
            <h4 class="gx-card-section">{{ t('dash.live.latencyHead', { minutes: shown.window_minutes }) }}</h4>
            <!-- How the figures are counted: a button that opens the note under the table (mouse, touch and keyboard alike). -->
            <button
              v-if="shown.latency"
              type="button"
              class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption text-fg-muted hover:text-brand-500"
              :aria-expanded="noteOpen"
              :aria-controls="noteId"
              :aria-label="t('dash.live.latencyNoteToggle')"
              data-test="live-latency-note-toggle"
              @click="noteOpen = !noteOpen"
            >
              <GxIcon name="info" />
            </button>
          </div>
          <GxAlert v-if="!shown.latency" class="mt-2" type="error" data-test="live-latency-error">{{ t('dash.live.latencyFailed') }}</GxAlert>
          <template v-else>
            <div class="relative mt-0.5 overflow-x-auto">
              <table class="gx-table gx-table-compact gx-table-plain">
                <thead>
                  <tr>
                    <th><span class="sr-only">{{ t('dash.live.metricLabel') }}</span></th>
                    <th class="text-right">{{ t('dash.live.completedShort') }}</th>
                    <th class="text-right">{{ t('dash.live.withInFlightShort') }}</th>
                    <th class="text-right">{{ t('dash.live.lift') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="r in compare" :key="r.key" :data-test="`live-latency-${r.key}`">
                    <td class="whitespace-nowrap text-fg-muted">{{ metricLabel(r.key) }}</td>
                    <td class="whitespace-nowrap text-right tabular-nums" :title="samples(r.completed.sample_count)">{{ pairText(r.completed) }}<span class="sr-only">（{{ samples(r.completed.sample_count) }}）</span></td>
                    <td class="whitespace-nowrap text-right tabular-nums" :class="isLifted(r.lift) ? 'font-semibold text-danger-500' : 'text-fg'" :title="samples(r.all.sample_count)">{{ pairText(r.all) }}<span class="sr-only">（{{ samples(r.all.sample_count) }}）</span></td>
                    <td class="whitespace-nowrap text-right tabular-nums" :class="isLifted(r.lift) ? 'font-semibold text-danger-500' : QUIET">{{ liftText(r.lift) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p v-show="noteOpen" :id="noteId" class="gx-kpi-hint mt-2" data-test="live-latency-note">
              {{ t('dash.live.latencyNote', { requests: formatNumber(shown.latency.completed_requests), censored: formatNumber(shown.latency.ttft_censored), incomplete: formatNumber(shown.latency.incomplete), waiting: formatNumber(shown.latency.in_flight_ttft_censored) }) }}
              {{ t('dash.live.latencySamples', { ttft: formatNumber(shown.latency.completed.ttft.sample_count), tpot: formatNumber(shown.latency.completed.tpot.sample_count), duration: formatNumber(shown.latency.completed.duration.sample_count) }) }}
            </p>
          </template>
        </div>
        <!-- (out of the grid's flow, and seen although the body under it is not) -->
        <GxSkeleton v-if="ghost && !state.error" class="visible absolute inset-0" height="100%" />
      </div>

      <!-- Where the requests are: per model and account (the page without a model filter), or the longest-running ones.
           One box of a fixed height (the heading and eight rows), whatever the rows: more scroll inside it under the
           heading, none leave the box empty in its middle. The tab is the reader's: a stuck request colours the count of
           the longest-running ones, it does not switch to them. -->
      <div class="relative mt-4 border-t border-border pt-1" data-test="live-detail" v-bind="unseen">
        <div role="tablist" class="gx-tabs gx-tabs-sm" :aria-label="t('dash.live.detailTabs')" data-test="live-tabs" @keydown="onTabKey">
          <button
            v-for="k in tabs"
            :id="`${tabId}-${k}`"
            :key="k"
            type="button"
            role="tab"
            :aria-selected="k === current"
            :aria-controls="`${tabId}-panel`"
            :tabindex="k === current ? 0 : -1"
            :class="['gx-tab transition-colors', k === current && 'is-selected']"
            :data-test="`live-tab-${k}`"
            @click="tab = k"
          >
            <template v-if="k === 'models'">{{ t('dash.live.tabModels') }}</template>
            <template v-else>
              {{ t('dash.live.tabOldest') }}
              <span class="ml-1 tabular-nums" :class="tone === 'bad' && data ? 'font-semibold text-danger-500' : 'text-fg-muted'" data-test="live-oldest-count">{{ formatNumber(shown.oldest.length) }}</span>
            </template>
          </button>
        </div>
        <div :id="`${tabId}-panel`" role="tabpanel" :aria-labelledby="`${tabId}-${current}`" class="gx-table-frame mt-3 overflow-auto" :class="DETAIL_HEIGHT" :data-test="`live-panel-${current}`">
          <GxEmpty v-if="rows === 0" class="h-full" data-test="live-detail-empty">{{ t('dash.live.detailEmpty') }}</GxEmpty>
          <table v-else-if="current === 'models'" class="gx-table gx-table-compact gx-table-sticky min-w-[880px]" data-test="live-models">
            <thead>
              <tr>
                <th v-for="c in modelCols" :key="c.key" :class="c.right ? 'text-right' : 'text-left'">
                  <span v-if="c.help" tabindex="0" :class="HELP_HEAD" :title="c.help" :data-gx-tooltip="c.help" :data-test="`live-head-${c.key}`">{{ c.label }}</span>
                  <template v-else>{{ c.label }}</template>
                </th>
              </tr>
            </thead>
            <tbody>
              <template v-for="m in shown.models" :key="m.model">
                <tr class="font-medium" data-test="live-model-row">
                  <td class="max-w-[260px] truncate" :title="m.model">{{ m.model || t('dash.live.noModel') }}</td>
                  <LiveCells :c="m.counts" />
                  <td class="text-right text-fg-muted">{{ DASH }}</td>
                </tr>
                <tr v-for="a in m.accounts" :key="`${m.model}-${a.account_id}`" data-test="live-account-row">
                  <td class="max-w-[260px] truncate text-fg-muted" :title="accountLabel(a)"><span class="pl-4">{{ accountLabel(a) }}</span></td>
                  <LiveCells :c="a.counts" />
                  <td class="text-right tabular-nums text-fg-muted">{{ a.concurrency === null ? DASH : formatNumber(a.concurrency) }}</td>
                </tr>
              </template>
            </tbody>
          </table>
          <!-- The longest-running requests: who waits, on which account, in which phase. -->
          <table v-else class="gx-table gx-table-compact gx-table-sticky min-w-[1080px]" data-test="live-oldest">
            <thead>
              <tr>
                <th v-for="c in oldestCols" :key="c.key" :class="c.right ? 'text-right' : 'text-left'">
                  <span v-if="c.help" tabindex="0" :class="HELP_HEAD" :title="c.help" :data-gx-tooltip="c.help" :data-test="`live-head-${c.key}`">{{ c.label }}</span>
                  <template v-else>{{ c.label }}</template>
                </th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(r, i) in shown.oldest" :key="i" data-test="live-oldest-row">
                <td class="max-w-[200px] truncate" :title="`${r.model} ${r.path}`">{{ r.model || DASH }}</td>
                <td class="max-w-[180px] truncate">{{ r.account_id > 0 ? r.account_name || `#${r.account_id}` : t('dash.live.unassigned') }}</td>
                <td class="max-w-[160px] truncate">{{ r.api_key_name || (r.api_key_id > 0 ? `#${r.api_key_id}` : DASH) }}</td>
                <td class="whitespace-nowrap">
                  <GxStatusBadge :status="PHASE_STATUS[r.phase]" :label="t(`dash.live.phases.${r.phase}`)" /><span v-if="r.client_gone" class="ml-1.5 text-caption text-fg-muted">{{ t('dash.live.gone') }}</span>
                </td>
                <td class="text-right tabular-nums">{{ ageText(r.age_ms) }}</td>
                <td class="text-right tabular-nums">{{ r.ttft_ms === null ? (r.stream ? `≥ ${ageText(r.age_ms)}` : DASH) : ageText(r.ttft_ms) }}</td>
                <td class="text-right tabular-nums" :class="r.phase === 'stalled' ? TONE_TEXT.bad : ''">{{ ageText(r.since_output_ms) }}</td>
                <td class="text-right tabular-nums">{{ formatNumber(r.output_frames) }}</td>
                <td class="max-w-[160px] truncate text-fg-muted" :title="r.instance">{{ r.instance }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <GxSkeleton v-if="ghost && !state.error" class="visible absolute inset-x-0 bottom-0 top-4" height="auto" />
      </div>

      <!-- Nothing to show and the read failed: the error, with its retry, where the figures would be. -->
      <div v-if="ghost && state.error" class="absolute inset-0 flex items-center justify-center">
        <PanelError class="w-full max-w-xl" :message="state.error" data-test="live-error" @retry="emit('retry')" />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, defineComponent, h, nextTick, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import type { LatencyStats, LiveAccount, LiveCounts, LiveDashboard, LivePhase } from '@/api/dashboardAdmin'
import { GxAlert, GxEmpty, GxSkeleton, GxStatusBadge, GxTag } from '@/components/base'
import { formatNumber } from '@/components/house'
import { GxIcon } from '@/components/icons'
import type { Loaded } from '@/views/platform/ops/loaded'
import { DASH } from '../dashboardMetrics'
import { ageText, countTone, isLifted, LIVE_POLL_MS, LIVE_STALL_MS, latencyCompare, liftText, liveHealth, livePhases, liveTone, pairText, slowAfter, TONE_TEXT, type LiveHealth } from '../liveMetrics'
import PanelError from '../PanelError.vue'

/**
 * 实时在途: the gateway requests in flight right now on every instance (GET /gatex/admin/dashboard/live, read every few
 * seconds by the page: useLiveDashboard). Every other block of the dashboard and of 运维监控 counts a request when it
 * ENDS; a backlog of requests waiting for a stalled upstream shows here at once. It is on 运维监控 alone (the
 * dashboards keep the read for the south table's 在途 column only); `model` and `breakdown` off are for a page that is
 * narrowed to one model.
 *
 * Read in this order: the verdict beside the title (idle / fine / queued or slow / stuck; "stale" when the refresh
 * failed and the figures are old); how many are in flight and in which
 * phase (the bar); what is stuck or slow; the last minutes' percentiles with the in-flight requests folded in (their
 * waits so far, lower bounds); then, in one box under two tabs, per model and account and the longest-running
 * requests. Colour says state only: amber waits for a slot, red is stuck, the rest is the brand's or grey.
 *
 * The frame's height does not follow the figures (it is read every few seconds; a block that grows and shrinks moves
 * the page under the reader): the notes are tags in the title row, every row of 卡住与耗时 is always there, the box
 * of the two tables is always as tall as its heading and eight rows, and before the first answer an empty body of the
 * same layout holds the place under the skeleton or the error.
 */
const props = defineProps<{
  state: Loaded<LiveDashboard>
  /** The model the page is filtered to ('' = every model). */
  model?: string
  /** Show the per-model and per-account table. */
  breakdown?: boolean
}>()
const emit = defineEmits<{ retry: [] }>()
const { t } = useI18n()

/** A zone after the first: a hairline above it when stacked, to its left when side by side. */
const ZONE = 'mt-4 min-w-0 border-t border-border pt-4 xl:mt-0 xl:border-l xl:border-t-0 xl:pt-0'
const HEALTH_STATUS: Record<LiveHealth, string> = { stale: 'warning', idle: 'neutral', ok: 'success', warn: 'warning', bad: 'danger' }
const PHASE_BAR: Record<LivePhase, string> = { queued: 'bg-warning-500', waiting: 'bg-brand-300', streaming: 'bg-brand-500', stalled: 'bg-danger-500', finishing: 'bg-ink-300' }
const PHASE_STATUS: Record<LivePhase, string> = { queued: 'warning', waiting: 'neutral', streaming: 'neutral', stalled: 'danger', finishing: 'neutral' }
/** A figure that is nought steps back (the muted text colour, still AA on white), so the ones that are not stand out. */
const QUIET = 'text-fg-muted'
/** The box of the two tables: the compact table's heading (30px), eight rows (34px with their hairline) and its frame. */
const DETAIL_HEIGHT = 'h-[304px]'

const ZERO: LiveCounts = {
  in_flight: 0,
  stream: 0,
  queued: 0,
  waiting: 0,
  streaming: 0,
  stalled: 0,
  finishing: 0,
  silent: 0,
  client_gone: 0,
  over_1m: 0,
  over_5m: 0,
  over_30m: 0,
  age_p50_ms: null,
  age_p90_ms: null,
  age_p99_ms: null,
  age_max_ms: null,
  oldest_without_output_ms: null
}
const NO_SAMPLES: LatencyStats = { sample_count: 0, avg_ms: null, p50_ms: null, p90_ms: null, p95_ms: null, p99_ms: null }
const NO_LATENCY = { ttft: NO_SAMPLES, tpot: NO_SAMPLES, duration: NO_SAMPLES }
/** What lays out the body while there is nothing to show (never seen: it is invisible under the skeleton or the error). */
const GHOST: LiveDashboard = {
  at: '',
  scope: 'cluster',
  instances: 0,
  unpublished: 0,
  stall_after_ms: LIVE_STALL_MS,
  model: '',
  window_minutes: 5,
  totals: ZERO,
  models: [],
  oldest: [],
  latency: { start: '', end: '', completed: NO_LATENCY, with_in_flight: NO_LATENCY, completed_requests: 0, stream_requests: 0, ttft_censored: 0, incomplete: 0, in_flight_ttft_censored: 0 }
}

const data = computed(() => props.state.data)
/** Nothing to show yet (the first read, a failed one, another model): the body is laid out on GHOST, unseen. */
const ghost = computed(() => !data.value)
const shown = computed<LiveDashboard>(() => data.value ?? GHOST)
/** The attributes of a part laid out on GHOST: not seen, not reachable (no attribute at all once there is a read: `inert="false"` is still inert). */
const unseen = computed(() => (ghost.value ? { class: 'invisible', inert: true, 'aria-hidden': 'true' as const } : {}))
const totals = computed<LiveCounts>(() => shown.value.totals)
const stallMs = computed(() => data.value?.stall_after_ms || LIVE_STALL_MS)
/** What is on screen is old: the last refresh failed. */
const stale = computed(() => !!props.state.error && !!data.value)
const tone = computed(() => liveTone(data.value?.totals, stallMs.value))
const health = computed(() => liveHealth(data.value, stale.value))
const compare = computed(() => latencyCompare(shown.value.latency))
const agesText = computed(() => t('dash.live.ages', { p50: ageText(totals.value.age_p50_ms), p90: ageText(totals.value.age_p90_ms), p99: ageText(totals.value.age_p99_ms), max: ageText(totals.value.age_max_ms) }))

type DetailTab = 'models' | 'oldest'
/** The tab the reader chose; where there is no per-model table (`breakdown` off) only the longest-running requests are there. */
const tab = ref<DetailTab>('models')
const tabs = computed<DetailTab[]>(() => (props.breakdown ? ['models', 'oldest'] : ['oldest']))
const current = computed<DetailTab>(() => (props.breakdown ? tab.value : 'oldest'))
const rows = computed(() => (current.value === 'models' ? shown.value.models.length : shown.value.oldest.length))
const tabId = `live-detail-${useId()}`
/** The tabs from the keyboard: left and right, Home and End (antd Tabs, as PageHeader). */
async function onTabKey(e: KeyboardEvent): Promise<void> {
  const keys = tabs.value
  const i = keys.indexOf(current.value)
  const next = e.key === 'ArrowRight' ? (i + 1) % keys.length : e.key === 'ArrowLeft' ? (i - 1 + keys.length) % keys.length : e.key === 'Home' ? 0 : e.key === 'End' ? keys.length - 1 : -1
  if (next < 0) return
  e.preventDefault()
  tab.value = keys[next]
  await nextTick()
  document.getElementById(`${tabId}-${keys[next]}`)?.focus()
}
/** The stall time in seconds (`60s`): how the gateway's threshold is said. */
const stallText = computed(() => `${Math.round(stallMs.value / 1000)}s`)
/** A column of the two tables; one with `help` says what its figure means. */
interface DetailCol {
  key: string
  label: string
  right?: boolean
  help?: string
}
/** A heading with a help: underlined dotted, the help in a bubble on hover or keyboard focus (iconTooltip) and as its title. */
const HELP_HEAD = 'cursor-help underline decoration-dotted decoration-border-strong underline-offset-4 outline-none focus-visible:text-brand-500'
const modelCols = computed<DetailCol[]>(() => [
  { key: 'model-account', label: t('dash.live.modelAccount') },
  { key: 'in-flight', label: t('dash.live.inFlight'), right: true, help: t('dash.live.inFlightHelp') },
  { key: 'queued', label: t('dash.live.queued'), right: true, help: t('dash.live.queuedHelp') },
  { key: 'waiting', label: t('dash.live.waiting'), right: true, help: t('dash.live.waitingHelp') },
  { key: 'streaming', label: t('dash.live.streaming'), right: true, help: t('dash.live.streamingHelp') },
  { key: 'stalled', label: t('dash.live.stalled'), right: true, help: t('dash.live.stalledHelp', { stall: stallText.value }) },
  { key: 'over-5m', label: t('dash.live.over5m'), right: true, help: t('dash.live.overHelp') },
  { key: 'oldest-no-output', label: t('dash.live.oldestNoOutput'), right: true, help: t('dash.live.oldestNoOutputHelp') },
  { key: 'concurrency', label: t('dash.live.concurrency'), right: true, help: t('dash.live.concurrencyHelp') }
])
const oldestCols = computed<DetailCol[]>(() => [
  { key: 'model', label: t('dash.live.model') },
  { key: 'account', label: t('dash.live.account'), help: t('dash.live.accountHelp') },
  { key: 'key', label: t('dash.live.key') },
  { key: 'phase', label: t('dash.live.phase'), help: t('dash.live.phaseHelp', { stall: stallText.value }) },
  { key: 'age', label: t('dash.live.age'), right: true, help: t('dash.live.ageHelp') },
  { key: 'ttft', label: 'TTFT', right: true, help: t('dash.live.ttftHelp') },
  { key: 'since-output', label: t('dash.live.sinceOutput'), right: true, help: t('dash.live.sinceOutputHelp', { stall: stallText.value }) },
  { key: 'frames', label: t('dash.live.frames'), right: true, help: t('dash.live.framesHelp') },
  { key: 'instance', label: t('dash.live.instance'), help: t('dash.live.instanceHelp') }
])
/** The wait for a first output so far: amber from half the stall time, red from the stall time (the rule of the verdict). */
const waitTone = (ms: number | null): string => (ms === null ? QUIET : ms >= stallMs.value ? TONE_TEXT.bad : ms >= slowAfter(stallMs.value) ? TONE_TEXT.warn : TONE_TEXT.ok)
const samples = (n: number): string => t('dash.live.samples', { n: formatNumber(n) })
/** The note on how the latency figures are counted is open. */
const noteOpen = ref(false)
const noteId = `live-latency-note-${useId()}`

const phases = computed(() =>
  livePhases(totals.value).map((p) => ({
    ...p,
    label: t(`dash.live.phases.${p.key}`),
    help: t(`dash.live.${p.key}Help`, { stall: stallText.value }),
    tone: p.value === 0 ? QUIET : p.key === 'stalled' ? TONE_TEXT.bad : p.key === 'queued' ? TONE_TEXT.warn : TONE_TEXT.ok
  }))
)
const phaseSummary = computed(() => phases.value.map((p) => `${p.label} ${formatNumber(p.value)}`).join(' · '))

const attention = computed(() => {
  const c = totals.value
  // Only what the verdict judges is coloured: how long a request has run is shown, not judged (a long answer still producing output is fine).
  const count = (key: string, label: string, n: number, help: string, judged = false) => ({ key, label, text: formatNumber(n), tone: n === 0 ? QUIET : judged ? TONE_TEXT.bad : TONE_TEXT.ok, help })
  const oldest = c.oldest_without_output_ms
  return [
    count('silent', t('dash.live.silent', { stall: stallText.value }), c.silent, t('dash.live.silentHelp', { stall: stallText.value }), true),
    { key: 'oldest-silent', label: t('dash.live.oldestNoOutput'), text: ageText(oldest), tone: waitTone(oldest), help: t('dash.live.oldestNoOutputHelp') },
    count('over-5m', t('dash.live.over5m'), c.over_5m, t('dash.live.overHelp')),
    count('over-30m', t('dash.live.over30m'), c.over_30m, t('dash.live.overHelp')),
    // always there (a nought steps back): a row that came and went would change the block's height
    count('client-gone', t('dash.live.gone'), c.client_gone, t('dash.live.clientGoneHelp'))
  ]
})

const metricLabel = (k: 'ttft' | 'tpot' | 'duration'): string => (k === 'duration' ? t('dash.live.duration') : k.toUpperCase())
const accountLabel = (a: LiveAccount): string => (a.account_id === 0 ? t('dash.live.unassigned') : a.name || `#${a.account_id}`)

/** The count cells of one row of the per-model table. */
const LiveCells = defineComponent({
  props: { c: { type: Object as () => LiveCounts, required: true } },
  setup(p) {
    const cell = (v: number, cls = TONE_TEXT.ok) => h('td', { class: `text-right tabular-nums ${v === 0 ? QUIET : cls}` }, formatNumber(v))
    return () => [
      cell(p.c.in_flight),
      cell(p.c.queued, countTone(p.c.queued, false)),
      cell(p.c.waiting),
      cell(p.c.streaming),
      cell(p.c.stalled, countTone(p.c.stalled)),
      cell(p.c.over_5m),
      h('td', { class: `text-right tabular-nums ${waitTone(p.c.oldest_without_output_ms)}` }, ageText(p.c.oldest_without_output_ms))
    ]
  }
})
</script>
