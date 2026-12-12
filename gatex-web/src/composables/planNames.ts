import { shallowRef } from 'vue'
import { listTeamPlans, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { setPlanNames } from '@/utils/groupLabel'

/** Wait after a failed read before another page may try again. */
const RETRY_MS = 30000

let loaded = false
let pending: Promise<void> | null = null
let notBefore = 0

/** What a page needs of a plan beyond its name: its rank, whether it is disabled, its group (null: not made yet). */
export type PlanSummary = Pick<SubscriptionPlan, 'name' | 'tier' | 'disabled' | 'group_id' | 'group_name'>

/** The plans as last read, kept with their names (null: not read yet, or the read failed). */
const plans = shallowRef<readonly PlanSummary[] | null>(null)

/** The plans ensurePlanNames (or a page that shared them) read; reactive, like the names. */
export const knownPlans = (): readonly PlanSummary[] | null => plans.value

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
      (list) => {
        loaded = true
        plans.value = list
        setPlanNames(list)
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
export function sharePlanNames(list: ReadonlyArray<PlanSummary>): void {
  loaded = true
  plans.value = list
  setPlanNames(list)
}

/** Tests: forget what was read. */
export function resetPlanNames(): void {
  loaded = false
  pending = null
  notBefore = 0
  plans.value = null
  setPlanNames([])
}
