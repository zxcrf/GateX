import { beforeEach, describe, expect, it } from 'vitest'
import { createRatePolicy, deleteRateBinding, deleteRatePolicy, effectiveRateLimits, listRateBindings, listRatePolicies, putRateBinding, updateRatePolicy, type RatePolicyInput, type Weekday } from '../ratePolicies'
import { listTeamKeys } from '../teamKeys'
import { loginAs } from '@/views/keys/__tests__/helpers'

const fails = async (p: Promise<unknown>, status: number, reason?: string) => {
  const e = (await p.then(() => null, (x: unknown) => x)) as { status: number; reason?: string; message?: string } | null
  expect(e).not.toBeNull()
  expect(e!.status).toBe(status)
  if (reason !== undefined) expect(e!.reason ?? '').toBe(reason)
  return e!
}

const input = (over: Partial<RatePolicyInput> = {}): RatePolicyInput => ({ name: '新策略', description: '', is_default: false, request_rules: [], token_rules: [], ...over })

beforeEach(async () => {
  await loginAs('admin@gatex.dev')
})

describe('mock rate-limit policies match handlers_rate.go', () => {
  it('lists the default first, then by name, with binding counts', async () => {
    const ps = await listRatePolicies()
    expect(ps.map((p) => [p.name, p.is_default, p.member_count, p.key_count])).toEqual([
      ['标准', true, 0, 0],
      ['豁免', false, 1, 0],
      ['高频', false, 1, 1]
    ])
  })

  it('a non-administrator is refused', async () => {
    await loginAs('alice@gatex.dev')
    await fails(listRatePolicies(), 403, 'FORBIDDEN')
  })

  it('stores the rules sorted by window and refuses what rules.go refuses', async () => {
    const p = await createRatePolicy(input({ name: '  排序  ', request_rules: [{ limit: 100, window_seconds: 3600 }, { limit: 5, window_seconds: 1 }] }))
    expect(p.name).toBe('排序')
    expect(p.request_rules.map((r) => r.window_seconds)).toEqual([1, 3600])
    await fails(createRatePolicy(input({ name: '重复窗口', token_rules: [{ limit: 1, window_seconds: 60 }, { limit: 2, window_seconds: 60 }] })), 400, 'GATEX_RATE_INVALID_POLICY')
    await fails(createRatePolicy(input({ name: '窗口过长', request_rules: [{ limit: 1, window_seconds: 86401 }] })), 400, 'GATEX_RATE_INVALID_POLICY')
    await fails(createRatePolicy(input({ name: '额度为零', request_rules: [{ limit: 0, window_seconds: 60 }] })), 400, 'GATEX_RATE_INVALID_POLICY')
    const six = Array.from({ length: 6 }, (_, i) => ({ limit: 1, window_seconds: i + 1 }))
    await fails(createRatePolicy(input({ name: '六条', request_rules: six })), 400, 'GATEX_RATE_INVALID_POLICY')
    await fails(createRatePolicy(input({ name: '高频' })), 409, 'GATEX_RATE_POLICY_NAME_TAKEN')
  })

  it('scheduled periods: stored with their zone, kept by an update without them, validated like schedule.go', async () => {
    const night = { name: '夜间', days: [7, 1, 1] as Weekday[], start: '22:00', end: '08:00', request_rules: [{ limit: 5000, window_seconds: 60 }], token_rules: [] }
    const p = await createRatePolicy(input({ name: '潮汐', request_rules: [{ limit: 200, window_seconds: 60 }], schedules: [night], timezone: 'Asia/Shanghai' }))
    expect(p.timezone).toBe('Asia/Shanghai')
    expect(p.schedules[0].days).toEqual([1, 7])
    // An update that leaves schedules out keeps them and the zone (a client that predates them).
    const kept = await updateRatePolicy(p.id, input({ name: '潮汐', request_rules: [{ limit: 300, window_seconds: 60 }] }))
    expect(kept.schedules).toHaveLength(1)
    expect(kept.timezone).toBe('Asia/Shanghai')
    expect((await updateRatePolicy(p.id, input({ name: '潮汐', schedules: [] }))).schedules).toEqual([])

    const bad = async (over: Partial<RatePolicyInput>, text: string) => {
      const e = await fails(createRatePolicy(input({ name: '坏时段', ...over })), 400, 'GATEX_RATE_INVALID_POLICY')
      expect(e.message).toContain(text)
    }
    await bad({ schedules: [{ ...night, days: [] }] }, 'period 1: pick at least one day')
    await bad({ schedules: [night, { ...night, start: '24:00' }] }, 'period 2')
    await bad({ schedules: [{ ...night, request_rules: [{ limit: 0, window_seconds: 60 }] }] }, 'period 1: request limit')
    await bad({ schedules: [night], timezone: 'Local' }, 'timezone')
  })

  it('marking a policy default moves the flag', async () => {
    const p = await createRatePolicy(input({ name: '新默认', is_default: true }))
    const ps = await listRatePolicies()
    expect(ps.filter((x) => x.is_default).map((x) => x.id)).toEqual([p.id])
    await updateRatePolicy(1, input({ name: '标准', is_default: true }))
    expect((await listRatePolicies()).filter((x) => x.is_default).map((x) => x.name)).toEqual(['标准'])
  })

  it('a bound policy cannot be deleted; an unbound one can', async () => {
    await fails(deleteRatePolicy(2), 409, 'GATEX_RATE_POLICY_IN_USE')
    await deleteRatePolicy(1)
    expect((await listRatePolicies()).map((p) => p.id)).not.toContain(1)
    await fails(deleteRatePolicy(1), 404, 'GATEX_RATE_POLICY_NOT_FOUND')
  })
})

describe('mock rate-limit bindings', () => {
  it('lists bindings with the person, team and key, filtered by type, policy and search', async () => {
    const all = await listRateBindings({ page: 1, page_size: 20 })
    expect(all.total).toBe(3)
    const key = all.items.find((b) => b.target_type === 'api_key')!
    expect(key).toMatchObject({ policy_name: '高频', email: 'bob@gatex.dev', team_name: '平台组', gone: false })
    expect(key.key_name).not.toBe('')
    expect((await listRateBindings({ page: 1, page_size: 20, target_type: 'member' })).total).toBe(2)
    expect((await listRateBindings({ page: 1, page_size: 20, policy_id: 3 })).items.map((b) => b.email)).toEqual(['alice@gatex.dev'])
    expect((await listRateBindings({ page: 1, page_size: 20, search: 'ALICE' })).total).toBe(1)
  })

  it('binding a target again replaces its policy; unbinding removes it', async () => {
    const first = await putRateBinding({ target_type: 'member', target_id: 6, policy_id: 2 })
    const again = await putRateBinding({ target_type: 'member', target_id: 6, policy_id: 3 })
    expect(again.id).toBe(first.id)
    expect(again.policy_name).toBe('豁免')
    await deleteRateBinding(again.id)
    expect((await listRateBindings({ page: 1, page_size: 20, search: 'newbie' })).total).toBe(0)
    await fails(deleteRateBinding(again.id), 404)
  })

  it('refuses a missing target or policy', async () => {
    await fails(putRateBinding({ target_type: 'member', target_id: 999, policy_id: 2 }), 404, 'GATEX_RATE_TARGET_NOT_FOUND')
    await fails(putRateBinding({ target_type: 'api_key', target_id: 999999, policy_id: 2 }), 404, 'GATEX_RATE_TARGET_NOT_FOUND')
    await fails(putRateBinding({ target_type: 'member', target_id: 6, policy_id: 999 }), 404, 'GATEX_RATE_POLICY_NOT_FOUND')
  })

  it('effective: a binding, the default for an unbound member, nothing for an unbound key', async () => {
    expect((await effectiveRateLimits({ type: 'member', id: 4 })).member).toMatchObject({ source: 'binding', policy: { name: '高频' } })
    const def = (await effectiveRateLimits({ type: 'member', id: 6 })).member!
    expect(def).toMatchObject({ source: 'default', policy: { name: '标准' }, binding_id: 0 })
    expect(def.request_usage.map((u) => [u.limit, u.used])).toEqual([
      [60, 0],
      [1000, 0]
    ])
    const bound = (await listRateBindings({ page: 1, page_size: 20, target_type: 'api_key' })).items[0].target_id
    expect((await effectiveRateLimits({ type: 'api_key', id: bound })).api_key).toMatchObject({ source: 'binding', policy: { name: '高频' } })
    const keys = await listTeamKeys(1, { subtree: true, member_id: 4, page: 1, page_size: 100 })
    const unbound = keys.items.find((k) => k.id !== bound)!
    const view = await effectiveRateLimits({ type: 'api_key', id: unbound.id })
    expect(view.api_key).toMatchObject({ source: 'none', policy: null })
    // A key also shows its owner's member row.
    expect(view.member).toMatchObject({ id: 4, source: 'binding' })
  })
})
