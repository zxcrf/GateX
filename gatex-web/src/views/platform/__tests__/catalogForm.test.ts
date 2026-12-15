import { describe, expect, it } from 'vitest'
import type { CatalogCandidate, CatalogDetail, CatalogVersion } from '@/api/catalog'
import {
  blankForm,
  createBody,
  DEEPSEEK_PEAK,
  deepSeekPeak,
  defaultUpstream,
  formFromDetail,
  isDirty,
  matchingCandidates,
  matchingUpstreamOptions,
  mTokToPerToken,
  peakMultiplier,
  peakRows,
  perTokenToMTok,
  priceSummary,
  providerCodeOptions,
  scaledPrice,
  sourceMismatch,
  updateBody,
  upstreamOptions,
  validateForm,
  validatePeak
} from '../catalog/catalogForm'

const version = (over: Partial<CatalogVersion> = {}): CatalogVersion => ({
  id: 11,
  version_no: 2,
  display_name: 'GPT-4o',
  vendor: 'OpenAI',
  model_type: 'chat',
  context_window: 128000,
  description: '',
  billing_mode: 'token',
  prices: { input_price: 0.0000025, output_price: 0.00001, cache_read_price: 0.00000125 },
  frozen: false,
  sources: [{ account_id: 3, account_name: 'openai-main', account_platform: 'openai', account_status: 'active', health: 'healthy', upstream_model: 'gpt-4o-2024-08-06', enabled: true }],
  updated_at: '2026-11-25T00:00:00Z',
  ...over
})

const detail = (over: Partial<CatalogDetail> = {}): CatalogDetail => ({
  id: 1,
  code: 'gpt-4o',
  platform: 'openai',
  status: 'published',
  access: 'all',
  row_version: 7,
  last_publish_error: '',
  code_locked: true,
  pending_draft: true,
  grant_count: 0,
  pending_action: '',
  published_at: '2026-11-02T00:00:00Z',
  created_at: '2026-11-01T00:00:00Z',
  updated_at: '2026-11-25T00:00:00Z',
  aliases: [],
  draft: version(),
  published: version({ id: 10, version_no: 1, frozen: true }),
  ...over
})

describe('prices: the form types per million tokens, the server stores per token (service/channel.go)', () => {
  it('converts both ways without float noise', () => {
    expect(perTokenToMTok(0.0000025)).toBe('2.5')
    expect(perTokenToMTok(0.00001)).toBe('10')
    expect(perTokenToMTok(0.000000075)).toBe('0.075')
    expect(perTokenToMTok(0)).toBe('0')
    expect(perTokenToMTok(undefined)).toBe('')
    expect(mTokToPerToken('2.5')).toBe(0.0000025)
    expect(mTokToPerToken('0.075')).toBe(0.000000075)
    expect(mTokToPerToken(' 10 ')).toBe(0.00001)
    expect(mTokToPerToken('')).toBeUndefined()
    for (const s of ['0.01', '0.3', '1.1', '3', '15', '75', '999.999']) expect(perTokenToMTok(mTokToPerToken(s))).toBe(String(Number(s)))
    expect(perTokenToMTok(1.25e-7)).toBe('0.125')
    expect(perTokenToMTok(1e-12)).toBe('0.000001')
    expect(mTokToPerToken('1e-3')).toBe(1e-9)
  })

  it('a price with more than 12 significant digits is shown and sent back as it is, not rounded', () => {
    expect(perTokenToMTok(1.2345678901234566e-7)).toBe('0.12345678901234566')
    expect(perTokenToMTok(1e-15)).toBe('0.000000001')
    expect(perTokenToMTok(3.0000000000001e-6)).toBe('3.0000000000001')
    // Every stored price survives open-and-save unchanged.
    const samples = [1.2345678901234566e-7,2.9999999999999997e-6, 1 / 3 / 1e6, 0.1 + 0.2, 7.000000000000001e-4, 4.4e-16, 9.87654321012345e-5]
    for (let i = 0; i < 500; i++) samples.push(Math.random() * 1e-3)
    for (const v of samples) expect(mTokToPerToken(perTokenToMTok(v)), String(v)).toBe(v)
  })

  it('per-request prices are yuan per request, not scaled (per request, image, video)', () => {
    const f = blankForm()
    f.code = 'gpt-image-1'
    f.billing_mode = 'per_request'
    f.per_request = '0.04'
    f.token.input_price = '5' // ignored outside token billing
    expect(createBody(f).prices).toEqual({ per_request_price: 0.04 })
    f.billing_mode = 'image'
    expect(createBody(f).prices).toEqual({ per_request_price: 0.04 })
    f.billing_mode = 'video'
    expect(createBody(f).prices).toEqual({ per_request_price: 0.04 })
  })
})

describe('formFromDetail', () => {
  it('opens the draft when there is one, else the published version', () => {
    const f = formFromDetail(detail())
    expect(f).toMatchObject({ code: 'gpt-4o', platform: 'openai', display_name: 'GPT-4o', context_window: '128000', billing_mode: 'token' })
    // Access is the model's, not the draft's: not in the form.
    expect(f).not.toHaveProperty('access')
    expect(f.token).toEqual({ input_price: '2.5', output_price: '10', cache_write_price: '', cache_read_price: '1.25' })
    expect(f.sources).toEqual([{ account_id: 3, upstream_model: 'gpt-4o-2024-08-06', enabled: true, source_role: 'primary', fallback_priority: '' }])
    const pub = formFromDetail(detail({ draft: null, published: version({ display_name: 'Published', prices: { input_price: 0.000001 } }) }))
    expect(pub.display_name).toBe('Published')
    expect(pub.token.input_price).toBe('1')
  })

  it('a model without any version is an empty draft with its code and platform', () => {
    const f = formFromDetail(detail({ draft: null, published: null, platform: 'gemini' }))
    expect(f).toEqual({ ...blankForm('gemini'), code: 'gpt-4o' })
  })
})

describe('validateForm', () => {
  const valid = () => {
    const f = blankForm()
    f.code = 'gpt-5-mini'
    f.token = { input_price: '1', output_price: '2', cache_write_price: '0', cache_read_price: '0' }
    return f
  }

  it('requires all prices for the chosen billing mode', () => {
    const f = blankForm()
    f.code = 'gpt-5-mini'
    expect(validateForm(f)).toEqual({
      input_price: 'priceRequired',
      output_price: 'priceRequired',
      cache_write_price: 'priceRequired',
      cache_read_price: 'priceRequired'
    })
    f.token = { input_price: '1', output_price: '2', cache_write_price: '0', cache_read_price: '0' }
    expect(validateForm(f)).toEqual({})
    f.billing_mode = 'per_request'
    expect(validateForm(f)).toEqual({ per_request_price: 'priceRequired' })
    f.per_request = '0'
    expect(validateForm(f)).toEqual({})
  })

  it('code: required, lower-case pattern of the server', () => {
    const f = valid()
    f.code = ''
    expect(validateForm(f).code).toBe('codeRequired')
    for (const bad of ['-gpt', 'gpt 4o', 'gpt*', 'a'.repeat(129), 'qwen3:32b', 'deepseek:v3']) {
      f.code = bad
      expect(validateForm(f).code, bad).toBe('codeInvalid')
    }
    for (const ok of ['GPT-4o', 'qwen/qwen3-32b', 'a.b_c']) {
      f.code = ok
      expect(validateForm(f).code, ok).toBeUndefined()
    }
    // '/' only off gemini (catalog.validCode).
    f.platform = 'gemini'
    f.code = 'google/gemini-2.5-pro'
    expect(validateForm(f).code).toBe('codeSlashGemini')
    f.code = 'gemini-2.5-pro'
    expect(validateForm(f).code).toBeUndefined()
  })

  it('prices: non-negative decimals within the server bound; the per-request price only outside token billing', () => {
    const f = valid()
    f.token.input_price = '-1'
    f.token.output_price = '1e3'
    f.token.cache_read_price = '1000.01'
    f.token.cache_write_price = '1000'
    expect(validateForm(f)).toEqual({ input_price: 'priceInvalid', output_price: 'priceInvalid', cache_read_price: 'priceInvalid' })
    const r = valid()
    r.billing_mode = 'per_request'
    r.per_request = 'abc'
    r.token.input_price = '-1' // not checked: not sent
    expect(validateForm(r)).toEqual({ per_request_price: 'priceInvalid' })
  })

  it('context window, lengths, sources', () => {
    const f = valid()
    f.context_window = '1.5'
    f.display_name = 'x'.repeat(101)
    f.vendor = 'x'.repeat(65)
    f.description = 'x'.repeat(2001)
    f.sources = [
      { account_id: 1, upstream_model: 'gpt 4o', enabled: true, source_role: 'primary', fallback_priority: '' },
      { account_id: 2, upstream_model: 'ok', enabled: true, source_role: 'fallback', fallback_priority: '1' },
      { account_id: 2, upstream_model: 'ok', enabled: false, source_role: 'fallback', fallback_priority: 'bad' },
      { account_id: 3, upstream_model: '  ', enabled: true, source_role: 'primary', fallback_priority: '' }
    ]
    expect(validateForm(f)).toEqual({
      context_window: 'contextInvalid',
      display_name: 'tooLong100',
      vendor: 'tooLong64',
      description: 'tooLong2000',
      'source.0': 'upstreamInvalid',
      'source.2': 'sourceDuplicate',
      'source.2.priority': 'fallbackPriorityInvalid',
      'source.3': 'upstreamInvalid'
    })
    f.context_window = '100000001'
    expect(validateForm(f).context_window).toBe('contextInvalid')
  })
})

describe('request bodies', () => {
  it('create: lower-cased code, trimmed text, per-token prices, sources', () => {
    const f = blankForm('anthropic')
    f.code = ' Claude-Haiku-5-5 '
    f.display_name = ' Claude Haiku 5.5 '
    f.context_window = '200000'
    f.token.input_price = '1'
    f.token.output_price = '5'
    f.sources = [{ account_id: 4, upstream_model: ' claude-haiku-5-5 ', enabled: true, source_role: 'primary', fallback_priority: '' }]
    expect(createBody(f)).toEqual({
      code: 'claude-haiku-5-5',
      platform: 'anthropic',
      display_name: 'Claude Haiku 5.5',
      vendor: '',
      model_type: 'chat',
      context_window: 200000,
      description: '',
      billing_mode: 'token',
      prices: { input_price: 0.000001, output_price: 0.000005 },
      sources: [{ account_id: 4, upstream_model: 'claude-haiku-5-5', enabled: true, source_role: 'primary', fallback_priority: 0 }]
    })
  })

  it('update: the whole draft with the row version, sources always sent', () => {
    const f = formFromDetail(detail())
    f.sources = []
    const b = updateBody(f, 7)
    expect(b.row_version).toBe(7)
    expect(b.sources).toEqual([])
    expect(b.prices).toEqual({ input_price: 0.0000025, output_price: 0.00001, cache_read_price: 0.00000125 })
    expect(b).not.toHaveProperty('access')
  })

  it('an untouched form sends back exactly what it was opened with (so the server sees no change)', () => {
    const d = detail({ draft: version({ prices: { input_price: 1.2345678901234566e-7,output_price: 2.9999999999999997e-6 } }) })
    const b = updateBody(formFromDetail(d), 7)
    expect(b.prices).toEqual(d.draft!.prices)
    expect(b.sources).toEqual(
      d.draft!.sources.map((s) => ({
        account_id: s.account_id,
        upstream_model: s.upstream_model,
        enabled: s.enabled,
        source_role: s.source_role ?? 'primary',
        fallback_priority: s.fallback_priority ?? 0
      }))
    )
  })

  it('isDirty compares with what the drawer opened with', () => {
    const a = formFromDetail(detail())
    const b = formFromDetail(detail())
    expect(isDirty(b, a)).toBe(false)
    b.sources[0].enabled = false
    expect(isDirty(b, a)).toBe(true)
  })
})

describe('priceSummary', () => {
  it('token, per request, none', () => {
    expect(priceSummary(version())).toEqual({ kind: 'token', input: '2.5', output: '10' })
    expect(priceSummary(version({ prices: { input_price: 0.00000013 } }))).toEqual({ kind: 'token', input: '0.13', output: '-' })
    expect(priceSummary(version({ prices: {} }))).toEqual({ kind: 'none' })
    expect(priceSummary(version({ billing_mode: 'image', prices: { per_request_price: 0.04 } }))).toEqual({ kind: 'request', request: '0.04' })
    expect(priceSummary(version({ billing_mode: 'video', prices: { per_request_price: 0.5 } }))).toEqual({ kind: 'request', request: '0.5' })
    expect(priceSummary(version({ billing_mode: 'per_request', prices: {} }))).toEqual({ kind: 'none' })
    expect(priceSummary(null)).toEqual({ kind: 'none' })
  })
})

describe('the upstream model picker', () => {
  const cand = (models: Array<{ name: string; upstream: string }>): CatalogCandidate => ({ account_id: 1, name: 'a', platform: 'openai', status: 'active', schedulable: true, health: 'healthy', models })

  it('one option per upstream model; the mapping keys that send it are its label', () => {
    const c = cand([
      { name: 'gpt-4o', upstream: 'gpt-4o-2024-08-06' },
      { name: 'gpt-4o-latest', upstream: 'gpt-4o-2024-08-06' },
      { name: 'gpt-5', upstream: 'gpt-5' }
    ])
    expect(upstreamOptions(c)).toEqual([
      { value: 'gpt-4o-2024-08-06', label: 'gpt-4o, gpt-4o-latest → gpt-4o-2024-08-06' },
      { value: 'gpt-5', label: 'gpt-5' }
    ])
    expect(upstreamOptions(undefined)).toEqual([])
  })

  it('the upstream model picker & provider code helpers', () => {
    const c1 = cand([
      { name: 'gpt-4o', upstream: 'gpt-4o-2024-08-06' },
      { name: 'gpt-4o-latest', upstream: 'gpt-4o-2024-08-06' },
      { name: 'gpt-5', upstream: 'gpt-5' },
      { name: 'gpt-*', upstream: 'gpt-4o' }
    ])
    const c2: CatalogCandidate = {
      account_id: 2,
      name: 'b',
      platform: 'openai',
      status: 'active',
      schedulable: true,
      health: 'healthy',
      models: [{ name: 'gpt-5', upstream: 'gpt-5-upstream' }]
    }
    expect(providerCodeOptions([c1, c2])).toEqual([
      { value: 'gpt-4o', count: 1 },
      { value: 'gpt-4o-latest', count: 1 },
      { value: 'gpt-5', count: 2 }
    ])
    expect(providerCodeOptions([c1, c2], 'legacy-orphan')).toEqual([
      { value: 'legacy-orphan', count: 0, orphan: true },
      { value: 'gpt-4o', count: 1 },
      { value: 'gpt-4o-latest', count: 1 },
      { value: 'gpt-5', count: 2 }
    ])
    expect(matchingCandidates([c1, c2], 'gpt-4o').map((x) => x.account_id)).toEqual([1])
    expect(matchingCandidates([c1, c2], 'gpt-5').map((x) => x.account_id)).toEqual([1, 2])
    expect(matchingCandidates([c1, c2], '')).toEqual([])
    expect(matchingUpstreamOptions(c1, 'gpt-4o')).toEqual([{ value: 'gpt-4o-2024-08-06', label: 'gpt-4o → gpt-4o-2024-08-06' }])
    expect(sourceMismatch(c1, 'gpt-4o', 'gpt-4o-2024-08-06')).toBeNull()
    expect(sourceMismatch(c2, 'gpt-4o', 'gpt-4o')).toEqual({ mappedCodes: ['gpt-5'] })
    expect(sourceMismatch(undefined, 'gpt-4o', 'gpt-4o')).toBeNull()
  })

  it('a new source starts with what the account maps the code to, else the code, else the one upstream, else the code', () => {
    const c = cand([
      { name: 'gpt-4o', upstream: 'gpt-4o-2024-08-06' },
      { name: 'gpt-4o-latest', upstream: 'gpt-4o-2024-08-06' }
    ])
    expect(defaultUpstream(c, 'gpt-4o')).toBe('gpt-4o-2024-08-06')
    expect(defaultUpstream(c, 'gpt-4o-2024-08-06')).toBe('gpt-4o-2024-08-06')
    // Two keys, one upstream model: that one (was unreachable when counted by key).
    expect(defaultUpstream(c, 'my-gpt')).toBe('gpt-4o-2024-08-06')
    const two = cand([...c.models, { name: 'gpt-5', upstream: 'gpt-5' }])
    expect(defaultUpstream(two, 'my-gpt')).toBe('my-gpt')
    expect(defaultUpstream(undefined, 'my-gpt')).toBe('my-gpt')
  })
})

describe('峰谷定价 (time pricing, catalog.TimePricing)', () => {
  const peakVersion = version({
    prices: {
      input_price: 0.000001,
      output_price: 0.000004,
      cache_write_price: 0.000001,
      cache_read_price: 0.0000001,
      time_pricing: DEEPSEEK_PEAK
    }
  })

  it("DeepSeek's preset: 2× 09:00–12:00 and 14:00–18:00 Beijing time, weekdays only", () => {
    expect(DEEPSEEK_PEAK).toEqual({
      timezone: 'Asia/Shanghai',
      weekdays_only: true,
      periods: [
        { start_time: '09:00', end_time: '12:00', multiplier: 2 },
        { start_time: '14:00', end_time: '18:00', multiplier: 2 }
      ]
    })
    expect(deepSeekPeak()).toEqual({ enabled: true, timezone: 'Asia/Shanghai', weekdays_only: true, periods: peakRows(DEEPSEEK_PEAK) })
  })

  it('off by default; opened from a version that has periods; sent only when on and token-billed', () => {
    expect(blankForm().peak.enabled).toBe(false)
    expect(formFromDetail(detail()).peak.enabled).toBe(false)
    const f = formFromDetail(detail({ draft: peakVersion }))
    expect(f.peak).toEqual({ enabled: true, timezone: 'Asia/Shanghai', weekdays_only: true, periods: [
      { start_time: '09:00', end_time: '12:00', multiplier: '2' },
      { start_time: '14:00', end_time: '18:00', multiplier: '2' }
    ] })
    expect(updateBody(f, 7).prices.time_pricing).toEqual(DEEPSEEK_PEAK)
    // Untouched: exactly what it was opened with.
    expect(updateBody(f, 7).prices).toEqual(peakVersion.prices)
    f.peak.enabled = false
    expect(updateBody(f, 7).prices.time_pricing).toBeUndefined()
    f.peak.enabled = true
    f.billing_mode = 'per_request'
    f.per_request = '0.1'
    expect(updateBody(f, 7).prices).toEqual({ per_request_price: 0.1 })
  })

  it('periods are sent sorted by start, trimmed, multipliers as numbers', () => {
    const f = blankForm()
    f.code = 'deepseek-v4'
    f.token = { input_price: '1', output_price: '4', cache_write_price: '0', cache_read_price: '0' }
    f.peak = { enabled: true, timezone: ' UTC ', weekdays_only: false, periods: [
      { start_time: '22:00', end_time: '00:00', multiplier: '1.5' },
      { start_time: ' 01:00', end_time: '04:00 ', multiplier: '0.5' }
    ] }
    expect(validateForm(f)).toEqual({})
    expect(createBody(f).prices.time_pricing).toEqual({ timezone: 'UTC', weekdays_only: false, periods: [
      { start_time: '01:00', end_time: '04:00', multiplier: 0.5 },
      { start_time: '22:00', end_time: '00:00', multiplier: 1.5 }
    ] })
  })

  it('validatePeak: the checks of catalog.validTimePricing', () => {
    const p = (...periods: [string, string, string][]) => ({ enabled: true, timezone: 'Asia/Shanghai', weekdays_only: true, periods: periods.map(([s, e, m]) => ({ start_time: s, end_time: e, multiplier: m })) })
    expect(validatePeak(deepSeekPeak())).toEqual({})
    expect(validatePeak(p(['00:00', '00:00', '0.5']))).toEqual({}) // the whole day
    expect(validatePeak({ ...p(['09:00', '12:00', '2']), timezone: 'Mars/Olympus' })).toEqual({ 'peak.timezone': 'timezoneInvalid' })
    expect(validatePeak({ ...p(['09:00', '12:00', '2']), timezone: 'Local' })).toEqual({ 'peak.timezone': 'timezoneInvalid' })
    expect(validatePeak(p())).toEqual({ 'peak.periods': 'peakPeriodsRequired' })
    expect(validatePeak(p(['9:00', '12:00', '2']))).toEqual({ 'peak.0': 'peakTimeInvalid' })
    expect(validatePeak(p(['24:00', '12:00', '2']))).toEqual({ 'peak.0': 'peakTimeInvalid' })
    expect(validatePeak(p(['12:00', '09:00', '2']))).toEqual({ 'peak.0': 'peakOrder' })
    expect(validatePeak(p(['09:00', '12:00', '0']))).toEqual({ 'peak.0': 'peakMultiplierInvalid' })
    expect(validatePeak(p(['09:00', '12:00', '1.005']))).toEqual({ 'peak.0': 'peakMultiplierInvalid' })
    expect(validatePeak(p(['09:00', '12:00', '11']))).toEqual({ 'peak.0': 'peakMultiplierInvalid' })
    expect(validatePeak(p(['14:00', '18:00', '2'], ['09:00', '14:30', '2']))).toEqual({ 'peak.0': 'peakOverlap' })
    const many = p(...Array.from({ length: 9 }, (_, i) => [`0${i}:00`, `0${i}:30`, '2'] as [string, string, string]))
    expect(validatePeak(many)).toEqual({ 'peak.periods': 'peakTooMany' })
    // Part of validateForm only when on and token-billed.
    const f = blankForm()
    f.code = 'x'
    f.token = { input_price: '1', output_price: '4', cache_write_price: '0', cache_read_price: '0' }
    f.peak = p(['12:00', '09:00', '2'])
    expect(validateForm(f)).toEqual({ 'peak.0': 'peakOrder' })
    f.peak.enabled = false
    expect(validateForm(f)).toEqual({})
  })

  it('peak prices: the highest multiplier times the off-peak price', () => {
    expect(peakMultiplier(deepSeekPeak())).toBe(2)
    expect(peakMultiplier({ ...deepSeekPeak(), periods: [{ start_time: '00:00', end_time: '06:00', multiplier: '0.5' }] })).toBe(1)
    expect(peakMultiplier({ ...deepSeekPeak(), periods: [{ start_time: '00:00', end_time: '06:00', multiplier: '' }] })).toBe(1)
    expect(scaledPrice('0.15', 2)).toBe('0.3')
    expect(scaledPrice('1.1', 3)).toBe('3.3')
    expect(scaledPrice('', 2)).toBe('')
    expect(scaledPrice('x', 2)).toBe('')
  })

  it('the list says a price has peak periods (the prices shown are off-peak)', () => {
    expect(priceSummary(peakVersion)).toEqual({ kind: 'token', input: '1', output: '4', peak: 2 })
    expect(priceSummary(version())).not.toHaveProperty('peak')
  })
})
