import { describe, expect, it } from 'vitest'
import type { JobSchedule } from '@/api/jobs'
import {
  draftOf,
  emptyFilters,
  estimateWindows,
  formatKindLabel,
  formatQueueLabel,
  formatScheduleLabel,
  humanDuration,
  humanLag,
  isInFlight,
  knownKindLabelKey,
  knownQueueMeta,
  knownScheduleLabelKey,
  knownScheduleMeta,
  scheduleDiff,
  shortTime,
  showsGlobalCounts,
  sortSchedules,
  toRfc3339
} from '../model'

const schedule = (over: Partial<JobSchedule> = {}): JobSchedule => ({
  id: 'subplans.downgrade',
  kind: 'gatex_subplans_downgrade',
  queue: 'default',
  schedule_type: 'interval',
  interval_seconds: 3600,
  timezone: 'Asia/Shanghai',
  catchup_policy: 'oldest_first',
  misfire_grace_seconds: 60,
  max_catchup_windows: 30,
  max_catchup_age_seconds: 86_400,
  timeout_seconds: 120,
  enabled: true,
  config_overridden: false,
  next_run_at: '2026-01-01T00:00:00Z',
  lag_seconds: 0,
  last_dispatched_window: null,
  last_completed_window: null,
  last_started_at: null,
  last_finished_at: null,
  last_status: 'idle',
  last_error: '',
  last_warning: '',
  last_duration_ms: 0,
  consecutive_failures: 0,
  ...over
})

const cronSchedule = (over: Partial<JobSchedule> = {}): JobSchedule =>
  schedule({ schedule_type: 'cron', interval_seconds: 0, cron: '0 2 * * *', ...over })

describe('sortSchedules', () => {
  it('puts blocked first, then failed, then the largest lag, then id', () => {
    const list = [
      schedule({ id: 'c', last_status: 'succeeded', lag_seconds: 10 }),
      schedule({ id: 'b', last_status: 'failed', lag_seconds: 5 }),
      schedule({ id: 'a', last_status: 'blocked', lag_seconds: 0 }),
      schedule({ id: 'e', last_status: 'succeeded', lag_seconds: 900 }),
      schedule({ id: 'd', last_status: 'idle', lag_seconds: 900 })
    ]
    expect(sortSchedules(list).map((s) => s.id)).toEqual(['a', 'b', 'd', 'e', 'c'])
  })

  it('does not mutate its input', () => {
    const list = [schedule({ id: 'b', lag_seconds: 1 }), schedule({ id: 'a', lag_seconds: 99 })]
    const before = list.map((s) => s.id)
    sortSchedules(list)
    expect(list.map((s) => s.id)).toEqual(before)
  })
})

describe('isInFlight', () => {
  const iso = (seconds: number) => new Date(Date.UTC(2026, 0, 1, 0, 0, seconds)).toISOString()

  it('is true when the dispatched window is ahead of the completed one', () => {
    expect(isInFlight(schedule({ last_dispatched_window: iso(60), last_completed_window: iso(0) }))).toBe(true)
    expect(isInFlight(schedule({ last_dispatched_window: iso(0), last_completed_window: null }))).toBe(true)
  })

  it('is false when they are equal or the chain never ran', () => {
    expect(isInFlight(schedule({ last_dispatched_window: iso(0), last_completed_window: iso(0) }))).toBe(false)
    expect(isInFlight(schedule({ last_dispatched_window: null, last_completed_window: iso(0) }))).toBe(false)
  })
})

describe('scheduleDiff', () => {
  it('is empty for an untouched draft', () => {
    expect(scheduleDiff(schedule(), draftOf(schedule()))).toEqual({})
    expect(scheduleDiff(cronSchedule(), draftOf(cronSchedule()))).toEqual({})
  })

  it('sends only the changed scalar fields', () => {
    const orig = schedule()
    expect(scheduleDiff(orig, { ...draftOf(orig), enabled: false })).toEqual({ enabled: false })
    expect(scheduleDiff(orig, { ...draftOf(orig), queue: 'maintenance' })).toEqual({ queue: 'maintenance' })
    expect(scheduleDiff(orig, { ...draftOf(orig), timeout_seconds: '77' })).toEqual({ timeout_seconds: 77 })
  })

  it('keeps the timezone only when it changed', () => {
    const orig = cronSchedule()
    expect(scheduleDiff(orig, { ...draftOf(orig), timezone: 'UTC' })).toEqual({ timezone: 'UTC' })
  })

  it('switches cadence with every_seconds XOR cron', () => {
    const interval = schedule()
    const toCron = scheduleDiff(interval, { ...draftOf(interval), schedule_type: 'cron', cron: '5 * * * *' })
    expect(toCron).toEqual({ cron: '5 * * * *' })
    expect(toCron).not.toHaveProperty('every_seconds')
    expect(toCron).not.toHaveProperty('timezone')

    const cron = cronSchedule()
    const toInterval = scheduleDiff(cron, { ...draftOf(cron), schedule_type: 'interval', every_seconds: '900' })
    expect(toInterval).toEqual({ every_seconds: 900 })
    expect(toInterval).not.toHaveProperty('cron')
    expect(toInterval).not.toHaveProperty('timezone')
  })

  it('sends the parameter of the chosen catch-up policy only', () => {
    const skip = schedule({ catchup_policy: 'skip', misfire_grace_seconds: 600 })

    // skip: max windows / max age are not sent even when edited.
    expect(scheduleDiff(skip, { ...draftOf(skip), max_catchup_windows: '99', max_catchup_age_seconds: '99' })).toEqual({})
    expect(scheduleDiff(skip, { ...draftOf(skip), misfire_grace_seconds: '30' })).toEqual({ misfire_grace_seconds: 30 })

    // newest_first: max windows.
    expect(scheduleDiff(skip, { ...draftOf(skip), catchup_policy: 'newest_first', max_catchup_windows: '5' })).toEqual({
      catchup_policy: 'newest_first',
      max_catchup_windows: 5
    })

    // oldest_first: max age.
    expect(scheduleDiff(skip, { ...draftOf(skip), catchup_policy: 'oldest_first', max_catchup_age_seconds: '120' })).toEqual({
      catchup_policy: 'oldest_first',
      max_catchup_age_seconds: 120
    })

    // latest_only: no parameter at all.
    expect(
      scheduleDiff(skip, {
        ...draftOf(skip),
        catchup_policy: 'latest_only',
        misfire_grace_seconds: '1',
        max_catchup_windows: '1',
        max_catchup_age_seconds: '1'
      })
    ).toEqual({ catchup_policy: 'latest_only' })
  })

  it('clamps numeric fields to their policy floor', () => {
    const skip = schedule({ catchup_policy: 'skip', misfire_grace_seconds: 60 })
    expect(scheduleDiff(skip, { ...draftOf(skip), misfire_grace_seconds: '-5' })).toEqual({ misfire_grace_seconds: 0 })
    expect(scheduleDiff(skip, { ...draftOf(skip), timeout_seconds: '0' })).toEqual({ timeout_seconds: 1 })

    const newest = schedule({ catchup_policy: 'newest_first', max_catchup_windows: 4 })
    expect(scheduleDiff(newest, { ...draftOf(newest), max_catchup_windows: '0' })).toEqual({ max_catchup_windows: 1 })
  })
})

describe('estimateWindows', () => {
  const start = '2026-01-01T00:00:00Z'
  const end = '2026-01-02T00:00:00Z'

  it('counts the intervals of a fixed cadence', () => {
    expect(estimateWindows(schedule({ interval_seconds: 3600 }), start, end)).toBe(24)
  })

  it('approximates a cron cadence from its minute / hour fields', () => {
    expect(estimateWindows(cronSchedule({ cron: '0 2 * * *' }), start, end)).toBe(1)
    expect(estimateWindows(cronSchedule({ cron: '*/5 * * * *' }), start, end)).toBe(288)
  })

  it('is zero for an empty range or no schedule', () => {
    expect(estimateWindows(schedule(), end, start)).toBe(0)
    expect(estimateWindows(schedule(), start, start)).toBe(0)
    expect(estimateWindows(null, start, end)).toBe(0)
  })
})

describe('showsGlobalCounts', () => {
  it('hides the aggregate counts once any narrowing filter is set', () => {
    expect(showsGlobalCounts(emptyFilters())).toBe(true)
    expect(showsGlobalCounts({ ...emptyFilters(), tag: '   ' })).toBe(true)
    expect(showsGlobalCounts({ ...emptyFilters(), queue: 'default' })).toBe(false)
    expect(showsGlobalCounts({ ...emptyFilters(), kind: 'gatex_projection' })).toBe(false)
    expect(showsGlobalCounts({ ...emptyFilters(), schedule: 'reqlog.retention' })).toBe(false)
    expect(showsGlobalCounts({ ...emptyFilters(), tag: 'x' })).toBe(false)
  })
})

describe('knownScheduleLabelKey', () => {
  it('maps the registered ids and stays empty for anything else', () => {
    expect(knownScheduleLabelKey('subplans.downgrade')).toBe('jobs.knownScheduleSubplansDesc')
    expect(knownScheduleLabelKey('reqlog.retention')).toBe('jobs.knownScheduleRetentionDesc')
    expect(knownScheduleLabelKey('usage.rollup.hourly')).toBe('jobs.knownScheduleUsageHourlyDesc')
    expect(knownScheduleLabelKey('usage.rollup.daily_reconcile')).toBe('jobs.knownScheduleUsageDailyDesc')
    expect(knownScheduleLabelKey('custom.schedule')).toBe('')
  })
})

describe('knownQueueMeta / knownScheduleMeta / formatters', () => {
  const dict: Record<string, string> = {
    'jobs.knownQueueDefaultTitle': '常规任务队列',
    'jobs.knownQueueMaintenanceTitle': '后台维护队列',
    'jobs.knownQueueCatchupTitle': '历史补跑队列',
    'jobs.knownScheduleSubplansTitle': '成员套餐到期降级',
    'jobs.knownScheduleUsageHourlyTitle': '用量小时汇总',
    'jobs.knownScheduleUsageDailyTitle': '用量日汇总与对账',
    'jobs.knownKindScheduleWindow': '定时调度窗口作业'
  }
  const t = (k: string) => dict[k] ?? k

  it('maps the three queues and returns null for unknown queues', () => {
    expect(knownQueueMeta('default')?.titleKey).toBe('jobs.knownQueueDefaultTitle')
    expect(knownQueueMeta('maintenance')?.titleKey).toBe('jobs.knownQueueMaintenanceTitle')
    expect(knownQueueMeta('catchup')?.titleKey).toBe('jobs.knownQueueCatchupTitle')
    expect(knownQueueMeta('custom')).toBeNull()
  })

  it('maps all four registered schedules and returns null for unknown schedules', () => {
    expect(knownScheduleMeta('usage.rollup.hourly')?.titleKey).toBe('jobs.knownScheduleUsageHourlyTitle')
    expect(knownScheduleMeta('usage.rollup.daily_reconcile')?.titleKey).toBe('jobs.knownScheduleUsageDailyTitle')
    expect(knownScheduleMeta('unknown.task')).toBeNull()
  })

  it('maps known job kinds and falls back cleanly for unknown kinds', () => {
    expect(knownKindLabelKey('gatex_schedule_window')).toBe('jobs.knownKindScheduleWindow')
    expect(knownKindLabelKey('subplans.downgrade')).toBe('jobs.knownScheduleSubplansTitle')
    expect(knownKindLabelKey('other.kind')).toBe('')
  })

  it('formats known labels with Chinese title + technical id, and leaves unknown ids raw', () => {
    expect(formatQueueLabel('default', t)).toBe('常规任务队列 (default)')
    expect(formatQueueLabel('custom', t)).toBe('custom')
    expect(formatScheduleLabel('subplans.downgrade', t)).toBe('成员套餐到期降级 (subplans.downgrade)')
    expect(formatScheduleLabel('custom.schedule', t)).toBe('custom.schedule')
    expect(formatKindLabel('gatex_schedule_window', t)).toBe('定时调度窗口作业 (gatex_schedule_window)')
    expect(formatKindLabel('other.kind', t)).toBe('other.kind')
  })
})

describe('formatters', () => {
  it('renders a lag in the largest unit that fits', () => {
    expect(humanLag(0)).toBe('0s')
    expect(humanLag(45)).toBe('45s')
    expect(humanLag(750)).toBe('12m 30s')
    expect(humanLag(60)).toBe('1m')
    expect(humanLag(3720)).toBe('1h 2m')
    expect(humanLag(90_000)).toBe('1d 1h')
    expect(humanLag(-5)).toBe('0s')
    expect(humanLag(Number.NaN)).toBe('0s')
  })

  it('renders a duration in ms / s / m s', () => {
    expect(humanDuration(320)).toBe('320ms')
    expect(humanDuration(1400)).toBe('1.4s')
    expect(humanDuration(125_000)).toBe('2m 5s')
    expect(humanDuration(-1)).toBe('-')
  })

  it('renders a compact local time, or the raw text it cannot parse', () => {
    const at = new Date(2026, 11, 29, 17, 40, 5)
    expect(shortTime(at.toISOString())).toBe('12-29 17:40')
    expect(shortTime(null)).toBe('-')
    expect(shortTime('not a date')).toBe('not a date')
  })

  it('writes a local instant as RFC 3339 that parses back to the same second', () => {
    const at = new Date(2026, 11, 29, 17, 40, 5, 900)
    const text = toRfc3339(at)
    expect(text).toMatch(/^2026-12-29T17:40:05[+-]\d{2}:\d{2}$/)
    expect(Date.parse(text)).toBe(new Date(2026, 11, 29, 17, 40, 5).getTime())
  })
})
