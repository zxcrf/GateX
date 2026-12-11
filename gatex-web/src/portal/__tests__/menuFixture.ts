import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import type { PortalMenuEntry } from '@/api/portalMenu'
import type { Role } from '@/api/types'
import { i18n } from '@/i18n'

interface FileEntry extends PortalMenuEntry {
  label_key?: string
  roles?: Role[]
  path_for?: Partial<Record<Role, string>>
  children?: FileEntry[]
}

// The server's own file, so the tests see the menu that ships (vitest runs in gatex-web).
const file = JSON.parse(readFileSync(resolve('../backend/internal/gatex/httpapi/portal_menu.json'), 'utf8')) as FileEntry[]

/** What GET /gatex/team/menu answers for a role (menuFor, handlers_menu.go). */
export function menuAnswer(role: Role, entries: FileEntry[] = file): PortalMenuEntry[] {
  return entries
    .filter((e) => !e.roles || e.roles.includes(role))
    .map(({ roles: _roles, path_for, children, ...e }) => ({
      ...e,
      // The backend now resolves the shipping translation file into labels; older fixture JSON has label_key only.
      labels: e.labels ?? { 'zh-CN': e.label_key ? i18n.global.t(e.label_key, 'zh-CN') : '' },
      ...(e.path ? { path: path_for?.[role] ?? e.path } : {}),
      ...(children ? { children: menuAnswer(role, children) } : {})
    }))
    .filter((e) => !e.children || e.children.length > 0)
}
