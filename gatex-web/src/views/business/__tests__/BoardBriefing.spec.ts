/**
 * 本期数据事实速览 · 单行轮播 (docs/gatex/design/business-token-board.md §6.2, Issue #155): the facts keep the KPI cards in the
 * first screen — one line by default, one fact at a time, 上一条 / 下一条, 暂停, 展开全部 — and a fact never turns away
 * while it is being read: hover, focus inside, the pause switch and prefers-reduced-motion all stop it (WCAG 2.2.2).
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { $, $$, cleanup, mountReal } from '@/components/base/__tests__/real'
import BoardBriefing from '../parts/BoardBriefing.vue'

const LINES = ['第一条事实。', '第二条事实。', '第三条事实。', '第四条事实。', '第五条事实。']

/** The test setup answers `prefers-reduced-motion: reduce` with `matches: true`; a turning strip needs it false. */
function motion(reduced: boolean): void {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: (query: string) => ({ matches: reduced, media: query, onchange: null, addEventListener: () => {}, removeEventListener: () => {}, addListener: () => {}, removeListener: () => {}, dispatchEvent: () => false })
  })
}

const mount = (lines: string[] = LINES) => mountReal(BoardBriefing, { props: { lines } })
const text = (sel: string): string => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const index = (): string => text('[data-test=brief-index]')

beforeEach(() => {
  motion(false)
  vi.useFakeTimers()
})
afterEach(() => {
  vi.useRealTimers()
  cleanup()
})

describe('本期数据事实速览 · 默认单行', () => {
  it('只画标签、当前一条事实与 1 / N 序号，不展开完整列表', () => {
    mount()
    expect(text('[data-test=board-briefing]')).toContain('本期数据事实速览')
    expect(text('[data-test=brief-line]')).toBe('第一条事实。')
    expect(index()).toBe('1 / 5')
    expect($('[data-test=brief-lines]')).toBeNull()
  })

  it('只有一条事实时静态展示，没有序号、切条与展开按钮', () => {
    mount(['当前范围与周期内暂无调用记录。'])
    expect(text('[data-test=brief-line]')).toBe('当前范围与周期内暂无调用记录。')
    expect($('[data-test=brief-index]')).toBeNull()
    expect($('[data-test=brief-prev]')).toBeNull()
    expect($('[data-test=brief-next]')).toBeNull()
    expect($('[data-test=brief-pause]')).toBeNull()
    expect($('[data-test=brief-toggle]')).toBeNull()
  })
})

describe('本期数据事实速览 · 单行轮播 (§155)', () => {
  it('每 5 秒换下一条事实，走到底再回到第一条', async () => {
    const w = mount()
    await vi.advanceTimersByTimeAsync(5000)
    await nextTick()
    expect(index()).toBe('2 / 5')
    expect(text('[data-test=brief-line]')).toBe('第二条事实。')
    await vi.advanceTimersByTimeAsync(20_000)
    await nextTick()
    expect(index()).toBe('1 / 5')
    w.unmount()
  })

  it('上一条 / 下一条手动切换，并在两端回绕', async () => {
    mount()
    $<HTMLElement>('[data-test=brief-prev]')!.click()
    await nextTick()
    expect(index()).toBe('5 / 5')
    $<HTMLElement>('[data-test=brief-next]')!.click()
    await nextTick()
    expect(index()).toBe('1 / 5')
  })

  it('hover 暂停轮播，移开后继续', async () => {
    const w = mount()
    await w.get('[data-test=board-briefing]').trigger('mouseenter')
    await vi.advanceTimersByTimeAsync(15_000)
    await nextTick()
    expect(index()).toBe('1 / 5')
    await w.get('[data-test=board-briefing]').trigger('mouseleave')
    await vi.advanceTimersByTimeAsync(5000)
    await nextTick()
    expect(index()).toBe('2 / 5')
    w.unmount()
  })

  it('焦点在条内时暂停轮播，焦点离开后继续', async () => {
    const w = mount()
    await w.get('[data-test=board-briefing]').trigger('focusin')
    await vi.advanceTimersByTimeAsync(15_000)
    await nextTick()
    expect(index()).toBe('1 / 5')
    await w.get('[data-test=board-briefing]').trigger('focusout')
    await vi.advanceTimersByTimeAsync(5000)
    await nextTick()
    expect(index()).toBe('2 / 5')
    w.unmount()
  })

  it('暂停开关停住轮播，继续后恢复', async () => {
    mount()
    $<HTMLElement>('[data-test=brief-pause]')!.click()
    await nextTick()
    expect($('[data-test=brief-pause]')!.getAttribute('aria-label')).toBe('继续轮播')
    await vi.advanceTimersByTimeAsync(15_000)
    await nextTick()
    expect(index()).toBe('1 / 5')
    $<HTMLElement>('[data-test=brief-pause]')!.click()
    await nextTick()
    expect($('[data-test=brief-pause]')!.getAttribute('aria-label')).toBe('暂停轮播')
  })
})

describe('本期数据事实速览 · 展开全部', () => {
  it('展开后是完整有序列表（切条与序号收起），再次点击收回单行', async () => {
    mount()
    $<HTMLElement>('[data-test=brief-toggle]')!.click()
    await nextTick()
    const items = $$('[data-test=brief-lines] li')
    expect(items.length).toBe(5)
    expect(items[0].textContent).toContain('1.')
    expect(items[4].textContent).toContain('第五条事实。')
    expect($('[data-test=brief-index]')).toBeNull()
    expect($('[data-test=brief-next]')).toBeNull()
    expect(text('[data-test=brief-toggle]')).toBe('收起')

    $<HTMLElement>('[data-test=brief-toggle]')!.click()
    await nextTick()
    expect($('[data-test=brief-lines]')).toBeNull()
    expect(text('[data-test=brief-line]')).toBe('第一条事实。')
  })
})

describe('本期数据事实速览 · prefers-reduced-motion', () => {
  it('减弱动效时不自动轮播，静态展示第一条，仍可手动切换与展开', async () => {
    motion(true)
    mount()
    expect($('[data-test=brief-pause]')).toBeNull()
    await vi.advanceTimersByTimeAsync(20_000)
    await nextTick()
    expect(index()).toBe('1 / 5')

    $<HTMLElement>('[data-test=brief-next]')!.click()
    await nextTick()
    expect(index()).toBe('2 / 5')

    $<HTMLElement>('[data-test=brief-toggle]')!.click()
    await nextTick()
    expect($$('[data-test=brief-lines] li').length).toBe(5)
  })
})
