import type { PortalMenuEntry } from '@/api/portalMenu'
import type { GxIconName } from '@/components/icons'
import type { MenuItem } from '@/navigation/menu'

export function gatexPortalPath(path: string): string {
  return `/app/gatex${path}`
}

/**
 * The server's menu as the sidebar draws it. Which entries there are, their order and who sees them is the
 * server's (backend/internal/gatex/httpapi/portal_menu.json); the names come from this app's i18n.
 */
export function toMenuItems(entries: PortalMenuEntry[]): MenuItem[] {
  return entries.map((e) => ({
    key: e.key,
    labelKey: e.label_key,
    icon: e.icon as GxIconName,
    ...(e.path ? { to: e.path } : {}),
    ...(e.active_for ? { activeFor: e.active_for } : {}),
    ...(e.children ? { children: toMenuItems(e.children) } : {})
  }))
}
