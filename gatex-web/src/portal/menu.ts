import type { PortalMenuEntry } from '@/api/portalMenu'
import type { GxIconName } from '@/components/icons'
import type { MenuItem } from '@/navigation/menu'
import { defaultPortalConfig } from './config'
import { i18n } from '@/i18n'

export function gatexPortalPath(path: string, routePrefix = defaultPortalConfig.apps.gatex.routePrefix): string {
  return `${routePrefix}${path}`
}

/** The description of the menu entry whose full path is `path` (a page's ⓘ tooltip text). */
export function menuDescriptionFor(entries: PortalMenuEntry[], path: string): string {
  for (const entry of entries) {
    if (entry.path === path && entry.description) return entry.description
    if (entry.children) {
      const found = menuDescriptionFor(entry.children, path)
      if (found) return found
    }
  }
  return ''
}

/**
 * The database-backed Portal menu as the sidebar draws it. Entries, their order and visibility come from
 * portal_menu_items; names come from labels for the current locale. Page destinations already carry the full
 * prefixes derived by the backend from the deployment config, so nothing is remapped here.
 */
export function toMenuItems(entries: PortalMenuEntry[], locale: string = i18n.global.locale.value): MenuItem[] {
  return entries.map((e) => ({
    key: e.key,
    labelKey: e.key,
    label: e.labels[locale] ?? e.labels['zh-CN'] ?? e.key,
    icon: e.icon as GxIconName,
    ...(e.description ? { description: e.description } : {}),
    ...(e.path ? { to: e.path } : {}),
    ...(e.active_for ? { activeFor: e.active_for } : {}),
    ...(e.children ? { children: toMenuItems(e.children, locale) } : {})
  }))
}
