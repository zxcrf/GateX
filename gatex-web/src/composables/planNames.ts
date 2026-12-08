import { listTeamPlans, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { setPlanNames } from '@/utils/groupLabel'

/** Wait after a failed read before another page may try again. */
const RETRY_MS = 30000

let loaded = false
let pending: Promise<void> | null = null
let notBefore = 0

/**
 * The plans' names for labels (groupLabel, subscriptionGroupLabel): read once per session from the team API
 * (every team identity may), kept until `force`. A failure leaves the generic labels (订阅计费 / 订阅套餐) and is
 * tried again by a later page after a while.
 */
export function ensurePlanNames(force = false): Promise<void> {
  if (loaded && !force) return Promise.resolve()
  if (pending) return pending
  if (!force && Date.now() < notBefore) return Promise.resolve()
  pending = listTeamPlans()
    .then(
      (plans) => {
        loaded = true
        setPlanNames(plans)
      },
      () => {
        notBefore = Date.now() + RETRY_MS
      }
    )
    .finally(() => {
      pending = null
    })
  return pending
}

/** A page that read the plans itself (the administrator's list) shares them. */
export function sharePlanNames(plans: ReadonlyArray<Pick<SubscriptionPlan, 'group_name' | 'name'>>): void {
  loaded = true
  setPlanNames(plans)
}

/** Tests: forget what was read. */
export function resetPlanNames(): void {
  loaded = false
  pending = null
  notBefore = 0
  setPlanNames([])
}
