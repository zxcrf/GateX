import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { h } from 'vue'
import GxButton from '../GxButton.vue'
import { resetIconTooltips } from '../internal/iconTooltip'
import { $, cleanup, mountReal } from './real'

const over = (el: Element) => el.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
const out = (el: Element, to: Element | null = document.body) => el.dispatchEvent(new MouseEvent('pointerout', { bubbles: true, relatedTarget: to }))
const bubble = () => $('[data-test=icon-tooltip]')
const shown = () => !!bubble() && !bubble()!.hidden

function iconButton(attrs: Record<string, unknown>) {
  mountReal(GxButton, { props: { variant: 'text', size: 'sm' }, attrs, slots: { icon: () => h('i', { class: 'ic' }) } })
  return $('button')!
}

describe('icon-only buttons show the antd tooltip', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => {
    resetIconTooltips()
    vi.useRealTimers()
    cleanup()
  })

  it('shows the title above the button after 100 ms, without the native title meanwhile; puts it back on leave', () => {
    const b = iconButton({ title: '编辑', 'aria-label': '编辑' })
    over(b.querySelector('.ic')!)
    expect(b.hasAttribute('title')).toBe(false)
    expect(shown()).toBe(false)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    expect(bubble()!.textContent).toBe('编辑')
    expect(bubble()!.getAttribute('role')).toBe('tooltip')
    out(b)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(false)
    expect(b.getAttribute('title')).toBe('编辑')
  })

  it('falls back to aria-label; a disabled button shows it too; title (a reason) wins over aria-label', () => {
    const b = iconButton({ 'aria-label': '复制', disabled: true })
    over(b)
    vi.advanceTimersByTime(100)
    expect(bubble()!.textContent).toBe('复制')
    resetIconTooltips()
    cleanup()
    const c = iconButton({ 'aria-label': '停用（不能操作自己）', title: '不能操作自己' })
    over(c)
    vi.advanceTimersByTime(100)
    expect(bubble()!.textContent).toBe('不能操作自己')
  })

  it('keeps the accessible name while the title is parked', () => {
    const b = iconButton({ title: '刷新' })
    over(b)
    expect(b.getAttribute('aria-label')).toBe('刷新')
    out(b)
    expect(b.hasAttribute('aria-label')).toBe(false)
    expect(b.getAttribute('title')).toBe('刷新')
  })

  it('no bubble while the button has its popup open, nor for a labelled button', () => {
    const b = iconButton({ title: '更多', 'aria-haspopup': 'menu', 'aria-expanded': 'true' })
    over(b)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(false)
    cleanup()
    mountReal(GxButton, { attrs: { title: '保存' }, slots: { default: '保存' } })
    over($('button')!)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(false)
  })

  it('a disclosure toggle with aria-expanded (no aria-haspopup) keeps its tooltip', () => {
    const b = iconButton({ 'aria-label': '收起侧栏', 'aria-expanded': 'true' })
    over(b)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    expect(bubble()!.textContent).toBe('收起侧栏')
  })

  it('data-gx-tooltip on any element (e.g. the collapsed-sidebar logo) shows it, and out hides it', () => {
    mountReal({ template: '<a href="/" data-gx-tooltip="展开侧栏" aria-label="AIStack">logo</a>' })
    const a = $('a')!
    over(a)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    expect(bubble()!.textContent).toBe('展开侧栏')
    out(a)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(false)
  })

  it('Escape hides it at once', () => {
    const b = iconButton({ title: '删除' })
    over(b)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(shown()).toBe(false)
    expect(b.getAttribute('title')).toBe('删除')
  })
})
