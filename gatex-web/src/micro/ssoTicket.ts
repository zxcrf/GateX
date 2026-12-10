import { issueSSOTicket, type SSOTicket } from '@/api/gatexAuth'

/** A ticket is renewed this long before it expires, so a request never carries one that dies in flight. */
const RENEW_BEFORE_MS = 30_000
/** How long "SSO is off" (404) is remembered before asking again. */
const OFF_RECHECK_MS = 60_000

export type TicketProvider = (options?: { force?: boolean }) => Promise<string>

/**
 * The ticket an embedded app (AIStack) sends as its Bearer token. It is cached per team selection:
 * `scope()` names the current one (the member id), and a different value means a team switch, after
 * which the cached ticket is never handed out again. Concurrent callers share one request.
 *
 * With gatex.sso off the endpoint is absent (404): the provider answers "" and the embedded app keeps
 * its own session (in development, the AIStack dev auto-login).
 */
export function createTicketProvider(
  scope: () => string | number | undefined,
  issue: () => Promise<SSOTicket> = issueSSOTicket,
  now: () => number = Date.now
): TicketProvider {
  let cached: { scope: string; token: string; expiresAt: number } | null = null
  let inflight: { scope: string; promise: Promise<string> } | null = null

  return async (options = {}) => {
    const current = String(scope() ?? '')
    if (!options.force && cached && cached.scope === current && cached.expiresAt - RENEW_BEFORE_MS > now()) {
      return cached.token
    }
    if (inflight && inflight.scope === current) return inflight.promise
    const promise = issue()
      .then(
        (t) => {
          cached = { scope: current, token: t.token, expiresAt: Date.parse(t.expires_at) }
          return t.token
        },
        (err: unknown) => {
          if ((err as { status?: number } | null)?.status !== 404) throw err
          cached = { scope: current, token: '', expiresAt: now() + OFF_RECHECK_MS + RENEW_BEFORE_MS }
          return ''
        }
      )
      .finally(() => {
        if (inflight?.promise === promise) inflight = null
      })
    inflight = { scope: current, promise }
    return promise
  }
}
