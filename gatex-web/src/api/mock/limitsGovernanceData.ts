/**
 * Mock of /gatex/team/me/limits, /gatex/team/me/keys/:id/limits,
 * /gatex/team/keys/:id/governance, and /gatex/team/members/:id/governance.
 * Mirrors backend/internal/gatex/httpapi/handlers_governance.go including
 * desensitization of regular-user views and platform-admin-only queue_params.
 */
import type {
  AdminKeyGovernance,
  AdminMemberGovernance,
  AdminQoSGovernance,
  DesensitizedRateWindow,
  MyKeyLimitSummary,
  MyKeyLimitsDetail,
  MyLimitsResponse,
  RateRuleItem
} from '../limitsGovernance'
import type { RateSubject } from '../ratePolicies'
import { effectiveKeyConcurrency } from '@/views/keys/limitsBottleneck'
import { mockResolveQoSDetail, type MockResolvedQoSDetail } from './qosData'
import { mockBuildRateSubject, mockRatePolicyDetailOfKey, mockRatePolicyDetailOfMember } from './rateData'
import { people, teams as seedTeams } from './seed'
import { mockLimitsViewOfMember, mockTeamKeyView } from './teamData'
import { keysOf } from './userData'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface GovernanceCtx {
  actor: (config: Req) => { memberId: number; nativeId: number; platform: boolean; role: string; teamId: number }
  fail: (status: number, reason: string, message: string) => never
}

let usageUnavailable = false
let baseRpmUsedMap = new Map<number, number>()

export function resetLimitsGovernanceData(): void {
  usageUnavailable = false
  baseRpmUsedMap = new Map()
}

export function setMockGovernanceUsageUnavailable(on: boolean): void {
  usageUnavailable = on
}

export function setMockBaseRpmUsed(memberId: number, used: number): void {
  baseRpmUsedMap.set(memberId, used)
}

function idOf(c: Req, after: string): number {
  const m = new RegExp(`/${after}/(\\d+)`).exec(String(c.url ?? ''))
  return m ? Number(m[1]) : 0
}

function findMember(memberId: number) {
  for (const p of people) {
    const m = p.members.find((x) => x.member_id === memberId)
    if (m) return { p, m, team: seedTeams[m.team_id] }
  }
  return null
}

function findKey(keyId: number) {
  for (const p of people) {
    for (const m of p.members) {
      const k = keysOf(m.member_id).find((x) => x.id === keyId)
      if (k) return { p, m, k, team: seedTeams[m.team_id] }
    }
  }
  return null
}

function inScope(actorTeamId: number, platform: boolean, targetTeamId: number): boolean {
  if (platform) return true
  const own = seedTeams[actorTeamId]
  const target = seedTeams[targetTeamId]
  return Boolean(own && target && target.path.startsWith(own.path))
}

function applyMockUsage(subj: RateSubject): RateSubject {
  const fill = (items: RateSubject['request_usage']) =>
    items.map((item) => ({
      ...item,
      used: usageUnavailable ? 0 : Math.min(item.limit, Math.max(1, Math.round(item.limit * (subj.type === 'api_key' ? 0.42 : 0.35))))
    }))
  return {
    ...subj,
    request_usage: fill(subj.request_usage),
    token_usage: fill(subj.token_usage),
    usage_unavailable: usageUnavailable
  }
}

function toDesensitized(subj: RateSubject | null): DesensitizedRateWindow | undefined {
  if (!subj || !subj.policy) return undefined
  if (subj.request_usage.length === 0 && subj.token_usage.length === 0) return undefined
  return {
    request_usage: subj.request_usage,
    token_usage: subj.token_usage,
    usage_unavailable: subj.usage_unavailable
  }
}

function mergeStaticRules(keyRules: RateRuleItem[], memberRules: RateRuleItem[]): RateRuleItem[] {
  const map = new Map<number, number>()
  for (const r of [...memberRules, ...keyRules]) {
    const cur = map.get(r.window_seconds)
    if (cur === undefined || r.limit < cur) map.set(r.window_seconds, r.limit)
  }
  return [...map.entries()].sort((a, b) => a[0] - b[0]).map(([window_seconds, limit]) => ({ window_seconds, limit }))
}

function toAdminQoS(d: MockResolvedQoSDetail, platform: boolean): AdminQoSGovernance {
  const out: AdminQoSGovernance = {
    enabled: d.enabled,
    queue_id: d.queue_id,
    queue_code: d.queue_code,
    queue_name: d.queue_name,
    queue_priority: d.queue_priority,
    queue_source: d.queue_source,
    is_vip: d.is_vip,
    vip_source: d.vip_source,
    per_key_max: d.per_key_max,
    per_key_overridden: d.per_key_overridden,
    per_user_max: d.per_user_max
  }
  if (platform && d.enabled) {
    out.queue_params = {
      min_pct: d.min_pct,
      max_pct: d.max_pct,
      hard_reserve: d.hard_reserve,
      overflow_mode: d.overflow_mode,
      routing_policy_name: d.routing_policy_name
    }
  }
  return out
}

function baseRpmState(memberId: number, baseRpm: number): { used: number; unavailable: boolean } {
  if (baseRpm <= 0) return { used: 0, unavailable: false }
  if (usageUnavailable) return { used: 0, unavailable: true }
  return { used: baseRpmUsedMap.get(memberId) ?? Math.min(baseRpm, Math.round(baseRpm * 0.4)), unavailable: false }
}

export function limitsGovernanceRoutes(ctx: GovernanceCtx): Record<string, Handler> {
  return {
    'GET /gatex/team/me/limits': (c): MyLimitsResponse => {
      const a = ctx.actor(c)
      const found = findMember(a.memberId) ?? ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const lim = mockLimitsViewOfMember(a.memberId) ?? ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const qd = mockResolveQoSDetail(found.p.id, 0)
      const effConc = qd.enabled ? qd.per_user_max : lim.concurrency
      const br = baseRpmState(a.memberId, lim.rpm_limit)
      const memSubj = applyMockUsage(mockBuildRateSubject('member', a.memberId, a.nativeId))
      const memPol = mockRatePolicyDetailOfMember(a.memberId)
      const memReqRules: RateRuleItem[] = [
        ...(memPol?.request_rules ?? []),
        ...(lim.rpm_limit > 0 ? [{ window_seconds: 60, limit: lim.rpm_limit }] : [])
      ]
      const keys: MyKeyLimitSummary[] = keysOf(a.memberId).map((k) => {
        const kqd = mockResolveQoSDetail(found.p.id, k.id)
        const keyPol = mockRatePolicyDetailOfKey(k.id)
        return {
          api_key_id: k.id,
          effective_concurrency: kqd.enabled ? effectiveKeyConcurrency(kqd.per_key_max, kqd.per_user_max) : lim.concurrency,
          has_custom_rate: Boolean(keyPol),
          active_schedule_name: keyPol?.active_schedule_name ?? memPol?.active_schedule_name,
          request_rules: mergeStaticRules(keyPol?.request_rules ?? [], memReqRules),
          token_rules: mergeStaticRules(keyPol?.token_rules ?? [], memPol?.token_rules ?? [])
        }
      })
      return {
        effective_concurrency: effConc,
        base_rpm: lim.rpm_limit,
        base_rpm_used: br.used,
        base_rpm_unavailable: br.unavailable,
        ...(memPol?.active_schedule_name ? { active_schedule_name: memPol.active_schedule_name } : {}),
        request_usage: memSubj.request_usage,
        token_usage: memSubj.token_usage,
        usage_unavailable: memSubj.usage_unavailable,
        keys
      }
    },

    'GET /gatex/team/me/keys/:id/limits': (c): MyKeyLimitsDetail => {
      const a = ctx.actor(c)
      const keyId = idOf(c, 'keys')
      const found = findKey(keyId)
      if (!found || found.m.member_id !== a.memberId) ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const lim = mockLimitsViewOfMember(a.memberId) ?? ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const qd = mockResolveQoSDetail(found.p.id, found.k.id)
      const br = baseRpmState(a.memberId, lim.rpm_limit)
      const keySubj = applyMockUsage(mockBuildRateSubject('api_key', found.k.id, a.nativeId))
      const memSubj = applyMockUsage(mockBuildRateSubject('member', a.memberId, a.nativeId))
      const keyPol = mockRatePolicyDetailOfKey(found.k.id)
      const memPol = mockRatePolicyDetailOfMember(a.memberId)
      const sched = keyPol?.active_schedule_name ?? memPol?.active_schedule_name
      return {
        api_key_id: found.k.id,
        name: found.k.name,
        masked_key: found.k.key.length >= 24 ? `${found.k.key.slice(0, 4)}****${found.k.key.slice(-4)}` : '****',
        status: found.k.status,
        quota: found.k.quota,
        quota_used: found.k.quota_used,
        rate_limit_5h: found.k.rate_limit_5h,
        rate_limit_1d: found.k.rate_limit_1d,
        rate_limit_7d: found.k.rate_limit_7d,
        usage_5h: found.k.usage_5h,
        usage_1d: found.k.usage_1d,
        usage_7d: found.k.usage_7d,
        effective_concurrency: qd.enabled ? effectiveKeyConcurrency(qd.per_key_max, qd.per_user_max) : lim.concurrency,
        member_concurrency: qd.enabled ? qd.per_user_max : lim.concurrency,
        ...(sched ? { active_schedule_name: sched } : {}),
        base_rpm: lim.rpm_limit,
        base_rpm_used: br.used,
        base_rpm_unavailable: br.unavailable,
        key_windows: toDesensitized(keySubj),
        account_windows: toDesensitized(memSubj)
      }
    },

    'GET /gatex/team/keys/:id/governance': (c): AdminKeyGovernance => {
      const a = ctx.actor(c)
      if (!a.platform && a.role !== 'team_admin') ctx.fail(403, 'GATEX_NOT_TEAM_ADMIN', 'team administrator required')
      const keyId = idOf(c, 'keys')
      const found = findKey(keyId)
      if (!found || !inScope(a.teamId, a.platform, found.m.team_id)) ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const kv = mockTeamKeyView(found.k.id) ?? ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const lim = mockLimitsViewOfMember(found.m.member_id) ?? ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const br = baseRpmState(found.m.member_id, lim.rpm_limit)
      const qd = mockResolveQoSDetail(found.p.id, found.k.id)
      const nativeId = 1000 + found.m.member_id
      const effConc = qd.enabled ? effectiveKeyConcurrency(qd.per_key_max, qd.per_user_max) : lim.concurrency
      const accountConc = qd.enabled ? qd.per_user_max : lim.concurrency
      return {
        key: kv,
        effective_concurrency: effConc,
        account_concurrency: accountConc,
        member_concurrency: lim.concurrency,
        base_rpm: lim.rpm_limit,
        base_rpm_used: br.used,
        base_rpm_unavailable: br.unavailable,
        api_key_rate: applyMockUsage(mockBuildRateSubject('api_key', found.k.id, nativeId)),
        member_rate: applyMockUsage(mockBuildRateSubject('member', found.m.member_id, nativeId)),
        ...(a.platform ? { qos: toAdminQoS(qd, true) } : {})
      }
    },

    'GET /gatex/team/members/:id/governance': (c): AdminMemberGovernance => {
      const a = ctx.actor(c)
      if (!a.platform && a.role !== 'team_admin') ctx.fail(403, 'GATEX_NOT_TEAM_ADMIN', 'team administrator required')
      const memberId = idOf(c, 'members')
      const found = findMember(memberId)
      if (!found || !inScope(a.teamId, a.platform, found.m.team_id)) ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const lim = mockLimitsViewOfMember(memberId) ?? ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
      const rate = mockRatePolicyDetailOfMember(memberId)
      const br = baseRpmState(memberId, lim.rpm_limit)
      const memQD = mockResolveQoSDetail(found.p.id, 0)
      const memberEffConc = memQD.enabled ? memQD.per_user_max : lim.concurrency
      const nativeId = 1000 + memberId
      const memberKeys = keysOf(memberId).map((k) => {
        const kPol = mockRatePolicyDetailOfKey(k.id)
        const kqd = mockResolveQoSDetail(found.p.id, k.id)
        const keyEffConc = memQD.enabled ? effectiveKeyConcurrency(kqd.per_key_max, kqd.per_user_max) : lim.concurrency
        return {
          id: k.id,
          name: k.name,
          masked_key: k.key.length >= 24 ? `${k.key.slice(0, 4)}****${k.key.slice(-4)}` : '****',
          status: k.status,
          effective_concurrency: keyEffConc,
          has_custom_policy: Boolean(kPol),
          ...(kPol?.name ? { custom_policy_name: kPol.name } : {}),
          ...(a.platform
            ? {
                has_custom_queue: memQD.enabled && kqd.queue_id !== memQD.queue_id,
                queue_name: kqd.queue_name,
                per_key_max: kqd.per_key_max,
                per_key_overridden: kqd.per_key_overridden,
                per_user_max: kqd.per_user_max,
                is_vip: kqd.is_vip
              }
            : {})
        }
      })
      return {
        member: rate ? { ...lim, rate_policy: { id: rate.id, name: rate.name, source: rate.source } } : lim,
        effective_concurrency: memberEffConc,
        base_rpm: lim.rpm_limit,
        base_rpm_used: br.used,
        base_rpm_unavailable: br.unavailable,
        rate: applyMockUsage(mockBuildRateSubject('member', memberId, nativeId)),
        ...(a.platform ? { qos: toAdminQoS(memQD, true) } : {}),
        keys: memberKeys
      }
    }
  }
}
