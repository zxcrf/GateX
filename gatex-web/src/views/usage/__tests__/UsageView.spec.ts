import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { createKey, listKeys, updateKey } from '@/api/keys'
import { setMockUserErrorView } from '@/api/mock/usageRecordsData'
import { http } from '@/api/http'
import { getMyUsageExtras, usageExtrasRequest, type UsageRecord } from '@/api/usageRecords'
import UsageView from '../UsageView.vue'
import { effectiveRange } from '../usageFilters'
import { withUsageExtras } from '../usageSource'
import { pagerNext } from './usageHelpers'
import { $, $$, answered, btn, captureRequests, click, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 20000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=usage-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const listCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === '/usage')
const statsCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === '/usage/stats')
const errorCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === '/usage/errors')
const labelFor = (text: string) => $$('label').find((l) => l.textContent!.trim() === text)!.getAttribute('for')!
const search = () => click($('[data-test=qf-search]'))

async function mount(url = '/usage', email = 'bob@gatex.dev', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(UsageView, '/usage', email, 0, url, setup)
  await waitFor(() => rows().length > 0 || $$('[data-test=errors-table] tbody tr td').length > 0 || !!$('[data-test=list-empty], [data-test=list-no-results], [data-test=errors-disabled]'))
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
  vi.restoreAllMocks()
})

describe('UsageView: 调用明细', () => {
  it('loads the list and the totals with the default range (last seven days), newest first, in the browser timezone', async () => {
    await mount()
    const range = effectiveRange({ from: '', to: '' })
    expect(listCalls()).toHaveLength(1)
    expect(listCalls()[0].params).toMatchObject({ page: 1, page_size: 20, start_date: range.from, end_date: range.to, sort_by: 'created_at', sort_order: 'desc' })
    expect(typeof listCalls()[0].params.timezone).toBe('string')
    for (const k of ['api_key_id', 'model', 'request_type', 'billing_type']) expect(listCalls()[0].params).not.toHaveProperty(k)
    expect(statsCalls()).toHaveLength(1)
    expect(statsCalls()[0].params).toMatchObject({ start_date: range.from, end_date: range.to })
    expect(statsCalls()[0].params).not.toHaveProperty('page')
    expect(rows()).toHaveLength(20)
    // AIStack's columns less the person, the team and the serving account (the rows are the viewer's own)
    expect($$('thead th').map((th) => th.textContent!.trim())).toEqual(['时间', '请求 ID', '响应 ID', 'API Key', '模型', '套餐', '计费类型', '客户 IP', '状态码', '流式请求', '耗时', 'Tokens', '费用', '操作'])
    // the export is a page action at the far right of the filter row
    expect($('[data-test=query-filter-extra] [data-test=export]')).not.toBeNull()
    // upstream's list cannot filter by either id: no such field here
    expect($('[data-test=request-filter], [data-test=response-filter]')).toBeNull()
  })

  describe('响应 ID and 状态码: upstream\'s list has neither, GateX looks them up for each page', () => {
    const EXTRAS = '/gatex/team/me/usage-extras'
    const extrasCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === EXTRAS)
    const col = (key: string) => rows().map((r) => r.querySelector(`[data-col=${key}]`)!.textContent!.replace(/\s+/g, ' ').trim())

    const idsOf = (i: number) => extrasCalls()[i].params.request_ids as string[]
    const filled = () => col('response').some((x) => /^(chatcmpl-|msg_|resp_)/.test(x))

    it('one lookup per page, by the request ids of that page; a call recorded while the log was off says —', async () => {
      await mount()
      await waitFor(filled)
      expect(extrasCalls()).toHaveLength(1)
      // each id its own request_ids= (an array: repeated in the query string, see usageExtrasRequest)
      expect(idsOf(0)).toEqual(col('request'))
      expect(col('response').some((x) => x === '—')).toBe(true)
      expect(col('status').every((x) => x === '200' || x === '—')).toBe(true)
      expect(col('response').map((x, i) => (x === '—') === (col('status')[i] === '—')).every(Boolean)).toBe(true)
      expect($('[data-test=usage-extras-failed]')).toBeNull()
      // the next page: one lookup of its own ids
      click(pagerNext())
      await waitFor(() => extrasCalls().length === 2 && listCalls().length === 2)
      expect(idsOf(1)).toHaveLength(20)
      expect(idsOf(1).some((id) => idsOf(0).includes(id))).toBe(false)
    })

    it('the rows are shown at once; the ids and codes fill in when the lookup answers', async () => {
      await mount('/usage', 'bob@gatex.dev', async () => setMockFault({ method: 'GET', path: EXTRAS, delayMs: 800, times: 1 }))
      expect(rows()).toHaveLength(20)
      expect(extrasCalls()).toHaveLength(1)
      expect(col('response').every((x) => x === '—')).toBe(true)
      expect($('[data-test=usage-extras-failed]')).toBeNull()
      await waitFor(filled)
      expect(col('status').some((x) => x === '200')).toBe(true)
    })

    it('a lookup that fails is said above the table; the list itself is shown, and the next page that answers clears it', async () => {
      await mount('/usage', 'bob@gatex.dev', async () => setMockFault({ method: 'GET', path: EXTRAS, status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
      await waitFor(() => !!$('[data-test=usage-extras-failed]'))
      expect($('[data-test=usage-extras-failed]')!.textContent).toBe('暂时无法读取响应 ID 和状态码，下列显示为 — 的不代表没有。')
      expect(extrasCalls()).toHaveLength(1)
      expect(rows()).toHaveLength(20)
      expect($('[data-test=list-error]')).toBeNull()
      expect(col('response').every((x) => x === '—')).toBe(true)
      expect(col('status').every((x) => x === '—')).toBe(true)
      click(pagerNext())
      await waitFor(() => extrasCalls().length === 2 && filled())
      expect($('[data-test=usage-extras-failed]')).toBeNull()
    })

    it('a page of 1000 (the export) is looked up 100 ids a request, one after the other; a failed request is the error', async () => {
      const page = Array.from({ length: 250 }, (_, i) => ({ id: i + 1, request_id: `req_4_${String(i + 1).padStart(4, '0')}` }) as UsageRecord)
      await mount()
      await waitFor(filled)
      const before = extrasCalls().length
      const ok = await withUsageExtras(page, new AbortController().signal)
      expect(extrasCalls().slice(before).map((c) => (c.params.request_ids as string[]).length)).toEqual([100, 100, 50])
      expect(ok.slice(0, 57).some((r) => r.response_id)).toBe(true)
      // 客户端中断 comes with them (the mock records it for the rows it has a status for)
      expect(ok.slice(0, 57).every((r) => (r.status_code == null) === (r.client_aborted == null))).toBe(true)
      expect(ok.slice(0, 57).some((r) => typeof r.client_aborted === 'boolean')).toBe(true)
      const again = extrasCalls().length
      setMockFault({ method: 'GET', path: EXTRAS, times: 1 }) // the first batch passes
      setMockFault({ method: 'GET', path: EXTRAS, status: 500, body: { code: 500, message: 'boom' }, times: 1 })
      await expect(withUsageExtras(page, new AbortController().signal)).rejects.toMatchObject({ status: 500 })
      expect(extrasCalls().length - again).toBe(2) // the second failed: no third
    })

    it('a 429 in the middle keeps what was answered: the same map asks only for the ids left', async () => {
      const page = Array.from({ length: 250 }, (_, i) => ({ id: i + 1, request_id: `req_4_${String(i + 1).padStart(4, '0')}` }) as UsageRecord)
      await mount()
      await waitFor(filled)
      const answered = new Map<string, unknown>()
      const before = extrasCalls().length
      setMockFault({ method: 'GET', path: EXTRAS, times: 1 }) // ids 1-100 are answered
      setMockFault({ method: 'GET', path: EXTRAS, status: 429, body: { code: 429, message: 'too many requests' }, times: 1 })
      await expect(withUsageExtras(page, new AbortController().signal, answered)).rejects.toMatchObject({ status: 429 })
      expect(answered.size).toBe(100)
      const out = await withUsageExtras(page, new AbortController().signal, answered)
      const asked = extrasCalls().slice(before).map((c) => c.params.request_ids as string[])
      // 1-100, then 101-200 refused; again: 101-200 and 201-250, never 1-100 twice
      expect(asked.map((a) => [a[0], a.length])).toEqual([
        ['req_4_0001', 100],
        ['req_4_0101', 100],
        ['req_4_0101', 100],
        ['req_4_0201', 50]
      ])
      expect(out.slice(0, 57).some((r) => r.response_id)).toBe(true)
      expect(answered.size).toBe(250)
    })

    it('the ids go out as repeated request_ids=; the server splits each value on commas too (as GateX does)', async () => {
      const { url, ...config } = usageExtrasRequest(['req_a', 'client:b'])
      const [path, query] = http.getUri({ url, ...config }).split('?')
      expect(path).toMatch(/\/gatex\/team\/me\/usage-extras$/)
      expect([...new URLSearchParams(query).entries()]).toEqual([
        ['request_ids', 'req_a'],
        ['request_ids', 'client:b']
      ])
      // a value with a comma is two ids to the server (request ids are uuids: none has one)
      await mount()
      expect((await getMyUsageExtras(['req_4_0001,req_4_0002'])).map((x) => x.request_id)).toEqual(['req_4_0001', 'req_4_0002'])
    })
  })

  it('four cards above the list: requests, tokens (thousands separators), the cost in yuan and the average duration', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=usage-stats]')!.textContent!.includes('请求数'))
    const text = $('[data-test=usage-stats]')!.textContent!
    for (const s of ['请求数', 'Token 总数', '实际费用', '平均耗时']) expect(text).toContain(s)
    expect($$('[data-test=usage-stats] [data-test=stat-value]')).toHaveLength(4)
    expect(text).toMatch(/\d{1,3}(,\d{3})+/) // tokens
    expect($('[data-test=stat-cost] [data-test=stat-value]')!.textContent!.trim()).toMatch(/^¥[\d,]+\.\d{4}$/)
    expect(text).toMatch(/\d+(\.\d+)? 秒|\d+ 毫秒/)
    expect(statsCalls()).toHaveLength(1)
  })

  it('a failed summary says so above the list with its own retry; the list is unaffected', async () => {
    cap = captureRequests()
    await mountView(UsageView, '/usage', 'bob@gatex.dev', 0, '/usage', async () => {
      setMockFault({ method: 'GET', path: '/usage/stats', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL_ERROR' }, times: 1 })
    })
    await waitFor(() => !!$('[data-test=usage-stats-error]'))
    await waitFor(() => rows().length > 0)
    click(btn('重试', $('[data-test=usage-stats-error]')!))
    await waitFor(() => !!$('[data-test=usage-stats]')!.textContent!.includes('请求数'))
  })

  it('each filter reaches the list and the totals; reset restores the defaults', async () => {
    await mount('/usage?range_from=2026-11-01&range_to=2026-11-30')
    expect(listCalls()[0].params).toMatchObject({ start_date: '2026-11-01', end_date: '2026-11-30' })
    expect(statsCalls()[0].params).toMatchObject({ start_date: '2026-11-01', end_date: '2026-11-30' })

    // model (text, applied by 搜索)
    setInput($<HTMLInputElement>(`#${labelFor('模型')}`), '  gpt-4o ')
    search()
    await waitFor(() => listCalls().length === 2)
    expect(listCalls()[1].params).toMatchObject({ model: 'gpt-4o', page: 1 })

    // request type, billing type (selects apply on change)
    await pickOption(labelFor('请求类型'), '流式')
    await waitFor(() => listCalls().length === 3)
    expect(listCalls()[2].params).toMatchObject({ request_type: 'stream', model: 'gpt-4o' })
    await pickOption(labelFor('计费方式'), '订阅')
    await waitFor(() => listCalls().length === 4)
    expect(listCalls()[3].params).toMatchObject({ request_type: 'stream', billing_type: 1 })
    // the totals follow every filter change
    await waitFor(() => statsCalls().length === 4)
    expect(statsCalls()[3].params).toMatchObject({ request_type: 'stream', billing_type: 1, model: 'gpt-4o' })

    // key
    await pickOption(labelFor('密钥'), (await firstKeyName()) as string)
    await waitFor(() => listCalls().length === 5)
    expect(typeof listCalls()[4].params.api_key_id).toBe('number')

    click($('[data-test=qf-reset]'))
    await waitFor(() => listCalls().length === 6)
    for (const k of ['model', 'request_type', 'billing_type', 'api_key_id']) expect(listCalls()[5].params).not.toHaveProperty(k)
  })

  it('pagination sends page and page_size', async () => {
    await mount()
    click(btn('2'))
    await waitFor(() => listCalls().length === 2)
    expect(listCalls()[1].params).toMatchObject({ page: 2, page_size: 20 })
    await waitFor(() => rows().length === 20)
    expect(statsCalls()).toHaveLength(1) // paging does not change the filtered range
  })

  it('a filter with no match shows the no-result state', async () => {
    await mount('/usage?range_from=2020-01-01&range_to=2020-01-02')
    expect($('[data-test=list-no-results]')).not.toBeNull()
    expect($('[data-test=export]')).not.toBeNull()
    expect(($('[data-test=export]') as HTMLButtonElement).disabled).toBe(true)
    expect(($('[data-test=export]') as HTMLButtonElement).title).toBe('没有可导出的记录')
  })
})

async function firstKeyName(): Promise<string> {
  const { listKeys } = await import('@/api/keys')
  return (await listKeys({ page: 1, page_size: 5 })).items[0].name
}

describe('UsageView: detail drawer', () => {
  it('opens with the record, refreshes it from GET /usage/:id and shows tokens, costs and the request id', async () => {
    await mount()
    click($('[data-test=usage-detail]'))
    await waitFor(() => !!$('[data-test=usage-detail-body]'))
    await waitFor(() => cap.calls.some((c) => c.method === 'GET' && /^\/usage\/\d+$/.test(c.url)))
    // the drawer shows the list's record at once; what is asserted is the drawer after the refresh answered
    await answered()
    const text = $('[data-test=usage-detail-body]')!.textContent!
    expect(text).toContain('请求 ID')
    expect(text).toContain('req_')
    expect(text).toContain('标准费用')
    expect(text).toContain('实际费用')
    expect(text).toMatch(/¥0\.\d{6}/)
    expect($('[data-test=usage-detail-failed]')).toBeNull()
  })

  it('a failed refresh keeps the row and says so', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/usage/:id', status: 500, body: { code: 500, message: 'x', reason: 'INTERNAL_ERROR' }, times: 1 })
    click($('[data-test=usage-detail]'))
    await waitFor(() => !!$('[data-test=usage-detail-failed]'))
    expect($('[data-test=usage-detail-body]')!.textContent).toContain('req_')
  })
})

describe('UsageView: 错误请求', () => {
  it('the tab is in the URL; its list carries the error filters and the detail shows the body', async () => {
    const { router } = await mount()
    click($('[data-test=page-tabs] #tab-errors'))
    await waitFor(() => errorCalls().length === 1)
    expect(router.currentRoute.value.query.tab).toBe('errors')
    expect(errorCalls()[0].params).toMatchObject({ page: 1, page_size: 20 })
    await waitFor(() => $$('[data-test=errors-table] tbody tr td').length > 3)

    // status code + category
    setInput($<HTMLInputElement>(`#${labelFor('状态码')}`), '429')
    search()
    await waitFor(() => errorCalls().length === 2)
    expect(errorCalls()[1].params).toMatchObject({ status_code: 429 })
    await pickOption(labelFor('错误分类'), '触发限流')
    await waitFor(() => errorCalls().length === 3)
    expect(errorCalls()[2].params).toMatchObject({ status_code: 429, category: 'rate_limit' })
    await waitFor(() => $$('[data-test=error-status]').length > 0)
    expect($$('[data-test=error-status]').every((s) => s.textContent === '429')).toBe(true)

    click($('[data-test=error-detail]'))
    await waitFor(() => !!$('[data-test=error-body]'))
    expect($('[data-test=error-body]')!.textContent).toContain('rate_limit')
    expect(cap.calls.some((c) => c.method === 'GET' && /^\/usage\/errors\/\d+$/.test(c.url))).toBe(true)
    // no request-type / billing filters on this tab
    expect($$('label').map((l) => l.textContent!.trim())).not.toContain('计费方式')
  })

  it('switching back to 调用明细 loads the list again', async () => {
    const { router } = await mount('/usage?tab=errors')
    await waitFor(() => errorCalls().length === 1)
    click($('[data-test=page-tabs] #tab-calls'))
    await waitFor(() => listCalls().length === 1)
    expect(router.currentRoute.value.query.tab).toBeUndefined()
  })

  it('a status code that is not one is refused in the field: no request, and the filter is not silently dropped', async () => {
    await mount('/usage?tab=errors')
    await waitFor(() => errorCalls().length === 1)
    const input = () => $<HTMLInputElement>(`#${labelFor('状态码')}`)!
    const message = () => document.getElementById(`${labelFor('状态码')}-desc`)?.textContent ?? null

    setInput(input(), '429')
    search()
    await waitFor(() => errorCalls().length === 2)
    expect(errorCalls()[1].params).toMatchObject({ status_code: 429 })

    for (const bad of ['42', '4x9', '099', '600']) {
      setInput(input(), bad)
      search()
      await flushPromises()
      expect(message()).toBe('状态码为 100 至 599 的三位数字')
      expect(input().value).toBe(bad)
      expect(input().getAttribute('aria-invalid')).toBe('true')
    }
    // nor does a select applied meanwhile send the stale (or an emptied) status
    await pickOption(labelFor('错误分类'), '触发限流')
    await flushPromises()
    expect(errorCalls()).toHaveLength(2)

    setInput(input(), '502')
    await flushPromises()
    expect(message()).toBeNull()
    search()
    await waitFor(() => errorCalls().length === 3)
    expect(errorCalls()[2].params).toMatchObject({ status_code: 502 })

    // emptied = no status filter, which is a valid search
    setInput(input(), '')
    search()
    await waitFor(() => errorCalls().length === 4)
    expect(errorCalls()[3].params).not.toHaveProperty('status_code')
  })

  it('reset clears a refused status code and its message', async () => {
    await mount('/usage?tab=errors')
    await waitFor(() => errorCalls().length === 1)
    const input = () => $<HTMLInputElement>(`#${labelFor('状态码')}`)!
    setInput(input(), '7')
    search()
    await flushPromises()
    expect(document.getElementById(`${labelFor('状态码')}-desc`)).not.toBeNull()
    click($('[data-test=qf-reset]'))
    await waitFor(() => errorCalls().length === 2)
    expect(input().value).toBe('')
    expect(document.getElementById(`${labelFor('状态码')}-desc`)).toBeNull()
    expect(errorCalls()[1].params).not.toHaveProperty('status_code')
  })

  it('key names are shown as typed, not html-escaped (list and detail)', async () => {
    cap = captureRequests()
    await mountView(UsageView, '/usage', 'bob@gatex.dev', 0, '/usage?tab=errors', async () => {
      for (const k of (await listKeys({ page: 1, page_size: 100 })).items) await updateKey(k.id, { name: 'R&D <team> "x"' })
    })
    await waitFor(() => $$('[data-test=error-status]').length > 0)
    const text = $('[data-test=errors-table]')!.textContent!
    expect(text).toContain('R&D <team> "x"')
    expect(text).not.toMatch(/&amp;|&lt;|&#34;/)
    click($('[data-test=error-detail]'))
    await waitFor(() => !!$('[data-test=error-body]'))
    expect($('[data-test=error-detail-body]')!.textContent).toContain('R&D <team> "x"')
    expect($('[data-test=error-detail-body]')!.textContent).not.toMatch(/&amp;|&lt;/)
  })
})

describe('UsageView: the error view switch (allow_user_view_error_requests)', () => {
  const publicCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === '/settings/public')

  it('on: both tabs; the public settings are read once, by a member too', async () => {
    await mount()
    await waitFor(() => publicCalls().length === 1)
    expect($$('[data-test=page-tabs] [role=tab]').map((b) => b.textContent!.trim())).toEqual(['调用明细', '错误请求'])
    expect(cap.calls.filter((c) => c.url === '/admin/settings')).toHaveLength(0)
  })

  it('off in the public settings: no 错误请求 tab, and its URL shows the call list instead', async () => {
    cap = captureRequests()
    await mountView(UsageView, '/usage', 'bob@gatex.dev', 0, '/usage?tab=errors', async () => setMockUserErrorView(false))
    await waitFor(() => listCalls().length === 1 && rows().length > 0)
    expect(publicCalls()).toHaveLength(1)
    expect($('[data-test=page-tabs]')).toBeNull()
    expect(document.body.textContent).not.toContain('错误请求')
    expect($('[data-test=errors-table]')).toBeNull()
    expect($('[data-test=usage-table]')).not.toBeNull()
  })

  it('fallback: the settings cannot be read and the endpoint answers its "view is disabled" 403: the tab says so, with no table', async () => {
    cap = captureRequests()
    await mountView(UsageView, '/usage', 'bob@gatex.dev', 0, '/usage?tab=errors', async () => {
      setMockUserErrorView(false)
      setMockFault({ method: 'GET', path: '/settings/public', status: 500, body: { code: 500, message: 'x' }, times: 1 })
    })
    await waitFor(() => !!$('[data-test=errors-disabled]'))
    expect(errorCalls()).toHaveLength(1)
    expect($('[data-test=errors-disabled]')!.textContent).toBe('管理员已关闭错误请求的查看。')
    expect($('[data-test=errors-table]')).toBeNull()
    expect($('[data-test=page-tabs] #tab-errors')).not.toBeNull()
  })

  it('any other 403 is an ordinary error of the list (with retry), not "disabled"', async () => {
    cap = captureRequests()
    await mountView(UsageView, '/usage', 'bob@gatex.dev', 0, '/usage?tab=errors', async () => {
      setMockFault({ method: 'GET', path: '/usage/errors', status: 403, body: { code: 403, message: 'Not authorized to access this record' }, times: 1 })
    })
    await waitFor(() => !!$('[data-test=list-error]') || !!$('[data-test=errors-disabled]'))
    expect($('[data-test=errors-disabled]')).toBeNull()
    expect($('[data-test=errors-table]')!.textContent).toContain('Not authorized to access this record')
    click(btn('重试', $('[data-test=errors-table]')!))
    await waitFor(() => errorCalls().length === 2 && $$('[data-test=error-status]').length > 0)
  })
})

describe('UsageView: date range from the URL', () => {
  const day = (s: string) => new Date(`${s}T00:00:00`)

  it('only range_to: the seven days ending there, never a start after the end', async () => {
    await mount('/usage?range_to=2026-03-05')
    expect(listCalls()[0].params).toMatchObject({ start_date: '2026-02-27', end_date: '2026-03-05' })
  })

  it('only range_from: from there to today', async () => {
    const today = effectiveRange({ from: '', to: '' }).to
    await mount('/usage?range_from=2026-01-10')
    expect(listCalls()[0].params).toMatchObject({ start_date: '2026-01-10', end_date: today })
  })

  it('effectiveRange is never inverted', () => {
    expect(effectiveRange({ from: '', to: '2020-01-03' })).toEqual({ from: '2019-12-28', to: '2020-01-03' })
    expect(effectiveRange({ from: '', to: '2024-03-02' })).toEqual({ from: '2024-02-25', to: '2024-03-02' }) // leap February
    expect(effectiveRange({ from: '2999-01-01', to: '' })).toEqual({ from: '2999-01-01', to: '2999-01-01' })
    expect(effectiveRange({ from: '2026-01-01', to: '2026-01-02' })).toEqual({ from: '2026-01-01', to: '2026-01-02' })
    for (const r of [{ from: '', to: '' }, { from: '', to: '2001-01-01' }, { from: '2001-01-01', to: '' }, { from: '2999-01-01', to: '' }]) {
      const e = effectiveRange(r)
      expect(day(e.from).getTime()).toBeLessThanOrEqual(day(e.to).getTime())
    }
  })
})

describe('UsageView: the key filter and key names', () => {
  const keyCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === '/keys')

  it('reads every page of the member\'s keys for the filter', async () => {
    cap = captureRequests()
    let total = 0
    let before = 0
    await mountView(UsageView, '/usage', 'bob@gatex.dev', 0, '/usage', async () => {
      const have = (await listKeys({ page: 1, page_size: 1 })).total
      for (let i = have; i < 130; i++) await createKey({ name: `bulk-${i}` })
      total = (await listKeys({ page: 1, page_size: 1 })).total
      before = keyCalls().length // the setup's own calls
    })
    expect(total).toBe(130)
    await waitFor(() => keyCalls().length >= before + 2)
    await flushPromises()
    const mine = keyCalls().slice(before)
    expect(mine.map((c) => [c.params.page, c.params.page_size])).toEqual([[1, 100], [2, 100]])
    click(document.getElementById(labelFor('密钥')))
    await waitFor(() => $$('[role=option]').length > 100)
    expect($$('[role=option]')).toHaveLength(131) // 全部 + 130 keys
  })

  it('key names are shown as typed in the table and the detail; the detail of an own record has no 上游入口', async () => {
    cap = captureRequests()
    await mountView(UsageView, '/usage', 'bob@gatex.dev', 0, '/usage', async () => {
      for (const k of (await listKeys({ page: 1, page_size: 100 })).items) await updateKey(k.id, { name: 'R&D <team>' })
    })
    await waitFor(() => rows().length > 0)
    const table = $('[data-test=usage-table]')!.textContent!
    expect(table).toContain('R&D <team>')
    expect(table).not.toMatch(/&amp;|&lt;|&gt;/)
    click($('[data-test=usage-detail]'))
    await waitFor(() => !!$('[data-test=usage-detail-body]'))
    await waitFor(() => cap.calls.some((c) => c.method === 'GET' && /^\/usage\/\d+$/.test(c.url)))
    await flushPromises()
    const detail = $('[data-test=usage-detail-body]')!.textContent!
    expect(detail).toContain('R&D <team>')
    expect(detail).not.toMatch(/&amp;|&lt;/)
    expect(detail).toContain('请求URL：/v1/chat/completions')
    expect(detail).not.toContain('上游入口')
    expect(detail).not.toContain('/v1/responses')
  })
})
