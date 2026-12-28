import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { createProvider, getProvider, recoverProvider } from '@/api/providers'
import { addMockDefaultGroup, mockAccountRecord, mockAccountsSnapshot, mockAccountTestCalls, patchMockAccount, setMockAccountTest } from '@/api/mock/accountsData'
import { bumpMockProvider, MOCK_AISTACK_GATEWAY, mockProviderRow, setMockAIStack, setMockProbe, setMockPublishedCodes } from '@/api/mock/providerOnboardData'
import { formatDateTime } from '@/components/house'
import ProvidersView from '../ProvidersView.vue'
import { $, $$, answered, btn, captureRequests, click, menuItem, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

/** The provider accounts of the mock; the other upstream accounts it holds (OAuth and the like) are no providers. */
const SEEDED = ['anthropic-broken', 'anthropic-pool', 'Kimi Coding 套餐', 'openai-main', 'Qwen3-32B 内部']

const rows = () => $$('tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const rowOf = (name: string) => rows().find((r) => r.querySelector('td')!.textContent!.trim() === name)!
const names = () => rows().map((r) => r.querySelector('td')!.textContent!.trim())
const lists = () => cap.calls.filter((c) => c.method === 'GET' && /\/gatex\/admin\/providers$/.test(c.url))
const labelFor = (text: string) => $$('label').find((l) => l.textContent!.trim() === text)!.getAttribute('for')!
const val = (id: string) => ($(`#${id}`) as HTMLInputElement).value
const input = (sel: string) => $<HTMLInputElement>(sel)
const inputs = (sel: string) => $$(sel) as HTMLInputElement[]
const toasts = () => useToast().toasts.value
const shown = (sel: string) => ($(sel) as HTMLElement).style.display !== 'none'
const accountNamed = (name: string) => mockAccountsSnapshot().find((a) => a.name === name)!

/** `setup` runs after the (state-resetting) login and before the page mounts. */
async function mount(url = '/platform/providers', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(ProvidersView, '/platform/providers', 'admin@gatex.dev', 0, url, setup)
  await waitFor(() => rows().length > 0 || !!$('[data-test^=list-]'))
  await flushPromises()
  return r
}

/** The row's own menu entry (更多). */
const rowMenu = (name: string, label: string) => menuItem(rowOf(name).querySelector('[data-test=row-more]')!, label)
const createMenu = (label: string) => menuItem($('[data-test=provider-create]')!, label)

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  // No key, stored or typed, ever reaches the page.
  const html = document.body.innerHTML
  const leak = /secret-0000|sk-typed-new-key|sk-created-key/.exec(html)
  const where = leak && html.slice(Math.max(0, leak.index - 100), leak.index + 40)
  const leaked = con.leaked()
  con.restore()
  // Cleaned up before anything is asserted: a failed assertion must not leave a page behind for the next test.
  cleanup()
  expect(where).toBeNull()
  expect(leaked).toBe(false)
})

describe('list (GET /gatex/admin/providers)', () => {
  it('loads the first page with the server defaults and shows the columns', async () => {
    await mount()
    expect(lists()).toHaveLength(1)
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 20, sort_by: 'name', sort_order: 'asc' })
    expect(lists()[0].params).not.toHaveProperty('kind')
    expect(names()).toEqual(SEEDED)
    expect(names()).not.toContain('claude-max-oauth')
    expect($$('thead th').map((th) => th.textContent!.trim())).toEqual(['名称', '接入方式', '模型', '平台 / 类型', '状态', '可调度', '分组', '区域 / 档位', '优先级', '并发', '操作'])
    expect($$('thead th').at(-1)!.style.width).toBe('96px')
    expect($$('a').some((a) => a.getAttribute('href')?.startsWith('/console'))).toBe(false)
  })

  it('an account without a GateX record is no provider (404 GATEX_PROVIDER_NOT_FOUND)', async () => {
    await mount()
    await expect(getProvider(5)).rejects.toMatchObject({ status: 404, reason: 'GATEX_PROVIDER_NOT_FOUND' })
    await expect(recoverProvider(5)).rejects.toMatchObject({ status: 404, reason: 'GATEX_PROVIDER_NOT_FOUND' })
  })

  it('接入方式 says how each account came in; the models column lists its codes', async () => {
    await mount()
    const access = (n: string) => rowOf(n).querySelector('[data-test=row-access]')!
    expect(access('Qwen3-32B 内部').getAttribute('data-kind')).toBe('self_hosted')
    expect(access('Qwen3-32B 内部').textContent!.trim()).toBe('私有化部署')
    expect(access('openai-main').getAttribute('data-kind')).toBe('vendor')
    expect(access('openai-main').textContent).toContain('供应商')
    expect(access('openai-main').textContent).toContain('OpenAI')
    expect(access('Kimi Coding 套餐').textContent).toContain('Kimi Coding Plan（套餐）')
    expect(rowOf('openai-main').querySelector('[data-test=row-models]')!.textContent).toContain('gpt-5')
    expect(rowOf('Qwen3-32B 内部').querySelector('[data-test=row-models]')!.textContent!.trim()).toBe('qwen3-32b')
  })

  it('the kind switch is 全部 / 私有化部署 / 供应商, server side and mirrored in the URL', async () => {
    const { router } = await mount()
    expect($$('[data-test=kind-filter] button').map((b) => b.textContent!.trim())).toEqual(['全部', '私有化部署', '供应商'])
    expect($('[data-test=kind-filter]')!.classList.contains('mb-3')).toBe(false)
    expect($('[data-test=kind-filter] .gx-segmented')!.classList.contains('gx-segmented-sm')).toBe(false)
    const seg = (v: string) => $(`[data-test=kind-filter] button[data-value="${v}"]`)
    click(seg('self_hosted'))
    await waitFor(() => lists().length === 2 && names().length === 1)
    expect(lists()[1].params).toMatchObject({ kind: 'self_hosted', page: 1 })
    expect(names()).toEqual(['Qwen3-32B 内部'])
    await waitFor(() => router.currentRoute.value.query.kind === 'self_hosted')
    expect(seg('self_hosted')!.getAttribute('aria-pressed')).toBe('true')
    click(seg('vendor'))
    await waitFor(() => lists().length === 3 && names().length === 4)
    expect(names()).toEqual(['anthropic-broken', 'anthropic-pool', 'Kimi Coding 套餐', 'openai-main'])
    click(seg(''))
    await waitFor(() => lists().length === 4 && names().length === 5)
    expect(lists()[3].params).not.toHaveProperty('kind')
  })

  it('search, platform, status and group are SERVER side', async () => {
    await mount()
    await pickOption(labelFor('平台'), 'Anthropic')
    await waitFor(() => lists().length === 2 && names().length === 2)
    expect(lists()[1].params).toMatchObject({ platform: 'anthropic', page: 1 })
    expect(names()).toEqual(['anthropic-broken', 'anthropic-pool'])

    await pickOption(labelFor('状态'), '异常')
    await waitFor(() => lists().length === 3 && names().length === 1)
    expect(lists()[2].params).toMatchObject({ platform: 'anthropic', status: 'error' })

    click($('[data-test=qf-reset]'))
    await waitFor(() => lists().length === 4 && names().length === 5)
    await pickOption(labelFor('分组'), '未分组')
    await waitFor(() => lists().length === 5 && names().length === 2)
    expect(lists()[4].params).toMatchObject({ group: 'ungrouped' })
    expect(names()).toEqual(['Kimi Coding 套餐', 'Qwen3-32B 内部'])

    click($('[data-test=qf-reset]'))
    await waitFor(() => lists().length === 6 && names().length === 5)
    setInput($<HTMLInputElement>('form input'), '  POOL ')
    click($('[data-test=qf-search]'))
    await waitFor(() => lists().length === 7 && names().length === 1)
    expect(lists()[6].params).toMatchObject({ search: 'POOL' })
  })

  it('the platform filter offers the platforms a provider can be on, self-hosted first', async () => {
    await mount()
    click(document.getElementById(labelFor('平台')))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['全部', 'OpenAI', 'Anthropic', 'Gemini', 'Kimi', '智谱 GLM', 'DeepSeek', 'MiniMax'])
  })

  it('there is no type filter: no 更多筛选, and no type is sent even from the address', async () => {
    await mount('/platform/providers?type=oauth&platform=grok')
    expect($('[data-test=qf-more]')).toBeNull()
    expect($$('label').some((l) => l.textContent!.trim() === '类型')).toBe(false)
    expect(lists()[0].params).not.toHaveProperty('type')
    // A platform no provider can be on is dropped like any unknown value.
    expect(lists()[0].params).not.toHaveProperty('platform')
    expect(names()).toHaveLength(5)
  })

  it('sorting is server side: the column header sends sort_by / sort_order', async () => {
    const { router } = await mount()
    click($$('thead th').find((th) => th.textContent!.includes('优先级'))!)
    await waitFor(() => lists().at(-1)!.params.sort_by === 'priority')
    expect(lists().at(-1)!.params).toMatchObject({ sort_by: 'priority', sort_order: 'asc' })
    await waitFor(() => names()[0] === 'openai-main')
    expect(router.currentRoute.value.query).toMatchObject({ sort_by: 'priority', sort_order: 'asc' })
    click($$('thead th').find((th) => th.textContent!.includes('优先级'))!)
    await waitFor(() => lists().at(-1)!.params.sort_order === 'desc')
    await waitFor(() => names()[0] === 'anthropic-pool')
    expect($$('thead th').find((th) => th.textContent!.includes('分组'))!.getAttribute('aria-sort')).toBeNull()
  })

  it('pagination is real: page and page_size go to the server', async () => {
    await mount('/platform/providers?page_size=10', async () => {
      for (let i = 1; i <= 12; i++) {
        const n = String(i).padStart(2, '0')
        await createProvider({ kind: 'self_hosted', name: `extra-${n}`, platform: 'openai', base_url: 'http://10.0.0.1:8000/v1', api_key: 'k', models: [{ code: `m-${n}`, upstream: 'm', model_type: 'chat', context_window: 0 }] })
      }
    })
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 10 })
    expect(names()).toHaveLength(10)
    click(btn('2')!)
    await waitFor(() => lists().length === 2 && names().includes('openai-main'))
    expect(lists()[1].params).toMatchObject({ page: 2, page_size: 10 })
    expect(names()).toHaveLength(7)
  })

  it('the list error is inline with retry', async () => {
    cap = captureRequests()
    await mountView(ProvidersView, '/platform/providers', 'admin@gatex.dev', 0, '/platform/providers', async () => {
      setMockFault({ method: 'GET', path: '/gatex/admin/providers', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL_ERROR' }, times: 1 })
    })
    await waitFor(() => !!$('[data-test=list-error]'))
    click(btn('重试', $('[data-test=list-error]')!)!)
    await waitFor(() => names().length > 0)
  })
})

describe('状态悬浮提示: the pause probe (provider.probe)', () => {
  const local = (h: number, m: number, s: number) => new Date(2026, 11, 5, h, m, s).toISOString()
  const tip = (name: string) => rowOf(name).querySelector('[data-test=row-status]')!.getAttribute('title')!

  it('a failed probe: 最近探测 HH:mm:ss 失败（原因）· 下次 HH:mm:ss, under the state and its end', async () => {
    const until = new Date(Date.now() + 9 * 60_000).toISOString()
    await mount('/platform/providers', async () => {
      patchMockAccount(2, { overload_until: until })
      setMockProbe(2, { last_at: local(14, 5, 9), last_ok: false, last_reason: 'API returned 529: overloaded_error', last_model: 'claude-sonnet-5-5', next_at: local(14, 5, 39) })
    })
    const lines = tip('anthropic-pool').split('\n')
    expect(lines[0]).toBe(`过载 至 ${formatDateTime(until)}`)
    expect(lines[1]).toBe('最近探测 14:05:09 失败（API returned 529: overloaded_error）· 下次 14:05:39')
  })

  it('a success with nothing planned; before the first probe only the next one; codes are said in words', async () => {
    await mount('/platform/providers', async () => {
      setMockProbe(2, { last_at: local(9, 0, 1), last_ok: true, last_reason: '', last_model: 'claude-sonnet-5-5', next_at: null })
      setMockProbe(1, { last_at: null, last_ok: false, last_reason: '', last_model: '', next_at: local(9, 0, 31) })
      setMockProbe(7, { last_at: local(9, 0, 2), last_ok: false, last_reason: 'no_model', last_model: '', next_at: local(9, 0, 32) })
    })
    expect(tip('anthropic-pool').split('\n')[1]).toBe('最近探测 09:00:01 成功')
    expect(tip('openai-main').split('\n')[1]).toBe('下次探测 09:00:31')
    expect(tip('anthropic-broken').split('\n')[1]).toBe('最近探测 09:00:02 失败（没有可用来探测的模型）· 下次 09:00:32')
  })

  it('no probe: the tooltip is the state alone', async () => {
    await mount()
    expect(tip('anthropic-pool')).toBe('正常')
  })
})

describe('row actions', () => {
  it('the schedulable switch posts the new value; the row keeps its provider fields', async () => {
    await mount()
    const sw = () => rowOf('openai-main').querySelector<HTMLButtonElement>('[data-test=row-schedulable]')!
    click(sw())
    await waitFor(() => sw().getAttribute('aria-checked') === 'false' && !sw().disabled)
    expect(cap.where('POST', '/admin/accounts/1/schedulable')[0].body).toEqual({ schedulable: false })
    expect(mockAccountRecord(1)!.schedulable).toBe(false)
    expect(rowOf('openai-main').textContent).toContain('已暂停调度')
    expect(rowOf('openai-main').querySelector('[data-test=row-access]')!.getAttribute('data-kind')).toBe('vendor')
  })

  it('a refused switch is a toast and the switch goes back to what the server holds', async () => {
    await mount()
    setMockFault({ method: 'POST', path: '/admin/accounts/:id/schedulable', status: 500, body: { code: 500, message: 'boom', reason: 'INTERNAL_ERROR' }, times: 1 })
    const sw = () => rowOf('openai-main').querySelector<HTMLButtonElement>('[data-test=row-schedulable]')!
    click(sw())
    await waitFor(() => toasts().some((x) => x.type === 'error'))
    await waitFor(() => !sw().disabled && sw().getAttribute('aria-checked') === 'true')
  })

  it('恢复调度 clears the error and the limits AND puts the account back into scheduling', async () => {
    await mount('/platform/providers', async () => {
      patchMockAccount(7, { schedulable: false })
    })
    click(await rowMenu('anthropic-broken', '恢复调度'))
    await waitFor(() => rowOf('anthropic-broken').textContent!.includes('正常'))
    expect(cap.where('POST', '/gatex/admin/providers/7/recover')).toHaveLength(1)
    expect(rowOf('anthropic-broken').querySelector('[data-test=row-error]')).toBeNull()
    expect(rowOf('anthropic-broken').querySelector('[data-test=model-limit]')).toBeNull()
    expect(mockAccountRecord(7)).toMatchObject({ status: 'active', error_message: '', schedulable: true })
    expect(rowOf('anthropic-broken').querySelector<HTMLButtonElement>('[data-test=row-schedulable]')!.getAttribute('aria-checked')).toBe('true')
    await waitFor(() => toasts().some((x) => x.type === 'success'))
  })

  it('恢复调度 is disabled with its reason as text when there is nothing to recover', async () => {
    await mount()
    click(rowOf('openai-main').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const item = $$('[role=menuitem]').find((e) => e.textContent!.includes('恢复调度'))!
    expect(item.hasAttribute('disabled')).toBe(true)
    expect(item.textContent).toContain('没有可清除的错误或限流')
  })

  const recoverItem = async (name: string) => {
    click(rowOf(name).querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    return $$('[role=menuitem]').find((e) => e.textContent!.includes('恢复调度'))!
  }

  it('恢复调度 is not offered for a paused account: pausing by hand is not something to recover from', async () => {
    await mount('/platform/providers', async () => {
      patchMockAccount(2, { schedulable: false })
    })
    const item = await recoverItem('anthropic-pool')
    expect(item.hasAttribute('disabled')).toBe(true)
    expect(item.textContent).toContain('没有可清除的错误或限流')
  })

  it('恢复调度 is not offered for a disabled account, even in error; it says to enable it first', async () => {
    await mount('/platform/providers', async () => {
      patchMockAccount(7, { status: 'inactive' })
    })
    const item = await recoverItem('anthropic-broken')
    expect(item.hasAttribute('disabled')).toBe(true)
    expect(item.textContent).toContain('账号已停用，先启用才能恢复调度')
  })

  it('a rate-limited account can be recovered; its scheduling switch is left as it was', async () => {
    await mount('/platform/providers', async () => {
      patchMockAccount(2, { rate_limit_reset_at: new Date(Date.now() + 3600_000).toISOString(), schedulable: false })
    })
    click(await rowMenu('anthropic-pool', '恢复调度'))
    await waitFor(() => toasts().some((x) => x.type === 'success'))
    expect(mockAccountRecord(2)).toMatchObject({ rate_limit_reset_at: null, schedulable: false })
  })

  it('a refused recovery (409 GATEX_PROVIDER_DISABLED) says to enable the account first', async () => {
    await mount()
    // Disabled after the list was read: the row still offers it.
    patchMockAccount(7, { status: 'inactive' })
    click(await rowMenu('anthropic-broken', '恢复调度'))
    await waitFor(() => toasts().some((x) => x.type === 'error'))
    expect(toasts().find((x) => x.type === 'error')!.message).toBe('账号已停用，请先启用再恢复调度')
  })

  it('the schedulable switch recomputes needs_recovery the server way: a pause is not one', async () => {
    await mount()
    const sw = () => rowOf('anthropic-pool').querySelector<HTMLButtonElement>('[data-test=row-schedulable]')!
    click(sw())
    await waitFor(() => sw().getAttribute('aria-checked') === 'false' && !sw().disabled)
    const item = await recoverItem('anthropic-pool')
    expect(item.hasAttribute('disabled')).toBe(true)
  })

  it('the row menu is 测试, 恢复调度 and 删除', async () => {
    await mount()
    click(rowOf('openai-main').querySelector('[data-test=row-more]'))
    await waitFor(() => $$('[role=menuitem]').length > 0)
    expect($$('[role=menuitem]').map((e) => (e.querySelector('.truncate')?.textContent ?? e.textContent)!.trim())).toEqual(['测试', '恢复调度', '删除'])
  })

  it('删除 asks first, says what it affects, then deletes and reloads', async () => {
    await mount()
    click(await rowMenu('openai-main', '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('1 个分组')
    expect($('.modal-content')!.textContent).not.toContain('无法在此重新添加')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !names().includes('openai-main'))
    expect(cap.where('DELETE', '/admin/accounts/1')).toHaveLength(1)
    expect(mockAccountRecord(1)).toBeUndefined()
  })

  it('删除 of an account with no group says nothing about groups', async () => {
    await mount()
    click(await rowMenu('Kimi Coding 套餐', '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).not.toContain('个分组')
  })
})

describe('测试 (POST /admin/accounts/:id/test, SSE)', () => {
  const openTest = async (name: string) => {
    click(await rowMenu(name, '测试'))
    await waitFor(() => !!$('#pt-model') && !($('[data-test=test-run]') as HTMLButtonElement).disabled)
  }
  const result = () => $('[data-test=test-result]')

  it('says it sends a real request that may cost money, before anything is sent', async () => {
    await mount()
    await openTest('openai-main')
    expect($('[data-test=test-warning]')!.textContent).toBe('测试会向上游发送一次真实请求，可能产生上游费用。')
    expect(mockAccountTestCalls()).toHaveLength(0)
    expect($('#pt-model')!.textContent).toContain('gpt-5')
  })

  it('runs with the session token, streams the answer, ends on the verdict, and the list is refreshed', async () => {
    await mount()
    await openTest('openai-main')
    let release!: () => void
    setMockAccountTest({ hold: new Promise<void>((r) => (release = r)) }, 1)
    const before = lists().length
    click($('[data-test=test-run]'))
    await waitFor(() => $('[data-test=test-run]')!.getAttribute('aria-busy') === 'true')
    expect(result()).toBeNull()
    release()
    await waitFor(() => result()?.getAttribute('data-state') === 'success')
    expect($('[data-test=test-content]')!.textContent).toBe('你好，这是一次连通性测试。')
    expect(mockAccountTestCalls()[0]).toMatchObject({ id: 1, body: { model_id: 'gpt-5' } })
    expect(mockAccountTestCalls()[0].authorization).toBe(`Bearer ${localStorage.getItem('auth_token')}`)
    await waitFor(() => lists().length > before)
  })

  it('a failed test is HTTP 200 with an error event: shown as a failure with the upstream message', async () => {
    await mount()
    await openTest('openai-main')
    setMockAccountTest({ outcome: 'error', error: 'API returned 401: invalid api key' }, 1)
    click($('[data-test=test-run]'))
    await waitFor(() => result()?.getAttribute('data-state') === 'failed')
    expect(result()!.textContent).toBe('测试失败：API returned 401: invalid api key')
  })

  it('a stream that ends without a verdict is a failure, not a success', async () => {
    await mount()
    await openTest('openai-main')
    setMockAccountTest({ outcome: 'incomplete' }, 1)
    click($('[data-test=test-run]'))
    await waitFor(() => result()?.getAttribute('data-state') === 'failed')
    expect(result()!.textContent).toBe('测试失败：测试没有返回结果')
  })

  it('closing the dialog while the test runs stops it: no verdict ever appears', async () => {
    await mount()
    await openTest('openai-main')
    let release!: () => void
    setMockAccountTest({ hold: new Promise<void>((r) => (release = r)) }, 1)
    click($('[data-test=test-run]'))
    await waitFor(() => $('[data-test=test-run]')!.getAttribute('aria-busy') === 'true')
    click($('[data-test=test-close]'))
    await waitFor(() => !$('[data-test=test-run]'))
    release()
    await new Promise((r) => setTimeout(r, 20))
    expect(result()).toBeNull()
    expect(toasts().some((x) => x.type === 'error')).toBe(false)
  })
})

describe('私有化部署', () => {
  /** A form left open keeps what was typed: tests that end with it open type a key outside the leak check. */
  async function fill(key = 'sk-created-key-000') {
    click(await createMenu('私有化部署'))
    await waitFor(() => !!$('#sh-name'))
    setInput(input('#sh-name'), 'Qwen3 内部')
    setInput(input('#sh-upstream'), 'Qwen/Qwen3-32B')
    await flushPromises()
    // The code follows the upstream id until it is typed.
    expect(val('sh-code')).toBe('qwen/qwen3-32b')
    setInput(input('#sh-code'), 'qwen3-32b')
    setInput(input('#sh-upstream'), 'Qwen/Qwen3-32B-AWQ')
    await flushPromises()
    expect(val('sh-code')).toBe('qwen3-32b')
    setInput(input('#sh-upstream'), 'Qwen/Qwen3-32B')
    setInput(input('#sh-base-url'), 'http://10.0.0.5:8000/v1')
    setInput(input('#sh-api-key'), key)
    setInput(input('#sh-context'), '32768')
    setInput(input('#sh-metrics'), 'http://10.0.0.5:8000/metrics')
    await flushPromises()
  }

  it('one screen: fill, save (one account, one mapping entry, NO group even with a default group), then test it here', async () => {
    await mount('/platform/providers', async () => {
      addMockDefaultGroup('openai')
    })
    await fill()
    expect(val('sh-concurrency')).toBe('8')
    expect($('[data-test=sh-save]')!.textContent!.trim()).toBe('保存并测试')
    click($('[data-test=sh-save]'))
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).toEqual({
      kind: 'self_hosted',
      name: 'Qwen3 内部',
      platform: 'openai',
      openai_protocol: 'chat_completions',
      fill_missing_user: false,
      base_url: 'http://10.0.0.5:8000/v1',
      api_key: 'sk-created-key-000',
      metrics_url: 'http://10.0.0.5:8000/metrics',
      models: [{ code: 'qwen3-32b', upstream: 'Qwen/Qwen3-32B', model_type: 'chat', context_window: 32768 }],
      priority: 1,
      concurrency: 8,
      load_factor: 0,
      region: 'internal',
      performance_tier: 'normal',
      ttft_p99_threshold_ms: 0,
      max_data_level: 0
    })
    expect(cap.where('POST', '/admin/accounts').filter((c) => !c.url.includes('/test'))).toHaveLength(0)
    const a = accountNamed('Qwen3 内部')
    expect(a.group_ids).toEqual([])
    expect(a.credentials).toMatchObject({ base_url: 'http://10.0.0.5:8000/v1', api_key: 'sk-created-key-000', model_mapping: { 'qwen3-32b': 'Qwen/Qwen3-32B' } })
    expect(a.extra).toMatchObject({ openai_responses_mode: 'force_chat_completions' })
    expect(mockProviderRow(a.id)).toMatchObject({ kind: 'self_hosted', metrics_url: 'http://10.0.0.5:8000/metrics' })
    // The drawer stays, now editing what was saved: the key is gone from the field.
    expect(val('sh-api-key')).toBe('')
    expect(btn('关闭')).toBeTruthy()
    await waitFor(() => names().includes('Qwen3 内部'))

    // The create tested it at once; the footer is 保存 from here on.
    await waitFor(() => $('[data-test=ct-result]')?.getAttribute('data-state') === 'success')
    expect(mockAccountTestCalls()).toHaveLength(1)
    expect(mockAccountTestCalls()[0]).toMatchObject({ id: a.id, body: { model_id: 'qwen3-32b' } })
    expect($('[data-test=sh-save]')!.textContent!.trim()).toBe('保存')

    // A 403 takes the account out of scheduling for good: the drawer says so and offers 恢复调度.
    setMockAccountTest({ outcome: 'error', error: 'API returned 403: forbidden', breaks: true }, a.id)
    click($('[data-test=ct-run]'))
    await waitFor(() => $('[data-test=ct-result]')?.getAttribute('data-state') === 'failed')
    expect(mockAccountTestCalls().at(-1)).toMatchObject({ id: a.id, body: { model_id: 'qwen3-32b' } })
    await waitFor(() => !!$('[data-test=ct-recovery]'))
    expect(mockAccountRecord(a.id)).toMatchObject({ status: 'error', schedulable: false })
    click($('[data-test=ct-recover]'))
    await waitFor(() => !$('[data-test=ct-recovery]'))
    expect(cap.where('POST', `/gatex/admin/providers/${a.id}/recover`)).toHaveLength(1)
    expect(mockAccountRecord(a.id)).toMatchObject({ status: 'active', schedulable: true })

    // A passing test leaves nothing to recover.
    setMockAccountTest(null, a.id)
    click($('[data-test=ct-run]'))
    await waitFor(() => $('[data-test=ct-result]')?.getAttribute('data-state') === 'success')
    expect($('[data-test=ct-recovery]')).toBeNull()
  })

  it('a private-protocol model (passthrough) needs no API key, gets the passthrough capability and no connection test', async () => {
    await mount()
    await fill('')
    click($('#sh-platform'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.trim() === '私有协议透传'))
    await flushPromises()
    expect($('[data-test=sh-save]')!.textContent!.trim()).toBe('保存')
    click($('[data-test=sh-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/providers').length > 0)
    // The request is captured when it is sent; the mock answers on a timer. Read the store and the page after the answer.
    await answered()
    const body = cap.where('POST', '/gatex/admin/providers')[0].body!
    expect(body).toMatchObject({ platform: 'openai', openai_protocol: 'passthrough', api_key: '' })
    const a = accountNamed('Qwen3 内部')
    expect(a.credentials).toMatchObject({ openai_capabilities: ['passthrough'] })
    expect(a.credentials).not.toHaveProperty('api_key')
    expect($('[data-test=connection-test]')).toBeNull()
  })

  it('只有 system 时补空 user 消息: an OpenAI switch, sent on create and edit, stored in the extra; not for passthrough or Anthropic', async () => {
    await mount()
    await fill()
    const toggle = () => $('[data-test=sh-fill-user]') as HTMLButtonElement | null
    expect(toggle()!.getAttribute('aria-checked')).toBe('false')
    expect(toggle()!.closest('label')!.textContent).toContain('只有 system 时补空 user 消息')
    click(toggle())
    await flushPromises()
    expect(toggle()!.getAttribute('aria-checked')).toBe('true')
    click($('[data-test=sh-save]'))
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).toMatchObject({ openai_protocol: 'chat_completions', fill_missing_user: true })
    const a = accountNamed('Qwen3 内部')
    expect(a.extra).toMatchObject({ gatex_fill_missing_user: true })
    // The drawer now edits what was saved: the switch reads back on, and switching it off is sent.
    expect(toggle()!.getAttribute('aria-checked')).toBe('true')
    click(toggle())
    await flushPromises()
    click($('[data-test=sh-save]'))
    // The request is captured when it is sent; the mock backend stores it a moment later.
    await waitFor(() => cap.where('PUT', `/gatex/admin/providers/${a.id}`).length > 0)
    expect(cap.where('PUT', `/gatex/admin/providers/${a.id}`)[0].body).toMatchObject({ fill_missing_user: false })
    await waitFor(() => !('gatex_fill_missing_user' in mockAccountRecord(a.id)!.extra))
    expect(toggle()!.getAttribute('aria-checked')).toBe('false')
  })

  it('the missing-user switch is hidden for passthrough and Anthropic, and a hidden switch sends nothing on', async () => {
    await mount()
    await fill()
    click($('[data-test=sh-fill-user]'))
    await flushPromises()
    await pickOption('sh-platform', '私有协议透传')
    expect($('[data-test=sh-fill-user]')).toBeNull()
    await pickOption('sh-platform', 'Anthropic')
    expect($('[data-test=sh-fill-user]')).toBeNull()
    click($('[data-test=sh-save]'))
    await waitFor(() => cap.where('POST', '/gatex/admin/providers').length > 0)
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).not.toHaveProperty('fill_missing_user')
    // Waits for the answer, not only the request: a save still in flight when the test ends leaves the typed key
    // on the page, and is stored after the next test's login has reset the mock, under the same name.
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(accountNamed('Qwen3 内部').extra).not.toHaveProperty('gatex_fill_missing_user')
  })

  it('shows help tooltips and configures, saves, reads back, and clears reasoning mappings on self-hosted OpenAI providers', async () => {
    await mount()
    await fill()
    expect($('[data-test=sh-fill-user-tip]')).not.toBeNull()
    expect($('[data-test=sh-rm-tip]')).not.toBeNull()
    expect($('[data-test=sh-rm-card]')).not.toBeNull()

    // Open modal, switch disabled -> replace chat_template_kwargs.enable_thinking = false
    click($('[data-test=sh-rm-edit]'))
    await waitFor(() => !!$('[data-test=rm-mode-replace]'))
    click($('[data-test=rm-mode-replace]'))
    await flushPromises()
    setInput(input('[data-test=rm-param-path-0]'), 'chat_template_kwargs.enable_thinking')
    await flushPromises()
    expect($('[data-test=rm-preview-after]')!.textContent).toContain('enable_thinking')
    click($('[data-test=rm-confirm]'))
    await waitFor(() => !$('[data-test=rm-mode-replace]'))
    expect($('[data-test=sh-rm-summary]')!.textContent).toContain('chat_template_kwargs.enable_thinking = false')

    // Save and verify stored in account extra & read back
    click($('[data-test=sh-save]'))
    await waitFor(() => !!$('[data-test=connection-test]'))
    const body = cap.where('POST', '/gatex/admin/providers')[0].body!
    expect(body).toMatchObject({
      reasoning_mappings: {
        'Qwen/Qwen3-32B': {
          schema_version: 1,
          rules: {
            disabled: {
              mode: 'replace',
              params: [{ path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: false }]
            }
          }
        }
      }
    })
    const a = accountNamed('Qwen3 内部')
    expect(a.extra).toHaveProperty('reasoning_mappings')

    // Clear and save -> sends empty reasoning_mappings: {} and deletes key in mock store
    click($('[data-test=sh-rm-clear]'))
    await flushPromises()
    click($('[data-test=sh-save]'))
    await waitFor(() => cap.where('PUT', `/gatex/admin/providers/${a.id}`).length > 0)
    expect(cap.where('PUT', `/gatex/admin/providers/${a.id}`)[0].body).toMatchObject({ reasoning_mappings: {} })
    await waitFor(() => !('reasoning_mappings' in mockAccountRecord(a.id)!.extra))
  })

  it('the protocol select has the three OpenAI protocols, Anthropic and Gemini; there is no proxy', async () => {
    await mount()
    await fill()
    expect($('#sh-proxy')).toBeNull()
    click($('#sh-platform'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['OpenAI Chat Completions', 'OpenAI Responses', '私有协议透传', 'Anthropic', 'Gemini'])
    click($$('[role=option]').find((o) => o.textContent!.trim() === 'OpenAI Responses'))
    await flushPromises()
    click($('[data-test=sh-save]'))
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(cap.where('GET', '/admin/proxies/all')).toHaveLength(0)
    const body = cap.where('POST', '/gatex/admin/providers')[0].body!
    expect(body).toMatchObject({ platform: 'openai', openai_protocol: 'responses' })
    expect(body).not.toHaveProperty('proxy_id')
    const a = accountNamed('Qwen3 内部')
    expect(a.proxy_id).toBeNull()
    expect(a.extra).toMatchObject({ openai_responses_mode: 'force_responses' })
  })

  it('priority and weight sit next to the concurrency; what is typed is sent', async () => {
    await mount()
    await fill()
    expect(val('sh-priority')).toBe('1')
    expect(val('sh-load-factor')).toBe('')
    setInput(input('#sh-priority'), '2')
    setInput(input('#sh-load-factor'), '5')
    await flushPromises()
    click($('[data-test=sh-save]'))
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).toMatchObject({ priority: 2, load_factor: 5, concurrency: 8 })
    expect(accountNamed('Qwen3 内部')).toMatchObject({ priority: 2, load_factor: 5 })
  })

  it('Anthropic sends no OpenAI protocol and no proxy', async () => {
    await mount()
    await fill()
    await pickOption('sh-platform', 'Anthropic')
    await flushPromises()
    click($('[data-test=sh-save]'))
    await waitFor(() => !!$('[data-test=connection-test]'))
    const body = cap.where('POST', '/gatex/admin/providers')[0].body!
    expect(body.platform).toBe('anthropic')
    expect(body).not.toHaveProperty('openai_protocol')
    expect(body).not.toHaveProperty('proxy_id')
  })

  it('checks what it shows and sends nothing while it is wrong', async () => {
    await mount()
    click(await createMenu('私有化部署'))
    await waitFor(() => !!$('#sh-name'))
    setInput(input('#sh-base-url'), 'ftp://x')
    setInput(input('#sh-concurrency'), '0')
    setInput(input('#sh-priority'), '0')
    setInput(input('#sh-load-factor'), '10001')
    click($('[data-test=sh-save]'))
    await waitFor(() => $$('.gx-form-error, .text-danger-500').length > 0)
    const text = $('#self-hosted-form')!.textContent!
    for (const m of ['请输入名称', '请输入上游模型 ID', '请输入对外编码', '地址需以 http:// 或 https:// 开头', '请输入 API Key', '并发需为 1 到 10000 的整数', '优先级需为 1 到 10000 的整数', '权重需为 1 到 10000 的整数，或留空']) expect(text).toContain(m)
    setInput(input('#sh-priority'), '1')
    setInput(input('#sh-load-factor'), '')
    setInput(input('#sh-concurrency'), '3')
    setInput(input('#sh-name'), 'x')
    setInput(input('#sh-upstream'), 'a b')
    setInput(input('#sh-code'), 'A:B')
    click($('[data-test=sh-save]'))
    await waitFor(() => $('#self-hosted-form')!.textContent!.includes('不能含空格或 *'))
    expect($('#self-hosted-form')!.textContent).toContain('对外编码只能用小写字母')
    expect(cap.where('POST', '/gatex/admin/providers')).toHaveLength(0)
  })

  it('a server refusal of one field is shown on that field', async () => {
    await mount()
    await fill('sk-open-form')
    setMockFault({ method: 'POST', path: '/gatex/admin/providers', status: 400, body: { code: 400, message: 'invalid provider', reason: 'GATEX_PROVIDER_INVALID', data: { field: 'base_url', reason: 'an http(s) URL' } }, times: 1 })
    click($('[data-test=sh-save]'))
    await waitFor(() => $('#self-hosted-form')!.textContent!.includes('服务端未接受这个值'))
    expect($('[data-test=connection-test]')).toBeNull()
  })

  it('edit opens the same drawer; a blank key keeps the stored one', async () => {
    await mount()
    click(rowOf('Qwen3-32B 内部').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#sh-name') && val('sh-name') === 'Qwen3-32B 内部')
    const id = accountNamed('Qwen3-32B 内部').id
    expect(val('sh-upstream')).toBe('Qwen/Qwen3-32B')
    expect(val('sh-code')).toBe('qwen3-32b')
    expect(val('sh-base-url')).toBe('http://10.20.0.8:8000/v1')
    expect(val('sh-api-key')).toBe('')
    expect(val('sh-metrics')).toBe('http://10.20.0.8:8000/metrics')
    // The platform is fixed: an OpenAI account switches between the two OpenAI protocols only.
    expect($('#sh-platform')!.textContent).toContain('OpenAI Chat Completions')
    expect(($('#sh-platform') as HTMLButtonElement).disabled).toBe(false)
    click($('#sh-platform'))
    await waitFor(() => $$('[role=option]').length > 0)
    const disabledOptions = $$('[role=option]')
      .filter((o) => o.getAttribute('aria-disabled') === 'true')
      .map((o) => o.textContent!.trim())
    expect(disabledOptions).toEqual(['Anthropic', 'Gemini'])
    click($('#sh-platform'))
    expect($('[data-test=connection-test]')).toBeTruthy()
    setInput(input('#sh-concurrency'), '20')
    // No group: a new address needs no confirmation.
    setInput(input('#sh-base-url'), 'http://10.20.0.9:8000/v1')
    await flushPromises()
    const loaded = mockProviderRow(id)!.version
    click($('[data-test=sh-save]'))
    await waitFor(() => !$('#sh-name'))
    const body = cap.where('PUT', `/gatex/admin/providers/${id}`)[0].body!
    expect(body).not.toHaveProperty('api_key')
    expect(body).toMatchObject({
      version: loaded,
      concurrency: 20,
      openai_protocol: 'chat_completions',
      models: [{ code: 'qwen3-32b', upstream: 'Qwen/Qwen3-32B', model_type: 'chat', context_window: 32768 }]
    })
    // The account keeps the proxy it has: none is sent.
    expect(body).not.toHaveProperty('proxy_id')
    expect(loaded).not.toBe('')
    expect(mockProviderRow(id)!.version).not.toBe(loaded)
    expect(mockAccountRecord(id)!.credentials.api_key).toBe('sk-mock-vllm-secret-0000')
    expect(mockAccountRecord(id)!.concurrency).toBe(20)
  })

  it('a published model is locked: its upstream id and code cannot change', async () => {
    await mount('/platform/providers', async () => {
      mockProviderRow(0) // the provider seed (and its deployment account) is made on first use
      setMockPublishedCodes(accountNamed('Qwen3-32B 内部').id, { 'qwen3-32b': 'Qwen/Qwen3-32B' })
    })
    click(rowOf('Qwen3-32B 内部').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#sh-name') && val('sh-name') === 'Qwen3-32B 内部')
    expect(input('#sh-upstream')!.disabled).toBe(true)
    expect(input('#sh-code')!.disabled).toBe(true)
    expect($('[data-test=sh-locked]')!.getAttribute('title')).toBe('已发布到模型目录：不能移除或更换上游模型')
    expect(input('#sh-context')!.disabled).toBe(false)
  })

  it('closing a changed form asks before discarding', async () => {
    await mount()
    click(await createMenu('私有化部署'))
    await waitFor(() => !!$('#sh-name'))
    setInput(input('#sh-name'), 'x')
    await flushPromises()
    const dialogButton = (label: string) => {
      const d = $$('.modal-content').find((x) => x.textContent!.includes('放弃未保存的修改？'))
      return d ? btn(label, d) : undefined
    }
    click($('[data-test=sh-cancel]'))
    await waitFor(() => !!dialogButton('继续编辑'))
    click(dialogButton('继续编辑'))
    await waitFor(() => !dialogButton('继续编辑'))
    expect(val('sh-name')).toBe('x')
    click($('[data-test=sh-cancel]'))
    await waitFor(() => !!dialogButton('放弃修改'))
    click(dialogButton('放弃修改'))
    await waitFor(() => !$('#sh-name'))
    expect(cap.where('POST', '/gatex/admin/providers')).toHaveLength(0)
  })
})

describe('接供应商', () => {
  const next = () => click($('[data-test=vd-next]'))

  async function start(preset: string) {
    click(await createMenu('接入供应商'))
    await waitFor(() => !!$('#vd-preset'))
    await pickOption('vd-preset', preset)
    await flushPromises()
  }

  it('two steps: connection and scheduling, then models; one account, one entry per picked model, no group, tested at once', async () => {
    await mount()
    await start('DeepSeek')
    expect($('[data-test=vd-steps]')!.textContent).toContain('连接与调度')
    expect($$('[data-test=vd-steps] li')).toHaveLength(2)
    expect($('#vd-proxy')).toBeNull()
    expect(val('vd-name')).toBe('DeepSeek')
    expect(val('vd-base-url')).toBe('https://api.deepseek.com')
    // Priority, weight and concurrency are on the first screen, with their defaults.
    expect(shown('[data-test=vd-step-1]')).toBe(true)
    expect(val('vd-priority')).toBe('1')
    expect(val('vd-load-factor')).toBe('')
    expect(val('vd-concurrency')).toBe('10')
    next()
    await waitFor(() => $('#vendor-form')!.textContent!.includes('请输入 API Key'))
    expect(shown('[data-test=vd-step-2]')).toBe(false)
    setInput(input('#vd-api-key'), 'sk-created-key-001')
    await flushPromises()
    next()
    await waitFor(() => shown('[data-test=vd-step-2]'))
    expect(shown('[data-test=vd-step-1]')).toBe(false)
    expect(inputs('[data-test=vd-upstream]').map((i) => i.value)).toEqual(['deepseek-chat', 'deepseek-reasoner'])
    // Drop one preset model, add one by hand.
    click($$('[data-test=vd-pick]')[1])
    click($('[data-test=vd-add-model]'))
    await flushPromises()
    setInput(inputs('[data-test=vd-upstream]')[2], 'deepseek-v3.2-exp')
    await flushPromises()
    expect(inputs('[data-test=vd-code]')[2].value).toBe('deepseek-v3.2-exp')
    expect($('[data-test=vd-next]')!.textContent!.trim()).toBe('保存并测试')
    next()
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).toEqual({
      kind: 'vendor',
      name: 'DeepSeek',
      platform: 'deepseek',
      account_mode: 'payg',
      vendor: 'deepseek',
      vendor_name: 'DeepSeek',
      base_url: 'https://api.deepseek.com',
      api_key: 'sk-created-key-001',
      models: [
        { code: 'deepseek-chat', upstream: 'deepseek-chat', model_type: 'chat', context_window: 131072 },
        { code: 'deepseek-v3.2-exp', upstream: 'deepseek-v3.2-exp', model_type: 'chat', context_window: 0 }
      ],
      priority: 1,
      concurrency: 10,
      load_factor: 0,
      region: 'external',
      performance_tier: 'normal',
      ttft_p99_threshold_ms: 0,
      max_data_level: 0
    })
    const a = accountNamed('DeepSeek')
    expect(a.platform).toBe('deepseek')
    expect(a.group_ids).toEqual([])
    expect(a.credentials).toMatchObject({ account_mode: 'payg', model_mapping: { 'deepseek-chat': 'deepseek-chat', 'deepseek-v3.2-exp': 'deepseek-v3.2-exp' } })
    expect(mockProviderRow(a.id)).toMatchObject({ kind: 'vendor', vendor: 'deepseek' })
    // Saved: the drawer now edits it, both parts at once, and has tested it already (the first model).
    expect($('[data-test=vd-steps]')).toBeNull()
    expect(shown('[data-test=vd-step-1]') && shown('[data-test=vd-step-2]')).toBe(true)
    expect($('[data-test=vd-drafts]')).toBeNull()
    await waitFor(() => $('[data-test=ct-result]')?.getAttribute('data-state') === 'success')
    expect(mockAccountTestCalls()).toHaveLength(1)
    expect(mockAccountTestCalls()[0]).toMatchObject({ id: a.id, body: { model_id: 'deepseek-chat' } })
  })

  it('priority and weight typed on the first step are sent', async () => {
    await mount()
    await start('DeepSeek')
    setInput(input('#vd-api-key'), 'sk-created-key-005')
    setInput(input('#vd-priority'), '2')
    setInput(input('#vd-load-factor'), '7')
    setInput(input('#vd-concurrency'), '4')
    await flushPromises()
    next()
    await waitFor(() => shown('[data-test=vd-step-2]'))
    next()
    await waitFor(() => !!$('[data-test=connection-test]'))
    const body = cap.where('POST', '/gatex/admin/providers')[0].body!
    expect(body).toMatchObject({ priority: 2, load_factor: 7, concurrency: 4 })
    expect(body).not.toHaveProperty('proxy_id')
  })

  it('a wrong priority or weight keeps the first step open', async () => {
    await mount()
    await start('DeepSeek')
    setInput(input('#vd-api-key'), 'sk-open-form')
    setInput(input('#vd-priority'), '0')
    setInput(input('#vd-load-factor'), '10001')
    await flushPromises()
    next()
    await waitFor(() => $('#vendor-form')!.textContent!.includes('优先级需为 1 到 10000 的整数'))
    expect($('#vendor-form')!.textContent).toContain('权重需为 1 到 10000 的整数，或留空')
    expect(shown('[data-test=vd-step-2]')).toBe(false)
  })

  it('a step with an error does not move on; going back keeps what was typed', async () => {
    await mount()
    await start('OpenAI')
    setInput(input('#vd-api-key'), 'sk-open-form')
    await flushPromises()
    next()
    await waitFor(() => shown('[data-test=vd-step-2]'))
    for (const p of $$('[data-test=vd-pick]')) click(p)
    await flushPromises()
    next()
    await waitFor(() => !!$('[data-test=vd-models-error]'))
    expect($('[data-test=vd-models-error]')!.textContent).toBe('至少选用一个模型')
    click($('[data-test=vd-back]'))
    await waitFor(() => shown('[data-test=vd-step-1]'))
    expect(val('vd-base-url')).toBe('https://api.openai.com/v1')
    expect(cap.where('POST', '/gatex/admin/providers')).toHaveLength(0)
  })

  it('同时生成目录草稿: one draft per code with the new account as its source; a taken code fails alone', async () => {
    await mount()
    await start('OpenAI')
    setInput(input('#vd-api-key'), 'sk-created-key-003')
    await flushPromises()
    next()
    await waitFor(() => shown('[data-test=vd-step-2]'))
    click($('[data-test=vd-drafts-toggle]'))
    await flushPromises()
    next()
    await waitFor(() => !!$('[data-test=vd-drafts]'))
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).toMatchObject({ platform: 'openai', openai_protocol: 'responses', create_drafts: true })
    const line = (code: string) => $(`[data-test=vd-drafts] li[data-code="${code}"]`)!.textContent!
    expect(line('gpt-5')).toContain('未生成：这个模型编码已被使用')
    expect(line('text-embedding-3-large')).toContain('未生成')
    expect(line('gpt-5-mini')).toContain('已生成草稿')
    expect(line('gpt-4.1')).toContain('已生成草稿')
    const a = accountNamed('OpenAI')
    expect(a.group_ids).toEqual([])
    expect(a.extra).toMatchObject({ openai_apikey_responses_websockets_v2_enabled: true })
  })

  it('edit opens the vendor drawer with the stored models; it replaces those and keeps every other mapping key and credential', async () => {
    await mount('/platform/providers', async () => {
      const a = mockAccountRecord(1)!
      patchMockAccount(1, { credentials: { ...a.credentials, model_mapping: { ...(a.credentials.model_mapping as object), 'published-x': 'gpt-5' } } })
    })
    click(rowOf('openai-main').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#vd-name') && val('vd-name') === 'openai-main')
    expect($('[data-test=vd-steps]')).toBeNull()
    expect(inputs('[data-test=vd-code]').map((i) => i.value)).toEqual(['gpt-5', 'gpt-4o'])
    expect(inputs('[data-test=vd-upstream]').map((i) => i.value)).toEqual(['gpt-5', 'gpt-4o-2024-08-06'])
    expect(val('vd-api-key')).toBe('')
    click($('#vd-preset'))
    await waitFor(() => $$('[role=option]').length > 0)
    // The platform of a saved account cannot change: only the presets of its platform.
    expect($$('[role=option]').map((o) => o.textContent!.trim())).not.toContain('DeepSeek')
    click($('#vd-preset'))
    // gpt-5 is published from this account: locked (no remove, fixed code and upstream); gpt-4o is not.
    const row0 = $('[data-test=vd-step-2] tr[data-row="0"]')!
    expect(row0.getAttribute('data-locked')).toBe('true')
    expect(row0.querySelector('[data-test=vd-remove]')).toBeNull()
    expect(row0.querySelector('[data-test=vd-locked]')!.getAttribute('title')).toBe('已发布到模型目录：不能移除或更换上游模型')
    expect(inputs('[data-test=vd-upstream]')[0].disabled).toBe(true)
    expect(inputs('[data-test=vd-code]')[0].disabled).toBe(true)
    expect(inputs('[data-test=vd-context]')[0].disabled).toBe(false)
    expect(inputs('[data-test=vd-code]')[1].disabled).toBe(false)
    expect($$('[data-test=vd-remove]')).toHaveLength(1)
    expect($('#vd-protocol')!.textContent).toContain('OpenAI Responses')
    expect($('#vd-proxy')).toBeNull()
    // Scheduling is part of the connection section.
    expect(val('vd-priority')).toBe('1')
    expect($('[data-test=vd-step-1]')!.contains($('#vd-concurrency'))).toBe(true)
    click($$('[data-test=vd-remove]')[0])
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => !$('#vd-name'))
    const body = cap.where('PUT', '/gatex/admin/providers/1')[0].body!
    expect(body).not.toHaveProperty('api_key')
    // Untouched preset: the stored vendor and no account mode (openai has none); the loaded version; no proxy.
    expect(body).toMatchObject({ vendor: 'openai', vendor_name: 'OpenAI', openai_protocol: 'responses' })
    expect(body).not.toHaveProperty('proxy_id')
    expect(body).not.toHaveProperty('account_mode')
    expect(typeof body.version === 'string' && body.version !== '').toBe(true)
    expect(body.models).toEqual([{ code: 'gpt-5', upstream: 'gpt-5', model_type: 'chat', context_window: 400000 }])
    const creds = mockAccountRecord(1)!.credentials
    expect(creds.model_mapping).toEqual({ 'gpt-5': 'gpt-5', 'published-x': 'gpt-5' })
    expect(creds).toMatchObject({ api_key: 'sk-mock-openai-secret-0000000000', pool_mode: true, custom_error_codes: [429, 503] })
  })

  const openEdit = async (name: string) => {
    click(rowOf(name).querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#vd-name') && val('vd-name') === name)
    await flushPromises()
  }
  const liveDialog = () => $$('.modal-content').find((x) => x.textContent!.includes('凭据将立即生效'))

  it('someone saved in between (409 GATEX_PROVIDER_CHANGED): a toast, and the drawer shows what is stored now', async () => {
    await mount()
    await openEdit('openai-main')
    // Another administrator renames it meanwhile.
    patchMockAccount(1, { name: 'openai-renamed' })
    bumpMockProvider(1)
    setInput(input('#vd-name'), 'mine')
    await flushPromises()
    const gets = () => cap.where('GET', '/gatex/admin/providers/1').length
    const before = gets()
    click($('[data-test=vd-next]'))
    await waitFor(() => toasts().some((x) => x.type === 'error'))
    expect(toasts().find((x) => x.type === 'error')!.message).toBe('其他人刚保存过这个供应商，已载入最新内容，请核对后重新保存')
    await waitFor(() => val('vd-name') === 'openai-renamed')
    expect(gets()).toBe(before + 1)
    expect(mockAccountRecord(1)!.name).toBe('openai-renamed')
    // Saving again carries the new version and goes through.
    click($('[data-test=vd-next]'))
    await waitFor(() => !$('#vd-name'))
    expect(cap.where('PUT', '/gatex/admin/providers/1')).toHaveLength(2)
  })

  it('a code published while editing (409 GATEX_PROVIDER_CODE_PUBLISHED) is named in the toast', async () => {
    await mount()
    await openEdit('openai-main')
    setMockPublishedCodes(1, { 'gpt-5': 'gpt-5', 'gpt-4o': 'gpt-4o-2024-08-06' })
    click($$('[data-test=vd-remove]')[0])
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => toasts().some((x) => x.type === 'error'))
    expect(toasts().find((x) => x.type === 'error')!.message).toBe('gpt-4o 已发布到模型目录，不能移除或更换上游模型')
    expect($('#vd-name')).toBeTruthy()
    expect(mockAccountRecord(1)!.credentials.model_mapping).toMatchObject({ 'gpt-4o': 'gpt-4o-2024-08-06' })
  })

  it('a new key on an account in groups asks first; 继续编辑 keeps the form, 保存 saves', async () => {
    await mount()
    await openEdit('openai-main')
    setInput(input('#vd-api-key'), 'sk-typed-new-key')
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => !!liveDialog())
    expect(liveDialog()!.textContent).toContain('该账号在 1 个分组中，保存后新凭据立即用于线上请求。')
    click(btn('继续编辑', liveDialog()!))
    await waitFor(() => !liveDialog())
    expect(cap.where('PUT', '/gatex/admin/providers/1')).toHaveLength(0)
    expect($('#vd-name')).toBeTruthy()
    // Another address asks too.
    setInput(input('#vd-api-key'), '')
    setInput(input('#vd-base-url'), 'https://api.openai.com/v2')
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => !!liveDialog())
    click(btn('保存', liveDialog()!))
    await waitFor(() => !$('#vd-name'))
    expect(cap.where('PUT', '/gatex/admin/providers/1')[0].body).toMatchObject({ base_url: 'https://api.openai.com/v2' })
  })

  it('a protocol change on an account in groups asks first; a scheduling change does not', async () => {
    await mount()
    await openEdit('openai-main')
    setInput(input('#vd-priority'), '3')
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => !$('#vd-name'))
    expect(liveDialog()).toBeUndefined()
    await openEdit('openai-main')
    await pickOption('vd-protocol', 'OpenAI Chat Completions')
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => !!liveDialog())
    click(btn('保存', liveDialog()!))
    await waitFor(() => !$('#vd-name'))
    expect(cap.where('PUT', '/gatex/admin/providers/1')[1].body).toMatchObject({ openai_protocol: 'chat_completions' })
    expect(mockAccountRecord(1)!.extra).toMatchObject({ openai_responses_mode: 'force_chat_completions' })
  })

  it('an OpenAI-platform preset other than OpenAI starts on Chat Completions', async () => {
    await mount()
    await start('阿里云百炼（通义千问）')
    expect($('#vd-protocol')!.textContent).toContain('OpenAI Chat Completions')
    setInput(input('#vd-api-key'), 'sk-created-key-004')
    await flushPromises()
    next()
    await waitFor(() => shown('[data-test=vd-step-2]'))
    next()
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).toMatchObject({ platform: 'openai', vendor: 'qwen', openai_protocol: 'chat_completions' })
  })

  it('a non-OpenAI preset shows no protocol and sends none', async () => {
    await mount()
    await start('DeepSeek')
    expect($('#vd-protocol')).toBeNull()
    expect($('[data-test=vd-fill-user]')).toBeNull()
  })

  it('an OpenAI-platform preset offers 只有 system 时补空 user 消息; it is sent and stored', async () => {
    await mount()
    await start('阿里云百炼（通义千问）')
    expect($('[data-test=vd-fill-user]')!.getAttribute('aria-checked')).toBe('false')
    click($('[data-test=vd-fill-user]'))
    setInput(input('#vd-api-key'), 'sk-created-key-005')
    await flushPromises()
    next()
    await waitFor(() => shown('[data-test=vd-step-2]'))
    next()
    await waitFor(() => !!$('[data-test=connection-test]'))
    expect(cap.where('POST', '/gatex/admin/providers')[0].body).toMatchObject({ platform: 'openai', vendor: 'qwen', fill_missing_user: true })
    expect(accountNamed('阿里云百炼（通义千问）').extra).toMatchObject({ gatex_fill_missing_user: true })
    expect($('[data-test=vd-fill-user]')!.getAttribute('aria-checked')).toBe('true')
  })

  it('vendor drawer shows fill_missing_user tooltip and supports per-model reasoning mapping on DeepSeek', async () => {
    await mount()
    await start('阿里云百炼（通义千问）')
    expect($('[data-test=vd-fill-user-tip]')).not.toBeNull()

    // Close and open DeepSeek preset (native CN platform supports reasoning mapping)
    await mount()
    await start('DeepSeek')
    setInput(input('#vd-api-key'), 'sk-created-key-ds')
    await flushPromises()
    next()
    await waitFor(() => shown('[data-test=vd-step-2]'))
    expect($('[data-test=vd-rm-col]')).not.toBeNull()
    expect($('[data-test=vd-rm-tip]')).not.toBeNull()
    click($('[data-test=vd-rm-btn-0]'))
    await waitFor(() => !!$('[data-test=rm-mode-strip]'))
    click($('[data-test=rm-mode-strip]'))
    await flushPromises()
    click($('[data-test=rm-confirm]'))
    await waitFor(() => !$('[data-test=rm-mode-strip]'))
    expect($('[data-test=vd-rm-btn-0]')!.textContent).toContain('已配 1 项')
    next()
    await waitFor(() => !!$('[data-test=connection-test]'))
    const body = cap.where('POST', '/gatex/admin/providers')[0].body as { reasoning_mappings?: Record<string, unknown> }
    expect(body.reasoning_mappings).toBeTruthy()
    expect(Object.keys(body.reasoning_mappings!)).toHaveLength(1)
  })

  it('saves routing attributes (region, performance_tier, ttft_p99_threshold_ms, max_data_level) and renders badges', async () => {
    await mount()
    await openEdit('openai-main')
    await pickOption('vd-region', '外网')
    await pickOption('vd-tier', '高速')
    setInput(input('#vd-ttft-p99'), '3200')
    setInput(input('#vd-data-level'), '2')
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => !$('#vd-name'))
    expect(cap.where('PUT', '/gatex/admin/providers/1')[0].body).toMatchObject({
      region: 'external',
      performance_tier: 'fast',
      ttft_p99_threshold_ms: 3200,
      max_data_level: 2
    })
    await waitFor(() => rowOf('openai-main').querySelector('[data-test=row-routing]')!.textContent!.includes('外网'))
    expect(rowOf('openai-main').querySelector('[data-test=row-routing]')!.textContent).toContain('高速')
  })

  describe('从上游获取', () => {
    const discoverCalls = () => cap.where('POST', '/gatex/admin/providers/discover-models')
    const items = () => $$('[data-test=dm-list] li[data-model]')
    const itemOf = (m: string) => $(`[data-test=dm-list] li[data-model="${m}"]`)!
    const pick = (m: string) => click(itemOf(m).querySelector('input'))
    async function toModels(key = 'sk-open-form-010') {
      await start('OpenAI')
      setInput(input('#vd-api-key'), key)
      await flushPromises()
      next()
      await waitFor(() => shown('[data-test=vd-step-2]'))
    }

    it('lists the upstream models; those in the table are marked and cannot be picked; the picked ones become rows', async () => {
      await mount()
      await start('OpenAI')
      // Step 1: the key is not typed yet, so there is nothing to read with (and the button is on step 2 anyway).
      expect(($('[data-test=dm-open]') as HTMLButtonElement).disabled).toBe(true)
      setInput(input('#vd-api-key'), 'sk-open-form-010')
      await flushPromises()
      next()
      await waitFor(() => shown('[data-test=vd-step-2]'))
      expect(($('[data-test=dm-open]') as HTMLButtonElement).disabled).toBe(false)
      click($('[data-test=dm-open]'))
      await waitFor(() => items().length === 6)
      expect(discoverCalls()).toHaveLength(1)
      expect(discoverCalls()[0].body).toEqual({ platform: 'openai', base_url: 'https://api.openai.com/v1', api_key: 'sk-open-form-010', openai_protocol: 'responses' })
      for (const m of ['gpt-5', 'gpt-5-mini', 'gpt-4.1', 'text-embedding-3-large']) {
        expect(itemOf(m).hasAttribute('data-added')).toBe(true)
        expect(itemOf(m).querySelector('input')!.disabled).toBe(true)
        expect(itemOf(m).textContent).toContain('已添加')
      }
      expect(itemOf('tokengo-chat-pro').hasAttribute('data-added')).toBe(false)

      setInput(input('[data-test=dm-search]'), 'tokengo')
      await flushPromises()
      expect(items().map((i) => i.getAttribute('data-model'))).toEqual(['tokengo-chat-pro'])
      setInput(input('[data-test=dm-search]'), '')
      await flushPromises()
      pick('gpt-5') // already added: nothing happens
      pick('tokengo-chat-pro')
      pick('gpt-4o-2024-08-06')
      await flushPromises()
      expect($('[data-test=dm-confirm]')!.textContent!.trim()).toBe('添加 2 个')
      click($('[data-test=dm-confirm]'))
      await waitFor(() => !$('[data-test=dm-list]'))
      expect(inputs('[data-test=vd-upstream]').map((i) => i.value)).toEqual(['gpt-5', 'gpt-5-mini', 'gpt-4.1', 'text-embedding-3-large', 'gpt-4o-2024-08-06', 'tokengo-chat-pro'])
      expect(inputs('[data-test=vd-code]').slice(4).map((i) => i.value)).toEqual(['gpt-4o-2024-08-06', 'tokengo-chat-pro'])
      // Nothing is saved by reading the list.
      expect(cap.calls.filter((c) => c.method === 'POST' && /\/gatex\/admin\/providers$/.test(c.url))).toHaveLength(0)
    })

    it('a failure is shown in place with a retry; the rows stay', async () => {
      await mount()
      await toModels('sk-bad-key')
      const before = inputs('[data-test=vd-upstream]').map((i) => i.value)
      click($('[data-test=dm-open]'))
      await waitFor(() => !!$('[data-test=dm-error]'))
      expect($('[data-test=dm-error]')!.textContent).toContain('上游拒绝了这个 API Key')
      expect($('[data-test=dm-list]')).toBeNull()
      click($('[data-test=dm-retry]'))
      await waitFor(() => discoverCalls().length === 2)
      await waitFor(() => !!$('[data-test=dm-error]'))
      click($('[data-test=dm-cancel]'))
      await waitFor(() => !$('[data-test=dm-error]'))
      expect(inputs('[data-test=vd-upstream]').map((i) => i.value)).toEqual(before)
    })

    it('a model switched off in the table is switched on again, not added twice', async () => {
      await mount()
      await toModels()
      click($$('[data-test=vd-pick]')[1]) // gpt-5-mini off
      await flushPromises()
      click($('[data-test=dm-open]'))
      await waitFor(() => items().length === 6)
      expect(itemOf('gpt-5-mini').hasAttribute('data-added')).toBe(false)
      pick('gpt-5-mini')
      await flushPromises()
      click($('[data-test=dm-confirm]'))
      await waitFor(() => !$('[data-test=dm-list]'))
      expect(inputs('[data-test=vd-upstream]').filter((i) => i.value === 'gpt-5-mini')).toHaveLength(1)
      expect(($$('[data-test=vd-pick]')[1] as HTMLInputElement).checked).toBe(true)
    })

    it('an edit reads the saved provider by id', async () => {
      await mount()
      click(rowOf('openai-main').querySelector('[data-test=row-inline]'))
      await waitFor(() => !!$('#vd-name') && val('vd-name') === 'openai-main')
      click($('[data-test=dm-open]'))
      await waitFor(() => items().length > 0)
      expect(discoverCalls()[0].body).toEqual({ account_id: 1 })
      expect(itemOf('gpt-5').hasAttribute('data-added')).toBe(true)
      pick('tokengo-chat-pro')
      await flushPromises()
      click($('[data-test=dm-confirm]'))
      await waitFor(() => inputs('[data-test=vd-upstream]').length === 3)
      expect(inputs('[data-test=vd-upstream]').map((i) => i.value)).toContain('tokengo-chat-pro')
      click($('[data-test=vd-next]'))
      await waitFor(() => !$('#vd-name'))
      expect((cap.where('PUT', '/gatex/admin/providers/1')[0].body!.models as { upstream: string }[]).map((m) => m.upstream)).toContain('tokengo-chat-pro')
    })
  })
})

describe('私有化部署: no 从上游获取', () => {
  it('the model is known first: there is no way to read the upstream list, new or saved', async () => {
    await mount()
    click(await createMenu('私有化部署'))
    await waitFor(() => !!$('#sh-name'))
    expect($('[data-test=dm-open]')).toBeNull()
    click($('[data-test=sh-cancel]'))
    await waitFor(() => !$('#sh-name'))
    click(rowOf('Qwen3-32B 内部').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#sh-name') && val('sh-name') === 'Qwen3-32B 内部')
    expect($('[data-test=dm-open]')).toBeNull()
  })
})

describe('供应商: account mode, preset and proxy-free scheduling on an edit', () => {
  const openEdit = async (name: string) => {
    click(rowOf(name).querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#vd-name') && val('vd-name') === name)
    await flushPromises()
  }

  it('a coding account stays coding when saved with its preset untouched, even under a pay-as-you-go preset', async () => {
    await mount('/platform/providers', async () => {
      await createProvider({
        kind: 'vendor',
        name: 'moonshot-coding',
        platform: 'kimi',
        account_mode: 'coding',
        vendor: 'moonshot',
        vendor_name: 'Moonshot Kimi',
        base_url: 'https://api.kimi.com/coding/v1',
        api_key: 'k',
        models: [{ code: 'kimi-for-coding', upstream: 'kimi-for-coding', model_type: 'chat', context_window: 0 }]
      })
    })
    await openEdit('moonshot-coding')
    expect($('#vd-preset')!.textContent).toContain('Moonshot Kimi')
    click($('[data-test=vd-next]'))
    await waitFor(() => !$('#vd-name'))
    const id = accountNamed('moonshot-coding').id
    expect(cap.where('PUT', `/gatex/admin/providers/${id}`)[0].body).toMatchObject({ vendor: 'moonshot', account_mode: 'coding', base_url: 'https://api.kimi.com/coding/v1' })
    expect(mockAccountRecord(id)!.credentials.account_mode).toBe('coding')
  })

  it('another preset on an edit fills its Base URL and account mode', async () => {
    await mount()
    await openEdit('Kimi Coding 套餐')
    await pickOption('vd-preset', 'Moonshot Kimi')
    await flushPromises()
    expect(val('vd-base-url')).toBe('https://api.moonshot.cn/v1')
    // No group: no confirmation.
    click($('[data-test=vd-next]'))
    await waitFor(() => !$('#vd-name'))
    const id = accountNamed('Kimi Coding 套餐').id
    expect(cap.where('PUT', `/gatex/admin/providers/${id}`)[0].body).toMatchObject({ vendor: 'moonshot', vendor_name: 'Moonshot Kimi', account_mode: 'payg', base_url: 'https://api.moonshot.cn/v1' })
    expect(mockAccountRecord(id)!.credentials).toMatchObject({ account_mode: 'payg', base_url: 'https://api.moonshot.cn/v1' })
  })

  it('an edit shows no proxy and sends none: the account keeps the one it has', async () => {
    await mount()
    const before = mockAccountRecord(2)!.proxy_id
    expect(before).toBeTruthy()
    await openEdit('anthropic-pool')
    expect($('#vd-proxy')).toBeNull()
    setInput(input('#vd-priority'), '4')
    setInput(input('#vd-load-factor'), '6')
    await flushPromises()
    click($('[data-test=vd-next]'))
    await waitFor(() => !$('#vd-name'))
    const body = cap.where('PUT', '/gatex/admin/providers/2')[0].body!
    expect(body).toMatchObject({ priority: 4, load_factor: 6 })
    expect(body).not.toHaveProperty('proxy_id')
    expect(mockAccountRecord(2)).toMatchObject({ proxy_id: before, priority: 4, load_factor: 6 })
  })
})

describe('私有化部署: 从 AIStack 的 GPUStack 部署接入', () => {
  async function open() {
    click(await createMenu('私有化部署'))
    await waitFor(() => !!$('#sh-name'))
    await flushPromises()
  }

  it('without an AIStack the form is as before, and nothing is said about it', async () => {
    await mount()
    await open()
    expect($('[data-test=aistack-source]')).toBeNull()
    expect($('#sh-base-url')).not.toBeNull()
    expect(toasts().some((x) => x.type === 'error')).toBe(false)
  })

  it('a ready deployment fills the model and name; the server reads the address and key', async () => {
    await mount('/platform/providers', async () => {
      setMockAIStack(true)
    })
    await open()
    await waitFor(() => !!$('[data-test=aistack-source]'))
    expect(cap.where('GET', '/gatex/admin/aistack/gpustack/deployments')[0].params).toMatchObject({ connection_id: 'c-main' })
    // Only enabled connections are offered.
    click(document.getElementById('as-connection'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['主集群'])
    click(document.getElementById('as-connection'))

    await pickOption('as-deployment', 'glm-4.6 (glm-4.6-fp8)')
    await flushPromises()
    expect($('#sh-base-url')).toBeNull()
    expect($('#sh-api-key')).toBeNull()
    expect(val('sh-name')).toBe('glm-4.6')
    expect(val('sh-upstream')).toBe('glm-4.6-fp8')
    expect(val('sh-code')).toBe('glm-4.6-fp8')

    click($('[data-test=sh-save]'))
    await waitFor(() => !!$('[data-test=connection-test]'))
    const body = cap.where('POST', '/gatex/admin/providers')[0].body as Record<string, unknown>
    expect(body).toMatchObject({
      kind: 'self_hosted',
      name: 'glm-4.6',
      platform: 'openai',
      openai_protocol: 'chat_completions',
      base_url: '',
      api_key: '',
      models: [{ code: 'glm-4.6-fp8', upstream: 'glm-4.6-fp8' }],
      aistack: { connection_id: 'c-main', model_id: 43 }
    })
    expect(accountNamed('glm-4.6').credentials).toMatchObject({ base_url: MOCK_AISTACK_GATEWAY, model_mapping: { 'glm-4.6-fp8': 'glm-4.6-fp8' } })
    // Saved: the drawer edits the stored account, whose address is now shown.
    expect($('[data-test=aistack-source]')).toBeNull()
    expect(val('sh-base-url')).toBe(MOCK_AISTACK_GATEWAY)
  })

  it('手动填写 brings the address and key back', async () => {
    await mount('/platform/providers', async () => {
      setMockAIStack(true)
    })
    await open()
    await waitFor(() => !!$('[data-test=aistack-source]'))
    await pickOption('as-deployment', 'qwen3-32b')
    await flushPromises()
    expect($('#sh-base-url')).toBeNull()
    await pickOption('as-deployment', '手动填写')
    await flushPromises()
    expect($('#sh-base-url')).not.toBeNull()
    expect($('#sh-api-key')).not.toBeNull()
  })
})
