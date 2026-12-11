<template>
  <Page>
    <!-- 全平台 / 团队 / 我的: at the right of the top bar. -->
    <DashboardTabs />

    <QueryFilter @search="onSearch" @reset="onReset">
      <QueryField :label="t('team.members.team')">
        <template #default="{ id }">
          <TeamPicker :id="id" :model-value="teamId" :teams="scope.teams.value" :aria-label="t('team.members.team')" @update:model-value="onTeam" />
        </template>
      </QueryField>
      <QueryField :label="t('team.usage.range')">
        <template #default>
          <GxDateRangePicker :start-date="range.from" :end-date="range.to" @change="onRange" />
          <p v-if="rangeError" class="gx-form-error" data-test="range-error">{{ rangeError }}</p>
        </template>
      </QueryField>
      <QueryField label-hidden>
        <template #default="{ id }">
          <label class="gx-check-label h-ctl">
            <input :id="id" type="checkbox" :checked="list.filters.subtree" class="gx-checkbox" data-test="subtree" @change="list.apply({ subtree: ($event.target as HTMLInputElement).checked })" />
            {{ t('team.members.subtreeHint') }}
          </label>
        </template>
      </QueryField>
    </QueryFilter>

    <section v-if="list.error.value" class="rounded-lg border border-border bg-surface" data-test="usage-error">
      <TableEmpty :error="list.error.value" @retry="list.reload" />
    </section>
    <template v-else>
      <!-- One card of tiles parted by hairlines, as the platform view's (KpiTile). -->
      <section class="gx-card min-w-0 overflow-hidden" data-test="usage-stats">
        <div class="grid grid-cols-2 gap-px bg-border lg:grid-cols-4">
          <template v-if="!result">
            <div v-for="i in 4" :key="i" class="flex h-[80px] flex-col justify-center gap-3 bg-surface px-4"><GxSkeleton height="14px" width="45%" /><GxSkeleton height="26px" width="60%" /></div>
          </template>
          <template v-else>
            <KpiTile :title="t('team.usage.requests')" :value="formatNumber(result.requests)" icon="lightning" tone="brand" data-test="team-card-requests" />
            <KpiTile :title="t('team.usage.tokens')" :value="formatCompact(result.total_tokens)" icon="databaseSeal" tone="warning" data-test="team-card-tokens" />
            <KpiTile :title="t('team.usage.cost')" :value="formatMoney(result.total_cost, 4)" icon="wallet" tone="brand" data-test="team-card-cost" />
            <KpiTile :title="t('team.usage.members')" :value="formatNumber(result.member_count)" icon="human" tone="success" data-test="team-card-members" />
          </template>
        </div>
      </section>

      <p v-if="zeroCostHint" class="text-caption text-fg-muted" data-test="zero-cost-hint">{{ t('team.usage.zeroCostHint') }}</p>

      <div class="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <section class="min-w-0 rounded-lg border border-border bg-surface p-4" data-test="trend-panel">
          <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
            <h3 class="gx-card-title">{{ t('team.dashboard.trend') }}</h3>
            <div class="flex flex-wrap items-center gap-2">
              <Segmented v-model="metric" :options="metricOptions" :label="t('team.dashboard.metric')" data-test="trend-metric" />
              <Segmented v-model="granularity" :options="granularityOptions" :label="t('team.dashboard.granularity')" data-test="trend-granularity" />
            </div>
          </div>
          <GxSkeleton v-if="trend.loading" height="180px" />
          <GxAlert v-else-if="trend.error" type="error" data-test="trend-error">
            <span class="text-fg">{{ trend.error }}</span>
            <template #action><GxButton size="sm" @click="loadTrend">{{ t('house.list.retry') }}</GxButton></template>
          </GxAlert>
          <LineChart v-else :points="trendPoints" area :tone="METRIC_TONE[metric]" :aria-label="t('team.dashboard.trend')" :format-value="metricFormat" />
        </section>

        <section class="min-w-0 rounded-lg border border-border bg-surface p-4" data-test="models-panel">
          <h3 class="gx-card-title mb-4">{{ t('team.dashboard.models') }}</h3>
          <GxSkeleton v-if="models.loading" height="180px" />
          <GxAlert v-else-if="models.error" type="error" data-test="models-error">
            <span class="text-fg">{{ models.error }}</span>
            <template #action><GxButton size="sm" @click="loadModels">{{ t('house.list.retry') }}</GxButton></template>
          </GxAlert>
          <DonutChart v-else :slices="modelSlices" :aria-label="t('team.dashboard.models')" :format-value="modelFormat" />
        </section>
      </div>

      <section v-if="modelRows.length > 0" class="overflow-hidden rounded-lg border border-border bg-surface" data-test="models-table">
        <GxDataTable :columns="modelColumns" :data="modelRows" row-key="model">
          <template #cell-model="{ row }"><span class="font-medium text-fg">{{ row.model }}</span></template>
          <template #cell-requests="{ row }"><span class="tabular-nums">{{ formatNumber(row.requests) }}</span></template>
          <template #cell-total_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.total_tokens) }}</span></template>
          <template #cell-cost="{ row }"><span class="tabular-nums">{{ formatMoney(row.cost, 4) }}</span></template>
        </GxDataTable>
      </section>

      <section v-if="topMembers.length > 1" class="rounded-lg border border-border bg-surface p-4" data-test="top-members">
        <h3 class="gx-card-title mb-4">{{ topByCost ? t('team.dashboard.topCost') : t('team.dashboard.topRequests') }}</h3>
        <BarChart :items="topMembers" :tone="topByCost ? METRIC_TONE.cost : METRIC_TONE.requests" :aria-label="topByCost ? t('team.dashboard.topCost') : t('team.dashboard.topRequests')" :format-value="topByCost ? money4 : formatNumber" :format-tick="topByCost ? money4 : String" />
      </section>
    </template>

    <!--
      用量排行: every member row of the team (or subtree), or every key of one; the purged rows' usage under it. It reads
      on its own, so it stays (with its search, page and columns) while the totals fail.
    -->
    <UsageRanking v-if="query" :load="loadRanking" :reload-key="rankKey" :show-team="list.applied.value.subtree" :sort-keys="RANK_SORT_URL" :export-label="rankExportLabel" @open="openRanked">
      <template #footer="{ data }">
        <div v-if="data && (data.unlisted.requests > 0 || data.unlisted.cost > 0)" class="mt-3 flex items-center justify-between gap-3 border-t border-border pt-3 text-body" data-test="usage-unlisted">
          <span class="text-fg-muted">{{ t('team.usage.unlisted') }}</span>
          <span class="tabular-nums text-fg">
            {{ t('team.usage.requests') }} {{ formatNumber(data.unlisted.requests) }} · {{ t('team.usage.tokens') }} {{ formatNumber(data.unlisted.total_tokens) }} · {{ t('team.usage.cost') }} {{ formatMoney(data.unlisted.cost, 4) }}
          </span>
        </div>
      </template>
    </UsageRanking>

    <section v-if="!list.error.value && list.applied.value.subtree && (result?.by_team?.length ?? 0) > 0" class="overflow-hidden rounded-lg border border-border bg-surface" data-test="usage-teams">
      <GxDataTable :columns="teamColumns" :data="teamRows" row-key="team_id">
        <template #cell-name="{ row }"><span :style="{ paddingLeft: `${row.level * 16}px` }" class="font-medium text-fg">{{ row.name }}</span></template>
        <template #cell-requests="{ row }"><span class="tabular-nums">{{ formatNumber(row.requests) }}</span></template>
        <template #cell-total_tokens="{ row }"><span class="tabular-nums">{{ formatNumber(row.total_tokens) }}</span></template>
        <template #cell-cost="{ row }"><span class="tabular-nums">{{ formatMoney(row.cost, 4) }}</span></template>
        <template #cell-subtree_cost="{ row }"><span class="tabular-nums">{{ formatMoney(row.subtree_cost, 4) }}</span></template>
      </GxDataTable>
    </section>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { teamUsage, teamUsageModels, teamUsageTrend, type TeamModels, type TeamTrend } from '@/api/team'
import { getTeamRanking, type RankingItem, type RankingQuery, type UsageRanking as UsageRankingData } from '@/api/usageRanking'
import { GxAlert, GxButton, GxDataTable, GxDateRangePicker, GxSkeleton, type Column } from '@/components/base'
import { BarChart, DonutChart, LineChart, METRIC_COLOURS } from '@/components/charts'
import { formatCompact, formatDate, formatMoney, Page, QueryField, QueryFilter, Segmented, TableEmpty, TeamPicker } from '@/components/house'
import { boolField, dateRangeField, idField } from '@/composables/listFields'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import { useSessionStore } from '@/stores/session'
import DashboardTabs from '@/views/dashboard/DashboardTabs.vue'
import KpiTile from '@/views/dashboard/parts/KpiTile.vue'
import UsageRanking from '@/views/dashboard/parts/UsageRanking.vue'

/**
 * 仪表盘 of a team (team administrators; the platform administrator at any team): totals, trend, split by
 * model, the members that used most, the 用量排行 of the members (or their keys) and the per-team table, for one team
 * (or its subtree) and one date range. Four reads of the same row set, so their sums agree:
 * GET /teams/:id/usage, /usage/trend, /usage/models and /usage/ranking (paged and sorted on the server).
 */
const { t } = useI18n()
const router = useRouter()
const session = useSessionStore()
const scope = useTeamScope()

/** usage.MaxRange: 93 days; the dates are inclusive, so at most 93 of them. */
const MAX_DAYS = 93
const DEFAULT_DAYS = 30

const ownTeamId = computed(() => session.member?.team.id ?? 0)
const rangeError = ref('')

const dayMs = 86400000
const daysBetween = (from: string, to: string): number => Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / dayMs) + 1

/** The range in use: the URL's, or the last 30 days. */
function effective(r: { from: string; to: string }): { from: string; to: string } {
  if (r.from && r.to) return r
  const end = new Date()
  const start = new Date(end.getFullYear(), end.getMonth(), end.getDate() - (DEFAULT_DAYS - 1))
  return { from: r.from || formatDate(start), to: r.to || formatDate(end) }
}

/** Bumped by 搜索 and 重置 (which read the totals again, even with the same filters), so the 用量排行 reads again too. */
const rankToken = ref(0)
function onSearch(): void {
  rankToken.value++
  void list.search()
}
const list = useListPage({
  fields: { team: idField(), subtree: boolField(), range: dateRangeField() },
  // the ranking card's dimension and order
  quietKeys: ['rank', 'rank_sort', 'rank_order'],
  fetch: async ({ filters, signal }) => {
    const { from, to } = effective(filters.range)
    // Checked here as well as in the picker: a deep link can carry any range.
    if (from > to) throw { message: t('team.usage.rangeInverted') }
    if (daysBetween(from, to) > MAX_DAYS) throw { message: t('team.usage.rangeTooLarge', { max: MAX_DAYS }) }
    const res = await teamUsage(filters.team ?? ownTeamId.value, { start: from, end: to, subtree: filters.subtree }, signal)
    // `extra` is kept by useListPage only for the response it accepts (a stale one is dropped).
    return { items: res.by_member, total: res.by_member.length, extra: res }
  }
})
const result = computed(() => list.extra.value)

const teamId = computed(() => list.applied.value.team ?? ownTeamId.value)
const range = computed(() => effective(list.filters.range))
const onTeam = (id: number | null) => list.apply({ team: id === null || id === ownTeamId.value ? null : id })

function onRange(r: { startDate: string; endDate: string }) {
  rangeError.value = ''
  if (daysBetween(r.startDate, r.endDate) > MAX_DAYS) {
    rangeError.value = t('team.usage.rangeTooLarge', { max: MAX_DAYS })
    return
  }
  void list.apply({ range: { from: r.startDate, to: r.endDate } })
}

/** 重置 clears the range and 含下级 but keeps the picked team (as on the members page). */
function onReset() {
  rangeError.value = ''
  rankToken.value++
  void list.reset(['team'])
}

/* ---- trend and model split: the same team, subtree flag and range as the totals ---- */
type Metric = 'requests' | 'total_tokens' | 'cost'
const metric = ref<Metric>('requests')
/** The trend and the bars wear the metric's colour of every chart (metricColours.ts): requests navy, tokens blue, cost dark green. */
const METRIC_TONE = { requests: METRIC_COLOURS.requests, total_tokens: METRIC_COLOURS.tokens, cost: METRIC_COLOURS.cost } as const satisfies Record<Metric, unknown>
const granularity = ref<'day' | 'hour'>('day')
const metricOptions = computed<Array<{ value: Metric; label: string }>>(() => [
  { value: 'requests', label: t('team.usage.requests') },
  { value: 'total_tokens', label: t('team.usage.tokens') },
  { value: 'cost', label: t('team.usage.cost') }
])
/** usage.MaxHourlyRange: hourly buckets are served for at most 7 days (400 GATEX_HOURLY_RANGE_TOO_LARGE beyond). */
const HOURLY_MAX_DAYS = 7
const hourlyAllowed = computed(() => {
  const { from, to } = effective(list.applied.value.range)
  return from <= to && daysBetween(from, to) <= HOURLY_MAX_DAYS
})
const granularityOptions = computed<Array<{ value: 'day' | 'hour'; label: string; disabled?: boolean; reason?: string }>>(() => [
  { value: 'day', label: t('team.dashboard.byDay') },
  { value: 'hour', label: t('team.dashboard.byHour'), disabled: !hourlyAllowed.value, reason: t('team.dashboard.hourlyLimit', { max: HOURLY_MAX_DAYS }) }
])
// A range widened past the limit while 按小时 is on: back to days (before the trend is asked for again).
watch(hourlyAllowed, (ok) => {
  if (!ok && granularity.value === 'hour') granularity.value = 'day'
}, { flush: 'sync' })

/** What the charts ask for, or null while the range is one the server refuses (the page then shows why). */
const query = computed(() => {
  const f = list.applied.value
  const { from, to } = effective(f.range)
  if (from > to || daysBetween(from, to) > MAX_DAYS) return null
  return { team: f.team ?? ownTeamId.value, start: from, end: to, subtree: f.subtree }
})

interface Loaded<T> {
  loading: boolean
  error: string
  data: T | null
  controller: AbortController | null
}
const trend = reactive<Loaded<TeamTrend>>({ loading: true, error: '', data: null, controller: null })
const models = reactive<Loaded<TeamModels>>({ loading: true, error: '', data: null, controller: null })

async function run<T>(state: Loaded<T>, fetch: (signal: AbortSignal) => Promise<T>): Promise<void> {
  state.controller?.abort()
  const mine = (state.controller = new AbortController())
  state.loading = true
  state.error = ''
  try {
    const data = await fetch(mine.signal)
    if (mine.signal.aborted) return
    ;(state as Loaded<unknown>).data = data
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    state.data = null
    state.error = errorMessage(e, t('house.list.loadFailed'))
  }
  if (!mine.signal.aborted) state.loading = false
}

function loadTrend(): Promise<void> | void {
  const q = query.value
  if (!q) return
  return run(trend, (signal) => teamUsageTrend(q.team, { start: q.start, end: q.end, subtree: q.subtree, granularity: granularity.value }, signal))
}
function loadModels(): Promise<void> | void {
  const q = query.value
  if (!q) return
  return run(models, (signal) => teamUsageModels(q.team, { start: q.start, end: q.end, subtree: q.subtree }, signal))
}
watch(() => JSON.stringify(query.value), () => (void loadTrend(), void loadModels()), { immediate: true })
watch(granularity, () => void loadTrend())
onBeforeUnmount(() => {
  trend.controller?.abort()
  models.controller?.abort()
})

const pad = (n: number) => String(n).padStart(2, '0')
/** `11-20`, or `11-20 14:00` for an hour; in the browser's zone, which is the one the buckets were asked in. */
function bucketLabel(iso: string, hourly: boolean): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const day = `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  return hourly ? `${day} ${pad(d.getHours())}:00` : day
}
const trendPoints = computed(() => (trend.data?.buckets ?? []).map((b) => ({ label: bucketLabel(b.start, trend.data?.granularity === 'hour'), value: b[metric.value] ?? 0 })))
const money4 = (n: number): string => formatMoney(n, 4)
const metricFormat = computed(() => (metric.value === 'cost' ? money4 : formatNumber))

/** The split is by cost; a range in which nothing was billed is split by requests instead. */
const modelsByCost = computed(() => (models.data?.totals.cost ?? 0) > 0)
const MODEL_SLICES = 6
const modelSlices = computed(() => {
  const value = (m: { cost: number; requests: number }) => (modelsByCost.value ? m.cost : m.requests)
  const rows = [...(models.data?.models ?? [])].sort((a, b) => value(b) - value(a))
  const head = rows.slice(0, MODEL_SLICES).map((m) => ({ label: m.model, value: value(m) }))
  const rest = rows.slice(MODEL_SLICES).reduce((s, m) => s + value(m), 0)
  return rest > 0 ? [...head, { label: t('team.dashboard.otherModels'), value: rest }] : head
})
const modelFormat = computed(() => (modelsByCost.value ? money4 : formatNumber))
const modelRows = computed(() => models.data?.models ?? [])
const modelColumns = computed<Column[]>(() => [
  { key: 'model', label: t('team.dashboard.model'), sortable: true },
  { key: 'requests', label: t('team.usage.requests'), sortable: true },
  { key: 'total_tokens', label: t('team.usage.tokens'), sortable: true },
  { key: 'cost', label: t('team.usage.cost'), sortable: true }
])

/* ---- 用量排行 (docs/gatex/design/usage-ranking.md): the shared card, read on its own, paged and sorted by the server ---- */
/** The card's order in the address: `sort_by` / `sort_order` belong to the list state of this page. */
const RANK_SORT_URL = { by: 'rank_sort', order: 'rank_order' }
const rankKey = computed(() => `${JSON.stringify(query.value)}|${rankToken.value}`)
/**
 * The same team, range and 含下级 as the totals, asked the same way: neither names a time zone, so the http layer adds
 * the browser's to both (api/http.ts) and they read the same days.
 */
function loadRanking(q: RankingQuery, signal: AbortSignal): Promise<UsageRankingData> {
  const at = query.value
  if (!at) return Promise.reject(new Error('range'))
  return getTeamRanking(at.team, { start: at.start, end: at.end, subtree: at.subtree, ...q }, signal)
}
/** The export's file names the team (its code once the list has it), the days and 含下级. */
const rankExportLabel = computed(() => {
  const at = query.value
  if (!at) return ''
  const team = scope.teams.value.find((x) => x.id === at.team)?.code ?? `#${at.team}`
  return `${team}-${at.start}至${at.end}${at.subtree ? `-${t('team.members.subtreeHint')}` : ''}`
})
/** A member opens its calls in 调用明细 (团队), a key the calls of that key; with the same team, range and 含下级. */
function openRanked(row: RankingItem, target: 'user' | 'key'): void {
  const f = list.applied.value
  const { from, to } = effective(f.range)
  const at: Record<string, string> = { range_from: from, range_to: to, member: String(row.member_id) }
  if (f.team !== null) at.team = String(f.team)
  if (f.subtree) at.subtree = '1'
  if (target === 'key' && row.key_id) at.key = String(row.key_id)
  void router.push({ path: '/usage/team', query: at })
}

/** The ten members that used most: by cost, or by requests while nothing in the range was billed. */
const topByCost = computed(() => list.items.value.some((m) => m.cost > 0))
const topMembers = computed(() => {
  const value = (m: { cost: number; requests: number }) => (topByCost.value ? m.cost : m.requests)
  return [...list.items.value]
    .filter((m) => value(m) > 0)
    .sort((a, b) => value(b) - value(a))
    .slice(0, 10)
    .map((m) => ({ label: m.display_name || m.email, value: value(m) }))
})

const teamRows = computed(() => {
  const base = Math.min(...(result.value?.by_team ?? []).map((x) => x.path.split('/').filter(Boolean).length))
  return (result.value?.by_team ?? []).map((x) => ({ ...x, level: x.path.split('/').filter(Boolean).length - base }))
})
const teamColumns = computed<Column[]>(() => [
  { key: 'name', label: t('team.usage.col.team') },
  { key: 'requests', label: t('team.usage.requests') },
  { key: 'total_tokens', label: t('team.usage.tokens') },
  { key: 'cost', label: t('team.usage.col.ownCost') },
  { key: 'subtree_cost', label: t('team.usage.col.subtreeCost') }
])

/** Requests count every record, cost only billed ones: say so only when some member of the range shows the effect. */
const zeroCostHint = computed(() => list.items.value.some((r) => r.requests > 0 && r.cost === 0))

const formatNumber = (n: number): string => (n || 0).toLocaleString('en-US')
</script>
