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
        <!-- Quick presets -->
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

        <!-- Custom date range inputs -->
        <div class="date-picker-custom">
          <div class="date-picker-field">
            <label class="date-picker-label">{{ t('dates.startDate') }}</label>
            <input
              type="date"
              v-model="localStartDate"
              :max="localEndDate || tomorrow()"
              class="date-picker-input gx-input"
              @change="onDateChange"
            />
          </div>
          <div class="date-picker-separator">
            <GxIcon name="arrowRight" />
          </div>
          <div class="date-picker-field">
            <label class="date-picker-label">{{ t('dates.endDate') }}</label>
            <input
              type="date"
              v-model="localEndDate"
              :min="localStartDate"
              :max="tomorrow()"
              class="date-picker-input gx-input"
              @change="onDateChange"
            />
          </div>
        </div>

        <!-- Apply button -->
        <div class="date-picker-actions">
          <button type="button" @click="apply" class="gx-btn gx-btn-sm gx-btn-primary">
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

interface DatePreset {
  labelKey: string
  value: string
  getRange: () => { start: string; end: string }
}

interface Props {
  startDate: string
  endDate: string
}

interface Emits {
  (e: 'update:startDate', value: string): void
  (e: 'update:endDate', value: string): void
  (e: 'change', range: { startDate: string; endDate: string; preset: string | null }): void
}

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
    left: `${Math.max(8, Math.min(r.left, window.innerWidth - 328))}px`,
    zIndex: zIndex.value
  }
})
const localStartDate = ref(props.startDate)
const localEndDate = ref(props.endDate)
const activePreset = ref<string | null>(null)

const today = () => formatDateToString(new Date())

// Tomorrow's date - used for max date to handle timezone differences
// When user is in a timezone behind the server, "today" on server might be "tomorrow" locally
const tomorrow = () => {
  const d = new Date()
  d.setDate(d.getDate() + 1)
  return formatDateToString(d)
}

// Helper function to format date to YYYY-MM-DD using local timezone
const formatDateToString = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

const presets: DatePreset[] = [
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

const displayValue = computed(() => {
  if (activePreset.value) {
    const preset = presets.find((p) => p.value === activePreset.value)
    if (preset) return t(preset.labelKey)
  }

  if (localStartDate.value && localEndDate.value) {
    if (localStartDate.value === localEndDate.value) {
      return formatDate(localStartDate.value)
    }
    return `${formatDate(localStartDate.value)} - ${formatDate(localEndDate.value)}`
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
  for (const preset of presets) {
    const range = preset.getRange()
    if (range.start === localStartDate.value && range.end === localEndDate.value) {
      activePreset.value = preset.value
      break
    }
  }
}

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
  @apply min-w-[320px] overflow-hidden;
  border-radius: var(--dropdown-radius);
  background: var(--color-bg-elevated);
  color: var(--color-text);
  box-shadow: var(--box-shadow-secondary);
}
.date-picker-presets {
  @apply grid grid-cols-2 gap-1 p-2;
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
  border-top: 1px solid var(--border);
}
.date-picker-custom {
  @apply flex items-end gap-2 p-3;
}
.date-picker-field {
  @apply flex-1;
}
.date-picker-label {
  @apply mb-1 block;
  font-size: var(--font-size);
  color: var(--color-text);
}
.date-picker-input {
  @apply w-full px-[11px] focus:outline-none;
  height: var(--input-height);
  border: 1px solid var(--input-border);
  border-radius: var(--input-radius);
  background: var(--color-bg-container);
  color: var(--color-text);
  font-size: var(--font-size);
}
.date-picker-input:hover {
  border-color: var(--input-hover-border);
}
.date-picker-input:focus {
  border-color: var(--input-active-border);
}
.date-picker-input::-webkit-calendar-picker-indicator {
  @apply cursor-pointer opacity-60 hover:opacity-100;
}
.date-picker-separator {
  @apply flex items-center justify-center;
  height: var(--input-height);
  color: var(--color-text-quaternary);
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
