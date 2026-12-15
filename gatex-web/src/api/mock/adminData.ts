/**
 * Mock of the platform administrator API (`/gatex/admin/*`) and upstream's compliance endpoints
 * (`/admin/compliance`). Shapes, reasons and status codes mirror backend/internal/gatex/httpapi
 * (handlers_admin.go, dto.go, errors.go) and server/middleware/admin_compliance.go.
 *
 * `setMockComplianceRequired(true)` makes every `/gatex/admin/*` route answer 423
 * ADMIN_COMPLIANCE_ACK_REQUIRED until POST /admin/compliance/accept succeeds with the expected phrase.
 */
import { higressRoutes, resetHigressData } from './higressData'
import { mockSchedulerSettings } from './routingData'
import { getMockUserVIP } from './qosData'
import { mockMembershipsOf, mockPersons } from './teamData'
import { mockUserErrorViewAllowed, setMockUserErrorView } from './usageRecordsData'
import { mockServerZone } from './zone'
import type {
  ComplianceStatus,
  ContainResult,
  DrainResult,
  MemberView,
  PaginatedResponse,
  PendingStats,
  PersonInfo,
  PersonListItem,
  PersonLogoutResult,
  PersonStatusResult,
  PreflightWarning,
  ReconcileReport
} from '../types'
import type { LogMirrorInput, LogMirrorTestResult, LogMirrorView, RequestLogRetention, TaskTagInput, TaskTagItems, TaskTagKey, TaskTagView } from '../admin'
import type { SmtpSettings } from '../settings'

export const MOCK_COMPLIANCE_PHRASE = '我已阅读、理解并同意 Sub2API 部署与运营合规承诺'
export const MOCK_COMPLIANCE_VERSION = 'v2026.06.10'

export interface AdminCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string, data?: unknown) => never
  /** 423 ADMIN_COMPLIANCE_ACK_REQUIRED in the middleware error shape (string `code`). */
  locked: () => never
  /** Store the temporary password for the person's login (and flag the forced change). */
  resetPassword: (personId: number, temp: string) => void
}

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

let complianceRequired = false
let queue = { count: 3, oldest: 125 }
let tampered = true
let contained: number[] = []
const defaultWarnings = (): PreflightWarning[] => [{ source: 'teamsvc', code: 'ungrouped_key_scheduling', message: 'ungrouped key scheduling is ON: API keys without a group bypass team group grants; turn it off' }]
let warnings: PreflightWarning[] = defaultWarnings()
let containOverride: ContainResult | null = null
let logoutFailures: number[] = []

export function setMockComplianceRequired(on: boolean): void {
  complianceRequired = on
}

const defaultFlags = () => ({ payment_enabled: true, risk_control_enabled: true, backend_mode_enabled: false, model_plaza_enabled: true, channel_monitor_enabled: false, available_channels_enabled: false, ops_monitoring_enabled: true })
let flags = defaultFlags()

/** Upstream feature switches the mock reports (GET /settings/public and GET /admin/settings). */
export function setMockFlags(patch: Partial<ReturnType<typeof defaultFlags>>): void {
  flags = { ...flags, ...patch }
}

/** The switches as they are now (other mock modules answer by them). */
export const mockFlags = (): Readonly<ReturnType<typeof defaultFlags>> => flags

const SYSTEM_SWITCH_KEYS = ['model_plaza_enabled', 'ops_monitoring_enabled', 'allow_user_view_error_requests'] as const
let lockedSwitches: string[] = []

/** Switches the (mock) server config overrides, as GET /gatex/admin/settings reports them in `locked`. */
export function setMockLockedSwitches(keys: string[]): void {
  lockedSwitches = keys
}

const systemSwitches = () => ({
  values: {
    model_plaza_enabled: flags.model_plaza_enabled,
    ops_monitoring_enabled: flags.ops_monitoring_enabled,
    allow_user_view_error_requests: mockUserErrorViewAllowed()
  },
  locked: [...lockedSwitches]
})

let lockBeforeRole = false
let complianceVersion = MOCK_COMPLIANCE_VERSION

/** Answer 423 before the role check (tests that a non-admin is never routed to the compliance page). */
export function setMockLockBeforeRole(on: boolean): void {
  lockBeforeRole = on
}

/** The version the server requires (differs from the bundled statement to test the mismatch path). */
export function setMockComplianceVersion(v: string): void {
  complianceVersion = v
}

/** What POST /admin/members/:id/contain answers (default: demoted, password rotated, sessions revoked). */
export function setMockContain(res: ContainResult | null): void {
  containOverride = res
}

/** Member ids a person-level forced logout fails on (500 GATEX_LOGOUT_INCOMPLETE with failed[]). */
export function setMockLogoutFailures(ids: number[]): void {
  logoutFailures = ids
}

export function setMockPreflight(list: PreflightWarning[]): void {
  warnings = list
}

/**
 * The request log retention (GET / PUT /gatex/admin/request-log/retention): settings plus how the last round went.
 * By default the store is on, the cleanup enabled with 7 days, and the last round finished an hour ago.
 */
const defaultRetention = (): RequestLogRetention => {
  const at = (minutes: number) => new Date(Date.now() - minutes * 60000).toISOString()
  return {
    available: true,
    enabled: true,
    retention_days: 7,
    running: false,
    needs_attention: false,
    started_at: at(62),
    finished_at: at(60),
    last_success_at: at(60),
    cutoff: new Date(Date.now() - 62 * 60000 - 7 * 86400000).toISOString(),
    deleted: 12840,
    missing_timestamp: 3,
    error: '',
    updated_at: at(3 * 1440)
  }
}
let retention = defaultRetention()

/** Test hook: what the retention endpoint reports (e.g. `available: false`, a running round, an error). */
export function setMockRetention(patch: Partial<RequestLogRetention>): void {
  retention = { ...retention, ...patch }
}
export const mockRetention = (): RequestLogRetention => ({ ...retention })

/**
 * The 现场日志镜像 (GET / PUT / DELETE /gatex/admin/log-mirror, POST .../test). By default it is the deployment
 * config: off, one address, basic auth.
 */
const defaultLogMirror = (): LogMirrorView => ({
  source: 'deployment_config',
  enabled: false,
  urls: ['http://es-1.internal:9200'],
  index_prefix: 'ai_model_log_',
  timezone: 'Asia/Shanghai',
  route_name_template: '{group}',
  deployment: { raw_credentials: false, auth_mode: 'basic', insecure_skip_verify: false, urls_locked: false },
  status: { active: false, urls: [], dropped: 0, failures: 0 }
})
let logMirror = defaultLogMirror()

/** Test hook: what the log mirror endpoint reports (e.g. a locked address list, raw credentials). */
export function setMockLogMirror(patch: Partial<LogMirrorView>): void {
  logMirror = { ...logMirror, ...patch }
}
export const mockLogMirror = (): LogMirrorView => ({ ...logMirror })

/**
 * 任务打标 settings (GET / PUT / DELETE /gatex/admin/task-tag): the deployment defaults of tasktag (no model, no key:
 * the 用量审计 model is used when set). A PUT replaces every runtime value; a field left out falls back.
 */
const TASK_TAG_DEPLOYMENT: { [K in TaskTagKey]: TaskTagItems[K]['value'] } = {
  enabled: true,
  title_headers: ['X-Aistack-Title', 'X-Title'],
  referer_headers: ['Http-Referer', 'Referer'],
  sample_rate: 0.0025,
  sample_max_per_minute: 60,
  sample_turn_chars: 1000,
  sample_total_chars: 8000,
  sample_min_samples: 30,
  llm_base_url: '',
  llm_model: '',
  llm_timeout_seconds: 10
}
let taskTagRuntime: TaskTagInput = {}
let taskTagKeySet = false
/** Test hook: a deployment that holds the classifier's key (its address is then locked). */
export function setMockTaskTagKey(set: boolean): void {
  taskTagKeySet = set
}
export const mockTaskTagRuntime = (): TaskTagInput => ({ ...taskTagRuntime })
function taskTagView(): TaskTagView {
  const items = {} as Record<TaskTagKey, unknown>
  for (const k of Object.keys(TASK_TAG_DEPLOYMENT) as TaskTagKey[]) {
    const set = k in taskTagRuntime && !(k === 'llm_base_url' && taskTagKeySet)
    items[k] = {
      value: set ? taskTagRuntime[k] : TASK_TAG_DEPLOYMENT[k],
      source: set ? 'runtime_setting' : 'default',
      deployment: TASK_TAG_DEPLOYMENT[k],
      editable: !(k === 'llm_base_url' && taskTagKeySet)
    }
  }
  const value = <K extends TaskTagKey>(k: K) => (items[k] as TaskTagItems[K]).value
  return {
    items: items as unknown as TaskTagItems,
    llm_api_key_set: taskTagKeySet,
    llm_source: value('llm_base_url') && value('llm_model') ? 'runtime_setting' : 'usage_audit',
    base_url_locked: taskTagKeySet,
    rules_version: 2,
    status: { sampled: 12, classified: 10, dropped: 1, failed: 1 }
  }
}
const HEADER_NAME = /^[A-Za-z0-9!#$%&'*+\-.^_`|~]{1,64}$/

/**
 * The mail server (GET / PUT /gatex/admin/smtp) and upstream's tests of it (POST /admin/settings/test-smtp,
 * /send-test-email): a host with `down` in it cannot be reached; the password is kept apart and never answered.
 */
const defaultSmtp = (): SmtpSettings => ({ host: '', port: 587, username: '', from: '', from_name: '', use_tls: false, password_set: false })
let smtp = defaultSmtp()
let smtpPassword = ''
export const mockSmtp = (): SmtpSettings & { password: string } => ({ ...smtp, password: smtpPassword })
export function setMockSmtp(patch: Partial<SmtpSettings>, password?: string): void {
  smtp = { ...smtp, ...patch }
  if (password !== undefined) {
    smtpPassword = password
    smtp.password_set = password !== ''
  }
}
/** The test e-mails sent (the address and the host they went through). */
let sentTestMails: Array<{ email: string; host: string }> = []
export const mockSentTestMails = () => [...sentTestMails]

export function resetAdminData(): void {
  smtp = defaultSmtp()
  smtpPassword = ''
  sentTestMails = []
  logMirror = defaultLogMirror()
  taskTagRuntime = {}
  taskTagKeySet = false
  resetHigressData()
  retention = defaultRetention()
  complianceRequired = false
  queue = { count: 3, oldest: 125 }
  tampered = true
  contained = []
  warnings = defaultWarnings()
  containOverride = null
  logoutFailures = []
  lockBeforeRole = false
  complianceVersion = MOCK_COMPLIANCE_VERSION
  flags = defaultFlags()
  lockedSwitches = []
}

const q = (c: Req) => (c.params ?? {}) as Record<string, string>
const idOf = (c: Req, after: string): number => Number(new RegExp(`/${after}/(\\d+)`).exec(String(c.url))?.[1])

const status = (): ComplianceStatus => ({
  required: complianceRequired,
  version: complianceVersion,
  document_path_zh: 'docs/legal/admin-compliance.zh.md',
  document_path_en: 'docs/legal/admin-compliance.en.md',
  document_url_zh: 'https://example.invalid/admin-compliance.zh.md',
  document_url_en: 'https://example.invalid/admin-compliance.en.md',
  ack_phrase_zh: MOCK_COMPLIANCE_PHRASE,
  ack_phrase_en: 'I have read, understood, and agree to the compliance commitment',
  ...(complianceRequired ? {} : { acknowledgement: { version: complianceVersion, admin_user_id: 1, accepted_at: new Date().toISOString() } })
})

export function adminRoutes(ctx: AdminCtx): Record<string, Handler> {
  /** AdminAuth, then AdminCompliance (the compliance routes themselves are outside the guard). */
  const admin = (c: Req) => {
    // lockBeforeRole: a (hypothetical) server that answers 423 before it checks the role, so the client's own guard is tested.
    if (complianceRequired && lockBeforeRole) ctx.locked()
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
    if (complianceRequired) ctx.locked()
  }
  const person = (id: number): PersonInfo => {
    const p = mockPersons().find((x) => x.id === id)
    if (!p) ctx.fail(404, 'GATEX_NOT_FOUND', 'not found')
    return p
  }

  return {
    ...higressRoutes(admin, ctx.fail),
    'GET /admin/compliance': (c) => {
      if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
      return status()
    },
    'POST /admin/compliance/accept': (c, raw) => {
      if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
      if (String((raw as { phrase?: string })?.phrase ?? '').trim() !== MOCK_COMPLIANCE_PHRASE) ctx.fail(400, 'ADMIN_COMPLIANCE_INVALID_PHRASE', 'the acknowledgement phrase does not match')
      complianceRequired = false
      return status()
    },
    'GET /settings/public': () => {
      const { ops_monitoring_enabled: _o, ...pub } = flags
      void _o
      return { ...pub, allow_user_view_error_requests: mockUserErrorViewAllowed(), server_timezone: mockServerZone() }
    },
    'GET /admin/settings': (c) => {
      admin(c)
      return { ...flags, site_name: 'GateX mock', ...mockSchedulerSettings() }
    },
    // 系统设置: the whitelisted switches, written one key at a time (httpapi/handlers_settings.go).
    'GET /gatex/admin/settings': (c) => {
      admin(c)
      return systemSwitches()
    },
    'PATCH /gatex/admin/settings': (c, raw) => {
      admin(c)
      const body = (raw ?? {}) as Record<string, unknown>
      const keys = Object.keys(body)
      if (typeof raw !== 'object' || Array.isArray(raw) || keys.length === 0) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'no setting given')
      for (const k of keys) {
        if (!(SYSTEM_SWITCH_KEYS as readonly string[]).includes(k)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'unknown setting key')
        if (typeof body[k] !== 'boolean') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'setting values must be true or false')
      }
      if ('model_plaza_enabled' in body) setMockFlags({ model_plaza_enabled: body.model_plaza_enabled as boolean })
      if ('ops_monitoring_enabled' in body) setMockFlags({ ops_monitoring_enabled: body.ops_monitoring_enabled as boolean })
      if ('allow_user_view_error_requests' in body) setMockUserErrorView(body.allow_user_view_error_requests as boolean)
      return systemSwitches()
    },
    'GET /gatex/admin/users/:id/memberships': (c): MemberView[] => {
      admin(c)
      return mockMembershipsOf(person(idOf(c, 'users')).id)
    },
    'POST /gatex/admin/users/:id/force-logout': (c): PersonLogoutResult => {
      admin(c)
      const p = person(idOf(c, 'users'))
      const ms = mockMembershipsOf(p.id)
      const failed = ms.filter((m) => logoutFailures.includes(m.id)).map((m) => ({ member_id: m.id, native_user_id: m.native_user_id, reason: 'LOGOUT_FAILED', disabled: false, exposed: false }))
      const res: PersonLogoutResult = { sessions_revoked: failed.length === 0, memberships: ms.length - failed.length, admin_row_untouched: p.id === 1, failed }
      if (failed.length > 0) ctx.fail(500, 'GATEX_LOGOUT_INCOMPLETE', 'the forced logout is incomplete; run it again', res)
      return res
    },
    'GET /gatex/admin/users': (c): PaginatedResponse<PersonListItem> => {
      admin(c)
      const p = q(c)
      const search = String(p.search ?? '').trim().toLowerCase()
      if ([...search].length > 100) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid search')
      if (p.status && p.status !== 'active' && p.status !== 'disabled') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid status')
      const rows = mockPersons().filter((x) => (!p.status || x.status === p.status) && (!search || x.email.toLowerCase().includes(search) || x.display_name.toLowerCase().includes(search)))
      const num = (v: string | undefined) => (v !== undefined && /^\d+$/.test(v) ? Number(v) : NaN)
      const page = num(p.page) > 0 ? num(p.page) : 1
      const size = num(p.page_size) > 0 ? Math.min(num(p.page_size), 100) : 20
      // teamsvc ListPeople: the count and the balance sum are over the non-removed memberships in live teams.
      const items = rows.slice((page - 1) * size, page * size).map((x) => {
        const live = mockMembershipsOf(x.id).filter((m) => m.status !== 'removed')
        const vip = getMockUserVIP(x.id)
        return { ...x, ...vip, membership_count: live.length, balance: +live.reduce((sum, m) => sum + m.balance, 0).toFixed(8) }
      })
      return { items, total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
    },
    'PATCH /gatex/admin/users/:id': (c, raw): PersonStatusResult => {
      admin(c)
      const next = (raw as { status?: string })?.status
      if (next !== 'active' && next !== 'disabled') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: status')
      const p = person(idOf(c, 'users'))
      // The platform administrator's own person is a protected holder.
      if (p.id === 1 && next === 'disabled') ctx.fail(409, 'GATEX_PLATFORM_ADMIN_HOLDER', 'a platform administrator cannot be demoted, disabled or removed through GateX')
      p.status = next
      if (next === 'disabled') p.disabled_reason = 'admin'
      else delete p.disabled_reason
      return { admin_row_untouched: false, skipped_protected: 0 }
    },
    'POST /gatex/admin/users/:id/reset-password': (c) => {
      admin(c)
      const p = person(idOf(c, 'users'))
      p.must_change_password = true
      const temp = `Reset-${Math.random().toString(36).slice(2, 10)}A1`
      ctx.resetPassword(p.id, temp)
      return { temp_password: temp }
    },
    'GET /gatex/admin/pending': (c): PendingStats => {
      admin(c)
      return { count: queue.count, oldest_age_seconds: queue.count ? queue.oldest : 0, max_attempts: queue.count ? 2 : 0 }
    },
    'POST /gatex/admin/pending/drain': (c, raw): DrainResult => {
      admin(c)
      const limit = Number((raw as { limit?: number })?.limit ?? 0)
      if (limit < 0 || limit > 1000) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: limit')
      const attempted = Math.min(queue.count, limit || 200)
      const failed = attempted > 1 ? 1 : 0
      queue = { count: queue.count - (attempted - failed), oldest: queue.oldest }
      return { attempted, drained: attempted - failed, failed, remaining: queue.count, oldest_age_seconds: queue.count ? queue.oldest : 0 }
    },
    'GET /gatex/admin/smtp': (c): SmtpSettings => {
      admin(c)
      return { ...smtp }
    },
    // As the server: every field but the password is required; the password absent keeps the stored one.
    'PUT /gatex/admin/smtp': (c, raw): SmtpSettings => {
      admin(c)
      const b = (raw ?? {}) as Partial<SmtpSettings> & { password?: string }
      for (const k of ['host', 'username', 'from', 'from_name'] as const) if (typeof b[k] !== 'string') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'host, port, username, from, from_name and use_tls are required')
      if (typeof b.port !== 'number' || typeof b.use_tls !== 'boolean') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'host, port, username, from, from_name and use_tls are required')
      const field = (f: string) => ctx.fail(400, 'GATEX_SMTP_INVALID', `smtp setting ${f} is invalid`)
      if (/[\s/@]/.test(b.host!.trim())) field('host')
      if (!Number.isInteger(b.port) || b.port! < 1 || b.port! > 65535) field('port')
      if (b.from!.trim() && !/^[^\s@<>]+@[^\s@<>]+$/.test(b.from!.trim())) field('from')
      smtp = { host: b.host!.trim(), port: b.port!, username: b.username!.trim(), from: b.from!.trim(), from_name: b.from_name!.trim(), use_tls: b.use_tls!, password_set: smtp.password_set }
      if (typeof b.password === 'string') {
        smtpPassword = b.password
        smtp.password_set = b.password !== ''
      }
      return { ...smtp }
    },
    'POST /admin/settings/test-smtp': (c, raw) => {
      admin(c)
      const host = String((raw as { smtp_host?: string })?.smtp_host || smtp.host)
      if (!host) ctx.fail(400, 'BAD_REQUEST', 'SMTP host is required')
      if (host.includes('down')) ctx.fail(400, 'BAD_REQUEST', 'SMTP connection test failed: dial tcp: connection refused')
      return { message: 'SMTP connection successful' }
    },
    'POST /admin/settings/send-test-email': (c, raw) => {
      admin(c)
      const b = (raw ?? {}) as { email?: string; smtp_host?: string }
      const host = String(b.smtp_host || smtp.host)
      if (!b.email || !/@/.test(b.email)) ctx.fail(400, 'BAD_REQUEST', 'Invalid request: email')
      if (!host) ctx.fail(400, 'BAD_REQUEST', 'SMTP host is required')
      if (host.includes('down')) ctx.fail(400, 'BAD_REQUEST', 'Failed to send test email: dial tcp: connection refused')
      sentTestMails.push({ email: b.email!, host })
      return { message: 'Test email sent successfully' }
    },
    'GET /gatex/admin/request-log/retention': (c): RequestLogRetention => {
      admin(c)
      return { ...retention }
    },
    // retention_days must be an integer in 1..3650 (400 GATEX_INVALID_REQUEST otherwise).
    'PUT /gatex/admin/request-log/retention': (c, raw): RequestLogRetention => {
      admin(c)
      const body = (raw ?? {}) as { enabled?: unknown; retention_days?: unknown }
      const days = body.retention_days
      if (typeof body.enabled !== 'boolean') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: enabled')
      if (typeof days !== 'number' || !Number.isInteger(days) || days < 1 || days > 3650) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: retention_days must be an integer from 1 to 3650')
      retention = { ...retention, enabled: body.enabled as boolean, retention_days: days as number, updated_at: new Date().toISOString() }
      return { ...retention }
    },
    'GET /gatex/admin/log-mirror': (c): LogMirrorView => {
      admin(c)
      return { ...logMirror }
    },
    'PUT /gatex/admin/log-mirror': (c, raw): LogMirrorView => {
      admin(c)
      const b = (raw ?? {}) as Partial<LogMirrorInput>
      const urls = Array.isArray(b.urls) ? b.urls : null
      if (typeof b.enabled !== 'boolean' || !urls || urls.length > 10 || urls.some((u) => typeof u !== 'string' || !/^https?:\/\/[^/\s]+(\/\S*)?$/.test(u))) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: urls')
      if (b.enabled && urls!.length === 0 && !logMirror.deployment.urls_locked) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: urls')
      const p = b.index_prefix ?? ''
      // as the server: lowercase, none of \ / * ? " < > | space , # :, not starting with - _ + ., at most 200 bytes
      if (!p || p !== p.toLowerCase() || /[\\/*?"<>| ,#:]/.test(p) || /^[-_+.]/.test(p) || p.length > 200 || !b.timezone) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'Invalid request: index_prefix / timezone')
      // the locked addresses are the deployment's: the request's are ignored; status is the answering instance's, as it is
      logMirror = {
        ...logMirror,
        source: 'runtime_setting',
        enabled: b.enabled as boolean,
        urls: logMirror.deployment.urls_locked ? logMirror.urls : (urls as string[]),
        index_prefix: p,
        timezone: b.timezone as string,
        route_name_template: b.route_name_template ?? ''
      }
      return { ...logMirror }
    },
    'DELETE /gatex/admin/log-mirror': (c): LogMirrorView => {
      admin(c)
      logMirror = defaultLogMirror()
      return { ...logMirror }
    },
    'GET /gatex/admin/task-tag': (c): TaskTagView => {
      admin(c)
      return taskTagView()
    },
    'PUT /gatex/admin/task-tag': (c, raw): TaskTagView => {
      admin(c)
      const b = (raw ?? {}) as Record<string, unknown>
      const bad = (field: string, msg: string) => ctx.fail(400, 'GATEX_INVALID_REQUEST', `${field}: ${msg}`)
      for (const k of Object.keys(b)) if (!(k in TASK_TAG_DEPLOYMENT)) bad(k, 'unknown field')
      const num = (k: TaskTagKey, lo: number, hi: number) => {
        if (k in b && (typeof b[k] !== 'number' || (b[k] as number) < lo || (b[k] as number) > hi)) bad(k, `must be between ${lo} and ${hi}`)
      }
      num('sample_rate', 0, 1)
      num('sample_max_per_minute', 0, 6000)
      num('sample_turn_chars', 100, 20000)
      num('sample_total_chars', 500, 100000)
      num('sample_min_samples', 1, 100000)
      num('llm_timeout_seconds', 1, 120)
      for (const k of ['title_headers', 'referer_headers'] as const) {
        const v = b[k]
        if (k in b && (!Array.isArray(v) || v.length > 8 || v.some((h) => typeof h !== 'string' || !HEADER_NAME.test(h)))) bad(k, 'invalid header name')
      }
      if ('llm_base_url' in b && taskTagKeySet) bad('llm_base_url', 'the deployment configuration holds the key of the classifier')
      if ('llm_base_url' in b && b.llm_base_url !== '' && !/^https?:\/\/[^/\s]+(\/\S*)?$/.test(String(b.llm_base_url))) bad('llm_base_url', 'must be an http(s) URL')
      taskTagRuntime = { ...(b as TaskTagInput) }
      return taskTagView()
    },
    'DELETE /gatex/admin/task-tag': (c): TaskTagView => {
      admin(c)
      taskTagRuntime = {}
      return taskTagView()
    },
    'POST /gatex/admin/log-mirror/test': (c, raw): { results: LogMirrorTestResult[] } => {
      admin(c)
      const urls = ((raw ?? {}) as { urls?: string[] }).urls ?? []
      const list = urls.length ? urls : logMirror.urls
      return {
        results: list.map((url) => (url.includes('down') ? { url, ok: false, version: '', error: 'unreachable' } : { url, ok: true, version: '7.17.9', error: '' }))
      }
    },
    'GET /gatex/admin/preflight': (c): PreflightWarning[] => {
      admin(c)
      return warnings
    },
    'POST /gatex/admin/reconcile': (c, raw): ReconcileReport => {
      admin(c)
      const body = (raw ?? {}) as { scope_path?: string; contain_tampered?: boolean }
      if (body.scope_path !== undefined && body.scope_path !== '' && !/^\/(\d+\/)+$/.test(body.scope_path)) ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid scope_path')
      if (body.contain_tampered && tampered) {
        tampered = false
        contained = [6]
      }
      return {
        scanned: 6,
        status_fixed: [{ member_id: 2, native_user_id: 1002, from: 'disabled', to: 'active' }],
        overridden_upstream_disable: [],
        groups_fixed: [3],
        purged: [],
        failed: [],
        tampered: tampered ? [{ member_id: 6, native_user_id: 1006, field: 'role', expected: 'user', actual: 'admin' }] : [],
        admin_row_anomalies: [],
        contained_tampered: contained,
        admin_rows: [
          { member_id: 1, team_id: 1, team_code: 'root', native_user_id: 1001, email: 'admin@gatex.dev', in_root_team: true, member_role: 'team_admin', suspicious: false },
          ...(tampered ? [{ member_id: 6, team_id: 2, team_code: 'rd', native_user_id: 1006, email: 'mallory@gatex.dev', in_root_team: false, member_role: 'team_member', suspicious: true }] : [])
        ]
      }
    },
    'POST /gatex/admin/members/:id/contain': (c): ContainResult => {
      admin(c)
      const id = idOf(c, 'members')
      if (id !== 6 || !tampered) ctx.fail(409, 'GATEX_INVALID_STATE', 'invalid state transition')
      if (containOverride) return containOverride
      tampered = false
      contained = [6]
      return { demoted: true, status: 'disabled', sessions_revoked: true, password_rotated: true }
    }
  }
}
