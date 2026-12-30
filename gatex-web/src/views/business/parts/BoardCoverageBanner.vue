<template>
  <!--
    数据汇总完整性 (issue 198): the strip under the period bar. Every settled hour of the window has a summary → it renders
    nothing at all; a hole names what is missing and, for the platform view, expands into the intervals and the rollup
    schedule that owns them. A team administrator sees the business sentence only: no schedule id, operator message or
    /platform/jobs link.
  -->
  <GxAlert v-if="coverage && !coverage.complete" :type="tone" :title="t('businessBoard.coverage.title')" data-test="board-coverage">
    <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span data-test="board-coverage-message">{{ message }}</span>
      <span v-if="days.length" class="text-fg-muted" :title="dayListText" data-test="board-coverage-days">
        {{ t('businessBoard.coverage.days', { n: days.length }) }}
      </span>
      <GxButton v-if="detailsVisible" size="sm" data-test="board-coverage-toggle" @click="open = !open">
        {{ open ? t('businessBoard.coverage.collapse') : t('businessBoard.coverage.expand') }}
      </GxButton>
    </div>

    <div v-if="open && detailsVisible" class="mt-2 space-y-2" data-test="board-coverage-details">
      <ul v-if="gaps.length" class="space-y-1" data-test="board-coverage-gaps">
        <li v-for="(gap, i) in gaps" :key="i" class="flex flex-wrap items-center gap-x-2 text-fg" data-test="board-coverage-gap">
          <span class="tabular-nums">{{ rangeText(gap) }}</span>
          <span class="text-fg-muted">{{ t('businessBoard.coverage.gapDetail', { missing: gap.missing_hours, partial: gap.partial_hours }) }}</span>
        </li>
      </ul>
      <ul v-if="schedules.length" class="space-y-1 text-fg-muted" data-test="board-coverage-schedules">
        <li v-for="row in schedules" :key="row.id" class="flex flex-wrap items-center gap-x-2" data-test="board-coverage-schedule">
          <span class="text-fg">{{ t(`businessBoard.coverage.schedule.${row.id === 'usage.rollup.hourly' ? 'hourly' : 'daily'}`) }}</span>
          <span>{{ row.enabled ? t(`businessBoard.coverage.scheduleState.${row.last_status}`) : t('businessBoard.coverage.disabled') }}</span>
          <span v-if="row.consecutive_failures > 0">{{ t('businessBoard.coverage.failures', { n: row.consecutive_failures }) }}</span>
        </li>
      </ul>
      <p v-if="coverage.next_run_at" class="text-fg-muted" data-test="board-coverage-next-run">
        {{ t('businessBoard.coverage.nextRun', { at: stamp(coverage.next_run_at) }) }}
      </p>
      <p v-if="lastError" class="max-h-20 overflow-auto whitespace-pre-wrap break-all rounded border border-border bg-surface px-2 py-1 text-caption text-fg-muted" data-test="board-coverage-error">
        <span class="font-medium">{{ t('businessBoard.coverage.lastError') }}：</span>{{ lastError }}
      </p>
      <RouterLink v-if="platform" to="/platform/jobs" class="inline-flex text-caption text-brand-600 hover:underline" data-test="board-coverage-jobs">
        {{ t('businessBoard.coverage.jobsLink') }}
      </RouterLink>
    </div>
  </GxAlert>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BusinessCoverage, BusinessCoverageGap } from '@/api/businessBoard'
import { GxAlert, GxButton } from '@/components/base'
import { wallOf } from '@/utils/zoned'

const props = defineProps<{
  coverage: BusinessCoverage | null
  /** A platform administrator may expand the intervals and the schedule state; a team administrator may not. */
  platform: boolean
}>()

const { t } = useI18n()
const open = ref(false)

const days = computed(() => props.coverage?.days ?? [])
const gaps = computed(() => props.coverage?.gaps ?? [])
const schedules = computed(() => props.coverage?.schedules ?? [])
const lastError = computed(() => schedules.value.find((s) => s.last_error)?.last_error ?? '')
const detailsVisible = computed(() => props.platform && (gaps.value.length > 0 || schedules.value.length > 0))
const tone = computed(() => (props.coverage?.status === 'stalled' ? 'warning' : 'info'))
const message = computed(() => {
  switch (props.coverage?.status) {
    case 'catching_up':
      return t('businessBoard.coverage.catchingUp')
    case 'stalled':
      return t('businessBoard.coverage.stalled')
    default:
      return t('businessBoard.coverage.pending')
  }
})
const dayListText = computed(() =>
  days.value.map((d) => t(d.status === 'missing' ? 'businessBoard.coverage.dayMissing' : 'businessBoard.coverage.dayPartial', { date: d.date.slice(5) })).join('、')
)

const pad = (n: number): string => String(n).padStart(2, '0')
/** `MM-DD HH:00` of an instant in the report's zone. */
function stamp(iso: string): string {
  const w = wallOf(Date.parse(iso), props.coverage?.timezone ?? 'UTC')
  return `${pad(w.mo)}-${pad(w.d)} ${pad(w.h)}:00`
}
function rangeText(gap: BusinessCoverageGap): string {
  return t('businessBoard.coverage.gap', { start: stamp(gap.start), end: stamp(gap.end), hours: gap.hours })
}
</script>
