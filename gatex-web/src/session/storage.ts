/**
 * The ONLY module (besides the verbatim api/tokenRefresh.ts) that touches localStorage.
 *
 * Upstream-owned keys (shared with the /console/ SPA): auth_token, refresh_token,
 * token_expires_at, auth_user. GateX-owned keys: gatex:session, gatex:member.
 * Never writes upstream's `theme` or `sub2api_locale`.
 */
import type { CurrentMember, GatexLoginResponse, TokenPair, UpstreamUser } from '@/api/types'

export const UPSTREAM_KEYS = {
  token: 'auth_token',
  refresh: 'refresh_token',
  expiresAt: 'token_expires_at',
  user: 'auth_user'
} as const
export const GATEX_SESSION_KEY = 'gatex:session'
export const GATEX_MEMBER_KEY = 'gatex:member'
/** `session_token` when the sign-in is the cookie shared with AIStack (backend authsvc/shared.go). */
export const SHARED_SESSION_TOKEN = 'cookie'

export type GatexSessionState = Pick<GatexLoginResponse, 'session_token' | 'expires_at' | 'user' | 'memberships'>

function get(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function set(key: string, value: string): void {
  try {
    localStorage.setItem(key, value)
  } catch {
    // storage unavailable: session simply will not persist
  }
}

function remove(key: string): void {
  try {
    localStorage.removeItem(key)
  } catch {
    // ignore
  }
}

function readJSON<T>(key: string): T | null {
  const raw = get(key)
  if (!raw) return null
  try {
    return JSON.parse(raw) as T
  } catch {
    return null
  }
}

// ---- upstream (shared with /console/) ----

export function getAuthToken(): string | null {
  return get(UPSTREAM_KEYS.token)
}

export function getRefreshToken(): string | null {
  return get(UPSTREAM_KEYS.refresh)
}

export function getTokenExpiresAt(): number | null {
  const raw = get(UPSTREAM_KEYS.expiresAt)
  if (!raw) return null
  const n = Number(raw)
  return Number.isFinite(n) ? n : null
}

export function getUpstreamUser(): UpstreamUser | null {
  return readJSON<UpstreamUser>(UPSTREAM_KEYS.user)
}

/**
 * Commit an upstream session. Order matters: refresh_token is written LAST because other tabs
 * (and tokenRefresh.ts) treat its change as the commit marker.
 */
export function writeUpstreamSession(
  tokens: Pick<TokenPair, 'access_token' | 'refresh_token' | 'expires_in'>,
  user: UpstreamUser
): void {
  set(UPSTREAM_KEYS.token, tokens.access_token)
  if (!tokens.refresh_token) {
    // The sign-in shared with AIStack: it is renewed through its cookies (api/http.ts).
    remove(UPSTREAM_KEYS.refresh)
    remove(UPSTREAM_KEYS.expiresAt)
    set(UPSTREAM_KEYS.user, JSON.stringify(user))
    return
  }
  set(UPSTREAM_KEYS.expiresAt, String(Date.now() + (tokens.expires_in ?? 0) * 1000))
  set(UPSTREAM_KEYS.user, JSON.stringify(user))
  set(UPSTREAM_KEYS.refresh, tokens.refresh_token)
}

/** Update only the user JSON (periodic /auth/me poll). */
export function writeUpstreamUser(user: UpstreamUser): void {
  set(UPSTREAM_KEYS.user, JSON.stringify(user))
}

export function hasUpstreamKeys(): boolean {
  return !!(get(UPSTREAM_KEYS.token) || get(UPSTREAM_KEYS.refresh) || get(UPSTREAM_KEYS.user))
}

/** True when an upstream identity is stored that does not belong to the stored GateX member. */
export function isIdentityMismatched(): boolean {
  const user = getUpstreamUser()
  if (!user) return false
  const m = readMember()
  return !m || m.native_user_id !== user.id
}

export function clearUpstreamSession(): void {
  remove(UPSTREAM_KEYS.token)
  remove(UPSTREAM_KEYS.refresh)
  remove(UPSTREAM_KEYS.expiresAt)
  remove(UPSTREAM_KEYS.user)
}

// ---- GateX-owned ----

export function readGatexSession(): GatexSessionState | null {
  const s = readJSON<GatexSessionState>(GATEX_SESSION_KEY)
  return s && typeof s.session_token === 'string' && s.session_token ? s : null
}

export function writeGatexSession(session: GatexSessionState): void {
  set(GATEX_SESSION_KEY, JSON.stringify(session))
}

export function getGatexSessionToken(): string | null {
  return readGatexSession()?.session_token ?? null
}

export function readMember(): CurrentMember | null {
  return readJSON<CurrentMember>(GATEX_MEMBER_KEY)
}

export function writeMember(member: CurrentMember): void {
  set(GATEX_MEMBER_KEY, JSON.stringify(member))
}

export function clearMember(): void {
  remove(GATEX_MEMBER_KEY)
}

// ---- GateX ops agent (per-user remembered model/key selection) ----

export interface OpsAgentSelection {
  model: string
  keyId: number | null
}

const OPS_AGENT_SELECTION_PREFIX = 'gatex:ops-agent:selection:'

function opsAgentSelectionKey(ownerId: number | string): string {
  return `${OPS_AGENT_SELECTION_PREFIX}${ownerId}`
}

export function getOpsAgentSelection(ownerId: number | string): OpsAgentSelection | null {
  const raw = readJSON<unknown>(opsAgentSelectionKey(ownerId))
  if (!raw || typeof raw !== 'object') return null
  const v = raw as { model?: unknown; keyId?: unknown }
  if (typeof v.model !== 'string') return null
  const keyId = typeof v.keyId === 'number' && Number.isFinite(v.keyId) && v.keyId > 0 ? v.keyId : null
  return { model: v.model, keyId }
}

export function setOpsAgentSelection(ownerId: number | string, selection: OpsAgentSelection): void {
  set(opsAgentSelectionKey(ownerId), JSON.stringify(selection))
}

/** Clears all six keys. */
export function clearAll(): void {
  clearUpstreamSession()
  remove(GATEX_SESSION_KEY)
  remove(GATEX_MEMBER_KEY)
}
