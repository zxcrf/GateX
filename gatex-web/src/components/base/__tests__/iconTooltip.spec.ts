import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { parse, type Declaration, type Rule } from 'postcss'
import { h } from 'vue'
import GxButton from '../GxButton.vue'
import { resetIconTooltips } from '../internal/iconTooltip'
import { $, cleanup, mountReal } from './real'

const over = (el: Element) => el.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
const overAt = (el: Element, x: number, y: number) => el.dispatchEvent(new MouseEvent('pointerover', { bubbles: true, clientX: x, clientY: y }))
const out = (el: Element, to: Element | null = document.body) => el.dispatchEvent(new MouseEvent('pointerout', { bubbles: true, relatedTarget: to }))
const bubble = () => $('[data-test=icon-tooltip]')
const shown = () => !!bubble() && !bubble()!.hidden
const css = parse(readFileSync(join(__dirname, '..', '..', '..', 'styles', 'components.css'), 'utf8'))

function declarations(selector: string) {
  const rule = css.nodes.find((node): node is Rule => node.type === 'rule' && node.selector === selector)
  return Object.fromEntries(rule?.nodes.filter((node): node is Declaration => node.type === 'decl').map((node) => [node.prop, node.value]) ?? [])
}

function visible(el: HTMLElement) {
  vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({
    top: 50, bottom: 70, left: 100, right: 120, width: 20, height: 20, x: 100, y: 50, toJSON: () => ({})
  })
  vi.spyOn(el, 'getClientRects').mockReturnValue({ length: 1 } as DOMRectList)
}

function hidden(el: HTMLElement) {
  vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({
    top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({})
  })
  vi.spyOn(el, 'getClientRects').mockReturnValue({ length: 0 } as DOMRectList)
}

function iconButton(attrs: Record<string, unknown>) {
  mountReal(GxButton, { props: { variant: 'text', size: 'sm' }, attrs, slots: { icon: () => h('i', { class: 'ic' }) } })
  const button = $('button')!
  visible(button)
  return button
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

  it('does not show a trigger that is hidden and renamed during the show delay', () => {
    const b = iconButton({ 'aria-label': '收起侧栏' })
    over(b)
    hidden(b)
    b.classList.add('md:hidden')
    b.setAttribute('aria-label', '展开侧栏')
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(false)
  })

  it('hides a shown trigger when it is hidden and renamed, instead of placing its new text at a zero rect', async () => {
    const b = iconButton({ 'aria-label': '收起侧栏' })
    over(b)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    hidden(b)
    b.classList.add('md:hidden')
    b.setAttribute('aria-label', '展开侧栏')
    await Promise.resolve()
    expect(shown()).toBe(false)
  })

  it('still positions a visible trigger from its rendered rect', () => {
    const b = iconButton({ 'aria-label': '收起侧栏' })
    over(b)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    expect(bubble()!.style.left).toBe('110px')
    expect(bubble()!.style.top).toBe('38px')
  })

  it('follows the pointer (a treemap block) above the cursor, and re-anchors as it moves; keyboard keeps the centred one', () => {
    const b = iconButton({ 'aria-label': '跟随' })
    document.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, clientX: 200, clientY: 100 }))
    overAt(b, 200, 100)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    // jsdom 无布局(w/h = 0):气泡在光标正上方 12px 居中
    expect(bubble()!.style.left).toBe('200px')
    expect(bubble()!.style.top).toBe('88px')
    expect(bubble()!.dataset.placement).toBe('top')
    // 指针移动,气泡跟着走
    document.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, clientX: 160, clientY: 80 }))
    expect(bubble()!.style.left).toBe('160px')
    expect(bubble()!.style.top).toBe('68px')
  })

  it('data-gx-tooltip on any element (e.g. the collapsed-sidebar logo) shows it, and out hides it', () => {
    mountReal({ template: '<a href="/" data-gx-tooltip="展开侧栏" aria-label="AIStack">logo</a>' })
    const a = $('a')!
    visible(a)
    over(a)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(true)
    expect(bubble()!.textContent).toBe('展开侧栏')
    out(a)
    vi.advanceTimersByTime(100)
    expect(shown()).toBe(false)
  })

  it('keeps its arrow out of the content flow and flips it below, independently of Reka arrows', () => {
    expect(declarations('.gx-icon-tooltip .gx-tooltip-arrow')).toMatchObject({
      position: 'absolute',
      top: '100%',
      left: 'var(--gx-tooltip-arrow-x, 50%)',
      'margin-left': '-8px'
    })
    const bottom = declarations(".gx-icon-tooltip[data-placement='bottom'] .gx-tooltip-arrow")
    expect(bottom).toMatchObject({ top: 'auto', bottom: '100%' })
    expect(bottom['clip-path']).toContain('M 0 8')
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
