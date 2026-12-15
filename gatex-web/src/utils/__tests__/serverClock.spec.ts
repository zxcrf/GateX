import { AxiosHeaders } from 'axios'
import { afterEach, describe, expect, it } from 'vitest'
import { hasServerClock, recordServerClock, resetServerClock, serverClockOffsetMs, serverNow } from '../serverClock'

afterEach(() => {
  resetServerClock()
})

describe('serverClock', () => {
  it('starts unsynced with zero offset and resets cleanly', () => {
    expect(hasServerClock()).toBe(false)
    expect(serverClockOffsetMs()).toBe(0)
    expect(serverNow(1_000_000).getTime()).toBe(1_000_000)

    recordServerClock({ 'x-server-time': '1797252061000' }, { startedAt: 1_797_252_000_000, receivedAt: 1_797_252_000_050 })
    expect(hasServerClock()).toBe(true)
    expect(serverClockOffsetMs()).toBe(61_000)
    expect(serverNow(2_000_000).getTime()).toBe(2_061_000)

    resetServerClock()
    expect(hasServerClock()).toBe(false)
    expect(serverClockOffsetMs()).toBe(0)
    expect(serverNow(2_000_000).getTime()).toBe(2_000_000)
  })

  it('tracks both positive and negative X-Server-Time offsets and stays immune to slow response bodies via startedAt', () => {
    const okAhead = recordServerClock(
      { 'X-Server-Time': String(1_797_252_061_000) },
      { startedAt: 1_797_252_000_000, receivedAt: 1_797_252_005_000 }
    )
    expect(okAhead).toBe(true)
    expect(serverClockOffsetMs()).toBe(61_000)

    const okBehind = recordServerClock(
      { 'x-server-time': String(1_797_251_955_000) },
      { startedAt: 1_797_252_000_000, receivedAt: 1_797_252_000_100 }
    )
    expect(okBehind).toBe(true)
    expect(serverClockOffsetMs()).toBe(-45_000)
  })

  it('reads AxiosHeaders via .get() and falls back to HTTP Date with +1000ms truncation compensation', () => {
    const h = new AxiosHeaders()
    h.set('Date', 'Mon, 14 Dec 2026 13:01:31 GMT')
    const baseMs = Date.parse('Mon, 14 Dec 2026 13:00:30 GMT')

    const ok = recordServerClock(h, { receivedAt: baseMs })
    expect(ok).toBe(true)
    // 13:01:31 + 1s compensation - 13:00:30 = +62s
    expect(serverClockOffsetMs()).toBe(62_000)

    // X-Server-Time wins over Date when both exist
    h.set('X-Server-Time', String(baseMs + 61_250))
    expect(recordServerClock(h, { startedAt: baseMs, receivedAt: baseMs + 40 })).toBe(true)
    expect(serverClockOffsetMs()).toBe(61_250)
  })

  it('ignores missing or malformed headers without overwriting existing sync state', () => {
    expect(recordServerClock(undefined)).toBe(false)
    expect(recordServerClock({})).toBe(false)
    expect(recordServerClock({ 'x-server-time': 'not-a-number', date: 'not-a-date' })).toBe(false)
    expect(hasServerClock()).toBe(false)

    recordServerClock({ 'x-server-time': '1797252061000' }, { startedAt: 1_797_252_000_000, receivedAt: 1_797_252_000_010 })
    expect(recordServerClock({ 'x-server-time': 'abc' })).toBe(false)
    expect(hasServerClock()).toBe(true)
    expect(serverClockOffsetMs()).toBe(61_000)
  })
})
