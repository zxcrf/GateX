import { afterEach, describe, expect, it } from 'vitest'
import { nextTick } from 'vue'
import { $, $$, cleanup, mountReal } from '@/components/base/__tests__/real'
import type { LatencyStats, LiveCounts, LiveDashboard, LiveLatency, LiveModel, LiveRequest } from '@/api/dashboardAdmin'
import type { Loaded } from '@/views/platform/ops/loaded'
import LiveInflight from '../parts/LiveInflight.vue'

/** The live block alone, on states built here: the ones the mock scene (39 in flight, some stuck) never reaches. */

const text = (sel: string) => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const value = (key: string) => text(`[data-test=live-${key}] [data-test=live-value]`)

const counts = (over: Partial<LiveCounts> = {}): LiveCounts => ({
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
const stats = (p50: number, p99: number, n = 20): LatencyStats => ({ sample_count: n, avg_ms: p50, p50_ms: p50, p90_ms: p99, p95_ms: p99, p99_ms: p99 })
const block = (ttftP99: number) => ({ ttft: stats(500, ttftP99), tpot: stats(8, 12), duration: stats(4000, 9000) })
const latency = (liftedTtftP99 = 900): LiveLatency => ({
  start: '2026-12-04T00:00:00Z',
  end: '2026-12-04T00:05:00Z',
  completed: block(900),
  with_in_flight: block(liftedTtftP99),
  completed_requests: 20,
  stream_requests: 20,
  ttft_censored: 0,
  incomplete: 0,
  in_flight_ttft_censored: 0
})
const dash = (over: Partial<LiveDashboard> = {}): LiveDashboard => ({
  at: '2026-12-04T00:05:00Z',
  scope: 'cluster',
  instances: 2,
  unpublished: 0,
  stall_after_ms: 60_000,
  model: '',
  window_minutes: 5,
  totals: counts(),
  models: [],
  oldest: [],
  latency: latency(),
  ...over
})
const state = (data: LiveDashboard | null, error = ''): Loaded<LiveDashboard> => ({ loading: false, error, data, at: '01:02:03', controller: null })
const mount = (data: LiveDashboard | null, error = '') => mountReal(LiveInflight, { props: { state: state(data, error), breakdown: true } })
const health = () => ({ tone: $('[data-test=live]')!.getAttribute('data-tone'), label: text('[data-test=live-health]') })

afterEach(cleanup)

describe('实时在途: the verdict beside the title', () => {
  it('nothing in flight: idle, an empty bar, every figure stepped back, no table', () => {
    mount(dash())
    expect(health()).toEqual({ tone: 'idle', label: '空闲' })
    expect(value('in-flight')).toBe('0')
    expect($$('[data-test=live-phase-bar] > span').length).toBe(0)
    for (const k of ['queued', 'waiting', 'streaming', 'stalled', 'finishing', 'silent', 'over-5m', 'over-30m']) {
      expect(value(k), k).toBe('0')
      expect($(`[data-test=live-${k}] [data-test=live-value]`)!.className, k).toContain('text-fg-muted')
    }
    expect(value('oldest-silent')).toBe('—')
    // every row is there, a nought stepped back: a row that came and went would move the page
    expect(value('client-gone')).toBe('0')
    expect($('[data-test=live-client-gone] [data-test=live-value]')!.className).toContain('text-fg-muted')
    expect($('[data-test=live-models]')).toBeNull()
    expect($('[data-test=live-oldest]')).toBeNull()
    expect($('[data-test=live-stale]')).toBeNull()
    expect(text('[data-test=live-updated]')).toContain('01:02:03')
  })

  it('a long answer still producing output is fine: how long a request has run is shown, never judged', () => {
    mount(dash({ totals: counts({ in_flight: 4, stream: 4, streaming: 4, over_1m: 3, over_5m: 2, over_30m: 1 }) }))
    expect(health()).toEqual({ tone: 'ok', label: '正常' })
    expect(value('over-5m')).toBe('2')
    expect($('[data-test=live-over-5m] [data-test=live-value]')!.className).not.toMatch(/danger|warning/)
    expect($('[data-test=live-over-30m] [data-test=live-value]')!.className).not.toMatch(/danger|warning/)
  })

  it('a request waiting for a slot is a warning, in amber', () => {
    mount(dash({ totals: counts({ in_flight: 3, queued: 1, streaming: 2, oldest_without_output_ms: 4000 }) }))
    expect(health()).toEqual({ tone: 'warn', label: '有排队或变慢' })
    expect($('[data-test=live-queued] [data-test=live-value]')!.className).toContain('text-warning-700')
    expect($('[data-test=live-oldest-silent] [data-test=live-value]')!.className).not.toMatch(/danger|warning/)
  })

  it('a first token awaited for half the stall time is a warning; for the stall time it is stuck', () => {
    mount(dash({ totals: counts({ in_flight: 2, waiting: 1, streaming: 1, oldest_without_output_ms: 31_000 }) }))
    expect(health().tone).toBe('warn')
    expect(value('oldest-silent')).toBe('31.0s')
    expect($('[data-test=live-oldest-silent] [data-test=live-value]')!.className).toContain('text-warning-700')
    cleanup()
    mount(dash({ totals: counts({ in_flight: 2, waiting: 1, streaming: 1, silent: 1, oldest_without_output_ms: 61_000 }) }))
    expect(health()).toEqual({ tone: 'bad', label: '有请求卡住' })
    expect($('[data-test=live-oldest-silent] [data-test=live-value]')!.className).toContain('text-danger-500')
    expect($('[data-test=live-silent] [data-test=live-value]')!.className).toContain('text-danger-500')
  })

  it('the in-flight requests lifting a P99 twofold is a warning, with the row of the table in red', () => {
    mount(dash({ totals: counts({ in_flight: 2, streaming: 2 }), latency: latency(1_939_200) }))
    expect(health().tone).toBe('warn')
    const cells = [...$('[data-test=live-latency-ttft]')!.querySelectorAll('td')]
    // minutes are written as minutes, the lift with its thousands
    expect(cells[2].firstChild!.textContent!.trim()).toBe('500ms / 32m19s')
    expect(cells[2].className).toContain('text-danger-500')
    expect(cells[3].textContent!.trim()).toBe('×2,155')
    expect(cells[3].className).toContain('text-danger-500')
    // a lift below two keeps the muted (readable) colour
    const tpot = [...$('[data-test=live-latency-tpot]')!.querySelectorAll('td')]
    expect(tpot[3].textContent!.trim()).toBe('×1.0')
    expect(tpot[3].className).toContain('text-fg-muted')
  })
})

describe('实时在途: what is shown is not the whole truth', () => {
  it('a failed refresh: the verdict reads 数据过期 whatever the old figures say, with their time', () => {
    mount(dash({ totals: counts({ in_flight: 2, streaming: 2 }) }), 'network down')
    expect(health()).toEqual({ tone: 'stale', label: '数据过期' })
    expect(text('[data-test=live-stale]')).toBe('刷新失败，显示的是 01:02:03 的数据')
    expect($('[data-test=live-updated]')).toBeNull()
    // the old figures stay on screen
    expect(value('in-flight')).toBe('2')
    expect($('[data-test=live-error]')).toBeNull()
  })

  it('nothing to show and the read failed: the error with a retry, no verdict, over an unseen body that holds the place', () => {
    const w = mount(null, 'network down')
    expect($('[data-test=live-error]')).not.toBeNull()
    expect($('[data-test=live-health]')).toBeNull()
    // the body is laid out (the frame keeps the height of a read) but not shown, nor reachable
    const body = $('[data-test=live-body]')!
    expect(body.getAttribute('data-ghost')).toBe('true')
    const hidden = [...body.querySelectorAll('[inert]')]
    expect(hidden.length).toBe(2)
    for (const h of hidden) {
      expect(h.className).toContain('invisible')
      expect(h.getAttribute('aria-hidden')).toBe('true')
    }
    expect(hidden.some((h) => h.contains($('[data-test=live-counts]')))).toBe(true)
    expect(hidden.some((h) => h.contains($('[data-test=live-tabs]')))).toBe(true)
    expect($('[data-test=live] .gx-skeleton')).toBeNull()
    ;($('[data-test=live-error] button') as HTMLButtonElement).click()
    expect(w.emitted('retry')).toHaveLength(1)
  })

  it('nothing to show yet: the skeleton over the same unseen body', () => {
    mount(null)
    expect($('[data-test=live-body]')!.getAttribute('data-ghost')).toBe('true')
    expect($$('[data-test=live] .gx-skeleton').length).toBe(2)
    expect($('[data-test=live-error]')).toBeNull()
    cleanup()
    // a read: the body is the read's, nothing hidden
    mount(dash())
    expect($('[data-test=live-body]')!.hasAttribute('data-ghost')).toBe(false)
    expect($$('[data-test=live-body] [inert], [data-test=live-body] .invisible').length).toBe(0)
    expect($('[data-test=live] .gx-skeleton')).toBeNull()
  })

  /** The tag in the title row and its hover text; never a line of its own (it came and went with the reads). */
  const note = (key: string) => {
    const el = $(`[data-test=live-${key}]`)!
    expect(el.closest('header'), key).not.toBeNull()
    expect(el.classList.contains('gx-tag'), key).toBe(true)
    return { text: text(`[data-test=live-${key}]`), title: el.getAttribute('title') }
  }

  it('only the answering instance was read: the scope and a tag say so, the sentence in its title', () => {
    mount(dash({ scope: 'local', instances: 1, warning: 'redis unavailable', totals: counts({ in_flight: 1, streaming: 1 }) }))
    expect(text('[data-test=live-scope]')).toBe('仅本实例')
    expect(note('warning')).toEqual({ text: '其他实例读不到', title: '其他实例的在途请求暂时读不到（Redis 不可用），这里只是应答本次请求的实例的数字。' })
    expect($('[data-test=live-unpublished]')).toBeNull()
    expect($('[data-test=live] .gx-alert')).toBeNull()
  })

  it('requests beyond what the instances publish are said in a tag, with their number', () => {
    mount(dash({ unpublished: 1234, totals: counts({ in_flight: 1, streaming: 1 }) }))
    expect(text('[data-test=live-scope]')).toBe('集群 · 2 个实例')
    expect(note('unpublished')).toEqual({ text: '1,234 个未列入', title: '另有 1,234 个在途请求超出了实例的发布上限，没有列入（总数已计入实例自身）。' })
    expect($('[data-test=live-warning]')).toBeNull()
    expect($('[data-test=live] .gx-alert')).toBeNull()
  })

  it('the finished requests could not be read: the in-flight figures stand, the table gives way to an error', () => {
    mount(dash({ latency: null, latency_error: 'timeout', totals: counts({ in_flight: 2, streaming: 2 }) }))
    expect(health().tone).toBe('ok')
    expect(text('[data-test=live-latency-error]')).toBe('已完成请求读取失败，只显示在途数字')
    expect($('[data-test=live-latency-ttft]')).toBeNull()
    expect($('[data-test=live-latency-note-toggle]')).toBeNull()
    expect(value('in-flight')).toBe('2')
  })
})

describe('实时在途: one box for per model and the longest-running requests', () => {
  const req = (i: number, phase: LiveRequest['phase'] = 'streaming'): LiveRequest => ({
    instance: 'gatex-0',
    model: 'm',
    path: '/v1/messages',
    stream: true,
    account_id: 1,
    account_name: 'a',
    api_key_id: 1,
    api_key_name: 'k',
    user_id: 1,
    phase,
    started_at_ms: 0,
    age_ms: 1000 * (30 - i),
    ttft_ms: 500,
    since_output_ms: phase === 'stalled' ? 90_000 : 100,
    output_frames: 10,
    client_gone: false
  })
  const model = (name: string, n: number): LiveModel => ({ model: name, counts: counts({ in_flight: n, streaming: n }), accounts: [{ account_id: 1, name: 'a', platform: 'anthropic', deleted: false, concurrency: n, counts: counts({ in_flight: n, streaming: n }) }] })
  const tabs = () => $$('[data-test=live-tabs] [role=tab]').map((b) => ({ key: b.getAttribute('data-test'), selected: b.getAttribute('aria-selected') }))
  const box = () => $('[role=tabpanel]')!

  it('no rows: the box keeps its height and says so in its middle, under either tab', async () => {
    mount(dash())
    expect(tabs()).toEqual([
      { key: 'live-tab-models', selected: 'true' },
      { key: 'live-tab-oldest', selected: 'false' }
    ])
    expect(box().className).toContain('h-[304px]')
    expect(text('[data-test=live-detail-empty]')).toBe('当前没有在途请求')
    expect(box().contains($('[data-test=live-detail-empty]'))).toBe(true)
    ;($('[data-test=live-tab-oldest]') as HTMLButtonElement).click()
    await nextTick()
    expect(box().className).toContain('h-[304px]')
    expect(text('[data-test=live-detail-empty]')).toBe('当前没有在途请求')
    expect(text('[data-test=live-oldest-count]')).toBe('0')
  })

  it('rows: the table scrolls inside the box under its sticky heading; the tab is the reader\'s', async () => {
    mount(dash({ totals: counts({ in_flight: 30, streaming: 30 }), models: [model('m', 20), model('n', 10)], oldest: Array.from({ length: 30 }, (_, i) => req(i)) }))
    expect(box().className).toMatch(/h-\[304px\].*overflow-auto|overflow-auto.*h-\[304px\]/)
    expect($('[data-test=live-models]')!.className).toContain('gx-table-sticky')
    expect($$('[data-test=live-model-row]').length).toBe(2)
    expect($('[data-test=live-detail-empty]')).toBeNull()
    ;($('[data-test=live-tab-oldest]') as HTMLButtonElement).click()
    await nextTick()
    expect($$('[data-test=live-oldest-row]').length).toBe(30)
    expect($('[data-test=live-oldest]')!.className).toContain('gx-table-sticky')
    expect($('[data-test=live-models]')).toBeNull()
    expect(box().getAttribute('aria-labelledby')).toBe($('[data-test=live-tab-oldest]')!.id)
    // from the keyboard: back to the first tab
    $('[data-test=live-tabs]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    await nextTick()
    expect(tabs()[0].selected).toBe('true')
  })

  it('a stuck request colours the count of the longest-running ones, and does not switch to them', async () => {
    const quiet = dash({ totals: counts({ in_flight: 2, streaming: 2 }), models: [model('m', 2)], oldest: [req(0), req(1)] })
    const w = mount(quiet)
    expect(text('[data-test=live-oldest-count]')).toBe('2')
    expect($('[data-test=live-oldest-count]')!.className).not.toContain('text-danger-500')
    // the next read: something is stuck
    await w.setProps({ state: state(dash({ totals: counts({ in_flight: 2, streaming: 1, stalled: 1, silent: 1 }), models: [model('m', 2)], oldest: [req(0, 'stalled'), req(1)] })) })
    expect($('[data-test=live]')!.getAttribute('data-tone')).toBe('bad')
    expect(tabs()[0]).toEqual({ key: 'live-tab-models', selected: 'true' })
    expect($('[data-test=live-models]')).not.toBeNull()
    expect($('[data-test=live-oldest-count]')!.className).toContain('text-danger-500')
    // the reader's choice stands across the reads, stuck or not
    ;($('[data-test=live-tab-oldest]') as HTMLButtonElement).click()
    await nextTick()
    await w.setProps({ state: state(quiet) })
    expect(tabs()[1].selected).toBe('true')
    expect($('[data-test=live-oldest-count]')!.className).not.toContain('text-danger-500')
  })

  it('a heading whose figure needs saying says it: underlined dotted, reachable from the keyboard, the plain names left alone', async () => {
    mount(dash({ totals: counts({ in_flight: 1, streaming: 1 }), models: [model('m', 1)], oldest: [req(0)] }))
    const help = (key: string) => {
      const el = $(`[data-test=live-head-${key}]`)!
      expect(el.getAttribute('tabindex')).toBe('0')
      expect(el.className).toContain('decoration-dotted')
      expect(el.getAttribute('title')).toBe(el.getAttribute('data-gx-tooltip'))
      return el.getAttribute('data-gx-tooltip')
    }
    expect(help('stalled')).toBe('已有输出，但超过 60s 没有新输出。')
    expect(help('concurrency')).toBe('该账号此刻占用的并发数，所有模型合计。')
    expect($('[data-test=live-head-model-account]')).toBeNull()
    ;($('[data-test=live-tab-oldest]') as HTMLButtonElement).click()
    await nextTick()
    expect($$('[data-test=live-oldest] thead th').map((th) => th.textContent!.trim())).toEqual(['模型', '上游账号', 'API Key', '阶段', '已持续', 'TTFT', '距上次输出', '输出帧', '实例'])
    expect(help('since-output')).toBe('离最近一次输出过了多久；超过 60s 记为停滞。')
    expect(help('frames')).toBe('流式回复是分段发出的，这是已发出的段数，不等于 Token 数；非流式为 0。')
    expect(['account', 'phase', 'age', 'ttft', 'instance'].map((k) => !!help(k))).toEqual([true, true, true, true, true])
    expect($('[data-test=live-head-model]')).toBeNull()
    expect($('[data-test=live-head-key]')).toBeNull()
  })

  it('without the per-model table (a page of one model): the longest-running requests alone, in a box of the same height', () => {
    mountReal(LiveInflight, { props: { state: state(dash({ oldest: [req(0)] })), model: 'm' } })
    expect(tabs()).toEqual([{ key: 'live-tab-oldest', selected: 'true' }])
    expect(box().className).toContain('h-[304px]')
    expect($$('[data-test=live-oldest-row]').length).toBe(1)
  })
})

describe('实时在途: the latency note without a mouse', () => {
  it('a button opens the note it controls; the sample counts are text, not only a hover title', async () => {
    mount(dash({ totals: counts({ in_flight: 1, streaming: 1 }) }))
    const toggle = $('[data-test=live-latency-note-toggle]') as HTMLButtonElement
    const note = $('[data-test=live-latency-note]') as HTMLElement
    expect(toggle.tagName).toBe('BUTTON')
    expect(toggle.getAttribute('aria-label')).toBe('延迟口径说明')
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(toggle.getAttribute('aria-controls')).toBe(note.id)
    expect(note.style.display).toBe('none')
    toggle.click()
    await nextTick()
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(note.style.display).toBe('')
    expect(note.textContent).toContain('窗口内已完成 20 个')
    expect(note.textContent).toContain('已完成样本：TTFT 20 · TPOT 20 · 请求耗时 20')
    // each cell says its samples to a screen reader
    expect($('[data-test=live-latency-ttft] td:nth-child(2) .sr-only')!.textContent).toBe('（样本 20）')
    // the heading holds text only (no block element inside a heading)
    expect($('[data-test=live-latency] h4')!.children.length).toBe(0)
  })
})
