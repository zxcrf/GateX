/**
 * 后台任务与调度 API（平台运维，docs/gatex/design/job-queue.md §8.1）：
 * /api/v1/gatex/admin/jobs/*（backend/internal/gatex/httpapi/handlers_jobs.go）。
 * 只读 GET 带 AbortSignal；写操作无 signal（一次点击一个请求）。
 */
import { http } from './http'

const J = '/gatex/admin/jobs'

/** River 的作业状态，与后端 jobStates 词汇表一致。 */
export const JOB_STATES = ['available', 'cancelled', 'completed', 'discarded', 'pending', 'retryable', 'running', 'scheduled'] as const
export type JobState = (typeof JOB_STATES)[number]

/** 调度节奏：interval 与 cron 互斥。 */
export type ScheduleType = 'interval' | 'cron'

export const CATCHUP_POLICIES = ['skip', 'latest_only', 'newest_first', 'oldest_first'] as const
export type CatchupPolicy = (typeof CATCHUP_POLICIES)[number]

export type BackfillOrder = 'oldest_first' | 'newest_first'

/** 已配置的舱壁（bulkhead）及其暂停态与各状态计数。 */
export interface JobQueue {
  name: string
  max_workers: number
  paused: boolean
  paused_at: string | null
  state_counts: Record<string, number>
}

/** 单次失败尝试及其时间（#172 契约：空时为 []，不是 null）。 */
export interface JobAttemptError {
  attempt: number
  at: string
  error: string
}

/** 只读窗口身份：仅 kind === 'gatex_schedule_window' 且 schedule_id 非空时出现。 */
export interface JobWindow {
  schedule_id: string
  job_kind: string
  start: string
  end: string
  manual: boolean
}

export interface JobItem {
  id: number
  kind: string
  queue: string
  state: JobState
  priority: number
  attempt: number
  max_attempts: number
  created_at: string
  scheduled_at: string
  finalized_at: string | null
  errors: string[]
  error_entries: JobAttemptError[]
  tags: string[]
  unique: boolean
  window?: JobWindow
}

export interface JobPage {
  items: JobItem[]
  /** 空串即末页（后端只在整页填满时给游标）。 */
  next_cursor: string
}

export interface JobFilter {
  queue?: string
  kind?: string
  state?: JobState | ''
  tag?: string
  /** 调度穿透过滤：后端换算成 jobs.ScheduleTag(id)。 */
  schedule?: string
  limit?: number
  cursor?: string
}

export interface JobSchedule {
  id: string
  kind: string
  queue: string
  schedule_type: ScheduleType
  interval_seconds: number
  cron?: string
  timezone: string
  catchup_policy: CatchupPolicy
  misfire_grace_seconds: number
  max_catchup_windows: number
  max_catchup_age_seconds: number
  timeout_seconds: number
  enabled: boolean
  config_overridden: boolean
  next_run_at: string
  lag_seconds: number
  last_dispatched_window: string | null
  last_completed_window: string | null
  last_started_at: string | null
  last_finished_at: string | null
  last_status: 'idle' | 'running' | 'succeeded' | 'failed' | 'blocked'
  last_error: string
  last_warning: string
  last_duration_ms: number
  consecutive_failures: number
}

/** 仅发送脏字段（Diff-only PUT）；空对象会被后端 400 拒绝，前端据此禁用保存。 */
export interface ScheduleUpdate {
  enabled?: boolean
  queue?: string
  every_seconds?: number
  cron?: string
  timezone?: string
  catchup_policy?: CatchupPolicy
  misfire_grace_seconds?: number
  max_catchup_windows?: number
  max_catchup_age_seconds?: number
  timeout_seconds?: number
}

const clean = (p: object): Record<string, unknown> =>
  Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined && v !== null && v !== ''))

export async function listJobQueues(signal?: AbortSignal): Promise<JobQueue[]> {
  return (await http.get<JobQueue[]>(`${J}/queues`, { signal })).data
}

export async function pauseJobQueue(name: string): Promise<void> {
  await http.post(`${J}/queues/${encodeURIComponent(name)}/pause`)
}

export async function resumeJobQueue(name: string): Promise<void> {
  await http.post(`${J}/queues/${encodeURIComponent(name)}/resume`)
}

export async function listJobItems(filter: JobFilter = {}, signal?: AbortSignal): Promise<JobPage> {
  const params = clean({
    queue: filter.queue,
    kind: filter.kind,
    state: filter.state || undefined,
    tag: filter.tag,
    schedule: filter.schedule,
    limit: filter.limit,
    cursor: filter.cursor
  })
  return (await http.get<JobPage>(`${J}/items`, { params, signal })).data
}

export async function retryJobItem(id: number): Promise<void> {
  await http.post(`${J}/items/${id}/retry`)
}

export async function cancelJobItem(id: number): Promise<void> {
  await http.post(`${J}/items/${id}/cancel`)
}

export async function listJobSchedules(signal?: AbortSignal): Promise<JobSchedule[]> {
  return (await http.get<JobSchedule[]>(`${J}/schedules`, { signal })).data
}

export async function updateJobSchedule(id: string, body: ScheduleUpdate): Promise<JobSchedule> {
  return (await http.put<JobSchedule>(`${J}/schedules/${encodeURIComponent(id)}`, body)).data
}

export async function triggerJobSchedule(id: string): Promise<number> {
  return (await http.post<{ schedule_id: string; inserted: number }>(`${J}/schedules/${encodeURIComponent(id)}/trigger`)).data.inserted
}

export async function backfillJobSchedule(id: string, start: string, end: string, order: BackfillOrder): Promise<number> {
  return (
    await http.post<{ schedule_id: string; inserted: number }>(`${J}/schedules/${encodeURIComponent(id)}/backfill`, { start, end, order })
  ).data.inserted
}

export async function retryBlockedJobSchedule(id: string): Promise<number> {
  return (await http.post<{ schedule_id: string; job_id: number }>(`${J}/schedules/${encodeURIComponent(id)}/retry-blocked`)).data.job_id
}
