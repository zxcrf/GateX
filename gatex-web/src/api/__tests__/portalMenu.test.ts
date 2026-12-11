import { beforeEach, describe, expect, it, vi } from 'vitest'
import { http } from '@/api/http'
import {
  createAdminPortalMenu,
  deleteAdminPortalMenu,
  getPortalMenu,
  listAdminPortalMenus,
  updateAdminPortalMenu,
  type AdminPortalMenu,
  type AdminPortalMenuInput
} from '@/api/portalMenu'

vi.mock('@/api/http', () => ({
  http: { get: vi.fn(), post: vi.fn(), put: vi.fn(), delete: vi.fn() }
}))

const get = vi.mocked(http.get)
const post = vi.mocked(http.post)
const put = vi.mocked(http.put)
const del = vi.mocked(http.delete)
const response = <T>(data: T) => ({ data }) as never

const input: AdminPortalMenuInput = {
  parent_id: 10,
  key: 'models',
  labels: { 'zh-CN': '模型部署', 'en': 'Model deployments' },
  icon: 'serverNode',
  description: '',
  app: 'gatex',
  path: '/platform/models',
  roles: ['platform_admin', 'team_admin', 'team_member'],
  path_for: { team_admin: '/team/models' },
  active_for: ['/platform/models'],
  capability: 'models:read',
  sort_order: 20,
  enabled: true
}

const item: AdminPortalMenu = {
  ...input,
  id: 11,
  created_at: '2026-12-11T08:00:00Z',
  updated_at: '2026-12-11T08:00:00Z',
  children: []
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('Portal menu API', () => {
  it('reads the role-filtered public tree including localized labels', async () => {
    const publicItem = { key: 'models', labels: { 'zh-CN': '模型' }, icon: 'grid', path: '/app/gatex/models' }
    get.mockResolvedValue(response({ role: 'team_member', items: [publicItem] }))
    await expect(getPortalMenu()).resolves.toEqual([publicItem])
    expect(get).toHaveBeenCalledWith('/gatex/team/menu')
  })

  it('lists the complete admin tree', async () => {
    get.mockResolvedValue(response({ items: [item] }))
    await expect(listAdminPortalMenus()).resolves.toEqual([item])
    expect(get).toHaveBeenCalledWith('/gatex/admin/portal-menus')
  })

  it('creates and fully updates menu entries without transport-only fields', async () => {
    post.mockResolvedValue(response(item))
    put.mockResolvedValue(response(item))
    await expect(createAdminPortalMenu(input)).resolves.toEqual(item)
    await expect(updateAdminPortalMenu(11, input)).resolves.toEqual(item)
    expect(post).toHaveBeenCalledWith('/gatex/admin/portal-menus', input)
    expect(put).toHaveBeenCalledWith('/gatex/admin/portal-menus/11', input)
    expect(input).not.toHaveProperty('id')
    expect(input).not.toHaveProperty('children')
    expect(input).not.toHaveProperty('created_at')
    expect(input).not.toHaveProperty('updated_at')
  })

  it('deletes an entry by id', async () => {
    del.mockResolvedValue(response(undefined))
    await expect(deleteAdminPortalMenu(11)).resolves.toBeUndefined()
    expect(del).toHaveBeenCalledWith('/gatex/admin/portal-menus/11')
  })
})
