<template>
  <!-- AIStack dashboard filter row (no card, no caption): the quick ranges, the arrows and the two ends of the window (to the hour), the granularity; 刷新 at the right. -->
  <div class="dash-filters flex flex-wrap items-center gap-2" data-test="dash-filters">
    <Segmented :model-value="active" :options="presetOptions" :label="t('dash.window')" size="md" data-test="dash-presets" @update:model-value="pickPreset" />
    <GxButton :disabled="!earlier" :aria-label="t('dash.previousPeriod')" :title="t('dash.previousPeriod')" data-test="dash-prev" @click="shift(-1)">
      <template #icon><GxIcon name="chevronLeft" /></template>
    </GxButton>
    <div class="gx-field h-ctl w-auto gap-2 px-[11px]" data-test="dash-window">
      <input v-model="from" type="datetime-local" step="3600" :max="latest" :aria-label="t('dash.start')" class="dash-range-input" data-test="dash-start" @change="edit('start')" @blur="flush" @keydown.enter="flush" />
      <GxIcon name="arrowRight" class="shrink-0 text-ink-300" aria-hidden="true" />
      <input v-model="to" type="datetime-local" step="3600" :max="latestEnd" :aria-label="t('dash.end')" class="dash-range-input" data-test="dash-end" @change="edit('end')" @blur="flush" @keydown.enter="flush" />
    </div>
    <span :title="later ? t('dash.nextPeriod') : t('dash.latestPeriod')">
      <GxButton :disabled="!later" :aria-label="later ? t('dash.nextPeriod') : t('dash.latestPeriod')" data-test="dash-next" @click="shift(1)">
        <template #icon><GxIcon name="chevronRight" /></template>
      </GxButton>
    </span>
    <span v-if="zone" class="text-caption text-ink-500" :title="t('dash.zoneHint')" data-test="dash-zone">{{ zone }}</span>
    <!-- The three granularities, always in their places: one the window does not allow is off, and why is the title of the switch (not a line beside it). -->
    <span class="inline-flex" :title="limits" data-test="dash-granularity-box">
      <Segmented :model-value="granularity" :options="granularityOptions" :label="limits ? `${t('team.dashboard.granularity')}（${limits}）` : t('team.dashboard.granularity')" size="md" data-test="dash-granularity" @update:model-value="pickGranularity" />
    </span>
    <slot />
    <!-- 刷新 as an icon (its name in the tooltip), so the whole row fits on a 1280px screen. -->
    <GxButton :loading="busy" class="ml-auto" :aria-label="t('ops.refresh')" :title="t('ops.refresh')" data-test="dash-refresh" @click="emit('refresh')">
      <template #icon><GxIcon name="refresh" /></template>
    </GxButton>
    <p v-if="issue" class="w-full text-body text-danger-500" data-test="dash-range-error">{{ issueText }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton } from '@/components/base'
import { Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { zoneNote } from '@/utils/serverZone'
import {
  defaultGranularity,
  fieldRange,
  granularityFor,
  HOURLY_MAX_DAYS,
  hourlyAllowed,
  localInput,
  MAX_RANGE_DAYS,
  MINUTE_MAX_HOURS,
  minuteAllowed,
  parseLocal,
  presetRange,
  rangeIssue,
  shiftRange,
  startOfHour,
  type DashRange,
  type Granularity,
  type PresetKey
} from '../dashboardRange'

/**
 * The filters every dashboard page shares, laid out as AIStack's: the quick ranges (近 1 小时 近 6 小时 今日 昨日 近 7 天
 * 近 30 天), the arrows that move the window one period back or on (the later arrow is off at the latest period), the
 * start and end of the window to the HOUR (the picker offers whole hours; an end at or after now runs up to now), the
 * granularity (minutes for a window of at most 24 hours, hours for at most 7 days) and the refresh. All in the SERVER's
 * zone; when it is not the browser's its offset is named beside the window. A window with minutes (an address, a
 * rolling one) shows them here and keeps them until another is picked. A quick range opens with its default granularity
 * (the last hour or six by the minute, 今日 and 昨日 by the hour, a week or a month by the day); a window picked by hand
 * too, when it is of another kind than the one before (minutes up to 6 hours, hours up to 2 days, days beyond).
 * Page-specific filters go in the slot.
 */
const props = defineProps<{ range: DashRange; granularity: Granularity; busy: boolean }>()
const emit = defineEmits<{ (e: 'update:range', r: DashRange): void; (e: 'update:granularity', g: Granularity): void; (e: 'refresh'): void }>()
const { t } = useI18n()

const SEGMENTED: PresetKey[] = ['last1h', 'last6h', 'today', 'yesterday', 'last7d', 'last30d']
const HOUR = 3_600_000
const zone = zoneNote()
const from = ref(localInput(props.range.start))
const to = ref(localInput(props.range.end))
const issue = ref<'' | 'future' | 'order' | 'long'>('')
const issueText = computed(() => (issue.value === 'long' ? t('dash.rangeTooLong', { days: MAX_RANGE_DAYS }) : issue.value === 'future' ? t('dash.rangeFuture') : t('dash.rangeOrder')))

/**
 * Typed in, a date-time field changes a part at a time (the day, the month, the hour), each a whole value with its own
 * `change`: the window is applied DEBOUNCE_MS after the last one, so typing it reads once, not at every part; at once
 * when the field is left or Enter is pressed.
 */
const DEBOUNCE_MS = 400
const edited = new Set<'start' | 'end'>()
let pending: ReturnType<typeof setTimeout> | undefined
function edit(which: 'start' | 'end'): void {
  edited.add(which)
  clearTimeout(pending)
  pending = setTimeout(flush, DEBOUNCE_MS)
}
function flush(): void {
  clearTimeout(pending)
  if (!edited.size) return
  const which = new Set(edited)
  edited.clear()
  apply(which)
}
onBeforeUnmount(() => clearTimeout(pending))

watch(
  () => props.range,
  (r) => {
    // a window from elsewhere (a quick range, an arrow, the address) replaces what was being typed
    clearTimeout(pending)
    edited.clear()
    from.value = localInput(r.start)
    to.value = localInput(r.end)
    issue.value = ''
  }
)

/** The clock of the page, to the minute: the latest the fields offer and whether the arrow on has anywhere to go move with it. */
const clock = ref(Date.now())
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => (timer = setInterval(() => (clock.value = Date.now()), 15_000)))
onBeforeUnmount(() => clearInterval(timer))
/** A start is at most now; an end may name the hour after now (the window then runs up to now). */
const latest = computed(() => localInput(new Date(clock.value)))
const latestEnd = computed(() => localInput(new Date(startOfHour(clock.value + HOUR))))
/** The quick range the window IS (it came from one): after an arrow or a picked hour it is a custom window, nothing is pressed (as AIStack). */
const active = computed(() => (props.range.preset && SEGMENTED.includes(props.range.preset) ? props.range.preset : ''))
// Only for whether the arrows are enabled; a click works out its window from the clock at that moment.
const earlier = computed(() => shiftRange(props.range, -1, new Date(clock.value)))
const later = computed(() => shiftRange(props.range, 1, new Date(clock.value)))
const byMinute = computed(() => minuteAllowed(props.range))
const hourly = computed(() => hourlyAllowed(props.range))
const presetOptions = computed(() => SEGMENTED.map((p) => ({ value: p, label: t(`dash.presets.${p}`) })))
const granularityOptions = computed<Array<{ value: Granularity; label: string; disabled?: boolean }>>(() => [
  { value: 'minute', label: t('team.dashboard.byMinute'), disabled: !byMinute.value },
  { value: 'hour', label: t('team.dashboard.byHour'), disabled: !hourly.value },
  { value: 'day', label: t('team.dashboard.byDay') }
])
/** What the window does not allow, for the title of the field. */
const limits = computed(() => {
  const why = [byMinute.value ? '' : t('team.dashboard.minuteLimit', { max: MINUTE_MAX_HOURS }), hourly.value ? '' : t('team.dashboard.hourlyLimit', { max: HOURLY_MAX_DAYS })].filter(Boolean)
  return why.length ? why.join('；') : undefined
})

/** A quick range opens with its default granularity: an hour or six by the minute, a day by the hour, a week or a month by the day. */
function pickPreset(key: string): void {
  if (!SEGMENTED.includes(key as PresetKey)) return
  const r = presetRange(key as PresetKey)
  emit('update:granularity', defaultGranularity(r))
  emit('update:range', r)
}

function pickGranularity(g: Granularity): void {
  if (g !== props.granularity) emit('update:granularity', g)
}

function shift(dir: -1 | 1): void {
  clock.value = Date.now()
  const r = shiftRange(props.range, dir, new Date(clock.value))
  if (r) emit('update:range', r)
}

/**
 * The ends picked (`flush`): the window, or the reason it is not one. An end picked is put on its hour (the picker
 * offers whole hours; a minute typed in is dropped); an end not picked keeps its own, and an end that ran up to now
 * still does. Where that is the window already (a minute typed into its own hour), the fields show it again: nothing
 * is left in them that is not the window.
 */
function apply(which: Set<'start' | 'end'>): void {
  clock.value = Date.now()
  const s = parseLocal(from.value)
  const e = parseLocal(to.value)
  if (!s || !e) {
    issue.value = ''
    return
  }
  const onHour = (d: Date): Date => new Date(startOfHour(d.getTime()))
  const start = which.has('start') ? onHour(s) : s
  const end = which.has('end') ? onHour(e) : props.range.open ? new Date(clock.value) : e
  const r = fieldRange(start, end, new Date(clock.value))
  issue.value = rangeIssue(r, new Date(clock.value))
  if (issue.value) return
  if (localInput(r.start) === localInput(props.range.start) && localInput(r.end) === localInput(props.range.end)) {
    from.value = localInput(props.range.start)
    to.value = localInput(props.range.end)
    return
  }
  const g = granularityFor(r, props.range, props.granularity)
  if (g !== props.granularity) emit('update:granularity', g)
  emit('update:range', r)
}
</script>

<style scoped>
/* The switches a little tighter than antd's 11px, at the controls' height: the row fits on one line from 1280px. */
.dash-filters :deep(.gx-segmented:not(.gx-segmented-sm) .gx-segmented-item) {
  padding: 0 8px;
}
.dash-range-input {
  min-width: 0;
  border: 0;
  padding: 0;
  background: transparent;
  color: var(--text);
  font-size: var(--font-size);
  line-height: 20px;
  font-variant-numeric: tabular-nums;
  outline: none;
}
.dash-range-input::-webkit-calendar-picker-indicator {
  cursor: pointer;
  opacity: 0.35;
}
.dash-range-input::-webkit-calendar-picker-indicator:hover {
  opacity: 0.7;
}
</style>
