<template>
  <div class="relative" ref="containerRef">
    <button
      ref="triggerRef"
      type="button"
      aria-haspopup="dialog"
      :aria-expanded="isOpen"
      @click="toggle"
      :class="['date-picker-trigger', isOpen && 'date-picker-trigger-open']"
    >
      <span class="date-picker-value">
        {{ displayValue }}
      </span>
      <!-- antd RangePicker: the calendar mark at the right end -->
      <span class="date-picker-icon">
        <GxIcon name="calendar" />
      </span>
    </button>

    <!-- Into the open modal that holds the trigger, else body (useModalPortal). -->
    <Teleport :to="portalTarget">
    <Transition name="date-picker-dropdown">
      <div v-if="isOpen" ref="panelRef" class="date-picker-dropdown" role="dialog" :style="panelStyle">
        <!-- antd RangePicker: 左侧快捷预设,右侧日历 -->
        <div class="date-picker-panel-body">
          <div class="date-picker-presets">
            <button
              v-for="preset in presets"
              type="button"
              :key="preset.value"
              @click="selectPreset(preset)"
              :class="['date-picker-preset', isPresetActive(preset) && 'date-picker-preset-active']"
            >
              {{ t(preset.labelKey) }}
            </button>
          </div>

          <div class="date-picker-divider"></div>

          <!-- 自定义日期: antd 风格日历,点开始再点结束;跨月日可点(灰字),今天描边 -->
          <div class="dp-calendar" data-test="date-picker-calendar">
          <div class="dp-cal-head">
            <button type="button" class="dp-cal-nav" :aria-label="t('dates.prevYear')" data-test="dp-prev-year" @click="prevYear"><GxIcon name="chevronLeftDouble" size="14px" /></button>
            <button type="button" class="dp-cal-nav" :aria-label="t('dates.prevMonth')" data-test="dp-prev-month" @click="prevMonth"><GxIcon name="chevronLeft" size="14px" /></button>
            <span class="dp-cal-label">{{ viewLabel }}</span>
            <button type="button" class="dp-cal-nav" :aria-label="t('dates.nextMonth')" data-test="dp-next-month" @click="nextMonth"><GxIcon name="chevronRight" size="14px" /></button>
            <button type="button" class="dp-cal-nav" :aria-label="t('dates.nextYear')" data-test="dp-next-year" @click="nextYear"><GxIcon name="chevronRightDouble" size="14px" /></button>
          </div>
          <div class="dp-cal-week">
            <span v-for="w in WEEKDAYS" :key="w">{{ t(`dates.week.${w}`) }}</span>
          </div>
          <div class="dp-cal-grid" @mouseleave="hoverDay = null">
            <button
              v-for="c in cells"
              :key="c.key"
              type="button"
              :class="['dp-day', dayClass(c)]"
              :data-date="c.date"
              @click="pick(c)"
              @mouseenter="hoverDay = c.date"
            >
              {{ c.day }}
            </button>
          </div>
        </div>
        </div>

        <!-- Apply button -->
        <p v-if="tooLong" class="px-3 pt-2 text-caption text-danger-500" data-test="date-picker-max-range">{{ t('dates.maxRange', { days: props.maxRangeDays }) }}</p>
        <div class="date-picker-actions">
          <button type="button" :disabled="tooLong" @click="apply" class="gx-btn gx-btn-sm gx-btn-primary">
            {{ t('dates.apply') }}
          </button>
        </div>
      </div>
    </Transition>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxIcon } from '@/components/icons'
import { useOverlayLayer } from './internal/overlayStack'
import { useModalPortal } from './internal/modalPortal'

export interface DatePreset {
  labelKey: string
  value: string
  getRange: () => { start: string; end: string }
}

interface Props {
  startDate: string
  endDate: string
  /** The quick presets in the panel; omitted uses the default 今天 / 近7天 / 近30天 / 本月. */
  presets?: DatePreset[]
  /** The longest window a custom range may cover (days, both ends included); a longer one blocks Apply. */
  maxRangeDays?: number
}

interface Emits {
  (e: 'update:startDate', value: string): void
  (e: 'update:endDate', value: string): void
  (e: 'change', range: { startDate: string; endDate: string; preset: string | null }): void
}

const DATE = /^\d{4}-\d{2}-\d{2}$/

const props = defineProps<Props>()
const emit = defineEmits<Emits>()

const { t, locale } = useI18n()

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
    left: `${Math.max(8, Math.min(r.left, window.innerWidth - 368))}px`,
    zIndex: zIndex.value
  }
})
const localStartDate = ref(props.startDate)
const localEndDate = ref(props.endDate)
const activePreset = ref<string | null>(null)

const today = () => formatDateToString(new Date())

// Helper function to format date to YYYY-MM-DD using local timezone
const formatDateToString = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

/* ---- antd 风格日历面板(周一开头;点开始再点结束,跨月日可点,今天描边) ---- */

const WEEKDAYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const
const viewYear = ref(0)
const viewMonth = ref(0) // 0-based
const hoverDay = ref<string | null>(null)
const picking = ref(false)

const viewTo = (date: string) => {
  const [y, m] = date.split('-').map(Number)
  if (Number.isFinite(y) && Number.isFinite(m) && m >= 1 && m <= 12) {
    viewYear.value = y
    viewMonth.value = m - 1
  }
}
const viewLabel = computed(() =>
  new Date(viewYear.value, viewMonth.value, 1).toLocaleDateString(locale.value, { year: 'numeric', month: 'long' })
)

const stepMonth = (delta: number) => {
  const t = new Date(Date.UTC(viewYear.value, viewMonth.value + delta, 1))
  viewYear.value = t.getUTCFullYear()
  viewMonth.value = t.getUTCMonth()
}
const prevMonth = () => stepMonth(-1)
const nextMonth = () => stepMonth(1)
const prevYear = () => {
  viewYear.value -= 1
}
const nextYear = () => {
  viewYear.value += 1
}

interface DayCell {
  key: string
  date: string
  day: number
  other: boolean
}
/** 42 格:从本月 1 号所在周的周一起,覆盖前后月(跨月日灰字、可点,同 antd)。 */
const cells = computed<DayCell[]>(() => {
  const first = new Date(Date.UTC(viewYear.value, viewMonth.value, 1))
  const start = new Date(Date.UTC(viewYear.value, viewMonth.value, 1 - ((first.getUTCDay() + 6) % 7)))
  return Array.from({ length: 42 }, (_, i) => {
    const d = new Date(start.getTime() + i * 86_400_000)
    const date = d.toISOString().slice(0, 10)
    return { key: date, date, day: d.getUTCDate(), other: d.getUTCMonth() !== viewMonth.value }
  })
})

/** 区间终点:已确定取 end;只选了起点时,悬停日在其后则预览。 */
const rangeEnd = computed(() => {
  if (localEndDate.value) return localEndDate.value
  if (picking.value && hoverDay.value && hoverDay.value > localStartDate.value) return hoverDay.value
  return null
})

function pick(c: DayCell) {
  // 尚未开始,或上一段已选完:重新选起点;否则点起点之前重新定起点,之后定终点。
  if (!picking.value || (localStartDate.value && localEndDate.value)) {
    localStartDate.value = c.date
    localEndDate.value = ''
    picking.value = true
  } else if (c.date < localStartDate.value) {
    localStartDate.value = c.date
  } else {
    localEndDate.value = c.date
    picking.value = false
  }
  onDateChange()
}

function dayClass(c: DayCell) {
  const end = rangeEnd.value
  const inRange = end !== null && c.date >= localStartDate.value && c.date <= end
  return {
    'dp-day-other': c.other,
    'dp-day-today': c.date === today(),
    'dp-day-in-range': inRange && c.date !== localStartDate.value && c.date !== end,
    'dp-day-start': c.date === localStartDate.value,
    'dp-day-end': c.date === end
  }
}

watch(localStartDate, (v) => {
  if (v) viewTo(v)
})

const DEFAULT_PRESETS: DatePreset[] = [
  {
    labelKey: 'dates.today',
    value: 'today',
    getRange: () => {
      const t = today()
      return { start: t, end: t }
    }
  },
  {
    labelKey: 'dates.last7Days',
    value: '7days',
    getRange: () => {
      const d = new Date()
      d.setDate(d.getDate() - 6)
      return { start: formatDateToString(d), end: today() }
    }
  },
  {
    labelKey: 'dates.last30Days',
    value: '30days',
    getRange: () => {
      const d = new Date()
      d.setDate(d.getDate() - 29)
      return { start: formatDateToString(d), end: today() }
    }
  },
  {
    labelKey: 'dates.thisMonth',
    value: 'thisMonth',
    getRange: () => {
      const now = new Date()
      const start = formatDateToString(new Date(now.getFullYear(), now.getMonth(), 1))
      return { start, end: today() }
    }
  }
]

const presets = computed(() => props.presets ?? DEFAULT_PRESETS)

const displayValue = computed(() => {
  if (localStartDate.value && localEndDate.value) {
    if (localStartDate.value === localEndDate.value) {
      return formatDate(localStartDate.value)
    }
    return `${formatDate(localStartDate.value)} - ${formatDate(localEndDate.value)}`
  }
  // 只选了起点:输入框先反馈起点,截止在等 (antd 区间选择中也是左边先显示)。
  if (localStartDate.value) {
    return `${formatDate(localStartDate.value)} - …`
  }
  return t('dates.selectDateRange')
})

const formatDate = (dateStr: string): string => {
  const date = new Date(dateStr + 'T00:00:00')
  return date.toLocaleDateString(locale.value, { month: 'short', day: 'numeric' })
}

const isPresetActive = (preset: DatePreset): boolean => {
  return activePreset.value === preset.value
}

const selectPreset = (preset: DatePreset) => {
  const range = preset.getRange()
  localStartDate.value = range.start
  localEndDate.value = range.end
  activePreset.value = preset.value
}

const onDateChange = () => {
  // Check if current dates match any preset
  activePreset.value = null
  for (const preset of presets.value) {
    const range = preset.getRange()
    if (range.start === localStartDate.value && range.end === localEndDate.value) {
      activePreset.value = preset.value
      break
    }
  }
}

/** The natural days of the local custom range (0 when it is not a full one). */
const rangeDays = computed(() => {
  const { start, end } = { start: localStartDate.value, end: localEndDate.value }
  if (!DATE.test(start) || !DATE.test(end) || end < start) return 0
  return Math.round((Date.parse(`${end}T00:00:00Z`) - Date.parse(`${start}T00:00:00Z`)) / 86_400_000) + 1
})
/** A custom range wider than `maxRangeDays` cannot be applied. */
const tooLong = computed(() => !!props.maxRangeDays && rangeDays.value > props.maxRangeDays)

const toggle = () => {
  isOpen.value = !isOpen.value
}

const apply = () => {
  emit('update:startDate', localStartDate.value)
  emit('update:endDate', localEndDate.value)
  emit('change', {
    startDate: localStartDate.value,
    endDate: localEndDate.value,
    preset: activePreset.value
  })
  isOpen.value = false
}

// Restore the applied range after dismissal, including parent updates from Apply.
watch(isOpen, (open) => {
  if (open) {
    updateRect()
    window.addEventListener('scroll', updateRect, { capture: true, passive: true })
    window.addEventListener('resize', updateRect)
    return
  }
  window.removeEventListener('scroll', updateRect, { capture: true })
  window.removeEventListener('resize', updateRect)
  localStartDate.value = props.startDate
  localEndDate.value = props.endDate
  onDateChange()
}, { flush: 'post' })

// Sync local state with props
watch(
  () => props.startDate,
  (val) => {
    localStartDate.value = val
    onDateChange()
  }
)

watch(
  () => props.endDate,
  (val) => {
    localEndDate.value = val
    onDateChange()
  }
)

onMounted(() => {
  // Initialize active preset detection
  onDateChange()
  viewTo(localStartDate.value || today())
})

onBeforeUnmount(() => {
  window.removeEventListener('scroll', updateRect, { capture: true })
  window.removeEventListener('resize', updateRect)
})
</script>

<style scoped>
/* antd RangePicker + antdComponentTokens.DatePicker (the calendar mark at the right) */
.date-picker-trigger {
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
.date-picker-trigger:hover {
  border-color: var(--picker-hover-border);
}
.date-picker-trigger:focus-visible,
.date-picker-trigger-open,
.date-picker-trigger-open:hover {
  border-color: var(--picker-active-border);
}
.date-picker-value {
  @apply min-w-0 flex-1 truncate text-left;
}
.date-picker-icon {
  @apply flex shrink-0 items-center;
  color: var(--color-text-quaternary);
}
.date-picker-dropdown {
  @apply w-[360px] overflow-hidden;
  border-radius: var(--dropdown-radius);
  background: var(--color-bg-elevated);
  color: var(--color-text);
  box-shadow: var(--box-shadow-secondary);
}
/* antd RangePicker 布局: 左侧快捷预设竖排,右侧日历 */
.date-picker-panel-body {
  @apply flex;
}
.date-picker-presets {
  @apply flex shrink-0 flex-col gap-1 p-2;
  min-width: 96px;
}
/* antd presets: link-coloured, the chosen one on the selected-item fill */
.date-picker-preset {
  @apply px-3 text-left transition-colors duration-150;
  height: var(--control-height-sm);
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size);
  color: var(--color-link);
}
.date-picker-preset:hover {
  background: var(--control-item-bg-hover);
}
.date-picker-preset-active {
  background: var(--control-item-bg-active);
  font-weight: var(--font-weight-strong);
}
.date-picker-divider {
  width: 1px;
  margin: 8px 0;
  border-left: 1px solid var(--border);
}
/* antd 风格日历面板:月份导航 + 周头(周一开头)+ 42 格日网格,区间选中与悬停预览 */
.dp-calendar {
  @apply min-w-0 flex-1 px-3 pb-1 pt-2;
}
.dp-cal-head {
  @apply flex items-center justify-between;
  margin-bottom: 6px;
}
.dp-cal-nav {
  @apply inline-flex items-center justify-center;
  width: 24px;
  height: 24px;
  border-radius: var(--border-radius-sm);
  color: var(--color-text-quaternary);
  cursor: pointer;
}
.dp-cal-nav:hover {
  background: var(--control-item-bg-hover);
  color: var(--color-text);
}
.dp-cal-label {
  font-size: var(--font-size);
  font-weight: var(--font-weight-strong);
  color: var(--color-text);
}
.dp-cal-week {
  @apply grid;
  grid-template-columns: repeat(7, 1fr);
  gap: 2px;
  margin-bottom: 2px;
}
.dp-cal-week span {
  @apply flex items-center justify-center;
  height: 24px;
  font-size: var(--font-size-sm);
  color: var(--color-text-quaternary);
}
.dp-cal-grid {
  @apply grid;
  grid-template-columns: repeat(7, 1fr);
  gap: 2px;
}
.dp-day {
  @apply relative flex items-center justify-center;
  height: 26px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size);
  color: var(--color-text);
  cursor: pointer;
}
.dp-day:hover {
  background: var(--control-item-bg-hover);
}
.dp-day-other {
  color: var(--color-text-quaternary);
}
.dp-day-today::before {
  content: '';
  position: absolute;
  inset: 0;
  border: 1px solid var(--color-primary);
  border-radius: inherit;
}
.dp-day-in-range {
  background: var(--color-primary-bg);
}
.dp-day-start,
.dp-day-end {
  background: var(--color-primary);
  color: var(--color-bg-container);
}
.dp-day-start:hover,
.dp-day-end:hover {
  background: var(--color-primary-hover);
  color: var(--color-bg-container);
}
.date-picker-actions {
  @apply flex justify-end px-3 py-2;
  border-top: 1px solid var(--border);
}
/* antd DatePicker dropdown motion (ant-slide-up): scaleY reveal from the panel's top edge + fade, 200ms. */
.date-picker-dropdown-enter-active {
  animation: date-picker-slide-up-in 0.2s cubic-bezier(0.23, 1, 0.32, 1) both;
}
.date-picker-dropdown-leave-active {
  animation: date-picker-slide-up-out 0.2s cubic-bezier(0.755, 0.05, 0.855, 0.06) both;
  pointer-events: none;
}
@keyframes date-picker-slide-up-in {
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
@keyframes date-picker-slide-up-out {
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
  .date-picker-dropdown-enter-active,
  .date-picker-dropdown-leave-active {
    animation: none;
  }
}
</style>
