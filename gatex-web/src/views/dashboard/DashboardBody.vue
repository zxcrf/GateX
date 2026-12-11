<template>
  <Page>
    <!-- 全平台 / 团队 / 我的: at the right of the top bar. -->
    <DashboardTabs />

    <!-- AIStack dashboard filter row: no card, no captions -->
    <div class="flex flex-wrap items-center gap-2" data-test="my-filters">
      <div class="w-[240px] max-w-full">
        <GxDateRangePicker :start-date="range.from" :end-date="range.to" :aria-label="t('team.usage.range')" @change="onRange" />
      </div>
      <div class="w-[160px] max-w-full">
        <GxSelect id="my-group" :model-value="filters.group" :options="groupOptions" :aria-label="t('dash.my.group')" data-test="my-group" @update:model-value="(v) => pick('group', Number(v) || 0)" />
      </div>
      <div class="w-[200px] max-w-full">
        <GxSelect id="my-key" :model-value="filters.key" :options="keyOptions" :aria-label="t('dash.my.key')" data-test="my-key" @update:model-value="(v) => pick('key', Number(v) || 0)" />
      </div>
      <div class="w-[200px] max-w-full">
        <GxSelect id="my-model" :model-value="filters.model" :options="modelOptions" :aria-label="t('team.dashboard.model')" data-test="my-model" @update:model-value="(v) => pick('model', typeof v === 'string' ? v : '')" />
      </div>
      <Segmented :model-value="granularity" :options="granularityOptions" :label="t('team.dashboard.granularity')" size="md" data-test="my-granularity" @update:model-value="(g) => (granularity = g)" />
      <GxButton :loading="busy" class="ml-auto" data-test="my-refresh" @click="refresh">
        <template #icon><GxIcon name="refresh" /></template>
        {{ t('ops.refresh') }}
      </GxButton>
    </div>
    <PanelError v-if="lookupError" :message="lookupError" data-test="my-lookup-error" @retry="loadLookups" />

    <!-- One card of tiles parted by hairlines, as the platform view's (KpiTile). -->
    <PanelError v-if="stats.error" :message="stats.error" data-test="my-stats-error" @retry="loadStats" />
    <section v-else class="gx-card min-w-0 overflow-hidden" data-test="my-cards">
      <div class="grid grid-cols-2 gap-px bg-border lg:grid-cols-5">
        <template v-if="!stats.data">
          <div v-for="i in 5" :key="i" class="flex h-[96px] flex-col justify-center gap-3 bg-surface px-4"><GxSkeleton height="14px" width="45%" /><GxSkeleton height="26px" width="60%" /></div>
        </template>
        <template v-else>
          <KpiTile v-for="c in cards" :key="c.key" :title="c.title" :value="c.value" :icon="c.icon" :tone="c.variant" :data-test="`my-card-${c.key}`">
            <template v-if="c.hint" #default><p class="truncate" :title="c.hint" data-test="stat-hint">{{ c.hint }}</p></template>
          </KpiTile>
        </template>
      </div>
    </section>

    <TokenTrend :state="trendView" :title="t('dash.trend.tokens')" test-id="my-trend" cache-write @retry="loadSnapshot" />

    <div class="grid grid-cols-1 gap-4 xl:grid-cols-2">
      <DistributionCard :state="modelRows" :title="t('dash.models.title')" :name-header="t('team.dashboard.model')" test-id="my-models" @retry="loadSnapshot" />
      <DistributionCard :state="groupRows" :title="t('dash.my.groups')" :name-header="t('dash.my.group')" test-id="my-groups" @retry="loadSnapshot" />
      <DistributionCard :state="keyRows" :title="t('dash.my.keys')" name-header="API Key" test-id="my-keys" :note="keysTotal > KEY_WINDOW ? t('dash.drill.keysCapped', { n: KEY_WINDOW }) : ''" @retry="retryKeyDist" />
    </div>
  </Page>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getAvailableGroups } from '@/api/groups'
import { listKeys } from '@/api/keys'
import type { Group } from '@/api/types'
import { getMyModels, getMySnapshot, type MySnapshot } from '@/api/usageDashboard'
import { getUsageStats, type UsageStats } from '@/api/usageRecords'
import { GxButton, GxDateRangePicker, GxSelect, GxSkeleton } from '@/components/base'
import { decodeEntities, formatCompact, formatHitRate, formatMoney, formatNumber, Page, Segmented } from '@/components/house'
import { GxIcon, type GxIconName } from '@/components/icons'
import { loaded } from '@/views/platform/ops/loaded'
import { msText, trendRows, totalsOf, type DistRow, type TrendRow } from './dashboardMetrics'
import { getZone } from '@/utils/serverZone'
import { dayText, parseWall } from '@/utils/zoned'
import { addDays, bucketKeys, HOURLY_MAX_DAYS, startOfDay, type Granularity } from './dashboardRange'
import { idlePanel, runPanel, type PanelView } from './panel'
import DashboardTabs from './DashboardTabs.vue'
import PanelError from './PanelError.vue'
import DistributionCard from './parts/DistributionCard.vue'
import KpiTile from './parts/KpiTile.vue'
import TokenTrend from './parts/TokenTrend.vue'

/**
 * 工作台 (everybody), after AIStack's workspace dashboard: the member's own use, from the member endpoints only
 * (/usage/stats, /usage/dashboard/snapshot-v2 and /models, /keys, /groups/available). The filters (days, plan,
 * API key, model, granularity) narrow every block; each block reads and fails on its own. The member endpoints
 * take whole days, so this page has no minute window.
 */
const { t } = useI18n()

/* ---- filters ---- */
const DAY = 86400000
/** The last `n` days up to today, the days of the SERVER's zone (what the member endpoints cut their days in). */
const lastDays = (n: number) => {
  const now = Date.now()
  return { from: dayText(addDays(startOfDay(now), -(n - 1)), getZone()), to: dayText(now, getZone()) }
}
const range = ref(lastDays(7))
const filters = reactive({ group: 0, key: 0, model: '' })
// The personal dashboard reads upstream's snapshot: by day or hour only (no minute).
const granularity = ref<Exclude<Granularity, 'minute'>>('day')
/** The first instant of a `YYYY-MM-DD` of the server's zone. */
const dayOf = (s: string): Date => new Date(parseWall(s, getZone()) ?? startOfDay(Date.now()))
const spanDays = (): number => Math.round((dayOf(range.value.to).getTime() - dayOf(range.value.from).getTime()) / DAY) + 1
const hourlyAllowed = computed(() => spanDays() <= HOURLY_MAX_DAYS)
const granularityOptions = computed<Array<{ value: Exclude<Granularity, 'minute'>; label: string; disabled?: boolean; reason?: string }>>(() => [
  { value: 'hour', label: t('team.dashboard.byHour'), disabled: !hourlyAllowed.value, reason: t('team.dashboard.hourlyLimit', { max: HOURLY_MAX_DAYS }) },
  { value: 'day', label: t('team.dashboard.byDay') }
])
const dates = () => ({ start_date: range.value.from, end_date: range.value.to, timezone: getZone() })
const narrow = () => ({ group_id: filters.group || undefined, api_key_id: filters.key || undefined })

/* ---- blocks ---- */
const stats = reactive(loaded<UsageStats>())
const snapshot = reactive(loaded<MySnapshot>())
const modelNames = reactive(loaded<string[]>())
const groups = reactive(loaded<Group[]>())
const keys = reactive(loaded<Array<{ id: number; name: string; last_used_at: string | null }>>())
const keyDist = reactive(loaded<DistRow[]>())
const panels = () => [stats, snapshot, modelNames, groups, keys, keyDist]
const busy = computed(() => panels().some((p) => p.loading))
const failed = (): string => t('house.list.loadFailed')

const loadStats = () => runPanel(stats, (s) => getUsageStats({ ...dates(), ...narrow(), model: filters.model || undefined }, s), failed())
const loadSnapshot = () => runPanel(snapshot, (s) => getMySnapshot({ ...dates(), ...narrow(), model: filters.model || undefined, granularity: granularity.value }, s), failed())
const loadModelNames = () => runPanel(modelNames, async (s) => (await getMyModels({ ...dates(), ...narrow() }, s)).map((m) => m.model), failed())
const loadGroups = () => runPanel(groups, (s) => getAvailableGroups(s), failed())

/** The keys the filter offers (of the chosen plan); the distribution reads the ones that were used lately. */
const KEY_WINDOW = 100
/** What is kept of a key: no secret, nothing the page does not show. */
interface KeyRow {
  id: number
  name: string
  last_used_at: string | null
}
/** How many keys the account has (when more than KEY_WINDOW, the card says it counts the latest). */
const keysTotal = ref(0)
const loadKeys = () =>
  runPanel(
    keys,
    async (s) => {
      const page = await listKeys({ page: 1, page_size: KEY_WINDOW, group_id: filters.group || undefined, sort_by: 'last_used_at', sort_order: 'desc' }, s)
      keysTotal.value = page.total
      // mapped at once: the response rows carry the keys themselves, which nothing here keeps
      return page.items.map((k): KeyRow => ({ id: k.id, name: k.name, last_used_at: k.last_used_at }))
    },
    failed()
  )
/**
 * One stats read per key that was used (all of the window's keys, five at a time): the share of each key in the window,
 * as AIStack does. A key whose read fails is left out; the card fails only when every read did.
 */
async function readKeyDist(s: AbortSignal): Promise<DistRow[]> {
  const list = (keys.data ?? []).filter((k) => (!filters.key || k.id === filters.key) && k.last_used_at)
  const out: DistRow[] = []
  let lost = 0
  for (let i = 0; i < list.length; i += 5) {
    const batch = await Promise.allSettled(list.slice(i, i + 5).map((k) => getUsageStats({ ...dates(), ...narrow(), api_key_id: k.id, model: filters.model || undefined }, s)))
    if (s.aborted) throw new Error('aborted')
    batch.forEach((r, j) => {
      if (r.status === 'rejected') lost++
      else out.push({ key: list[i + j].id, name: decodeEntities(list[i + j].name), requests: r.value.total_requests, tokens: r.value.total_tokens })
    })
  }
  if (list.length > 0 && lost === list.length) throw new Error(failed())
  return out.filter((r) => r.tokens > 0 || r.requests > 0).sort((a, b) => b.tokens - a.tokens)
}
const loadKeyDist = async (): Promise<void> => {
  if (keys.error) {
    // The distribution cannot be read without the keys: it fails with them (and is read again with them).
    keyDist.controller?.abort()
    Object.assign(keyDist, { loading: false, error: keys.error, data: null })
    return
  }
  if (!keys.data) return idlePanel(keyDist)
  await runPanel(keyDist, readKeyDist, failed())
}
/** The distribution's retry: without keys it reads them first. */
const retryKeyDist = (): void => {
  if (keys.error || !keys.data) void loadKeys().then(loadKeyDist)
  else void loadKeyDist()
}
const lookupError = computed(() => (groups.error ? failed() : keys.error ? failed() : modelNames.error ? failed() : ''))
const loadLookups = (): void => {
  if (groups.error) void loadGroups()
  if (keys.error) void loadKeys().then(loadKeyDist)
  if (modelNames.error) void loadModelNames()
}

function loadAll(): void {
  void loadStats()
  void loadSnapshot()
  void loadModelNames()
  void loadGroups()
  void loadKeys().then(loadKeyDist)
}
loadAll()

type Changed = 'range' | 'group' | 'key' | 'model' | 'granularity'
function reload(changed: Changed[]): void {
  const has = (...c: Changed[]) => c.some((x) => changed.includes(x))
  if (has('range', 'group', 'key', 'model')) void loadStats()
  if (has('range', 'group', 'key', 'model', 'granularity')) void loadSnapshot()
  if (has('range', 'group', 'key')) void loadModelNames()
  // the keys offered follow the plan; the distribution follows everything but the granularity
  if (has('group')) void loadKeys().then(loadKeyDist)
  else if (has('range', 'key', 'model')) void loadKeyDist()
}
watch([range, () => filters.group, () => filters.key, () => filters.model, granularity], ([r, g, k, m, gr], [pr, pg, pk, pm, pgr]) => {
  const changed: Changed[] = []
  if (r !== pr) changed.push('range')
  if (g !== pg) changed.push('group')
  if (k !== pk) changed.push('key')
  if (m !== pm) changed.push('model')
  if (gr !== pgr) changed.push('granularity')
  reload(changed)
})
onBeforeUnmount(() => panels().forEach((p) => p.controller?.abort()))

/** A choice narrows the ones after it: a plan resets the key and the model, a key resets the model (as AIStack). */
function pick(field: 'group' | 'key' | 'model', value: number | string): void {
  if (field === 'group') Object.assign(filters, { group: value as number, key: 0, model: '' })
  else if (field === 'key') Object.assign(filters, { key: value as number, model: '' })
  else filters.model = value as string
}
function onRange(r: { startDate: string; endDate: string }): void {
  if (r.startDate === range.value.from && r.endDate === range.value.to) return
  const next = { from: r.startDate, to: r.endDate }
  filters.model = ''
  range.value = next
  if (!hourlyAllowed.value) granularity.value = 'day'
}
function refresh(): void {
  loadAll()
}

const groupOptions = computed(() => [{ value: 0, label: t('dash.my.allGroups') }, ...(groups.data ?? []).map((g) => ({ value: g.id, label: g.name }))])
const keyOptions = computed(() => {
  const list = keys.data ?? []
  const extra = filters.key && !list.some((k) => k.id === filters.key) ? [{ value: filters.key, label: `#${filters.key}` }] : []
  return [{ value: 0, label: t('dash.drill.allKeys') }, ...list.map((k) => ({ value: k.id, label: decodeEntities(k.name) })), ...extra]
})
const modelOptions = computed(() => {
  const names = [...new Set([...(modelNames.data ?? []), ...(filters.model ? [filters.model] : [])])].sort()
  return [{ value: '', label: t('dash.my.allModels') }, ...names.map((m) => ({ value: m, label: m }))]
})

/* ---- what is shown ---- */
type Variant = 'brand' | 'success' | 'warning' | 'danger'
const cards = computed<Array<{ key: string; title: string; value: string; hint?: string; icon: GxIconName; variant: Variant }>>(() => {
  const s = stats.data
  if (!s) return []
  const c = totalsOf({ requests: s.total_requests, input: s.total_input_tokens, cacheCreation: s.total_cache_creation_tokens, cacheRead: s.total_cache_read_tokens, output: s.total_output_tokens })
  return [
    { key: 'requests', title: t('dash.my.requests'), value: formatNumber(s.total_requests), icon: 'lightning', variant: 'success' },
    { key: 'tokens', title: 'Token', value: formatCompact(s.total_tokens), hint: t('dash.my.tokensDetail', { input: formatCompact(c.totalInput), output: formatCompact(s.total_output_tokens) }), icon: 'databaseSeal', variant: 'warning' },
    { key: 'cache', title: t('dash.my.cache'), value: formatHitRate(c.cacheHitRate), hint: t('dash.my.cacheDetail', { read: formatCompact(s.total_cache_read_tokens), write: formatCompact(s.total_cache_creation_tokens) }), icon: 'databaseSeal', variant: 'success' },
    { key: 'cost', title: t('dash.my.cost'), value: formatMoney(s.total_actual_cost), hint: t('dash.my.costStandard', { cost: formatMoney(s.total_cost) }), icon: 'wallet', variant: 'brand' },
    { key: 'duration', title: t('dash.my.duration'), value: msText(s.average_duration_ms), icon: 'clock', variant: 'danger' }
  ]
})

const gridKeys = (): string[] => {
  const start = dayOf(range.value.from)
  const end = new Date(addDays(dayOf(range.value.to).getTime(), 1))
  return bucketKeys({ start, end }, granularity.value)
}
const trendView = computed<PanelView<TrendRow[]>>(() => ({ loading: snapshot.loading, error: snapshot.error, data: snapshot.data ? trendRows(gridKeys(), snapshot.data.trend, []) : null }))
const snapshotRows = <T,>(f: (s: MySnapshot) => T[]): PanelView<T[]> => ({ loading: snapshot.loading, error: snapshot.error, data: snapshot.data ? f(snapshot.data) : null })
const modelRows = computed<PanelView<DistRow[]>>(() => snapshotRows((s) => s.models.map((m) => ({ key: m.model, name: m.model, requests: m.requests, tokens: m.total_tokens }))))
const groupRows = computed<PanelView<DistRow[]>>(() => snapshotRows((s) => s.groups.map((g) => ({ key: g.group_id, name: g.group_name, requests: g.requests, tokens: g.total_tokens }))))
// While the keys are read again (another plan) the card shows no figures of the old ones.
const keyRows = computed<PanelView<DistRow[]>>(() => ({ loading: keyDist.loading || keys.loading, error: keyDist.error, data: keys.loading ? null : keyDist.data }))
</script>
