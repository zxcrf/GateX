import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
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
const quota = (platform: string, monthly: number, usage = 0) => ({ platform, daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: monthly, daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: usage })

/** alice administers 研发中心 (team 2); bob is in its child team, so 含下级 lists him. */
async function mount(url = '/team/member-limits?subtree=1', email = 'alice@gatex.dev', setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(MemberLimitsView, '/team/member-limits', email, 0, url, async () => setup?.())
  await waitFor(() => rows().length > 0 || !!$('[data-test=limits-table] [data-test^=list-]'))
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

describe('团队管理 → 成员限额: the overview', () => {
  it('reads the limits of the administrator\'s team; 含下级 is sent to the server', async () => {
    await mount('/team/member-limits')
    expect(lists()).toHaveLength(1)
    expect(lists()[0].url).toBe('/gatex/team/teams/2/limits')
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 20 })
    expect(lists()[0].params).not.toHaveProperty('subtree')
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

  it('shows concurrency, RPM (0 as 不限), the policy and each platform quota as usage against its limit', async () => {
    await mount()
    const bob = rowOf('bob@gatex.dev')
    expect(bob.querySelector('[data-test=limit-concurrency]')!.textContent).toBe('3')
    expect(bob.querySelector('[data-test=limit-rpm]')!.textContent).toBe('60')
    expect(bob.querySelector('[data-test=limit-rate-policy]')!.textContent!.replace(/\s+/g, ' ').trim()).toBe('高频')
    expect([...bob.querySelectorAll('[data-test=limit-quotas] li')].map((li) => [...li.children].map((s) => s.textContent!.replace(/\s+/g, ' ').trim()))).toEqual([
      ['Anthropic', '日 ¥2.50 / ¥10.00', '月 ¥40.00 / ¥100.00'],
      ['OpenAI', '月 ¥5.25 / ¥50.00']
    ])
    const carol = rowOf('carol@gatex.dev')
    expect(carol.querySelector('[data-test=limit-rpm]')!.textContent).toBe('不限')
    expect(carol.querySelector('[data-test=limit-quotas]')).toBeNull()
    expect(carol.querySelector('[data-test=limit-rate-policy]')!.textContent!.replace(/\s+/g, ' ').trim()).toBe('标准 默认')
  })

  it('a usage below one cent keeps four decimals; active members carry no status tag', async () => {
    await mount('/team/member-limits?subtree=1', 'alice@gatex.dev', () => mockOtherAdminSetsLimits(4, { quotas: [quota('anthropic', 100, 0.001)] }))
    expect(rowOf('bob@gatex.dev').querySelector('[data-test=limit-quotas]')!.textContent!.replace(/\s+/g, ' ')).toContain('月 ¥0.0010 / ¥100.00')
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
    await waitFor(() => rowOf('bob@gatex.dev').querySelector('[data-test=limit-concurrency]')!.textContent === '8')
    // nothing was lost: both platforms are still there
    expect(rowOf('bob@gatex.dev').querySelectorAll('[data-test=limit-quotas] li')).toHaveLength(2)
  })

  it('a failed read shows the error with a retry', async () => {
    await mount('/team/member-limits?subtree=1', 'alice@gatex.dev', () => setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/limits', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=list-error]')).not.toBeNull()
    click(btn('重试'))
    await waitFor(() => !!rowOf('bob@gatex.dev'))
  })
})
