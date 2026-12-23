<template>
  <!--
    页脚 (§3.9, §6.3): the platform view names the window's availability — the requests over the requests plus the SERVICE
    failures, client errors left out — or says 可用率暂不可用 when the error log cannot answer (never 100%), the average
    response with its sample, and the link to 运维监控. A team view shows the average response alone: no availability, no
    verdict on the service, no link. Under it, what the figures mean.
  -->
  <footer class="flex flex-col gap-2 rounded-lg border border-border bg-surface px-4 py-3 text-caption text-fg-muted" data-test="board-footer">
    <div class="flex flex-wrap items-center gap-x-2 gap-y-1 text-body">
      <strong class="text-fg">{{ platform ? t('businessBoard.health.platformLabel') : t('businessBoard.health.teamLabel') }}</strong>
      <!-- Nothing is claimed while the error summary is still being read: the line then names the response alone. -->
      <span v-if="platform && !errorsLoading" data-test="health-availability">{{ availabilityText }}</span>
      <span v-if="platform && !errorsLoading" class="text-ink-300" aria-hidden="true">·</span>
      <span class="tabular-nums" data-test="health-response">{{ responseText }}</span>
      <!-- The error summary is its own panel: it retries here, without touching the figures. -->
      <GxButton v-if="platform && errorsError" size="sm" variant="link" data-test="health-retry" @click="emit('retry-health')">
        {{ t('businessBoard.error.retry') }}
      </GxButton>
      <RouterLink v-if="platform" to="/platform/ops" class="gx-link" data-test="health-ops">{{ t('businessBoard.health.ops') }}</RouterLink>
    </div>
    <p class="leading-5" data-test="board-method">
      <span class="font-medium text-fg">{{ t('businessBoard.method.title') }}</span>{{ methodParts.join(' · ') }}
    </p>
  </footer>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BusinessErrorSummary, BusinessSummary } from '@/api/businessBoard'
import { GxButton } from '@/components/base'
import { formatHitRate, formatNumber } from '@/components/house'
import { dayText } from '@/utils/zoned'
import { DASH, availability, hasCost } from '../businessBoardState'

const props = defineProps<{
  platform: boolean
  summary: BusinessSummary | null
  /** The platform's error summary of the same window (null on a team view: it is never asked there). */
  errors: BusinessErrorSummary | null
  errorsLoading: boolean
  errorsError: string
}>()
const emit = defineEmits<{ (e: 'retry-health'): void }>()

const { t } = useI18n()

/** §3.9: null whenever the error log is unavailable or there is nothing to divide — the page then never claims 100%. */
const availabilityText = computed(() => {
  const rate = availability(props.summary?.totals.requests, props.errors ? { errors: props.errors.errors, classes: props.errors.classes } : null)
  return rate === null ? t('businessBoard.health.unavailable') : t('businessBoard.health.availability', { rate: formatHitRate(rate * 100) || DASH })
})

/** 平均响应 (§3.9): the mean of the requests that recorded a duration, with how many that was. */
const responseText = computed(() => {
  const totals = props.summary?.totals
  const ms = totals?.avg_duration_ms ?? null
  const n = totals?.duration_sample_count ?? null
  // No sample at all: the line names neither a duration nor a count (never "基于 0 次调用").
  if (ms === null || n === null || n === 0) return t('businessBoard.health.responseNone')
  return t('businessBoard.health.response', { seconds: `${(ms / 1000).toFixed(1)}s`, n: formatNumber(n) })
})

/** The day a half-open window's end falls on is the day after its last (`effective_end` is the first instant after it). */
const lastDay = (iso: string, zone: string): string => dayText(Date.parse(iso) - 1, zone)

/** 数据口径说明: the window in its own zone, the running-period rule, the department, rate, size and penetration rules, the
 *  number format, and whether money is on (an internal zero-billing deployment hides it, §3.8). */
const methodParts = computed(() => {
  const out: string[] = []
  const d = props.summary
  if (d) {
    const zone = d.timezone
    out.push(t('businessBoard.method.range', { start: dayText(Date.parse(d.window.start), zone), end: lastDay(d.window.effective_end, zone), timezone: zone }))
    out.push(d.window.is_partial ? t('businessBoard.method.partial', { days: d.window.elapsed_days }) : t('businessBoard.method.complete'))
  }
  out.push(
    t('businessBoard.method.dept'),
    t('businessBoard.method.rate'),
    t('businessBoard.method.size'),
    t('businessBoard.method.penetration'),
    t('businessBoard.method.format')
  )
  out.push(hasCost(d?.totals, d?.prev_totals) ? t('businessBoard.method.cost') : t('businessBoard.method.zeroCost'))
  return out
})
</script>
