import { describe, expect, it } from 'vitest'
import type { PlazaGroup, PlazaModel, PlazaPricingInterval } from '@/api/modelPlaza'
import { effectiveRate, formatScaled, officialPerMillion, paidPerMillion, paidRequestPrice, requestIntervals, requestPrices, requestRate, tierLabel, tokenIntervals, usesIndependentMediaRate } from '../plazaPricing'

/**
 * The expected figures are worked out by hand from upstream's rule
 * (frontend/src/components/modelPlaza/PlazaModelPricingTable.vue: effectiveRate, requestRate, paidPerMillion,
 * paidRequestPrice, requestIntervals; utils/pricing.ts: formatScaled, resolveIntervalPrices).
 */
const group = (over: Partial<PlazaGroup> = {}): PlazaGroup => ({
  id: 1,
  name: 'g',
  description: '',
  platform: 'openai',
  subscription_type: 'standard',
  rate_multiplier: 1.5,
  peak_rate_enabled: false,
  peak_start: '',
  peak_end: '',
  peak_rate_multiplier: 1,
  is_exclusive: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  video_rate_independent: false,
  video_rate_multiplier: 1,
  models: [],
  ...over
})
const model = (billing_mode: string, per_request_price: number | null, intervals: PlazaPricingInterval[] = [], over: Partial<NonNullable<PlazaModel['pricing']>> = {}): PlazaModel => ({
  name: 'm',
  platform: 'openai',
  pricing: { billing_mode, input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price, intervals, ...over },
  official_pricing: null
})
const tier = (over: Partial<PlazaPricingInterval>): PlazaPricingInterval => ({ min_tokens: 0, max_tokens: null, input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price: null, ...over })

describe('plazaPricing: which rate a model is charged at', () => {
  it('the effective rate is the user\'s own rate when there is one (0 included), else the group\'s', () => {
    expect(effectiveRate(group())).toBe(1.5)
    expect(effectiveRate(group({ user_rate_multiplier: 2 }))).toBe(2)
    expect(effectiveRate(group({ user_rate_multiplier: 0 }))).toBe(0)
  })

  it('an image model: the independent image rate when that switch is on, whatever the group or user rate', () => {
    const img = model('image', 0.04)
    // off: 0.04 × 1.5 = 0.06
    expect(requestRate(img, group())).toBe(1.5)
    expect(paidRequestPrice(img, group(), 0.04)).toBe('¥0.06')
    // on, image rate 1.0: 0.04 × 1.0 = 0.04
    const independent = group({ image_rate_independent: true, image_rate_multiplier: 1 })
    expect(usesIndependentMediaRate(img, independent)).toBe(true)
    expect(paidRequestPrice(img, independent, 0.04)).toBe('¥0.04')
    // a user rate of 2 does not reach an independent image rate of 0.8: 0.04 × 0.8 = 0.032 (off: 0.04 × 2 = 0.08)
    expect(paidRequestPrice(img, group({ user_rate_multiplier: 2, image_rate_independent: true, image_rate_multiplier: 0.8 }), 0.04)).toBe('¥0.032')
    expect(paidRequestPrice(img, group({ user_rate_multiplier: 2 }), 0.04)).toBe('¥0.08')
    // on, but no rate sent: 1
    expect(requestRate(img, group({ image_rate_independent: true, image_rate_multiplier: null }))).toBe(1)
  })

  it('a video model: its own switch and rate, floored at 0; the image switch does not touch it', () => {
    const video = model('video', 0.3)
    expect(paidRequestPrice(video, group(), 0.3)).toBe('¥0.45') // 0.3 × 1.5
    expect(paidRequestPrice(video, group({ video_rate_independent: true, video_rate_multiplier: 0.5 }), 0.3)).toBe('¥0.15')
    expect(requestRate(video, group({ video_rate_independent: true, video_rate_multiplier: -2 }))).toBe(0)
    expect(requestRate(video, group({ video_rate_independent: true, video_rate_multiplier: null }))).toBe(1)
    expect(requestRate(video, group({ image_rate_independent: true, image_rate_multiplier: 9 }))).toBe(1.5)
    expect(usesIndependentMediaRate(video, group({ image_rate_independent: true }))).toBe(false)
  })

  it('a per-request model always takes the effective rate, also in a group with independent media rates', () => {
    const req = model('per_request', 0.04)
    const g = group({ image_rate_independent: true, image_rate_multiplier: 1, video_rate_independent: true, video_rate_multiplier: 1 })
    expect(requestRate(req, g)).toBe(1.5)
    expect(usesIndependentMediaRate(req, g)).toBe(false)
    expect(paidRequestPrice(req, g, 0.04)).toBe('¥0.06')
  })
})

describe('plazaPricing: prices', () => {
  it('token prices are per million at the effective rate; the official price is not multiplied', () => {
    expect(paidPerMillion(3e-6, group())).toBe('¥4.5') // 3 × 1.5
    expect(paidPerMillion(1.25e-6, group())).toBe('¥1.875')
    expect(paidPerMillion(1.25e-8, group({ rate_multiplier: 1 }))).toBe('¥0.0125')
    expect(paidPerMillion(3e-6, group({ rate_multiplier: 1.1 }))).toBe('¥3.3') // no 3.3000000000000003
    expect(paidPerMillion(0.8e-6, group({ rate_multiplier: 1 }))).toBe('¥0.8')
    expect(paidPerMillion(1e-11, group({ rate_multiplier: 1 }))).toBe('¥0.00001') // not rounded away
    expect(paidPerMillion(null, group())).toBe('-')
    expect(paidPerMillion(0, group())).toBe('¥0')
    expect(officialPerMillion(3e-6)).toBe('$3')
    expect(officialPerMillion(undefined)).toBe('-')
    expect(formatScaled(0.5, 1)).toBe('¥0.5')
  })

  it('a tiered per-request model without a base price shows its tier prices, each at the request rate', () => {
    const tiered = model('image', null, [tier({ min_tokens: 0, max_tokens: 1000, per_request_price: 0.02 }), tier({ min_tokens: 1000, tier_label: '2K', per_request_price: 0.05 }), tier({ min_tokens: 5000 })])
    expect(requestIntervals(tiered)).toHaveLength(2)
    // rate 1.5: 0.02 → 0.03, 0.05 → 0.075
    expect(requestPrices(tiered, group())).toEqual([
      { tier: '≤1K', price: '¥0.03' },
      { tier: '2K', price: '¥0.075' }
    ])
    // independent image rate 1.0: the tier prices as configured
    expect(requestPrices(tiered, group({ image_rate_independent: true, image_rate_multiplier: 1 })).map((x) => x.price)).toEqual(['¥0.02', '¥0.05'])
  })

  it('tiers replace the base per-request price; without priced tiers the base price; with neither, nothing', () => {
    expect(requestPrices(model('per_request', 0.1, [tier({ max_tokens: 2000, per_request_price: 0.2 })]), group({ rate_multiplier: 1 }))).toEqual([{ tier: '≤2K', price: '¥0.2' }])
    expect(requestPrices(model('per_request', 0.1, [tier({ max_tokens: 2000 })]), group({ rate_multiplier: 1 }))).toEqual([{ tier: '', price: '¥0.1' }])
    expect(requestPrices(model('per_request', null), group())).toEqual([])
    expect(requestPrices(model('per_request', 0), group())).toEqual([{ tier: '', price: '¥0' }])
  })

  it('tier labels: the tier\'s own, else ≤upper bound, else >lower bound', () => {
    expect(tierLabel(tier({ tier_label: '4K 高清', max_tokens: 10 }))).toBe('4K 高清')
    expect(tierLabel(tier({ min_tokens: 0, max_tokens: 200000 }))).toBe('≤200K')
    expect(tierLabel(tier({ min_tokens: 200000 }))).toBe('>200K')
    expect(tierLabel(tier({ min_tokens: 0, max_tokens: 1500000 }))).toBe('≤1.5M')
    expect(tierLabel(tier({ min_tokens: 0, max_tokens: 512 }))).toBe('≤512')
  })

  it('token tiers: an absolute price, else base × multiplier, else the base price; ordered by context', () => {
    const m = model('token', null, [tier({ min_tokens: 200000, input_multiplier: 2, output_price: 22.5e-6, cache_read_multiplier: 2 }), tier({ min_tokens: 0, max_tokens: 200000 })], { input_price: 3e-6, output_price: 15e-6, cache_read_price: 0.3e-6 })
    const [low, high] = tokenIntervals(m)
    expect([low.min_tokens, high.min_tokens]).toEqual([0, 200000])
    expect([low.input_price, low.output_price, low.cache_write_price]).toEqual([3e-6, 15e-6, null])
    expect(paidPerMillion(high.input_price, group({ rate_multiplier: 1 }))).toBe('¥6') // 3 × 2
    expect(paidPerMillion(high.output_price, group({ rate_multiplier: 1 }))).toBe('¥22.5')
    expect(paidPerMillion(high.cache_read_price, group({ rate_multiplier: 1 }))).toBe('¥0.6')
  })
})
