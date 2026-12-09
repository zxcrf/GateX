import { reactive } from 'vue'
import { i18n } from '@/i18n'

/**
 * GateX's catalog groups (backend catalog.PublicGroupName / SubscriptionGroupNameFor): the same models, billed
 * from the member's balance (按量, the public group) or against the subscription of a plan (订阅套餐: one group
 * per plan, `gatex-public-sub` for the first, `gatex-public-sub-<plan id>` for the others). A key picks one of
 * them, so wherever one is named to a person it is named by how it bills, and a plan's by the plan. Every other
 * group keeps its own name.
 */
export const PUBLIC_GROUP_NAME = 'gatex-public'
export const SUBSCRIPTION_GROUP_NAME = 'gatex-public-sub'

export type BillingMode = 'balance' | 'subscription'

export interface GroupLike {
  name?: string | null
  subscription_type?: string | null
}

/** Whether the group is a subscription plan's (by its name, which GateX keeps). */
export const isPlanGroupName = (name: string | null | undefined): boolean => !!name && (name === SUBSCRIPTION_GROUP_NAME || name.startsWith(`${SUBSCRIPTION_GROUP_NAME}-`))

/**
 * The plans' names by group name, for labels (setPlanNames; usePlanNames loads them). Reactive: a label drawn
 * before the plans are known is drawn again with the plan's name.
 */
const planNames = reactive(new Map<string, string>())

/** Replaces the known plans (a plan whose group is not made yet still has its group name). */
export function setPlanNames(plans: ReadonlyArray<{ group_name: string; name: string }>): void {
  planNames.clear()
  for (const p of plans) if (p.group_name) planNames.set(p.group_name, p.name)
}

/** The plan of a group, '' when the name is no plan's or the plans are not known (yet). */
export const planNameOf = (groupName: string | null | undefined): string => (groupName ? (planNames.get(groupName) ?? '') : '')

/** How a key bound to the group is billed: a subscription-type group against the subscription quota. */
export function billingModeOf(g: GroupLike | null | undefined): BillingMode {
  return g?.subscription_type === 'subscription' || isPlanGroupName(g?.name) ? 'subscription' : 'balance'
}

/** Whether the group is one of GateX's catalog groups (named by its billing mode only). */
export const isCatalogGroup = (name: string | null | undefined): boolean => name === PUBLIC_GROUP_NAME || isPlanGroupName(name)

/**
 * The name to show: 余额计费 for the public group, 订阅计费 · <plan> for a plan's (订阅计费 while the plan is not
 * known), the group's own name otherwise ('' for none). Another subscription group says so after its name.
 */
export function groupLabel(g: GroupLike | null | undefined): string {
  const { t } = i18n.global
  const name = g?.name ?? ''
  if (name === PUBLIC_GROUP_NAME) return t('groupLabel.balance')
  if (isPlanGroupName(name)) {
    const plan = planNameOf(name)
    return plan ? t('groupLabel.subscriptionPlan', { plan }) : t('groupLabel.subscription')
  }
  if (name && g?.subscription_type === 'subscription') return t('groupLabel.subscriptionOf', { name })
  return name
}

/** groupLabel by name alone (rows that carry only `group_name`). */
export const groupNameLabel = (name: string | null | undefined): string => groupLabel({ name })

/**
 * A subscription group where every group is one (订阅 pages): a plan's is the plan's name (订阅套餐 while the plan
 * is not known), any other keeps its own name.
 */
export const subscriptionGroupLabel = (name: string | null | undefined): string => (isPlanGroupName(name) ? planNameOf(name) || i18n.global.t('groupLabel.plan') : (name ?? ''))
