import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import type { PortalMenuEntry } from '@/api/portalMenu'
import type { Role } from '@/api/types'

interface FileEntry extends PortalMenuEntry {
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
      ...(e.path ? { path: path_for?.[role] ?? e.path } : {}),
      ...(children ? { children: menuAnswer(role, children) } : {})
    }))
    .filter((e) => !e.children || e.children.length > 0)
}
