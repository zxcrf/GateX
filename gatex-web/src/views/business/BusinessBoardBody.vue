<template>
  <Page>
    <!--
      运营报表 · 编排 (§6.2): the dock (scope, period, copy, export), then the figures of the window — 速览, the 5-cell KPI
      strip, the three-pillar trend row and the one six-dimension pivot — and the honest health line. Each read is its own
      panel, failing and retrying on its own (§6.3): a 503 on one never empties another.
    -->
    <BoardFilterDock
      :state="state"
      :platform="platform"
      :own-team-name="ownTeamName"
      :teams="teams.teams.value"
      :preset="preset"
      :issue="issue"
      :busy="busy"
      :exporting="exporting"
      :window-text="windowText"
      :window-short="windowShort"
      :watermark="watermarkShortLabel"
      :watermark-title="watermarkTitleLabel"
      :exportable="exportable"
      @scope="update({ scope: $event, deptIds: [], userIds: [], apiKeyIds: [] })"
      @team="update({ team: $event ?? ownTeam, deptIds: [], userIds: [], apiKeyIds: [] })"
      @subtree="update({ subtree: $event, deptIds: [], userIds: [], apiKeyIds: [] })"
      @preset="setPreset($event)"
      @start="update({ period: 'custom', start: $event, days: [] })"
      @end="update({ period: 'custom', end: $event, days: [] })"
      @refresh="refresh"
      @copy="copyBrief"
      @export="exportReport"
    />

    <!-- 首小时空窗 (issue 197): a running period whose first hour has no summary yet — a legal empty state, not a failure. -->
    <p v-if="emptyHour" class="rounded-lg border border-border bg-surface px-4 py-2 text-body text-fg-muted" data-test="board-empty-hour">
      {{ t('businessBoard.window.emptyHour') }}
    </p>

    <!-- 数据汇总完整性 (issue 198): silent when every settled hour is summarized. -->
    <BoardCoverageBanner :coverage="coverage.data" :platform="viewPlatform" />

    <BoardBriefing v-if="briefLines.length > 0" :lines="briefLines" />

    <BoardKpiStrip
      :data="summary.data"
      :loading="summary.loading"
      :error="summary.error"
      @retry="retrySummary"
    />

    <BoardTrends
      :data="activity.data"
      :requests="requests"
      :loading="activity.loading"
      :error="activity.error"
      :cost-visible="costVisible"
      :gaps="coverage.data?.days ?? []"
      @retry="retryActivity"
      @select-day="onSelectDay"
    />

    <BoardPivotTree
      :window="window"
      :scope="scope"
      :slicers="slicers"
      :facets="facets.data"
      :day-options="dayOptions"
      :cost-visible="costVisible"
      @slicers="update($event)"
    />

    <BoardFooter
      :platform="viewPlatform"
      :summary="summary.data"
      :errors="errors.data"
      :errors-loading="errors.loading"
      :errors-error="errors.error"
      @retry-health="retryErrors"
    />
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  getBusinessActivity,
  getBusinessCoverage,
  getBusinessErrorSummary,
  getBusinessFacets,
  getBusinessPivotExport,
  getBusinessSummary,
  type BusinessActivity,
  type BusinessCoverage,
  type BusinessErrorSummary,
  type BusinessFacets,
  type BusinessSummary
} from '@/api/businessBoard'
import { useToast } from '@/components/base'
import { copyText, Page } from '@/components/house'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import { downloadBlob } from '@/utils/exportFile'
import { getZone } from '@/utils/serverZone'
import { dayText } from '@/utils/zoned'
import { idlePanel, runPanel } from '@/views/dashboard/panel'
import { loaded, type Loaded } from '@/views/platform/ops/loaded'
import { useServerZone } from '@/views/dashboard/useServerZone'
import {
  applyPreset,
  briefingLines,
  customWindowIssue,
  firstHourEmpty,
  hasCost,
  presetOf,
  readBoardState,
  scopeOf,
  watermarkText,
  windowParams,
  writeBoardState,
  type BoardPreset,
  type BoardState
} from './businessBoardState'
import BoardBriefing from './parts/BoardBriefing.vue'
import BoardCoverageBanner from './parts/BoardCoverageBanner.vue'
import BoardFilterDock from './parts/BoardFilterDock.vue'
import BoardFooter from './parts/BoardFooter.vue'
import BoardKpiStrip from './parts/BoardKpiStrip.vue'
import BoardPivotTree from './parts/BoardPivotTree.vue'
import BoardTrends from './parts/BoardTrends.vue'

/**
 * 运营报表, the page itself: the address is the state (businessBoardState.ts), and every figure comes from one of four
 * reads of the same window — summary (the totals, the request shape, the model experience, the adoption), activity (the
 * days and their DAU / TTFT / throughput), facets (the pivot's slicer options) and, on the platform view
 * only, the platform's error summary for the availability line. The pivot reads its own levels and exports its own .zip;
 * the six slicers of the address narrow it alone, never the figures of the window.
 *
 * Each read is its own panel (dashboard/panel.ts runPanel): it aborts the read it replaces (a new window never mixes two),
 * keeps what it read until a refresh (a switch back asks nothing), and a failure clears that panel alone (§6.3). The
 * error summary is asked only once the summary has answered: its window ends at the snapshot the server truncated the
 * running period at. Only the platform view asks it (§3.9) — a team view shows no availability.
 */
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()
const teams = useTeamScope()
const toast = useToast()
const { ready } = useServerZone()

const platform = computed(() => session.isPlatformAdmin)
const ownTeam = computed(() => session.member?.team.id ?? 0)
const ownTeamName = computed(() => session.member?.team.name ?? '')
const today = computed(() => dayText(Date.now(), getZone()))

/** The page as the address says it (a reload, a shared link and Back all replay it). */
const state = computed<BoardState>(() => readBoardState(route.query, { platform: platform.value, ownTeam: ownTeam.value, today: today.value }))
const preset = computed(() => presetOf(state.value, today.value))
/** A custom window that cannot be asked (§3.1: `start >= end`, or over 93 days): nothing is read until it is fixed. */
const issue = computed(() => (state.value.period === 'custom' ? customWindowIssue(state.value.start, state.value.end) : ''))

const window = computed(() => windowParams(state.value))
const scope = computed(() => scopeOf(state.value))
/** The view the page reads now (the scope switch is of the address): only a platform view has an availability line. */
const viewPlatform = computed(() => scopeOf(state.value).platform)
/** §3.8: money shows when either window has a charge, so the KPI cell, the cost trend and the pivot column agree. */
const costVisible = computed(() => hasCost(summary.data?.totals, summary.data?.prev_totals))

const summary = reactive(loaded<BusinessSummary>())
const activity = reactive(loaded<BusinessActivity>())
const coverage = reactive(loaded<BusinessCoverage>())
const errors = reactive(loaded<BusinessErrorSummary>())
/** The window's model names, task categories, departments, users and keys: the options of the pivot's slicers. */
const facets = reactive(loaded<BusinessFacets>())
/** Every read of the page, for the abort on unmount and the clearing of a window that cannot be asked. */
const panels = (): Array<Loaded<unknown>> => [summary, activity, coverage, errors, facets]

/** Answers kept until a refresh: a switch back to a window asks nothing (dashboard/panel.ts Memo). */
const memo = {
  summary: new Map<string, BusinessSummary>(),
  activity: new Map<string, BusinessActivity>(),
  coverage: new Map<string, BusinessCoverage>(),
  errors: new Map<string, BusinessErrorSummary>(),
  facets: new Map<string, BusinessFacets>()
}

/** The six slices as the address has them: what the pivot is narrowed by and what it writes back. */
const slicers = computed(() => ({
  models: state.value.models,
  taskCategories: state.value.taskCategories,
  days: state.value.days,
  deptIds: state.value.deptIds,
  userIds: state.value.userIds,
  apiKeyIds: state.value.apiKeyIds
}))
/**
 * The pivot's 日期 options: the window's own days as the activity answered them, newest first. Empty until it has
 * answered, so the panel offers nothing rather than a day the window does not have.
 */
const dayOptions = computed(() => (activity.data?.daily ?? []).map((d) => d.date).reverse())

/** The window and the scope a read is of: what its answer is kept under. */
const readKey = (): string => `${JSON.stringify(windowParams(state.value))}|${JSON.stringify(scopeOf(state.value))}`
/** A team scope without a team has nothing to ask (the route would refuse it). */
const scoped = (): boolean => scope.value.platform || (scope.value.teamId ?? 0) > 0
const failed = (): string => t('businessBoard.error.panel')

async function loadSummary(): Promise<void> {
  if (!ready.value || issue.value || !scoped()) return
  await runPanel(summary, (s) => getBusinessSummary(window.value, scope.value, s), failed(), { cache: memo.summary, key: readKey() })
}

async function loadActivity(): Promise<void> {
  if (!ready.value || issue.value || !scoped()) return
  await runPanel(activity, (s) => getBusinessActivity(window.value, scope.value, s), failed(), { cache: memo.activity, key: readKey() })
}

/** The data-completeness report of the same window: its own panel, so a failure never empties a figure. */
async function loadCoverage(): Promise<void> {
  if (!ready.value || issue.value || !scoped()) return
  await runPanel(coverage, (s) => getBusinessCoverage(window.value, scope.value, s), failed(), { cache: memo.coverage, key: readKey() })
}

/**
 * The slicer options of the same window and scope. Its own panel: a failure here leaves the pivot reading (it simply
 * offers no option), never an empty pivot.
 */
async function loadFacets(): Promise<void> {
  if (!ready.value || issue.value || !scoped()) return
  await runPanel(facets, (s) => getBusinessFacets(window.value, scope.value, s), failed(), { cache: memo.facets, key: readKey() })
}

/**
 * §3.9: the platform's errors of the very window the figures were read for — its start and the instant the running
 * period was truncated at — and never asked by a team view. Without a summary there is no window to ask about: the panel
 * stays idle and the footer says 可用率暂不可用 rather than 100%.
 */
function loadErrors(): void {
  const data = summary.data
  // §3.9: a team view asks nothing for availability — a platform administrator looking at a team is a team view.
  if (!viewPlatform.value) {
    memo.errors.clear()
    idlePanel(errors)
    return
  }
  if (!data) {
    idlePanel(errors)
    return
  }
  const key = `${data.window.start}|${data.window.effective_end}`
  void runPanel(errors, (s) => getBusinessErrorSummary(data.window.start, data.window.effective_end, s), failed(), { cache: memo.errors, key })
}

function loadAll(): void {
  if (!ready.value) return
  // A custom window that cannot be asked (§3.1) shows no figure at all: nothing on the page would belong to it.
  if (issue.value) {
    panels().forEach((p) => idlePanel(p))
    return
  }
  void loadSummary().then(loadErrors)
  void loadActivity()
  void loadFacets()
  void loadCoverage()
}

const retrySummary = async (): Promise<void> => {
  await loadSummary()
  loadErrors()
}
const retryActivity = (): void => void loadActivity()
const retryErrors = (): void => loadErrors()

const busy = computed(() => [summary, activity, coverage, errors, facets].some((p) => p.loading))
/**
 * The window as the server reported it, for the dock: the days it covers (its end truncated at the snapshot while the
 * period runs), and whether it is a running or a complete one. Empty until the summary has answered.
 */
const windowText = computed(() => {
  const d = summary.data
  if (!d) return ''
  // 首小时空窗: the window has no day to show yet, so the sentence says so.
  if (firstHourEmpty(d.window)) return t('businessBoard.window.emptyHour')
  const zone = d.timezone
  const start = dayText(Date.parse(d.window.start), zone)
  const end = dayText(Date.parse(d.window.effective_end) - 1, zone)
  const periodText = d.window.is_partial ? t('businessBoard.window.partial', { days: d.window.elapsed_days }) : t('businessBoard.window.complete')
  return `${t('businessBoard.window.range', { start, end })} · ${periodText}`
})
/** The same window on the dock's one line (`12-01 ~ 12-29 · 已过 29 天`); `windowText` is its tooltip. */
const windowShort = computed(() => {
  const d = summary.data
  if (!d) return ''
  const start = dayText(Date.parse(d.window.start), d.timezone).slice(5)
  if (firstHourEmpty(d.window)) return t('businessBoard.window.sinceShort', { start })
  const end = dayText(Date.parse(d.window.effective_end) - 1, d.timezone).slice(5)
  const period = d.window.is_partial ? t('businessBoard.window.shortPartial', { days: d.window.elapsed_days }) : t('businessBoard.window.complete')
  return `${t('businessBoard.window.shortRange', { start, end })} · ${period}`
})
/** 每小时更新 · 11-16 10:00 (#197): the rollup-only cut, stated on the dock; the full 截止至 sentence is its tooltip. */
const watermark = computed(() => (summary.data ? watermarkText(summary.data.window, summary.data.timezone) : ''))
const watermarkShortLabel = computed(() => (watermark.value ? t('businessBoard.window.watermarkShort', { at: watermark.value.slice(-5) }) : ''))
const watermarkTitleLabel = computed(() => (watermark.value ? t('businessBoard.window.watermark', { at: watermark.value }) : ''))
/** The period's first hour has no summary yet: the whole window is empty, by contract. */
const emptyHour = computed(() => firstHourEmpty(summary.data?.window))

/** §6.3: whether the window has any call at all — the panels then share one empty sentence. */
const requests = computed<number | null>(() => summary.data?.totals.requests ?? null)
const briefLines = computed(() => (summary.data ? briefingLines({ summary: summary.data, activity: activity.data }) : []))

/** The address: the state written back, so a reload, a shared link and Back replay the page. */
function update(patch: Partial<BoardState>): void {
  void router.replace({ query: writeBoardState({ ...state.value, ...patch }) })
}

function setPreset(next: BoardPreset): void {
  update(applyPreset(state.value, next, today.value))
}

/** A trend chart click toggles that day in the pivot's 日期 slice: the same day again takes it back out. */
function onSelectDay(day: string): void {
  const days = state.value.days
  update({ days: days.includes(day) ? days.filter((d) => d !== day) : [...days, day] })
}

/** A new window, scope or period: every panel reads again (keeping what it had until its answer). */
watch([() => readKey(), ready], () => loadAll(), { immediate: true })
onBeforeUnmount(() => panels().forEach((p) => p.controller?.abort()))

/** A refresh drops every kept answer and reads the panels again (`errors` after `summary`). */
function refresh(): void {
  memo.summary.clear()
  memo.activity.clear()
  memo.coverage.clear()
  memo.errors.clear()
  memo.facets.clear()
  loadAll()
}

/* ---- 导出运营报表: the server streams the whole window (all six dimensions) as one .zip ---- */
const exporting = ref(false)
const exportable = computed(() => ready.value && !issue.value && scoped())
async function exportReport(): Promise<void> {
  if (!exportable.value || exporting.value) return
  exporting.value = true
  try {
    const { blob, filename } = await getBusinessPivotExport(window.value, scope.value, {
      models: state.value.models,
      task_categories: state.value.taskCategories,
      days: state.value.days,
      dept_ids: state.value.deptIds,
      user_ids: state.value.userIds,
      api_key_ids: state.value.apiKeyIds
    })
    downloadBlob(filename, blob)
  } catch (e) {
    if ((e as { name?: string })?.name !== 'AbortError') toast.error(t('businessBoard.actions.exportFailed'))
  } finally {
    exporting.value = false
  }
}

/** 复制速览: the factual sentences, one per line, as plain text. */
async function copyBrief(): Promise<void> {
  const ok = await copyText(briefLines.value.join('\n'))
  if (ok) toast.success(t('businessBoard.actions.copied'))
  else toast.error(t('businessBoard.actions.copyFailed'))
}
</script>
