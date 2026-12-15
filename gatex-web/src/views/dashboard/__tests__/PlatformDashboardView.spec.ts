import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { getLatencySummary, getLatencyTrend, getModelStats, getTaskApps, getTaskBreakdown, getTaskStats } from '@/api/dashboardAdmin'
import { getPlatformRanking } from '@/api/usageRanking'
import { getPlatformTrend } from '@/api/adminDashboard'
import { setMockFault } from '@/api/mock'
import { formatCompact, formatNumber } from '@/components/house'
import { formatArrowDelta, periodOverPercentChange } from '../dashboardCompare'
import { msText, rateOfTpot, rateText, tpotText } from '../dashboardMetrics'
import { mockServerZone } from '@/api/mock/zone'
import { wallToMs } from '@/utils/zoned'
import { localInput } from '../dashboardRange'
import { onWall } from './wallParams'
import { readBlob } from '@/views/usage/__tests__/usageHelpers'
import PlatformDashboardView from '../PlatformDashboardView.vue'
import { $, $$, btn, captureRequests, click, mountView, pickOption, pickSegment, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const up = (name: string) => cap.where('GET', `/admin/dashboard/${name}`).filter((c) => !c.url.includes('/gatex/'))
/** The reads of one endpoint (exactly: tasks is not tasks/apps). */
const gx = (name: string) =>
  cap
    .where('GET', `/gatex/admin/dashboard/${name}`)
    .filter((c) => c.url.split('?')[0].endsWith(`/gatex/admin/dashboard/${name}`))
    .map(onWall)
const DAY = '/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=hour'
const text = (sel: string) => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
/** The granularity the switch shows as picked. */
const granularity = () => text('[data-test=dash-granularity] button[aria-pressed=true]')
const chartTitle = (box: string, label: string) => $$(`[data-test=${box}] [data-test=chart-hover]`).find((e) => e.getAttribute('title')!.startsWith(label))?.getAttribute('title') ?? ''
const compact = (n: number) => (n >= 1000 ? `${(Math.round(n / 100) / 10).toString().replace(/\.0$/, '')}K` : String(Math.round(n)))
const WIN = { start_time: '2026-11-20T00:00', end_time: '2026-11-21T00:00' }
/** The day before WIN: what the range cards are compared with (read by the same two reads). */
const PREV = { start_time: '2026-11-19T00:00', end_time: '2026-11-20T00:00' }
/** The reads of the page's own window only. */
const gxw = (name: string, win: { start_time: string; end_time: string } = WIN) => gx(name).filter((c) => c.params.start_time === win.start_time && c.params.end_time === win.end_time)
/** A native date-time field: the value, then `change` (the browser fires it once the value is whole). Applied after a pause. */
const typeField = (el: HTMLInputElement | null, v: string) => {
  setInput(el, v)
  el!.dispatchEvent(new Event('change', { bubbles: true }))
}
/** The value, and the field left: applied at once. */
const setField = (el: HTMLInputElement | null, v: string) => {
  typeField(el, v)
  el!.dispatchEvent(new FocusEvent('blur'))
}

/** Every block has answered: nothing is reading (the refresh button is not busy) and the data blocks show. */
const ready = async () => {
  await waitFor(() => !!$('[data-test=dash-refresh]') && !$('[data-test=dash-refresh]')!.hasAttribute('aria-busy') && rankReady())
  await flushPromises()
}
/** The ranking has answered (or failed). */
const rankReady = () => !!$('[data-test=usage-ranking]') && $('[data-test=usage-ranking]')!.getAttribute('data-state') !== 'loading'
/** The ranking's rows, and the text of one column of them (by header). */
/** (Both dimensions keep a table; the shown one is `ranking-table`.) */
const rankRows = () => $$('[data-test=ranking-table] tbody tr.gx-tr')
const rankHeads = () => $$('[data-test=ranking-table] thead th').map((h) => h.textContent!.replace(/\s+/g, ' ').trim())
const rankCol = (head: string) => {
  const i = rankHeads().indexOf(head)
  return rankRows().map((r) => r.children[i]!.textContent!.replace(/\s+/g, ' ').trim())
}
const sortHead = (head: string) => click($$('[data-test=ranking-table] thead th').find((h) => h.textContent!.trim() === head))

async function mount(url = DAY, setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(PlatformDashboardView, '/platform/dashboard', 'admin@gatex.dev', 0, url, async () => setup?.())
  await ready()
  return r
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('PlatformDashboardView: what is asked, and of whom', () => {
  it('one window, two readings: GateX takes it to the minute, upstream takes the day; the system cards are read once', async () => {
    await mount()
    expect(up('stats')).toHaveLength(1)
    expect(up('trend')).toHaveLength(1)
    expect(up('trend')[0].params).toMatchObject({ start_date: '2026-11-20', end_date: '2026-11-20', granularity: 'hour' })
    // the model split and the latency summary are read twice: the window, and the one before it for the comparison
    expect(gx('models')).toHaveLength(2)
    expect(gxw('models')).toHaveLength(1)
    expect(gxw('models', PREV)).toHaveLength(1)
    expect(gx('latency-summary')).toHaveLength(2)
    expect(gxw('latency-summary')[0].params).toMatchObject(WIN)
    expect(gxw('latency-summary', PREV)).toHaveLength(1)
    // everything else is the window alone
    expect(gx('latency-trend')).toHaveLength(1)
    expect(gx('latency-trend')[0].params).toMatchObject({ ...WIN, granularity: 'hour' })
    expect(gx('ranking')).toHaveLength(1)
    expect(gx('ranking')[0].params).toMatchObject({ ...WIN, dim: 'user', sort_by: 'total_tokens', sort_order: 'desc', page: 1, page_size: 10 })
    expect(up('models')).toHaveLength(0)
    expect(cap.calls.some((c) => c.url.includes('start_date') && c.url.includes('/gatex/'))).toBe(false)
  })

  it('the figures of the window are the model split summed: the card total is the models\' total Token (to the minute)', async () => {
    await mount('/platform/dashboard?start=2026-11-20T15:30&end=2026-11-21T15:30&granularity=hour')
    const rows = await getModelStats({ start_time: '2026-11-20T15:30', end_time: '2026-11-21T15:30' })
    const total = rows.reduce((s, m) => s + m.total_tokens, 0)
    const requests = rows.reduce((s, m) => s + m.requests, 0)
    // from 15:30 the 15:20 requests of the first day are out: 3 slots of the second day, 5 requests each
    expect(requests).toBe(15)
    expect(text('[data-test=dash-requests]')).toBe('15')
    expect(text('[data-test=dash-total]')).toBe(compact(total))
    // and no trend is summed: upstream answers whole days
    expect(up('trend')[0].params).toMatchObject({ start_date: '2026-11-20', end_date: '2026-11-21' })
  })

  it('the usage strip splits 总 Token and 请求总数 into equal cells, with the breakdown below 总 Token and no 合计 row', async () => {
    await mount()
    const rows = await getModelStats(WIN)
    const s = (k: 'input_tokens' | 'output_tokens' | 'cache_read_tokens' | 'cache_creation_tokens' | 'total_tokens' | 'requests') => rows.reduce((a, m) => a + m[k], 0)
    const tokenCard = '[data-test=dash-card-tokens]'
    const reqCard = '[data-test=dash-card-requests]'
    expect(text(`${tokenCard} [data-test=dash-total]`)).toBe(compact(s('total_tokens')))
    expect(text(`${reqCard} [data-test=dash-requests]`)).toBe(formatNumber(s('requests')))
    expect($(`${tokenCard} [data-test=dash-requests]`)).toBeNull()
    expect($(`${reqCard} [data-test=dash-total]`)).toBeNull()
    // 总 Token and 请求总数 are sibling equal cells inside the unified strip; breakdown sits under 总 Token
    expect($(tokenCard)!.parentElement).toBe($(reqCard)!.parentElement)
    expect($(`${tokenCard} [data-test=dash-total]`)!.className).toContain('gx-kpi-value')
    expect($(`${reqCard} [data-test=dash-requests]`)!.className).toContain('gx-kpi-value')
    const totalInput = s('input_tokens') + s('cache_read_tokens') + s('cache_creation_tokens')
    expect($$('[data-test=dash-token-parts] > span').filter((e) => e.getAttribute('aria-hidden') !== 'true').map((e) => e.textContent)).toEqual([`输入 ${compact(totalInput)}`, `输出 ${compact(s('output_tokens'))}`])
    expect(totalInput).toBeGreaterThan(s('input_tokens'))
    expect(totalInput + s('output_tokens')).toBe(s('total_tokens'))
    expect(text(tokenCard)).not.toContain('合计')
    expect(text(tokenCard)).not.toContain('含缓存')
    expect(text(`${tokenCard} [data-test=stat-title]`)).toContain('总 Token')
    expect(text(`${reqCard} [data-test=stat-title]`)).toContain('请求总数')
  })

  it('the ISL / OSL cell omits rate and percentile table; the performance card pairs TTFT, TPOT, and output rate (1000 / average TPOT)', async () => {
    await mount()
    const islCard = '[data-test=dash-card-isl]'
    expect($(`${islCard} [data-test=percentile-grid]`)).toBeNull()
    expect($(`${islCard} [data-test=pct-rate]`)).toBeNull()
    expect($(`${islCard} [data-test=dash-rate-avg]`)).toBeNull()
    expect($(`${islCard} [data-test=dash-sequence]`)).not.toBeNull()
    const summary = await getLatencySummary(WIN)
    expect(summary.tpot.avg_ms).toBeGreaterThan(0)
    expect(text('[data-test=dash-card-latency] [data-test=dash-rate-avg]')).toBe(`${rateText(rateOfTpot(summary.tpot.avg_ms))}Token/s`)
    expect(text('[data-test=dash-card-latency] [data-test=dash-ttft-avg]')).toBe(msText(summary.ttft.avg_ms))
    expect(text('[data-test=dash-card-latency] [data-test=dash-tpot-avg]')).toBe(tpotText(summary.tpot.avg_ms))
    // and the pair reads back: the rate shown is 1000 / the TPOT shown
    const shown = Number(/^([\d.]+)ms$/.exec(text('[data-test=dash-card-latency] [data-test=dash-tpot-avg]'))![1])
    expect(rateText(1000 / shown)).toBe(rateText(rateOfTpot(summary.tpot.avg_ms)))
  })

  it('the performance card: a Token/s row under TPOT, 1000 / TPOT for P50, P90 and P95; the average rate is of the same statistic', async () => {
    await mount()
    const summary = await getLatencySummary(WIN)
    const rows = $$('[data-test=dash-card-latency] [data-test=percentile-grid] tbody tr').map((tr) => [...tr.querySelectorAll('td')].map((td) => td.textContent!.trim()))
    const rowOf = (label: string) => rows.find((r) => r[0] === label)!
    expect(rows.map((r) => r[0])).toEqual(['TTFT', 'TPOT', 'Token/s', '请求耗时'])
    expect(rowOf('TPOT')).toEqual(['TPOT', tpotText(summary.tpot.p50_ms), tpotText(summary.tpot.p90_ms), tpotText(summary.tpot.p95_ms)])
    expect(rowOf('Token/s')).toEqual(['Token/s', rateText(rateOfTpot(summary.tpot.p50_ms)), rateText(rateOfTpot(summary.tpot.p90_ms)), rateText(rateOfTpot(summary.tpot.p95_ms))])
    // every pair reads back as it is written: 1000 / the TPOT shown is the rate shown
    const tpots = rowOf('TPOT').slice(1).map((s) => Number(s.replace('ms', '')))
    expect(rowOf('Token/s').slice(1)).toEqual(tpots.map((v) => rateText(1000 / v)))
    expect(text('[data-test=dash-card-latency]')).not.toContain('P99')
  })

  it('a TPOT that is null or 0 gives no rate: dashes, never Infinity or 0', async () => {
    const body = (tpot: Record<string, number | null>) => ({
      code: 0,
      message: 'success',
      data: {
        ttft: { sample_count: 3, avg_ms: 300, p50_ms: 300, p90_ms: 400, p95_ms: 500, p99_ms: 600 },
        tpot,
        duration: { sample_count: 3, avg_ms: 900, p50_ms: 900, p90_ms: 950, p95_ms: 990, p99_ms: 999 },
        tokens_per_second: { sample_count: 3, avg: 77, p50: 77, p90: 70, p95: 60, p99: 50 }
      }
    })
    // samples, but TPOT 0 (and one column null): dashes
    await mount(DAY, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/latency-summary', body: body({ sample_count: 3, avg_ms: 0, p50_ms: 0, p90_ms: null, p95_ms: 25 }) }))
    expect(text('[data-test=dash-rate-avg]')).toBe('—')
    const rows = $$('[data-test=dash-card-latency] [data-test=percentile-grid] tbody tr').map((tr) => [...tr.querySelectorAll('td')].map((td) => td.textContent!.trim()))
    expect(rows.find((r) => r[0] === 'Token/s')).toEqual(['Token/s', '—', '—', '40.0'])
    expect(text('[data-test=dash-card-latency]')).not.toMatch(/Infinity|NaN/)
    expect(text('[data-test=dash-card-isl]')).not.toMatch(/Infinity|NaN/)
    // the server's own tokens_per_second is not what is shown
    expect(text('[data-test=dash-card-latency]')).not.toContain('77')
  })

  it('no TPOT sample at all: no Token/s row, the average rate is a dash and the card says there is no stream', async () => {
    const none = { sample_count: 0, avg_ms: null, p50_ms: null, p90_ms: null, p95_ms: null, p99_ms: null }
    await mount(DAY, () =>
      setMockFault({
        method: 'GET',
        path: '/gatex/admin/dashboard/latency-summary',
        body: { code: 0, message: 'success', data: { ttft: { ...none, sample_count: 2, avg_ms: 300, p50_ms: 300, p90_ms: 300, p95_ms: 300 }, tpot: none, duration: none, tokens_per_second: { sample_count: 0, avg: null, p50: null, p90: null, p95: null, p99: null } } }
      })
    )
    expect(text('[data-test=dash-rate-avg]')).toBe('—')
    expect($('[data-test=dash-rate-none]')).not.toBeNull()
    expect($('[data-test=pct-rate]')).toBeNull()
  })

  it('a drill-down is asked for the window the page is on: a rolling one stays rolling (range=24h), a fixed one is named', async () => {
    const { router } = await mount('/platform/dashboard?range=24h')
    click($$('[data-test=dash-model-link]')[0])
    await waitFor(() => router.currentRoute.value.path === '/platform/dashboard/models')
    expect(router.currentRoute.value.query.range).toBe('24h')
    expect(router.currentRoute.value.query.start).toBeUndefined()
    cleanup()
    cap.stop()
    // a quick range is named too: it is computed again from the clock when the drill-down opens
    const today = await mount('/platform/dashboard?range=7d&granularity=day')
    click($$('[data-test=dash-model-link]')[0])
    await waitFor(() => today.router.currentRoute.value.path === '/platform/dashboard/models')
    expect(today.router.currentRoute.value.query.range).toBe('7d')
    expect(today.router.currentRoute.value.query.start).toBeUndefined()
    cleanup()
    cap.stop()
    const fixed = await mount()
    click($$('[data-test=ranking-open-user]')[0])
    await waitFor(() => fixed.router.currentRoute.value.path.startsWith('/platform/dashboard/users/'))
    expect(fixed.router.currentRoute.value.query.range).toBeUndefined()
    expect(fixed.router.currentRoute.value.query.start).toBe('2026-11-20T00:00')
  })

  it('a window that does not end at midnight counts only its own minutes, not the hours around them', async () => {
    await mount('/platform/dashboard?start=2026-11-20T14:30&end=2026-11-21T14:30&granularity=hour')
    // the 15:20 of the first day and the 09:20 and 10:20 of the second
    expect(text('[data-test=dash-requests]')).toBe('15')
  })

  it('no window in the address: today so far (AIStack opens on 今日), 今日 pressed, named in the address; by the hour, even in the first hours of the day', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      vi.setSystemTime(wallToMs(2026, 11, 20, 10, 0, mockServerZone()))
      const { router } = await mount('/platform/dashboard')
      expect(router.currentRoute.value.query).toEqual({ range: 'today', granularity: 'hour' })
      expect($('[data-test=dash-presets] [aria-pressed=true]')!.textContent!.trim()).toBe('今日')
      const a = gx('latency-summary')[0].params
      expect(String(a.start_time)).toMatch(/T00:00$/)
      expect(Date.parse(String(a.end_time)) - Date.parse(String(a.start_time))).toBeGreaterThanOrEqual(60_000)
      cleanup()
      cap.stop()
      // at 05:00 today is five hours, and still by the hour (upstream's trend; GateX's usage trend is for minutes)
      vi.setSystemTime(wallToMs(2026, 11, 20, 5, 0, mockServerZone()))
      const early = await mount('/platform/dashboard')
      expect(early.router.currentRoute.value.query).toEqual({ range: 'today', granularity: 'hour' })
      expect(up('trend').map((c) => c.params.granularity)).toEqual(['hour'])
      expect(gx('usage-trend')).toHaveLength(0)
      expect(gx('latency-trend')[0].params.granularity).toBe('hour')
    } finally {
      vi.useRealTimers()
    }
  })

  it('range=24h is the rolling last 24 hours, nothing pressed; reloading range=today reads up to now, not a frozen end', async () => {
    const { router } = await mount('/platform/dashboard?range=24h')
    expect(router.currentRoute.value.query).toEqual({ range: '24h', granularity: 'hour' })
    expect($$('[data-test=dash-presets] [aria-pressed=true]')).toHaveLength(0)
    const a = gx('latency-summary')[0].params
    expect(Date.parse(String(a.end_time)) - Date.parse(String(a.start_time))).toBe(86400000)
    // and its comparison is always 较上期, even when it happens to start at midnight
    expect(text('[data-test=dash-base-requests]')).toMatch(/^较上期 /)
    expect(text('[data-test=dash-cmp-requests]')).toMatch(/^([↑↓] \d+\.\d%|0\.0%|-)$/)
  })

  it('every dashboard read names the dashboard\'s zone (the server\'s), not only the browser\'s', async () => {
    await mount()
    const zone = String(gx('models')[0].params.timezone)
    expect(zone.length).toBeGreaterThan(0)
    // (the system cards' read has no parameters of its own, and carries the browser's zone like any other GET)
    for (const c of cap.calls.filter((x) => /\/admin\/dashboard\/(trend|models|latency|ranking)/.test(x.url))) expect(c.params.timezone, c.url).toBe(zone)
  })

  it('refresh reads every block again (the system cards too), and moves a rolling window', async () => {
    await mount('/platform/dashboard?range=24h')
    click($('[data-test=dash-refresh]'))
    // the model split and the summary: the window and the comparison, twice each
    await waitFor(() => up('stats').length === 2 && gx('ranking').length >= 2 && gx('models').length >= 3 && up('trend').length === 2 && gx('latency-summary').length >= 3)
    await ready()
    expect(gx('ranking').map((c) => c.params.end_time)).toHaveLength(2)
  })

  it('a fixed window is read again as it is; its comparison lies in the past and is kept (not asked on every refresh)', async () => {
    await mount()
    click($('[data-test=dash-refresh]'))
    await waitFor(() => gx('latency-summary').length === 3 && up('stats').length === 2 && up('trend').length === 2 && gx('latency-trend').length === 2)
    await ready()
    expect(gxw('latency-summary')).toHaveLength(2)
    expect(gxw('latency-summary', PREV)).toHaveLength(1)
    expect(gxw('models')).toHaveLength(2)
    expect(gxw('models', PREV)).toHaveLength(1)
    expect(text('[data-test=dash-base-requests]')).toMatch(/^较上期|较前一日/)
  })

  it('refreshing "today" moves its end to the new now (and its comparison with it)', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      const t = new Date('2026-11-20T10:00:00Z').getTime()
      vi.setSystemTime(t)
      const at = (ms: number) => localInput(new Date(ms))
      const { router } = await mount('/platform/dashboard?granularity=hour')
      await waitFor(() => gx('latency-summary').some((c) => c.params.end_time === at(t)))
      await ready()
      expect(($('[data-test=dash-presets] [data-value=today]') as HTMLElement).getAttribute('aria-pressed')).toBe('true')
      vi.setSystemTime(t + 3 * 3_600_000)
      click($('[data-test=dash-refresh]'))
      await waitFor(() => gx('latency-summary').some((c) => c.params.end_time === at(t + 3 * 3_600_000)))
      await ready()
      // it stays named in the address (reloading it reads up to then-now), and stays pressed
      expect(router.currentRoute.value.query.range).toBe('today')
      expect(($('[data-test=dash-presets] [data-value=today]') as HTMLElement).getAttribute('aria-pressed')).toBe('true')
    } finally {
      vi.useRealTimers()
    }
  })

  it('by day reads the chart by day; the figures are the same model split, read once', async () => {
    await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=day')
    expect(up('trend').map((c) => c.params.granularity)).toEqual(['day'])
    expect(gxw('models')).toHaveLength(1)
    expect(gx('latency-trend')[0].params.granularity).toBe('day')
  })

  it('a window over 7 days is read by day only: by hour is disabled with its reason, an address asking for hours falls back', async () => {
    const { router } = await mount('/platform/dashboard?start=2026-10-01T00:00&end=2026-10-31T00:00&granularity=hour')
    expect(up('trend').map((c) => c.params.granularity)).toEqual(['day'])
    expect(granularity()).toBe('按天')
    expect($('[data-test=dash-granularity-box]')!.getAttribute('title')).toContain('按小时最多查看 7 天')
    expect(($$('[data-test=dash-granularity] button').find((o) => o.textContent!.includes('按小时')) as HTMLButtonElement).disabled).toBe(true)
    expect(router.currentRoute.value.query.granularity).toBe('day')
    expect(gx('latency-trend')[0].params.granularity).toBe('day')
  })
})

describe('PlatformDashboardView: the filters', () => {
  it('the window is two instants to the hour: picking one applies it at once, every block asks again (the window and its comparison), the address follows', async () => {
    const { router } = await mount()
    expect(($('[data-test=dash-start]') as HTMLInputElement).value).toBe('2026-11-20T00:00')
    expect(($('[data-test=dash-end]') as HTMLInputElement).value).toBe('2026-11-21T00:00')
    expect($('[data-test=dash-start]')!.getAttribute('step')).toBe('3600')
    setField($('[data-test=dash-start]') as HTMLInputElement, '2026-11-18T00:00')
    await waitFor(() => gx('latency-summary').length === 4)
    await ready()
    const win = { start_time: '2026-11-18T00:00', end_time: '2026-11-21T00:00' }
    expect(gxw('latency-summary', win)).toHaveLength(1)
    expect(gxw('models', win)).toHaveLength(1)
    // three days: the comparison is the three days before
    expect(gxw('latency-summary', { start_time: '2026-11-15T00:00', end_time: '2026-11-18T00:00' })).toHaveLength(1)
    expect(up('trend')[1].params).toMatchObject({ start_date: '2026-11-18', end_date: '2026-11-20' })
    expect(up('stats')).toHaveLength(1)
    expect(router.currentRoute.value.query).toMatchObject({ start: '2026-11-18T00:00', end: '2026-11-21T00:00' })
  })

  it('a few hours picked by hand: the end on its hour, read by the minute (a window of another kind opens with its default), the address keeps the hours', async () => {
    const { router } = await mount()
    // a minute typed into the end is dropped: the picker offers whole hours
    setField($('[data-test=dash-start]') as HTMLInputElement, '2026-11-20T09:00')
    await waitFor(() => router.currentRoute.value.query.start === '2026-11-20T09:00')
    setField($('[data-test=dash-end]') as HTMLInputElement, '2026-11-20T12:40')
    await waitFor(() => router.currentRoute.value.query.end === '2026-11-20T12:00')
    await ready()
    expect(router.currentRoute.value.query).toMatchObject({ start: '2026-11-20T09:00', end: '2026-11-20T12:00', granularity: 'minute' })
    expect(($('[data-test=dash-end]') as HTMLInputElement).value).toBe('2026-11-20T12:00')
    const win = { start_time: '2026-11-20T09:00', end_time: '2026-11-20T12:00' }
    expect(gx('usage-trend').at(-1)!.params).toMatchObject({ ...win, granularity: 'minute' })
    expect(gx('latency-trend').at(-1)!.params).toMatchObject({ ...win, granularity: 'minute' })
    // three hours, the same length straight before as the comparison
    expect(gxw('latency-summary', { start_time: '2026-11-20T06:00', end_time: '2026-11-20T09:00' })).toHaveLength(1)
    // the minutes of the window: 180 on the axis, `HH:mm` (one day), the mock's 09:20 and 10:20 rows in theirs
    expect(text('[data-test=dash-token-trend] [data-test=chart-x-ticks]')).toContain('09:00')
    expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(180)
    expect(chartTitle('dash-token-trend', '09:20 ·')).toMatch(/^09:20 · 输入 [1-9]/)
    expect(chartTitle('dash-token-trend', '09:21 ·')).toMatch(/^09:21 · 输入 0/)
    // the total-token and TTFT chart reads the same rows: the same 180 minutes, `HH:mm`
    expect($$('[data-test=dash-token-ttft-trend] [data-test=chart-hover]')).toHaveLength(180)
    expect(chartTitle('dash-token-ttft-trend', '09:20 ·')).toMatch(/^09:20 · 总 Token [1-9].* · 平均 TTFT \d/)
    expect(chartTitle('dash-token-ttft-trend', '09:21 ·')).toMatch(/^09:21 · 总 Token 0 · 平均 TTFT -/)
    // the arrow moves three hours back
    click($('[data-test=dash-prev]'))
    await waitFor(() => router.currentRoute.value.query.start === '2026-11-20T06:00')
    expect(router.currentRoute.value.query).toMatchObject({ end: '2026-11-20T09:00', granularity: 'minute' })
  })

  it('typing a date a part at a time reads once, a moment after the last part; Enter applies at once', async () => {
    const { router } = await mount()
    const start = $('[data-test=dash-start]') as HTMLInputElement
    const reads = gx('latency-summary').length
    // the day, then the hour, then the day again: each a whole value with its own change
    typeField(start, '2026-11-10T00:00')
    typeField(start, '2026-11-10T06:00')
    typeField(start, '2026-11-18T06:00')
    await flushPromises()
    expect(router.currentRoute.value.query.start).toBe('2026-11-20T00:00')
    expect(gx('latency-summary')).toHaveLength(reads)
    await waitFor(() => router.currentRoute.value.query.start === '2026-11-18T06:00')
    await ready()
    // one round: the window and its comparison, nothing for the parts typed before
    expect(gx('latency-summary')).toHaveLength(reads + 2)
    expect(gx('latency-summary').some((c) => String(c.params.start_time).startsWith('2026-11-10'))).toBe(false)
    // Enter does not wait
    typeField(start, '2026-11-19T00:00')
    start.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await flushPromises()
    expect(router.currentRoute.value.query.start).toBe('2026-11-19T00:00')
  })

  it('a minute typed into the hour the window already has changes nothing, and the field shows the window again', async () => {
    const { router } = await mount()
    const start = $('[data-test=dash-start]') as HTMLInputElement
    const end = $('[data-test=dash-end]') as HTMLInputElement
    const reads = gx('latency-summary').length
    setField(start, '2026-11-20T00:40')
    await flushPromises()
    expect(start.value).toBe('2026-11-20T00:00')
    setField(end, '2026-11-21T00:25')
    await flushPromises()
    expect(end.value).toBe('2026-11-21T00:00')
    expect($('[data-test=dash-range-error]')).toBeNull()
    expect(gx('latency-summary')).toHaveLength(reads)
    expect(router.currentRoute.value.query).toMatchObject({ start: '2026-11-20T00:00', end: '2026-11-21T00:00' })
  })

  it('a window from an address keeps its minutes until another is picked; the fields show them', async () => {
    await mount('/platform/dashboard?start=2026-11-19T08:15&end=2026-11-20T20:45&granularity=hour')
    expect(($('[data-test=dash-start]') as HTMLInputElement).value).toBe('2026-11-19T08:15')
    expect(($('[data-test=dash-end]') as HTMLInputElement).value).toBe('2026-11-20T20:45')
    expect(gxw('latency-summary', { start_time: '2026-11-19T08:15', end_time: '2026-11-20T20:45' })).toHaveLength(1)
    // and its comparison is the same length straight before it
    expect(gxw('latency-summary', { start_time: '2026-11-17T19:45', end_time: '2026-11-19T08:15' })).toHaveLength(1)
  })

  it('an end not after the start, a start later than now, or a window over 93 days, is refused with its reason and asks nothing', async () => {
    await mount()
    const end = $('[data-test=dash-end]') as HTMLInputElement
    const start = $('[data-test=dash-start]') as HTMLInputElement
    setField(end, '2026-11-18T00:00')
    await flushPromises()
    expect(text('[data-test=dash-range-error]')).toBe('结束时间必须晚于开始时间')
    // the start's own hour: no window either
    setField(end, '2026-11-20T00:30')
    await flushPromises()
    expect(text('[data-test=dash-range-error]')).toBe('结束时间必须晚于开始时间')
    setField(end, '2026-11-21T00:00')
    await flushPromises()
    expect($('[data-test=dash-range-error]')).toBeNull()
    // a start that has not come yet is said as such, whatever the end
    setField(start, '2099-01-01T00:00')
    await flushPromises()
    expect(text('[data-test=dash-range-error]')).toBe('开始时间不能晚于现在')
    setField(start, '2026-01-01T00:00')
    await flushPromises()
    expect(text('[data-test=dash-range-error]')).toBe('时间范围不能超过 93 天')
    expect(gx('latency-summary')).toHaveLength(2)
  })

  it('the quick ranges: the last hour and 6 hours, today, yesterday, the last 7 and 30 days; the one the window is is pressed; none for another window', async () => {
    await mount()
    const presets = () => $$('[data-test=dash-presets] button').map((b) => [b.textContent!.trim(), b.getAttribute('aria-pressed')])
    expect(presets()).toEqual([['近 1 小时', 'false'], ['近 6 小时', 'false'], ['今日', 'false'], ['昨日', 'false'], ['近 7 天', 'false'], ['近 30 天', 'false']])
    click($('[data-test=dash-presets] [data-value=yesterday]'))
    await waitFor(() => gx('latency-summary').length === 4)
    await ready()
    expect(presets().map((p) => p[1])).toEqual(['false', 'false', 'false', 'true', 'false', 'false'])
    const [cur, prev] = gx('latency-summary').slice(2).map((c) => c.params)
    expect(String(cur.start_time)).toMatch(/T00:00$/)
    expect(String(cur.end_time)).toMatch(/T00:00$/)
    expect(Date.parse(String(cur.end_time)) - Date.parse(String(cur.start_time))).toBe(86400000)
    // the comparison: the day before yesterday, ending where yesterday starts
    expect(prev.end_time).toBe(cur.start_time)
    expect(Date.parse(String(prev.end_time)) - Date.parse(String(prev.start_time))).toBe(86400000)
    click($('[data-test=dash-presets] [data-value=last7d]'))
    await waitFor(() => gx('latency-summary').length === 6)
    await ready()
    expect(presets().map((p) => p[1])).toEqual(['false', 'false', 'false', 'false', 'true', 'false'])
    // a typed start makes it none
    setField($('[data-test=dash-start]') as HTMLInputElement, '2026-11-18T00:00')
    await waitFor(() => gx('latency-summary').length === 8)
    expect(presets().map((p) => p[1])).toEqual(['false', 'false', 'false', 'false', 'false', 'false'])
  })

  it('the last hour and 6 hours roll: named range=1h / 6h, read by the minute to now, compared with the hours straight before; refresh moves them', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      const t = wallToMs(2026, 11, 20, 10, 37, mockServerZone())
      vi.setSystemTime(t)
      const at = (ms: number) => localInput(new Date(ms))
      const { router } = await mount()
      click($('[data-test=dash-presets] [data-value=last1h]'))
      await waitFor(() => router.currentRoute.value.query.range === '1h')
      await ready()
      expect(router.currentRoute.value.query).toEqual({ range: '1h', granularity: 'minute' })
      expect(($('[data-test=dash-presets] [data-value=last1h]') as HTMLElement).getAttribute('aria-pressed')).toBe('true')
      const win = { start_time: at(t - 3_600_000), end_time: at(t) }
      expect(gx('usage-trend').at(-1)!.params).toMatchObject({ ...win, granularity: 'minute' })
      expect(gxw('latency-summary', { start_time: at(t - 2 * 3_600_000), end_time: at(t - 3_600_000) })).toHaveLength(1)
      // 60 minutes on the axis
      expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(60)
      click($('[data-test=dash-presets] [data-value=last6h]'))
      await waitFor(() => router.currentRoute.value.query.range === '6h')
      await ready()
      expect(router.currentRoute.value.query.granularity).toBe('minute')
      expect(gx('usage-trend').at(-1)!.params).toMatchObject({ start_time: at(t - 6 * 3_600_000), end_time: at(t) })
      // five minutes later a refresh reads the last six hours up to then
      vi.setSystemTime(t + 5 * 60_000)
      click($('[data-test=dash-refresh]'))
      await waitFor(() => gx('usage-trend').some((c) => c.params.end_time === at(t + 5 * 60_000)))
      expect(gx('usage-trend').at(-1)!.params.start_time).toBe(at(t + 5 * 60_000 - 6 * 3_600_000))
      expect(router.currentRoute.value.query.range).toBe('6h')
    } finally {
      vi.useRealTimers()
    }
  })

  it('the arrows move the window one period: back is the comparison already read (asked again nothing), on is the period after; the latest period has no way on', async () => {
    const { router } = await mount()
    click($('[data-test=dash-prev]'))
    await waitFor(() => gxw('models', { start_time: '2026-11-18T00:00', end_time: '2026-11-19T00:00' }).length === 1)
    await ready()
    expect(router.currentRoute.value.query).toMatchObject({ start: '2026-11-19T00:00', end: '2026-11-20T00:00' })
    // 11-19 was the comparison of 11-20: not read again; its own comparison (11-18) is new
    expect(gxw('models', PREV)).toHaveLength(1)
    expect(gxw('latency-summary', PREV)).toHaveLength(1)
    expect(gx('models')).toHaveLength(3)
    expect(gx('latency-summary')).toHaveLength(3)
    click($('[data-test=dash-next]'))
    await waitFor(() => router.currentRoute.value.query.start === '2026-11-20T00:00')
    await ready()
    // back to a window and a comparison both read before: nothing is asked
    expect(gx('models')).toHaveLength(3)
    // today: nothing later
    click($('[data-test=dash-presets] [data-value=today]'))
    await waitFor(() => router.currentRoute.value.query.start !== '2026-11-20T00:00')
    await ready()
    expect(($('[data-test=dash-next]') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=dash-next]')!.getAttribute('aria-label')).toBe('已是最新周期')
    expect(($('[data-test=dash-prev]') as HTMLButtonElement).disabled).toBe(false)
  })

  it('an arrow works out its window from the clock at the click, not from when the window was set', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      const t = new Date('2026-11-20T10:00:00Z').getTime()
      vi.setSystemTime(t)
      const { router } = await mount('/platform/dashboard?range=yesterday&granularity=hour')
      // half an hour later: › from yesterday is today up to NOW (10:30), not up to the 10:00 of the page's last change
      vi.setSystemTime(t + 30 * 60_000)
      click($('[data-test=dash-next]'))
      await waitFor(() => router.currentRoute.value.query.range === undefined && !!router.currentRoute.value.query.start)
      await waitFor(() => gx('latency-summary').some((c) => c.params.end_time === localInput(new Date(t + 30 * 60_000))))
      // (an open window: its address is its start alone)
      expect(router.currentRoute.value.query.end).toBeUndefined()
    } finally {
      vi.useRealTimers()
    }
  })

  it('a quick range opens with its default granularity: the last hour and six by the minute, today and yesterday by the hour, a week or a month by the day; after an arrow no quick range is pressed, even when the window equals one', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      vi.setSystemTime(wallToMs(2026, 11, 20, 10, 0, mockServerZone()))
      const { router } = await mount()
      for (const [key, g] of [
        ['last30d', 'day'],
        ['last1h', 'minute'],
        ['last7d', 'day'],
        ['last6h', 'minute'],
        ['yesterday', 'hour'],
        ['last7d', 'day'],
        ['today', 'hour']
      ]) {
        click($(`[data-test=dash-presets] [data-value=${key}]`))
        await waitFor(() => router.currentRoute.value.query.granularity === g)
        await ready()
      }
      expect($('[data-test=dash-presets] [aria-pressed=true]')!.textContent!.trim()).toBe('今日')
      click($('[data-test=dash-prev]'))
      await waitFor(() => !$('[data-test=dash-presets] [aria-pressed=true]'))
      await ready()
      // (yesterday's window, but reached by the arrow: a custom one)
      expect($$('[data-test=dash-presets] [aria-pressed=true]')).toHaveLength(0)
    } finally {
      vi.useRealTimers()
    }
  })

  it('by the minute only up to 24 hours: disabled with its reason past it, and a window that grows past it falls back to its default', async () => {
    const { router } = await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=minute')
    expect(granularity()).toBe('按分钟')
    expect(gx('usage-trend')[0].params).toMatchObject({ ...WIN, granularity: 'minute' })
    expect(gx('latency-trend')[0].params).toMatchObject({ ...WIN, granularity: 'minute' })
    expect(up('trend')).toHaveLength(0)
    // 1440 minutes: one band reads the pointer instead of a column per minute; the axis is `HH:mm`
    expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(0)
    expect($('[data-test=dash-token-trend] [data-test=chart-hover-band]')).not.toBeNull()
    expect(text('[data-test=dash-token-trend] [data-test=chart-x-ticks]')).toMatch(/^00:00/)
    expect($('[data-test=dash-granularity-box]')!.getAttribute('title')).toBeNull()
    // two days: by the minute is not allowed, the window's default (by the hour) is read, in the same round
    setField($('[data-test=dash-end]') as HTMLInputElement, '2026-11-22T00:00')
    await waitFor(() => router.currentRoute.value.query.end === '2026-11-22T00:00')
    await ready()
    expect(router.currentRoute.value.query.granularity).toBe('hour')
    expect(up('trend').at(-1)!.params).toMatchObject({ start_date: '2026-11-20', end_date: '2026-11-21', granularity: 'hour' })
    expect(gx('usage-trend')).toHaveLength(1)
    expect($('[data-test=dash-granularity-box]')!.getAttribute('title')).toBe('按分钟最多查看 24 小时')
    // the three stay in their places; the one the window does not allow is off (its reason is the title above, and the group's name)
    expect($$('[data-test=dash-granularity] button').map((o) => [o.textContent!.trim(), (o as HTMLButtonElement).disabled])).toEqual([
      ['按分钟', true],
      ['按小时', false],
      ['按天', false]
    ])
    expect($('[data-test=dash-granularity] [role=group]')!.getAttribute('aria-label')).toContain('按分钟最多查看 24 小时')
    // an address asking for minutes over two days falls back to the window's default
    cleanup()
    cap.stop()
    const again = await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-22T00:00&granularity=minute')
    expect(again.router.currentRoute.value.query.granularity).toBe('hour')
    expect(gx('usage-trend')).toHaveLength(0)
  })

  it('the granularity is a switch of three; it re-reads the trends only, and back to a granularity already read asks nothing', async () => {
    const { router } = await mount()
    expect(granularity()).toBe('按小时')
    await pickSegment('dash-granularity','按天')
    await waitFor(() => up('trend').length === 2 && gx('latency-trend').length === 2)
    await ready()
    expect(gx('latency-summary')).toHaveLength(2)
    expect(gx('models')).toHaveLength(2)
    expect(gx('ranking')).toHaveLength(1)
    expect(router.currentRoute.value.query.granularity).toBe('day')
    await pickSegment('dash-granularity','按小时')
    await ready()
    expect(up('trend')).toHaveLength(2)
    expect(gx('latency-trend')).toHaveLength(2)
    expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(24)
    expect(router.currentRoute.value.query.granularity).toBe('hour')
  })
})

describe('PlatformDashboardView: what is shown', () => {
  it('the system cards: keys, providers (异常 = in error only), members active today, average response with RPM and TPM', async () => {
    await mount()
    const card = (k: string) => text(`[data-test=dash-card-${k}]`)
    expect(card('keys')).toContain('31')
    expect(card('keys')).toContain('启用 27')
    expect(card('accounts')).toContain('正常 4 · 异常 1')
    expect(card('activeUsers')).toContain('今日活跃成员')
    expect(card('activeUsers')).toContain('9')
    expect(card('activeUsers')).toContain('共 42 个成员')
    expect(card('duration')).toContain('RPM 12 · TPM 48K')
    // TPM is the one token definition of the dashboards: input (the cache in it) + output
    expect($('[data-test=dash-card-duration] [data-test=stat-help-trigger]')!.getAttribute('title')).toContain('输入含缓存命中与缓存写入')
    expect($('[data-test=dash-system]')!.textContent).not.toMatch(/NaN|undefined/)
  })

  it('a card\'s help opens by click or Enter, not only on hover; the account help names rate-limited and overloaded', async () => {
    await mount()
    const trigger = $('[data-test=dash-card-accounts] [data-test=stat-help-trigger]') as HTMLButtonElement
    expect(trigger.tagName).toBe('BUTTON')
    const tip = () => $$('.gx-tooltip').find((e) => e.textContent!.includes('限流'))
    expect(tip()).toBeUndefined()
    click(trigger)
    await waitFor(() => !!tip())
    expect(tip()!.textContent).toContain('限流 1')
    expect(tip()!.textContent).toContain('过载 0')
  })

  it('the system cards fold away and back', async () => {
    await mount()
    click($('[data-test=dash-system-toggle]'))
    await flushPromises()
    expect($('[data-test=dash-card-keys]')).toBeNull()
    expect($('[data-test=dash-system-toggle]')!.getAttribute('aria-expanded')).toBe('false')
    click($('[data-test=dash-system-toggle]'))
    await flushPromises()
    expect($('[data-test=dash-card-keys]')).not.toBeNull()
  })

  it('the range cards: two semantic layers with tokens, requests, cache hit rate, ISL/OSL, TTFT/TPOT, output rate, and P50/P90/P95 (no P99)', async () => {
    await mount()
    const rows = await getModelStats(WIN)
    const sum = (k: 'requests' | 'input_tokens' | 'output_tokens' | 'cache_read_tokens' | 'cache_creation_tokens' | 'total_tokens') => rows.reduce((s, p) => s + p[k], 0)
    expect(text('[data-test=dash-card-tokens]')).toContain(compact(sum('total_tokens')))
    expect(text('[data-test=dash-card-requests]')).toContain(formatNumber(sum('requests')))
    const totalInput = sum('input_tokens') + sum('cache_creation_tokens') + sum('cache_read_tokens')
    expect(totalInput + sum('output_tokens')).toBe(sum('total_tokens'))
    const rate = ((sum('cache_read_tokens') / totalInput) * 100).toFixed(1)
    expect(text('[data-test=dash-card-cache]')).toContain(`${rate}%`)
    expect(text('[data-test=dash-card-cache]')).toContain(`命中 ${compact(sum('cache_read_tokens'))} · 输入 ${compact(totalInput)}`)
    expect(text('[data-test=dash-card-isl]')).toContain(`${compact(totalInput / sum('requests'))} / ${compact(sum('output_tokens') / sum('requests'))}`)
    expect($('[data-test=dash-rate-avg]')!.textContent).toMatch(/^\d+(\.\d)?Token\/s$/)
    const grid = text('[data-test=dash-card-latency]')
    for (const w of ['分位统计', 'P50', 'P90', 'P95', 'TTFT', 'TPOT', 'Token/s', '请求耗时', '样本口径']) expect(grid).toContain(w)
    expect(grid).not.toContain('P99')
    expect(grid).not.toMatch(/NaN|undefined/)
    // the rate is on the performance card only (as a table row), not inside the ISL / OSL cell
    expect($$('[data-test=dash-card-latency] [data-test=pct-rate]')).toHaveLength(1)
    expect($$('[data-test=dash-card-isl] [data-test=pct-rate]')).toHaveLength(0)
  })

  it('each range metric displays ↑ / ↓ arrows, baseline row, and semantic colors strictly for cache/TTFT/TPOT', async () => {
    const CUR = { start_time: '2026-11-20T09:30', end_time: '2026-11-20T16:00' }
    const BEFORE = { start_time: '2026-11-20T03:00', end_time: '2026-11-20T09:30' }
    await mount('/platform/dashboard?start=2026-11-20T09:30&end=2026-11-20T16:00&granularity=hour')
    expect(gxw('models', BEFORE)).toHaveLength(1)
    expect(gxw('latency-summary', BEFORE)).toHaveLength(1)
    const [cur, prev] = [await getModelStats(CUR), await getModelStats(BEFORE)]
    const [curLat, prevLat] = [await getLatencySummary(CUR), await getLatencySummary(BEFORE)]
    const sum = (rows: typeof cur, k: 'requests' | 'input_tokens' | 'output_tokens' | 'cache_read_tokens' | 'cache_creation_tokens' | 'total_tokens') => rows.reduce((s, m) => s + m[k], 0)
    const chg = (a: number, b: number) => formatArrowDelta(periodOverPercentChange(a, b)).text
    const isl = (rows: typeof cur) => (sum(rows, 'input_tokens') + sum(rows, 'cache_creation_tokens') + sum(rows, 'cache_read_tokens')) / sum(rows, 'requests')
    const osl = (rows: typeof cur) => sum(rows, 'output_tokens') / sum(rows, 'requests')
    const hit = (rows: typeof cur) => (sum(rows, 'cache_read_tokens') / (sum(rows, 'input_tokens') + sum(rows, 'cache_creation_tokens') + sum(rows, 'cache_read_tokens'))) * 100
    // 10 requests against 5: two slots against one
    expect(sum(cur, 'requests')).toBe(10)
    expect(sum(prev, 'requests')).toBe(5)
    expect(text('[data-test=dash-cmp-requests]')).toBe('↑ 100.0%')
    expect(text('[data-test=dash-base-requests]')).toBe('较上期 5')
    expect(text('[data-test=dash-cmp-tokens]')).toBe(chg(sum(cur, 'total_tokens'), sum(prev, 'total_tokens')))
    expect(text('[data-test=dash-base-tokens]')).toBe(`较上期 ${compact(sum(prev, 'total_tokens'))}`)
    expect(text('[data-test=dash-cmp-sequence]')).toBe(`${chg(isl(cur), isl(prev))} / ${chg(osl(cur), osl(prev))}`)
    expect(text('[data-test=dash-base-sequence]')).toBe(`较上期 ${compact(isl(prev))} / ${compact(osl(prev))}`)
    expect(text('[data-test=dash-cmp-cache]')).toBe(chg(hit(cur), hit(prev)))
    expect(text('[data-test=dash-base-cache]')).toBe(`较上期 ${hit(prev).toFixed(1)}%`)
    expect(text('[data-test=dash-latency-cmp-label]')).toBe('对比基准：较上期')
    expect(text('[data-test=dash-cmp-ttft]')).toBe(chg(curLat.ttft.avg_ms!, prevLat.ttft.avg_ms!))
    expect(text('[data-test=dash-base-ttft]')).toBe(`较上期 ${msText(prevLat.ttft.avg_ms)}`)
    expect(text('[data-test=dash-cmp-tpot]')).toBe(chg(curLat.tpot.avg_ms!, prevLat.tpot.avg_ms!))
    expect(text('[data-test=dash-base-tpot]')).toBe(`较上期 ${tpotText(prevLat.tpot.avg_ms)}`)

    // Volume metrics stay neutral gray; cache/TTFT/TPOT carry green (good) / red (bad) or neutral when flat
    expect($('[data-test=dash-cmp-tokens]')!.className).toContain('text-secondary')
    expect($('[data-test=dash-cmp-requests]')!.className).toContain('text-secondary')
    expect($('[data-test=dash-cmp-sequence]')!.className).toContain('text-secondary')
    const expectPerfTone = (sel: string, curV: number, prevV: number, higherGood: boolean) => {
      const pct = Number((periodOverPercentChange(curV, prevV) ?? 0).toFixed(1))
      const cls = $(sel)!.className
      if (pct === 0) expect(cls).toContain('text-secondary')
      else if (higherGood ? pct > 0 : pct < 0) expect(cls).toContain('text-success-600')
      else expect(cls).toContain('text-danger-500')
    }
    expectPerfTone('[data-test=dash-cmp-cache]', hit(cur), hit(prev), true)
    expectPerfTone('[data-test=dash-cmp-ttft]', curLat.ttft.avg_ms!, prevLat.ttft.avg_ms!, false)
    expectPerfTone('[data-test=dash-cmp-tpot]', curLat.tpot.avg_ms!, prevLat.tpot.avg_ms!, false)
    expect(text('[data-test=dash-card-tokens]')).not.toMatch(/NaN|undefined|Infinity/)
  })

  it('today so far is compared with yesterday up to the same time of day: 较昨日同时段', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      // 23:30 of the server's day, so that every slot of the mock (09:20, 10:20, 15:20) is in "today so far" and in yesterday's span
      vi.setSystemTime(wallToMs(2026, 11, 20, 23, 30, mockServerZone()))
      await mount('/platform/dashboard')
      // (today so far in the server's zone, and yesterday up to the same wall-clock time)
      const cur = gx('latency-summary')[0].params
      const prev = gx('latency-summary')[1].params
      expect([cur.start_time, cur.end_time, prev.start_time, prev.end_time]).toEqual(['2026-11-20T00:00', '2026-11-20T23:30', '2026-11-19T00:00', '2026-11-19T23:30'])
      // the same slots every day: no change
      expect(text('[data-test=dash-base-requests]')).toMatch(/^较昨日同时段 \d+$/)
      expect(text('[data-test=dash-cmp-requests]')).toBe('0.0%')
      expect(text('[data-test=dash-base-cache]')).toMatch(/^较昨日同时段 \d+\.\d%$/)
      expect(text('[data-test=dash-cmp-cache]')).toBe('0.0%')
      expect(text('[data-test=dash-latency-cmp-label]')).toBe('对比基准：较昨日同时段')
      expect(text('[data-test=dash-cmp-ttft]')).toBe('0.0%')
      expect(text('[data-test=dash-cmp-tpot]')).toBe('0.0%')
    } finally {
      vi.useRealTimers()
    }
  })

  it('a part of a past day from an old address (start and end) is 较上期, not 同时段: the same 12 hours straight before, where ‹ goes', async () => {
    const { router } = await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-20T12:00&granularity=hour')
    expect(gxw('models', { start_time: '2026-11-19T12:00', end_time: '2026-11-20T00:00' })).toHaveLength(1)
    expect(text('[data-test=dash-base-requests]')).toMatch(/^较上期 [\d,]+$/)
    click($('[data-test=dash-prev]'))
    await waitFor(() => router.currentRoute.value.query.start === '2026-11-19T12:00')
    expect(router.currentRoute.value.query.end).toBe('2026-11-20T00:00')
  })

  it('no traffic before the window: delta is -, no baseline row shown', async () => {
    // a model nothing called, in the window and before it
    await mount(`${DAY}&model=nothing-called-this`)
    expect(text('[data-test=dash-cmp-requests]')).toBe('-')
    expect(text('[data-test=dash-cmp-cache]')).toBe('-')
    expect($('[data-test=dash-base-requests]')).toBeNull()
    expect($('[data-test=dash-base-cache]')).toBeNull()
  })

  it('the first-token chart: TTFT P50 / P90 beside the mean prefill input of the same requests, by bucket; a bucket without a sample is a gap', async () => {
    await mount()
    const lat = await getLatencyTrend({ ...WIN, granularity: 'hour' })
    const nine = lat.buckets.find((b) => b.date === '2026-11-20 09:00')!
    expect(nine.ttft_p50_ms).not.toBeNull()
    expect(nine.prefill_input_avg).not.toBeNull()
    expect($$('[data-test=dash-ttft-trend] [data-test=chart-hover]')).toHaveLength(24)
    const title = chartTitle('dash-ttft-trend', '11-20 09:00')
    expect(title).toContain(`TTFT P50 ${msText(nine.ttft_p50_ms)}`)
    expect(title).toContain(`TTFT P90 ${msText(nine.ttft_p90_ms)}`)
    expect(title).toContain(`平均 Prefill 输入（不含缓存命中） ${formatCompact(nine.prefill_input_avg!)}`)
    expect(chartTitle('dash-ttft-trend', '11-20 11:00')).toMatch(/TTFT P50 - · TTFT P90 - · 平均 Prefill 输入（不含缓存命中） -/)
    expect($$('[data-test=dash-ttft-trend] [data-test=chart-legend] li').map((l) => l.textContent!.trim())).toEqual(['TTFT P50', 'TTFT P90', '平均 Prefill 输入（不含缓存命中）'])
    expect($('[data-test=ttft-help-trigger]')!.getAttribute('title')).toContain('Prefill 输入 = 未缓存输入 + 缓存写入')
    // the one token figure without the cache hits says so on the card, in its legend and first in its help
    expect(text('[data-test=prefill-exception]')).toBe('不含缓存命中')
    expect($('[data-test=prefill-exception]')!.getAttribute('title')).toContain('唯一不含缓存命中')
    expect($('[data-test=ttft-help-trigger]')!.getAttribute('title')).toMatch(/^注意：Prefill 输入是仪表盘上唯一不含缓存命中的 Token 数/)
    // the left axis is the first-token time, the right one the prefill input in compact tokens
    expect(text('[data-test=dash-ttft-trend] [data-test=chart-axis-left]')).toMatch(/^\d+ms$|^\d+(\.\d)?s$/)
    expect(text('[data-test=dash-ttft-trend] [data-test=chart-axis-right]')).toMatch(/^\d+(\.\d{2})?[KMB]?$/)
  })

  it('the total-token and TTFT chart is kept beside the first-token chart: upstream tokens and GateX latency meet on the bucket key; a bucket with no latency is a gap', async () => {
    await mount()
    const lat = await getLatencyTrend({ ...WIN, granularity: 'hour' })
    const ms = lat.buckets.find((b) => b.date === '2026-11-20 09:00')!.average_ttft_ms!
    const shown = ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${Math.round(ms)}ms`
    expect($('[data-test=dash-ttft-trend]')).not.toBeNull()
    expect($$('[data-test=dash-token-ttft-trend] [data-test=chart-hover]')).toHaveLength(24)
    expect(chartTitle('dash-token-ttft-trend', '11-20 09:00')).toContain(`平均 TTFT ${shown}`)
    expect(chartTitle('dash-token-ttft-trend', '11-20 11:00')).toMatch(/总 Token 0 · 平均 TTFT -/)
    expect($$('[data-test=dash-token-ttft-trend] [data-test=chart-legend] li').map((l) => l.textContent!.trim())).toEqual(['总 Token', '平均 TTFT'])
    expect($('[data-test=token-ttft-help-trigger]')!.getAttribute('title')).toContain('输入含缓存命中与缓存写入')
    expect($('[data-test=token-ttft-help-trigger]')!.getAttribute('title')).toContain('始终没有首 Token 的流按其总耗时计入（下界）')
    // the left axis is named in the unit of the tokens it measures (compact), the right one is the first-token time
    expect(text('[data-test=dash-token-ttft-trend] [data-test=chart-axis-left]')).toMatch(/^\d+(\.\d{2})?[KMB]?$/)
    expect(text('[data-test=dash-token-ttft-trend] [data-test=chart-axis-right]')).toMatch(/^\d+ms$|^\d+(\.\d)?s$/)
  })

  it('the token trend: input, output, cache read and the hit rate on its own axis', async () => {
    await mount()
    expect($$('[data-test=dash-token-trend] [data-test=chart-legend] li').map((l) => l.textContent!.trim())).toEqual(['输入', '输出', '缓存命中', '缓存命中率'])
    expect(chartTitle('dash-token-trend', '11-20 09:00')).toMatch(/缓存命中率 \d+\.\d%/)
    // the 输入 series is all the input: uncached + cache read + cache write
    const nine = (await getPlatformTrend({ start_date: '2026-11-20', end_date: '2026-11-20', granularity: 'hour' })).find((p) => p.date === '2026-11-20 09:00')!
    expect(nine.cache_read_tokens + nine.cache_creation_tokens).toBeGreaterThan(0)
    expect(chartTitle('dash-token-trend', '11-20 09:00')).toContain(`输入 ${formatCompact(nine.input_tokens + nine.cache_read_tokens + nine.cache_creation_tokens)}`)
    expect($('[data-test=dash-token-trend] [data-test=chart-axis-right]')!.textContent).toBe('100%')
  })

  it('the hit rate is 100% only when every input token was read from the cache: 9,996 of 10,000 shows 99.9% on the card, an all-read bucket 100% in the tooltip', async () => {
    const ok = (data: object) => ({ code: 0, message: 'success', data })
    const row = { requests: 5, input_tokens: 4, output_tokens: 10, cache_creation_tokens: 0, cache_read_tokens: 9996, total_tokens: 10010, cost: 0, actual_cost: 0 }
    await mount(DAY, () => {
      setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/models', body: ok({ models: [{ model: 'gpt-5', ...row }] }) })
      setMockFault({ method: 'GET', path: '/admin/dashboard/trend', body: ok({ trend: [{ date: '2026-11-20 09:00', ...row, input_tokens: 0, cache_read_tokens: 500, total_tokens: 510 }] }) })
    })
    expect(text('[data-test=dash-card-cache] [data-test=stat-value]')).toBe('99.9%')
    expect(text('[data-test=dash-card-cache]')).not.toContain('100.0%')
    expect(chartTitle('dash-token-trend', '11-20 09:00')).toContain('缓存命中率 100%')
  })

  it('the model split: the ring and the table, most tokens first; a model name opens that model', async () => {
    const { router } = await mount()
    const names = $$('[data-test=dash-models-table] [data-test=dash-model-link]').map((e) => e.textContent)
    const split = await getModelStats(WIN)
    expect(names).toEqual(split.map((m) => m.model))
    // by the `model` column: a mapped model is its requested name (its mapped name is in upstream_model only), one row with the unmapped requests
    expect(new Set(names)).toEqual(new Set(['claude-sonnet-4-5', 'gpt-5', 'claude-haiku-4-5']))
    expect($$('[data-test=dash-models] [data-test=chart-arc]').length).toBeGreaterThan(0)
    click($$('[data-test=dash-model-link]').find((e) => e.textContent === 'gpt-5'))
    await waitFor(() => router.currentRoute.value.path === '/platform/dashboard/models')
    expect(router.currentRoute.value.query).toMatchObject({ model: 'gpt-5', start: '2026-11-20T00:00', end: '2026-11-21T00:00', granularity: 'hour' })
  })

  it('the model filter narrows the trend, the cards and the split here, and the ranking; the model split is not read again', async () => {
    const { router } = await mount()
    await pickOption('dash-model', 'gpt-5')
    // the summary is read for the window and for its comparison, both of the model
    await waitFor(() => up('trend').length === 2 && gx('latency-summary').length === 4 && gx('latency-trend').length === 2 && gx('ranking').length === 2)
    await ready()
    expect(up('trend')[1].params.model).toBe('gpt-5')
    expect(gx('latency-summary').slice(2).map((c) => c.params.model)).toEqual(['gpt-5', 'gpt-5'])
    expect(gx('latency-trend')[1].params.model).toBe('gpt-5')
    expect(gx('ranking')[1].params.model).toBe('gpt-5')
    expect(gx('models')).toHaveLength(2)
    expect($$('[data-test=dash-model-link]').map((e) => e.textContent)).toEqual(['gpt-5'])
    expect(router.currentRoute.value.query.model).toBe('gpt-5')
    // gpt-5 is the Bob and Admin rows: 2 requests in each of the 3 slots
    expect(text('[data-test=dash-requests]')).toBe('6')
    // every member is still a row; only those two people have usage of the model now
    const narrowed = await getPlatformRanking({ ...WIN, model: 'gpt-5' })
    expect(narrowed.active).toBe(2)
    expect(text('[data-test=usage-ranking]')).toContain(`共 ${narrowed.total} 人，其中 2 人有用量`)
  })

  it('the models the filter offers are the split\'s own (the raw column the other reads filter by)', async () => {
    await mount()
    click(document.getElementById('dash-model'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim()).sort()).toEqual(['claude-haiku-4-5', 'claude-sonnet-4-5', 'gpt-5'])
  })

  it('the model comes from the address', async () => {
    await mount(`${DAY}&model=gpt-5`)
    expect(up('trend')[0].params.model).toBe('gpt-5')
    expect(gx('latency-summary')[0].params.model).toBe('gpt-5')
    expect(gx('ranking')[0].params.model).toBe('gpt-5')
  })

  it('the ranking exports its rows in one read of the window and the model, the file named to the minute', async () => {
    const blobs: Blob[] = []
    const names: string[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    URL.revokeObjectURL = vi.fn()
    const realClick = HTMLElement.prototype.click
    const spy = vi.spyOn(HTMLElement.prototype, 'click').mockImplementation(function (this: HTMLElement) {
      if (this instanceof HTMLAnchorElement && this.download) names.push(this.download)
      else realClick.call(this)
    })
    try {
      await mount(`${DAY}&model=gpt-5`)
      click($('[data-test=ranking-export]'))
      await waitFor(() => blobs.length === 1)
      expect(gx('ranking')).toHaveLength(2)
      expect(gx('ranking')[1].params).toMatchObject({ ...WIN, model: 'gpt-5', dim: 'user', sort_by: 'total_tokens', page: 1, page_size: 5000 })
      expect(names[0]).toBe('用量排行-用户-2026-11-20 00-00至2026-11-21 00-00-gpt-5.csv')
      const res = await getPlatformRanking({ ...WIN, model: 'gpt-5', page_size: 5000 })
      const body = await readBlob(blobs[0])
      expect(body.trim().split('\r\n')).toHaveLength(res.items.length + 1)
    } finally {
      spy.mockRestore()
    }
  })

  it('the ranking: every member row, zero usage too, by total Token; the upstream user GateX does not know is marked; nothing to resolve', async () => {
    await mount()
    const res = await getPlatformRanking({ ...WIN })
    expect(res.total).toBeGreaterThan(res.active)
    expect(res.all).toBe(res.total)
    expect(text('[data-test=usage-ranking]')).toContain(`共 ${res.all} 人，其中 ${res.active} 人有用量`)
    expect(rankRows()).toHaveLength(Math.min(10, res.total))
    expect(rankCol('成员').join('|')).toContain('Alice')
    const legacy = rankRows().find((r) => r.textContent!.includes('legacy@upstream.invalid') || r.textContent!.includes('上游用户'))!
    expect(legacy.querySelector('[data-test=ranking-unknown]')!.textContent).toBe('上游用户')
    expect(rankCol('团队')).toContain('rd')
    // the rows are the server's order: total Token, highest first
    const totals = res.items.map((r) => r.total_tokens)
    expect(totals).toEqual([...totals].sort((a, b) => b - a))
    expect(rankCol('总 Token')).toEqual(res.items.map((r) => compact(r.total_tokens)))
    expect(rankCol('#')).toEqual(res.items.map((r) => String(r.rank)))
    // a row without usage is there, muted, its latency a dash
    const idle = rankRows().filter((r) => r.classList.contains('text-fg-muted'))
    expect(idle.length).toBe(res.items.filter((r) => r.requests === 0).length)
    expect(idle.length).toBeGreaterThan(0)
    expect(cap.where('GET', '/gatex/admin/native-users/resolve')).toHaveLength(0)
  })

  it('the columns: the default set, the rest behind 列设置; the cost, the TTFT and the TPOT are always there', async () => {
    await mount()
    expect(rankHeads()).toEqual(['#', '成员', '团队', '请求数', '输入 Token', '输出 Token', '总 Token', '费用', '最近使用', '首 Token P90', 'TPOT P90'])
    const res = await getPlatformRanking({ ...WIN })
    const top = res.items[0]
    // 输入 is the whole input, cache included, as on every dashboard; the header says so
    expect(rankCol('输入 Token')[0]).toBe(compact(top.input_tokens + top.cache_creation_tokens + top.cache_read_tokens))
    expect(top.cache_read_tokens + top.cache_creation_tokens).toBeGreaterThan(0)
    const inputHead = $$('[data-test=ranking-table] thead th').find((h) => h.textContent!.trim() === '输入 Token')!
    expect(inputHead.querySelector('[title]')!.getAttribute('title')).toContain('缓存')
    expect(rankCol('输出 Token')[0]).toBe(compact(top.output_tokens))
    expect(rankCol('费用')[0]).toMatch(/^¥\d/)
    expect(rankCol('首 Token P90')[0]).toBe(msText(top.latency.ttft_p90_ms))
    expect(rankCol('TPOT P90')[0]).toBe(tpotText(top.latency.tpot_p90_ms))
    // the samples behind a latency are in its title
    expect($('[data-test=ranking-tpot]')!.getAttribute('title')).toBe(`样本 ${top.latency.tpot_samples} / 流式请求 ${top.latency.stream_requests}`)
    click($('[data-test=usage-ranking] [data-test=column-settings] button, [data-test=usage-ranking] [data-test=column-settings]'))
    await waitFor(() => $$('[role=dialog] input[type=checkbox], .gx-column-settings input[type=checkbox]').length > 0)
    // the request shape is behind 列设置: ISL, Prefill ISL (no cache hits) and OSL
    for (const name of ['ISL', 'Prefill ISL', 'OSL']) expect($$('label').find((l) => l.textContent!.trim() === name)!.querySelector('input')!.checked).toBe(false)
    click($$('label').find((l) => l.textContent!.trim() === 'Prefill ISL')!.querySelector('input'))
    await waitFor(() => rankHeads().includes('Prefill ISL'))
    expect(rankCol('Prefill ISL')[0]).toBe(formatCompact(top.prefill_isl!))
    expect(top.prefill_isl!).toBeLessThan(top.isl!)
    expect($('[data-test=ranking-prefill-isl]')!.getAttribute('title')).toBe(`按 ${top.usage_requests} 个有用量的请求平均`)
  })

  it('the percentile: P90 to begin with; another one changes both latency columns from the answer in hand, and an order by one of them is read again at it', async () => {
    const { router } = await mount()
    const res = await getPlatformRanking({ ...WIN })
    const top = res.items[0]
    // (the read above is one too)
    const asked = gx('ranking').length
    await pickSegment('ranking-percentile', 'P99')
    await waitFor(() => rankHeads().includes('首 Token P99'))
    expect(rankHeads()).toContain('TPOT P99')
    expect(rankCol('首 Token P99')[0]).toBe(msText(top.latency.ttft_p99_ms))
    expect(rankCol('TPOT P99')[0]).toBe(tpotText(top.latency.tpot_p99_ms))
    expect(gx('ranking')).toHaveLength(asked)
    // sorted by it: at the percentile on show, in the address
    sortHead('TPOT P99')
    await waitFor(() => gx('ranking').length === asked + 1)
    await ready()
    expect(gx('ranking')[asked].params).toMatchObject({ sort_by: 'tpot_p99', sort_order: 'desc', page: 1 })
    await waitFor(() => router.currentRoute.value.query.sort_by === 'tpot_p99')
    await pickSegment('ranking-percentile', 'P75')
    await waitFor(() => gx('ranking').length === asked + 2)
    await ready()
    expect(gx('ranking')[asked + 1].params).toMatchObject({ sort_by: 'tpot_p75', sort_order: 'desc', page: 1 })
    await waitFor(() => router.currentRoute.value.query.sort_by === 'tpot_p75')
    expect(rankHeads()).toContain('TPOT P75')
  })

  it('an address that sorts by a latency percentile sets the switch', async () => {
    await mount(`${DAY}&sort_by=ttft_p95&sort_order=asc`)
    await waitFor(() => rankRows().length > 0)
    expect(gx('ranking')[0].params).toMatchObject({ sort_by: 'ttft_p95', sort_order: 'asc' })
    expect(rankHeads()).toContain('首 Token P95')
    expect(rankHeads()).toContain('TPOT P95')
  })

  it('a header sorts on the server, both ways, from page 1 (a number largest first, a name A to Z); the order is in the address and nothing else is read', async () => {
    const { router } = await mount()
    sortHead('费用')
    await waitFor(() => gx('ranking').length === 2)
    await ready()
    expect(gx('ranking')[1].params).toMatchObject({ sort_by: 'cost', sort_order: 'desc', page: 1 })
    expect(router.currentRoute.value.query).toMatchObject({ sort_by: 'cost', sort_order: 'desc' })
    expect(up('trend')).toHaveLength(1)
    sortHead('费用')
    await waitFor(() => gx('ranking').length === 3)
    await ready()
    expect(gx('ranking')[2].params).toMatchObject({ sort_by: 'cost', sort_order: 'asc' })
    // the window's own address survives the ranking's
    expect(router.currentRoute.value.query).toMatchObject({ start: '2026-11-20T00:00', granularity: 'hour', sort_by: 'cost', sort_order: 'asc' })
    sortHead('成员')
    await waitFor(() => gx('ranking').length === 4)
    await ready()
    expect(gx('ranking')[3].params).toMatchObject({ sort_by: 'member', sort_order: 'asc' })
    // a later change of window reads the ranking again in the same order and keeps it in the address
    click($('[data-test=dash-presets] [data-value=yesterday]'))
    await waitFor(() => gx('ranking').length === 5)
    await ready()
    expect(gx('ranking')[4].params).toMatchObject({ sort_by: 'member', sort_order: 'asc', page: 1 })
    await waitFor(() => router.currentRoute.value.query.start !== '2026-11-20T00:00')
    expect(router.currentRoute.value.query).toMatchObject({ sort_by: 'member', sort_order: 'asc' })
    sortHead('首 Token P90')
    await waitFor(() => gx('ranking').length === 6)
    await ready()
    expect(gx('ranking')[5].params).toMatchObject({ sort_by: 'ttft_p90', sort_order: 'desc' })
    // nulls last: the rows without a sample come after every row with one
    const p90 = rankCol('首 Token P90')
    const firstDash = p90.indexOf('—')
    if (firstDash >= 0) expect(p90.slice(firstDash).every((v) => v === '—')).toBe(true)
  })

  it('by API key: the key, masked, with its owner; the address says so; a member-only order stays', async () => {
    const { router } = await mount(`${DAY}&sort_by=cost&sort_order=asc`)
    await pickSegment('ranking-dim', '按 API Key')
    await waitFor(() => gx('ranking').length === 2)
    await ready()
    expect(gx('ranking')[1].params).toMatchObject({ dim: 'key', sort_by: 'cost', sort_order: 'asc', page: 1 })
    expect(router.currentRoute.value.query.rank).toBe('keys')
    expect(rankHeads()).toEqual(['#', 'API Key', '所属成员', '团队', '分组', '状态', '请求数', '输入 Token', '输出 Token', '总 Token', '费用', '最近使用'])
    for (const code of $$('[data-test=usage-ranking] tbody code.font-mono.text-caption')) expect(code.textContent).toMatch(/^.{4}\*{4}(.{4})?$/)
    sortHead('API Key')
    await waitFor(() => gx('ranking').length === 3)
    expect(gx('ranking')[2].params).toMatchObject({ dim: 'key', sort_by: 'key', sort_order: 'asc' })
    // back to people: a key-only order has no meaning there
    await pickSegment('ranking-dim', '按用户')
    await waitFor(() => gx('ranking').length === 4)
    expect(gx('ranking')[3].params).toMatchObject({ dim: 'user', sort_by: 'total_tokens', sort_order: 'desc' })
    await waitFor(() => router.currentRoute.value.query.rank === undefined)
    expect(router.currentRoute.value.query.sort_by).toBeUndefined()
  })

  it('the search and the usage filter read page 1 again; zero usage shows only the idle rows', async () => {
    await mount()
    setInput($('[data-test=ranking-search] input'), ' alice ')
    await waitFor(() => gx('ranking').length === 2)
    await ready()
    expect(gx('ranking')[1].params).toMatchObject({ q: 'alice', page: 1 })
    expect(rankCol('成员').every((n) => /alice/i.test(n))).toBe(true)
    setInput($('[data-test=ranking-search] input'), '')
    await waitFor(() => gx('ranking').length === 3)
    await ready()
    expect(gx('ranking')[2].params.q).toBeUndefined()
    await pickSegment('ranking-usage', '零用量')
    await waitFor(() => gx('ranking').length === 4)
    await ready()
    expect(gx('ranking')[3].params).toMatchObject({ usage: 'idle', page: 1 })
    expect(rankRows().length).toBeGreaterThan(0)
    expect(rankRows().every((r) => r.classList.contains('text-fg-muted'))).toBe(true)
  })

  it('the pages: the server\'s total, a size of 10 / 20 / 50 / 100; a new order starts at page 1', async () => {
    const real = await getPlatformRanking({ ...WIN })
    const page1 = { ...real, total: 45, all: 45, active: 45 }
    const fake = () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/ranking', status: 200, body: { code: 0, message: 'success', data: page1 }, times: 1 })
    await mount(DAY, fake)
    await waitFor(() => !!$('[data-test=ranking-pagination]'))
    fake()
    click(btn('2', $('[data-test=ranking-pagination]')!))
    await waitFor(() => gx('ranking').length === 2)
    expect(gx('ranking')[1].params).toMatchObject({ page: 2, page_size: 10 })
    await ready()
    // the sizes on offer, and a new size reads page 1
    fake()
    click($('[data-test=ranking-pagination] button[aria-haspopup=listbox]'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.replace(/\D/g, ''))).toEqual(['10', '20', '50', '100'])
    click($$('[role=option]').find((o) => o.textContent!.includes('50')))
    await waitFor(() => gx('ranking').length === 3)
    expect(gx('ranking')[2].params).toMatchObject({ page: 1, page_size: 50 })
    await ready()
    sortHead('请求数')
    await waitFor(() => gx('ranking').length === 4)
    expect(gx('ranking')[3].params).toMatchObject({ sort_by: 'requests', page: 1, page_size: 50 })
  })

  it('the order comes from the address; the old dashboard names still read', async () => {
    await mount(`${DAY}&sort_by=tokens`)
    expect(gx('ranking')[0].params).toMatchObject({ sort_by: 'total_tokens', sort_order: 'desc' })
    cleanup()
    cap.stop()
    await mount(`${DAY}&sort_by=ttft`)
    expect(gx('ranking')[0].params.sort_by).toBe('ttft_p90')
    cleanup()
    cap.stop()
    const { router } = await mount(`${DAY}&rank=keys&sort_by=key_status&sort_order=asc`)
    expect(gx('ranking')[0].params).toMatchObject({ dim: 'key', sort_by: 'key_status', sort_order: 'asc' })
    expect(router.currentRoute.value.query).toMatchObject({ rank: 'keys', sort_by: 'key_status', sort_order: 'asc' })
    cleanup()
    cap.stop()
    // a key-only order without the key view is not an order
    await mount(`${DAY}&sort_by=key_status`)
    expect(gx('ranking')[0].params).toMatchObject({ dim: 'user', sort_by: 'total_tokens' })
  })

  it('a column hidden by default is shown when the address sorts by it; each dimension keeps its own 列设置', async () => {
    await mount(`${DAY}&rank=keys&sort_by=ttft_p90`)
    await waitFor(() => rankRows().length > 0)
    expect(rankHeads()).toContain('首 Token P90')
    expect(rankHeads()).not.toContain('TPOT P90')
    cleanup()
    cap.stop()
    await mount(`${DAY}&sort_by=osl`)
    await waitFor(() => rankRows().length > 0)
    expect(rankHeads()).toContain('OSL')
    expect(rankHeads()).not.toContain('ISL')
    cleanup()
    cap.stop()
    await mount()
    click($('[data-test=usage-ranking] [data-test=column-settings] button, [data-test=usage-ranking] [data-test=column-settings]'))
    await waitFor(() => $$('label').some((l) => l.textContent!.trim() === 'OSL'))
    click($$('label').find((l) => l.textContent!.trim() === 'OSL')!.querySelector('input'))
    await waitFor(() => rankHeads().includes('OSL'))
    await pickSegment('ranking-dim', '按 API Key')
    await waitFor(() => gx('ranking').length === 2)
    await ready()
    await pickSegment('ranking-dim', '按用户')
    await waitFor(() => gx('ranking').length === 3)
    await ready()
    expect(rankHeads()).toContain('OSL')
  })

  it('a member row that is removed or disabled (still listed) carries its status', async () => {
    await mount()
    const asked = gx('ranking').length
    setInput($('[data-test=ranking-search] input'), 'frank')
    await waitFor(() => gx('ranking').length === asked + 1)
    await ready()
    await waitFor(() => rankRows().length === 1)
    expect(rankRows()[0].querySelector('[data-test=member-status]')!.textContent).toBe('已移除')
  })

  it('the summary counts the people the search picks, whatever the usage filter', async () => {
    await mount()
    const all = await getPlatformRanking({ ...WIN })
    const asked = gx('ranking').length
    await pickSegment('ranking-usage', '零用量')
    await waitFor(() => gx('ranking').length === asked + 1)
    await ready()
    expect(text('[data-test=usage-ranking]')).toContain(`共 ${all.all} 人，其中 ${all.active} 人有用量`)
    expect(rankRows()).toHaveLength(Math.min(10, all.all - all.active))
  })

  it('a deleted key: tagged, no mask, no status; a former member under their own name and team, tagged', async () => {
    const real = await getPlatformRanking({ ...WIN, dim: 'key' })
    const deleted = real.items.find((r) => r.key_deleted)!
    expect(deleted).toBeTruthy()
    expect(deleted.masked_key).toBe('')
    const [a, b] = real.items.filter((r) => r.known)
    const former = { ...real, items: [{ ...a, known: false, team_deleted: true }, { ...b, known: false, member_purged: true }, deleted] }
    await mount(`${DAY}&rank=keys`, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/ranking', status: 200, body: { code: 0, message: 'success', data: former }, times: 1 }))
    await waitFor(() => rankRows().length === 3)
    const [r1, r2, r3] = rankRows()
    expect(r1.querySelector('[data-test=ranking-unknown]')!.textContent).toBe('团队已删除')
    expect(r1.textContent).toContain(a.team_code)
    expect(r2.querySelector('[data-test=ranking-unknown]')!.textContent).toBe('已移除')
    expect(r3.querySelector('[data-test=ranking-deleted]')!.textContent).toBe('已删除')
    expect(r3.querySelector('[data-test=ranking-unknown]')!.textContent).toBe('上游用户')
    expect(r3.querySelector('code.text-caption')).toBeNull()
    expect(r3.children[rankHeads().indexOf('状态')]!.textContent!.trim()).toBe('—')
  })

  it('a member\'s name opens that user, a key\'s name that user narrowed to the key, with the window', async () => {
    const { router } = await mount()
    click($$('[data-test=ranking-open-user]').find((e) => e.textContent === 'Alice'))
    await waitFor(() => router.currentRoute.value.path === '/platform/dashboard/users/1002')
    expect(router.currentRoute.value.query).toMatchObject({ start: '2026-11-20T00:00', end: '2026-11-21T00:00', granularity: 'hour' })
    expect(router.currentRoute.value.query.key).toBeUndefined()
    cleanup()
    cap.stop()
    const keys = await mount(`${DAY}&rank=keys`)
    const res = await getPlatformRanking({ ...WIN, dim: 'key' })
    click($$('[data-test=ranking-open-key]')[0])
    await waitFor(() => keys.router.currentRoute.value.path === `/platform/dashboard/users/${res.items[0].native_user_id}`)
    expect(keys.router.currentRoute.value.query.key).toBe(String(res.items[0].key_id))
  })

  it('the platform administrator sees the 全平台 / 团队 / 我的 tabs (全平台 current), and no AIStack-only block', async () => {
    await mount()
    expect($$('[data-test=dashboard-tabs] a').map((a) => [a.textContent!.trim(), a.getAttribute('href'), a.getAttribute('aria-current')])).toEqual([
      ['全平台', '/platform/dashboard', 'page'],
      ['团队', '/team/dashboard', null],
      ['我的', '/dashboard', null]
    ])
    // (the 用量排行 card's own CSV export is GateX's, not AIStack's page export)
    const page = $('main, body')!.textContent!.replace($('[data-test=ranking-export]')!.textContent!, '')
    expect(page).not.toMatch(/场景使用|导出|GPU/)
  })

  it('the skeleton of the range section mirrors the two semantic layers', async () => {
    cap = captureRequests()
    await mountView(PlatformDashboardView, '/platform/dashboard', 'admin@gatex.dev', 0, DAY)
    await waitFor(() => !!$('[data-test=dash-range-cards]'))
    const layers = () => $$('[data-test=dash-range-cards] > *').length
    const first = layers()
    expect($$('[data-test=dash-usage-skeleton] > div > *')).toHaveLength(4)
    expect($('[data-test=dash-latency-skeleton]')).not.toBeNull()
    await ready()
    expect(first).toBe(2)
    expect(layers()).toBe(2)
    expect($$('[data-test=dash-usage-strip] > div > *')).toHaveLength(4)
  })
})

describe('PlatformDashboardView: a block fails on its own', () => {
  const fault = (path: string, times = 1) => setMockFault({ method: 'GET', path, status: 500, body: { code: 500, message: 'boom' }, times })

  it('the trend fails: the token trend says so, with a retry; the first-token chart (GateX\'s latency alone), the cards and the rest are there', async () => {
    await mount(DAY, () => fault('/admin/dashboard/trend'))
    expect($('[data-test=dash-ttft-trend-error]')).toBeNull()
    expect($$('[data-test=dash-ttft-trend] [data-test=chart-hover]')).toHaveLength(24)
    expect($('[data-test=dash-token-trend-error]')).not.toBeNull()
    // the restored token and TTFT chart reads the same trend: it says so too, with its own retry
    expect($('[data-test=dash-token-ttft-trend-error]')).not.toBeNull()
    expect($('[data-test=dash-tokens-error]')).toBeNull()
    expect($('[data-test=dash-card-latency]')).not.toBeNull()
    expect(rankRows().length).toBeGreaterThan(0)
    click(btn('重试', $('[data-test=dash-token-trend-error]')!))
    await waitFor(() => !$('[data-test=dash-token-trend-error]') && !$('[data-test=dash-token-ttft-trend-error]') && up('trend').length === 2)
  })

  it('the model split fails: the token cards and the split say so; the latency card, the trends and the ranking are there', async () => {
    await mount(DAY, () => fault('/gatex/admin/dashboard/models'))
    expect($('[data-test=dash-tokens-error]')).not.toBeNull()
    expect($('[data-test=dash-models-error]')).not.toBeNull()
    expect($('[data-test=dash-card-latency]')).not.toBeNull()
    expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(24)
    expect(rankRows().length).toBeGreaterThan(0)
    click(btn('重试', $('[data-test=dash-tokens-error]')!))
    // the window failed, its comparison was read: the retry is the window's third read of the split
    await waitFor(() => !$('[data-test=dash-tokens-error]') && !$('[data-test=dash-models-error]') && gx('models').length === 3)
  })

  it('the comparison fails alone: no hint, and no error card; the figures of the window stay', async () => {
    await mount()
    expect($('[data-test=dash-cmp-requests]')).not.toBeNull()
    // going back one period reads only the comparison of the new window (the window itself was read already)
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/models', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/latency-summary', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=dash-prev]'))
    await waitFor(() => gx('models').length === 3 && gx('latency-summary').length === 3)
    await ready()
    await flushPromises()
    expect($('[data-test=dash-tokens-error]')).toBeNull()
    expect($('[data-test=dash-latency-error]')).toBeNull()
    expect($('[data-test=dash-models-error]')).toBeNull()
    expect($('[data-test=dash-total]')).not.toBeNull()
    expect($('[data-test=dash-card-latency] [data-test=percentile-grid]')).not.toBeNull()
    for (const id of ['dash-cmp-tokens', 'dash-cmp-requests', 'dash-cmp-sequence', 'dash-cmp-cache', 'dash-cmp-ttft', 'dash-cmp-tpot']) expect($(`[data-test=${id}]`), id).toBeNull()
  })

  it('the latency summary fails: its layer shows an error while all four usage cells stay', async () => {
    await mount(DAY, () => fault('/gatex/admin/dashboard/latency-summary'))
    expect($('[data-test=dash-latency-error]')).not.toBeNull()
    expect($('[data-test=dash-rate-error]')).toBeNull()
    expect($('[data-test=dash-card-tokens]')).not.toBeNull()
    expect($('[data-test=dash-card-requests]')).not.toBeNull()
    expect($('[data-test=dash-card-cache]')).not.toBeNull()
    expect($('[data-test=dash-card-isl]')).not.toBeNull()
    click(btn('重试', $('[data-test=dash-latency-error]')!))
    await waitFor(() => !!$('[data-test=dash-card-latency]') && gx('latency-summary').length === 3)
  })

  it('the latency trend fails: the first-token chart says so, with a retry; the token trend is drawn', async () => {
    await mount(DAY, () => fault('/gatex/admin/dashboard/latency-trend'))
    expect($('[data-test=dash-ttft-trend-error]')).not.toBeNull()
    expect($('[data-test=dash-token-trend-error]')).toBeNull()
    expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(24)
    // the total-token chart keeps its tokens and says under the chart that the latency is missing
    expect($('[data-test=dash-token-ttft-latency-error]')).not.toBeNull()
    expect($$('[data-test=dash-token-ttft-trend] [data-test=chart-legend] li').map((l) => l.textContent!.trim())).toEqual(['总 Token'])
    click(btn('重试', $('[data-test=dash-ttft-trend-error]')!))
    await waitFor(() => !$('[data-test=dash-ttft-trend-error]') && $$('[data-test=dash-ttft-trend] [data-test=chart-legend] li').length === 3)
    // the same read serves the total-token chart: its TTFT line is back and the note under it is gone
    await waitFor(() => !$('[data-test=dash-token-ttft-latency-error]'))
    expect($$('[data-test=dash-token-ttft-trend] [data-test=chart-legend] li').map((l) => l.textContent!.trim())).toEqual(['总 Token', '平均 TTFT'])
  })

  it('the system cards and the ranking each fail alone', async () => {
    await mount(DAY, () => {
      fault('/admin/dashboard/stats')
      fault('/gatex/admin/dashboard/ranking')
    })
    for (const id of ['dash-system-error', 'ranking-error']) expect($(`[data-test=${id}]`)).not.toBeNull()
    expect($('[data-test=dash-card-requests]')).not.toBeNull()
    expect($('[data-test=dash-token-trend] [data-test=chart-multi]')).not.toBeNull()
    click(btn('重试', $('[data-test=ranking-error]')!))
    await waitFor(() => rankRows().length > 0 && !$('[data-test=ranking-error]'))
  })

  it('an empty platform: no data in every block, no error, no NaN', async () => {
    const empty = (key: string, more: object = {}) => ({ code: 0, message: 'success', data: { [key]: null, ...more } })
    await mount(DAY, () => {
      setMockFault({ method: 'GET', path: '/admin/dashboard/trend', body: empty('trend') })
      setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/models', body: empty('models') })
      const zero = { requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }
      setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/ranking', body: empty('items', { dim: 'user', total: 0, active: 0, page: 1, page_size: 10, sort_by: 'total_tokens', sort_order: 'desc', totals: zero, unlisted: zero }) })
      setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/latency-trend', body: empty('buckets', { granularity: 'hour' }) })
      const none = { sample_count: 0, avg_ms: null, p50_ms: null, p90_ms: null, p95_ms: null, p99_ms: null }
      setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/latency-summary', body: { code: 0, message: 'success', data: { ttft: none, tpot: none, duration: none, tokens_per_second: { sample_count: 0, avg: null, p50: null, p90: null, p95: null, p99: null } } } })
    })
    expect($$('[data-test$=-error]')).toHaveLength(0)
    expect($('[data-test=ranking-empty]')).not.toBeNull()
    expect(text('[data-test=usage-ranking]')).toContain('共 0 人，其中 0 人有用量')
    expect($('[data-test=dash-models-empty]')).not.toBeNull()
    expect($('[data-test=dash-rate-none]')).not.toBeNull()
    expect($('[data-test=dash-latency-none]')).not.toBeNull()
    expect(text('[data-test=dash-card-isl]')).toContain('— / —')
    expect(document.body.textContent).not.toMatch(/NaN|undefined/)
  })
})

describe('PlatformDashboardView: 任务类型', () => {
  const pct = (part: number, whole: number) => `${((part / whole) * 100).toFixed(1)}%`

  it('reads the window once and shows how far the rules got: the unknown shares are of the labelled calls, the coverage of every call', async () => {
    await mount()
    expect(gxw('tasks')).toHaveLength(1)
    const d = await getTaskStats(WIN)
    expect(d.labelled.requests).toBeGreaterThan(0)
    expect(text('[data-test=dash-tasks-sub-unknown]')).toContain(pct(d.unknown.sub_unknown.requests, d.labelled.requests))
    expect(text('[data-test=dash-tasks-sub-unknown]')).toContain(`按费用 ${pct(d.unknown.sub_unknown.actual_cost, d.labelled.actual_cost)}`)
    expect(text('[data-test=dash-tasks-macro-unknown]')).toContain(pct(d.unknown.macro_unknown.requests, d.labelled.requests))
    // The labelled share counts the calls since tagging went live, whose start is written under it.
    expect(d.tagging_since).not.toBeNull()
    expect(text('[data-test=dash-tasks-labelled]')).toContain(pct(d.labelled.requests, d.since_tagging.requests))
    expect(text('[data-test=dash-tasks-since]')).toMatch(/^打标起始：\d{4}-\d{2}-\d{2}/)
    // One block per task on the treemap, each with a positive area; nothing opened below yet.
    const blocks = $$('[data-test=dash-tasks-block]')
    expect(blocks.map((b) => b.getAttribute('data-tag')).sort()).toEqual(d.tags.map((x) => x.tag).sort())
    for (const b of blocks) expect(parseFloat((b as HTMLElement).style.width) * parseFloat((b as HTMLElement).style.height)).toBeGreaterThan(0)
    // The largest task's block is the largest, and is named in Chinese (macro, then sub), never the raw label.
    const area = (b: Element) => parseFloat((b as HTMLElement).style.width) * parseFloat((b as HTMLElement).style.height)
    const largest = [...blocks].sort((a, b) => area(b) - area(a))[0]!
    expect(largest.getAttribute('data-tag')).toBe(d.tags[0]!.tag)
    expect(largest.getAttribute('title')).toMatch(/^[\u4e00-\u9fa5]+ · [\u4e00-\u9fa5]+ · /)
    expect($('[data-test=dash-task-drill]')).toBeNull()
    expect(gx('tasks/breakdown')).toHaveLength(0)
    expect(document.body.textContent).not.toMatch(/NaN|undefined/)
  })

  it('the model narrows the task split', async () => {
    await mount(`${DAY}&model=gpt-5`)
    expect(gxw('tasks').map((c) => c.params.model)).toEqual(['gpt-5'])
    const d = await getTaskStats({ ...WIN, model: 'gpt-5' })
    expect($$('[data-test=dash-tasks-block]')).toHaveLength(d.tags.length)
  })

  it('a block opens the task below: its models, callers and teams, each read once for the window and the model; the teams roll up on request', async () => {
    const { router } = await mount(`${DAY}&model=gpt-5`)
    const d = await getTaskStats({ ...WIN, model: 'gpt-5' })
    const tag = d.tags[0]!.tag
    click($$('[data-test=dash-tasks-block]').find((b) => b.getAttribute('data-tag') === tag)!)
    await waitFor(() => $$('[data-test=dash-task-drill-row]').length > 0)
    await flushPromises()
    const reads = gxw('tasks/breakdown')
    expect(reads.map((c) => c.params.by).sort()).toEqual(['model', 'team', 'user'])
    for (const c of reads) expect([c.params.tag, c.params.model]).toEqual([tag, 'gpt-5'])
    expect(reads.find((c) => c.params.by === 'team')!.params.level).toBe(0)
    expect(text('[data-test=dash-tasks-current]')).toMatch(/^[\u4e00-\u9fa5]+ · [\u4e00-\u9fa5]+$/)
    // The model split adds up to the task.
    const models = await getTaskBreakdown({ ...WIN, model: 'gpt-5', tag, by: 'model' })
    expect(models.total.requests).toBe(d.tags[0]!.requests)
    expect($$('[data-test=dash-task-drill-model] [data-test=dash-task-drill-row]')).toHaveLength(models.groups.length)
    // 一级团队 reads the teams again, rolled up.
    click(btn('一级团队', $('[data-test=dash-task-drill-team]')!))
    await waitFor(() => gxw('tasks/breakdown').some((c) => c.params.by === 'team' && c.params.level === 1))
    expect(gxw('tasks/breakdown').filter((c) => c.params.by === 'user')).toHaveLength(1)
    // A caller opens their page for the same window.
    click($('[data-test=dash-task-drill-user] [data-test=dash-task-drill-open]')!)
    await waitFor(() => router.currentRoute.value.path.startsWith('/platform/dashboard/users/'))
    expect(router.currentRoute.value.query.start).toBe('2026-11-20T00:00')
  })

  it('the same block, or 全部任务, closes the task', async () => {
    await mount()
    const first = () => $$('[data-test=dash-tasks-block]')[0]!
    click(first())
    await waitFor(() => !!$('[data-test=dash-task-drill]'))
    click(first())
    await waitFor(() => !$('[data-test=dash-task-drill]'))
    click(first())
    await waitFor(() => !!$('[data-test=dash-task-drill]'))
    click($('[data-test=dash-tasks-all]')!)
    await waitFor(() => !$('[data-test=dash-task-drill]'))
  })

  it('lists the applications with their rule split, their samples and the estimate, or 样本不足 below the minimum', async () => {
    await mount()
    expect(gxw('tasks/apps')).toHaveLength(1)
    const d = await getTaskApps(WIN)
    expect(d.apps.length).toBeGreaterThan(0)
    const rows = $$('[data-test=dash-task-apps-row]')
    expect(rows.map((r) => r.getAttribute('data-app'))).toEqual(d.apps.map((a) => a.name))
    for (const [i, a] of d.apps.entries()) {
      const row = rows[i]
      expect(row.querySelector('[data-test=dash-task-apps-samples]')!.textContent!.trim()).toBe(String(a.samples))
      const est = row.querySelector('[data-test=dash-task-apps-estimate]')!.textContent!.trim()
      if (a.insufficient) expect(est).toBe('样本不足')
      else expect(est).toMatch(/^[\u4e00-\u9fa5]+ · [\u4e00-\u9fa5]+ \d+%/)
      // Labels are named in Chinese, never raw.
      expect(row.querySelector('[data-test=dash-task-apps-rules]')!.textContent).not.toMatch(/[a-z]+:[a-z_]+/)
    }
    expect(text('[data-test=dash-task-apps]')).toContain('未声明')
  })

  it('shows 样本不足 for an application below the minimum, and 尚未打标 before any label', async () => {
    const fig = { requests: 4, total_tokens: 40, actual_cost: 1 }
    await mount(DAY, () => {
      setMockFault({
        method: 'GET',
        path: '/gatex/admin/dashboard/tasks/apps',
        body: { code: 0, message: 'success', data: { min_samples: 30, total: fig, samples: 2, apps: [{ name: 'x.example.com', source: 'referer', ...fig, rules: [{ tag: 'writing:translation', ...fig }], samples: 2, insufficient: true, estimate: [] }], others: { requests: 0, total_tokens: 0, actual_cost: 0 }, other_apps: 0, other_samples: 0 } }
      })
      const zero = { requests: 0, total_tokens: 0, actual_cost: 0 }
      setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/tasks', body: { code: 0, message: 'success', data: { tagging_since: null, since_tagging: zero, total: fig, labelled: zero, unlabelled: fig, unknown: { macro_unknown: zero, sub_unknown: zero }, macros: [], tags: [] } } })
    })
    expect(text('[data-test=dash-task-apps-insufficient]')).toBe('样本不足')
    expect(text('[data-test=dash-task-apps-rules]')).toBe('写作 · 翻译 100%')
    expect(text('[data-test=dash-tasks-since]')).toBe('尚未打标')
    expect(text('[data-test=dash-tasks-labelled]')).toContain('-')
  })

  it('fails alone, with a retry', async () => {
    await mount(DAY, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/tasks', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=dash-tasks-error]')).not.toBeNull()
    expect($('[data-test=dash-total]')).not.toBeNull()
    click(btn('重试', $('[data-test=dash-tasks-error]')!))
    await waitFor(() => !!$('[data-test=dash-tasks-map]'))
  })
})
