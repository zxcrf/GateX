import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { http } from '@/api/http'
import { mockAdapter, setMockFault, setMockServerClockOffset } from '@/api/mock'
import { MOCK_ADMIN_GROUPS, mockPlans } from '@/api/mock/subscriptionData'
import { listPlatformUsageRecords, type UsageRecord } from '@/api/usageRecords'
import { ensurePlanNames, resetPlanNames } from '@/composables/planNames'
import { planNameOf } from '@/utils/groupLabel'
import { resetServerClock } from '@/utils/serverClock'
import { cacheUsage } from '../cacheUsage'
import { collectUsageRows } from '../usageExport'
import { countVisible } from '../fitFilter'
import { COLUMNS_STORAGE_KEYS, defaultSettings, defaultWidth, fromV2, moved, sanitise, SCOPE_COLUMNS, useColumnSettings, withLatency, type UsageColumnKey } from '../platformColumns'
import { durationSeverity, firstTokenSeverity, formatDuration, outputRate, outputRateCsv, outputRateLabel } from '../usageLatency'
import { badBound, effectiveInstants, parseWallSeconds, platformUsageFields, wallProblem, wallSeconds, type PlatformUsageFilterValues } from '../usageFilters'
import { billingTypeLabel, latencyLabel, memberLabel, packageLabel, traceId } from '../usageLabels'
import { platformUsageSource } from '../usageSource'
import { $, $$, click, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { cellsOf, currentPage, headers, openUsage, pagerNext, pagerPage, pagerPrev, tableRows } from './usageHelpers'

vi.setConfig({ testTimeout: 20000 })

let page: Awaited<ReturnType<typeof openUsage>>
let con: ReturnType<typeof spyConsole>
const calls = () => page.get(/^\/gatex\/admin\/usage-records$/)
const last = () => calls()[calls().length - 1].params as Record<string, unknown>
const errorCalls = () => page.get(/^\/admin\/ops\/request-errors$/)

async function open(url = '/usage/all', setup?: () => void | Promise<void>) {
  page = await openUsage('admin@gatex.dev', url, 0, setup)
  await waitFor(() => tableRows().length > 0 || !!$('[data-test=list-error], [data-test=list-empty], [data-test=list-no-results]'))
  await flushPromises()
  return page
}
const col = (name: string) => headers().indexOf(name)
const field = (test: string) => $(`[data-test=${test}]`)!
const pick = async (test: string, label: string) => {
  click(field(test).querySelector('.select-trigger'))
  await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim() === label))
  click($$('[role=option]').find((o) => o.textContent!.trim() === label))
  await flushPromises()
}
const search = async () => {
  click($('[data-test=qf-search]'))
  await flushPromises()
}
/**
 * Types into the search of a remote select and waits for its options; returns their texts. The field's own dropdown
 * (the trigger's aria-controls): one just closed can linger in the DOM while it fades out.
 */
const dropdownOf = (test: string) => document.getElementById(field(test).querySelector('.select-trigger')!.getAttribute('aria-controls') ?? '')?.parentElement ?? null
const optionsOf = (test: string) => Array.from(dropdownOf(test)?.querySelectorAll('[role=option]') ?? [])
const typeIn = async (test: string, query: string, until: (labels: string[]) => boolean) => {
  if (!dropdownOf(test)) click(field(test).querySelector('.select-trigger'))
  await waitFor(() => !!dropdownOf(test)?.querySelector('.select-search-input'))
  setInput(dropdownOf(test)!.querySelector('.select-search-input') as HTMLInputElement, query)
  await waitFor(() => until(optionsOf(test).map((o) => o.textContent!.trim())))
  return optionsOf(test).map((o) => o.textContent!.trim())
}
const choose = async (test: string, label: string) => {
  click(optionsOf(test).find((o) => o.textContent!.trim() === label))
  await flushPromises()
}
const nameSearches = () => page.get(/^\/gatex\/admin\/native-users\/search$/)
const keySearches = () => page.get(/^\/admin\/usage\/search-api-keys$/)
const COLUMNS_KEY = 'gatex.usage.platform.columns.v4'
/** The default order of the platform list's v2 settings. */
const V2_ORDER = ['time', 'user', 'team', 'model', 'upstream', 'key', 'account', 'group', 'kind', 'billing', 'tokens', 'cost', 'ttft', 'duration', 'ip', 'actions']
/** AIStack's 调用明细 columns, in its order, all shown. */
const DEFAULT_HEADERS = ['时间', '请求 ID', '响应 ID', 'API Key', '模型', '模型供应商', '套餐', '计费类型', '用户名称', '团队名称', '客户 IP', '状态码', '流式请求', '耗时', 'Tokens', '费用', '操作']
/** ...and GateX's own, off by default, in their places. */
const ALL_HEADERS = ['时间', '请求 ID', '响应 ID', 'API Key', '模型', '上游模型', '模型供应商', '套餐', '分组', '计费类型', '计费模式', '用户名称', '团队名称', '客户 IP', '状态码', '流式请求', '请求类型', '耗时', 'Tokens', '费用', '操作']
/** Setup of `open`: every column shown (the login of the test helper starts from an empty storage). */
const showAllColumns = () => window.localStorage.setItem(COLUMNS_KEY, JSON.stringify({ hidden: [] }))
/**
 * Stops the clock at `ms` (and `vi.setSystemTime` moves it) for the window tests. Only `Date` is mocked, NOT
 * `vi.useFakeTimers({ toFake: ['Date'] })`: with fake timers on, every check of `vi.waitFor` advances the clock by its
 * interval, so a slow run moved "now" across a second and the window's end came out a second late. Undone by
 * `vi.useRealTimers()`.
 */
const freezeDate = (ms: number) => vi.setSystemTime(ms)
/** The last millisecond of the current second: any drift of the clock in a test shows as a different second. */
const lastMsOfSecond = () => Math.floor(Date.now() / 1000) * 1000 + 999
const defaults = (): PlatformUsageFilterValues =>
  Object.fromEntries(Object.entries(platformUsageFields).map(([k, c]) => [k, JSON.parse(JSON.stringify(c.default))])) as PlatformUsageFilterValues

beforeEach(() => {
  con = spyConsole()
  try {
    window.localStorage.clear()
  } catch {
    /* no storage */
  }
})
afterEach(() => {
  http.defaults.adapter = mockAdapter
  setMockServerClockOffset(null)
  resetServerClock()
  page?.cap.stop()
  con.restore()
  cleanup()
})

describe('调用明细 · 全平台 (GET /gatex/admin/usage-records)', () => {
  it('opens on the last 24 hours, newest first, with the count on the first page; the cards total the same window', async () => {
    await open()
    expect(calls()).toHaveLength(1)
    const p = last()
    expect(p).toMatchObject({ sort_order: 'desc', page_size: 20, with_total: 1 })
    expect(Date.parse(String(p.end)) - Date.parse(String(p.start))).toBe(24 * 3600 * 1000)
    expect(Math.abs(Date.parse(String(p.end)) - Date.now())).toBeLessThan(5000)
    for (const k of ['team_id', 'user_id', 'account_id', 'group_id', 'client_ip', 'request_type', 'billing_mode', 'upstream_model_mismatch', 'cursor']) expect(p).not.toHaveProperty(k)
    // the cards: the summary of the same filters and the same (frozen) window, without the paging
    await waitFor(() => page.get(/^\/gatex\/admin\/usage-records\/summary$/).length === 1 && $('[data-test=usage-stats]')!.textContent!.includes('平均耗时'))
    const sp = page.get(/^\/gatex\/admin\/usage-records\/summary$/)[0].params
    expect(sp).toMatchObject({ start: p.start, end: p.end })
    for (const k of ['cursor', 'sort_order', 'page_size', 'with_total']) expect(sp).not.toHaveProperty(k)
    const shown = $('[data-test=usage-pagination] [data-test=pagination-total]')!.textContent!.match(/\d[\d,]*/)![0]
    expect($('[data-test=stat-requests] [data-test=stat-value]')!.textContent!.trim()).toBe(shown)
    expect(page.get(/^\/admin\/usage(\/stats)?$/)).toHaveLength(0)
    expect(page.get(/native-users\/resolve/)).toHaveLength(0) // the server names member and team
  })

  it('the table: AIStack\'s columns in its order and formats, the person and team by name', async () => {
    await open()
    expect(headers()).toEqual(DEFAULT_HEADERS)
    // the timing header says what its three figures are on hover; the other headers need no help
    const help = $('[data-test=head-latency]')!.title
    for (const part of ['首字：网关开始处理请求到返回第一个 Token', '总耗时：到响应结束为止', '输出速率：输出 Token ÷（总耗时 − 首字）', 'tok/s']) expect(help).toContain(part)
    expect($('[data-test=head-model]')!.hasAttribute('title')).toBe(false)
    // the table scrolls sideways (AIStack's scroll x); 时间 and 操作 stay in place
    expect(field('usage-table').querySelector('.table-wrapper')).not.toBeNull()
    const rows = tableRows().map(cellsOf)
    expect(rows.length).toBeGreaterThan(0)
    expect(rows.every((c) => /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(c[col('时间')]))).toBe(true)
    expect(rows.every((c) => /^(req_|5e1f0000-)/.test(c[col('请求 ID')]))).toBe(true)
    // the response id and status as the server records them; an old row without them says —
    expect(rows.some((c) => /^(chatcmpl-|msg_|resp_)/.test(c[col('响应 ID')]))).toBe(true)
    expect(rows.some((c) => c[col('响应 ID')] === '—' && c[col('状态码')] === '—')).toBe(true)
    expect(rows.every((c) => ['200', '—'].includes(c[col('状态码')]))).toBe(true)
    expect(rows.every((c) => /^(openai-main|openai-limited|anthropic-pool|claude-max-oauth|gemini-labs|—)$/.test(c[col('模型供应商')]))).toBe(true)
    expect(rows.every((c) => c[col('套餐')] === '按量计费' && c[col('计费类型')] === '余额计费')).toBe(true)
    expect(rows.every((c) => !/^(rd|platform|mkt|root)-/.test(c[col('用户名称')]))).toBe(true)
    expect(rows.some((c) => c[col('团队名称')] === '平台组')).toBe(true)
    // 流式请求 是/否; 耗时 is one cell of three figures: 首字 '-' when there is none, 总耗时 in ms, 输出速率 in tok/s or —
    expect(rows.every((c) => ['是', '否'].includes(c[col('流式请求')]))).toBe(true)
    expect($$('[data-test=latency-cell]').length).toBe(rows.length)
    const first = (r: Element) => r.querySelector('[data-test=latency-first]')!.textContent
    // the figures are upstream's: 850ms, 1.25s, 2m 5s, 1h 3m
    const DUR = String.raw`\d+ms|\d+\.\d{2}s|\d+m \d+s|\d+h \d+m`
    expect(tableRows().every((r) => (cellsOf(r)[col('流式请求')] === '否' ? first(r) === '-' : new RegExp(`^(${DUR}|-)$`).test(first(r)!)))).toBe(true)
    expect(tableRows().every((r) => new RegExp(`^(${DUR})$`).test(r.querySelector('[data-test=latency-duration]')!.textContent!))).toBe(true)
    expect(tableRows().some((r) => /^\d+\.\d{2}s$/.test(r.querySelector('[data-test=latency-duration]')!.textContent!))).toBe(true)
    expect(tableRows().every((r) => /^(\d+\.\d tok\/s|—)$/.test(r.querySelector('[data-test=latency-rate]')!.textContent!))).toBe(true)
    expect(tableRows().some((r) => r.querySelector('[data-test=latency-rate]')!.textContent!.endsWith('tok/s'))).toBe(true)
    expect(tableRows().every((r) => r.querySelector('[data-test=latency-bar]') !== null)).toBe(true)
    // ↑ all the input ↓ the output, then 缓存 x% (· 写入 n) when the call used the cache
    expect(rows.every((c) => /^↑[\d,]+ ?↓[\d,]+( ?缓存 [\d.]+%( · 写入 [\d,]+)?)?$/.test(c[col('Tokens')]))).toBe(true)
    expect(rows.every((c) => /^¥\d+\.\d+$/.test(c[col('费用')]))).toBe(true)
    // 模型 is plain text (AIStack), not a tag
    expect(tableRows().every((r) => r.querySelector('[data-col=model] > span > span')!.children.length === 0)).toBe(true)
    expect(tableRows().every((r) => !/rounded-full|bg-brand/.test(r.querySelector('[data-col=model]')!.innerHTML))).toBe(true)
    cleanup()
    page.cap.stop()
    // the upstream side is one click away in 列设置
    await open('/usage/all', showAllColumns)
    expect(headers()).toEqual(ALL_HEADERS)
    expect(tableRows().map(cellsOf).every((c) => /^(Claude 标准|OpenAI 标准|Gemini 实验)$/.test(c[col('分组')]))).toBe(true)
  })

  it('the ids are shown short with the whole on hover, and copied whole (the gateway\'s client: prefix dropped)', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn(async (s: string) => void copied.push(s)) } })
    await open()
    // a call stored under the client's id (client:<uuid>) shows and copies the bare uuid
    const svc = tableRows().find((r) => r.querySelector('[data-test=request-id] [title]')!.getAttribute('title')!.startsWith('5e1f0000-'))!
    expect(svc.querySelector('[data-col=request]')!.textContent).not.toContain('client:')
    click(svc.querySelector('[data-test=copy-request]'))
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toMatch(/^5e1f0000-0000-4000-8000-\d{12}$/)
    const first = tableRows()[0]
    const request = first.querySelector('[data-test=request-id] [title]')!
    expect(request.getAttribute('title')).toMatch(/^(req_|5e1f0000-)/)
    expect(request.className).toMatch(/\btruncate\b/)
    expect(first.querySelector('[data-test=copy-request]')!.getAttribute('aria-label')).toBe('复制请求 ID')
    const withResponse = tableRows().find((r) => r.querySelector('[data-test=response-id] [title]'))!
    expect(withResponse.querySelector('[data-test=response-id] [title]')!.getAttribute('title')).toMatch(/^(chatcmpl-|msg_|resp_)/)
    expect(withResponse.querySelector('[data-test=copy-response]')!.getAttribute('aria-label')).toBe('复制响应 ID')
    // a row without a response id has nothing to copy
    const without = tableRows().find((r) => r.querySelector('[data-col=response]')!.textContent!.trim() === '—')!
    expect(without.querySelector('[data-test=copy-response]')).toBeNull()
  })

  it('the mismatch marker is the stored flag the filter reads, not a comparison of names', async () => {
    await open('/usage/all?mismatch=1')
    expect(last()).toMatchObject({ upstream_model_mismatch: 'true' })
    const rows = tableRows().map(cellsOf)
    expect(rows.length).toBeGreaterThan(0)
    const title = /^上游返回的模型是 \S+-fallback，与发送的不一致$/
    // 上游模型 is hidden by default: the model cell carries the marker, with the model the upstream answered with
    expect($$('[data-test=model-mismatch]')).toHaveLength(rows.length)
    expect($$('[data-test=model-mismatch]').every((e) => title.test(e.getAttribute('title')!))).toBe(true)
    cleanup()
    page.cap.stop()
    // with 上游模型 shown, that column carries it instead
    await open('/usage/all?mismatch=1', showAllColumns)
    expect($$('[data-test=upstream-mismatch]')).toHaveLength(tableRows().length)
    expect($$('[data-test=upstream-mismatch]').every((e) => title.test(e.getAttribute('title')!))).toBe(true)
    expect($$('[data-test=model-mismatch]')).toHaveLength(0)
    cleanup()
    page.cap.stop()
    // a mapped (dated) upstream model whose answer matched is not a mismatch, so it is not marked
    await open('/usage/all?mismatch=0', showAllColumns)
    const mapped = tableRows()
      .map(cellsOf)
      .filter((c) => c[col('上游模型')] !== '—' && c[col('上游模型')] !== c[col('模型')])
    expect(mapped.length).toBeGreaterThan(0)
    expect($$('[data-test=upstream-mismatch], [data-test=model-mismatch]')).toHaveLength(0)
  })

  it('Token: all the input (the cache in it) and the output; a call that used the cache shows its mix and hit rate; the split on hover', async () => {
    await open()
    const n = (s: string | undefined) => Number((s ?? '0').replace(/,/g, ''))
    const cells = $$('[data-test=tokens-cell]')
    expect(cells.length).toBe(tableRows().length)
    let cached = 0
    let written = 0
    for (const cell of cells) {
      // the ⓘ reads out the split: an image with a name, reachable by Tab, so the name is announced
      const info = cell.querySelector<HTMLElement>('[data-test=tokens-info]')!
      expect(info.getAttribute('role')).toBe('img')
      expect(info.tabIndex).toBe(0)
      const label = info.getAttribute('aria-label')!
      const m = /^未缓存输入 ([\d,]+)，缓存命中 ([\d,]+)，(?:缓存写入 ([\d,]+)，)?总输入 ([\d,]+)，输出 ([\d,]+)，命中率 ([\d.]+%) \(([\d,]+) \/ ([\d,]+)\)(?:，图片输入 [\d,]+)?(?:，图片输出 [\d,]+)?$/.exec(label)
      expect(m, label).not.toBeNull()
      const [uncached, read, write, total] = [n(m![1]), n(m![2]), n(m![3]), n(m![4])]
      expect(total).toBe(uncached + read + write)
      expect([n(m![7]), n(m![8])]).toEqual([read, total])
      // the first line: the total input, not the stored (uncached) one
      expect(cell.querySelector('[data-test=tokens-in]')!.textContent).toBe(`↑${m![4]}`)
      expect(cell.querySelector('[data-test=tokens-out]')!.textContent).toBe(`↓${m![5]}`)
      const line = cell.querySelector('[data-test=tokens-cache]')
      if (read + write === 0) {
        expect(line).toBeNull()
        continue
      }
      cached++
      if (write > 0) written++
      expect(line!.textContent!.trim()).toBe(write > 0 ? `缓存 ${m![6]} · 写入 ${m![3]}` : `缓存 ${m![6]}`)
      const bar = line!.querySelector('[data-test=cache-bar]')!
      expect(bar.getAttribute('aria-hidden')).toBe('true')
      expect([...bar.querySelectorAll('[data-segment]')].map((s) => s.getAttribute('data-segment'))).toEqual(
        [read > 0 && 'read', write > 0 && 'write', uncached > 0 && 'uncached'].filter(Boolean)
      )
    }
    // the mock has calls with and without the cache, and some that wrote to it
    expect(cached).toBeGreaterThan(0)
    expect(cached).toBeLessThan(cells.length)
    expect(written).toBeGreaterThan(0)
    // as a card (below md) both lines sit at the right with the other values; in the table, at the left
    expect(cells[0].classList.contains('items-end') && cells[0].classList.contains('md:items-start')).toBe(true)
    // the split opens on hover (from the keyboard, the ⓘ's label reads it out)
    const visible = () => $$('[data-test=tokens-breakdown]').filter((d) => d.closest('.gx-tooltip'))
    const wrapper = cells[0].querySelector<HTMLElement>('[data-test=tokens-info]')!
    expect(visible()).toHaveLength(0)
    wrapper.dispatchEvent(new MouseEvent('pointermove'))
    await waitFor(() => visible().length === 1)
    expect(visible()).toHaveLength(1)
    const tokens = visible()[0].textContent!.replace(/\s+/g, '')
    const costTrigger = $('[data-test=cost-cell]')!
    costTrigger.dispatchEvent(new MouseEvent('pointermove'))
    await waitFor(() => !!$('[data-test=cost-breakdown]'))
    const cost = $('[data-test=cost-breakdown]')!.textContent!.replace(/\s+/g, '')
    costTrigger.dispatchEvent(new MouseEvent('pointerleave', { relatedTarget: document.body }))
    document.body.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, clientX: 100, clientY: 100 }))
    await flushPromises()
    expect(visible()).toHaveLength(0)
    expect(tokens).toMatch(/^未缓存输入[\d,]+缓存命中[\d,]+(缓存写入[\d,]+)?总输入[\d,]+输出[\d,]+命中率[\d.]+%\([\d,]+\/[\d,]+\)(图片输入[\d,]+)?(图片输出[\d,]+)?$/)
    // the input price is of the part outside the cache; the cache read is 缓存命中, as in the Token split
    expect(cost).toMatch(/^未缓存输入¥[\d.]+(图片输入¥[\d.]+)?输出¥[\d.]+(图片输出¥[\d.]+)?缓存写入¥[\d.]+缓存命中¥[\d.]+标准费用¥[\d.]+倍率×[\d.]+实际费用¥[\d.]+$/)
  })

  it('a filter edits the draft only: 搜索 applies it, and 更多筛选 counts the applied filters it hides', async () => {
    await open('/usage/all', showAllColumns)
    await pick('account-filter', 'anthropic-pool')
    await pick('mode-filter', '按 Token')
    expect(calls()).toHaveLength(1)
    // what is typed is not in force yet: no count, and no field is outlined (AIStack marks nothing)
    expect($('[data-test=qf-badge]')).toBeNull()
    expect($$('.fit-active')).toHaveLength(0)
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ account_id: 2, billing_mode: 'token', with_total: 1 })
    // the rows of the second answer, not whatever was on screen before it
    await waitFor(() => field('usage-table').getAttribute('aria-busy') === 'false' && tableRows().length > 0)
    expect(tableRows().every((r) => cellsOf(r)[col('模型供应商')] === 'anthropic-pool')).toBe(true)
    // jsdom measures nothing: the row holds the first four fields, the rest are under 更多筛选
    expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('2')
    expect(page.router.currentRoute.value.query).toMatchObject({ account: '2', mode: 'token' })
  })

  it('AIStack\'s filter row: the time, 请求 ID, 响应 ID, API Key, then 重置 / 更多筛选 / 搜索, 导出 at the far right', async () => {
    await open()
    // jsdom measures nothing, so the row holds the first four fields: AIStack's first row
    const where = $$('[data-test=platform-filter] [data-field]').map((e) => `${e.getAttribute('data-field')}${e.closest('[data-test=fit-filter-more]') ? '+' : ''}`)
    expect(where).toEqual(['time', 'request', 'response', 'key', ...['user', 'team', 'ip', 'model', 'status', 'stream', 'package', 'account', 'group', 'type', 'billing', 'mode', 'mismatch', 'audit', 'aborted', 'duration', 'ttft', 'tokens', 'cache'].map((k) => `${k}+`)])
    // the time range is one track, as wide as the others (AIStack), not a double one
    const track = (k: string) => $(`[data-test=platform-filter] [data-field=${k}]`)!.className
    expect(track('time')).toBe(track('request'))
    expect(track('time')).not.toMatch(/408px/)
    expect(field('response-filter').getAttribute('placeholder')).toBe('响应 ID（支持部分匹配）')
    expect(field('key-filter').textContent).toContain('全部 API Key')
    expect($('[data-test=fit-filter-extra] [data-test=export]')).not.toBeNull()
    expect(field('user-filter').textContent).toContain('全部用户')
    expect(field('package-filter').textContent).toContain('全部套餐')
    // the calls listed here all succeeded: the status is pinned to 200, as in AIStack
    expect((field('status-filter') as HTMLInputElement).value).toBe('状态码：200')
    expect(field('status-filter').getAttribute('title')).toBe('调用明细只列出成功的调用')
    expect((field('status-filter') as HTMLInputElement).disabled).toBe(true)
  })

  it('用户名称 is found by the person\'s name or e-mail, once per team, marked when removed or gone', async () => {
    await open()
    // by the name: alice is in two teams, so two upstream users
    expect(await typeIn('user-filter', 'ALICE', (l) => l.length === 2 && l.every((x) => x.includes('alice@')))).toEqual(['Alice · alice@gatex.dev（rd）', 'Alice · alice@gatex.dev（platform）'])
    expect(nameSearches().pop()!.params).toEqual({ q: 'ALICE' })
    expect(page.get(/^\/admin\/usage\/search-users$/)).toHaveLength(0)
    // a removed member and a gone one are still offered (their calls are listed), and say so
    expect(await typeIn('user-filter', 'frank', (l) => l.length === 1 && l[0].includes('frank@'))).toEqual(['Frank · frank@gatex.dev（platform）（已移除）'])
    expect(await typeIn('user-filter', 'gone@', (l) => l.length === 1 && l[0].includes('gone@'))).toEqual(['Gone · gone@gatex.dev（platform）（已删除）'])
    // by the e-mail; picking one narrows the keys to that upstream user
    expect(await typeIn('user-filter', 'bob@', (l) => l.length === 1 && l[0].includes('bob@'))).toEqual(['Bob · bob@gatex.dev（platform）'])
    await choose('user-filter', 'Bob · bob@gatex.dev（platform）')
    await waitFor(() => keySearches().some((c) => (c.params as Record<string, unknown>).user_id === 1004))
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ user_id: 1004 })
    expect(page.router.currentRoute.value.query).toMatchObject({ user: '1004' })
    expect(field('user-filter').textContent).toContain('Bob · bob@gatex.dev（platform）')
  })

  it('响应 ID (a part of it), 请求 ID (as typed), 套餐 and 流式请求 reach the server', async () => {
    await open()
    setInput(field('response-filter') as HTMLInputElement, ' Mock0000 ')
    setInput(field('request-filter') as HTMLInputElement, ' 9f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b ')
    await pick('package-filter', 'OpenAI 订阅')
    await pick('stream-filter', '否')
    expect(calls()).toHaveLength(1)
    await search()
    await waitFor(() => calls().length === 2)
    // the bare id the list shows is sent as it is (the server also matches it as `client:` + it); 套餐 is a
    // subscription group; 流式请求 is the list's stream flag
    expect(last()).toMatchObject({ response_id: 'Mock0000', request_id: '9f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b', group_id: 5, stream: 'false' })
    expect(last()).not.toHaveProperty('request_type')
    // the URL keeps what was typed (like 请求 ID); the request carries it trimmed
    expect(page.router.currentRoute.value.query).toMatchObject({ response: ' Mock0000 ', package: '5', stream: '0' })
    // 请求类型 is a filter of its own beside 流式请求; 分组 clears 套餐 (the same dimension)
    await pick('stream-filter', '是')
    await pick('type-filter', '流式')
    await pick('group-filter', 'Claude 标准')
    setInput(field('request-filter') as HTMLInputElement, '')
    await search()
    await waitFor(() => calls().length === 3)
    expect(last()).toMatchObject({ response_id: 'Mock0000', group_id: 1, stream: 'true', request_type: 'stream' })
    expect(last()).not.toHaveProperty('request_id')
    expect(page.router.currentRoute.value.query).toMatchObject({ stream: '1', type: 'stream' })
    expect(page.router.currentRoute.value.query).not.toHaveProperty('package')
    await waitFor(() => field('usage-table').getAttribute('aria-busy') === 'false' && tableRows().length > 0)
    expect(tableRows().every((r) => r.querySelector('[data-col=response]')!.textContent!.toLowerCase().includes('mock0000'))).toBe(true)
    expect(tableRows().every((r) => r.querySelector('[data-col=stream]')!.textContent!.trim() === '是')).toBe(true)
  })

  it('客户端中断: the calls recorded as aborted, or as not; the URL keeps it and a deep link sends it', async () => {
    await open()
    await pick('aborted-filter', '客户端中断')
    expect(calls()).toHaveLength(1)
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ client_aborted: 'true' })
    expect(page.router.currentRoute.value.query).toMatchObject({ aborted: '1' })
    await waitFor(() => field('usage-table').getAttribute('aria-busy') === 'false' && tableRows().length > 0)
    expect(tableRows().every((r) => r.querySelector('[data-test=client-aborted]'))).toBe(true)
    await pick('aborted-filter', '未中断')
    await search()
    await waitFor(() => calls().length === 3)
    expect(last()).toMatchObject({ client_aborted: 'false' })
    await waitFor(() => field('usage-table').getAttribute('aria-busy') === 'false' && tableRows().length > 0)
    expect($$('[data-test=client-aborted]')).toHaveLength(0)
    expect(field('aborted-filter').getAttribute('title')).toContain('WebSocket')
    cleanup()
    await open('/usage/all?aborted=1&stream=1')
    expect(last()).toMatchObject({ client_aborted: 'true', stream: 'true' })
    expect(field('aborted-filter').textContent).toContain('客户端中断')
  })

  it('更多筛选 floats over the table like the house QueryFilter\'s panel; a click outside closes it, a select\'s list does not', async () => {
    await open()
    const down = (el: Element) => el.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    click($('[data-test=qf-more]'))
    await flushPromises()
    const more = field('fit-filter-more')
    expect(more.style.display).not.toBe('none')
    // the house popover: over the table (which does not move), under the row
    expect(more.className).toMatch(/\bgx-popover\b/)
    expect(more.className).toMatch(/\babsolute\b/)
    expect(more.className).toMatch(/\btop-full\b/)
    // inside the panel, and in a select's teleported list, it stays open
    down(field('mode-filter'))
    await flushPromises()
    expect(more.style.display).not.toBe('none')
    const list = document.createElement('div')
    list.setAttribute('role', 'listbox')
    document.body.appendChild(list)
    down(list)
    await flushPromises()
    expect(more.style.display).not.toBe('none')
    list.remove()
    // a click in the table closes it
    down($$('[data-test=usage-table] thead th')[1])
    await flushPromises()
    expect(more.style.display).toBe('none')
    // and the toggle opens and closes it as before
    click($('[data-test=qf-more]'))
    await flushPromises()
    expect(more.style.display).not.toBe('none')
    click($('[data-test=qf-more]'))
    await flushPromises()
    expect(more.style.display).toBe('none')
  })

  it('Esc with the focus in 更多筛选 gives it to the 更多筛选 button; in the row, or on a click outside, the focus stays put', async () => {
    await open()
    const toggle = () => $('[data-test=qf-more]')!
    const more = field('fit-filter-more')
    const esc = (el: Element) => el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    const openMore = async () => {
      click(toggle())
      await flushPromises()
      expect(more.style.display).not.toBe('none')
    }
    await openMore()
    const model = field('model-filter') as HTMLInputElement
    expect(model.closest('[data-test=fit-filter-more]')).not.toBeNull()
    model.focus()
    esc(model)
    await flushPromises()
    expect(more.style.display).toBe('none')
    expect(document.activeElement).toBe(toggle())
    // a field of the row keeps the focus
    await openMore()
    const request = field('request-filter') as HTMLInputElement
    request.focus()
    esc(request)
    await flushPromises()
    expect(more.style.display).toBe('none')
    expect(document.activeElement).toBe(request)
    // a click outside closes it without moving the focus to the button
    await openMore()
    model.focus()
    $$('[data-test=usage-table] thead th')[1].dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(more.style.display).toBe('none')
    expect(document.activeElement).not.toBe(toggle())
  })

  it('a response id is cut to GateX\'s 255 characters (a longer one would fail the list)', async () => {
    await open(`/usage/all?response=${'r'.repeat(300)}`)
    expect(String(last().response_id)).toHaveLength(255)
    expect($('[data-test=list-error]')).toBeNull()
    expect(field('response-filter').getAttribute('maxlength')).toBe('255')
    // the server refuses anything longer, as GateX does
    await expect(listPlatformUsageRecords({ start: new Date(Date.now() - 3600_000).toISOString(), end: new Date().toISOString(), response_id: 'r'.repeat(256) })).rejects.toMatchObject({ status: 400 })
  })

  it('every filter of a deep link reaches the server', async () => {
    await open(
      '/usage/all?time_from=2026-11-20T08:00:00&time_to=2026-11-21T09:30:15&team=2&user=1004&key=7&model=gpt-4o&request=req_x&account=1&group=2&ip=10.24.4.10&type=stream&billing=0&mode=token&mismatch=1&audit=flagged&dur_min=100&dur_max=5000&ttft_min=0&ttft_max=800&tok_min=10&tok_max=4000&hit_min=20&hit_max=90&sort_order=asc&sort_by=created_at'
    )
    expect(last()).toMatchObject({
      start: parseWallSeconds('2026-11-20T08:00:00')!.toISOString(),
      // the chosen end is inclusive to the second; the server's end is exclusive
      end: new Date(parseWallSeconds('2026-11-21T09:30:15')!.getTime() + 1000).toISOString(),
      team_id: 2,
      subtree: 1,
      user_id: 1004,
      api_key_id: 7,
      model: 'gpt-4o',
      request_id: 'req_x',
      account_id: 1,
      group_id: 2,
      client_ip: '10.24.4.10',
      request_type: 'stream',
      billing_type: 0,
      billing_mode: 'token',
      upstream_model_mismatch: 'true',
      audit_verdict: 'flagged',
      duration_min: 100,
      duration_max: 5000,
      first_token_min: 0,
      first_token_max: 800,
      tokens_min: 10,
      tokens_max: 4000,
      cache_hit_rate_min: 20,
      cache_hit_rate_max: 90,
      sort_order: 'asc'
    })
  })

  it('缓存命中率: a range in whole percent like the token range, on the list and the cards; above 100 is marked and not sent', async () => {
    // a month: the mock's calls that read most of their input from the cache are not all in the last day
    await open(`/usage/all?time_from=${wallSeconds(new Date(Date.now() - 30 * 86400000))}`)
    const [lo, hi] = field('cache-filter').querySelectorAll('input')
    expect(field('cache-filter').textContent).toContain('%')
    setInput(lo as HTMLInputElement, '50')
    setInput(hi as HTMLInputElement, '100')
    await flushPromises()
    expect(calls()).toHaveLength(1)
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ cache_hit_rate_min: 50, cache_hit_rate_max: 100 })
    expect(page.router.currentRoute.value.query).toMatchObject({ hit_min: '50', hit_max: '100' })
    const summaries = () => page.get(/^\/gatex\/admin\/usage-records\/summary$/)
    await waitFor(() => summaries().some((c) => (c.params as Record<string, unknown>).cache_hit_rate_min === 50))
    expect(summaries().at(-1)!.params).toMatchObject({ cache_hit_rate_min: 50, cache_hit_rate_max: 100 })
    // every call listed read at least half its input from the cache: the 命中率 its Token cell reads out
    await waitFor(() => field('usage-table').getAttribute('aria-busy') === 'false' && tableRows().length > 0)
    const rates = $$('[data-test=tokens-info]').map((e) => Number(/命中率 ([\d.]+)%/.exec(e.getAttribute('aria-label')!)![1]))
    expect(rates).toHaveLength(tableRows().length)
    expect(rates.every((r) => r >= 50)).toBe(true)
    // 更多筛选 counts it like any other applied filter it hides (the time is in the row)
    expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('1')
    // a rate above 100% is marked here and not sent
    setInput(hi as HTMLInputElement, '101')
    await flushPromises()
    expect(field('cache-filter').querySelector('[data-test=bounds-problem]')!.textContent).toBe('缓存命中率 需为 0 到 100 之间的整数')
    await search()
    expect(calls()).toHaveLength(2)
    cleanup()
    page.cap.stop()
    // a link with one is dropped, like any malformed bound
    await open('/usage/all?hit_min=5&hit_max=150')
    expect(last()).toMatchObject({ cache_hit_rate_min: 5 })
    expect(last()).not.toHaveProperty('cache_hit_rate_max')
  })

  it('a deep link with two filters of one kind: 流式请求 and 请求类型 both apply; 套餐 applies over 分组, which then shows nothing picked', async () => {
    await open('/usage/all?stream=0&type=stream&package=5&group=1')
    expect(last()).toMatchObject({ stream: 'false', request_type: 'stream', group_id: 5 })
    await waitFor(() => field('package-filter').textContent!.includes('OpenAI 订阅'))
    expect(field('stream-filter').textContent).toContain('否')
    expect(field('type-filter').textContent).toContain('流式')
    expect(field('group-filter').textContent).not.toContain('Claude 标准')
    // 更多筛选 counts what applies: 流式请求, 套餐 and 请求类型, not 分组
    expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('3')
  })

  it('a team reads its subtree; a non-member row has no person or team', async () => {
    await open('/usage/all?team=2')
    expect(last()).toMatchObject({ team_id: 2, subtree: 1 })
    const teams = tableRows().map((r) => cellsOf(r)[col('团队名称')])
    expect(teams.every((x) => /^(研发中心|平台组)/.test(x))).toBe(true)
    expect(teams.some((x) => x.startsWith('平台组'))).toBe(true) // the descendant team
    cleanup()
    page.cap.stop()
    await open('/usage/all?user=7001')
    const rows = tableRows().map(cellsOf)
    expect(rows.length).toBeGreaterThan(0)
    // the address alone, no caption under it; 非成员 is on hover
    expect(rows.every((c) => c[col('用户名称')] === 'svc-batch@upstream.invalid' && c[col('团队名称')] === '—')).toBe(true)
    expect($$('[data-test=non-member]').every((e) => e.getAttribute('title') === 'svc-batch@upstream.invalid（非成员）')).toBe(true)
  })

  it('a malformed address or an inverted range is not sent', async () => {
    await open()
    // GxInput puts its attributes on the <input> itself
    setInput(field('ip-filter') as HTMLInputElement, '10.1')
    await flushPromises()
    await search()
    expect(calls()).toHaveLength(1)
    expect(document.body.textContent).toContain('客户 IP 需为完整的 IPv4 或 IPv6 地址')
    setInput(field('ip-filter') as HTMLInputElement, '2001:db8::17')
    const [lo, hi] = field('tokens-filter').querySelectorAll('input')
    setInput(lo as HTMLInputElement, '500')
    setInput(hi as HTMLInputElement, '100')
    await search()
    expect(calls()).toHaveLength(1)
    // what is typed stays as typed, and a bound the server would refuse is marked here
    for (const bad of ['-5', '1.5', String(2 ** 40 + 1)]) {
      setInput(hi as HTMLInputElement, bad)
      await flushPromises()
      expect((hi as HTMLInputElement).value).toBe(bad)
      expect(field('tokens-filter').querySelector('[data-test=bounds-problem]')).not.toBeNull()
      await search()
      expect(calls()).toHaveLength(1)
    }
    setInput(hi as HTMLInputElement, '9000')
    await flushPromises()
    expect(field('tokens-filter').querySelector('[data-test=bounds-problem]')).toBeNull()
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ client_ip: '2001:db8::17', tokens_min: 500, tokens_max: 9000 })
  })

  it('the time picker: presets and a window to the second', async () => {
    await open()
    click(field('time-filter'))
    await waitFor(() => !!$('[data-test=time-panel]'))
    click($('[data-test=time-preset-yesterday]'))
    await flushPromises()
    // both ends inclusive: yesterday ends at its last second
    expect(field('time-filter').textContent).toMatch(/\d{4}-\d{2}-\d{2} 00:00:00 ~ \d{4}-\d{2}-\d{2} 23:59:59/)
    await search()
    await waitFor(() => calls().length === 2)
    expect(Date.parse(String(last().end)) - Date.parse(String(last().start))).toBeGreaterThanOrEqual(23 * 3600 * 1000)
    expect(new Date(String(last().start)).getHours()).toBe(0)
    expect(new Date(String(last().end)).getHours()).toBe(0) // sent as the following midnight, exclusive

    click(field('time-filter'))
    await waitFor(() => !!$('[data-test=time-panel]'))
    setInput($<HTMLInputElement>('[data-test=time-from]'), '2026-11-20T08:00:05')
    setInput($<HTMLInputElement>('[data-test=time-to]'), '2026-11-20T08:00:01')
    click($('[data-test=time-apply]'))
    await flushPromises()
    expect($('[data-test=time-panel] [role=alert]')!.textContent).toBeTruthy()
    setInput($<HTMLInputElement>('[data-test=time-to]'), '2026-11-21T10:15:30')
    click($('[data-test=time-apply]'))
    await flushPromises()
    expect($('[data-test=time-panel]')).toBeNull()
    expect(field('time-filter').textContent).toContain('2026-11-20 08:00:05 ~ 2026-11-21 10:15:30')
    await search()
    await waitFor(() => calls().length === 3)
    expect(last()).toMatchObject({ start: parseWallSeconds('2026-11-20T08:00:05')!.toISOString(), end: new Date(parseWallSeconds('2026-11-21T10:15:30')!.getTime() + 1000).toISOString() })

    // from = to is one second
    click(field('time-filter'))
    await waitFor(() => !!$('[data-test=time-panel]'))
    setInput($<HTMLInputElement>('[data-test=time-from]'), '2026-11-20T08:00:05')
    setInput($<HTMLInputElement>('[data-test=time-to]'), '2026-11-20T08:00:05')
    click($('[data-test=time-apply]'))
    await flushPromises()
    expect($('[data-test=time-panel]')).toBeNull()
    await search()
    await waitFor(() => calls().length === 4)
    expect(Date.parse(String(last().end)) - Date.parse(String(last().start))).toBe(1000)
  })

  it('搜索 freezes an open window: every page of the query, and the way back, carry the same instants', async () => {
    const t0 = lastMsOfSecond()
    freezeDate(t0)
    try {
      await open(`/usage/all?time_from=${wallSeconds(new Date(t0 - 30 * 86400000))}`)
      await waitFor(() => !!pagerNext())
      const p1 = { start: last().start, end: last().end }
      expect(Date.parse(String(p1.end))).toBe(Math.floor(t0 / 1000) * 1000 + 1000)
      vi.setSystemTime(t0 + 90_000)
      click(pagerNext())
      await waitFor(() => calls().length === 2)
      expect(last().cursor).toBeTruthy()
      expect(last()).toMatchObject(p1)
      await waitFor(() => field('usage-table').getAttribute('aria-busy') === 'false')
      vi.setSystemTime(t0 + 180_000)
      click(pagerPrev())
      await waitFor(() => calls().length === 3)
      expect(last()).toMatchObject(p1)
      await waitFor(() => field('usage-table').getAttribute('aria-busy') === 'false')
      // 搜索 applies the query again: the window is resolved anew
      await search()
      await waitFor(() => calls().length === 4)
      expect(Date.parse(String(last().end))).toBe(Math.floor((t0 + 180_000) / 1000) * 1000 + 1000)
    } finally {
      vi.useRealTimers()
    }
  })

  it('cursor paging under AIStack\'s footer: 共 N 条, the pages, 20 条/页; the count only on the first page', async () => {
    await open(`/usage/all?time_from=${wallSeconds(new Date(Date.now() - 30 * 86400000))}`)
    await waitFor(() => !!pagerNext())
    expect($('[data-test=pagination-total]')!.textContent).toMatch(/^共 \d+ 条$/)
    expect(field('usage-pagination').textContent).toContain('20 条/页')
    expect($('[data-test=cursor-pager]')).toBeNull()
    // a keyset list reaches the pages it has seen and the next one
    expect(currentPage()).toBe('1')
    expect(pagerPage(2)!.disabled).toBe(false)
    expect(pagerPage(3)!.disabled).toBe(true)
    // The mock's times follow the clock, so a page is told by the rows' other cells.
    const sig = () => tableRows().map((r) => cellsOf(r).slice(1).join('|')).join('\n')
    const first = sig()
    click(pagerPage(2)!)
    await waitFor(() => calls().length === 2)
    expect(last().cursor).toBeTruthy()
    expect(last()).not.toHaveProperty('with_total')
    await waitFor(() => tableRows().length > 0 && sig() !== first && currentPage() === '2')
    expect(pagerPage(3)!.disabled).toBe(false)
    click(pagerPrev())
    await waitFor(() => calls().length === 3)
    expect(last()).toHaveProperty('with_total') // the first page again: the count is asked again
    await waitFor(() => tableRows().length > 0 && sig() === first)
  })

  it('the time header sorts oldest first and back; its arrow follows the URL (Back / Forward)', async () => {
    await open()
    const arrow = () => $$('[data-test=usage-table] thead th')[0].getAttribute('aria-sort')
    expect(arrow()).toBe('descending')
    click($$('[data-test=usage-table] thead th')[0])
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ sort_order: 'asc', with_total: 1 })
    expect(arrow()).toBe('ascending')
    click($$('[data-test=usage-table] thead th')[0])
    await waitFor(() => calls().length === 3)
    expect(last()).toMatchObject({ sort_order: 'desc' })
    expect(arrow()).toBe('descending')
    // another entry with the other order (a link, or 搜索 after a sort), then Back and Forward
    await page.router.push({ query: { sort_by: 'created_at', sort_order: 'asc' } })
    await waitFor(() => calls().length === 4 && arrow() === 'ascending')
    expect(last().sort_order).toBe('asc')
    page.router.back()
    await waitFor(() => calls().length === 5 && arrow() === 'descending')
    expect(last().sort_order).toBe('desc')
    page.router.forward()
    await waitFor(() => calls().length === 6 && arrow() === 'ascending')
    expect(last().sort_order).toBe('asc')
  })

  it('column settings: the gear in the 操作 header; show, hide, reorder by keyboard, reset; kept in this browser', async () => {
    await open()
    const gear = field('column-settings')
    expect(gear.closest('th')).toBe($$('[data-test=usage-table] thead th').at(-1))
    click(gear)
    await waitFor(() => !!$('[data-test=column-panel]'))
    // AIStack's columns are all on; GateX's own (the upstream model, 分组, 计费模式, 请求类型) are one click away
    for (const k of ['upstream', 'group', 'mode', 'kind']) expect($<HTMLInputElement>(`[data-test=column-toggle-${k}]`)!.checked).toBe(false)
    for (const k of ['request', 'response', 'account', 'package', 'billing', 'ip', 'status', 'stream', 'latency']) expect($<HTMLInputElement>(`[data-test=column-toggle-${k}]`)!.checked).toBe(true)
    click($('[data-test=column-toggle-upstream]'))
    await flushPromises()
    expect(headers()).toContain('上游模型')
    click($('[data-test=column-toggle-cost]'))
    await flushPromises()
    expect(headers()).not.toContain('费用')
    $('[data-test=column-move-team]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }))
    await flushPromises()
    const teamBeforeUser = () => headers().indexOf('团队名称') === headers().indexOf('用户名称') - 1
    expect(teamBeforeUser()).toBe(true)
    expect($<HTMLInputElement>('[data-test=column-toggle-time]')!.disabled).toBe(true)
    const stored = JSON.parse(window.localStorage.getItem(COLUMNS_KEY)!)
    expect(stored.hidden).toContain('cost')
    expect(stored.hidden).not.toContain('upstream')
    expect(stored.order.indexOf('team')).toBe(stored.order.indexOf('user') - 1)

    // A new visit reads them back (the login of the test helper starts from an empty storage: put them back first).
    cleanup()
    page.cap.stop()
    await open('/usage/all', () => window.localStorage.setItem(COLUMNS_KEY, JSON.stringify(stored)))
    expect(teamBeforeUser()).toBe(true)
    expect(headers()).toContain('上游模型')
    expect(headers()).not.toContain('费用')
    click($('[data-test=column-settings]'))
    await waitFor(() => !!$('[data-test=column-reset]'))
    click($('[data-test=column-reset]'))
    await flushPromises()
    expect(headers()).toEqual(DEFAULT_HEADERS)
  })

  it('below md the rows are cards that fit the screen (no column widths), with 列设置 above them', async () => {
    const real = window.matchMedia
    // a phone: GxDataTable's (min-width: 768px) does not match
    window.matchMedia = ((q: string) => ({ ...real(q), matches: false })) as typeof window.matchMedia
    try {
      page = await openUsage('admin@gatex.dev', '/usage/all')
      const cardField = (k: string) => $$(`[data-test=usage-table] [data-field=${k}]`)
      await waitFor(() => cardField('time').length > 0)
      expect($('[data-test=usage-table] thead')).toBeNull()
      const cells = $$('[data-test=usage-table] div[data-col]')
      expect(cells.length).toBeGreaterThan(0)
      expect(cells.filter((c) => c.style.width || c.style.minWidth || c.style.maxWidth)).toEqual([])
      const gear = $('[data-test=column-settings-bar] [data-test=column-settings]')
      expect(gear).not.toBeNull()
      expect(cardField('ip').length).toBeGreaterThan(0)
      click(gear)
      await waitFor(() => !!$('[data-test=column-panel]'))
      click($('[data-test=column-toggle-ip]'))
      await flushPromises()
      expect(cardField('ip')).toHaveLength(0)
    } finally {
      window.matchMedia = real
    }
  })

  it('settings of the older default sets: v2 is carried over once (columns shown or hidden, widths) and removed, v1 is removed unread', async () => {
    const V1 = 'gatex.usage.platform.columns.v1'
    const V2 = 'gatex.usage.platform.columns.v2'
    const v1 = { order: V2_ORDER, hidden: ['billing', 'ip'], widths: { model: 300 } }
    // v2 as it stood by default, one width dragged: the v3 defaults (v2's hidden 账号 / IP / 首 Token are shown) with that width
    const v2 = { order: V2_ORDER, hidden: ['upstream', 'account', 'group', 'kind', 'ttft', 'billing', 'ip'], widths: { tokens: 260 } }
    await open('/usage/all', () => {
      window.localStorage.setItem(V1, JSON.stringify(v1))
      window.localStorage.setItem(V2, JSON.stringify(v2))
    })
    const width = (k: string) => ($(`[data-test=resize-${k}]`)!.parentElement as HTMLElement).style.width
    expect(headers()).toEqual(DEFAULT_HEADERS)
    expect([width('model'), width('tokens')]).toEqual(['216px', '260px'])
    expect([window.localStorage.getItem(V1), window.localStorage.getItem(V2)]).toEqual([null, null])
    expect(JSON.parse(window.localStorage.getItem(COLUMNS_KEY)!).widths).toEqual({ tokens: 260 })
    page.cap.stop()
    cleanup()

    // the current version is there already: it stands, and the v2 beside it is neither read nor removed (this load carried nothing)
    await open('/usage/all', () => {
      showAllColumns()
      window.localStorage.setItem(V2, JSON.stringify({ ...v2, hidden: ['cost'] }))
    })
    expect(headers()).toEqual(ALL_HEADERS)
    expect(window.localStorage.getItem(V2)).not.toBeNull()
  })

  it('the current key there with a v3 left beside it (an older build, in a rolling update): the current one stands, the v3 stays', async () => {
    const PREV = 'gatex.usage.platform.columns.v3'
    const prev = JSON.stringify({ order: ['time', 'ttft', 'duration', 'actions'], hidden: ['model'], widths: {} })
    await open('/usage/all', () => {
      showAllColumns()
      window.localStorage.setItem(PREV, prev)
    })
    expect(headers()).toEqual(ALL_HEADERS)
    expect(window.localStorage.getItem(PREV)).toBe(prev)
    expect(JSON.parse(window.localStorage.getItem(COLUMNS_KEY)!)).toEqual({ hidden: [] })
  })

  it('a stored value that is not JSON is the same as none: the defaults, or the version before when that one reads', async () => {
    const PREV = 'gatex.usage.platform.columns.v3'
    // the current key is garbage, the v3 is good: it is carried (and the garbage overwritten)
    await open('/usage/all', () => {
      window.localStorage.setItem(COLUMNS_KEY, '{nope')
      window.localStorage.setItem(PREV, JSON.stringify({ order: ['time', 'ttft', 'duration', 'actions'], hidden: ['ttft', 'duration', 'ip'], widths: {} }))
    })
    expect(headers()).not.toContain('耗时')
    expect(JSON.parse(window.localStorage.getItem(COLUMNS_KEY)!).hidden).toContain('latency')
    expect(window.localStorage.getItem(PREV)).toBeNull()
    page.cap.stop()
    cleanup()
    // both are garbage: the defaults, and nothing is removed or written
    await open('/usage/all', () => {
      window.localStorage.setItem(COLUMNS_KEY, '[1,')
      window.localStorage.setItem(PREV, 'also {not json')
    })
    expect(headers()).toEqual(DEFAULT_HEADERS)
    expect(window.localStorage.getItem(PREV)).toBe('also {not json')
    expect(window.localStorage.getItem(COLUMNS_KEY)).toBe('[1,')
  })

  it('from v2 only the columns shown or hidden against its defaults and the dragged widths are kept; the order is AIStack\'s', () => {
    const v2Default = { order: V2_ORDER, hidden: ['upstream', 'account', 'group', 'kind', 'billing', 'ttft', 'ip'], widths: {} }
    expect(fromV2(v2Default)).toEqual(defaultSettings())
    expect(fromV2(null)).toEqual(defaultSettings())
    // 请求类型 shown and 团队 hidden against v2's defaults; 费用 moved before 模型; 模型 dragged
    const changed = fromV2({
      order: ['time', 'user', 'team', 'cost', 'model', 'upstream', 'key', 'account', 'group', 'kind', 'billing', 'tokens', 'ttft', 'duration', 'ip', 'actions'],
      hidden: ['upstream', 'account', 'group', 'billing', 'ttft', 'ip', 'team'],
      widths: { model: 300 }
    })
    expect(changed.hidden).toEqual(['upstream', 'group', 'mode', 'team'])
    // one move in v2 would carry v2's whole order (用户 / 团队 up front, IP last): v3 keeps AIStack's
    expect(changed.order).toEqual(defaultSettings().order)
    expect(changed.widths).toEqual({ model: 300 })
    // the own list has no 团队: a v2 setting of it is left out there
    expect(fromV2({ ...v2Default, hidden: [...v2Default.hidden, 'team'] }, SCOPE_COLUMNS.mine)).toEqual(defaultSettings(SCOPE_COLUMNS.mine))
  })

  it('from the two-column version the merged 耗时 takes the place of the first of the two, is hidden only when both were, and the old widths go', () => {
    const order = ['time', 'request', 'response', 'key', 'model', 'account', 'package', 'billing', 'user', 'team', 'ip', 'status', 'stream', 'tokens', 'ttft', 'cost', 'duration', 'actions']
    const kept = withLatency({ order, hidden: ['ip', 'cost'], widths: { ttft: 120, duration: 90, tokens: 260 } })
    expect(kept.order.filter((k) => !['upstream', 'group', 'mode', 'kind'].includes(k))).toEqual(['time', 'request', 'response', 'key', 'model', 'account', 'package', 'billing', 'user', 'team', 'ip', 'status', 'stream', 'tokens', 'latency', 'cost', 'actions'])
    expect(kept.hidden).toEqual(['ip', 'cost'])
    expect(kept.widths).toEqual({ tokens: 260 })
    // it takes the place of the one that was shown: the first when both were, the second when the first was hidden, the first of them when both were hidden
    const at = (hidden: string[]) => withLatency({ order: ['time', 'ttft', 'model', 'duration', 'tokens', 'actions'], hidden }).order.filter((k) => ['time', 'latency', 'model', 'tokens', 'actions'].includes(k))
    expect(at([])).toEqual(['time', 'latency', 'model', 'tokens', 'actions'])
    expect(at(['ttft'])).toEqual(['time', 'model', 'latency', 'tokens', 'actions'])
    expect(at(['duration'])).toEqual(['time', 'latency', 'model', 'tokens', 'actions'])
    expect(at(['ttft', 'duration'])).toEqual(['time', 'latency', 'model', 'tokens', 'actions'])
    // one of the two hidden: the merged column is shown; both: hidden
    expect(withLatency({ order, hidden: ['ttft'] }).hidden).not.toContain('latency')
    expect(withLatency({ order, hidden: ['duration'] }).hidden).not.toContain('latency')
    expect(withLatency({ order, hidden: ['ttft', 'duration', 'ip'] }).hidden).toEqual(['ip', 'latency'])
    // nothing stored, or nothing readable: the defaults; a team list has no account column
    expect(withLatency(null)).toEqual(defaultSettings())
    expect(withLatency({ order, hidden: [] }, SCOPE_COLUMNS.team).order).not.toContain('account')
    // v2's own 首 Token and 耗时: v2 hid the first token by default, which is no choice of the user's, so as v2 → v3 → v4 would
    // have it 耗时 is shown whatever v2 hid of the two
    for (const hidden of [['ttft'], ['duration'], ['ttft', 'duration']]) {
      expect(fromV2({ order: V2_ORDER, hidden: ['upstream', 'account', 'group', 'kind', 'billing', 'ip', ...hidden] }).hidden).not.toContain('latency')
    }
  })

  it('the platform, team and own lists read the version before (the two columns) once, then remove it', async () => {
    const prev = { order: ['time', 'request', 'response', 'key', 'model', 'account', 'package', 'billing', 'user', 'team', 'ip', 'status', 'stream', 'ttft', 'duration', 'tokens', 'cost', 'actions'], hidden: ['ttft', 'duration', 'ip', 'upstream', 'group', 'mode', 'kind'], widths: { tokens: 250, ttft: 130 } }
    const PREV = 'gatex.usage.platform.columns.v3'
    await open('/usage/all', () => window.localStorage.setItem(PREV, JSON.stringify(prev)))
    expect(headers()).toEqual(DEFAULT_HEADERS.filter((h) => !['耗时', '客户 IP'].includes(h)))
    expect(window.localStorage.getItem(PREV)).toBeNull()
    const stored = JSON.parse(window.localStorage.getItem(COLUMNS_KEY)!)
    expect(stored.hidden).toEqual(['ip', 'upstream', 'group', 'mode', 'kind', 'latency'])
    expect(stored.widths).toEqual({ tokens: 250 })
    expect(stored.order).toContain('latency')
    expect(stored.order).not.toContain('ttft')
    // the other two lists: the same carry, their own keys
    for (const scope of ['team', 'mine'] as const) {
      const old = `gatex.usage.${scope}.columns.v1`
      window.localStorage.setItem(old, JSON.stringify(prev))
      const kept = useColumnSettings(COLUMNS_STORAGE_KEYS[scope], SCOPE_COLUMNS[scope]).state
      expect(kept.hidden).toEqual(['ip', 'group', 'mode', 'kind', 'latency'])
      expect(kept.widths).toEqual({ tokens: 250 })
      expect(window.localStorage.getItem(old)).toBeNull()
    }
  })

  it('an empty table drags request and model widths in ARIA, the real th and the inner header together', async () => {
    await open('/usage/all?request=definitely-no-such-record')
    expect(tableRows()).toHaveLength(0)
    for (const key of ['request', 'model'] as const) {
      const handle = $(`[data-test=resize-${key}]`)!
      const th = handle.closest('th') as HTMLElement
      const before = Number(handle.getAttribute('aria-valuenow'))
      handle.dispatchEvent(new MouseEvent('pointerdown', { clientX: 400, bubbles: true }))
      window.dispatchEvent(new MouseEvent('pointermove', { clientX: 500 }))
      window.dispatchEvent(new MouseEvent('pointerup', { clientX: 500 }))
      await flushPromises()
      const width = `${before + 100}px`
      expect(handle.getAttribute('aria-valuenow')).toBe(String(before + 100))
      expect(th.style.width).toBe(width)
      expect(th.style.minWidth).toBe(width)
      expect((handle.parentElement as HTMLElement).style.width).toBe(width)
      expect((handle.parentElement as HTMLElement).style.minWidth).toBe(width)
      expect((handle.parentElement as HTMLElement).style.maxWidth).toBe(width)
    }
    expect(JSON.parse(window.localStorage.getItem(COLUMNS_KEY)!).widths).toMatchObject({ request: 296, model: 316 })
  })

  it('the resize handle paints its 8px line on the th divider on hover or keyboard focus', async () => {
    await open()
    for (const key of ['time', 'request'] as const) {
      const handle = $(`[data-test=resize-${key}]`)!
      const th = handle.closest('th')!
      expect(th.classList.contains('sticky-header-cell')).toBe(true)
      expect(handle.parentElement!.classList.contains('relative')).toBe(false)
      expect(handle.classList.contains('-right-1')).toBe(true)
      expect(handle.classList.contains('-right-3')).toBe(false)
      expect(handle.classList.contains('w-2')).toBe(true)
      expect(handle.classList.contains('after:bg-border')).toBe(false)
      expect(handle.classList.contains('after:bg-transparent')).toBe(true)
      expect(handle.classList.contains('hover:after:bg-brand-500')).toBe(true)
      expect(handle.classList.contains('focus-visible:after:bg-brand-500')).toBe(true)
    }
  })

  it('a column edge is dragged (or moved with ←/→) to a new width, which is kept', async () => {
    await open()
    const handle = $('[data-test=resize-model]')!
    const width = () => (handle.parentElement as HTMLElement).style.width
    expect(width()).toBe('216px')
    handle.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    await flushPromises()
    expect(width()).toBe('232px')
    expect((handle.closest('th') as HTMLElement).style.width).toBe('232px')
    expect(handle.getAttribute('aria-valuenow')).toBe('232')
    expect([handle.getAttribute('aria-valuemin'), handle.getAttribute('aria-valuemax')]).toEqual(['56', '640'])
    const stored = () => JSON.parse(window.localStorage.getItem(COLUMNS_KEY) ?? '{"widths":{}}').widths
    expect(stored()).toEqual({ model: 232 })
    // jsdom has no PointerEvent; the handlers read only clientX
    handle.dispatchEvent(new MouseEvent('pointerdown', { clientX: 100, bubbles: true }))
    window.dispatchEvent(new MouseEvent('pointermove', { clientX: 160 }))
    await flushPromises()
    expect(width()).toBe('292px')
    expect(stored()).toEqual({ model: 232 }) // nothing is written while dragging
    window.dispatchEvent(new MouseEvent('pointerup', { clientX: 160 }))
    await flushPromises()
    expect(tableRows()[0].querySelector<HTMLElement>('[data-col=model]')!.style.width).toBe('292px')
    expect((handle.closest('th') as HTMLElement).style.width).toBe('292px')
    expect((handle.closest('th') as HTMLElement).style.minWidth).toBe('292px')
    expect(stored()).toEqual({ model: 292 })
    window.dispatchEvent(new MouseEvent('pointermove', { clientX: 400 }))
    await flushPromises()
    expect(width()).toBe('292px') // the drag has ended

    // A cancelled pointer ends the drag where it was; a second drag ends the first one.
    handle.dispatchEvent(new MouseEvent('pointerdown', { clientX: 100, bubbles: true }))
    window.dispatchEvent(new MouseEvent('pointermove', { clientX: 90 }))
    window.dispatchEvent(new MouseEvent('pointercancel'))
    await flushPromises()
    expect(stored()).toEqual({ model: 282 })
    const other = $('[data-test=resize-team]')!
    handle.dispatchEvent(new MouseEvent('pointerdown', { clientX: 100, bubbles: true }))
    other.dispatchEvent(new MouseEvent('pointerdown', { clientX: 100, bubbles: true }))
    window.dispatchEvent(new MouseEvent('pointermove', { clientX: 120 }))
    window.dispatchEvent(new MouseEvent('pointerup', { clientX: 120 }))
    await flushPromises()
    expect(stored()).toEqual({ model: 282, team: 156 })
  })

  it('the detail drawer shows the upstream side (account, upstream model and endpoint); its only request is the body read', async () => {
    await open('/usage/all?user=1004')
    const before = page.cap.calls.length
    click($('[data-test=usage-detail]'))
    await waitFor(() => !!$('[data-test=usage-detail-body]'))
    await flushPromises()
    const text = $('[data-test=usage-detail-body]')!.textContent!.replace(/\s+/g, ' ')
    expect(text).toContain('成员：Bob（bob@gatex.dev）')
    expect(text).toContain('团队名称：平台组（platform）')
    expect(text).toContain('platform-bob@gatex.dev')
    expect(text).toMatch(/模型供应商：(openai-main|openai-limited|anthropic-pool|claude-max-oauth|gemini-labs)/)
    expect(text).toContain('供应商模型：')
    expect(text).toContain('上游入口：')
    const calls = page.cap.calls.slice(before).filter((c) => /usage-records/.test(c.url))
    expect(calls.map((c) => c.url)).toEqual([expect.stringMatching(/^\/gatex\/team\/usage-records\/\d+\/body$/)])
  })

  it('the export walks the cursor and asks for the count once', async () => {
    await open()
    const before = calls().length
    const res = await collectUsageRows({ ...platformUsageSource(), maxPageSize: 30 }, { ...defaults(), time: { from: wallSeconds(new Date(Date.now() - 30 * 86400000)), to: '' } })
    const ps = calls().slice(before).map((c) => c.params as Record<string, unknown>)
    expect(ps.length).toBeGreaterThan(2)
    expect(ps.map((c) => c.with_total)).toEqual([1, ...ps.slice(1).map(() => undefined)])
    expect(ps.slice(1).every((c) => typeof c.cursor === 'string')).toBe(true)
    expect(new Set(res.rows.map((r) => r.id)).size).toBe(res.rows.length)
    expect(res.partial).toBe(false)
  })

  it('the export of a listed query keeps its window and its count', async () => {
    await open()
    const t0 = Date.now()
    vi.useFakeTimers({ toFake: ['Date'], now: t0 })
    try {
      const source = platformUsageSource()
      const f = { ...defaults(), time: { from: wallSeconds(new Date(t0 - 3 * 86400000)), to: '' } }
      const ac = new AbortController()
      await source.list({ page: 1, pageSize: 20, cursor: null, sort: { by: 'created_at', order: 'desc' }, filters: f, signal: ac.signal, fresh: true })
      const listed = { start: last().start, end: last().end }
      vi.setSystemTime(t0 + 120_000)
      const before = calls().length
      const res = await collectUsageRows({ ...source, maxPageSize: 30 }, f)
      const ps = calls().slice(before).map((c) => c.params as Record<string, unknown>)
      expect(ps.length).toBeGreaterThan(1)
      expect(ps.every((p) => p.start === listed.start && p.end === listed.end)).toBe(true)
      expect(res.rows.length).toBeGreaterThan(0)
      // the file is named after the same window, its end the last second in it
      expect(source.range(f).to).toBe(wallSeconds(new Date(Date.parse(String(listed.end)) - 1000)).slice(0, 10))
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('套餐 and 分组 of the platform filters name the plans, not the upstream groups', () => {
  /**
   * The plans as a live platform has them: 标准 (disabled), Plus, Pro, Max. Their groups were made in another order
   * than the tiers, so the 套餐 list's order can only be the tiers'; Ultra is not ready (no group), so not listed.
   */
  const productionPlans = () => {
    const ps = mockPlans()
    const plan = (id: number, name: string, tier: number, group_id: number | null, disabled = false) => ({ ...ps[0], id, name, tier, group_id, disabled, group_name: id === 1 ? 'gatex-public-sub' : `gatex-public-sub-${id}` })
    ps.splice(0, ps.length, plan(1, '标准', 1, 42, true), plan(2, 'Pro', 3, 43), plan(4, 'Max', 4, 44), plan(3, 'Plus', 2, 45), plan(5, 'Ultra', 5, null))
  }
  /** `/admin/groups/all` with the public group (余额计费) among the others, by id. */
  const withPublicGroup = () =>
    setMockFault({
      method: 'GET',
      path: '/admin/groups/all',
      body: { code: 0, message: 'success', data: [...MOCK_ADMIN_GROUPS(), { id: 41, name: 'gatex-public', platform: 'composite', status: 'active', subscription_type: 'standard' }].sort((a, b) => a.id - b.id) }
    })
  const planReads = () => page.get(/^\/gatex\/team\/subscription-plans$/)
  /** The page's read of the plans has arrived. */
  const plansKnown = () => waitFor(() => planNameOf('gatex-public-sub-4') === 'Max')
  /** Opens a select of the filter bar and returns its options' texts, in their order (the list stays open). */
  const openList = async (test: string) => {
    click(field(test).querySelector('.select-trigger'))
    await waitFor(() => optionsOf(test).length > 0)
    return optionsOf(test).map((o) => o.textContent!.trim())
  }
  const closeList = async (test: string) => {
    click(field(test).querySelector('.select-trigger'))
    await flushPromises()
  }
  const GROUPS_BY_BILLING = ['Claude 标准', 'OpenAI 标准', 'Gemini 实验', 'Claude 订阅（订阅）', 'OpenAI 订阅（订阅）', '余额计费', '订阅计费 · 标准', '订阅计费 · Pro', '订阅计费 · Max', '订阅计费 · Plus']

  // The plans are read once per session: each test reads its own.
  beforeEach(() => resetPlanNames())
  afterEach(() => resetPlanNames())

  it('套餐: each plan by its name, lowest tier first, a disabled one marked; a subscription group of no plan keeps its name, after them', async () => {
    await open('/usage/all', productionPlans)
    await plansKnown()
    expect(await openList('package-filter')).toEqual(['标准（已停用）', 'Plus', 'Pro', 'Max', 'Claude 订阅', 'OpenAI 订阅'])
    // the plans the page read for its rows' labels: no second read
    expect(planReads()).toHaveLength(1)
  })

  it('a plan picked is its group id, in the URL and the request; a link with the id shows the plan, an id of no group shows #id', async () => {
    await open('/usage/all', productionPlans)
    await plansKnown()
    await openList('package-filter')
    await choose('package-filter', 'Max')
    expect(field('package-filter').textContent).toContain('Max')
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ group_id: 44 })
    expect(page.router.currentRoute.value.query).toMatchObject({ package: '44' })
    expect(page.router.currentRoute.value.query).not.toHaveProperty('group')
    cleanup()
    page.cap.stop()
    resetPlanNames()

    await open('/usage/all?package=45', productionPlans)
    expect(last()).toMatchObject({ group_id: 45 })
    await plansKnown()
    await waitFor(() => field('package-filter').textContent!.includes('Plus'))
    cleanup()
    page.cap.stop()

    // a group since deleted (or a hand-written link) is shown by its id, as before
    await open('/usage/all?package=99', productionPlans)
    expect(last()).toMatchObject({ group_id: 99 })
    await waitFor(() => field('package-filter').textContent!.includes('#99'))
    cleanup()
    page.cap.stop()
    await open('/usage/all?group=98', productionPlans)
    expect(last()).toMatchObject({ group_id: 98 })
    await waitFor(() => field('group-filter').textContent!.includes('#98'))
  })

  it('分组: each group by how it bills (余额计费, 订阅计费 · <plan>), in the order the server lists them; picked, it is its id', async () => {
    await open('/usage/all', () => {
      productionPlans()
      withPublicGroup()
    })
    await plansKnown()
    expect(await openList('group-filter')).toEqual(GROUPS_BY_BILLING)
    await choose('group-filter', '订阅计费 · Pro')
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ group_id: 43 })
    expect(page.router.currentRoute.value.query).toMatchObject({ group: '43' })
    expect(page.router.currentRoute.value.query).not.toHaveProperty('package')
  })

  it('the plans cannot be read: both lists still work and tell the groups apart by their names; once the plans are read, their names come in', async () => {
    await open('/usage/all', () => {
      productionPlans()
      withPublicGroup()
      setMockFault({ method: 'GET', path: '/gatex/team/subscription-plans', status: 500, times: 1 })
    })
    await waitFor(() => planReads().length === 1)
    await flushPromises()
    expect(planNameOf('gatex-public-sub-4')).toBe('')
    // never one generic 订阅套餐 / 订阅计费 for every plan's group
    const groups = await openList('group-filter')
    expect(groups).toEqual(['Claude 标准', 'OpenAI 标准', 'Gemini 实验', 'Claude 订阅（订阅）', 'OpenAI 订阅（订阅）', '余额计费', 'gatex-public-sub', 'gatex-public-sub-2', 'gatex-public-sub-4', 'gatex-public-sub-3'])
    await closeList('group-filter')
    const packages = await openList('package-filter')
    expect(packages).toEqual(['Claude 订阅', 'OpenAI 订阅', 'gatex-public-sub', 'gatex-public-sub-2', 'gatex-public-sub-4', 'gatex-public-sub-3'])
    expect(new Set(packages).size).toBe(packages.length)
    // and it filters as ever
    await choose('package-filter', 'gatex-public-sub-3')
    await search()
    await waitFor(() => calls().length === 2)
    expect(last()).toMatchObject({ group_id: 45 })
    // a later read (another page's, or the retry) names the plan in the field, without a reload
    await ensurePlanNames(true)
    await waitFor(() => field('package-filter').textContent!.includes('Plus'))
    expect(field('package-filter').textContent).not.toContain('gatex-public-sub')
  })

  it('错误请求 · 全平台: 分组 names each group by how it bills, like the call list', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors', 0, () => {
      productionPlans()
      withPublicGroup()
    })
    await waitFor(() => errorCalls().length === 1)
    await plansKnown()
    expect(await openList('errors-group')).toEqual(GROUPS_BY_BILLING)
    await choose('errors-group', '订阅计费 · Max')
    await search()
    await waitFor(() => errorCalls().length === 2)
    expect(errorCalls()[1].params).toMatchObject({ group_id: 44 })
    expect(planReads()).toHaveLength(1)
  })
})

describe('the mock follows the server contract', () => {
  const window24 = () => ({ start: new Date(Date.now() - 30 * 86400000).toISOString(), end: new Date().toISOString() })

  it('mismatch, request type, billing mode and the ranges filter the rows', async () => {
    await open()
    const mm = await listPlatformUsageRecords({ ...window24(), upstream_model_mismatch: true, page_size: 100 })
    expect(mm.items.length).toBeGreaterThan(0)
    // the stored flag, as `IS TRUE` / `IS FALSE` read it: a row without one is in neither list
    expect(mm.items.every((r) => r.upstream_model_mismatch === true && r.upstream_response_model !== r.upstream_model)).toBe(true)
    const same = await listPlatformUsageRecords({ ...window24(), upstream_model_mismatch: false, page_size: 100 })
    expect(same.items.length).toBeGreaterThan(0)
    expect(same.items.every((r) => r.upstream_model_mismatch === false)).toBe(true)
    const img = await listPlatformUsageRecords({ ...window24(), billing_mode: 'image', page_size: 100 })
    expect(img.items.length).toBeGreaterThan(0)
    expect(img.items.every((r) => r.billing_mode === 'image' && r.image_count === 2)).toBe(true)
    const fast = await listPlatformUsageRecords({ ...window24(), first_token_max: 300, request_type: 'stream', page_size: 100 })
    expect(fast.items.every((r) => r.request_type === 'stream' && r.first_token_ms !== null && r.first_token_ms <= 300)).toBe(true)
    // the stream flag (a WebSocket call counts as a stream)
    const streamed = await listPlatformUsageRecords({ ...window24(), stream: true, page_size: 100 })
    const plain = await listPlatformUsageRecords({ ...window24(), stream: false, page_size: 100 })
    expect(streamed.items.length).toBeGreaterThan(0)
    expect(plain.items.length).toBeGreaterThan(0)
    expect(streamed.items.every((r) => r.stream || r.request_type === 'ws_v2')).toBe(true)
    expect(plain.items.every((r) => !r.stream && r.request_type !== 'ws_v2')).toBe(true)
    // the request id as stored, or the gateway's client: id of it (the bare id the list shows and copies)
    const one = streamed.items[0]
    expect((await listPlatformUsageRecords({ ...window24(), request_id: one.request_id })).items.map((r) => r.id)).toEqual([one.id])
    const svc = 'client:5e1f0000-0000-4000-8000-000000000003'
    for (const typed of [svc, svc.slice('client:'.length)]) expect((await listPlatformUsageRecords({ ...window24(), request_id: typed })).items.map((r) => r.request_id)).toEqual([svc])
    await expect(listPlatformUsageRecords({ ...window24(), tokens_min: 5, tokens_max: 1 })).rejects.toMatchObject({ status: 400 })
    // 客户端中断: the recorded flag; a row with none recorded is in neither list
    const aborted = await listPlatformUsageRecords({ ...window24(), client_aborted: true, page_size: 100 })
    const kept = await listPlatformUsageRecords({ ...window24(), client_aborted: false, page_size: 100 })
    const every = await listPlatformUsageRecords({ ...window24(), page_size: 100 })
    expect(aborted.items.length).toBeGreaterThan(0)
    expect(kept.items.length).toBeGreaterThan(0)
    expect(aborted.items.every((r) => r.client_aborted === true)).toBe(true)
    expect(kept.items.every((r) => r.client_aborted === false)).toBe(true)
    expect(every.items.some((r) => r.client_aborted === null)).toBe(true)
  })

  it('缓存命中率: the share of all the input read from the cache, in whole percent; a call without input matches no bound', async () => {
    await open()
    const rate = (r: UsageRecord) => cacheUsage(r).ratio
    const hot = await listPlatformUsageRecords({ ...window24(), cache_hit_rate_min: 50, page_size: 100 })
    expect(hot.items.length).toBeGreaterThan(0)
    expect(hot.items.every((r) => rate(r) !== null && rate(r)! >= 50)).toBe(true)
    const cold = await listPlatformUsageRecords({ ...window24(), cache_hit_rate_max: 0, page_size: 100 })
    expect(cold.items.length).toBeGreaterThan(0)
    expect(cold.items.every((r) => rate(r) === 0)).toBe(true)
    const any = await listPlatformUsageRecords({ ...window24(), cache_hit_rate_min: 0, cache_hit_rate_max: 100, page_size: 100 })
    expect(any.items.length).toBeGreaterThan(0)
    expect(any.items.every((r) => rate(r) !== null)).toBe(true)
    // the server takes whole percents from 0 to 100, the minimum not above the maximum
    for (const bad of [{ cache_hit_rate_min: 101 }, { cache_hit_rate_max: -1 }, { cache_hit_rate_min: 1.5 }, { cache_hit_rate_min: 60, cache_hit_rate_max: 40 }]) {
      await expect(listPlatformUsageRecords({ ...window24(), ...bad })).rejects.toMatchObject({ status: 400 })
    }
  })

  it('审计结论: the calls whose source the usage audit judged farming, suspicious, or either', async () => {
    await open('/usage/all?audit=farming')
    expect(last()).toMatchObject({ audit_verdict: 'farming' })
    expect(tableRows().length).toBeGreaterThan(0)
    // the mock's audit: every 7th row's source farming, every 11th's suspicious
    const farming = await listPlatformUsageRecords({ ...window24(), audit_verdict: 'farming', page_size: 100 })
    const suspicious = await listPlatformUsageRecords({ ...window24(), audit_verdict: 'suspicious', page_size: 100 })
    const flagged = await listPlatformUsageRecords({ ...window24(), audit_verdict: 'flagged', page_size: 100 })
    expect(farming.items.length).toBeGreaterThan(0)
    expect(suspicious.items.length).toBeGreaterThan(0)
    expect(farming.items.every((r) => r.id % 7 === 0)).toBe(true)
    expect(suspicious.items.every((r) => r.id % 11 === 0 && r.id % 7 !== 0)).toBe(true)
    // either (one page of each: the lists run longer than a page)
    expect(flagged.items.every((r) => r.id % 7 === 0 || r.id % 11 === 0)).toBe(true)
    expect(flagged.items.some((r) => r.id % 7 === 0) && flagged.items.some((r) => r.id % 7 !== 0)).toBe(true)
    await expect(listPlatformUsageRecords({ ...window24(), audit_verdict: 'legit' as never })).rejects.toMatchObject({ status: 400 })
  })

  it('a team administrator is refused', async () => {
    page = await openUsage('alice@gatex.dev', '/usage')
    await expect(listPlatformUsageRecords(window24())).rejects.toMatchObject({ status: 403 })
  })
})

describe('错误请求 · 全平台 (the ops error log)', () => {
  it('lists the failed requests of the last 24 hours and opens the ops detail', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => errorCalls().length === 1 && !!$('[data-test=error-detail]'))
    const p = errorCalls()[0].params as Record<string, unknown>
    expect(p).toMatchObject({ view: 'all', page: 1, page_size: 20, sort_by: 'created_at', sort_order: 'desc' })
    expect(Date.parse(String(p.end_time)) - Date.parse(String(p.start_time))).toBe(24 * 3600 * 1000)
    expect(calls()).toHaveLength(0)
    click($('[data-test=error-detail]'))
    await waitFor(() => page.get(/^\/admin\/ops\/request-errors\/\d+$/).length === 1)
  })

  it('filters apply on 搜索', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => errorCalls().length === 1)
    await pick('errors-status', '429')
    setInput(field('errors-q') as HTMLInputElement, 'slow')
    expect(errorCalls()).toHaveLength(1)
    await search()
    await waitFor(() => errorCalls().length === 2)
    expect(errorCalls()[1].params).toMatchObject({ status_codes: '429', q: 'slow', page: 1 })
    // the applied filters are in the URL, and a deep link brings them back
    expect(page.router.currentRoute.value.query).toMatchObject({ tab: 'errors', status: '429', q: 'slow' })
    cleanup()
    page.cap.stop()
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors&status=502&phase=upstream&owner=provider&view=errors&q=x')
    await waitFor(() => errorCalls().length === 1)
    expect(errorCalls()[0].params).toMatchObject({ status_codes: '502', phase: 'upstream', error_owner: 'provider', view: 'errors', q: 'x' })
    cleanup()
    page.cap.stop()
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors&view=excluded')
    await waitFor(() => errorCalls().length === 1)
    expect(errorCalls()[0].params).toMatchObject({ view: 'excluded' })
    cleanup()
    page.cap.stop()
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors&view=all')
    await waitFor(() => errorCalls().length === 1)
    expect(errorCalls()[0].params).toMatchObject({ view: 'all' })
  })

  it('switching 范围 filters between 全部, 计入 SLA and 不计入 SLA', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => errorCalls().length === 1 && $$('[data-test=error-detail]').length === 6)
    expect(field('errors-view').textContent).toContain('全部')
    await pick('errors-view', '计入 SLA')
    await search()
    await waitFor(() => errorCalls().length === 2 && field('errors-table').getAttribute('aria-busy') === 'false')
    expect(errorCalls()[1].params).toMatchObject({ view: 'errors', page: 1 })
    expect(page.router.currentRoute.value.query).toMatchObject({ tab: 'errors', view: 'errors' })
    expect($$('[data-test=error-detail]')).toHaveLength(5)
    await pick('errors-view', '不计入 SLA')
    await search()
    await waitFor(() => errorCalls().length === 3 && field('errors-table').getAttribute('aria-busy') === 'false')
    expect(errorCalls()[2].params).toMatchObject({ view: 'excluded', page: 1 })
    expect(page.router.currentRoute.value.query).toMatchObject({ tab: 'errors', view: 'excluded' })
    expect($$('[data-test=error-detail]')).toHaveLength(1)
    await pick('errors-view', '全部')
    await search()
    await waitFor(() => errorCalls().length === 4 && field('errors-table').getAttribute('aria-busy') === 'false')
    expect(errorCalls()[3].params).toMatchObject({ view: 'all', page: 1 })
    expect(page.router.currentRoute.value.query).not.toHaveProperty('view')
    expect($$('[data-test=error-detail]')).toHaveLength(6)
  })

  it('one user (found by name or e-mail) and one API key narrow the list; picking a user starts its keys afresh', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => errorCalls().length === 1 && !!$('[data-test=error-detail]'))
    // 用户 and API Key come right after the keyword
    const where = $$('[data-test=errors-filter] [data-field]').map((e) => e.getAttribute('data-field'))
    expect(where).toEqual(['time', 'q', 'user', 'key', 'status', 'phase', 'owner', 'group', 'view'])
    expect(field('errors-user').textContent).toContain('全部用户')
    expect(field('errors-key').textContent).toContain('全部 API Key')
    // anyone's keys while no user is picked
    await waitFor(() => keySearches().length > 0)
    expect(keySearches()[0].params).not.toHaveProperty('user_id')

    expect(await typeIn('errors-user', 'Alice', (l) => l.length === 2 && l.every((x) => x.includes('alice@')))).toEqual(['Alice · alice@gatex.dev（rd）', 'Alice · alice@gatex.dev（platform）'])
    await choose('errors-user', 'Alice · alice@gatex.dev（rd）')
    await waitFor(() => keySearches().some((c) => (c.params as Record<string, unknown>).user_id === 1002))
    expect(errorCalls()).toHaveLength(1)
    await search()
    await waitFor(() => errorCalls().length === 2 && field('errors-table').getAttribute('aria-busy') === 'false')
    expect(errorCalls()[1].params).toMatchObject({ user_id: 1002, page: 1 })
    expect(errorCalls()[1].params).not.toHaveProperty('api_key_id')
    expect(page.router.currentRoute.value.query).toMatchObject({ tab: 'errors', user: '1002' })
    // all three of alice's failures (two SLA rows on key 7001, one business-limited 429 on key 7002)
    expect($$('[data-test=error-detail]')).toHaveLength(3)
    expect($$('[data-test=ops-who]').every((e) => e.textContent!.includes('Alice'))).toBe(true)

    // one of her keys
    click(field('errors-key').querySelector('.select-trigger'))
    await waitFor(() => optionsOf('errors-key').length > 0)
    const key = optionsOf('errors-key')[0].textContent!.trim()
    await choose('errors-key', key)
    await search()
    await waitFor(() => errorCalls().length === 3)
    const keyId = (errorCalls()[2].params as Record<string, unknown>).api_key_id
    expect(typeof keyId).toBe('number')
    expect(errorCalls()[2].params).toMatchObject({ user_id: 1002 })
    expect(page.router.currentRoute.value.query).toMatchObject({ user: '1002', key: String(keyId) })
    expect(field('errors-key').textContent).toContain(key)

    // another user drops the key (the one picked stays offered on top while another is searched for)
    expect(await typeIn('errors-user', 'bob', (l) => l.some((x) => x.includes('bob@')))).toEqual(['Alice · alice@gatex.dev（rd）', 'Bob · bob@gatex.dev（platform）'])
    await choose('errors-user', 'Bob · bob@gatex.dev（platform）')
    expect(field('errors-key').textContent).toContain('全部 API Key')
    await search()
    await waitFor(() => errorCalls().length === 4)
    expect(errorCalls()[3].params).toMatchObject({ user_id: 1004 })
    expect(errorCalls()[3].params).not.toHaveProperty('api_key_id')
  })

  it('a link with a user and a key opens on them; 重置 clears both', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors&user=1002&key=7001')
    await waitFor(() => errorCalls().length === 1 && !!$('[data-test=error-detail]'))
    expect(errorCalls()[0].params).toMatchObject({ user_id: 1002, api_key_id: 7001 })
    expect($$('[data-test=error-detail]')).toHaveLength(2)
    // names not seen yet: by id
    expect(field('errors-user').textContent).toContain('上游用户 #1002')
    expect(field('errors-key').textContent).toContain('密钥 #7001')
    click($('[data-test=qf-reset]'))
    await waitFor(() => errorCalls().length === 2)
    expect(errorCalls()[1].params).not.toHaveProperty('user_id')
    expect(errorCalls()[1].params).not.toHaveProperty('api_key_id')
    expect(page.router.currentRoute.value.query).not.toHaveProperty('user')
    expect(page.router.currentRoute.value.query).not.toHaveProperty('key')
  })

  it('the error type is on hover, the group in its own column (no second lines)', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => !!$('[data-test=error-detail]'))
    const heads = $$('[data-test=errors-table] thead th').map((th) => th.textContent!.trim())
    expect(heads.slice(3, 8)).toEqual(['客户端状态码', '上游状态码', '上游账号', '分组', '阶段'])
    // the type used to sit under the phase in monospace
    expect($$('[data-test=errors-table] tbody .font-mono')).toHaveLength(0)
    expect($$('[data-test=error-phase]').some((e) => /^错误类型：/.test(e.getAttribute('title') ?? ''))).toBe(true)
  })

  it('a row shows the status the client got and, beside it, what the upstream answered', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => !!$('[data-test=error-detail]'))
    // the mock's newest request: the gateway answered 502 after the upstream said 400
    expect($$('[data-test=error-client-status]')[0].textContent!.trim()).toBe('502')
    expect($$('[data-test=error-upstream-status]')[0].textContent!.trim()).toBe('400')
  })

  it('a reload (like paging) keeps the window of the query; an inverted or too long window is not sent', async () => {
    const t0 = lastMsOfSecond()
    freezeDate(t0)
    try {
      // (the mock log has a single page: the retry of a failed load takes the same path as a page change)
      page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors', 0, () =>
        setMockFault({ method: 'GET', path: '/admin/ops/request-errors', status: 500, times: 1, body: { code: 500, message: 'boom' } })
      )
      await waitFor(() => !!$('[data-test=list-error]'))
      const p1 = errorCalls()[0].params as Record<string, unknown>
      expect(Date.parse(String(p1.end_time))).toBe(Math.floor(t0 / 1000) * 1000 + 1000)
      vi.setSystemTime(t0 + 90_000)
      click($('[data-test=list-error] button'))
      await waitFor(() => errorCalls().length === 2 && !!$('[data-test=error-detail]'))
      expect(errorCalls()[1].params).toMatchObject({ start_time: p1.start_time, end_time: p1.end_time })
      // 搜索 resolves it again
      await search()
      await waitFor(() => errorCalls().length === 3)
      expect(Date.parse(String((errorCalls()[2].params as Record<string, unknown>).end_time))).toBe(Math.floor((t0 + 90_000) / 1000) * 1000 + 1000)
    } finally {
      vi.useRealTimers()
    }
    cleanup()
    page.cap.stop()
    page = await openUsage('admin@gatex.dev', `/usage/all?tab=errors&time_from=2026-01-01T00:00:00&time_to=2026-11-01T00:00:00`)
    await waitFor(() => !!$('[data-test=list-error]'))
    expect(errorCalls()).toHaveLength(0)
    expect($('[data-test=list-error]')!.textContent).toContain('93')
  })

  it('ops monitoring switched off: the page says so instead of a table', async () => {
    page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors', 0, () =>
      setMockFault({ method: 'GET', path: '/admin/ops/request-errors', status: 404, body: { code: 404, message: 'Ops monitoring is disabled', reason: 'OPS_DISABLED' } })
    )
    await waitFor(() => !!$('[data-test=errors-disabled]'))
    expect($('[data-test=errors-disabled]')!.textContent).toContain('运维监控未开启')
    expect($('[data-test=errors-table]')).toBeNull()
  })
})

describe('pure helpers', () => {
  it('countVisible fits fields at their narrowest, at least one', () => {
    const fs = [{ span: 2 as const }, {}, {}, {}, {}]
    // 1200 - 150 - 8 = 1042 available: 408, +208, +208, +208 = 1032 fits; a fifth (1240) does not
    expect(countVisible(fs, 1200, 150)).toBe(4)
    expect(countVisible(fs, 1200, 170)).toBe(3)
    expect(countVisible(fs, 300, 150)).toBe(1)
    expect(countVisible([], 300, 150)).toBe(0)
  })

  it('at 1440×900 the row holds the time, 请求 ID, 响应 ID and API Key next to the actions and 导出', () => {
    // measured in Chrome at 1440: the row is 1160 px; 导出 CSV (and 取消导出 in its place) is 112 wide + its 8 px
    // margin + the 8 px gap, so the fields and the actions share 1032 (zone + actions + gap); the actions (重置,
    // 更多筛选, 搜索) take 148
    const fields = Array.from({ length: 20 }, () => ({}))
    expect(countVisible(fields, 1032, 148)).toBe(4)
    // with the time as a double track it was three: API Key went under 更多筛选
    expect(countVisible([{ span: 2 as const }, ...fields.slice(1)], 1032, 148)).toBe(3)
  })

  it('the default columns are AIStack\'s; each scope drops only the columns it has no data for', () => {
    const shown = (keys?: UsageColumnKey[]) => {
      const s = defaultSettings(keys)
      return s.order.filter((k) => !s.hidden.includes(k))
    }
    const AISTACK = ['time', 'request', 'response', 'key', 'model', 'account', 'package', 'billing', 'user', 'team', 'ip', 'status', 'stream', 'latency', 'tokens', 'cost', 'actions']
    expect(shown()).toEqual(AISTACK)
    expect(shown(SCOPE_COLUMNS.all)).toEqual(AISTACK)
    // a team administrator is not shown the serving account; the own list names no person, team or serving account
    expect(shown(SCOPE_COLUMNS.team)).toEqual(AISTACK.filter((k) => k !== 'account'))
    expect(shown(SCOPE_COLUMNS.mine)).toEqual(AISTACK.filter((k) => !['account', 'user', 'team'].includes(k)))
    // AIStack's widths (its table scrolls sideways rather than squeezing them)
    expect(AISTACK.map((k) => defaultWidth(k as UsageColumnKey))).toEqual([156, 196, 196, 116, 216, 156, 116, 76, 116, 136, 156, 66, 76, 176, 216, 116, 64])
    expect(Object.values(COLUMNS_STORAGE_KEYS)).toEqual(['gatex.usage.platform.columns.v4', 'gatex.usage.team.columns.v2', 'gatex.usage.mine.columns.v2'])
  })

  it('the output rate leaves the first-token wait out: output tokens over (duration − first token); none without a first token, for an image call, another request type, no output or no time past the first token', () => {
    const base = { output_tokens: 450, duration_ms: 12_000, first_token_ms: 2_000, image_count: 0, image_output_tokens: 0, billing_mode: 'token', request_type: 'stream' }
    // 450 tokens in the 10 s after the first token, not in the 12 s of the whole call
    expect(outputRate(base)).toBe(45)
    expect(outputRateLabel(base)).toBe('45.0 tok/s')
    expect(outputRateLabel({ ...base, output_tokens: 1000, duration_ms: 3500, first_token_ms: 500 })).toBe('333.3 tok/s')
    expect(outputRateCsv(base)).toBe('45.0')
    expect(outputRateLabel({ ...base, request_type: 'ws_v2' })).toBe('45.0 tok/s')
    for (const gone of [
      { first_token_ms: null },
      { first_token_ms: 0 },
      { request_type: 'sync', first_token_ms: null },
      { first_token_ms: 12_000 },
      { first_token_ms: 13_000 },
      { image_count: 1 },
      { image_output_tokens: 5 },
      { billing_mode: 'image' },
      { request_type: 'embeddings' },
      { output_tokens: 0 },
      { output_tokens: NaN },
      { duration_ms: 0 },
      { duration_ms: null }
    ]) {
      expect(outputRateLabel({ ...base, ...gone } as typeof base)).toBe('—')
      expect(outputRateCsv({ ...base, ...gone } as typeof base)).toBe('')
    }
  })

  it('durations read as upstream\'s table writes them: ms under a second, seconds with two decimals under a minute, then minutes and hours', () => {
    expect([null, undefined, 0, 850, 999, 1000, 1250, 59_999, 60_000, 125_000, 3_599_000, 3_600_000, 3_780_000].map(formatDuration)).toEqual(['-', '-', '0ms', '850ms', '999ms', '1.00s', '1.25s', '60.00s', '1m 0s', '2m 5s', '59m 59s', '1h 0m', '1h 3m'])
  })

  it('the severity of the first token (10 / 30 / 60 s) and of the total time (1 / 3 / 5 min), at and around each edge', () => {
    expect([0, 9_999, 10_000, 29_999, 30_000, 59_999, 60_000, 600_000].map(firstTokenSeverity)).toEqual(['good', 'good', 'warn', 'warn', 'slow', 'slow', 'critical', 'critical'])
    expect([0, 59_999, 60_000, 179_999, 180_000, 299_999, 300_000].map(durationSeverity)).toEqual(['good', 'good', 'warn', 'warn', 'slow', 'slow', 'critical'])
  })

  it('AIStack\'s cell formats', () => {
    expect(traceId('client:9f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b')).toBe('9f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b')
    expect(traceId('local:abc')).toBe('local:abc')
    expect(traceId(null)).toBe('')
    // AIStack: — for any value not there
    expect([latencyLabel(8291), latencyLabel(9050.4), latencyLabel(0), latencyLabel(null), latencyLabel(undefined), latencyLabel(NaN)]).toEqual(['8291ms', '9050ms', '0ms', '—', '—', '—'])
    expect([memberLabel({ display_name: '王五', email: 'w@x' }), memberLabel({ display_name: '', email: 'w@x' }), memberLabel({ display_name: '', email: '' }), memberLabel(null)]).toEqual(['王五', 'w@x', '—', '—'])
    const r = { billing_type: 0, group_id: 4, group: { id: 4, name: 'Claude 订阅' } } as unknown as UsageRecord
    expect([packageLabel(r), billingTypeLabel(r)]).toEqual(['按量计费', '余额计费'])
    const sub = { ...r, billing_type: 1 } as UsageRecord
    expect([packageLabel(sub), billingTypeLabel(sub)]).toEqual(['Claude 订阅', '订阅计费'])
    expect(packageLabel({ ...sub, group: null } as UsageRecord)).toBe('#4')
    expect(packageLabel({ ...sub, group: null, group_id: null } as UsageRecord)).toBe('—')
    expect(billingTypeLabel({ ...r, billing_type: 9 } as UsageRecord)).toBe('—')
  })

  it('stored column settings are made whole', () => {
    expect(sanitise(null)).toEqual(defaultSettings())
    const s = sanitise({ order: ['actions', 'ip', 'bogus', 'time'], hidden: ['time', 'kind'], widths: { model: 9999, nope: 3, team: 10 } })
    expect(s.order[0]).toBe('time')
    expect(s.order[s.order.length - 1]).toBe('actions')
    expect(s.order[1]).toBe('ip')
    expect(s.hidden).toEqual(['kind'])
    expect(s.widths).toEqual({ model: 640, team: 56 })
    expect(moved(s.order, 'time', 5)).toBe(s.order)
    expect(moved(defaultSettings().order, 'user', 0)[1]).toBe('user')
  })

  it('the window of an open range is the last 24 hours; only a start runs to now (inclusive of its second)', () => {
    const now = new Date('2026-11-26T12:00:00.500Z')
    const w = effectiveInstants({ from: '', to: '' }, now)
    expect(w.to.getTime()).toBe(Date.parse('2026-11-26T12:00:01Z'))
    expect(w.to.getTime() - w.from.getTime()).toBe(86400000)
    const exact = effectiveInstants({ from: '', to: '' }, new Date('2026-11-26T12:00:00.000Z'))
    expect(exact.to.getTime()).toBe(Date.parse('2026-11-26T12:00:01Z'))
    const s = effectiveInstants({ from: '2026-11-25T00:00:00', to: '' }, now)
    expect(s.from.getTime()).toBe(parseWallSeconds('2026-11-25T00:00:00')!.getTime())
    expect(s.to.getTime()).toBe(Date.parse('2026-11-26T12:00:01Z'))
    const atNowEnd = effectiveInstants({ from: wallSeconds(new Date(Date.parse('2026-11-26T12:00:01Z'))), to: '' }, now)
    expect(atNowEnd.to.getTime() - atNowEnd.from.getTime()).toBe(86400000)
    expect(parseWallSeconds('2026-02-30T00:00:00')).toBeNull()
    // a chosen end is inclusive to the second: sent one second later
    const e = effectiveInstants({ from: '2026-11-25T00:00:00', to: '2026-11-25T00:00:00' }, now)
    expect(e.to.getTime() - e.from.getTime()).toBe(1000)
  })

  it('a wall time the clocks skip is told apart from a malformed one', () => {
    const tz = process.env.TZ
    process.env.TZ = 'America/New_York'
    try {
      // 2026-03-08: 02:00 → 03:00
      expect(wallProblem('2026-03-08T02:30:00')).toBe('gap')
      expect(wallProblem('2026-03-08T03:30:00')).toBeNull()
      expect(wallProblem('2026-02-30T00:00:00')).toBe('format')
      expect(wallProblem('2026-03-08 02:30:00')).toBe('format')
    } finally {
      process.env.TZ = tz
    }
    expect(badBound(null)).toBe(false)
    expect([badBound(0), badBound(2 ** 40), badBound(-1), badBound(1.5), badBound(2 ** 40 + 1)]).toEqual([false, false, true, true, true])
    // a field with its own limit (the cache hit rate, in percent)
    expect([badBound(0, 100), badBound(100, 100), badBound(101, 100), badBound(99.5, 100)]).toEqual([false, false, true, true])
  })
})

describe('server clock skew resilience (全平台调用明细与错误请求)', () => {
  function installServerTimeRowAdapter(t0: number, skewMs: number) {
    const serverRowAt = new Date(t0 + skewMs).toISOString()
    let sampleRow: Record<string, unknown> | null = null
    http.defaults.adapter = async (config) => {
      const path = String(config.url || '').replace(/^\/api\/v1/, '').split('?')[0]
      const res = await mockAdapter(config)
      if (path === '/gatex/admin/usage-records') {
        const page = (res.data as { data: { items: Array<Record<string, unknown>> } }).data
        if (!sampleRow && page.items.length > 0) sampleRow = { ...page.items[0] }
        const p = (config.params ?? {}) as { start?: string; end?: string }
        const start = Date.parse(String(p.start))
        const end = Date.parse(String(p.end))
        const rowTime = Date.parse(serverRowAt)
        const matched = sampleRow && rowTime >= start && rowTime < end ? [{ ...sampleRow, id: 999999, request_id: 'req_server_skew_latest', created_at: serverRowAt }] : []
        return {
          ...res,
          data: {
            code: 0,
            message: 'success',
            data: { items: matched, next_cursor: '', has_more: false, page_size: 20, total: matched.length }
          }
        }
      }
      if (path === '/gatex/admin/usage-records/summary') {
        const p = (config.params ?? {}) as { start?: string; end?: string }
        const start = Date.parse(String(p.start))
        const end = Date.parse(String(p.end))
        const rowTime = Date.parse(serverRowAt)
        const n = rowTime >= start && rowTime < end ? 1 : 0
        return {
          ...res,
          data: {
            code: 0,
            message: 'success',
            data: { requests: n, total_tokens: n * 100, actual_cost: n * 0.01, average_duration_ms: n ? 50 : null }
          }
        }
      }
      return res
    }
  }

  it('warm session with +61s server clock skew sends shifted window in one pass and renders a row stamped at server time', async () => {
    const t0 = lastMsOfSecond()
    freezeDate(t0)
    try {
      await open('/usage/all', async () => {
        setMockServerClockOffset(61_000)
        installServerTimeRowAdapter(t0, 61_000)
        await http.get('/gatex/team/context')
      })
      await waitFor(() => page.get(/^\/gatex\/admin\/usage-records\/summary$/).length === 1 && tableRows().length === 1)
      expect(calls()).toHaveLength(1)
      const p = last()
      expect(Date.parse(String(p.end))).toBe(Math.floor((t0 + 61_000) / 1000) * 1000 + 1000)
      const sp = page.get(/^\/gatex\/admin\/usage-records\/summary$/)[0].params
      expect(sp).toMatchObject({ start: p.start, end: p.end })
      expect(tableRows()[0].querySelector('[data-test=request-id] [title]')!.getAttribute('title')).toBe('req_server_skew_latest')
    } finally {
      vi.useRealTimers()
    }
  })

  it('cold start with +61s server clock skew re-anchors both list and summary to the exact same synced window, while a closed explicit range does not re-fetch', async () => {
    const t0 = lastMsOfSecond()
    freezeDate(t0)
    try {
      await open('/usage/all', () => {
        resetServerClock()
        setMockServerClockOffset(61_000)
        installServerTimeRowAdapter(t0, 61_000)
      })
      await waitFor(() => calls().length === 2 && page.get(/^\/gatex\/admin\/usage-records\/summary$/).length === 2 && tableRows().length === 1)
      const syncedList = calls()[1].params as Record<string, unknown>
      const syncedSummary = page.get(/^\/gatex\/admin\/usage-records\/summary$/)[1].params as Record<string, unknown>
      expect(Date.parse(String(syncedList.end))).toBe(Math.floor((t0 + 61_000) / 1000) * 1000 + 1000)
      expect(syncedSummary).toMatchObject({ start: syncedList.start, end: syncedList.end })
      expect(tableRows()[0].querySelector('[data-test=request-id] [title]')!.getAttribute('title')).toBe('req_server_skew_latest')
      expect($('[data-test=stat-requests] [data-test=stat-value]')!.textContent!.trim()).toBe('1')

      cleanup()
      page.cap.stop()

      await open('/usage/all?time_from=2026-11-20T08:00:00&time_to=2026-11-21T09:30:15', () => {
        resetServerClock()
        setMockServerClockOffset(61_000)
      })
      expect(calls()).toHaveLength(1)
      expect(last()).toMatchObject({
        start: parseWallSeconds('2026-11-20T08:00:00')!.toISOString(),
        end: new Date(parseWallSeconds('2026-11-21T09:30:15')!.getTime() + 1000).toISOString()
      })
    } finally {
      vi.useRealTimers()
    }
  })

  it('platform errors panel sends end_time shifted by +61s on warm session and re-anchors on cold start', async () => {
    const t0 = lastMsOfSecond()
    freezeDate(t0)
    try {
      page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors', 0, async () => {
        setMockServerClockOffset(61_000)
        await http.get('/gatex/team/context')
      })
      await waitFor(() => errorCalls().length === 1 && !!$('[data-test=error-detail]'))
      expect(Date.parse(String(errorCalls()[0].params.end_time))).toBe(Math.floor((t0 + 61_000) / 1000) * 1000 + 1000)

      cleanup()
      page.cap.stop()

      page = await openUsage('admin@gatex.dev', '/usage/all?tab=errors', 0, () => {
        resetServerClock()
        setMockServerClockOffset(61_000)
      })
      await waitFor(() => errorCalls().length === 2 && !!$('[data-test=error-detail]'))
      expect(Date.parse(String(errorCalls()[1].params.end_time))).toBe(Math.floor((t0 + 61_000) / 1000) * 1000 + 1000)
    } finally {
      vi.useRealTimers()
    }
  })
})
