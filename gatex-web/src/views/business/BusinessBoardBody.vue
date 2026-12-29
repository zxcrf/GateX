<template>
  <Page>
    <!--
      业务用量看板 · 编排 (§6.2): the dock (scope, period, masking, copy, export), then the figures of the window — 速览,
      KPI 带, 趋势, 三榜, 模型与形态 — and the honest health line. Four reads of one window, each panel reading, failing
      and retrying on its own (§6.3): a 503 on one never empties another.
    -->
    <BoardFilterDock
      :state="state"
      :platform="platform"
      :own-team-name="ownTeamName"
      :teams="teams.teams.value"
      :preset="preset"
      :issue="issue"
      :busy="busy"
      :window-text="windowText"
      :window-short="windowShort"
      :exportable="!!summary.data && !!rankings.data"
      @scope="update({ scope: $event })"
      @team="update({ team: $event ?? ownTeam })"
      @subtree="update({ subtree: $event })"
      @preset="setPreset($event)"
      @start="update({ period: 'custom', start: $event })"
      @end="update({ period: 'custom', end: $event })"
      @mask="update({ mask: $event })"
      @refresh="refresh"
      @copy="copyBrief"
      @export="exportCsv"
    />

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
      @retry="retryActivity"
    />

    <BoardRankings
      :data="rankings.data"
      :loading="rankings.loading"
      :error="rankings.error"
      :window="window"
      :scope="scope"
      :requests="requests"
      :tab="state.tab"
      :dept-sort="state.deptSort"
      :key-mode="state.keyMode"
      :scale="state.scale"
      :mask="state.mask"
      :palette="palette"
      :other-label="otherLabel"
      :q="q"
      :cost-visible="costVisible"
      @update:tab="update({ tab: $event })"
      @update:dept-sort="update({ deptSort: $event })"
      @update:key-mode="update({ keyMode: $event })"
      @update:scale="update({ scale: $event })"
      @update:q="q = $event"
      @retry="retryRankings"
      @saved="onKeySaved"
    />

    <BoardModelAndProfile
      :data="summary.data"
      :activity="activity.data"
      :activity-loading="activity.loading"
      :activity-error="activity.error"
      :requests="requests"
      :palette="palette"
      :other-label="otherLabel"
      :loading="summary.loading"
      :error="summary.error"
      @retry="retrySummary"
      @retry-activity="retryActivity"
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
  getBusinessErrorSummary,
  getBusinessRankings,
  getBusinessSummary,
  type BusinessActivity,
  type BusinessErrorSummary,
  type BusinessRankings,
  type BusinessSummary
} from '@/api/businessBoard'
import { useToast } from '@/components/base'
import { copyText, Page } from '@/components/house'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import { downloadText } from '@/utils/exportFile'
import { getZone } from '@/utils/serverZone'
import { dayText } from '@/utils/zoned'
import { idlePanel, runPanel } from '@/views/dashboard/panel'
import { loaded, type Loaded } from '@/views/platform/ops/loaded'
import { useServerZone } from '@/views/dashboard/useServerZone'
import {
  applyPreset,
  boardCsv,
  briefingLines,
  customWindowIssue,
  hasCost,
  presetOf,
  rankingsQuery,
  readBoardState,
  scopeOf,
  windowParams,
  writeBoardState,
  type BoardPreset,
  type BoardState
} from './businessBoardState'
import BoardBriefing from './parts/BoardBriefing.vue'
import BoardFilterDock from './parts/BoardFilterDock.vue'
import BoardFooter from './parts/BoardFooter.vue'
import BoardKpiStrip from './parts/BoardKpiStrip.vue'
import BoardModelAndProfile from './parts/BoardModelAndProfile.vue'
import BoardRankings from './parts/BoardRankings.vue'
import BoardTrends from './parts/BoardTrends.vue'

/**
 * 业务用量看板, the page itself: the address is the state (businessBoardState.ts), and every figure comes from one of
 * four reads of the same window — summary (the totals, the request sizes, the models), activity (the days, the tiers, the
 * week and the day), rankings (the three leaderboards) and, on the platform view only, the platform's error summary for
 * the availability line.
 *
 * Each read is its own panel (dashboard/panel.ts runPanel): it aborts the read it replaces (a new window never mixes two),
 * keeps what it read until a refresh (a switch back asks nothing), and a failure clears that panel alone (§6.3). The
 * error summary is asked only once the summary has answered: its window ends at the snapshot the server truncated the
 * running period at. Only the platform view asks it (§3.9) — a team view, including a platform administrator's own switch
 * to a team, reads no error log and so shows no availability.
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
/** 搜索: the rankings' `q`, of the panels only (the design keeps it out of the address). */
const q = ref('')
const query = computed(() => ({ ...rankingsQuery(state.value), ...(q.value.trim() ? { q: q.value.trim() } : {}) }))
/**
 * `其他`: the word for the models folded outside the palette (`__other__`, the read / write legend, the ring's
 * remainder) is the catalogue's own `businessBoard.model.other`.
 */
const otherLabel = computed(() => t('businessBoard.model.other'))
/** §3.8: money shows when either window has a charge, so the ranking column and the KPI card agree. */
const costVisible = computed(() => hasCost(summary.data?.totals, summary.data?.prev_totals))
/** The models' colours, in the order the server folds them into `__other__` (rankings.model_palette_order). */
const palette = computed(() => rankings.data?.model_palette_order ?? [])

const summary = reactive(loaded<BusinessSummary>())
const activity = reactive(loaded<BusinessActivity>())
const rankings = reactive(loaded<BusinessRankings>())
const errors = reactive(loaded<BusinessErrorSummary>())
/** Every read of the page, for the abort on unmount and the clearing of a window that cannot be asked. */
const panels = (): Array<Loaded<unknown>> => [summary, activity, rankings, errors]

/** Answers kept until a refresh: a switch back to a window asks nothing (dashboard/panel.ts Memo). */
const memo = {
  summary: new Map<string, BusinessSummary>(),
  activity: new Map<string, BusinessActivity>(),
  rankings: new Map<string, BusinessRankings>(),
  errors: new Map<string, BusinessErrorSummary>()
}

/** The window and the scope a read is of: what its answer is kept under. */
const readKey = (): string => `${JSON.stringify(windowParams(state.value))}|${JSON.stringify(scopeOf(state.value))}`
/** The rankings' own query: a change of 排序 / Key 模式 / 搜索 reads the three rankings again, and nothing else. */
const queryKey = (): string => `${JSON.stringify(rankingsQuery(state.value))}|${q.value.trim()}`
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

async function loadRankings(): Promise<void> {
  if (!ready.value || issue.value || !scoped()) return
  await runPanel(rankings, (s) => getBusinessRankings(window.value, scope.value, query.value, s), failed(), { cache: memo.rankings, key: `${readKey()}|${queryKey()}` })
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
  void loadRankings()
}

const retrySummary = async (): Promise<void> => {
  await loadSummary()
  loadErrors()
}
const retryActivity = (): void => void loadActivity()
const retryRankings = (): void => void loadRankings()
const retryErrors = (): void => loadErrors()

const busy = computed(() => [summary, activity, rankings, errors].some((p) => p.loading))
/**
 * The window as the server reported it, for the dock: the days it covers (its end truncated at the snapshot while the
 * period runs), and whether it is a running or a complete one. Empty until the summary has answered.
 */
const windowText = computed(() => {
  const d = summary.data
  if (!d) return ''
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
  const end = dayText(Date.parse(d.window.effective_end) - 1, d.timezone).slice(5)
  const period = d.window.is_partial ? t('businessBoard.window.shortPartial', { days: d.window.elapsed_days }) : t('businessBoard.window.complete')
  return `${t('businessBoard.window.shortRange', { start, end })} · ${period}`
})

/** §6.3: whether the window has any call at all — the panels then share one empty sentence. */
const requests = computed<number | null>(() => summary.data?.totals.requests ?? rankings.data?.departments.totals.requests ?? null)
const briefLines = computed(() =>
  summary.data ? briefingLines({ summary: summary.data, activity: activity.data, rankings: rankings.data }) : []
)

/** The address: the state written back, so a reload, a shared link and Back replay the page. */
function update(patch: Partial<BoardState>): void {
  void router.replace({ query: writeBoardState({ ...state.value, ...patch }) })
}

function setPreset(next: BoardPreset): void {
  update(applyPreset(state.value, next, today.value))
}

/** A new window, scope or period: every panel reads again (keeping what it had until its answer). */
watch([() => readKey(), ready], () => loadAll(), { immediate: true })
/** 排序 / Key 模式 / 搜索: the rankings only. */
watch(queryKey, (now, before) => {
  if (now !== before) void loadRankings()
})
/** A switch of the leaderboard starts it without the previous tab's search (a search never adds up to the scope). */
watch(
  () => state.value.tab,
  () => (q.value = '')
)
onBeforeUnmount(() => panels().forEach((p) => p.controller?.abort()))

/** A refresh drops every kept answer and reads the four panels again (`errors` after `summary`). */
function refresh(): void {
  memo.summary.clear()
  memo.activity.clear()
  memo.rankings.clear()
  memo.errors.clear()
  loadAll()
}

/**
 * §6.2 / §8.2-6: after the application name of a key was saved the server has already cleared its `"biz:"` cache, so the
 * page drops its own memo of the rankings and the summary and reads them again — at once, not on the next window.
 */
function onKeySaved(): void {
  memo.summary.clear()
  memo.rankings.clear()
  void loadSummary().then(loadErrors)
  void loadRankings()
}

/** 导出汇总数据: the three rankings of what is on screen, names masked as they are shown (§8.2-7). */
function exportCsv(): void {
  if (!summary.data || !rankings.data) return
  const file = boardCsv({ summary: summary.data, rankings: rankings.data, mask: state.value.mask })
  downloadText(file.filename, file.text)
}

/** 复制速览: the factual sentences, one per line, as plain text. */
async function copyBrief(): Promise<void> {
  const ok = await copyText(briefLines.value.join('\n'))
  if (ok) toast.success(t('businessBoard.actions.copied'))
  else toast.error(t('businessBoard.actions.copyFailed'))
}
</script>
