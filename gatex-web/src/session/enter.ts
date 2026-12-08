import type { Router } from 'vue-router'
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

/** Navigate to a (sanitised) redirect target, or the dashboard of the role. */
export async function goToRedirect(router: Router, raw: unknown): Promise<void> {
  const session = useSessionStore()
  await router.replace(resolveRedirect(raw, dashboardHome(session.roles)))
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
    pageNav.assign(router.resolve(resolveRedirect(opts.redirect, dashboardHome(session.roles))).href)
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
