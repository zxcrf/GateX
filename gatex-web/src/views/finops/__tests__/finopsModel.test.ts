import { describe, expect, it } from 'vitest'
import { buildFinOpsReport, DEMO_ASSUMPTIONS, lastMonth, monthOf, percentile } from '../finopsModel'

const NOW = new Date(2026, 11, 12) // 2026-12-12: the bill is November's
const close = (a: number, b: number, eps = 1e-6) => expect(Math.abs(a - b)).toBeLessThan(eps)

describe('lastMonth', () => {
  it('is the calendar month before the one of `now`, across a year end', () => {
    expect(lastMonth(NOW)).toEqual({ year: 2026, month: 11, days: 30, label: '2026-11', start: '2026-11-01', end: '2026-11-30' })
    expect(lastMonth(new Date(2027, 0, 5))).toMatchObject({ year: 2026, month: 12, days: 31, end: '2026-12-31' })
    expect(monthOf(2028, 2).days).toBe(29)
  })
})

describe('percentile', () => {
  it('interpolates between ranks', () => {
    expect(percentile([1, 2, 3, 4, 5], 0.5)).toBe(3)
    expect(percentile([0, 10], 0.95)).toBeCloseTo(9.5)
    expect(percentile([], 0.5)).toBe(0)
  })
})

describe('buildFinOpsReport (12 × 8 RTX 6000D, ~35% utilisation)', () => {
  const r = buildFinOpsReport(NOW)
  const a = DEMO_ASSUMPTIONS

  it('is deterministic: the same month gives the same figures', () => {
    expect(JSON.stringify(buildFinOpsReport(NOW))).toEqual(JSON.stringify(r))
  })

  it('bills last month for the whole fleet; the items add up to the total', () => {
    expect(r.month.label).toBe('2026-11')
    expect(r.prevMonth.label).toBe('2026-10')
    expect(r.bill.items.map((i) => i.key)).toEqual(['depreciation', 'electricity', 'colocation', 'maintenance', 'bandwidth'])
    close(r.bill.items.reduce((s, i) => s + i.amount, 0), r.bill.total)
    expect(r.bill.gpuHours).toBe(a.nodes * a.gpusPerNode * 30 * 24)
    close(r.bill.costPerGpuHour, r.bill.total / r.bill.gpuHours)
    // depreciation dominates owned hardware: straight line over the assumed life
    close(r.bill.items[0].amount, (a.nodes * a.serverPrice) / a.depreciationMonths)
    expect(r.bill.items[0].amount / r.bill.total).toBeGreaterThan(0.5)
  })

  it('runs the fleet at 30–40% on average, with peaks well below full', () => {
    expect(r.util.avg).toBeGreaterThan(0.3)
    expect(r.util.avg).toBeLessThan(0.4)
    close(r.util.avg, a.targetUtil, 0.002)
    expect(r.util.prevAvg).toBeLessThan(r.util.avg)
    expect(r.util.p95).toBeLessThan(0.7)
    expect(r.util.offPeakAvg).toBeLessThan(r.util.avg)
    expect(r.util.daily).toHaveLength(30)
    expect(r.util.heatmap).toHaveLength(7)
    for (const row of r.util.heatmap) {
      expect(row).toHaveLength(24)
      for (const v of row) {
        expect(v).toBeGreaterThan(0)
        expect(v).toBeLessThan(1)
      }
    }
    // busy days, quiet nights: the 3 p.m. of a weekday is far above its 4 a.m.
    expect(r.util.heatmap[2][15]).toBeGreaterThan(2 * r.util.heatmap[2][4])
    expect(r.nodes).toHaveLength(a.nodes)
    expect(r.util.busiest.avg).toBeGreaterThan(r.util.idlest.avg)
  })

  it('splits the bill into useful and idle by utilisation', () => {
    close(r.bill.effectiveCost + r.bill.idleCost, r.bill.total)
    close(r.bill.idleCost / r.bill.total, 1 - r.util.avg)
    close(r.nodes.reduce((s, n) => s + n.cost, 0), r.bill.total)
  })

  it('the capacity advice adds up to what the plan frees, and the node roles match the plan', () => {
    const capacity = r.advice.filter((x) => x.kind === 'capacity').reduce((s, x) => s + (x.monthly ?? 0), 0)
    close(capacity, r.plan.releasedValue, 1e-3)
    const { before, after } = r.plan
    expect(before.peakNodes).toBe(a.nodes)
    expect(after.peakNodes).toBeLessThan(before.peakNodes)
    expect(after.offPeakNodes).toBeLessThanOrEqual(after.peakNodes)
    expect(after.costPerMTokens).toBeLessThan(before.costPerMTokens)
    expect(after.avgUtil).toBeGreaterThan(before.avgUtil)
    expect(r.plan.releasedGpuHours).toBe(before.apiGpuHours - after.apiGpuHours)
    const count = (role: string) => r.nodes.filter((n) => n.role === role).length
    expect(count('always')).toBe(after.offPeakNodes)
    expect(count('tidal')).toBe(after.peakNodes - after.offPeakNodes)
    expect(count('release')).toBe(a.nodes - after.peakNodes)
    // the busiest machines stay on
    expect(r.nodes.find((n) => n.name === r.util.busiest.name)!.role).toBe('always')
  })

  it('every advice has its kind, and a monthly figure only where it is money', () => {
    expect(r.advice.map((x) => x.key)).toEqual(['rightsize', 'engine', 'tidal', 'powerCap', 'showback', 'deferCapex'])
    for (const ad of r.advice) {
      if (ad.kind === 'capacity' || ad.kind === 'cash') expect(ad.monthly).toBeGreaterThan(0)
      else expect(ad.monthly).toBeNull()
    }
  })
})
