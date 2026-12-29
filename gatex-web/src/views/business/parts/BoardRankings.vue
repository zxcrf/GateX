<template>
  <!--
    三榜 (§6.2): 部门排行 (含零用量在编部门，兜底行置底)、应用 / API Key 排行 (单 Key 可原地标注应用名，多 Key 合并行不可编辑)、
    活跃用户排行 (Top 5 / Top 10 占比、均衡 / 线性缩放、行内真实的模型构成)。一榜失败只清空这一块 (§6.3)。
  -->
  <section class="rounded-lg border border-border bg-surface" data-test="board-rankings">
    <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
      <Segmented :model-value="tab" :options="tabOptions" :label="t('businessBoard.title')" data-test="board-tabs" @update:model-value="setTab" />
      <div class="w-56 max-w-full">
        <GxSearchInput :model-value="search" :placeholder="t('businessBoard.actions.search')" data-test="board-search" @update:model-value="onType" @search="emit('update:q', $event)" />
      </div>
    </div>

    <div v-if="tab !== 'pivot'" class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-2">
      <div class="flex flex-wrap items-center gap-3">
        <Segmented v-if="tab === 'dept'" :model-value="deptSort" :options="deptSortOptions" :label="t('businessBoard.rankings.tab.dept')" data-test="dept-sort" @update:model-value="setDeptSort" />
        <Segmented v-else-if="tab === 'key'" :model-value="keyMode" :options="keyModeOptions" :label="t('businessBoard.rankings.tab.key')" data-test="key-mode" @update:model-value="setKeyMode" />
        <Segmented v-else :model-value="scale" :options="scaleOptions" :label="t('businessBoard.rankings.tab.user')" data-test="user-scale" @update:model-value="setScale" />
        <span v-if="truncatedText" class="text-caption text-fg-muted" data-test="rankings-truncated">{{ truncatedText }}</span>
      </div>
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-caption text-fg-muted">
        <span v-if="tab === 'key' && data" data-test="keys-unnamed">{{ unnamedText }}</span>
        <span v-if="tab === 'user' && data" class="tabular-nums" data-test="user-concentration">{{ concentrationText }}</span>
      </div>
    </div>

    <div class="px-4 pb-4">
      <!-- 数据透视 reads its own levels; the rankings' three panels are not its question. -->
      <BoardPivotTree v-if="tab === 'pivot'" :window="window" :scope="scope" :mask="mask" :q="q" :cost-visible="costVisible" />

      <GxAlert v-else-if="error" type="error" data-test="rankings-error">
        <span class="text-fg">{{ error }}</span>
        <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
      </GxAlert>
      <GxSkeleton v-else-if="loading && !data" height="240px" />
      <GxEmpty v-else-if="!data || empty" data-test="rankings-empty">{{ emptyText }}</GxEmpty>

      <template v-else-if="tab === 'dept'">
        <div class="overflow-x-auto">
          <table class="gx-table gx-table-compact gx-table-plain" data-test="dept-table">
            <thead>
              <tr>
                <th class="w-14">{{ t('businessBoard.col.rank') }}</th>
                <th>{{ t('businessBoard.col.dept') }}</th>
                <th class="text-right">{{ t('businessBoard.col.tokens') }}</th>
                <th class="text-right">{{ t('businessBoard.col.share') }}</th>
                <th class="text-right">{{ t('businessBoard.col.requests') }}</th>
                <th class="text-right">{{ t('businessBoard.col.active') }}</th>
                <th class="text-right">{{ t('businessBoard.col.penetration') }}</th>
                <th v-if="showCost" class="text-right">{{ t('businessBoard.col.cost') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in deptRows" :key="row.key" :data-test="row.is_fallback ? 'dept-fallback' : 'dept-row'">
                <td class="tabular-nums text-fg-muted">{{ row.rank }}</td>
                <td class="min-w-0">
                  <div class="flex min-w-0 items-center gap-2">
                    <span class="truncate font-medium text-fg" :title="row.name">{{ row.name }}</span>
                    <span v-if="row.is_self" class="shrink-0 rounded bg-ink-100 px-1 text-caption text-fg-muted">{{ t('businessBoard.rankings.self') }}</span>
                  </div>
                  <span v-if="row.sub" class="block truncate text-caption text-fg-muted">{{ row.sub }}</span>
                </td>
                <td class="text-right tabular-nums">{{ row.tokens }}</td>
                <td class="text-right tabular-nums">{{ row.share }}</td>
                <td class="text-right tabular-nums">{{ row.requests }}</td>
                <td class="text-right tabular-nums">{{ row.members }}</td>
                <td class="text-right">
                  <GxTag v-if="row.penetration" :tone="row.penetration.tone" data-test="dept-penetration">{{ row.penetration.text }}</GxTag>
                  <span v-else class="tabular-nums text-fg-muted">{{ DASH }}</span>
                </td>
                <td v-if="showCost" class="text-right tabular-nums">{{ row.cost }}</td>
              </tr>
              <tr v-if="others" data-test="dept-others">
                <td class="text-fg-muted">{{ DASH }}</td>
                <td class="text-fg-muted">{{ t('businessBoard.rankings.others', { count: others.team_count }) }}</td>
                <td class="text-right tabular-nums">{{ formatCompact(others.total_tokens) }}</td>
                <td class="text-right text-fg-muted">{{ DASH }}</td>
                <td class="text-right tabular-nums">{{ formatNumber(others.requests) }}</td>
                <td class="text-right text-fg-muted">{{ DASH }}</td>
                <td class="text-right text-fg-muted">{{ DASH }}</td>
                <td v-if="showCost" class="text-right tabular-nums">{{ formatMoney(others.cost, 2) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>

      <template v-else-if="tab === 'key'">
        <div class="overflow-x-auto">
          <table class="gx-table gx-table-compact gx-table-plain" data-test="key-table">
            <thead>
              <tr>
                <th class="w-14">{{ t('businessBoard.col.rank') }}</th>
                <th>{{ t('businessBoard.col.app') }}</th>
                <th>{{ t('businessBoard.col.owner') }}</th>
                <th>{{ t('businessBoard.col.team') }}</th>
                <th class="text-right">{{ t('businessBoard.col.requests') }}</th>
                <th class="text-right">{{ t('businessBoard.col.tokens') }}</th>
                <th v-if="showCost" class="text-right">{{ t('businessBoard.col.cost') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(row, i) in data.keys.items" :key="row.key_id || `app-${i}`" :data-test="row.key_count > 1 ? 'key-merged-row' : 'key-row'">
                <td class="tabular-nums text-fg-muted">{{ i + 1 }}</td>
                <td class="min-w-0">
                  <div class="flex min-w-0 items-center gap-1">
                    <!-- 只有单 Key 且可编辑的行原地标注应用名；合并行切回「按单个 API Key」逐个编辑 -->
                    <KeyAppCell v-if="row.editable && row.key_count === 1" :key-id="row.key_id" :key-name="row.key_name" :name="row.app_name" :placeholder="keyTitle(row)" editable @saved="emit('saved')" />
                    <template v-else>
                      <span v-if="row.app_name" class="truncate font-medium text-fg" :title="row.app_name">{{ row.app_name }}</span>
                      <span v-else class="truncate font-medium text-fg" :title="keyTitle(row)">{{ keyTitle(row) }}</span>
                    </template>
                    <!-- An application name is what the row ranks by when it has one; without one it says so, in a tag. -->
                    <GxTag v-if="!row.app_name" tone="warning">{{ t('businessBoard.rankings.unnamed') }}</GxTag>
                  </div>
                  <span class="block max-w-[280px] truncate text-caption text-fg-muted" :title="row.key_count > 1 ? t('businessBoard.rankings.multiKeyEdit') : row.key_name">
                    {{ keySub(row) }}
                  </span>
                </td>
                <td class="truncate">{{ row.owner_count > 1 ? t('businessBoard.csv.people', { n: row.owner_count }) : maskDisplayName(row.owner_name, mask) || maskEmail(row.owner_email, mask) || DASH }}</td>
                <td class="truncate">{{ row.team_count > 1 ? t('businessBoard.csv.teams', { n: row.team_count }) : row.team_name || DASH }}</td>
                <td class="text-right tabular-nums">{{ formatNumber(row.requests) }}</td>
                <td class="text-right tabular-nums font-medium">{{ formatCompact(row.total_tokens) }}</td>
                <td v-if="showCost" class="text-right tabular-nums">{{ formatMoney(row.cost, 2) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>

      <template v-else>
        <!-- The colour of a user row's bar is its model: name the palette here, or a reader has to hover every bar. -->
        <div v-if="legendItems.length > 0" class="mb-2 flex flex-wrap items-center gap-x-3 gap-y-1 px-1 text-caption text-fg-muted" data-test="user-legend">
          <span v-for="item in legendItems" :key="item.label" class="inline-flex items-center gap-1.5">
            <span :class="['h-2 w-2 shrink-0 rounded-full', item.cls]" aria-hidden="true"></span>{{ item.label }}
          </span>
        </div>
        <ul class="space-y-2.5" data-test="user-table">
          <li v-for="(row, i) in userRows" :key="row.native_user_id" class="min-w-0" data-test="user-row">
            <div class="flex items-center justify-between gap-2">
              <div class="flex min-w-0 items-center gap-2">
                <span class="w-6 shrink-0 text-right text-caption tabular-nums text-fg-muted">{{ i + 1 }}</span>
                <span class="truncate font-medium text-fg" :title="row.name">{{ row.name }}</span>
                <GxTag v-if="row.is_fallback" tone="neutral">{{ t('businessBoard.rankings.fallback') }}</GxTag>
                <span class="truncate text-caption text-fg-muted" :title="row.team_name">{{ row.team_name || DASH }}</span>
              </div>
              <span class="shrink-0 tabular-nums font-medium text-fg">{{ formatCompact(row.total_tokens) }}</span>
            </div>
            <StackedBar class="mt-1" :segments="row.segments" :ratio="row.ratio" :height="6" :aria-label="row.barLabel" data-test="user-models" />
            <div class="mt-1 flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted">
              <span class="tabular-nums">{{ t('businessBoard.col.activeDays') }} {{ formatNumber(row.active_days) }} · {{ t('businessBoard.col.models') }} {{ formatNumber(row.model_count) }}</span>
              <span class="tabular-nums">{{ t('businessBoard.col.requests') }} {{ formatNumber(row.requests) }}</span>
            </div>
          </li>
        </ul>
      </template>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BusinessDeptRow, BusinessKeyRow, BusinessRankings, BusinessScope, BusinessUserRow, BusinessWindowParams } from '@/api/businessBoard'
import { GxAlert, GxButton, GxEmpty, GxSearchInput, GxSkeleton, GxTag } from '@/components/base'
import { StackedBar } from '@/components/charts'
import { SERIES_CLASSES } from '@/components/charts/scale'
import { formatCompact, formatHitRate, formatMoney, formatNumber, Segmented } from '@/components/house'
import KeyAppCell from '@/views/keys/KeyAppCell.vue'
import { DASH, maskDisplayName, maskEmail, type BoardDeptSort, type BoardKeyMode, type BoardScale, type BoardTab } from '../businessBoardState'
import BoardPivotTree from './BoardPivotTree.vue'

const props = defineProps<{
  data: BusinessRankings | null
  loading: boolean
  error: string
  /** The window and scope the 数据透视 tab reads its levels with (the page owns them). */
  window: BusinessWindowParams
  scope: BusinessScope
  /** The window's calls (§6.3): 0 shows one empty sentence (except 低渗透, which lists the staffed departments at 0%). */
  requests: number | null
  tab: BoardTab
  deptSort: BoardDeptSort
  keyMode: BoardKeyMode
  scale: BoardScale
  mask: boolean
  /** rankings.model_palette_order: the colour of a model is its index in it, the same in every bar of the page. */
  palette: string[]
  /** The word for the models folded into `__other__` (`businessBoard.model.other`). */
  otherLabel: string
  /** 搜索 (the rankings' `q`), owned by the page. */
  q: string
  /** §3.8: the page decides once (both windows) whether the money column exists. */
  costVisible?: boolean
}>()
const emit = defineEmits<{
  (e: 'update:tab', value: BoardTab): void
  (e: 'update:deptSort', value: BoardDeptSort): void
  (e: 'update:keyMode', value: BoardKeyMode): void
  (e: 'update:scale', value: BoardScale): void
  (e: 'update:q', value: string): void
  (e: 'retry'): void
  (e: 'saved'): void
}>()

const { t } = useI18n()

/**
 * The search box: what is typed is shown at once, the read follows the input's own debounce (300 ms) — a keystroke is
 * not a request. The page owns the applied `q` (it is part of the rankings memo's key and of no address parameter).
 */
const search = ref(props.q)
watch(
  () => props.q,
  (v) => (search.value = v)
)
const onType = (v: string): void => {
  search.value = v
}

const setTab = (v: BoardTab): void => emit('update:tab', v)
const setDeptSort = (v: BoardDeptSort): void => emit('update:deptSort', v)
const setKeyMode = (v: BoardKeyMode): void => emit('update:keyMode', v)
const setScale = (v: BoardScale): void => emit('update:scale', v)

const tabOptions = computed(() => [
  { value: 'dept' as BoardTab, label: t('businessBoard.rankings.tab.dept') },
  { value: 'key' as BoardTab, label: t('businessBoard.rankings.tab.key') },
  { value: 'user' as BoardTab, label: t('businessBoard.rankings.tab.user') },
  { value: 'pivot' as BoardTab, label: t('businessBoard.rankings.tab.pivot') }
])
const deptSortOptions = computed(() => [
  { value: 'tokens' as BoardDeptSort, label: t('businessBoard.rankings.deptSort.tokens') },
  { value: 'low_penetration' as BoardDeptSort, label: t('businessBoard.rankings.deptSort.lowPenetration') }
])
const keyModeOptions = computed(() => [
  { value: 'key' as BoardKeyMode, label: t('businessBoard.rankings.keyMode.key') },
  { value: 'app' as BoardKeyMode, label: t('businessBoard.rankings.keyMode.app') }
])
const scaleOptions = computed(() => [
  { value: 'sqrt' as BoardScale, label: t('businessBoard.rankings.scale.sqrt') },
  { value: 'linear' as BoardScale, label: t('businessBoard.rankings.scale.linear') }
])

/** §3.8: the server's window flag when the page passes it; otherwise any figure of the window above zero. */
const showCost = computed(
  () =>
    props.costVisible ??
    ((props.data?.departments.totals.cost ?? 0) > 0 ||
      (props.data?.keys.items.some((k) => k.cost > 0) ?? false) ||
      (props.data?.users.items.some((u) => u.cost > 0) ?? false))
)

/** §6.3: no call at all in the window — one sentence for the whole board, but 低渗透 still lists the staffed departments. */
const emptyBoard = computed(() => props.requests === 0)
const empty = computed(() => {
  const d = props.data
  if (!d) return true
  if (props.tab === 'dept') return d.departments.items.length === 0 || (emptyBoard.value && props.deptSort !== 'low_penetration')
  if (props.tab === 'key') return d.keys.items.length === 0 || emptyBoard.value
  return d.users.items.length === 0 || emptyBoard.value
})
const emptyText = computed(() => {
  if (!props.data) return t('businessBoard.empty.panel')
  if (emptyBoard.value && !(props.tab === 'dept' && props.deptSort === 'low_penetration')) return t('businessBoard.empty.panel')
  if (props.tab === 'dept') return t('businessBoard.empty.depts')
  if (props.tab === 'key') return t('businessBoard.empty.keys')
  return t('businessBoard.empty.users')
})

/** §3.3: the departments as the server sorted them, the 兜底 row always last; `total_members = 0` is `—`, not 0%. */
const deptRows = computed(() =>
  [...(props.data?.departments.items ?? [])]
    .sort((a, b) => Number(a.is_fallback) - Number(b.is_fallback))
    .map((row: BusinessDeptRow, i: number) => {
      const penetration = row.penetration === null || row.total_members === 0 ? null : row.penetration
      return {
        key: `${row.team_id}-${row.team_code}-${i}`,
        rank: row.is_fallback ? DASH : String(i + 1),
        name: row.is_fallback ? t('businessBoard.rankings.fallback') : row.team_name || row.team_code,
        sub: row.is_fallback ? '' : row.team_code,
        tokens: formatCompact(row.total_tokens),
        share: formatHitRate(row.token_share * 100) || DASH,
        requests: formatNumber(row.requests),
        members: `${formatNumber(row.active_members)} / ${row.total_members > 0 ? formatNumber(row.total_members) : DASH}`,
        penetration:
          penetration === null
            ? null
            : {
                text: formatHitRate(penetration * 100) || DASH,
                tone: (penetration < 0.25 ? 'danger' : penetration < 0.5 ? 'warning' : 'success') as 'danger' | 'warning' | 'success'
              },
        cost: formatMoney(row.cost, 2),
        is_fallback: row.is_fallback,
        is_self: row.is_self === true
      }
    })
)
/** §3.3: what `dept_limit` cut, only while nothing is searched (the server already answers null otherwise). */
const others = computed(() => (props.data?.departments.truncated ? props.data.departments.others : null))
const truncatedText = computed(() => {
  const d = props.data
  if (!d) return ''
  if (props.tab === 'dept')
    // The fallback row never takes a place of the limit (§4.4), so it is not a "shown" department.
    return d.departments.truncated
      ? t('businessBoard.rankings.topN', {
          shown: d.departments.items.filter((i) => !i.is_fallback).length,
          total: d.departments.total_departments,
          unit: t('businessBoard.rankings.unit.dept')
        })
      : ''
  if (props.tab === 'key') return d.keys.truncated ? t('businessBoard.rankings.topN', { shown: d.keys.items.length, total: d.keys.total_items, unit: t('businessBoard.rankings.unit.key') }) : ''
  return d.users.truncated ? t('businessBoard.rankings.topN', { shown: d.users.items.length, total: d.users.total_users, unit: t('businessBoard.rankings.unit.user') }) : ''
})

/**
 * The row's name when it has no application name: the key's own name, else its owner ("曾为民 的 API Key"), else the
 * masked key. The owner column still shows who it is; this only keeps the first column from saying 未填写.
 */
function keyTitle(row: BusinessKeyRow): string {
  if (row.key_name) return row.key_name
  const owner = maskDisplayName(row.owner_name, props.mask) || maskEmail(row.owner_email, props.mask)
  if (owner) return t('businessBoard.rankings.ownerKey', { name: owner })
  return row.masked_key || t('businessBoard.rankings.unnamed')
}

/** A merged application row names how many keys, people and departments it holds; a single key its name and masked key. */
function keySub(row: BusinessKeyRow): string {
  if (row.key_count > 1) return t('businessBoard.rankings.multiKey', { n: row.key_count, people: row.owner_count, teams: row.team_count })
  // Without an application name the title is already the key's name: the sub-line keeps the masked value alone.
  if (!row.app_name && row.key_name) return row.masked_key || DASH
  return [row.key_name, row.masked_key].filter(Boolean).join(' · ') || DASH
}
const unnamedText = computed(() => {
  const n = props.data?.keys.unnamed_key_count ?? 0
  return n > 0 ? t('businessBoard.rankings.unnamedCount', { n }) : t('businessBoard.rankings.allNamed')
})

/**
 * Top 5 / Top 10 占 Token 总量的比例 (§8.2-9 的占比语义): the server computes both over the whole scope, never over a
 * search. The labels are the ranking's own (Top N); the figures go through `formatHitRate` like every other rate.
 */
const concentrationText = computed(() => {
  const u = props.data?.users
  if (!u) return ''
  return t('businessBoard.rankings.concentration', {
    top5: formatHitRate(u.top5_token_share * 100) || DASH,
    top10: formatHitRate(u.top10_token_share * 100) || DASH
  })
})

/** The colour of a model: its index in the server's palette, and the neutral grey for what was folded into `__other__`. */
const colourOf = (model: string): string => {
  if (model === '__other__') return SERIES_CLASSES[8].bg
  const i = props.palette.indexOf(model)
  return SERIES_CLASSES[(i >= 0 ? i : SERIES_CLASSES.length - 1) % SERIES_CLASSES.length].bg
}
/** The palette named above the user rows: the models the server folded the bars into, then 其他. */
const legendItems = computed(() => [
  ...props.palette.map((model) => ({ label: model, cls: colourOf(model) })),
  { label: props.otherLabel, cls: colourOf('__other__') }
])
const modelLabel = (model: string): string => (model === '__other__' ? props.otherLabel : model)

const userRows = computed(() => {
  const items = props.data?.users.items ?? []
  const max = Math.max(1, ...items.map((u) => u.total_tokens))
  return items.map((row: BusinessUserRow) => {
    const segments = row.model_breakdown.map((m) => {
      const share = row.total_tokens > 0 ? m.total_tokens / row.total_tokens : 0
      const label = modelLabel(m.model)
      return {
        key: m.model,
        label,
        value: m.total_tokens,
        colorClass: colourOf(m.model),
        labelText: `${label} ${formatHitRate(share * 100) || DASH}`,
        title: `${label} · ${formatCompact(m.total_tokens)}（${formatHitRate(share * 100) || DASH}）`
      }
    })
    const ratio = row.total_tokens > 0 ? (props.scale === 'sqrt' ? Math.sqrt(row.total_tokens / max) : row.total_tokens / max) : 0
    return {
      ...row,
      name: maskDisplayName(row.display_name, props.mask) || maskEmail(row.email, props.mask) || DASH,
      segments,
      ratio,
      barLabel: `${maskDisplayName(row.display_name, props.mask) || maskEmail(row.email, props.mask) || DASH} ${t('businessBoard.col.model')}`
    }
  })
})
</script>
