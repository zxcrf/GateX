/**
 * The ONLY module that knows the GateX auth contract. Source of truth:
 * backend/internal/gatex/httpapi (api.go route table, handlers_auth.go, handlers_team.go, errors.go).
 */
import { SHARED_SESSION_TOKEN } from '@/session/storage'
import { http } from './http'
import type {
  CaptchaProof,
  GatexLoginResponse,
  GatexUser,
  LoginCaptchaQuestion,
  LoginOptions,
  Membership,
  SelectTeamResponse,
  TeamContext,
  UpstreamUser
} from './types'

/**
 * Errors: 401 INVALID_CREDENTIALS; 403 GATEX_CHALLENGE_REQUIRED (`data` = CaptchaChallenge: resend with
 * a proof); 400 GATEX_CAPTCHA_REQUIRED / GATEX_CAPTCHA_INVALID (the arithmetic question: `captcha_id` and
 * `captcha_answer` ride in the proof; every attempt that names a question uses it up); 429
 * GATEX_TOO_MANY_ATTEMPTS; 429 without code/reason from the route limiter (Retry-After);
 * a rejected proof answers with upstream's own reason (e.g. 400 TURNSTILE_VERIFICATION_FAILED).
 */
export async function login(email: string, password: string, proof: CaptchaProof = {}): Promise<GatexLoginResponse> {
  return (await http.post<GatexLoginResponse>('/gatex/auth/login', { email, password, ...proof })).data
}

/** How the sign-in is protected (no login needed): the captcha provider and whether it is asked on every login. */
export async function getLoginOptions(signal?: AbortSignal): Promise<LoginOptions> {
  return (await http.get<LoginOptions>('/gatex/auth/login-options', { signal })).data
}

/**
 * A fresh arithmetic question (201), single use and valid for `expires_in` seconds. Errors: 429
 * GATEX_CAPTCHA_RATE_LIMITED (Retry-After), 404 GATEX_CAPTCHA_DISABLED (the provider is not `math`),
 * 503 GATEX_CAPTCHA_UNAVAILABLE.
 */
export async function createLoginCaptcha(signal?: AbortSignal): Promise<LoginCaptchaQuestion> {
  return (await http.post<LoginCaptchaQuestion>('/gatex/auth/captcha', undefined, { signal })).data
}

export async function listMemberships(): Promise<Membership[]> {
  return (await http.get<Membership[]>('/gatex/auth/memberships')).data
}

/**
 * Errors: 403 PASSWORD_CHANGE_REQUIRED, 409 GATEX_BACKEND_MODE, 400 TOTP_REQUIRED (code needed),
 * 400 TOTP_INVALID (wrong code), 429 TOTP_TOO_MANY_ATTEMPTS, 429 GATEX_TOO_MANY_SESSIONS,
 * 404 GATEX_MEMBER_NOT_FOUND, 401 GATEX_SESSION_INVALID.
 */
export async function selectTeam(
  memberId: number,
  totpCode?: string,
  previousRefreshToken?: string | null
): Promise<SelectTeamResponse> {
  const body: { member_id: number; totp_code?: string; previous_refresh_token?: string } = { member_id: memberId }
  if (totpCode) body.totp_code = totpCode
  if (previousRefreshToken) body.previous_refresh_token = previousRefreshToken
  return (await http.post<SelectTeamResponse>('/gatex/auth/select-team', body)).data
}

export async function logout(): Promise<void> {
  await http.post('/gatex/auth/logout', {})
}

/** Errors (all 400): INVALID_OLD_PASSWORD, INVALID_PASSWORD (new one is not 8..72 bytes), PASSWORD_UNCHANGED. */
export async function changePassword(oldPassword: string, newPassword: string): Promise<void> {
  await http.post('/gatex/auth/change-password', { old: oldPassword, new: newPassword })
}

export async function getMe(): Promise<GatexUser> {
  return (await http.get<GatexUser>('/gatex/auth/me')).data
}

export async function patchMe(patch: { display_name: string }): Promise<GatexUser> {
  return (await http.patch<GatexUser>('/gatex/auth/me', patch)).data
}

/**
 * GET /gatex/team/context (upstream JWT). With `accessToken` the call is pinned to that token.
 * `recover: false` (default with a token) also skips the 401 recovery: the token of a selection that
 * is not stored yet. `recover: true` pins the token but keeps the normal 401 handling (polls).
 */
export async function getTeamContext(accessToken?: string, opts: { recover?: boolean } = {}): Promise<TeamContext> {
  const config = accessToken ? { headers: { Authorization: `Bearer ${accessToken}` }, skipAuthHandling: !opts.recover } : undefined
  return (await http.get<TeamContext>('/gatex/team/context', config)).data
}

/**
 * The person the cookie shared with AIStack signs in, whichever of the two signed them in; rejects without one.
 * Only where `login-options` says `shared_session`.
 */
export async function getSharedSession(): Promise<{ user: GatexUser; memberships: Membership[] }> {
  const config = { headers: { Authorization: `Bearer ${SHARED_SESSION_TOKEN}` }, skipAuthHandling: true }
  const user = (await http.get<GatexUser>('/gatex/auth/me', config)).data
  return { user, memberships: (await http.get<Membership[]>('/gatex/auth/memberships', config)).data }
}

// ---- existing upstream endpoints (mirrors frontend/src/api/auth.ts) ----

/** GET /auth/me with an explicit access token (the new token is not stored yet). */
export async function fetchUpstreamMe(accessToken: string): Promise<UpstreamUser> {
  const res = await http.get<UpstreamUser & { run_mode?: string }>('/auth/me', {
    headers: { Authorization: `Bearer ${accessToken}` },
    skipAuthHandling: true
  })
  const { run_mode: _runMode, ...user } = res.data
  return user as UpstreamUser
}

/**
 * GET /auth/me for the periodic freshness poll (goes through 401 handling). The caller pins the
 * token it read, so the answer is known to describe that token and not one stored meanwhile.
 */
export async function fetchCurrentUpstreamUser(accessToken?: string): Promise<UpstreamUser> {
  const config = accessToken ? { headers: { Authorization: `Bearer ${accessToken}` } } : undefined
  const res = await http.get<UpstreamUser & { run_mode?: string }>('/auth/me', config)
  const { run_mode: _runMode, ...user } = res.data
  return user as UpstreamUser
}

/** Revoke the upstream refresh token; errors are ignored by callers. */
export async function revokeUpstreamRefreshToken(refreshToken: string): Promise<void> {
  await http.post('/auth/logout', { refresh_token: refreshToken }, { skipAuthHandling: true })
}
