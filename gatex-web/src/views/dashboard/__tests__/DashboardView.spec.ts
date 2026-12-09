import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { GxDateRangePicker } from '@/components/base'
import { cleanup } from '@/components/base/__tests__/real'
import { listKeys } from '@/api/keys'
import { getUsageStats } from '@/api/usageRecords'
import { setMockFault } from '@/api/mock'
import { setMockFailingKeyStats } from '@/api/mock/usageRecordsData'
import { decodeEntities, formatCompact } from '@/components/house'
import { setMockServerTimezone } from '@/api/mock/zone'
import { setServerZone } from '@/utils/serverZone'
import { browserZone, dayText } from '@/utils/zoned'
import DashboardView from '../DashboardView.vue'
import { $, $$, btn, captureRequests, click, mountView, pickOption, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const pad = (n: number) => String(n).padStart(2, '0')
const dayStr = (offset: number) => {
  const d = new Date()
  const t = new Date(d.getFullYear(), d.getMonth(), d.getDate() + offset)
  return `${t.getFullYear()}-${pad(t.getMonth() + 1)}-${pad(t.getDate())}`
}
const RANGE = { start_date: dayStr(-6), end_date: dayStr(0) }
const get = (path: string) => cap.where('GET', path)
const stats = () => get('/usage/stats')
const snapshot = () => get('/usage/dashboard/snapshot-v2')
const text = (sel: string) => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const rowsOf = (card: string) => $$(`[data-test=${card}] [data-test=dist-row]`).map((r) => r.querySelector('td')!.textContent!.trim())

const ready = async () => {
  await waitFor(() => !!$('[data-test=my-refresh]') && !$('[data-test=my-refresh]')!.hasAttribute('aria-busy'))
  await flushPromises()
}

async function mount(email = 'alice@gatex.dev', index = 0, setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(DashboardView, '/dashboard', email, index, '/dashboard', async () => setup?.())
  await ready()
  return r
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('工作台: what is asked, and of whom', () => {
  it('reads the member endpoints only, for the last seven days by day; no admin read, no platform read', async () => {
    await mount()
    expect(stats().find((c) => c.params.api_key_id === undefined)!.params).toMatchObject(RANGE)
    expect(snapshot()).toHaveLength(1)
    expect(snapshot()[0].params).toMatchObject({ ...RANGE, granularity: 'day', include_trend: true, include_model_stats: true, include_group_stats: true })
    expect(get('/usage/dashboard/models')[0].params).toMatchObject({ ...RANGE, model_source: 'requested' })
    expect(get('/groups/available')).toHaveLength(1)
    expect(get('/keys')[0].params).toMatchObject({ page: 1, page_size: 100, sort_by: 'last_used_at', sort_order: 'desc' })
    // (the login and team selection before the page mounts are the session's, not the page's)
    expect(cap.calls.filter((c) => c.url.includes('/admin/') || c.url.includes('/gatex/admin'))).toEqual([])
    expect(cap.calls.filter((c) => c.url.includes('/native-users'))).toEqual([])
    // no group, key or model filter by default
    expect(snapshot()[0].params.group_id).toBeUndefined()
    expect(snapshot()[0].params.api_key_id).toBeUndefined()
    expect(snapshot()[0].params.model).toBeUndefined()
  })

  it('one stats read per key that was used (not per row): each with its own api_key_id', async () => {
    await mount()
    const perKey = stats().filter((c) => c.params.api_key_id !== undefined)
    expect(perKey.length).toBeGreaterThan(0)
    expect(new Set(perKey.map((c) => c.params.api_key_id)).size).toBe(perKey.length)
    expect(perKey.length).toBeLessThanOrEqual(20)
  })
})

describe('工作台 is the 我的 tab of 仪表盘', () => {
  const tabs = () => $$('[data-test=dashboard-tabs] a').map((a) => [a.textContent!.trim(), a.getAttribute('href'), a.getAttribute('aria-current')])

  it('a member has only 我的: no tab bar at all', async () => {
    await mount('bob@gatex.dev', 0)
    expect($('[data-test=dashboard-tabs]')).toBeNull()
  })

  it('a team administrator: 团队 / 我的, 我的 current', async () => {
    await mount('alice@gatex.dev', 0)
    expect(tabs()).toEqual([['团队', '/team/dashboard', null], ['我的', '/dashboard', 'page']])
  })

  it('the platform administrator: 全平台 / 团队 / 我的, 我的 current', async () => {
    await mount('admin@gatex.dev', 0)
    expect(tabs()).toEqual([['全平台', '/platform/dashboard', null], ['团队', '/team/dashboard', null], ['我的', '/dashboard', 'page']])
  })
})

describe('工作台: the days are the server\'s', () => {
  it('the last seven days are counted in the server\'s zone, which every read names', async () => {
    const zone = browserZone() === 'Pacific/Kiritimati' ? 'Pacific/Pago_Pago' : 'Pacific/Kiritimati'
    await mount('alice@gatex.dev', 0, () => setMockServerTimezone(zone))
    const today = dayText(Date.now(), zone)
    expect(snapshot()[0].params).toMatchObject({ end_date: today, timezone: zone })
    expect(snapshot()[0].params.start_date).toBe(dayText(Date.now() - 6 * 86400000, zone))
    for (const c of [...stats(), ...snapshot(), ...get('/usage/dashboard/models')]) expect(c.params.timezone, c.url).toBe(zone)
    // seven days in the chart, aligned to the server's days
    expect($$('[data-test=my-trend] [data-test=chart-hover]')).toHaveLength(7)
    setServerZone(null)
  })
})

describe('工作台: what is shown', () => {
  it('the five cards: requests, tokens with input and output, cache hit rate with read and write, cost with the standard cost, average response', async () => {
    await mount()
    const s = await getUsageStats(RANGE)
    const card = (k: string) => text(`[data-test=my-card-${k}]`)
    expect($$('[data-test^=my-card-]')).toHaveLength(5)
    expect(card('requests')).toContain(String(s.total_requests))
    const totalInput = s.total_input_tokens + s.total_cache_creation_tokens + s.total_cache_read_tokens
    expect(totalInput).toBeGreaterThan(s.total_input_tokens)
    // the hint: all the input (the cache in it) and the output, which add up to the headline
    expect(totalInput + s.total_output_tokens).toBe(s.total_tokens)
    expect(card('tokens')).toContain(`输入 ${formatCompact(totalInput)} / 输出 ${formatCompact(s.total_output_tokens)}`)
    const hit = (s.total_cache_read_tokens / totalInput) * 100
    expect(card('cache')).toContain(`${hit.toFixed(1)}%`)
    expect(card('cache')).toMatch(/命中 .+ \/ 写入 .+/)
    expect(card('cost')).toContain(`¥${s.total_actual_cost.toFixed(2)}`)
    expect(card('cost')).toContain('标准费用')
    expect(card('duration')).toMatch(/\d(\.\d)?s|\dms/)
    expect($('[data-test=my-cards]')!.textContent).not.toMatch(/NaN|undefined/)
  })

  it('request counts are whole numbers with thousands separators (1,998, not 2K), in the card and in the distribution tables; Tokens stay compact', async () => {
    const ok = (data: object) => ({ code: 0, message: 'success', data })
    await mount('alice@gatex.dev', 0, () => {
      setMockFault({ method: 'GET', path: '/usage/stats', body: ok({ total_requests: 1998, total_input_tokens: 76700, total_output_tokens: 87800, total_cache_tokens: 0, total_cache_creation_tokens: 0, total_cache_read_tokens: 0, total_tokens: 164500, total_cost: 0.56, total_actual_cost: 0.56, average_duration_ms: 1600 }) })
      setMockFault({ method: 'GET', path: '/usage/dashboard/snapshot-v2', body: ok({ granularity: 'day', trend: [], groups: [{ group_id: 2, group_name: '分组', requests: 1998, total_tokens: 164500, cost: 0.56, actual_cost: 0.56 }], models: [{ model: 'gpt-4o', requests: 1019, input_tokens: 1, output_tokens: 1, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 83900, cost: 0, actual_cost: 0 }] }) })
    })
    expect(text('[data-test=my-card-requests] [data-test=stat-value]')).toBe('1,998')
    expect(text('[data-test=my-card-tokens] [data-test=stat-value]')).toBe('164.5K')
    expect($('[data-test=my-models] [data-test=dist-row] td:nth-child(2)')!.textContent).toBe('1,019')
    expect($('[data-test=my-models] [data-test=dist-row] td:nth-child(3)')!.textContent).toBe('83.9K')
    expect($('[data-test=my-groups] [data-test=dist-row] td:nth-child(2)')!.textContent).toBe('1,998')
  })

  it('the token trend: input, output, cache write, cache read and the hit rate, on the seven days', async () => {
    await mount()
    expect($$('[data-test=my-trend] [data-test=chart-legend] li').map((l) => l.textContent!.trim())).toEqual(['输入', '输出', '缓存写入', '缓存命中', '缓存命中率'])
    expect($$('[data-test=my-trend] [data-test=chart-hover]')).toHaveLength(7)
    expect($('[data-test=my-trend] [data-test=chart-axis-right]')!.textContent).toBe('100%')
  })

  it('the three distributions: models, plans and API keys, with requests and tokens', async () => {
    await mount()
    expect(rowsOf('my-models').sort()).toEqual(['claude-sonnet-4', 'gemini-2.5-pro', 'gpt-4o'])
    expect(rowsOf('my-groups').length).toBeGreaterThan(0)
    expect(rowsOf('my-groups').every((n) => ['Claude 标准', 'OpenAI 标准', 'Gemini 实验'].includes(n))).toBe(true)
    expect(rowsOf('my-keys').length).toBeGreaterThan(0)
    expect($$('[data-test=my-models] [data-test=chart-arc]').length).toBeGreaterThan(0)
  })

  it('has no AIStack-only block and nothing of the old page', async () => {
    await mount()
    expect($('[data-test=recent-panel]')).toBeNull()
    expect($('[data-test=dash-context]')).toBeNull()
    expect(document.body.textContent).not.toMatch(/快捷操作|场景|模型 Token 使用趋势|GPU/)
    // the secret of a key is never on the page
    expect(document.body.textContent).not.toMatch(/sk-[a-z0-9]{20}/)
  })

  it('a member without use: zero cards, empty chart and distributions, no error', async () => {
    const ok = (data: object) => ({ code: 0, message: 'success', data })
    await mount('alice@gatex.dev', 0, () => {
      const zero = { total_requests: 0, total_input_tokens: 0, total_output_tokens: 0, total_cache_tokens: 0, total_cache_creation_tokens: 0, total_cache_read_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0 }
      setMockFault({ method: 'GET', path: '/usage/stats', body: ok(zero) })
      setMockFault({ method: 'GET', path: '/usage/dashboard/snapshot-v2', body: ok({ granularity: 'day', trend: null, models: null, groups: null }) })
      setMockFault({ method: 'GET', path: '/keys', body: ok({ items: [], total: 0, page: 1, page_size: 100, pages: 1 }) })
    })
    expect($$('[data-test$=-error]')).toHaveLength(0)
    expect(text('[data-test=my-card-requests]')).toContain('0')
    expect(text('[data-test=my-card-cache]')).toContain('0%')
    expect(text('[data-test=my-card-cache]')).not.toContain('0.0%')
    expect($('[data-test=my-trend] [data-test=chart-empty]')).not.toBeNull()
    for (const id of ['my-models', 'my-groups', 'my-keys']) expect($(`[data-test=${id}-empty]`), id).not.toBeNull()
    expect(document.body.textContent).not.toMatch(/NaN|undefined/)
  })
})

describe('工作台: the filters', () => {
  it('a model narrows the cards, the trend and the distributions; the model list is not read again', async () => {
    await mount()
    const modelReads = get('/usage/dashboard/models').length
    await pickOption('my-model', 'gpt-4o')
    await waitFor(() => stats().some((c) => c.params.model === 'gpt-4o' && c.params.api_key_id === undefined) && snapshot().length === 2)
    await ready()
    expect(snapshot()[1].params.model).toBe('gpt-4o')
    expect(stats().filter((c) => c.params.model === 'gpt-4o' && c.params.api_key_id !== undefined).length).toBeGreaterThan(0)
    expect(get('/usage/dashboard/models')).toHaveLength(modelReads)
    expect(rowsOf('my-models')).toEqual(['gpt-4o'])
    const s = await getUsageStats({ ...RANGE, model: 'gpt-4o' })
    expect(text('[data-test=my-card-requests]')).toContain(String(s.total_requests))
  })

  it('an API key narrows everything and resets the model; the keys list is not read again', async () => {
    await mount()
    await pickOption('my-model', 'gpt-4o')
    await ready()
    const keysReads = get('/keys').length
    click(document.getElementById('my-key'))
    await waitFor(() => $$('[role=option]').length > 1)
    const first = $$('[role=option]')[1]
    const name = first.textContent!.trim()
    click(first)
    await waitFor(() => snapshot().length === 3)
    await ready()
    const last = snapshot()[2].params
    expect(last.api_key_id).toBeTypeOf('number')
    expect(last.model).toBeUndefined()
    expect(get('/keys')).toHaveLength(keysReads)
    // the key distribution then holds that key alone
    expect(name).not.toBe('全部 API Key')
    expect(rowsOf('my-keys').length).toBeLessThanOrEqual(1)
  })

  it('a plan resets the key and the model, and the keys offered are those of the plan', async () => {
    await mount()
    await pickOption('my-group', 'Claude 标准')
    await waitFor(() => get('/keys').length === 2)
    await ready()
    expect(get('/keys')[1].params).toMatchObject({ group_id: 1 })
    expect(snapshot()[1].params).toMatchObject({ group_id: 1 })
    expect(snapshot()[1].params.api_key_id).toBeUndefined()
    expect(get('/usage/dashboard/models')[1].params.group_id).toBe(1)
  })

  it('another range reads every block again and clears the model', async () => {
    const { w } = await mount()
    await pickOption('my-model', 'gpt-4o')
    await ready()
    w.findComponent(GxDateRangePicker).vm.$emit('change', { startDate: dayStr(-2), endDate: dayStr(0), preset: null })
    await waitFor(() => snapshot().length === 3)
    await ready()
    expect(snapshot()[2].params).toMatchObject({ start_date: dayStr(-2), end_date: dayStr(0) })
    expect(snapshot()[2].params.model).toBeUndefined()
    expect($$('[data-test=my-trend] [data-test=chart-hover]')).toHaveLength(3)
  })

  it('by hour reads the trend again (the hours of the days); over seven days it is disabled with its reason and falls back', async () => {
    const { w } = await mount()
    click($('[data-test=my-granularity] [data-value=hour]'))
    await waitFor(() => snapshot().length === 2)
    await ready()
    expect(snapshot()[1].params.granularity).toBe('hour')
    expect($$('[data-test=my-trend] [data-test=chart-hover]')).toHaveLength(7 * 24)
    expect(stats().filter((c) => c.params.api_key_id === undefined)).toHaveLength(1)
    w.findComponent(GxDateRangePicker).vm.$emit('change', { startDate: dayStr(-20), endDate: dayStr(0), preset: null })
    await waitFor(() => snapshot().length === 3)
    await ready()
    expect(snapshot()[2].params.granularity).toBe('day')
    expect(($('[data-test=my-granularity] [data-value=hour]') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=my-granularity] [data-test=segmented-reason]')!.textContent).toContain('按小时最多查看 7 天')
  })

  it('refresh reads everything again', async () => {
    await mount()
    const before = { stats: stats().length, snap: snapshot().length }
    click($('[data-test=my-refresh]'))
    await waitFor(() => snapshot().length === before.snap + 1 && stats().length > before.stats)
    await ready()
  })
})

describe('工作台: the API key distribution', () => {
  const keyReads = () => stats().filter((c) => c.params.api_key_id !== undefined)

  it('reads every key that was used (not the first twenty): one stats read each, all of them', async () => {
    await mount('bob@gatex.dev', 0)
    const all = (await listKeys({ page: 1, page_size: 100 })).items
    const used = all.filter((k) => k.last_used_at)
    expect(used.length).toBeGreaterThan(0)
    expect(keyReads()).toHaveLength(used.length)
    expect(new Set(keyReads().map((c) => c.params.api_key_id))).toEqual(new Set(used.map((k) => k.id)))
    // 35 keys are fewer than the 100 it reads: no note
    expect($('[data-test=dist-note]')).toBeNull()
  })

  it('more keys than it reads: the card says it counts the latest 100', async () => {
    const key = (id: number) => ({ id, user_id: 1, key: 'sk-never-shown', name: `k${id}`, group_id: 1, status: 'active', ip_whitelist: null, ip_blacklist: null, last_used_at: '2026-11-20T00:00:00Z', last_used_ip: null, quota: 0, quota_used: 0, expires_at: null, created_at: '', updated_at: '', current_concurrency: 0 })
    await mount('alice@gatex.dev', 0, () => setMockFault({ method: 'GET', path: '/keys', body: { code: 0, message: 'success', data: { items: [key(1), key(2)], total: 150, page: 1, page_size: 100, pages: 2 } } }))
    expect(text('[data-test=dist-note]')).toBe('仅统计最近使用的 100 个 API Key')
    expect(document.body.textContent).not.toContain('sk-never-shown')
  })

  it('a key whose stats fail is left out; the card has no error while any key read', async () => {
    await mount('alice@gatex.dev', 0)
    const keys = (await listKeys({ page: 1, page_size: 100 })).items.filter((k) => k.last_used_at)
    expect(keys.length).toBeGreaterThan(1)
    cleanup()
    cap.stop()
    await mount('alice@gatex.dev', 0, () => setMockFailingKeyStats([keys[0].id]))
    expect($('[data-test=my-keys-error]')).toBeNull()
    expect(rowsOf('my-keys').length).toBeGreaterThan(0)
    expect(rowsOf('my-keys')).not.toContain(decodeEntities(keys[0].name))
  })

  it('when every key\'s stats fail the card fails, with a retry', async () => {
    await mount('alice@gatex.dev', 0, () => setMockFailingKeyStats('all'))
    expect($('[data-test=my-keys-error]')).not.toBeNull()
    expect($$('[data-test^=my-card-]')).toHaveLength(5)
    setMockFailingKeyStats([])
    click(btn('重试', $('[data-test=my-keys-error]')!))
    await waitFor(() => !$('[data-test=my-keys-error]') && rowsOf('my-keys').length > 0)
  })

  it('the keys list failed: the card\'s own retry reads the keys again, then the distribution', async () => {
    await mount('alice@gatex.dev', 0, () => setMockFault({ method: 'GET', path: '/keys', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=my-keys-error]')).not.toBeNull()
    expect(get('/keys')).toHaveLength(1)
    click(btn('重试', $('[data-test=my-keys-error]')!))
    await waitFor(() => get('/keys').length === 2 && !$('[data-test=my-keys-error]') && rowsOf('my-keys').length > 0)
  })

  it('while the keys are read again (another plan) the card shows none of the old ones', async () => {
    await mount()
    expect(rowsOf('my-keys').length).toBeGreaterThan(0)
    setMockFault({ method: 'GET', path: '/keys', delayMs: 300, times: 1 })
    await pickOption('my-group', 'Claude 标准')
    await waitFor(() => get('/keys').length === 2)
    expect($('[data-test=my-keys-table]')).toBeNull()
    expect($('[data-test=my-keys] .gx-skeleton')).not.toBeNull()
    await ready()
  })
})

describe('工作台: a block fails on its own', () => {
  const fault = (path: string) => setMockFault({ method: 'GET', path, status: 500, body: { code: 500, message: 'boom' }, times: 1 })

  it('the stats fail: the cards say so with a retry; the trend and distributions are there', async () => {
    await mount('alice@gatex.dev', 0, () => setMockFault({ method: 'GET', path: '/usage/stats', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=my-stats-error]')).not.toBeNull()
    expect($$('[data-test^=my-card-]')).toHaveLength(0)
    expect($$('[data-test=my-trend] [data-test=chart-hover]')).toHaveLength(7)
    expect(rowsOf('my-models').length).toBeGreaterThan(0)
    click(btn('重试', $('[data-test=my-stats-error]')!))
    await waitFor(() => $$('[data-test^=my-card-]').length === 5)
  })

  it('the snapshot fails: the trend, the models and the plans say so; the cards and the keys are there', async () => {
    await mount('alice@gatex.dev', 0, () => fault('/usage/dashboard/snapshot-v2'))
    for (const id of ['my-trend', 'my-models', 'my-groups']) expect($(`[data-test=${id}-error]`), id).not.toBeNull()
    expect($$('[data-test^=my-card-]')).toHaveLength(5)
    expect(rowsOf('my-keys').length).toBeGreaterThan(0)
    click(btn('重试', $('[data-test=my-trend-error]')!))
    await waitFor(() => !$('[data-test=my-trend-error]') && !$('[data-test=my-models-error]') && snapshot().length === 2)
  })

  it('the keys fail: the key distribution and the lookup say so; the rest is there', async () => {
    await mount('alice@gatex.dev', 0, () => fault('/keys'))
    expect($('[data-test=my-keys-error]')).not.toBeNull()
    expect($('[data-test=my-lookup-error]')).not.toBeNull()
    expect($$('[data-test^=my-card-]')).toHaveLength(5)
    expect(rowsOf('my-models').length).toBeGreaterThan(0)
    click(btn('重试', $('[data-test=my-lookup-error]')!))
    await waitFor(() => !$('[data-test=my-keys-error]') && !$('[data-test=my-lookup-error]') && rowsOf('my-keys').length > 0)
  })
})
