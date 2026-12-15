import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import RatePoliciesView from '../RatePoliciesView.vue'
import { $, $$, btn, captureRequests, click, menuItem, mountView, setInput, spyConsole, waitFor } from './helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const bodyRows = (sel: string) => $$(`${sel} tbody tr`).filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const cells = (r: Element) => [...r.querySelectorAll('td')].map((c) => c.textContent!.replace(/\s+/g, ' ').trim())
const policyRows = () => bodyRows('[data-test=rate-policies]')
const bindingRows = () => bodyRows('[data-test=rate-bindings]')
const policyRow = (name: string) => policyRows().find((r) => cells(r)[0].startsWith(name))!
const bound = (name: string) => cells(policyRow(name))[4]
const scheduleCell = (name: string) => cells(policyRow(name))[3]
const toasts = () => useToast().toasts.value.map((x) => x.message)
const dialog = () => $('[role=dialog]')!
/** Pick the option whose label contains `text` (labels carry the team, the e-mail or 默认 too). */
async function choose(triggerId: string, text: string) {
  click(document.getElementById(triggerId))
  await waitFor(() => $$('[role=option]').some((o) => o.textContent!.includes(text)))
  click($$('[role=option]').find((o) => o.textContent!.includes(text)))
  await flushPromises()
}
async function addRule(kind: 'request' | 'token', prefix = '') {
  click($(`[data-test=${prefix}rules-${kind}-add]`))
  await flushPromises()
}
/** Pin the clock (Date only: the async helpers keep real timers). 15:30Z is 23:30 in Shanghai, 04:00Z is 12:00. */
const NIGHT = new Date('2026-12-08T15:30:00Z')
const NOON = new Date('2026-12-08T04:00:00Z')
function pinClock(at: Date) {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(at)
}

async function mount(url = '/team/limits') {
  cap = captureRequests()
  const r = await mountView(RatePoliciesView, '/team/limits', 'admin@gatex.dev', 0, url)
  await waitFor(() => policyRows().length > 0)
  await flushPromises()
  return r
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  vi.useRealTimers()
  cap?.stop()
  con.restore()
  cleanup()
})

describe('RatePoliciesView: policies', () => {
  it('lists every policy with its rules, the default marked, and the binding counts', async () => {
    await mount()
    // The description is read with the cell (sr-only) but is not a visible second line.
    expect(policyRows().map((r) => [0, 1, 2, 4].map((i) => cells(r)[i]))).toEqual([
      ['标准未单独绑定的成员默认', '60 次 / 1 分钟1,000 次 / 1 小时', '200,000 Token / 1 分钟', '成员 0 · 密钥 0'],
      ['豁免不受默认策略限制', '不限', '不限', '成员 1 · 密钥 0'],
      ['高频批量任务与评测', '300 次 / 1 分钟', '1,000,000 Token / 1 分钟20,000,000 Token / 1 天', '成员 1 · 密钥 1']
    ])
    expect(scheduleCell('标准')).toBe('—')
  })

  it('a policy is one line: its description shows on hover over the name', async () => {
    await mount()
    const cell = policyRow('高频').querySelector('td')!
    expect(cell.querySelector('p')).toBeNull()
    expect([...cell.querySelectorAll('span')].filter((s) => s.textContent === '批量任务与评测').every((s) => s.classList.contains('sr-only'))).toBe(true)
    const tip = () => $$('.gx-tooltip').find((x) => x.textContent!.includes('批量任务与评测'))
    expect(tip()).toBeUndefined()
    cell.querySelector('[data-test=rate-policy-desc] [data-test=rate-open]')!.dispatchEvent(new MouseEvent('pointermove'))
    await waitFor(() => !!tip())
    expect(tip()).not.toBeUndefined()
  })

  it('create: nothing is sent while the name is missing or two rules share a window; then the rules go sorted', async () => {
    await mount()
    click($('[data-test=rate-create]'))
    await waitFor(() => !!document.getElementById('rate-name'))
    await addRule('request')
    await addRule('request')
    setInput(document.getElementById('rule-request-0-limit') as HTMLInputElement, '600')
    setInput(document.getElementById('rule-request-1-limit') as HTMLInputElement, '10')
    click($('[data-test=rate-save]'))
    await flushPromises()
    expect(dialog().textContent).toContain('请填写策略名称')
    expect(dialog().textContent).toContain('与其他规则的窗口重复')
    expect(cap.where('POST', '/rate-policies')).toHaveLength(0)

    setInput(document.getElementById('rate-name') as HTMLInputElement, ' 夜间批量 ')
    // the first rule: 600 per hour
    await choose('rule-request-0-unit', '小时')
    click($('[data-test=rate-save]'))
    await waitFor(() => cap.where('POST', '/rate-policies').length === 1)
    expect(cap.where('POST', '/rate-policies')[0].body).toEqual({
      name: '夜间批量',
      description: '',
      is_default: false,
      request_rules: [
        { limit: 10, window_seconds: 60 },
        { limit: 600, window_seconds: 3600 }
      ],
      token_rules: [],
      schedules: [],
      timezone: expect.any(String)
    })
    await waitFor(() => toasts().includes('策略已创建') && policyRows().length === 4)
  })

  it('a limit beyond the bound is refused before sending', async () => {
    await mount()
    click($('[data-test=rate-create]'))
    await waitFor(() => !!document.getElementById('rate-name'))
    setInput(document.getElementById('rate-name') as HTMLInputElement, '太大')
    await addRule('request')
    setInput(document.getElementById('rule-request-0-limit') as HTMLInputElement, '2147483648')
    click($('[data-test=rate-save]'))
    await flushPromises()
    expect(dialog().textContent).toContain('请输入 1 至 2,147,483,647 的整数')
    expect(cap.where('POST', '/rate-policies')).toHaveLength(0)
  })

  it('edit starts from the stored rules and sends the whole policy', async () => {
    await mount()
    click(policyRow('高频').querySelector('[data-test=row-inline]')!)
    await waitFor(() => !!document.getElementById('rate-name'))
    expect((document.getElementById('rate-name') as HTMLInputElement).value).toBe('高频')
    expect((document.getElementById('rule-token-1-window') as HTMLInputElement).value).toBe('24')
    click($('[data-test=rate-default]'))
    click($('[data-test=rate-save]'))
    await waitFor(() => cap.where('PUT', '/rate-policies/2').length === 1)
    expect(cap.where('PUT', '/rate-policies/2')[0].body).toMatchObject({ name: '高频', is_default: true, token_rules: [{ limit: 1000000, window_seconds: 60 }, { limit: 20000000, window_seconds: 86400 }] })
    await waitFor(() => toasts().includes('策略已保存'))
    // The flag moved: 高频 is now first and marked.
    await waitFor(() => cells(policyRows()[0])[0] === '高频批量任务与评测默认')
  })

  it('设为默认策略 has no caption under it: the rule is on hover and describes the switch', async () => {
    await mount()
    click($('[data-test=rate-create]'))
    await waitFor(() => !!document.getElementById('rate-name'))
    const hint = '没有绑定策略的成员使用默认策略；密钥只按自己的绑定限流'
    expect($$('[role=dialog] p').some((p) => p.textContent!.includes(hint))).toBe(false)
    expect($('[data-test=rate-default-hint]')!.getAttribute('aria-label')).toBe(hint)
    const desc = $('[data-test=rate-default]')!.getAttribute('aria-describedby')!
    expect(document.getElementById(desc)!.textContent).toBe(hint)
  })

  it('an empty list says so and offers no second 新建策略 (the header has it)', async () => {
    cap = captureRequests()
    await mountView(RatePoliciesView, '/team/limits', 'admin@gatex.dev', 0, '/team/limits', async () =>
      setMockFault({ method: 'GET', path: '/gatex/admin/rate-policies', status: 200, body: { code: 0, message: 'success', data: [] } })
    )
    await waitFor(() => !!$('[data-test=rate-policies] [data-test=list-empty]'))
    expect($('[data-test=rate-policies] [data-test=list-empty]')!.querySelector('button')).toBeNull()
    expect($$('button').filter((b) => b.textContent!.trim() === '新建策略')).toHaveLength(1)
  })

  it('a server refusal stays in the dialog', async () => {
    await mount()
    click($('[data-test=rate-create]'))
    await waitFor(() => !!document.getElementById('rate-name'))
    setInput(document.getElementById('rate-name') as HTMLInputElement, '高频')
    click($('[data-test=rate-save]'))
    await waitFor(() => !!$('[data-test=rate-form-error]'))
    expect($('[data-test=rate-form-error]')!.textContent).toBe('已有同名的限流策略')
  })

  it('a bound policy cannot be deleted; an unbound one is deleted after confirming', async () => {
    await mount()
    click(policyRow('高频').querySelector('[data-test=row-more]')!)
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const del = $$('[role=menuitem]').find((e) => e.textContent!.includes('删除'))!
    expect(del.getAttribute('aria-disabled') === 'true' || (del as HTMLButtonElement).disabled).toBe(true)
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()

    click(await menuItem(policyRow('标准').querySelector('[data-test=row-more]')!, '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('[data-test=confirm-message]')!.textContent).toContain('标准')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes('策略已删除') && policyRows().length === 2)
    expect(cap.where('DELETE', '/rate-policies/1')).toHaveLength(1)
  })
})

const drawerRows = () => bindingRows()
const drawerRow = (text: string) => drawerRows().find((r) => cells(r)[0].includes(text))!
const bindingGets = () => cap.where('GET', '/rate-bindings')
async function openDetail(name: string) {
  click(policyRow(name).querySelector('[data-test=rate-open]'))
  await waitFor(() => !!$('[data-test=rate-detail]') && drawerRows().length > 0)
  await flushPromises()
}
const tab = (type: 'member' | 'api_key') => $(`[data-test=rate-detail] [data-value=${type}]`)

describe('RatePoliciesView: one page, no tabs; the policy detail holds the bindings', () => {
  it('the page is the policy list: no tab strip, no bindings table, no binding read until a policy is opened', async () => {
    await mount()
    expect($('[data-test=limits-tabs]')).toBeNull()
    expect($('[data-test=rate-bindings]')).toBeNull()
    expect(bindingGets()).toHaveLength(0)
  })

  it('opening a policy shows its rules and its members, read with the policy as the filter', async () => {
    await mount()
    await openDetail('高频')
    expect($('[data-test=rate-detail] [data-test=rate-rules-request]')!.textContent).toContain('300 次 / 1 分钟')
    expect(bindingGets()).toHaveLength(1)
    expect(bindingGets()[0].params).toMatchObject({ policy_id: 2, target_type: 'member', page: 1 })
    expect(drawerRows()).toHaveLength(1)
    expect(cells(drawerRows()[0]).slice(0, 2)).toEqual(['Bobbob@gatex.dev', '平台组'])
  })

  it('the 密钥 tab lists the keys bound to the policy', async () => {
    await mount()
    await openDetail('高频')
    click(tab('api_key'))
    await waitFor(() => bindingGets().length === 2)
    expect(bindingGets()[1].params).toMatchObject({ policy_id: 2, target_type: 'api_key' })
    await waitFor(() => drawerRows().length === 1)
  })

  it('a policy with nothing bound says so', async () => {
    await mount()
    await waitFor(() => policyRows().length === 3)
    click(await menuItem(policyRow('标准').querySelector('[data-test=row-more]')!, '详情'))
    await waitFor(() => !!$('[data-test=rate-detail]') && !!$('[data-test=rate-detail] [data-test=list-empty]'))
    expect($('[data-test=rate-detail] [data-test=list-empty]')!.textContent).toContain('还没有绑定成员')
  })

  it('unbinding says what applies afterwards, sends the delete, and the counts follow', async () => {
    await mount()
    await openDetail('豁免')
    click(drawerRow('Alice').querySelector('[data-test=rate-unbind]'))
    const top = () => $$('[role=dialog]').at(-1)!
    await waitFor(() => !!top().querySelector('p') && top().textContent!.includes('解绑后'))
    expect(top().querySelector('p')!.textContent).toBe('解绑后「Alice」改用默认策略「标准」，立即生效。确定解绑吗？')
    click(btn('解绑', top()))
    await waitFor(() => toasts().includes('已解绑') && bound('豁免') === '成员 0 · 密钥 0')
    expect(cap.where('DELETE', '/rate-bindings/2')).toHaveLength(1)
    await waitFor(() => !!$('[data-test=rate-detail] [data-test=list-empty]'))
  })

  it('绑定成员 in the row menu: the kind is fixed, the policy is preselected, the binding is sent and the count follows', async () => {
    await mount()
    click(await menuItem(policyRow('高频').querySelector('[data-test=row-more]')!, '绑定成员'))
    await waitFor(() => !!document.getElementById('rate-bind-member'))
    expect(btn('密钥', dialog())).toBeUndefined()
    await choose('rate-bind-member', 'Newbie')
    await waitFor(() => !!$('[data-test=rate-bind-current]'))
    expect($('[data-test=rate-bind-current]')!.textContent).toBe('当前：标准（默认策略）')
    click($('[data-test=rate-bind-save]'))
    await waitFor(() => cap.where('PUT', '/rate-bindings').length === 1)
    expect(cap.where('PUT', '/rate-bindings')[0].body).toEqual({ target_type: 'member', target_id: 6, policy_id: 2 })
    await waitFor(() => toasts().includes('已绑定') && bound('高频') === '成员 2 · 密钥 1')
  })

  it('绑定密钥 picks a key by search', async () => {
    await mount()
    click(await menuItem(policyRow('豁免').querySelector('[data-test=row-more]')!, '绑定密钥'))
    await waitFor(() => !!document.getElementById('rate-bind-key'))
    expect(document.getElementById('rate-bind-member')).toBeNull()
    await choose('rate-bind-key', 'Alice')
    click($('[data-test=rate-bind-save]'))
    await waitFor(() => cap.where('PUT', '/rate-bindings').length === 1)
    expect(cap.where('PUT', '/rate-bindings')[0].body).toMatchObject({ target_type: 'api_key', policy_id: 3 })
  })

  it('the bind button of the detail binds on the tab that is open, and the list reads again', async () => {
    await mount()
    await openDetail('高频')
    click($('[data-test=rate-detail-bind]'))
    await waitFor(() => !!document.getElementById('rate-bind-member'))
    await choose('rate-bind-member', 'Newbie')
    click($('[data-test=rate-bind-save]'))
    await waitFor(() => cap.where('PUT', '/rate-bindings').length === 1)
    await waitFor(() => drawerRows().length === 2)
  })

  it('nothing is sent without a target', async () => {
    await mount()
    click(await menuItem(policyRow('高频').querySelector('[data-test=row-more]')!, '绑定成员'))
    await waitFor(() => !!document.getElementById('rate-bind-member'))
    click($('[data-test=rate-bind-save]'))
    await flushPromises()
    expect(dialog().textContent).toContain('请选择绑定对象')
    expect(cap.where('PUT', '/rate-bindings')).toHaveLength(0)
  })

  it('a failed read in the detail shows the error with a retry', async () => {
    cap = captureRequests()
    await mountView(RatePoliciesView, '/team/limits', 'admin@gatex.dev', 0, '/team/limits', async () => setMockFault({ method: 'GET', path: '/gatex/admin/rate-bindings', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => policyRows().length > 0)
    click(policyRow('高频').querySelector('[data-test=rate-open]'))
    await waitFor(() => !!$('[data-test=rate-bindings] [data-test=list-error]'))
    click(btn('重试', $('[data-test=rate-bindings]')!))
    await waitFor(() => drawerRows().length === 1)
  })
})

describe('RatePoliciesView: 时段调度 (tidal periods)', () => {
  const card = (i: number) => $$('[data-test=schedule]')[i]
  const input = (id: string) => document.getElementById(id) as HTMLInputElement
  async function openCreate(name: string) {
    click($('[data-test=rate-create]'))
    await waitFor(() => !!document.getElementById('rate-name'))
    setInput(input('rate-name'), name)
  }
  async function addSchedule() {
    click($('[data-test=schedules-add]'))
    await flushPromises()
  }

  it('the column lists each period on one line; the one in force on the server is marked', async () => {
    pinClock(NIGHT)
    await mount()
    expect(scheduleCell('高频')).toContain('夜间低谷 · 每天 22:00–次日 08:00')
    expect(policyRow('高频').querySelector('[data-test=rate-schedule-active]')!.textContent).toBe('生效中')
    // The rules of the period are read with the cell and shown on hover.
    expect(scheduleCell('高频')).toContain('请求限制：1,500 次 / 1 分钟')
    expect(scheduleCell('豁免')).toBe('—')
  })

  it('outside every period the base rules apply: nothing is marked', async () => {
    pinClock(NOON)
    await mount()
    expect(scheduleCell('高频')).toContain('夜间低谷 · 每天 22:00–次日 08:00')
    expect(policyRow('高频').querySelector('[data-test=rate-schedule-active]')).toBeNull()
  })

  it('the detail shows the base rules and each period with its rules, in the stored zone', async () => {
    pinClock(NIGHT)
    await mount()
    await openDetail('高频')
    const sec = $('[data-test=rate-detail-schedules]')!
    expect(sec.textContent).toContain('按 Asia/Shanghai 时间')
    const period = sec.querySelector('[data-test=rate-detail-schedule]')!
    expect(period.textContent).toContain('夜间低谷 · 每天 22:00–次日 08:00')
    expect(period.textContent).toContain('生效中')
    expect(period.querySelector('[data-test=rate-rules-request]')!.textContent).toContain('1,500 次 / 1 分钟')
    expect($('[data-test=rate-detail-base]')!.textContent).not.toContain('生效中')
  })

  it('a new period copies the base rules, runs every night by default, and is sent with the zone', async () => {
    await mount()
    await openCreate('TokenGo')
    await addRule('request')
    setInput(input('rule-request-0-limit'), '200')
    await addRule('token')
    setInput(input('rule-token-0-limit'), '5000000')
    expect($('[data-test=schedules-empty]')).not.toBeNull()
    await addSchedule()
    expect($('[data-test=schedules-empty]')).toBeNull()
    expect(input('schedule-0-start').value).toBe('22:00')
    expect(input('schedule-0-end').value).toBe('08:00')
    expect(card(0).textContent).toContain('22:00–次日 08:00')
    expect(input('schedule-0-rule-request-0-limit').value).toBe('200')
    expect(input('rate-timezone').value).not.toBe('')
    setInput(input('schedule-0-name'), ' 夜间低谷 ')
    setInput(input('schedule-0-rule-request-0-limit'), '5000')
    setInput(input('schedule-0-rule-token-0-limit'), '10000000')
    setInput(input('rate-timezone'), 'Asia/Shanghai')
    click($('[data-test=rate-save]'))
    await waitFor(() => cap.where('POST', '/rate-policies').length === 1)
    expect(cap.where('POST', '/rate-policies')[0].body).toMatchObject({
      name: 'TokenGo',
      request_rules: [{ limit: 200, window_seconds: 60 }],
      token_rules: [{ limit: 5000000, window_seconds: 60 }],
      timezone: 'Asia/Shanghai',
      schedules: [
        {
          name: '夜间低谷',
          days: [1, 2, 3, 4, 5, 6, 7],
          start: '22:00',
          end: '08:00',
          request_rules: [{ limit: 5000, window_seconds: 60 }],
          token_rules: [{ limit: 10000000, window_seconds: 60 }]
        }
      ]
    })
    await waitFor(() => toasts().includes('策略已创建') && policyRows().length === 4)
    expect(scheduleCell('TokenGo')).toContain('夜间低谷 · 每天 22:00–次日 08:00')
  })

  it('days, presets and order are edited in place; the order is the priority', async () => {
    await mount()
    await openCreate('潮汐')
    await addSchedule()
    await addSchedule()
    click($('[data-test=schedule-1-preset-weekend]'))
    await flushPromises()
    setInput(input('schedule-1-start'), '00:00')
    setInput(input('schedule-1-end'), '00:00')
    setInput(input('schedule-1-name'), '周末全天')
    await flushPromises()
    expect(card(1).textContent).toContain('全天')
    // Weekdays only for the first: switch Saturday and Sunday off.
    click($('[data-test=schedule-0-day-6]'))
    click($('[data-test=schedule-0-day-7]'))
    await flushPromises()
    expect($('[data-test=schedule-0-day-6]')!.getAttribute('aria-pressed')).toBe('false')
    // The weekend period goes first.
    click(card(1).querySelector('[data-test=schedule-up]'))
    await flushPromises()
    expect(input('schedule-0-name').value).toBe('周末全天')
    expect(card(0).querySelector('[data-test=schedule-up]')!.hasAttribute('disabled')).toBe(true)
    click($('[data-test=rate-save]'))
    await waitFor(() => cap.where('POST', '/rate-policies').length === 1)
    const body = cap.where('POST', '/rate-policies')[0].body as { schedules: { name: string; days: number[]; start: string; end: string }[] }
    expect(body.schedules.map((x) => [x.name, x.days, x.start, x.end])).toEqual([
      ['周末全天', [6, 7], '00:00', '00:00'],
      ['', [1, 2, 3, 4, 5], '22:00', '08:00']
    ])
  })

  it('a period without days, a bad time or an unknown zone is refused before sending', async () => {
    await mount()
    await openCreate('不全')
    await addSchedule()
    for (const d of [1, 2, 3, 4, 5, 6, 7]) click($(`[data-test=schedule-0-day-${d}]`))
    setInput(input('schedule-0-start'), '')
    setInput(input('rate-timezone'), 'Mars/Olympus')
    click($('[data-test=rate-save]'))
    await flushPromises()
    expect(dialog().textContent).toContain('请至少选择一天')
    expect(dialog().textContent).toContain('请输入 00:00 至 23:59')
    expect(dialog().textContent).toContain('请填写 IANA 时区，如 Asia/Shanghai')
    expect(cap.where('POST', '/rate-policies')).toHaveLength(0)
  })

  it('edit starts from the stored periods; removing the last one sends an empty list', async () => {
    await mount()
    click(policyRow('高频').querySelector('[data-test=row-inline]')!)
    await waitFor(() => !!document.getElementById('rate-name'))
    expect($$('[data-test=schedule]')).toHaveLength(1)
    expect(input('schedule-0-name').value).toBe('夜间低谷')
    expect(input('schedule-0-rule-request-0-limit').value).toBe('1500')
    expect(input('rate-timezone').value).toBe('Asia/Shanghai')
    click($('[data-test=schedule-remove]'))
    await flushPromises()
    expect($('[data-test=schedules-empty]')).not.toBeNull()
    click($('[data-test=rate-save]'))
    await waitFor(() => cap.where('PUT', '/rate-policies/2').length === 1)
    expect(cap.where('PUT', '/rate-policies/2')[0].body).toMatchObject({ name: '高频', schedules: [] })
    await waitFor(() => toasts().includes('策略已保存'))
    await waitFor(() => scheduleCell('高频') === '—')
  })
})
