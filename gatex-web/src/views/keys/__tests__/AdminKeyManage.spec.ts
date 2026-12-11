import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { keysOf, lockedKeys } from '@/api/mock/userData'
import MemberKeysDrawer from '@/views/team/MemberKeysDrawer.vue'
import TeamKeysView from '../TeamKeysView.vue'
import { $, $$, btn, captureRequests, click, loginAs, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

/**
 * The platform administrator manages members' keys (#57): create for a member (a generated value is shown once),
 * edit (name, billing, quota, expiry, IP whitelist / blacklist, rate limits) and delete, on API 密钥 → 团队 and
 * in 成员 → 密钥. Team administrators keep the switch only.
 */

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=team-keys-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const lists = () => cap.calls.filter((c) => c.method === 'GET' && /^\/gatex\/team\/teams\/\d+\/keys$/.test(c.url))
const toasts = () => useToast().toasts.value.map((x) => x.message)
const textarea = (id: string): HTMLTextAreaElement => {
  const el = document.getElementById(id)!
  return (el.tagName === 'TEXTAREA' ? el : el.querySelector('textarea')!) as HTMLTextAreaElement
}
const openAdvanced = async () => {
  if (!$('[data-test=advanced-fields]')) click($('[data-test=advanced-toggle]'))
  await waitFor(() => !!$('[data-test=advanced-fields]'))
}
const createButton = () => $<HTMLButtonElement>('[data-test=team-key-create]')

/** admin@gatex.dev is the platform administrator; alice (member 2) is the administrator of 研发中心 (team 2), with six keys. */
async function mount(url: string, email = 'admin@gatex.dev', setup?: () => void) {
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
  // a key value never reaches the console
  expect(con.leaked()).toBe(false)
  con.restore()
  cleanup()
})

describe('API 密钥 → 团队: the platform administrator creates a key for a member', () => {
  it('a generated key: the form sends no value, the value is shown once with the member, and is gone after 我已保存', async () => {
    await mount('/keys/team?team=2&member=2')
    const before = keysOf(2).length
    expect(createButton()!.disabled).toBe(false)
    click(createButton())
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-name'), '交付环境')
    await pickOption('key-group', 'Claude 标准')
    await openAdvanced()
    setInput(textarea('key-ip-white'), '10.1.2.0/24\n10.9.9.9')
    setInput(textarea('key-ip-black'), '10.1.2.66')
    click($('[data-test=form-save]'))

    await waitFor(() => !!$('[data-test=secret-value]'))
    const posts = cap.where('POST', '/gatex/admin/members/2/keys')
    expect(posts).toHaveLength(1)
    expect(posts[0].body).toEqual({
      name: '交付环境',
      group_id: 1,
      quota: 0,
      ip_whitelist: ['10.1.2.0/24', '10.9.9.9'],
      ip_blacklist: ['10.1.2.66'],
      rate_limit_5h: 0,
      rate_limit_1d: 0,
      rate_limit_7d: 0
    })
    const value = $('[data-test=secret-value]')!.textContent!.trim()
    expect(value).toMatch(/^sk-[a-z0-9]{48}$/)
    expect($('[data-test=secret-warning]')!.textContent).toContain('只显示这一次')
    expect(document.body.textContent).toContain('交付环境')

    const created = keysOf(2).find((k) => k.key === value)!
    expect(keysOf(2)).toHaveLength(before + 1)
    expect(created).toMatchObject({ group_id: 1, ip_whitelist: ['10.1.2.0/24', '10.9.9.9'], ip_blacklist: ['10.1.2.66'] })

    click($('[data-test=secret-saved]'))
    await waitFor(() => !$('[data-test=secret-value]') && lists().length === 2)
    await waitFor(() => rows().some((r) => r.textContent!.includes('交付环境')))
    expect(document.body.innerHTML).not.toContain(value)
  })

  it('without a member picked there is nobody to create for: the button is off and says why', async () => {
    await mount('/keys/team?team=2')
    expect(createButton()!.disabled).toBe(true)
    expect(createButton()!.getAttribute('title')).toBe('先在筛选中选择一位成员，再为其新建密钥')
  })

  it('the member\'s team decides the groups: its own team without 含下级, else the team its listed keys name', async () => {
    // alice's membership in 平台组 (member 3) has no keys: without 含下级 the team is the one listed
    await mount('/keys/team?team=3&member=3')
    expect(createButton()!.disabled).toBe(false)
    click(createButton())
    await waitFor(() => !!$('#key-name'))
    expect(cap.where('GET', '/gatex/team/teams/3/groups')).toHaveLength(1)
    cleanup()
    cap.stop()

    // with 含下级 and no key to name the team, the administrator is told to switch to it
    await mount('/keys/team?subtree=1&member=3')
    expect(createButton()!.disabled).toBe(true)
    expect(createButton()!.getAttribute('title')).toBe('该成员不在当前团队：请切换到成员所在团队后再新建')
    cleanup()
    cap.stop()

    // bob's keys (member 4) name 平台组
    await mount('/keys/team?subtree=1&member=4')
    click(createButton())
    await waitFor(() => !!$('#key-name'))
    expect(cap.where('GET', '/gatex/team/teams/3/groups')).toHaveLength(1)
  })
})

describe('API 密钥 → 团队: the platform administrator edits and deletes a member\'s key', () => {
  it('edit sends only what changed (name and the IP whitelist) to PATCH /admin/keys/:id', async () => {
    await mount('/keys/team?team=2&member=2')
    const row = rows().find((r) => r.textContent!.includes('测试环境 2'))!
    click(row.querySelector('[data-test=key-edit]'))
    await waitFor(() => $<HTMLInputElement>('#key-name')?.value === '测试环境 2')
    setInput($<HTMLInputElement>('#key-name'), '测试环境（受限）')
    await openAdvanced()
    setInput(textarea('key-ip-white'), '192.168.0.0/16')
    click($('[data-test=form-save]'))

    await waitFor(() => toasts().includes('密钥已更新'))
    const patch = cap.calls.filter((c) => c.method === 'PATCH' && /^\/gatex\/admin\/keys\/\d+$/.test(c.url))
    expect(patch).toHaveLength(1)
    expect(patch[0].body).toEqual({ name: '测试环境（受限）', ip_whitelist: ['192.168.0.0/16'] })
    const id = Number(patch[0].url.split('/').pop())
    expect(keysOf(2).find((k) => k.id === id)).toMatchObject({ name: '测试环境（受限）', ip_whitelist: ['192.168.0.0/16'] })
    await waitFor(() => lists().length === 2)
  })

  it('emptying the whitelist of a key that has one sends an empty list (the key is open again)', async () => {
    await mount('/keys/team?team=2&member=2')
    const row = rows().find((r) => r.textContent!.includes('生产环境 1'))!
    click(row.querySelector('[data-test=key-edit]'))
    // a key with an IP list opens with the advanced fields shown
    await waitFor(() => !!$('[data-test=advanced-fields]') && textarea('key-ip-white').value === '10.0.0.0/8')
    setInput(textarea('key-ip-white'), '')
    click($('[data-test=form-save]'))
    await waitFor(() => toasts().includes('密钥已更新'))
    const patch = cap.calls.find((c) => c.method === 'PATCH' && c.url.startsWith('/gatex/admin/keys/'))!
    expect(patch.body).toEqual({ ip_whitelist: [] })
    expect(keysOf(2).find((k) => k.id === Number(patch.url.split('/').pop()))!.ip_whitelist).toEqual([])
  })

  it('an entry that is not an IP or CIDR is refused (400 INVALID_IP_PATTERN), said in Chinese; the form stays open', async () => {
    await mount('/keys/team?team=2&member=2')
    click(rows()[0].querySelector('[data-test=key-edit]'))
    await waitFor(() => !!$('#key-name'))
    await openAdvanced()
    setInput(textarea('key-ip-white'), 'office-network')
    click($('[data-test=form-save]'))
    await waitFor(() => toasts().includes('IP 白名单或黑名单中有无法识别的条目：每行一个 IP 地址或 CIDR 网段'))
    expect($('#key-name')).not.toBeNull()
  })

  it('delete names the member and the key, and removes even a key a team administrator locked', async () => {
    let lockedId = 0
    await mount('/keys/team?team=2&member=2&status=inactive', 'admin@gatex.dev', () => {
      lockedId = keysOf(2).find((k) => k.status === 'inactive')!.id
      lockedKeys.add(lockedId)
    })
    const row = $('[data-test=admin-locked]')!.closest('tr')!
    click(row.querySelector('[data-test=key-delete]'))
    await waitFor(() => !!$('[role=dialog]') && document.body.textContent!.includes('删除密钥'))
    const said = $('[role=dialog]')!.textContent!
    expect(said).toMatch(/确定删除「.+」的密钥「.+」吗？/)
    expect(said).toContain('不可撤销')
    expect(cap.where('DELETE', '/gatex/admin/keys/')).toHaveLength(0)
    click(btn('删除', $('[role=dialog]')!))
    await waitFor(() => toasts().includes('密钥已删除'))
    expect(cap.where('DELETE', `/gatex/admin/keys/${lockedId}`)).toHaveLength(1)
    expect(keysOf(2).some((k) => k.id === lockedId)).toBe(false)
    expect(lockedKeys.has(lockedId)).toBe(false)
    await waitFor(() => !$('[data-test=admin-locked]'))
  })

  it('the key of a removed member cannot be edited (the reason is the tooltip); it can still be deleted', async () => {
    await mount('/keys/team?team=3', 'admin@gatex.dev', () => {
      const item = { id: 1, name: 'a', masked_key: 'sk-aaaa…1111', status: 'inactive', admin_locked: false, member_id: 13, member_email: 'frank@gatex.dev', member_display_name: 'Frank', member_status: 'removed', team_id: 3, team_code: 'platform', team_name: '平台组', group_id: null, group_name: '', quota: 0, quota_used: 0, rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, usage_5h: 0, usage_1d: 0, usage_7d: 0, last_used_at: null, expires_at: null, created_at: '2026-11-01T00:00:00Z', updated_at: '2026-11-01T00:00:00Z', ip_whitelist: [], ip_blacklist: [] }
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/keys', body: { code: 0, message: 'success', data: { items: [item], total: 1, page: 1, page_size: 20, pages: 1 } } })
    })
    const edit = rows()[0].querySelector<HTMLButtonElement>('[data-test=key-edit]')!
    expect(edit.disabled).toBe(true)
    expect(edit.getAttribute('title')).toBe('编辑（成员已移除，密钥已失效）')
    expect(rows()[0].querySelector<HTMLButtonElement>('[data-test=key-delete]')!.disabled).toBe(false)
  })

  it('a team administrator gets neither create nor edit nor delete', async () => {
    await mount('/keys/team?subtree=1&member=4', 'alice@gatex.dev')
    expect(rows().length).toBeGreaterThan(0)
    expect(createButton()).toBeNull()
    expect($$('[data-test=key-edit],[data-test=key-delete]')).toHaveLength(0)
  })
})

describe('成员 → 密钥: the platform administrator in the member\'s key drawer', () => {
  async function mountDrawer(email: string, memberId: number, teamId: number) {
    const { pinia } = await loginAs(email)
    cap = captureRequests()
    mountReal(MemberKeysDrawer, { props: { show: true, memberId, label: 'alice@gatex.dev', teamId }, global: { plugins: [pinia] } })
    await waitFor(() => cap.where('GET', `/gatex/team/members/${memberId}/keys`).length > 0)
    await flushPromises()
  }

  it('shows each key\'s IP restriction, entries in the tooltip', async () => {
    await mountDrawer('admin@gatex.dev', 2, 2)
    await waitFor(() => $$('[data-test=key-ip]').length > 0)
    const ip = $$('[data-test=key-ip]')
    expect(ip.map((x) => x.textContent!.trim())).toContain('白名单 1 条')
    expect(ip[0].getAttribute('title')).toContain('10.0.0.0/8')
    expect(document.body.textContent).toContain('不限')
  })

  it('a carried-over value goes in `key`, is not shown back, and the toast says it was kept', async () => {
    await mountDrawer('admin@gatex.dev', 2, 2)
    click($('[data-test=member-key-create]'))
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-name'), '迁移的密钥')
    click($('[data-test=key-mode-custom]'))
    await waitFor(() => !!document.getElementById('key-custom'))
    setInput(document.getElementById('key-custom') as HTMLInputElement, 'carried_over_value_0001')
    await pickOption('key-group', 'OpenAI 标准')
    click($('[data-test=form-save]'))
    await waitFor(() => toasts().includes('密钥已创建，沿用了填写的密钥值'))
    const post = cap.where('POST', '/gatex/admin/members/2/keys')
    expect(post).toHaveLength(1)
    expect(post[0].body).toMatchObject({ name: '迁移的密钥', key: 'carried_over_value_0001', group_id: 2 })
    expect($('[data-test=secret-value]')).toBeNull()
    expect(keysOf(2).some((k) => k.key === 'carried_over_value_0001')).toBe(true)
    await waitFor(() => cap.where('GET', '/gatex/team/members/2/keys').length === 2)
  })

  it('edit and delete sit on each row; deleting asks first', async () => {
    await mountDrawer('admin@gatex.dev', 2, 2)
    await waitFor(() => $$('[data-test=member-key-delete]').length === 6)
    expect($$('[data-test=member-key-edit]')).toHaveLength(6)
    const before = keysOf(2).length
    click($$('[data-test=member-key-delete]')[0])
    await waitFor(() => document.body.textContent!.includes('删除密钥'))
    expect(document.body.textContent).toContain('确定删除「alice@gatex.dev」的密钥')
    click(btn('删除', $$('[role=dialog]').pop()!))
    await waitFor(() => toasts().includes('密钥已删除'))
    expect(keysOf(2)).toHaveLength(before - 1)
  })

  it('a team administrator only looks: no create, no actions column', async () => {
    await mountDrawer('alice@gatex.dev', 2, 2)
    await waitFor(() => $$('[data-test=key-ip]').length > 0)
    expect($('[data-test=member-key-create]')).toBeNull()
    expect($$('[data-test=member-key-edit],[data-test=member-key-delete]')).toHaveLength(0)
    expect($$('th').map((th) => th.textContent!.trim())).not.toContain('操作')
  })
})
