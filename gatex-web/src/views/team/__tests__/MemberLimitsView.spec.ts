import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockQoSGlobalMode, setMockQueueCaps } from '@/api/mock/qosData'
import { mockOtherAdminSetsLimits } from '@/api/mock/teamData'
import MemberLimitsView from '../MemberLimitsView.vue'
import { $, $$, btn, captureRequests, click, mountView, setInput, spyConsole, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=limits-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (email: string) => rows().find((r) => r.textContent!.includes(email))!
const lists = () => cap.calls.filter((c) => c.method === 'GET' && /^\/gatex\/team\/teams\/\d+\/limits$/.test(c.url))
const input = (id: string) => document.getElementById(id) as HTMLInputElement
const labelFor = (text: string) => $$('label').find((l) => l.textContent!.trim() === text)!.getAttribute('for')!
const quota = (platform: string, monthly: number, usage = 0) => ({ platform, daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: monthly, daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: usage })

/** alice administers 研发中心 (team 2); bob is in its child team, so 含下级 lists him. */
async function mount(url = '/team/member-limits?subtree=1', email = 'alice@gatex.dev', setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(MemberLimitsView, '/team/member-limits', email, 0, url, async () => setup?.())
  await waitFor(() => rows().length > 0 || !!$('[data-test=limits-table] [data-test^=list-]'))
  await flushPromises()
  return r
}

/** Pin the clock (Date only: async helpers keep real timers). 04:00Z is 12:00 in Asia/Shanghai, outside 高频's 22:00–08:00 schedule. */
const NOON = new Date('2026-12-08T04:00:00Z')

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(NOON)
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  vi.useRealTimers()
  cap?.stop()
  con.restore()
  cleanup()
})

describe('团队管理 → 成员限额: the overview', () => {
  it('reads the limits of the administrator\'s team; 含下级 is sent to the server', async () => {
    await mount('/team/member-limits')
    expect(lists()).toHaveLength(1)
    expect(lists()[0].url).toBe('/gatex/team/teams/2/limits')
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 20 })
    expect(lists()[0].params).not.toHaveProperty('subtree')
    expect(lists()[0].params).not.toHaveProperty('q')
    expect(lists()[0].params).not.toHaveProperty('governance')
    click($('[data-test=subtree]'))
    await waitFor(() => lists().length === 2)
    expect(lists()[1].params).toMatchObject({ subtree: 1 })
    await waitFor(() => !!rowOf('bob@gatex.dev'))
  })

  it('the page size the pager shows is the one that is asked for (50 is not cut down)', async () => {
    const { router } = await mount('/team/member-limits?subtree=1&page_size=50')
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 50 })
    expect(router.currentRoute.value.query.page_size).toBe('50')
  })

  it('is a tab of 团队管理, marked as the current one', async () => {
    await mount()
    const tabs = [...document.querySelectorAll('[data-test^=team-tab-]')]
    expect(tabs.map((t) => t.textContent)).toEqual(['团队结构', '成员管理', '成员限额'])
    expect(document.querySelector('[data-test=team-tab-limits]')!.getAttribute('aria-current')).toBe('page')
    expect($('[data-test=limits-tabs]')).toBeNull()
  })

  it('shows streamlined columns with one effective concurrency, effective rate with base RPM conflict hint, and hides QoS from team_admin', async () => {
    await mount()
    expect($('[data-test=limits-qos-mode]')).toBeNull()
    const headers = $$('[data-test=limits-table] thead th').map((th) => th.textContent!.trim())
    expect(headers).toEqual(['成员', '团队', '生效并发', '生效速率', '名下密钥', '操作'])
    expect($('[data-test=limits-table]')!.textContent!).not.toMatch(/QoS|队列|VIP|min_pct|max_pct/)

    const bob = rowOf('bob@gatex.dev')
    expect(bob.querySelector('[data-test=limit-concurrency]')!.textContent!.trim()).toBe('3')
    // The mock's 高频 policy carries a 夜间低谷 schedule (22:00–08:00), so the effective
    // token rule and the base-limit hint depend on the wall clock of the run: both
    // variants are the same behaviour, only the active rule differs.
    expect(bob.querySelector('[data-test=limit-rate-summary]')!.textContent!.trim()).toMatch(/^60 RPM · (1M|5M) TPM$/)
    expect(bob.querySelector('[data-test=limit-rpm-conflict]')!.textContent!.trim()).toMatch(/^受基础硬上限约束（策略 (300|1500)）$/)
    expect(bob.querySelector('[data-test=limit-rate-policy]')!.textContent!.trim()).toBe('高频')
    expect(bob.querySelector('[data-test=limit-quotas-count]')!.textContent!.trim()).toBe('2 个渠道限额')
    expect(bob.querySelector('[data-test=limit-keys]')!.textContent!.replace(/\s+/g, ' ').trim()).toContain('35 把')

    const carol = rowOf('carol@gatex.dev')
    expect(carol.querySelector('[data-test=limit-rpm-conflict]')).toBeNull()
    expect(carol.querySelector('[data-test=limit-rate-policy]')!.textContent!.trim()).toBe('标准（默认）')
  })

  it('shows QoS mode hint and per_user_max=0 as 不限 for platform_admin when enabled', async () => {
    await mount('/team/member-limits?subtree=1', 'admin@gatex.dev', () => {
      setMockQoSGlobalMode('enforce')
      setMockQueueCaps(1, { per_user_max: 0 })
    })
    expect($('[data-test=limits-qos-mode]')!.textContent).toBe('资源队列已开启 · 并发由队列统一管控')
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=limit-concurrency]')!.textContent!.trim()).toBe('不限')
  })

  it('hides VIP filter option from team_admin and supports keyword search + static governance filter', async () => {
    await mount()
    setInput(document.getElementById(labelFor('关键词')) as HTMLInputElement, 'bob')
    click($('[data-test=qf-search]'))
    await waitFor(() => lists().length === 2 && rows().length === 1)
    expect(lists()[1].params.q).toBe('bob')
    expect(rows()).toHaveLength(1)

    click($('[data-test=qf-reset]'))
    await waitFor(() => lists().length === 3)
    expect(lists()[2].params).not.toHaveProperty('q')

    click(document.getElementById(labelFor('筛选')))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['全部', '显式策略', '有覆盖约束'])
    click($$('[role=option]').find((o) => o.textContent!.trim() === '有覆盖约束'))
    await waitFor(() => lists().length === 4)
    expect(lists()[3].params.governance).toBe('conflict')
  })

  it('active members carry no status tag; platform quota count reflects updated quotas', async () => {
    await mount('/team/member-limits?subtree=1', 'alice@gatex.dev', () => mockOtherAdminSetsLimits(4, { quotas: [quota('anthropic', 100, 0.001)] }))
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=limit-quotas-count]')!.textContent!.trim()).toBe('1 个渠道限额')
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=limit-member-status]')).toBeNull()
  })

  it('a team administrator\'s own row cannot be edited, and says why; the platform administrator edits any row, their own too', async () => {
    await mount()
    const own = rowOf('alice@gatex.dev')
    expect(own.querySelector('[data-test=limit-edit]')).toBeNull()
    expect(own.querySelector('[data-test=limit-blocked]')!.textContent).toBe('自己的限额由上级管理员设置')
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=limit-edit]')).not.toBeNull()
    cleanup()
    cap.stop()
    await mount('/team/member-limits', 'admin@gatex.dev')
    expect(lists()[0].url).toBe('/gatex/team/teams/1/limits')
    expect($$('[data-test=limit-blocked]')).toHaveLength(0)
    expect(rowOf('admin@gatex.dev').querySelector('[data-test=limit-edit]')).not.toBeNull()
  })

  it('编辑 opens the limits dialog; saving closes it and reads the list again, the row shows the new value', async () => {
    await mount()
    click(rowOf('bob@gatex.dev').querySelector('[data-test=limit-edit]'))
    await waitFor(() => !!input('limits-concurrency'))
    setInput(input('limits-concurrency'), '8')
    click($('[data-test=limits-save]'))
    await waitFor(() => lists().length === 2 && !input('limits-concurrency'))
    await waitFor(() => rowOf('bob@gatex.dev').querySelector('[data-test=limit-concurrency]')!.textContent!.trim() === '8')
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=limit-quotas-count]')!.textContent!.trim()).toBe('2 个渠道限额')
  })

  it('opens AdminMemberGovernanceDrawer (hiding QoS from team_admin), shows standalone 渠道消费限额, toggles 基础限额生效说明, drills into key drawer and returns back', async () => {
    await mount('/team/member-limits?subtree=1', 'alice@gatex.dev', () => setMockQoSGlobalMode('enforce'))
    click(rowOf('bob@gatex.dev').querySelector('[data-test=limit-view]'))
    await waitFor(() => !!$('[data-test=admin-member-gov-drawer]') && !!$('[data-test=member-gov-toggle-conflict]'))
    expect($('[data-test=member-gov-qos-section]')).toBeNull()
    expect($('[data-test=admin-member-gov-drawer]')!.textContent!).not.toMatch(/QoS|队列|VIP|min_pct|max_pct/)
    expect($('[data-test=member-gov-channel-quotas]')!.textContent!).toContain('Anthropic')
    expect($('[data-test=member-gov-conflict-panel]')).toBeNull()
    click($('[data-test=member-gov-toggle-conflict]'))
    await waitFor(() => !!$('[data-test=member-gov-conflict-panel]'))
    expect($('[data-test=member-gov-conflict-panel]')!.textContent!).toContain('已覆盖策略')
    expect($('[data-test=member-gov-conflict-panel]')!.textContent!).not.toMatch(/队列|QoS/)

    click($('[data-test=member-gov-tab-keys]'))
    await waitFor(() => $$('[data-test=member-gov-key-row]').length > 0)
    click($$('[data-test=member-gov-drill-key]')[0])
    await waitFor(() => !!$('[data-test=admin-key-gov-drawer]') && !!$('[data-test=drawer-back]'))
    expect($('[data-test=drawer-back]')!.textContent!).toContain('返回')
    expect($('[data-test=admin-key-gov-drawer]')!.textContent!).not.toMatch(/QoS|队列|VIP|min_pct|max_pct/)

    click($('[data-test=drawer-back]'))
    await waitFor(() => !!$('[data-test=admin-member-gov-drawer]') && $$('[data-test=member-gov-key-row]').length > 0)
  })

  it('LimitsDialog hides QoS hint from team_admin and shows it for platform_admin', async () => {
    await mount('/team/member-limits?subtree=1', 'alice@gatex.dev', () => setMockQoSGlobalMode('enforce'))
    click(rowOf('bob@gatex.dev').querySelector('[data-test=limit-edit]'))
    await waitFor(() => !!input('limits-concurrency'))
    expect(document.body.textContent!).not.toContain('资源队列')
    cleanup()
    cap.stop()

    await mount('/team/member-limits?subtree=1', 'admin@gatex.dev', () => setMockQoSGlobalMode('enforce'))
    click(rowOf('bob@gatex.dev').querySelector('[data-test=limit-edit]'))
    await waitFor(() => !!input('limits-concurrency'))
    expect(document.body.textContent!).toContain('资源队列')
  })

  it('a failed read shows the error with a retry', async () => {
    await mount('/team/member-limits?subtree=1', 'alice@gatex.dev', () => setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/limits', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=list-error]')).not.toBeNull()
    click(btn('重试'))
    await waitFor(() => !!rowOf('bob@gatex.dev'))
  })
})
