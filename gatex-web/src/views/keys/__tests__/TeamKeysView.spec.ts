import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockQoSGlobalMode } from '@/api/mock/qosData'
import { keysOf, lockedKeys } from '@/api/mock/userData'
import KeysView from '../KeysView.vue'
import TeamKeysView from '../TeamKeysView.vue'
import { $, $$, btn, captureRequests, click, menuItem, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=team-keys-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const lists = () => cap.calls.filter((c) => c.method === 'GET' && /^\/gatex\/team\/teams\/\d+\/keys$/.test(c.url))
const patches = () => cap.calls.filter((c) => c.method === 'PATCH' && /^\/gatex\/team\/keys\/\d+$/.test(c.url))
const toasts = () => useToast().toasts.value.map((x) => x.message)
const labelFor = (text: string) => $$('label').find((l) => l.textContent!.trim() === text)!.getAttribute('for')!
/** The first row that offers the action with this label (the icon-only button's accessible name). */
const rowWith = (label: string) => rows().find((r) => r.querySelector('[data-test=key-toggle]')?.getAttribute('aria-label') === label)!

/** alice is the administrator of 研发中心 (team 2); with 含下级 the list holds bob's keys (team 3). */
async function mount(url = '/keys/team?subtree=1', email = 'alice@gatex.dev', setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(TeamKeysView, '/keys/team', email, 0, url, async () => setup?.())
  await waitFor(() => rows().length > 0 || !!$('[data-test=team-keys-table] [data-test^=list-]'))
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('TeamKeysView: requests', () => {
  it('the page size the pager shows is the one that is asked for (50 is not cut down)', async () => {
    await mount('/keys/team?subtree=1&page_size=50')
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 50 })
  })

  it('lists the keys of the administrator\'s team; 含下级, keyword, status and member go to the server', async () => {
    await mount('/keys/team')
    expect(lists()).toHaveLength(1)
    expect(lists()[0].url).toBe('/gatex/team/teams/2/keys')
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 20 })
    for (const k of ['subtree', 'q', 'status', 'member_id', 'group_id']) expect(lists()[0].params).not.toHaveProperty(k)

    click($('[data-test=subtree]'))
    await waitFor(() => lists().length === 2)
    expect(lists()[1].params).toMatchObject({ subtree: 1 })

    setInput(document.getElementById(labelFor('关键词')) as HTMLInputElement, ' 生产 ')
    click($('[data-test=qf-search]'))
    await waitFor(() => lists().length === 3)
    expect(lists()[2].params).toMatchObject({ subtree: 1, q: '生产' })
  })

  it('a deep link restores team, status and member', async () => {
    await mount('/keys/team?team=3&status=inactive&member=4')
    expect(lists()[0].url).toBe('/gatex/team/teams/3/keys')
    expect(lists()[0].params).toMatchObject({ status: 'inactive', member_id: 4 })
    expect(rows().length).toBeGreaterThan(0)
    expect(rows().every((r) => r.textContent!.includes('bob@gatex.dev') && r.textContent!.includes('已停用'))).toBe(true)
  })

  it('shows the masked key (never the key), the member, the quota, and offers neither edit nor delete', async () => {
    await mount()
    const text = $('[data-test=team-keys-table]')!.textContent!
    expect(text).not.toMatch(/sk-[a-z0-9]{20}/)
    expect(text).toMatch(/sk-[a-z0-9]{4}…[a-z0-9]{4}/)
    expect(text).toContain('bob@gatex.dev')
    expect($$('[data-test=team-keys-table] button').map((b) => b.textContent!.trim()).filter((x) => /编辑|删除|复制/.test(x))).toEqual([])
    expect($('[data-test=row-more]')).toBeNull()
  })
})

describe('TeamKeysView: switching a member\'s key off and on', () => {
  it('停用 asks with the consequences, sends status=inactive, and the row then carries the 管理员停用 badge', async () => {
    await mount()
    const row = rowWith('停用')
    expect(row.textContent).toContain('bob@gatex.dev')
    click(row.querySelector('[data-test=key-toggle]'))
    await waitFor(() => !!$('[role=dialog]') && document.body.textContent!.includes('停用成员密钥'))
    const said = document.body.textContent!
    expect(said).toContain('成员本人无法重新启用，也无法删除它')
    expect(said).toContain('成员仍可新建其他密钥')
    expect(said).toContain('请停用该成员')
    expect(patches()).toHaveLength(0)
    click(btn('停用', $('[role=dialog]')!))
    await waitFor(() => patches().length === 1 && lists().length === 2)
    expect(patches()[0].body).toEqual({ status: 'inactive' })
    const id = Number(patches()[0].url.split('/').pop())
    expect(lockedKeys.has(id)).toBe(true)
    await waitFor(() => $$('[data-test=admin-locked]').length === 1)
    expect(toasts()).toContain('密钥已停用并锁定')

    // and back on: the lock goes with it
    const locked = $('[data-test=admin-locked]')!.closest('tr')!
    click(locked.querySelector('[data-test=key-toggle]'))
    await waitFor(() => document.body.textContent!.includes('启用成员密钥'))
    expect(document.body.textContent).toContain('解除管理员锁定')
    click(btn('启用', $('[role=dialog]')!))
    await waitFor(() => patches().length === 2 && $$('[data-test=admin-locked]').length === 0)
    expect(patches()[1].body).toEqual({ status: 'active' })
    expect(patches()[1].url).toBe(`/gatex/team/keys/${id}`)
    expect(lockedKeys.has(id)).toBe(false)
  })

  it('a key its owner switched off (inactive, not locked) offers 锁定 next to 启用: it sends inactive again, which records the lock', async () => {
    await mount('/keys/team?subtree=1&status=inactive&member=4')
    const row = rows()[0]
    expect([...row.querySelectorAll('[data-test=key-lock],[data-test=key-toggle]')].map((b) => b.getAttribute('aria-label'))).toEqual(['锁定', '启用'])
    expect(row.querySelector('[data-test=admin-locked]')).toBeNull()
    click(row.querySelector('[data-test=key-lock]'))
    await waitFor(() => document.body.textContent!.includes('锁定成员密钥'))
    // the same consequences as disabling, said the same way
    expect(document.body.textContent).toContain('成员本人无法重新启用，也无法删除它')
    expect(document.body.textContent).toContain('请停用该成员')
    click(btn('锁定', $('[role=dialog]')!))
    await waitFor(() => patches().length === 1)
    expect(patches()[0].body).toEqual({ status: 'inactive' })
    const id = Number(patches()[0].url.split('/').pop())
    await waitFor(() => $$('[data-test=admin-locked]').length === 1 && toasts().includes('密钥已锁定'))
    expect(lockedKeys.has(id)).toBe(true)
    // a locked key is only offered 启用
    const locked = $('[data-test=admin-locked]')!.closest('tr')!
    expect(locked.querySelector('[data-test=key-lock]')).toBeNull()
    expect(locked.querySelector('[data-test=key-toggle]')!.getAttribute('aria-label')).toBe('启用')
  })

  it('an active key is not offered 锁定 (停用 locks it)', async () => {
    await mount('/keys/team?subtree=1&status=active&member=4')
    expect(rows().length).toBeGreaterThan(0)
    expect($$('[data-test=key-lock]')).toHaveLength(0)
    expect($$('[data-test=key-toggle]').every((b) => b.getAttribute('aria-label') === '停用')).toBe(true)
  })

  it('usage that upstream does not count is 未统计, never ¥0: a key without a quota, and a key without any window limit', async () => {
    await mount('/keys/team?subtree=1&member=4')
    const quotaCells = $$('[data-test=key-quota]').map((c) => c.textContent!.trim())
    expect(quotaCells.length).toBeGreaterThan(5)
    expect(quotaCells.some((x) => x === '未统计 / 不限额')).toBe(true)
    expect(quotaCells.some((x) => /^¥\d+\.\d{2} \/ ¥\d+\.\d{2}$/.test(x))).toBe(true)
    expect(quotaCells.every((x) => x === '未统计 / 不限额' || /^¥\d+\.\d{2} \/ ¥\d+\.\d{2}$/.test(x))).toBe(true)
    // the seeded keys have no window limit at all
    expect($$('[data-test=key-windows-none]').length).toBe(rows().length)
    expect($$('[data-test=key-windows-none]').every((c) => c.textContent === '未统计')).toBe(true)
  })

  it('a key with one window limit lists that window\'s usage only; the windows without a limit are not shown as ¥0', async () => {
    await mount('/keys/team?subtree=1&member=4', 'alice@gatex.dev', () => {
      // the newest key: the list is newest first, so it is on the first page
      const k = keysOf(4).reduce((a, b) => (b.id > a.id ? b : a))
      k.rate_limit_1d = 20
      k.usage_1d = 3.5
    })
    const lists = $$('[data-test=key-windows]')
    expect(lists).toHaveLength(1)
    expect([...lists[0].querySelectorAll('li')].map((li) => li.textContent!.replace(/\s+/g, ' ').trim())).toEqual(['1 天 ¥3.50 / ¥20.00'])
    expect($$('[data-test=key-windows-none]')).toHaveLength(rows().length - 1)
  })

  it('cancelling the confirmation sends nothing', async () => {
    await mount()
    click(rowWith('停用').querySelector('[data-test=key-toggle]'))
    await waitFor(() => document.body.textContent!.includes('停用成员密钥'))
    click(btn('取消', $('[role=dialog]')!))
    await flushPromises()
    expect(patches()).toHaveLength(0)
  })

  it('keys that cannot be switched here say why instead of offering the action', async () => {
    await mount('/keys/team?subtree=1&status=quota_exhausted')
    // bob's exhausted keys, and alice's own
    const reasons = rows().map((r) => [r.textContent!.includes('bob@gatex.dev'), r.querySelector('[data-test=key-blocked]')?.textContent ?? null, !!r.querySelector('[data-test=key-toggle]')])
    expect(reasons.length).toBeGreaterThan(1)
    expect(reasons.filter(([bob]) => bob).every(([, why, button]) => why === '额度用尽或已过期的密钥不能在此启停' && !button)).toBe(true)
    expect(reasons.filter(([bob]) => !bob).every(([, why, button]) => why === '自己的密钥在“我的”中管理' && !button)).toBe(true)
  })

  it('a key of a removed member, a locked own key, and an upstream-disabled key each have their reason', async () => {
    await mount('/keys/team?subtree=1', 'alice@gatex.dev', () => {
      const body = (over: Record<string, unknown>) => ({
        code: 0,
        message: 'success',
        data: {
          items: [
            { id: 1, name: 'a', masked_key: 'sk-aaaa…1111', status: 'inactive', admin_locked: false, member_id: 13, member_email: 'frank@gatex.dev', member_display_name: 'Frank', member_status: 'removed', team_id: 3, team_code: 'platform', team_name: '平台组' },
            { id: 2, name: 'b', masked_key: 'sk-bbbb…2222', status: 'inactive', admin_locked: true, member_id: 2, member_email: 'alice@gatex.dev', member_display_name: 'Alice', member_status: 'active', team_id: 2, team_code: 'rd', team_name: '研发中心' },
            { id: 3, name: 'c', masked_key: 'sk-cccc…3333', status: 'disabled', admin_locked: false, member_id: 4, member_email: 'bob@gatex.dev', member_display_name: 'Bob', member_status: 'active', team_id: 3, team_code: 'platform', team_name: '平台组' }
          ].map((k) => ({ group_id: null, group_name: '', quota: 0, quota_used: 0, rate_limit_5h: 5, rate_limit_1d: 0, rate_limit_7d: 20, usage_5h: 1.5, usage_1d: 0, usage_7d: 4, last_used_at: null, expires_at: null, created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z', ip_whitelist: [], ip_blacklist: [], ...k, ...over })),
          total: 3,
          page: 1,
          page_size: 20,
          pages: 1
        }
      })
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/keys', body: body({}) })
    })
    expect(rows().map((r) => r.querySelector('[data-test=key-blocked]')?.textContent)).toEqual(['成员已移除，密钥已失效', '已被管理员停用，需由其他管理员启用', '由平台管理员停用，仅平台管理员可启用'])
    expect($$('[data-test=key-toggle]')).toHaveLength(0)
    expect($$('[data-test=admin-locked]')).toHaveLength(1)
    // the windows with a limit: usage against it; the one without is not listed
    expect([...rows()[0].querySelectorAll('[data-test=key-windows] li')].map((li) => li.textContent!.replace(/\s+/g, ' ').trim())).toEqual(['5 小时 ¥1.50 / ¥5.00', '7 天 ¥4.00 / ¥20.00'])
  })

  it.each([
    [403, 'GATEX_KEY_ADMIN_LOCKED', '此密钥已被管理员停用，请联系团队管理员'],
    [409, 'GATEX_INVALID_STATE', '当前状态下不能执行该操作'],
    [404, 'GATEX_NOT_FOUND', '对象不存在，或不在你的管理范围内']
  ])('a refused switch (%i %s) is said in Chinese and the list is read again', async (status, reason, message) => {
    await mount('/keys/team?subtree=1', 'alice@gatex.dev', () => setMockFault({ method: 'PATCH', path: '/gatex/team/keys/:id', status, body: { code: status, reason, message: 'x' }, times: 1 }))
    click(rowWith('停用').querySelector('[data-test=key-toggle]'))
    await waitFor(() => document.body.textContent!.includes('停用成员密钥'))
    click(btn('停用', $('[role=dialog]')!))
    await waitFor(() => toasts().includes(message))
    await waitFor(() => lists().length === 2)
  })
})

describe('API 密钥 tabs by role', () => {
  it('an administrator sees 我的 / 团队 on both pages; the platform administrator too', async () => {
    await mount()
    expect($$('[data-test=key-tabs] a').map((a) => [a.textContent!.trim(), a.getAttribute('href'), a.getAttribute('aria-current')])).toEqual([
      ['我的', '/keys', null],
      ['团队', '/keys/team', 'page']
    ])
    cleanup()
    cap.stop()
    await mount('/keys/team', 'admin@gatex.dev')
    expect($$('[data-test=key-tabs] a')).toHaveLength(2)
    expect(lists()[0].url).toBe('/gatex/team/teams/1/keys')
  })

  it('a member\'s key page has no tabs; an administrator\'s own key page has them', async () => {
    cap = captureRequests()
    await mountView(KeysView, '/keys', 'bob@gatex.dev')
    await waitFor(() => $$('[data-test=keys-table] tbody tr td').length > 0)
    expect($('[data-test=key-tabs]')).toBeNull()
    cleanup()
    cap.stop()
    cap = captureRequests()
    await mountView(KeysView, '/keys', 'alice@gatex.dev')
    await waitFor(() => !!$('[data-test=key-tabs]'))
    expect($('[data-test=key-tab-mine]')!.getAttribute('aria-current')).toBe('page')
  })
})

describe('the member\'s own keys: a key an administrator switched off', () => {
  const ownRows = () => $$('[data-test=keys-table] tbody tr').filter((r) => r.querySelector('[data-test=row-more]'))

  it('the own key list says 未统计 for the usage of a key without a quota', async () => {
    cap = captureRequests()
    await mountView(KeysView, '/keys', 'bob@gatex.dev')
    await waitFor(() => ownRows().length > 0)
    const noQuota = keysOf(4).filter((k) => k.quota === 0).length
    expect(noQuota).toBeGreaterThan(0)
    const text = $('[data-test=keys-table]')!.textContent!
    expect(text).toContain('未统计 / 不限额')
    expect(text).not.toMatch(/¥\d+\.\d{2} \/ 不限额/)
  })

  it('enable and delete are refused with 403 GATEX_KEY_ADMIN_LOCKED, said as "contact your administrator"; the key stays', async () => {
    cap = captureRequests()
    let lockedId = 0
    await mountView(KeysView, '/keys', 'bob@gatex.dev', 0, '/keys?status=inactive', async () => {
      lockedId = keysOf(4).find((k) => k.status === 'inactive')!.id
      lockedKeys.add(lockedId)
    })
    await waitFor(() => ownRows().length > 0)
    const count = ownRows().length

    click(await menuItem(ownRows()[0].querySelector('[data-test=row-more]')!, '启用'))
    await waitFor(() => toasts().includes('此密钥已被管理员停用，请联系团队管理员'))
    expect(cap.where('PUT', `/keys/${lockedId}`)).toHaveLength(1)
    useToast().clear()

    click(await menuItem(ownRows()[0].querySelector('[data-test=row-more]')!, '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes('此密钥已被管理员停用，请联系团队管理员'))
    expect(cap.where('DELETE', `/keys/${lockedId}`)).toHaveLength(1)
    expect(keysOf(4).some((k) => k.id === lockedId && k.status === 'inactive')).toBe(true)
    expect(ownRows()).toHaveLength(count)
  })
})

describe('Key 应用名', () => {
  it('an administrator names a key of the team in place; the name is in the list and on the server', async () => {
    await mount()
    const row = rows()[0]!
    click(row.querySelector('[data-test=key-app-edit]'))
    await waitFor(() => !!$('[data-test=key-app-input]'))
    setInput($('[data-test=key-app-input] input') ?? ($('[data-test=key-app-input]') as HTMLInputElement), '  知识库助手 ')
    click($('[data-test=key-app-save]'))
    await waitFor(() => cap.calls.some((c) => c.method === 'PUT' && /\/gatex\/team\/keys\/\d+\/app$/.test(c.url)))
    await waitFor(() => rows()[0]!.querySelector('[data-test=key-app-name]')!.textContent!.trim() === '知识库助手')
    const put = cap.calls.find((c) => c.method === 'PUT')!
    expect(put.body).toEqual({ app_name: '  知识库助手 ' })
    expect(toasts()).toContain('应用名已保存')
  })

  it('a member names their own key on the API 密钥 page; a key without one says so', async () => {
    cap = captureRequests()
    await mountView(KeysView, '/keys', 'bob@gatex.dev', 0, '/keys')
    await waitFor(() => $$('[data-test=key-app-name]').length > 0)
    expect($$('[data-test=key-app-name]')[0]!.textContent!.trim()).toBe('未填写')
    click($$('[data-test=key-app-edit]')[0])
    await waitFor(() => !!$('[data-test=key-app-input]'))
    setInput($('[data-test=key-app-input] input') ?? ($('[data-test=key-app-input]') as HTMLInputElement), 'CI 流水线')
    click($('[data-test=key-app-save]'))
    await waitFor(() => $$('[data-test=key-app-name]')[0]!.textContent!.trim() === 'CI 流水线')
    expect(cap.calls.filter((c) => c.method === 'GET' && c.url === '/gatex/team/me/key-apps')).toHaveLength(1)
  })
})

describe('TeamKeysView governance column, filter and drawer', () => {
  it('hides all QoS/queue/VIP UI from team_admin even when QoS is enforce, and sends governance filter only when selected', async () => {
    await mount('/keys/team?subtree=1&member=4', 'alice@gatex.dev', () => setMockQoSGlobalMode('enforce'))
    expect(lists()[0].params).not.toHaveProperty('governance')
    expect($$('[data-test=key-governance-cell]').length).toBeGreaterThan(0)
    const tableText = $('[data-test=team-keys-table]')!.textContent!
    expect(tableText).toContain('限流与并发')
    expect(tableText).not.toMatch(/QoS|队列|VIP|min_pct|max_pct/)
    const cellsText = $$('[data-test=key-governance-cell]').map((el) => el.textContent!.trim()).join(' ')
    expect(cellsText).toContain('高频')
    expect(cellsText).toMatch(/Key独立|继承/)

    click(document.getElementById(labelFor('管控筛选')))
    await waitFor(() => $$('[role=option]').length > 0)
    const opts = $$('[role=option]').map((o) => o.textContent!.trim())
    expect(opts).toEqual(['全部', '独立限流'])
    click($$('[role=option]').find((o) => o.textContent!.trim() === '独立限流'))
    await waitFor(() => lists().length === 2 && rows().length === 1)
    expect(lists()[1].params.governance).toBe('key_policy')
    expect(rows()).toHaveLength(1)

    click($('[data-test=qf-reset]'))
    await waitFor(() => lists().length === 3)
    expect(lists()[2].params).not.toHaveProperty('governance')
  })

  it('role-gates QoS section and platform controls in AdminKeyGovernanceDrawer (hidden for team_admin, shown for platform_admin)', async () => {
    await mount('/keys/team?subtree=1&member=4', 'alice@gatex.dev', () => setMockQoSGlobalMode('enforce'))
    click(rows()[0].querySelector('[data-test=key-governance]'))
    await waitFor(() => !!$('[data-test=admin-key-gov-drawer]') && $('[data-test=admin-key-gov-drawer]')!.textContent!.includes('本 Key 生效结论'))
    expect($('[data-test=admin-key-gov-drawer]')!.textContent!).not.toMatch(/QoS|队列|VIP|min_pct|max_pct/)
    expect($('[data-test=admin-key-qos-section]')).toBeNull()
    expect($('[data-test=gov-adjust-binding]')).toBeNull()
    expect($('[data-test=gov-edit-queue]')).toBeNull()
    expect($('[data-test=gov-toggle-params]')).toBeNull()

    cleanup()
    cap.stop()

    await mount('/keys/team?subtree=1', 'admin@gatex.dev', () => setMockQoSGlobalMode('enforce'))
    expect($('[data-test=team-keys-table]')!.textContent!).toContain('限流与队列')
    click(rows()[0].querySelector('[data-test=key-governance]'))
    await waitFor(() => !!$('[data-test=admin-key-gov-drawer]') && !!$('[data-test=gov-toggle-params]'))
    expect($('[data-test=admin-key-qos-section]')).not.toBeNull()
    expect($('[data-test=gov-adjust-binding]')).not.toBeNull()
    expect($('[data-test=gov-edit-queue]')).not.toBeNull()
    expect($('[data-test=gov-queue-params]')).toBeNull()
    click($('[data-test=gov-toggle-params]'))
    await waitFor(() => !!$('[data-test=gov-queue-params]'))
    expect($('[data-test=gov-queue-params]')!.textContent!).toContain('容量配比')
  })
})
