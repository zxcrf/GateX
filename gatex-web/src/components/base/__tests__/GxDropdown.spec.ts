import { afterEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { parse, type AtRule, type Declaration, type Rule } from 'postcss'
import { mount } from '@vue/test-utils'
import GxDropdown from '../GxDropdown.vue'

const items = [
  { key: 'a', label: '甲' },
  { key: 'b', label: '乙', disabled: true },
  { key: 'c', label: '丙' }
]

const mountDropdown = () =>
  mount(GxDropdown, {
    props: { items },
    slots: { trigger: '<button class="trg">open</button>' },
    attachTo: document.body
  })

const source = readFileSync(join(__dirname, '..', 'GxDropdown.vue'), 'utf8')
const css = parse(/<style>([\s\S]*?)<\/style>/.exec(source)![1])

function declarations(selector: string, media?: string) {
  let rule: Rule | undefined
  css.walkRules((node) => {
    const matches = node.selectors.includes(selector)
    const parent = node.parent
    const inMedia = parent?.type === 'atrule' && (parent as AtRule).name === 'media' && (parent as AtRule).params === media
    if (matches && (media ? inMedia : parent?.type === 'root')) rule = node
  })
  return Object.fromEntries(rule?.nodes.filter((node): node is Declaration => node.type === 'decl').map((node) => [node.prop, node.value]) ?? [])
}

afterEach(() => vi.restoreAllMocks())

describe('GxDropdown', () => {
  it('opens on trigger click and closes on second click', async () => {
    const w = mountDropdown()
    expect(w.find('[role="menu"]').exists()).toBe(false)
    await w.find('.trg').trigger('click')
    expect(w.find('[role="menu"]').exists()).toBe(true)
    expect(w.findAll('[role="menuitem"]')).toHaveLength(3)
    await w.find('.trg').trigger('click')
    expect(w.find('[role="menu"]').exists()).toBe(false)
    w.unmount()
  })

  it('opens with ArrowDown on the trigger and navigates items skipping disabled ones', async () => {
    const w = mountDropdown()
    await w.find('.trg').trigger('keydown', { key: 'ArrowDown' })
    const menu = w.find('[role="menu"]')
    expect(menu.exists()).toBe(true)
    await menu.trigger('keydown', { key: 'ArrowDown' })
    const els = w.findAll('[role="menuitem"]')
    expect(document.activeElement).toBe(els[0].element)
    await menu.trigger('keydown', { key: 'ArrowDown' })
    expect(document.activeElement).toBe(els[2].element)
    await menu.trigger('keydown', { key: 'ArrowUp' })
    expect(document.activeElement).toBe(els[0].element)
    w.unmount()
  })

  it('keeps ARIA on the real trigger element', async () => {
    const w = mountDropdown()
    const trg = w.find('.trg')
    expect(trg.attributes('aria-haspopup')).toBe('menu')
    expect(trg.attributes('aria-expanded')).toBe('false')
    await trg.trigger('click')
    expect(trg.attributes('aria-expanded')).toBe('true')
    w.unmount()
  })

  it('Tab closes the menu and returns focus to the trigger', async () => {
    const w = mountDropdown()
    await w.find('.trg').trigger('click')
    await w.find('[role="menu"]').trigger('keydown', { key: 'Tab' })
    expect(w.find('[role="menu"]').exists()).toBe(false)
    expect(document.activeElement).toBe(w.find('.trg').element)
    w.unmount()
  })

  it('closes on Escape', async () => {
    const w = mountDropdown()
    await w.find('.trg').trigger('click')
    await w.find('[role="menu"]').trigger('keydown', { key: 'Escape' })
    expect(w.find('[role="menu"]').exists()).toBe(false)
    w.unmount()
  })

  it('closes on outside click', async () => {
    const w = mountDropdown()
    await w.find('.trg').trigger('click')
    expect(w.find('[role="menu"]').exists()).toBe(true)
    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await w.vm.$nextTick()
    expect(w.find('[role="menu"]').exists()).toBe(false)
    w.unmount()
  })

  it('emits select with the item key and closes', async () => {
    const w = mountDropdown()
    await w.find('.trg').trigger('click')
    await w.findAll('[role="menuitem"]')[2].trigger('click')
    expect(w.emitted('select')).toEqual([['c']])
    expect(w.find('[role="menu"]').exists()).toBe(false)
    w.unmount()
  })

  it.each([
    { placement: 'bottom', origin: 'center top', top: 100, bottom: 120 },
    { placement: 'top', origin: 'center bottom', top: 700, bottom: 720 }
  ])('marks $placement placement and its $origin transform origin', async ({ placement, origin, top, bottom }) => {
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(100)
    const w = mountDropdown()
    const trigger = w.find('.trg').element.parentElement as HTMLElement
    vi.spyOn(trigger, 'getBoundingClientRect').mockReturnValue({
      top, bottom, left: 100, right: 120, width: 20, height: 20, x: 100, y: top, toJSON: () => ({})
    })
    await w.find('.trg').trigger('click')
    const menu = w.find('[role="menu"]')
    expect(menu.attributes('data-placement')).toBe(placement)
    expect((menu.element as HTMLElement).style.transformOrigin).toBe(origin)
    w.unmount()
  })

  it('uses directional composited motion and disables it for reduced motion', () => {
    const easing = 'cubic-bezier(0.16, 1, 0.3, 1)'
    expect(declarations('.gx-dropdown-enter-active')).toMatchObject({
      transition: `opacity 140ms ${easing}, transform 140ms ${easing}`
    })
    expect(declarations('.gx-dropdown-leave-active')).toMatchObject({
      transition: `opacity 100ms ${easing}, transform 100ms ${easing}`
    })
    expect(declarations('.gx-dropdown-enter-from')).toMatchObject({ opacity: '0', transform: 'translateY(-4px) scale(0.98)' })
    expect(declarations('.gx-dropdown-leave-to')).toMatchObject({ opacity: '0', transform: 'translateY(-4px) scale(0.98)' })
    expect(declarations(".gx-dropdown-enter-from[data-placement='top']")).toMatchObject({ transform: 'translateY(4px) scale(0.98)' })
    expect(declarations(".gx-dropdown-leave-to[data-placement='top']")).toMatchObject({ transform: 'translateY(4px) scale(0.98)' })
    expect(declarations('.gx-dropdown-enter-active', '(prefers-reduced-motion: reduce)')).toMatchObject({ transition: 'none' })
    expect(declarations('.gx-dropdown-leave-active', '(prefers-reduced-motion: reduce)')).toMatchObject({ transition: 'none' })
  })
})
