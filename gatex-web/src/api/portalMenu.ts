/** The Portal's menu (backend/internal/gatex/httpapi/handlers_menu.go), already filtered for the caller's role. */
import { http } from './http'
import type { Role } from './types'

export interface PortalMenuEntry {
  key: string
  labels: Record<string, string>
  icon: string
  /** The sidebar header icon tooltip text. */
  description?: string
  /** A page's full Portal path (/app/gatex/…, /app/aistack/…); a group has children instead. */
  path?: string | null
  active_for?: string[]
  children?: PortalMenuEntry[]
}

export async function getPortalMenu(): Promise<PortalMenuEntry[]> {
  return (await http.get<{ role: string; items: PortalMenuEntry[] }>('/gatex/team/menu')).data.items
}

export type PortalMenuApp = '' | 'gatex' | 'aistack'
export type PortalMenuPathFor = Partial<Record<Role, string>>

export interface AdminPortalMenu {
  id: number
  parent_id: number | null
  key: string
  labels: Record<string, string>
  icon: string
  description: string
  app: PortalMenuApp
  path: string | null
  roles: Role[]
  path_for: PortalMenuPathFor
  active_for: string[]
  capability: string
  sort_order: number
  enabled: boolean
  created_at: string
  updated_at: string
  children: AdminPortalMenu[]
}

export type AdminPortalMenuInput = Omit<AdminPortalMenu, 'id' | 'children' | 'created_at' | 'updated_at'>

const ADMIN_PATH = '/gatex/admin/portal-menus'

export async function listAdminPortalMenus(): Promise<AdminPortalMenu[]> {
  return (await http.get<{ items: AdminPortalMenu[] }>(ADMIN_PATH)).data.items
}

export async function createAdminPortalMenu(body: AdminPortalMenuInput): Promise<AdminPortalMenu> {
  return (await http.post<AdminPortalMenu>(ADMIN_PATH, body)).data
}

export async function updateAdminPortalMenu(id: number, body: AdminPortalMenuInput): Promise<AdminPortalMenu> {
  return (await http.put<AdminPortalMenu>(`${ADMIN_PATH}/${id}`, body)).data
}

export async function deleteAdminPortalMenu(id: number): Promise<void> {
  await http.delete(`${ADMIN_PATH}/${id}`)
}
