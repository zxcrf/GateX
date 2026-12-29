import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { BarChart, DonutChart, LineChart } from '..'
import { axisMax, coords, paths, shares } from '../scale'

afterEach(cleanup)

const html = () => document.body

describe('scale helpers', () => {
  it('axisMax never returns 0 and ignores negatives / NaN', () => {
    expect(axisMax([])).toBe(1)
    expect(axisMax([0, 0])).toBe(1)
    expect(axisMax([-5, NaN, 7])).toBe(7)
  })

  it('values below 1 (costs) scale to their own maximum, not to 1', () => {
    expect(axisMax([0.0017, 0.0009])).toBe(0.0017)
    mountReal(BarChart, { props: { items: [{ label: 'a', value: 0.0017 }, { label: 'b', value: 0.00085 }] } })
    const bars = [...html().querySelectorAll<HTMLElement>('[data-test=chart-bar-item]')]
    // the axis ends on a tick above the largest bar (0.0017 → 0.0018): 94.4 % and 47.2 % of it
    expect(bars.map((b) => parseFloat(b.style.height).toFixed(1))).toEqual(['94.4', '47.2'])
    cleanup()
    const top = coords([{ label: 'a', value: 0.002 }, { label: 'b', value: 0.001 }], 600, 160)
    expect(top[0].y).toBe(6) // the largest point reaches the top padding
    expect(top[1].y).toBe(80)
  })

  it('a single point sits in the middle, two points span the box', () => {
    expect(coords([{ label: 'a', value: 3 }], 600, 160)[0].x).toBe(300)
    const two = coords([{ label: 'a', value: 0 }, { label: 'b', value: 10 }], 600, 160)
    expect(two[0].x).toBe(6)
    expect(two[1].x).toBe(594)
    expect(two[1].y).toBeLessThan(two[0].y)
  })

  it('paths are empty for no points and closed to the baseline for the area', () => {
    expect(paths([], 160)).toEqual({ line: '', area: '' })
    const p = paths(coords([{ label: 'a', value: 1 }, { label: 'b', value: 2 }], 600, 160), 160)
    expect(p.line.startsWith('M')).toBe(true)
    expect(p.area.endsWith('Z')).toBe(true)
  })

  it('shares add up to 1, or to 0 when nothing is positive', () => {
    expect(shares([{ label: 'a', value: 1 }, { label: 'b', value: 3 }])).toEqual([0.25, 0.75])
    expect(shares([{ label: 'a', value: 0 }, { label: 'b', value: -2 }])).toEqual([0, 0])
  })
})

describe('LineChart', () => {
  it('empty data renders the empty text, no svg', () => {
    mountReal(LineChart, { props: { points: [] } })
    expect(html().querySelector('[data-test=chart-empty]')!.textContent).toBe('暂无数据')
    // the antd empty picture only, no chart
    expect(html().querySelector('svg[role=img]')).toBeNull()
  })

  it('one point: a dot, no line path, the label once', () => {
    mountReal(LineChart, { props: { points: [{ label: '11-20', value: 5 }], area: true } })
    expect(html().querySelectorAll('[data-test=chart-point]')).toHaveLength(1)
    expect(html().querySelector('[data-test=chart-line-path]')).toBeNull()
    // a one-day window is a dot, not an empty plot (#168 UX round 1)
    expect(html().querySelector('[data-test=chart-line-dot]')!.getAttribute('r')).toBe('4')
    expect(html().querySelector('figcaption')!.textContent).toBe('11-20')
  })

  it('several points: line, area and a dot each, with first and last label', () => {
    mountReal(LineChart, { props: { points: [{ label: 'a', value: 1 }, { label: 'b', value: 4 }, { label: 'c', value: 2 }], area: true, formatValue: (n: number) => `${n}次` } })
    expect(html().querySelector('[data-test=chart-line-path]')!.getAttribute('d')).toMatch(/^M/)
    expect(html().querySelector('[data-test=chart-area]')).not.toBeNull()
    const dots = [...html().querySelectorAll('[data-test=chart-point]')]
    expect(dots).toHaveLength(3)
    expect(dots[1].getAttribute('title')).toBe('b · 4次')
    expect(html().querySelector('figcaption')!.textContent).toBe('ac')
  })

  it('an all-zero series still draws', () => {
    mountReal(LineChart, { props: { points: [{ label: 'a', value: 0 }, { label: 'b', value: 0 }] } })
    expect(html().querySelector('[data-test=chart-line-path]')!.getAttribute('d')).not.toContain('NaN')
  })
})

describe('LineChart with several series', () => {
  const x = ['10:00', '10:01', '10:02']
  const mk = (key: string, label: string, values: number[], extra: Record<string, unknown> = {}) => ({ key, label, points: values.map((value, i) => ({ label: x[i], value })), ...extra })

  it('a line, a legend entry and one tooltip per x position, naming every series', () => {
    mountReal(LineChart, { props: { series: [mk('qps', 'QPS', [1, 4, 2]), mk('err', '错误', [0, 1, 0], { dashed: true })], formatValue: (n: number) => n.toFixed(1) } })
    expect(html().querySelector('[data-test=chart-multi]')).not.toBeNull()
    expect(html().querySelector('[data-test=chart-line]')).toBeNull()
    expect(html().querySelector('[data-test=chart-path-qps]')!.getAttribute('d')).toMatch(/^M/)
    expect(html().querySelector('[data-test=chart-path-err]')!.getAttribute('stroke-dasharray')).toBe('6 4')
    expect([...html().querySelectorAll('[data-test=chart-legend] li')].map((l) => l.textContent!.trim())).toEqual(['QPS', '错误'])
    const hover = [...html().querySelectorAll('[data-test=chart-hover]')].map((h) => h.getAttribute('title'))
    expect(hover).toEqual(['10:00 · QPS 1.0 · 错误 0.0', '10:01 · QPS 4.0 · 错误 1.0', '10:02 · QPS 2.0 · 错误 0.0'])
    // the time ticks under the plot (recharts XAxis look): up to five, here all three
    expect(html().querySelector('[data-test=chart-x-ticks]')!.textContent).toBe('10:0010:0110:02')
  })

  it('series on the left share one maximum; a right-axis series has its own, named at the right edge', () => {
    mountReal(LineChart, {
      props: { series: [mk('a', 'A', [10, 20, 10]), mk('b', 'B', [200, 400, 200], { axis: 'right', formatValue: (n: number) => `${n / 1000}k` })], formatValue: (n: number) => `${n}次` }
    })
    expect(html().querySelector('[data-test=chart-axis-left]')!.textContent).toBe('20次')
    expect(html().querySelector('[data-test=chart-axis-right]')!.textContent).toBe('0.4k')
    // both peak at the same height although the numbers are 20 and 400
    // monotone curves: the first point and the end of the first segment
    const top = (key: string) => /^M[\d.]+ ([\d.]+) C(?:[\d.-]+ ){4}[\d.]+ ([\d.]+)/.exec(html().querySelector(`[data-test=chart-path-${key}]`)!.getAttribute('d')!)!.slice(1).map(Number)
    expect(top('a')).toEqual(top('b'))
  })

  it('without a chart formatter the left axis is named in the first left series\' own unit (as its tooltip is); the chart\'s formatter wins when there is one', () => {
    mountReal(LineChart, { props: { series: [mk('a', 'A', [10, 476147, 10], { formatValue: (n: number) => `${(n / 1000).toFixed(1)}K` }), mk('b', 'B', [1, 2, 1], { axis: 'right', formatValue: (n: number) => `${n}ms` })] } })
    // the axis ends on a round tick above the largest value (476,147 → 500,000)
    expect(html().querySelector('[data-test=chart-axis-left]')!.textContent).toBe('600.0K')
    expect(html().querySelector('[data-test=chart-axis-right]')!.textContent).toBe('2ms')
    expect(html().querySelectorAll('[data-test=chart-hover]')[1].getAttribute('title')).toContain('A 476.1K')
    // the left ticks: zero and four steps of 150,000 (AIStack's axis)
    expect([...html().querySelectorAll('[data-test=chart-tick-left], [data-test=chart-axis-left]')].map((e) => e.textContent)).toEqual(['0.0K', '150.0K', '300.0K', '450.0K', '600.0K'])
    // a dashed grid line at each of them
    expect(html().querySelectorAll('[data-test=chart-grid]')).toHaveLength(5)
  })

  it('a hover column is centred on its point; touching it (or pointing at it) writes the values under the legend', async () => {
    mountReal(LineChart, { props: { series: [mk('a', 'A', [1, 2, 3])] } })
    const cols = [...html().querySelectorAll<HTMLElement>('[data-test=chart-hover]')]
    // three points over 600 units with 6 of padding: x = 1 %, 50 %, 99 %; each column reaches halfway to its neighbour
    const box = (c: HTMLElement) => [parseFloat(c.style.left), parseFloat(c.style.width)]
    expect(box(cols[0])).toEqual([0, 25.5])
    expect(box(cols[1])).toEqual([25.5, 49])
    expect(box(cols[2])).toEqual([74.5, 25.5])
    expect(html().querySelector('[data-test=chart-readout]')!.textContent).toBe('')
    cols[1].click()
    await nextTick()
    expect(html().querySelector('[data-test=chart-readout]')!.textContent).toBe('10:01 · A 2')
  })

  it('past 240 positions (a day by the minute) one band reads the pointer: the nearest point is named, no column per position', async () => {
    const day = Array.from({ length: 1440 }, (_, i) => ({ label: `${String(Math.floor(i / 60)).padStart(2, '0')}:${String(i % 60).padStart(2, '0')}`, value: i }))
    mountReal(LineChart, { props: { series: [{ key: 'a', label: 'A', points: day }] } })
    expect(html().querySelectorAll('[data-test=chart-hover]')).toHaveLength(0)
    const band = html().querySelector<HTMLElement>('[data-test=chart-hover-band]')!
    // (jsdom lays nothing out: the band is 600px wide from x 0)
    band.getBoundingClientRect = () => ({ left: 0, top: 0, width: 600, height: 160, right: 600, bottom: 160, x: 0, y: 0, toJSON: () => ({}) })
    // the middle of the plot is position 719.5: 12:00 (720) by rounding; the left padding is the first minute, the right edge the last
    band.dispatchEvent(new MouseEvent('mousemove', { clientX: 300, bubbles: true }))
    await nextTick()
    expect(html().querySelector('[data-test=chart-readout]')!.textContent).toBe('12:00 · A 720')
    band.dispatchEvent(new MouseEvent('mousemove', { clientX: 2, bubbles: true }))
    await nextTick()
    expect(html().querySelector('[data-test=chart-readout]')!.textContent).toBe('00:00 · A 0')
    band.dispatchEvent(new MouseEvent('mousemove', { clientX: 600, bubbles: true }))
    await nextTick()
    expect(html().querySelector('[data-test=chart-readout]')!.textContent).toBe('23:59 · A 1439')
  })

  it('a chart with no right-axis series has no right label; no points at all is the empty text; a gap reads "-"', () => {
    mountReal(LineChart, { props: { series: [mk('a', 'A', [1, 2, 3])] } })
    expect(html().querySelector('[data-test=chart-axis-right]')).toBeNull()
    cleanup()
    mountReal(LineChart, { props: { series: [mk('a', 'A', [])] } })
    expect(html().querySelector('[data-test=chart-empty]')).not.toBeNull()
    cleanup()
    mountReal(LineChart, { props: { series: [mk('a', 'A', [NaN, 2, 3])] } })
    expect(html().querySelector('[data-test=chart-hover]')!.getAttribute('title')).toBe('10:00 · A -')
    expect(html().innerHTML).not.toContain('NaN')
  })
  it('a series with one point draws a visible dot instead of nothing (#168)', () => {
    mountReal(LineChart, { props: { series: [mk('a', 'A', [5]), mk('b', 'B', [3], { dashed: true })] } })
    const dots = [...html().querySelectorAll('[data-test^=chart-dot-]')]
    expect(dots.map((d) => d.getAttribute('data-test'))).toEqual(['chart-dot-a', 'chart-dot-b'])
    expect(dots.every((d) => d.getAttribute('r') === '4')).toBe(true)
    expect(html().querySelector('[data-test=chart-path-a]')).toBeNull()
  })
})

describe('BarChart', () => {
  it('empty data renders the empty text', () => {
    mountReal(BarChart, { props: { items: [] } })
    expect(html().querySelector('[data-test=chart-empty]')).not.toBeNull()
  })

  it('one bar fills the height; zero values draw no bar but keep their label', () => {
    mountReal(BarChart, { props: { items: [{ label: 'a', value: 9 }, { label: 'b', value: 0 }] } })
    const bars = [...html().querySelectorAll<HTMLElement>('[data-test=chart-bar-item]')]
    expect(bars).toHaveLength(1)
    // the axis (zero and four steps of 3) ends on 12
    expect(bars[0].style.height).toBe('75%')
    expect(html().textContent).toContain('b')
  })

  it('bar heights are proportional: the tallest is 100% of the track, half its value is 50%', () => {
    mountReal(BarChart, { props: { items: [{ label: 'a', value: 8 }, { label: 'b', value: 4 }, { label: 'c', value: 2 }], formatValue: (n: number) => `${n}次` } })
    const bars = [...html().querySelectorAll<HTMLElement>('[data-test=chart-bar-item]')]
    expect(bars.map((b) => b.style.height)).toEqual(['100%', '50%', '25%'])
    expect(bars[1].getAttribute('title')).toBe('b · 4次')
    // The percentage is of the track, which the labels are not part of: they are a row of their own below it.
    const track = html().querySelector<HTMLElement>('[data-test=chart-bar-track]')!
    const labels = html().querySelector<HTMLElement>('[data-test=chart-bar-labels]')!
    expect(bars.every((b) => b.parentElement!.parentElement === track)).toBe(true)
    expect(bars.every((b) => b.parentElement!.classList.contains('h-full') && b.parentElement!.children.length === 1)).toBe(true)
    expect(track.contains(labels)).toBe(false)
    // the plot (axis, grid and track) is one row above the labels
    const plot = track.parentElement!.parentElement!
    expect(plot.classList.contains('flex-1')).toBe(true)
    expect(plot.nextElementSibling).toBe(labels)
    expect([...labels.children].map((l) => l.textContent)).toEqual(['a', 'b', 'c'])
  })

  it('a value axis of round ticks with a dashed grid line each; the tallest bar ends on the top tick or below it', () => {
    mountReal(BarChart, { props: { items: [{ label: '0-100', value: 130 }, { label: '100-200', value: 60 }], formatValue: (n: number) => `${n}次` } })
    // 130 → zero and four steps of 35
    expect([...html().querySelectorAll('[data-test=chart-bar-tick]')].map((e) => e.textContent)).toEqual(['0次', '35次', '70次', '105次', '140次'])
    expect(html().querySelectorAll('[data-test=chart-grid]')).toHaveLength(5)
    const bars = [...html().querySelectorAll<HTMLElement>('[data-test=chart-bar-item]')]
    expect(bars.map((b) => parseFloat(b.style.height).toFixed(2))).toEqual(['92.86', '42.86'])
  })

  it('the ticks have their own formatter: a count axis shows 0.25, not a rounded 0; the gutter is as wide as the widest label', () => {
    mountReal(BarChart, { props: { items: [{ label: 'a', value: 1 }], formatValue: (n: number) => String(Math.round(n)), formatTick: String } })
    expect([...html().querySelectorAll('[data-test=chart-bar-tick]')].map((e) => e.textContent)).toEqual(['0', '0.25', '0.5', '0.75', '1'])
    const narrow = parseInt(html().querySelector<HTMLElement>('[data-test=chart-bar-axis]')!.style.width)
    cleanup()
    mountReal(BarChart, { props: { items: [{ label: 'a', value: 1_400 }], formatValue: (n: number) => `$${n.toLocaleString()}.0000` } })
    const wide = parseInt(html().querySelector<HTMLElement>('[data-test=chart-bar-axis]')!.style.width)
    const longest = Math.max(...[...html().querySelectorAll('[data-test=chart-bar-tick]')].map((e) => e.textContent!.length))
    expect(wide).toBeGreaterThan(narrow)
    expect(wide).toBeGreaterThanOrEqual(longest * 7)
  })

  it('wrap-labels: every label is written whole and may wrap (at its hyphen), never cut and never thinned', () => {
    // five buckets have room (the 320px a box is taken to be before it is measured): every label whole
    const few = Array.from({ length: 5 }, (_, i) => ({ label: `${i}00-${i + 1}00`, value: i + 1 }))
    mountReal(BarChart, { props: { items: few, wrapLabels: true } })
    let labels = [...html().querySelectorAll<HTMLElement>('[data-test=chart-bar-label]')]
    expect(labels.map((l) => l.textContent)).toEqual(few.map((i) => i.label)) // not every nth: all of them
    expect(labels.every((l) => !l.classList.contains('truncate'))).toBe(true)
    // the only place a label may break is before its hyphen: each side is a piece that does not wrap
    const pieces = [...labels[3].querySelectorAll('span')].map((s) => [s.textContent, s.classList.contains('whitespace-nowrap')])
    expect(pieces).toEqual([['300', true], ['-400', true]])
    cleanup()
    // thirty in the same box: still every bar labelled, by its lower end only; the whole range stays the bar's title
    const many = Array.from({ length: 30 }, (_, i) => ({ label: `${i}00-${i + 1}00`, value: i + 1 }))
    mountReal(BarChart, { props: { items: many, wrapLabels: true } })
    labels = [...html().querySelectorAll<HTMLElement>('[data-test=chart-bar-label]')]
    expect(labels.map((l) => l.textContent)).toEqual(many.map((i) => i.label.split('-')[0]))
    expect(html().querySelector<HTMLElement>('[data-test=chart-bar-item]')!.title).toContain('000-100')
  })

  it('many bars: the gap shrinks and only every nth label is written, each still under its bar', () => {
    mountReal(BarChart, { props: { items: Array.from({ length: 5 }, (_, i) => ({ label: `d${i}`, value: i + 1 })) } })
    const wide = html().querySelector<HTMLElement>('[data-test=chart-bar-track]')!.style.gap
    expect(html().querySelectorAll('[data-test=chart-bar-label]')).toHaveLength(5)
    expect([...html().querySelectorAll('[data-test=chart-bar-label]')].every((l) => l.textContent !== '')).toBe(true)
    cleanup()

    mountReal(BarChart, { props: { items: Array.from({ length: 30 }, (_, i) => ({ label: `d${i}`, value: i + 1 })) } })
    const track = html().querySelector<HTMLElement>('[data-test=chart-bar-track]')!
    expect(parseInt(track.style.gap)).toBeLessThan(parseInt(wide))
    expect(html().querySelectorAll('[data-test=chart-bar-item]')).toHaveLength(30)
    const labels = [...html().querySelectorAll('[data-test=chart-bar-label]')].map((l) => l.textContent)
    expect(labels).toHaveLength(30) // one slot per bar
    const written = labels.filter((l) => l !== '')
    expect(written.length).toBeGreaterThan(1)
    expect(written.length).toBeLessThan(10)
    expect(labels[0]).toBe('d0')
    const step = labels.findIndex((l, i) => i > 0 && l !== '')
    expect(labels.every((l, i) => (i % step === 0 ? l === `d${i}` : l === ''))).toBe(true)
  })

  it('has an accessible name without the prop, and no NaN in a tooltip', () => {
    mountReal(BarChart, { props: { items: [{ label: 'a', value: 3 }] } })
    expect(html().querySelector('[data-test=chart-bar]')!.getAttribute('aria-label')).toBe('柱状图')
    cleanup()
    mountReal(BarChart, { props: { items: [{ label: 'a', value: 3 }], ariaLabel: '按模型' } })
    expect(html().querySelector('[data-test=chart-bar]')!.getAttribute('aria-label')).toBe('按模型')
    cleanup()
    mountReal(LineChart, { props: { points: [{ label: 'a', value: NaN }, { label: 'b', value: 2 }], formatValue: (n: number) => `${n.toFixed(1)}次` } })
    expect(html().querySelector('svg')!.getAttribute('aria-label')).toBe('折线图')
    const titles = [...html().querySelectorAll('[data-test=chart-point]')].map((d) => d.getAttribute('title'))
    expect(titles).toEqual(['a · -', 'b · 2.0次'])
    expect(html().innerHTML).not.toContain('NaN')
  })
})

describe('DonutChart colour', () => {
  it('a slice with a colour keeps it whichever slices are present; one without takes its position', () => {
    mountReal(DonutChart, { props: { slices: [{ label: 'a', value: 1, colour: 3 }, { label: 'b', value: 1 }, { label: 'c', value: 1, colour: 8 }] } })
    const arcs = [...html().querySelectorAll('[data-test=chart-arc]')]
    // AIStack chart shades: danger-400, success-400 and the grey ink-400
    expect(arcs[0].getAttribute('class')).toContain('stroke-danger-400')
    expect(arcs[1].getAttribute('class')).toContain('stroke-success-400')
    expect(arcs[2].getAttribute('class')).toContain('stroke-ink-400')
  })
})

describe('DonutChart selectable', () => {
  it('each legend row is a button that names its slice; a plain donut has none', () => {
    const onSelect = vi.fn()
    mountReal(DonutChart, { props: { slices: [{ label: 'a', value: 1 }, { label: 'b', value: 3 }], selectable: true, onSelect } })
    const rows = [...html().querySelectorAll<HTMLButtonElement>('[data-test=chart-legend-item]')]
    expect(rows).toHaveLength(2)
    rows[1].click()
    expect(onSelect).toHaveBeenCalledWith(1)
    cleanup()
    mountReal(DonutChart, { props: { slices: [{ label: 'a', value: 1 }] } })
    expect(html().querySelector('[data-test=chart-legend-item]')).toBeNull()
    expect(html().querySelector('[data-test=chart-legend] button')).toBeNull()
  })
})

describe('DonutChart', () => {
  it('empty or all-zero data renders the empty text', () => {
    mountReal(DonutChart, { props: { slices: [{ label: 'a', value: 0 }] } })
    expect(html().querySelector('[data-test=chart-empty]')).not.toBeNull()
    expect(html().querySelector('[data-test=chart-arc]')).toBeNull()
  })

  it('one slice is one full arc with 100 %', () => {
    mountReal(DonutChart, { props: { slices: [{ label: 'gpt', value: 7 }] } })
    expect(html().querySelectorAll('[data-test=chart-arc]')).toHaveLength(1)
    expect(html().querySelector('[data-test=chart-legend]')!.textContent).toContain('100%')
  })

  it('several slices: an arc each (zero ones skipped) and a legend row each with its share', () => {
    mountReal(DonutChart, { props: { slices: [{ label: 'a', value: 1 }, { label: 'b', value: 3 }, { label: 'c', value: 0 }] } })
    expect(html().querySelectorAll('[data-test=chart-arc]')).toHaveLength(2)
    const rows = [...html().querySelectorAll('[data-test=chart-legend] li')].map((l) => l.textContent)
    expect(rows).toHaveLength(3)
    expect(rows[0]).toContain('25%')
    expect(rows[1]).toContain('75%')
  })
})
