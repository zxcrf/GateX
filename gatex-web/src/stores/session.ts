import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import * as gatexAuth from '@/api/gatexAuth'
import { refreshAuthTokens } from '@/api/tokenRefresh'
import { i18n } from '@/i18n'
import type { CaptchaProof, CurrentMember, Membership, RequestLogCaps, Role, TeamContext, UpstreamUser } from '@/api/types'
import * as storage from '@/session/storage'
import type { GatexSessionState } from '@/session/storage'

/** Proactive refresh lead time (mirrors frontend/src/stores/auth.ts:23). */
export const TOKEN_REFRESH_BUFFER_MS = 120 * 1000
/** Upstream user poll interval (mirrors frontend/src/stores/auth.ts:22). */
export const USER_POLL_INTERVAL_MS = 60 * 1000
/** How long a sign-in taken over from AIStack is kept here without asking (AIStack's refresh_ttl). */
const SHARED_SESSION_MS = 720 * 3600 * 1000

function isExpired(expiresAt: string | number): boolean {
  const ms = typeof expiresAt === 'number' ? (expiresAt < 1e12 ? expiresAt * 1000 : expiresAt) : Date.parse(expiresAt)
  return Number.isFinite(ms) && ms <= Date.now()
}

/** `request_log` of the team context, normalised (a server without the request log sends nothing). */
const requestLogOf = (context: TeamContext): RequestLogCaps => ({
  enabled: context.request_log?.enabled === true,
  can_read_team: context.request_log?.can_read_team === true
})

/** Identity epoch shared with http.ts through hooks; not reactive on purpose. */
let epoch = 0
export const getEpoch = (): number => epoch

export const useSessionStore = defineStore('session', () => {
  const gatex = ref<GatexSessionState | null>(null)
  const member = ref<CurrentMember | null>(null)
  const upstreamUser = ref<UpstreamUser | null>(null)
  const hasUpstreamToken = ref(false)
  const restored = ref(false)

  let refreshTimer: ReturnType<typeof setTimeout> | null = null
  let pollTimer: ReturnType<typeof setInterval> | null = null
  let recovering: Promise<boolean> | null = null
  /** Bumped by every profile refresh and by a save of the display name (see refreshProfile). */
  let profileSeq = 0

  const isAuthenticated = computed(() => gatex.value !== null)
  /** The upstream identity belongs to the current GateX member: the only state the shell may render. */
  const verified = computed(
    () =>
      hasUpstreamToken.value &&
      upstreamUser.value !== null &&
      member.value !== null &&
      member.value.native_user_id === upstreamUser.value.id
  )
  const hasMember = verified
  /** `platform` of /gatex/team/context. The member role is team_admin for the platform admin too. */
  const isPlatformAdmin = computed(() => verified.value && member.value?.platform === true)
  /** `higress_import` of /gatex/team/context: 「Higress 迁移」 is switched on in the server configuration (off by default). */
  const higressImport = computed(() => isPlatformAdmin.value && member.value?.higress_import === true)
  const memberships = computed<Membership[]>(() => gatex.value?.memberships ?? [])
  const mustChangePassword = computed(() => gatex.value?.user.must_change_password === true)
  const displayName = computed(() => gatex.value?.user.display_name || gatex.value?.user.email || '')
  /** platform_admin comes from the team context's `platform` flag; team roles from the current member. */
  const roles = computed<Role[]>(() => {
    const r: Role[] = []
    if (!verified.value) return r
    if (isPlatformAdmin.value) r.push('platform_admin')
    r.push(member.value!.role)
    return r
  })

  function syncFromStorage(): void {
    const s = storage.readGatexSession()
    gatex.value = s && !isExpired(s.expires_at) ? s : null
    // Never render the shell with an upstream identity that is not the member's.
    if (gatex.value && storage.isIdentityMismatched()) storage.clearUpstreamSession()
    hasUpstreamToken.value = !!storage.getAuthToken()
    upstreamUser.value = storage.getUpstreamUser()
    member.value = storage.readMember()
  }

  function stopRefreshTimer(): void {
    if (refreshTimer) clearTimeout(refreshTimer)
    refreshTimer = null
  }

  async function performRefresh(): Promise<void> {
    if (!storage.getRefreshToken()) return
    const startEpoch = epoch
    try {
      await refreshAuthTokens({ isCurrent: () => epoch === startEpoch })
      if (epoch === startEpoch) scheduleRefresh()
    } catch {
      // Like upstream: do not clear anything here; the 401 handler in http.ts decides.
    }
  }

  function scheduleRefresh(): void {
    stopRefreshTimer()
    const expiresAt = storage.getTokenExpiresAt()
    if (expiresAt === null || !storage.getRefreshToken()) return
    const delay = Math.max(0, expiresAt - Date.now() - TOKEN_REFRESH_BUFFER_MS)
    refreshTimer = setTimeout(() => void performRefresh(), delay)
  }

  /** Restore from storage once (idempotent). */
  function restore(): void {
    if (restored.value) return
    syncFromStorage()
    restored.value = true
    if (hasUpstreamToken.value) scheduleRefresh()
  }

  /** Re-read storage after a cross-tab change. */
  function resync(): void {
    const before = upstreamUser.value?.id ?? null
    syncFromStorage()
    if ((upstreamUser.value?.id ?? null) !== before) epoch++
    if (hasUpstreamToken.value) scheduleRefresh()
    else stopRefreshTimer()
  }

  /** Drop a mismatched upstream identity (never touches the GateX session). */
  function dropUpstreamIdentity(): void {
    epoch++
    storage.clearUpstreamSession()
    stopRefreshTimer()
    syncFromStorage()
  }

  /** Before a full page reload: in-flight polls and timers of this page must not write any more. */
  function prepareReload(): void {
    epoch++
    profileSeq++
    stopRefreshTimer()
    stopUserPolling()
  }

  function clearLocal(): void {
    epoch++
    stopRefreshTimer()
    stopUserPolling()
    storage.clearAll()
    gatex.value = null
    member.value = null
    upstreamUser.value = null
    hasUpstreamToken.value = false
  }

  async function login(email: string, password: string, proof?: CaptchaProof): Promise<void> {
    const resp = await gatexAuth.login(email, password, proof)
    // A previous session's upstream refresh token is revoked best-effort before it is dropped.
    const previousRefresh = storage.getRefreshToken()
    if (previousRefresh) {
      try {
        await gatexAuth.revokeUpstreamRefreshToken(previousRefresh)
      } catch {
        // best effort
      }
    }
    startSession({
      session_token: resp.session_token,
      expires_at: resp.expires_at,
      user: resp.user,
      memberships: resp.memberships
    })
  }

  function startSession(next: GatexSessionState): void {
    epoch++
    storage.clearUpstreamSession()
    storage.clearMember()
    stopRefreshTimer()
    storage.writeGatexSession(next)
    syncFromStorage()
    gatex.value = next
  }

  /** Take over the sign-in the browser already has from AIStack (one shared cookie). False: there is none. */
  async function adoptSharedSession(): Promise<boolean> {
    const startEpoch = epoch
    try {
      const found = await gatexAuth.getSharedSession()
      if (epoch !== startEpoch) return false
      // The cookie's own life is what counts; the server says when it is over.
      startSession({ ...found, session_token: storage.SHARED_SESSION_TOKEN, expires_at: new Date(Date.now() + SHARED_SESSION_MS).toISOString() })
      return true
    } catch {
      return false
    }
  }

  async function commitSelection(memberId: number, totpCode: string | undefined, isRecovery: boolean): Promise<void> {
    const startEpoch = epoch
    let resp
    try {
      resp = await gatexAuth.selectTeam(memberId, totpCode, isRecovery ? null : storage.getRefreshToken())
    } catch (e) {
      if ((e as { reason?: string }).reason === 'PASSWORD_CHANGE_REQUIRED' && gatex.value) {
        patchGatexUser({ must_change_password: true })
      }
      throw e
    }
    let user, context
    try {
      // Both with the new, not yet stored token: the upstream row and the caller's team scope.
      const answers = await Promise.all([
        gatexAuth.fetchUpstreamMe(resp.access_token),
        gatexAuth.getTeamContext(resp.access_token)
      ])
      user = answers[0]
      context = answers[1]
      // Logged out / identity changed while the request was in flight: discard the result.
      if (epoch !== startEpoch || !storage.readGatexSession()) throw new Error('session changed during team selection')
      // The token must belong to the member that was asked for; anything else is never stored.
      if (
        resp.member.id !== memberId ||
        user.id !== resp.member.native_user_id ||
        context.member.id !== resp.member.id ||
        context.member.native_user_id !== resp.member.native_user_id
      ) {
        throw { status: 0, code: 'GATEX_IDENTITY_MISMATCH', reason: 'GATEX_IDENTITY_MISMATCH', message: i18n.global.t('apiError.GATEX_IDENTITY_MISMATCH') }
      }
    } catch (e) {
      // The server already minted this pair; it is being discarded, so revoke it (best effort).
      if (resp.refresh_token) {
        try {
          await gatexAuth.revokeUpstreamRefreshToken(resp.refresh_token)
        } catch {
          // best effort
        }
      }
      throw e
    }
    const current: CurrentMember = {
      member_id: resp.member.id,
      role: context.role,
      team: resp.team,
      native_user_id: resp.member.native_user_id,
      platform: context.platform === true,
      scope_root: context.scope_root,
      request_log: requestLogOf(context),
      higress_import: context.higress_import === true
    }
    // Same synchronous block so other tabs see a consistent pair when their events fire.
    storage.writeUpstreamSession(resp, user)
    storage.writeMember(current)
    // A user-initiated selection is a new identity for in-flight requests; a silent re-select is not.
    if (!isRecovery) epoch++
    syncFromStorage()
    scheduleRefresh()
  }

  function selectTeam(memberId: number, totpCode?: string): Promise<void> {
    return commitSelection(memberId, totpCode, false)
  }

  /**
   * Silent re-select of the current member after upstream refresh was rejected. One shared promise:
   * all concurrent 401s of the same epoch await it.
   */
  function recoverUpstreamSession(): Promise<boolean> {
    if (recovering) return recovering
    const target = member.value ?? storage.readMember()
    if (!target || !storage.readGatexSession()) return Promise.resolve(false)
    // Refs stay as they are while the re-select runs, so the shell does not flicker or get bounced.
    storage.clearUpstreamSession()
    const p = commitSelection(target.member_id, undefined, true).then(
      () => true,
      () => {
        syncFromStorage()
        return false
      }
    )
    recovering = p
    void p.finally(() => {
      recovering = null
    })
    return p
  }

  function patchGatexUser(patch: Partial<NonNullable<GatexSessionState['user']>>): void {
    if (!gatex.value) return
    const next = { ...gatex.value, user: { ...gatex.value.user, ...patch } }
    storage.writeGatexSession(next)
    gatex.value = next
  }

  async function changePassword(oldPassword: string, newPassword: string): Promise<void> {
    await gatexAuth.changePassword(oldPassword, newPassword)
    patchGatexUser({ must_change_password: false })
  }

  /** PATCH /gatex/auth/me: the display name (1..100 characters, no control characters; trimmed by the server). */
  async function updateDisplayName(name: string): Promise<void> {
    // A profile refresh that is in flight now, or starts before the answer, may carry the old name.
    profileSeq++
    try {
      const user = await gatexAuth.patchMe({ display_name: name })
      patchGatexUser({ display_name: user.display_name })
    } finally {
      profileSeq++
    }
  }

  /**
   * GET /gatex/auth/me + /gatex/auth/memberships: refresh display name and memberships. Only the latest
   * refresh writes, and none that overlapped a save of the name (its answer may predate the save).
   */
  async function refreshProfile(): Promise<void> {
    if (!gatex.value) return
    const mine = ++profileSeq
    try {
      const [user, list] = await Promise.all([gatexAuth.getMe(), gatexAuth.listMemberships()])
      if (!gatex.value || mine !== profileSeq) return
      const next = { ...gatex.value, user: { ...gatex.value.user, ...user }, memberships: list }
      storage.writeGatexSession(next)
      gatex.value = next
    } catch {
      // stale data is fine; 401 handling lives in http.ts
    }
  }

  /**
   * GET /gatex/team/context for the stored token: role, platform flag and team name follow the
   * backend (a demotion takes effect without a new login). A context that is not the stored
   * member's, or 403 GATEX_NOT_A_MEMBER, drops the upstream pair.
   */
  async function refreshTeamContext(): Promise<void> {
    if (!verified.value) return
    // The answer is only meaningful for the identity it was asked for: pin the token, and after the
    // await touch nothing (no write, no drop) unless that identity is still the stored one. Another
    // tab may have committed a different team meanwhile.
    const token = storage.getAuthToken()
    const startEpoch = epoch
    if (!token) return
    const current = (): boolean => epoch === startEpoch && storage.getAuthToken() === token
    try {
      const context = await gatexAuth.getTeamContext(token, { recover: true })
      if (!current() || !member.value) return
      if (context.member.id !== member.value.member_id || context.member.native_user_id !== member.value.native_user_id) {
        dropUpstreamIdentity()
        return
      }
      const next: CurrentMember = {
        ...member.value,
        role: context.role,
        team: { ...member.value.team, ...context.team },
        platform: context.platform === true,
        scope_root: context.scope_root,
        request_log: requestLogOf(context),
        higress_import: context.higress_import === true
      }
      if (JSON.stringify(next) !== JSON.stringify(member.value)) {
        storage.writeMember(next)
        member.value = next
      }
    } catch (e) {
      // No longer a member, or no longer a genuine platform admin (middleware.go resolve): the
      // upstream identity may not be used for this team any more.
      const reason = (e as { reason?: string }).reason
      if (current() && (reason === 'GATEX_NOT_A_MEMBER' || reason === 'GATEX_FORBIDDEN')) dropUpstreamIdentity()
      // anything else: keep the stored role; http.ts already handled auth failures
    }
  }

  /** One poll of upstream /auth/me; a changed identity drops the upstream pair. */
  async function pollUpstreamUser(): Promise<void> {
    if (!verified.value) return
    // Same rule as refreshTeamContext: pinned token, and a stale answer changes nothing.
    const token = storage.getAuthToken()
    const startEpoch = epoch
    if (!token) return
    try {
      const user = await gatexAuth.fetchCurrentUpstreamUser(token)
      if (epoch !== startEpoch || storage.getAuthToken() !== token || !member.value) return
      if (user.id !== member.value.native_user_id) {
        dropUpstreamIdentity()
        return
      }
      storage.writeUpstreamUser(user)
      upstreamUser.value = user
      await refreshTeamContext()
    } catch {
      // keep the session; http.ts already handled auth failures
    }
  }

  function startUserPolling(): void {
    stopUserPolling()
    pollTimer = setInterval(() => void pollUpstreamUser(), USER_POLL_INTERVAL_MS)
  }

  function stopUserPolling(): void {
    if (pollTimer) clearInterval(pollTimer)
    pollTimer = null
  }

  /** Revoke upstream refresh token, then the GateX session; clear all six keys. */
  async function logout(): Promise<void> {
    const refreshToken = storage.getRefreshToken()
    const hadGatex = gatex.value !== null
    // Requests started before this point must not trigger any recovery afterwards.
    epoch++
    if (refreshToken) {
      try {
        await gatexAuth.revokeUpstreamRefreshToken(refreshToken)
      } catch {
        // local state is cleared regardless
      }
    }
    if (hadGatex) {
      try {
        await gatexAuth.logout()
      } catch {
        // ignore
      }
    }
    clearLocal()
  }

  return {
    gatex,
    member,
    upstreamUser,
    hasUpstreamToken,
    restored,
    isAuthenticated,
    hasMember,
    isPlatformAdmin,
    higressImport,
    memberships,
    mustChangePassword,
    displayName,
    roles,
    restore,
    resync,
    dropUpstreamIdentity,
    prepareReload,
    clearLocal,
    login,
    adoptSharedSession,
    selectTeam,
    recoverUpstreamSession,
    changePassword,
    updateDisplayName,
    refreshProfile,
    refreshTeamContext,
    pollUpstreamUser,
    startUserPolling,
    stopUserPolling,
    logout
  }
})
