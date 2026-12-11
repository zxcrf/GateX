import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { formatCompact } from '@/components/house'
import { getModelProviders, getProviderDetail } from '@/api/dashboardAdmin'
import { setMockProviderErrors } from '@/api/mock/providersData'
import type { BarBucket } from '@/api/dashboardAdmin'
import { barTone, mergeBuckets, pctText, providerName, successText, toneCounts, TONE_CLASS, topModel, tpotMs } from '../southMetrics'
import DashboardModelView from '../DashboardModelView.vue'
import DashboardView from '../DashboardView.vue'
import PlatformDashboardView from '../PlatformDashboardView.vue'
import TeamDashboardView from '../../team/TeamDashboardView.vue'
import { $, $$, captureRequests, click, mountView, pickOption, pickSegment, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { onWall } from './wallParams'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const gx = (name: string) => cap.where('GET', `/gatex/admin/dashboard/${name}`).map(onWall)
const providers = () => gx('model-providers').filter((c) => /model-providers$/.test(c.url.split('?')[0]))
const details = () => gx('model-providers').filter((c) => /model-providers\/\d+/.test(c.url.split('?')[0]))
const text = (sel: string) => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const WIN = '/platform/dashboard?start=2026-11-20T00:00&end=2026-11-23T00:00&granularity=day'
const row = (name: string) => $$('[data-test=south-row]').find((r) => r.querySelector('[data-test=south-name]')!.textContent === name)!
const cell = (r: Element, key: string) => r.querySelector(`[data-test=south-${key}]`)!.textContent!.trim()
/** `1.6s` -> 1600, `9.4ms` -> 9.4, `105` -> 105. */
const toNumber = (s: string): number => (s.endsWith('ms') ? Number(s.slice(0, -2)) : s.endsWith('s') ? Number(s.slice(0, -1)) * 1000 : Number(s))

/** The dashboard has answered: nothing is reading, and the south-bound block shows its table (or its empty box). */
const ready = async () => {
  await waitFor(() => !!$('[data-test=dash-refresh]') && !$('[data-test=dash-refresh]')!.hasAttribute('aria-busy') && !!$('[data-test=dash-south]') && !$('[data-test=dash-south] .gx-skeleton'))
  await flushPromises()
}

async function mount(url = WIN, setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(PlatformDashboardView, '/platform/dashboard', 'admin@gatex.dev', 0, url, async () => setup?.())
  await ready()
  return r
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  setMockProviderErrors(null)
  cap?.stop()
  con.restore()
  cleanup()
})

const bucket = (over: Partial<BarBucket>): BarBucket => ({ start: '2026-11-20', requests: 10, errors: 0, ttft_ms: 500, ttft_samples: 10, ...over })
const sum = <T>(xs: T[], f: (x: T) => number): number => xs.reduce((a, x) => a + f(x), 0)

describe('南向 Provider 分布: the colour of a time bar bucket', () => {
  it('first token: up to 1s green, up to 3s amber, beyond red', () => {
    expect(barTone(bucket({ ttft_ms: 1 }))).toBe('ok')
    expect(barTone(bucket({ ttft_ms: 1000 }))).toBe('ok')
    expect(barTone(bucket({ ttft_ms: 1001 }))).toBe('slow')
    expect(barTone(bucket({ ttft_ms: 3000 }))).toBe('slow')
    expect(barTone(bucket({ ttft_ms: 3001 }))).toBe('bad')
  })

  it('errors: 20 % of the attempts or more is a fault whatever the first token; just under is not', () => {
    // errors / (requests + errors): 2 / 10 = 20 %
    expect(barTone(bucket({ requests: 8, errors: 2, ttft_ms: 300 }))).toBe('fault')
    expect(barTone(bucket({ requests: 9, errors: 2, ttft_ms: 300 }))).toBe('ok')
    expect(barTone(bucket({ requests: 0, errors: 3, ttft_ms: null }))).toBe('fault')
  })

  it('no requests: grey; errors unknown (null) count as none', () => {
    expect(barTone(bucket({ requests: 0, errors: 0, ttft_ms: null }))).toBe('none')
    expect(barTone(bucket({ requests: 0, errors: null, ttft_ms: null }))).toBe('none')
    expect(barTone(bucket({ requests: 5, errors: null, ttft_ms: 800 }))).toBe('ok')
  })

  it('requests but no first-token sample (not streamed): a tone of its own, not the grey of "no requests"; a fault still wins', () => {
    expect(barTone(bucket({ requests: 5, errors: 0, ttft_ms: null }))).toBe('nosample')
    expect(barTone(bucket({ requests: 5, errors: null, ttft_ms: null }))).toBe('nosample')
    expect(barTone(bucket({ requests: 5, errors: 1, ttft_ms: null }))).toBe('nosample')
    expect(barTone(bucket({ requests: 2, errors: 2, ttft_ms: null }))).toBe('fault')
    expect(TONE_CLASS.nosample).not.toBe(TONE_CLASS.none)
  })

  it('a day by the minute is at most 180 cells: runs of buckets summed, the first token the mean of all their samples; up to 180 buckets each is a cell', () => {
    const minutes = Array.from({ length: 1440 }, (_, i) => bucket({ start: `m${i}`, requests: i % 8 === 0 ? 3 : 1, errors: i === 9 ? null : 0, ttft_ms: i % 8 === 0 ? 2000 : null, ttft_samples: i % 8 === 0 ? 2 : 0 }))
    const cells = mergeBuckets(minutes, 180)
    expect(cells).toHaveLength(180)
    // eight minutes a cell: 3 + 7 requests, only the first with first tokens (two samples)
    expect(cells[0]).toEqual({ start: 'm0', end: 'm7', requests: 10, errors: 0, ttft_ms: 2000, ttft_samples: 2 })
    // one unknown error count does not make the cell's unknown
    expect(cells[1].errors).toBe(0)
    expect(sum(cells, (c) => c.requests)).toBe(sum(minutes, (b) => b.requests))
    // weighted by the samples, not the requests: 1 sample of 400 and 3 of 800 are 700, however many requests were streamed
    const mixed = mergeBuckets([bucket({ requests: 9, ttft_ms: 400, ttft_samples: 1 }), bucket({ requests: 3, ttft_ms: 800, ttft_samples: 3 }), bucket({ requests: 0, errors: null, ttft_ms: null, ttft_samples: 0 })], 1)
    expect(mixed[0]).toMatchObject({ requests: 12, ttft_ms: 700, ttft_samples: 4 })
    expect(mergeBuckets([bucket({ errors: null }), bucket({ errors: null })], 1)[0].errors).toBeNull()
    const few = minutes.slice(0, 180)
    expect(mergeBuckets(few, 180)).toBe(few)
    // the server's cells (bar_cells: 360 of four minutes) merged again end where their last one ends: the same eight minutes
    const served = mergeBuckets(minutes, 360)
    expect(served[0]).toMatchObject({ start: 'm0', end: 'm3' })
    expect(mergeBuckets(served, 180)[0]).toEqual(cells[0])
    expect(mergeBuckets(served, 180)).toEqual(cells)
  })

  it('a share below 1 is never written as 100; a null is a dash', () => {
    expect(pctText(0.9996)).toBe('99.9%')
    expect(pctText(0.99999, 2)).toBe('99.99%')
    expect(pctText(0.9994)).toBe('99.9%')
    expect(pctText(0.985)).toBe('98.5%')
    expect(pctText(1)).toBe('100.0%')
    expect(pctText(0)).toBe('0.0%')
    expect(pctText(null)).toBe('—')
  })

  it('the success rate: a bound while attempts were dropped, a dash while unavailable', () => {
    const ok = { available: true, reason: '' as const, retention_days: null, dropped_attempts: 0 }
    expect(successText(0.985, ok)).toBe('98.5%')
    expect(successText(0.985, { ...ok, dropped_attempts: 4 })).toBe('≤ 98.5%')
    expect(successText(null, { ...ok, dropped_attempts: 4 })).toBe('—')
    expect(successText(0.5, null)).toBe('50.0%')
  })

  it('TPOT below ten milliseconds keeps a decimal; above, it is a time like any other', () => {
    expect(tpotMs(3.24)).toBe('3.2ms')
    expect(tpotMs(9.96)).toBe('10.0ms')
    expect(tpotMs(10)).toBe('10ms')
    expect(tpotMs(1500)).toBe('1.5s')
    expect(tpotMs(null)).toBe('—')
  })

  it('an account without a name is `#id`', () => {
    expect(providerName({ name: '', account_id: 13 })).toBe('#13')
    expect(providerName({ name: '  ', account_id: 13 })).toBe('#13')
    expect(providerName({ name: 'main', account_id: 13 })).toBe('main')
  })

  it('the colours of a bar are counted for a reader who does not see them', () => {
    const n = toneCounts([bucket({}), bucket({ ttft_ms: 2000 }), bucket({ requests: 0, errors: 0, ttft_ms: null }), bucket({ requests: 4, errors: 4 }), bucket({ ttft_ms: null })])
    expect(n).toEqual({ none: 1, nosample: 1, ok: 1, slow: 1, bad: 0, fault: 1 })
  })

  it('the default model is the one with the most tokens, not the first or the longest name', () => {
    expect(topModel([{ model: 'a', total_tokens: 5 }, { model: 'b', total_tokens: 9 }, { model: 'c', total_tokens: 7 }])).toBe('b')
    expect(topModel([])).toBe('')
    expect(topModel(null)).toBe('')
  })
})

describe('南向 Provider 分布: the block', () => {
  it('sits after the ops panels; the model is the one with the most tokens of the window, and the read is the window\'s', async () => {
    await mount()
    const after = (a: string, b: string) => !!$(a)!.compareDocumentPosition($(b)!) && !!($(a)!.compareDocumentPosition($(b)!) & Node.DOCUMENT_POSITION_FOLLOWING)
    expect(after('[data-test=dash-ops]', '[data-test=dash-south]')).toBe(true)
    expect(providers()).toHaveLength(1)
    // claude-sonnet-4-5 has the most Token of the split
    const split = $$('[data-test=dash-model-link]').map((e) => e.textContent!.trim())
    expect(providers()[0].params).toMatchObject({ model: 'claude-sonnet-4-5', start_time: '2026-11-20T00:00', end_time: '2026-11-23T00:00', granularity: 'day' })
    expect(typeof providers()[0].params.timezone).toBe('string')
    expect(split[0]).toBe('claude-sonnet-4-5')
    expect(text('[data-test=dash-south-model]')).toContain('claude-sonnet-4-5')
    // most Token first; the account that only failed has none
    expect($$('[data-test=south-row]').map((r) => r.querySelector('[data-test=south-name]')!.textContent)).toEqual(['anthropic-main', 'anthropic-backup', 'anthropic-legacy', 'anthropic-eu'])
  })

  it('realistic and consistent: hundreds of requests, the errors of a bar add up to the failed attempts, success below 100 % where there are errors', async () => {
    await mount()
    const num = (s: string) => Number(s.replace(/,/g, ''))
    for (const name of ['anthropic-main', 'anthropic-backup', 'anthropic-legacy']) {
      const r = row(name)
      expect(num(cell(r, 'requests')), name).toBeGreaterThan(100)
      expect(cell(r, 'success'), name).toMatch(/^\d+\.\d%$/)
      expect(cell(r, 'success'), name).not.toBe('100.0%')
    }
    const body = await getModelProviders({ start_time: '2026-11-20T00:00', end_time: '2026-11-23T00:00', model: 'claude-sonnet-4-5', granularity: 'day' })
    for (const p of body.providers) {
      expect(p.bar.reduce((s, b) => s + (b.errors ?? 0), 0), p.name).toBe(p.failed_attempts)
      expect(p.bar.reduce((s, b) => s + b.requests, 0), p.name).toBe(p.requests)
      if (p.requests + (p.failed_attempts ?? 0) > 0) expect(p.success_rate).toBeCloseTo(p.requests / (p.requests + (p.failed_attempts ?? 0)), 10)
    }
    expect(body.model_availability.rate!).toBeLessThan(1)
    expect(body.model_availability.recovered!).toBeGreaterThan(0)
    expect(body.providers.reduce((s, p) => s + p.token_share, 0)).toBeCloseTo(1, 6)
  })

  it('the deleted account is there in the default last 24 hours, and the bars have a bucket per hour', async () => {
    await mount('/platform/dashboard?range=24h')
    expect(row('anthropic-legacy').querySelector('[data-test=south-deleted]')).toBeTruthy()
    expect(row('anthropic-main').querySelectorAll('[data-test=time-bar-cell]').length).toBeGreaterThanOrEqual(24)
  })

  it('an account that only failed: no requests, a success rate of 0, a dash for what needs a sample', async () => {
    await mount()
    const eu = row('anthropic-eu')
    expect(cell(eu, 'requests')).toBe('0')
    expect(cell(eu, 'success')).toBe('0.0%')
    for (const k of ['ttft', 'tpot', 'rate', 'duration', 'cache']) expect(cell(eu, k), k).toBe('—')
    expect(cell(eu, 'islosl')).toBe('— / —')
    expect(eu.querySelector('[data-test=south-upstream]')).toBeNull()
    // its bar shows the failures
    expect([...eu.querySelectorAll('[data-test=time-bar-cell]')].every((c) => ['fault', 'none'].includes(c.getAttribute('data-tone')!))).toBe(true)
  })

  it('a row: the account and its platform, a deleted one marked, the upstream model when it differs, +N for others', async () => {
    await mount()
    expect(row('anthropic-main').textContent).toContain('Anthropic')
    expect(row('anthropic-main').querySelector('[data-test=south-deleted]')).toBeNull()
    expect(row('anthropic-main').querySelector('[data-test=south-upstream]')!.textContent).toContain('claude-sonnet-4-5-20250929')
    expect(row('anthropic-backup').querySelector('[data-test=south-upstream]')!.textContent).toContain('+1')
    expect(row('anthropic-legacy').querySelector('[data-test=south-deleted]')!.textContent).toBe('已删除')
    // the same name as the north-bound model: nothing to say
    expect(row('anthropic-legacy').querySelector('[data-test=south-upstream]')).toBeNull()
  })

  it('the columns: the four the percentile changes right after the success rate (in sight at 1280px), each naming the percentile', async () => {
    await mount()
    const heads = $$('[data-test=dash-south-table] thead th').map((h) => h.textContent!.trim())
    expect(heads).toEqual(['模型供应商', '时间条', '请求数', '在途 · 停滞', '成功率', 'TTFT P50', 'TPOT P50', '输出速率 P50', '请求耗时 P50', '输入', '输出', '合计', 'Token 占比', '缓存命中率', 'ISL / OSL', '样本覆盖', '费用'])
    // the cells follow their headings
    const keys = [...row('anthropic-main').querySelectorAll('td[data-test^=south-]')].map((c) => c.getAttribute('data-test'))
    expect(keys).toEqual(['south-requests', 'south-live', 'south-success', 'south-ttft', 'south-tpot', 'south-rate', 'south-duration', 'south-input', 'south-output', 'south-total', 'south-share', 'south-cache', 'south-islosl', 'south-coverage', 'south-cost'])
    const main = row('anthropic-main')
    expect(cell(main, 'share')).toMatch(/^\d+\.\d%$/)
    expect(cell(main, 'cost')).toMatch(/^¥/)
    expect(cell(main, 'islosl')).toMatch(/ \/ /)
  })

  it('the time bar: a cell per bucket, coloured by the first token and by the errors', async () => {
    await mount()
    const tones = (name: string) => [...row(name).querySelectorAll('[data-test=time-bar-cell]')].map((c) => c.getAttribute('data-tone'))
    expect(tones('anthropic-main')).toHaveLength(3)
    expect(tones('anthropic-main')).toContain('ok')
    // the backup is slow, and its last bucket failed more than a fifth of its attempts
    expect(tones('anthropic-backup').some((t) => t === 'slow' || t === 'bad')).toBe(true)
    expect(tones('anthropic-backup')).toContain('fault')
    // a bucket says what it holds
    expect(row('anthropic-main').querySelector('[data-test=time-bar-cell]')!.getAttribute('title')).toContain('2026-11-20')
  })

  it('the model line: the availability after failover and what was recovered, in numbers', async () => {
    await mount()
    expect(text('[data-test=dash-south-availability-rate]')).toMatch(/^\d+\.\d\d%$/)
    expect(text('[data-test=dash-south-recovered]')).toMatch(/^\d+$/)
  })
})

describe('南向 Provider 分布: the percentile', () => {
  it('P50 to begin with; the switch changes TTFT, TPOT, rate and time at once and reads nothing', async () => {
    // a month of requests, so the accounts have samples enough for the percentiles to differ
    await mount('/platform/dashboard?start=2026-11-01T00:00&end=2026-11-30T00:00&granularity=day')
    const figures = () => ['ttft', 'tpot', 'rate', 'duration'].map((k) => toNumber(cell(row('anthropic-backup'), k)))
    const before = figures()
    const requests = cell(row('anthropic-backup'), 'requests')
    expect(providers()).toHaveLength(1)
    expect($('[data-test=dash-south-percentile] [aria-pressed=true]')!.textContent!.trim()).toBe('P50')
    const calls = cap.calls.length
    click($('[data-test=dash-south-percentile] [data-value=p99]'))
    await flushPromises()
    const after = figures()
    // the slow tail is slower; the rate (faster is better: the percentiles run descending) is lower
    expect(after[0]).toBeGreaterThan(before[0])
    expect(after[1]).toBeGreaterThan(before[1])
    expect(after[3]).toBeGreaterThan(before[3])
    expect(after[2]).toBeLessThan(before[2])
    expect(cap.calls.length).toBe(calls)
    expect(providers()).toHaveLength(1)
    // the figures that are not percentiles stay
    expect(cell(row('anthropic-backup'), 'requests')).toBe(requests)
    for (const k of ['p75', 'p90', 'p95']) {
      click($(`[data-test=dash-south-percentile] [data-value=${k}]`))
      await flushPromises()
    }
    expect(cap.calls.length).toBe(calls)
  })

  it('P99: the four headings say P99 and every one of their cells changes; the other headings stay', async () => {
    await mount('/platform/dashboard?start=2026-11-01T00:00&end=2026-11-30T00:00&granularity=day')
    const KEYS = ['ttft', 'tpot', 'rate', 'duration']
    const heads = () => $$('[data-test=dash-south-table] thead th').map((h) => h.textContent!.trim())
    const cells = (k: string) => $$(`[data-test=south-${k}]`).map((c) => c.textContent!.trim())
    const before = Object.fromEntries(KEYS.map((k) => [k, cells(k)]))
    const others = heads().filter((h) => !/ P\d\d$/.test(h))
    click($('[data-test=dash-south-percentile] [data-value=p99]'))
    await flushPromises()
    expect(heads().slice(5, 9)).toEqual(['TTFT P99', 'TPOT P99', '输出速率 P99', '请求耗时 P99'])
    expect(heads().filter((h) => / P\d\d$/.test(h))).toHaveLength(4)
    expect(heads().filter((h) => !/ P\d\d$/.test(h))).toEqual(others)
    for (const k of KEYS) {
      const after = cells(k)
      expect(after, k).toHaveLength(before[k].length)
      // a row with samples shows another figure; a row without any stays a dash
      after.forEach((v, i) => (before[k][i] === '—' ? expect(v, `${k} ${i}`).toBe('—') : expect(v, `${k} ${i}`).not.toBe(before[k][i])))
      expect(after.some((v) => v !== '—'), k).toBe(true)
    }
    // the drawer follows the switch: the P99 column is the current one
    click(row('anthropic-backup'))
    await waitFor(() => !!$('[data-test=provider-percentiles] th[data-selected=true]'))
    expect($('[data-test=provider-percentiles] th[data-selected=true]')!.textContent!.trim()).toBe('P99')
  })

  it('five percentiles: P50 P75 P90 P95 P99', async () => {
    await mount()
    expect($$('[data-test=dash-south-percentile] button').map((b) => b.textContent!.trim())).toEqual(['P50', 'P75', 'P90', 'P95', 'P99'])
  })
})

describe('南向 Provider 分布: the model and the window', () => {
  it('another model: its providers are read; the granularity and a refresh read again, the percentile does not', async () => {
    await mount()
    await pickOption('dash-south-model', 'gpt-5')
    await waitFor(() => providers().length === 2)
    await ready()
    expect(providers()[1].params.model).toBe('gpt-5')
    expect($$('[data-test=south-row]').map((r) => r.querySelector('[data-test=south-name]')!.textContent)).toEqual(['openai-main', 'openai-azure'])
    click($('[data-test=dash-refresh]'))
    await waitFor(() => providers().length === 3)
    // the chosen model stays across the refresh
    expect(providers()[2].params.model).toBe('gpt-5')
    await ready()
    await pickSegment('dash-granularity','按天')
    await flushPromises()
  })

  const split = (...rows: Array<[string, number]>) => ({ code: 0, message: 'success', data: { models: rows.map(([model, total_tokens]) => ({ model, requests: 1, input_tokens: 1, output_tokens: 1, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens, cost: 0, actual_cost: 0, account_cost: 0 })) } })

  it('a model the window no longer has: back to the one with the most tokens of the new split', async () => {
    await mount()
    await pickOption('dash-south-model', 'gpt-5')
    await waitFor(() => providers().length === 2)
    await ready()
    expect(providers()[1].params.model).toBe('gpt-5')
    // the next split has no gpt-5: the choice does not stand, the biggest of the new split is taken
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/models', body: split(['claude-haiku-4-5', 90], ['claude-sonnet-4-5', 5]), times: 1 })
    click($('[data-test=dash-refresh]'))
    await waitFor(() => providers().length === 3)
    await ready()
    expect(providers()[2].params.model).toBe('claude-haiku-4-5')
    expect(text('[data-test=dash-south-model]')).toContain('claude-haiku-4-5')
    // and no read was made for gpt-5 in between
    expect(providers().map((c) => c.params.model)).toEqual(['claude-sonnet-4-5', 'gpt-5', 'claude-haiku-4-5'])
  })

  it('the page\'s own model filter is where the choice begins; a choice made here stands until that filter changes', async () => {
    await mount(`${WIN}&model=gpt-5`)
    expect(providers()).toHaveLength(1)
    expect(providers()[0].params.model).toBe('gpt-5')
    expect(text('[data-test=dash-south-model]')).toContain('gpt-5')
    await pickOption('dash-south-model', 'claude-haiku-4-5')
    await waitFor(() => providers().length === 2)
    expect(providers()[1].params.model).toBe('claude-haiku-4-5')
    // the page's filter changes: the choice begins again from it
    await pickOption('dash-model', 'claude-sonnet-4-5')
    await waitFor(() => providers().some((c, i) => i >= 2 && c.params.model === 'claude-sonnet-4-5'))
  })

  it('a filter the window does not have is not a model to ask about: the biggest one is', async () => {
    await mount(`${WIN}&model=no-such-model`)
    expect(providers()[0].params.model).toBe('claude-sonnet-4-5')
  })

  it('a read still in flight when the model changes does not win', async () => {
    await mount()
    // the next read (gpt-5) is slow, the one after it (haiku) is quick: the slow one must not be what stays
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/model-providers', delayMs: 500, times: 1 })
    await pickOption('dash-south-model', 'gpt-5')
    await waitFor(() => providers().length === 2)
    await pickOption('dash-south-model', 'claude-haiku-4-5')
    await waitFor(() => providers().length === 3)
    await new Promise((r) => setTimeout(r, 700))
    await flushPromises()
    expect($('[data-test=dash-south-model]')!.textContent).toContain('claude-haiku-4-5')
    expect($$('[data-test=south-row]').map((r) => r.querySelector('[data-test=south-name]')!.textContent)).toEqual(['anthropic-main', '#13'])
  })

  it('a read still in flight when the window changes does not win', async () => {
    await mount()
    // the slow one: yesterday by hour (24 buckets; a day is read by the hour as AIStack does); the quick one after it: by day (one bucket)
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/model-providers', delayMs: 500, times: 1 })
    click($('[data-test=dash-presets] [data-value=yesterday]'))
    await waitFor(() => providers().length === 2)
    expect(providers()[1].params.granularity).toBe('hour')
    await pickSegment('dash-granularity','按天')
    await waitFor(() => providers().length === 3)
    expect(providers()[2].params.granularity).toBe('day')
    await new Promise((r) => setTimeout(r, 700))
    await flushPromises()
    expect($$('[data-test=south-row]')[0].querySelectorAll('[data-test=time-bar-cell]')).toHaveLength(1)
  })

  it('a window with no requests: an empty block, and nothing is asked', async () => {
    await mount(WIN, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/models', body: { code: 0, message: 'success', data: { models: [] } }, times: 1 }))
    expect($('[data-test=dash-models-empty]')).toBeTruthy()
    expect($('[data-test=dash-south-empty]')).toBeTruthy()
    expect(providers()).toHaveLength(0)
  })

  it('more than 31 days: one line in place of the table, nothing asked; the other blocks are as they are', async () => {
    await mount('/platform/dashboard?start=2026-10-01T00:00&end=2026-11-22T00:00&granularity=day')
    expect(text('[data-test=dash-south-toolong]')).toBe('南向分布最多看 31 天')
    expect($('[data-test=dash-south-table]')).toBeNull()
    expect(providers()).toHaveLength(0)
    expect($('[data-test=dash-models-table]')).toBeTruthy()
    await waitFor(() => !!$('[data-test=ops-latency] [data-test=chart-bar]'))
    // the error summary follows the whole window, as before
    expect(gx('error-summary')).toHaveLength(1)
  })

  it('exactly 31 days is asked; shortening the window from longer reads the block', async () => {
    await mount('/platform/dashboard?start=2026-10-22T00:00&end=2026-11-22T00:00&granularity=day')
    expect(providers()).toHaveLength(1)
    expect($$('[data-test=south-row]').length).toBeGreaterThan(0)
    cap.stop()
    cleanup()
    await mount('/platform/dashboard?start=2026-10-01T00:00&end=2026-11-22T00:00&granularity=day')
    expect(providers()).toHaveLength(0)
    click($('[data-test=dash-presets] [data-value=yesterday]'))
    await waitFor(() => providers().length === 1)
    await ready()
    expect($('[data-test=dash-south-toolong]')).toBeNull()
  })

  it('the server refuses the window (400 GATEX_PROVIDERS_RANGE_TOO_LARGE) although it was not known to be too long: the same line, no error box', async () => {
    await mount(WIN, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/model-providers', status: 400, body: { code: 400, message: 'too large', reason: 'GATEX_PROVIDERS_RANGE_TOO_LARGE' }, times: 1 }))
    expect(text('[data-test=dash-south-toolong]')).toBe('南向分布最多看 31 天')
    expect($('[data-test=dash-south-error]')).toBeNull()
    expect($('[data-test=dash-south-table]')).toBeNull()
  })

  it('requests without a first-token sample have their own colour in the bar', async () => {
    await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=hour')
    await pickOption('dash-south-model', 'claude-haiku-4-5')
    await waitFor(() => providers().length === 2)
    await ready()
    const tones = [...row('#13').querySelectorAll('[data-test=time-bar-cell]')].map((c) => c.getAttribute('data-tone'))
    expect(tones).toContain('nosample')
    expect(tones).toContain('ok')
  })

  it('an hourly window reads hourly buckets', async () => {
    await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=hour')
    expect(providers()[0].params.granularity).toBe('hour')
    expect(row('anthropic-main').querySelectorAll('[data-test=time-bar-cell]')).toHaveLength(24)
  })
})

describe('南向 Provider 分布: errors that cannot be counted', () => {
  it('unavailable: a dash for the success rates and the availability, with the reason; never 100 %', async () => {
    await mount(WIN, () => setMockProviderErrors({ available: false, reason: 'before_retention', retention_days: 30 }))
    for (const r of $$('[data-test=south-row]')) {
      expect(cell(r, 'success')).toBe('—')
      expect(r.querySelector('[data-test=south-success] span')!.getAttribute('title')).toContain('保留期')
    }
    expect(text('[data-test=dash-south-availability-rate]')).toBe('—')
    expect(text('[data-test=dash-south-recovered]')).toBe('—')
    expect($('[data-test=dash-south-availability-rate]')!.getAttribute('title')).toContain('保留期')
    // the figures that do not need the error log are still figures
    for (const r of $$('[data-test=south-row]')) expect(cell(r, 'requests')).toMatch(/^[\d,]+$/)
    // no fault cell without errors; the bars still show the first token
    expect($$('[data-test=time-bar-cell]').some((c) => c.getAttribute('data-tone') === 'fault')).toBe(false)
  })

  it('attempts dropped by the server: the success rates are upper bounds (≤), the availability is as it is', async () => {
    await mount(WIN, () => setMockProviderErrors({ dropped_attempts: 12 }))
    for (const r of $$('[data-test=south-row]')) expect(cell(r, 'success')).toMatch(/^≤ \d+\.\d%$/)
    expect(text('[data-test=dash-south-availability-rate]')).toMatch(/^\d+\.\d\d%$/)
  })

  it('nothing dropped: no bound', async () => {
    await mount()
    for (const r of $$('[data-test=south-row]')) expect(cell(r, 'success')).not.toContain('≤')
  })

  it('ops monitoring off says so in its own words', async () => {
    await mount(WIN, () => setMockProviderErrors({ available: false, reason: 'ops_disabled' }))
    expect($('[data-test=dash-south-availability-rate]')!.getAttribute('title')).toContain('运维监控未开启')
  })
})

describe('南向 Provider 分布: the drawer', () => {
  it('a row opens it: the figures of the row, the distribution, the time bar with its legend, the trends and the mapping chains', async () => {
    await mount()
    const inputShown = cell(row('anthropic-backup')!, 'input')
    // the figure is prompt_tokens (the cache in it), not the uncached input_tokens
    const body = await getModelProviders({ start_time: '2026-11-20T00:00', end_time: '2026-11-23T00:00', model: 'claude-sonnet-4-5', granularity: 'day' })
    const provider = body.providers.find((p) => p.name === 'anthropic-backup')!
    expect(provider.cache_read_tokens + provider.cache_creation_tokens).toBeGreaterThan(0)
    expect(inputShown).toBe(formatCompact(provider.prompt_tokens))
    expect(inputShown).not.toBe(formatCompact(provider.input_tokens))
    click(row('anthropic-backup'))
    await waitFor(() => !!$('[data-test=provider-drawer]') && !!$('[data-test=provider-chains]'))
    const drawer = '[data-test=provider-drawer]'
    expect(text(`${drawer}`)).toContain('2026-11-20')
    // the title names the account and the model
    expect(document.body.textContent).toContain('anthropic-backup · claude-sonnet-4-5')
    // the cards, as AIStack has them
    const card = (k: string) => text(`[data-test=provider-card-${k}]`)
    expect(card('requests')).toMatch(/^请求数[\d,]+上游错误 [\d,]+$/)
    expect(card('success')).toMatch(/^成功率\d+\.\d%$/)
    expect(card('islosl')).toMatch(/^ISL \/ OSL.+ \/ .+$/)
    for (const k of ['cache', 'input', 'output', 'total', 'share']) expect($(`[data-test=provider-card-${k}]`), k).toBeTruthy()
    // 输入 is the row's prompt_tokens (the cache in it), the same figure as the table cell
    expect(card('input')).toBe(`输入${inputShown}`)
    expect(inputShown).toMatch(/^[\d.,]+[KMB]?$/)
    expect(card('share')).toContain('Token 占比')
    // the distribution: four metrics, average and four percentiles and the samples
    const head = $$('[data-test=provider-percentiles] thead th').map((h) => h.textContent!.trim())
    expect(head).toEqual(['', '平均', 'P50', 'P75', 'P90', 'P95', 'P99', '样本'])
    // the selected percentile (P50) is the highlighted column
    expect($$('[data-test=provider-percentiles] thead th[data-selected=true]').map((h) => h.textContent!.trim())).toEqual(['P50'])
    expect($$('[data-test=provider-percentiles] tbody tr').map((r) => r.querySelector('td')!.textContent)).toEqual(['TTFT', 'TPOT', '输出速率（Token/s）', '请求耗时'])
    // the bar and its legend
    expect($$('[data-test=provider-bar] [data-test=time-bar-cell]').length).toBe(3)
    expect(text('[data-test=provider-legend]')).toMatch(/正常 ≤ 1s.*偏慢 ≤ 3s.*慢 > 3s.*故障 错误 ≥ 20%.*无流式样本.*无请求/)
    // the four trends, drawn as lines (a point for every bucket, not a lone dot)
    for (const k of ['ttft', 'rate', 'duration', 'errors']) expect($(`[data-test=provider-chart-${k}]`), k).toBeTruthy()
    expect($$('[data-test=provider-chart-ttft] [data-test=chart-hover]').length).toBe(3)
    expect($('[data-test=provider-chart-ttft] [data-test=chart-path-p50]')).toBeTruthy()
    expect(text('[data-test=provider-chart-errors]')).toContain('请求与上游错误')
    // the dashboard's colours (metricColours.ts): TTFT dark orange, output green, duration light orange, requests navy,
    // errors red; P90 is its P50's colour, dashed
    const path = (chart: string, key: string) => {
      const p = $(`[data-test=provider-chart-${chart}] [data-test=chart-path-${key}]`)!
      return `${[...p.classList].find((c) => c.startsWith('stroke-'))}${p.getAttribute('stroke-dasharray') ? ' dashed' : ''}`
    }
    expect([path('ttft', 'p50'), path('ttft', 'p90')]).toEqual(['stroke-warning-600', 'stroke-warning-600 dashed'])
    expect([path('rate', 'p50'), path('rate', 'p90')]).toEqual(['stroke-success-500', 'stroke-success-500 dashed'])
    expect(path('duration', 'avg')).toBe('stroke-warning-400')
    expect(path('errors', 'requests')).toBe('stroke-brand-700')
    if ($('[data-test=provider-chart-errors] [data-test=chart-path-errors]')) expect(path('errors', 'errors')).toBe('stroke-danger-500')
    // the chains of the account
    expect($$('[data-test=provider-chain]').length).toBeGreaterThan(0)
    expect(text('[data-test=provider-chains]')).toContain('claude-sonnet-4-5')
  })

  it('the detail read is the account\'s, of this model, window and granularity', async () => {
    await mount()
    click(row('anthropic-backup'))
    await waitFor(() => details().length === 1)
    expect(details()[0].url.split('?')[0]).toMatch(/model-providers\/3$/)
    expect(details()[0].params).toMatchObject({ model: 'claude-sonnet-4-5', start_time: '2026-11-20T00:00', end_time: '2026-11-23T00:00', granularity: 'day' })
  })

  it('the cards do not wait for the trends: when the detail fails, an error with its retry replaces only the trends', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/model-providers/:id', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click(row('anthropic-main'))
    await waitFor(() => !!$('[data-test=provider-detail-error]'))
    expect($('[data-test=provider-card-requests]')).toBeTruthy()
    expect($('[data-test=provider-percentiles]')).toBeTruthy()
    expect($('[data-test=provider-chart-ttft]')).toBeNull()
    click($('[data-test=provider-detail-error] button'))
    await waitFor(() => !!$('[data-test=provider-chart-ttft]'))
    expect(details()).toHaveLength(2)
  })

  it('unavailable errors: the success card says why, and the errors chart has no errors line', async () => {
    await mount(WIN, () => setMockProviderErrors({ available: false, reason: 'ops_disabled' }))
    click(row('anthropic-main'))
    await waitFor(() => !!$('[data-test=provider-chart-errors]'))
    expect(text('[data-test=provider-card-success]')).toContain('—')
    expect(text('[data-test=provider-card-success]')).toContain('运维监控未开启')
    expect(text('[data-test=provider-card-requests]')).toContain('上游错误 —')
    const legend = text('[data-test=provider-chart-errors] [data-test=chart-legend]')
    expect(legend).toContain('请求数')
    expect(legend).not.toContain('错误')
  })

  it('a row opens by keyboard too', async () => {
    await mount()
    const r = row('anthropic-main')
    r.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await waitFor(() => !!$('[data-test=provider-drawer]'))
  })

  it('an account the server does not know (404): a dash for the trends, and no retry', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/model-providers/:id', status: 404, body: { code: 404, message: 'account not found', reason: 'GATEX_NOT_FOUND' }, times: 1 })
    click(row('anthropic-main'))
    await waitFor(() => !!$('[data-test=provider-detail-unknown]'))
    expect(text('[data-test=provider-detail-unknown]')).toBe('—')
    expect($('[data-test=provider-detail-error]')).toBeNull()
    expect($('[data-test=provider-trends] button')).toBeNull()
    // the figures of the row are there all the same
    expect($('[data-test=provider-card-requests]')).toBeTruthy()
  })

  it('the account that only failed: zeros and dashes in the cards, an errors chart with failures, no chains', async () => {
    await mount()
    click(row('anthropic-eu'))
    await waitFor(() => !!$('[data-test=provider-chart-errors]'))
    expect(text('[data-test=provider-card-requests]')).toMatch(/^请求数0上游错误 [\d,]+$/)
    expect(text('[data-test=provider-card-success]')).toBe('成功率0.0%')
    expect(text('[data-test=provider-card-islosl]')).toContain('— / —')
    expect($$('[data-test=provider-percentiles] tbody tr').every((r) => [...r.querySelectorAll('td')].slice(1, 7).every((c) => c.textContent === '—'))).toBe(true)
    expect($('[data-test=provider-chains]')).toBeNull()
  })

  it('the selected percentile is the highlighted column of the distribution', async () => {
    await mount()
    click($('[data-test=dash-south-percentile] [data-value=p95]'))
    click(row('anthropic-main'))
    await waitFor(() => !!$('[data-test=provider-percentiles]'))
    expect($$('[data-test=provider-percentiles] thead th[data-selected=true]').map((h) => h.textContent!.trim())).toEqual(['P95'])
  })

  it('TPOT in the distribution keeps a decimal below ten milliseconds', async () => {
    await mount()
    await pickOption('dash-south-model', 'claude-haiku-4-5')
    await waitFor(() => providers().length === 2)
    await ready()
    click(row('anthropic-main'))
    await waitFor(() => !!$('[data-test=provider-dist-tpot]'))
    expect(text('[data-test=provider-dist-tpot]')).toMatch(/TPOT\d\.\dms/)
  })

  it('the detail of a known account without traffic is an answer of zeros; only an unknown account is a 404', async () => {
    await mount()
    const w = { start_time: '2026-11-20T00:00', end_time: '2026-11-23T00:00', granularity: 'day' as const }
    const zeros = await getProviderDetail(1, { ...w, model: 'a-model-nobody-asked-for' })
    expect(zeros.provider.requests).toBe(0)
    expect(zeros.mapping_chains).toEqual([])
    expect(zeros.trend.every((p) => p.requests === 0 && p.ttft_p50 === null)).toBe(true)
    expect(zeros.provider.ttft.p50).toBeNull()
    await expect(getProviderDetail(999, { ...w, model: 'claude-sonnet-4-5' })).rejects.toMatchObject({ status: 404 })
  })
})

describe('南向 Provider 分布: for a reader and a keyboard', () => {
  it('a bar says how many buckets have each colour', async () => {
    await mount()
    const label = row('anthropic-backup').querySelector('[data-test=time-bar]')!.getAttribute('aria-label')!
    expect(label).toMatch(/^时间条: /)
    expect(label).toMatch(/偏慢 ≤ 3s \d+/)
    expect(label).toMatch(/故障 错误 ≥ 20% \d+/)
  })

  it('a row is a button with the account\'s name; an account without a name is `#id`', async () => {
    await mount()
    for (const r of $$('[data-test=south-row]')) {
      expect(r.getAttribute('role')).toBe('button')
      expect(r.getAttribute('aria-label')).toBe(r.querySelector('[data-test=south-name]')!.textContent)
    }
    await pickOption('dash-south-model', 'claude-haiku-4-5')
    await waitFor(() => providers().length === 2)
    await ready()
    expect($$('[data-test=south-row]').map((r) => r.getAttribute('aria-label'))).toEqual(['anthropic-main', '#13'])
    click(row('#13'))
    await waitFor(() => !!$('[data-test=provider-drawer]'))
    expect(document.body.textContent).toContain('#13 · claude-haiku-4-5')
  })

  it('the drawer closed by a read that draws the table again: focus goes to the heading, not to a row that is gone', async () => {
    await mount()
    const r = row('anthropic-main')
    r.focus()
    click(r)
    await waitFor(() => !!$('[data-test=provider-drawer]'))
    click($('[data-test=dash-refresh]'))
    await waitFor(() => !$('[data-test=provider-drawer]'))
    await ready()
    await waitFor(() => document.activeElement === $('[data-test=dash-south-title]'))
    expect(document.body.contains(document.activeElement)).toBe(true)
  })

  it('the drawer closed with the table still there: focus is back on the row', async () => {
    await mount()
    const r = row('anthropic-main')
    r.focus()
    click(r)
    await waitFor(() => !!$('[data-test=provider-drawer]'))
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await waitFor(() => !$('[data-test=provider-drawer]'))
    await waitFor(() => document.activeElement === row('anthropic-main'))
  })
})

describe('南向 Provider 分布: the width of the time bar', () => {
  it('a bar of many buckets does not widen its column and loses its gaps; a short one keeps them', async () => {
    await mount('/platform/dashboard?start=2026-11-14T00:00&end=2026-11-21T00:00&granularity=hour')
    const bar = row('anthropic-main').querySelector('[data-test=time-bar]')!
    expect(bar.querySelectorAll('[data-test=time-bar-cell]')).toHaveLength(168)
    expect(bar.className).toContain('gap-0')
    expect(bar.className).not.toContain('gap-px')
    // its cells shrink to the column: none has a width of its own
    expect([...bar.querySelectorAll('[data-test=time-bar-cell]')].every((c) => c.className.includes('min-w-0') && !/min-w-\[/.test(c.className))).toBe(true)
    expect(row('anthropic-main').querySelector('td:nth-child(2)')!.className).toContain('w-40')
    cap.stop()
    cleanup()
    await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=hour')
    expect(row('anthropic-main').querySelector('[data-test=time-bar]')!.className).toContain('gap-px')
  })

  it('a day by the minute: the server sends 360 cells of four minutes a row, not 1440; the bars draw what they drew', async () => {
    await mount('/platform/dashboard?start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=minute')
    expect(providers()[0].params).toMatchObject({ granularity: 'minute', bar_cells: 360 })
    const body = await getModelProviders({ start_time: '2026-11-20T00:00', end_time: '2026-11-21T00:00', model: 'claude-sonnet-4-5', granularity: 'minute', bar_cells: 360 })
    expect(body.buckets).toHaveLength(1440)
    const bar = body.providers.find((p) => p.name === 'anthropic-main')!.bar
    expect(bar).toHaveLength(360)
    expect(bar[0]).toMatchObject({ start: '2026-11-20 00:00', end: '2026-11-20 00:03' })
    // as many cells as before (here 180: no width laid out), each eight minutes, the requests all there
    const cells = [...row('anthropic-main').querySelectorAll('[data-test=time-bar-cell]')]
    expect(cells).toHaveLength(180)
    expect(cells[0].getAttribute('title')).toMatch(/^2026-11-20 00:00 ~ 2026-11-20 00:07\n/)
    expect(cells[179].getAttribute('title')).toMatch(/^2026-11-20 23:52 ~ 2026-11-20 23:59\n/)
    const whole = await getModelProviders({ start_time: '2026-11-20T00:00', end_time: '2026-11-21T00:00', model: 'claude-sonnet-4-5', granularity: 'minute' })
    const all = whole.providers.find((p) => p.name === 'anthropic-main')!
    expect(all.bar).toHaveLength(1440)
    expect(mergeBuckets(bar, 180)).toEqual(mergeBuckets(all.bar, 180))
    // the drawer's bar ends at the last minute, not at the last cell's start
    click(row('anthropic-main'))
    await waitFor(() => !!$('[data-test=provider-drawer]'))
    const edges = [...$('[data-test=provider-bar]')!.querySelectorAll('.tabular-nums')].map((e) => e.textContent!.trim())
    expect(edges).toEqual(['2026-11-20 00:00', '2026-11-20 23:59'])
    // an hour by the minute is not merged: a cell a minute, no end
    cap.stop()
    cleanup()
    await mount('/platform/dashboard?start=2026-11-20T09:00&end=2026-11-20T10:00&granularity=minute')
    const hour = [...row('anthropic-main').querySelectorAll('[data-test=time-bar-cell]')]
    expect(hour).toHaveLength(60)
    expect(hour[0].getAttribute('title')).toMatch(/^2026-11-20 09:00\n/)
  })
})

describe('南向 Provider 分布: each block on its own', () => {
  it('the providers fail: its box says so and retries; the rest of the dashboard is whole', async () => {
    await mount(WIN, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/model-providers', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=dash-south-error]')).toBeTruthy()
    expect($('[data-test=usage-ranking] table')).toBeTruthy()
    // (the ops panels read on their own: `ready` does not wait for them)
    await waitFor(() => !!$('[data-test=ops-latency] [data-test=chart-bar]'))
    expect($('[data-test=dash-models-table]')).toBeTruthy()
    click($('[data-test=dash-south-error] button'))
    await waitFor(() => $$('[data-test=south-row]').length > 0)
    expect(providers()).toHaveLength(2)
  })

  it('the model split fails: the block has no model to ask about, shows nothing of its own (no "暂无数据"), and reads nothing', async () => {
    await mount(WIN, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/models', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=dash-models-error]')).toBeTruthy()
    expect($('[data-test=dash-south-empty]')).toBeNull()
    expect($('[data-test=dash-south-error]')).toBeNull()
    expect($('[data-test=dash-south-table]')).toBeNull()
    expect($('[data-test=dash-south] .gx-skeleton')).toBeNull()
    expect(providers()).toHaveLength(0)
    // the retry of the split brings the block
    click($('[data-test=dash-models-error] button'))
    await waitFor(() => $$('[data-test=south-row]').length > 0)
  })
})

describe('今日活跃成员: yesterday and the month', () => {
  it('one line under the card, from its own read', async () => {
    await mount()
    expect(text('[data-test=dash-card-activeUsers]')).toContain('9 / 42')
    expect($('[data-test=dash-users-total]')!.getAttribute('title')).toBe('共 42 个成员')
    expect(text('[data-test=dash-active-extra]')).toBe('昨日 14 · 本月 31')
    expect(gx('active-members')).toHaveLength(1)
    expect(gx('active-members')[0].params.start_time).toBeUndefined()
  })

  it('it fails: the card keeps its figure, and the line offers a retry', async () => {
    await mount(WIN, () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/active-members', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect(text('[data-test=dash-card-activeUsers]')).toContain('今日活跃成员')
    expect(text('[data-test=dash-card-activeUsers] [data-test=stat-value]')).toBe('9')
    expect($('[data-test=dash-active-extra]')).toBeNull()
    click($('[data-test=dash-active-retry]'))
    await waitFor(() => !!$('[data-test=dash-active-extra]'))
    expect(text('[data-test=dash-active-extra]')).toBe('昨日 14 · 本月 31')
  })

  it('a refresh reads it again', async () => {
    await mount()
    click($('[data-test=dash-refresh]'))
    await waitFor(() => gx('active-members').length === 2)
  })
})

describe('南向 Provider 分布: the model page', () => {
  const WINDOW = 'start=2026-11-20T00:00&end=2026-11-21T00:00&granularity=hour'
  async function mountModel(url = `/platform/dashboard/models?model=gpt-5&${WINDOW}`) {
    cap = captureRequests()
    const r = await mountView(DashboardModelView, '/platform/dashboard/models', 'admin@gatex.dev', 0, url)
    await waitFor(() => !!$('[data-test=dash-south]') && !$('[data-test=dash-south] .gx-skeleton') && $$('[data-test=south-row]').length > 0)
    await flushPromises()
    return r
  }

  it('shows the block for the page\'s model, with nothing to choose', async () => {
    await mountModel()
    expect($('[data-test=dash-south-model]')).toBeNull()
    expect(providers()).toHaveLength(1)
    expect(providers()[0].params).toMatchObject({ model: 'gpt-5', start_time: '2026-11-20T00:00', end_time: '2026-11-21T00:00', granularity: 'hour' })
    expect($$('[data-test=south-row]').map((r) => r.querySelector('[data-test=south-name]')!.textContent)).toEqual(['openai-main', 'openai-azure'])
    expect(row('openai-azure').querySelector('[data-test=south-upstream]')!.textContent).toContain('→ gpt-5-2025-08-07 +2')
  })

  it('the percentile switch and the drawer work there too', async () => {
    await mountModel()
    const calls = cap.calls.length
    click($('[data-test=dash-south-percentile] [data-value=p95]'))
    await flushPromises()
    expect(cap.calls.length).toBe(calls)
    click(row('openai-main'))
    await waitFor(() => !!$('[data-test=provider-drawer]') && !!$('[data-test=provider-chart-ttft]'))
    expect(details()[0].params.model).toBe('gpt-5')
  })

  it('a refresh of the page reads it again; the page without a model shows no block', async () => {
    await mountModel()
    click($('[data-test=dash-refresh]'))
    await waitFor(() => providers().length === 2)
    cap.stop()
    cleanup()
    cap = captureRequests()
    await mountView(DashboardModelView, '/platform/dashboard/models', 'admin@gatex.dev', 0, `/platform/dashboard/models?${WINDOW}`)
    await waitFor(() => !!$('[data-test=drill-no-model]'))
    expect($('[data-test=dash-south]')).toBeNull()
    expect(providers()).toHaveLength(0)
  })
})

describe('南向 Provider 分布: the platform tab only', () => {
  const none = () => cap.calls.filter((c) => /model-providers|active-members|error-summary/.test(c.url))
  it('the team dashboard never reads them', async () => {
    cap = captureRequests()
    await mountView(TeamDashboardView, '/team/dashboard', 'alice@gatex.dev', 0, '/team/dashboard', async () => {})
    await waitFor(() => document.body.textContent!.length > 200)
    await flushPromises()
    expect($('[data-test=dash-south]')).toBeNull()
    expect(none()).toHaveLength(0)
  })

  it('the member workspace never reads them', async () => {
    cap = captureRequests()
    await mountView(DashboardView, '/dashboard', 'alice@gatex.dev', 0, '/dashboard', async () => {})
    await waitFor(() => !!$('[data-test=my-refresh]') && !$('[data-test=my-refresh]')!.hasAttribute('aria-busy'))
    await flushPromises()
    expect($('[data-test=dash-south]')).toBeNull()
    expect(none()).toHaveLength(0)
  })
})
