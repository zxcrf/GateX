import { afterEach, describe, expect, it } from 'vitest'
import { setServerZone } from '@/utils/serverZone'
import { wallToMs } from '@/utils/zoned'
import { bucketKeys, fieldRange, gatexWindow, hourlyAllowed, localInput, pickedRange, presetRange, rangeFromQuery, rangeIssue, rangeQuery, rollingRange, upstreamDays, windowTrend } from '../dashboardRange'
import { latencyRows, rateOfTpot, rateRow, rateText, sumModels, tokensPerSecond, tpotShown, tpotText, trendRows } from '../dashboardMetrics'

// The dashboards work in the server's zone whatever the browser's is: every case runs in several, whole-hour and
// half-hour ones, west and east, and must come out the same on the wall clock.
const ZONES = ['UTC', 'Asia/Shanghai', 'Asia/Kolkata', 'Asia/Kathmandu', 'America/Los_Angeles']

afterEach(() => setServerZone(null))

describe.each(ZONES)('in the zone %s', (zone) => {
  const at = (y: number, mo: number, d: number, h = 0, mi = 0) => new Date(wallToMs(y, mo, d, h, mi, zone))
  const use = () => setServerZone(zone)

  describe('one window, two backends', () => {
    // the zone's offset in late November (Los Angeles is on PST by then)
    const OFFSET: Record<string, string> = { UTC: '+00:00', 'Asia/Shanghai': '+08:00', 'Asia/Kolkata': '+05:30', 'Asia/Kathmandu': '+05:45', 'America/Los_Angeles': '-08:00' }

    it('11-20 00:00 ~ 11-21 00:00: GateX takes it as it is (RFC 3339, the zone\'s offset), upstream takes only 11-20 (its end day is included)', () => {
      use()
      const r = { start: at(2026, 11, 20), end: at(2026, 11, 21) }
      const w = gatexWindow(r)
      expect(w).toEqual({ start_time: `2026-11-20T00:00:00${OFFSET[zone]}`, end_time: `2026-11-21T00:00:00${OFFSET[zone]}` })
      expect([Date.parse(w.start_time), Date.parse(w.end_time)]).toEqual([r.start.getTime(), r.end.getTime()])
      expect(upstreamDays(r)).toEqual({ start_date: '2026-11-20', end_date: '2026-11-20' })
    })

    it('a window that does not end at midnight reaches the day it ends in', () => {
      use()
      const r = { start: at(2026, 11, 20, 14, 30), end: at(2026, 11, 21, 14, 30) }
      expect(gatexWindow(r)).toEqual({ start_time: `2026-11-20T14:30:00${OFFSET[zone]}`, end_time: `2026-11-21T14:30:00${OFFSET[zone]}` })
      expect(upstreamDays(r)).toEqual({ start_date: '2026-11-20', end_date: '2026-11-21' })
    })

    it('a window ending one minute after midnight needs the next day; one ending at 23:59 does not', () => {
      use()
      expect(upstreamDays({ start: at(2026, 11, 20), end: at(2026, 11, 21, 0, 1) }).end_date).toBe('2026-11-21')
      expect(upstreamDays({ start: at(2026, 11, 20), end: at(2026, 11, 20, 23, 59) }).end_date).toBe('2026-11-20')
    })

    it('upstream hourly buckets are cut to the window: the first hour whole, the end exclusive', () => {
      use()
      const points = ['2026-11-20 09:00', '2026-11-20 14:00', '2026-11-20 15:00', '2026-11-21 14:00', '2026-11-21 15:00'].map((date) => ({ date }))
      const r = { start: at(2026, 11, 20, 14, 30), end: at(2026, 11, 21, 14, 30) }
      expect(windowTrend(points, r).map((p) => p.date)).toEqual(['2026-11-20 14:00', '2026-11-20 15:00', '2026-11-21 14:00'])
      // a window from 15:30: the 15:00 hour is its first (kept whole), 14:00 is out
      expect(windowTrend(points, { start: at(2026, 11, 20, 15, 30), end: at(2026, 11, 21, 14, 30) }).map((p) => p.date)).toEqual(['2026-11-20 15:00', '2026-11-21 14:00'])
      // daily buckets are whole days and stay
      expect(windowTrend([{ date: '2026-11-20' }, { date: '2026-11-21' }], r)).toHaveLength(2)
    })

    it('the first hour of a window that starts at a half hour is its own hour, in a zone of half-hour offset too', () => {
      use()
      const keys = bucketKeys({ start: at(2026, 11, 20, 22, 30), end: at(2026, 11, 21, 1, 0) }, 'hour')
      expect(keys).toEqual(['2026-11-20 22:00', '2026-11-20 23:00', '2026-11-21 00:00'])
      const points = keys.map((date) => ({ date }))
      expect(windowTrend(points, { start: at(2026, 11, 20, 22, 30), end: at(2026, 11, 21, 1, 0) })).toHaveLength(3)
    })

    it('the grid of a window: every hour (or day) of it, the end exclusive', () => {
      use()
      expect(bucketKeys({ start: at(2026, 11, 20), end: at(2026, 11, 22) }, 'day')).toEqual(['2026-11-20', '2026-11-21'])
      expect(bucketKeys({ start: at(2026, 11, 20, 9), end: at(2026, 11, 20, 12) }, 'hour')).toEqual(['2026-11-20 09:00', '2026-11-20 10:00', '2026-11-20 11:00'])
    })
  })

  describe('the window and its limits', () => {
    it('hours only for at most seven days; at most 93 days; the end after the start', () => {
      use()
      // (a week of milliseconds, as the server counts it: not across a clock change)
      expect(hourlyAllowed({ start: at(2026, 10, 12), end: at(2026, 10, 19) })).toBe(true)
      expect(hourlyAllowed({ start: at(2026, 10, 12), end: at(2026, 10, 19, 0, 1) })).toBe(false)
      expect(rangeIssue({ start: at(2026, 7, 1), end: at(2026, 11, 2) })).toBe('long')
      expect(rangeIssue({ start: at(2026, 8, 1), end: at(2026, 10, 31) })).toBe('')
      expect(rangeIssue({ start: at(2026, 11, 2), end: at(2026, 11, 2) })).toBe('order')
      expect(rangeIssue({ start: at(2026, 11, 1), end: at(2026, 11, 2) })).toBe('')
    })

    it('presets are the zone\'s days: yesterday ends at today\'s midnight there, last 7 days starts six days back, last 24 hours rolls', () => {
      use()
      const now = at(2026, 11, 23, 11, 2)
      expect(presetRange('yesterday', now)).toMatchObject({ start: at(2026, 11, 22), end: at(2026, 11, 23), rolling: false })
      expect(presetRange('today', now)).toMatchObject({ start: at(2026, 11, 23), end: now })
      expect(presetRange('last7d', now).start).toEqual(at(2026, 11, 17))
      expect(presetRange('thisMonth', now).start).toEqual(at(2026, 11, 1))
      expect(presetRange('lastMonth', now)).toMatchObject({ start: at(2026, 10, 1), end: at(2026, 11, 1) })
      expect(presetRange('last24h', now)).toMatchObject({ start: at(2026, 11, 22, 11, 2), end: at(2026, 11, 23, 11, 2), rolling: true })
    })

    it('the address names a quick range (range=today, 24h ...) and keeps any other window by its start and end; an unusable one is today so far', () => {
      use()
      const fixed = { start: at(2026, 11, 20, 14, 30), end: at(2026, 11, 21), rolling: false }
      const now = at(2026, 11, 23, 11, 2)
      expect(rangeQuery(fixed)).toEqual({ start: '2026-11-20T14:30', end: '2026-11-21T00:00' })
      expect(rangeQuery(rollingRange())).toEqual({ range: '24h' })
      for (const [key, token] of [['today', 'today'], ['yesterday', 'yesterday'], ['last7d', '7d'], ['last14d', '14d'], ['last30d', '30d'], ['thisMonth', 'month'], ['lastMonth', 'lastmonth'], ['last24h', '24h']] as const) {
        expect(rangeQuery(presetRange(key, now))).toEqual({ range: token })
        // opening it later is that quick range computed from the clock of that moment
        const later = at(2026, 11, 25, 9, 0)
        expect(rangeFromQuery({ range: token }, later)).toMatchObject({ preset: key, start: presetRange(key, later).start, end: presetRange(key, later).end })
      }
      expect(rangeFromQuery({ start: '2026-11-20T14:30', end: '2026-11-21T00:00' })).toMatchObject({ start: fixed.start, end: fixed.end, rolling: false })
      for (const q of [{}, { start: 'nonsense', end: '2026-11-21T00:00' }, { start: '2026-11-21T00:00', end: '2026-11-20T00:00' }, { start: '2026-02-30T00:00', end: '2026-03-02T00:00' }, { range: 'nonsense' }]) {
        const r = rangeFromQuery(q as Record<string, string>, now)
        expect(r).toMatchObject({ preset: 'today', rolling: false, open: true, start: at(2026, 11, 23), end: now })
      }
    })

    it('the first minute of the day: today so far is that minute, never an empty window', () => {
      use()
      const midnight = at(2026, 11, 23)
      const r = presetRange('today', midnight)
      expect(r.end.getTime() - r.start.getTime()).toBe(60_000)
      expect(rangeIssue(r)).toBe('')
      // the two fields from that midnight to the next one
      const picked = fieldRange(midnight, at(2026, 11, 24), midnight)
      expect(picked.end.getTime() - picked.start.getTime()).toBe(60_000)
      expect(rangeIssue(picked)).toBe('')
      // at half past: up to now
      expect(presetRange('today', at(2026, 11, 23, 0, 30)).end.getTime()).toBe(at(2026, 11, 23, 0, 30).getTime())
    })

    it('a window picked by hand that is exactly the last 24 hours up to now is the rolling one', () => {
      use()
      const now = at(2026, 11, 23, 11, 2)
      expect(pickedRange(at(2026, 11, 22, 11, 2), now, now).rolling).toBe(true)
      expect(pickedRange(at(2026, 11, 22, 11, 0), now, now).rolling).toBe(false)
    })

    it('an instant is read on the zone\'s wall clock, not the machine\'s', () => {
      use()
      expect(localInput(at(2026, 11, 20, 14, 30))).toBe('2026-11-20T14:30')
    })
  })
})

describe('the figures', () => {
  const p = (date: string, over: Record<string, number>) => ({ date, requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0, actual_cost: 0, ...over })
  const m = (model: string, over: Record<string, number>) => ({ model, requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0, actual_cost: 0, ...over })

  it('totals of the model split: input includes the cache, ISL and OSL are per request, the hit rate is cache read over input', () => {
    const t = sumModels([m('a', { requests: 2, input_tokens: 600, cache_creation_tokens: 100, cache_read_tokens: 300, output_tokens: 200 }), m('b', { requests: 2, input_tokens: 400, cache_read_tokens: 100, output_tokens: 600 })])
    expect(t).toMatchObject({ requests: 4, totalInput: 1500, output: 800, total: 2300, cacheRead: 400, isl: 375, osl: 200 })
    expect(t.cacheHitRate).toBeCloseTo((400 / 1500) * 100)
  })

  it('a chosen model is its row alone', () => {
    const rows = [m('a', { requests: 2, input_tokens: 10, output_tokens: 5 }), m('b', { requests: 3, input_tokens: 20, output_tokens: 7 })]
    expect(sumModels(rows, 'b')).toMatchObject({ requests: 3, total: 27 })
    expect(sumModels(rows, 'nobody').requests).toBe(0)
  })

  it('no requests: no ISL, no OSL, hit rate 0 and never NaN', () => {
    const t = sumModels([])
    expect(t.isl).toBeUndefined()
    expect(t.cacheHitRate).toBe(0)
  })

  it('trend rows: tokens and latency meet on the bucket key; a bucket without latency is a gap, one without anything is empty', () => {
    const rows = trendRows(['2026-11-20 09:00', '2026-11-20 10:00', '2026-11-20 11:00'], [p('2026-11-20 09:00', { requests: 1, input_tokens: 100, output_tokens: 50, cache_read_tokens: 100 })], [
      { date: '2026-11-20 09:00', average_ttft_ms: 300, ttft_sample_count: 2, average_duration_ms: 2000 },
      { date: '2026-11-20 10:00', average_ttft_ms: null, ttft_sample_count: 0, average_duration_ms: 900 },
      { date: '2026-11-20 13:00', average_ttft_ms: 999, ttft_sample_count: 1, average_duration_ms: 1 }
    ])
    expect(rows.map((r) => r.label)).toEqual(['11-20 09:00', '11-20 10:00', '11-20 11:00'])
    expect(rows[0]).toMatchObject({ totalTokens: 250, avgTtft: 300, hitRate: 50 })
    expect(rows[1]).toMatchObject({ totalTokens: 0, avgTtft: null, avgDuration: 900 })
    expect(rows[2]).toMatchObject({ totalTokens: 0, avgTtft: null })
  })

  it('Token/s is 1000 / TPOT: 25ms is 40; no TPOT (null, zero, negative) is no rate', () => {
    expect(tokensPerSecond(25)).toBe(40)
    expect(tokensPerSecond(8)).toBe(125)
    expect(tokensPerSecond(0)).toBeNull()
    expect(tokensPerSecond(-3)).toBeNull()
    expect(tokensPerSecond(null)).toBeNull()
    expect(tokensPerSecond(undefined)).toBeNull()
    expect(tokensPerSecond(Number.NaN)).toBeNull()
  })

  it('TPOT is written with one decimal below ten milliseconds and whole above; the rate is computed from what is written', () => {
    expect(tpotShown(3.25)).toBe(3.3)
    expect(tpotShown(25.4)).toBe(25)
    expect(tpotShown(10.4)).toBe(10)
    expect(tpotShown(0.04)).toBeNull()
    expect(tpotShown(0)).toBeNull()
    expect(tpotShown(null)).toBeNull()
    expect(tpotText(3.25)).toBe('3.3ms')
    expect(tpotText(25.4)).toBe('25ms')
    expect(tpotText(11)).toBe('11ms')
    expect(tpotText(9.96)).toBe('10.0ms')
    expect(tpotText(0)).toBe('—')
    expect(tpotText(null)).toBe('—')
    // each displayed pair round-trips: 1000 / the TPOT as written is the rate as written
    expect(rateText(rateOfTpot(25))).toBe('40.0')
    expect(rateText(rateOfTpot(25.4))).toBe('40.0')
    expect(rateText(rateOfTpot(3.25))).toBe('303')
    expect(rateText(rateOfTpot(11))).toBe('90.9')
    expect(rateText(rateOfTpot(9.96))).toBe('100')
    expect(rateOfTpot(0)).toBeNull()
    expect(rateOfTpot(null)).toBeNull()
    for (const ms of [3.25, 3.31, 4.96, 7.04, 9.96, 10.4, 11, 25.4, 99.5, 250]) {
      const shown = Number(tpotText(ms).replace('ms', ''))
      expect(rateText(rateOfTpot(ms)), String(ms)).toBe(rateText(1000 / shown))
    }
  })

  it('the Token/s row sits under TPOT and is 1000 / TPOT column by column; a null or 0 TPOT is a dash', () => {
    const stats = (p50: number | null, p90: number | null, p95: number | null) => ({ sample_count: 5, avg_ms: p50, p50_ms: p50, p90_ms: p90, p95_ms: p95, p99_ms: p95 })
    const ttft = stats(300, 400, 500)
    const labels = { ttft: 'TTFT', tpot: 'TPOT', rate: 'Token/s', duration: '请求耗时' }
    const rows = latencyRows({ ttft, tpot: stats(25, 50, 100), duration: ttft }, labels)
    expect(rows.map((r) => r.label)).toEqual(['TTFT', 'TPOT', 'Token/s', '请求耗时'])
    expect(rows[1].cells).toEqual(['25ms', '50ms', '100ms'])
    // 25ms -> 40, 50ms -> 20, 100ms -> 10, written as the rate is elsewhere
    expect(rows[2].cells).toEqual(['40.0', '20.0', '10.0'])
    expect(latencyRows({ ttft, tpot: stats(25, 0, null), duration: ttft }, labels)[2].cells).toEqual(['40.0', '—', '—'])
    expect(latencyRows({ ttft, tpot: stats(8, 4, 2), duration: ttft }, labels)[2].cells).toEqual(['125', '250', '500'])
  })

  it('percentile rows: P50, P90, P95 only; a metric without sample has no row (no TPOT sample: no Token/s row either)', () => {
    const none = { sample_count: 0, avg_ms: null, p50_ms: null, p90_ms: null, p95_ms: null, p99_ms: null }
    const some = { sample_count: 5, avg_ms: 300, p50_ms: 300, p90_ms: 460, p95_ms: 1480, p99_ms: 496 }
    const rows = latencyRows({ ttft: some, tpot: none, duration: some }, { ttft: 'TTFT', tpot: 'TPOT', rate: 'Token/s', duration: '请求耗时' })
    expect(rows.map((r) => r.label)).toEqual(['TTFT', '请求耗时'])
    expect(rows[0].cells).toEqual(['300ms', '460ms', '1.5s'])
    expect(rateRow({ sample_count: 0, avg: null, p50: null, p90: null, p95: null, p99: null }, 'Token/s')).toBeNull()
    expect(rateRow({ sample_count: 3, avg: 18.33, p50: 20, p90: 12, p95: 11, p99: 10.2 }, 'Token/s')?.cells).toEqual(['20.0', '12.0', '11.0'])
  })
})
