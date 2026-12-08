import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { getLatencyTrend } from '@/api/dashboardAdmin'
import { setMockServerTimezone } from '@/api/mock/zone'
import { setServerZone } from '@/utils/serverZone'
import { browserZone, dayText, offsetAt, offsetLabel, rfc3339Text, wallToMs } from '@/utils/zoned'
import PlatformDashboardView from '../PlatformDashboardView.vue'
import DashboardModelView from '../DashboardModelView.vue'
import { $, $$, captureRequests, click, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { onWall } from './wallParams'

vi.setConfig({ testTimeout: 15000 })

// The server is in a zone that is NOT the browser's (a half-hour one, so an hour boundary is not shared either).
// (chosen by offset, not by name: the runtime may call the browser's zone Asia/Calcutta)
const SERVER = ['Asia/Kolkata', 'Asia/Kathmandu'].find((z) => offsetAt(Date.now(), z) !== offsetAt(Date.now(), browserZone()))!

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
/** GateX's reads as sent (each end RFC 3339 with the zone's offset), and with their window on the wall clock. */
const gxRaw = (name: string) => cap.where('GET', `/gatex/admin/dashboard/${name}`)
const gx = (name: string) => gxRaw(name).map(onWall)
const up =(name: string) => cap.where('GET', `/admin/dashboard/${name}`).filter((c) => !c.url.includes('/gatex/'))
const text = (sel: string) => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const chartTitle = (box: string, label: string) => $$(`[data-test=${box}] [data-test=chart-hover]`).find((e) => e.getAttribute('title')!.startsWith(label))?.getAttribute('title') ?? ''

const ready = async () => {
  await waitFor(() => !!$('[data-test=dash-refresh]') && !$('[data-test=dash-refresh]')!.hasAttribute('aria-busy') && !!$('[data-test=usage-ranking]') && $('[data-test=usage-ranking]')!.getAttribute('data-state') !== 'loading')
  await flushPromises()
}
async function mount(url: string, zone: string | null = SERVER) {
  cap = captureRequests()
  const r = await mountView(PlatformDashboardView, '/platform/dashboard', 'admin@gatex.dev', 0, url, async () => setMockServerTimezone(zone))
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
  setServerZone(null)
})

const DAY = '/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=hour'

describe('the dashboard works in the server\'s zone, whatever the browser\'s', () => {
  it('the public settings name the zone; every dashboard read asks in it, and the window is the typed wall time of that zone', async () => {
    expect(offsetAt(Date.now(), SERVER)).not.toBe(offsetAt(Date.now(), browserZone()))
    await mount(DAY)
    for (const c of [...gx('models'), ...gx('latency-summary'), ...gx('latency-trend'), ...gx('ranking'), ...up('trend')]) expect(c.params.timezone, c.url).toBe(SERVER)
    expect(gx('models')[0].params).toMatchObject({ start_time: '2026-11-20T00:00', end_time: '2026-11-21T00:00' })
    // as sent: RFC 3339 with the server zone's offset (a half or three quarters past)
    expect(gxRaw('models')[0].params.start_time).toMatch(/^2026-11-20T00:00:00\+05:(30|45)$/)
    expect(gxRaw('models')[0].params).toMatchObject({ start_time: rfc3339Text(wallToMs(2026, 11, 20, 0, 0, SERVER), SERVER), end_time: rfc3339Text(wallToMs(2026, 11, 21, 0, 0, SERVER), SERVER) })
    expect(up('trend')[0].params).toMatchObject({ start_date: '2026-11-20', end_date: '2026-11-20' })
    expect(cap.where('GET', '/settings/public').length).toBeGreaterThan(0)
  })

  it('buckets line up: the day\'s three request hours are where the server put them, nothing shifted by the browser\'s offset', async () => {
    await mount(DAY)
    expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(24)
    // 09:20, 10:20 and 15:20 of the server's day are the three hours with requests; their neighbours have none
    for (const hour of ['09', '10', '15']) expect(chartTitle('dash-token-trend', `11-20 ${hour}:00`), hour).not.toMatch(/输入 0 ·/)
    for (const hour of ['00', '08', '11', '14', '16', '23']) expect(chartTitle('dash-token-trend', `11-20 ${hour}:00`), hour).toMatch(/输入 0 ·/)
    // the latency of an hour is that hour's: the value the server computed for the 09:00 bucket; an hour without requests is a gap
    const lat = await getLatencyTrend({ start_time: '2026-11-20T00:00', end_time: '2026-11-21T00:00', granularity: 'hour' })
    const ms = lat.buckets.find((b) => b.date === '2026-11-20 09:00')!.ttft_p50_ms!
    expect(chartTitle('dash-ttft-trend', '11-20 09:00')).toContain(`TTFT P50 ${Math.round(ms)}ms`)
    expect(chartTitle('dash-ttft-trend', '11-20 11:00')).toContain('TTFT P50 -')
  })

  it('the totals are the window\'s: 15 requests in the server\'s day, the same as the model split, the cards and the ranking', async () => {
    await mount(DAY)
    expect(text('[data-test=dash-requests]')).toBe('15')
    const col = $$('[data-test=ranking-table] thead th').findIndex((h) => h.textContent!.trim() === '请求数')
    const rank = $$('[data-test=ranking-table] tbody tr.gx-tr').map((r) => Number(r.children[col]!.textContent!.replace(/,/g, '')))
    expect(rank.reduce((s, n) => s + n, 0)).toBe(15)
    // (page 1 holds every row with usage, so the sum over it is the whole)
    const active = Number(/其中 (\d+) 人有用量/.exec(text('[data-test=usage-ranking]'))![1])
    expect(rank.filter((n) => n > 0)).toHaveLength(active)
  })

  it('a window that starts at a half hour in the server\'s zone keeps its first hour; the chart has a column for it', async () => {
    await mount('/platform/dashboard?start=2026-11-20T09:30&end=2026-11-20T11:00&granularity=hour')
    // 09:00 (the hour it starts in) and 10:00; 11:00 is the end
    expect($$('[data-test=dash-token-trend] [data-test=chart-hover]')).toHaveLength(2)
    expect(chartTitle('dash-token-trend', '11-20 09:00')).not.toBe('')
    // the 09:20 requests are before the window: its figures start with the 10:20 ones; the chart's 09:00 hour is upstream's whole hour
    expect(text('[data-test=dash-requests]')).toBe('5')
  })

  it('a preset is a day of the server\'s zone: today starts at the server\'s midnight', async () => {
    await mount(DAY)
    click($('[data-test=dash-presets] [data-value=today]'))
    // the window and its comparison (yesterday up to the same time) are read
    await waitFor(() => gx('models').length === 4)
    await ready()
    expect(gx('models')[2].params.start_time).toBe(`${dayText(Date.now(), SERVER)}T00:00`)
    expect(gx('models')[3].params.start_time).toBe(`${dayText(Date.now() - 86_400_000, SERVER)}T00:00`)
  })

  it('the zone is named beside the window when it is not the browser\'s, and not when it is', async () => {
    await mount(DAY)
    expect(text('[data-test=dash-zone]')).toBe(offsetLabel(SERVER))
    cleanup()
    cap.stop()
    await mount(DAY, null)
    expect($('[data-test=dash-zone]')).toBeNull()
  })

  it('where the clock is set back (Los Angeles, 11-01), the last hour at the SECOND 01:30 is an hour: 01:30 PDT ~ 01:30 PST, read without a 400', async () => {
    const LA = 'America/Los_Angeles'
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      // 09:30 UTC is 01:30 PST, the second time the clock shows 01:30 that night
      vi.setSystemTime(Date.parse('2026-11-01T09:30:00Z'))
      await mount('/platform/dashboard?range=1h', LA)
      const read = gxRaw('usage-trend')[0].params
      expect(read).toMatchObject({ start_time: '2026-11-01T01:30:00-07:00', end_time: '2026-11-01T01:30:00-08:00', granularity: 'minute', timezone: LA })
      expect(Date.parse(String(read.end_time)) - Date.parse(String(read.start_time))).toBe(3_600_000)
      // its comparison: the hour before, 00:30 ~ 01:30 PDT
      expect(gxRaw('latency-summary').map((c) => c.params.start_time)).toContain('2026-11-01T00:30:00-07:00')
      // every block answered (a 400 is an error with its retry in its block); the hour's minutes are dashboardHours.test's
      expect($$('[data-test$="-error"]').map((e) => e.getAttribute('data-test'))).toEqual([])
    } finally {
      vi.useRealTimers()
    }
  })

  it('the model page and the user pages ask in it too', async () => {
    cap = captureRequests()
    await mountView(DashboardModelView, '/platform/dashboard/models', 'admin@gatex.dev', 0, '/platform/dashboard/models?model=gpt-5&start=2026-11-20T09:00&end=2026-11-20T10:00&granularity=hour', async () => setMockServerTimezone(SERVER))
    await waitFor(() => !!$('[data-test=drill-card-requests]'))
    expect(gx('models')[0].params).toMatchObject({ timezone: SERVER, start_time: '2026-11-20T09:00' })
    expect(up('trend')[0].params).toMatchObject({ timezone: SERVER, start_date: '2026-11-20' })
    expect(text('[data-test=drill-card-requests] [data-test=stat-value]')).toBe('2')
    click($('[data-test=dash-refresh]'))
    await flushPromises()
  })
})
