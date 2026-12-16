/**
 * Mock of the upstream endpoints behind 模型目录, the platform dashboard, 运维监控, 公告 and 审计日志
 * (GET /model-plaza, /admin/dashboard/*, /admin/ops/*, /announcements, /admin/announcements, /admin/audit-logs).
 * Shapes and refusals mirror backend/internal/handler (model_plaza_handler.go, admin/dashboard_handler.go,
 * admin/ops_*.go, announcement_handler.go, admin/announcement_handler.go, admin/audit_log_handler.go).
 */
import type { Announcement, AnnouncementBody, AnnouncementReadRow, UserAnnouncement } from '../announcements'
import type { AuditLog } from '../audit'
import type { ModelPlaza, OwnCatalogResponse, OwnModelAliases } from '../modelPlaza'
import type { OpsAlertEvent, OpsAlertRuleDetail, OpsEmailAlertConfig, OpsErrorDetail, OpsRequestError, OpsRequestRow } from '../ops'
import type { PaginatedResponse } from '../types'
import { mockFlags } from './adminData'
import { people } from './seed'

/** A response whose body is this exact text (what a real server puts on the wire), not an object. */
export class MockText {
  constructor(readonly text: string) {}
}

export interface PlatformCtx {
  platform: (config: Req) => boolean
  /** The upstream user of the caller (one per team membership). */
  nativeId: (config: Req) => number
  fail: (status: number, reason: string, message: string) => never
}

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

const q = (c: Req) => (c.params ?? {}) as Record<string, string | number | undefined>
const idOf = (c: Req, after: string): number => Number(new RegExp(`/${after}/(\\d+)`).exec(String(c.url))?.[1])
function paged<T>(c: Req, all: T[]): PaginatedResponse<T> {
  const page = Math.max(1, Number(q(c).page) || 1)
  const size = Math.max(1, Number(q(c).page_size) || 20)
  return { items: all.slice((page - 1) * size, page * size), total: all.length, page, page_size: size, pages: Math.max(1, Math.ceil(all.length / size)) }
}
const ago = (minutes: number): string => new Date(Date.now() - minutes * 60000).toISOString()

/* ---------------------------------------------------------------- model plaza */

const defaultPlaza = (): ModelPlaza => ({
  description: '价格单位为 **美元 / 百万 token**，以实际扣费为准。',
  groups: [
    {
      id: 1,
      name: 'Claude 标准',
      description: '研发团队默认分组',
      platform: 'anthropic',
      subscription_type: 'standard',
      rate_multiplier: 1,
      peak_rate_enabled: false,
      peak_start: '',
      peak_end: '',
      peak_rate_multiplier: 1,
      is_exclusive: false,
      models: [
        {
          name: 'claude-sonnet-4-5',
          platform: 'anthropic',
          pricing: { billing_mode: 'token', input_price: 3e-6, output_price: 15e-6, cache_write_price: 3.75e-6, cache_read_price: 0.3e-6, per_request_price: null },
          official_pricing: { input_price: 3e-6, output_price: 15e-6, cache_write_price: 3.75e-6, cache_read_price: 0.3e-6 }
        },
        {
          name: 'claude-haiku-4-5',
          platform: 'anthropic',
          pricing: { billing_mode: 'token', input_price: 1e-6, output_price: 5e-6, cache_write_price: 1.25e-6, cache_read_price: 0.1e-6, per_request_price: null },
          official_pricing: { input_price: 1e-6, output_price: 5e-6, cache_write_price: 1.25e-6, cache_read_price: 0.1e-6 }
        }
      ]
    },
    {
      id: 2,
      name: 'OpenAI 高峰',
      description: '',
      platform: 'openai',
      subscription_type: 'standard',
      rate_multiplier: 1.5,
      peak_rate_enabled: true,
      peak_start: '09:00',
      peak_end: '18:00',
      peak_rate_multiplier: 2,
      is_exclusive: false,
      models: [
        {
          name: 'gpt-5',
          platform: 'openai',
          pricing: { billing_mode: 'token', input_price: 1.25e-6, output_price: 10e-6, cache_write_price: null, cache_read_price: 0.125e-6, per_request_price: null },
          official_pricing: { input_price: 1.25e-6, output_price: 10e-6, cache_write_price: null, cache_read_price: 0.125e-6 },
          time_pricing: { timezone: 'Asia/Shanghai', weekdays_only: true, periods: [{ start_time: '00:00', end_time: '08:00', multiplier: 0.5 }] }
        },
        {
          name: 'gpt-image-1',
          platform: 'openai',
          pricing: { billing_mode: 'per_request', input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price: 0.04 },
          official_pricing: null
        },
        // An alias of gpt-5 (group 2 stands for the GateX public group): the public channel prices it like its
        // model, so upstream's plaza lists it as a model of its own.
        {
          name: 'gpt5-legacy',
          platform: 'openai',
          pricing: { billing_mode: 'token', input_price: 1.25e-6, output_price: 10e-6, cache_write_price: null, cache_read_price: 0.125e-6, per_request_price: null },
          official_pricing: null
        }
      ]
    }
  ]
})
let plaza = defaultPlaza()

/** Replace what GET /model-plaza answers (e.g. no groups at all). */
export function setMockPlaza(next: ModelPlaza): void {
  plaza = next
}

/** GateX's GET /gatex/team/me/model-aliases: gpt-5's aliases on group 2, one differing only in case (not in the plaza). */
const defaultModelAliases = (): OwnModelAliases => ({
  group_id: 2,
  subscription_group_id: null,
  subscription_group_ids: [],
  items: [
    { alias: 'GPT-5', model: 'gpt-5' },
    { alias: 'gpt5-legacy', model: 'gpt-5' }
  ]
})
let modelAliases = defaultModelAliases()

/** Replace what GET /gatex/team/me/model-aliases answers. */
export function setMockModelAliases(next: OwnModelAliases): void {
  modelAliases = next
}

/** GateX's GET /gatex/team/me/catalog: published models callable by the current user. */
const defaultOwnCatalog = (): OwnCatalogResponse => ({
  rate_multiplier: 1,
  items: [
    {
      id: 1,
      code: 'qwen3-0-6b',
      platform: 'openai',
      access: 'all',
      display_name: 'Qwen3 0.6B',
      vendor: '通义千问',
      model_type: 'chat',
      context_window: 32768,
      description: '轻量级开源对话模型，适合高频低延迟场景',
      billing_mode: 'token',
      prices: {
        input_price: 0.1e-6,
        output_price: 0.4e-6,
        cache_write_price: 0,
        cache_read_price: 0.002e-6
      },
      aliases: ['qwen-small'],
      available: true,
      rate_multiplier: 1
    },
    {
      id: 2,
      code: 'claude-sonnet-4-5',
      platform: 'anthropic',
      access: 'granted',
      display_name: 'Claude Sonnet 4.5',
      vendor: 'Anthropic',
      model_type: 'chat',
      context_window: 200000,
      description: '高精度推理与代码模型',
      billing_mode: 'token',
      prices: {
        input_price: 3e-6,
        output_price: 15e-6,
        cache_write_price: 3.75e-6,
        cache_read_price: 0.3e-6,
        time_pricing: {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '09:00', end_time: '18:00', multiplier: 2 }]
        }
      },
      aliases: [],
      available: true,
      rate_multiplier: 1
    },
    {
      id: 3,
      code: 'gpt-image-1',
      platform: 'openai',
      access: 'all',
      display_name: 'GPT Image 1',
      vendor: 'OpenAI',
      model_type: 'image',
      context_window: 0,
      description: '高质量文生图模型',
      billing_mode: 'image',
      prices: {
        per_request_price: 0.04
      },
      aliases: [],
      available: false,
      rate_multiplier: 1
    },
    {
      id: 4,
      code: 'qwen3-embedding-8b',
      platform: 'openai',
      access: 'all',
      display_name: 'Qwen3 Embedding 8B',
      vendor: '通义千问',
      model_type: 'embedding',
      context_window: 32768,
      description: '多语言高质量文本向量模型，面向语义检索、知识库召回与聚类排序。',
      billing_mode: 'token',
      prices: {
        input_price: 0.05e-6
      },
      aliases: [],
      available: true,
      rate_multiplier: 1
    },
    {
      id: 5,
      code: 'qwen3-reranker-8b',
      platform: 'openai',
      access: 'all',
      display_name: 'Qwen3 Reranker 8B',
      vendor: '通义千问',
      model_type: 'rerank',
      context_window: 32768,
      description: '高精度跨语种文档重排模型，显著提升 RAG 检索与问答上下文相关性。',
      billing_mode: 'per_request',
      prices: {
        per_request_price: 0.002
      },
      aliases: [],
      available: true,
      rate_multiplier: 1
    }
  ]
})
let ownCatalog = defaultOwnCatalog()

/** Replace what GET /gatex/team/me/catalog answers. */
export function setMockOwnCatalog(next: OwnCatalogResponse): void {
  ownCatalog = next
}

/* ---------------------------------------------------------------- announcements */

interface StoredAnnouncement extends Announcement {
  reads: Map<number, string>
}
const seedAnnouncements = (): StoredAnnouncement[] => [
  {
    id: 1,
    title: '周六凌晨维护',
    content: '# 维护窗口\n\n周六 **02:00–04:00** 暂停服务。\n\n- 密钥不受影响\n- 详情见 [状态页](https://status.example.invalid/)',
    status: 'active',
    notify_mode: 'popup',
    targeting: {},
    created_at: ago(180),
    updated_at: ago(120),
    reads: new Map()
  },
  { id: 2, title: '新模型上线', content: '`claude-haiku-4-5` 已加入默认分组。', status: 'active', notify_mode: 'silent', targeting: {}, created_at: ago(3000), updated_at: ago(3000), reads: new Map([[1004, ago(2000)]]) },
  { id: 3, title: '计费规则草稿', content: '待定。', status: 'draft', notify_mode: 'silent', targeting: { any_of: [{ all_of: [{ type: 'balance', operator: 'lt', value: 1 }] }] }, created_at: ago(5000), updated_at: ago(5000), reads: new Map() }
]
let announcements = seedAnnouncements()
let nextAnnouncementId = 100

const publicView = ({ reads: _r, ...a }: StoredAnnouncement): Announcement => {
  void _r
  return a
}
const unixIso = (v: unknown): string | undefined => (typeof v === 'number' && v > 0 ? new Date(v * 1000).toISOString() : undefined)
function shownNow(a: StoredAnnouncement): boolean {
  const now = Date.now()
  return a.status === 'active' && (!a.starts_at || Date.parse(a.starts_at) <= now) && (!a.ends_at || Date.parse(a.ends_at) > now)
}

/* ---------------------------------------------------------------- audit log */

interface StoredAudit extends AuditLog {
  /** `extra` as the text on the wire (kept apart: numbers beyond 2^53 must survive). */
  extraText?: string
}
const auditRow = (id: number, minutes: number, actor: string, action: string, method: string, path: string, status_code: number, rest: Partial<StoredAudit> = {}): StoredAudit => ({
  id,
  created_at: ago(minutes),
  actor_user_id: actor === 'admin@gatex.dev' ? 1001 : 1002,
  actor_email: actor,
  actor_role: actor === 'admin@gatex.dev' ? 'admin' : 'user',
  auth_method: 'jwt',
  credential_masked: '',
  action,
  method,
  path,
  request_id: `req-${id}`,
  client_ip: '10.0.0.7',
  user_agent: 'Mozilla/5.0',
  status_code,
  latency_ms: 12 + id,
  ...rest
})
const seedAudit = (): StoredAudit[] => [
  auditRow(7, 5, 'admin@gatex.dev', 'gatex.usage_records.body.read', 'GET', '/api/v1/gatex/usage-records/:request_id/body', 200, {
    // 9007199254740993 is 2^53 + 1 and 1.10 keeps its zero: both are lost by JSON.parse.
    extraText: '{"request_id":"req-abc","usage_id":9007199254740993,"ratio":1.10,"part":"request"}'
  }),
  auditRow(6, 30, 'admin@gatex.dev', 'gatex.team.teams.create', 'POST', '/api/v1/gatex/team/teams', 200, { request_body: '{"name":"研发二部","parent_id":2}' }),
  auditRow(5, 60, 'rd-alice@gatex.dev', 'gatex.team.members.balance.create', 'POST', '/api/v1/gatex/team/members/:id/balance', 403),
  auditRow(4, 90, 'admin@gatex.dev', 'gatex.admin.members.mint.create', 'POST', '/api/v1/gatex/admin/members/:id/mint', 200),
  auditRow(3, 200, 'admin@gatex.dev', 'admin.proxies.batch_test.create', 'POST', '/api/v1/admin/proxies/batch-test', 500, { extraText: 'null' }), // "extra": null on the wire
  auditRow(2, 300, 'admin@gatex.dev', 'auth.login', 'POST', '/api/v1/auth/login', 200),
  auditRow(1, 400, 'rd-alice@gatex.dev', 'keys.create', 'POST', '/api/v1/keys', 200)
]
let audit = seedAudit()

/** Replace the audit log (e.g. an empty one). */
export function setMockAuditLogs(rows: AuditLog[]): void {
  audit = rows
}

/* ---------------------------------------------------------------- ops */

/**
 * The failed requests of the mock. `excluded`: a business-limited one (the SLA leaves it out), so the `errors`
 * view of the list and the `sla` column of the distribution count 5 of the 6. The user is the upstream user
 * (alice 1002, bob 1004, and 9001 that no GateX member row stands behind); `user_email` is the synthetic address.
 * `api_key_id` is the key the request came with (alice's two keys 7001 and 7002, bob's 7003; a request refused
 * before its key was known has none).
 */
const ERROR_ROWS: Array<{ status_code: number; excluded: boolean; user_id: number; user_email: string; api_key_id: number | null }> = [
  { status_code: 502, excluded: false, user_id: 1002, user_email: 'rd-alice@gatex.dev', api_key_id: 7001 },
  { status_code: 502, excluded: false, user_id: 1004, user_email: 'platform-bob@gatex.dev', api_key_id: 7003 },
  { status_code: 429, excluded: true, user_id: 1002, user_email: 'rd-alice@gatex.dev', api_key_id: 7002 },
  { status_code: 502, excluded: false, user_id: 9001, user_email: 'legacy@upstream.invalid', api_key_id: null },
  { status_code: 500, excluded: false, user_id: 1004, user_email: 'platform-bob@gatex.dev', api_key_id: 7003 },
  { status_code: 429, excluded: false, user_id: 1002, user_email: 'rd-alice@gatex.dev', api_key_id: 7001 }
]

const requestErrors = (): Array<OpsRequestError & { excluded: boolean }> =>
  ERROR_ROWS.map((row, i) => ({
    id: 60 - i,
    created_at: ago(3 + i * 4),
    phase: 'upstream',
    type: row.status_code === 429 ? 'rate_limit_error' : 'api_error',
    error_owner: 'provider',
    status_code: row.status_code,
    platform: 'anthropic',
    model: 'claude-sonnet-4-5',
    request_id: `req-err-${60 - i}`,
    message: row.status_code === 429 ? 'rate limited by upstream' : 'upstream answered an error',
    user_id: row.user_id,
    user_email: row.user_email,
    api_key_id: row.api_key_id,
    account_name: 'anthropic-main',
    group_name: 'Claude 标准',
    excluded: row.excluded
  }))

/** The failed upstream calls: those behind req-err-60 and req-err-59 (the first two requests above), and two that no request shows. */
const upstreamErrors = (): Array<OpsRequestError & { excluded: boolean }> =>
  [
    { id: 80, request_id: 'req-err-60', status_code: 502, account_name: 'anthropic-main', platform: 'anthropic', excluded: false },
    { id: 79, request_id: 'req-err-59', status_code: 502, account_name: 'anthropic-main', platform: 'anthropic', excluded: false },
    { id: 78, request_id: 'req-up-78', status_code: 429, account_name: 'anthropic-backup', platform: 'anthropic', excluded: true },
    { id: 77, request_id: 'req-up-77', status_code: 529, account_name: 'openai-main', platform: 'openai', excluded: false },
    // An upstream call that failed and was recovered by a retry: the client got a success (status < 400).
    { id: 76, request_id: 'req-up-76', status_code: 200, account_name: 'anthropic-main', platform: 'anthropic', excluded: false }
  ].map((r, i) => ({
    id: r.id,
    created_at: ago(2 + i * 6),
    phase: 'upstream',
    type: r.status_code === 429 ? 'rate_limit_error' : 'upstream_error',
    error_owner: 'provider',
    status_code: r.status_code,
    platform: r.platform,
    model: r.platform === 'openai' ? 'gpt-5' : 'claude-sonnet-4-5',
    request_id: r.request_id,
    message: r.status_code === 429 ? 'rate limited by upstream' : r.status_code < 400 ? 'recovered by a retry' : 'upstream answered an error',
    user_id: null,
    user_email: '',
    account_id: r.account_name === 'openai-main' ? 2 : r.account_name === 'anthropic-backup' ? 3 : 1,
    account_name: r.account_name,
    group_id: r.platform === 'openai' ? 2 : 1,
    group_name: r.platform === 'openai' ? 'OpenAI 标准' : 'Claude 标准',
    excluded: r.excluded
  }))

/** An ops_error_logs row by id (request or upstream error), for the error-records body of teamUsageData.ts. */
export function mockOpsErrorRow(id: number): (OpsRequestError & { kind: 'request' | 'upstream' }) | null {
  const req = requestErrors().find((e) => e.id === id)
  if (req) return { ...req, kind: 'request' }
  const up = upstreamErrors().find((e) => e.id === id)
  return up ? { ...up, kind: 'upstream' } : null
}

/** What the detail endpoints add to a row: the client's body, the upstream payloads, the model mapping. */
const withDetail = <T extends OpsRequestError>(row: T): T & OpsErrorDetail => ({
  ...row,
  error_body: JSON.stringify({ error: { type: 'upstream_error', message: 'upstream request failed' } }),
  error_source: 'upstream_http',
  upstream_endpoint: '/v1/messages',
  inbound_endpoint: '/v1/messages',
  requested_model: 'claude-sonnet-4-5',
  upstream_model: 'claude-sonnet-4-5-20250929',
  request_type: 2,
  upstream_status_code: row.status_code,
  upstream_error_message: row.message,
  upstream_error_detail: JSON.stringify({ type: 'error', error: { type: 'overloaded_error', message: 'Overloaded' } }),
  // As the real server writes it: a JSON text of the upstream events, each with its own body as a JSON text.
  upstream_errors: JSON.stringify([{ kind: 'failover', detail: JSON.stringify({ error: { code: 'overloaded', message: 'Overloaded' } }), message: 'Overloaded', platform: row.platform, account_id: 1, upstream_status_code: row.status_code }]),
  // Where the time went: the auth step was not measured (null), the others were.
  auth_latency_ms: null,
  routing_latency_ms: 5,
  upstream_latency_ms: 1200,
  response_latency_ms: 1230,
  time_to_first_token_ms: 380,
  is_business_limited: false,
  api_key_prefix: 'sk-abc123'
})

/** Requests of the window, newest first: a failure every third row (the failures link to the request errors above). */
const requestRows = (): OpsRequestRow[] =>
  Array.from({ length: 14 }, (_x, i): OpsRequestRow => {
    const failed = i % 3 === 0 && i / 3 < ERROR_ROWS.length
    const openai = i % 4 === 3
    return {
      kind: failed ? 'error' : 'success',
      created_at: ago(1 + i * 2),
      // A success row carries the client's request id with a "client:" prefix (as the real server answers); a failure the gateway's own.
      request_id: failed ? `req-err-${60 - i / 3}` : `client:req-ok-${100 - i}`,
      platform: openai ? 'openai' : 'anthropic',
      model: openai ? 'gpt-5' : 'claude-sonnet-4-5',
      duration_ms: 800 + ((i * 937) % 7000),
      first_token_ms: failed ? null : 200 + ((i * 311) % 1500),
      // A success row has no status code (only a failure does).
      ...(failed ? { status_code: ERROR_ROWS[i / 3].status_code } : {}),
      error_id: failed ? 60 - i / 3 : null,
      phase: failed ? 'upstream' : '',
      message: failed ? 'upstream answered an error' : '',
      // 9001 is an upstream user no GateX member row stands behind (the resolver does not know it).
      user_id: i === 7 ? 9001 : i % 2 ? 1004 : 1002,
      account_id: openai ? 2 : 1,
      group_id: openai ? 2 : 1,
      stream: true
    }
  })

/** 45 events, newest first; the first two are the ones the page's alert panel has always shown. */
const seedAlerts = (): OpsAlertEvent[] =>
  Array.from({ length: 45 }, (_x, i): OpsAlertEvent => {
    const id = 45 - i
    if (i === 0) return { id, rule_id: 1, severity: 'P0', status: 'firing', title: '错误率过高', description: 'error rate above 5% for 5 minutes', metric_value: 7.5, threshold_value: 5, fired_at: ago(12), resolved_at: null, email_sent: false, created_at: ago(12) }
    if (i === 1) return { id, rule_id: 2, severity: 'P1', status: 'resolved', title: 'P99 延迟升高', description: '', metric_value: 12000, threshold_value: 10000, fired_at: ago(400), resolved_at: ago(380), email_sent: true, created_at: ago(400) }
    const status = ['firing', 'resolved', 'manual_resolved'][i % 3]
    return {
      id,
      rule_id: 1 + (i % 4),
      severity: ['P0', 'P1', 'P2', 'P3'][i % 4],
      status,
      title: `告警 ${id}`,
      description: '',
      metric_value: 10 + i,
      threshold_value: 10,
      fired_at: ago(500 + i * 30),
      resolved_at: status === 'firing' ? null : ago(480 + i * 30),
      email_sent: i % 2 === 0,
      created_at: ago(500 + i * 30)
    }
  })

/** The alert rules (GET / POST / PUT / DELETE /admin/ops/alert-rules); ids 1-4 are the rules the seeded events name. */
const seedRules = (): OpsAlertRuleDetail[] => {
  const base = { description: '', enabled: true, operator: '>', window_minutes: 1, sustained_minutes: 2, cooldown_minutes: 10, notify_email: true, filters: null, created_at: ago(9000), updated_at: ago(9000) }
  return [
    { ...base, id: 1, name: '错误率过高', severity: 'P0', metric_type: 'error_rate', threshold: 5, window_minutes: 5 },
    { ...base, id: 2, name: 'P99 延迟升高', severity: 'P1', metric_type: 'concurrency_queue_depth', threshold: 10, description: 'queue depth as a proxy' },
    { ...base, id: 3, name: '账号限流过多', severity: 'P2', metric_type: 'account_rate_limited_count', threshold: 3, notify_email: false, filters: { group_id: 1 } },
    { ...base, id: 4, name: 'CPU 使用率过高', severity: 'P3', metric_type: 'cpu_usage_percent', threshold: 80, enabled: false, cooldown_minutes: 0 }
  ]
}
let rules = seedRules()
let nextRuleId = 100
export const mockAlertRules = (): OpsAlertRuleDetail[] => rules.map((r) => ({ ...r }))

const defaultEmailAlert = (): OpsEmailAlertConfig => ({ enabled: true, recipients: [], min_severity: '', rate_limit_per_hour: 0, batching_window_seconds: 0, include_resolved_alerts: false })
let emailAlert = defaultEmailAlert()
export const mockEmailAlert = (): OpsEmailAlertConfig => ({ ...emailAlert, recipients: [...emailAlert.recipients] })

/** The percent metrics (upstream's isPercentOrRateMetric): their threshold is 0-100. */
const PERCENT_METRICS = new Set(['success_rate', 'error_rate', 'upstream_error_rate', 'cpu_usage_percent', 'memory_usage_percent', 'group_available_ratio', 'group_rate_limit_ratio', 'account_error_ratio'])
const RULE_METRICS = new Set([...PERCENT_METRICS, 'concurrency_queue_depth', 'group_available_accounts', 'account_rate_limited_count', 'account_error_count', 'account_temp_unscheduled_count', 'overload_account_count', 'proxy_expired_count', 'proxy_expiring_soon_count'])

/** The alerts as they are now (they change while a page is open: a rule fires, an alert is resolved). */
let alerts = seedAlerts()
const alertEvents = (): OpsAlertEvent[] => alerts

/** Test hook: a new alert fires (it becomes the newest event). */
export function mockFireAlert(over: Partial<OpsAlertEvent> = {}): OpsAlertEvent {
  const id = Math.max(0, ...alerts.map((e) => e.id)) + 1
  const now = new Date().toISOString()
  const e: OpsAlertEvent = { id, rule_id: 1, severity: 'P0', status: 'firing', title: `新告警 ${id}`, description: '', metric_value: 9, threshold_value: 5, fired_at: now, resolved_at: null, email_sent: false, created_at: now, ...over }
  alerts = [e, ...alerts]
  return e
}
/** Test hook: an alert is resolved (it stays where it is in the list, with its new status). */
export function mockResolveAlert(id: number): void {
  alerts = alerts.map((e) => (e.id === id ? { ...e, status: 'resolved', resolved_at: new Date().toISOString() } : e))
}

/** The realtime monitor: off, the concurrency endpoints say `enabled: false` and the page says so. */
let realtimeOn = true
export function setMockOpsRealtime(on: boolean): void {
  realtimeOn = on
}

/** A server that knows the dashboard's `model` (it echoes `filter_applied` and lists the models); off, an older one that ignores it. */
let opsModelFilter = true
export function setMockOpsModelFilter(on: boolean): void {
  opsModelFilter = on
}
/** The models of the mock's window, most requests first. */
const OPS_MODELS = [
  { model: 'claude-sonnet-4-5', request_count: 820 },
  { model: 'gpt-4o', request_count: 310 },
  { model: 'gemini-2.5-pro', request_count: 70 }
]

/** The server's load is a raw ratio (66.666...), not a rounded number: the page rounds what it shows. */
const LOAD = (used: number, max: number, waiting = 0) => ({ current_in_use: used, max_capacity: max, load_percentage: max > 0 ? (used / max) * 100 : 0, waiting_in_queue: waiting })

/** The catalog's public group (a composite group upstream: its accounts are of several platforms). */
export const MOCK_PUBLIC_GROUP_ID = 41
const GROUPS = {
  claude: { id: 1, name: 'Claude 标准', platform: 'anthropic' },
  openai: { id: 2, name: 'OpenAI 标准', platform: 'openai' },
  public: { id: MOCK_PUBLIC_GROUP_ID, name: 'gatex-public', platform: 'composite' }
}
interface OpsAccountState {
  is_rate_limited?: boolean
  rate_limit_remaining_sec?: number
  is_overloaded?: boolean
  overload_remaining_sec?: number
  has_error?: boolean
  error_message?: string
}
/**
 * The accounts of 运维监控 (concurrency, availability). An account is in one or more groups; the in-flight scene of
 * the live mock (providersData liveScene) runs claude-sonnet-4-5 on 1 and 3 and gpt-5 on 5 and 6, so their slots in
 * use are at least what is in flight on them there.
 */
const ACCOUNTS: Array<{ id: number; name: string; platform: string; groups: Array<(typeof GROUPS)[keyof typeof GROUPS]>; load: ReturnType<typeof LOAD>; state: OpsAccountState }> = [
  { id: 1, name: 'anthropic-main', platform: 'anthropic', groups: [GROUPS.claude, GROUPS.public], load: LOAD(18, 20, 2), state: {} },
  { id: 3, name: 'anthropic-backup', platform: 'anthropic', groups: [GROUPS.claude, GROUPS.public], load: LOAD(13, 16), state: { is_rate_limited: true, rate_limit_remaining_sec: 125 } },
  { id: 2, name: 'openai-main', platform: 'openai', groups: [GROUPS.openai], load: LOAD(4, 30), state: { has_error: true, error_message: 'invalid api key' } },
  { id: 5, name: 'siliconflow-pool', platform: 'openai', groups: [GROUPS.public], load: LOAD(8, 20), state: {} },
  { id: 6, name: 'azure-openai', platform: 'openai', groups: [GROUPS.public], load: LOAD(1, 10, 1), state: { is_overloaded: true, overload_remaining_sec: 40 } },
  { id: 12, name: 'deepseek-official', platform: 'openai', groups: [GROUPS.public], load: LOAD(0, 16), state: {} },
  { id: 14, name: 'glm-selfhost', platform: 'openai', groups: [GROUPS.public], load: LOAD(0, 8), state: {} }
]

/**
 * GET /gatex/admin/catalog/serving over the accounts above: what the public group serves now. siliconflow-pool serves
 * three models (one figure of its own, the same under each); glm-5.3 has a disabled source; glm-5.3-flash has a delist
 * not complete yet. The codes with traffic are those of the live scene (gpt-5, claude-sonnet-4-5).
 */
function seedServing() {
  const src = (account_id: number, upstream_model: string, enabled = true) => {
    const a = ACCOUNTS.find((x) => x.id === account_id)
    const provider: Record<number, { provider_kind: 'vendor' | 'self_hosted'; vendor_name: string }> = {
      1: { provider_kind: 'vendor', vendor_name: 'Anthropic' },
      3: { provider_kind: 'vendor', vendor_name: 'Anthropic' },
      5: { provider_kind: 'vendor', vendor_name: '硅基流动' },
      6: { provider_kind: 'vendor', vendor_name: 'Azure OpenAI' },
      12: { provider_kind: 'vendor', vendor_name: 'DeepSeek' },
      14: { provider_kind: 'self_hosted', vendor_name: '' }
    }
    // Every enabled source applied by the last reconciliation (a disabled one never is).
    return { account_id, account_name: a?.name ?? '', ...(provider[account_id] ?? { provider_kind: '' as const, vendor_name: '' }), upstream_model, enabled, applied: enabled, unapplied_reason: '' as '' | 'not_provider' | 'not_in_mapping' }
  }
  const m = (id: number, code: string, platform: string, display_name: string, sources: ReturnType<typeof src>[], pending_action: '' | 'publish' | 'delist' = '') => ({ id, code, platform, display_name, status: 'published' as const, pending_action, last_publish_error: '', sources, pending_account_ids: [] as number[] })
  return {
    group_id: MOCK_PUBLIC_GROUP_ID as number | null,
    models: [
      m(21, 'claude-sonnet-4-5', 'anthropic', 'Claude Sonnet 4.5', [src(1, 'claude-sonnet-4-5-20250929'), src(3, 'claude-sonnet-4-5-20250929')]),
      m(22, 'deepseek-v4.1-flash-1017', 'openai', 'DeepSeek V4.1 Flash', [src(12, 'deepseek-chat'), src(5, 'deepseek-ai/DeepSeek-V4.1-Flash')]),
      m(23, 'glm-5.3', 'openai', 'GLM-5.3', [src(14, 'glm-5.3'), src(5, 'zai-org/GLM-5.3'), src(12, 'glm-5.3', false)]),
      m(24, 'glm-5.3-flash', 'openai', 'GLM-5.3 Flash', [src(14, 'glm-5.3-flash')], 'delist'),
      m(25, 'gpt-5', 'openai', 'GPT-5', [src(5, 'openai/gpt-5'), src(6, 'gpt-5-2025-08-07')])
    ]
  }
}
let serving = seedServing()
/** Test hook: what the public group serves (null group: nothing was ever published). */
export function setMockServing(next: ReturnType<typeof seedServing>): void {
  serving = JSON.parse(JSON.stringify(next))
}
/** Test hook: the seeded answer, to start a variation from. */
export const mockServingSeed = (): ReturnType<typeof seedServing> => seedServing()
const USER_LOAD: Record<string, { user_id: number; user_email: string; username: string; current_in_use: number; max_capacity: number; load_percentage: number; waiting_in_queue: number }> = {
  '1002': { user_id: 1002, user_email: 'rd-alice@gatex.dev', username: 'Alice', ...LOAD(3, 5, 1) },
  '1004': { user_id: 1004, user_email: 'platform-bob@gatex.dev', username: 'Bob', ...LOAD(1, 3) },
  '9001': { user_id: 9001, user_email: 'legacy@upstream.invalid', username: '', ...LOAD(2, 10) }
}

/** The accounts of a platform and group filter, as upstream's ops endpoints read them. */
function scoped(c: Req) {
  const { platform, group_id } = q(c)
  return ACCOUNTS.filter((a) => (!platform || a.platform === platform) && (!group_id || a.groups.some((g) => g.id === Number(group_id))))
}
/** The groups an account counts in: only the filtered one when there is a group filter (upstream's GetConcurrencyStats). */
const groupsOf = (c: Req, a: (typeof ACCOUNTS)[number]) => (q(c).group_id ? a.groups.filter((g) => g.id === Number(q(c).group_id)) : a.groups)
const available = (a: (typeof ACCOUNTS)[number]) => !a.state.is_rate_limited && !a.state.is_overloaded && !a.state.has_error

function concurrency(c: Req) {
  // The realtime monitor off: the server answers `enabled: false` and empty maps.
  const rows = realtimeOn ? scoped(c) : []
  const sum = (list: typeof rows) => LOAD(list.reduce((s, a) => s + a.load.current_in_use, 0), list.reduce((s, a) => s + a.load.max_capacity, 0), list.reduce((s, a) => s + a.load.waiting_in_queue, 0))
  const platforms = [...new Set(rows.map((a) => a.platform))]
  const groups = [...new Map(rows.flatMap((a) => groupsOf(c, a)).map((g) => [g.id, g])).values()]
  return {
    enabled: realtimeOn,
    platform: Object.fromEntries(platforms.map((p) => [p, { platform: p, ...sum(rows.filter((a) => a.platform === p)) }])),
    group: Object.fromEntries(groups.map((g) => [String(g.id), { group_id: g.id, group_name: g.name, platform: g.platform, ...sum(rows.filter((a) => groupsOf(c, a).includes(g))) }])),
    // The account's display group: the filtered one, else its first.
    account: Object.fromEntries(rows.map((a) => [String(a.id), { account_id: a.id, account_name: a.name, platform: a.platform, group_id: groupsOf(c, a)[0].id, group_name: groupsOf(c, a)[0].name, ...a.load }]))
  }
}

function availability(c: Req) {
  const rows = realtimeOn ? scoped(c) : []
  const counts = (list: typeof rows) => ({ total_accounts: list.length, available_count: list.filter(available).length, rate_limit_count: list.filter((a) => a.state.is_rate_limited).length, error_count: list.filter((a) => a.state.has_error).length })
  const platforms = [...new Set(rows.map((a) => a.platform))]
  // Every group of the accounts read, and the first one as the account's group, filter or not (upstream's GetAccountAvailabilityStats).
  const groups = [...new Map(rows.flatMap((a) => a.groups).map((g) => [g.id, g])).values()]
  return {
    enabled: realtimeOn,
    platform: Object.fromEntries(platforms.map((p) => [p, { platform: p, ...counts(rows.filter((a) => a.platform === p)) }])),
    group: Object.fromEntries(groups.map((g) => [String(g.id), { group_id: g.id, group_name: g.name, platform: g.platform, ...counts(rows.filter((a) => a.groups.includes(g))) }])),
    account: Object.fromEntries(
      rows.map((a) => [
        String(a.id),
        {
          account_id: a.id,
          account_name: a.name,
          platform: a.platform,
          group_id: a.groups[0].id,
          group_name: a.groups[0].name,
          status: a.state.has_error ? 'error' : 'active',
          is_available: available(a),
          is_rate_limited: !!a.state.is_rate_limited,
          rate_limit_remaining_sec: a.state.rate_limit_remaining_sec,
          is_overloaded: !!a.state.is_overloaded,
          overload_remaining_sec: a.state.overload_remaining_sec,
          has_error: !!a.state.has_error,
          error_message: a.state.error_message ?? ''
        }
      ])
    )
  }
}

export function resetPlatformData(): void {
  realtimeOn = true
  opsModelFilter = true
  serving = seedServing()
  alerts = seedAlerts()
  rules = seedRules()
  nextRuleId = 100
  emailAlert = defaultEmailAlert()
  plaza = defaultPlaza()
  modelAliases = defaultModelAliases()
  ownCatalog = defaultOwnCatalog()
  announcements = seedAnnouncements()
  nextAnnouncementId = 100
  audit = seedAudit()
  resetThresholds()
}

/** Test hook: what GET /admin/ops/settings/metric-thresholds answers (a missing key = no threshold). */
export function setMockMetricThresholds(next: Record<string, number | null>): void {
  metricThresholds = next
}

const POINTS: Record<string, number> = { '5m': 5, '30m': 30, '1h': 60, '6h': 72, '24h': 96 }

/** Buckets of a window: its `time_range`, or an explicit start and end (one bucket per five minutes, at most 120). */
function pointsOf(c: Req): number {
  const { start_time, end_time } = q(c)
  if (start_time && end_time) {
    const minutes = (Date.parse(String(end_time)) - Date.parse(String(start_time))) / 60000
    return Math.max(1, Math.min(120, Math.round(minutes / 5)))
  }
  return POINTS[String(q(c).time_range)] ?? 60
}

/** The start of bucket `i` of `count`: spread over an explicit start and end when there are, else the last `count` minutes. */
function bucketAt(c: Req, count: number): (i: number) => string {
  const { start_time, end_time } = q(c)
  const start = Date.parse(String(start_time))
  const end = Date.parse(String(end_time))
  if (start_time && end_time && end > start) return (i) => new Date(start + (i * (end - start)) / count).toISOString()
  return (i) => ago(count - i)
}

/** A platform or a group in the filter shows a share of the traffic (so a test can see the filter reach the numbers). */
const scaleOf = (c: Req): number => (q(c).platform ? 0.5 : 1) * (q(c).group_id ? 0.4 : 1) * (modelOf(c) ? 0.25 : 1)
/** The model a dashboard read is narrowed to: none when the mock plays an older server. */
const modelOf = (c: Req): string => (opsModelFilter ? String(q(c).model ?? '') : '')
/** The echo of a model-filtered read (repository: service.FilterAppliedOf); nothing without a model. */
const appliedOf = (c: Req) => (modelOf(c) ? { filter_applied: { platform: String(q(c).platform ?? '') || undefined, group_id: q(c).group_id ? Number(q(c).group_id) : undefined, model: modelOf(c), query_mode: 'raw' } } : {})

let metricThresholds: Record<string, number | null> = {}
const resetThresholds = () => {
  metricThresholds = { sla_percent_min: 99.5, ttft_p99_ms_max: 2000, request_error_rate_percent_max: 1, upstream_error_rate_percent_max: 1 }
}
resetThresholds()

function throughputTrend(c: Req, count: number, at: (i: number) => string) {
  const k = scaleOf(c)
  return {
    bucket: '1m',
    points: Array.from({ length: count }, (_x, i) => ({ bucket_start: at(i), request_count: 20 + (i % 7), token_consumed: 90000, switch_count: i % 5 === 0 ? 1 : 0, qps: (0.3 + (i % 7) * 0.1) * k, tps: 1500 * k })),
    // The breakdown of the server (repository/ops_repo_trends.go): no filter, the platforms; a platform, its groups;
    // a group, nothing further to split.
    by_platform: !modelOf(c) && !q(c).platform && !q(c).group_id ? [{ platform: 'anthropic', request_count: 800, token_consumed: 3600000 }, { platform: 'openai', request_count: 400, token_consumed: 1800000 }] : [],
    top_groups:
      !modelOf(c) && q(c).platform && !q(c).group_id
        ? [
            { group_id: 1, group_name: 'Claude 标准', request_count: 700, token_consumed: 3200000, platform: 'anthropic' },
            { group_id: 2, group_name: 'OpenAI 标准', request_count: 500, token_consumed: 2200000, platform: 'openai' }
          ]
            .filter((g) => g.platform === q(c).platform)
            .map(({ platform: _p, ...g }) => (void _p, g))
        : []
  }
}

export function platformRoutes(ctx: PlatformCtx): Record<string, Handler> {
  const admin = (c: Req) => {
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
  }
  const ops = (c: Req) => {
    admin(c)
    if (!mockFlags().ops_monitoring_enabled) ctx.fail(404, 'OPS_DISABLED', 'Ops monitoring is disabled')
  }
  /** upstream's validateOpsAlertRulePayload: the rule's fields as saved, or a 400 with its message. */
  const checkRule = (raw: unknown): Omit<OpsAlertRuleDetail, 'id' | 'created_at' | 'updated_at'> => {
    const b = (raw ?? {}) as Partial<OpsAlertRuleDetail>
    const bad = (msg: string) => ctx.fail(400, 'BAD_REQUEST', msg)
    if (!String(b.name ?? '').trim()) bad('name is required')
    if (!RULE_METRICS.has(String(b.metric_type))) bad('metric_type must be one of the known metrics')
    if (!['>', '>=', '<', '<=', '==', '!='].includes(String(b.operator))) bad('operator must be one of: >, <, >=, <=, ==, !=')
    const th = Number(b.threshold)
    if (typeof b.threshold !== 'number' || !Number.isFinite(th) || th < 0) bad('threshold must be >= 0')
    if (PERCENT_METRICS.has(String(b.metric_type)) && th > 100) bad(`threshold must be between 0 and 100 for metric_type ${b.metric_type}`)
    if (![1, 5, 60].includes(Number(b.window_minutes ?? 1))) bad('window_minutes must be one of: 1, 5, 60')
    const sus = Number(b.sustained_minutes ?? 1)
    if (!Number.isInteger(sus) || sus < 1 || sus > 1440) bad('sustained_minutes must be between 1 and 1440')
    const cool = Number(b.cooldown_minutes ?? 0)
    if (!Number.isInteger(cool) || cool < 0 || cool > 1440) bad('cooldown_minutes must be between 0 and 1440')
    const sev = String(b.severity ?? '').toUpperCase() || 'P2'
    if (!['P0', 'P1', 'P2', 'P3'].includes(sev)) bad('severity must be one of: P0, P1, P2, P3')
    return {
      name: String(b.name).trim(),
      description: String(b.description ?? ''),
      enabled: b.enabled ?? true,
      severity: sev,
      metric_type: String(b.metric_type),
      operator: String(b.operator),
      threshold: th,
      window_minutes: Number(b.window_minutes ?? 1),
      sustained_minutes: sus,
      cooldown_minutes: cool,
      notify_email: b.notify_email ?? true,
      filters: b.filters ?? null
    }
  }
  const announcement = (c: Req): StoredAnnouncement => {
    const a = announcements.find((x) => x.id === idOf(c, 'announcements'))
    if (!a) ctx.fail(404, 'ANNOUNCEMENT_NOT_FOUND', 'announcement not found')
    return a
  }
  const fromBody = (raw: unknown): Omit<Announcement, 'id' | 'created_at' | 'updated_at'> => {
    const b = (raw ?? {}) as Partial<AnnouncementBody>
    if (!String(b.title ?? '').trim() || !String(b.content ?? '').trim()) ctx.fail(400, 'INVALID_REQUEST', 'Invalid request: title and content are required')
    return { title: String(b.title), content: String(b.content), status: b.status ?? 'draft', notify_mode: b.notify_mode ?? 'silent', targeting: b.targeting ?? {}, starts_at: unixIso(b.starts_at), ends_at: unixIso(b.ends_at) }
  }

  /**
   * The two error lists: search, status codes, view, sort and page, on the server. As the handlers do
   * (ops_handler.go): `status_codes_other` is read by neither (only the repository knows it), and the upstream
   * list reads no `phase` and no `error_owner` (it is fixed to the provider's upstream and account-auth failures).
   */
  const errorList = (c: Req, all: Array<OpsRequestError & { excluded: boolean }>, readsPhaseAndOwner: boolean): PaginatedResponse<OpsRequestError> => {
    ops(c)
    const p = q(c)
    const codes = String(p.status_codes ?? '').split(',').filter(Boolean).map(Number)
    const view = String(p.view ?? 'errors')
    const needle = String(p.q ?? '').toLowerCase()
    let rows = all.filter(
      (e) =>
        (codes.length === 0 || codes.includes(e.status_code)) &&
        (!readsPhaseAndOwner || !p.phase || e.phase === p.phase) &&
        (!readsPhaseAndOwner || !p.error_owner || e.error_owner === p.error_owner) &&
        (!p.platform || e.platform === p.platform) &&
        (!p.group_id || e.group_id === Number(p.group_id)) &&
        (!p.user_id || e.user_id === Number(p.user_id)) &&
        (!p.api_key_id || e.api_key_id === Number(p.api_key_id)) &&
        (!needle || e.message.toLowerCase().includes(needle) || e.request_id.toLowerCase().includes(needle)) &&
        (view === 'all' || (view === 'excluded' ? e.excluded : !e.excluded))
    )
    const dir = p.sort_order === 'asc' ? 1 : -1
    if (p.sort_by === 'status_code') rows = rows.slice().sort((a, b) => dir * (a.status_code - b.status_code))
    else if (p.sort_by === 'model') rows = rows.slice().sort((a, b) => dir * a.model.localeCompare(b.model))
    else if (p.sort_order === 'asc') rows = rows.slice().reverse()
    return paged(c, rows.map(({ excluded: _e, ...row }) => (void _e, row)))
  }
  const errorDetail = (c: Req, all: Array<OpsRequestError & { excluded: boolean }>, segment: string): OpsErrorDetail => {
    ops(c)
    const row = all.find((e) => e.id === idOf(c, segment))
    if (!row) ctx.fail(404, 'NOT_FOUND', 'error not found')
    const { excluded, ...rest } = row
    return { ...withDetail(rest), is_business_limited: excluded }
  }

  return {
    'GET /model-plaza': (c) => {
      ctx.nativeId(c)
      if (!mockFlags().model_plaza_enabled) ctx.fail(404, '', 'Model plaza is not enabled')
      return plaza
    },
    'GET /gatex/team/me/model-aliases': (c) => {
      ctx.nativeId(c)
      return modelAliases
    },
    'GET /gatex/team/me/catalog': (c) => {
      ctx.nativeId(c)
      return ownCatalog
    },

    /* ---- dashboard ---- */
    'GET /admin/dashboard/stats': (c) => {
      admin(c)
      return {
        total_users: 42,
        today_new_users: 1,
        active_users: 9,
        stats_updated_at: ago(1),
        stats_stale: false,
        total_api_keys: 31,
        active_api_keys: 27,
        total_accounts: 6,
        normal_accounts: 4,
        error_accounts: 1,
        ratelimit_accounts: 1,
        overload_accounts: 0,
        total_requests: 182340,
        total_tokens: 912000000,
        total_cost: 2300.5,
        total_actual_cost: 2105.25,
        today_requests: 1840,
        today_tokens: 9120000,
        today_cost: 23.5,
        today_actual_cost: 21.0525,
        average_duration_ms: 2350,
        rpm: 12,
        tpm: 48000
      }
    },
    // The trend and model split of the dashboard, and GateX's latency and ranking reads: mock/dashboardData.ts.

    /* ---- ops ---- */
    'GET /admin/ops/realtime-traffic': (c) => {
      ops(c)
      const k = scaleOf(c)
      const rate = (current: number, peak: number, avg: number) => (realtimeOn ? { current: +(current * k).toFixed(2), peak: +(peak * k).toFixed(2), avg: +(avg * k).toFixed(2) } : { current: 0, peak: 0, avg: 0 })
      // The realtime monitor off: `enabled: false` and an all-zero summary (not null), as the server answers.
      return { enabled: realtimeOn, summary: { window: String(q(c).window ?? '1min'), start_time: ago(1), end_time: ago(0), platform: String(q(c).platform ?? ''), group_id: q(c).group_id ? Number(q(c).group_id) : null, ...(String(q(c).window) === '30min' ? { qps: rate(7.9, 7.8, 6.2), tps: rate(589.9, 559.2, 459.4) } : { qps: rate(1.5, 4.25, 1.2), tps: rate(5200, 9800, 4100) }) }, timestamp: ago(0) }
    },
    'GET /admin/ops/dashboard/snapshot-v2': (c) => {
      ops(c)
      const k = scaleOf(c)
      const count = pointsOf(c)
      const at = bucketAt(c, count)
      const n =(v: number) => Math.round(v * k)
      return {
        generated_at: ago(0),
        overview: {
          request_count_total: n(1200),
          success_count: n(1194),
          error_count_total: n(6),
          business_limited_count: n(1),
          request_count_sla: n(1199),
          error_count_sla: n(5),
          upstream_error_count_excl_429_529: n(4),
          upstream_429_count: n(1),
          upstream_529_count: 0,
          token_consumed: n(5400000),
          sla: 0.99583,
          error_rate: 0.00417,
          upstream_error_rate: 0.00417,
          qps: { current: 1.4 * k, peak: 4 * k, avg: 1.1 * k },
          tps: { current: 5000 * k, peak: 9000 * k, avg: 4000 * k },
          duration: { p50_ms: 1200, p90_ms: 3100, p95_ms: 4200, p99_ms: 9100, avg_ms: 1800, max_ms: 21000 },
          ttft: { p50_ms: 400, p90_ms: 700, p95_ms: 900, p99_ms: 1500, avg_ms: 520, max_ms: 3100 },
          output_tps: { p5: 18.2, p10: 24.1, p50: 61.3, avg: 58.7, sample_count: 840 },
          health_score: 92,
          system_metrics: {
            cpu_usage_percent: 35.2,
            memory_used_mb: 4915,
            memory_total_mb: 8192,
            memory_usage_percent: 60,
            db_ok: true,
            redis_ok: true,
            db_max_open_conns: 256,
            redis_pool_size: 4096,
            redis_conn_total: 24,
            redis_conn_idle: 20,
            db_conn_active: 8,
            db_conn_idle: 16,
            db_conn_waiting: 0,
            goroutine_count: 640,
            concurrency_queue_depth: 0,
            account_switch_count: 3
          },
          job_heartbeats: [
            { job_name: 'ops_metrics_collector', last_run_at: ago(1), last_success_at: ago(1), last_error_at: null, last_error: null, last_duration_ms: 42, last_result: 'ok', updated_at: ago(1) },
            { job_name: 'ops_alert_evaluator', last_run_at: ago(2), last_success_at: ago(40), last_error_at: ago(2), last_error: 'rule 3: query timed out', last_duration_ms: 5000, last_result: 'error', updated_at: ago(2) }
          ]
        },
        throughput_trend: throughputTrend(c, count, at),
        ...appliedOf(c),
        error_trend: {
          bucket: '1m',
          points: Array.from({ length: count }, (_x, i) => ({
            bucket_start: at(i),
            error_count_total: (i % 9 === 0 ? 1 : 0) + (i % 11 === 0 ? 1 : 0) + (i === 3 ? 1 : 0),
            business_limited_count: i === 3 ? 1 : 0,
            error_count_sla: i % 9 === 0 ? 1 : 0,
            upstream_error_count_excl_429_529: i % 11 === 0 ? 1 : 0,
            upstream_429_count: 0,
            upstream_529_count: 0
          }))
        }
      }
    },
    // The switch-rate chart asks for the last five hours with an explicit start and end.
    'GET /admin/ops/dashboard/throughput-trend': (c) => {
      ops(c)
      const count = pointsOf(c)
      return { ...throughputTrend(c, count, bucketAt(c, count)), ...appliedOf(c) }
    },
    'GET /admin/ops/dashboard/models': (c) => {
      ops(c)
      if (!opsModelFilter) ctx.fail(404, 'NOT_FOUND', 'not found')
      return { models: OPS_MODELS }
    },
    'GET /admin/ops/settings/metric-thresholds': (c) => {
      ops(c)
      return { ...metricThresholds }
    },
    'GET /admin/ops/dashboard/latency-histogram': (c) => {
      ops(c)
      return { start_time: ago(60), end_time: ago(0), platform: String(q(c).platform ?? ''), group_id: q(c).group_id ? Number(q(c).group_id) : null, total_requests: Math.round(1200 * scaleOf(c)), buckets: [{ range: '0-100ms', count: 0 }, { range: '100-200ms', count: 46 }, { range: '200-500ms', count: 466 }, { range: '500-1000ms', count: 937 }, { range: '1000-2000ms', count: 1551 }, { range: '2000ms+', count: 1214 }], ...appliedOf(c) }
    },
    'GET /admin/ops/dashboard/error-distribution': (c) => {
      ops(c)
      const all = requestErrors()
      const codes = [...new Set(all.map((e) => e.status_code))]
      const items = codes.map((status_code) => {
        const rows = all.filter((e) => e.status_code === status_code)
        return { status_code, total: rows.length, sla: rows.filter((e) => !e.excluded).length, business_limited: rows.filter((e) => e.excluded).length }
      })
      return { total: all.length, items: items.sort((a, b) => b.total - a.total || a.status_code - b.status_code) }
    },
    'GET /admin/ops/alert-events': (c) => {
      ops(c)
      const p = q(c)
      let rows = alertEvents()
      if (p.severity) rows = rows.filter((e) => e.severity === p.severity)
      if (p.status) rows = rows.filter((e) => e.status === p.status)
      // An explicit window, as the server reads it (the `time_range` presets are not applied by the mock).
      if (p.start_time && p.end_time) rows = rows.filter((e) => Date.parse(e.fired_at) >= Date.parse(String(p.start_time)) && Date.parse(e.fired_at) <= Date.parse(String(p.end_time)))
      if (p.email_sent !== undefined && p.email_sent !== '') rows = rows.filter((e) => String(e.email_sent) === String(p.email_sent))
      // The cursor: rows after the one named (newest first, ties broken by id).
      if (p.before_fired_at && p.before_id) {
        const at = Date.parse(String(p.before_fired_at))
        rows = rows.filter((e) => Date.parse(e.fired_at) < at || (Date.parse(e.fired_at) === at && e.id < Number(p.before_id)))
      }
      return rows.slice(0, Number(p.limit) || 20)
    },
    'GET /admin/ops/alert-rules': (c) => {
      ops(c)
      return mockAlertRules()
    },
    'POST /admin/ops/alert-rules': (c, raw) => {
      ops(c)
      const r: OpsAlertRuleDetail = { ...checkRule(raw), id: nextRuleId++, created_at: new Date().toISOString(), updated_at: new Date().toISOString() }
      rules = [...rules, r]
      return { ...r }
    },
    'PUT /admin/ops/alert-rules/:id': (c, raw) => {
      ops(c)
      const id = idOf(c, 'alert-rules')
      const old = rules.find((r) => r.id === id)
      if (!old) ctx.fail(404, 'NOT_FOUND', 'alert rule not found')
      const r: OpsAlertRuleDetail = { ...old!, ...checkRule(raw), id, updated_at: new Date().toISOString() }
      rules = rules.map((x) => (x.id === id ? r : x))
      return { ...r }
    },
    'DELETE /admin/ops/alert-rules/:id': (c) => {
      ops(c)
      const id = idOf(c, 'alert-rules')
      if (!rules.some((r) => r.id === id)) ctx.fail(404, 'NOT_FOUND', 'alert rule not found')
      rules = rules.filter((r) => r.id !== id)
      return { deleted: true }
    },
    'GET /admin/ops/email-notification/config': (c) => {
      ops(c)
      return { alert: mockEmailAlert(), report: { enabled: false, recipients: [] } }
    },
    // The alert part only is replaced (upstream: a nil part is left as it is); min_severity is '' or critical / warning / info.
    'PUT /admin/ops/email-notification/config': (c, raw) => {
      ops(c)
      const a = ((raw ?? {}) as { alert?: Partial<OpsEmailAlertConfig> }).alert
      if (a) {
        if (!['', 'critical', 'warning', 'info'].includes(String(a.min_severity ?? ''))) ctx.fail(400, 'BAD_REQUEST', 'alert.min_severity must be one of: critical, warning, info, or empty')
        if (Number(a.rate_limit_per_hour) < 0) ctx.fail(400, 'BAD_REQUEST', 'alert.rate_limit_per_hour must be >= 0')
        emailAlert = { ...emailAlert, ...a, recipients: Array.isArray(a.recipients) ? [...a.recipients] : emailAlert.recipients } as OpsEmailAlertConfig
      }
      return { alert: mockEmailAlert(), report: { enabled: false, recipients: [] } }
    },
    'GET /admin/ops/alert-events/:id': (c) => {
      ops(c)
      const e = alertEvents().find((x) => x.id === idOf(c, 'alert-events'))
      if (!e) ctx.fail(404, 'NOT_FOUND', 'alert event not found')
      return e
    },
    'GET /admin/ops/request-errors': (c): PaginatedResponse<OpsRequestError> => errorList(c, requestErrors(), true),
    'GET /admin/ops/upstream-errors': (c): PaginatedResponse<OpsRequestError> => errorList(c, upstreamErrors(), false),
    'GET /admin/ops/request-errors/:id': (c) => errorDetail(c, requestErrors(), 'request-errors'),
    'GET /admin/ops/upstream-errors/:id': (c) => errorDetail(c, upstreamErrors(), 'upstream-errors'),
    'GET /admin/ops/request-errors/:id/upstream-errors': (c) => {
      ops(c)
      const parent = requestErrors().find((e) => e.id === idOf(c, 'request-errors'))
      if (!parent) ctx.fail(404, 'NOT_FOUND', 'error not found')
      return paged(c, upstreamErrors().filter((u) => u.request_id === parent.request_id).map(({ excluded: _e, ...r }) => (void _e, withDetail(r))))
    },
    'GET /admin/ops/requests': (c): PaginatedResponse<OpsRequestRow> => {
      ops(c)
      const p = q(c)
      // A page larger than 100 is cut to 100, not refused (the server clamps it).
      if (Number(p.page_size) > 100) c.params = { ...(c.params as object), page_size: 100 }
      let rows = requestRows().filter((r) => (!p.platform || r.platform === p.platform) && (!p.kind || p.kind === 'all' || r.kind === p.kind))
      if (p.sort === 'duration_desc') rows = rows.slice().sort((a, b) => (b.duration_ms ?? 0) - (a.duration_ms ?? 0))
      else if (p.sort === 'ttft_desc') rows = rows.slice().sort((a, b) => (b.first_token_ms ?? 0) - (a.first_token_ms ?? 0))
      return paged(c, rows)
    },
    'GET /admin/ops/concurrency': (c) => {
      ops(c)
      return concurrency(c)
    },
    'GET /admin/ops/account-availability': (c) => {
      ops(c)
      return availability(c)
    },
    'GET /admin/ops/user-concurrency': (c) => {
      ops(c)
      return { enabled: realtimeOn, user: realtimeOn ? USER_LOAD : {} }
    },
    /** GateX's catalog, not an ops endpoint: answers whatever the ops switch says. */
    'GET /gatex/admin/catalog/serving': (c) => {
      admin(c)
      return JSON.parse(JSON.stringify(serving))
    },

    /* ---- announcements ---- */
    'GET /announcements': (c): UserAnnouncement[] => {
      const me = ctx.nativeId(c)
      return announcements.filter(shownNow).map((a) => ({ id: a.id, title: a.title, content: a.content, notify_mode: a.notify_mode, starts_at: a.starts_at, ends_at: a.ends_at, read_at: a.reads.get(me), created_at: a.created_at, updated_at: a.updated_at }))
    },
    'POST /announcements/:id/read': (c) => {
      const me = ctx.nativeId(c)
      const a = announcement(c)
      if (!a.reads.has(me)) a.reads.set(me, new Date().toISOString())
      return { message: 'ok' }
    },
    'GET /admin/announcements': (c): PaginatedResponse<Announcement> => {
      admin(c)
      const search = String(q(c).search ?? '').toLowerCase()
      const status = String(q(c).status ?? '')
      return paged(c, announcements.filter((a) => (!status || a.status === status) && (!search || a.title.toLowerCase().includes(search) || a.content.toLowerCase().includes(search))).map(publicView))
    },
    'POST /admin/announcements': (c, raw): Announcement => {
      admin(c)
      const now = new Date().toISOString()
      const a: StoredAnnouncement = { id: nextAnnouncementId++, ...fromBody(raw), created_at: now, updated_at: now, reads: new Map() }
      announcements = [a, ...announcements]
      return publicView(a)
    },
    'PUT /admin/announcements/:id': (c, raw): Announcement => {
      admin(c)
      const a = announcement(c)
      Object.assign(a, fromBody(raw), { updated_at: new Date().toISOString() })
      return publicView(a)
    },
    'DELETE /admin/announcements/:id': (c) => {
      admin(c)
      const a = announcement(c)
      announcements = announcements.filter((x) => x !== a)
      return { message: 'Announcement deleted successfully' }
    },
    'GET /admin/announcements/:id/read-status': (c): PaginatedResponse<AnnouncementReadRow> => {
      admin(c)
      const a = announcement(c)
      const rows = people.flatMap((p) => p.members.map((m) => ({ user_id: 1000 + m.member_id, email: p.email, username: p.display_name, balance: 0, eligible: true, read_at: a.reads.get(1000 + m.member_id) })))
      return paged(c, rows)
    },

    /* ---- audit log ---- */
    'GET /admin/audit-logs': (c): PaginatedResponse<AuditLog> => {
      admin(c)
      const p = q(c)
      const text = (k: string) => String(p[k] ?? '').toLowerCase()
      const from = p.start_time ? Date.parse(String(p.start_time)) : -Infinity
      const to = p.end_time ? Date.parse(String(p.end_time)) : Infinity
      const rows = audit.filter((r) => {
        const at = Date.parse(r.created_at)
        if (at < from || at >= to) return false
        if (p.action && r.action !== p.action) return false
        if (p.method && r.method !== p.method) return false
        if (p.client_ip && r.client_ip !== p.client_ip) return false
        if (p.actor_email && !r.actor_email.toLowerCase().includes(text('actor_email'))) return false
        if (p.success === 'true' && r.status_code >= 400) return false
        if (p.success === 'false' && r.status_code < 400) return false
        if (p.q && ![r.path, r.action, r.actor_email].some((v) => v.toLowerCase().includes(text('q')))) return false
        return true
      })
      // The list carries neither the request body nor `extra`.
      return paged(c, rows.map(({ request_body: _b, extraText: _e, extra: _x, ...row }: StoredAudit) => (void _b, void _e, void _x, row)))
    },
    'GET /admin/audit-logs/:id': (c) => {
      admin(c)
      const row = audit.find((r) => r.id === idOf(c, 'audit-logs')) as StoredAudit | undefined
      if (!row) ctx.fail(404, 'AUDIT_LOG_NOT_FOUND', 'audit log not found')
      const { extraText, ...rest } = row
      const data = JSON.stringify(rest)
      // Written as text so `extra` reaches the client byte for byte, as from a real server.
      return new MockText(`{"code":0,"message":"success","data":${extraText ? `${data.slice(0, -1)},"extra":${extraText}}` : data}}`)
    }
  }
}
