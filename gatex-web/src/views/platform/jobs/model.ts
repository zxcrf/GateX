/**
 * 后台任务与调度页的纯函数：排序、Diff-only PUT 请求体、回填窗口预估、筛选计数口径与小格式化。
 * 不 import Vue —— 表格、抽屉与后续单测共用同一套取值口径（docs/gatex/design/job-queue.md §5、§8.1）。
 */
import type { CatchupPolicy, JobSchedule, JobState, ScheduleType, ScheduleUpdate } from '@/api/jobs'

/** 作业明细的筛选；每项为空串即不过滤（state 为 '' 表示全部状态）。 */
export interface JobFilters {
  state: JobState | ''
  queue: string
  kind: string
  schedule: string
  tag: string
}

export const emptyFilters = (): JobFilters => ({ state: '', queue: '', kind: '', schedule: '', tag: '' })

/** 编辑抽屉的表单草稿：数字字段保留输入框里的字符串，提交时按策略下限收敛（见 scheduleDiff）。 */
export interface ScheduleDraft {
  enabled: boolean
  queue: string
  schedule_type: ScheduleType
  every_seconds: string
  cron: string
  timezone: string
  catchup_policy: CatchupPolicy
  misfire_grace_seconds: string
  max_catchup_windows: string
  max_catchup_age_seconds: string
  timeout_seconds: string
}

export function draftOf(s: JobSchedule): ScheduleDraft {
  return {
    enabled: s.enabled,
    queue: s.queue,
    schedule_type: s.schedule_type,
    every_seconds: String(s.interval_seconds > 0 ? s.interval_seconds : 60),
    cron: s.cron || '0 * * * *',
    timezone: s.timezone || 'Asia/Shanghai',
    catchup_policy: s.catchup_policy,
    misfire_grace_seconds: String(s.misfire_grace_seconds),
    max_catchup_windows: String(s.max_catchup_windows),
    max_catchup_age_seconds: String(s.max_catchup_age_seconds),
    timeout_seconds: String(s.timeout_seconds)
  }
}

const int = (v: string | number, min: number, fallback: number): number => {
  const n = Number.parseInt(String(v), 10)
  return Math.max(min, Number.isFinite(n) ? n : fallback)
}

/**
 * 只发脏字段的 PUT 请求体（空对象会被后端 400，前端据此禁用保存）。
 * 节奏互斥：切到 interval 只发 every_seconds，切到 cron 只发 cron（时区另算）。
 */
export function scheduleDiff(orig: JobSchedule, draft: ScheduleDraft): ScheduleUpdate {
  const diff: ScheduleUpdate = {}
  if (draft.enabled !== orig.enabled) diff.enabled = draft.enabled
  if (draft.queue !== orig.queue) diff.queue = draft.queue
  if (draft.schedule_type === 'interval') {
    const every = int(draft.every_seconds, 1, 1)
    if (orig.schedule_type !== 'interval' || every !== orig.interval_seconds) diff.every_seconds = every
  } else {
    const cron = String(draft.cron).trim()
    if (orig.schedule_type !== 'cron' || cron !== (orig.cron ?? '')) diff.cron = cron
  }
  const timezone = String(draft.timezone).trim()
  if (timezone !== orig.timezone) diff.timezone = timezone
  if (draft.catchup_policy !== orig.catchup_policy) diff.catchup_policy = draft.catchup_policy
  if (draft.catchup_policy === 'skip') {
    const grace = int(draft.misfire_grace_seconds, 0, 0)
    if (grace !== orig.misfire_grace_seconds) diff.misfire_grace_seconds = grace
  } else if (draft.catchup_policy === 'newest_first') {
    const windows = int(draft.max_catchup_windows, 1, 1)
    if (windows !== orig.max_catchup_windows) diff.max_catchup_windows = windows
  } else if (draft.catchup_policy === 'oldest_first') {
    const age = int(draft.max_catchup_age_seconds, 0, 0)
    if (age !== orig.max_catchup_age_seconds) diff.max_catchup_age_seconds = age
  }
  const timeout = int(draft.timeout_seconds, 1, 1)
  if (timeout !== orig.timeout_seconds) diff.timeout_seconds = timeout
  return diff
}

const STATUS_RANK: Record<string, number> = { blocked: 0, failed: 1 }

/** 卡停在前、失败其次，再按滞后降序，同档按 id：一眼看到需要人处理的那条。 */
export function sortSchedules(list: JobSchedule[]): JobSchedule[] {
  const rank = (s: JobSchedule): number => STATUS_RANK[s.last_status] ?? 2
  return [...list].sort((a, b) => rank(a) - rank(b) || (b.lag_seconds ?? 0) - (a.lag_seconds ?? 0) || a.id.localeCompare(b.id))
}

/** 已派发水位领先已完成水位：有一次窗口还在飞（oldest_first 串行链的常态）。 */
export function isInFlight(s: JobSchedule): boolean {
  if (!s.last_dispatched_window) return false
  if (!s.last_completed_window) return true
  return Date.parse(s.last_dispatched_window) > Date.parse(s.last_completed_window)
}

/**
 * 回填窗口数预估（提交前提示，不是后端真值）：interval 用周期；cron 按分钟字段近似。
 * shortcut: 只认“星号步长”（分钟字段）、固定分钟（1h）、固定分+时（1d），其余按 1h —— 多值列表与复杂 cron 会估偏。
 */
export function estimateWindows(schedule: JobSchedule | null, startISO: string, endISO: string): number {
  if (!schedule) return 0
  const start = Date.parse(startISO)
  const end = Date.parse(endISO)
  if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) return 0
  const step =
    schedule.schedule_type === 'interval' && schedule.interval_seconds > 0
      ? schedule.interval_seconds
      : cronStepSeconds(schedule.cron ?? '')
  return Math.ceil((end - start) / 1000 / Math.max(1, step))
}

function cronStepSeconds(cron: string): number {
  const parts = cron.trim().split(/\s+/)
  if (parts.length !== 5) return 3600
  const [minute, hour] = parts
  const step = /^\*\/(\d+)$/.exec(minute)
  if (step) return Math.max(60, Number(step[1]) * 60)
  if (/^\d+$/.test(minute) && hour === '*') return 3600
  if (/^\d+$/.test(minute) && /^\d+$/.test(hour)) return 86400
  return 3600
}

/** 状态计数只在没有收窄筛选时展示：数来自 GET /queues 的全平台聚合，不是当前页。 */
export function showsGlobalCounts(filter: Pick<JobFilters, 'schedule' | 'queue' | 'kind' | 'tag'>): boolean {
  return !filter.schedule && !filter.queue && !filter.kind && !filter.tag.trim()
}

/** 已知队列/调度任务的中文元信息（标题键 + 说明键）。 */
export interface NamedMeta {
  titleKey: string
  descKey: string
}

const KNOWN_QUEUES: Record<string, NamedMeta> = {
  default: { titleKey: 'jobs.knownQueueDefaultTitle', descKey: 'jobs.knownQueueDefaultDesc' },
  maintenance: { titleKey: 'jobs.knownQueueMaintenanceTitle', descKey: 'jobs.knownQueueMaintenanceDesc' },
  catchup: { titleKey: 'jobs.knownQueueCatchupTitle', descKey: 'jobs.knownQueueCatchupDesc' }
}

/** 已登记的执行队列中文元信息；未知队列返回 null（不编造说明）。 */
export function knownQueueMeta(name: string): NamedMeta | null {
  return KNOWN_QUEUES[name] ?? null
}

const KNOWN_SCHEDULE_META: Record<string, NamedMeta> = {
  'subplans.downgrade': {
    titleKey: 'jobs.knownScheduleSubplansTitle',
    descKey: 'jobs.knownScheduleSubplansDesc'
  },
  'reqlog.retention': {
    titleKey: 'jobs.knownScheduleRetentionTitle',
    descKey: 'jobs.knownScheduleRetentionDesc'
  },
  'usage.rollup.hourly': {
    titleKey: 'jobs.knownScheduleUsageHourlyTitle',
    descKey: 'jobs.knownScheduleUsageHourlyDesc'
  },
  'usage.rollup.daily_reconcile': {
    titleKey: 'jobs.knownScheduleUsageDailyTitle',
    descKey: 'jobs.knownScheduleUsageDailyDesc'
  }
}

/** 已登记的 schedule 中文元信息；未知 id 返回 null（不编造说明）。 */
export function knownScheduleMeta(id: string): NamedMeta | null {
  return KNOWN_SCHEDULE_META[id] ?? null
}

/** 已登记的 schedule 的中文注释键；未知 id 返回空串（表格里原样显示 id，不编造说明）。 */
export function knownScheduleLabelKey(id: string): string {
  return knownScheduleMeta(id)?.descKey ?? ''
}

const KNOWN_KINDS: Record<string, string> = {
  gatex_schedule_window: 'jobs.knownKindScheduleWindow',
  'reqlog.retention.poll': 'jobs.knownKindRetentionPoll',
  gatex_projection: 'jobs.knownKindProjection'
}

/** 已登记的作业类型中文标题键；未知 kind 返回空串。 */
export function knownKindLabelKey(kind: string): string {
  return KNOWN_KINDS[kind] ?? knownScheduleMeta(kind)?.titleKey ?? ''
}

type Translator = (key: string) => string

/** 友好队列名称：`常规任务队列 (default)`；未知队列原样返回。 */
export function formatQueueLabel(name: string, t: Translator): string {
  const meta = knownQueueMeta(name)
  return meta ? `${t(meta.titleKey)} (${name})` : name
}

/** 友好调度名称：`成员套餐到期降级 (subplans.downgrade)`；未知调度原样返回。 */
export function formatScheduleLabel(id: string, t: Translator): string {
  const meta = knownScheduleMeta(id)
  return meta ? `${t(meta.titleKey)} (${id})` : id
}

/** 友好作业类型名称：`定时调度窗口作业 (gatex_schedule_window)`；未知类型原样返回。 */
export function formatKindLabel(kind: string, t: Translator): string {
  const key = knownKindLabelKey(kind)
  return key ? `${t(key)} (${kind})` : kind
}

const pad2 = (n: number): string => String(n).padStart(2, '0')

/** `45s`、`12m 30s`、`3h 12m`、`2d 4h`：滞后秒数。 */
export function humanLag(seconds: number): string {
  const s = Math.max(0, Math.floor(Number.isFinite(seconds) ? seconds : 0))
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return s % 60 ? `${m}m ${s % 60}s` : `${m}m`
  const h = Math.floor(m / 60)
  if (h < 24) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`
  const d = Math.floor(h / 24)
  return h % 24 ? `${d}d ${h % 24}h` : `${d}d`
}

/** `320ms`、`1.4s`、`2m 5s`：单次执行耗时。 */
export function humanDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return '-'
  if (ms < 1000) return `${Math.round(ms)}ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.floor(ms / 60_000)}m ${Math.round((ms % 60_000) / 1000)}s`
}

/** `12-29 17:40`：表格里的紧凑时间；没有或解析不了时 `-` / 原样。 */
export function shortTime(iso: string | null | undefined): string {
  if (!iso) return '-'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}

/** 本地时间点的 RFC3339 表示（带本机偏移），回填的 start / end 用它提交。 */
export function toRfc3339(d: Date): string {
  const offset = -d.getTimezoneOffset()
  const sign = offset >= 0 ? '+' : '-'
  const abs = Math.abs(offset)
  return (
    `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}` +
    `T${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}` +
    `${sign}${pad2(Math.floor(abs / 60))}:${pad2(abs % 60)}`
  )
}

export type TagTone = 'neutral' | 'brand' | 'success' | 'warning' | 'danger'

const STATE_TONE: Record<string, TagTone> = {
  discarded: 'danger',
  cancelled: 'warning',
  cancelling: 'warning',
  retryable: 'warning',
  running: 'brand',
  available: 'brand',
  scheduled: 'neutral',
  completed: 'success',
  pending: 'neutral'
}

export function stateTone(state: JobState | string): TagTone {
  return STATE_TONE[state] ?? 'neutral'
}

const STATE_LABEL: Record<string, string> = {
  discarded: 'jobs.jobStateDiscarded',
  cancelled: 'jobs.jobStateCancelled',
  cancelling: 'jobs.jobStateCancelling',
  retryable: 'jobs.jobStateRetryable',
  running: 'jobs.jobStateRunning',
  available: 'jobs.jobStateAvailable',
  scheduled: 'jobs.jobStateScheduled',
  completed: 'jobs.jobStateCompleted',
  pending: 'jobs.jobStatePending'
}

export function stateLabelKey(state: JobState | string): string {
  return STATE_LABEL[state] ?? 'jobs.jobStatePending'
}

const STATUS_TONE: Record<string, TagTone> = {
  blocked: 'danger',
  failed: 'danger',
  running: 'brand',
  succeeded: 'success',
  idle: 'neutral'
}

const STATUS_LABEL: Record<string, string> = {
  blocked: 'jobs.statusBlocked',
  failed: 'jobs.statusFailed',
  running: 'jobs.statusRunning',
  succeeded: 'jobs.statusSucceeded',
  idle: 'jobs.statusIdle'
}

export function statusTone(status: JobSchedule['last_status']): TagTone {
  return STATUS_TONE[status] ?? 'neutral'
}

export function statusLabelKey(status: JobSchedule['last_status']): string {
  return STATUS_LABEL[status] ?? 'jobs.statusIdle'
}

const POLICY_LABEL: Record<string, string> = {
  skip: 'jobs.policySkip',
  latest_only: 'jobs.policyLatestOnly',
  newest_first: 'jobs.policyNewestFirst',
  oldest_first: 'jobs.policyOldestFirst'
}

/** 补全策略的中文标签键（附英文标识，便于和文档/日志对照）。 */
export function policyLabelKey(policy: CatchupPolicy): string {
  return POLICY_LABEL[policy] ?? 'jobs.policySkip'
}
