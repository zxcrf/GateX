import { describe, expect, it } from 'vitest'
import type { MemberLimits } from '@/api/limits'
import {
  applyBaseRPMToWindows,
  computeMemberEffectiveView,
  effectiveKeyConcurrency,
  formatConcCap,
  formatConcPlain,
  mergeBottleneckWindows,
  normalizeTokenWindows
} from '../limitsBottleneck'

const baseMember = (over: Partial<MemberLimits> = {}): MemberLimits => ({
  id: 4,
  team_id: 3,
  gatex_user_id: 3,
  role: 'team_member',
  status: 'active',
  native_user_id: 1004,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  effective_status: 'active',
  display_status: 'active',
  balance: 100,
  person: { id: 3, email: 'bob@gatex.dev', display_name: 'Bob', status: 'active', must_change_password: false },
  team: { id: 3, code: 'platform', name: '平台组', parent_id: 2, kind: 'business', status: 'active', path: '/1/2/3/', depth: 2, created_at: '', updated_at: '' },
  concurrency: 3,
  rpm_limit: 0,
  platform_quotas: [],
  limits_version: '0123456789abcdef',
  ...over
})

describe('limitsBottleneck helpers', () => {
  it('formats 0 concurrency caps as 不限', () => {
    expect(formatConcCap(0)).toBe('不限')
    expect(formatConcCap(10)).toBe('≤ 10')
    expect(formatConcPlain(0)).toBe('不限')
    expect(formatConcPlain(10)).toBe('10')
    expect(effectiveKeyConcurrency(12, 4)).toBe(4)
    expect(effectiveKeyConcurrency(0, 4)).toBe(4)
    expect(effectiveKeyConcurrency(10, 20)).toBe(10)
    expect(effectiveKeyConcurrency(10, 0)).toBe(10)
    expect(effectiveKeyConcurrency(0, 0)).toBe(0)
  })

  it('merges dual-layer windows by smallest remaining capacity, tie-breaks by pct, and falls back to limit when unavailable', () => {
    const keyReq = applyBaseRPMToWindows(
      [
        { window_seconds: 60, limit: 50, used: 48, reset_at: '2026-01-01T00:01:00Z' },
        { window_seconds: 300, limit: 100, used: 50, reset_at: '2026-01-01T00:05:00Z' }
      ],
      0,
      0,
      false,
      false
    ).windows
    const memReq = applyBaseRPMToWindows(
      [
        { window_seconds: 60, limit: 100, used: 96, reset_at: '2026-01-01T00:01:00Z' },
        { window_seconds: 300, limit: 200, used: 150, reset_at: '2026-01-01T00:05:00Z' },
        { window_seconds: 3600, limit: 1000, used: 200, reset_at: '2026-01-01T01:00:00Z' }
      ],
      0,
      0,
      false,
      false
    ).windows

    const merged = mergeBottleneckWindows(keyReq, 'Key档', memReq, '账号档')
    expect(merged.map((w) => w.window_seconds)).toEqual([60, 300, 3600])
    expect(merged[0].bottleneck).toBe('key')
    expect(merged[0].hasDualLayer).toBe(true)
    expect(merged[1].bottleneck).toBe('member') // same remaining (50), higher pct (75% vs 50%)
    expect(merged[2].hasDualLayer).toBe(false)
    expect(merged[2].bottleneck).toBe('member')

    const keyUnavail = normalizeTokenWindows([{ window_seconds: 60, limit: 80000, used: 0, reset_at: '' }], true)
    const memUnavail = normalizeTokenWindows([{ window_seconds: 60, limit: 50000, used: 0, reset_at: '' }], true)
    const tokMerged = mergeBottleneckWindows(keyUnavail, 'Key', memUnavail, 'Member')
    expect(tokMerged[0].bottleneck).toBe('member') // smaller limit wins on unavailable
  })

  it('applies stricter base_rpm onto the 60s window and handles absent 60s rule and unavailable flag', () => {
    const stricter = applyBaseRPMToWindows([{ window_seconds: 60, limit: 300, used: 50, reset_at: '' }], 60, 20, false, false)
    expect(stricter.rpmCappedByBase).toBe(true)
    expect(stricter.policy60sLimit).toBe(300)
    expect(stricter.windows[0]).toMatchObject({ window_seconds: 60, limit: 60, used: 20, unavailable: false })

    const looser = applyBaseRPMToWindows([{ window_seconds: 60, limit: 30, used: 10, reset_at: '' }], 60, 20, false, false)
    expect(looser.rpmCappedByBase).toBe(false)
    expect(looser.windows[0].limit).toBe(30)

    const synthesized = applyBaseRPMToWindows([{ window_seconds: 3600, limit: 500, used: 10, reset_at: '' }], 60, 0, true, false)
    expect(synthesized.windows.map((w) => w.window_seconds)).toEqual([60, 3600])
    expect(synthesized.windows[0]).toMatchObject({ limit: 60, unavailable: true })
  })

  it('resolves member effective concurrency and flags only base RPM tightening as conflict', () => {
    const qosOff = computeMemberEffectiveView(
      baseMember({
        concurrency: 5,
        rpm_limit: 60,
        governance: {
          effective_concurrency: 5,
          qos_enabled: false,
          per_user_max: 20,
          per_key_max: 10,
          is_vip: false,
          request_rules: [{ window_seconds: 60, limit: 300 }],
          token_rules: [],
          key_count: 2,
          custom_rule_key_count: 0
        }
      })
    )
    expect(qosOff.effectiveConcurrency).toBe(5)
    expect(qosOff.rpmCappedByBase).toBe(true)
    expect(qosOff.hasConflict).toBe(true)
    expect(qosOff.legacyConcurrencyIgnored).toBe(false)

    const qosOnUnlimited = computeMemberEffectiveView(
      baseMember({
        concurrency: 500,
        rpm_limit: 0,
        governance: {
          effective_concurrency: 0,
          qos_enabled: true,
          per_user_max: 0,
          per_key_max: 0,
          is_vip: true,
          request_rules: [{ window_seconds: 60, limit: 100 }],
          token_rules: [],
          key_count: 1,
          custom_rule_key_count: 1
        }
      })
    )
    expect(qosOnUnlimited.effectiveConcurrency).toBe(0)
    expect(qosOnUnlimited.legacyConcurrencyIgnored).toBe(true)
    expect(qosOnUnlimited.hasConflict).toBe(false)
    expect(qosOnUnlimited.shortestTok).toBeNull()
  })
})
