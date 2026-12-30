import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockMetricThresholds, setMockOpsModelFilter, setMockOpsRealtime } from '@/api/mock/platformData'
import OpsView from '../OpsView.vue'
import { $, $$, captureRequests, click, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
let page: Awaited<ReturnType<typeof mountView>>

const ops = (name: string) => cap.where('GET', `/admin/ops/${name}`)
const text = (sel: string) => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()

async function mount(url = '/platform/ops', setup?: () => void) {
  cap = captureRequests()
  page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, url, async () => setup?.())
  await waitFor(() => !!$('[data-test=ops-sla]') && $$('[data-test=ops-alert]').length > 0 && !!$('[data-test=chart-multi]') && ops('dashboard/throughput-trend').length > 0)
  await flushPromises()
}

/** Pick an option of a GxSelect by its visible text. */
async function pick(root: string, label: string) {
  click($(`${root} button`))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.includes(label)))
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  vi.useRealTimers()
  cap?.stop()
  con.restore()
  cleanup()
})

describe('运维监控: the filters', () => {
  it('platform, group and the window reach every windowed read and the URL; the switch-rate chart keeps its own five hours', async () => {
    await mount()
    for (const p of ['dashboard/snapshot-v2', 'dashboard/latency-histogram']) {
      expect(ops(p)[0].params).toMatchObject({ time_range: '1h' })
      expect(ops(p)[0].params.platform).toBeUndefined()
      expect(ops(p)[0].params.group_id).toBeUndefined()
    }
    // the error distribution is GateX's error summary of the same window
    const summary = () => cap.where('GET', '/gatex/admin/dashboard/error-summary')
    await waitFor(() => summary().length === 1)
    expect(summary()[0].params.platform).toBeUndefined()
    expect(summary()[0].params.group_id).toBeUndefined()
    const first = ops('dashboard/throughput-trend')[0].params
    expect(first.time_range).toBeUndefined()
    expect(Date.parse(String(first.end_time)) - Date.parse(String(first.start_time))).toBe(5 * 3600_000)

    await pick('[data-test=ops-platform]', 'OpenAI')
    await waitFor(() => ops('dashboard/snapshot-v2').length === 2)
    for (const p of ['dashboard/snapshot-v2', 'dashboard/latency-histogram', 'dashboard/throughput-trend']) expect(ops(p).at(-1)!.params).toMatchObject({ platform: 'openai' })
    await waitFor(() => summary().length === 2)
    expect(summary().at(-1)!.params).toMatchObject({ platform: 'openai', granularity: 'minute' })
    expect(ops('realtime-traffic').at(-1)!.params).toMatchObject({ platform: 'openai', window: '1min' })
    expect(page.router.currentRoute.value.query.platform).toBe('openai')

    // a group of this platform; the figures follow the filter (the mock serves half for a platform, 40 % of it for a group)
    await pick('[data-test=ops-group]', 'OpenAI 标准')
    await waitFor(() => ops('dashboard/snapshot-v2').length === 3)
    expect(ops('dashboard/snapshot-v2').at(-1)!.params).toMatchObject({ platform: 'openai', group_id: 2 })
    await waitFor(() => summary().length === 3)
    expect(summary().at(-1)!.params).toMatchObject({ platform: 'openai', group_id: 2 })
    await waitFor(() => text('[data-test=ops-requests]') === '240')
    expect(page.router.currentRoute.value.query).toMatchObject({ platform: 'openai', group_id: '2' })

    // another window: asked again with all of it, and the switch chart does not move
    click($('[data-test=ops-range] [data-value="6h"]'))
    await waitFor(() => ops('dashboard/snapshot-v2').length === 4)
    expect(ops('dashboard/snapshot-v2').at(-1)!.params).toMatchObject({ time_range: '6h', platform: 'openai', group_id: 2 })
    expect(page.router.currentRoute.value.query.tr).toBe('6h')
    expect(ops('dashboard/throughput-trend').at(-1)!.params.time_range).toBeUndefined()
  })

  it('the group list holds the groups of the platform; picking a platform that excludes the group drops the group', async () => {
    await mount('/platform/ops?platform=openai&group_id=2')
    expect(ops('dashboard/snapshot-v2')[0].params).toMatchObject({ platform: 'openai', group_id: 2 })
    click($('[data-test=ops-group] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['全部分组', 'OpenAI 标准', 'OpenAI 订阅'])
    click($$('[role=option]')[0])
    await waitFor(() => $$('[role=option]').length === 0)
    await pick('[data-test=ops-platform]', 'Anthropic')
    await waitFor(() => ops('dashboard/snapshot-v2').at(-1)!.params.platform === 'anthropic')
    expect(ops('dashboard/snapshot-v2').at(-1)!.params.group_id).toBeUndefined()
  })

  it('the model: its options are the models with traffic in the window; it reaches the windowed reads and the URL, not the realtime rate', async () => {
    await mount()
    await waitFor(() => ops('dashboard/models').length > 0)
    expect(ops('dashboard/models')[0].params).toMatchObject({ time_range: '1h' })
    expect(ops('dashboard/models')[0].params.model).toBeUndefined()
    for (const p of ['dashboard/snapshot-v2', 'dashboard/latency-histogram']) expect(ops(p)[0].params.model).toBeUndefined()
    click($('[data-test=ops-model] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['全部模型', 'claude-sonnet-4-5', 'gpt-4o', 'gemini-2.5-pro'])
    click($$('[role=option]').find((o) => o.textContent!.includes('gpt-4o')))

    await waitFor(() => ops('dashboard/snapshot-v2').length === 2)
    for (const p of ['dashboard/snapshot-v2', 'dashboard/latency-histogram', 'dashboard/throughput-trend']) await waitFor(() => ops(p).at(-1)!.params.model === 'gpt-4o')
    const summary = () => cap.where('GET', '/gatex/admin/dashboard/error-summary')
    await waitFor(() => summary().at(-1)!.params.model === 'gpt-4o')
    expect(ops('realtime-traffic').at(-1)!.params.model).toBeUndefined()
    // the options are not narrowed by the model they offer
    expect(ops('dashboard/models').at(-1)!.params.model).toBeUndefined()
    expect(page.router.currentRoute.value.query.model).toBe('gpt-4o')
    // the figures are the model's (the mock serves a quarter for a model), and the page says what it does not narrow
    await waitFor(() => text('[data-test=ops-requests]') === '300')
    expect($('[data-test=ops-model-scope]')).not.toBeNull()
    expect($('[data-test=ops-model-unsupported]')).toBeNull()
  })

  it('a server that ignores the model (no filter_applied) is named; a model from a link stays an option', async () => {
    await mount('/platform/ops?model=gpt-4o', () => setMockOpsModelFilter(false))
    expect(ops('dashboard/snapshot-v2')[0].params).toMatchObject({ model: 'gpt-4o' })
    await waitFor(() => !!$('[data-test=ops-model-unsupported]'))
    expect(text('[data-test=ops-model-unsupported]')).toContain('后端不支持按模型过滤')
    // its figures are every model's
    expect(text('[data-test=ops-requests]')).toBe('1,200')
    click($('[data-test=ops-model] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['全部模型', 'gpt-4o'])
    // every model again: nothing to warn about
    click($$('[role=option]')[0])
    await waitFor(() => !$('[data-test=ops-model-unsupported]'))
    expect(page.router.currentRoute.value.query.model).toBeUndefined()
  })

  it('a link with the window, platform and group in it opens on them', async () => {
    await mount('/platform/ops?tr=24h&platform=anthropic&group_id=1')
    expect(ops('dashboard/snapshot-v2')[0].params).toMatchObject({ time_range: '24h', platform: 'anthropic', group_id: 1 })
    expect($('[data-test=ops-range] [aria-pressed=true]')!.getAttribute('data-value')).toBe('24h')
    // nonsense is the default, never a request with it
    cleanup()
    cap.stop()
    await mount('/platform/ops?tr=forever&group_id=abc')
    expect(ops('dashboard/snapshot-v2')[0].params).toMatchObject({ time_range: '1h' })
    expect(ops('dashboard/snapshot-v2')[0].params.group_id).toBeUndefined()
  })

  it('a custom window: start and end (ISO) instead of a time range; an end before the start is not applied', async () => {
    await mount()
    click($('[data-test=ops-range] [data-value="custom"]'))
    await waitFor(() => !!$('[data-test=ops-custom-start]'))
    const set = (sel: string, v: string) => {
      const el = $(sel) as HTMLInputElement
      el.value = v
      el.dispatchEvent(new Event('input', { bubbles: true }))
    }
    set('[data-test=ops-custom-start]', '2026-11-20T10:00')
    set('[data-test=ops-custom-end]', '2026-11-20T09:00')
    click($('[data-test=ops-custom-apply]'))
    await waitFor(() => !!$('[data-test=ops-custom-error]'))
    expect(ops('dashboard/snapshot-v2')).toHaveLength(1)

    set('[data-test=ops-custom-end]', '2026-11-20T12:30')
    click($('[data-test=ops-custom-apply]'))
    await waitFor(() => ops('dashboard/snapshot-v2').length === 2)
    const p = ops('dashboard/snapshot-v2')[1].params
    expect(p.time_range).toBeUndefined()
    expect(Date.parse(String(p.end_time)) - Date.parse(String(p.start_time))).toBe(150 * 60_000)
    expect(ops('dashboard/latency-histogram')[1].params.start_time).toBe(p.start_time)
    expect(page.router.currentRoute.value.query).toMatchObject({ tr: 'custom', start: p.start_time, end: p.end_time })
    // the window is named beside the switch, not inside its button (a narrow screen would overflow)
    expect($('[data-test=ops-range] [data-value="custom"]')!.textContent!.trim()).toBe('自定义')
    expect(text('[data-test=ops-custom-range]')).toMatch(/^11-20 \d{2}:\d{2} ~ 11-20 \d{2}:\d{2}$/)
  })

  it('a custom window longer than 30 days (what the server refuses) is not applied, in the dialog or in a link', async () => {
    await mount()
    click($('[data-test=ops-range] [data-value="custom"]'))
    await waitFor(() => !!$('[data-test=ops-custom-start]'))
    const set = (sel: string, v: string) => {
      const el = $(sel) as HTMLInputElement
      el.value = v
      el.dispatchEvent(new Event('input', { bubbles: true }))
    }
    set('[data-test=ops-custom-start]', '2026-10-01T00:00')
    set('[data-test=ops-custom-end]', '2026-11-02T00:00') // 32 days
    click($('[data-test=ops-custom-apply]'))
    await waitFor(() => !!$('[data-test=ops-custom-error]'))
    expect(text('[data-test=ops-custom-error]')).toBe('时间范围不能超过 30 天')
    expect(ops('dashboard/snapshot-v2')).toHaveLength(1)
    set('[data-test=ops-custom-end]', '2026-10-31T00:00') // exactly 30 days
    click($('[data-test=ops-custom-apply]'))
    await waitFor(() => ops('dashboard/snapshot-v2').length === 2)
    cleanup()
    cap.stop()
    await mount('/platform/ops?tr=custom&start=2026-09-01T00:00:00Z&end=2026-11-01T00:00:00Z')
    expect(ops('dashboard/snapshot-v2')[0].params).toMatchObject({ time_range: '1h' })
  })

  it('a window of a day or more has dates on its x axis; a shorter one only the time', async () => {
    await mount('/platform/ops?tr=24h')
    expect($('[data-test=ops-throughput-trend] [data-test=chart-hover]')!.getAttribute('title')).toMatch(/^\d{2}-\d{2} \d{2}:\d{2} · /)
    cleanup()
    cap.stop()
    await mount('/platform/ops?tr=6h')
    expect($('[data-test=ops-throughput-trend] [data-test=chart-hover]')!.getAttribute('title')).toMatch(/^\d{2}:\d{2} · /)
  })

  it('a platform that the list of platforms does not know but a group names is selectable', async () => {
    await mount('/platform/ops', () =>
      setMockFault({ method: 'GET', path: '/admin/groups/all', body: { code: 0, message: 'success', data: [{ id: 7, name: '新平台分组', platform: 'newprov' }, { id: 1, name: 'Claude 标准', platform: 'anthropic' }] } })
    )
    click($('[data-test=ops-platform] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toContain('newprov')
    expect($$('[role=option]').map((o) => o.textContent!.trim()).filter((s) => s === 'Anthropic')).toHaveLength(1)
  })

  it('the realtime window can not be longer than the window of the page; changing the window starts over at one minute', async () => {
    await mount('/platform/ops?tr=5m')
    const windows = () => $$('[data-test=ops-realtime-window] button').map((b) => b.textContent!.trim())
    expect(windows()).toEqual(['1min', '5min'])
    click($('[data-test=ops-realtime-window] [data-value="5min"]'))
    await waitFor(() => ops('realtime-traffic').at(-1)!.params.window === '5min')
    click($('[data-test=ops-range] [data-value="6h"]'))
    await waitFor(() => windows().length === 4)
    await waitFor(() => ops('realtime-traffic').at(-1)!.params.window === '1min')
    click($('[data-test=ops-range] [data-value="30m"]'))
    await waitFor(() => windows().length === 3)
  })

  it('the latency histogram: six buckets, short labels (the unit is in the title), none cut', async () => {
    await mount()
    await waitFor(() => $$('[data-test=ops-latency] [data-test=chart-bar-label]').length === 6)
    expect($$('[data-test=ops-latency] [data-test=chart-bar-label]').map((l) => l.textContent)).toEqual(['0-100', '100-200', '200-500', '500-1k', '1k-2k', '2k+'])
    // the unit stands beside the title, at the right of the card's head
    expect($('[data-test=ops-latency] h3')!.textContent).toBe('延迟分布')
    expect($('[data-test=ops-latency] h3')!.parentElement!.textContent).toContain('ms')
    // no label is longer than 7 characters, and a label wraps (before its hyphen) rather than being cut where a bucket is narrow
    const labels = $$('[data-test=ops-latency] [data-test=chart-bar-label]')
    expect(Math.max(...labels.map((l) => l.textContent!.length))).toBeLessThanOrEqual(7)
    expect(labels.every((l) => !l.classList.contains('truncate'))).toBe(true)
    expect([...labels[1].querySelectorAll('span')].map((s) => s.textContent)).toEqual(['100', '-200'])
  })

  it('a peak the server reports below the current figure is shown as the current figure (QPS and TPS)', async () => {
    await mount('/platform/ops?tr=6h')
    click($('[data-test=ops-realtime-window] [data-value="30min"]'))
    // the server answers current 7.9 / peak 7.8 and 589.9 / 559.2 for this window
    await waitFor(() => $('[data-test=ops-rate-qps]')!.textContent === '7.9')
    expect($('[data-test=ops-rate-qpsPeak]')!.textContent).toBe('7.9')
    expect($('[data-test=ops-rate-tps]')!.textContent).toBe('590')
    expect($('[data-test=ops-rate-tpsPeak]')!.textContent).toBe('590') // not 559
    expect($('[data-test=ops-rate-qpsAvg]')!.textContent).toBe('6.2')
  })

  it('the refresh button asks everything again at once', async () => {
    await mount()
    const before = ops('dashboard/snapshot-v2').length
    click($('[data-test=ops-refresh]'))
    await waitFor(() => ops('dashboard/snapshot-v2').length === before + 1 && ops('alert-events').length === 2 && ops('realtime-traffic').length === 2)
    expect(ops('settings/metric-thresholds')).toHaveLength(2)
  })
})

describe('运维监控: the overview', () => {
  it('health ring, diagnosis and the figures of the window', async () => {
    await mount()
    expect(text('[data-test=ops-health-score]')).toBe('92')
    expect(text('[data-test=ops-health-status]')).toBe('健康')
    // the only rule that fires for the mock: first-token P99 above 500 ms. It is behind the info mark, not a list on the page.
    expect($('[data-test=ops-diagnosis]')).toBeNull()
    expect($('[data-test=ops-diagnosis-open]')!.getAttribute('aria-expanded')).toBe('false')
    click($('[data-test=ops-diagnosis-open]'))
    await waitFor(() => !!$('[data-test=ops-diagnosis]'))
    expect($('[data-test=ops-diagnosis-open]')!.getAttribute('aria-expanded')).toBe('true')
    expect($$('[data-test=ops-diagnosis-item]').map((i) => i.textContent!.replace(/\s+/g, ' ').trim())).toEqual(['警告首 Token 时间偏高（1500 ms）用户感知时长增加优化请求处理流程，减少前置逻辑耗时'])
    expect(text('[data-test=ops-requests]')).toBe('1,200')
    // large figures are written short (the whole number is the title)
    expect(text('[data-test=ops-tokens]')).toBe('5.4M')
    expect($('[data-test=ops-tokens]')!.getAttribute('title')).toBe('5,400,000')
    expect(text('[data-test=ops-avg-qps]')).toBe('1.1')
    expect(text('[data-test=ops-avg-tps]')).toBe('4K')
    expect(text('[data-test=ops-sla]')).toBe('99.583%')
    expect(text('[data-test=ops-exceptions]')).toBe('5')
    // durations carry their unit: seconds from a thousand ms up
    expect(text('[data-test=ops-duration-p99]')).toBe('9.1s')
    expect(text('[data-test=ops-duration-max]')).toBe('21.0s')
    expect(text('[data-test=ops-ttft-p99]')).toBe('1.5s')
    expect(text('[data-test=ops-error-rate]')).toBe('0.42%')
    expect(text('[data-test=ops-error-count]')).toBe('5')
    expect(text('[data-test=ops-business-limited]')).toBe('1')
    expect(text('[data-test=ops-upstream-rate]')).toBe('0.42%')
    expect(text('[data-test=ops-upstream-count]')).toBe('4')
    expect(text('[data-test=ops-limited-count]')).toBe('1')
    // 错误数 is the short label; what it leaves out is in its title
    expect($('[data-test=ops-upstream-count]')!.previousElementSibling!.textContent).toBe('错误数')
    expect($('[data-test=ops-upstream-count]')!.previousElementSibling!.getAttribute('title')).toBe('错误数（排除 429/529）')
    expect(text('[data-test=ops-output-p50]')).toBe('61.3 tok/s')
    expect(text('[data-test=ops-output-samples]')).toBe('840')
  })

  it('the page reads like upstream\'s: one overview card (filters, health and rate, seven figures, six system tiles), then the second and third rows', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=ops-concurrency]') && !!$('[data-test=ops-switch-trend]') && !!$('[data-test=ops-throughput-trend]'))
    const card = $('[data-test=ops-overview]')!
    // header: the filters and the refresh live in the card
    for (const id of ['ops-filters', 'ops-refresh', 'ops-updated']) expect(card.querySelector(`[data-test=${id}]`)).not.toBeNull()
    expect(card.querySelector('[data-test=ops-console-link]')).toBeNull()
    // left: the health ring and the realtime rate with its line
    expect(card.querySelector('[data-test=ops-health]')).not.toBeNull()
    expect(card.querySelector('[data-test=ops-throughput]')).not.toBeNull()
    expect(card.querySelector('[data-test=ops-spark]')).not.toBeNull()
    // right: how much and what failed (four, a quarter of the row each from xl), then how fast (three, a third each);
    // the output speed is a tile of its own, no longer a line of the first-token tile
    const tiles = [...card.querySelectorAll('[data-test=ops-cards] > section')]
    expect(tiles.map((s) => s.getAttribute('data-test'))).toEqual([
      'ops-card-requests', 'ops-card-sla', 'ops-card-errors', 'ops-card-upstream', 'ops-card-duration', 'ops-card-ttft', 'ops-card-output'
    ])
    expect($('[data-test=ops-cards]')!.className).toContain('xl:grid-cols-12')
    expect(tiles.map((s) => s.className.match(/xl:col-span-\d+/)?.[0])).toEqual([...Array(4).fill('xl:col-span-3'), ...Array(3).fill('xl:col-span-4')])
    expect($('[data-test=ops-card-ttft] [data-test^=ops-output]')).toBeNull()
    expect($('[data-test=ops-card-ttft]')!.textContent).not.toContain('tok/s')
    // bottom: the six system tiles
    expect([...card.querySelectorAll('[data-test=ops-system] > section')].map((s) => s.getAttribute('data-test'))).toEqual(['ops-sys-cpu', 'ops-sys-memory', 'ops-sys-db', 'ops-sys-redis', 'ops-sys-goroutines', 'ops-sys-jobs'])
    // the diagnosis list is nowhere in the document until the info mark is opened
    expect($('[data-test=ops-diagnosis]')).toBeNull()
    // second row: concurrency, throughput; third: account switches, the error trend, latency (three plots level); the error distribution; then the alert events
    const ids = ['ops-overview', 'ops-concurrency', 'ops-throughput-trend', 'ops-switch-trend', 'ops-error-trend', 'ops-latency', 'ops-error-dist', 'ops-alerts']
    await waitFor(() => ids.every((id) => !!$(`[data-test=${id}]`)))
    const follows = ids.slice(1).map((id, i) => ($(`[data-test=${ids[i]}]`)!.compareDocumentPosition($(`[data-test=${id}]`)!) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0)
    expect(follows).toEqual([true, true, true, true, true, true, true])
    // the alert events are the fourth block of the page: after the card and the two rows
    const blocks = [...$('[data-test=ops-overview]')!.parentElement!.children].map((c) => c.getAttribute('data-test') ?? ([...c.querySelectorAll('[data-test]')][0]?.getAttribute('data-test') ?? ''))
    expect(blocks.filter((b) => ['ops-overview', 'ops-trends', 'ops-charts', 'ops-error-dist', 'ops-alerts'].includes(b))).toEqual(['ops-overview', 'ops-trends', 'ops-charts', 'ops-error-dist', 'ops-alerts'])
    expect($('[data-test=ops-trends]')!.contains($('[data-test=ops-concurrency]'))).toBe(true)
    expect($('[data-test=ops-trends]')!.contains($('[data-test=ops-throughput-trend]'))).toBe(true)
    for (const id of ['ops-switch-trend', 'ops-error-trend', 'ops-latency']) expect($('[data-test=ops-charts]')!.contains($(`[data-test=${id}]`)), id).toBe(true)
  })

  it('the SLA and the rates colour against the thresholds the server holds: amber within 0.1 point above the minimum', async () => {
    await mount()
    expect($('[data-test=ops-sla]')!.getAttribute('data-level')).toBe('warning') // 99.583 against a 99.5 minimum
    expect($('[data-test=ops-error-rate]')!.getAttribute('data-level')).toBe('normal') // 0.42 against 1
    expect($('[data-test=ops-upstream-rate]')!.getAttribute('data-level')).toBe('normal')
    cleanup()
    cap.stop()
    await mount('/platform/ops', () => setMockMetricThresholds({ sla_percent_min: 99.9, request_error_rate_percent_max: 0.4, upstream_error_rate_percent_max: 0.5, ttft_p99_ms_max: 1200 }))
    expect($('[data-test=ops-sla]')!.getAttribute('data-level')).toBe('critical')
    expect($('[data-test=ops-error-rate]')!.getAttribute('data-level')).toBe('critical') // 0.42 >= 0.4
    expect($('[data-test=ops-upstream-rate]')!.getAttribute('data-level')).toBe('warning') // 0.42 >= 80 % of 0.5
    expect($('[data-test=ops-ttft-p99]')!.parentElement!.className).toContain('text-danger-500')
  })

  it('no thresholds known (none set, or the read failed): nothing is coloured', async () => {
    await mount('/platform/ops', () => setMockMetricThresholds({}))
    // the tiles of the overview (the system tiles below have their own fixed gauges)
    expect($$('[data-test=ops-cards] [data-level]').length).toBe(3)
    // not "normal" (green): nothing was measured against anything
    expect($$('[data-test=ops-cards] [data-level]').every((e) => e.getAttribute('data-level') === 'none' && !/success|warning|danger/.test(e.className))).toBe(true)
    cleanup()
    cap.stop()
    await mount('/platform/ops', () => setMockFault({ method: 'GET', path: '/admin/ops/settings/metric-thresholds', status: 500, body: { code: 500, message: 'x' } }))
    expect($$('[data-test=ops-cards] [data-level]').every((e) => e.getAttribute('data-level') === 'none')).toBe(true)
    expect($('[data-test=ops-sla]')!.textContent).toBe('99.583%')
  })
})

describe('运维监控: the trend charts', () => {
  it('throughput: QPS on the left, TPS (as it is, as AIStack shows it) on the right, round ticks on both, with the platforms of the window as chips', async () => {
    await mount()
    const chart = $('[data-test=ops-throughput-trend]')!
    expect([...chart.querySelectorAll('[data-test=chart-legend] li')].map((l) => l.textContent!.trim())).toEqual(['QPS', 'TPS'])
    // each axis has AIStack's ticks of its own: zero and four equal steps
    const ticks = (side: string) => [...chart.querySelectorAll(`[data-test=chart-axis-${side}], [data-test=chart-tick-${side}]`)].map((e) => {
      // from a thousand up a tick is written short (1.2K)
      const s = e.textContent!.replace(/,/g, '').trim()
      return /K$/.test(s) ? Number(s.slice(0, -1)) * 1000 : /M$/.test(s) ? Number(s.slice(0, -1)) * 1e6 : Number(s)
    })
    for (const side of ['left', 'right']) {
      const list = ticks(side)
      expect(list, side).toHaveLength(5)
      const step = list[1] - list[0]
      expect(list.every((v, i) => Math.abs(v - i * step) < step * 1e-9), `${side}: ${list.join(' ')}`).toBe(true)
    }
    expect(chart.querySelector('[data-test=chart-axis-right]')).not.toBeNull()
    // no platform and no group picked: the server splits by platform
    expect($$('[data-test=ops-chip]').map((c) => c.textContent!.replace(/\s+/g, ' ').trim())).toEqual(['Anthropic800', 'OpenAI400'])
    // the hover text of an x position names both values
    expect(chart.querySelector('[data-test=chart-hover]')!.getAttribute('title')).toMatch(/QPS [\d.]+ · TPS 1,500/)
  })

  it('the chips follow the server\'s split: platforms, then the groups of the platform picked, then nothing; each one is a filter', async () => {
    await mount()
    click($$('[data-test=ops-chip]')[1]) // OpenAI
    await waitFor(() => ops('dashboard/snapshot-v2').length === 2)
    expect(ops('dashboard/snapshot-v2')[1].params).toMatchObject({ platform: 'openai' })
    expect(ops('dashboard/snapshot-v2')[1].params.group_id).toBeUndefined()
    expect(page.router.currentRoute.value.query.platform).toBe('openai')
    // a platform picked: its groups
    await waitFor(() => $$('[data-test=ops-chip]').map((c) => c.textContent!.replace(/\s+/g, ' ').trim()).join('|') === 'OpenAI 标准500')
    click($$('[data-test=ops-chip]')[0])
    await waitFor(() => ops('dashboard/snapshot-v2').length === 3)
    expect(ops('dashboard/snapshot-v2')[2].params).toMatchObject({ platform: 'openai', group_id: 2 })
    expect(page.router.currentRoute.value.query).toMatchObject({ platform: 'openai', group_id: '2' })
    // a group picked: nothing further to split
    await waitFor(() => $$('[data-test=ops-chip]').length === 0 && !!$('[data-test=ops-throughput-trend] [data-test=chart-multi]'))
  })

  it('errors: the requests that count, upstream without 429/529, and business-limited, with their totals', async () => {
    await mount()
    const chart = $('[data-test=ops-error-trend]')!
    expect([...chart.querySelectorAll('[data-test=chart-legend] li')].map((l) => l.textContent!.trim())).toEqual(['错误（SLA 范围） 7', '上游（排除 429/529） 6', '业务限制 1'])
    // red is errors only: dark the SLA errors, the upstream's (a part of them, 错误分布's 上游 red) dashed; 业务限制 the grey it has in 错误分布
    const path = (k: string) => chart.querySelector(`[data-test=chart-path-${k}]`)!
    expect(path('sla').getAttribute('class')).toContain('stroke-danger-700')
    expect(path('sla').getAttribute('stroke-dasharray')).toBeNull()
    expect(path('upstream').getAttribute('class')).toContain('stroke-danger-500')
    expect(path('upstream').getAttribute('stroke-dasharray')).toBe('6 4')
    expect(path('limited').getAttribute('class')).toContain('stroke-ink-400')
    expect(path('limited').getAttribute('stroke-dasharray')).toBeNull()
  })

  it('switch rate: switches per request of the last five hours', async () => {
    await mount()
    const chart = $('[data-test=ops-switch-trend]')!
    expect(chart.textContent).toContain('近 5 小时')
    expect(chart.textContent).toContain('上游切换趋势')
    expect(chart.textContent).not.toContain('账号切换')
    expect(chart.querySelector('[data-test=chart-path-switch]')).not.toBeNull()
    // a bucket with 1 switch in 20 requests is 0.05
    expect(chart.querySelector('[data-test=chart-axis-left]')!.textContent).toMatch(/^0\.0\d\d$/)
  })

  it('a failed switch-rate read has its own error and retry; the other charts are there', async () => {
    await mount('/platform/ops', () => setMockFault({ method: 'GET', path: '/admin/ops/dashboard/throughput-trend', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-switch-error]'))
    expect($('[data-test=ops-throughput-trend] [data-test=chart-multi]')).not.toBeNull()
    click($('[data-test=ops-switch-error] button'))
    await waitFor(() => !$('[data-test=ops-switch-error]') && !!$('[data-test=ops-switch-trend] [data-test=chart-multi]'))
  })

  it('a snapshot that cannot be read shows its error with a retry in both charts; they come back together', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockFault({ method: 'GET', path: '/admin/ops/dashboard/snapshot-v2', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-snapshot-error]') && !!$('[data-test=ops-error-trend-error]'))
    click($('[data-test=ops-snapshot-error] button'))
    await waitFor(() => !$('[data-test=ops-snapshot-error]') && !!$('[data-test=ops-throughput-trend] [data-test=chart-multi]') && !!$('[data-test=ops-error-trend] [data-test=chart-multi]'))
  })

  it('a window without requests or errors says so: no flat zero line with a "1" on its axis', async () => {
    const body = (data: unknown) => ({ code: 0, message: 'success', data })
    const zero = (n: number) => Array.from({ length: n }, (_x, i) => ({ bucket_start: new Date(Date.now() - (n - i) * 60000).toISOString(), request_count: 0, token_consumed: 0, switch_count: 0, qps: 0, tps: 0, error_count_total: 0, business_limited_count: 0, error_count_sla: 0, upstream_error_count_excl_429_529: 0, upstream_429_count: 0, upstream_529_count: 0 }))
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => {
      setMockFault({ method: 'GET', path: '/admin/ops/dashboard/snapshot-v2', body: body({ generated_at: '', overview: { request_count_total: 0, success_count: 0, error_count_total: 0 }, throughput_trend: { points: zero(10) }, error_trend: { points: zero(10) } }) })
      setMockFault({ method: 'GET', path: '/admin/ops/dashboard/throughput-trend', body: body({ points: zero(10) }) })
    })
    await waitFor(() => !!$('[data-test=ops-throughput-empty]') && !!$('[data-test=ops-error-trend-empty]') && !!$('[data-test=ops-switch-empty]'))
    expect(text('[data-test=ops-throughput-empty]')).toBe('该时间窗口内暂无请求')
    expect(text('[data-test=ops-error-trend-empty]')).toBe('该时间窗口内暂无错误')
    expect($('[data-test=ops-trends] [data-test=chart-multi]')).toBeNull()
  })
})

describe('运维监控: what is old, off or failed is told as that', () => {
  const rates = () => ['qps', 'qpsPeak', 'tps'].map((k) => text(`[data-test=ops-rate-${k}]`))

  it('the realtime monitor off in the settings: zeros and the note (the server answers enabled=false and an all-zero summary)', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockOpsRealtime(false))
    await waitFor(() => !!$('[data-test=ops-realtime-off]'))
    expect(text('[data-test=ops-realtime-off]')).toBe('实时监控已关闭')
    expect(rates()).toEqual(['0', '0', '0'])
    expect($('[data-test=ops-realtime-error]')).toBeNull()
  })

  it('a realtime read that fails is an error with a retry, never "the monitor is off"; it does not borrow the window\'s rates', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockFault({ method: 'GET', path: '/admin/ops/realtime-traffic', status: 500, body: { code: 500, message: '实时读取失败' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-realtime-error]'))
    expect(text('[data-test=ops-realtime-error]')).toContain('实时读取失败')
    expect($('[data-test=ops-realtime-off]')).toBeNull()
    expect($('[data-test=ops-sla]')).not.toBeNull() // the window's own figures are there
    click($('[data-test=ops-realtime-error] button'))
    await waitFor(() => !$('[data-test=ops-realtime-error]') && text('[data-test=ops-rate-qps]') === '1.5')
  })

  it('a realtime refresh that fails marks the realtime panel only; a snapshot refresh that fails marks the overview, the tiles and the charts', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/admin/ops/realtime-traffic', status: 500, body: { code: 500, message: 'x' }, times: 1 })
    click($('[data-test=ops-refresh]'))
    await waitFor(() => !!$('[data-test=ops-stale-throughput]'))
    expect($('[data-test=ops-stale-overview]')).toBeNull()
    expect(text('[data-test=ops-rate-qps]')).toBe('1.5') // the old figure stays, marked
    // The first refresh is over when its button is enabled again (it is disabled and aria-busy while it runs);
    // a click before that would be ignored, and the fault below would wait for a refresh that never comes.
    await waitFor(() => ops('dashboard/snapshot-v2').length === 2 && !$('[data-test=ops-refresh]')!.hasAttribute('aria-busy'))
    setMockFault({ method: 'GET', path: '/admin/ops/dashboard/snapshot-v2', status: 500, body: { code: 500, message: 'x' }, times: 1 })
    click($('[data-test=ops-refresh]'))
    await waitFor(() => !!$('[data-test=ops-stale-overview]'))
    expect(text('[data-test=ops-stale-overview]')).toMatch(/^更新失败，显示的是 \d{2}:\d{2} 的数据$/)
    expect($('[data-test=ops-stale-throughput-trend]')).not.toBeNull()
    expect($('[data-test=ops-stale-error-trend]')).not.toBeNull()
    expect(text('[data-test=ops-sla]')).toBe('99.583%') // the old figures stay
  })

  it('another platform or group drops the old data: no "from 11:42" mark on the new scope, and no error box of the old one in place of the skeleton', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockFault({ method: 'GET', path: '/admin/ops/dashboard/snapshot-v2', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-snapshot-error]'))
    // the next read is slow: what is on screen meanwhile is the skeleton, not the old error
    setMockFault({ method: 'GET', path: '/admin/ops/dashboard/snapshot-v2', delayMs: 400, times: 1 })
    await pick('[data-test=ops-platform]', 'OpenAI')
    await waitFor(() => !$('[data-test=ops-snapshot-error]'))
    expect($('[data-test=ops-throughput-trend] .gx-skeleton')).not.toBeNull()
    await waitFor(() => !!$('[data-test=ops-sla]'))
    // and a realtime read of the new scope that fails is an error, not the old scope's rates "from 11:42"
    setMockFault({ method: 'GET', path: '/admin/ops/realtime-traffic', status: 500, body: { code: 500, message: 'x' } })
    await pick('[data-test=ops-platform]', 'Anthropic')
    await waitFor(() => !!$('[data-test=ops-realtime-error]'))
    expect($('[data-test=ops-stale-throughput]')).toBeNull()
  })
})
