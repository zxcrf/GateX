/**
 * Pure formatting and bottleneck-merging helpers for user & admin rate-limit /
 * QoS visibility views. Keep all window math here so views stay thin and easy
 * to unit test.
 */
import type { MemberLimits } from '@/api/limits'
import type { MyKeyLimitSummary, RateRuleItem, RateUsageItem } from '@/api/limitsGovernance'

export interface NormalizedWindowUsage {
  window_seconds: number
  limit: number
  used: number
  reset_at: string | null
  unavailable: boolean
  pct: number
  remaining: number
}

export interface MergedWindowEntry {
  window_seconds: number
  hasDualLayer: boolean
  bottleneck: 'key' | 'member'
  primary: NormalizedWindowUsage & { policyName: string | null; layer: 'key' | 'member' }
  secondary: (NormalizedWindowUsage & { policyName: string | null; layer: 'key' | 'member' }) | null
}

export type MeterTone = 'brand' | 'warn' | 'danger'

export function meterTone(pct: number): MeterTone {
  if (pct >= 90) return 'danger'
  if (pct >= 70) return 'warn'
  return 'brand'
}

export function formatWindowLabel(sec: number): string {
  if (sec === 1) return '每秒'
  if (sec === 60) return '每分钟'
  if (sec === 3600) return '每小时'
  if (sec === 86400) return '每日'
  if (sec % 3600 === 0) return `每${sec / 3600}小时`
  if (sec % 60 === 0) return `每${sec / 60}分钟`
  return `每${sec}秒`
}

export function formatWindowUnitUser(sec: number, isTokens: boolean): string {
  const unit = isTokens ? 'Token' : '次'
  if (sec === 1) return `${unit}/秒`
  if (sec === 60) return `${unit}/分`
  if (sec === 3600) return `${unit}/小时`
  if (sec === 86400) return `${unit}/天`
  if (sec % 3600 === 0) return `${unit}/${sec / 3600}小时`
  if (sec % 60 === 0) return `${unit}/${sec / 60}分钟`
  return `${unit}/${sec}秒`
}

export function formatWindowUnitShort(sec: number, isTokens: boolean): string {
  if (sec === 1) return isTokens ? 'TPS' : 'RPS'
  if (sec === 60) return isTokens ? 'TPM' : 'RPM'
  if (sec === 3600) return isTokens ? 'TPH' : 'RPH'
  if (sec === 86400) return isTokens ? 'TPD' : 'RPD'
  if (sec % 3600 === 0) return `${isTokens ? 'Tok' : 'Req'}/${sec / 3600}h`
  if (sec % 60 === 0) return `${isTokens ? 'Tok' : 'Req'}/${sec / 60}m`
  return `${isTokens ? 'Tok' : 'Req'}/${sec}s`
}

export function formatUserTokens(n: number): string {
  if (n >= 10000) {
    const v = n / 10000
    return `${Number.isInteger(v) ? v : v.toFixed(1).replace(/\.0$/, '')}万`
  }
  if (n >= 1000) return n.toLocaleString('zh-CN')
  return String(Math.round(n))
}

export function formatAdminTokens(n: number): string {
  if (n >= 1_000_000) {
    const v = n / 1_000_000
    return `${Number.isInteger(v) ? v : v.toFixed(1).replace(/\.0$/, '')}M`
  }
  if (n >= 1000) {
    const v = n / 1000
    return `${Number.isInteger(v) ? v : v.toFixed(1).replace(/\.0$/, '')}K`
  }
  return String(Math.round(n))
}

/** 0 means unlimited in QoS / legacy concurrency caps. */
export function formatConcCap(n: number): string {
  return n > 0 ? `≤ ${n}` : '不限'
}

export function formatConcPlain(n: number): string {
  return n > 0 ? String(n) : '不限'
}

/** A key's effective concurrency ceiling is capped by the stricter of per_key_max and per_user_max (0 = unlimited). */
export function effectiveKeyConcurrency(perKeyMax: number, perUserMax: number): number {
  if (perKeyMax > 0 && perUserMax > 0) return Math.min(perKeyMax, perUserMax)
  if (perKeyMax > 0) return perKeyMax
  if (perUserMax > 0) return perUserMax
  return 0
}

export function formatResetCountdown(resetAt: string | null | undefined, nowMs = Date.now()): string {
  if (!resetAt) return ''
  const target = Date.parse(resetAt)
  if (!Number.isFinite(target)) return ''
  const diffSec = Math.max(0, Math.ceil((target - nowMs) / 1000))
  if (diffSec < 60) return `${diffSec}s`
  if (diffSec < 3600) {
    const m = Math.floor(diffSec / 60)
    const s = diffSec % 60
    return s > 0 ? `${m}m${s}s` : `${m}m`
  }
  const h = Math.floor(diffSec / 3600)
  const m = Math.floor((diffSec % 3600) / 60)
  return m > 0 ? `${h}h${m}m` : `${h}h`
}

function toNormalized(item: RateUsageItem, unavailable: boolean): NormalizedWindowUsage {
  const pct = unavailable || item.limit <= 0 ? 0 : Math.min(100, Math.max(0, Math.round((item.used / item.limit) * 100)))
  const remaining = unavailable ? item.limit : Math.max(0, item.limit - item.used)
  return {
    window_seconds: item.window_seconds,
    limit: item.limit,
    used: item.used,
    reset_at: item.reset_at || null,
    unavailable,
    pct,
    remaining
  }
}

export function currentMinuteResetISO(nowMs = Date.now()): string {
  const sec = Math.floor(nowMs / 1000)
  return new Date((sec - (sec % 60) + 60) * 1000).toISOString()
}

export function applyBaseRPMToWindows(
  reqUsage: RateUsageItem[],
  baseRpm: number,
  baseRpmUsed: number,
  baseRpmUnavailable: boolean,
  usageUnavailable: boolean,
  nowMs = Date.now()
): { windows: NormalizedWindowUsage[]; rpmCappedByBase: boolean; policy60sLimit: number | null } {
  const list = reqUsage.map((item) => toNormalized(item, usageUnavailable))
  const idx60 = list.findIndex((w) => w.window_seconds === 60)
  const policy60sLimit = idx60 >= 0 ? list[idx60].limit : null
  let rpmCappedByBase = false

  if (baseRpm > 0) {
    if (idx60 >= 0) {
      if (baseRpm < list[idx60].limit) {
        rpmCappedByBase = true
        const unavail = baseRpmUnavailable || list[idx60].unavailable
        const used = baseRpmUnavailable ? 0 : baseRpmUsed
        const pct = unavail ? 0 : Math.min(100, Math.max(0, Math.round((used / baseRpm) * 100)))
        list[idx60] = {
          window_seconds: 60,
          limit: baseRpm,
          used,
          reset_at: currentMinuteResetISO(nowMs),
          unavailable: unavail,
          pct,
          remaining: unavail ? baseRpm : Math.max(0, baseRpm - used)
        }
      }
    } else {
      const pct = baseRpmUnavailable ? 0 : Math.min(100, Math.max(0, Math.round((baseRpmUsed / baseRpm) * 100)))
      list.push({
        window_seconds: 60,
        limit: baseRpm,
        used: baseRpmUnavailable ? 0 : baseRpmUsed,
        reset_at: currentMinuteResetISO(nowMs),
        unavailable: baseRpmUnavailable,
        pct,
        remaining: baseRpmUnavailable ? baseRpm : Math.max(0, baseRpm - baseRpmUsed)
      })
    }
  }

  list.sort((a, b) => a.window_seconds - b.window_seconds)
  return { windows: list, rpmCappedByBase, policy60sLimit }
}

export function normalizeTokenWindows(tokUsage: RateUsageItem[], usageUnavailable: boolean): NormalizedWindowUsage[] {
  return tokUsage.map((item) => toNormalized(item, usageUnavailable)).sort((a, b) => a.window_seconds - b.window_seconds)
}

export function mergeBottleneckWindows(
  keyUsage: NormalizedWindowUsage[],
  keyPolicyName: string | null,
  memberUsage: NormalizedWindowUsage[],
  memberPolicyName: string | null
): MergedWindowEntry[] {
  const secs = [...new Set([...keyUsage.map((w) => w.window_seconds), ...memberUsage.map((w) => w.window_seconds)])].sort((a, b) => a - b)
  return secs.map((sec) => {
    const kw = keyUsage.find((w) => w.window_seconds === sec)
    const mw = memberUsage.find((w) => w.window_seconds === sec)
    if (kw && !mw) {
      return {
        window_seconds: sec,
        hasDualLayer: false,
        bottleneck: 'key',
        primary: { ...kw, policyName: keyPolicyName, layer: 'key' },
        secondary: null
      }
    }
    if (!kw && mw) {
      return {
        window_seconds: sec,
        hasDualLayer: false,
        bottleneck: 'member',
        primary: { ...mw, policyName: memberPolicyName, layer: 'member' },
        secondary: null
      }
    }
    const k = kw!
    const m = mw!
    const anyUnavailable = k.unavailable || m.unavailable
    const keyTighter = anyUnavailable
      ? k.limit <= m.limit
      : k.remaining < m.remaining || (k.remaining === m.remaining && k.pct >= m.pct)
    if (keyTighter) {
      return {
        window_seconds: sec,
        hasDualLayer: true,
        bottleneck: 'key',
        primary: { ...k, policyName: keyPolicyName, layer: 'key' },
        secondary: { ...m, policyName: memberPolicyName, layer: 'member' }
      }
    }
    return {
      window_seconds: sec,
      hasDualLayer: true,
      bottleneck: 'member',
      primary: { ...m, policyName: memberPolicyName, layer: 'member' },
      secondary: { ...k, policyName: keyPolicyName, layer: 'key' }
    }
  })
}

export function computeStaticKeyCaps(summary: MyKeyLimitSummary | undefined): {
  effectiveConc: number | null
  shortestReq: RateRuleItem | null
  shortestTok: RateRuleItem | null
  extraWindowCount: number
} {
  if (!summary) {
    return { effectiveConc: null, shortestReq: null, shortestTok: null, extraWindowCount: 0 }
  }
  const req = [...(summary.request_rules ?? [])].sort((a, b) => a.window_seconds - b.window_seconds)
  const tok = [...(summary.token_rules ?? [])].sort((a, b) => a.window_seconds - b.window_seconds)
  return {
    effectiveConc: summary.effective_concurrency,
    shortestReq: req[0] ?? null,
    shortestTok: tok[0] ?? null,
    extraWindowCount: Math.max(0, req.length - 1) + Math.max(0, tok.length - 1)
  }
}

export interface MemberEffectiveSummary {
  qosEnabled: boolean
  effectiveConcurrency: number
  shortestReq: RateRuleItem | null
  shortestTok: RateRuleItem | null
  rpmCappedByBase: boolean
  policy60sLimit: number | null
  legacyConcurrencyIgnored: boolean
  hasConflict: boolean
  extraWindowCount: number
}

export function computeMemberEffectiveView(row: MemberLimits): MemberEffectiveSummary {
  const gov = row.governance
  const qosEnabled = Boolean(gov?.qos_enabled)
  const effectiveConcurrency = gov ? gov.effective_concurrency : row.concurrency

  const reqRules = [...(gov?.request_rules ?? [])]
  const tokRules = [...(gov?.token_rules ?? [])].sort((a, b) => a.window_seconds - b.window_seconds)
  const idx60 = reqRules.findIndex((r) => r.window_seconds === 60)
  const policy60sLimit = idx60 >= 0 ? reqRules[idx60].limit : null
  let rpmCappedByBase = false

  if (row.rpm_limit > 0) {
    if (idx60 >= 0) {
      if (row.rpm_limit < reqRules[idx60].limit) {
        rpmCappedByBase = true
        reqRules[idx60] = { window_seconds: 60, limit: row.rpm_limit }
      }
    } else {
      reqRules.push({ window_seconds: 60, limit: row.rpm_limit })
    }
  }
  reqRules.sort((a, b) => a.window_seconds - b.window_seconds)

  const legacyConcurrencyIgnored = qosEnabled && row.concurrency > 0 && (gov?.per_user_max ?? row.concurrency) !== row.concurrency
  return {
    qosEnabled,
    effectiveConcurrency,
    shortestReq: reqRules[0] ?? null,
    shortestTok: tokRules[0] ?? null,
    rpmCappedByBase,
    policy60sLimit,
    legacyConcurrencyIgnored,
    hasConflict: rpmCappedByBase,
    extraWindowCount: Math.max(0, reqRules.length - 1) + Math.max(0, tokRules.length - 1)
  }
}
