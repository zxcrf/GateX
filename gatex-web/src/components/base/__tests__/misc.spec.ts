import { afterEach, describe, expect, it } from 'vitest'
import GxPagination from '../GxPagination.vue'
import GxTooltip from '../GxTooltip.vue'
import GxSkeleton from '../GxSkeleton.vue'
import GxDataTable from '../GxDataTable.vue'
import { SELECT_COL_WIDTH } from '../internal/tableLayout'
import { $, $$, cleanup, flush, mountReal } from './real'

afterEach(cleanup)

describe('GxPagination with custom options', () => {
  it('keeps [25,100] for pageSize 25 and emits 100 when chosen', async () => {
    const w = mountReal(GxPagination, { props: { total: 500, page: 1, pageSize: 25, pageSizeOptions: [25, 100] } })
    await flush()
    $('.select-trigger')!.click()
    await flush()
    const labels = $$('.select-option').map((e) => e.textContent?.trim())
    // antd Pagination size changer labels (AIStack): "25 条/页"
    expect(labels).toEqual(['25 条/页', '100 条/页'])
    $$('.select-option')[1].click()
    await flush()
    expect(w.emitted('update:pageSize')).toEqual([[100]])
    w.unmount()
  })
})

describe('GxTooltip', () => {
  it('positions with viewport coordinates regardless of page scroll', async () => {
    Object.defineProperty(window, 'scrollY', { value: 600, configurable: true })
    Object.defineProperty(window, 'scrollX', { value: 30, configurable: true })
    const w = mountReal(GxTooltip, { props: { content: 'tip' } })
    const trigger = w.element as HTMLElement
    trigger.getBoundingClientRect = () => ({ top: 100, left: 50, width: 20, height: 16, right: 70, bottom: 116, x: 50, y: 100, toJSON: () => ({}) })
    await w.trigger('mouseenter')
    await flush()
    const tip = document.querySelector<HTMLElement>('[role="tooltip"]')!
    Object.defineProperty(tip, 'offsetWidth', { value: 120, configurable: true })
    Object.defineProperty(tip, 'offsetHeight', { value: 33, configurable: true })
    window.dispatchEvent(new Event('resize'))
    await flush()
    expect(tip.style.top).toBe('88px') // 12px above (antd: half the arrow + 4); 关键是不含 scrollY 偏移
    expect(tip.style.left).toBe('68px') // 视口最小边距 8px + 半宽 60px，防止 tooltip 超出屏幕
    w.unmount()
    Object.defineProperty(window, 'scrollY', { value: 0, configurable: true })
    Object.defineProperty(window, 'scrollX', { value: 0, configurable: true })
  })
})

describe('GxSkeleton', () => {
  it('treats unitless numeric strings as px', () => {
    const w = mountReal(GxSkeleton, { props: { width: '120', height: '16' } })
    const style = (w.element as HTMLElement).style
    expect(style.width).toBe('120px')
    expect(style.height).toBe('16px')
    w.unmount()
    const pct = mountReal(GxSkeleton, { props: { width: '50%', height: 8 } })
    expect((pct.element as HTMLElement).style.width).toBe('50%')
    expect((pct.element as HTMLElement).style.height).toBe('8px')
    pct.unmount()
  })
})

describe('GxDataTable select column', () => {
  it('derives --select-col-width from the same value as the rendered column width', () => {
    const w = mountReal(GxDataTable, {
      props: {
        columns: [{ key: 'name', label: 'N' }],
        data: [{ id: 1, name: 'a' }],
        rowKey: 'id',
        selectable: true
      }
    })
    const wrapper = w.find('.table-wrapper').element as HTMLElement
    expect(wrapper.style.getPropertyValue('--select-col-width')).toBe(`${SELECT_COL_WIDTH}px`)
    const th = w.find('thead th').element as HTMLElement
    const td = w.find('tbody td').element as HTMLElement
    for (const el of [th, td]) {
      expect(el.style.width).toBe(`${SELECT_COL_WIDTH}px`)
      expect(el.style.minWidth).toBe(`${SELECT_COL_WIDTH}px`)
      expect(el.style.maxWidth).toBe(`${SELECT_COL_WIDTH}px`)
    }
    w.unmount()
  })

  it('pins the select column at left 0 and the first data column right after it', () => {
    const w = mountReal(GxDataTable, {
      props: { columns: [{ key: 'name', label: 'N' }], data: [{ id: 1, name: 'a' }], rowKey: 'id', selectable: true }
    })
    const tds = w.findAll('tbody tr td')
    expect(tds[0].classes()).toContain('sticky-col-left-first')
    expect(tds[1].classes()).toContain('sticky-col-left-second')
    expect(w.findAll('thead th')[0].classes()).toContain('sticky-col-left-first')
    expect(w.findAll('thead th')[1].classes()).toContain('sticky-col-left-second')
    w.unmount()
  })
})

describe('GxDataTable defaultHidden and rowClass', () => {
  const heads = () => $$('thead th').map((h) => h.textContent!.trim())
  it('a defaultHidden column starts hidden, is listed in 列设置 unchecked, and shows when checked', async () => {
    const w = mountReal(GxDataTable, {
      props: { columns: [{ key: 'name', label: '名称' }, { key: 'extra', label: '更多', defaultHidden: true }], data: [{ id: 1, name: 'a', extra: 'x' }], rowKey: 'id' }
    })
    await flush()
    expect(heads()).toEqual(['名称'])
    $('[data-test=column-settings] button, button[data-test=column-settings]')!.click()
    await flush()
    const box = $$('[data-test=column-settings-panel] label').find((l) => l.textContent!.trim() === '更多')!.querySelector('input')!
    expect(box.checked).toBe(false)
    box.click()
    await flush()
    expect(heads()).toEqual(['名称', '更多'])
    w.unmount()
  })

  it('the default applies once per column: the user\'s choice survives new columns, and a column that comes later starts hidden', async () => {
    const w = mountReal(GxDataTable, {
      props: { columns: [{ key: 'name', label: '名称' }, { key: 'extra', label: '更多', defaultHidden: true }], data: [{ id: 1, name: 'a' }], rowKey: 'id' }
    })
    await flush()
    $('[data-test=column-settings] button, button[data-test=column-settings]')!.click()
    await flush()
    $$('[data-test=column-settings-panel] label').find((l) => l.textContent!.trim() === '更多')!.querySelector('input')!.click()
    await flush()
    await w.setProps({ columns: [{ key: 'name', label: '名称' }, { key: 'extra', label: '更多', defaultHidden: true }, { key: 'late', label: '后来', defaultHidden: true }] })
    await flush()
    expect(heads()).toEqual(['名称', '更多'])
    w.unmount()
  })

  it('rowClass adds its classes to the row', async () => {
    const w = mountReal(GxDataTable, {
      props: { columns: [{ key: 'name', label: '名称' }], data: [{ id: 1, name: 'a' }, { id: 2, name: 'b' }], rowKey: 'id', rowClass: (r: { id: number }) => (r.id === 2 ? 'text-fg-muted' : undefined) }
    })
    await flush()
    expect($$('tbody tr.gx-tr').map((r) => r.classList.contains('text-fg-muted'))).toEqual([false, true])
    // the cells of a row with a class take the row's colour (any class, not only the muted one)
    expect($$('tbody tr.gx-tr').map((r) => r.classList.contains('gx-tr-styled'))).toEqual([false, true])
    w.unmount()
  })

  it('firstSort sets the order of the first click on a header; help is the header\'s tooltip', async () => {
    const w = mountReal(GxDataTable, {
      props: {
        columns: [{ key: 'name', label: '名称', sortable: true }, { key: 'n', label: '数量', sortable: true, firstSort: 'desc', help: '说明' }],
        data: [{ id: 1, name: 'a', n: 1 }],
        rowKey: 'id',
        serverSideSort: true
      }
    })
    await flush()
    const th = (label: string) => $$('thead th').find((h) => h.textContent!.trim() === label)!
    expect(th('数量').querySelector('[title]')!.getAttribute('title')).toBe('说明')
    expect(th('名称').querySelector('[title]')).toBeNull()
    th('数量').click()
    th('名称').click()
    th('名称').click()
    await flush()
    expect(w.emitted('sort')).toEqual([['n', 'desc'], ['name', 'asc'], ['name', 'desc']])
    w.unmount()
  })
})

describe('GxDataTable column settings and actions column (AIStack DataTable)', () => {
  const columns = [
    { key: 'name', label: '名称' },
    { key: 'status', label: '状态' },
    { key: 'actions', label: '操作' }
  ]
  const data = [{ id: 1, name: 'a', status: 'on' }]

  it('puts the 列设置 gear in the last header cell; its checkboxes show and hide the titled columns, never 操作', async () => {
    const w = mountReal(GxDataTable, { props: { columns, data, rowKey: 'id' } })
    const ths = () => w.findAll('thead th')
    expect(ths()[2].find('[data-test=column-settings]').exists()).toBe(true)
    expect(ths()[2].find('[data-test=column-settings]').attributes('aria-label')).toBe('列设置')
    $<HTMLButtonElement>('[data-test=column-settings]')!.click()
    await flush()
    const boxes = $$('[data-test=column-settings-panel] input[type=checkbox]') as HTMLInputElement[]
    expect(boxes.map((b) => b.value)).toEqual(['name', 'status'])
    expect(boxes.every((b) => b.checked)).toBe(true)
    boxes[1].click()
    await flush()
    expect(ths().map((th) => th.text())).toEqual(['名称', '操作'])
    expect(w.findAll('tbody tr:first-child td')).toHaveLength(2)
    // the last shown column cannot be hidden too
    expect(($$('[data-test=column-settings-panel] input[type=checkbox]')[0] as HTMLInputElement).disabled).toBe(true)
    w.unmount()
  })

  it('the actions column is 120px wide by default and sticks to the right; opt out of the gear with column-settings=false', () => {
    const w = mountReal(GxDataTable, { props: { columns, data, rowKey: 'id', columnSettings: false } })
    expect($('[data-test=column-settings]')).toBeNull()
    const th = w.findAll('thead th')[2]
    expect((th.element as HTMLElement).style.width).toBe('120px')
    expect(th.classes()).toContain('sticky-col-right')
    expect(th.classes()).toContain('text-left')
    w.unmount()
  })
})
