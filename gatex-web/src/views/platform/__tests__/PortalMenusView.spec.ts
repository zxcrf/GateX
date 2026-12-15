import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { nextTick } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import {
  createAdminPortalMenu,
  deleteAdminPortalMenu,
  getPortalMenu,
  listAdminPortalMenus,
  updateAdminPortalMenu,
  type AdminPortalMenu
} from '@/api/portalMenu'
import PortalMenusView from '../PortalMenusView.vue'
import { $, $$, click, menuItem, pickOption, setInput, waitFor } from '../../team/__tests__/helpers'

vi.mock('@/api/portalMenu', () => ({
  getPortalMenu: vi.fn(),
  listAdminPortalMenus: vi.fn(),
  createAdminPortalMenu: vi.fn(),
  updateAdminPortalMenu: vi.fn(),
  deleteAdminPortalMenu: vi.fn()
}))

const list = vi.mocked(listAdminPortalMenus)
const create = vi.mocked(createAdminPortalMenu)
const update = vi.mocked(updateAdminPortalMenu)
const del = vi.mocked(deleteAdminPortalMenu)
const publicMenu = vi.mocked(getPortalMenu)
const input = (id: string) => $<HTMLInputElement>(`#${id}`)
const button = (test: string) => $<HTMLButtonElement>(`[data-test=${test}]`)
const rowAction = (id: number, action: string) => $<HTMLButtonElement>(`[data-test=tree-row][data-id="${id}"] [data-action="${action}"]`)
const rows = () => $$('[data-test=portal-menu-table] [data-test=tree-row]')
const toasts = () => useToast().toasts.value.map((x) => x.message)

function tree(): AdminPortalMenu[] {
  const page: AdminPortalMenu = {
    id: 2,
    parent_id: 1,
    key: 'portal-menus',
    labels: { 'zh-CN': '菜单管理', 'en': 'Menu management' },
    icon: 'gear',
    description: 'Portal 菜单管理',
    app: 'gatex',
    path: '/platform/portal-menus',
    roles: ['platform_admin'],
    path_for: {},
    active_for: ['/platform/portal-menus'],
    capability: 'portal:manage',
    sort_order: 20,
    enabled: true,
    created_at: '2026-12-11T08:00:00Z',
    updated_at: '2026-12-11T08:00:00Z',
    children: []
  }
  return [{
    id: 1,
    parent_id: null,
    key: 'system',
    labels: { 'zh-CN': '系统', 'en': 'System' },
    icon: 'grid',
    description: '系统分组',
    app: '',
    path: null,
    roles: ['platform_admin', 'team_admin', 'team_member'],
    path_for: {},
    active_for: [],
    capability: '',
    sort_order: 10,
    enabled: true,
    created_at: '2026-12-11T08:00:00Z',
    updated_at: '2026-12-11T08:00:00Z',
    children: [page]
  }]
}

async function open(items = tree()) {
  list.mockResolvedValue(items)
  publicMenu.mockResolvedValue([])
  mountReal(PortalMenusView, { global: { plugins: [createPinia()] } })
  await flushPromises()
}

beforeEach(() => {
  vi.clearAllMocks()
  useToast().clear()
})
afterEach(() => cleanup())

describe('Portal menu management', () => {
  it('shows a compact two-level tree and switches the drawer fields between groups and pages', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    expect(rows()[0].textContent).toContain('系统')
    expect(rows()[0].textContent).toContain('平台管理员')
    expect(rows()[0].textContent).toContain('团队管理员')
    expect(rows()[1].textContent).toContain('菜单管理')
    expect(rows()[1].textContent).toContain('GateX')
    expect(rows()[1].textContent).toContain('/platform/portal-menus')

    click(button('portal-create-group'))
    await waitFor(() => !!$('[data-test=portal-group-form]'))
    expect(input('portal-key')).not.toBeNull()
    expect(input('portal-label-zh')).not.toBeNull()
    expect(input('portal-label-en')).not.toBeNull()
    expect(input('portal-icon')).not.toBeNull()
    expect(input('portal-app')).toBeNull()
    expect(input('portal-path')).toBeNull()
    expect(input('portal-parent')).toBeNull()
    expect(input('portal-capability')).toBeNull()
    click(button('portal-cancel'))
    await waitFor(() => !$('.drawer-panel'))

    click(button('portal-create-page'))
    await waitFor(() => !!$('[data-test=portal-page-form]'))
    expect($('#portal-parent')).not.toBeNull()
    for (const id of ['portal-key', 'portal-label-zh', 'portal-label-en', 'portal-icon', 'portal-path', 'portal-active-for', 'portal-capability', 'portal-sort-order']) {
      expect(input(id), id).not.toBeNull()
    }
    expect($('#portal-app')).not.toBeNull()
    expect($('#portal-app')!.textContent).toContain('请选择')
    for (const role of ['platform_admin', 'team_admin', 'team_member']) {
      expect($(`[data-test=portal-role-${role}]`)).not.toBeNull()
    }
  })

  it('offers an in-group add action on group rows', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    const groupMore = rows()[0].querySelector('[data-test=row-more]') as HTMLElement
    click(await menuItem(groupMore, '在该组新增菜单'))
    await waitFor(() => !!$('[data-test=portal-page-form]'))
    expect($('#portal-parent')!.textContent).toContain('系统')
  })

  it('filters the tree by text, app and role while keeping matching descendants', async () => {
    const pickFilter = async (id: string, label: string) => {
      click(document.getElementById(id))
      await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim() === label || o.textContent!.trim().endsWith(label)))
      click($$('[role=option]').find((o) => o.textContent!.trim() === label || o.textContent!.trim().endsWith(label)))
    }
    await open()
    await waitFor(() => rows().length === 2)
    setInput(input('portal-filter'), '菜单管理')
    await nextTick()
    expect(rows()).toHaveLength(2) // the group stays because its child matches
    setInput(input('portal-filter'), '不存在的菜单')
    await nextTick()
    expect(rows()).toHaveLength(0)
    setInput(input('portal-filter'), '')
    await pickFilter('portal-filter-app', 'AIStack')
    await nextTick()
    expect(rows()).toHaveLength(0)
    await pickFilter('portal-filter-app', '全部应用')
    await pickFilter('portal-filter-role', '平台管理员')
    await nextTick()
    expect(rows()).toHaveLength(2) // group and its page both list the role
    await pickFilter('portal-filter-role', '团队成员')
    await nextTick()
    expect(rows()).toHaveLength(0)
    await pickFilter('portal-filter-role', '全部角色')
    await pickFilter('portal-filter-status', '停用')
    await nextTick()
    expect(rows()).toHaveLength(0) // both menu rows are enabled
    await pickFilter('portal-filter-status', '启用')
    await nextTick()
    expect(rows()).toHaveLength(2)
  })

  it('shows the filtered empty state and reset clears all four local filters', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    setInput(input('portal-filter'), '  不存在的菜单  ')
    await pickOption('portal-filter-app', 'AIStack')
    await pickOption('portal-filter-role', '团队成员')
    await pickOption('portal-filter-status', '停用')
    await nextTick()
    expect(rows()).toHaveLength(0)
    expect($('[data-test=list-no-results]')).not.toBeNull()
    expect($('[data-test=list-empty]')).toBeNull()
    click($('[data-test=list-no-results] button'))
    await waitFor(() => rows().length === 2)
    expect(input('portal-filter')!.value).toBe('')
    for (const [id, label] of [['portal-filter-app', '全部应用'], ['portal-filter-role', '全部角色'], ['portal-filter-status', '全部状态']]) {
      expect(document.getElementById(id)!.textContent).toContain(label)
    }
    expect($('[data-test=list-no-results]')).toBeNull()
  })

  it('shows the pristine empty state for a genuinely empty source, without another create button', async () => {
    await open([])
    await waitFor(() => !!$('[data-test=list-empty]'))
    expect($('[data-test=list-empty]')!.textContent).toContain('还没有菜单，请先新增分组。')
    expect($('[data-test=list-empty] button')).toBeNull()
    expect($('[data-test=list-no-results]')).toBeNull()
    expect($('[data-test=list-error]')).toBeNull()
  })

  it('uses the QoS/GxDataTable actions mechanism for the header and every group/page row', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    const wrapper = $('[data-test=portal-menu-table] [data-test=tree-table]')!
    expect(wrapper.classList.contains('table-wrapper')).toBe(true)
    expect(wrapper.classList.contains('gx-table-root')).toBe(true)
    const header = $('[data-test=portal-menu-table] thead th:last-child')!
    expect(header.textContent).toBe('操作')
    expect(header.classList.contains('sticky-header-cell')).toBe(true)
    expect(header.classList.contains('sticky-col')).toBe(true)
    expect(header.classList.contains('sticky-col-right')).toBe(true)
    expect(header.style.width).toBe('72px')
    expect(header.style.minWidth).toBe('72px')

    for (const row of rows()) {
      const cell = row.querySelector('td:last-child') as HTMLTableCellElement
      expect(cell.querySelector('[data-test=row-actions]')).not.toBeNull()
      expect(cell.classList.contains('sticky-col')).toBe(true)
      expect(cell.classList.contains('sticky-col-right')).toBe(true)
      expect(cell.style.width).toBe('72px')
      expect(cell.style.minWidth).toBe('72px')
    }
  })

  it('validates app/path and refuses an enabled entry with no visible role', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    click(button('portal-create-page'))
    await waitFor(() => !!$('[data-test=portal-page-form]'))
    setInput(input('portal-key'), 'reports')
    setInput(input('portal-label-zh'), '报表')
    click(button('portal-save'))
    await flushPromises()
    expect(create).not.toHaveBeenCalled()
    expect($('[data-test=portal-app-error]')!.textContent).toContain('请选择所属应用')
    expect(input('portal-path')!.getAttribute('aria-invalid')).toBe('true')

    await pickOption('portal-app', 'GateX')
    setInput(input('portal-path'), '/reports')
    click($('[data-test=portal-role-platform_admin]'))
    await nextTick()
    click(button('portal-save'))
    await flushPromises()
    expect(create).not.toHaveBeenCalled()
    expect($('[data-test=portal-form-error]')!.textContent).toBe('启用菜单时至少选择一个可见角色')
  })

  it('serializes all three roles and legal path overrides, reports create errors, then saves and refreshes both trees', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    click(button('portal-create-page'))
    await waitFor(() => !!$('[data-test=portal-page-form]'))
    setInput(input('portal-key'), 'reports')
    setInput(input('portal-label-zh'), '报表')
    setInput(input('portal-label-en'), 'Reports')
    await pickOption('portal-icon', 'chartBar')
    await pickOption('portal-app', 'AIStack')
    setInput(input('portal-path'), '/admin/reports')
    click($('[data-test=portal-role-team_admin]'))
    click($('[data-test=portal-role-team_member]'))
    await nextTick()
    setInput(input('portal-path-for-platform_admin'), '/admin/platform-reports')
    setInput(input('portal-path-for-team_admin'), '/admin/team-reports')
    setInput(input('portal-path-for-team_member'), '   ')
    setInput(input('portal-active-for'), '/admin/reports, /admin/reports/:id')
    setInput(input('portal-capability'), 'reports:read')
    setInput(input('portal-sort-order'), '30')

    create.mockRejectedValueOnce({ message: 'key 已存在' })
    click(button('portal-save'))
    await waitFor(() => $('[data-test=portal-form-error]')?.textContent === 'key 已存在')
    expect(list).toHaveBeenCalledTimes(1)
    expect(publicMenu).not.toHaveBeenCalled()
    expect($('[data-test=portal-page-form]')).not.toBeNull()

    const created = { ...tree()[0].children![0], id: 3, parent_id: 1, key: 'reports' }
    create.mockResolvedValueOnce(created)
    click(button('portal-save'))
    await waitFor(() => !$('.drawer-panel'))
    expect(create).toHaveBeenCalledTimes(2)
    expect(create).toHaveBeenLastCalledWith({
      parent_id: 1,
      key: 'reports',
      labels: { 'zh-CN': '报表', 'en': 'Reports' },
      description: '',
      icon: 'chartBar',
      app: 'aistack',
      path: '/admin/reports',
      roles: ['platform_admin', 'team_admin', 'team_member'],
      path_for: { platform_admin: '/admin/platform-reports', team_admin: '/admin/team-reports' },
      active_for: ['/admin/reports', '/admin/reports/:id'],
      capability: 'reports:read',
      sort_order: 30,
      enabled: true
    })
    expect(list).toHaveBeenCalledTimes(2)
    expect(publicMenu).toHaveBeenCalledTimes(1)
    expect(toasts()).toContain('菜单已创建')
  })

  it('fully updates a page, keeps API errors in the drawer, and toggles enabled state', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    click(rowAction(2, 'edit'))
    await waitFor(() => !!$('[data-test=portal-page-form]'))
    expect($('#portal-app')!.tagName).toBe('BUTTON')
    expect($('#portal-app')!.textContent).toContain('GateX')
    expect(input('portal-path')!.value).toBe('/platform/portal-menus')
    expect(input('portal-label-en')!.value).toBe('Menu management')
    setInput(input('portal-label-zh'), 'Portal 菜单')

    update.mockRejectedValueOnce({ message: '版本冲突' })
    click(button('portal-save'))
    await waitFor(() => $('[data-test=portal-form-error]')?.textContent === '版本冲突')
    expect($('.drawer-panel')).not.toBeNull()

    update.mockResolvedValue(tree()[0].children![0])
    click(button('portal-save'))
    await waitFor(() => !$('.drawer-panel'))
    expect(update).toHaveBeenLastCalledWith(2, expect.objectContaining({
      parent_id: 1,
      app: 'gatex',
      path: '/platform/portal-menus',
      labels: { 'zh-CN': 'Portal 菜单', 'en': 'Menu management' },
      roles: ['platform_admin'],
      enabled: true
    }))
    const body = update.mock.calls[1][1]
    expect(body).not.toHaveProperty('id')
    expect(body).not.toHaveProperty('children')
    expect(body).not.toHaveProperty('created_at')
    expect(body).not.toHaveProperty('updated_at')

    click(button('portal-enabled-2'))
    await waitFor(() => update.mock.calls.length === 3)
    expect(update.mock.calls[2][1]).toMatchObject({ enabled: false, app: 'gatex', path: '/platform/portal-menus' })
    expect(publicMenu).toHaveBeenCalledTimes(2)
    expect(toasts()).toContain('菜单状态已更新')
  })

  it('confirms deletes, surfaces a refused group delete, and refreshes after a page delete', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    click(await menuItem(rows()[0].querySelector('[data-test=row-more]') as HTMLElement, '删除'))
    await waitFor(() => !!$$('.modal-content [data-test=confirm-ok]').at(-1))
    expect($('.modal-content')!.textContent).toContain('系统')
    del.mockRejectedValueOnce({ message: '请先删除子页面' })
    click($$('.modal-content [data-test=confirm-ok]').at(-1)!)
    await waitFor(() => del.mock.calls.length === 1)
    expect(del).toHaveBeenCalledWith(1)
    expect(toasts()).toContain('请先删除子页面')
    expect(rows()).toHaveLength(2)
    await waitFor(() => !$$('.modal-content [data-test=confirm-ok]').length)

    click(await menuItem(rows()[1].querySelector('[data-test=row-more]') as HTMLElement, '删除'))
    await waitFor(() => !!$$('.modal-content [data-test=confirm-ok]').at(-1))
    del.mockResolvedValueOnce(undefined)
    click($$('.modal-content [data-test=confirm-ok]').at(-1)!)
    await waitFor(() => del.mock.calls.length === 2)
    expect(del).toHaveBeenLastCalledWith(2)
    await waitFor(() => list.mock.calls.length === 2)
    expect(publicMenu).toHaveBeenCalledTimes(1)
    expect(toasts()).toContain('菜单已删除')
  })

  it('keeps old rows and the outer Alert when a refresh fails', async () => {
    await open()
    await waitFor(() => rows().length === 2)
    update.mockResolvedValue(tree()[0].children![0])
    list.mockRejectedValueOnce({ message: '刷新失败，请重试' })
    click(button('portal-enabled-2'))
    await waitFor(() => $('[data-test=portal-load-error]')?.textContent?.includes('刷新失败，请重试') === true)
    expect(rows()).toHaveLength(2)
    expect($('[data-test=list-error]')).toBeNull()
  })

  it('shows only the standard list error on an initial failure and retries it', async () => {
    list.mockRejectedValueOnce({ message: '管理树读取失败' })
    await open()
    await waitFor(() => $('[data-test=list-error]')?.textContent?.includes('管理树读取失败') === true)
    expect($('[data-test=portal-load-error]')).toBeNull()
    expect($('[data-test=list-empty]')).toBeNull()
    expect($('[data-test=list-no-results]')).toBeNull()
    click($('[data-test=list-error] button'))
    await waitFor(() => rows().length === 2)
    expect(list).toHaveBeenCalledTimes(2)
    expect($('[data-test=list-error]')).toBeNull()
  })
})
