import { describe, expect, it } from 'vitest'
import { unitPrice } from '../usageLabels'

const token = { billing_mode: 'token' }

describe('unitPrice: the price a part was charged at, per million tokens', () => {
  it('a DeepSeek call off peak (1 / 4 / 0.02 per million): each part gives its price back', () => {
    // the call of the screenshot: 5,104 input of which 4,864 from the cache, 10,000 output
    expect(unitPrice(token, 0.00024, 240)).toBe('¥1.00')
    expect(unitPrice(token, 0.04, 10000)).toBe('¥4.00')
    expect(unitPrice(token, 0.00009728, 4864)).toBe('¥0.02')
  })

  it('the same call at peak (×2): the price applied, not the catalog base price', () => {
    expect(unitPrice(token, 0.00048, 240)).toBe('¥2.00')
    expect(unitPrice(token, 0.08, 10000)).toBe('¥8.00')
    expect(unitPrice(token, 0.00019456, 4864)).toBe('¥0.04')
  })

  it('cheap prices keep the decimals they need, up to 6; float noise is dropped', () => {
    expect(unitPrice(token, 0.0000035, 1000)).toBe('¥0.0035')
    expect(unitPrice(token, 0.1 + 0.2, 300000)).toBe('¥1.00')
    expect(unitPrice(token, 28 * 29e-6, 29)).toBe('¥28.00')
  })

  it('a free part is priced 0; no tokens or no cost number: no price', () => {
    expect(unitPrice(token, 0, 100)).toBe('¥0.00')
    expect(unitPrice(token, 0.001, 0)).toBeNull()
    expect(unitPrice(token, null, 100)).toBeNull()
    expect(unitPrice(token, Number.NaN, 100)).toBeNull()
    expect(unitPrice(token, -1, 100)).toBeNull()
  })

  it('only token billing has a per-token price; an old record without a mode is token billing', () => {
    expect(unitPrice({ billing_mode: null }, 0.04, 10000)).toBe('¥4.00')
    expect(unitPrice({}, 0.04, 10000)).toBe('¥4.00')
    expect(unitPrice({ billing_mode: 'per_request' }, 0.04, 10000)).toBeNull()
    expect(unitPrice({ billing_mode: 'image' }, 0.04, 10000)).toBeNull()
  })
})
