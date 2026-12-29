/**
 * Mock of the platform job queue API (/gatex/admin/jobs/*, backend/internal/gatex/httpapi/handlers_jobs.go):
 * three bulkheads, two schedules (one blocked oldest_first chain, one healthy cron) and a keyset-paged
 * journal of 28 jobs. Write endpoints mutate this state so a spec can assert both the request and its effect.
 */
import type { JobItem, JobPage, JobQueue, JobSchedule, JobState, ScheduleUpdate } from '../jobs'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface JobsCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string) => never
}

const MINUTE = 60_000
const HOUR = 60 * MINUTE
const iso = (msAgo: number): string => new Date(Date.now() - msAgo).toISOString()

/** States a job is retried / cancelled from (jobs.ScheduleService + the console's own predicates). */
const RETRYABLE: JobState[] = ['discarded', 'cancelled']
const CANCELLABLE: JobState[] = ['available', 'scheduled', 'retryable', 'running']

type JobWindow = NonNullable<JobItem['window']>

function job(id: number, over: Partial<JobItem> = {}): JobItem {
  return {
    id,
    kind: 'gatex_schedule_window',
    queue: 'default',
    state: 'completed',
    priority: 3,
    attempt: 1,
    max_attempts: 5,
    created_at: iso(id * 10 * MINUTE),
    scheduled_at: iso(id * 10 * MINUTE),
    finalized_at: iso(id * 10 * MINUTE - MINUTE),
    errors: [],
    error_entries: [],
    tags: [],
    unique: true,
    ...over
  }
}

function seedQueues(): JobQueue[] {
  return [
    {
      name: 'default',
      max_workers: 8,
      paused: false,
      paused_at: null,
      state_counts: { running: 2, available: 6, retryable: 1, scheduled: 3, discarded: 3, completed: 1280 }
    },
    { name: 'maintenance', max_workers: 2, paused: false, paused_at: null, state_counts: { available: 1, completed: 212 } },
    { name: 'catchup', max_workers: 2, paused: false, paused_at: null, state_counts: { completed: 96 } }
  ]
}

function seedSchedules(): JobSchedule[] {
  return [
    {
      id: 'subplans.downgrade',
      kind: 'gatex_subplans_downgrade',
      queue: 'default',
      schedule_type: 'interval',
      interval_seconds: 15,
      timezone: 'Asia/Shanghai',
      catchup_policy: 'oldest_first',
      misfire_grace_seconds: 60,
      max_catchup_windows: 30,
      max_catchup_age_seconds: 86_400,
      timeout_seconds: 120,
      enabled: true,
      config_overridden: false,
      next_run_at: iso(-15_000),
      lag_seconds: 3600,
      last_dispatched_window: iso(3 * HOUR),
      last_completed_window: iso(4 * HOUR),
      last_started_at: iso(3 * HOUR),
      last_finished_at: iso(3 * HOUR + MINUTE),
      last_status: 'blocked',
      last_error: 'job 28: dead letter after 5 attempts (panic: downgrade plan 42 has no target plan)',
      last_warning: '',
      last_duration_ms: 1234,
      consecutive_failures: 5
    },
    {
      id: 'reqlog.retention',
      kind: 'gatex_reqlog_retention',
      queue: 'catchup',
      schedule_type: 'cron',
      interval_seconds: 0,
      cron: '0 2 * * *',
      timezone: 'Asia/Shanghai',
      catchup_policy: 'skip',
      misfire_grace_seconds: 600,
      max_catchup_windows: 1,
      max_catchup_age_seconds: 0,
      timeout_seconds: 3600,
      enabled: true,
      config_overridden: false,
      next_run_at: iso(-6 * HOUR),
      lag_seconds: 0,
      last_dispatched_window: iso(6 * HOUR),
      last_completed_window: iso(6 * HOUR),
      last_started_at: iso(6 * HOUR),
      last_finished_at: iso(6 * HOUR - MINUTE),
      last_status: 'succeeded',
      last_error: '',
      last_warning: '',
      last_duration_ms: 45_000,
      consecutive_failures: 0
    }
  ]
}

function seedJobs(): JobItem[] {
  const windowOf = (schedule: string, kind: string, agoMs: number): JobWindow => ({
    schedule_id: schedule,
    job_kind: kind,
    start: iso(agoMs + HOUR),
    end: iso(agoMs),
    manual: false
  })
  const list: JobItem[] = []
  // 24 older windows: enough that a 20-row page still yields a next_cursor.
  for (let i = 1; i <= 24; i++) {
    const done = i % 5 !== 0
    list.push(
      job(i, {
        queue: i % 4 === 0 ? 'catchup' : 'default',
        state: done ? 'completed' : 'available',
        finalized_at: done ? iso(i * 10 * MINUTE - MINUTE) : null,
        tags: ['gatex:schedule:reqlog.retention'],
        window: windowOf('reqlog.retention', 'gatex_reqlog_retention', i * 10 * MINUTE)
      })
    )
  }
  list.push(
    // 卡停链的卡点：oldest_first 窗口进死信，两次尝试的错误都留着。
    job(28, {
      state: 'discarded',
      attempt: 5,
      finalized_at: iso(30 * MINUTE),
      errors: ['panic: downgrade plan 42 has no target plan'],
      error_entries: [
        { attempt: 4, at: iso(50 * MINUTE), error: 'context deadline exceeded (timeout_seconds=120)' },
        { attempt: 5, at: iso(30 * MINUTE), error: 'panic: downgrade plan 42 has no target plan' }
      ],
      tags: ['gatex:schedule:subplans.downgrade'],
      unique: false,
      window: windowOf('subplans.downgrade', 'gatex_subplans_downgrade', 2 * HOUR)
    }),
    // A job that is not a schedule window: no window key at all.
    job(27, { kind: 'gatex_projection', queue: 'maintenance', state: 'completed', unique: false }),
    // Running: cancellable, not retryable.
    job(26, { state: 'running', finalized_at: null, window: windowOf('reqlog.retention', 'gatex_reqlog_retention', 5 * MINUTE) }),
    // Cancelled: retryable, not cancellable.
    job(25, {
      state: 'cancelled',
      finalized_at: iso(12 * MINUTE),
      tags: ['gatex:schedule:subplans.downgrade'],
      window: windowOf('subplans.downgrade', 'gatex_subplans_downgrade', 90 * MINUTE)
    })
  )
  return list.sort((a, b) => b.id - a.id)
}

let disabled = false
let queues = seedQueues()
let schedules = seedSchedules()
let jobs = seedJobs()

export function resetJobsData(): void {
  disabled = false
  queues = seedQueues()
  schedules = seedSchedules()
  jobs = seedJobs()
}

/** Every /gatex/admin/jobs endpoint answers 503 (gatex.jobs switched off, or the replica not started). */
export function setMockJobsDisabled(on: boolean): void {
  disabled = on
}

const clone = <T extends object>(row: T): T => ({ ...row })
const nextJobId = (): number => jobs.reduce((max, j) => Math.max(max, j.id), 0) + 1
const scheduleTag = (id: string): string => `gatex:schedule:${id}`

export function jobsRoutes(ctx: JobsCtx): Record<string, Handler> {
  const guard = (c: Req): void => {
    if (!ctx.platform(c)) ctx.fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
    if (disabled) ctx.fail(503, 'GATEX_JOBS_DISABLED', 'the job queue is disabled or not started')
  }
  const params = (c: Req): Record<string, unknown> => (c.params ?? {}) as Record<string, unknown>
  /** The `:id` / `:name` after `segment` in the request URL (schedule ids are stable strings, not numbers). */
  const segment = (c: Req, name: string): string => {
    const found = new RegExp(`/${name}/([^/]+)`).exec(String(c.url ?? ''))
    return found ? decodeURIComponent(found[1]) : ''
  }
  const bodyOf = (body: unknown): Record<string, unknown> =>
    typeof body === 'object' && body !== null ? (body as Record<string, unknown>) : {}
  const findSchedule = (c: Req): JobSchedule => {
    const schedule = schedules.find((s) => s.id === segment(c, 'schedules'))
    if (!schedule) ctx.fail(404, 'GATEX_SCHEDULE_NOT_FOUND', 'schedule not found')
    return schedule!
  }
  const findJob = (c: Req): JobItem => {
    const found = jobs.find((j) => j.id === Number(segment(c, 'items')))
    if (!found) ctx.fail(404, 'GATEX_JOB_NOT_FOUND', 'job not found')
    return found!
  }

  return {
    'GET /gatex/admin/jobs/queues': (c): JobQueue[] => {
      guard(c)
      return queues.map(clone)
    },
    'POST /gatex/admin/jobs/queues/:id/pause': (c) => {
      guard(c)
      const name = segment(c, 'queues')
      const queue = queues.find((q) => q.name === name)
      if (!queue) ctx.fail(400, 'GATEX_INVALID_REQUEST', `unknown queue ${name}`)
      queue!.paused = true
      queue!.paused_at = iso(0)
      return { name, paused: true }
    },
    'POST /gatex/admin/jobs/queues/:id/resume': (c) => {
      guard(c)
      const name = segment(c, 'queues')
      const queue = queues.find((q) => q.name === name)
      if (!queue) ctx.fail(400, 'GATEX_INVALID_REQUEST', `unknown queue ${name}`)
      queue!.paused = false
      queue!.paused_at = null
      return { name, paused: false }
    },

    // Keyset paging: newest id first; `cursor` is the id of the last row of the previous page and
    // `next_cursor` is the last id of a full page ("" = this is the last page).
    'GET /gatex/admin/jobs/items': (c): JobPage => {
      guard(c)
      const p = params(c)
      const text = (key: string): string => String(p[key] ?? '').trim()
      const limit = Math.min(100, Math.max(1, Number(text('limit')) || 20))
      let rows = jobs
        .filter((j) => !text('queue') || j.queue === text('queue'))
        .filter((j) => !text('kind') || j.kind === text('kind'))
        .filter((j) => !text('state') || j.state === text('state'))
        .filter((j) => !text('tag') || j.tags.includes(text('tag')))
        // ?schedule= is the schedule's own tag (jobs.ScheduleTag) — still readable off the window.
        .filter((j) => !text('schedule') || j.window?.schedule_id === text('schedule'))
        .sort((a, b) => b.id - a.id)
      const cursor = text('cursor')
      if (cursor) {
        const at = rows.findIndex((j) => String(j.id) === cursor)
        rows = at >= 0 ? rows.slice(at + 1) : rows.filter((j) => j.id < Number(cursor))
      }
      const page = rows.slice(0, limit)
      return {
        items: page.map((j) => clone(j)),
        next_cursor: page.length === limit ? String(page[page.length - 1].id) : ''
      }
    },
    'POST /gatex/admin/jobs/items/:id/retry': (c) => {
      guard(c)
      const found = findJob(c)
      if (!RETRYABLE.includes(found.state)) ctx.fail(409, 'GATEX_JOB_NOT_RETRYABLE', `job is ${found.state}`)
      found.state = 'available'
      found.attempt = 0
      found.finalized_at = null
      return { job_id: found.id, retried: true }
    },
    'POST /gatex/admin/jobs/items/:id/cancel': (c) => {
      guard(c)
      const found = findJob(c)
      if (!CANCELLABLE.includes(found.state)) ctx.fail(409, 'GATEX_JOB_NOT_CANCELLABLE', `job is ${found.state}`)
      found.state = 'cancelled'
      found.finalized_at = iso(0)
      return { job_id: found.id, cancelled: true }
    },

    'GET /gatex/admin/jobs/schedules': (c): JobSchedule[] => {
      guard(c)
      return schedules.map(clone)
    },
    'PUT /gatex/admin/jobs/schedules/:id': (c, body): JobSchedule => {
      guard(c)
      const schedule = findSchedule(c)
      const b = bodyOf(body) as ScheduleUpdate
      if (Object.keys(b).length === 0) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'at least one field is required')
      if (b.enabled !== undefined) schedule.enabled = b.enabled
      if (b.queue !== undefined) schedule.queue = b.queue
      if (b.every_seconds !== undefined) {
        schedule.interval_seconds = b.every_seconds
        schedule.schedule_type = 'interval'
        delete schedule.cron
      }
      if (b.cron !== undefined) {
        schedule.cron = b.cron
        schedule.schedule_type = 'cron'
      }
      if (b.timezone !== undefined) schedule.timezone = b.timezone
      if (b.catchup_policy !== undefined) schedule.catchup_policy = b.catchup_policy
      if (b.misfire_grace_seconds !== undefined) schedule.misfire_grace_seconds = b.misfire_grace_seconds
      if (b.max_catchup_windows !== undefined) schedule.max_catchup_windows = b.max_catchup_windows
      if (b.max_catchup_age_seconds !== undefined) schedule.max_catchup_age_seconds = b.max_catchup_age_seconds
      if (b.timeout_seconds !== undefined) schedule.timeout_seconds = b.timeout_seconds
      // The store flips the override flag on every write (no reset-override endpoint).
      schedule.config_overridden = true
      return clone(schedule)
    },
    'POST /gatex/admin/jobs/schedules/:id/trigger': (c) => {
      guard(c)
      const schedule = findSchedule(c)
      jobs.push(
        job(nextJobId(), {
          queue: schedule.queue,
          kind: schedule.kind,
          state: 'scheduled',
          finalized_at: null,
          tags: [scheduleTag(schedule.id)],
          window: { schedule_id: schedule.id, job_kind: schedule.kind, start: iso(0), end: iso(-HOUR), manual: true }
        })
      )
      return { schedule_id: schedule.id, inserted: 1 }
    },
    'POST /gatex/admin/jobs/schedules/:id/backfill': (c, body) => {
      guard(c)
      const schedule = findSchedule(c)
      const b = bodyOf(body)
      const start = Date.parse(String(b.start ?? ''))
      const end = Date.parse(String(b.end ?? ''))
      if (!Number.isFinite(start)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'start must be an RFC 3339 timestamp')
      if (!Number.isFinite(end)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'end must be an RFC 3339 timestamp')
      if (end <= start) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'end must be after start')
      const order = String(b.order ?? 'oldest_first')
      if (order !== 'oldest_first' && order !== 'newest_first') {
        ctx.fail(400, 'GATEX_INVALID_REQUEST', 'order must be oldest_first or newest_first')
      }
      jobs.push(
        job(nextJobId(), {
          queue: schedule.queue,
          kind: schedule.kind,
          state: 'scheduled',
          priority: 4,
          finalized_at: null,
          tags: [scheduleTag(schedule.id)],
          window: {
            schedule_id: schedule.id,
            job_kind: schedule.kind,
            start: new Date(start).toISOString(),
            end: new Date(end).toISOString(),
            manual: true
          }
        })
      )
      return { schedule_id: schedule.id, inserted: 1 }
    },
    'POST /gatex/admin/jobs/schedules/:id/retry-blocked': (c) => {
      guard(c)
      const schedule = findSchedule(c)
      if (schedule.last_status !== 'blocked') ctx.fail(409, 'GATEX_SCHEDULE_NOT_BLOCKED', 'schedule is not blocked')
      const dead = jobs.find((j) => j.window?.schedule_id === schedule.id && j.state === 'discarded')
      if (dead) {
        dead.state = 'available'
        dead.finalized_at = null
      }
      schedule.last_status = 'running'
      schedule.last_error = ''
      return { schedule_id: schedule.id, job_id: dead?.id ?? 0 }
    }
  }
}
