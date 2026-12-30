<template>
  <Page>
    <PageHeader>
      <template #actions>
        <!-- 有文字的入口，避免与标题旁的 ⓘ 说明重影：分工说明 + 日志清理设置直达。 -->
        <RouterLink to="/platform/settings" class="gx-btn gx-btn-default gx-btn-md gap-1.5" data-test="jobs-settings-link">
          <GxIcon name="gear" size="14px" />
          <span>{{ t('jobs.openSettings') }}</span>
        </RouterLink>
        <GxButton data-test="jobs-info" @click="infoOpen = true">
          <template #icon><GxIcon name="infoCircle" /></template>
          {{ t('jobs.scopeButton') }}
        </GxButton>
        <div class="jobs-refresh-pill" data-test="jobs-refresh-group">
          <button
            type="button"
            :aria-pressed="autoRefresh"
            :aria-label="t('jobs.autoRefreshOn')"
            class="jobs-refresh-toggle"
            :class="autoRefresh && 'is-active'"
            data-test="jobs-auto-refresh"
            @click="autoRefresh = !autoRefresh"
          >
            <span :class="['h-1.5 w-1.5 shrink-0 rounded-full', autoRefresh ? 'bg-success-500' : 'bg-ink-300']" aria-hidden="true" />
            <span>{{ autoRefresh ? t('jobs.autoRefreshOn') : t('jobs.autoRefreshOff') }}</span>
            <span v-if="updatedAt" class="text-caption tabular-nums text-fg-muted max-sm:hidden" data-test="jobs-updated-at">· {{ updatedAt }}</span>
          </button>
          <span class="my-1 mx-0.5 w-px bg-border" aria-hidden="true" />
          <button
            type="button"
            :disabled="manualRefreshing"
            :title="t('jobs.refresh')"
            :aria-label="t('jobs.refresh')"
            class="jobs-refresh-btn"
            data-test="jobs-refresh"
            @click="manualReload"
          >
            <GxSpinner v-if="manualRefreshing" size="sm" color="current" />
            <GxIcon v-else name="refresh" size="14px" />
          </button>
        </div>
      </template>
    </PageHeader>

    <!-- 子系统未启用 / 未启动（HTTP 503）：整页降级，隐藏全部写操作，与「队列已暂停」「正常空闲」区分。 -->
    <section v-if="disabled" class="gx-card" data-test="jobs-disabled">
      <GxEmptyState :title="t('jobs.disabledTitle')" :description="t('jobs.disabledBody')">
        <template #action>
          <GxButton variant="primary" data-test="jobs-probe" @click="probe">{{ t('jobs.probeAgain') }}</GxButton>
        </template>
      </GxEmptyState>
    </section>

    <template v-else>
      <GxAlert v-if="staleText" type="warning" data-test="jobs-stale">
        {{ staleText }}
        <template #action>
          <GxButton size="sm" data-test="jobs-stale-retry" @click="manualReload">{{ t('jobs.retry') }}</GxButton>
        </template>
      </GxAlert>

      <BlockedBanner
        v-for="schedule in blockedSchedules"
        :key="schedule.id"
        :schedule="schedule"
        @see-dead-letters="(s) => goToJobs(s, 'discarded')"
        @release="(s) => (releaseTarget = s)"
      />

      <GxAlert v-if="queues.error && !queues.data" type="error" data-test="jobs-queues-error">
        {{ queues.error }}
        <template #action>
          <GxButton size="sm" @click="refreshCore">{{ t('jobs.retry') }}</GxButton>
        </template>
      </GxAlert>
      <section v-else class="space-y-2">
        <div class="flex flex-wrap items-end justify-between gap-2" data-test="jobs-queues-header">
          <div class="min-w-0">
            <h2 class="text-body font-semibold text-heading">{{ t('jobs.queuesSectionTitle') }}</h2>
            <p class="text-caption text-fg-muted">{{ t('jobs.queuesSectionHint') }}</p>
          </div>
          <div v-if="filters.queue" class="flex items-center gap-2 text-caption" data-test="jobs-queues-selected">
            <span class="text-brand-700">{{ t('jobs.queuesSelectedHint', { queue: formatQueueLabel(filters.queue, t) }) }}</span>
            <GxButton size="sm" variant="text" data-test="jobs-queues-clear" @click="clearQueueFilter">
              {{ t('jobs.queuesClearFilter') }}
            </GxButton>
          </div>
        </div>
        <BulkheadCards
          :queues="queues.data ?? []"
          :schedules="schedules.data ?? []"
          :selected-queue="filters.queue"
          @pause="(q) => (pauseTarget = q)"
          @resume="(q) => (resumeTarget = q)"
          @select="toggleQueueFilter"
        />
      </section>

      <div class="flex flex-wrap items-end justify-between gap-3 border-b border-border">
        <div role="tablist" class="gx-tabs !border-b-0" :aria-label="t('nav.jobs')" data-test="jobs-tabs">
          <button
            type="button"
            role="tab"
            :aria-selected="activeTab === 'schedules'"
            :class="['gx-tab inline-flex items-center gap-1.5 transition-colors', activeTab === 'schedules' && 'is-selected']"
            data-test="jobs-tab-schedules"
            @click="selectTab('schedules')"
          >
            <span>{{ t('jobs.tabSchedules') }}</span>
            <span class="text-caption tabular-nums text-fg-muted">({{ schedules.data?.length ?? 0 }})</span>
          </button>
          <button
            type="button"
            role="tab"
            :aria-selected="activeTab === 'jobs'"
            :class="['gx-tab inline-flex items-center gap-1.5 transition-colors', activeTab === 'jobs' && 'is-selected']"
            data-test="jobs-tab-jobs"
            @click="selectTab('jobs')"
          >
            <span>{{ t('jobs.tabJobs') }}</span>
            <GxTag v-if="deadTotal > 0" tone="danger" data-test="jobs-dead-chip">{{ t('jobs.deadChip', { n: deadTotal }) }}</GxTag>
            <span v-else class="text-caption tabular-nums text-fg-muted">0</span>
          </button>
        </div>
        <span class="pb-2 text-caption text-fg-muted max-sm:hidden">{{ t('jobs.retentionNote') }}</span>
      </div>

      <SchedulesTab
        v-if="activeTab === 'schedules'"
        :schedules="visibleSchedules"
        :selected-queue="filters.queue"
        :loading="schedules.loading && !schedules.data"
        :error="schedules.error"
        @retry="refreshCore"
        @trigger="(s) => (triggerTarget = s)"
        @backfill="(s) => (backfillTarget = s)"
        @edit="(s) => (editTarget = s)"
        @release="(s) => (releaseTarget = s)"
        @see-jobs="(s) => goToJobs(s, '')"
        @select-queue="toggleQueueFilter"
        @clear-queue="clearQueueFilter"
        @view-queue-jobs="goToQueueJobs"
      />

      <JobsTab
        v-else
        :items="page.data?.items ?? []"
        :loading="page.loading"
        :error="page.error"
        :queues="queues.data ?? []"
        :schedules="schedules.data ?? []"
        :filters="filters"
        :counts="stateTotals"
        :cursor-index="cursorIndex"
        :next-cursor="page.data?.next_cursor ?? ''"
        :cursor="cursor"
        @update:filters="setFilters"
        @prev="prevPage"
        @next="nextPage"
        @refetch="refreshJobs(true)"
        @open="openDetail"
        @retry="retryRow"
        @cancel="cancelRow"
      />
    </template>

    <GxModal :show="infoOpen" :title="t('jobs.introTitle')" @close="infoOpen = false">
      <div class="space-y-3 text-body text-ink-600" data-test="jobs-info-dialog">
        <p>{{ t('jobs.intro') }}</p>
      </div>
    </GxModal>

    <EditScheduleDrawer
      :show="editTarget !== null"
      :schedule="editTarget"
      :queues="queues.data ?? []"
      @close="editTarget = null"
      @saved="onScheduleSaved"
    />

    <BackfillDrawer :show="backfillTarget !== null" :schedule="backfillTarget" @close="backfillTarget = null" @submitted="onBackfillSubmitted" />

    <JobDetailDrawer :show="detailJob !== null" :job="detailJob" :gone="detailGone" @close="closeDetail" @changed="onJobChanged" />

    <GxConfirmDialog
      :show="triggerTarget !== null"
      :title="triggerTarget ? t('jobs.triggerTitle', { id: formatScheduleLabel(triggerTarget.id, t) }) : ''"
      :message="triggerTarget ? t('jobs.triggerMessage', { id: formatScheduleLabel(triggerTarget.id, t) }) : ''"
      data-test="jobs-trigger-confirm"
      @confirm="confirmTrigger"
      @cancel="triggerTarget = null"
    />

    <GxConfirmDialog
      :show="releaseTarget !== null"
      :title="t('jobs.releaseBlockTitle')"
      :message="releaseTarget ? t('jobs.releaseBlockMessage', { id: formatScheduleLabel(releaseTarget.id, t) }) : ''"
      danger
      data-test="jobs-release-confirm"
      @confirm="confirmRelease"
      @cancel="releaseTarget = null"
    />

    <GxConfirmDialog
      :show="pauseTarget !== null"
      :title="pauseTarget ? t('jobs.bulkheadPauseTitle', { name: formatQueueLabel(pauseTarget.name, t) }) : ''"
      :message="pauseTarget ? t('jobs.bulkheadPauseMessage', { name: formatQueueLabel(pauseTarget.name, t), count: affectedOf(pauseTarget).length }) : ''"
      :danger="pauseTarget?.name === 'default'"
      data-test="jobs-pause-confirm"
      @confirm="confirmPause"
      @cancel="pauseTarget = null"
    >
      <div v-if="pauseTarget" class="space-y-2">
        <GxAlert v-if="pauseTarget.name === 'default'" type="error" data-test="jobs-pause-danger">{{ t('jobs.bulkheadPauseDanger') }}</GxAlert>
        <div v-if="affectedOf(pauseTarget).length" class="space-y-1" data-test="jobs-pause-affected">
          <ul class="space-y-0.5">
            <li v-for="id in affectedOf(pauseTarget)" :key="id" class="text-caption text-fg">
              <span>{{ scheduleTitleOf(id) }}</span>
              <span v-if="scheduleTitleOf(id) !== id" class="ml-1 font-mono text-fg-muted">({{ id }})</span>
            </li>
          </ul>
        </div>
        <p v-else class="text-caption text-fg-muted">{{ t('jobs.bulkheadNoAffected') }}</p>
      </div>
    </GxConfirmDialog>

    <GxConfirmDialog
      :show="resumeTarget !== null"
      :title="resumeTarget ? t('jobs.bulkheadResumeTitle', { name: formatQueueLabel(resumeTarget.name, t) }) : ''"
      :message="resumeTarget ? t('jobs.bulkheadResumeMessage', { name: formatQueueLabel(resumeTarget.name, t) }) : ''"
      data-test="jobs-resume-confirm"
      @confirm="confirmResume"
      @cancel="resumeTarget = null"
    />
  </Page>
</template>

<script setup lang="ts">
import axios from 'axios'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import {
  listJobItems,
  listJobQueues,
  listJobSchedules,
  pauseJobQueue,
  resumeJobQueue,
  retryBlockedJobSchedule,
  retryJobItem,
  cancelJobItem,
  triggerJobSchedule,
  JOB_STATES,
  type JobFilter,
  type JobItem,
  type JobPage,
  type JobQueue,
  type JobSchedule,
  type JobState
} from '@/api/jobs'
import { GxAlert, GxButton, GxConfirmDialog, GxEmptyState, GxModal, GxSpinner, GxTag, useToast } from '@/components/base'
import { Page, PageHeader } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { usePolling } from '@/composables/usePolling'
import { loaded, staleOf as staleOfLoaded, type Loaded } from './ops/loaded'
import BackfillDrawer from './jobs/BackfillDrawer.vue'
import BlockedBanner from './jobs/BlockedBanner.vue'
import BulkheadCards from './jobs/BulkheadCards.vue'
import EditScheduleDrawer from './jobs/EditScheduleDrawer.vue'
import JobDetailDrawer from './jobs/JobDetailDrawer.vue'
import JobsTab from './jobs/JobsTab.vue'
import SchedulesTab from './jobs/SchedulesTab.vue'
import { emptyFilters, formatQueueLabel, formatScheduleLabel, knownScheduleMeta, type JobFilters } from './jobs/model'

/**
 * 后台任务与调度：三条舱壁的并发与暂停、定时调度的节奏/补全策略/水位、作业明细与死信重放。
 * 只读为主，写操作都是运维动作（触发 / 回填 / 编辑 / 暂停 / 重试 / 取消 / 解除卡停）。
 *
 * 轮询 15s：队列与调度始终刷新（卡停告警与舱壁必须新鲜），/items 页在抽屉打开或不在 HEAD 时不覆写
 * （否则正在看的死信会被翻页/编辑动作顶掉）。HTTP 503 是整页降级：队列子系统没启用或没起来。
 */
const { t } = useI18n()
const toast = useToast()
const route = useRoute()
const router = useRouter()

const POLL_MS = 15_000
const PAGE_SIZE = 20

type JobsTabKey = 'schedules' | 'jobs'

const clock = (): string => new Date().toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' })
const one = (v: unknown): string => (Array.isArray(v) ? String(v[0] ?? '') : typeof v === 'string' ? v : '')

const activeTab = ref<JobsTabKey>(one(route.query.tab) === 'jobs' ? 'jobs' : 'schedules')
const autoRefresh = ref(true)
const manualRefreshing = ref(false)
const updatedAt = ref('')
const disabled = ref(false)
const infoOpen = ref(false)

const queues = reactive(loaded<JobQueue[]>())
const schedules = reactive(loaded<JobSchedule[]>())
const page = reactive(loaded<JobPage>())

const filters = ref<JobFilters>({
  state: JOB_STATES.includes(one(route.query.state) as JobState) ? (one(route.query.state) as JobState) : '',
  queue: one(route.query.queue),
  kind: one(route.query.kind),
  schedule: one(route.query.schedule),
  tag: one(route.query.tag)
})

const cursorStack = ref<Array<string | null>>([null])
const cursorIndex = ref(0)
const cursor = computed(() => cursorStack.value[cursorIndex.value] ?? null)

const editTarget = ref<JobSchedule | null>(null)
const backfillTarget = ref<JobSchedule | null>(null)
const detailJob = ref<JobItem | null>(null)
const detailGone = ref(false)
const triggerTarget = ref<JobSchedule | null>(null)
const releaseTarget = ref<JobSchedule | null>(null)
const pauseTarget = ref<JobQueue | null>(null)
const resumeTarget = ref<JobQueue | null>(null)

/** 抽屉打开时不覆写 /items：正在读的错误栈不该被一次轮询换成别的页或别的状态。 */
const drawerOpen = computed(() => editTarget.value !== null || backfillTarget.value !== null || detailJob.value !== null)

const blockedSchedules = computed(() => (schedules.data ?? []).filter((s) => s.last_status === 'blocked'))
const visibleSchedules = computed(() => {
  const list = schedules.data ?? []
  return filters.value.queue ? list.filter((s) => s.queue === filters.value.queue) : list
})
const scheduleTitleOf = (id: string): string => {
  const meta = knownScheduleMeta(id)
  return meta ? t(meta.titleKey) : id
}

/** 各状态计数来自 GET /queues 的全平台聚合，不是当前页 —— 死信 chip 与 chip 计数都用它。 */
const stateTotals = computed<Record<string, number>>(() => {
  const totals: Record<string, number> = {}
  for (const queue of queues.data ?? []) {
    for (const [state, n] of Object.entries(queue.state_counts ?? {})) totals[state] = (totals[state] ?? 0) + n
  }
  return totals
})
const deadTotal = computed(() => stateTotals.value.discarded ?? 0)

const stale = (time: string): string => t('jobs.stale', { time })
const staleText = computed(
  () => staleOfLoaded(queues, stale) || staleOfLoaded(schedules, stale) || staleOfLoaded(page, stale)
)

/** 一次读：失败时保留上一次的数据（只标记 stale），503 整页降级。返回是否成功。 */
async function read<T>(state: Loaded<T>, fetch: (signal: AbortSignal) => Promise<T>): Promise<boolean> {
  state.controller?.abort()
  const mine = (state.controller = new AbortController())
  state.loading = true
  try {
    const data = await fetch(mine.signal)
    if (mine.signal.aborted) return true
    ;(state as Loaded<unknown>).data = data
    state.error = ''
    state.at = clock()
    return true
  } catch (err) {
    if (mine.signal.aborted || axios.isCancel(err)) return true
    if ((err as { status?: number } | null)?.status === 503) disabled.value = true
    state.error = errorMessage(err, t('house.list.loadFailed'))
    return false
  } finally {
    if (!mine.signal.aborted) state.loading = false
  }
}

const filterQuery = (): JobFilter => ({
  state: filters.value.state || undefined,
  queue: filters.value.queue || undefined,
  kind: filters.value.kind || undefined,
  schedule: filters.value.schedule || undefined,
  tag: filters.value.tag || undefined,
  limit: PAGE_SIZE,
  cursor: cursor.value ?? undefined
})

async function refreshCore(): Promise<boolean> {
  const results = await Promise.all([read(queues, (signal) => listJobQueues(signal)), read(schedules, (signal) => listJobSchedules(signal))])
  return results.every(Boolean)
}

/** force：用户动作后的刷新（重试/取消），即便抽屉开着也要换掉这条作业的状态。 */
async function refreshJobs(force = false): Promise<boolean> {
  if (!force && (drawerOpen.value || cursorIndex.value > 0)) return true
  return read(page, (signal) => listJobItems(filterQuery(), signal))
}

async function refreshLive(): Promise<boolean> {
  const [coreOk, jobsOk] = await Promise.all([refreshCore(), refreshJobs()])
  if (coreOk && jobsOk) updatedAt.value = clock()
  return coreOk && jobsOk
}

async function manualReload(): Promise<void> {
  if (manualRefreshing.value) return
  manualRefreshing.value = true
  try {
    await refreshLive()
  } finally {
    manualRefreshing.value = false
  }
}

async function probe(): Promise<void> {
  disabled.value = false
  await refreshLive()
}

// 子系统被判定为未启用时，已经打开的抽屉也要收起来：里面全是写操作。
watch(disabled, (off) => {
  if (!off) return
  editTarget.value = null
  backfillTarget.value = null
  detailJob.value = null
  triggerTarget.value = null
  releaseTarget.value = null
  pauseTarget.value = null
  resumeTarget.value = null
})

onMounted(() => {
  void refreshLive()
})

usePolling(async () => {
  if (!autoRefresh.value) return true
  return await refreshLive()
}, POLL_MS)

/* ---- 筛选与 URL（?tab= / ?schedule= / ?state= …）---- */

function replaceQuery(patch: Record<string, string>): void {
  const query: Record<string, string | string[]> = {}
  for (const [key, value] of Object.entries(route.query)) if (typeof value === 'string') query[key] = value
  for (const [key, value] of Object.entries(patch)) {
    if (value) query[key] = value
    else delete query[key]
  }
  void router.replace({ query })
}

function selectTab(key: JobsTabKey): void {
  activeTab.value = key
  replaceQuery({ tab: key === 'schedules' ? '' : key })
}

function resetCursors(): void {
  cursorStack.value = [null]
  cursorIndex.value = 0
}

function setFilters(next: JobFilters): void {
  filters.value = next
  resetCursors()
  void refreshJobs()
  replaceQuery({
    state: next.state,
    queue: next.queue,
    kind: next.kind,
    schedule: next.schedule,
    tag: next.tag
  })
}

function toggleQueueFilter(queueName: string): void {
  const next = filters.value.queue === queueName ? '' : queueName
  setFilters({ ...filters.value, queue: next })
}

function clearQueueFilter(): void {
  setFilters({ ...filters.value, queue: '' })
}

/** 从队列提示跳转到「作业明细与死信」并按该队列预筛。 */
function goToQueueJobs(queueName: string): void {
  filters.value = { ...emptyFilters(), queue: queueName }
  activeTab.value = 'jobs'
  resetCursors()
  replaceQuery({ tab: 'jobs', queue: queueName, state: '', kind: '', schedule: '', tag: '' })
  void refreshJobs(true)
}

/** 卡停告警 / 调度行的「作业」：切到作业 Tab 并按调度（可含状态）预筛。 */
function goToJobs(schedule: JobSchedule, state: JobState | ''): void {
  filters.value = { ...emptyFilters(), schedule: schedule.id, state }
  activeTab.value = 'jobs'
  resetCursors()
  replaceQuery({ tab: 'jobs', schedule: schedule.id, state })
  void refreshJobs(true)
}

function nextPage(): void {
  const next = page.data?.next_cursor
  if (!next) return
  cursorStack.value = [...cursorStack.value.slice(0, cursorIndex.value + 1), next]
  cursorIndex.value += 1
  void refreshJobs(true)
}

function prevPage(): void {
  if (cursorIndex.value === 0) return
  cursorIndex.value -= 1
  void refreshJobs(true)
}

/* ---- 写操作 ---- */

function affectedOf(queue: JobQueue): string[] {
  return (schedules.data ?? []).filter((s) => s.queue === queue.name).map((s) => s.id)
}

async function confirmPause(): Promise<void> {
  const queue = pauseTarget.value
  pauseTarget.value = null
  if (!queue) return
  try {
    await pauseJobQueue(queue.name)
    toast.success(t('jobs.bulkheadPausedDone', { name: queue.name }))
    await refreshCore()
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

async function confirmResume(): Promise<void> {
  const queue = resumeTarget.value
  resumeTarget.value = null
  if (!queue) return
  try {
    await resumeJobQueue(queue.name)
    toast.success(t('jobs.bulkheadResumedDone', { name: queue.name }))
    await refreshCore()
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

async function confirmTrigger(): Promise<void> {
  const schedule = triggerTarget.value
  triggerTarget.value = null
  if (!schedule) return
  try {
    const n = await triggerJobSchedule(schedule.id)
    toast.success(t('jobs.triggerDone', { n }))
    await Promise.all([refreshCore(), refreshJobs(true)])
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

async function confirmRelease(): Promise<void> {
  const schedule = releaseTarget.value
  releaseTarget.value = null
  if (!schedule) return
  try {
    await retryBlockedJobSchedule(schedule.id)
    toast.success(t('jobs.releaseBlockedDone'))
    await Promise.all([refreshCore(), refreshJobs(true)])
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

function onScheduleSaved(): void {
  editTarget.value = null
  void Promise.all([refreshCore(), refreshJobs(true)])
}

function onBackfillSubmitted(): void {
  backfillTarget.value = null
  if (cursorIndex.value === 0) void refreshJobs(true)
}

function openDetail(job: JobItem): void {
  detailJob.value = job
  detailGone.value = false
}

function closeDetail(): void {
  detailJob.value = null
  detailGone.value = false
}

/** 抽屉里重试 / 取消后：重读本页，并把这条作业重新找出来（找不到就保留最后已知状态）。 */
async function onJobChanged(): Promise<void> {
  await refreshJobs(true)
  const id = detailJob.value?.id
  if (id == null) return
  const found = (page.data?.items ?? []).find((job) => job.id === id)
  if (found) {
    detailJob.value = found
    detailGone.value = false
  } else {
    detailGone.value = true
  }
}

async function retryRow(job: JobItem): Promise<void> {
  try {
    await retryJobItem(job.id)
    toast.success(t('jobs.detailRetryDone', { id: job.id }))
    await refreshJobs(true)
  } catch (err) {
    toast.error(errorMessage(err))
  }
}

async function cancelRow(job: JobItem): Promise<void> {
  try {
    await cancelJobItem(job.id)
    toast.success(t('jobs.detailCancelDone', { id: job.id }))
    await refreshJobs(true)
  } catch (err) {
    toast.error(errorMessage(err))
  }
}
</script>

<style scoped>
.jobs-refresh-pill {
  display: inline-flex;
  align-items: stretch;
  height: var(--control-height);
  padding: 2px;
  border-radius: var(--border-radius);
  background: var(--segmented-track-bg);
}

.jobs-refresh-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0 9px;
  border-radius: var(--border-radius-sm);
  font-size: var(--font-size);
  line-height: calc(var(--control-height) - 4px);
  color: var(--color-text-secondary);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background-color 0.14s ease,
    color 0.14s ease,
    box-shadow 0.14s ease;
}

.jobs-refresh-toggle:hover:not(.is-active) {
  color: var(--color-text);
  background: var(--segmented-item-hover-bg);
}

.jobs-refresh-toggle.is-active {
  color: var(--color-text);
  background: var(--segmented-item-selected-bg);
  box-shadow: var(--box-shadow-tertiary);
}

.jobs-refresh-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(var(--control-height) - 4px);
  border-radius: var(--border-radius-sm);
  color: var(--icon);
  cursor: pointer;
  transition:
    background-color 0.14s ease,
    color 0.14s ease,
    box-shadow 0.14s ease;
}

.jobs-refresh-btn:hover:not(:disabled) {
  color: var(--color-text);
  background: var(--segmented-item-selected-bg);
  box-shadow: var(--box-shadow-tertiary);
}

.jobs-refresh-btn:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}
</style>
