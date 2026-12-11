import { getTeamGroups, listAllGroups } from '@/api/team'
import type { KeyGroup } from './keyPayload'

/**
 * The groups the platform administrator can bind a member's key to: the groups granted to the member's team, and
 * the subscription groups (not limited by team grants; upstream lets a member bind one only with an active
 * subscription, which the server checks: 403 GROUP_NOT_ALLOWED otherwise).
 */
export async function memberKeyGroups(teamId: number, signal?: AbortSignal): Promise<KeyGroup[]> {
  const [grants, all] = await Promise.all([getTeamGroups(teamId, signal), listAllGroups(signal)])
  const granted = new Set(grants.map((g) => g.group_id))
  return all
    .filter((g) => granted.has(g.id) || g.subscription_type === 'subscription')
    .map((g) => ({ id: g.id, name: g.name, subscription_type: g.subscription_type ?? null }))
}
