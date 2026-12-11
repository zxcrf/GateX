<template>
  <GxDrawer :show="show" :title="t('usage.session.title')" :width="960" @close="emit('close')">
    <div class="space-y-4" data-test="usage-session">
      <!-- Which conversation: the id the client sent, whole, with copy. -->
      <div class="flex min-w-0 items-center gap-2 rounded-md bg-canvas px-4 py-3">
        <span class="shrink-0 text-body text-fg-muted">{{ t('usage.field.session') }}：</span>
        <span class="min-w-0 flex-1 break-all font-mono text-body text-fg" data-test="session-drawer-id">{{ sessionId }}</span>
        <CopyButton :value="sessionId" :label="t('usageAll.copy.session')" class="shrink-0" />
      </div>
      <p class="text-caption text-fg-muted" data-test="session-hint">{{ t('usage.session.hint', { days: SESSION_LOOKBACK_DAYS }) }}</p>

      <!-- The totals of the whole conversation (every call, loaded or not). -->
      <section class="grid grid-cols-2 gap-3 sm:grid-cols-4" :aria-busy="summaryState === 'loading'" data-test="session-summary">
        <template v-if="summary">
          <div v-for="c in cards" :key="c.key" class="rounded-md border border-border px-3 py-2" :data-test="`session-${c.key}`">
            <p class="text-caption text-fg-muted">{{ c.label }}</p>
            <p class="text-emphasis font-semibold tabular-nums text-fg">{{ c.value }}</p>
          </div>
        </template>
        <GxAlert v-else-if="summaryState === 'error'" type="warning" class="col-span-full" data-test="session-summary-error">
          <span>{{ t('usage.stat.failed', { message: summaryError }) }}</span>
          <template #action><GxButton size="sm" @click="loadSummary">{{ t('house.list.retry') }}</GxButton></template>
        </GxAlert>
        <template v-else>
          <div v-for="i in 4" :key="i" class="flex h-[58px] items-center rounded-md border border-border px-3"><GxSkeleton height="16px" width="60%" /></div>
        </template>
      </section>
      <p v-if="span" class="text-caption text-fg-muted tabular-nums" data-test="session-span">{{ span }}</p>

      <!-- The calls, oldest first: a long pause between two of them is marked, it usually starts a new part of the work. -->
      <ol class="space-y-2" data-test="session-turns">
        <template v-for="(r, i) in turns" :key="r.id">
          <li v-if="gapBefore(i)" class="flex items-center gap-2 text-caption text-fg-muted" data-test="session-gap">
            <span class="h-px flex-1 bg-border"></span>
            <span class="tabular-nums">{{ t('usage.session.gap', { gap: gapLabel(gapBefore(i)!) }) }}</span>
            <span class="h-px flex-1 bg-border"></span>
          </li>
          <li class="rounded-md border border-border bg-surface" data-test="session-turn" :data-id="r.id">
            <div class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3">
              <span class="inline-flex h-6 min-w-6 items-center justify-center rounded-full bg-brand-50 px-1.5 text-caption font-semibold tabular-nums text-brand-600" data-test="turn-number">{{ i + 1 }}</span>
              <span class="font-mono tabular-nums text-body text-fg" data-test="turn-time">{{ formatDateTime(r.created_at) }}</span>
              <span class="min-w-0 truncate text-body text-fg" :title="r.model" data-test="turn-model">{{ r.model || NONE }}</span>
              <span v-if="who(r)" class="min-w-0 truncate text-body text-fg-muted" :title="who(r)" data-test="turn-who">{{ who(r) }}</span>
              <GxTag v-if="typeof r.status_code === 'number'" :tone="r.status_code >= 500 ? 'danger' : r.status_code >= 400 ? 'warning' : 'neutral'" data-test="turn-status">{{ r.status_code }}</GxTag>
              <span class="ml-auto flex shrink-0 items-center gap-1">
                <GxButton
                  v-if="bodyAllowed"
                  size="sm"
                  variant="link"
                  :aria-expanded="expanded.has(r.id)"
                  data-test="turn-toggle"
                  @click="toggle(r.id)"
                >{{ expanded.has(r.id) ? t('usage.session.collapse') : t('usage.session.expand') }}</GxButton>
                <GxButton size="sm" variant="link" data-test="turn-detail" @click="openDetail(r)">{{ t('usage.detail') }}</GxButton>
              </span>
            </div>
            <p class="flex flex-wrap gap-x-4 gap-y-1 border-t border-border px-4 py-2 text-caption text-fg-muted tabular-nums" data-test="turn-facts">
              <span>{{ t('usage.session.tokens', { input: formatNumber(cacheUsage(r).total), output: formatNumber(r.output_tokens) }) }}</span>
              <span v-if="usedCache(cacheUsage(r))">{{ t('usageAll.tokens.cacheLine', { rate: hitRateText(cacheUsage(r)) }) }}</span>
              <span v-if="r.first_token_ms != null">{{ t('usageAll.latency.firstToken') }} {{ formatDuration(r.first_token_ms) }}</span>
              <span>{{ t('usageAll.latency.duration') }} {{ formatDuration(r.duration_ms) }}</span>
              <span>{{ rowCost(r.actual_cost) }}</span>
            </p>
            <!-- Read when first opened, kept while the view is open: closing and opening the turn again is no new read. -->
            <div v-if="opened.has(r.id)" v-show="expanded.has(r.id)" class="border-t border-border px-4 py-3">
              <SessionTurnTranscript :record-id="r.id" />
            </div>
          </li>
        </template>
      </ol>

      <GxAlert v-if="turnsError" type="error" data-test="session-error">
        <span>{{ turnsError }}</span>
        <template #action><GxButton size="sm" data-test="session-retry" @click="loadTurns">{{ t('house.list.retry') }}</GxButton></template>
      </GxAlert>
      <p v-else-if="turnsLoading && turns.length === 0" class="py-8 text-center text-body text-fg-muted" role="status" data-test="session-loading">{{ t('usage.session.loading') }}</p>
      <p v-else-if="!turnsLoading && turns.length === 0" class="py-8 text-center text-body text-fg-muted" data-test="session-empty">{{ t('usage.session.empty') }}</p>

      <div v-if="turns.length > 0" class="flex items-center justify-between gap-2">
        <span class="text-caption text-fg-muted tabular-nums" data-test="session-loaded">{{ loadedText }}</span>
        <GxButton v-if="cursor" size="sm" :loading="turnsLoading" :disabled="turnsLoading" data-test="session-more" @click="loadTurns">{{ t('usage.session.more') }}</GxButton>
      </div>
    </div>

    <!-- One call of the conversation in full: on top of this view, which stays as it was. -->
    <UsageDetailDrawer :show="detail.open" :record="detail.row" :load="load" :show-upstream="showUpstream" :body-allowed="bodyAllowed" @close="detail.open = false" />
  </GxDrawer>
</template>

<script setup lang="ts" generic="V">
import { computed, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import type { UsageRecord } from '@/api/usageRecords'
import { GxAlert, GxButton, GxDrawer, GxSkeleton, GxTag } from '@/components/base'
import { CopyButton, formatDateTime, formatNumber } from '@/components/house'
import { cacheUsage, hitRateText, usedCache } from './cacheUsage'
import SessionTurnTranscript from './SessionTurnTranscript.vue'
import UsageDetailDrawer from './UsageDetailDrawer.vue'
import { durationLabel, memberLabel, NONE, rowCost, totalCost } from './usageLabels'
import { formatDuration } from './usageLatency'
import { SESSION_LOOKBACK_DAYS, sessionWindow, type SessionSource, type SessionWindow, type UsageSummary } from './usageSource'

/**
 * 会话: every call a client made with one session id (the session-id / X-Session-Id / X-Client-Id … it sent), oldest
 * first, as one conversation: the totals of all of it, each call with its time, model, tokens and cost, a marked
 * pause where the client was idle for a while, and, for a viewer who may read the stored bodies, what each call said
 * (opened one by one: every read is audited). The list's scope carries over (`filters`: the team in the team list);
 * its other filters do not.
 */
const props = defineProps<{
  show: boolean
  sessionId: string
  source: SessionSource<V>
  /** The list's applied filters (its scope). */
  filters: V
  /** The viewer may read the stored request / response of these calls (as the detail drawer). */
  bodyAllowed?: boolean
  /** Name the person behind each call (the team and platform lists; the own list's calls are all the viewer's). */
  showWho?: boolean
  showUpstream?: boolean
  /** Refreshes a call by id for its detail. */
  load?: (id: number, signal: AbortSignal) => Promise<UsageRecord>
}>()
const emit = defineEmits<{ (e: 'close'): void }>()
const { t } = useI18n()

/** A pause this long between two calls is marked: the client was idle, the work likely moved on. */
const GAP_MS = 30 * 60 * 1000

const turns = shallowRef<UsageRecord[]>([])
const cursor = ref<string | null>(null)
const total = ref<number | null>(null)
const turnsLoading = ref(false)
const turnsError = ref('')
const summary = ref<UsageSummary | null>(null)
const summaryState = ref<'loading' | 'ok' | 'error'>('loading')
const summaryError = ref('')
/** Turns whose conversation is shown, and those read so far (kept, hidden, when closed again). */
const expanded = reactive(new Set<number>())
const opened = reactive(new Set<number>())
const detail = reactive<{ open: boolean; row: UsageRecord | null }>({ open: false, row: null })

let win: SessionWindow = sessionWindow()
let turnsController: AbortController | null = null
let summaryController: AbortController | null = null

function reset(): void {
  turnsController?.abort()
  summaryController?.abort()
  turns.value = []
  cursor.value = null
  total.value = null
  turnsLoading.value = false
  turnsError.value = ''
  summary.value = null
  summaryState.value = 'loading'
  summaryError.value = ''
  expanded.clear()
  opened.clear()
  detail.open = false
  detail.row = null
}

/** The next page (the first when nothing is loaded); a failure keeps what was loaded and offers a retry. */
async function loadTurns(): Promise<void> {
  turnsController?.abort()
  const mine = (turnsController = new AbortController())
  const first = turns.value.length === 0
  turnsLoading.value = true
  turnsError.value = ''
  try {
    const page = await props.source.turns(props.sessionId, win, first ? null : cursor.value, props.filters, mine.signal)
    if (mine.signal.aborted) return
    const seen = new Set(turns.value.map((r) => r.id))
    turns.value = [...turns.value, ...page.items.filter((r) => !seen.has(r.id))]
    cursor.value = page.nextCursor
    if (typeof page.total === 'number') total.value = page.total
  } catch (e) {
    if (!mine.signal.aborted) turnsError.value = errorMessage(e)
  } finally {
    if (!mine.signal.aborted) turnsLoading.value = false
  }
}

async function loadSummary(): Promise<void> {
  summaryController?.abort()
  const mine = (summaryController = new AbortController())
  summary.value = null
  summaryState.value = 'loading'
  try {
    const s = await props.source.summary(props.sessionId, win, props.filters, mine.signal)
    if (mine.signal.aborted) return
    summary.value = s
    summaryState.value = 'ok'
  } catch (e) {
    if (mine.signal.aborted) return
    summaryError.value = errorMessage(e)
    summaryState.value = 'error'
  }
}

watch(
  [() => props.show, () => props.sessionId],
  ([open, id]) => {
    reset()
    if (!open || !id) return
    win = sessionWindow()
    void loadTurns()
    void loadSummary()
  },
  { immediate: true }
)
onBeforeUnmount(reset)

function toggle(id: number): void {
  if (expanded.has(id)) {
    expanded.delete(id)
    return
  }
  opened.add(id)
  expanded.add(id)
}

function openDetail(r: UsageRecord): void {
  detail.row = r
  detail.open = true
}

const cards = computed(() => {
  const s = summary.value!
  return [
    { key: 'requests', label: t('usage.session.turns'), value: formatNumber(s.requests) },
    { key: 'tokens', label: t('usage.stat.tokens'), value: formatNumber(s.tokens) },
    { key: 'cost', label: t('usage.stat.cost'), value: totalCost(s.cost) },
    { key: 'duration', label: t('usage.stat.duration'), value: s.durationMs === null ? '-' : durationLabel(s.durationMs) }
  ]
})

/** From the first call to the last one loaded (the last of all once every page is in). */
const span = computed(() => {
  const list = turns.value
  if (list.length === 0) return ''
  const from = list[0].created_at
  const to = list[list.length - 1].created_at
  const key = cursor.value ? 'usage.session.spanPartial' : 'usage.session.span'
  return t(key, { from: formatDateTime(from), to: formatDateTime(to), length: gapLabel(Math.max(0, Date.parse(to) - Date.parse(from))) })
})

const loadedText = computed(() =>
  total.value !== null ? t('usage.session.loaded', { n: formatNumber(turns.value.length), total: formatNumber(total.value) }) : t('usage.session.loadedSome', { n: formatNumber(turns.value.length) })
)

/** The pause before call `i` when it is a long one (ms), else null. */
function gapBefore(i: number): number | null {
  if (i === 0) return null
  const gap = Date.parse(turns.value[i].created_at) - Date.parse(turns.value[i - 1].created_at)
  return gap >= GAP_MS ? gap : null
}

/** 3 分钟 / 2 小时 5 分钟 / 1 天 3 小时: the two largest units. */
function gapLabel(ms: number): string {
  const minutes = Math.round(ms / 60000)
  if (minutes < 60) return t('usage.session.minutes', { n: minutes })
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return minutes % 60 ? t('usage.session.hoursMinutes', { h: hours, m: minutes % 60 }) : t('usage.session.hours', { n: hours })
  const days = Math.floor(hours / 24)
  return hours % 24 ? t('usage.session.daysHours', { d: days, h: hours % 24 }) : t('usage.session.days', { n: days })
}

/** Who made the call (team and platform lists): the member, else the upstream user; '' in the own list. */
function who(r: UsageRecord): string {
  if (!props.showWho) return ''
  if (r.who) return r.who.name
  if (r.member && r.member.id) return memberLabel(r.member)
  return r.user?.email ?? ''
}
</script>
