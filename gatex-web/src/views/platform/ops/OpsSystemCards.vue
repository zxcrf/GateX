<template>
  <!-- One strip along the bottom of the overview card: six cells (they fill two, three or six columns whole), hairlines between them. -->
  <div class="grid grid-cols-2 gap-px bg-border sm:grid-cols-3 xl:grid-cols-6" data-test="ops-system">
    <OpsTile title="CPU" data-test="ops-sys-cpu">
      <p :class="['gx-kpi-value', toneOf(cpuLevel, cpu)]" :data-level="cpuLevel" data-test="ops-cpu">{{ percent(cpu) }}</p>
      <p class="mt-1 text-caption text-fg-muted">{{ t('ops.sys.warn', { warn: 80, critical: 95 }) }}</p>
    </OpsTile>

    <OpsTile :title="t('ops.sys.memory')" data-test="ops-sys-memory">
      <p :class="['gx-kpi-value', toneOf(memLevel, mem)]" :data-level="memLevel" data-test="ops-memory">{{ percent(mem) }}</p>
      <p class="mt-1 text-caption text-fg-muted" data-test="ops-memory-size">{{ sm?.memory_used_mb == null || sm?.memory_total_mb == null ? '-' : `${size(sm.memory_used_mb)} / ${size(sm.memory_total_mb)}` }}</p>
    </OpsTile>

    <OpsTile :title="t('ops.sys.db')" data-test="ops-sys-db">
      <p :class="['gx-kpi-value', dbDown ? 'text-danger-500' : dbShare === null && sm?.db_ok !== true ? 'text-fg-muted' : tone(dbLevel)]" :data-level="dbDown ? 'critical' : dbLevel" data-test="ops-db">{{ dbLabel }}</p>
      <!-- Each part is kept whole (a label never parts from its figure); the line breaks between parts. -->
      <p class="mt-1 text-caption text-fg-muted" data-test="ops-db-conns"><template v-for="(part, i) in dbParts" :key="i"><template v-if="i"> · </template><span class="whitespace-nowrap">{{ part }}</span></template></p>
    </OpsTile>

    <OpsTile title="Redis" data-test="ops-sys-redis">
      <p :class="['gx-kpi-value', redisDown ? 'text-danger-500' : redisShare === null && sm?.redis_ok !== true ? 'text-fg-muted' : tone(redisLevel)]" :data-level="redisDown ? 'critical' : redisLevel" data-test="ops-redis">{{ redisLabel }}</p>
      <p class="mt-1 text-caption text-fg-muted" data-test="ops-redis-conns"><template v-for="(part, i) in redisParts" :key="i"><template v-if="i"> · </template><span class="whitespace-nowrap">{{ part }}</span></template></p>
    </OpsTile>

    <OpsTile :title="t('ops.sys.goroutines')" data-test="ops-sys-goroutines">
      <p :class="['gx-kpi-value', toneOf(goroutineLevel, goroutines)]" :data-level="goroutineLevel" data-test="ops-goroutines">{{ goroutineText }}</p>
      <p class="mt-1 text-caption text-fg-muted">{{ t('ops.sys.current') }} <span class="font-mono" data-test="ops-goroutine-count">{{ orDash(sm?.goroutine_count) }}</span> · {{ t('ops.sys.warn', { warn: GOROUTINES_WARN, critical: GOROUTINES_CRITICAL }) }}<template v-if="typeof sm?.concurrency_queue_depth === 'number'"> · {{ t('ops.sys.queue') }} <span class="font-mono">{{ sm.concurrency_queue_depth }}</span></template></p>
    </OpsTile>

    <OpsTile :title="t('ops.sys.jobs')" data-test="ops-sys-jobs">
      <template #action><GxButton v-if="jobs.length" size="sm" variant="link" data-test="ops-jobs-open" @click="jobsOpen = true">{{ t('ops.details') }}</GxButton></template>
      <p :class="['gx-kpi-value', failing > 0 ? 'text-warning-700' : '']" :data-level="jobs.length === 0 ? 'normal' : failing > 0 ? 'warning' : 'normal'" data-test="ops-jobs">{{ jobs.length === 0 ? t('ops.sys.noData') : failing > 0 ? t('ops.health.warning') : t('ops.sys.ok') }}</p>
      <p class="mt-1 text-caption text-fg-muted" data-test="ops-jobs-count">{{ t('ops.sys.jobsTotal', { total: jobs.length, warn: failing }) }}</p>
    </OpsTile>

    <GxModal :show="jobsOpen" :title="t('ops.sys.jobs')" size="lg" @close="jobsOpen = false">
      <ul class="space-y-3" data-test="ops-jobs-list">
        <li v-for="hb in jobs" :key="hb.job_name" class="rounded border border-border p-3" data-test="ops-job">
          <div class="flex items-center justify-between gap-3">
            <span class="truncate text-body font-medium text-fg">{{ hb.job_name }}</span>
            <span class="flex shrink-0 items-center gap-3 text-caption text-fg-muted">
              <GxTag v-if="jobFailing(hb)" tone="warning">{{ t('ops.health.warning') }}</GxTag>
              <span v-if="typeof hb.last_duration_ms === 'number'" class="font-mono">{{ hb.last_duration_ms }} ms</span>
              <span class="tabular-nums">{{ clock(hb.updated_at) }}</span>
            </span>
          </div>
          <dl class="mt-2 grid grid-cols-1 gap-x-4 gap-y-1 text-caption text-fg-muted sm:grid-cols-2">
            <div>{{ t('ops.sys.lastSuccess') }} <span class="font-mono text-fg">{{ clock(hb.last_success_at) }}</span></div>
            <div>{{ t('ops.sys.lastError') }} <span class="font-mono text-fg">{{ clock(hb.last_error_at) }}</span></div>
            <div>{{ t('ops.sys.result') }} <span class="font-mono text-fg">{{ hb.last_result || '-' }}</span></div>
          </dl>
          <p v-if="hb.last_error" class="mt-2 break-words rounded bg-danger-50 px-2 py-1 text-caption text-danger-700">{{ hb.last_error }}</p>
        </li>
      </ul>
      <template #footer><GxButton variant="primary" @click="jobsOpen = false">{{ t('house.outcome.close') }}</GxButton></template>
    </GxModal>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OpsOverview } from '@/api/ops'
import { GxButton, GxModal, GxTag } from '@/components/base'
import { GOROUTINES_CRITICAL, GOROUTINES_WARN, jobFailing, usageLevel, type ThresholdLevel } from './diagnosis'
import { orDash } from './loaded'
import OpsTile from './OpsTile.vue'

/**
 * 系统指标: CPU, memory, the database and Redis pools, goroutines and the background jobs, as the last
 * collection of the overview reports them. A figure that was not collected is `-`, never 0. 后台任务 opens the heartbeat of
 * each job (read only).
 */
const props = defineProps<{ overview: OpsOverview | null }>()
const { t } = useI18n()

const sm = computed(() => props.overview?.system_metrics ?? null)
const finite = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)
const percent = (v: number | null): string => (v === null ? '-' : `${v.toFixed(1)}%`)
/** Colour says "look here": a figure within its limit is plain text (`data-level` still says normal); one that is not there ("-") is grey. */
const tone = (l: ThresholdLevel): string => ({ normal: '', warning: 'text-warning-700', critical: 'text-danger-500' })[l]
const toneOf = (l: ThresholdLevel, value: number | null): string => (value === null ? 'text-fg-muted' : tone(l))
const size = (mb: number): string => (mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${Math.round(mb)} MB`)

const cpu = computed(() => finite(sm.value?.cpu_usage_percent))
const cpuLevel = computed(() => usageLevel(cpu.value, 80, 95))
const mem = computed(() => finite(sm.value?.memory_usage_percent))
const memLevel = computed(() => usageLevel(mem.value, 85, 95))

/** A pool: open connections against its maximum, as a share. */
const share = (open: number | null, max: number | null): number | null => (open === null || max === null || max <= 0 ? null : Math.min(100, Math.max(0, (open / max) * 100)))
const dbOpen = computed(() => (finite(sm.value?.db_conn_active) === null || finite(sm.value?.db_conn_idle) === null ? null : sm.value!.db_conn_active! + sm.value!.db_conn_idle!))
const dbShare = computed(() => share(dbOpen.value, finite(sm.value?.db_max_open_conns)))
const dbDown = computed(() => sm.value?.db_ok === false)
const dbLevel = computed(() => usageLevel(dbShare.value, 70, 90))
const dbLabel = computed(() => (dbDown.value ? 'FAIL' : dbShare.value !== null ? `${dbShare.value.toFixed(0)}%` : sm.value?.db_ok === true ? t('ops.sys.ok') : t('ops.sys.noData')))

const redisTotal = computed(() => finite(sm.value?.redis_conn_total))
const redisShare = computed(() => share(redisTotal.value, finite(sm.value?.redis_pool_size)))
/** The connection line of a card as parts that are kept whole: `连接 24 / 256`, `活跃 8`, `空闲 16`, `等待 0`. */
const dbParts = computed(() => [
  `${t('ops.sys.conns')} ${dbOpen.value ?? '-'} / ${orDash(sm.value?.db_max_open_conns)}`,
  `${t('ops.sys.active')} ${orDash(sm.value?.db_conn_active)}`,
  `${t('ops.sys.idle')} ${orDash(sm.value?.db_conn_idle)}`,
  ...(typeof sm.value?.db_conn_waiting === 'number' ? [`${t('ops.sys.waiting')} ${sm.value.db_conn_waiting}`] : [])
])
const redisParts = computed(() => [
  `${t('ops.sys.conns')} ${orDash(sm.value?.redis_conn_total)} / ${orDash(sm.value?.redis_pool_size)}`,
  ...(redisActive.value !== null ? [`${t('ops.sys.active')} ${redisActive.value}`] : []),
  ...(typeof sm.value?.redis_conn_idle === 'number' ? [`${t('ops.sys.idle')} ${sm.value.redis_conn_idle}`] : [])
])
const redisActive = computed(() => (redisTotal.value === null || finite(sm.value?.redis_conn_idle) === null ? null : Math.max(redisTotal.value - sm.value!.redis_conn_idle!, 0)))
const redisDown = computed(() => sm.value?.redis_ok === false)
const redisLevel = computed(() => usageLevel(redisShare.value, 70, 90))
const redisLabel = computed(() => (redisDown.value ? 'FAIL' : redisShare.value !== null ? `${redisShare.value.toFixed(0)}%` : sm.value?.redis_ok === true ? t('ops.sys.ok') : t('ops.sys.noData')))

const goroutines = computed(() => finite(sm.value?.goroutine_count))
const goroutineLevel = computed(() => usageLevel(goroutines.value, GOROUTINES_WARN, GOROUTINES_CRITICAL))
const goroutineText = computed(() => (goroutines.value === null ? t('ops.sys.noData') : goroutineLevel.value === 'critical' ? t('ops.health.critical') : goroutineLevel.value === 'warning' ? t('ops.health.warning') : t('ops.sys.ok')))

const jobs = computed(() => props.overview?.job_heartbeats ?? [])
const failing = computed(() => jobs.value.filter((j) => jobFailing(j)).length)
const jobsOpen = ref(false)
const clock = (iso?: string | null): string => {
  const d = iso ? new Date(iso) : null
  return d && !Number.isNaN(d.getTime()) ? d.toLocaleTimeString('zh-CN', { hour12: false }) : '-'
}
</script>
