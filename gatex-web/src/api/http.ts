/**
 * The single HTTP layer. Mirrors frontend/src/api/client.ts (envelope unwrap, error shape,
 * 401 -> shared refresh -> retry once) and adds GateX session handling through injected hooks.
 */
import axios, { type AxiosError, type AxiosInstance, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import { i18n } from '@/i18n'
import { getAuthToken, getGatexSessionToken, getRefreshToken, getUpstreamUser, SHARED_SESSION_TOKEN } from '@/session/storage'
import { recordServerClock } from '@/utils/serverClock'
import { refreshAuthTokens } from './tokenRefresh'
import { getAPIBaseURL } from './url'
import type { ApiResponse, ApiWarning } from './types'

declare module 'axios' {
  interface AxiosRequestConfig {
    /** Internal: request already retried once after a 401. */
    _retry?: boolean
    /** Internal: request already replayed once after renewing the sign-in shared with AIStack. */
    _sharedRetried?: boolean
    /** Internal: session epoch when the request was created (see HttpHooks.getEpoch). */
    _epoch?: number
    /** Skip all 401 recovery (caller manages auth, e.g. /auth/me with a fresh token). */
    skipAuthHandling?: boolean
    /** A 423 ADMIN_COMPLIANCE_ACK_REQUIRED only fails this request (background reads); no navigation to the confirmation page. */
    skipComplianceRedirect?: boolean
    /** The endpoint answers raw JSON, not the {code,message,data} envelope (e.g. the embedded AgentKit). */
    rawResponse?: boolean
    /** Internal: request already replayed once after a 503 GATEX_RETRY. */
    _gatexRetried?: boolean
    /** Internal: client timestamp when this request attempt was dispatched. */
    _startedAt?: number
  }
  interface AxiosResponse {
    /** Set for 202 GATEX_PROJECTION_PENDING: success, the data is present, the change converges later. */
    warning?: ApiWarning
  }
}

/** Longest automatic wait before replaying a 503 GATEX_RETRY. */
const MAX_RETRY_WAIT_MS = 3000

export interface HttpHooks {
  /**
   * Identity epoch: bumped on login, logout, user-initiated team selection and cross-tab identity
   * changes. A 401 for a request created under an older epoch is rejected and never retried, so a
   * request fired for team A can never be replayed with team B's token.
   */
  getEpoch: () => number
  /** A /gatex/auth/* call returned 401: clear everything and go to /login. */
  onGatexSessionInvalid: () => void
  /**
   * Upstream refresh was rejected (4xx): clear the four upstream keys and silently
   * select-team(current member) once. Resolve true when a new upstream session is stored.
   */
  recoverUpstreamSession: () => Promise<boolean>
  /** Silent recovery failed: go to /select-team. */
  onUpstreamSessionLost: () => void
  /** An admin route answered 423 ADMIN_COMPLIANCE_ACK_REQUIRED: show the confirmation page. */
  onComplianceRequired?: () => void
}

/** Machine code (string `code`) of the 423 body. */
export const COMPLIANCE_REQUIRED = 'ADMIN_COMPLIANCE_ACK_REQUIRED'

let hooks: HttpHooks = {
  getEpoch: () => 0,
  onGatexSessionInvalid: () => {},
  recoverUpstreamSession: async () => false,
  onUpstreamSessionLost: () => {}
}

export function setHttpHooks(next: HttpHooks): () => void {
  const previous = hooks
  hooks = next
  return () => {
    if (hooks === next) hooks = previous
  }
}

export const http: AxiosInstance = axios.create({
  timeout: 30000,
  headers: { 'Content-Type': 'application/json' }
})

const tr = (key: string): string => i18n.global.t(key)

/** URL path without query/hash, relative to the API base. */
function apiPath(url: string): string {
  const path = url.split(/[?#]/)[0]
  const base = getAPIBaseURL()
  return path.startsWith(`${base}/`) ? path.slice(base.length) : path
}
const isGatexAuthUrl = (url: string): boolean => apiPath(url).startsWith('/gatex/auth/')
const isGatexLoginUrl = (url: string): boolean => apiPath(url) === '/gatex/auth/login'

const getUserTimezone = (): string => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone
  } catch {
    return 'UTC'
  }
}

http.interceptors.request.use((config: InternalAxiosRequestConfig) => {
  config.baseURL ??= getAPIBaseURL()
  config._startedAt = Date.now()
  const url = String(config.url || '')
  if (config._epoch === undefined) config._epoch = hooks.getEpoch()
  if (config.headers && !config.headers.Authorization && !isGatexLoginUrl(url)) {
    const token = isGatexAuthUrl(url) ? getGatexSessionToken() : getAuthToken()
    if (token) config.headers.Authorization = `Bearer ${token}`
  }
  if (config.headers) config.headers['Accept-Language'] = 'zh-CN'
  if (config.method === 'get') {
    // The browser's zone, unless the caller names one (the dashboards ask in the server's).
    const params = { ...(config.params ?? {}) }
    if (params.timezone == null || params.timezone === '') params.timezone = getUserTimezone()
    config.params = params
  }
  return config
})

const isTotpReason = (reason: unknown): boolean => reason === 'TOTP_REQUIRED' || reason === 'TOTP_INVALID'

const parseRetryAfterSeconds = (headers: unknown): number | undefined => {
  const h = headers as (Record<string, unknown> & { get?: (name: string) => unknown }) | undefined
  const raw = String((typeof h?.get === 'function' ? h.get('retry-after') : undefined) ?? h?.['retry-after'] ?? '').trim()
  return /^\d+$/.test(raw) ? Number(raw) : undefined
}

function bearerOf(config: InternalAxiosRequestConfig): string | null {
  const headers = config.headers as Record<string, unknown> | undefined
  const auth = headers?.Authorization ?? headers?.authorization
  return typeof auth === 'string' && auth.startsWith('Bearer ') ? auth.slice('Bearer '.length) : null
}

function isSafeToReplay(config: InternalAxiosRequestConfig): boolean {
  const method = String(config.method || 'get').toLowerCase()
  if (method === 'get' || method === 'head') return true
  const headers = config.headers as (Record<string, unknown> & { get?: (name: string) => unknown }) | undefined
  const key = (typeof headers?.get === 'function' ? headers.get('Idempotency-Key') : undefined) ?? headers?.['Idempotency-Key'] ?? headers?.['idempotency-key']
  return typeof key === 'string' && key.trim() !== ''
}

const sessionChanged = () =>
  Promise.reject({ status: 401, code: 'AUTH_SESSION_CHANGED', message: tr('http.sessionChanged') })

/**
 * The access token to replay a request that answered 401 with (a request created under identity epoch
 * `epoch`, sent with `failedAccessToken`): refresh, or when the refresh token is rejected recover the
 * session silently; rejects with the error the caller must surface (session changed, refresh unavailable,
 * session lost). Shared by the axios retry below and by requests that cannot go through axios (a streamed
 * body, see api/accounts.ts).
 */
export async function recoverAccessToken(epoch: number, failedAccessToken: string | null): Promise<string> {
  // Created under an older identity (team switched / logged out meanwhile): never replay it.
  if (epoch !== hooks.getEpoch()) return sessionChanged()
  const installedHooks = hooks
  const refreshToken = getRefreshToken()
  const userId = getUpstreamUser()?.id ?? null

  let accessToken: string
  try {
    if (!refreshToken) throw new Error('No refresh token available')
    accessToken = (
      await refreshAuthTokens({
        failedAccessToken,
        isCurrent: () => hooks === installedHooks && epoch === installedHooks.getEpoch()
      })
    ).access_token
  } catch (refreshError) {
    if (epoch !== hooks.getEpoch()) return sessionChanged()
    // Another tab replaced the upstream identity while the refresh was in flight.
    const nowId = getUpstreamUser()?.id ?? null
    if (userId !== null && nowId !== null && nowId !== userId) return sessionChanged()

    if (axios.isAxiosError(refreshError)) {
      const s = refreshError.response?.status ?? 0
      if (s === 0 || s === 429 || s >= 500) {
        return Promise.reject({
          status: s,
          code: 'TOKEN_REFRESH_UNAVAILABLE',
          message: (refreshError.response?.data as { message?: string } | undefined)?.message || tr('http.refreshUnavailable')
        })
      }
    }

    // Refresh token rejected (4xx) or absent. The recovery is one shared promise: every request
    // of this epoch that hit a 401 awaits it and retries once.
    const recovered = await hooks.recoverUpstreamSession()
    if (epoch !== hooks.getEpoch()) return sessionChanged()
    if (recovered) return getAuthToken() ?? ''
    hooks.onUpstreamSessionLost()
    return Promise.reject({ status: 401, code: 'TOKEN_REFRESH_FAILED', message: tr('http.sessionExpired') })
  }

  if (epoch !== hooks.getEpoch()) return sessionChanged()
  return accessToken
}

/** The identity epoch a request created now belongs to (see HttpHooks.getEpoch). */
export const currentEpoch = (): number => hooks.getEpoch()

/**
 * A 423 ADMIN_COMPLIANCE_ACK_REQUIRED answer to a request that did not go through axios: the same hook
 * (the confirmation page) as an axios request would reach. `body` is the parsed JSON error body.
 */
export function noteComplianceRequired(status: number, body: unknown): void {
  if (status === 423 && (body as { code?: unknown } | null)?.code === COMPLIANCE_REQUIRED) hooks.onComplianceRequired?.()
}

/**
 * Under the sign-in shared with AIStack (HttpOnly cookies, backend gatex/sharedsession) a request's token is no
 * credential: `cookie`, or `gxm_` and the membership id. A 401 then most often means the access cookie ran out.
 */
const isSharedToken = (token: string | null): boolean => token === SHARED_SESSION_TOKEN || !!token?.startsWith('gxm_')

let renewing: Promise<void> | null = null

/** Renew the cookies once for every request waiting. Never rejects: AIStack's page may have renewed them instead. */
function renewSharedSession(): Promise<void> {
  renewing ??= axios
    .post(`${getAPIBaseURL()}/gatex/auth/refresh`, {}, { headers: { Authorization: `Bearer ${SHARED_SESSION_TOKEN}` }, timeout: 30_000 })
    .then(
      () => undefined,
      () => undefined
    )
    .finally(() => {
      renewing = null
    })
  return renewing
}

async function handleUpstream401(original: InternalAxiosRequestConfig): Promise<AxiosResponse> {
  original._retry = true
  original.headers.Authorization = `Bearer ${await recoverAccessToken(original._epoch as number, bearerOf(original))}`
  return http(original)
}

http.interceptors.response.use(
  (response: AxiosResponse) => {
    recordServerClock(response.headers, { startedAt: response.config?._startedAt })
    if (response.config?.rawResponse) return response
    const body = response.data as ApiResponse<unknown>
    // A 200 that is not the {code,message,data} envelope (e.g. an HTML fallback page) is an error.
    if (!body || typeof body !== 'object' || !('code' in body)) {
      return Promise.reject({ status: response.status, code: 'INVALID_RESPONSE', message: tr('http.invalidResponse') })
    }
    if (body.code === 0) {
      // 202 GATEX_PROJECTION_PENDING (httpapi/errors.go:196): code 0, data present, reason set.
      if (typeof body.reason === 'string' && body.reason) {
        response.warning = { reason: body.reason, message: body.message }
      }
      response.data = body.data
      return response
    }
    const resp = body as unknown as Record<string, unknown>
    return Promise.reject({
      status: response.status,
      code: body.code,
      message: body.message || tr('http.unknownError'),
      reason: resp.reason,
      metadata: resp.metadata
    })
  },
  async (error: AxiosError<ApiResponse<unknown>>) => {
    if (error.code === 'ERR_CANCELED' || axios.isCancel(error)) return Promise.reject(error)

    if (error.response) {
      const { status, data } = error.response
      const config = error.config as InternalAxiosRequestConfig
      recordServerClock(error.response.headers, { startedAt: config?._startedAt })
      const url = String(config?.url || '')
      const apiData = (typeof data === 'object' && data !== null ? data : {}) as Record<string, any>

      if (status === 401 && config && !config._sharedRetried && isSharedToken(bearerOf(config))) {
        config._sharedRetried = true
        await renewSharedSession()
        if (config._epoch !== hooks.getEpoch()) return sessionChanged()
        return http(config)
      }

      if (status === 401 && !config.skipAuthHandling) {
        if (isGatexAuthUrl(url)) {
          // TOTP prompts are not an expired session; login failures stay on /login.
          if (!isGatexLoginUrl(url) && !isTotpReason(apiData.reason)) {
            if (config._epoch !== hooks.getEpoch()) return sessionChanged()
            hooks.onGatexSessionInvalid()
          }
        } else if (!config._retry) {
          return handleUpstream401(config)
        }
      }

      if (config?.rawResponse) return Promise.reject(error)

      const retryAfter = parseRetryAfterSeconds(error.response.headers)

      // 423 ADMIN_COMPLIANCE_ACK_REQUIRED (server/middleware/admin_compliance.go): the platform administrator has
      // not acknowledged the current compliance version. The app takes them to the confirmation page; the
      // request itself still fails (nothing is acknowledged on their behalf).
      if (status === 423 && apiData.code === COMPLIANCE_REQUIRED && !config?.skipComplianceRedirect) {
        if (config._epoch !== hooks.getEpoch()) return sessionChanged()
        hooks.onComplianceRequired?.()
      }

      // 503 GATEX_RETRY (domain.ErrRetryable): a serialisation conflict. Replayed once after
      // Retry-After, but only when a replay cannot apply a change twice: GET/HEAD, or a request that
      // carries an Idempotency-Key. Any other mutation is reported with `retryable: true` so the
      // caller can offer the retry; so is a second conflict.
      const isRetry = status === 503 && apiData.reason === 'GATEX_RETRY'
      if (isRetry && config && !config._gatexRetried && isSafeToReplay(config)) {
        config._gatexRetried = true
        await new Promise((resolve) => setTimeout(resolve, Math.min((retryAfter ?? 1) * 1000, MAX_RETRY_WAIT_MS)))
        if (config._epoch !== hooks.getEpoch()) return sessionChanged()
        return http(config)
      }

      return Promise.reject({
        status,
        code: apiData.code,
        reason: typeof apiData.reason === 'string' && apiData.reason ? apiData.reason : undefined,
        message: apiData.message || apiData.detail || tr('http.requestFailed'),
        metadata: apiData.metadata,
        data: apiData.data,
        retry_after_seconds: retryAfter,
        retryable: isRetry || undefined
      })
    }

    return Promise.reject({
      status: 0,
      code: error.code || 'ERR_NETWORK',
      message: tr('http.networkError')
    })
  }
)

export default http
