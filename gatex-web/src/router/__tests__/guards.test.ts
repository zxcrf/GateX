import { AxiosError, type AxiosAdapter } from 'axios'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { http } from '@/api/http'
import type { Role } from '@/api/types'
import * as storage from '@/session/storage'
import { createAppRouter } from '../index'
import { resolveAccess, type AccessState } from '../guards'
import { routes } from '../routes'
import { currentMember, teamContext } from '@/api/__tests__/fixtures'

const meta = (name: string) => routes.find((r) => r.name === name)!.meta!

const anonymous: AccessState = { hasGatexSession: false, hasUpstreamToken: false, roles: [] }
const sessionOnly: AccessState = { hasGatexSession: true, hasUpstreamToken: false, roles: [] }
const asRole = (...roles: Role[]): AccessState => ({ hasGatexSession: true, hasUpstreamToken: true, roles })
const member = asRole('team_member')
const teamAdmin = asRole('team_admin')
const platformAdmin = asRole('platform_admin', 'team_admin')

describe('resolveAccess matrix', () => {
  const pub = meta('login')
  const sess = meta('select-team')
  const mem = meta('dashboard')
  const restricted = meta('team-members')

  it.each([
    ['anonymous', anonymous, [true, 'login', 'login', 'login']],
    ['session-without-team', sessionOnly, [true, true, 'select-team', 'select-team']],
    ['member', member, [true, true, true, 'forbidden']],
    ['team_admin', teamAdmin, [true, true, true, true]],
    ['platform_admin', platformAdmin, [true, true, true, true]]
  ] as const)('%s', (_n, state, expected) => {
    const results = [pub, sess, mem, restricted].map((m) => {
      const r = resolveAccess(m, '/x', state)
      return r === true ? true : (r as { name: string }).name
    })
    expect(results).toEqual([...expected])
  })

  it('keeps the original path in the redirect query', () => {
    expect(resolveAccess(mem, '/keys?a=1', anonymous)).toEqual({ name: 'login', query: { redirect: '/keys?a=1' } })
    expect(resolveAccess(mem, '/', sessionOnly)).toEqual({ name: 'select-team', query: {} })
  })

  it('platform_admin alone satisfies a platform_admin-only route', () => {
    expect(resolveAccess({ access: 'member', roles: ['platform_admin'] }, '/p', teamAdmin)).toEqual({ name: 'forbidden' })
    expect(resolveAccess({ access: 'member', roles: ['platform_admin'] }, '/p', platformAdmin)).toBe(true)
  })

  it('a page behind a configuration switch (Higress 迁移) does not exist while it is off: 404 at the same address', () => {
    const higress = meta('platform-higress-import')
    expect(higress.feature).toBe('higress_import')
    expect(resolveAccess(higress, '/platform/higress-import?a=1#h', platformAdmin)).toEqual({
      name: 'not-found',
      params: { pathMatch: ['platform', 'higress-import'] },
      query: { a: '1' },
      hash: '#h'
    })
    expect(resolveAccess(higress, '/platform/higress-import', { ...platformAdmin, features: { higress_import: false } })).toMatchObject({ name: 'not-found' })
    expect(resolveAccess(higress, '/platform/higress-import', { ...platformAdmin, features: { higress_import: true } })).toBe(true)
    // The role decides first: whoever may not see it is refused as before, switch or not.
    expect(resolveAccess(higress, '/platform/higress-import', { ...teamAdmin, features: { higress_import: true } })).toEqual({ name: 'forbidden' })
    expect(resolveAccess(higress, '/platform/higress-import', anonymous)).toMatchObject({ name: 'login' })
  })
})

describe('router integration', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
  })

  const seed = (opts: { platform?: boolean; memberRole?: 'team_admin' | 'team_member' | null }) => {
    storage.writeGatexSession({
      session_token: 'gxs_1',
      expires_at: new Date(Date.now() + 3600_000).toISOString(),
      user: { id: 1, email: 'a@b', display_name: 'A', must_change_password: false },
      memberships: []
    })
    if (opts.memberRole) {
      storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: opts.platform ? 'admin' : 'user' })
      storage.writeMember(currentMember({ member_id: 1, role: opts.memberRole, team: { id: 1, code: 'c', name: 'n', path: '/1/' }, native_user_id: 11, platform: opts.platform === true }))
    }
  }

  it('sends anonymous users to /login with redirect', async () => {
    const r = createAppRouter(createMemoryHistory())
    await r.push('/keys')
    expect(r.currentRoute.value.name).toBe('login')
    expect(r.currentRoute.value.query.redirect).toBe('/keys')
  })

  it('sends session-without-team to /select-team', async () => {
    seed({ memberRole: null })
    const r = createAppRouter(createMemoryHistory())
    await r.push('/dashboard')
    expect(r.currentRoute.value.name).toBe('select-team')
  })

  it('restores a member from storage and enforces roles', async () => {
    seed({ memberRole: 'team_member' })
    const r = createAppRouter(createMemoryHistory())
    await r.push('/dashboard')
    expect(r.currentRoute.value.name).toBe('dashboard')
    await r.push('/team/members')
    expect(r.currentRoute.value.name).toBe('forbidden')
  })

  it('lets a platform admin into team routes', async () => {
    seed({ memberRole: 'team_admin', platform: true })
    const r = createAppRouter(createMemoryHistory())
    await r.push('/team/dashboard')
    expect(r.currentRoute.value.name).toBe('team-dashboard')
  })

  it('the old 团队用量 address lands on the team dashboard and keeps its query', async () => {
    seed({ memberRole: 'team_admin' })
    const r = createAppRouter(createMemoryHistory())
    await r.push('/team/usage?team=3&subtree=1&range_from=2026-11-01&range_to=2026-11-10')
    expect(r.currentRoute.value.name).toBe('team-dashboard')
    expect(r.currentRoute.value.query).toEqual({ team: '3', subtree: '1', range_from: '2026-11-01', range_to: '2026-11-10' })
  })

  it('调用明细 by role: a member typing the team or the platform address lands on 403', async () => {
    seed({ memberRole: 'team_member' })
    const member = createAppRouter(createMemoryHistory())
    await member.push('/usage')
    expect(member.currentRoute.value.name).toBe('usage')
    await member.push('/usage/team?member=3')
    expect(member.currentRoute.value.name).toBe('forbidden')
    await member.push('/usage/all')
    expect(member.currentRoute.value.name).toBe('forbidden')
    await member.push('/team/dashboard')
    expect(member.currentRoute.value.name).toBe('forbidden')
    await member.push('/team/usage')
    expect(member.currentRoute.value.name).toBe('forbidden')
  })

  it('调用明细 by role: a team admin reaches the team list but not the platform one; the platform admin both', async () => {
    seed({ memberRole: 'team_admin' })
    const admin = createAppRouter(createMemoryHistory())
    await admin.push('/usage/team')
    expect(admin.currentRoute.value.name).toBe('usage-team')
    await admin.push('/usage/all')
    expect(admin.currentRoute.value.name).toBe('forbidden')

    localStorage.clear()
    setActivePinia(createPinia())
    seed({ memberRole: 'team_admin', platform: true })
    const platform = createAppRouter(createMemoryHistory())
    await platform.push('/usage/all')
    expect(platform.currentRoute.value.name).toBe('usage-all')
    await platform.push('/usage/team')
    expect(platform.currentRoute.value.name).toBe('usage-team')
  })

  it('unknown paths render not-found without redirecting', async () => {
    const r = createAppRouter(createMemoryHistory())
    await r.push('/nope')
    expect(r.currentRoute.value.name).toBe('not-found')
  })

  it('document.title follows the route', async () => {
    seed({ memberRole: 'team_member' })
    const r = createAppRouter(createMemoryHistory())
    await r.push('/dashboard')
    expect(document.title).toBe('仪表盘 · AIStack')
    await r.push('/nope')
    expect(document.title).toBe('页面不存在 · AIStack')
  })
})

describe('router integration: Higress 迁移 behind gatex.higress_import.enabled', () => {
  let serverSays = false
  let contextReads = 0
  const adapter: AxiosAdapter = async (config) => {
    if (String(config.url).split('?')[0] !== '/gatex/team/context') {
      throw new AxiosError('x', '404', config, null, { data: { code: 404, message: 'x' }, status: 404, statusText: '', headers: {}, config })
    }
    contextReads++
    const data = { ...teamContext({ memberId: 1, nativeUserId: 11, role: 'team_admin', platform: true }), higress_import: serverSays }
    return { data: { code: 0, message: 'success', data }, status: 200, statusText: '', headers: {}, config }
  }
  const original = http.defaults.adapter

  const seedAdmin = (stored: boolean | undefined) => {
    storage.writeGatexSession({
      session_token: 'gxs_1',
      expires_at: new Date(Date.now() + 3600_000).toISOString(),
      user: { id: 1, email: 'a@b', display_name: 'A', must_change_password: false },
      memberships: []
    })
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: 'admin' })
    storage.writeMember(
      currentMember({ member_id: 1, role: 'team_admin', team: { id: 1, code: 'c', name: 'n', path: '/1/' }, native_user_id: 11, platform: true, higress_import: stored })
    )
  }

  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
    serverSays = false
    contextReads = 0
    http.defaults.adapter = adapter
  })
  afterEach(() => {
    http.defaults.adapter = original
  })

  it('off (stored and on the server): the address shows 404 and stays as typed', async () => {
    seedAdmin(undefined)
    const r = createAppRouter(createMemoryHistory())
    await r.push('/platform/higress-import')
    expect(r.currentRoute.value.name).toBe('not-found')
    expect(r.currentRoute.value.fullPath).toBe('/platform/higress-import')
    expect(contextReads).toBe(1)
  })

  it('switched on since the context was stored: the server is asked once and the page opens', async () => {
    seedAdmin(false)
    serverSays = true
    const r = createAppRouter(createMemoryHistory())
    await r.push('/platform/higress-import')
    expect(r.currentRoute.value.name).toBe('platform-higress-import')
    expect(contextReads).toBe(1)
    expect(storage.readMember()?.higress_import).toBe(true)
  })

  it('on: the page opens without asking again; other pages never ask', async () => {
    seedAdmin(true)
    const r = createAppRouter(createMemoryHistory())
    await r.push('/platform/settings')
    await r.push('/platform/higress-import')
    expect(r.currentRoute.value.name).toBe('platform-higress-import')
    expect(contextReads).toBe(0)
  })

  it('a team admin is refused by role, without a read', async () => {
    seedAdmin(true)
    storage.writeMember(currentMember({ member_id: 1, role: 'team_admin', team: { id: 1, code: 'c', name: 'n', path: '/1/' }, native_user_id: 11, higress_import: true }))
    storage.writeUpstreamSession({ access_token: 't', refresh_token: 'r', expires_in: 3600 }, { id: 11, role: 'user' })
    const r = createAppRouter(createMemoryHistory())
    await r.push('/platform/higress-import')
    expect(r.currentRoute.value.name).toBe('forbidden')
    expect(contextReads).toBe(0)
  })
})
