/**
 * A squarified treemap (Bruls, Huizing, van Wijk): the items, largest first, laid out in rows along the shorter side of
 * the free area so the blocks stay close to squares. Pure geometry in the caller's units; values ≤ 0 get no block.
 */
export interface TreemapItem {
  key: string
  value: number
}
export interface TreemapRect {
  key: string
  x: number
  y: number
  w: number
  h: number
}

/** The worst aspect ratio of a row of areas laid along a side of length `side`. */
function worst(row: number[], side: number): number {
  const total = row.reduce((s, v) => s + v, 0)
  if (total <= 0 || side <= 0) return Infinity
  const max = Math.max(...row)
  const min = Math.min(...row)
  const s2 = side * side
  const t2 = total * total
  return Math.max((s2 * max) / t2, t2 / (s2 * min))
}

export function squarify(items: TreemapItem[], x: number, y: number, w: number, h: number): TreemapRect[] {
  const list = items.filter((i) => i.value > 0).sort((a, b) => b.value - a.value || a.key.localeCompare(b.key))
  const total = list.reduce((s, i) => s + i.value, 0)
  if (!list.length || w <= 0 || h <= 0) return []
  const scale = (w * h) / total
  const areas = list.map((i) => i.value * scale)
  const out: TreemapRect[] = []
  let rx = x
  let ry = y
  let rw = w
  let rh = h
  let i = 0
  while (i < list.length) {
    const side = Math.min(rw, rh)
    const row: number[] = [areas[i]]
    let j = i + 1
    while (j < list.length && worst([...row, areas[j]], side) <= worst(row, side)) row.push(areas[j++])
    const sum = row.reduce((s, v) => s + v, 0)
    if (rw >= rh) {
      // A column on the left, as tall as the free area.
      const cw = j === list.length ? rw : sum / rh
      let cy = ry
      row.forEach((a, k) => {
        const ch = k === row.length - 1 ? ry + rh - cy : a / cw
        out.push({ key: list[i + k].key, x: rx, y: cy, w: cw, h: ch })
        cy += ch
      })
      rx += cw
      rw -= cw
    } else {
      // A row on top, as wide as the free area.
      const ch = j === list.length ? rh : sum / rw
      let cx = rx
      row.forEach((a, k) => {
        const cw = k === row.length - 1 ? rx + rw - cx : a / ch
        out.push({ key: list[i + k].key, x: cx, y: ry, w: cw, h: ch })
        cx += cw
      })
      ry += ch
      rh -= ch
    }
    i = j
  }
  return out
}
