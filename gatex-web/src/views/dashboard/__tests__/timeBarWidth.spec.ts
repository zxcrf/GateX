import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import type { BarBucket } from '@/api/dashboardAdmin'
import TimeBar from '../parts/TimeBar.vue'

// jsdom lays nothing out: a ResizeObserver that reports the bar `width` pixels wide, as the browser would.
function stubWidth(width: number) {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(private cb: (entries: Array<{ contentRect: { width: number } }>) => void) {}
      observe() {
        this.cb([{ contentRect: { width } }])
      }
      unobserve() {}
      disconnect() {}
    }
  )
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const minutes = (n: number): BarBucket[] => Array.from({ length: n }, (_, i) => ({ start: `2026-11-20 09:${String(i).padStart(2, '0')}`, requests: 1, errors: 0, ttft_ms: 300, ttft_samples: 1 }))
const cells = () => [...document.querySelectorAll('[data-test=time-bar-cell]')]
const bar = () => document.querySelector('[data-test=time-bar]')!

describe('时间条: as many cells as the bar has room for', () => {
  it('an hour by the minute in a 59px column: cells of at least 2px (3 minutes each), without gaps, every request counted', async () => {
    stubWidth(59)
    mountReal(TimeBar, { props: { buckets: minutes(60) } })
    await nextTick()
    expect(cells()).toHaveLength(20)
    expect(cells()[0].getAttribute('title')).toContain('2026-11-20 09:00 ~ 2026-11-20 09:02')
    expect(bar().classList.contains('gap-0')).toBe(true)
  })

  it('room for every bucket: a cell each, with gaps while each is 4px or more', async () => {
    stubWidth(240)
    mountReal(TimeBar, { props: { buckets: minutes(60) } })
    await nextTick()
    expect(cells()).toHaveLength(60)
    expect(bar().classList.contains('gap-px')).toBe(true)
  })

  it('a day by the minute in the drawer: at most 180 cells', async () => {
    stubWidth(860)
    const day = Array.from({ length: 1440 }, (_, i) => ({ start: `m${i}`, requests: 1, errors: 0, ttft_ms: 300, ttft_samples: 1 }))
    mountReal(TimeBar, { props: { buckets: day, tall: true } })
    await nextTick()
    expect(cells()).toHaveLength(180)
  })
})
