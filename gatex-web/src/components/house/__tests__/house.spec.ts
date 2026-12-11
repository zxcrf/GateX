import { afterEach, describe, expect, it, vi } from 'vitest'
import { createCommentVNode, defineComponent, Fragment, h, nextTick, ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { flushPromises } from '@vue/test-utils'
import { cleanup, flush, mountReal, $, $$ } from '@/components/base/__tests__/real'
import { GxButton, GxInput } from '@/components/base'
import QueryFilter from '../QueryFilter.vue'
import QueryField from '../QueryField.vue'
import RowActions from '../RowActions.vue'
import RowActionsProvider from '../RowActionsProvider.vue'
import MaskedSecret from '../MaskedSecret.vue'
import PageHeader from '../PageHeader.vue'
import Page from '../Page.vue'
import Pane from '../Pane.vue'
import KeyValue from '../KeyValue.vue'
import { maskSecret } from '../secret'
import { decodeEntities } from '../entities'
import { formatCompact, formatMoney } from '../format'

afterEach(cleanup)

const FULL = 'sk-abcdefghijklmnopqrstuvwxyz0123456789ABCDEF'

describe('QueryFilter (AIStack QueryFilter.tsx / DataTable.tsx DataTableFilterActions behaviour)', () => {
  const host = (opts: { more?: boolean; active?: () => boolean; onSearch?: () => void; onReset?: () => void; autoOpen?: boolean } = {}) =>
    mountReal(
      defineComponent({
        setup: () => () =>
          h(
            QueryFilter,
            { onSearch: opts.onSearch ?? vi.fn(), onReset: opts.onReset ?? vi.fn(), ...(opts.autoOpen === undefined ? {} : { autoOpen: opts.autoOpen }) },
            {
              default: () =>
                h(QueryField, { label: '搜索' }, { default: ({ id }: { id: string }) => h(GxInput, { id, modelValue: '' }) }),
              ...(opts.more
                ? { more: () => h(QueryField, { label: '分组', active: opts.active?.() }, { default: ({ id }: { id: string }) => h('input', { id, 'data-test': 'extra' }) }) }
                : {})
            }
          )
      })
    )

  it('has icon-only 重置 and 更多筛选 buttons (aria-labelled) and a text 搜索 button, in that order', () => {
    host({ more: true })
    const btns = $$('[data-test=query-filter-actions] button')
    expect(btns.map((b) => b.getAttribute('aria-label') ?? b.textContent!.trim())).toEqual(['重置', '更多筛选', '搜索'])
    expect(btns[0].textContent!.trim()).toBe('')
    expect(btns[1].textContent!.trim()).toBe('')
    expect(btns[2].textContent!.trim()).toBe('搜索')
    expect(btns[2].getAttribute('type')).toBe('submit')
    // AIStack: the actions follow the fields directly (no push to the far right), at their natural width
    expect($('[data-test=query-filter-actions]')!.className).not.toContain('ml-auto')
    expect($('[data-test=query-filter-actions]')!.className).toContain('shrink-0')
  })

  it('the extra slot (page-level actions) sits in the same row, pushed to the far right; fields and 重置 / 搜索 wrap together', async () => {
    const onSearch = vi.fn()
    mountReal(
      defineComponent({
        setup: () => () =>
          h(
            QueryFilter,
            { onSearch, onReset: vi.fn() },
            {
              default: () => h(QueryField, { label: '搜索' }, { default: ({ id }: { id: string }) => h(GxInput, { id, modelValue: '' }) }),
              extra: () => h(GxButton, { 'data-test': 'page-action' }, () => '新建')
            }
          )
      })
    )
    const extra = $('[data-test=query-filter-extra]')!
    expect(extra.className).toContain('ml-auto')
    expect(extra.className).toContain('shrink-0')
    // one row: [fields + actions (one wrapping container), extra] are siblings in the same flex container
    const row = extra.parentElement!
    expect(row.className).toContain('flex')
    const kids = Array.from(row.children)
    expect(kids).toHaveLength(2)
    expect(kids[0].className).toContain('flex-1')
    expect(kids[0].contains($('[data-test=query-filter-actions]'))).toBe(true)
    expect(kids[0].querySelector('[data-test=query-field]')).not.toBeNull()
    expect(kids[1]).toBe(extra)
    // clicking a page action is not a search
    ;($('[data-test=page-action]') as HTMLElement).click()
    await nextTick()
    expect(onSearch).not.toHaveBeenCalled()
    ;($('[data-test=qf-search]') as HTMLElement).click()
    await nextTick()
    expect(onSearch).toHaveBeenCalledTimes(1)
  })

  it('without the extra slot there is no extra group', () => {
    host()
    expect($('[data-test=query-filter-extra]')).toBeNull()
  })

  it('has no toggle when there are no extra fields', () => {
    host()
    expect($$('[data-test=query-filter-actions] button')).toHaveLength(2)
    expect($('[data-test=qf-more]')).toBeNull()
  })

  it('the extra fields live in a floating panel (absolute, not in flow) that 更多筛选 toggles', async () => {
    host({ more: true })
    const panel = $('[data-test=query-filter-more]')!
    expect(panel.getAttribute('data-state')).toBe('closed')
    expect(panel.className).toContain('absolute')
    $('[data-test=qf-more]')!.click()
    await nextTick()
    expect(panel.getAttribute('data-state')).toBe('open')
    expect($('[data-test=qf-more]')!.getAttribute('aria-label')).toBe('收起筛选')
    $('[data-test=qf-more]')!.click()
    await nextTick()
    expect(panel.getAttribute('data-state')).toBe('closed')
  })

  it('keeps the collapsed row single-line and aligns expanded fields with explicit, non-dense grid tracks', async () => {
    host({ more: true })
    const zone = $('[data-test=query-filter-zone]')!
    const panel = $('[data-test=query-filter-more]')!
    expect(zone.className).toContain('flex-nowrap')
    expect(zone.className).toContain('overflow-hidden')

    $('[data-test=qf-more]')!.click()
    await nextTick()

    const tracks = 'sm:grid-cols-[repeat(var(--qf-grid-columns),minmax(0,1fr))]'
    expect(zone.className).toContain('grid')
    expect(zone.className).toContain(tracks)
    expect(panel.className).toContain(tracks)
    expect(zone.style.getPropertyValue('--qf-grid-columns')).toBe(panel.style.getPropertyValue('--qf-grid-columns'))
    expect(panel.className).not.toContain('grid-flow-dense')
    expect(panel.className).toContain('top-0')
    expect(panel.className).toContain('pt-[54px]')
  })

  it('fills 5 columns with 4 default + 3 more fields in order, then Teleports them back on collapse', async () => {
    let notifyResize = () => {}
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: ResizeObserverCallback) {
        notifyResize = () => callback([], {} as ResizeObserver)
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    })

    try {
      const field = (name: string, active = false) =>
        h(QueryField, { key: name, label: name, active }, { default: ({ id }: { id: string }) => h('input', { id }) })
      mountReal(
        defineComponent({
          setup: () => () =>
            h(
              QueryFilter,
              { autoOpen: false },
              {
                default: () => h(Fragment, null, [createCommentVNode(), ...['D1', 'D2', 'D3', 'D4'].map((name) => field(name))]),
                more: () => h(Fragment, null, [createCommentVNode(), field('M1', true), field('M2'), field('M3')])
              }
            )
        })
      )
      const root = $('[data-test=query-filter]')!
      const zone = $('[data-test=query-filter-zone]')!
      const panel = $('[data-test=query-filter-more]')!
      Object.defineProperty(root, 'clientWidth', { configurable: true, value: 1056 })
      Object.defineProperty(zone, 'clientWidth', { configurable: true, value: 800 })
      notifyResize()
      await nextTick()

      const labelsIn = (el: Element) => Array.from(el.querySelectorAll('label')).map((label) => label.textContent)
      expect(labelsIn(zone)).toEqual(['D1', 'D2', 'D3'])
      expect(labelsIn(panel)).toEqual(['D4', 'M1', 'M2', 'M3'])
      expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('1')
      expect($$('[data-test=query-field]')).toHaveLength(7)

      $('[data-test=qf-more]')!.click()
      await nextTick()
      expect(zone.style.getPropertyValue('--qf-grid-columns')).toBe('5')
      expect(labelsIn(zone)).toEqual(['D1', 'D2', 'D3', 'D4', 'M1'])
      expect(labelsIn(panel)).toEqual(['M2', 'M3'])
      expect($('[data-test=query-filter-actions]')!.className).toContain('order-last')
      expect($$('[data-test=query-field]')).toHaveLength(7)

      $('[data-test=qf-more]')!.click()
      await nextTick()
      expect(labelsIn(zone)).toEqual(['D1', 'D2', 'D3'])
      expect(labelsIn(panel)).toEqual(['D4', 'M1', 'M2', 'M3'])
      expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('1')
      expect($$('[data-test=query-field]')).toHaveLength(7)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('click outside and Escape close the panel; the Select listbox counts as inside', async () => {
    host({ more: true })
    $('[data-test=qf-more]')!.click()
    await nextTick()
    const panel = $('[data-test=query-filter-more]')!
    const lb = document.createElement('div')
    lb.setAttribute('role', 'listbox')
    document.body.appendChild(lb)
    lb.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await nextTick()
    expect(panel.getAttribute('data-state')).toBe('open')
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await nextTick()
    expect(panel.getAttribute('data-state')).toBe('closed')
    $('[data-test=qf-more]')!.click()
    await nextTick()
    $('[data-test=query-filter]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(panel.getAttribute('data-state')).toBe('closed')
  })

  it('counts active hidden fields itself, shows the badge when collapsed, opens at mount and when one becomes active later', async () => {
    const active = ref(false)
    host({ more: true, active: () => active.value })
    expect($('[data-test=qf-badge]')).toBeNull()
    expect($('[data-test=query-filter-more]')!.getAttribute('data-state')).toBe('closed')
    active.value = true // e.g. a later URL change
    await nextTick()
    await nextTick()
    expect($('[data-test=query-filter-more]')!.getAttribute('data-state')).toBe('open')
    $('[data-test=qf-more]')!.click() // collapse: the badge now shows the count
    await nextTick()
    expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('1')
  })

  it('starts open when a hidden filter is already active at mount', async () => {
    host({ more: true, active: () => true })
    await nextTick()
    expect($('[data-test=query-filter-more]')!.getAttribute('data-state')).toBe('open')
  })

  it('autoOpen off: an active hidden filter, at mount or later, leaves the panel closed and is counted on the button', async () => {
    const active = ref(true)
    host({ more: true, active: () => active.value, autoOpen: false })
    await nextTick()
    expect($('[data-test=query-filter-more]')!.getAttribute('data-state')).toBe('closed')
    expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('1')
    active.value = false
    await nextTick()
    expect($('[data-test=qf-badge]')).toBeNull()
    active.value = true
    await nextTick()
    await nextTick()
    expect($('[data-test=query-filter-more]')!.getAttribute('data-state')).toBe('closed')
    expect($('[data-test=qf-badge]')!.textContent!.trim()).toBe('1')
    // the button still opens it
    $('[data-test=qf-more]')!.click()
    await nextTick()
    expect($('[data-test=query-filter-more]')!.getAttribute('data-state')).toBe('open')
  })

  it('QueryField renders a <label for> bound to the control', () => {
    host({ more: true })
    for (const input of $$('input')) {
      const label = document.querySelector(`label[for="${input.id}"]`)
      expect(label).not.toBeNull()
    }
    expect($$('label').map((l) => l.textContent)).toEqual(['搜索', '分组'])
  })

  it('Enter in a text input submits once; 重置 emits reset; neither is disabled', async () => {
    const onSearch = vi.fn()
    const onReset = vi.fn()
    host({ onSearch, onReset })
    $<HTMLInputElement>('input')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await nextTick()
    expect(onSearch).toHaveBeenCalledTimes(1)
    const reset = $<HTMLButtonElement>('[data-test=qf-reset]')!
    expect(reset.disabled).toBe(false)
    reset.click()
    expect(onReset).toHaveBeenCalledTimes(1)
    expect($<HTMLButtonElement>('[data-test=qf-search]')!.disabled).toBe(false)
  })
})

describe('RowActions', () => {
  const items = [
    { key: 'toggle', label: '停用' },
    { key: 'delete', label: '删除', danger: true, confirm: { message: '确定删除？' } },
    { key: 'archive', label: '归档', confirm: true }
  ]
  const table = (handler?: (k: string) => void | Promise<void>, n = 2) =>
    mountReal(
      defineComponent({
        setup: () => () =>
          h(RowActionsProvider, null, {
            default: () => Array.from({ length: n }, (_, i) => h(RowActions, { key: i, inline: { key: 'edit', label: '编辑' }, items, handler }))
          })
      })
    )

  const open = async (row: number, label: string) => {
    $$('[data-test=row-more]')[row].click()
    await nextTick()
    $$('[role=menuitem]').find((e) => e.textContent!.trim() === label)!.click()
    await nextTick()
  }

  it('renders one inline action plus one 更多 dropdown per row; without an inline action the first item leads', async () => {
    table()
    expect($$('[data-test=row-inline]')).toHaveLength(2)
    expect($$('[data-test=row-more]')).toHaveLength(2)
    cleanup()
    mountReal(RowActions, { props: { items } })
    expect($('[data-test=row-inline]')!.textContent!.trim()).toBe('停用')
    $('[data-test=row-more]')!.click()
    await nextTick()
    expect($$('[role=menuitem]').map((e) => e.textContent!.trim())).toEqual(['删除', '归档'])
  })

  it('AIStack DataTableActions: two actions are both inline (no one-item menu); icons make icon-only buttons and lead menu items', async () => {
    const handler = vi.fn()
    mountReal(RowActions, { props: { inline: { key: 'edit', label: '编辑', icon: 'pencil' }, items: [{ key: 'delete', label: '删除', icon: 'trash', danger: true }], handler } })
    expect($('[data-test=row-more]')).toBeNull()
    const edit = $('[data-test=row-inline]')!
    expect(edit.textContent!.trim()).toBe('')
    expect(edit.getAttribute('aria-label')).toBe('编辑')
    expect(edit.querySelector('svg')).not.toBeNull()
    // The promoted item keeps its confirmation.
    $('[data-test=row-inline-delete]')!.click()
    await nextTick()
    await flush()
    expect($('.modal-content')).not.toBeNull()
    expect(handler).not.toHaveBeenCalled()
    cleanup()
    mountReal(RowActions, { props: { inline: { key: 'edit', label: '编辑', icon: 'pencil' }, items: [{ key: 'copy', label: '复制', icon: 'copy' }, { key: 'sep', label: '', divider: true }, { key: 'delete', label: '删除', icon: 'trash', danger: true }] } })
    $('[data-test=row-more]')!.click()
    await nextTick()
    const menu = $$('[role=menuitem]')
    expect(menu.map((e) => e.textContent!.trim())).toEqual(['复制', '删除'])
    expect(menu.every((e) => e.querySelector('svg'))).toBe(true)
    expect($$('[role=separator]')).toHaveLength(1)
  })

  it('uses ONE confirm dialog for the whole table', async () => {
    table()
    expect($$('.modal-content')).toHaveLength(0)
    await open(0, '删除')
    await flush()
    expect($$('.modal-content')).toHaveLength(1)
    cleanup()
    // Still one dialog per table with many rows.
    table(undefined, 5)
    await open(3, '删除')
    expect($$('.modal-content')).toHaveLength(1)
  })

  it('danger items confirm by default; confirm can be configured on any item; plain items run immediately', async () => {
    const handler = vi.fn()
    table(handler)
    await open(0, '停用')
    expect(handler).toHaveBeenCalledWith('toggle')
    expect($('.modal-content')).toBeNull()
    await open(0, '归档') // non-danger confirm
    expect($('.modal-content')).not.toBeNull()
    expect(handler).toHaveBeenCalledTimes(1)
    expect($('[data-test=confirm-ok]')!.className).not.toContain('danger')
    $('[data-test=confirm-cancel]')!.click()
    await flushPromises()
    await open(0, '删除')
    expect($('.modal-content')!.textContent).toContain('确定删除？')
    expect($('[data-test=confirm-ok]')!.className).toContain('danger')
  })

  it('awaits an async handler: spinner, cancel disabled, closes when it settles', async () => {
    let release!: () => void
    const handler = vi.fn(() => new Promise<void>((r) => (release = r)))
    table(handler)
    await open(0, '删除')
    $('[data-test=confirm-ok]')!.click()
    await nextTick()
    expect(handler).toHaveBeenCalledWith('delete')
    expect($<HTMLButtonElement>('[data-test=confirm-ok]')!.disabled).toBe(true) // loading
    expect($<HTMLButtonElement>('[data-test=confirm-cancel]')!.disabled).toBe(true)
    expect($('.modal-content')).not.toBeNull()
    release()
    await flushPromises()
    await flush()
    expect($('.modal-content')).toBeNull()
  })

  it('returns focus to that row\'s 更多 trigger after cancel and after confirm', async () => {
    table(vi.fn())
    await open(1, '删除')
    $('[data-test=confirm-cancel]')!.click()
    await flushPromises()
    await flush()
    expect(document.activeElement).toBe($$('[data-test=row-more]')[1])
    ;($$('[data-test=row-more]')[0] as HTMLElement).focus()
    await open(0, '删除')
    $('[data-test=confirm-ok]')!.click()
    await flushPromises()
    await flush()
    expect(document.activeElement).toBe($$('[data-test=row-more]')[0])
  })

  it('N9b: when the confirmed action removes the row, focus falls back to the table container', async () => {
    const rowsRef = ref([1, 2, 3])
    mountReal(
      defineComponent({
        setup: () => () =>
          h(RowActionsProvider, null, {
            default: () =>
              h('div', { 'data-focus-fallback': '', 'data-test': 'wrap', tabindex: -1 }, rowsRef.value.map((id) =>
                h(RowActions, { key: id, inline: { key: 'edit', label: '编辑' }, items, handler: async (k: string) => { if (k === 'delete') rowsRef.value = rowsRef.value.filter((x) => x !== id) } })
              ))
          })
      })
    )
    await open(1, '删除')
    $('[data-test=confirm-ok]')!.click()
    await flushPromises()
    await flush()
    expect($$('[data-test=row-more]')).toHaveLength(2)
    expect(document.activeElement).toBe($('[data-test=wrap]'))
  })

  it('works standalone (no provider) with its own dialog', async () => {
    const w = mountReal(RowActions, { props: { inline: { key: 'edit', label: '编辑' }, items } })
    $('[data-test=row-more]')!.click()
    await nextTick()
    $$('[role=menuitem]').find((e) => e.textContent!.trim() === '删除')!.click()
    await nextTick()
    await flush()
    expect($('.modal-content')).not.toBeNull()
    expect(w.emitted('action')).toBeUndefined()
    $('[data-test=confirm-ok]')!.click()
    await flushPromises()
    expect(w.emitted('action')).toEqual([['delete']])
  })
})

describe('PageHeader tabs', () => {
  const tabs = [
    { key: 'a', label: '甲' },
    { key: 'b', label: '乙' },
    { key: 'c', label: '丙' }
  ]

  it('roving tabindex, aria-selected / aria-controls, arrow keys wrap, Home/End', async () => {
    const w = mountReal(PageHeader, { props: { tabs, activeTab: 'a' } })
    const tabEls = () => $$('[role=tab]')
    expect(tabEls().map((t) => t.getAttribute('tabindex'))).toEqual(['0', '-1', '-1'])
    expect(tabEls().map((t) => t.getAttribute('aria-controls'))).toEqual(['tabpanel-a', 'tabpanel-b', 'tabpanel-c'])
    const key = async (k: string) => {
      document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }))
      await w.setProps({ activeTab: (w.emitted('update:activeTab')!.at(-1) as string[])[0] })
      await nextTick()
    }
    tabEls()[0].focus()
    await key('ArrowRight')
    expect(tabEls()[1].getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(tabEls()[1])
    await key('End')
    expect(document.activeElement).toBe(tabEls()[2])
    await key('ArrowRight') // wraps
    expect(document.activeElement).toBe(tabEls()[0])
    await key('ArrowLeft') // wraps back
    expect(document.activeElement).toBe(tabEls()[2])
    await key('Home')
    expect(document.activeElement).toBe(tabEls()[0])
  })

  it('syncs the active tab with ?tab= (first tab omitted)', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/p', component: { template: '<i/>' } }] })
    await router.push('/p?tab=b&x=1')
    mountReal(PageHeader, { props: { tabs, tabQuery: 'tab' }, global: { plugins: [router] } })
    expect($$('[role=tab]')[1].getAttribute('aria-selected')).toBe('true')
    $$('[role=tab]')[2].click()
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ tab: 'c', x: '1' })
    $$('[role=tab]')[0].click()
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ x: '1' })
    expect($$('[role=tab]')[0].getAttribute('aria-selected')).toBe('true')
  })
})

describe('KeyValue', () => {
  it('label width and column count are configurable', () => {
    mountReal(KeyValue, { props: { items: [{ key: 'a', label: '甲', value: 1 }], labelWidth: '120px', columns: 2 } })
    expect($('[data-test=key-value]')!.style.gridTemplateColumns).toBe('repeat(2, minmax(0, 1fr))')
    expect($('[data-test=key-value] dt')!.style.width).toBe('120px')
  })

  it('is antd Descriptions: one "label value" row per item, labels as wide as their text by default', () => {
    mountReal(KeyValue, { props: { items: [{ key: 'a', label: '甲', value: 1 }, { key: 'b', label: '乙乙', value: null }] } })
    const rows = $$('[data-test=key-value] .gx-desc-item')
    expect(rows.map((r) => [r.querySelector('dt')!.textContent, r.querySelector('dd')!.textContent!.trim()])).toEqual([['甲', '1'], ['乙乙', '-']])
    expect(rows[0].querySelector('dt')!.style.width).toBe('')
  })
})

describe('MaskedSecret', () => {
  it('maskSecret keeps the prefix and last four only', () => {
    expect(maskSecret(FULL)).toBe('sk-…CDEF')
    expect(maskSecret('short')).toBe('••••')
  })

  it('is not revealable by default; never renders the full value until revealed', async () => {
    const w = mountReal(MaskedSecret, { props: { value: FULL } })
    expect(w.find('[data-test=secret-toggle]').exists()).toBe(false)
    expect(document.body.innerHTML).not.toContain(FULL)
    await w.setProps({ revealable: true })
    expect(w.get('[data-test=secret-text]').text()).toBe('sk-…CDEF')
    await w.get('[data-test=secret-toggle]').trigger('click')
    expect(w.get('[data-test=secret-text]').text()).toBe(FULL)
    await w.get('[data-test=secret-toggle]').trigger('click')
    expect(document.body.innerHTML).not.toContain(FULL)
  })

  it('copy writes the full value to the clipboard without logging it', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    const spies = (['log', 'debug', 'info', 'warn', 'error'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}))
    const w = mountReal(MaskedSecret, { props: { value: FULL } })
    await w.get('[data-test=copy-button]').trigger('click')
    await flush()
    expect(writeText).toHaveBeenCalledWith(FULL)
    for (const s of spies) expect(JSON.stringify(s.mock.calls)).not.toContain('sk-abcdef')
    spies.forEach((s) => s.mockRestore())
  })
})

describe('helpers', () => {
  it('decodeEntities undoes Go html.EscapeString in a single pass', () => {
    expect(decodeEntities('A &amp; B &lt;x&gt; &#34;q&#34; &#39;r&#39;')).toBe('A & B <x> "q" \'r\'')
    expect(decodeEntities('&amp;lt;')).toBe('&lt;')
    expect(decodeEntities('plain &copy;')).toBe('plain &copy;')
  })

  it('formatMoney: thousands separators, negatives, no -¥0.00', () => {
    expect(formatMoney(1234567.891)).toBe('¥1,234,567.89')
    expect(formatMoney(-3.2)).toBe('-¥3.20')
    expect(formatMoney(-0.001)).toBe('¥0.00')
    expect(formatMoney(0)).toBe('¥0.00')
    expect(formatMoney(NaN)).toBe('¥0.00')
  })

  it('formatCompact: consistent thresholds', () => {
    expect([0, 999, 1000, 1234, 9999, 12345, 999949, 999950, 1e6, 2.5e6, 1e9, -1500].map(formatCompact)).toEqual([
      '0', '999', '1K', '1.2K', '10K', '12.3K', '999.9K', '1M', '1M', '2.5M', '1B', '-1.5K'
    ])
  })
})

describe('Page fill and Pane (the one-screen layout primitives)', () => {
  it('Page is a fluid page by default; `fill` turns it into a one-screen flex column', () => {
    mountReal(Page, { slots: { default: 'hi' } })
    expect($('div.flex')!.className).not.toContain('h-full')
    expect($('div.flex')!.className).toContain('flex-col')
    cleanup()
    mountReal(Page, { props: { fill: true }, slots: { default: 'hi' } })
    expect($('div.flex')!.className).toContain('h-full')
    expect($('div.flex')!.className).toContain('min-h-0')
  })

  it('Pane fills the remaining height; scrolls internally only when asked', () => {
    mountReal(Pane, { slots: { default: 'x' } })
    const c = $('div.flex-1')!.className
    expect(c).toContain('flex-1')
    expect(c).toContain('min-h-0')
    expect(c).not.toContain('overflow-y-auto')
    cleanup()
    mountReal(Pane, { props: { scroll: true }, slots: { default: 'x' } })
    expect($('div.flex-1')!.className).toContain('overflow-y-auto')
  })
})
