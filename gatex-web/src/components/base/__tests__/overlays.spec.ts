import { afterEach, describe, expect, it } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import GxDrawer from '../GxDrawer.vue'
import GxModal from '../GxModal.vue'
import GxSelect from '../GxSelect.vue'
import GxDropdown from '../GxDropdown.vue'
import GxDateRangePicker from '../GxDateRangePicker.vue'
import GxTooltip from '../GxTooltip.vue'
import { getOverlayDepth, getScrollLockCount } from '../internal/overlayStack'
import { $, $$, cleanup, esc, flush, mountReal } from './real'

const state = { drawer: ref(false), modal: ref(false), tooltipTrigger: ref<'hover' | 'click'>('click') }

const Host = defineComponent({
  setup() {
    return () =>
      h('div', [
        h(
          GxDrawer,
          { show: state.drawer.value, title: 'drawer', onClose: () => (state.drawer.value = false) },
          {
            default: () => [
              h(GxSelect, { modelValue: 'a', options: [{ value: 'a', label: 'A' }, { value: 'b', label: 'B' }] }),
              h(
                GxDropdown,
                { items: [{ key: 'x', label: 'X' }] },
                { trigger: () => h('button', { class: 'dd-trigger' }, 'dd') }
              ),
              h(
                GxTooltip,
                { trigger: state.tooltipTrigger.value, content: 'drawer tip', 'data-test': 'drawer-tip' },
                { trigger: () => h('button', { class: 'tip-trigger' }, 'tip') }
              ),
              h('button', { class: 'open-modal', onClick: () => (state.modal.value = true) }, 'modal')
            ]
          }
        ),
        h(
          GxModal,
          { show: state.modal.value, title: 'modal', onClose: () => (state.modal.value = false) },
          { default: () => h(GxDateRangePicker, { startDate: '', endDate: '' }) }
        )
      ])
  }
})

const drawerOpen = () => !!$('.drawer-panel')
const modalOpen = () => !!$('.modal-content')

describe('overlay stack (real Teleport)', () => {
  afterEach(() => {
    cleanup()
    state.drawer.value = false
    state.modal.value = false
    state.tooltipTrigger.value = 'click'
  })

  it('Esc inside a Select opened from a drawer closes only the select', async () => {
    state.drawer.value = true
    const w = mountReal(Host)
    await flush()
    $('.select-trigger')!.click()
    await flush()
    expect($('.select-dropdown-portal')).not.toBeNull()
    esc($('.select-dropdown-portal')!)
    await flush()
    expect($('.select-dropdown-portal')).toBeNull()
    expect(drawerOpen()).toBe(true)
    esc()
    await flush()
    expect(drawerOpen()).toBe(false)
    w.unmount()
  })

  it('Esc inside a Dropdown opened from a drawer closes only the dropdown', async () => {
    state.drawer.value = true
    const w = mountReal(Host)
    await flush()
    $('.dd-trigger')!.click()
    await flush()
    expect($('[role="menu"]')).not.toBeNull()
    // the menu is inside the drawer's aria-modal panel, where screen readers look
    expect($('[role="menu"]')!.closest('[role="dialog"][aria-modal="true"]')).toBe($('.drawer-panel'))
    esc($('[role="menu"]')!)
    await flush()
    expect($('[role="menu"]')).toBeNull()
    expect(drawerOpen()).toBe(true)
    w.unmount()
  })

  it.each(['hover', 'click'] as const)('Esc with a %s tooltip open in a drawer closes only the tooltip', async (trigger) => {
    state.drawer.value = true
    state.tooltipTrigger.value = trigger
    const w = mountReal(Host)
    await flush()
    const el = $('.tip-trigger')!
    if (trigger === 'hover') {
      el.dispatchEvent(new MouseEvent('pointermove'))
      el.dispatchEvent(new MouseEvent('mouseenter'))
    } else {
      el.click()
    }
    await flush()
    const tip = () => $$('.gx-tooltip').find((e) => e.textContent!.includes('drawer tip'))
    expect(tip()).not.toBeUndefined()
    esc()
    await flush()
    expect(drawerOpen()).toBe(true)
    expect(tip() === undefined || tip()!.style.display === 'none').toBe(true)
    esc()
    await flush()
    expect(drawerOpen()).toBe(false)
    w.unmount()
  })

  it('Esc with a date picker open inside a modal closes only the picker (panel is in the modal, outside its scrolling body)', async () => {
    state.modal.value = true
    const w = mountReal(Host)
    await flush()
    $('.date-picker-trigger')!.click()
    await flush()
    const panel = $('.date-picker-dropdown')!
    expect(panel).not.toBeNull()
    expect($('.modal-body')!.contains(panel)).toBe(false)
    expect($('.modal-content')!.contains(panel)).toBe(true)
    esc()
    await flush()
    expect($('.date-picker-dropdown')).toBeNull()
    expect(modalOpen()).toBe(true)
    esc()
    await flush()
    expect(modalOpen()).toBe(false)
    w.unmount()
  })

  it('a modal opened from a drawer stacks above it and Esc closes the modal first', async () => {
    state.drawer.value = true
    const w = mountReal(Host)
    await flush()
    $('.open-modal')!.click()
    await flush()
    const z = (el: Element | null) => Number((el as HTMLElement).style.zIndex)
    const drawerZ = z($('.drawer-panel')!.parentElement)
    const modalZ = z($('.modal-overlay'))
    expect(modalZ).toBeGreaterThan(drawerZ)
    esc()
    await flush()
    expect(modalOpen()).toBe(false)
    expect(drawerOpen()).toBe(true)
    w.unmount()
  })

  it('outside any modal, the menu and the date panel go to body', async () => {
    const Bare = defineComponent({
      setup: () => () =>
        h('div', [
          h(GxDropdown, { items: [{ key: 'x', label: 'X' }] }, { trigger: () => h('button', { class: 'dd-trigger' }, 'dd') }),
          h(GxDateRangePicker, { startDate: '', endDate: '' })
        ])
    })
    const w = mountReal(Bare)
    await flush()
    $('.dd-trigger')!.click()
    await flush()
    // (Transition is stubbed as an element in tests, so check the app root rather than the direct parent)
    expect($('[role="menu"]')!.closest('[data-v-app]')).toBeNull()
    $('.date-picker-trigger')!.click()
    await flush()
    expect($('.date-picker-dropdown')!.closest('[data-v-app]')).toBeNull()
    w.unmount()
  })

  it('a popup opened from a drawer gets a higher z-index than the drawer', async () => {
    state.drawer.value = true
    const w = mountReal(Host)
    await flush()
    $('.select-trigger')!.click()
    await flush()
    const dz = Number($('.drawer-panel')!.parentElement!.style.zIndex)
    const sz = Number($('.select-dropdown-portal')!.style.zIndex)
    expect(sz).toBeGreaterThan(dz)
    w.unmount()
  })

  it('scroll lock counter stays correct for mixed open/close order', async () => {
    const w = mountReal(Host)
    await flush()
    expect(getScrollLockCount()).toBe(0)
    state.drawer.value = true
    await flush()
    state.modal.value = true
    await flush()
    expect(getScrollLockCount()).toBe(2)
    expect(document.body.classList.contains('overlay-open')).toBe(true)
    state.drawer.value = false // 先开的先关
    await flush()
    expect(getScrollLockCount()).toBe(1)
    expect(document.body.classList.contains('overlay-open')).toBe(true)
    state.modal.value = false
    await flush()
    expect(getScrollLockCount()).toBe(0)
    expect(document.body.classList.contains('overlay-open')).toBe(false)
    expect(getOverlayDepth()).toBe(0)
    w.unmount()
  })

  it('unmounting while open releases the lock', async () => {
    state.drawer.value = true
    const w = mountReal(Host)
    await flush()
    expect(getScrollLockCount()).toBe(1)
    w.unmount()
    await nextTick()
    expect(getScrollLockCount()).toBe(0)
  })

  it('modal traps Tab inside the panel and puts role=dialog on the panel', async () => {
    state.modal.value = true
    const w = mountReal(Host)
    await flush()
    const panel = $('.modal-content')!
    expect(panel.getAttribute('role')).toBe('dialog')
    expect(panel.getAttribute('aria-modal')).toBe('true')
    expect($('.modal-overlay')!.getAttribute('role')).toBeNull()
    const items = Array.from(panel.querySelectorAll<HTMLElement>('button, input, [tabindex]:not([tabindex="-1"])'))
    items[items.length - 1].focus()
    panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(items[0])
    items[0].focus()
    panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(items[items.length - 1])
    w.unmount()
  })

  it('drawer traps Tab inside the panel', async () => {
    state.drawer.value = true
    const w = mountReal(Host)
    await flush()
    const panel = $('.drawer-panel')!
    const items = Array.from(panel.querySelectorAll<HTMLElement>('button, input, [tabindex]:not([tabindex="-1"])'))
    items[items.length - 1].focus()
    panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(items[0])
    w.unmount()
  })

  it('outside click closes only the top popup and not the drawer', async () => {
    state.drawer.value = true
    const w = mountReal(Host)
    await flush()
    $('.select-trigger')!.click()
    await flush()
    // 点击选择面板内部不应关闭任何东西
    $('.select-dropdown-portal')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await flush()
    expect($('.select-dropdown-portal')).not.toBeNull()
    // 点击抽屉面板（popup 之外）：只关闭 select
    $('.drawer-panel')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await flush()
    expect($('.select-dropdown-portal')).toBeNull()
    expect(drawerOpen()).toBe(true)
    w.unmount()
  })

  it('listeners are detached when nothing is open', async () => {
    const w = mountReal(Host)
    await flush()
    expect(getOverlayDepth()).toBe(0)
    w.unmount()
  })
})
