import { describe, expect, it } from 'vitest'
import { adminCreatePayload, adminUpdatePayload, blankForm, createPayload, customKeyProblem, endOfDayRFC3339, expiresInDays, formFromKey, updatePayload } from '../keyPayload'
import { keyModelsLabel } from '../keyModels'
import type { ApiKey } from '@/api/types'

const at = (y: number, m: number, d: number, h = 0, min = 0) => new Date(y, m - 1, d, h, min)

describe('a key\'s model scope in the administrator\'s payloads (#58)', () => {
  const scoped = (models: string[] | null) => formFromKey({ name: 'k', group_id: 1, quota: 0, expires_at: null, rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], models })

  it('create sends `models` only when some are checked', () => {
    expect(adminCreatePayload({ ...blankForm(), name: 'k', group_id: 1 })).not.toHaveProperty('models')
    expect(adminCreatePayload({ ...blankForm(), name: 'k', group_id: 1, models: ['gpt-5', 'gpt-4o'] }).models).toEqual(['gpt-5', 'gpt-4o'])
  })

  it('the form loads the scope sorted; null and absent read as not limited', () => {
    expect(scoped(['gpt-5', 'claude-sonnet-5-5']).models).toEqual(['claude-sonnet-5-5', 'gpt-5'])
    expect(scoped(null).models).toEqual([])
  })

  it('update sends `models` only when the set changed (order does not count); [] removes the scope', () => {
    const before = scoped(['gpt-4o', 'gpt-5'])
    expect(adminUpdatePayload(before, { ...before, models: ['gpt-5', 'gpt-4o'] })).toEqual({})
    expect(adminUpdatePayload(before, { ...before, models: ['gpt-5'] })).toEqual({ models: ['gpt-5'] })
    expect(adminUpdatePayload(before, { ...before, models: [] })).toEqual({ models: [] })
    expect(adminUpdatePayload(before, { ...before, name: 'n' })).toEqual({ name: 'n' })
    // the member's own update never carries a scope
    expect(updatePayload(before, { ...before, models: [] })).toEqual({})
  })

  it('a list cell: 全部 when not limited, up to two codes spelled out, else counted with every code in the tooltip', () => {
    const t = (key: string, named?: Record<string, unknown>) => (key === 'adminKeys.models.all' ? '全部' : `${named?.n} 个模型`)
    expect(keyModelsLabel(null, t)).toEqual({ scoped: false, text: '全部', title: '' })
    expect(keyModelsLabel([], t)).toEqual({ scoped: false, text: '全部', title: '' })
    expect(keyModelsLabel(['gpt-5', 'gpt-4o'], t)).toEqual({ scoped: true, text: 'gpt-4o, gpt-5', title: 'gpt-4o\ngpt-5' })
    expect(keyModelsLabel(['gpt-5', 'gpt-4o', 'claude-sonnet-5-5'], t)).toEqual({ scoped: true, text: '3 个模型', title: 'claude-sonnet-5-5\ngpt-4o\ngpt-5' })
  })
})

describe('the platform administrator\'s create payload (POST /admin/members/:id/keys)', () => {
  it('a generated key sends no `key`; the expiry is the end of the picked local day, as expires_at', () => {
    const f = { ...blankForm(), name: ' 生产 ', group_id: 2, quota: '50', expires: '2026-12-31', ip_whitelist: ' 10.1.2.0/24 \n\n10.9.9.9 ', ip_blacklist: '10.1.2.66', rate_limit_1d: '20' }
    expect(adminCreatePayload(f)).toEqual({
      name: '生产',
      group_id: 2,
      quota: 50,
      expires_at: endOfDayRFC3339('2026-12-31'),
      ip_whitelist: ['10.1.2.0/24', '10.9.9.9'],
      ip_blacklist: ['10.1.2.66'],
      rate_limit_5h: 0,
      rate_limit_1d: 20,
      rate_limit_7d: 0
    })
  })

  it('a typed-in value goes in `key` (trimmed); no date means no expires_at and never expires_in_days', () => {
    const p = adminCreatePayload({ ...blankForm(), name: 'k', group_id: 1, key_mode: 'custom', custom_key: ' sk-carried-over-value-123 ' })
    expect(p.key).toBe('sk-carried-over-value-123')
    expect(p).not.toHaveProperty('custom_key')
    expect(p).not.toHaveProperty('expires_at')
    expect(p).not.toHaveProperty('expires_in_days')
    expect(p).toMatchObject({ ip_whitelist: [], ip_blacklist: [] })
  })
})

describe('expires_in_days (B1)', () => {
  it('counts calendar days from today, whatever the time of day (03:31, picking tomorrow -> 1, +2 -> 2)', () => {
    const now = at(2026, 11, 21, 3, 31)
    expect(expiresInDays('2026-11-22', now)).toBe(1)
    expect(expiresInDays('2026-11-23', now)).toBe(2)
    expect(expiresInDays('2026-12-21', now)).toBe(30)
  })

  it('late evening gives the same answer (no ceil() drift)', () => {
    expect(expiresInDays('2026-11-22', at(2026, 11, 21, 23, 58))).toBe(1)
    expect(expiresInDays('2026-11-22', at(2026, 11, 21, 0, 1))).toBe(1)
  })

  it('never below 1, also across a DST change', () => {
    expect(expiresInDays('2026-11-21', at(2026, 11, 21, 12))).toBe(1)
    expect(expiresInDays('2026-11-01', at(2026, 11, 21))).toBe(1)
    expect(expiresInDays('2026-03-30', at(2026, 3, 27, 12))).toBe(3)
  })

  it('create payload carries expires_in_days only when a date is set', () => {
    const f = { ...blankForm(), name: ' k ', group_id: 1, expires: '2026-11-22' }
    expect(createPayload(f, at(2026, 11, 21, 3, 31))).toMatchObject({ name: 'k', group_id: 1, expires_in_days: 1 })
    expect(createPayload({ ...f, expires: '' })).not.toHaveProperty('expires_in_days')
  })
})

describe('typed-in key value (migration of existing keys)', () => {
  it('custom_key is sent only in custom mode, trimmed', () => {
    const f = { ...blankForm(), name: 'k', group_id: 1 }
    expect(createPayload(f)).not.toHaveProperty('custom_key')
    // A value left over from custom mode is not sent once the user switched back to auto.
    expect(createPayload({ ...f, custom_key: 'sk-legacy-0123456789abcdef' })).not.toHaveProperty('custom_key')
    expect(createPayload({ ...f, key_mode: 'custom', custom_key: ' sk-legacy-0123456789abcdef\n' })).toMatchObject({ custom_key: 'sk-legacy-0123456789abcdef' })
  })

  it('mirrors upstream ValidateCustomKey: 16..128 of [A-Za-z0-9_-]; white space only around the value is ignored', () => {
    expect(customKeyProblem('')).toBe('required')
    expect(customKeyProblem(' \n\t')).toBe('required')
    expect(customKeyProblem('a'.repeat(15))).toBe('tooShort')
    expect(customKeyProblem('a'.repeat(16))).toBeNull()
    expect(customKeyProblem(`  ${'a'.repeat(16)}  `)).toBeNull()
    expect(customKeyProblem('Aa0_-'.repeat(25) + 'xyz')).toBeNull() // 128
    expect(customKeyProblem('a'.repeat(129))).toBe('tooLong')
    for (const bad of ['sk-has space-0123456789', 'sk-0123456789.abcdef', 'sk-0123456789abcdef=', 'sk-密钥0123456789abcdef', 'sk-0123456789abcdé', 'sk-0123\n456789abcdef']) {
      expect(customKeyProblem(bad), bad).toBe('invalidChars')
    }
  })

  it('an existing key never carries a key choice into the edit form or the update', () => {
    const f = formFromKey(key())
    expect(f).toMatchObject({ key_mode: 'auto', custom_key: '' })
    expect(updatePayload(f, { ...f, key_mode: 'custom', custom_key: 'sk-legacy-0123456789abcdef' })).toEqual({})
  })
})

const key = (over: Partial<ApiKey> = {}): ApiKey =>
  ({
    id: 1, user_id: 1, key: 'sk-x', name: 'A &amp; B', group_id: 3, status: 'active', ip_whitelist: ['10.0.0.1'], ip_blacklist: null,
    last_used_at: null, last_used_ip: null, quota: 50, quota_used: 0, expires_at: '2026-12-02T19:28:24Z', created_at: '', updated_at: '',
    current_concurrency: 0, rate_limit_5h: 0, rate_limit_1d: 5, rate_limit_7d: 0, usage_5h: 0, usage_1d: 0, usage_7d: 0,
    window_5h_start: null, window_1d_start: null, window_7d_start: null, ...over
  }) as ApiKey

describe('update payload (B2/M1: only changed fields)', () => {
  it('formFromKey decodes the escaped name and handles null IP lists', () => {
    const f = formFromKey(key())
    expect(f.name).toBe('A & B')
    expect(f.ip_blacklist).toBe('')
    expect(f.ip_whitelist).toBe('10.0.0.1')
  })

  it('nothing changed -> empty body', () => {
    const f = formFromKey(key())
    expect(updatePayload(f, { ...f })).toEqual({})
  })

  it('renaming sends only name: no group_id, no expires_at', () => {
    const f = formFromKey(key())
    expect(updatePayload(f, { ...f, name: 'New' })).toEqual({ name: 'New' })
  })

  it('a changed date sends end-of-local-day RFC3339', () => {
    const f = formFromKey(key())
    const body = updatePayload(f, { ...f, expires: '2027-01-15' })
    expect(body).toEqual({ expires_at: endOfDayRFC3339('2027-01-15') })
    expect(body.expires_at).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/)
    expect(new Date(body.expires_at!).getHours()).toBe(23)
    expect(new Date(body.expires_at!).getMinutes()).toBe(59)
  })

  it("clearing the date sends '' ; an unchanged date is never resent", () => {
    const f = formFromKey(key())
    expect(updatePayload(f, { ...f, expires: '' })).toEqual({ expires_at: '' })
    expect(updatePayload(f, { ...f, name: 'x' })).not.toHaveProperty('expires_at')
  })

  it('group, quota, IP lists and limits are sent individually, only when changed', () => {
    const f = formFromKey(key())
    expect(updatePayload(f, { ...f, group_id: 2 })).toEqual({ group_id: 2 })
    expect(updatePayload(f, { ...f, quota: '' })).toEqual({ quota: 0 })
    expect(updatePayload(f, { ...f, ip_whitelist: '' })).toEqual({ ip_whitelist: [] })
    expect(updatePayload(f, { ...f, ip_blacklist: '1.2.3.4\n\n 5.6.7.8 ' })).toEqual({ ip_blacklist: ['1.2.3.4', '5.6.7.8'] })
    expect(updatePayload(f, { ...f, rate_limit_5h: '9' })).toEqual({ rate_limit_5h: 9 })
  })
})
