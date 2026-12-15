import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { getAdminSettings, getPublicSettings, type PublicSettingsLite } from '@/api/settings'
import type { MenuFlag } from '@/navigation/menu'
import { useSessionStore } from './session'

/** Wait after a failed read before the next navigation may try again: 5 s, doubling up to a minute. */
export const FEATURES_RETRY_BASE_MS = 5000
export const FEATURES_RETRY_MAX_MS = 60000

/**
 * One read that is kept once it succeeds. A failure leaves it unread: the next `ensure()` after the
 * backoff tries again, and calls in between (or while a read is in flight) send nothing.
 */
function readOnce<T>(read: () => Promise<T>, done: (value: T) => void, failed: () => void) {
  let ok = false
  let pending: Promise<void> | null = null
  let failures = 0
  let notBefore = 0
  /** `force`: read again although a value is held (and whatever the backoff says); a read in flight is joined. */
  return function ensure(force = false): Promise<void> {
    if (ok && !force) return Promise.resolve()
    if (pending) return pending
    if (!force && Date.now() < notBefore) return Promise.resolve()
    pending = read()
      .then(
        (value) => {
          ok = true
          failures = 0
          done(value)
        },
        () => {
          failures++
          notBefore = Date.now() + Math.min(FEATURES_RETRY_BASE_MS * 2 ** (failures - 1), FEATURES_RETRY_MAX_MS)
          failed()
        }
      )
      .finally(() => {
        pending = null
      })
    return pending
  }
}

/**
 * Upstream switches GateX reads. The public settings (GET /settings/public, no role needed) are read for
 * every signed-in user; the admin settings (GET /admin/settings) only for the platform administrator.
 * GateX's own configuration switches come with the team context the session holds (no read here).
 */
export const useFeaturesStore = defineStore('features', () => {
  const session = useSessionStore()
  /** null until the public settings have been read. */
  const pub = ref<PublicSettingsLite | null>(null)
  /**
   * `ops_monitoring_enabled` of the admin settings: undefined until answered, and on when the answer
   * could not be read (a link that may be off is better than a page the administrator cannot reach).
   */
  const opsMonitoring = ref<boolean | undefined>(undefined)

  const loaded = computed(() => pub.value !== null)
  /** Menu flags; a public flag that is not known yet counts as off. */
  const flags = computed<Partial<Record<MenuFlag, boolean>>>(() => ({
    model_plaza_enabled: pub.value?.model_plaza_enabled === true,
    ops_monitoring_enabled: opsMonitoring.value,
    higress_import: session.higressImport
  }))
  /** `allow_user_view_error_requests`; undefined while unknown (the endpoint's own 403 then decides). */
  const userErrorView = computed<boolean | undefined>(() => {
    const v = pub.value?.allow_user_view_error_requests
    return typeof v === 'boolean' ? v : undefined
  })

  /** The server's IANA zone, '' while the public settings are unknown or carry none. */
  const serverTimezone = computed(() => pub.value?.server_timezone ?? '')
  /** The configured API Base URL, '' while unknown or unset. */
  const apiBaseURL = computed(() => pub.value?.api_base_url?.trim() ?? '')

  const ensurePublic = readOnce(
    () => getPublicSettings(),
    (s) => (pub.value = s),
    () => undefined
  )
  const ensureAdmin = readOnce(
    () => getAdminSettings(undefined, { passive: true }),
    (s) => (opsMonitoring.value = s.ops_monitoring_enabled !== false),
    () => (opsMonitoring.value = true)
  )

  /** Read what is still missing. Called on every navigation; see readOnce for what that costs. */
  async function ensure(opts: { admin?: boolean } = {}): Promise<void> {
    await Promise.all([ensurePublic(), opts.admin ? ensureAdmin() : Promise.resolve()])
  }

  /**
   * Read the admin settings again (a page that showed "switched off" asks whether that is still so).
   * A failed re-read leaves `ops_monitoring_enabled` as "on": the page's own endpoints then decide.
   */
  async function refreshAdmin(): Promise<void> {
    await ensureAdmin(true)
  }

  /** Read both again after a switch was changed here (系统设置), so the menu and the pages follow at once. */
  async function refreshAll(): Promise<void> {
    await Promise.all([ensurePublic(true), ensureAdmin(true)])
  }

  return { flags, loaded, userErrorView, serverTimezone, apiBaseURL, ensure, refreshAdmin, refreshAll }
})
