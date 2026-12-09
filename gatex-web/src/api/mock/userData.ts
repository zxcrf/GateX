/**
 * Mock data for the upstream user-facing endpoints (/keys, /groups/available, /usage/dashboard/*).
 * Shapes follow frontend/src/types/index.ts and the Go handlers (backend/internal/handler/api_key_handler.go,
 * backend/internal/service/api_key_service.go, backend/internal/repository/api_key_repo.go). Data is per
 * member_id, so switching team shows a different key list.
 */
import type {
  ApiKey,
  CreateApiKeyRequest,
  Group,
  PaginatedResponse,
  TrendDataPoint,
  TrendResponse,
  UpdateApiKeyRequest,
  UserDashboardStats
} from '../types'
import { MANAGED_MODE_MESSAGE, MANAGED_MODE_REASON, mockManagedMode } from './managedModeData'

export interface MockCtx {
  /** member_id behind the request's access token (throws 401 when invalid). */
  memberId: (config: MockRequest) => number
  fail: (status: number, reason: string, message: string) => never
  /** The caller is the platform administrator (平台托管模式 does not hold them). Absent: never. */
  platform?: (config: MockRequest) => boolean
}

export interface MockRequest {
  url?: string
  headers: unknown
  params?: unknown
}

type Handler = (config: MockRequest, body: unknown) => unknown

const DAY = 86400000

export const GROUPS: Group[] = [
  { id: 1, name: 'Claude 标准', description: 'Anthropic 官方渠道', platform: 'anthropic', rate_multiplier: 1, is_exclusive: false, status: 'active', subscription_type: 'standard' },
  { id: 2, name: 'OpenAI 标准', description: 'OpenAI 兼容渠道', platform: 'openai', rate_multiplier: 1.2, is_exclusive: false, status: 'active', subscription_type: 'standard' },
  { id: 3, name: 'Gemini 实验', description: '', platform: 'gemini', rate_multiplier: 0.8, is_exclusive: true, status: 'active', subscription_type: 'standard' }
]

/** member_id -> available group ids. Member 3 (alice @ 平台组) was granted none. */
const AVAILABLE: Record<number, number[]> = { 1: [1, 2, 3], 2: [1, 2, 3], 3: [], 4: [1, 2], 5: [1], 6: [1] }
/** member_id -> number of seeded keys. */
const SEED_COUNT: Record<number, number> = { 1: 2, 2: 6, 3: 0, 4: 35, 5: 0, 6: 0 }

const NAMES = ['生产环境', '测试环境', 'CI 流水线', '本地调试', '数据分析', '客服机器人', '内部工具', '实验项目', '代码评审', '文档助手']
const STATUSES: ApiKey['status'][] = ['active', 'active', 'active', 'inactive', 'quota_exhausted', 'expired']

/** Go `html.EscapeString`: the backend stores names escaped (api_key_service.go:575,832). */
export function goEscape(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/'/g, '&#39;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&#34;')
}

function hexKey(seed: number): string {
  let x = seed * 2654435761 + 12345
  let out = ''
  for (let i = 0; i < 48; i++) {
    x = (x * 1103515245 + 12345) & 0x7fffffff
    out += (x % 36).toString(36)
  }
  return `sk-${out}`
}

let idCounter = 1000

function buildKey(memberId: number, i: number, over: Partial<ApiKey> = {}): ApiKey {
  const now = Date.now()
  const groupIds = AVAILABLE[memberId]?.length ? AVAILABLE[memberId] : [1]
  const status = STATUSES[i % STATUSES.length]
  const quota = i % 3 === 0 ? 0 : 50 + (i % 4) * 25
  return {
    id: ++idCounter,
    user_id: 1000 + memberId,
    key: hexKey(memberId * 1000 + i),
    name: goEscape(`${NAMES[i % NAMES.length]} ${i + 1}`),
    group_id: groupIds[i % groupIds.length],
    status,
    ip_whitelist: i % 5 === 0 ? ['10.0.0.0/8'] : i % 2 ? null : [],
    ip_blacklist: i % 2 ? null : [],
    last_used_at: status === 'active' && i % 4 !== 1 ? new Date(now - (i + 1) * 3 * 3600000).toISOString() : null,
    last_used_ip: null,
    quota,
    quota_used: quota ? Math.min(quota, +(((i * 7) % 40) + 1.25).toFixed(2)) : +((i * 3) % 17).toFixed(2),
    expires_at: status === 'expired' ? new Date(now - 2 * DAY).toISOString() : i % 4 === 2 ? new Date(now + (10 + i) * DAY).toISOString() : null,
    created_at: new Date(now - (i + 1) * DAY).toISOString(),
    updated_at: new Date(now - i * DAY).toISOString(),
    current_concurrency: 0,
    rate_limit_5h: 0,
    rate_limit_1d: 0,
    rate_limit_7d: 0,
    usage_5h: 0,
    usage_1d: 0,
    usage_7d: 0,
    window_5h_start: null,
    window_1d_start: null,
    window_7d_start: null,
    ...over
  }
}

let store = new Map<number, ApiKey[]>()

export function keysOf(memberId: number): ApiKey[] {
  let list = store.get(memberId)
  if (!list) {
    list = Array.from({ length: SEED_COUNT[memberId] ?? 0 }, (_, i) => buildKey(memberId, i))
    store.set(memberId, list)
  }
  return list
}

/**
 * Keys an administrator switched off (the admin lock of teamsvc/keys.go): the owner can neither switch such
 * a key on nor delete it; upstream's own key update / delete answer 403 GATEX_KEY_ADMIN_LOCKED.
 */
export const lockedKeys = new Set<number>()

/** Key id -> the catalog codes the key is limited to (gatex_key_model_scopes, #58); a key not here is not limited. */
export const keyScopes = new Map<number, string[]>()

/** Upstream counts a member's taken custom keys (API_KEY_EXISTS) and refuses custom keys after 20 an hour. */
let customKeyFailures = 0

export function resetUserData(): void {
  store = new Map()
  idCounter = 1000
  lockedKeys.clear()
  keyScopes.clear()
  customKeyFailures = 0
}

const groupOf = (id: number | null): Group | undefined => GROUPS.find((g) => g.id === id)
const withGroup = (k: ApiKey): ApiKey => ({ ...k, group: groupOf(k.group_id) })
const availableOf = (memberId: number): Group[] => GROUPS.filter((g) => (AVAILABLE[memberId] ?? []).includes(g.id))

const paramsOf = (config: MockRequest): Record<string, string> => (config.params ?? {}) as Record<string, string>

/** response.ParsePagination: positive decimal ints only; page_size 1..1000 else 20. */
function parsePagination(q: Record<string, string>): { page: number; pageSize: number } {
  const num = (v: string | undefined) => (v !== undefined && /^\d+$/.test(v) ? Number(v) : NaN)
  const p = num(q.page)
  const ps = num(q.page_size)
  return { page: p > 0 ? p : 1, pageSize: ps > 0 && ps <= 1000 ? ps : 20 }
}

/** Postgres: NULL sorts as the largest value (last ASC, first DESC). */
function cmp(a: unknown, b: unknown): number {
  if (a === b) return 0
  if (a === null || a === undefined) return 1
  if (b === null || b === undefined) return -1
  return a > b ? 1 : -1
}

const SORTABLE = new Set(['name', 'status', 'expires_at', 'last_used_at', 'created_at', 'id'])

function listKeys(memberId: number, q: Record<string, string>): PaginatedResponse<ApiKey> {
  let rows = keysOf(memberId).slice()
  const search = String(q.search ?? '').trim().slice(0, 100).toLowerCase()
  if (search) rows = rows.filter((k) => k.name.toLowerCase().includes(search) || k.key.toLowerCase().includes(search))
  if (q.status) rows = rows.filter((k) => k.status === q.status)
  if (q.group_id !== undefined && q.group_id !== '' && /^-?\d+$/.test(q.group_id)) {
    const gid = Number(q.group_id)
    // group_id=0 selects keys WITHOUT a group.
    rows = rows.filter((k) => (gid === 0 ? k.group_id === null : k.group_id === gid))
  }
  const sortBy = (q.sort_by ?? 'created_at').trim().toLowerCase()
  const dir = (q.sort_order ?? 'desc').toLowerCase() === 'asc' ? 1 : -1
  rows.sort((a, b) => {
    let c: number
    if (sortBy === 'group') {
      // Ungrouped keys last in either direction.
      const an = groupOf(a.group_id)?.name ?? null
      const bn = groupOf(b.group_id)?.name ?? null
      if (an === null || bn === null) c = an === bn ? 0 : an === null ? 1 : -1
      else c = cmp(an, bn) * dir
    } else {
      const field = (SORTABLE.has(sortBy) ? sortBy : 'id') as keyof ApiKey
      c = cmp(a[field], b[field]) * dir
    }
    return c || (a.id - b.id) * dir
  })
  const { page, pageSize } = parsePagination(q)
  return {
    items: rows.slice((page - 1) * pageSize, page * pageSize).map(withGroup),
    total: rows.length,
    page,
    page_size: pageSize,
    pages: Math.max(1, Math.ceil(rows.length / pageSize))
  }
}

const pad = (n: number) => String(n).padStart(2, '0')
const dayStr = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`

// net.ParseIP / net.ParseCIDR approximation.
function validIPPattern(p: string): boolean {
  const [addr, mask, ...rest] = p.split('/')
  if (rest.length) return false
  const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(addr)
  const isV4 = !!v4 && v4.slice(1).every((x) => Number(x) <= 255)
  const isV6 = !isV4 && /^[0-9a-fA-F:]+$/.test(addr) && addr.includes(':') && addr.split(':').length <= 8
  if (!isV4 && !isV6) return false
  if (mask === undefined) return true
  return /^\d+$/.test(mask) && Number(mask) <= (isV4 ? 32 : 128)
}

const validLimit = (v: unknown): boolean => v === undefined || v === null || (typeof v === 'number' && Number.isFinite(v) && v >= 0)

type Body = Record<string, unknown>

/**
 * Upstream's APIKeyService.Create / Update / Delete on a member's keys, shared by the member's own endpoints
 * (/keys) and the platform administrator's (teamData.ts /gatex/admin/members/:id/keys, /gatex/admin/keys/:id).
 * `platform` is teamsvc's platform key write: the admin-lock guards do not stop it.
 */
export function mockKeyOps(fail: MockCtx['fail']) {
  const findKey = (memberId: number, id: number): ApiKey => {
    const k = keysOf(memberId).find((x) => x.id === id)
    if (!k) fail(404, 'API_KEY_NOT_FOUND', 'api key not found')
    return k
  }
  const assertGroup = (memberId: number, groupId: unknown) => {
    if (typeof groupId === 'number' && !availableOf(memberId).some((g) => g.id === groupId)) {
      fail(403, 'GROUP_NOT_ALLOWED', 'user is not allowed to bind this group')
    }
  }
  const assertIPs = (...lists: unknown[]) => {
    for (const l of lists) {
      const invalid = Array.isArray(l) ? l.filter((p) => typeof p !== 'string' || !validIPPattern(p)) : []
      if (invalid.length) fail(400, 'INVALID_IP_PATTERN', 'invalid IP or CIDR pattern')
    }
  }
  const badLimits = () => fail(400, '', 'Invalid request: numeric limits must be finite and non-negative')

  function create(m: number, raw: unknown): ApiKey {
    const body = (raw ?? {}) as Body & Partial<CreateApiKeyRequest>
    if (typeof body.name === 'string' && goEscape(body.name).length > 100) fail(400, '', 'Invalid request: name too long')
    if (typeof body.name !== 'string' || body.name === '') fail(400, '', 'Invalid request: Key: \'CreateAPIKeyRequest.Name\' Error:Field validation for \'Name\' failed on the \'required\' tag')
    if (![body.quota, body.rate_limit_5h, body.rate_limit_1d, body.rate_limit_7d].every(validLimit)) badLimits()
    if (body.expires_in_days !== undefined && body.expires_in_days !== null && !(Number.isInteger(body.expires_in_days) && body.expires_in_days > 0)) badLimits()
    assertIPs(body.ip_whitelist, body.ip_blacklist)
    assertGroup(m, body.group_id)
    // APIKeyService.Create / ValidateCustomKey: a typed-in value is checked as sent (no trimming), and must be
    // unique across every user's keys.
    const custom = typeof body.custom_key === 'string' && body.custom_key !== '' ? body.custom_key : null
    if (custom !== null) {
      if (customKeyFailures >= 20) fail(429, 'API_KEY_RATE_LIMITED', 'too many failed attempts, please try again later')
      if (custom.length < 16) fail(400, 'API_KEY_TOO_SHORT', 'api key must be at least 16 characters')
      if (custom.length > 128) fail(400, 'API_KEY_TOO_LONG', 'api key must be at most 128 characters')
      if (!/^[A-Za-z0-9_-]+$/.test(custom)) fail(400, 'API_KEY_INVALID_CHARS', 'api key can only contain letters, numbers, underscores, and hyphens')
      if ([...store.values()].some((l) => l.some((k) => k.key === custom))) {
        customKeyFailures++
        fail(409, 'API_KEY_EXISTS', 'api key already exists')
      }
    }
    const list = keysOf(m)
    const now = new Date()
    const key = buildKey(m, list.length + 7, {
      name: goEscape(body.name),
      group_id: body.group_id ?? null,
      key: custom ?? `sk-${Array.from({ length: 48 }, () => Math.floor(Math.random() * 36).toString(36)).join('')}`,
      status: 'active',
      ip_whitelist: body.ip_whitelist ?? null,
      ip_blacklist: body.ip_blacklist ?? null,
      quota: body.quota ?? 0,
      quota_used: 0,
      last_used_at: null,
      // service.Create: time.Now().AddDate(0, 0, N) keeps the current time of day.
      expires_at: body.expires_in_days ? new Date(now.getFullYear(), now.getMonth(), now.getDate() + body.expires_in_days, now.getHours(), now.getMinutes(), now.getSeconds()).toISOString() : null,
      created_at: now.toISOString(),
      updated_at: now.toISOString(),
      rate_limit_5h: body.rate_limit_5h ?? 0,
      rate_limit_1d: body.rate_limit_1d ?? 0,
      rate_limit_7d: body.rate_limit_7d ?? 0
    })
    list.unshift(key)
    return key
  }

  // Mirrors UpdateAPIKeyRequest (handler) + APIKeyService.Update (service:~800-935); unknown fields are ignored.
  function update(m: number, id: number, raw: unknown, platform = false): ApiKey {
    const body = (raw ?? {}) as Body & Partial<UpdateApiKeyRequest>
    const k = findKey(m, id)
    if (typeof body.name === 'string' && goEscape(body.name).length > 100) fail(400, '', 'Invalid request: name too long')
    if (body.status !== undefined && (body.status as string) !== '' && body.status !== 'active' && body.status !== 'inactive') fail(400, '', 'Invalid request: status')
    if (![body.quota, body.rate_limit_5h, body.rate_limit_1d, body.rate_limit_7d].every(validLimit)) badLimits()
    let expiresAt: Date | null | undefined
    if (typeof body.expires_at === 'string' && body.expires_at !== '') {
      if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/.test(body.expires_at) || Number.isNaN(Date.parse(body.expires_at))) {
        fail(400, '', 'Invalid expires_at format: parsing time')
      }
      expiresAt = new Date(body.expires_at)
    } else if (body.expires_at === '') expiresAt = null
    assertIPs(body.ip_whitelist, body.ip_blacklist)

    // The key status guard (teamsvc.NewKeyStatusGuard): any status but "active" may be set on a locked key.
    if (!platform && body.status === 'active' && lockedKeys.has(k.id)) fail(403, 'GATEX_KEY_ADMIN_LOCKED', 'this key was disabled by an administrator')
    if (typeof body.name === 'string' && body.name !== '') k.name = goEscape(body.name)
    if (typeof body.group_id === 'number') {
      assertGroup(m, body.group_id)
      k.group_id = body.group_id
    }
    if (body.status === 'active' || body.status === 'inactive') k.status = body.status
    if (typeof body.quota === 'number') {
      k.quota = body.quota
      if (k.status === 'quota_exhausted' && (body.quota <= 0 || body.quota > k.quota_used)) k.status = 'active'
    }
    if (body.reset_quota === true) {
      k.quota_used = 0
      if (k.status === 'quota_exhausted') k.status = 'active'
    }
    if (expiresAt === null) {
      k.expires_at = null
      if (k.status === 'expired') k.status = 'active'
    } else if (expiresAt) {
      k.expires_at = expiresAt.toISOString()
      if (k.status === 'expired' && Date.now() < expiresAt.getTime()) k.status = 'active'
    }
    if (Array.isArray(body.ip_whitelist)) k.ip_whitelist = body.ip_whitelist
    if (Array.isArray(body.ip_blacklist)) k.ip_blacklist = body.ip_blacklist
    if (typeof body.rate_limit_5h === 'number') k.rate_limit_5h = body.rate_limit_5h
    if (typeof body.rate_limit_1d === 'number') k.rate_limit_1d = body.rate_limit_1d
    if (typeof body.rate_limit_7d === 'number') k.rate_limit_7d = body.rate_limit_7d
    if (body.reset_rate_limit_usage === true) {
      k.usage_5h = k.usage_1d = k.usage_7d = 0
      k.window_5h_start = k.window_1d_start = k.window_7d_start = null
    }
    k.updated_at = new Date().toISOString()
    return k
  }

  function remove(m: number, id: number, platform = false): ApiKey {
    const k = findKey(m, id)
    // The key delete guard (teamsvc.NewKeyDeleteGuard); a platform key write passes it.
    if (!platform && lockedKeys.has(k.id)) fail(403, 'GATEX_KEY_ADMIN_LOCKED', 'this key was disabled by an administrator')
    store.set(m, keysOf(m).filter((x) => x !== k))
    lockedKeys.delete(k.id)
    keyScopes.delete(k.id)
    return k
  }

  return { findKey, create, update, remove }
}

export function userRoutes(ctx: MockCtx): Record<string, Handler> {
  const idOf = (config: MockRequest): number => Number(String(config.url).split('?')[0].split('/').pop())
  const ops = mockKeyOps(ctx.fail)
  /**
   * 平台托管模式: upstream's key service asks the managed-mode guard first (api_key_service.go GATEX-HOOK, after
   * the ownership check on update and delete). Returns the caller's member id.
   */
  const writer = (c: MockRequest, id?: number): number => {
    const m = ctx.memberId(c)
    if (id !== undefined) ops.findKey(m, id)
    if (mockManagedMode() && !ctx.platform?.(c)) ctx.fail(403, MANAGED_MODE_REASON, MANAGED_MODE_MESSAGE)
    return m
  }

  return {
    'GET /keys': (c) => listKeys(ctx.memberId(c), paramsOf(c)),
    'POST /keys': (c, raw) => withGroup(ops.create(writer(c), raw)),
    'GET /keys/:id': (c) => withGroup(ops.findKey(ctx.memberId(c), idOf(c))),
    'PUT /keys/:id': (c, raw) => withGroup(ops.update(writer(c, idOf(c)), idOf(c), raw)),
    'DELETE /keys/:id': (c) => {
      ops.remove(writer(c, idOf(c)), idOf(c))
      return { message: 'API key deleted successfully' }
    },
    'GET /groups/available': (c) => availableOf(ctx.memberId(c)),
    'GET /usage/dashboard/stats': (c) => {
      const m = ctx.memberId(c)
      const keys = keysOf(m)
      const n = SEED_COUNT[m] ?? 0
      const stats: UserDashboardStats = {
        total_api_keys: keys.length,
        active_api_keys: keys.filter((k) => k.status === 'active').length,
        total_requests: n * 1873,
        total_input_tokens: n * 912000,
        total_output_tokens: n * 301000,
        total_cache_creation_tokens: n * 12000,
        total_cache_read_tokens: n * 54000,
        total_tokens: n * 1279000,
        total_cost: n * 21.4,
        total_actual_cost: n * 19.6,
        today_requests: n * 37,
        today_input_tokens: n * 18200,
        today_output_tokens: n * 6100,
        today_cache_creation_tokens: 0,
        today_cache_read_tokens: n * 900,
        today_tokens: n * 25200,
        today_cost: n * 0.42,
        today_actual_cost: n * 0.39,
        average_duration_ms: n ? 1840 : 0,
        rpm: n ? 3 : 0,
        tpm: n ? 4200 : 0
      }
      return stats
    },
    // Sparse like the backend: only days that have usage rows are returned (every third day is empty here).
    'GET /usage/dashboard/trend': (c): TrendResponse => {
      const m = ctx.memberId(c)
      const p = paramsOf(c)
      const n = SEED_COUNT[m] ?? 0
      const start = new Date(`${p.start_date}T00:00:00`)
      const end = new Date(`${p.end_date}T00:00:00`)
      const trend: TrendDataPoint[] = []
      for (let d = start, i = 0; d <= end; d = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1), i++) {
        if (!n || i % 3 === 2) continue
        const requests = Math.round(n * (20 + ((i * 13) % 29)))
        trend.push({
          date: dayStr(d),
          requests,
          input_tokens: requests * 480,
          output_tokens: requests * 160,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          total_tokens: requests * 640,
          cost: +(requests * 0.011).toFixed(4),
          actual_cost: +(requests * 0.01).toFixed(4)
        })
      }
      return { trend, start_date: p.start_date, end_date: p.end_date, granularity: p.granularity || 'day' }
    }
  }
}
