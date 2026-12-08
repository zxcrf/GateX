import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { OpsOverview } from '@/api/ops'
import { $, $$, cleanup, mountReal } from '@/components/base/__tests__/real'
import { diagnose } from '../ops/diagnosis'
import OpsDiagnosisPopover from '../ops/OpsDiagnosisPopover.vue'
import OpsMetricCards from '../ops/OpsMetricCards.vue'
import OpsRealtimePanel from '../ops/OpsRealtimePanel.vue'

afterEach(() => cleanup())

/** Everything fires: nine items, a list longer than a phone screen. */
const SICK: OpsOverview = {
  request_count_total: 100,
  success_count: 50,
  error_count_total: 50,
  qps: { current: 3, peak: 4, avg: 2 },
  error_rate: 0.04,
  upstream_error_rate: 0.06,
  sla: 0.005,
  health_score: 30,
  ttft: { p99_ms: 900 },
  system_metrics: { cpu_usage_percent: 95, memory_usage_percent: 95, db_ok: false, redis_ok: false }
}

const rect = (top: number, left: number, size = 24) => ({ top, left, width: size, height: size, right: left + size, bottom: top + size, x: left, y: top, toJSON: () => ({}) }) as DOMRect

/** jsdom has no layout: the height the popup's list would have, and the viewport. */
function viewport(width: number, height: number, listHeight: number): () => void {
  const w = Object.getOwnPropertyDescriptor(window, 'innerWidth')
  const h = Object.getOwnPropertyDescriptor(window, 'innerHeight')
  Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
  Object.defineProperty(window, 'innerHeight', { value: height, configurable: true })
  const proto = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollHeight')
  Object.defineProperty(HTMLElement.prototype, 'scrollHeight', { get: () => listHeight, configurable: true })
  return () => {
    if (w) Object.defineProperty(window, 'innerWidth', w)
    if (h) Object.defineProperty(window, 'innerHeight', h)
    if (proto) Object.defineProperty(HTMLElement.prototype, 'scrollHeight', proto)
    else delete (HTMLElement.prototype as unknown as Record<string, unknown>).scrollHeight
  }
}

const trigger = () => $<HTMLButtonElement>('[data-test=ops-diagnosis-open]')!
const popup = () => $<HTMLElement>('[data-test=ops-diagnosis-popup]')

describe('the diagnosis behind the info mark', () => {
  it('is not in the page until it is opened, and a dialog (not a tooltip) with the list once it is', async () => {
    mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK) } })
    expect($('[data-test=ops-diagnosis]')).toBeNull()
    expect(popup()).toBeNull()
    trigger().click()
    await flushPromises()
    expect($$('[data-test=ops-diagnosis-item]')).toHaveLength(9)
    expect(popup()!.getAttribute('role')).toBe('dialog')
    expect(document.querySelector('[role=tooltip]')).toBeNull()
  })

  it('the mark says what it controls and whether it is open, and is at least 24px', async () => {
    mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK) } })
    expect(trigger().getAttribute('aria-expanded')).toBe('false')
    expect(trigger().getAttribute('aria-controls')).toBeNull()
    expect(trigger().getAttribute('aria-haspopup')).toBe('dialog')
    expect(trigger().className).toMatch(/\bh-6\b/)
    expect(trigger().className).toMatch(/\bw-6\b/)
    trigger().focus()
    trigger().click() // what Enter and Space do on a button
    await flushPromises()
    expect(trigger().getAttribute('aria-expanded')).toBe('true')
    expect(trigger().getAttribute('aria-controls')).toBe(popup()!.id)
    trigger().click()
    await flushPromises()
    expect(trigger().getAttribute('aria-expanded')).toBe('false')
    expect(popup()).toBeNull()
  })

  it('focus moves into the popup on open and back to the mark on Escape and on the close button', async () => {
    mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK) } })
    trigger().focus()
    trigger().click()
    await flushPromises()
    expect(document.activeElement).toBe(popup())
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(popup()).toBeNull()
    expect(document.activeElement).toBe(trigger())
    trigger().click()
    await flushPromises()
    $<HTMLButtonElement>('[data-test=ops-diagnosis-close]')!.click()
    await flushPromises()
    expect(popup()).toBeNull()
    expect(document.activeElement).toBe(trigger())
  })

  it('a click outside closes it', async () => {
    mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK) } })
    trigger().click()
    await flushPromises()
    document.body.click()
    await flushPromises()
    expect(popup()).toBeNull()
  })

  it('opens above the mark when the list fits there', async () => {
    const restore = viewport(1280, 800, 300)
    try {
      mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK) } })
      trigger().getBoundingClientRect = () => rect(500, 400)
      trigger().click()
      await flushPromises()
      expect(parseFloat(popup()!.style.top)).toBeCloseTo(500 - 8 - 302, 0)
      expect(popup()!.style.width).toBe('340px')
    } finally {
      restore()
    }
  })

  it('flips below the mark when it does not fit above, and stays inside the screen sideways', async () => {
    const restore = viewport(390, 800, 400)
    try {
      mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK) } })
      trigger().getBoundingClientRect = () => rect(60, 2) // near the top and the left edge of a phone
      trigger().click()
      await flushPromises()
      const top = parseFloat(popup()!.style.top)
      const left = parseFloat(popup()!.style.left)
      const width = parseFloat(popup()!.style.width)
      expect(top).toBe(60 + 24 + 8) // below the mark
      expect(left).toBeGreaterThanOrEqual(8)
      expect(left + width).toBeLessThanOrEqual(390 - 8)
    } finally {
      restore()
    }
  })

  it('a list longer than any room is capped to the room it has and scrolls inside', async () => {
    const restore = viewport(390, 700, 2400)
    try {
      mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK) } })
      trigger().getBoundingClientRect = () => rect(300, 200)
      trigger().click()
      await flushPromises()
      const top = parseFloat(popup()!.style.top)
      const max = parseFloat(popup()!.style.maxHeight)
      expect(popup()!.className).toContain('overflow-y-auto')
      expect(top).toBeGreaterThanOrEqual(8)
      expect(top + max).toBeLessThanOrEqual(700 - 8)
    } finally {
      restore()
    }
  })

  it('is placed again when the list changes while it is open', async () => {
    const restore = viewport(1280, 800, 300)
    try {
      const w = mountReal(OpsDiagnosisPopover, { props: { items: diagnose(SICK).slice(0, 2) } })
      trigger().getBoundingClientRect = () => rect(500, 400)
      trigger().click()
      await flushPromises()
      const before = popup()!.style.top
      Object.defineProperty(HTMLElement.prototype, 'scrollHeight', { get: () => 450, configurable: true })
      await w.setProps({ items: diagnose(SICK) })
      await flushPromises()
      expect(popup()!.style.top).not.toBe(before)
    } finally {
      restore()
    }
  })
})

describe('the six tiles: colour only where something was measured against a threshold', () => {
  const overview: OpsOverview = { request_count_total: 100, success_count: 99, error_count_total: 1, request_count_sla: 100, sla: 0.99, error_rate: 0.01, upstream_error_rate: 0.002, ttft: { p99_ms: 100 }, duration: { p99_ms: 100 } }
  const level = (id: string) => $(`[data-test=${id}]`)!.getAttribute('data-level')
  const green = (id: string) => $(`[data-test=${id}]`)!.className.includes('text-success')

  it('without thresholds nothing is green: plain figures and a neutral bar', () => {
    mountReal(OpsMetricCards, { props: { overview, thresholds: null } })
    for (const id of ['ops-sla', 'ops-error-rate', 'ops-upstream-rate']) {
      expect(level(id)).toBe('none')
      expect(green(id)).toBe(false)
    }
    expect($('[data-test=ops-ttft-p99]')!.parentElement!.className).not.toContain('text-success')
    expect($('[data-test=ops-card-sla] .bg-success-500')).toBeNull()
  })

  it('a threshold the server does not hold leaves that one plain while the others are judged', () => {
    mountReal(OpsMetricCards, { props: { overview, thresholds: { sla_percent_min: 99.5, request_error_rate_percent_max: null, upstream_error_rate_percent_max: 1, ttft_p99_ms_max: null } } })
    expect(level('ops-sla')).toBe('critical')
    expect(level('ops-error-rate')).toBe('none')
    // within its threshold: judged (the level says so), and plain: colour is kept for what is wrong
    expect(level('ops-upstream-rate')).toBe('normal')
    expect(green('ops-upstream-rate')).toBe(false)
    expect($('[data-test=ops-sla]')!.className).toContain('text-danger')
  })

  it('a figure that is not there is plain, even with a threshold', () => {
    mountReal(OpsMetricCards, { props: { overview: { request_count_total: 0, success_count: 0, error_count_total: 0 }, thresholds: { sla_percent_min: 99.5, request_error_rate_percent_max: 1, upstream_error_rate_percent_max: 1, ttft_p99_ms_max: 500 } } })
    for (const id of ['ops-sla', 'ops-error-rate', 'ops-upstream-rate']) {
      expect(level(id)).toBe('none')
      expect($(`[data-test=${id}]`)!.textContent).toBe('-')
    }
  })

  it('the exceptions count is a plain figure however many there are', () => {
    mountReal(OpsMetricCards, { props: { overview: { ...overview, request_count_sla: 100, success_count: 90 }, thresholds: null } })
    expect($('[data-test=ops-exceptions]')!.textContent).toBe('10')
    expect($('[data-test=ops-exceptions]')!.className).not.toMatch(/danger|warning|success/)
  })

  it('the output speed is a tile of its own, built like the duration tiles: P50 the headline, then P10, P5, Avg and the samples in two columns', () => {
    mountReal(OpsMetricCards, { props: { overview: { ...overview, output_tps: { p5: 13.5, p10: 15.4, p50: 29.8, avg: 30.3, sample_count: 28 } }, thresholds: null } })
    const tile = $('[data-test=ops-card-output]')!
    expect(tile.querySelector('h3')!.textContent).toBe('输出速度')
    const headline = tile.querySelector('.gx-kpi-value')!
    expect(headline.querySelector('[data-test=ops-output-p50]')!.textContent).toBe('29.8 tok/s')
    expect(headline.textContent).toBe('29.8 tok/sP50')
    const spread = tile.querySelector('[data-test=ops-output-spread]')!
    expect(spread.tagName).toBe('DL')
    expect(spread.className).toContain('grid-cols-2')
    expect([...spread.children].map((c) => [c.querySelector('dt')!.textContent, c.querySelector('dd')!.textContent])).toEqual([['P10', '15.4'], ['P5', '13.5'], ['Avg', '30.3'], ['样本', '28']])
    expect(['p10', 'p5', 'avg', 'samples'].map((k) => tile.querySelector(`[data-test=ops-output-${k}]`)!.textContent)).toEqual(['15.4', '13.5', '30.3', '28'])
    // the same build as the duration tile next to it: a headline with its small label, then a two-column list
    const duration = $('[data-test=ops-card-duration]')!
    expect(duration.querySelector('.gx-kpi-value > span + span')!.className).toBe(headline.querySelector('span + span')!.className)
    expect(duration.querySelector('dl')!.className).toBe(spread.className)
    // nothing of it left in the first-token tile
    expect($('[data-test=ops-card-ttft] [data-test^=ops-output]')).toBeNull()
  })

  it('the output speed without a read: dashes, never a made-up figure', () => {
    mountReal(OpsMetricCards, { props: { overview, thresholds: null } })
    expect($('[data-test=ops-output-p50]')!.textContent).toBe('-')
    expect(['p10', 'p5', 'avg', 'samples'].map((k) => $(`[data-test=ops-output-${k}]`)!.textContent)).toEqual(['-', '-', '-', '-'])
  })

  it('a tile keeps its title row at the top and its figures in a body that takes the rest of the height', () => {
    mountReal(OpsMetricCards, { props: { overview, thresholds: null } })
    for (const tile of $$('[data-test=ops-cards] > section')) {
      expect(tile.className).toContain('flex-col')
      const body = tile.querySelector(':scope > [data-test=ops-tile-body]')!
      expect(body.previousElementSibling!.querySelector('h3')).not.toBeNull()
      expect(body.className).toMatch(/\bflex-1\b/)
      expect(body.className).toContain('justify-center')
    }
  })
})

describe('the realtime block', () => {
  const props = { realtime: { enabled: true, summary: { window: '1min', qps: { current: 1.5, peak: 4, avg: 1.2 }, tps: { current: 5200, peak: 9800, avg: 4100 } } }, window: '1min' as const, windows: ['1min', '5min'] as Array<'1min' | '5min'>, stale: '', error: '' }

  it('draws the line only with two points and some traffic', () => {
    for (const trend of [undefined, [], [5], [0, 0, 0]]) {
      const w = mountReal(OpsRealtimePanel, { props: { ...props, trend } })
      expect($('[data-test=ops-spark]')).toBeNull()
      w.unmount()
    }
    mountReal(OpsRealtimePanel, { props: { ...props, trend: [1, 3] } })
    expect($('[data-test=ops-spark]')).not.toBeNull()
  })

  it('every figure has a name: no description detail without a term, no stray span in a list', () => {
    mountReal(OpsRealtimePanel, { props })
    for (const dl of $$('dl')) {
      expect([...dl.children].every((c) => c.tagName === 'DIV')).toBe(true)
      for (const group of dl.children) {
        expect(group.querySelector('dt')).not.toBeNull()
        expect([...group.children].every((c) => ['DT', 'DD'].includes(c.tagName))).toBe(true)
      }
    }
    expect($('[data-test=ops-rate-qps]')!.textContent).toBe('1.5')
    expect($$('dt').map((d) => d.textContent!.replace(/\s+/g, ' ').trim())).toEqual(['当前 QPS', '当前 TPS', '峰值', '平均'])
  })
})
