import type { AdminSubscription } from '@/api/subscriptions'
import { MAX_PLAN_LIMIT, type PlanLimits, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { formatMoney } from '@/components/house'

const DAY = 86400000

/** `$20.00` for a limit, the word for no limit. */
export const limitText = (limit: number | null | undefined, unlimited: string): string => (typeof limit === 'number' && limit > 0 ? formatMoney(limit, 2) : unlimited)

/** The limits of a plan, for `日 {daily} · 周 {weekly} · 月 {monthly}`. */
export function planLimitsParts(p: PlanLimits, unlimited: string): { daily: string; weekly: string; monthly: string } {
  return { daily: limitText(p.daily_limit, unlimited), weekly: limitText(p.weekly_limit, unlimited), monthly: limitText(p.monthly_limit, unlimited) }
}

/**
 * A limit typed in yuan: '' is no limit (null); otherwise more than 0, at most MAX_PLAN_LIMIT, at most two
 * decimals (0 is not a limit: upstream reads it as none, so the backend refuses it). undefined when it is not one.
 */
export function parseLimit(s: string): number | null | undefined {
  const v = s.trim()
  if (v === '') return null
  if (!/^\d+(\.\d{1,2})?$/.test(v)) return undefined
  const n = Number(v)
  return n > 0 && n <= MAX_PLAN_LIMIT ? n : undefined
}

/**
 * Why one member got nothing, in words: the backend's own reasons (subplans.Assign) are known; anything else is
 * upstream's message as it came.
 */
export function assignErrorText(err: string | undefined, t: (key: string) => string): string {
  if (!err) return t('billing.subs.assignFailed')
  if (err === 'not a GateX member') return t('billing.subs.notMember')
  return err
}

/** A plan can be given to members: enabled, and its group made (the catalog published once). */
export const assignable = (p: Pick<SubscriptionPlan, 'disabled' | 'group_id'>): boolean => !p.disabled && p.group_id !== null

/** A subscription's expiry has passed (whatever the stored status says). */
export const isLapsed = (s: Pick<AdminSubscription, 'expires_at'>, now = Date.now()): boolean => Date.parse(s.expires_at) <= now

/** The status to show: an `active` one whose time is up reads as expired. */
export function shownStatus(s: Pick<AdminSubscription, 'status' | 'expires_at' | 'revoked_at'>, now = Date.now()): 'active' | 'expired' | 'suspended' | 'revoked' {
  if (s.revoked_at || s.status === 'revoked') return 'revoked'
  if (s.status === 'suspended') return 'suspended'
  if (s.status === 'expired' || isLapsed(s, now)) return 'expired'
  return 'active'
}

/** What the server will make of an adjustment: an expired subscription counts from now, a running one from its expiry. */
export function adjustedExpiry(expiresAt: string, days: number, now = Date.now()): Date {
  const from = Date.parse(expiresAt) <= now ? now : Date.parse(expiresAt)
  return new Date(from + days * DAY)
}

/** An id for one submission, kept for a retry of the same one. */
export const newKey = (): string => (typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : `k-${Date.now()}-${Math.random().toString(36).slice(2)}`)
