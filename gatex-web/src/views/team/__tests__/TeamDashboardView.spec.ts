import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { teamUsage } from '@/api/team'
import { getTeamRanking } from '@/api/usageRanking'
import { formatCompact } from '@/components/house'
import { msText } from '@/views/dashboard/dashboardMetrics'
import { readBlob } from '@/views/usage/__tests__/usageHelpers'
import TeamDashboardView from '../TeamDashboardView.vue'
import { $, $$, btn, captureRequests, click, mountView, pickOption, setInput, spyConsole, waitFor } from './helpers'

const text = (sel: string) => $(sel)!.textContent!.replace(/\s+/g, ' ').trim()

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const dayStr = (offset: number) => {
  const d = new Date()
  const t = new Date(d.getFullYear(), d.getMonth(), d.getDate() + offset)
  return `${t.getFullYear()}-${String(t.getMonth() + 1).padStart(2, '0')}-${String(t.getDate()).padStart(2, '0')}`
}
/** The 用量排行 card's rows (the shown dimension's table), its headers, and the text of one column by header. */
const memberRows = () => $$('[data-test=ranking-table] tbody tr.gx-tr')
const cells = (r: Element) => [...r.querySelectorAll('td')].map((c) => c.textContent!.replace(/\s+/g, ' ').trim())
const heads = () => $$('[data-test=ranking-table] thead th').map((th) => th.textContent!.replace(/\s+/g, ' ').trim())
const col = (head: string) => memberRows().map((r) => cells(r)[heads().indexOf(head)])
const rowOf = (email: string) => memberRows().find((r) => r.querySelector('[data-test=ranking-open-user]')!.getAttribute('title') === email)!
const rankReady = () => $('[data-test=usage-ranking]')?.getAttribute('data-state') === 'ready'
/** GET /teams/:id/usage (the totals); the trend, the model split and the ranking are their own requests. */
const calls = () => cap.calls.filter((c) => c.method === 'GET' && /\/teams\/\d+\/usage$/.test(c.url))
const trendCalls = () => cap.calls.filter((c) => c.method === 'GET' && /\/teams\/\d+\/usage\/trend$/.test(c.url))
const modelCalls = () => cap.calls.filter((c) => c.method === 'GET' && /\/teams\/\d+\/usage\/models$/.test(c.url))
const rankCalls = () => cap.calls.filter((c) => c.method === 'GET' && /\/teams\/\d+\/usage\/ranking$/.test(c.url))

async function mount(email: string, index = 0, url = '/team/dashboard', setup?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(TeamDashboardView, '/team/dashboard', email, index, url, setup)
  await waitFor(() => (!!$('[data-test=usage-stats]') && !$('[data-test=usage-stats] .gx-skeleton') && rankReady()) || !!$('[data-test=usage-error]'))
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

describe('TeamDashboardView: trend, model split and top members', () => {
  const pressed = (group: string) => $(`[data-test=${group}] [aria-pressed=true]`)!.textContent!.trim()

  it('asks the trend (by day) and the model split for the same team, range and subtree flag as the totals', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-01&range_to=2026-11-30')
    await waitFor(() => trendCalls().length === 1 && modelCalls().length === 1)
    expect(calls()[0].params).toMatchObject({ start: '2026-11-01', end: '2026-11-30' })
    expect(trendCalls()[0].url).toContain('/teams/2/usage/trend')
    expect(trendCalls()[0].params).toMatchObject({ start: '2026-11-01', end: '2026-11-30', granularity: 'day' })
    expect(trendCalls()[0].params).not.toHaveProperty('subtree')
    expect(modelCalls()[0].url).toContain('/teams/2/usage/models')
    expect(modelCalls()[0].params).toMatchObject({ start: '2026-11-01', end: '2026-11-30' })
    expect(modelCalls()[0].params).not.toHaveProperty('granularity')
    expect(pressed('trend-granularity')).toBe('按天')
    expect(pressed('trend-metric')).toBe('请求数')
  })

  it('draws the trend with a point per bucket and the split with a legend row and a table row per model', async () => {
    await mount('alice@gatex.dev', 0)
    await waitFor(() => $$('[data-test=trend-panel] [data-test=chart-point]').length > 0 && !!$('[data-test=models-table] tbody tr td'))
    expect($$('[data-test=trend-panel] [data-test=chart-point]')).toHaveLength(30) // the last 30 days, zero days included
    expect($('[data-test=trend-panel] svg')!.getAttribute('aria-label')).toBe('用量趋势')
    const legend = $$('[data-test=models-panel] [data-test=chart-legend] li').map((l) => l.textContent!)
    expect(legend).toHaveLength(3)
    expect(legend.join(' ')).toMatch(/gpt-4o/)
    expect(legend.every((l) => /\$\d+\.\d{4} · \d+(\.\d)?%/.test(l))).toBe(true)
    const rows = $$('[data-test=models-table] tbody tr').filter((r) => r.querySelector('td'))
    expect(rows.map((r) => cells(r)[0]).sort()).toEqual(['claude-sonnet-4', 'gemini-2.5-pro', 'gpt-4o'])
    expect($$('[data-test=models-table] thead th').map((th) => th.textContent!.trim())).toEqual(['模型', '请求数', 'Token', '费用'])
    // the split adds up to the totals card
    const m = (s: string) => Number(s.replace(/,/g, ''))
    expect(rows.reduce((s, r) => s + m(cells(r)[1]), 0)).toBe(2 * 57) // alice and dave, 57 mock records each
  })

  it('the metric switch redraws without a request; the granularity switch asks the trend again, and only the trend', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-18&range_to=2026-11-20')
    await waitFor(() => trendCalls().length === 1 && modelCalls().length === 1 && $$('[data-test=chart-point]').length === 3)
    const title = () => $('[data-test=trend-panel] [data-test=chart-point]')!.getAttribute('title')!
    // the line wears the metric's colour of every chart (metricColours.ts): requests navy, tokens blue, cost dark green
    const stroke = () => [...$('[data-test=trend-panel] [data-test=chart-line-path]')!.classList].find((c) => c.startsWith('stroke-'))
    expect(title()).toMatch(/^11-\d{2} · [\d,]+$/)
    expect(stroke()).toBe('stroke-brand-700')
    click($('[data-test=trend-metric] [data-value=total_tokens]'))
    await flushPromises()
    expect(stroke()).toBe('stroke-brand-500')
    click($('[data-test=trend-metric] [data-value=cost]'))
    await flushPromises()
    expect(title()).toMatch(/^11-\d{2} · \$\d+\.\d{4}$/)
    expect(stroke()).toBe('stroke-success-700')
    expect(trendCalls()).toHaveLength(1)

    click($('[data-test=trend-granularity] [data-value=hour]'))
    await waitFor(() => trendCalls().length === 2)
    expect(trendCalls()[1].params).toMatchObject({ start: '2026-11-18', end: '2026-11-20', granularity: 'hour' })
    await waitFor(() => $$('[data-test=chart-point]').length === 72)
    expect($('[data-test=trend-panel] [data-test=chart-point]')!.getAttribute('title')).toMatch(/^11-\d{2} \d{2}:00 · /)
    expect(calls()).toHaveLength(1)
    expect(modelCalls()).toHaveLength(1)
  })

  it('a figure the server leaves out of a bucket (null) is a zero on the chart, as it always was: the line is not broken', async () => {
    const totals = { requests: 3, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }
    const bucket = (start: string, requests: number | null) => ({ ...totals, start, requests })
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-18&range_to=2026-11-20', async () => {
      setMockFault({
        method: 'GET',
        path: '/gatex/team/teams/:id/usage/trend',
        body: { code: 0, message: 'success', data: { granularity: 'day', timezone: 'UTC', start: '2026-11-18', end: '2026-11-20', buckets: [bucket('2026-11-18T00:00:00Z', 2), bucket('2026-11-19T00:00:00Z', null), bucket('2026-11-20T00:00:00Z', 5)], totals } }
      })
    })
    await waitFor(() => $$('[data-test=trend-panel] [data-test=chart-point]').length === 3)
    const titles = $$('[data-test=trend-panel] [data-test=chart-point]').map((p) => p.getAttribute('title')!)
    expect(titles[1]).toMatch(/ · 0$/)
    // one continuous line through the three points
    expect($('[data-test=trend-panel] [data-test=chart-line-path]')!.getAttribute('d')!.match(/M/g)).toHaveLength(1)
  })

  const hour = () => $('[data-test=trend-granularity] [data-value=hour]') as HTMLButtonElement
  const hourReason = () => $('[data-test=trend-granularity] [data-test=segmented-reason]')?.textContent ?? null

  it('按小时 is off for a range over 7 days, with the reason next to it; exactly 7 days is allowed', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-01&range_to=2026-11-20')
    await waitFor(() => trendCalls().length === 1)
    expect(hour().disabled).toBe(true)
    expect(hourReason()).toBe('按小时最多查看 7 天')
    click(hour())
    await flushPromises()
    expect(trendCalls()).toHaveLength(1)
    expect(pressed('trend-granularity')).toBe('按天')
    cleanup()
    cap.stop()

    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-14&range_to=2026-11-20')
    await waitFor(() => trendCalls().length === 1)
    expect(hour().disabled).toBe(false)
    expect(hourReason()).toBeNull()
    cleanup()
    cap.stop()
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-13&range_to=2026-11-20')
    await waitFor(() => trendCalls().length === 1)
    expect(hour().disabled).toBe(true)
    // the default range (30 days) too
    cleanup()
    cap.stop()
    await mount('alice@gatex.dev', 0)
    expect(hour().disabled).toBe(true)
  })

  it('widening the range while 按小时 is on falls back to days: no hourly request for the wide range', async () => {
    const { router } = await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-18&range_to=2026-11-20')
    await waitFor(() => trendCalls().length === 1)
    click(hour())
    await waitFor(() => trendCalls().length === 2 && $$('[data-test=chart-point]').length === 72)
    expect(pressed('trend-granularity')).toBe('按小时')

    await router.push('/team/dashboard?range_from=2026-11-01&range_to=2026-11-20')
    await waitFor(() => $$('[data-test=chart-point]').length === 20)
    expect(pressed('trend-granularity')).toBe('按天')
    expect(hour().disabled).toBe(true)
    const wide = trendCalls().filter((c) => c.params.start === '2026-11-01')
    expect(wide.length).toBeGreaterThan(0)
    expect(wide.every((c) => c.params.granularity === 'day')).toBe(true)
    expect($('[data-test=trend-error]')).toBeNull()
  })

  it('a server refusal of the trend (400 GATEX_HOURLY_RANGE_TOO_LARGE) is shown in the trend panel; the rest of the page stays', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-18&range_to=2026-11-20')
    await waitFor(() => trendCalls().length === 1)
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/trend', status: 400, body: { code: 400, message: 'hourly buckets are limited to a range of 7 days', reason: 'GATEX_HOURLY_RANGE_TOO_LARGE' }, times: 1 })
    click(hour())
    await waitFor(() => !!$('[data-test=trend-error]'))
    expect(trendCalls()[1].params).toMatchObject({ granularity: 'hour' })
    expect($('[data-test=trend-error]')!.textContent).toContain('按小时查看时，时间范围不能超过 7 天')
    expect($('[data-test=usage-error]')).toBeNull()
    expect(memberRows().length).toBeGreaterThan(0)
    click(btn('重试', $('[data-test=trend-error]')!))
    await waitFor(() => !$('[data-test=trend-error]') && $$('[data-test=chart-point]').length === 72)
  })

  it('picker, 含下级 and range reach all three requests', async () => {
    await mount('alice@gatex.dev', 0)
    await waitFor(() => trendCalls().length === 1 && modelCalls().length === 1)
    click($('[data-test=subtree]'))
    await waitFor(() => trendCalls().length === 2 && modelCalls().length === 2 && calls().length === 2)
    for (const c of [calls()[1], trendCalls()[1], modelCalls()[1]]) expect(c.params.subtree).toBe(1)
    await pickOption($$('label').find((l) => l.textContent === '团队')!.getAttribute('for')!, '平台组（platform）')
    await waitFor(() => trendCalls().length === 3 && modelCalls().length === 3 && calls().length === 3)
    for (const c of [calls()[2], trendCalls()[2], modelCalls()[2]]) {
      expect(c.url).toContain('/teams/3/')
      expect(c.params).toMatchObject({ subtree: 1, start: dayStr(-29), end: dayStr(0) })
    }
  })

  it('a failed model split has its own retry', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard', async () =>
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/models', status: 503, body: { code: 503, message: 'x', reason: 'GATEX_USAGE_QUERY_TIMEOUT' }, times: 1 })
    )
    await waitFor(() => !!$('[data-test=models-error]'))
    expect($('[data-test=models-error]')!.textContent).toContain('查询超时，请缩小时间范围或增加筛选条件')
    click(btn('重试', $('[data-test=models-error]')!))
    await waitFor(() => !$('[data-test=models-error]') && $$('[data-test=chart-legend] li').length === 3)
    expect(modelCalls()).toHaveLength(2)
  })

  it('the ten members that used most are a bar each, highest first', async () => {
    await mount('admin@gatex.dev', 0, '/team/dashboard?subtree=1')
    await waitFor(() => !!$('[data-test=top-members] [data-test=chart-bar-item]'))
    const bars = $$('[data-test=top-members] [data-test=chart-bar-item]')
    expect(bars.length).toBeGreaterThan(1)
    expect(bars.length).toBeLessThanOrEqual(10)
    // the highest bar reaches the top tick or ends under it (the axis ends on a round tick above the data)
    expect(parseFloat((bars[0] as HTMLElement).style.height)).toBeGreaterThan(60)
    expect(parseFloat((bars[0] as HTMLElement).style.height)).toBeLessThanOrEqual(100)
    expect($$('[data-test=top-members] [data-test=chart-bar-tick]').length).toBeGreaterThanOrEqual(4)
    const values = bars.map((b) => Number(b.getAttribute('title')!.split(' · $')[1]))
    expect(values).toEqual([...values].sort((a, b) => b - a))
    expect($('[data-test=top-members] h3')!.textContent).toBe('费用最高的成员')
  })

  it('the tabs by role (团队 current here): the platform administrator 全平台 / 团队 / 我的, a team administrator 团队 / 我的; no console link', async () => {
    await mount('admin@gatex.dev', 0)
    const tabs = $$('[data-test=dashboard-tabs] a')
    expect(tabs.map((a) => [a.textContent!.trim(), a.getAttribute('href'), a.getAttribute('aria-current')])).toEqual([
      ['全平台', '/platform/dashboard', null],
      ['团队', '/team/dashboard', 'page'],
      ['我的', '/dashboard', null]
    ])
    expect($$('a[href^="/console/"]')).toHaveLength(0)
    cleanup()
    await mount('alice@gatex.dev', 0)
    expect($$('[data-test=dashboard-tabs] a').map((a) => [a.textContent!.trim(), a.getAttribute('href'), a.getAttribute('aria-current')])).toEqual([
      ['团队', '/team/dashboard', 'page'],
      ['我的', '/dashboard', null]
    ])
    expect($$('a[href^="/console/"]')).toHaveLength(0)
  })
})

describe('TeamDashboardView: totals, members and teams', () => {
  it('defaults to the actor\'s team and the last 30 days (inclusive), shows the four stats and the 用量排行 of the members', async () => {
    const { router } = await mount('alice@gatex.dev', 0)
    expect(calls()).toHaveLength(1)
    expect(calls()[0].url).toContain('/teams/2/usage')
    expect(calls()[0].params).toMatchObject({ start: dayStr(-29), end: dayStr(0) })
    expect(calls()[0].params).not.toHaveProperty('subtree')
    // the ranking: the same team and range, asked the same way as the totals (the same time-zone argument), by total
    // Token, page 1 of 10
    expect(rankCalls()).toHaveLength(1)
    expect(rankCalls()[0].url).toContain('/teams/2/usage/ranking')
    expect(rankCalls()[0].params).toMatchObject({ start: dayStr(-29), end: dayStr(0), dim: 'user', sort_by: 'total_tokens', sort_order: 'desc', page: 1, page_size: 10 })
    expect(rankCalls()[0].params).not.toHaveProperty('subtree')
    expect(rankCalls()[0].params.timezone).toBe(calls()[0].params.timezone)
    const stats = $('[data-test=usage-stats]')!.textContent!
    for (const s of ['请求数', 'Token', '费用', '成员数']) expect(stats).toContain(s)
    expect(rowOf('alice@gatex.dev')).toBeTruthy()
    expect(heads()).toEqual(['#', '成员', '请求数', '输入 Token', '输出 Token', '总 Token', '费用', '最近使用', '首 Token P90', 'TPOT P90'])
    expect(router.currentRoute.value.query).toEqual({}) // defaults are not written to the URL
    expect($('[data-test=usage-teams]')).toBeNull()
  })

  it('the ranking agrees with the totals: every member row of /usage, the same figures; its summary counts them', async () => {
    await mount('admin@gatex.dev', 0, '/team/dashboard?team=3')
    const usage = await teamUsage(3, { start: dayStr(-29), end: dayStr(0) })
    const rank = await getTeamRanking(3, { start: dayStr(-29), end: dayStr(0), page_size: 100 })
    expect(rank.items.map((r) => r.member_id).sort()).toEqual(usage.by_member.map((m) => m.member_id).sort())
    for (const m of usage.by_member) {
      const r = rank.items.find((x) => x.member_id === m.member_id)!
      expect([r.requests, r.total_tokens, r.cost]).toEqual([m.requests, m.total_tokens, m.cost])
    }
    expect(rank.totals.requests + rank.unlisted.requests).toBe(usage.requests)
    expect(text('[data-test=usage-ranking]')).toContain(`共 ${rank.all} 人，其中 ${rank.active} 人有用量`)
    // the page shows the server's first ten, by total Token
    expect(col('总 Token')).toEqual(rank.items.slice(0, 10).map((r) => formatCompact(r.total_tokens)))
    expect(col('首 Token P90')).toEqual(rank.items.slice(0, 10).map((r) => msText(r.latency.ttft_p90_ms)))
  })

  it('输入 is all the input (the cache in it), with a header that says so; 缓存命中率 is behind 列设置', async () => {
    const metrics = { requests: 4, input_tokens: 707, output_tokens: 100, cache_creation_tokens: 10, cache_read_tokens: 535296, total_tokens: 536113, cost: 1.5 }
    const real = await getTeamRanking(2, { start: dayStr(-29), end: dayStr(0) })
    const row = { ...real.items[0], ...metrics, email: 'cache@gatex.dev', display_name: 'Cache', cache_hit_rate: 535296 / 536013 }
    await mount('alice@gatex.dev', 0, '/team/dashboard', async () => {
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/ranking', body: { code: 0, message: 'success', data: { ...real, items: [row], total: 1, all: 1, active: 1 } } })
    })
    expect(cells(memberRows()[0])[heads().indexOf('输入 Token')]).toBe(formatCompact(536013))
    expect(col('总 Token')).toEqual([formatCompact(536113)])
    expect($$('[data-test=ranking-table] thead th').find((h) => h.textContent!.trim() === '输入 Token')!.querySelector('[title]')!.getAttribute('title')).toContain('缓存')
    expect(heads()).not.toContain('缓存命中率')
  })

  it('a header asks the server for that order from page 1, largest first; the order is in the address as rank_sort, and nothing else is read again', async () => {
    const { router } = await mount('admin@gatex.dev', 0, '/team/dashboard?team=3')
    click($$('[data-test=ranking-table] thead th').find((x) => x.textContent!.trim() === '输入 Token'))
    await waitFor(() => rankCalls().length === 2)
    expect(rankCalls()[1].params).toMatchObject({ sort_by: 'total_input_tokens', sort_order: 'desc', page: 1 })
    await waitFor(() => router.currentRoute.value.query.rank_sort === 'total_input_tokens')
    expect(router.currentRoute.value.query).toMatchObject({ team: '3', rank_sort: 'total_input_tokens', rank_order: 'desc' })
    await flushPromises()
    expect(calls()).toHaveLength(1)
    expect(trendCalls()).toHaveLength(1)
  })

  it('the order and the dimension come from the address', async () => {
    await mount('admin@gatex.dev', 0, '/team/dashboard?team=3&rank=keys&rank_sort=cost&rank_order=asc')
    expect(rankCalls()[0].params).toMatchObject({ dim: 'key', sort_by: 'cost', sort_order: 'asc' })
    expect(heads().slice(0, 3)).toEqual(['#', 'API Key', '所属成员'])
  })

  it('a member opens 调用明细 (团队) with that member, a key with that key; the team, range and 含下级 go along', async () => {
    const { router } = await mount('admin@gatex.dev', 0, '/team/dashboard?team=3&subtree=1&range_from=2026-11-01&range_to=2026-11-30')
    const first = await getTeamRanking(3, { start: '2026-11-01', end: '2026-11-30', subtree: true })
    click($$('[data-test=ranking-open-user]')[0])
    await waitFor(() => router.currentRoute.value.path === '/usage/team')
    expect(router.currentRoute.value.query).toEqual({ team: '3', subtree: '1', range_from: '2026-11-01', range_to: '2026-11-30', member: String(first.items[0].member_id) })
    cleanup()
    cap.stop()
    const keys = await mount('admin@gatex.dev', 0, '/team/dashboard?team=3&rank=keys')
    const k = await getTeamRanking(3, { start: dayStr(-29), end: dayStr(0), dim: 'key' })
    click($$('[data-test=ranking-open-key]')[0])
    await waitFor(() => keys.router.currentRoute.value.path === '/usage/team')
    expect(keys.router.currentRoute.value.query).toMatchObject({ team: '3', member: String(k.items[0].member_id), key: String(k.items[0].key_id) })
  })

  it('a zero-cost row with requests shows ONE short hint; no hint otherwise', async () => {
    await mount('admin@gatex.dev', 0, '/team/dashboard?team=3')
    expect($$('[data-test=zero-cost-hint]')).toHaveLength(1)
    expect($('[data-test=zero-cost-hint]')!.textContent).toBe('费用只统计已计费的记录，请求数和 Token 统计全部记录。')
    cleanup()
    await mount('alice@gatex.dev', 0)
    expect($('[data-test=zero-cost-hint]')).toBeNull()
  })

  it('removed (not yet purged) members stay listed with a status tag; only purged rows form the one unlisted bucket', async () => {
    await mount('admin@gatex.dev', 0, '/team/dashboard?team=3')
    const all = await getTeamRanking(3, { start: dayStr(-29), end: dayStr(0), page_size: 100 })
    expect(all.items.some((r) => r.email === 'frank@gatex.dev' && r.member_status === 'removed')).toBe(true)
    expect(all.items.some((r) => r.email === 'gone@gatex.dev')).toBe(false)
    const asked = rankCalls().length
    setInput($('[data-test=ranking-search] input') as HTMLInputElement, 'frank')
    await waitFor(() => rankCalls().length === asked + 1 && rankReady() && memberRows().length === 1)
    expect(rowOf('frank@gatex.dev').querySelector('[data-test=member-status]')!.textContent).toBe('已移除')
    const bucket = $('[data-test=usage-unlisted]')!.textContent!.replace(/\s+/g, ' ')
    expect(bucket).toContain('已移除成员')
    expect(bucket).toMatch(/请求数 [\d,]+ · Token [\d,]+ · 费用 \$[\d.]+/)
    cleanup()
    await mount('alice@gatex.dev', 0)
    expect($('[data-test=usage-unlisted]')).toBeNull()
  })

  it('含下级 adds the team column and the per-team table (own cost and cost with descendants), and is mirrored in the URL', async () => {
    const { router } = await mount('alice@gatex.dev', 0)
    click($('[data-test=subtree]'))
    await waitFor(() => !!$('[data-test=usage-teams]'))
    expect(calls().at(-1)!.params.subtree).toBe(1)
    await waitFor(() => router.currentRoute.value.query.subtree === '1')
    await waitFor(() => rankCalls().length === 2 && rankReady())
    expect(rankCalls()[1].params.subtree).toBe(1)
    expect(heads()).toContain('团队')
    const teamRows = $$('[data-test=usage-teams] tbody tr').filter((r) => r.querySelector('td'))
    expect(teamRows.map((r) => cells(r)[0])).toEqual(['研发中心', '平台组'])
    const own = Number(cells(teamRows[0])[3].replace('$', ''))
    const sub = Number(cells(teamRows[0])[4].replace('$', ''))
    expect(sub).toBeGreaterThan(own)
  })

  it('搜索 and 重置 read the totals and the ranking again, even with the filters as they were', async () => {
    await mount('alice@gatex.dev', 0)
    click(btn('搜索'))
    await waitFor(() => calls().length === 2 && rankCalls().length === 2)
    click($('[data-test=qf-reset]'))
    await waitFor(() => calls().length === 3 && rankCalls().length === 3)
  })

  it('the card\'s order survives the list\'s own writes (含下级, the team), and the card follows an address that drops it', async () => {
    const { router } = await mount('admin@gatex.dev', 0, '/team/dashboard?team=3')
    click($$('[data-test=ranking-table] thead th').find((x) => x.textContent!.trim() === '费用'))
    await waitFor(() => router.currentRoute.value.query.rank_sort === 'cost')
    await waitFor(() => rankReady())
    click($('[data-test=subtree]'))
    await waitFor(() => router.currentRoute.value.query.subtree === '1')
    expect(router.currentRoute.value.query).toMatchObject({ team: '3', subtree: '1', rank_sort: 'cost', rank_order: 'desc' })
    // the new filters read the ranking again, in the same order
    await waitFor(() => rankCalls().at(-1)!.params.subtree === 1)
    expect(rankCalls().at(-1)!.params).toMatchObject({ sort_by: 'cost', sort_order: 'desc', page: 1 })
    await waitFor(() => rankReady())
    // a link to the bare page (the 团队 tab): the card goes back to its default order and reads it
    const asked = rankCalls().length
    await router.replace({ path: '/team/dashboard', query: { team: '3', subtree: '1' } })
    await waitFor(() => rankCalls().length === asked + 1)
    expect(rankCalls().at(-1)!.params).toMatchObject({ sort_by: 'total_tokens', sort_order: 'desc' })
    expect(calls().length).toBeGreaterThan(0)
  })

  it('a team picked reads the ranking of that team; the card stays while the totals fail', async () => {
    await mount('alice@gatex.dev', 0)
    await pickOption($$('label').find((l) => l.textContent === '团队')!.getAttribute('for')!, '平台组（platform）')
    await waitFor(() => rankCalls().length === 2)
    expect(rankCalls()[1].url).toContain('/teams/3/usage/ranking')
    expect(rankCalls()[1].params).toMatchObject({ page: 1 })
    cleanup()
    cap.stop()
    await mount('alice@gatex.dev', 0, '/team/dashboard', async () => setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=usage-error]')).toBeTruthy()
    await waitFor(() => rankReady() && memberRows().length > 0)
  })

  it('enforces the 93-day maximum for a deep link: inline message, no request', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-01-01&range_to=2026-11-21')
    await waitFor(() => !!$('[data-test=usage-error]'))
    expect($('[data-test=usage-error]')!.textContent).toContain('时间范围不能超过 93 天')
    expect(calls()).toHaveLength(0)
    cleanup()
    // exactly 93 inclusive days is allowed, 94 is not
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-08-20&range_to=2026-11-20')
    expect(calls()).toHaveLength(1)
    cleanup()
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-08-19&range_to=2026-11-20')
    await waitFor(() => !!$('[data-test=usage-error]'))
  })

  it('an inverted range is refused; a malformed one falls back to the default', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=2026-11-20&range_to=2026-11-01')
    // the codec drops an inverted pair, so the default (30 days) is used
    expect(calls()[0].params).toMatchObject({ start: dayStr(-29), end: dayStr(0) })
    cleanup()
    await mount('alice@gatex.dev', 0, '/team/dashboard?range_from=yesterday&range_to=2026-13-40')
    expect(calls()[0].params).toMatchObject({ start: dayStr(-29), end: dayStr(0) })
  })

  it('the team picker changes the team and refetches; a team outside the scope is a 404 error state with retry', async () => {
    const { router } = await mount('alice@gatex.dev', 0)
    await pickOption($$('label').find((l) => l.textContent === '团队')!.getAttribute('for')!, '平台组（platform）')
    await waitFor(() => calls().length === 2)
    expect(calls()[1].url).toContain('/teams/3/usage')
    await waitFor(() => router.currentRoute.value.query.team === '3')
    cleanup()
    await mount('alice@gatex.dev', 1, '/team/dashboard?team=4')
    await waitFor(() => !!$('[data-test=usage-error]'))
    expect($('[data-test=usage-error]')!.textContent).toContain('对象不存在，或不在你的管理范围内')
  })

  it('a failed request shows the inline error with retry and recovers', async () => {
    await mount('alice@gatex.dev', 0, '/team/dashboard', async () =>
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage', status: 500, body: { code: 500, message: 'x', reason: 'INTERNAL_ERROR' }, times: 1 })
    )
    await waitFor(() => !!$('[data-test=usage-error]'))
    expect(useToast().toasts.value).toHaveLength(0)
    click(btn('重试', $('[data-test=usage-error]')!))
    await waitFor(() => memberRows().length > 0 && !$('[data-test=usage-error]'))
  })
})

describe('TeamDashboardView: 用量排行 CSV export', () => {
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
  afterEach(() => {
    vi.restoreAllMocks()
  })
  const lines = async () => (await readBlob(blobs[0])).replace(/^\u{feff}/u, '').trim().split('\r\n')
  const range = `range_from=${dayStr(-29)}&range_to=${dayStr(0)}`

  it('reads every row in one page in the card\'s order and writes them, with the removed members as a last line', async () => {
    await mount('admin@gatex.dev', 0, `/team/dashboard?team=3&${range}`)
    click($$('[data-test=ranking-table] thead th').find((x) => x.textContent!.trim() === '费用'))
    await waitFor(() => rankCalls().at(-1)!.params.sort_by === 'cost' && rankReady())
    const asked = rankCalls().length
    click($('[data-test=ranking-export]'))
    await waitFor(() => blobs.length === 1)
    expect(rankCalls()).toHaveLength(asked + 1)
    expect(rankCalls().at(-1)!.url).toContain('/teams/3/usage/ranking')
    expect(rankCalls().at(-1)!.params).toMatchObject({ page: 1, page_size: 5000, sort_by: 'cost', sort_order: 'desc', start: dayStr(-29), end: dayStr(0) })
    expect(names[0]).toBe(`用量排行-用户-platform-${dayStr(-29)}至${dayStr(0)}.csv`)
    const rank = await getTeamRanking(3, { start: dayStr(-29), end: dayStr(0), sort_by: 'cost', page_size: 5000 })
    const l = await lines()
    expect(l[0].startsWith('排名,成员,邮箱,成员状态,团队,团队编码,请求数,总输入 Token')).toBe(true)
    expect(l).toHaveLength(rank.items.length + 2)
    expect(l.slice(1, -1).map((x) => x.split(',')[2])).toEqual(rank.items.map((r) => r.email))
    expect(l.at(-1)!.startsWith(',已移除成员,')).toBe(true)
    expect(useToast().toasts.value.map((x) => x.message)).toContain(`已导出 ${rank.items.length} 行`)
  })

  it('a search leaves the removed members out (their line ignores the search); the key dimension writes keys', async () => {
    await mount('admin@gatex.dev', 0, `/team/dashboard?team=3&${range}&rank=keys`)
    const asked = rankCalls().length
    setInput($('[data-test=ranking-search] input') as HTMLInputElement, 'gatex.dev')
    await waitFor(() => rankCalls().length === asked + 1 && rankReady())
    expect(memberRows().length).toBeGreaterThan(0)
    click($('[data-test=ranking-export]'))
    await waitFor(() => blobs.length === 1)
    expect(rankCalls().at(-1)!.params).toMatchObject({ dim: 'key', q: 'gatex.dev', page_size: 5000 })
    expect(names[0]).toBe(`用量排行-API Key-platform-${dayStr(-29)}至${dayStr(0)}.csv`)
    const l = await lines()
    expect(l[0].startsWith('排名,Key 名称,Key,Key 状态,成员,邮箱')).toBe(true)
    expect(l.length).toBeGreaterThan(1)
    expect(l.slice(1).every((x) => x.includes('@gatex.dev'))).toBe(true)
    expect(l.some((x) => x.includes('已移除成员'))).toBe(false)
  })

  it('a 429 is waited out (said in the card) and the read asked again', async () => {
    await mount('admin@gatex.dev', 0, `/team/dashboard?team=3&${range}`)
    const asked = rankCalls().length
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/ranking', status: 429, headers: { 'retry-after': '1' }, body: { code: 429, message: 'slow down' }, times: 1 })
    click($('[data-test=ranking-export]'))
    await waitFor(() => $('[data-test=ranking-export-progress]')?.textContent?.includes('1 秒后重试') === true)
    expect($('[data-test=ranking-export-cancel]')).toBeTruthy()
    await waitFor(() => blobs.length === 1, 5000)
    expect(rankCalls()).toHaveLength(asked + 2)
    expect($('[data-test=ranking-export-progress]')).toBeNull()
  })

  it('取消导出 then 导出 again: one file, of the second export', async () => {
    await mount('admin@gatex.dev', 0, `/team/dashboard?team=3&${range}`)
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/ranking', delayMs: 600, times: 1 })
    click($('[data-test=ranking-export]'))
    await waitFor(() => !!$('[data-test=ranking-export-cancel]'))
    click($('[data-test=ranking-export-cancel]'))
    await waitFor(() => !!$('[data-test=ranking-export]'))
    expect(useToast().toasts.value.map((x) => x.message)).toContain('导出已取消')
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/ranking', delayMs: 300, times: 1 })
    click($('[data-test=ranking-export]'))
    await waitFor(() => !!$('[data-test=ranking-export-progress]'))
    await waitFor(() => blobs.length === 1)
    await new Promise((r) => setTimeout(r, 700))
    expect(blobs).toHaveLength(1)
    expect(rankCalls().at(-1)!.params).toMatchObject({ page_size: 5000 })
  })

  it('a file cut at the cap says so under the filters, until the card changes', async () => {
    await mount('admin@gatex.dev', 0, `/team/dashboard?team=3&${range}`)
    const real = await getTeamRanking(3, { start: dayStr(-29), end: dayStr(0), page_size: 5000 })
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/ranking', body: { code: 0, message: 'success', data: { ...real, total: 6000 } }, times: 1 })
    click($('[data-test=ranking-export]'))
    await waitFor(() => blobs.length === 1)
    expect($('[data-test=ranking-export-note]')!.textContent).toBe(`共 6,000 行，文件只含按当前排序的前 ${real.items.length} 行。`)
    click($$('[data-test=ranking-table] thead th').find((x) => x.textContent!.trim() === '费用'))
    await waitFor(() => !$('[data-test=ranking-export-note]'))
  })

  it('a failed export says why and writes no file; the card stays as it was', async () => {
    await mount('admin@gatex.dev', 0, `/team/dashboard?team=3&${range}`)
    const shown = memberRows().length
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/ranking', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=ranking-export]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.message === '导出失败：boom'))
    expect(blobs).toHaveLength(0)
    expect(memberRows()).toHaveLength(shown)
    expect($('[data-test=ranking-export]')).toBeTruthy()
  })

  it('a change of the filters while it reads cancels it: no file of the old filters', async () => {
    await mount('admin@gatex.dev', 0, `/team/dashboard?team=3&${range}`)
    setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage/ranking', delayMs: 600, times: 1 })
    click($('[data-test=ranking-export]'))
    await waitFor(() => !!$('[data-test=ranking-export-progress]'))
    click($('[data-test=subtree]'))
    await waitFor(() => !$('[data-test=ranking-export-progress]') && rankReady())
    await new Promise((r) => setTimeout(r, 800))
    expect(blobs).toHaveLength(0)
    expect(useToast().toasts.value.map((x) => x.message)).toContain('导出已取消')
    expect($('[data-test=ranking-export]')).toBeTruthy()
  })
})
