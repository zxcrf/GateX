import type { Router } from 'vue-router'
import type { Role } from '@/api/types'
import { dashboardHome, MY_DASHBOARD } from '@/navigation/home'
import { isAuthPagePath, sanitizeRedirect } from '@/router/redirect'
import { useSessionStore } from '@/stores/session'

/** Indirection so tests can observe full-page navigations. */
export const pageNav = {
  assign: (url: string): void => window.location.assign(url),
  reload: (): void => window.location.reload()
}

function queryRedirect(router: Router): unknown {
  const r = router.currentRoute.value.query.redirect
  return Array.isArray(r) ? r[0] : r
}

/**
 * Sanitised redirect target, or `fallback` (the dashboard view of the person's role, see navigation/home.ts).
 * A target in the hidden upstream console counts as no target.
 */
export function resolveRedirect(raw: unknown, fallback: string = MY_DASHBOARD): string {
  const target = sanitizeRedirect(raw)
  return target && !isAuthPagePath(target.split(/[?#]/)[0]) ? target : fallback
}

/**
 * A redirect target a person may actually open. `/platform/*` and other admin-only targets are
 * resolved by the route table: if the target requires roles the person lacks, fall back to the
 * dashboard view of their role instead of sending them to /403 after login.
 */
export function roleSafeRedirect(
  router: Router,
  rawTarget: string,
  session: { roles: Role[]; hasMember: boolean }
): string {
  const fallback = dashboardHome(session.roles)
  if (!rawTarget || isAuthPagePath(rawTarget.split(/[?#]/)[0])) return fallback
  const resolved = router.resolve(rawTarget)
  const meta = resolved.matched.at(-1)?.meta
  if (!meta || (meta.access === 'member' && !session.hasMember)) return fallback
  if (meta.roles && meta.roles.length > 0 && !meta.roles.some((role) => session.roles.includes(role))) return fallback
  return rawTarget
}

/** Navigate to a (sanitised) redirect target, or the dashboard of the role. */
export async function goToRedirect(router: Router, raw: unknown): Promise<void> {
  const session = useSessionStore()
  const target = resolveRedirect(raw, dashboardHome(session.roles))
  await router.replace(roleSafeRedirect(router, target, session))
}

/**
 * The single "pick a team" path, used by /select-team, auto-select and the team switcher.
 * With a live team session (a switch) the app does a full page load into the target so every page
 * and other tabs re-read state under the new identity; the first selection navigates in-app.
 */
export async function selectTeamAndEnter(
  router: Router,
  memberId: number,
  opts: { totpCode?: string; redirect?: unknown } = {}
): Promise<void> {
  const session = useSessionStore()
  const wasLive = session.hasMember
  await session.selectTeam(memberId, opts.totpCode)
  if (wasLive) {
    // A route path; the page URL carries the context path (router base).
    const target = roleSafeRedirect(router, resolveRedirect(opts.redirect, dashboardHome(session.roles)), session)
    pageNav.assign(router.resolve(target).href)
    return
  }
  await goToRedirect(router, opts.redirect)
}

/**
 * After login / password change: a single membership is selected automatically, otherwise the
 * user picks one. A pending must_change_password goes to /select-team, which shows the form first.
 */
export async function enterApp(router: Router): Promise<void> {
  const session = useSessionStore()
  const redirect = queryRedirect(router)
  const query = typeof redirect === 'string' ? { redirect } : {}
  if (!session.mustChangePassword && session.memberships.length === 1) {
    try {
      await selectTeamAndEnter(router, session.memberships[0].member_id, { redirect })
      return
    } catch {
      // fall through to manual selection, which surfaces the error
    }
  }
  await router.replace({ name: 'select-team', query })
}
