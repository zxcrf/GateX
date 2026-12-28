<template>
  <div class="relative" ref="containerRef">
    <button
      ref="triggerRef"
      type="button"
      aria-haspopup="dialog"
      :aria-expanded="isOpen"
      :aria-label="ariaLabel"
      @click="toggle"
      :class="['date-time-trigger', isOpen && 'date-time-trigger-open']"
    >
      <span class="date-time-value">
        {{ displayValue }}
      </span>
      <!-- antd RangePicker: the calendar mark at the right end -->
      <span class="date-time-icon">
        <GxIcon name="calendar" />
      </span>
    </button>

    <!-- Into the open modal that holds the trigger, else body (useModalPortal). -->
    <Teleport :to="portalTarget">
      <Transition name="date-time-dropdown">
        <div v-if="isOpen" ref="panelRef" class="date-time-dropdown" role="dialog" :aria-label="ariaLabel" :style="panelStyle">
          <!-- antd RangePicker's typeable ends: borderless inputs across the top of the panel, the range separator between -->
          <div class="date-time-range-inputs">
            <input
              type="text"
              v-model="startInput"
              data-test="date-time-start-input"
              class="date-time-input"
              :aria-label="t('dash.start')"
              placeholder="YYYY-MM-DD HH:mm"
              @blur="commitInput('start')"
              @keydown.enter.prevent="commitInput('start')"
            />
            <GxIcon name="arrowRight" class="date-time-input-sep" aria-hidden="true" />
            <input
              type="text"
              v-model="endInput"
              data-test="date-time-end-input"
              class="date-time-input"
              :aria-label="t('dash.end')"
              placeholder="YYYY-MM-DD HH:mm"
              @blur="commitInput('end')"
              @keydown.enter.prevent="commitInput('end')"
            />
          </div>
          <div class="date-time-panels">
            <!-- Start column: a month calendar + the whole hours of that end -->
            <section class="date-time-side" data-side="start" :aria-label="t('dash.start')">
              <div class="date-time-side-title">{{ t('dash.start') }}</div>
              <div class="date-time-body">
                <div class="date-time-calendar">
                <div class="date-time-month">
                  <GxButton variant="text" size="sm" class="date-time-nav date-time-nav-prev" :aria-label="monthLabel(moveMonth(startMonth, -1))" @click="startMonth = moveMonth(startMonth, -1)">
                    <template #icon><GxIcon name="chevronLeft" /></template>
                  </GxButton>
                  <div class="date-time-month-title" data-test="date-time-month-start">{{ monthLabel(startMonth) }}</div>
                  <GxButton variant="text" size="sm" class="date-time-nav date-time-nav-next" :aria-label="monthLabel(moveMonth(startMonth, 1))" @click="startMonth = moveMonth(startMonth, 1)">
                    <template #icon><GxIcon name="chevronRight" /></template>
                  </GxButton>
                </div>
                <div class="date-time-weekdays">
                  <span v-for="w in WEEK_KEYS" :key="w" class="date-time-weekday">{{ t(`dates.week.${w}`) }}</span>
                </div>
                <div class="date-time-days">
                  <button
                    v-for="cell in startGrid"
                    :key="cell.key"
                    type="button"
                    :data-date="cell.date"
                    :aria-label="cell.date"
                    :aria-pressed="cell.isStart || cell.isEnd"
                    :class="['date-time-day', ...cell.cls]"
                    @click="pickDay('start', cell)"
                  >{{ cell.day }}</button>
                </div>
              </div>
              <div v-if="showHours" ref="startHoursRef" class="date-time-hours" :aria-label="t('dash.start')">
                <button
                  v-for="h in HOURS"
                  :key="h"
                  type="button"
                  :data-hour="pad2(h)"
                  :aria-pressed="startHour === h"
                  :aria-label="`${pad2(h)}:00`"
                  :class="['date-time-hour', startHour === h && 'is-selected']"
                  @click="pickHour('start', h)"
                >{{ pad2(h) }}</button>
                </div>
              </div>
            </section>

            <!-- End column -->
            <section class="date-time-side" data-side="end" :aria-label="t('dash.end')">
              <div class="date-time-side-title">{{ t('dash.end') }}</div>
              <div class="date-time-body">
                <div class="date-time-calendar">
                <div class="date-time-month">
                  <GxButton variant="text" size="sm" class="date-time-nav date-time-nav-prev" :aria-label="monthLabel(moveMonth(endMonth, -1))" @click="endMonth = moveMonth(endMonth, -1)">
                    <template #icon><GxIcon name="chevronLeft" /></template>
                  </GxButton>
                  <div class="date-time-month-title" data-test="date-time-month-end">{{ monthLabel(endMonth) }}</div>
                  <GxButton variant="text" size="sm" class="date-time-nav date-time-nav-next" :aria-label="monthLabel(moveMonth(endMonth, 1))" @click="endMonth = moveMonth(endMonth, 1)">
                    <template #icon><GxIcon name="chevronRight" /></template>
                  </GxButton>
                </div>
                <div class="date-time-weekdays">
                  <span v-for="w in WEEK_KEYS" :key="w" class="date-time-weekday">{{ t(`dates.week.${w}`) }}</span>
                </div>
                <div class="date-time-days">
                  <button
                    v-for="cell in endGrid"
                    :key="cell.key"
                    type="button"
                    :data-date="cell.date"
                    :aria-label="cell.date"
                    :aria-pressed="cell.isStart || cell.isEnd"
                    :class="['date-time-day', ...cell.cls]"
                    @click="pickDay('end', cell)"
                  >{{ cell.day }}</button>
                </div>
              </div>
              <div v-if="showHours" ref="endHoursRef" class="date-time-hours" :aria-label="t('dash.end')">
                <button
                  v-for="h in HOURS"
                  :key="h"
                  type="button"
                  :data-hour="pad2(h)"
                  :aria-pressed="endHour === h"
                  :aria-label="`${pad2(h)}:00`"
                  :class="['date-time-hour', endHour === h && 'is-selected']"
                  @click="pickHour('end', h)"
                >{{ pad2(h) }}</button>
                </div>
              </div>
            </section>
          </div>

          <div class="date-time-status">
            <p v-if="endsAtNow" class="date-time-hint">{{ t('dates.endsAtNow') }}</p>
            <p v-if="issue" class="date-time-error" role="alert">{{ issueText }}</p>
          </div>

          <div class="date-time-actions">
            <GxButton variant="default" size="sm" class="date-time-cancel" @click="cancel">{{ t('common.cancel') }}</GxButton>
            <GxButton variant="primary" size="sm" class="date-time-apply" :disabled="!!issue" @click="apply">{{ t('dates.apply') }}</GxButton>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import GxButton from './GxButton.vue'
import { GxIcon } from '@/components/icons'
import { useOverlayLayer } from './internal/overlayStack'
import { useModalPortal } from './internal/modalPortal'
import { getZone } from '@/utils/serverZone'
import { dayText, wallOf, wallToMs } from '@/utils/zoned'
import { fieldRange, localInput, parseLocal, rangeIssue, startOfDay, startOfHour } from '@/views/dashboard/dashboardRange'

/**
 * The dashboard window picker (antd RangePicker + showTime look, without antd/React): a trigger that shows the current
 * `start ~ end`, and a teleported dropdown with two columns (Start / End), each a month calendar plus a column of whole
 * hours. All dates are the dashboard's SERVER zone (dashboardRange.ts helpers only; never the browser's calendar).
 * An end at or after now is an open window running up to now (fieldRange); a future start, a reversed one or one longer
 * than maxRangeDays is invalid: the message is shown and Apply is off.
 */

type Side = 'start' | 'end'
interface Month {
  y: number
  mo: number
}
interface DayCell {
  key: string
  date: string
  day: string
  y: number
  mo: number
  d: number
  cls: string[]
  isStart: boolean
  isEnd: boolean
}

const props = withDefaults(
  defineProps<{
    startDate: string
    endDate: string
    granularity?: 'minute' | 'hour' | 'day'
    maxRangeDays?: number
    hourPrecision?: boolean
    ariaLabel?: string
  }>(),
  { granularity: 'hour', maxRangeDays: 93, hourPrecision: true }
)

const emit = defineEmits<{
  (e: 'update:startDate', value: string): void
  (e: 'update:endDate', value: string): void
  (e: 'change', range: { startDate: string; endDate: string; preset: string | null }): void
  (e: 'cancel'): void
}>()

const { t } = useI18n()
// Monday-first weeks (antd zh_CN), whole hours 00..23.
const WEEK_KEYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const
const HOURS = Array.from({ length: 24 }, (_, h) => h)
const pad2 = (n: number): string => String(n).padStart(2, '0')

const isOpen = ref(false)
const containerRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLElement | null>(null)
const panelRef = ref<HTMLElement | null>(null)
const triggerRect = ref<DOMRect | null>(null)
const portalTarget = useModalPortal(containerRef, isOpen)

const { zIndex } = useOverlayLayer(isOpen, {
  close: () => {
    isOpen.value = false
  },
  closeOnOutside: true,
  contains: (target) => !!(containerRef.value?.contains(target) || panelRef.value?.contains(target))
})

const updateRect = () => {
  if (triggerRef.value) triggerRect.value = triggerRef.value.getBoundingClientRect()
}

const panelStyle = computed(() => {
  const r = triggerRect.value
  if (!r) return { zIndex: zIndex.value }
  return {
    position: 'fixed' as const,
    top: `${r.bottom + 4}px`,
    // the panel is at most 640 wide: never push its right edge past the viewport
    left: `${Math.max(8, Math.min(r.left, window.innerWidth - 648))}px`,
    zIndex: zIndex.value
  }
})

const now = () => new Date()

const start = ref<Date | null>(parseLocal(props.startDate))
const end = ref<Date | null>(parseLocal(props.endDate))
const startMonth = ref<Month>(monthOf(start.value ?? now()))
const endMonth = ref<Month>(monthOf(end.value ?? start.value ?? now()))
/** The sides the hand touched in this open session: only those are snapped on Apply; the untouched end keeps its own minute (a rolling window, or a closed one). */
const touched = ref<{ start: boolean; end: boolean }>({ start: false, end: false })

function monthOf(d: Date): Month {
  const w = wallOf(d.getTime(), getZone())
  return { y: w.y, mo: w.mo }
}
function moveMonth(m: Month, delta: number): Month {
  // wallToMs normalises an overflowing month (12 + 1 → next January)
  const w = wallOf(wallToMs(m.y, m.mo + delta, 1, 0, 0, getZone()), getZone())
  return { y: w.y, mo: w.mo }
}
const monthLabel = (m: Month): string => `${m.y}年${m.mo}月`

const ariaLabel = computed(() => props.ariaLabel ?? t('dash.window'))

const displayValue = computed(() => {
  if (!start.value || !end.value) return t('dates.selectDateRange')
  return `${localInput(start.value).replace('T', ' ')} ~ ${localInput(end.value).replace('T', ' ')}`
})

const showHours = computed(() => props.granularity !== 'day')
const startHour = computed(() => (start.value ? wallOf(start.value.getTime(), getZone()).h : -1))
const endHour = computed(() => (end.value ? wallOf(end.value.getTime(), getZone()).h : -1))

/** The 42 cells of a month view (Mon-first, adjacent months at the edges), each already knowing its range classes. */
function gridOf(m: Month, value: Date | null, other: Date | null): DayCell[] {
  const lead = (new Date(Date.UTC(m.y, m.mo - 1, 1)).getUTCDay() + 6) % 7
  const daysInMonth = new Date(Date.UTC(m.y, m.mo, 0)).getUTCDate()
  const daysPrev = new Date(Date.UTC(m.y, m.mo - 1, 0)).getUTCDate()
  const today = dayText(now().getTime(), getZone())
  const startDay = value ? startOfDay(value.getTime()) : null
  const endDay = other ? startOfDay(other.getTime()) : null
  const cells: DayCell[] = []
  for (let i = 0; i < 42; i++) {
    const d = i - lead + 1
    const inMonth = d >= 1 && d <= daysInMonth
    const y = inMonth ? m.y : d < 1 ? (m.mo === 1 ? m.y - 1 : m.y) : m.mo === 12 ? m.y + 1 : m.y
    const mo = inMonth ? m.mo : d < 1 ? (m.mo === 1 ? 12 : m.mo - 1) : m.mo === 12 ? 1 : m.mo + 1
    const day = inMonth ? d : d < 1 ? daysPrev + d : d - daysInMonth
    const ms = wallToMs(y, mo, day, 0, 0, getZone())
    const date = dayText(ms, getZone())
    const isStart = startDay !== null && startDay === ms
    const isEnd = endDay !== null && endDay === ms
    const cls: string[] = []
    if (!inMonth) cls.push('is-out')
    if (date === today) cls.push('is-today')
    if (isStart) cls.push('is-range-start')
    if (isEnd) cls.push('is-range-end')
    if (!isStart && !isEnd && startDay !== null && endDay !== null && ms > startDay && ms < endDay) cls.push('is-in-range')
    cells.push({ key: date, date, day: String(day), y, mo, d: day, cls, isStart, isEnd })
  }
  return cells
}
const startGrid = computed(() => gridOf(startMonth.value, start.value, end.value))
const endGrid = computed(() => gridOf(endMonth.value, end.value, start.value))

/** The ends typed into the panel's inputs (`YYYY-MM-DD HH:mm`), committed on Enter / blur. */
const startInput = ref('')
const endInput = ref('')

/** The end as the input shows it: `YYYY-MM-DD HH:mm` (the localInput format with a space). */
const inputTextOf = (d: Date | null): string => (d ? localInput(d).replace('T', ' ') : '')

/**
 * Accepts `YYYY-MM-DD[ T]HH:mm` with an optional `:ss` (floored away — the windows are minute precision) and only the
 * calendar-valid values (parseLocal checks the normalisation); anything else is not a value. Never the browser's zone.
 */
function parseInput(text: string): Date | null {
  const m = /^(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2})(?::\d{2})?$/.exec(text.trim())
  return m ? parseLocal(m[1]) : null
}

function syncSideInput(side: Side) {
  if (side === 'start') startInput.value = inputTextOf(start.value)
  else endInput.value = inputTextOf(end.value)
}
const syncInputs = () => {
  syncSideInput('start')
  syncSideInput('end')
}

/** Enter / blur of an input: commit the typed value (the side's value, month and touched; the hour column scrolls to it), else revert the field to the current value. */
function commitInput(side: Side) {
  const text = side === 'start' ? startInput.value : endInput.value
  const d = parseInput(text)
  if (d) {
    if (side === 'start') {
      start.value = d
      startMonth.value = monthOf(d)
    } else {
      end.value = d
      endMonth.value = monthOf(d)
    }
    touched.value[side] = true
  }
  syncSideInput(side)
  nextTick(() => scrollSelected(side))
}

/** The hour columns of the two sides, to bring the selected pill into view. */
const startHoursRef = ref<HTMLElement | null>(null)
const endHoursRef = ref<HTMLElement | null>(null)

/** Bring the selected hour pill to the middle of its scrollable column, clamped so it never flushes against a padding edge. */
function scrollSelected(side: Side) {
  const list = side === 'start' ? startHoursRef.value : endHoursRef.value
  const sel = list?.querySelector<HTMLElement>('.date-time-hour.is-selected')
  if (!list || !sel) return
  const top = sel.offsetTop - list.clientHeight / 2 + sel.offsetHeight / 2
  list.scrollTop = Math.max(0, Math.min(top, list.scrollHeight - list.clientHeight))
}

/** A picked day keeps the side's hour (whole, or its minute when hourPrecision is off); picking a cell of another month moves the panel there. */
function pickDay(side: Side, cell: DayCell) {
  const cur = side === 'start' ? start.value : end.value
  const w = wallOf((cur ?? now()).getTime(), getZone())
  const hour = props.granularity === 'day' ? 0 : w.h
  const minute = props.hourPrecision ? 0 : w.mi
  const d = new Date(wallToMs(cell.y, cell.mo, cell.d, hour, minute, getZone()))
  if (side === 'start') {
    start.value = d
    startMonth.value = { y: cell.y, mo: cell.mo }
  } else {
    end.value = d
    endMonth.value = { y: cell.y, mo: cell.mo }
  }
  touched.value[side] = true
  syncSideInput(side)
}

function pickHour(side: Side, h: number) {
  const cur = side === 'start' ? start.value : end.value
  const w = wallOf((cur ?? now()).getTime(), getZone())
  const minute = props.hourPrecision ? 0 : w.mi
  const d = new Date(wallToMs(w.y, w.mo, w.d, h, minute, getZone()))
  if (side === 'start') start.value = d
  else end.value = d
  touched.value[side] = true
  syncSideInput(side)
  nextTick(() => scrollSelected(side))
}

/** What is wrong with the picked window: fieldRange makes an end at or after now an open window up to now (never empty). */
const issue = computed<'' | 'future' | 'order' | 'long'>(() => {
  if (!start.value || !end.value) return 'order'
  return rangeIssue(fieldRange(start.value, end.value, now()), now())
})
const issueText = computed(() =>
  issue.value === 'long' ? t('dash.rangeTooLong', { days: props.maxRangeDays }) : issue.value === 'future' ? t('dash.rangeFuture') : t('dash.rangeOrder')
)
/** The end names the current hour or a later one: the window runs up to now. */
const endsAtNow = computed(() => !!end.value && end.value.getTime() >= Math.floor(now().getTime() / 60_000) * 60_000)

const toggle = () => {
  isOpen.value = !isOpen.value
}

const snap = (d: Date): Date => new Date(props.granularity === 'day' ? startOfDay(d.getTime()) : props.hourPrecision ? startOfHour(d.getTime()) : d.getTime())

function apply() {
  if (!start.value || !end.value || issue.value) return
  // Only the ends the hand touched are snapped (an untouched rolling window keeps its minutes and closes quietly).
  const ss = localInput(touched.value.start ? snap(start.value) : start.value)
  const ee = localInput(touched.value.end ? snap(end.value) : end.value)
  if (ss === props.startDate && ee === props.endDate) {
    isOpen.value = false
    return
  }
  emit('update:startDate', ss)
  emit('update:endDate', ee)
  emit('change', { startDate: ss, endDate: ee, preset: null })
  isOpen.value = false
}

function cancel() {
  emit('cancel')
  isOpen.value = false
}

// Restore the applied window after dismissal, including parent updates from Apply.
watch(
  isOpen,
  (open) => {
    if (open) {
      updateRect()
      touched.value = { start: false, end: false }
      syncInputs()
      window.addEventListener('scroll', updateRect, { capture: true, passive: true })
      window.addEventListener('resize', updateRect)
      // antd scrolls the active time into view when the panel opens
      nextTick(() => {
        scrollSelected('start')
        scrollSelected('end')
      })
      return
    }
    window.removeEventListener('scroll', updateRect, { capture: true })
    window.removeEventListener('resize', updateRect)
    start.value = parseLocal(props.startDate)
    end.value = parseLocal(props.endDate)
    startMonth.value = monthOf(start.value ?? now())
    endMonth.value = monthOf(end.value ?? start.value ?? now())
    syncInputs()
  },
  { flush: 'post' }
)

// Sync local state with props.
watch(
  () => props.startDate,
  (v) => {
    start.value = parseLocal(v)
    startMonth.value = monthOf(start.value ?? now())
    syncSideInput('start')
  }
)
watch(
  () => props.endDate,
  (v) => {
    end.value = parseLocal(v)
    endMonth.value = monthOf(end.value ?? start.value ?? now())
    syncSideInput('end')
  }
)

onBeforeUnmount(() => {
  window.removeEventListener('scroll', updateRect, { capture: true })
  window.removeEventListener('resize', updateRect)
})
</script>

<style scoped>
/* antd RangePicker + antdComponentTokens.DatePicker (the trigger and the calendar mark at the right) */
.date-time-trigger {
  @apply flex w-full cursor-pointer items-center gap-2 px-[11px];
  height: var(--picker-height);
  border: 1px solid var(--picker-border);
  border-radius: var(--picker-radius);
  background: var(--color-bg-container);
  color: var(--color-text);
  font-size: var(--font-size);
  line-height: 20px;
  outline: none;
}
.date-time-trigger:hover {
  border-color: var(--picker-hover-border);
}
.date-time-trigger:focus-visible,
.date-time-trigger-open,
.date-time-trigger-open:hover {
  border-color: var(--picker-active-border);
}
.date-time-value {
  @apply min-w-0 flex-1 truncate text-left;
}
.date-time-icon {
  @apply flex shrink-0 items-center;
  color: var(--color-text-quaternary);
}

/* antd RangePicker's typeable ends: a borderless input row across the top of the panel, the range separator between,
   a hairline under the row, and the antd active-bar (primary underline) on the focused input */
.date-time-range-inputs {
  @apply flex items-center gap-2 px-3 py-2;
  border-bottom: 1px solid var(--color-split);
}
.date-time-input {
  @apply min-w-0 flex-1;
  height: var(--control-height-sm);
  border: 0;
  border-bottom: 1px solid transparent;
  background: transparent;
  color: var(--color-text);
  font-size: var(--font-size);
  line-height: var(--line-height);
  font-variant-numeric: tabular-nums;
  outline: none;
}
.date-time-input::placeholder {
  color: var(--color-text-placeholder);
}
.date-time-input:focus {
  border-bottom-color: var(--color-primary);
}
.date-time-input-sep {
  color: var(--color-text-quaternary);
}

/* The dropdown: the antd panel container (elevated, --dropdown-radius, secondary shadow). Each side is now the antd
   datetime panel — calendar | hours side by side (calendar 7×30 = 210px + 1px hairline + hours 73px with its padding),
   so the two sides are ~615px of content: comfortably inside the 640px cap, no clipping and no forced scroll. */
.date-time-dropdown {
  width: max-content;
  min-width: 320px;
  max-width: 640px;
  overflow: hidden;
  border-radius: var(--dropdown-radius);
  background: var(--color-bg-elevated);
  color: var(--color-text);
  box-shadow: var(--box-shadow-secondary);
}
.date-time-panels {
  @apply flex items-stretch;
  overflow-x: auto;
}
.date-time-side {
  @apply flex flex-col;
  padding: 4px 12px 0;
}
.date-time-side + .date-time-side {
  border-left: 1px solid var(--color-split);
}
.date-time-side-title {
  @apply mb-1;
  font-size: var(--font-size-sm);
  line-height: 16px;
  color: var(--color-text-secondary);
}

/* antd .picker-datetime-panel: the calendar and the hour column side by side within a side, a hairline between */
.date-time-body {
  @apply flex items-stretch;
}

/* antd panel header: prev / next at the edges, the month title centred */
.date-time-calendar {
  @apply flex flex-col;
}
.date-time-month {
  @apply flex items-center justify-between;
  height: 32px;
}
.date-time-nav {
  color: var(--color-text-quaternary);
}
.date-time-month-title {
  @apply text-center;
  font-size: var(--font-size);
  font-weight: var(--font-weight-strong);
  color: var(--color-text);
}
.date-time-weekdays {
  @apply grid grid-cols-7;
}
.date-time-weekday {
  @apply flex items-center justify-center;
  height: 24px;
  font-size: var(--font-size-sm);
  line-height: 16px;
  color: var(--color-text-secondary);
}
.date-time-days {
  @apply grid grid-cols-7;
}
.date-time-day {
  @apply flex items-center justify-center;
  width: 30px;
  height: 30px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size);
  color: var(--color-text);
  cursor: pointer;
}
.date-time-day:hover {
  background: var(--control-item-bg-hover);
}
.date-time-day.is-out {
  color: var(--color-text-quaternary);
}
.date-time-day.is-today {
  box-shadow: inset 0 0 0 1px var(--color-primary);
}
/* antd range: both ends on the primary fill, the days between on the light primary wash */
.date-time-day.is-range-start,
.date-time-day.is-range-end {
  background: var(--color-primary);
  color: var(--color-text-light-solid);
}
.date-time-day.is-range-start:hover,
.date-time-day.is-range-end:hover {
  background: var(--color-primary-hover);
}
.date-time-day.is-in-range {
  background: var(--color-primary-bg);
}
.date-time-day.is-in-range:hover {
  background: var(--color-primary-bg-hover);
}

/* The hour column (antd showTime's hour panel): a scrollable list of whole hours beside the calendar, as tall as it
   (month header 32 + weekdays 24 + 6×30 day rows), with the antd hairline on the calendar side. position: relative
   makes it the offset parent of the hour buttons (offsetTop is within the list, so the scroll math in
   scrollSelected is exact). The 8px horizontal padding keeps a selected pill off the divider and the panel edge. */
.date-time-hours {
  @apply flex flex-col gap-1;
  position: relative;
  height: 236px;
  overflow-y: auto;
  border-left: 1px solid var(--color-split);
  padding: 8px 8px 12px;
}
.date-time-hour {
  @apply flex items-center justify-center;
  width: 56px;
  height: 28px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size);
  font-variant-numeric: tabular-nums;
  color: var(--color-text);
  cursor: pointer;
}
.date-time-hour:hover {
  background: var(--control-item-bg-hover);
}
.date-time-hour.is-selected {
  background: var(--color-primary);
  color: var(--color-text-light-solid);
}
.date-time-hour.is-selected:hover {
  background: var(--color-primary-hover);
}

/* The status line (an open window's hint; the reason a window is not one) and the actions */
.date-time-status {
  @apply flex flex-col gap-1 px-3 pb-2;
}
.date-time-hint {
  font-size: var(--font-size-sm);
  line-height: 16px;
  color: var(--color-text-secondary);
}
.date-time-error {
  font-size: var(--font-size);
  line-height: var(--line-height);
  color: var(--color-error);
}
.date-time-actions {
  @apply flex justify-end gap-2 px-3 py-2;
  border-top: 1px solid var(--color-split);
}

/* antd DatePicker dropdown motion (ant-slide-up): scaleY reveal from the panel's top edge + fade, 200ms. */
.date-time-dropdown-enter-active {
  animation: date-time-slide-up-in 0.2s cubic-bezier(0.23, 1, 0.32, 1) both;
}
.date-time-dropdown-leave-active {
  animation: date-time-slide-up-out 0.2s cubic-bezier(0.755, 0.05, 0.855, 0.06) both;
  pointer-events: none;
}
@keyframes date-time-slide-up-in {
  0% {
    transform: scaleY(0.8);
    transform-origin: 0% 0%;
    opacity: 0;
  }
  100% {
    transform: scaleY(1);
    transform-origin: 0% 0%;
    opacity: 1;
  }
}
@keyframes date-time-slide-up-out {
  0% {
    transform: scaleY(1);
    transform-origin: 0% 0%;
    opacity: 1;
  }
  100% {
    transform: scaleY(0.8);
    transform-origin: 0% 0%;
    opacity: 0;
  }
}
@media (prefers-reduced-motion: reduce) {
  .date-time-dropdown-enter-active,
  .date-time-dropdown-leave-active {
    animation: none;
  }
}
</style>
