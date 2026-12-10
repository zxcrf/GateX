/** The Portal's menu (backend/internal/gatex/httpapi/handlers_menu.go), already filtered for the caller's role. */
import { http } from './http'

export interface PortalMenuEntry {
  key: string
  label_key: string
  icon: string
  /** A page's full Portal path (/app/gatex/…, /app/aistack/…); a group has children instead. */
  path?: string
  active_for?: string[]
  children?: PortalMenuEntry[]
}

export async function getPortalMenu(): Promise<PortalMenuEntry[]> {
  return (await http.get<{ role: string; items: PortalMenuEntry[] }>('/gatex/team/menu')).data.items
}
