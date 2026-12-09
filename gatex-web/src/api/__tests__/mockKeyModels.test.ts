import { describe, expect, it } from 'vitest'
import { adminCreateMemberKey, adminDeleteMemberKey, adminMemberModels, adminUpdateMemberKey, ownKeyModels } from '../teamKeys'
import { memberKeys } from '../team'
import { http } from '../http'
import { errorMessage } from '../errors'
import { keyScopes, keysOf } from '../mock/userData'
import { loginAs } from '@/views/keys/__tests__/helpers'

/**
 * The mock's key model scope (#58) follows teamsvc: the choices are the member's callable models (published, open to
 * everybody or granted to the member); a scope is checked whole and refused naming the codes the member cannot call;
 * codes match without regard to case and are stored as the catalogue spells them; `models: []` removes a scope.
 */

const rejects = async (p: Promise<unknown>) => (await p.then(() => null, (e: unknown) => e)) as { status: number; reason?: string; data?: { models?: string[] } } | null
const CALLABLE = ['claude-sonnet-5-5', 'gpt-4o', 'gpt-5', 'text-embedding-3-large']
const base = { name: 'k', group_id: 1, quota: 0, ip_whitelist: [], ip_blacklist: [], rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0 }

describe('the mock key model scope', () => {
  it('the choices: a member\'s callable models, for the platform administrator only', async () => {
    await loginAs('admin@gatex.dev')
    expect(await adminMemberModels(2)).toEqual(CALLABLE)
    await loginAs('alice@gatex.dev')
    const e = await rejects(adminMemberModels(4))
    expect([e?.status, e?.reason]).toEqual([403, 'GATEX_PLATFORM_ONLY'])
  })

  it('create: a scope with a code the member cannot call is refused whole, naming it, and creates no key', async () => {
    await loginAs('admin@gatex.dev')
    const before = keysOf(2).length
    const e = await rejects(adminCreateMemberKey(2, { ...base, models: ['gpt-5', 'claude-opus-5-5', 'no-such-model'] }))
    expect([e?.status, e?.reason]).toEqual([400, 'GATEX_KEY_MODELS_INVALID'])
    expect(e?.data?.models).toEqual(['claude-opus-5-5', 'no-such-model'])
    expect(errorMessage(e)).toBe('该成员不能调用以下模型，不能加入密钥的可用模型：claude-opus-5-5、no-such-model')
    expect(keysOf(2)).toHaveLength(before)
  })

  it('create, change, clear and delete; codes are stored as the catalogue spells them', async () => {
    await loginAs('admin@gatex.dev')
    const k = await adminCreateMemberKey(2, { ...base, models: [' GPT-5 ', 'gpt-4o', 'gpt-5'] })
    expect(k.models).toEqual(['gpt-4o', 'gpt-5'])
    expect(keyScopes.get(k.id)).toEqual(['gpt-4o', 'gpt-5'])
    expect((await memberKeys(2, { page: 1, page_size: 100 })).items.find((x) => x.id === k.id)?.models).toEqual(['gpt-4o', 'gpt-5'])

    // only the scope: upstream's update is not needed
    expect((await adminUpdateMemberKey(k.id, { models: ['claude-sonnet-5-5'] })).models).toEqual(['claude-sonnet-5-5'])
    expect((await adminUpdateMemberKey(k.id, { name: 'renamed' })).models).toEqual(['claude-sonnet-5-5'])
    expect((await adminUpdateMemberKey(k.id, { models: [] })).models).toBeNull()
    expect(keyScopes.has(k.id)).toBe(false)

    await adminUpdateMemberKey(k.id, { models: ['gpt-5'] })
    expect((await adminDeleteMemberKey(k.id)).models).toEqual(['gpt-5'])
    expect(keyScopes.has(k.id)).toBe(false)
  })

  it('a member reads the scopes of its own keys only, by key id', async () => {
    await loginAs('alice@gatex.dev')
    const own = keysOf(2)[0].id
    keyScopes.set(own, ['gpt-5'])
    keyScopes.set(keysOf(4)[0].id, ['gpt-4o'])
    expect(await ownKeyModels()).toEqual({ [own]: ['gpt-5'] })
    // the wire shape: { keys: { "<id>": [codes] } }
    expect((await http.get('/gatex/team/me/key-models')).data).toEqual({ keys: { [String(own)]: ['gpt-5'] } })
  })
})
