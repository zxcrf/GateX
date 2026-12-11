import { describe, expect, it } from 'vitest'
import {
  countGridColumns,
  countVisibleFields,
  effectiveGridSpan,
  estimateFieldWidth,
  sliceByColumnUnits,
  TOGGLE_RESERVE
} from '../queryFilterMath'

describe('estimateFieldWidth (AIStack QueryFilter collapse math)', () => {
  it('defaults to a single 200px track; span:2 is the double track', () => {
    expect(estimateFieldWidth({})).toBe(200)
    expect(estimateFieldWidth({ span: 2 })).toBe(408)
  })

  it('fit:content uses the declared estimateWidth, else the track floor', () => {
    expect(estimateFieldWidth({ fit: 'content', estimateWidth: 120 })).toBe(120)
    expect(estimateFieldWidth({ fit: 'content' })).toBe(200)
  })

  it('grow is estimated as a single track (it fills leftover width anyway)', () => {
    expect(estimateFieldWidth({ grow: true })).toBe(200)
  })
})

describe('countVisibleFields', () => {
  const F = () => ({}) // 200px each, 8px gap

  it('counts as many fields as fit before the available width, reserving the trailing gap', () => {
    // 3 fields = 200 + 8 + 200 + 8 + 200 = 616; the available width is already minus the trailing gap,
    // so zone 600 fits 2, and 3 need zone 624 (616 + the reserved 8).
    expect(countVisibleFields([F(), F(), F()], 600, 0)).toBe(2)
    expect(countVisibleFields([F(), F(), F()], 616, 0)).toBe(2)
    expect(countVisibleFields([F(), F(), F()], 624, 0)).toBe(3)
  })

  it('subtracts the actions cluster width from the zone', () => {
    // actions 120 leaves 600-120=480 available minus trailing gap 8 → 472 → 2 fields (200+8+200)
    expect(countVisibleFields([F(), F(), F()], 600, 120)).toBe(2)
  })

  it('floors at 1: a narrow row keeps one field + 更多筛选, never stacks rows', () => {
    expect(countVisibleFields([F(), F(), F()], 50, 0)).toBe(1)
    expect(countVisibleFields([], 50, 0)).toBe(1)
  })

  it('a span:2 field consumes two tracks', () => {
    // 408 + 8 + 200 = 616 fits in zone 632 (available 624); a third 200 would need 824
    expect(countVisibleFields([{ span: 2 }, F(), F()], 632, 0)).toBe(2)
    expect(countVisibleFields([{ span: 2 }, F()], 616, 0)).toBe(1)
  })

  it('the toggle reserve is a constant the measurement always keeps', () => {
    expect(TOGGLE_RESERVE).toBe(38)
    // same as the actions width subtracted: reserving the toggle eats one more field when tight
    expect(countVisibleFields([F(), F(), F()], 616, TOGGLE_RESERVE)).toBe(2)
  })
})

describe('countGridColumns (expanded shared grid)', () => {
  it('derives the column count from the same 200px/8px track math as the grid', () => {
    expect(countGridColumns(1176)).toBe(5) // (1176+8)/208 = 5.69 → 5
    expect(countGridColumns(400)).toBe(1) // (400+8)/208 = 1.96 → 1
    expect(countGridColumns(430)).toBe(2) // (430+8)/208 = 2.10 → 2
  })
  it('floors at 1 even when the width is tiny or unmeasured', () => {
    expect(countGridColumns(0)).toBe(1)
    expect(countGridColumns(-24)).toBe(1)
  })
})

describe('effectiveGridSpan (expanded grid)', () => {
  it('span:2 is a double track, content-fit over 240px owns a full row, else 1 unit', () => {
    expect(effectiveGridSpan({ span: 2 })).toBe(2)
    expect(effectiveGridSpan({ fit: 'content', estimateWidth: 280 })).toBe('full')
    expect(effectiveGridSpan({ fit: 'content', estimateWidth: 200 })).toBe(1)
    expect(effectiveGridSpan({ fit: 'content' })).toBe(1)
    expect(effectiveGridSpan({})).toBe(1)
  })
})

describe('sliceByColumnUnits (expanded field split)', () => {
  const F = () => ({})
  it('fills the first row by track units and stops at the column boundary', () => {
    // 5 fields in 4 columns: 1+1+1+1 fit, the 5th would need a 5th column
    expect(sliceByColumnUnits([F(), F(), F(), F(), F()], 4)).toBe(4)
    // an exact fit is allowed: 5 fields in 5 columns all stay
    expect(sliceByColumnUnits([F(), F(), F(), F(), F()], 5)).toBe(5)
    // 3 columns: 3 fields
    expect(sliceByColumnUnits([F(), F(), F()], 3)).toBe(3)
  })
  it('a leading span:2 field consumes two tracks', () => {
    // span2 (2) + 1 + 1 + 1 = 5 → 4 fields fit 5 columns
    expect(sliceByColumnUnits([{ span: 2 }, F(), F(), F(), F()], 5)).toBe(4)
    // span2 + 1 + 1 = 4 > 3 → only 2
    expect(sliceByColumnUnits([{ span: 2 }, F(), F()], 3)).toBe(2)
  })
  it('an over-wide content-fit field owns the whole first row, or (not first) goes entirely to the panel', () => {
    expect(sliceByColumnUnits([{ fit: 'content', estimateWidth: 280 }, F(), F()], 5)).toBe(1)
    // not first: the leading normal fields fill the row, the full field breaks (goes to the panel)
    expect(sliceByColumnUnits([F(), F(), { fit: 'content', estimateWidth: 280 }, F()], 5)).toBe(2)
  })
})
