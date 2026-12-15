import { describe, expect, it } from 'vitest'
import { squarify } from '../treemap'

describe('squarify', () => {
  it('fills the box: every area is its share, no block overlaps or leaves it', () => {
    const items = [6, 6, 4, 3, 2, 2, 1].map((value, i) => ({ key: `k${i}`, value }))
    const rects = squarify(items, 0, 0, 600, 400)
    expect(rects).toHaveLength(7)
    const total = 24
    for (const r of rects) {
      const v = items.find((i) => i.key === r.key)!.value
      expect(r.w * r.h).toBeCloseTo((v / total) * 600 * 400, 6)
      expect(r.x).toBeGreaterThanOrEqual(-1e-9)
      expect(r.y).toBeGreaterThanOrEqual(-1e-9)
      expect(r.x + r.w).toBeLessThanOrEqual(600 + 1e-9)
      expect(r.y + r.h).toBeLessThanOrEqual(400 + 1e-9)
    }
    for (const a of rects)
      for (const b of rects) {
        if (a === b) continue
        const overlap = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x) > 1e-6 && Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y) > 1e-6
        expect(overlap, `${a.key} ${b.key}`).toBe(false)
      }
  })

  it('keeps blocks near square, and drops empty items', () => {
    const rects = squarify([{ key: 'a', value: 1 }, { key: 'b', value: 1 }, { key: 'c', value: 1 }, { key: 'd', value: 1 }, { key: 'z', value: 0 }], 0, 0, 100, 100)
    expect(rects.map((r) => r.key).sort()).toEqual(['a', 'b', 'c', 'd'])
    for (const r of rects) expect(Math.max(r.w / r.h, r.h / r.w)).toBeLessThan(1.01)
    expect(squarify([], 0, 0, 10, 10)).toEqual([])
    expect(squarify([{ key: 'a', value: 1 }], 0, 0, 0, 10)).toEqual([])
  })
})
