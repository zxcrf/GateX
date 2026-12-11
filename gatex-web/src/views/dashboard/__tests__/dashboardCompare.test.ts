import { describe, expect, it } from 'vitest'
import { formatTokens, msTick } from '../dashboardMetrics'
import { deltaOf, formatPercentChange, periodOverPercentChange } from '../dashboardCompare'

describe('axis labels as AIStack writes them', () => {
  it('latency ticks: ms below a second, seconds from it, trailing zeros dropped', () => {
    expect([0, 250, 500, 750, 1000].map(msTick)).toEqual(['0ms', '250ms', '500ms', '750ms', '1s'])
    expect([0, 900, 1800, 2700, 3600].map(msTick)).toEqual(['0ms', '900ms', '1.8s', '2.7s', '3.6s'])
  })

  it('token ticks: two decimals with K / M / B, a whole number below a thousand', () => {
    expect([0, 150, 200_000, 650_000, 1_300_000, 2_000_000_000].map(formatTokens)).toEqual(['0', '150', '200.00K', '650.00K', '1.30M', '2.00B'])
  })
})

describe('periodOverPercentChange', () => {
  it('(current - previous) / previous in percent', () => {
    expect(periodOverPercentChange(416, 35)).toBeCloseTo(1088.571, 2)
    expect(periodOverPercentChange(50, 100)).toBe(-50)
    expect(periodOverPercentChange(0, 100)).toBe(-100)
    expect(periodOverPercentChange(100, 100)).toBe(0)
  })

  it('no previous above 0, or a figure that is not a number: null, never Infinity or NaN', () => {
    expect(periodOverPercentChange(5, 0)).toBeNull()
    expect(periodOverPercentChange(5, -1)).toBeNull()
    expect(periodOverPercentChange(5, null)).toBeNull()
    expect(periodOverPercentChange(5, undefined)).toBeNull()
    expect(periodOverPercentChange(5, Number.NaN)).toBeNull()
    expect(periodOverPercentChange(Number.NaN, 5)).toBeNull()
    expect(periodOverPercentChange(null, 5)).toBeNull()
    expect(periodOverPercentChange(0, 0)).toBeNull()
  })
})

describe('formatPercentChange', () => {
  it('a sign on a rise, one decimal, a dash for none', () => {
    expect(formatPercentChange(1088.571)).toBe('+1088.6%')
    expect(formatPercentChange(-24.84)).toBe('-24.8%')
    expect(formatPercentChange(0.4)).toBe('+0.4%')
    expect(formatPercentChange(null)).toBe('-')
  })

  it('a change that rounds to zero has no sign, either way', () => {
    expect(formatPercentChange(0)).toBe('0.0%')
    expect(formatPercentChange(0.04)).toBe('0.0%')
    expect(formatPercentChange(-0.04)).toBe('0.0%')
    expect(formatPercentChange(0.05)).toBe('+0.1%')
  })
})

describe('deltaOf: the pill of a tile', () => {
  it('the change, the way it went, and green where that way is better, red where worse', () => {
    expect(deltaOf(150, 100, 'up')).toEqual({ text: '+50.0%', dir: 'up', tone: 'good' })
    expect(deltaOf(50, 100, 'up')).toEqual({ text: '-50.0%', dir: 'down', tone: 'bad' })
    // a wait: shorter is better
    expect(deltaOf(699, 635, 'down')).toEqual({ text: '+10.1%', dir: 'up', tone: 'bad' })
    expect(deltaOf(635, 699, 'down')).toEqual({ text: '-9.2%', dir: 'down', tone: 'good' })
  })

  it('neither way better (ISL / OSL): grey, the arrow kept', () => {
    expect(deltaOf(120, 100, 'none')).toEqual({ text: '+20.0%', dir: 'up', tone: 'flat' })
    expect(deltaOf(80, 100, 'none')).toEqual({ text: '-20.0%', dir: 'down', tone: 'flat' })
  })

  it('a change that rounds to zero: grey, no arrow, whichever way is better', () => {
    expect(deltaOf(100, 100, 'up')).toEqual({ text: '0.0%', dir: 'flat', tone: 'flat' })
    expect(deltaOf(100.04, 100, 'down')).toEqual({ text: '0.0%', dir: 'flat', tone: 'flat' })
  })

  it('nothing to compare with (no previous above 0, a figure that is not a number): no pill', () => {
    expect(deltaOf(5, 0, 'up')).toBeNull()
    expect(deltaOf(0, 0, 'up')).toBeNull()
    expect(deltaOf(5, null, 'up')).toBeNull()
    expect(deltaOf(null, 5, 'down')).toBeNull()
    expect(deltaOf(Number.NaN, 5, 'down')).toBeNull()
  })
})
