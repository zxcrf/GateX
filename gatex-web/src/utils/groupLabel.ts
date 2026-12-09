import { i18n } from '@/i18n'

/**
 * GateX's two catalog groups (backend catalog.PublicGroupName / SubscriptionGroupName): the same models, billed
 * from the member's balance (按量) or against the subscription quota a platform administrator assigned (订阅).
 * A key picks one of them, so wherever one is named to a person it is named by how it bills. Every other group
 * keeps its own name.
 */
export const PUBLIC_GROUP_NAME = 'gatex-public'
export const SUBSCRIPTION_GROUP_NAME = 'gatex-public-sub'

export type BillingMode = 'balance' | 'subscription'

export interface GroupLike {
  name?: string | null
  subscription_type?: string | null
}

/** How a key bound to the group is billed: a subscription-type group against the subscription quota. */
export function billingModeOf(g: GroupLike | null | undefined): BillingMode {
  return g?.subscription_type === 'subscription' || g?.name === SUBSCRIPTION_GROUP_NAME ? 'subscription' : 'balance'
}

/** Whether the group is one of GateX's catalog groups (named by its billing mode only). */
export const isCatalogGroup = (name: string | null | undefined): boolean => name === PUBLIC_GROUP_NAME || name === SUBSCRIPTION_GROUP_NAME

/**
 * The name to show: 余额计费 / 订阅计费 for the catalog groups, the group's own name otherwise ('' for none).
 * Another subscription group says so after its name.
 */
export function groupLabel(g: GroupLike | null | undefined): string {
  const { t } = i18n.global
  const name = g?.name ?? ''
  if (name === PUBLIC_GROUP_NAME) return t('groupLabel.balance')
  if (name === SUBSCRIPTION_GROUP_NAME) return t('groupLabel.subscription')
  if (name && g?.subscription_type === 'subscription') return t('groupLabel.subscriptionOf', { name })
  return name
}

/** groupLabel by name alone (rows that carry only `group_name`). */
export const groupNameLabel = (name: string | null | undefined): string => groupLabel({ name })

/**
 * A subscription group where every group is one (订阅 pages): the catalog's is 模型目录 (what the subscription
 * buys), any other keeps its own name.
 */
export const subscriptionGroupLabel = (name: string | null | undefined): string => (name === SUBSCRIPTION_GROUP_NAME ? i18n.global.t('groupLabel.catalog') : (name ?? ''))
