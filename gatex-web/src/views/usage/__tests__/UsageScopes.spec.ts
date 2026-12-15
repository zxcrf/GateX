import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { memberKeys } from '@/api/team'
import { formatDate } from '@/components/house'
import { effectiveRange } from '../usageFilters'
import { toTeamRecordParams } from '../usageSource'
import { $, $$, btn, click, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { cellsOf, columnOf, currentPage, headers, labelFor, openUsage, pagerNext, pagerPage, pagerPrev, readBlob, tableRows, titlesOf } from './usageHelpers'

vi.setConfig({ testTimeout: 20000 })

let page: Awaited<ReturnType<typeof openUsage>>
let con: ReturnType<typeof spyConsole>

const RECORDS = /\/teams\/\d+\/usage-records$/
const TOTALS = /\/teams\/\d+\/usage$/
const SUMMARY = /\/teams\/\d+\/usage-records\/summary$/
const recordCalls = () => page.get(RECORDS)
const totalCalls = () => page.get(TOTALS)
const summaryCalls = () => page.get(SUMMARY)
const adminCalls = () => page.get(/^\/admin\/usage$/)
const platformCalls = () => page.get(/^\/gatex\/admin\/usage-records$/)
const ownCalls = () => page.get(/^\/usage$/)
const range = () => effectiveRange({ from: '', to: '' })

async function open(email: string, url: string, index = 0, setup?: () => void | Promise<void>) {
  page = await openUsage(email, url, index, setup)
  await waitFor(() => tableRows().length > 0 || !!$('[data-test=list-error], [data-test=list-empty], [data-test=list-no-results]'))
  await flushPromises()
  return page
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  page?.cap.stop()
  con.restore()
  cleanup()
  vi.restoreAllMocks()
})

describe('调用明细: the scope switch per role', () => {
  const scopeLinks = () => $$('[data-test=usage-scope] a').map((a) => [a.textContent!.trim(), a.getAttribute('href'), a.getAttribute('aria-current')])

  it('a member has only their own list and no switch at all', async () => {
    await open('bob@gatex.dev', '/usage')
    expect($('[data-test=usage-scope]')).toBeNull()
    expect(document.body.textContent).not.toContain('全平台')
    expect(ownCalls()).toHaveLength(1)
    expect(recordCalls()).toHaveLength(0)
    expect(adminCalls()).toHaveLength(0)
  })

  it('a team admin: 团队 / 我的', async () => {
    const { router } = await open('alice@gatex.dev', '/usage')
    expect(scopeLinks()).toEqual([
      ['团队', '/usage/team', null],
      ['我的', '/usage', 'page']
    ])
    expect(ownCalls()).toHaveLength(1)
    click($('[data-test=scope-team]'))
    await waitFor(() => recordCalls().length === 1)
    expect(router.currentRoute.value.path).toBe('/usage/team')
    expect(scopeLinks().map((s) => s[2])).toEqual(['page', null])
    expect(adminCalls()).toHaveLength(0)
    // and back: the own list is asked again, with its own filters
    await waitFor(() => tableRows().length > 0)
    click($('[data-test=scope-mine]'))
    await waitFor(() => ownCalls().length === 2)
    expect(router.currentRoute.value.fullPath).toBe('/usage')
    expect($$('[data-test=page-tabs] [role=tab]').map((b) => b.textContent!.trim())).toEqual(['调用明细', '错误请求'])
  })

  it('the platform admin: 全平台 / 团队 / 我的', async () => {
    const { router } = await open('admin@gatex.dev', '/usage')
    expect(scopeLinks().map((s) => s.slice(0, 2))).toEqual([
      ['全平台', '/usage/all'],
      ['团队', '/usage/team'],
      ['我的', '/usage']
    ])
    // Compact equal-width items from sm up; below it each takes its content's width, so a phone holds all three
    const items = $$('[data-test=usage-scope] a').map((i) => i.className.split(/\s+/))
    expect(items).toHaveLength(3)
    for (const c of items) expect(c).toContain('sm:min-w-[88px]')
    const contents = $$('[data-test=usage-scope] [data-test=scope-item]').map((i) => i.className.split(/\s+/))
    for (const c of contents) {
      expect(c).not.toContain('sm:min-w-[120px]')
      expect(c).not.toContain('sm:px-3')
    }
    expect($('[data-test=usage-scope]')!.className.split(/\s+/)).toContain('max-w-full')
    click($('[data-test=scope-all]'))
    await waitFor(() => platformCalls().length === 1)
    expect(router.currentRoute.value.path).toBe('/usage/all')
    expect(recordCalls()).toHaveLength(0)
    expect(adminCalls()).toHaveLength(0)
    // 全平台 has its own 错误请求 (the ops error log)
    expect($$('[data-test=page-tabs] [role=tab]').map((b) => b.textContent!.trim())).toEqual(['调用明细', '错误请求'])
  })

  it('a filter of one scope does not travel to another', async () => {
    const { router } = await open('alice@gatex.dev', '/usage/team?model=gpt-4o&subtree=1')
    expect(recordCalls()[0].params).toMatchObject({ model: 'gpt-4o', subtree: 1 })
    click($('[data-test=scope-mine]'))
    await waitFor(() => ownCalls().length === 1)
    expect(router.currentRoute.value.query).toEqual({})
    expect(ownCalls()[0].params).not.toHaveProperty('model')
  })
})

describe('调用明细 · 团队 (GET /gatex/team/teams/:id/usage-records)', () => {
  it('asks the own team for the last seven days, newest first, with the count; AIStack\'s columns but the upstream side; the four cards total the same records', async () => {
    await open('alice@gatex.dev', '/usage/team')
    expect(recordCalls()).toHaveLength(1)
    expect(recordCalls()[0].url).toBe('/gatex/team/teams/2/usage-records')
    expect(recordCalls()[0].params).toMatchObject({ start: range().from, end: range().to, page_size: 20, sort_order: 'desc', with_total: 1 })
    expect(typeof recordCalls()[0].params.timezone).toBe('string')
    for (const k of ['cursor', 'subtree', 'member_id', 'model', 'request_id', 'response_id', 'stream', 'billing_type']) expect(recordCalls()[0].params).not.toHaveProperty(k)
    // a team administrator never sees the serving account (模型供应商)
    expect(headers()).toEqual(['时间', '请求 ID', '响应 ID', 'API Key', '模型', '套餐', '计费类型', '用户名称', '团队名称', '客户 IP', '状态码', '流式请求', '耗时', 'Tokens', '费用', '操作'])
    expect(tableRows()).toHaveLength(20)
    // the name on one line, the address on hover (AIStack UserIdentityCell)
    expect(new Set(columnOf('user'))).toEqual(new Set(['Alice', 'Dave']))
    expect(new Set(titlesOf('user'))).toEqual(new Set(['alice@gatex.dev', 'dave@gatex.dev']))
    expect(new Set(columnOf('team'))).toEqual(new Set(['研发中心']))
    // the response id and status the GateX list carries; an old row without them says —
    expect(columnOf('response').some((x) => /^(chatcmpl-|msg_|resp_)/.test(x))).toBe(true)
    expect(columnOf('status').every((x) => x === '200' || x === '—')).toBe(true)
    // AIStack's footer: the count and the pages
    expect($('[data-test=usage-pagination] [data-test=pagination-total]')!.textContent).toMatch(/^共 \d+ 条$/)

    // the cards: the records summary of the same team, range and filters (not the dashboard's team totals)
    await waitFor(() => summaryCalls().length === 1 && $('[data-test=usage-stats]')!.textContent!.includes('平均耗时'))
    expect(summaryCalls()[0].url).toBe('/gatex/team/teams/2/usage-records/summary')
    expect(summaryCalls()[0].params).toMatchObject({ start: range().from, end: range().to })
    for (const k of ['cursor', 'sort_order', 'page_size', 'with_total', 'subtree']) expect(summaryCalls()[0].params).not.toHaveProperty(k)
    const strip = $('[data-test=usage-stats]')!.textContent!
    for (const s of ['请求数', 'Token 总数', '实际费用', '平均耗时']) expect(strip).toContain(s)
    // the count of the cards is the count of the list
    const shown = $('[data-test=usage-pagination] [data-test=pagination-total]')!.textContent!.match(/\d[\d,]*/)![0]
    expect($('[data-test=stat-requests] [data-test=stat-value]')!.textContent!.trim()).toBe(shown)
    expect(totalCalls()).toHaveLength(0)
  })

  it('every filter of the list reaches the cards too, the member and model included', async () => {
    await open('alice@gatex.dev', '/usage/team')
    await waitFor(() => summaryCalls().length === 1)
    await pickOption(labelFor('成员'), 'Dave（dave@gatex.dev）')
    await waitFor(() => summaryCalls().length === 2)
    expect(summaryCalls()[1].params).toMatchObject({ member_id: recordCalls()[recordCalls().length - 1].params.member_id })
    cleanup()
    await open('alice@gatex.dev', '/usage/team?team=3&subtree=1&model=gpt-4o&stream=1&aborted=0&billing=0&range_from=2026-11-01&range_to=2026-11-20')
    await waitFor(() => summaryCalls().length === 1)
    expect(summaryCalls()[0].url).toBe('/gatex/team/teams/3/usage-records/summary')
    expect(summaryCalls()[0].params).toMatchObject({ subtree: 1, model: 'gpt-4o', stream: 1, client_aborted: 0, billing_type: 0, start: '2026-11-01', end: '2026-11-20' })
  })

  it('every filter of a deep link reaches the request', async () => {
    await open('alice@gatex.dev', '/usage/team?team=3&subtree=1&member=4&model=gpt-4o&request=req_4_0001&response=CMPL&stream=0&aborted=1&billing=0&range_from=2026-01-01&range_to=2026-03-31')
    expect(recordCalls()[0].url).toBe('/gatex/team/teams/3/usage-records')
    expect(recordCalls()[0].params).toMatchObject({
      start: '2026-01-01',
      end: '2026-03-31',
      subtree: 1,
      member_id: 4,
      model: 'gpt-4o',
      request_id: 'req_4_0001',
      response_id: 'CMPL',
      stream: 0,
      client_aborted: 1,
      billing_type: 0
    })
  })

  it('a key from the 用量排行 (key=): sent as api_key_id, named among the member\'s keys; another member drops it', async () => {
    await open('alice@gatex.dev', '/usage/team?team=3&member=4')
    const k = (await memberKeys(4, { page: 1, page_size: 100 })).items[0]
    cleanup()
    page.cap.stop()
    await open('alice@gatex.dev', `/usage/team?team=3&member=4&key=${k.id}`)
    expect(recordCalls()[0].params).toMatchObject({ member_id: 4, api_key_id: k.id })
    await waitFor(() => $('[data-test=key-filter]')!.textContent!.includes(k.name))
    // a key the member's list does not hold is named by its id
    cleanup()
    page.cap.stop()
    await open('alice@gatex.dev', '/usage/team?team=3&key=987654')
    expect(recordCalls()[0].params).toMatchObject({ api_key_id: 987654 })
    await waitFor(() => $('[data-test=key-filter]')!.textContent!.includes('密钥 #987654'))
    await pickOption(labelFor('成员'), 'Bob（bob@gatex.dev）')
    await waitFor(() => recordCalls().length === 2)
    expect(recordCalls()[1].params).toMatchObject({ member_id: 4 })
    expect(recordCalls()[1].params).not.toHaveProperty('api_key_id')
  })

  it('请求 ID and 响应 ID sit in the first row; the response id is a part of it, the request id is sent as typed', async () => {
    await open('alice@gatex.dev', '/usage/team')
    expect($('[data-test=query-filter-more] [data-test=response-filter]')).toBeNull()
    setInput($<HTMLInputElement>('[data-test=response-filter]'), ' MOCK000110 ')
    setInput($<HTMLInputElement>('[data-test=request-filter]'), '9f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b')
    const idle = () => $('[data-test=usage-table]')!.getAttribute('aria-busy') === 'false'
    click($('[data-test=qf-search]'))
    await waitFor(() => recordCalls().length === 2 && idle())
    // the bare id the list shows and copies is sent as typed (the server also matches it as `client:` + it)
    expect(recordCalls()[1].params).toMatchObject({ response_id: 'MOCK000110', request_id: '9f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b' })
    setInput($<HTMLInputElement>('[data-test=request-filter]'), '')
    click($('[data-test=qf-search]'))
    // (the rows of the answer, not those still on screen while it loads)
    await waitFor(() => recordCalls().length === 3 && idle() && tableRows().length > 0)
    expect(recordCalls()[2].params).not.toHaveProperty('request_id')
    expect(columnOf('response').every((x) => x.toLowerCase().includes('mock000110'))).toBe(true)
  })

  it('含下级, the member select, the request id, the model and the two selects each reach the request', async () => {
    await open('alice@gatex.dev', '/usage/team')
    click($('[data-test=subtree]'))
    await waitFor(() => recordCalls().length === 2)
    expect(recordCalls()[1].params.subtree).toBe(1)

    // the member list is searched on the server for the picked team and scope
    const memberCalls = () => page.get(/\/teams\/2\/members$/)
    await waitFor(() => memberCalls().some((c) => c.params.subtree === 1))
    expect(memberCalls().at(-1)!.params).toMatchObject({ status: 'all', page_size: 20, subtree: 1 })
    await pickOption(labelFor('成员'), 'Bob（bob@gatex.dev）')
    await waitFor(() => recordCalls().length === 3)
    expect(recordCalls()[2].params).toMatchObject({ member_id: 4, subtree: 1 })
    await waitFor(() => tableRows().length > 0 && titlesOf('user').every((x) => x === 'bob@gatex.dev'))
    expect(new Set(columnOf('team'))).toEqual(new Set(['平台组']))

    setInput($<HTMLInputElement>(`#${labelFor('请求 ID')}`), ' req_4_0002 ')
    setInput($<HTMLInputElement>(`#${labelFor('模型')}`), 'claude-sonnet-4')
    click($('[data-test=qf-search]'))
    await waitFor(() => recordCalls().length === 4)
    expect(recordCalls()[3].params).toMatchObject({ request_id: 'req_4_0002', model: 'claude-sonnet-4', member_id: 4 })
    await waitFor(() => tableRows().length === 1)

    setInput($<HTMLInputElement>(`#${labelFor('请求 ID')}`), '')
    setInput($<HTMLInputElement>(`#${labelFor('模型')}`), '')
    await pickOption(labelFor('请求类型'), '非流式')
    await waitFor(() => recordCalls().length === 5)
    expect(recordCalls()[4].params).toMatchObject({ stream: 0 })
    expect(recordCalls()[4].params).not.toHaveProperty('request_id')
    await pickOption(labelFor('计费方式'), '订阅')
    await waitFor(() => recordCalls().length === 6)
    expect(recordCalls()[5].params).toMatchObject({ stream: 0, billing_type: 1, member_id: 4, subtree: 1 })
    expect(recordCalls()[5].params).not.toHaveProperty('client_aborted')
  })

  it('客户端中断 applies at once: the calls recorded as aborted (each marked), or as not; 全部 drops it', async () => {
    const { router } = await open('alice@gatex.dev', '/usage/team?team=3&subtree=1')
    const n = recordCalls().length
    await pickOption(labelFor('客户端中断'), '客户端中断：是')
    await waitFor(() => recordCalls().length === n + 1)
    expect(recordCalls()[n].params).toMatchObject({ client_aborted: 1, subtree: 1 })
    await waitFor(() => router.currentRoute.value.query.aborted === '1')
    await waitFor(() => tableRows().length > 0)
    expect(tableRows().every((r) => r.querySelector('[data-test=client-aborted]'))).toBe(true)
    await pickOption(labelFor('客户端中断'), '客户端中断：否')
    await waitFor(() => recordCalls().length === n + 2)
    expect(recordCalls()[n + 1].params).toMatchObject({ client_aborted: 0 })
    await waitFor(() => tableRows().length > 0 && $$('[data-test=client-aborted]').length === 0)
    await pickOption(labelFor('客户端中断'), '客户端中断：全部')
    await waitFor(() => recordCalls().length === n + 3)
    expect(recordCalls()[n + 2].params).not.toHaveProperty('client_aborted')
  })

  it('the team picker changes the team, drops the member filter and keeps the rest; 重置 keeps the team', async () => {
    const { router } = await open('alice@gatex.dev', '/usage/team?member=11&subtree=1')
    expect(recordCalls()[0].params).toMatchObject({ member_id: 11, subtree: 1 })
    await pickOption(labelFor('团队'), '平台组（platform）')
    await waitFor(() => recordCalls().length === 2)
    expect(recordCalls()[1].url).toBe('/gatex/team/teams/3/usage-records')
    expect(recordCalls()[1].params).not.toHaveProperty('member_id')
    expect(recordCalls()[1].params.subtree).toBe(1)
    click($('[data-test=qf-reset]'))
    await waitFor(() => recordCalls().length === 3)
    expect(recordCalls()[2].url).toBe('/gatex/team/teams/3/usage-records')
    expect(recordCalls()[2].params).not.toHaveProperty('subtree')
    await waitFor(() => Object.keys(router.currentRoute.value.query).join() === 'team')
  })

  it('cursor paging: next sends the cursor of the page before, back the one already used; no page number in the URL', async () => {
    const { router } = await open('alice@gatex.dev', '/usage/team')
    expect(currentPage()).toBe('1')
    // keyset paging reaches the pages visited and the next one, not a jump further
    expect(pagerPage(2)!.disabled).toBe(false)
    expect(pagerPage(3)!.disabled).toBe(true)
    const first = tableRows().map((r) => cellsOf(r).slice(1).join('|'))
    click(pagerNext())
    click(pagerNext()) // a double click moves one page
    const idle = () => $('[data-test=usage-table]')!.getAttribute('aria-busy') === 'false'
    await waitFor(() => recordCalls().length === 2 && currentPage() === '2' && idle())
    await waitFor(() => !pagerNext().disabled)
    expect(recordCalls()).toHaveLength(2)
    const c1 = String(recordCalls()[1].params.cursor)
    expect(atob(c1)).toMatch(/^d\d+\.\d+$/)
    expect(recordCalls()[1].params).not.toHaveProperty('with_total') // the count of the first page is kept
    expect(tableRows().map((r) => cellsOf(r).slice(1).join('|'))).not.toEqual(first)
    expect($('[data-test=pagination-total]')!.textContent).toMatch(/^共 \d+ 条$/)

    click(pagerNext())
    await waitFor(() => recordCalls().length === 3 && idle())
    const c2 = String(recordCalls()[2].params.cursor)
    expect(c2).not.toBe(c1)

    click(pagerPrev())
    await waitFor(() => recordCalls().length === 4 && idle())
    expect(recordCalls()[3].params.cursor).toBe(c1)
    // a page number already visited goes straight there
    click(pagerPage(1)!)
    await waitFor(() => recordCalls().length === 5 && idle())
    expect(recordCalls()[4].params).not.toHaveProperty('cursor')
    await waitFor(() => tableRows().map((r) => cellsOf(r).slice(1).join('|')).join() === first.join())
    expect(router.currentRoute.value.query).toEqual({})
    expect(totalCalls()).toHaveLength(0) // the list asks for no dashboard totals
    expect(summaryCalls()).toHaveLength(1) // paging does not change the cards
  })

  it('the count is asked once per query: the way back to page 1, a sort and a page size keep it; 搜索 and a filter change count again', async () => {
    const { router } = await open('alice@gatex.dev', '/usage/team')
    const idle = () => $('[data-test=usage-table]')!.getAttribute('aria-busy') === 'false'
    const counted = () => recordCalls().map((c) => c.params.with_total === 1)
    const shownTotal = () => $('[data-test=pagination-total]')?.textContent
    const total = shownTotal()
    expect(total).toMatch(/^共 \d+ 条$/)
    click(pagerNext())
    await waitFor(() => recordCalls().length === 2 && idle())
    click(pagerPage(1)!)
    await waitFor(() => recordCalls().length === 3 && idle())
    // oldest first, and back
    click($$('[data-test=usage-table] thead th')[0])
    await waitFor(() => recordCalls().length === 4 && idle())
    expect(recordCalls()[3].params.sort_order).toBe('asc')
    click($$('[data-test=usage-table] thead th')[0])
    await waitFor(() => recordCalls().length === 5 && idle())
    // a page size (the URL key the page-size select writes)
    await router.push({ query: { ...router.currentRoute.value.query, page_size: '50' } })
    await waitFor(() => recordCalls().length === 6 && idle())
    expect(recordCalls()[5].params.page_size).toBe(50)
    expect(counted()).toEqual([true, false, false, false, false, false])
    expect(shownTotal()).toBe(total)

    click($('[data-test=qf-search]'))
    await waitFor(() => recordCalls().length === 7 && idle())
    setInput($<HTMLInputElement>('[data-test=request-filter]'), 'req_4_0002')
    click($('[data-test=qf-search]'))
    await waitFor(() => recordCalls().length === 8 && idle())
    expect(counted().slice(6)).toEqual([true, true])
  })

  it('a query that takes too long (503 GATEX_USAGE_QUERY_TIMEOUT) says to narrow the range or the filters, with retry', async () => {
    await open('alice@gatex.dev', '/usage/team?subtree=1', 0, () =>
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage-records', status: 503, body: { code: 503, message: 'the query took too long; narrow the time range or the filters', reason: 'GATEX_USAGE_QUERY_TIMEOUT' }, times: 1 })
    )
    await waitFor(() => !!$('[data-test=list-error]'))
    expect($('[data-test=list-error]')!.textContent).toContain('查询超时，请缩小时间范围或增加筛选条件')
    expect($('[data-test=cursor-pager], [data-test=usage-pagination]')).toBeNull()
    click(btn('重试', $('[data-test=usage-table]')!))
    await waitFor(() => recordCalls().length === 2 && tableRows().length === 20)
    expect(recordCalls()[1].params.subtree).toBe(1)
  })

  it('the same timeout on a later page keeps the way back', async () => {
    await open('alice@gatex.dev', '/usage/team')
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage-records', status: 503, body: { code: 503, message: 'x', reason: 'GATEX_USAGE_QUERY_TIMEOUT' }, times: 1 })
    click(pagerNext())
    await waitFor(() => !!$('[data-test=list-error]'))
    // a failed page has no count: the footer is 上一页 / 下一页, and only the way back is open
    expect(($('[data-test=pager-next]') as HTMLButtonElement).disabled).toBe(true)
    click($('[data-test=pager-prev]'))
    await waitFor(() => recordCalls().length === 3 && tableRows().length === 20)
    expect(recordCalls()[2].params).not.toHaveProperty('cursor')
  })

  it('a cursor the server no longer accepts (400 GATEX_INVALID_CURSOR): the list starts over from the first page, not a retry with the dead cursor', async () => {
    await open('alice@gatex.dev', '/usage/team')
    const first = tableRows().map((r) => cellsOf(r).slice(1).join('|'))
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage-records', status: 400, body: { code: 400, message: 'invalid cursor', reason: 'GATEX_INVALID_CURSOR' }, times: 1 })
    click(pagerNext())
    await waitFor(() => recordCalls().length === 3)
    expect(typeof recordCalls()[1].params.cursor).toBe('string') // the refused request
    expect(recordCalls()[2].params).not.toHaveProperty('cursor') // the restart
    await waitFor(() => currentPage() === '1' && tableRows().length === 20)
    expect($('[data-test=list-error]')).toBeNull()
    expect(tableRows().map((r) => cellsOf(r).slice(1).join('|'))).toEqual(first)
    expect(pagerPrev().disabled).toBe(true)
  })

  it('an inverted range is refused before any request (the same check as the dashboard)', () => {
    const f = { team: null, subtree: false, member: null, key: null, model: '', request: '', response: '', stream: '', aborted: '', billing: '' } as const
    expect(() => toTeamRecordParams({ ...f, range: { from: '2026-11-20', to: '2026-11-01' } })).toThrow(expect.objectContaining({ message: '开始日期不能晚于结束日期' }))
    expect(() => toTeamRecordParams({ ...f, range: { from: '2026-01-01', to: '2026-11-01' } })).toThrow(expect.objectContaining({ message: '时间范围不能超过 93 天' }))
    expect(toTeamRecordParams({ ...f, range: { from: '2026-11-01', to: '2026-11-01' } })).toMatchObject({ start: '2026-11-01', end: '2026-11-01' })
  })

  it('a deep link with more than 93 days is refused before any request, with the reason', async () => {
    await open('alice@gatex.dev', '/usage/team?range_from=2026-01-01&range_to=2026-11-21')
    await waitFor(() => !!$('[data-test=list-error]'))
    expect($('[data-test=list-error]')!.textContent).toContain('时间范围不能超过 93 天')
    expect(recordCalls()).toHaveLength(0)
    expect(totalCalls()).toHaveLength(0)
    expect(summaryCalls()).toHaveLength(0)
  })

  it('a team outside the scope is the 404 text of the list', async () => {
    await open('alice@gatex.dev', '/usage/team?team=4', 1)
    await waitFor(() => !!$('[data-test=list-error]'))
    expect($('[data-test=list-error]')!.textContent).toContain('对象不存在，或不在你的管理范围内')
  })

  it('the detail of a team record is GET /gatex/team/usage-records/:id and names the member and the team, not the upstream side', async () => {
    await open('alice@gatex.dev', '/usage/team')
    click($('[data-test=usage-detail]'))
    await waitFor(() => page.get(/^\/gatex\/team\/usage-records\/\d+$/).length === 1)
    // the member and the team come with the answer: wait for them, not for the request
    await waitFor(() => /团队名称：研发中心（rd）/.test($('[data-test=usage-detail-body]')?.textContent ?? ''))
    const text = $('[data-test=usage-detail-body]')!.textContent!
    expect(text).toMatch(/成员：(Alice（alice@gatex\.dev）|Dave（dave@gatex\.dev）)/)
    expect(text).toContain('团队名称：研发中心（rd）')
    expect(text).not.toContain('上游')
    expect(page.get(/^\/usage\/\d+$/)).toHaveLength(0)
  })

  describe('export', () => {
    let blobs: Blob[]
    let names: string[]
    beforeEach(() => {
      blobs = []
      names = []
      URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
      URL.revokeObjectURL = vi.fn()
      const realClick = HTMLElement.prototype.click
      vi.spyOn(HTMLElement.prototype, 'click').mockImplementation(function (this: HTMLElement) {
        if (this instanceof HTMLAnchorElement && this.download) names.push(this.download)
        else realClick.call(this)
      })
    })

    it('walks the cursor at 100 a page under the applied filters and writes the member and team columns', async () => {
      await open('alice@gatex.dev', '/usage/team?stream=0')
      // the preset 请求类型 opens the 更多 panel, which hides the page actions (QueryFilter, as AIStack): close it first
      if (!$('[data-test=export]')) click($('[data-test=qf-more]'))
      await waitFor(() => !!$('[data-test=export]'))
      const before = recordCalls().length
      click($('[data-test=export]'))
      await waitFor(() => blobs.length === 1)
      const calls = recordCalls().slice(before)
      expect(calls.length).toBeGreaterThan(0)
      expect(calls.every((c) => c.params.page_size === 100 && c.params.stream === 0 && c.params.sort_order === 'desc')).toBe(true)
      expect(calls[0].params).not.toHaveProperty('cursor')
      calls.slice(1).forEach((c) => expect(typeof c.params.cursor).toBe('string'))
      const lines = (await readBlob(blobs[0])).trim().split('\r\n')
      expect(lines[0].startsWith('时间,成员,成员邮箱,团队,请求ID,响应ID,状态码,客户端中断,模型,密钥')).toBe(true)
      expect(lines.length).toBeGreaterThan(20)
      expect(lines.slice(1).every((l) => /,(alice|dave)@gatex\.dev,研发中心（rd）,req_/.test(l) && l.includes(',同步,'))).toBe(true)
      expect(new Set(lines.slice(1).map((l) => l.split(',')[4])).size).toBe(lines.length - 1) // no row twice
      expect(names[0]).toBe(`调用明细-${range().from}至${range().to}.csv`)
    })

    it('a page that fails in the middle (not a 429): what was read is offered as an incomplete file, with the error', async () => {
      const from = formatDate(new Date(Date.now() - 20 * 86400000))
      const to = formatDate(new Date(Date.now() + 86400000))
      await open('alice@gatex.dev', `/usage/team?range_from=${from}&range_to=${to}`)
      const before = recordCalls().length
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage-records', times: 1 }) // the first export page passes
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage-records', status: 503, body: { code: 503, message: 'x', reason: 'GATEX_USAGE_QUERY_TIMEOUT' }, times: 1 })
      click($('[data-test=export]'))
      await waitFor(() => !!$('[data-test=export-partial]'))
      expect(recordCalls().slice(before)).toHaveLength(2) // no silent retry of the failed page
      expect(blobs).toHaveLength(0)
      expect($('[data-test=export-partial] span')!.textContent).toBe('导出中断：查询超时，请缩小时间范围或增加筛选条件。只取得最新的 100 行。')
      expect(useToast().toasts.value.some((x) => x.type === 'success')).toBe(false)
      click($('[data-test=export-partial-download]'))
      await waitFor(() => blobs.length === 1)
      expect(names[0]).toBe(`调用明细-${from}至${to}-不完整.csv`)
      expect((await readBlob(blobs[0])).trim().split('\r\n')).toHaveLength(101)
    })

    it('more than one cursor page: every row once, each request continuing from the page before', async () => {
      // a range that holds every mock record (they reach back seven times 24 hours)
      const from = formatDate(new Date(Date.now() - 20 * 86400000))
      const to = formatDate(new Date(Date.now() + 86400000))
      await open('alice@gatex.dev', `/usage/team?range_from=${from}&range_to=${to}`)
      const before = recordCalls().length
      click($('[data-test=export]'))
      await waitFor(() => blobs.length === 1)
      const calls = recordCalls().slice(before)
      expect(calls).toHaveLength(2) // 2 members x 57 records, 100 a page
      expect(calls.every((c) => c.params.start === from && c.params.end === to)).toBe(true)
      expect(names[0]).toBe(`调用明细-${from}至${to}.csv`)
      expect(calls[1].params.cursor).toBeTruthy()
      const lines = (await readBlob(blobs[0])).trim().split('\r\n')
      expect(lines).toHaveLength(115)
      await waitFor(() => useToast().toasts.value.some((x) => x.message === '已导出 114 行'))
    })
  })
})

