import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { clearMockFaults, setMockFault } from '@/api/mock'
import { setMockFlags } from '@/api/mock/adminData'
import type { LatencyStats, LiveCounts, LiveLatency } from '@/api/dashboardAdmin'
import { ageText, coverageText, LIVE_PHASES, liftText, liveHealth, livePhases, liveTone, p99Lift, pairText } from '../liveMetrics'
import DashboardModelView from '../DashboardModelView.vue'
import PlatformDashboardView from '../PlatformDashboardView.vue'
import OpsView from '../../platform/OpsView.vue'
import { $, $$, captureRequests, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const text = (sel: string, root: ParentNode = document) => (root.querySelector(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
/** The figure of one count of the live block (`in-flight`, a phase, `silent`…). */
const value = (key: string) => text(`[data-test=live-${key}] [data-test=live-value]`)
const live = () => cap.where('GET', '/gatex/admin/dashboard/live')
/** The block shows a read (before one, or when the first failed, an unseen body holds its place: `data-ghost`). */
const shown = () => !!$('[data-test=live-body]:not([data-ghost])')
const WIN = '/platform/dashboard?start=2026-11-20T00:00&end=2026-11-23T00:00&granularity=day'

const counts = (over: Partial<LiveCounts>): LiveCounts => ({
  in_flight: 0,
  stream: 0,
  queued: 0,
  waiting: 0,
  streaming: 0,
  stalled: 0,
  finishing: 0,
  silent: 0,
  client_gone: 0,
  over_1m: 0,
  over_5m: 0,
  over_30m: 0,
  age_p50_ms: null,
  age_p90_ms: null,
  age_p99_ms: null,
  age_max_ms: null,
  oldest_without_output_ms: null,
  ...over
})
const stats = (p99: number | null): LatencyStats => ({ sample_count: p99 === null ? 0 : 3, avg_ms: p99, p50_ms: p99, p90_ms: p99, p95_ms: p99, p99_ms: p99 })

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  clearMockFaults()
  cap?.stop()
  con.restore()
  cleanup()
})

describe('实时在途: the helpers', () => {
  it('ages read at a glance, from milliseconds to hours', () => {
    expect(ageText(850)).toBe('850ms')
    expect(ageText(12_345)).toBe('12.3s')
    expect(ageText(4 * 60_000 + 5000)).toBe('4m05s')
    expect(ageText(3600_000 + 2 * 60_000)).toBe('1h02m')
    expect(ageText(null)).toBe('—')
  })

  it('silent for the stall time is bad; queued, or half the stall time without a first output, is a warning; a long answer is fine', () => {
    expect(liveTone(counts({ in_flight: 3 }))).toBe('ok')
    // how long a request has run is not judged: a long answer still producing output
    expect(liveTone(counts({ in_flight: 3, over_1m: 2, over_5m: 1, over_30m: 1 }))).toBe('ok')
    expect(liveTone(counts({ in_flight: 3, queued: 1 }))).toBe('warn')
    expect(liveTone(counts({ in_flight: 3, waiting: 1, oldest_without_output_ms: 29_999 }))).toBe('ok')
    expect(liveTone(counts({ in_flight: 3, waiting: 1, oldest_without_output_ms: 30_000 }))).toBe('warn')
    // half of the stall time the answer names, not of a fixed minute
    expect(liveTone(counts({ in_flight: 3, waiting: 1, oldest_without_output_ms: 30_000 }), 120_000)).toBe('ok')
    expect(liveTone(counts({ in_flight: 3, silent: 1 }))).toBe('bad')
    expect(liveTone(counts({ in_flight: 3, stalled: 1 }))).toBe('bad')
    expect(liveTone(null)).toBe('ok')
  })

  it('the verdict: stale first, idle with nothing in flight, else the tone, raised by a twofold P99 lift; the phases keep their order', () => {
    const d = (over: Partial<LiveCounts>, liftTo: number | null = null) => ({
      totals: counts(over),
      stall_after_ms: 60_000,
      latency: liftTo === null ? null : ({ completed: { ttft: stats(500), tpot: stats(10), duration: stats(900) }, with_in_flight: { ttft: stats(liftTo), tpot: stats(10), duration: stats(900) } } as LiveLatency)
    })
    expect(liveHealth(null)).toBe('idle')
    expect(liveHealth(d({}))).toBe('idle')
    expect(liveHealth(d({ in_flight: 2 }))).toBe('ok')
    expect(liveHealth(d({ in_flight: 2, over_1m: 1 }))).toBe('ok')
    expect(liveHealth(d({ in_flight: 2, queued: 1 }))).toBe('warn')
    expect(liveHealth(d({ in_flight: 2 }, 999))).toBe('ok')
    expect(liveHealth(d({ in_flight: 2 }, 1000))).toBe('warn')
    expect(liveHealth(d({ in_flight: 2, stalled: 1 }, 1000))).toBe('bad')
    expect(liveHealth(d({ in_flight: 2, stalled: 1 }), true)).toBe('stale')
    expect(LIVE_PHASES).toEqual(['queued', 'waiting', 'streaming', 'stalled', 'finishing'])
    expect(livePhases(counts({ in_flight: 6, queued: 1, waiting: 2, streaming: 3 }))).toEqual([
      { key: 'queued', value: 1 },
      { key: 'waiting', value: 2 },
      { key: 'streaming', value: 3 },
      { key: 'stalled', value: 0 },
      { key: 'finishing', value: 0 }
    ])
  })

  it('the P99 lift of the in-flight requests, and a coverage', () => {
    expect(p99Lift(stats(500), stats(60_000))).toBe(120)
    expect(p99Lift(stats(null), stats(60_000))).toBeNull()
    expect(liftText(null)).toBe('—')
    expect(liftText(1)).toBe('×1.0')
    expect(liftText(9.94)).toBe('×9.9')
    expect(liftText(9.96)).toBe('×10')
    expect(liftText(12.4)).toBe('×12')
    expect(liftText(2180.6)).toBe('×2,181')
  })

  it('a P50 / P99 pair is written as ages: minutes as minutes, never thousands of seconds', () => {
    expect(pairText({ sample_count: 3, avg_ms: 0, p50_ms: 510, p90_ms: 0, p95_ms: 0, p99_ms: 889 })).toBe('510ms / 889ms')
    expect(pairText({ sample_count: 3, avg_ms: 0, p50_ms: 2400, p90_ms: 0, p95_ms: 0, p99_ms: 1_939_200 })).toBe('2.4s / 32m19s')
    expect(pairText({ sample_count: 3, avg_ms: 0, p50_ms: 4.4, p90_ms: 0, p95_ms: 0, p99_ms: 3_725_000 })).toBe('4ms / 1h02m')
    expect(pairText(stats(null))).toBe('—')
    expect(pairText(null)).toBe('—')
    expect(coverageText(12, 40)).toBe('12/40 (30%)')
    expect(coverageText(0, 0)).toBe('—')
    expect(coverageText(undefined, 10)).toBe('—')
  })
})

describe('实时在途 on 运维监控 (the one page with the block)', () => {
  async function mount() {
    cap = captureRequests()
    await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops')
    await waitFor(shown)
    await flushPromises()
  }

  it('shows every instance\'s requests by phase, the stuck ones in red, without a time range', async () => {
    await mount()
    expect(live().length).toBeGreaterThan(0)
    expect(live()[0].params.start_time).toBeUndefined()
    expect(live()[0].params.model).toBeUndefined()
    // the block shows the last minutes' latency: the read asks for it
    expect(live()[0].params.latency).toBeUndefined()
    expect(text('[data-test=live-scope]')).toBe('集群 · 2 个实例')
    // The mock scene: 39 in flight, 4 stalled after output, 3 waiting for a slot.
    expect(value('in-flight')).toBe('39')
    expect(value('stalled')).toBe('4')
    expect(value('queued')).toBe('3')
    expect($('[data-test=live-stalled] [data-test=live-value]')!.className).toContain('text-danger-500')
    // The verdict comes first, in words beside the title (the frame stays the card's own: a state is never a border).
    expect($('[data-test=live]')!.getAttribute('data-tone')).toBe('bad')
    expect(text('[data-test=live-health]')).toBe('有请求卡住')
    expect($('[data-test=live]')!.className).not.toContain('border-danger')
    // The bar is the whole of what is in flight: one segment per phase that has requests, as wide as its share.
    const phases = ['queued', 'waiting', 'streaming', 'stalled', 'finishing']
    expect(phases.reduce((n, p) => n + Number(value(p)), 0)).toBe(39)
    const bar = $$('[data-test=live-phase-bar] > span')
    expect(bar.length).toBe(phases.filter((p) => value(p) !== '0').length)
    expect(($('[data-test=live-bar-stalled]') as HTMLElement).style.flexGrow).toBe('4')
    // What is stuck or slow, apart from the phases.
    expect(Number(value('silent'))).toBeGreaterThan(0)
    expect($('[data-test=live-silent] [data-test=live-value]')!.className).toContain('text-danger-500')
    // Without a model filter: per model and account, the backlogged account named.
    expect($$('[data-test=live-model-row]').length).toBe(2)
    expect($$('[data-test=live-account-row]').some((r) => r.textContent!.includes('anthropic-backup'))).toBe(true)
    // The longest-running requests: their count in red (something is stuck), one click away; the per-model tab stays.
    expect($('[data-test=live-tab-models]')!.getAttribute('aria-selected')).toBe('true')
    expect(text('[data-test=live-oldest-count]')).toBe('20')
    expect($('[data-test=live-oldest-count]')!.className).toContain('text-danger-500')
    ;($('[data-test=live-tab-oldest]') as HTMLButtonElement).click()
    await flushPromises()
    expect($$('[data-test=live-oldest-row]').length).toBe(20)
  })

  it('the last minutes\' percentiles with the in-flight requests folded in show the backlog', async () => {
    await mount()
    const ttft = $('[data-test=live-latency-ttft]')!
    const cells = [...ttft.querySelectorAll('td')].map((c) => c.textContent!.trim())
    expect(cells[0]).toBe('TTFT')
    expect(cells[3]).toMatch(/^×\d+/)
    expect(ttft.querySelectorAll('td')[2].className).toContain('text-danger-500')
    expect(text('[data-test=live-latency-note]')).toContain('尚无首 Token')
  })

  it('a failed read says so where it would show; the rest of the page stands', async () => {
    cap = captureRequests()
    await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/live', status: 500 }))
    await waitFor(() => !!$('[data-test=live-error]'))
    expect(shown()).toBe(false)
    expect($('[data-test=live-health]')).toBeNull()
    await waitFor(() => !!$('[data-test=ops-throughput]'))
  })

  it('ops monitoring switched off: the block is there all the same, under the notice, and no ops endpoint is asked', async () => {
    cap = captureRequests()
    await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockFlags({ ops_monitoring_enabled: false }))
    await waitFor(() => !!$('[data-test=ops-disabled]') && shown())
    await flushPromises()
    expect(value('in-flight')).toBe('39')
    expect($('[data-test=live-models]')).not.toBeNull()
    // below the notice, in the page's order
    expect($('[data-test=ops-disabled]')!.compareDocumentPosition($('[data-test=live]')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(cap.where('GET', '/admin/ops/')).toHaveLength(0)
    expect($('[data-test=ops-overview]')).toBeNull()
  })
})

describe('the dashboards: no 实时在途 block, the south table still counts what is in flight', () => {
  const southLive = () => $$('[data-test=south-live]').map((c) => c.textContent!.trim())
  const filled = () => southLive().some((c) => c !== '—')

  it('全平台: no block; the read asks for the in-flight requests alone (latency=0) and the south column has them, a backlog in red', async () => {
    cap = captureRequests()
    await mountView(PlatformDashboardView, '/platform/dashboard', 'admin@gatex.dev', 0, WIN)
    await waitFor(filled)
    await flushPromises()
    expect($('[data-test=live]')).toBeNull()
    expect(live().length).toBeGreaterThan(0)
    expect(live().every((c) => c.params.latency === 0)).toBe(true)
    expect(live()[0].params.model).toBeUndefined()
    const row = (name: string) => $$('[data-test=south-row]').find((r) => r.querySelector('[data-test=south-name]')!.textContent === name)!
    const cell = (name: string) => row(name).querySelector('[data-test=south-live] span')!
    expect(cell('anthropic-backup').textContent!.trim()).toBe('13 · 13')
    expect(cell('anthropic-backup').className).toContain('text-danger-500')
    expect(cell('anthropic-main').textContent!.trim()).toBe('16 · 0')
    expect(row('anthropic-main').querySelector('[data-test=south-coverage]')!.textContent).toMatch(/TPOT \d+\/\d+/)
  })

  it('全平台 with a model filter: the read is of that model, still without the latency', async () => {
    cap = captureRequests()
    await mountView(PlatformDashboardView, '/platform/dashboard', 'admin@gatex.dev', 0, `${WIN}&model=gpt-5`)
    await waitFor(() => live().some((c) => c.params.model === 'gpt-5'))
    await flushPromises()
    expect($('[data-test=live]')).toBeNull()
    expect(live().at(-1)!.params).toMatchObject({ model: 'gpt-5', latency: 0 })
  })

  it('模型详情: no block; the model\'s in-flight requests in the south column', async () => {
    cap = captureRequests()
    await mountView(DashboardModelView, '/platform/dashboard/models', 'admin@gatex.dev', 0, '/platform/dashboard/models?model=claude-sonnet-4-5&start=2026-11-20T00:00&end=2026-11-23T00:00&granularity=day')
    await waitFor(filled)
    await flushPromises()
    expect($('[data-test=live]')).toBeNull()
    expect(live().length).toBeGreaterThan(0)
    expect(live().every((c) => c.params.model === 'claude-sonnet-4-5' && c.params.latency === 0)).toBe(true)
  })

  it('a failed read leaves the south column at dashes and the page as it is: no error box of a block that is not there', async () => {
    cap = captureRequests()
    await mountView(PlatformDashboardView, '/platform/dashboard', 'admin@gatex.dev', 0, WIN, async () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/live', status: 500 }))
    await waitFor(() => $$('[data-test=south-row]').length > 0 && live().length > 0)
    await flushPromises()
    expect($('[data-test=live]')).toBeNull()
    expect($('[data-test=live-error]')).toBeNull()
    expect(southLive().every((c) => c === '—')).toBe(true)
  })
})
