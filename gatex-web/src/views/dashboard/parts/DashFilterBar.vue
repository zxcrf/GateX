<template>
  <!-- AIStack dashboard filter row (no card, no caption): the quick ranges, the arrows and the two ends of the window (to the hour), the granularity; 刷新 at the right. -->
  <div class="flex flex-wrap items-center gap-2" data-test="dash-filters">
    <Segmented :model-value="active" :options="presetOptions" :label="t('dash.window')" size="md" data-test="dash-presets" @update:model-value="pickPreset" />
    <GxButton :disabled="!earlier" :aria-label="t('dash.previousPeriod')" :title="t('dash.previousPeriod')" data-test="dash-prev" @click="shift(-1)">
      <template #icon><GxIcon name="chevronLeft" /></template>
    </GxButton>
    <div class="w-[320px] max-w-full" data-test="dash-window">
      <GxDateTimeRangePicker
        :start-date="from"
        :end-date="to"
        :granularity="granularity"
        :max-range-days="MAX_RANGE_DAYS"
        data-test="dash-picker"
        @change="onPicked"
      />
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
    <GxButton :loading="busy" class="ml-auto" data-test="dash-refresh" @click="emit('refresh')">
      <template #icon><GxIcon name="refresh" /></template>
      {{ t('ops.refresh') }}
    </GxButton>
    <p v-if="issue" class="w-full text-body text-danger-500" data-test="dash-range-error">{{ issueText }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, GxDateTimeRangePicker } from '@/components/base'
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
const zone = zoneNote()
const from = ref(localInput(props.range.start))
const to = ref(localInput(props.range.end))
const issue = ref<'' | 'future' | 'order' | 'long'>('')
const issueText = computed(() => (issue.value === 'long' ? t('dash.rangeTooLong', { days: MAX_RANGE_DAYS }) : issue.value === 'future' ? t('dash.rangeFuture') : t('dash.rangeOrder')))

/**
 * A window picked in the date-time panel. The picker already snapped the touched ends to the hour, validated the
 * window and offered an open end up to now; here it becomes the DashRange, with the granularity a window of this
 * kind opens with.
 */
function onPicked(r: { startDate: string; endDate: string }): void {
  const now = new Date()
  const s = parseLocal(r.startDate)
  const e = parseLocal(r.endDate)
  if (!s || !e) return
  const win = fieldRange(s, e, now)
  issue.value = rangeIssue(win, now)
  if (issue.value) return
  if (win.start.getTime() === props.range.start.getTime() && win.end.getTime() === props.range.end.getTime()) {
    from.value = localInput(props.range.start)
    to.value = localInput(props.range.end)
    return
  }
  const g = granularityFor(win, props.range, props.granularity)
  if (g !== props.granularity) emit('update:granularity', g)
  emit('update:range', win)
}

watch(
  () => props.range,
  (r) => {
    // a window from elsewhere (a quick range, an arrow, the address) replaces what was being picked
    from.value = localInput(r.start)
    to.value = localInput(r.end)
    issue.value = ''
  }
)
/** The quick range the window IS (it came from one): after an arrow or a picked hour it is a custom window, nothing is pressed (as AIStack). */
const active = computed(() => (props.range.preset && SEGMENTED.includes(props.range.preset) ? props.range.preset : ''))
// Only for whether the arrows are enabled; a click works out its window from the clock at that moment.
const earlier = computed(() => shiftRange(props.range, -1, new Date()))
const later = computed(() => shiftRange(props.range, 1, new Date()))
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
  const r = shiftRange(props.range, dir, new Date())
  if (r) emit('update:range', r)
}
</script>
