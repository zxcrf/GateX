import { afterEach, describe, expect, it } from 'vitest'
import { nextTick } from 'vue'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import TreeTable from '../TreeTable.vue'

const columns = [{ key: 'name', label: '名称' }, { key: 'actions', label: '操作' }]
const rows = [{ id: 1, name: '系统' }]

afterEach(() => cleanup())

describe('TreeTable actions column', () => {
  it('uses the GxDataTable/QoS sticky contract by default and supports the same opt-out', async () => {
    const w = mountReal(TreeTable, { props: { rows, columns } })
    const header = w.find('thead th:last-child')
    const cell = w.find('tbody td:last-child')
    for (const element of [header, cell]) {
      expect(element.classes()).toContain('sticky-col')
      expect(element.classes()).toContain('sticky-col-right')
      expect((element.element as HTMLElement).style.width).toBe('72px')
      expect((element.element as HTMLElement).style.minWidth).toBe('72px')
    }
    expect(header.classes()).toContain('sticky-header-cell')
    expect(w.find('thead th:first-child').classes()).toContain('sticky-col-left')
    expect(w.find('tbody td:first-child').classes()).toContain('sticky-col-left')
    expect(w.find('[data-test=tree-table]').classes()).toContain('table-wrapper')
    expect(w.find('[data-test=tree-table]').classes()).toContain('gx-table-root')

    await w.setProps({ stickyActionsColumn: false })
    await nextTick()
    expect(w.find('thead th:last-child').classes()).not.toContain('sticky-col-right')
    expect(w.find('tbody td:last-child').classes()).not.toContain('sticky-col-right')

    await w.setProps({ stickyFirstColumn: false })
    await nextTick()
    expect(w.find('thead th:first-child').classes()).not.toContain('sticky-col-left')
    expect(w.find('tbody td:first-child').classes()).not.toContain('sticky-col-left')
  })
})
