/**
 * Scheduled periods (时段调度 / 潮汐) of the policy form: drafts, their checks (the server's, ratelimit/schedule.go,
 * so a save is never refused for a period) and how a period reads.
 */
import { SCHEDULE_NAME_MAX, type RateSchedule, type Weekday } from '@/api/ratePolicies'
import { checkRules, draftOf, rulesOf, type RuleDraft, type RuleError } from './rules'

export const WEEKDAYS: readonly Weekday[] = [1, 2, 3, 4, 5, 6, 7]
export const WORKDAYS: readonly Weekday[] = [1, 2, 3, 4, 5]
export const WEEKEND: readonly Weekday[] = [6, 7]

/** A change to one rule list of a period (RuleEditor's events, routed through ScheduleEditor). */
export type RuleOp = { op: 'add' } | { op: 'remove'; index: number } | { op: 'patch'; index: number; change: Partial<RuleDraft> }

export interface ScheduleDraft {
  name: string
  days: Weekday[]
  start: string
  end: string
  request: RuleDraft[]
  token: RuleDraft[]
}

/** A new period: every night 22:00–08:00, starting from a copy of the base rules (so only the limits need changing). */
export const emptySchedule = (request: RuleDraft[], token: RuleDraft[]): ScheduleDraft => ({
  name: '',
  days: [...WEEKDAYS],
  start: '22:00',
  end: '08:00',
  request: request.map((r) => ({ ...r })),
  token: token.map((r) => ({ ...r }))
})

export const scheduleDraftOf = (s: RateSchedule): ScheduleDraft => ({
  name: s.name,
  days: [...s.days],
  start: s.start,
  end: s.end,
  request: s.request_rules.map(draftOf),
  token: s.token_rules.map(draftOf)
})

export const scheduleOf = (d: ScheduleDraft): RateSchedule => ({
  name: d.name.trim(),
  days: [...d.days].sort((a, b) => a - b),
  start: d.start,
  end: d.end,
  request_rules: rulesOf(d.request),
  token_rules: rulesOf(d.token)
})

const CLOCK = /^([01]\d|2[0-3]):[0-5]\d$/
export const validClock = (v: string): boolean => CLOCK.test(v)

export interface ScheduleError {
  name?: 'tooLong'
  days?: 'required'
  start?: 'invalid'
  end?: 'invalid'
  request: RuleError[]
  token: RuleError[]
}

export function checkSchedule(d: ScheduleDraft): ScheduleError {
  const e: ScheduleError = { request: checkRules(d.request, 'request'), token: checkRules(d.token, 'token') }
  if ([...d.name.trim()].length > SCHEDULE_NAME_MAX) e.name = 'tooLong'
  if (d.days.length === 0) e.days = 'required'
  if (!validClock(d.start)) e.start = 'invalid'
  if (!validClock(d.end)) e.end = 'invalid'
  return e
}

export const scheduleValid = (e: ScheduleError): boolean => !e.name && !e.days && !e.start && !e.end && [...e.request, ...e.token].every((r) => !r.limit && !r.window)

type T = (key: string, values?: Record<string, unknown>) => string

const same = (a: readonly number[], b: readonly number[]) => a.length === b.length && a.every((x, i) => x === b[i])

/** 每天 / 工作日 / 周末, else the days: 周一、周三、周五. */
export function daysText(t: T, days: readonly Weekday[]): string {
  const sorted = [...days].sort((a, b) => a - b)
  if (same(sorted, WEEKDAYS)) return t('rate.schedule.everyDay')
  if (same(sorted, WORKDAYS)) return t('rate.schedule.workdays')
  if (same(sorted, WEEKEND)) return t('rate.schedule.weekend')
  return sorted.map((d) => t(`rate.schedule.day.d${d}`)).join(t('rate.schedule.daySep'))
}

/** 08:00–22:00, 22:00–次日 08:00, or 全天 for 00:00–00:00 (any other equal pair is 24 hours from the start). */
export function rangeText(t: T, start: string, end: string): string {
  if (start === end && start === '00:00') return t('rate.schedule.allDay')
  return end <= start ? t('rate.schedule.rangeOvernight', { start, end }) : t('rate.schedule.range', { start, end })
}

/** 夜间低谷 · 每天 22:00–次日 08:00 (the name only when there is one). */
export function scheduleText(t: T, s: Pick<RateSchedule, 'name' | 'days' | 'start' | 'end'>): string {
  const when = `${daysText(t, s.days)} ${rangeText(t, s.start, s.end)}`
  return s.name ? `${s.name} · ${when}` : when
}
