<template>
  <section class="gx-card min-w-0 overflow-hidden" data-test="ops-alerts">
    <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border p-4">
      <h3 class="gx-card-title">{{ t('ops.alerts') }}</h3>
      <div class="flex flex-wrap items-center gap-2" data-test="ops-alert-filters">
        <GxSelect class="w-[110px]" :model-value="range" :options="rangeOptions" :aria-label="t('ops.window')" :searchable="false" data-test="ops-alert-range" @update:model-value="(v) => ((range = String(v)), first())" />
        <GxSelect class="w-[120px]" :model-value="severity" :options="severityOptions" :aria-label="t('ops.alertSeverity')" :searchable="false" data-test="ops-alert-severity" @update:model-value="(v) => ((severity = String(v ?? '')), first())" />
        <GxSelect class="w-[110px]" :model-value="status" :options="statusOptions" :aria-label="t('ops.alertState')" :searchable="false" data-test="ops-alert-status" @update:model-value="(v) => ((status = String(v ?? '')), first())" />
        <GxSelect class="w-[110px]" :model-value="email" :options="emailOptions" :aria-label="t('ops.alertEmail')" :searchable="false" data-test="ops-alert-email" @update:model-value="(v) => ((email = String(v ?? '')), first())" />
        <GxButton size="sm" data-test="ops-alert-settings-open" @click="emit('configure')">
          <template #icon><GxIcon name="settings" /></template>
          {{ t('ops.rules.open') }}
        </GxButton>
      </div>
    </div>
    <p v-if="stale" class="border-b border-border px-4 py-2 text-caption text-warning-700" data-test="ops-stale-alerts">{{ stale }}</p>
    <PanelError v-if="error && !loaded" class="m-4" :message="error" data-test="ops-alerts-error" @retry="first" />
    <GxSkeleton v-else-if="!loaded" class="m-4" height="80px" />
    <GxEmpty v-else-if="events.length === 0" class="px-4 py-8" data-test="ops-alerts-empty">{{ filtered ? t('house.list.noResults') : t('ops.noAlerts') }}</GxEmpty>
    <!-- Ten rows show; the rest (and 加载更多) scroll inside the card, which never grows past them. -->
    <div v-else class="max-h-[330px] overflow-y-auto" data-test="ops-alert-list">
      <ul class="divide-y divide-border">
        <li v-for="a in events" :key="a.id" :data-id="a.id" data-test="ops-alert">
          <button type="button" class="flex min-h-[33px] w-full flex-wrap items-center gap-x-3 gap-y-1 px-4 py-1 text-left text-body hover:bg-canvas-hover" data-test="ops-alert-open" @click="open(a)">
            <GxTag :tone="severityTone(a.severity)" data-test="ops-severity">{{ severityText(a.severity) }}</GxTag>
            <span class="min-w-0 flex-1 truncate text-fg" :title="a.description">{{ a.title || a.description || `#${a.rule_id}` }}</span>
            <span :class="a.status === 'firing' ? 'text-danger-500' : 'text-fg-muted'">{{ statusText(a.status) }}</span>
            <span class="tabular-nums text-fg-muted">{{ formatDateTime(a.fired_at) }}</span>
          </button>
        </li>
      </ul>
      <div v-if="hasMore" class="flex flex-col items-center gap-1 border-t border-border p-3">
        <p v-if="moreError" class="gx-form-error" data-test="ops-alerts-more-error">{{ moreError }}</p>
        <GxButton size="sm" :loading="loadingMore" data-test="ops-alerts-more" @click="more">{{ moreError ? t('house.list.retry') : t('ops.alertMore') }}</GxButton>
      </div>
    </div>

    <GxDrawer :show="!!selected" :title="selected?.title || t('ops.alerts')" size="lg" @close="selected = null">
      <div v-if="selected" class="space-y-4" data-test="ops-alert-detail">
        <GxSkeleton v-if="detailLoading" height="120px" />
        <KeyValue v-else :items="detailItems" label-width="110px">
          <template #value-severity><GxTag :tone="severityTone(selected.severity)">{{ severityText(selected.severity) }}</GxTag></template>
          <template #value-status><span :class="selected.status === 'firing' ? 'text-danger-500' : 'text-fg'">{{ statusText(selected.status) }}</span></template>
        </KeyValue>
        <p v-if="detailError" class="gx-form-error" data-test="ops-alert-detail-error">{{ detailError }}</p>
        <p v-if="selected.description" class="break-words text-body text-fg">{{ selected.description }}</p>

        <section data-test="ops-alert-history">
          <div class="mb-2 flex items-center justify-between gap-2">
            <h4 class="gx-card-title">{{ t('ops.alertHistory') }}</h4>
            <GxSelect class="w-[110px]" :model-value="historyRange" :options="historyOptions" :aria-label="t('ops.window')" :searchable="false" data-test="ops-alert-history-range" @update:model-value="(v) => ((historyRange = String(v)), loadHistory())" />
          </div>
          <GxSkeleton v-if="historyLoading" height="48px" />
          <p v-else-if="history.length === 0" class="text-body text-fg-muted" data-test="ops-alert-history-empty">{{ t('ops.noAlerts') }}</p>
          <ul v-else class="divide-y divide-border rounded border border-border">
            <li v-for="h in history" :key="h.id" class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-body" data-test="ops-alert-history-row">
              <span :class="h.status === 'firing' ? 'text-danger-500' : 'text-fg-muted'">{{ statusText(h.status) }}</span>
              <span class="tabular-nums text-fg-muted">{{ formatDateTime(h.fired_at) }}</span>
              <span class="tabular-nums text-fg-muted">{{ lifeText(h) }}</span>
              <span class="tabular-nums text-fg">{{ valueText(h) }}</span>
            </li>
          </ul>
        </section>
      </div>
    </GxDrawer>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { errorKey, errorMessage } from '@/api/errors'
import { getOpsAlertEvent, listOpsAlertEventsQuery, type OpsAlertEvent } from '@/api/ops'
import { GxButton, GxDrawer, GxSelect, GxSkeleton, GxTag, GxEmpty } from '@/components/base'
import { formatDateTime, KeyValue, type KeyValueItem } from '@/components/house'
import { GxIcon } from '@/components/icons'
import PanelError from '@/views/dashboard/PanelError.vue'
import { lifeSeconds, sameSource, severityText, severityTone, spanText } from './alerts'

/**
 * 告警事件: the alerts of a window, newest first, filtered by severity, state and whether the e-mail
 * went out, paged by cursor (a page of 20 and 加载更多). A row opens the event with the history of the same
 * rule (events carry no scope). 告警设置 (emit `configure`) opens the rules and the e-mail settings; silencing and
 * resolving by hand stay in the console. Refreshed with the page
 * (`refreshToken`): the list starts over at the newest page.
 */
const props = defineProps<{ refreshToken: number }>()
const emit = defineEmits<{ (e: 'refused'): void; (e: 'configure'): void }>()
const { t, te } = useI18n()

const PAGE = 20
const RANGES = ['5m', '30m', '1h', '6h', '24h', '7d', '30d']
const range = ref('24h')
const severity = ref('')
const status = ref('')
const email = ref('')
const rangeOptions = computed(() => RANGES.map((r) => ({ value: r, label: t(`ops.range.${r}`) })))
const severityOptions = computed(() => [{ value: '', label: t('ops.allSeverities') }, ...['P0', 'P1', 'P2', 'P3'].map((s) => ({ value: s, label: s }))])
const statusOptions = computed(() => [{ value: '', label: t('ops.allStates') }, ...['firing', 'resolved', 'manual_resolved'].map((s) => ({ value: s, label: t(`ops.alertStatus.${s}`) }))])
const emailOptions = computed(() => [
  { value: '', label: t('ops.allEmail') },
  { value: 'true', label: t('ops.emailSent') },
  { value: 'false', label: t('ops.emailIgnored') }
])
const statusText = (s: string): string => (te(`ops.alertStatus.${s}`) ? t(`ops.alertStatus.${s}`) : s)
const filtered = computed(() => !!severity.value || !!status.value || !!email.value)

const events = ref<OpsAlertEvent[]>([])
const loaded = ref(false)
const hasMore = ref(false)
const loadingMore = ref(false)
const moreError = ref('')
const error = ref('')
const at = ref('')
const stale = computed(() => (error.value && loaded.value ? t('ops.stale', { time: at.value }) : ''))

const query = (extra: Record<string, unknown> = {}) => ({
  limit: PAGE,
  time_range: range.value,
  ...(severity.value ? { severity: severity.value } : {}),
  ...(status.value ? { status: status.value } : {}),
  ...(email.value ? { email_sent: email.value === 'true' } : {}),
  ...extra
})

let controller: AbortController | null = null
let seq = 0

/**
 * The newest page. A refresh and a changed filter alike start the list over at it: the cursor and the rows
 * loaded further back are dropped, so a row that fired or was resolved meanwhile can be neither doubled nor
 * lost by gluing an old page to a new one (the older pages are one 加载更多 away again).
 */
async function load(): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  const id = ++seq
  try {
    const fresh = await listOpsAlertEventsQuery(query(), mine.signal)
    if (mine.signal.aborted || id !== seq) return
    events.value = fresh
    hasMore.value = fresh.length === PAGE
    moreError.value = ''
    error.value = ''
    loaded.value = true
    at.value = new Date().toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' })
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e)) return
    if (errorKey(e) === 'OPS_DISABLED') emit('refused')
    error.value = errorMessage(e, t('house.list.loadFailed'))
  }
}

function first(): void {
  events.value = []
  loaded.value = false
  hasMore.value = false
  moreError.value = ''
  void load()
}

async function more(): Promise<void> {
  const last = events.value[events.value.length - 1]
  if (!last || loadingMore.value) return
  const id = seq
  loadingMore.value = true
  moreError.value = ''
  try {
    const next = await listOpsAlertEventsQuery(query({ before_fired_at: last.fired_at || last.created_at, before_id: last.id }))
    // A refresh or a filter came meanwhile: this page belongs to a list that is gone.
    if (id !== seq) return
    events.value = [...events.value, ...next]
    hasMore.value = next.length === PAGE
  } catch (e) {
    // The button stays, with what went wrong, to be tried again.
    if (id === seq) moreError.value = errorMessage(e)
  } finally {
    loadingMore.value = false
  }
}

onMounted(() => void load())
onBeforeUnmount(() => controller?.abort())
watch(() => props.refreshToken, () => void load())

/* ---- one event, and the history of its rule ---- */
const selected = ref<OpsAlertEvent | null>(null)
const detailLoading = ref(false)
const detailError = ref('')
/** The windows of the history are upstream's own: 7 days (to begin with) and 30. */
const HISTORY_RANGES = ['7d', '30d']
const historyRange = ref('7d')
const historyOptions = computed(() => HISTORY_RANGES.map((r) => ({ value: r, label: t(`ops.range.${r}`) })))
const history = ref<OpsAlertEvent[]>([])
const historyLoading = ref(false)

async function open(row: OpsAlertEvent): Promise<void> {
  selected.value = row
  detailError.value = ''
  detailLoading.value = true
  // The event on screen may have changed (another row opened, the drawer closed) by the time an answer comes:
  // an answer is only for the row it was asked for.
  const current = (): boolean => selected.value?.id === row.id
  try {
    const d = await getOpsAlertEvent(row.id)
    if (current()) selected.value = d
  } catch (e) {
    if (current()) detailError.value = errorMessage(e)
  } finally {
    if (current()) detailLoading.value = false
  }
  if (current()) void loadHistory()
}

async function loadHistory(): Promise<void> {
  const ev = selected.value
  if (!ev) return
  historyLoading.value = true
  try {
    // The server's events carry no scope (no `dimensions`) and the list reads no platform or group: the window's
    // newest events, of which those of the same rule are the history.
    const items = await listOpsAlertEventsQuery({ limit: 20, time_range: historyRange.value })
    if (selected.value?.id === ev.id) history.value = items.filter((h) => sameSource(h, ev))
  } catch {
    history.value = []
  } finally {
    historyLoading.value = false
  }
}

const lifeText = (e: OpsAlertEvent): string => {
  const s = lifeSeconds(e)
  return s === null ? '-' : `${statusText(e.status === 'manual_resolved' ? 'manual_resolved' : e.resolved_at ? 'resolved' : 'firing')} ${spanText(s)}`
}
const valueText = (e: OpsAlertEvent): string => (typeof e.metric_value === 'number' ? `${e.metric_value}${typeof e.threshold_value === 'number' ? ` / ${e.threshold_value}` : ''}` : '-')

const detailItems = computed<KeyValueItem[]>(() => {
  const e = selected.value
  if (!e) return []
  return [
    { key: 'severity', label: t('ops.alertSeverity') },
    { key: 'status', label: t('ops.alertState') },
    { key: 'rule', label: t('ops.alertRule'), value: `#${e.rule_id}` },
    { key: 'value', label: t('ops.alertValue'), value: valueText(e) },
    { key: 'fired', label: t('ops.alertFired'), value: formatDateTime(e.fired_at) },
    { key: 'resolved', label: t('ops.alertResolved'), value: e.resolved_at ? formatDateTime(e.resolved_at) : '-' },
    { key: 'life', label: t('ops.alertLife'), value: lifeText(e) },
    { key: 'email', label: t('ops.alertEmail'), value: e.email_sent === undefined ? '-' : e.email_sent ? t('ops.emailSent') : t('ops.emailIgnored') }
  ]
})
</script>
