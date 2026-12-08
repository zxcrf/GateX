import { afterEach, describe, expect, it } from 'vitest'
import { setServerZone } from '@/utils/serverZone'
import { wallToMs } from '@/utils/zoned'
import {
  bucketKeys,
  bucketLabel,
  bucketLabels,
  defaultGranularity,
  fieldRange,
  fitGranularity,
  granularityAllowed,
  granularityFor,
  granularityFromQuery,
  localInput,
  pickedRange,
  presetRange,
  previousWindow,
  rangeFromQuery,
  rangeIssue,
  rangeQuery,
  refreshedRange,
  shiftRange,
  type DashRange
} from '../dashboardRange'
import { trendRows } from '../dashboardMetrics'

// Windows to the hour and buckets to the minute, on the dashboard's wall clock whatever the browser's: every case runs
// in several zones (half-hour and 45-minute offsets, and one that changes its clocks in 2026: Los Angeles, on 03-08 and 11-01).
const ZONES = ['UTC', 'Asia/Shanghai', 'Asia/Kolkata', 'Asia/Kathmandu', 'America/Los_Angeles']
const HOUR = 3_600_000

afterEach(() => setServerZone(null))

describe.each(ZONES)('in the zone %s', (zone) => {
  const at = (y: number, mo: number, d: number, h = 0, mi = 0) => new Date(wallToMs(y, mo, d, h, mi, zone))
  const use = () => setServerZone(zone)
  const text = (w: { start: Date; end: Date }) => `${localInput(w.start)} ~ ${localInput(w.end)}`
  const range = (start: Date, end: Date, rolling = false, open = false): DashRange => ({ start, end, rolling, ...(open ? { open } : {}) })
  const NOW = () => at(2026, 11, 20, 14, 37)

  describe('the last hour and the last 6 hours', () => {
    it('roll up to now, to the minute; are named range=1h / 6h; an address reads them again from the clock', () => {
      use()
      const h1 = presetRange('last1h', NOW())
      expect(h1).toMatchObject({ rolling: true, open: true, preset: 'last1h' })
      expect(text(h1)).toBe('2026-11-20T13:37 ~ 2026-11-20T14:37')
      const h6 = presetRange('last6h', NOW())
      expect(text(h6)).toBe('2026-11-20T08:37 ~ 2026-11-20T14:37')
      expect(rangeQuery(h1)).toEqual({ range: '1h' })
      expect(rangeQuery(h6)).toEqual({ range: '6h' })
      const later = at(2026, 11, 20, 18, 5)
      expect(text(rangeFromQuery({ range: '1h' }, later))).toBe('2026-11-20T17:05 ~ 2026-11-20T18:05')
      expect(rangeFromQuery({ range: '6h' }, later)).toMatchObject({ preset: 'last6h', rolling: true })
    })

    it('a refresh moves them to the new now; their comparison is the same hours straight before (较上期), even from midnight', () => {
      use()
      const r = presetRange('last6h', NOW())
      const next = refreshedRange(r, at(2026, 11, 20, 15, 2))
      expect(text(next)).toBe('2026-11-20T09:02 ~ 2026-11-20T15:02')
      expect(next.preset).toBe('last6h')
      const p = previousWindow(r)
      expect(text(p)).toBe('2026-11-20T02:37 ~ 2026-11-20T08:37')
      expect(p.label).toBe('previous')
      // at 01:00 the last hour starts at midnight: still the hour before, not a day
      const night = presetRange('last1h', at(2026, 11, 20, 1, 0))
      expect(text(previousWindow(night))).toBe('2026-11-19T23:00 ~ 2026-11-20T00:00')
      expect(text(shiftRange(night, -1, at(2026, 11, 20, 1, 0))!)).toBe('2026-11-19T23:00 ~ 2026-11-20T00:00')
    })

    it('the arrows: back an hour as a fixed window, nothing later; forward to now it rolls again (and is named again)', () => {
      use()
      const r = presetRange('last1h', NOW())
      expect(shiftRange(r, 1, NOW())).toBeNull()
      const back = shiftRange(r, -1, NOW())!
      expect(back.rolling).toBe(false)
      expect(text(back)).toBe('2026-11-20T12:37 ~ 2026-11-20T13:37')
      expect(rangeQuery(back)).toEqual({ start: '2026-11-20T12:37', end: '2026-11-20T13:37' })
      const again = shiftRange(back, 1, NOW())!
      expect(again.rolling).toBe(true)
      expect(rangeQuery(again)).toEqual({ range: '1h' })
      // a window picked exactly 6 hours up to now is the rolling one
      expect(rangeQuery(pickedRange(at(2026, 11, 20, 8, 37), NOW(), NOW()))).toEqual({ range: '6h' })
      expect(pickedRange(at(2026, 11, 20, 9, 0), NOW(), NOW()).rolling).toBe(false)
    })
  })

  describe('a window to the hour', () => {
    it('the two fields: from the start to the end; an end at or after now runs up to now; a start in the future is no window', () => {
      use()
      expect(text(fieldRange(at(2026, 11, 20, 9), at(2026, 11, 20, 12), NOW()))).toBe('2026-11-20T09:00 ~ 2026-11-20T12:00')
      const open = fieldRange(at(2026, 11, 20, 9), at(2026, 11, 20, 15), NOW())
      expect(text(open)).toBe('2026-11-20T09:00 ~ 2026-11-20T14:37')
      expect(open.open).toBe(true)
      // up to now it is named by its start alone, and read up to now when the address is opened
      expect(rangeQuery(open)).toEqual({ start: '2026-11-20T09:00' })
      expect(rangeIssue(fieldRange(at(2026, 11, 20, 15), at(2026, 11, 20, 16), NOW()))).toBe('order')
      expect(rangeIssue(fieldRange(at(2026, 11, 20, 12), at(2026, 11, 20, 12), NOW()))).toBe('order')
      expect(rangeIssue(fieldRange(at(2026, 11, 20, 12), at(2026, 11, 20, 9), NOW()))).toBe('order')
      // given the clock, a start later than now has its own reason; the start of the hour now is in is not later
      expect(rangeIssue(fieldRange(at(2026, 11, 20, 15), at(2026, 11, 20, 16), NOW()), NOW())).toBe('future')
      expect(rangeIssue(fieldRange(at(2026, 11, 20, 15), at(2026, 11, 20, 9), NOW()), NOW())).toBe('future')
      expect(rangeIssue(fieldRange(at(2026, 11, 20, 14), at(2026, 11, 20, 16), NOW()), NOW())).toBe('')
      expect(rangeIssue(fieldRange(at(2026, 11, 20, 12), at(2026, 11, 20, 9), NOW()), NOW())).toBe('order')
    })

    it('survives the address: a closed window by its start and end', () => {
      use()
      const r = fieldRange(at(2026, 11, 20, 9), at(2026, 11, 20, 12), NOW())
      const q = rangeQuery(r)
      expect(q).toEqual({ start: '2026-11-20T09:00', end: '2026-11-20T12:00' })
      expect(text(rangeFromQuery(q, NOW()))).toBe('2026-11-20T09:00 ~ 2026-11-20T12:00')
    })

    it('the arrows move it by its own length; forward stops at now', () => {
      use()
      const r = range(at(2026, 11, 20, 9), at(2026, 11, 20, 12))
      expect(text(shiftRange(r, -1, NOW())!)).toBe('2026-11-20T06:00 ~ 2026-11-20T09:00')
      const on = shiftRange(r, 1, NOW())!
      expect(text(on)).toBe('2026-11-20T12:00 ~ 2026-11-20T14:37')
      expect(on.open).toBe(true)
      expect(shiftRange(on, 1, NOW())).toBeNull()
      // back from a window up to now: its length up to whole hours, so ‹ › ‹ lands where it started
      expect(text(shiftRange(on, -1, NOW())!)).toBe('2026-11-20T09:00 ~ 2026-11-20T12:00')
      const picked = fieldRange(at(2026, 11, 20, 9), at(2026, 11, 20, 15), NOW())
      expect(text(picked)).toBe('2026-11-20T09:00 ~ 2026-11-20T14:37')
      expect(text(shiftRange(picked, -1, NOW())!)).toBe('2026-11-20T03:00 ~ 2026-11-20T09:00')
      // its comparison keeps the exact length: the same minutes on either side
      expect(text(previousWindow(picked))).toBe('2026-11-20T03:23 ~ 2026-11-20T09:00')
      // a rolling window is whole hours already
      expect(text(shiftRange(presetRange('last6h', NOW()), -1, NOW())!)).toBe('2026-11-20T02:37 ~ 2026-11-20T08:37')
      // some hours from midnight of a past day are hours too, not that day; back is its comparison
      const night = range(at(2026, 11, 19), at(2026, 11, 19, 6))
      expect(text(shiftRange(night, -1, NOW())!)).toBe('2026-11-18T18:00 ~ 2026-11-19T00:00')
      expect(text(previousWindow(night))).toBe(text(shiftRange(night, -1, NOW())!))
      expect(text(shiftRange(night, 1, NOW())!)).toBe('2026-11-19T06:00 ~ 2026-11-19T12:00')
      // today so far (from midnight, up to now) still gives way to yesterday whole
      expect(text(shiftRange(range(at(2026, 11, 20), NOW(), false, true), -1, NOW())!)).toBe('2026-11-19T00:00 ~ 2026-11-20T00:00')
    })

    it('its comparison is the same length straight before, hours from midnight too: where ‹ goes; only a window of days compares by days', () => {
      use()
      const p = previousWindow(range(at(2026, 11, 20, 9), at(2026, 11, 20, 12)))
      expect(text(p)).toBe('2026-11-20T06:00 ~ 2026-11-20T09:00')
      expect(p.label).toBe('previous')
      const night = previousWindow(range(at(2026, 11, 19), at(2026, 11, 19, 6)))
      expect(text(night)).toBe('2026-11-18T18:00 ~ 2026-11-19T00:00')
      expect(night.label).toBe('previous')
      // for every closed window, and the rolling ones, the comparison is the window ‹ goes to
      for (const w of [range(at(2026, 11, 20, 9), at(2026, 11, 20, 12)), range(at(2026, 11, 19), at(2026, 11, 19, 6)), range(at(2026, 11, 18), at(2026, 11, 20)), presetRange('yesterday', NOW()), presetRange('last6h', NOW()), presetRange('last24h', NOW())]) {
        expect(text(previousWindow(w)), text(w)).toBe(text(shiftRange(w, -1, NOW())!))
      }
      // days to now (today so far, the last 7 days): yesterday up to the same time; ‹ is the whole days before
      const today = presetRange('today', NOW())
      expect(text(previousWindow(today))).toBe('2026-11-19T00:00 ~ 2026-11-19T14:37')
      expect(text(shiftRange(today, -1, NOW())!)).toBe('2026-11-19T00:00 ~ 2026-11-20T00:00')
    })
  })

  describe('the granularity of a window', () => {
    it('minutes up to 24 hours, hours up to 7 days, days always', () => {
      use()
      const s = at(2026, 11, 20)
      const w = (ms: number) => ({ start: s, end: new Date(s.getTime() + ms) })
      expect(granularityAllowed('minute', w(24 * HOUR))).toBe(true)
      expect(granularityAllowed('minute', w(24 * HOUR + 60_000))).toBe(false)
      expect(granularityAllowed('hour', w(7 * 24 * HOUR))).toBe(true)
      expect(granularityAllowed('hour', w(7 * 24 * HOUR + 60_000))).toBe(false)
      expect(granularityAllowed('day', w(90 * 24 * HOUR))).toBe(true)
    })

    it('a quick range opens with its own: the last hour and six by the minute, today, yesterday and the last 24 hours by the hour, a week or a month by the day', () => {
      use()
      const of = (k: Parameters<typeof presetRange>[0], now = NOW()) => defaultGranularity(presetRange(k, now))
      expect([of('last1h'), of('last6h'), of('today'), of('yesterday'), of('last24h'), of('last7d'), of('last14d'), of('last30d'), of('thisMonth'), of('lastMonth')]).toEqual([
        'minute',
        'minute',
        'hour',
        'hour',
        'hour',
        'day',
        'day',
        'day',
        'day',
        'day'
      ])
      // today at five in the morning is five hours, and still by the hour; the last 7 days are by the day whatever their length
      expect(of('today', at(2026, 11, 20, 5))).toBe('hour')
      expect(of('last7d', at(2026, 11, 20, 0, 30))).toBe('day')
    })

    it('a window picked by hand opens by the minute up to 6 hours, by the hour up to 2 days, by the day beyond', () => {
      use()
      const s = at(2026, 11, 20)
      const w = (ms: number) => ({ start: s, end: new Date(s.getTime() + ms) })
      expect(defaultGranularity(w(HOUR))).toBe('minute')
      expect(defaultGranularity(w(6 * HOUR))).toBe('minute')
      expect(defaultGranularity(w(6 * HOUR + 60_000))).toBe('hour')
      expect(defaultGranularity(w(48 * HOUR))).toBe('hour')
      expect(defaultGranularity(w(48 * HOUR + 60_000))).toBe('day')
      expect(defaultGranularity(w(7 * 24 * HOUR))).toBe('day')
      // (by the hour is still allowed there, up to 7 days)
      expect(granularityAllowed('hour', w(7 * 24 * HOUR))).toBe(true)
    })

    it('a change of window keeps the granularity while it is allowed; a window picked of another kind takes its default; an address asks only for what the window allows', () => {
      use()
      const three = { start: at(2026, 11, 20, 9), end: at(2026, 11, 20, 12) }
      const four = { start: at(2026, 11, 20, 9), end: at(2026, 11, 20, 13) }
      const day = { start: at(2026, 11, 20), end: at(2026, 11, 21) }
      const twoDays = { start: at(2026, 11, 20), end: at(2026, 11, 22) }
      expect(fitGranularity('minute', twoDays)).toBe('hour')
      expect(fitGranularity('hour', twoDays)).toBe('hour')
      expect(fitGranularity('minute', day)).toBe('minute')
      // from a day (by the hour) to three hours: their default; three hours read by the hour, made four: still by the hour
      expect(granularityFor(three, day, 'hour')).toBe('minute')
      expect(granularityFor(four, three, 'hour')).toBe('hour')
      expect(granularityFor(twoDays, day, 'minute')).toBe('hour')
      expect(granularityFromQuery('minute', day)).toBe('minute')
      expect(granularityFromQuery(['minute'], twoDays)).toBe('hour')
      expect(granularityFromQuery(undefined, three)).toBe('minute')
      expect(granularityFromQuery('week', twoDays)).toBe('hour')
    })
  })

  describe('minute buckets', () => {
    it('every minute of the window on the zone\'s clock, `YYYY-MM-DD HH:mm`; the first is the one the start falls in; the end exclusive', () => {
      use()
      const start = new Date(at(2026, 11, 20, 9, 58).getTime() + 30_000)
      expect(bucketKeys({ start, end: at(2026, 11, 20, 10, 2) }, 'minute')).toEqual(['2026-11-20 09:58', '2026-11-20 09:59', '2026-11-20 10:00', '2026-11-20 10:01'])
      const day = bucketKeys({ start: at(2026, 11, 20), end: at(2026, 11, 21) }, 'minute')
      expect(day).toHaveLength(1440)
      expect([day[0], day[1439]]).toEqual(['2026-11-20 00:00', '2026-11-20 23:59'])
      // the rolling day crosses midnight
      const roll = bucketKeys(presetRange('last24h', NOW()), 'minute')
      expect([roll[0], roll[roll.length - 1]]).toEqual(['2026-11-19 14:37', '2026-11-20 14:36'])
    })

    it('labelled `HH:mm` within one day, `MM-DD HH:mm` across days; hours and days as before', () => {
      use()
      const one = bucketKeys({ start: at(2026, 11, 20, 9), end: at(2026, 11, 20, 9, 3) }, 'minute')
      expect(bucketLabels(one, 'minute')).toEqual(['09:00', '09:01', '09:02'])
      const two = bucketKeys({ start: at(2026, 11, 20, 23, 59), end: at(2026, 11, 21, 0, 1) }, 'minute')
      expect(bucketLabels(two, 'minute')).toEqual(['11-20 23:59', '11-21 00:00'])
      expect(bucketLabels(['2026-11-20 09:00', '2026-11-20 10:00'], 'hour')).toEqual(['11-20 09:00', '11-20 10:00'])
      expect(bucketLabels(['2026-11-20', '2026-11-21'], 'day')).toEqual(['11-20', '11-21'])
      expect(bucketLabel('2026-11-20 09:05')).toBe('11-20 09:05')
      expect(bucketLabel('其他')).toBe('其他')
      // the trend rows carry them
      const rows = trendRows(one, [{ date: '2026-11-20 09:01', requests: 3, input_tokens: 10, output_tokens: 5, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 15, cost: 0, actual_cost: 0 }], [], 'minute')
      expect(rows.map((r) => [r.label, r.requests])).toEqual([
        ['09:00', 0],
        ['09:01', 3],
        ['09:02', 0]
      ])
    })
  })
})

describe('across the clock changes of Los Angeles', () => {
  const zone = 'America/Los_Angeles'
  const at = (y: number, mo: number, d: number, h = 0, mi = 0) => new Date(wallToMs(y, mo, d, h, mi, zone))
  afterEach(() => setServerZone(null))

  it('set back on 11-01: the minutes of 01:00-01:59 happen twice and are one key each, in order', () => {
    setServerZone(zone)
    const start = at(2026, 11, 1, 0, 58) // PDT
    const end = new Date(start.getTime() + 2 * HOUR + 3 * 60_000) // 02:01 PST
    const keys = bucketKeys({ start, end }, 'minute')
    expect(keys).toHaveLength(2 + 60 + 1)
    expect(new Set(keys).size).toBe(keys.length)
    expect([keys[0], keys[61], keys[62]]).toEqual(['2026-11-01 00:58', '2026-11-01 01:59', '2026-11-01 02:00'])
    // a window picked 00:00 ~ 03:00 on the wall clock is four hours long: by the minute (at most 6 hours), 180 keys
    const r = { start: at(2026, 11, 1), end: at(2026, 11, 1, 3) }
    expect(r.end.getTime() - r.start.getTime()).toBe(4 * HOUR)
    expect(defaultGranularity(r)).toBe('minute')
    expect(bucketKeys(r, 'minute')).toHaveLength(180)
    // the last 6 hours are six hours of time, whatever the clock shows
    const roll = presetRange('last6h', at(2026, 11, 1, 4))
    expect(roll.end.getTime() - roll.start.getTime()).toBe(6 * HOUR)
    expect(localInput(roll.start)).toBe('2026-10-31T23:00')
  })

  it('by the hour across both changes: 01:00 of 11-01 is one key though it happens twice; 02:00 of 03-08 has none', () => {
    setServerZone(zone)
    const back = { start: at(2026, 11, 1), end: at(2026, 11, 1, 4) }
    expect(back.end.getTime() - back.start.getTime()).toBe(5 * HOUR)
    expect(bucketKeys(back, 'hour')).toEqual(['2026-11-01 00:00', '2026-11-01 01:00', '2026-11-01 02:00', '2026-11-01 03:00'])
    // a window starting in the second 01:00 hour starts in that key
    const second = new Date(at(2026, 11, 1, 1).getTime() + HOUR + 30 * 60_000)
    expect(bucketKeys({ start: second, end: at(2026, 11, 1, 3) }, 'hour')).toEqual(['2026-11-01 01:00', '2026-11-01 02:00'])
    const forward = { start: at(2026, 3, 8), end: at(2026, 3, 8, 4) }
    expect(forward.end.getTime() - forward.start.getTime()).toBe(3 * HOUR)
    expect(bucketKeys(forward, 'hour')).toEqual(['2026-03-08 00:00', '2026-03-08 01:00', '2026-03-08 03:00'])
    // the trend rows drawn on it: one row per key
    expect(trendRows(bucketKeys(back, 'hour'), [], [], 'hour').map((r) => r.label)).toEqual(['11-01 00:00', '11-01 01:00', '11-01 02:00', '11-01 03:00'])
  })

  it('set forward on 03-08: 02:00-02:59 never happens, so it has no key', () => {
    setServerZone(zone)
    const start = at(2026, 3, 8, 1, 58)
    expect(bucketKeys({ start, end: new Date(start.getTime() + 4 * 60_000) }, 'minute')).toEqual(['2026-03-08 01:58', '2026-03-08 01:59', '2026-03-08 03:00', '2026-03-08 03:01'])
    // an hour window across the gap moves by its length of time
    const r = { start: at(2026, 3, 8, 1), end: at(2026, 3, 8, 4), rolling: false }
    expect(r.end.getTime() - r.start.getTime()).toBe(2 * HOUR)
    expect(localInput(shiftRange(r, -1, at(2026, 3, 9))!.start)).toBe('2026-03-07T23:00')
  })
})
