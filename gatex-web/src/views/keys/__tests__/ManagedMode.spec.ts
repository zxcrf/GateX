import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { errorMessage } from '@/api/errors'
import { patchMe } from '@/api/gatexAuth'
import { http } from '@/api/http'
import { createKey, deleteKey, updateKey } from '@/api/keys'
import { setMockManagedMode } from '@/api/mock'
import { mockManagedMode } from '@/api/mock/managedModeData'
import { keysOf } from '@/api/mock/userData'
import { getSystemSwitches, setSystemSwitches } from '@/api/settings'
import { useSessionStore } from '@/stores/session'
import SettingsView from '@/views/platform/SettingsView.vue'
import ProfileView from '@/views/profile/ProfileView.vue'
import KeysView from '../KeysView.vue'
import TeamKeysView from '../TeamKeysView.vue'
import { $, $$, captureRequests, click, loginAs, menuItem, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

/**
 * 平台托管模式 (#59, `gatex_managed_mode` on 系统设置): members and team administrators only use their keys. The pages
 * stop offering what the server refuses (403 GATEX_MANAGED_MODE), and say why; the platform administrator is not held,
 * and a team administrator still switches the members' keys (D1). In the mock, alice administers 研发中心 (member 2) and
 * bob (member 4, team 3) is in its sub-team.
 */

vi.setConfig({ testTimeout: 15000 })

const BOB = 4
const BANNER = '密钥由平台管理员统一分配和管理，如需调整请联系管理员'
const REFUSED = '密钥和账号由平台管理员统一管理，如需调整请联系管理员'

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const loaded = () => waitFor(() => rows().length > 0 || !!$('[data-test^=list-]'))
const toasts = () => useToast().toasts.value.map((x) => x.message)
/** After the login: the administrator turns the mode on, and the session reads the team context again. */
const managed = async () => {
  setMockManagedMode(true)
  await useSessionStore().refreshTeamContext()
}
const refusal = async (p: Promise<unknown>) => {
  const e = await p.then(
    () => null,
    (x: unknown) => x
  )
  expect(e).toMatchObject({ status: 403, reason: 'GATEX_MANAGED_MODE' })
  expect(errorMessage(e)).toBe(REFUSED)
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
  cap = captureRequests()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('平台托管模式: the mock server', () => {
  it('the switch is off by default, written on 系统设置 by the platform administrator, and in the team context', async () => {
    const { session } = await loginAs('admin@gatex.dev')
    expect((await getSystemSwitches()).values.gatex_managed_mode).toBe(false)
    expect(session.member!.managed_mode).toBe(false)
    expect((await setSystemSwitches({ gatex_managed_mode: true })).values).toMatchObject({ gatex_managed_mode: true, model_plaza_enabled: true })
    expect(mockManagedMode()).toBe(true)
    await session.refreshTeamContext()
    expect(session.member!.managed_mode).toBe(true)
    // the platform administrator is not held
    expect(session.selfServiceHeld).toBe(false)
  })

  it('a team administrator is refused every write to their own keys and their name; reading and switching a member\'s key stay', async () => {
    const { session } = await loginAs('alice@gatex.dev')
    await managed()
    expect(session.selfServiceHeld).toBe(true)
    const own = keysOf(2)[0]
    const before = JSON.stringify(keysOf(2))
    await refusal(createKey({ name: 'new' }))
    await refusal(updateKey(own.id, { ip_whitelist: ['10.0.0.0/8'] }))
    await refusal(updateKey(own.id, { status: own.status === 'active' ? 'inactive' : 'active' }))
    await refusal(deleteKey(own.id))
    await refusal(http.patch(`/gatex/team/keys/${own.id}`, { status: 'inactive' }))
    await refusal(patchMe({ display_name: 'Alice Chen' }))
    expect(JSON.stringify(keysOf(2))).toBe(before)

    expect((await http.get('/keys')).status).toBe(200)
    const bobs = keysOf(BOB).find((k) => k.status === 'active')!
    expect((await http.patch(`/gatex/team/keys/${bobs.id}`, { status: 'inactive' })).status).toBe(200)
    expect(keysOf(BOB).find((k) => k.id === bobs.id)!.status).toBe('inactive')
  })

  it('a member is refused too; the platform administrator is not; off again, the member writes again', async () => {
    await loginAs('bob@gatex.dev')
    await managed()
    const own = keysOf(BOB)[0]
    await refusal(updateKey(own.id, { name: 'renamed' }))

    await loginAs('admin@gatex.dev', 0, { reset: false })
    expect(mockManagedMode()).toBe(true)
    const created = await createKey({ name: 'platform own' })
    await deleteKey(created.id)
    await patchMe({ display_name: 'Platform' })

    await loginAs('bob@gatex.dev', 0, { reset: false })
    setMockManagedMode(false)
    await useSessionStore().refreshTeamContext()
    expect(useSessionStore().selfServiceHeld).toBe(false)
    expect((await updateKey(own.id, { name: 'renamed' })).name).toBe('renamed')
  })
})

describe('平台托管模式: API 密钥', () => {
  it('a held member sees the banner, no 新建密钥, and only 复制 on each key', async () => {
    await mountView(KeysView, '/keys', 'alice@gatex.dev', 0, '/keys', managed)
    await loaded()
    expect(rows().length).toBeGreaterThan(0)
    expect($('[data-test=keys-managed]')!.textContent!.trim()).toBe(BANNER)
    expect($('[data-test=create-key]')).toBeNull()
    expect($$('[data-test=row-more]')).toHaveLength(0)
    const actions = rows().map((r) => [...r.querySelectorAll('[data-action]')].map((b) => b.getAttribute('data-action')))
    expect(actions.every((a) => a.length === 1 && a[0] === 'copy')).toBe(true)
    // nothing but the login and the team selection wrote
    expect(cap.calls.filter((c) => c.method !== 'GET' && !c.url.startsWith('/gatex/auth/'))).toEqual([])
  })

  it('the platform administrator keeps every action', async () => {
    await mountView(KeysView, '/keys', 'admin@gatex.dev', 0, '/keys', managed)
    await loaded()
    await waitFor(() => !!$('[data-test=create-key]'))
    expect($('[data-test=keys-managed]')).toBeNull()
  })

  it('turned on while the page is open: the refused delete says why in Chinese, and the page follows', async () => {
    await mountView(KeysView, '/keys', 'bob@gatex.dev')
    await loaded()
    expect($('[data-test=keys-managed]')).toBeNull()
    expect($('[data-test=create-key]')).not.toBeNull()
    const before = keysOf(BOB).length
    setMockManagedMode(true)
    click(await menuItem($$('[data-test=row-more]')[0], '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes(REFUSED))
    await waitFor(() => !!$('[data-test=keys-managed]'))
    expect($('[data-test=create-key]')).toBeNull()
    expect(keysOf(BOB)).toHaveLength(before)
  })
})

describe('平台托管模式: 团队密钥', () => {
  it('a team administrator\'s own keys say why they cannot be switched', async () => {
    await mountView(TeamKeysView, '/keys/team', 'alice@gatex.dev', 0, '/keys/team?member=2', managed)
    await waitFor(() => rows().length > 0)
    expect(rows()).toHaveLength(keysOf(2).length)
    for (const r of rows()) {
      expect(r.querySelector('[data-test=key-blocked]')!.textContent).toBe(BANNER)
      expect(r.querySelector('[data-test=key-toggle]')).toBeNull()
    }
  })

  it('the members\' keys can still be switched by their team administrator (D1)', async () => {
    await mountView(TeamKeysView, '/keys/team', 'alice@gatex.dev', 0, '/keys/team?subtree=1&member=4&status=active', managed)
    await waitFor(() => rows().length > 0)
    expect(rows().every((r) => !!r.querySelector('[data-test=key-toggle]'))).toBe(true)
  })
})

describe('平台托管模式: 个人设置', () => {
  it('the name is shown, not edited; the password still changes', async () => {
    await mountView(ProfileView, '/profile', 'alice@gatex.dev', 0, '/profile', managed)
    await waitFor(() => !!$('#profile-name'))
    await flushPromises()
    const name = $<HTMLInputElement>('#profile-name')!
    expect(name.disabled).toBe(true)
    expect(name.value).toBe('Alice')
    expect($('#profile-name-desc')!.textContent).toBe('姓名由平台管理员统一管理，如需调整请联系管理员')
    expect($('[data-test=profile-name-save]')).toBeNull()

    setInput($<HTMLInputElement>('input[name=current-password]'), 'gatex123')
    setInput($<HTMLInputElement>('input[name=new-password]'), 'brand-new-pw-1')
    setInput($<HTMLInputElement>('input[name=confirm-password]'), 'brand-new-pw-1')
    click($('[data-test=profile-password] button[type=submit]'))
    await waitFor(() => toasts().includes('密码已修改'))
    expect(cap.where('PATCH', '/gatex/auth/me')).toHaveLength(0)
  })

  it('off: the name is edited as before', async () => {
    await mountView(ProfileView, '/profile', 'alice@gatex.dev')
    await waitFor(() => !!$('#profile-name'))
    expect($<HTMLInputElement>('#profile-name')!.disabled).toBe(false)
    expect($('[data-test=profile-name-save]')).not.toBeNull()
  })
})

describe('平台托管模式: 系统设置', () => {
  it('the switch is listed, described, and a flip writes that key only', async () => {
    await mountView(SettingsView, '/platform/settings', 'admin@gatex.dev')
    await waitFor(() => !!$('[data-test=switch-gatex_managed_mode]'))
    const row = $('[data-test=switch-gatex_managed_mode]')!
    expect(row.querySelector('label')!.textContent!.trim()).toBe('平台托管模式')
    expect(row.querySelector('.gx-form-help')!.textContent).toContain('密钥只由平台管理员新建、修改和删除')
    const sw = row.querySelector<HTMLButtonElement>('[role=switch]')!
    expect(sw.getAttribute('aria-checked')).toBe('false')
    click(sw)
    await waitFor(() => sw.getAttribute('aria-checked') === 'true')
    expect(cap.where('PATCH', '/gatex/admin/settings').map((c) => c.body)).toEqual([{ gatex_managed_mode: true }])
    expect(mockManagedMode()).toBe(true)
  })
})
