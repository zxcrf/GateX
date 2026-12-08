import { afterEach, describe, expect, it } from 'vitest'
import { setServerZone } from '@/utils/serverZone'
import { wallToMs } from '@/utils/zoned'
import { drillRangeQuery, fieldRange, hourlyAllowed, localInput, presetRange, previousWindow, rangeFromQuery, rangeIssue, rangeQuery, refreshedRange, rollingRange, shiftRange, type DashRange } from '../dashboardRange'

// The window of the comparison and the arrows is the dashboard's wall clock, not the browser's: every case runs in
// several zones, one of which sets its clocks back on 2026-11-01 (a day of 25 hours).
const ZONES = ['UTC', 'Asia/Shanghai', 'Asia/Kolkata', 'Asia/Kathmandu', 'America/Los_Angeles']

afterEach(() => setServerZone(null))

describe.each(ZONES)('in the zone %s', (zone) => {
  const at = (y: number, mo: number, d: number, h = 0, mi = 0) => new Date(wallToMs(y, mo, d, h, mi, zone))
  const use = () => setServerZone(zone)
  const text = (w: { start: Date; end: Date }) => `${localInput(w.start)} ~ ${localInput(w.end)}`
  const range = (start: Date, end: Date, rolling = false, open = false): DashRange => ({ start, end, rolling, ...(open ? { open } : {}) })
  const NOW = () => at(2026, 11, 20, 14, 30)

  describe('previousWindow: the same length, the same alignment', () => {
    it('today so far is yesterday up to the same time of day', () => {
      use()
      const p = previousWindow(range(at(2026, 11, 20), NOW(), false, true))
      expect(text(p)).toBe('2026-11-19T00:00 ~ 2026-11-19T14:30')
      expect(p.label).toBe('sameTime')
    })

    it('yesterday is the day before: a whole day, not "the same time"', () => {
      use()
      const p = previousWindow(range(at(2026, 11, 19), at(2026, 11, 20)))
      expect(text(p)).toBe('2026-11-18T00:00 ~ 2026-11-19T00:00')
      expect(p.label).toBe('previousDay')
    })

    it('the last 7 days (today so far) are the 7 days before, up to the same time of day', () => {
      use()
      const p = previousWindow(range(at(2026, 11, 14), NOW(), false, true))
      expect(text(p)).toBe('2026-11-07T00:00 ~ 2026-11-13T14:30')
      expect(p.label).toBe('previousSame')
      // the same length: 6 days 14.5 hours, as the window is
      expect(p.end.getTime() - p.start.getTime()).toBe(NOW().getTime() - at(2026, 11, 14).getTime())
    })

    it('the label follows the kind of window, not its start: only an open window is 同期; a rolling day is always 较上期; a part of a past day or week is 较上期', () => {
      use()
      // a rolling day that happens to start at midnight
      const r = rollingRange(at(2026, 11, 21))
      expect(r.start.getTime()).toBe(at(2026, 11, 20).getTime())
      const p = previousWindow(r)
      expect(p.label).toBe('previous')
      expect(text(p)).toBe('2026-11-19T00:00 ~ 2026-11-20T00:00')
      // a part of a past day (an old address) and of a past week
      expect(previousWindow(range(at(2026, 11, 19), at(2026, 11, 19, 12))).label).toBe('previous')
      expect(previousWindow(range(at(2026, 11, 10), at(2026, 11, 16, 12))).label).toBe('previous')
      // open: today so far, the last days
      expect(previousWindow(range(at(2026, 11, 19), at(2026, 11, 19, 12), false, true)).label).toBe('sameTime')
      expect(previousWindow(range(at(2026, 11, 10), at(2026, 11, 16, 12), false, true)).label).toBe('previousSame')
      // a whole day, whatever the flag
      expect(previousWindow(range(at(2026, 11, 19), at(2026, 11, 20))).label).toBe('previousDay')
    })

    it('the last 30 days, and a whole-day window of any length ends where the next begins', () => {
      use()
      expect(text(previousWindow(range(at(2026, 10, 22), NOW(), false, true)))).toBe('2026-09-22T00:00 ~ 2026-10-21T14:30')
      const full = previousWindow(range(at(2026, 11, 1), at(2026, 11, 4)))
      expect(text(full)).toBe('2026-10-29T00:00 ~ 2026-11-01T00:00')
    })

    it('a window that starts at some minute (a rolling day, a custom one) is the same length straight before its start', () => {
      use()
      const day = previousWindow(rollingRange(NOW()))
      expect(text(day)).toBe('2026-11-18T14:30 ~ 2026-11-19T14:30')
      const custom = previousWindow(range(at(2026, 11, 19, 8, 15), at(2026, 11, 20, 20, 45)))
      // 36.5 hours long, so the 36.5 hours before 11-19 08:15
      expect(text(custom)).toBe('2026-11-17T19:45 ~ 2026-11-19T08:15')
      expect(custom.label).toBe('previous')
      // whole days of several: 较上期
      expect(previousWindow(range(at(2026, 11, 1), at(2026, 11, 4))).label).toBe('previous')
    })

    it('across the clock change a day is a wall-clock day: yesterday of 11-02 is the 25-hour 11-01', () => {
      use()
      const p = previousWindow(range(at(2026, 11, 2), at(2026, 11, 3)))
      expect(text(p)).toBe('2026-11-01T00:00 ~ 2026-11-02T00:00')
    })

    it('is as long as the window, so it can be read by the same reads (never longer than the 93 days the backend answers)', () => {
      use()
      const w = range(at(2026, 8, 20), NOW())
      expect(rangeIssue(w)).toBe('')
      expect(rangeIssue(previousWindow(w))).toBe('')
    })
  })

  describe('shiftRange: the arrows', () => {
    it('back from a window that runs to now: the whole days before; there is nothing later', () => {
      use()
      const w = range(at(2026, 11, 14), NOW(), false, true)
      expect(text(shiftRange(w, -1, NOW())!)).toBe('2026-11-07T00:00 ~ 2026-11-14T00:00')
      expect(shiftRange(w, 1, NOW())).toBeNull()
      expect(shiftRange(range(at(2026, 11, 20), NOW(), false, true), 1, NOW())).toBeNull()
    })

    it('forward moves by the days the window spans and stops at now', () => {
      use()
      const w = range(at(2026, 11, 10), at(2026, 11, 13))
      expect(text(shiftRange(w, 1, NOW())!)).toBe('2026-11-13T00:00 ~ 2026-11-16T00:00')
      expect(text(shiftRange(w, -1, NOW())!)).toBe('2026-11-07T00:00 ~ 2026-11-10T00:00')
      // 7 days back from today: forward reaches today and ends at now (the last 7 days again)
      const week = shiftRange(range(at(2026, 11, 7), at(2026, 11, 14)), 1, NOW())!
      expect(text(week)).toBe('2026-11-14T00:00 ~ 2026-11-20T14:30')
      expect(week.open).toBe(true)
    })

    it('yesterday forward is today so far, which is the latest period', () => {
      use()
      const today = shiftRange(range(at(2026, 11, 19), at(2026, 11, 20)), 1, NOW())!
      expect(text(today)).toBe('2026-11-20T00:00 ~ 2026-11-20T14:30')
      expect(today.open).toBe(true)
      expect(shiftRange(today, 1, NOW())).toBeNull()
    })

    it('a window with minutes moves by its own length', () => {
      use()
      const w = range(at(2026, 11, 19, 8, 15), at(2026, 11, 20, 8, 15))
      expect(text(shiftRange(w, -1, NOW())!)).toBe('2026-11-18T08:15 ~ 2026-11-19T08:15')
      expect(text(shiftRange(w, 1, NOW())!)).toBe('2026-11-20T08:15 ~ 2026-11-20T14:30')
    })

    it('the rolling day goes back as a fixed window and cannot go on; coming forward to now makes it rolling again', () => {
      use()
      const r = rollingRange(NOW())
      expect(shiftRange(r, 1, NOW())).toBeNull()
      const back = shiftRange(r, -1, NOW())!
      expect(back.rolling).toBe(false)
      expect(text(back)).toBe('2026-11-18T14:30 ~ 2026-11-19T14:30')
      expect(shiftRange(back, 1, NOW())!.rolling).toBe(true)
    })

    it('a whole-day window across the clock change moves by days, not by 24 hours', () => {
      use()
      expect(text(shiftRange(range(at(2026, 11, 2), at(2026, 11, 3)), -1, NOW())!)).toBe('2026-11-01T00:00 ~ 2026-11-02T00:00')
      expect(text(shiftRange(range(at(2026, 10, 31), at(2026, 11, 1)), 1, NOW())!)).toBe('2026-11-01T00:00 ~ 2026-11-02T00:00')
    })
  })

  describe('which preset a window is, and what a refresh does to it', () => {
    it('every quick range carries its key and whether it runs to now; an arrow that clamps to now and a picked range ending today are open too', () => {
      use()
      for (const key of ['today', 'yesterday', 'last7d', 'last14d', 'last30d', 'thisMonth', 'lastMonth'] as const) expect(presetRange(key, NOW())).toMatchObject({ preset: key, open: key !== 'yesterday' && key !== 'lastMonth' })
      expect(rollingRange(NOW())).toMatchObject({ preset: 'last24h', rolling: true })
      expect(fieldRange(at(2026, 11, 18), at(2026, 11, 21), NOW()).open).toBe(true)
      expect(fieldRange(at(2026, 11, 18), at(2026, 11, 20), NOW()).open).toBeUndefined()
    })

    it('an open custom window keeps its start across midnight and grows; one that would pass 93 days loses its first days', () => {
      use()
      const w = fieldRange(at(2026, 11, 14), at(2026, 11, 21), NOW())
      const next = refreshedRange(w, at(2026, 11, 21, 0, 5))
      expect(text(next)).toBe('2026-11-14T00:00 ~ 2026-11-21T00:05')
      // 7 days become 8 and hours are no longer allowed: the page downgrades (setRange / onRange) as for any change
      expect(hourlyAllowed(w)).toBe(true)
      expect(hourlyAllowed(next)).toBe(false)
      const long = fieldRange(at(2026, 8, 20), at(2026, 11, 21), NOW())
      expect(rangeIssue(long)).toBe('')
      const grown = refreshedRange(long, at(2026, 11, 21, 0, 5))
      expect(rangeIssue(grown)).toBe('')
      expect(grown.end.getTime()).toBe(at(2026, 11, 21, 0, 5).getTime())
      expect(grown.open).toBe(true)
    })

    it('a start in the future is no window', () => {
      use()
      const r = fieldRange(at(2026, 12, 5), at(2026, 11, 21), NOW())
      expect(rangeIssue(r)).toBe('order')
      expect(rangeIssue(fieldRange(at(2026, 12, 5), at(2026, 12, 6), NOW()))).toBe('order')
    })

    it('an open window survives the address, a drill-down link and the way home: it is its start alone, read up to now when opened', () => {
      use()
      const w = fieldRange(at(2026, 11, 14), at(2026, 11, 21), NOW())
      for (const q of [rangeQuery(w), drillRangeQuery(w)]) {
        expect(q).toEqual({ start: '2026-11-14T00:00' })
        const back = rangeFromQuery(q, at(2026, 11, 20, 18, 0))
        expect(back).toMatchObject({ open: true, rolling: false, start: w.start })
        expect(text(back)).toBe('2026-11-14T00:00 ~ 2026-11-20T18:00')
        // and so is its comparison named: several days to now
        expect(previousWindow(back).label).toBe('previousSame')
        expect(text(refreshedRange(back, at(2026, 11, 20, 19, 0)))).toBe('2026-11-14T00:00 ~ 2026-11-20T19:00')
      }
      // a closed one keeps both ends, a start in the future is today
      expect(rangeQuery(fieldRange(at(2026, 11, 14), at(2026, 11, 17), NOW()))).toEqual({ start: '2026-11-14T00:00', end: '2026-11-17T00:00' })
      expect(rangeFromQuery({ start: '2026-12-05T00:00' }, NOW())).toMatchObject({ preset: 'today' })
    })

    it('refresh: the rolling day and a preset that runs to now reach the new now; a past window stays', () => {
      use()
      const morning = at(2026, 11, 20, 10)
      expect(text(refreshedRange(presetRange('today', morning), NOW()))).toBe('2026-11-20T00:00 ~ 2026-11-20T14:30')
      expect(text(refreshedRange(presetRange('last7d', morning), NOW()))).toBe('2026-11-14T00:00 ~ 2026-11-20T14:30')
      // any other open window (a picked range ending today, a clamped arrow) has its end moved to now
      expect(text(refreshedRange(range(at(2026, 11, 14), morning, false, true), NOW()))).toBe('2026-11-14T00:00 ~ 2026-11-20T14:30')
      // after midnight "today" is the new today, and "yesterday" the new yesterday
      const nextDay = at(2026, 11, 21, 0, 5)
      expect(text(refreshedRange(presetRange('today', NOW()), nextDay))).toBe('2026-11-21T00:00 ~ 2026-11-21T00:05')
      expect(text(refreshedRange(presetRange('yesterday', NOW()), nextDay))).toBe('2026-11-20T00:00 ~ 2026-11-21T00:00')
      const roll = refreshedRange(rollingRange(morning), NOW())
      expect(roll.rolling).toBe(true)
      expect(text(roll)).toBe('2026-11-19T14:30 ~ 2026-11-20T14:30')
      const yesterday = range(at(2026, 11, 19), at(2026, 11, 20))
      expect(refreshedRange(yesterday, NOW())).toBe(yesterday)
      const custom = range(at(2026, 11, 18), at(2026, 11, 19, 6))
      expect(refreshedRange(custom, NOW())).toBe(custom)
    })
  })

  describe('fieldRange: whole days in the two fields', () => {
    it('from a midnight to a midnight; an end after now runs to now', () => {
      use()
      expect(text(fieldRange(at(2026, 11, 18), at(2026, 11, 20), NOW()))).toBe('2026-11-18T00:00 ~ 2026-11-20T00:00')
      expect(text(fieldRange(at(2026, 11, 18), at(2026, 11, 21), NOW()))).toBe('2026-11-18T00:00 ~ 2026-11-20T14:30')
      expect(text(fieldRange(at(2026, 11, 20), at(2026, 11, 21), NOW()))).toBe('2026-11-20T00:00 ~ 2026-11-20T14:30')
      expect(text(fieldRange(at(2026, 11, 19), at(2026, 11, 20), NOW()))).toBe('2026-11-19T00:00 ~ 2026-11-20T00:00')
    })

    it('an end before the start is a window that is not one; more than 93 days is too long', () => {
      use()
      expect(rangeIssue(fieldRange(at(2026, 11, 19), at(2026, 11, 18), NOW()))).toBe('order')
      expect(rangeIssue(fieldRange(at(2026, 6, 1), at(2026, 11, 21), NOW()))).toBe('long')
    })
  })
})
