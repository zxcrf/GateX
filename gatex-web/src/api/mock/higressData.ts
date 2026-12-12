/**
 * Mock of the Higress 迁移 API (`/gatex/admin/higress-import`). Shapes, reasons and status codes mirror
 * backend/internal/gatex/httpapi/handlers_higress_import.go and the higressimport service.
 *
 * An extraction stages a fixed set of keys (one clean, the flagged kinds, one whose value GateX refuses). A sync
 * round carries every ready key over; a key whose name contains `fail` fails with "api key already exists".
 *
 * Off by default, as on the server (gatex.higress_import.enabled): every route answers 404 and the team context
 * reports `higress_import: false` until `setMockHigressImport(true)` (dev preview: `?mock_higress=on`).
 */
import type { HigressConfig, HigressConfigInput, HigressDecision, HigressExtractResult, HigressKey, HigressNewPassword, HigressSummary, HigressSyncResult, HigressView } from '../higressImport'
import { HIGRESS_ISSUES, HIGRESS_STATUSES } from '../higressImport'
import type { PaginatedResponse } from '../types'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown
type Fail = (status: number, reason: string, message: string, data?: unknown) => never

const DEFAULT_QUERY = "SELECT r.model_name AS '模型名称', k.name AS '消费者名称', c.app_name AS '应用名称', k.credential AS 'APIKey',\n  rel.user_name AS '用户名', rel.phone_number AS '号码', c.user_name AS '创建人'\nFROM higress_plugin_key_auth k"

const defaultConfig = (): HigressConfig => ({
  host: '',
  port: 3306,
  username: '',
  has_password: false,
  database: '',
  query: DEFAULT_QUERY,
  team_id: 0,
  group_id: 0,
  email_domain: '139.com',
  model_map: {},
  configured: false
})

const NOW = '2026-12-08T10:00:00Z'
const staged = (id: number, patch: Partial<HigressKey>): HigressKey => ({
  id,
  key_masked: `sk-a…000${id}`,
  status: 'ready',
  issues: [],
  key_name: `应用${id}`,
  email: '',
  display_name: '',
  models: ['qwen3'],
  decision: '',
  edited: false,
  user_name: '',
  phone_number: '',
  consumer_name: `consumer-${id}`,
  app_name: `应用${id}`,
  creator: 'admin',
  member_id: null,
  key_id: null,
  error: '',
  warning: '',
  extracted_at: NOW,
  updated_at: NOW,
  synced_at: null,
  ...patch
})

/** What an extraction finds. */
const extracted = (): HigressKey[] => [
  staged(1, { key_name: '质检应用', email: '13800000001@139.com', display_name: '张三', user_name: '张三', phone_number: '13800000001', models: ['deepseek-v3', 'qwen3'] }),
  staged(2, { status: 'hold', issues: ['scope_differs'], key_name: '客服助手', email: '13800000002@139.com', display_name: '李四', user_name: '李四', phone_number: '13800000002' }),
  staged(3, { status: 'hold', issues: ['scope_differs'], key_name: '报表助手', email: '13800000002@139.com', display_name: '李四', user_name: '李四', phone_number: '13800000002', models: ['deepseek-v3', 'qwen3'] }),
  staged(4, { status: 'hold', issues: ['no_user'], key_name: '老系统对接' }),
  staged(5, { status: 'hold', issues: ['bad_key'], key_masked: '****', key_name: '短 Key', email: '13800000005@139.com', display_name: '王五', user_name: '王五', phone_number: '13800000005' }),
  staged(6, { key_name: 'fail-重复的 Key', email: '13800000006@139.com', display_name: '赵六', user_name: '赵六', phone_number: '13800000006' })
]

let config = defaultConfig()
let password = ''
let keys: HigressKey[] = []
let members = new Set<string>()
let sourceError = ''
let syncRound = 20
let enabled = false

/** Switch the feature on or off, as the server configuration does (off after every reset). */
export function setMockHigressImport(on: boolean): void {
  enabled = on
}
export const mockHigressImportEnabled = (): boolean => enabled

/** How many people one sync round takes (the server's is 20). */
export function setMockHigressSyncRound(people: number): void {
  syncRound = people
}

export function resetHigressData(): void {
  enabled = false
  syncRound = 20
  config = defaultConfig()
  password = ''
  keys = []
  members = new Set()
  sourceError = ''
}
export const mockHigress = () => ({ config: { ...config }, password, keys: keys.map((k) => ({ ...k })) })
/** A saved connection and target, so a test can start at the list. */
export function setMockHigressConfigured(patch: Partial<HigressConfig> = {}): void {
  config = { ...defaultConfig(), host: '10.0.0.8', username: 'reader', database: 'higress', team_id: 2, group_id: 1, has_password: true, configured: true, ...patch }
  password = 'secret'
}
export function setMockHigressKeys(list: HigressKey[]): void {
  keys = list.map((k) => ({ ...k }))
}
export const mockHigressExtracted = extracted
/** The Higress database answers every test and extraction with this error ('' = it works). */
export function setMockHigressSourceError(message: string): void {
  sourceError = message
}

const summary = (): HigressSummary => {
  const by_status = Object.fromEntries(HIGRESS_STATUSES.map((s) => [s, keys.filter((k) => k.status === s).length])) as HigressSummary['by_status']
  const by_issue: HigressSummary['by_issue'] = {}
  for (const k of keys) if (k.status === 'hold') for (const i of k.issues) by_issue[i] = (by_issue[i] ?? 0) + 1
  const last = (pick: (k: HigressKey) => string | null) => keys.map(pick).filter((v): v is string => !!v).sort().pop() ?? null
  return { total: keys.length, by_status, by_issue, last_extract_at: last((k) => k.extracted_at), last_sync_at: last((k) => k.synced_at) }
}

const VALID_KEY_MASK = (k: HigressKey) => !k.issues.includes('bad_key')

export function higressRoutes(admin: (c: Req) => void, fail: Fail): Record<string, Handler> {
  const invalid = (field: string, message: string) => fail(400, 'GATEX_HIGRESS_IMPORT_INVALID', `${field}: ${message}`, { field })
  const idOf = (c: Req): number => Number(/\/keys\/(\d+)/.exec(String(c.url))?.[1])
  const check = (b: Partial<HigressConfigInput>, connectionOnly: boolean): void => {
    if (!b.host || /[\s/@]/.test(b.host)) invalid('host', 'a host name or an IP address is required')
    if (!Number.isInteger(b.port) || b.port! < 1 || b.port! > 65535) invalid('port', 'must be between 1 and 65535')
    if (!b.username?.trim()) invalid('username', 'is required')
    if (!b.database?.trim()) invalid('database', 'is required')
    if (b.query && !/^\s*select\s/i.test(b.query)) invalid('query', 'must be one SELECT statement')
    if (!connectionOnly && (!(b.team_id! > 0) || !(b.group_id! > 0))) invalid('team_id', 'the team and the key group are required')
    if (!(b.password ?? password)) invalid('password', 'is required')
  }
  const source = (): void => {
    if (sourceError) fail(502, 'GATEX_HIGRESS_IMPORT_SOURCE', sourceError)
  }

  const routes: Record<string, Handler> = {
    'GET /gatex/admin/higress-import': (c): HigressView => {
      admin(c)
      return { config: { ...config }, summary: summary() }
    },
    'PUT /gatex/admin/higress-import': (c, raw): HigressConfig => {
      admin(c)
      const b = (raw ?? {}) as Partial<HigressConfigInput>
      check(b, false)
      if (b.password !== undefined) password = b.password
      config = {
        host: b.host!.trim(),
        port: b.port!,
        username: b.username!.trim(),
        has_password: password !== '',
        database: b.database!.trim(),
        query: b.query?.trim() || DEFAULT_QUERY,
        team_id: b.team_id!,
        group_id: b.group_id!,
        email_domain: b.email_domain?.trim() || '139.com',
        model_map: { ...(b.model_map ?? {}) },
        configured: true
      }
      return { ...config }
    },
    'POST /gatex/admin/higress-import/test': (c, raw) => {
      admin(c)
      check((raw ?? {}) as Partial<HigressConfigInput>, true)
      source()
      return { ok: true }
    },
    'POST /gatex/admin/higress-import/extract': (c): HigressExtractResult => {
      admin(c)
      if (!config.configured) fail(409, 'GATEX_HIGRESS_IMPORT_NOT_CONFIGURED', 'save the connection and the target team first')
      source()
      const found = extracted()
      const res: HigressExtractResult = { rows: 9, keys: found.length, new: 0, refreshed: 0, kept: 0 }
      for (const k of found) {
        const cur = keys.find((x) => x.id === k.id)
        if (!cur) {
          keys.push(k)
          res.new++
        } else if ((cur.status === 'ready' || cur.status === 'hold') && !cur.edited) {
          Object.assign(cur, k)
          res.refreshed++
        } else res.kept++
      }
      return res
    },
    'GET /gatex/admin/higress-import/keys': (c): PaginatedResponse<HigressKey> => {
      admin(c)
      const p = (c.params ?? {}) as Record<string, string>
      if (p.status && !(HIGRESS_STATUSES as readonly string[]).includes(p.status)) invalid('status', 'unknown status')
      if (p.issue && !(HIGRESS_ISSUES as readonly string[]).includes(p.issue)) invalid('issue', 'unknown issue')
      const search = String(p.q ?? '').trim().toLowerCase()
      const rows = keys.filter(
        (k) =>
          (!p.status || k.status === p.status) &&
          (!p.issue || k.issues.includes(p.issue as HigressKey['issues'][number])) &&
          (!search || [k.email, k.display_name, k.key_name, k.user_name, k.phone_number, k.consumer_name].some((v) => v.toLowerCase().includes(search)))
      )
      const page = Number(p.page) > 0 ? Number(p.page) : 1
      const size = Number(p.page_size) > 0 ? Number(p.page_size) : 20
      return { items: rows.slice((page - 1) * size, page * size).map((k) => ({ ...k })), total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
    },
    'PATCH /gatex/admin/higress-import/keys/:id': (c, raw): HigressKey => {
      admin(c)
      const k = keys.find((x) => x.id === idOf(c))
      if (!k) return fail(404, 'GATEX_NOT_FOUND', 'staged key not found')
      const b = (raw ?? {}) as Partial<HigressDecision>
      if (k.status === 'done') invalid('status', 'this key was already carried over')
      if (b.status !== 'ready' && b.status !== 'skip' && b.status !== 'hold') invalid('status', 'must be ready, skip or hold')
      const email = (b.email ?? '').trim().toLowerCase()
      if (b.status === 'ready') {
        if (!VALID_KEY_MASK(k)) invalid('status', "the key value does not pass GateX's rules")
        if (!b.key_name?.trim() || [...b.key_name.trim()].length > 100) invalid('key_name', 'must be 1 to 100 characters')
        if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) invalid('email', 'a valid email is required')
        if (!b.display_name?.trim()) invalid('display_name', 'a display name is required')
      }
      Object.assign(k, {
        status: b.status,
        key_name: (b.key_name ?? '').trim(),
        email,
        display_name: (b.display_name ?? '').trim(),
        models: [...new Set((b.models ?? []).map((m) => m.trim()).filter(Boolean))].sort(),
        decision: (b.decision ?? '').trim(),
        edited: true,
        error: '',
        updated_at: new Date().toISOString()
      })
      return { ...k }
    },
    'POST /gatex/admin/higress-import/keys/bulk': (c, raw): { updated: number } => {
      admin(c)
      const b = (raw ?? {}) as { issue?: string; status?: string; decision?: string }
      if (!(HIGRESS_ISSUES as readonly string[]).includes(b.issue ?? '')) invalid('issue', 'unknown issue')
      if (b.status !== 'ready' && b.status !== 'skip') invalid('status', 'must be ready or skip')
      const acceptable = ['scope_differs', 'name_conflict']
      if (b.status === 'ready' && !acceptable.includes(b.issue!)) invalid('status', 'keys with this issue need a correction each and cannot be carried over in bulk')
      let updated = 0
      for (const k of keys) {
        if (k.status !== 'hold' || !k.issues.includes(b.issue as HigressKey['issues'][number])) continue
        if (b.status === 'ready' && !(k.issues.every((i) => acceptable.includes(i)) && k.email && k.display_name && k.key_name)) continue
        Object.assign(k, { status: b.status, decision: (b.decision ?? '').trim(), edited: true })
        updated++
      }
      return { updated }
    },
    'POST /gatex/admin/higress-import/retry': (c): { retried: number } => {
      admin(c)
      const failed = keys.filter((k) => k.status === 'failed')
      for (const k of failed) k.status = 'ready'
      return { retried: failed.length }
    },
    'POST /gatex/admin/higress-import/sync': (c): HigressSyncResult => {
      admin(c)
      if (!config.configured) fail(409, 'GATEX_HIGRESS_IMPORT_NOT_CONFIGURED', 'save the connection and the target team first')
      const res: HigressSyncResult = { people: 0, members_created: 0, keys_created: 0, keys_existing: 0, keys_failed: 0, grants: 0, passwords: [], remaining: 0 }
      const now = new Date().toISOString()
      const passwords: HigressNewPassword[] = []
      const seen = new Set<string>()
      for (const k of keys.filter((x) => x.status === 'ready')) {
        // One round takes a bounded number of people; the rest stays ready.
        if (!seen.has(k.email) && seen.size >= syncRound) continue
        if (!seen.has(k.email)) {
          seen.add(k.email)
          res.people++
          if (!members.has(k.email)) {
            members.add(k.email)
            res.members_created++
            passwords.push({ email: k.email, display_name: k.display_name, temp_password: `Tmp-${k.id}-pass` })
          }
        }
        if (k.key_name.includes('fail')) {
          Object.assign(k, { status: 'failed', error: 'key: api key already exists', synced_at: now })
          res.keys_failed++
          continue
        }
        const noGrant = k.models.filter((m) => m === 'whisper-asr')
        Object.assign(k, { status: 'done', member_id: 100 + k.id, key_id: 900 + k.id, error: '', warning: noGrant.length ? `no grant made for: ${noGrant.join(', ')}` : '', synced_at: now })
        res.keys_created++
        res.grants += k.models.length - noGrant.length
      }
      res.passwords = passwords
      res.remaining = keys.filter((x) => x.status === 'ready').length
      return res
    }
  }
  // Switched off: not mounted, for everybody (the 404 comes before the role check).
  return Object.fromEntries(
    Object.entries(routes).map(([key, handler]) => [
      key,
      (c: Req, body: unknown) => (enabled ? handler(c, body) : fail(404, 'NOT_FOUND', 'higress import is switched off (gatex.higress_import.enabled)'))
    ])
  )
}
