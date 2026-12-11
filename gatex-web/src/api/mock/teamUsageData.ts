/**
 * Mock of the usage reads beyond a member's own list:
 *  - team records, trend and model split (backend/internal/gatex/httpapi/handlers_usage.go, usage/records.go, trend.go);
 *  - the stored request / response of a usage record and of an error record (handlers_reqlog.go: usage.CallBody,
 *    AIStack's body log document);
 *  - upstream's platform-wide admin usage log (handler/admin/usage_handler.go) with its user / key / account lookups.
 *
 * Every member row has the 57 generated records of usageRecordsData.ts; record id = member id * 1000 + n (n from 1).
 * What the body endpoint answers depends on n - 1 = i (see `bodyOf`):
 *   i % 4 === 3 (WebSocket rows)  404 GATEX_REQUEST_LOG_NO_DETAIL
 *   i % 10 === 9                   404 GATEX_REQUEST_LOG_NOT_RECORDED
 *   i === 8                        JSON, request truncated
 *   i === 10                       OpenAI chat stream with two interleaved choices (n = 2)
 *   i === 12                       a JSON response a parser cannot round-trip (LOSSY_JSON)
 *   i === 17                       a streaming request answered with a JSON error (429, application/json)
 *   i === 18                       an OpenAI chat stream without a Content-Type, lines ended by bare CR
 *   i === 13                       Anthropic stream, response truncated, with a tail
 *   i === 14                       a stream in no known event format
 *   i === 16                       body omitted (multipart)
 *   i === 5                        OpenAI responses stream with a function call (arguments as deltas, no final output)
 *   i === 21                       OpenAI chat stream with two tool calls (page 2 of a list)
 *   other sync rows                JSON request and response
 *   other stream rows              SSE: gpt-4o = OpenAI chat (with a usage chunk), claude = Anthropic messages
 *                                  (thinking, then text), gemini = OpenAI responses (with the completed snapshot)
 * The error records (`errorBodyOf`): a member's own failed requests (usageRecordsData.ts, id = member id * 1000 + n)
 * have a body unless n - 1 is a multiple of 5 (NOT_RECORDED); of the ops rows (platformData.ts), the request errors
 * have one except #55 (NOT_RECORDED), the upstream errors only #80 and #79 (the others: NO_DETAIL, no client request).
 * Every request body carries `<img src=x onerror=...>` in the user message, so a view that rendered HTML would show it.
 */
import type { PaginatedResponse } from '../types'
import { USAGE_EXTRAS_MAX, type AdminUsageRecord, type CallBody, type PlatformUsagePage, type PlatformUsageRecordRaw, type TeamUsagePage, type TeamUsageRecordRaw, type UsageExtras, type UsageRecord, type UsageRecordSummary, type UsageStats } from '../usageRecords'
import type { ModelUsage, TeamModels, TeamTrend, TrendBucket, UsageTotals } from '../team'
import { mockAllUsageMembers, mockScopePath, mockUsageMember, mockUsageScope, type MockUsageMember, type TeamActor } from './teamData'
import { mockOpsErrorRow } from './platformData'
import { mockErrorsOf, mockRecordsOf, mockSessionOf } from './usageRecordsData'
import { keysOf } from './userData'

export interface TeamUsageCtx {
  actor: (c: Req) => TeamActor
  fail: (status: number, reason: string, message: string, headers?: Record<string, string>) => never
}
interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

const DAY = 86400000
const HOUR = 3600000

let requestLog = { enabled: true, teamAdminRead: true }

/** The request log switches: `gatex.request_log.enabled` and `.team_admin_read` (both on by default in the mock). */
export function setMockRequestLog(patch: Partial<typeof requestLog>): void {
  requestLog = { ...requestLog, ...patch }
}
export function resetTeamUsageData(): void {
  requestLog = { enabled: true, teamAdminRead: true }
}
/** `request_log` of GET /gatex/team/context for an actor. */
export const mockRequestLogCaps = (a: { platform: boolean; role: string }) => ({
  enabled: requestLog.enabled,
  can_read_team: a.platform || (a.role === 'team_admin' && requestLog.teamAdminRead)
})

const q = (c: Req) => (c.params ?? {}) as Record<string, string | number | boolean | undefined>
const str = (v: unknown): string => (v === undefined || v === null ? '' : String(v))
const truthy = (v: unknown): boolean => ['1', 'true'].includes(str(v))
const idIn = (c: Req, after: string): number => Number(new RegExp(`/${after}/(\\d+)`).exec(String(c.url))?.[1])

const ACCOUNTS = [
  { id: 1, name: 'openai-main' },
  { id: 2, name: 'anthropic-pool' }
]

/**
 * The response id and status the client got, as the server records them: the upstream's own id form per model
 * family (`msg_…` Anthropic, `resp_…` OpenAI responses, `chatcmpl-…` chat). Every seventh row is an old one
 * written before either was recorded (null).
 */
function responseOf(r: UsageRecord): { response_id: string | null; status_code: number | null } {
  if (r.id % 7 === 6) return { response_id: null, status_code: null }
  const n = String(r.id).padStart(8, '0')
  const id = r.model.startsWith('claude') ? `msg_01Mock${n}` : r.model.startsWith('gemini') ? `resp_68mock${n}` : `chatcmpl-BMock${n}`
  return { response_id: id, status_code: 200 }
}

/** The team shape of a generated record. */
function teamRow(r: UsageRecord, m: MockUsageMember): TeamUsageRecordRaw {
  return {
    id: r.id,
    request_id: r.request_id,
    ...responseOf(r),
    created_at: r.created_at,
    model: r.model,
    service_tier: r.service_tier ?? null,
    inbound_endpoint: r.inbound_endpoint ?? null,
    group_id: r.group_id,
    group_name: r.group_id === null ? '' : `group-${r.group_id}`,
    api_key_id: r.api_key_id,
    api_key_name: r.api_key?.name ?? '',
    input_tokens: r.input_tokens,
    output_tokens: r.output_tokens,
    cache_creation_tokens: r.cache_creation_tokens,
    cache_read_tokens: r.cache_read_tokens,
    total_tokens: r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens,
    input_cost: r.input_cost,
    output_cost: r.output_cost,
    cache_creation_cost: r.cache_creation_cost,
    cache_read_cost: r.cache_read_cost,
    image_input_tokens: r.image_input_tokens ?? 0,
    image_input_cost: r.image_input_cost ?? 0,
    image_output_tokens: r.image_output_tokens ?? 0,
    image_output_cost: r.image_output_cost ?? 0,
    total_cost: r.total_cost,
    actual_cost: r.actual_cost,
    rate_multiplier: r.rate_multiplier,
    billing_type: r.billing_type,
    billing_mode: r.billing_mode ?? null,
    request_type: r.request_type,
    stream: r.stream,
    openai_ws_mode: r.request_type === 'ws_v2',
    duration_ms: r.duration_ms,
    first_token_ms: r.first_token_ms,
    ip_address: r.ip_address ?? null,
    user_agent: r.user_agent ?? null,
    session_id: r.session_id ?? null,
    member_id: m.member_id,
    member_email: m.email,
    member_display_name: m.display_name,
    member_status: m.status,
    team_id: m.team.id,
    team_code: m.team.code,
    team_name: m.team.name
  }
}

/** Per model family: the group the key routes to, the accounts that serve it, the upstream path and the dated names upstream answers with. */
const FAMILY: Record<string, { group: { id: number; name: string }; accounts: Array<{ id: number; name: string }>; endpoint: string; dated: string }> = {
  claude: { group: { id: 1, name: 'Claude 标准' }, accounts: [{ id: 2, name: 'anthropic-pool' }, { id: 5, name: 'claude-max-oauth' }], endpoint: '/v1/messages', dated: 'claude-sonnet-4-20250514' },
  gpt: { group: { id: 2, name: 'OpenAI 标准' }, accounts: [{ id: 1, name: 'openai-main' }, { id: 6, name: 'openai-limited' }], endpoint: '/v1/responses', dated: 'gpt-4o-2024-11-20' },
  gemini: { group: { id: 3, name: 'Gemini 实验' }, accounts: [{ id: 3, name: 'gemini-labs' }], endpoint: '/v1beta/models/gemini-2.5-pro:streamGenerateContent', dated: 'gemini-2.5-pro-preview-06-05' }
}

/** A service account of upstream that no member row stands for: its calls have no person or team. */
const STRAY = { seed: 1, userId: 7001, email: 'svc-batch@upstream.invalid' }
const STRAY_MEMBER: MockUsageMember = { member_id: 0, native_user_id: STRAY.userId, email: '', display_name: '', status: '', team: { id: 0, code: '', name: '', path: '' }, upstreamAdmin: false }

/** The platform shape of a team row (usage.PlatformRecord). */
function platformRow(raw: TeamUsageRecordRaw, r: UsageRecord, i: number, userId: number, userEmail: string, memberId: number): PlatformUsageRecordRaw {
  const fam = FAMILY[r.model.split('-')[0]] ?? FAMILY.gpt
  const account = fam.accounts[(i + memberId) % fam.accounts.length]
  // Old rows carry no upstream model; some calls were mapped to a dated model. Upstream's mismatch flag compares the
  // model sent with the one the upstream answered with (service.upstreamModelMismatch): a few answers name another.
  const upstream = i % 9 === 8 ? null : i % 4 === 1 ? fam.dated : r.model
  const response = upstream === null ? null : i % 6 === 3 ? `${upstream}-fallback` : upstream
  const mode = i % 11 === 5 ? 'per_request' : i % 13 === 7 ? 'image' : 'token'
  const ip = memberId ? `10.${20 + (memberId % 5)}.${memberId}.${10 + (i % 3)}` : i % 2 ? '2001:db8::17' : '198.51.100.24'
  // A member without seeded keys calls through a default key (upstream rows always name one).
  const key = raw.api_key_name ? {} : { api_key_id: 9800 + memberId, api_key_name: '默认密钥' }
  // People call with different prompt sizes: the generated counts (the same per index for everyone) are scaled per row.
  const f = 1 + ((memberId * 7 + i) % 5) * 0.35
  const n = (x: number) => Math.round(x * f)
  const c = (x: number) => Number((x * f).toFixed(6))
  const sized = {
    input_tokens: n(raw.input_tokens),
    output_tokens: n(raw.output_tokens),
    cache_creation_tokens: n(raw.cache_creation_tokens),
    cache_read_tokens: n(raw.cache_read_tokens),
    total_tokens: n(raw.input_tokens) + n(raw.output_tokens) + n(raw.cache_creation_tokens) + n(raw.cache_read_tokens),
    input_cost: c(raw.input_cost),
    output_cost: c(raw.output_cost),
    cache_creation_cost: c(raw.cache_creation_cost),
    cache_read_cost: c(raw.cache_read_cost),
    image_input_tokens: n(raw.image_input_tokens ?? 0),
    image_input_cost: c(raw.image_input_cost ?? 0),
    image_output_tokens: n(raw.image_output_tokens ?? 0),
    image_output_cost: c(raw.image_output_cost ?? 0),
    total_cost: c(raw.total_cost),
    actual_cost: c(raw.actual_cost),
    duration_ms: raw.duration_ms === null ? null : n(raw.duration_ms),
    // ...and not all at the same instant: each row moves back by up to three hours, to the second
    created_at: new Date(Date.parse(raw.created_at) - (((memberId * 37 + i * 11) % 170) * 60 + ((memberId * 13 + i * 7) % 60)) * 1000).toISOString()
  }
  return {
    ...raw,
    ...key,
    ...sized,
    group_id: fam.group.id,
    group_name: fam.group.name,
    billing_mode: mode,
    first_token_ms: r.request_type === 'sync' || raw.first_token_ms === null ? null : Math.round(raw.first_token_ms * (1 + ((memberId * 3 + i) % 4) * 0.4)),
    ip_address: ip,
    user_agent: i % 4 === 0 ? 'claude-cli/2.1.3 (external, cli)' : i % 4 === 1 ? 'OpenAI/Python 1.82.0' : 'codex_cli_rs/0.45.0',
    user_id: userId,
    user_email: userEmail,
    account_id: i % 17 === 16 ? null : account.id,
    account_name: i % 17 === 16 ? '' : account.name,
    upstream_model: upstream,
    upstream_endpoint: fam.endpoint,
    reasoning_effort: r.reasoning_effort ?? null,
    image_count: mode === 'image' ? 2 : 0,
    upstream_response_model: response,
    upstream_model_mismatch: upstream === null ? null : response !== upstream
  }
}

/** usage.streamExpr: WebSocket rows count as streams. */
const effectiveStream = (r: { stream: boolean; request_type: string }) => r.stream || r.request_type === 'ws_v2'

/**
 * The `request_id` filter of both lists: the value as stored, or the gateway's `client:` id of it (the list shows and
 * copies the bare id the client sent as X-Client-Request-Id).
 */
const requestMatches = (r: { request_id: string }, raw: unknown): boolean => {
  const want = str(raw).trim()
  return !want || r.request_id === want || r.request_id === `client:${want}`
}

/** The `session_id` filter of the lists: the exact id the client sent; a row without one matches no value. */
const sessionMatches = (r: { session_id?: string | null }, raw: unknown): boolean => {
  const want = str(raw).trim()
  return !want || r.session_id === want
}

/** The `response_id` filter of both lists: a case-insensitive part of the id; a row without one matches no value. */
const responseMatches = (r: { response_id?: string | null }, raw: unknown): boolean => {
  const want = str(raw).trim().toLowerCase()
  return !want || (r.response_id ?? '').toLowerCase().includes(want)
}

const dayStart = (s: string): number => (/^\d{4}-\d{2}-\d{2}$/.test(s) ? Date.parse(`${s}T00:00:00Z`) : /^\d{4}-\d{2}-\d{2}T/.test(s) ? Date.parse(s) : NaN)

/** `d<micros>.<id>` / `a…`: the position after a row, bound to its sort order (usage.cursor). */
const encodeCursor = (asc: boolean, at: number, id: number) => btoa(`${asc ? 'a' : 'd'}${at * 1000}.${id}`)
function decodeCursor(raw: string, asc: boolean): { at: number; id: number } | null {
  let text: string
  try {
    text = atob(raw)
  } catch {
    return null
  }
  const m = /^([ad])(\d+)\.(\d+)$/.exec(text)
  if (!m || (m[1] === 'a') !== asc) return null
  return { at: Number(m[2]) / 1000, id: Number(m[3]) }
}

/** A response a JSON parser cannot round-trip: a 20-digit integer, a repeated key, `1.0`, an overflowing exponent. */
export const LOSSY_JSON = '{"seed":12345678901234567890,"a":1,"a":2,"t":1.0,"x":1e400}'

/** A stored document as the body endpoints answer it (usage.CallBody), with the parts a row does not set. */
function callBody(p: { id: string; createdAt: string; durationMs: number; model: string; stream: boolean; request: string }, more: Partial<CallBody> = {}): CallBody {
  return {
    client_request_id: p.id.replace(/^client:/, ''),
    request_id: `gw-${p.id.replace(/^client:/, '')}`,
    created_at: p.createdAt,
    started_at: new Date(Date.parse(p.createdAt) - p.durationMs).toISOString(),
    duration_ms: p.durationMs,
    method: 'POST',
    path: '/v1/chat/completions',
    path_truncated: false,
    status_code: 200,
    stream: p.stream,
    client_aborted: false,
    model: p.model,
    // As the server stores them: an allowlist with lower-case names, never a credential.
    request_header: { accept: '*/*', 'content-type': 'application/json', 'user-agent': 'mock-client/1.0' },
    response_header: { 'content-type': p.stream ? 'text/event-stream' : 'application/json', 'x-request-id': `gw-${p.id.replace(/^client:/, '')}` },
    request_content_type: 'application/json',
    request_body_bytes: new TextEncoder().encode(p.request).length,
    request_body: p.request,
    request_body_truncated: false,
    response_body_bytes: 0,
    response_body: '',
    response_body_truncated: false,
    response_body_tail: '',
    body_omitted_reason: '',
    ...more
  }
}

const bytesOf = (s: string): number => new TextEncoder().encode(s).length
const sse = (events: string[]): string => `${events.join('\n\n')}\n\n`
const data = (v: unknown): string => `data: ${JSON.stringify(v)}`
const named = (event: string, v: unknown): string => `event: ${event}\n${data(v)}`

/** The stored document of record `id` (see the table at the top). */
/**
 * What a chat client sends before the new message of turn N of a conversation: the system prompt and the N - 1
 * turns before it (question and answer). Nothing for a call outside a conversation.
 */
function contextOf(r: UsageRecord, i: number): Array<{ role: string; content: string }> {
  const s = mockSessionOf(Math.floor((r.id - 1) / 1000), i)
  if (!s) return []
  return [
    { role: 'system', content: '你是一个乐于助人的助手。' },
    ...Array.from({ length: s.turn - 1 }, (_, k) => [
      { role: 'user', content: `第 ${k + 1} 轮的问题` },
      { role: 'assistant', content: `第 ${k + 1} 轮的回答` }
    ]).flat()
  ]
}

function bodyOf(r: UsageRecord, fail: TeamUsageCtx['fail']): CallBody {
  const i = (r.id - 1) % 1000
  if (r.request_type === 'ws_v2') fail(404, 'GATEX_REQUEST_LOG_NO_DETAIL', 'this kind of request has no stored detail')
  if (i % 10 === 9) fail(404, 'GATEX_REQUEST_LOG_NOT_RECORDED', 'no detail was recorded for this request')
  const stream = r.stream
  const request = JSON.stringify({ model: r.model, stream, messages: [...contextOf(r, i), { role: 'user', content: `你好 <img src=x onerror=alert(1)> #${i}` }] })
  const base = callBody({ id: r.request_id, createdAt: r.created_at, durationMs: r.duration_ms ?? 0, model: r.model, stream, request })
  const done = (resp: string, more: Partial<CallBody> = {}): CallBody => ({ ...base, response_body: resp, response_body_bytes: bytesOf(resp), ...more })
  if (i === 16) {
    // An upload: the request is not stored, the JSON answer is.
    const resp = JSON.stringify({ id: `file-${r.id}`, object: 'file', status: 'processed' })
    return done(resp, { request_body: '', request_body_bytes: 5 * 1024 * 1024, request_content_type: 'multipart/form-data', request_header: { ...base.request_header, 'content-type': 'multipart/form-data; boundary=x' }, body_omitted_reason: 'multipart' })
  }
  if (i === 12) return done(LOSSY_JSON)
  if (i === 17) return done(JSON.stringify({ type: 'error', error: { type: 'rate_limit_error', message: 'slow down' } }), { status_code: 429, response_header: { 'content-type': 'application/json' } })
  if (i === 18) {
    const one = (content: string, finish: string | null = null) => data({ object: 'chat.completion.chunk', choices: [{ index: 0, delta: { content }, finish_reason: finish }] })
    return done(`${[one('没有'), one('类型头', 'stop'), 'data: [DONE]'].join('\r\r')}\r\r`, { response_header: {} })
  }
  if (i === 10) {
    const one = (index: number, content: string, finish: string | null = null) => data({ object: 'chat.completion.chunk', choices: [{ index, delta: { content }, finish_reason: finish }] })
    return done(sse([one(1, '第二个'), one(0, '第一个'), one(1, '回答', 'stop'), one(0, '回答', 'stop'), 'data: [DONE]']))
  }
  if (!stream) {
    const resp = JSON.stringify({ id: `chatcmpl-${r.id}`, object: 'chat.completion', choices: [{ index: 0, message: { role: 'assistant', content: `回答 #${i} <b>不是标签</b>` }, finish_reason: 'stop' }], usage: { prompt_tokens: r.input_tokens, completion_tokens: r.output_tokens } })
    if (i === 8) return done(resp, { request_body: request.slice(0, 40), request_body_truncated: true, request_body_bytes: 262144 + 1234 })
    return done(resp)
  }
  const parts = ['你好', '，', `世界 #${i}`]
  if (i === 14) return done('data: hello\n\ndata: world\n\n')
  if (r.model.startsWith('claude')) {
    const events = [
      named('message_start', { type: 'message_start', message: { id: `msg_${r.id}`, type: 'message', role: 'assistant', model: r.model, content: [], stop_reason: null, usage: { input_tokens: r.input_tokens, output_tokens: 1 } } }),
      named('content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'thinking', thinking: '' } }),
      named('content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'thinking_delta', thinking: '先打个招呼。' } }),
      named('content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'signature_delta', signature: 'sig-mock' } }),
      named('content_block_stop', { type: 'content_block_stop', index: 0 }),
      named('content_block_start', { type: 'content_block_start', index: 1, content_block: { type: 'text', text: '' } }),
      ...parts.map((text) => named('content_block_delta', { type: 'content_block_delta', index: 1, delta: { type: 'text_delta', text } })),
      named('content_block_stop', { type: 'content_block_stop', index: 1 }),
      named('message_delta', { type: 'message_delta', delta: { stop_reason: 'end_turn', stop_sequence: null }, usage: { output_tokens: r.output_tokens } }),
      named('message_stop', { type: 'message_stop' })
    ]
    const full = sse(events)
    if (i === 13) {
      // Cut in the middle of the third text delta: the head ends with an unreadable event, the tail is the stream's end.
      const cut = full.indexOf(parts[2]) - 30
      return done(full.slice(0, cut), { response_body_truncated: true, response_body_bytes: 1024 * 1024 + 4096, response_body_tail: sse(events.slice(-2)) })
    }
    return done(full)
  }
  if (r.model.startsWith('gemini')) {
    const id = `resp_${r.id}`
    const usage = { input_tokens: r.input_tokens, output_tokens: r.output_tokens, total_tokens: r.input_tokens + r.output_tokens }
    if (i === 5) {
      // A function call: the arguments come as deltas, and the completion event has no output snapshot.
      return done(
        sse([
          named('response.created', { type: 'response.created', response: { id, object: 'response', status: 'in_progress', model: r.model, output: [] } }),
          named('response.output_item.added', { type: 'response.output_item.added', output_index: 0, item: { type: 'function_call', id: `fc_${r.id}`, call_id: `call_${r.id}`, name: 'get_weather', arguments: '' } }),
          named('response.function_call_arguments.delta', { type: 'response.function_call_arguments.delta', output_index: 0, delta: '{"city":' }),
          named('response.function_call_arguments.delta', { type: 'response.function_call_arguments.delta', output_index: 0, delta: '"上海"}' }),
          named('response.completed', { type: 'response.completed', response: { id, object: 'response', status: 'completed', model: r.model, usage } })
        ])
      )
    }
    const message = { id: `msg_${r.id}`, type: 'message', role: 'assistant', status: 'completed', content: [{ type: 'output_text', text: parts.join(''), annotations: [] }] }
    return done(
      sse([
        named('response.created', { type: 'response.created', response: { id, object: 'response', status: 'in_progress', model: r.model, output: [] } }),
        named('response.output_item.added', { type: 'response.output_item.added', output_index: 0, item: { ...message, status: 'in_progress', content: [] } }),
        named('response.content_part.added', { type: 'response.content_part.added', output_index: 0, content_index: 0, part: { type: 'output_text', text: '', annotations: [] } }),
        ...parts.map((delta) => named('response.output_text.delta', { type: 'response.output_text.delta', item_id: message.id, output_index: 0, content_index: 0, delta })),
        named('response.output_text.done', { type: 'response.output_text.done', item_id: message.id, output_index: 0, content_index: 0, text: parts.join('') }),
        named('response.completed', { type: 'response.completed', response: { id, object: 'response', status: 'completed', model: r.model, output: [message], usage } })
      ])
    )
  }
  const meta = { id: `chatcmpl-${r.id}`, object: 'chat.completion.chunk', created: Math.floor(Date.parse(r.created_at) / 1000), model: r.model }
  const chunk = (delta: Record<string, unknown>, finish: string | null = null) => data({ ...meta, choices: [{ index: 0, delta, finish_reason: finish }] })
  const usage = data({ ...meta, choices: [], usage: { prompt_tokens: r.input_tokens, completion_tokens: r.output_tokens, total_tokens: r.input_tokens + r.output_tokens } })
  if (i === 21) {
    // Two tool calls, their arguments in pieces (the second call's first).
    const call = (index: number, fn: Record<string, string>, id?: string) => ({ index, ...(id ? { id, type: 'function' } : {}), function: fn })
    return done(
      sse([
        chunk({ role: 'assistant', content: null, tool_calls: [call(0, { name: 'get_weather', arguments: '' }, `call_${r.id}_a`), call(1, { name: 'get_time', arguments: '' }, `call_${r.id}_b`)] }),
        chunk({ tool_calls: [call(1, { arguments: '{"tz":"Asia/Shanghai"}' })] }),
        chunk({ tool_calls: [call(0, { arguments: '{"city":' })] }),
        chunk({ tool_calls: [call(0, { arguments: '"上海"}' })] }),
        chunk({}, 'tool_calls'),
        usage,
        'data: [DONE]'
      ])
    )
  }
  return done(sse([chunk({ role: 'assistant', content: '' }), ...parts.map((content) => chunk({ content })), chunk({}, 'stop'), usage, 'data: [DONE]']))
}

/**
 * The stored document of a failed request (GET /gatex/team/error-records/:id/body): the request as sent and the
 * error the client got. `stream` requests failed before the first event, so their answer is the JSON error too.
 */
function errorBodyOf(row: { id: number; created_at: string; model: string; status_code: number; stream: boolean; message: string; path?: string }): CallBody {
  const request = JSON.stringify({ model: row.model, stream: row.stream, messages: [{ role: 'user', content: `出错的请求 #${row.id}` }] })
  const resp = JSON.stringify({ error: { type: row.status_code === 429 ? 'rate_limit_error' : 'upstream_error', message: row.message } })
  return callBody(
    { id: `client:err-${row.id}`, createdAt: row.created_at, durationMs: 850, model: row.model, stream: row.stream, request },
    { path: row.path ?? '/v1/chat/completions', status_code: row.status_code, response_header: { 'content-type': 'application/json', 'x-request-id': `gw-err-${row.id}` }, response_body: resp, response_body_bytes: bytesOf(resp) }
  )
}

export function teamUsageRoutes(ctx: TeamUsageCtx): Record<string, Handler> {
  const fail = ctx.fail
  const bad = (m: string): never => fail(400, 'GATEX_INVALID_REQUEST', m)
  /** Both lists refuse a request id or a response id over 255 characters, as GateX does. */
  const idLengths = (p: Record<string, unknown>): void => {
    for (const k of ['request_id', 'response_id', 'session_id']) if (str(p[k]).length > 255) bad(`${k} too long`)
  }

  /** RequireTeamAdmin. */
  const admin = (c: Req): TeamActor => {
    const a = ctx.actor(c)
    if (!a.platform && a.role !== 'team_admin') fail(403, 'GATEX_NOT_TEAM_ADMIN', 'team administrator required')
    return a
  }
  const scoped = (c: Req): { a: TeamActor; rows: MockUsageMember[] } => {
    const a = admin(c)
    const rows = mockUsageScope(a, idIn(c, 'teams'), truthy(q(c).subtree))
    if (!rows) fail(404, 'GATEX_NOT_FOUND', 'not found')
    return { a, rows: rows as MockUsageMember[] }
  }
  /** usageRange (handlers_usage.go): start and end go together; a date-only end includes that day. */
  const range = (c: Req, required: boolean): { start: number; end: number } => {
    const p = q(c)
    const rs = str(p.start)
    const re = str(p.end)
    if (!rs && !re) {
      if (required) bad('start and end are required')
      return { start: Date.now() - 30 * DAY, end: Date.now() }
    }
    if (!rs || !re) bad('start and end go together')
    const start = dayStart(rs)
    let end = dayStart(re)
    if (Number.isNaN(start)) bad('invalid start')
    if (Number.isNaN(end)) bad('invalid end')
    if (/^\d{4}-\d{2}-\d{2}$/.test(re)) end += DAY
    if (end <= start) fail(400, 'GATEX_INVALID_RANGE', 'end must be after start')
    // usage.MaxSessionRange: a query for one conversation may span up to 370 days.
    if (str(p.session_id).trim()) {
      if (end - start > 370 * DAY) fail(400, 'GATEX_RANGE_TOO_LARGE', 'a session query is limited to a time range of 370 days')
    } else if (end - start > 93 * DAY) fail(400, 'GATEX_RANGE_TOO_LARGE', 'the time range exceeds 93 days')
    return { start, end }
  }

  /** The record and its member row, or nothing. */
  const find = (id: number): { r: UsageRecord; m: MockUsageMember } | null => {
    const m = mockUsageMember(Math.floor((id - 1) / 1000))
    const r = m ? mockRecordsOf(m.member_id).find((x) => x.id === id) : undefined
    return m && r ? { r, m } : null
  }
  /** usage.Record's scope rule: a member row under the actor's scope, and no upstream-admin row for a team admin. */
  const visible = (a: TeamActor, m: MockUsageMember): boolean => m.team.path.startsWith(mockScopePath(a)) && (a.platform || !m.upstreamAdmin)

  /** Totals of a member set over a range, scaled like GET /teams/:id/usage so the three reads agree in shape. */
  const totalsOf = (rows: MockUsageMember[], start: number, end: number): UsageTotals => {
    const out: UsageTotals = { requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }
    for (const m of rows) {
      for (const r of mockRecordsOf(m.member_id)) {
        const at = Date.parse(r.created_at)
        if (at < start || at >= end) continue
        out.requests++
        out.input_tokens += r.input_tokens
        out.output_tokens += r.output_tokens
        out.cache_creation_tokens += r.cache_creation_tokens
        out.cache_read_tokens += r.cache_read_tokens
        out.total_tokens += r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens
        out.cost += r.actual_cost
      }
    }
    out.cost = Number(out.cost.toFixed(6))
    return out
  }

  /** Every record of the platform with what only the admin log carries. */
  const adminRows = (): AdminUsageRecord[] =>
    mockAllUsageMembers().flatMap((m) =>
      mockRecordsOf(m.member_id).map((r, i) => ({
        ...r,
        user_id: m.native_user_id,
        account_id: ACCOUNTS[i % 2].id,
        user: { id: m.native_user_id, email: `${m.team.code}-${m.email}` },
        account: ACCOUNTS[i % 2],
        upstream_model: i % 2 === 0 ? `${r.model}-2026-01` : null
      }))
    )
  const platform = (c: Req): void => {
    if (!ctx.actor(c).platform) fail(403, 'FORBIDDEN', 'Admin access required')
  }

  /**
   * Every record of the platform as GET /gatex/admin/usage-records answers it: the member rows, plus a service
   * account upstream knows and no member row stands for (member_id 0). Accounts, groups, upstream models and
   * client addresses follow the model, so the filters have something to tell apart.
   */
  const platformRows = (): PlatformUsageRecordRaw[] => {
    const members = mockAllUsageMembers().flatMap((m) =>
      mockRecordsOf(m.member_id).map((r, i) => platformRow(teamRow(r, m), r, i, m.native_user_id, `${m.team.code}-${m.email}`, m.member_id))
    )
    const strays = mockRecordsOf(STRAY.seed)
      .slice(0, 12)
      .map((r, i) => {
        // its client sends X-Client-Request-Id: the gateway stores the id as client:<uuid>
        const raw = teamRow({ ...r, id: 900000 + i + 1, request_id: `client:5e1f0000-0000-4000-8000-${String(i + 1).padStart(12, '0')}`, api_key: null, api_key_id: 9900 + (i % 2) }, STRAY_MEMBER)
        return platformRow({ ...raw, member_id: 0, member_email: '', member_display_name: '', member_status: '', team_id: 0, team_code: '', team_name: '' }, r, i, STRAY.userId, STRAY.email, 0)
      })
    return [...members, ...strays]
  }
  /** The mock's usage audit of the calls: every 7th row's source was judged farming, every 11th's suspicious. */
  const auditOf = (r: PlatformUsageRecordRaw): 'farming' | 'suspicious' | null => (r.id % 7 === 0 ? 'farming' : r.id % 11 === 0 ? 'suspicious' : null)
  const auditIs = (r: PlatformUsageRecordRaw, want: string): boolean => (want === 'flagged' ? auditOf(r) !== null : auditOf(r) === want)
  /** The stored flag, as the server's `IS TRUE` / `IS FALSE` reads it: a row without one matches neither. */
  const mismatchIs = (r: PlatformUsageRecordRaw, want: boolean): boolean => r.upstream_model_mismatch === want
  const tokensOf = (r: PlatformUsageRecordRaw): number => r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens
  const adminFilter = (c: Req): AdminUsageRecord[] => {
    const p = q(c)
    const from = str(p.start_date)
    const to = str(p.end_date)
    return adminRows().filter((r) => {
      const day = r.created_at.slice(0, 10)
      if ((from && day < from) || (to && day > to)) return false
      if (p.user_id !== undefined && r.user_id !== Number(p.user_id)) return false
      if (p.api_key_id !== undefined && r.api_key_id !== Number(p.api_key_id)) return false
      if (p.account_id !== undefined && r.account_id !== Number(p.account_id)) return false
      if (p.model && r.model !== p.model) return false
      if (p.request_id && r.request_id !== p.request_id) return false
      if (p.stream !== undefined && effectiveStream(r) !== truthy(p.stream)) return false
      if (p.billing_type !== undefined && r.billing_type !== Number(p.billing_type)) return false
      return true
    })
  }

  /** The rows GET /gatex/admin/usage-records (and its summary) matches: platform administrator only; range and filters, no paging. */
  const platformMatches = (c: Req): PlatformUsageRecordRaw[] => {
    const a = ctx.actor(c)
    if (!a.platform) fail(403, 'GATEX_FORBIDDEN', 'platform administrator required')
    const p = q(c)
    const { start, end } = range(c, true)
    for (const k of ['team_id', 'user_id', 'api_key_id', 'account_id', 'group_id', 'page_size', 'billing_type'] as const) {
      if (p[k] !== undefined && !/^\d+$/.test(str(p[k]))) bad(`invalid ${k}`)
    }
    const bounds = ['duration', 'first_token', 'tokens'].map((n) => {
      const lo = p[`${n}_min`] === undefined ? null : Number(p[`${n}_min`])
      const hi = p[`${n}_max`] === undefined ? null : Number(p[`${n}_max`])
      if ((lo !== null && !(lo >= 0)) || (hi !== null && !(hi >= 0)) || (lo !== null && hi !== null && lo > hi)) bad(`invalid ${n} range`)
      return { n, lo, hi }
    })
    if (p.request_type !== undefined && !['unknown', 'sync', 'stream', 'ws_v2', 'cyber', 'live'].includes(str(p.request_type))) bad('invalid request_type')
    if (p.stream !== undefined && !['0', '1', 'true', 'false'].includes(str(p.stream))) bad('invalid stream')
    if (p.billing_mode !== undefined && !['token', 'per_request', 'image', 'video'].includes(str(p.billing_mode))) bad('invalid filter')
    if (p.audit_verdict !== undefined && !['farming', 'suspicious', 'flagged'].includes(str(p.audit_verdict))) bad('invalid filter')
    idLengths(p)
    const ip = str(p.client_ip).trim()
    if (ip && !/^(\d{1,3}(\.\d{1,3}){3}|[0-9a-fA-F:]+:[0-9a-fA-F:.]*)$/.test(ip)) bad('invalid client_ip')

    let members: Set<number> | null = null
    if (p.team_id !== undefined) {
      const scope = mockUsageScope(a, Number(p.team_id), truthy(p.subtree))
      if (!scope) fail(404, 'GATEX_NOT_FOUND', 'not found')
      members = new Set((scope as MockUsageMember[]).map((m) => m.member_id))
    }
    const value = { duration: (r: PlatformUsageRecordRaw) => r.duration_ms, first_token: (r: PlatformUsageRecordRaw) => r.first_token_ms, tokens: tokensOf } as Record<string, (r: PlatformUsageRecordRaw) => number | null>
    return platformRows().filter((r) => {
      const at = Date.parse(r.created_at)
      if (at < start || at >= end) return false
      if (members && !members.has(r.member_id)) return false
      if (p.user_id !== undefined && r.user_id !== Number(p.user_id)) return false
      if (p.api_key_id !== undefined && r.api_key_id !== Number(p.api_key_id)) return false
      if (p.account_id !== undefined && r.account_id !== Number(p.account_id)) return false
      if (p.group_id !== undefined && r.group_id !== Number(p.group_id)) return false
      if (p.model && r.model !== str(p.model).trim()) return false
      if (!requestMatches(r, p.request_id)) return false
      if (!responseMatches(r, p.response_id)) return false
      if (!sessionMatches(r, p.session_id)) return false
      if (ip && r.ip_address !== ip) return false
      if (p.stream !== undefined && effectiveStream(r) !== truthy(p.stream)) return false
      if (p.request_type !== undefined && r.request_type !== str(p.request_type)) return false
      if (p.billing_type !== undefined && r.billing_type !== Number(p.billing_type)) return false
      if (p.billing_mode !== undefined && (r.billing_mode || 'token') !== str(p.billing_mode)) return false
      if (p.upstream_model_mismatch !== undefined && !mismatchIs(r, truthy(p.upstream_model_mismatch))) return false
      if (p.audit_verdict !== undefined && !auditIs(r, str(p.audit_verdict))) return false
      for (const b of bounds) {
        if (b.lo === null && b.hi === null) continue
        const v = value[b.n](r)
        if (v === null || (b.lo !== null && v < b.lo) || (b.hi !== null && v > b.hi)) return false
      }
      return true
    })
  }
  /** The rows GET /teams/:id/usage-records (and its summary) matches: the scope, range and filters, no paging. */
  const teamMatches = (c: Req): TeamUsageRecordRaw[] => {
    const { rows: scope } = scoped(c)
    const p = q(c)
    const { start, end } = range(c, true)
    for (const k of ['member_id', 'api_key_id', 'group_id', 'page_size'] as const) {
      if (p[k] !== undefined && !/^[1-9]\d*$/.test(str(p[k]))) bad(`invalid ${k}`)
    }
    if (p.stream !== undefined && !['0', '1', 'true', 'false'].includes(str(p.stream))) bad('invalid stream')
    idLengths(p)
    const members = p.member_id ? scope.filter((m) => m.member_id === Number(p.member_id)) : scope
    return members
      .flatMap((m) => mockRecordsOf(m.member_id).map((r) => teamRow(r, m)))
      .filter((r) => {
        const at = Date.parse(r.created_at)
        if (at < start || at >= end) return false
        if (p.api_key_id && r.api_key_id !== Number(p.api_key_id)) return false
        if (p.group_id && r.group_id !== Number(p.group_id)) return false
        if (p.model && r.model !== str(p.model).trim()) return false
        if (!requestMatches(r, p.request_id)) return false
        if (!responseMatches(r, p.response_id)) return false
        if (!sessionMatches(r, p.session_id)) return false
        if (p.stream !== undefined && effectiveStream(r) !== truthy(p.stream)) return false
        if (p.billing_type !== undefined && r.billing_type !== Number(p.billing_type)) return false
        return true
      })
  }
  /**
   * The rows GET /team/me/usage-records (and its summary) matches: the caller's own calls (any member, no team
   * administrator needed), the team list's range and filters; `member_id` is ignored.
   */
  const ownMatches = (c: Req): TeamUsageRecordRaw[] => {
    const a = ctx.actor(c)
    const me = mockUsageMember(a.memberId)
    if (!me) return []
    const p = q(c)
    const { start, end } = range(c, true)
    for (const k of ['api_key_id', 'group_id', 'page_size'] as const) {
      if (p[k] !== undefined && !/^[1-9]\d*$/.test(str(p[k]))) bad(`invalid ${k}`)
    }
    if (p.stream !== undefined && !['0', '1', 'true', 'false'].includes(str(p.stream))) bad('invalid stream')
    idLengths(p)
    return mockRecordsOf(me.member_id)
      .map((r) => teamRow(r, me))
      .filter((r) => {
        const at = Date.parse(r.created_at)
        if (at < start || at >= end) return false
        if (p.api_key_id && r.api_key_id !== Number(p.api_key_id)) return false
        if (p.group_id && r.group_id !== Number(p.group_id)) return false
        if (p.model && r.model !== str(p.model).trim()) return false
        if (!requestMatches(r, p.request_id)) return false
        if (!responseMatches(r, p.response_id)) return false
        if (!sessionMatches(r, p.session_id)) return false
        if (p.stream !== undefined && effectiveStream(r) !== truthy(p.stream)) return false
        if (p.billing_type !== undefined && r.billing_type !== Number(p.billing_type)) return false
        return true
      })
  }
  /** One keyset page of matched rows (usage.RecordPage): newest first, `asc` the other way, ties by id. */
  const keysetPage = <T extends { created_at: string; id: number }>(c: Req, matched: T[]): Omit<TeamUsagePage, 'items'> & { items: T[] } => {
    const p = q(c)
    let rows = matched
    const asc = str(p.sort_order) === 'asc'
    if (!['', 'asc', 'desc'].includes(str(p.sort_order))) bad('invalid sort_order')
    const size = Math.min(p.page_size ? Number(p.page_size) || 20 : 20, 100)
    const cur = p.cursor ? decodeCursor(str(p.cursor), asc) : null
    if (p.cursor && !cur) fail(400, 'GATEX_INVALID_CURSOR', 'invalid cursor')
    rows.sort((x, y) => (Date.parse(y.created_at) - Date.parse(x.created_at) || y.id - x.id) * (asc ? -1 : 1))
    const total = rows.length
    if (cur) {
      rows = rows.filter((r) => {
        const at = Date.parse(r.created_at)
        return asc ? at > cur.at || (at === cur.at && r.id > cur.id) : at < cur.at || (at === cur.at && r.id < cur.id)
      })
    }
    const page = rows.slice(0, size)
    const more = rows.length > size
    const last = page[page.length - 1]
    return {
      items: page,
      next_cursor: more && last ? encodeCursor(asc, Date.parse(last.created_at), last.id) : '',
      has_more: more,
      page_size: size,
      ...(truthy(p.with_total) ? { total } : {})
    }
  }
  /** usage.RecordSummary of matched rows: the input with the cache, the output; the average over rows with a duration. */
  const summaryOf = (rows: TeamUsageRecordRaw[]): UsageRecordSummary => {
    const timed = rows.filter((r) => (r.duration_ms ?? 0) > 0)
    return {
      requests: rows.length,
      total_tokens: rows.reduce((n, r) => n + r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens, 0),
      actual_cost: Number(rows.reduce((n, r) => n + r.actual_cost, 0).toFixed(10)),
      average_duration_ms: timed.length ? timed.reduce((n, r) => n + (r.duration_ms ?? 0), 0) / timed.length : null
    }
  }

  return {
    'GET /gatex/team/teams/:id/usage-records/summary': (c): UsageRecordSummary => summaryOf(teamMatches(c)),
    'GET /gatex/admin/usage-records/summary': (c): UsageRecordSummary => summaryOf(platformMatches(c)),
    'GET /gatex/team/me/usage-records/summary': (c): UsageRecordSummary => summaryOf(ownMatches(c)),
    /** handlers_usage.go ownUsageRecords: the caller's own records, keyset cursor (the 会话 view of 我的调用). */
    'GET /gatex/team/me/usage-records': (c): TeamUsagePage => keysetPage(c, ownMatches(c)),
    'GET /gatex/team/teams/:id/usage-records': (c): TeamUsagePage => {
      const p = q(c)
      let rows = teamMatches(c)
      const asc = str(p.sort_order) === 'asc'
      if (!['', 'asc', 'desc'].includes(str(p.sort_order))) bad('invalid sort_order')
      const size = Math.min(p.page_size ? Number(p.page_size) : 20, 100)
      const cur = p.cursor ? decodeCursor(str(p.cursor), asc) : null
      if (p.cursor && !cur) fail(400, 'GATEX_INVALID_CURSOR', 'invalid cursor')
      // Newest first, ties by id (the keyset order); `asc` reverses both.
      rows.sort((x, y) => (Date.parse(y.created_at) - Date.parse(x.created_at) || y.id - x.id) * (asc ? -1 : 1))
      const total = rows.length
      if (cur) {
        rows = rows.filter((r) => {
          const at = Date.parse(r.created_at)
          return asc ? at > cur.at || (at === cur.at && r.id > cur.id) : at < cur.at || (at === cur.at && r.id < cur.id)
        })
      }
      const page = rows.slice(0, size)
      const more = rows.length > size
      const last = page[page.length - 1]
      return {
        items: page,
        next_cursor: more && last ? encodeCursor(asc, Date.parse(last.created_at), last.id) : '',
        has_more: more,
        page_size: size,
        ...(truthy(p.with_total) ? { total } : {})
      }
    },
    /**
     * The response id and status of the caller's own calls, by request id (the upstream list 我的 reads carries
     * neither). Comma-separated, de-duplicated, at most 100, each at most 255 characters (else 400); a bare id or
     * `client:<id>`, echoed as sent. An id that is not one of the caller's calls is left out of the answer; an own
     * call GateX did not observe comes back with nulls.
     */
    'GET /gatex/team/me/usage-extras': (c): { items: UsageExtras[] } => {
      const a = ctx.actor(c)
      // repeated `request_ids=`, each value also split on commas (as GateX's handler does)
      const raw = (c.params as Record<string, unknown> | undefined)?.request_ids
      const ids = [...new Set((Array.isArray(raw) ? raw : raw === undefined ? [] : [raw]).flatMap((v) => str(v).split(',')).map((s) => s.trim()).filter(Boolean))]
      if (!ids.length) bad('request_ids is required')
      if (ids.length > USAGE_EXTRAS_MAX) bad(`at most ${USAGE_EXTRAS_MAX} request ids`)
      if (ids.some((id) => id.length > 255)) bad('request id too long')
      const own = mockRecordsOf(a.memberId)
      const items = ids.flatMap((id) => {
        const r = own.find((x) => requestMatches(x, id))
        return r ? [{ ...responseOf(r), request_id: id }] : []
      })
      return { items }
    },
    'GET /gatex/team/usage-records/:id': (c): TeamUsageRecordRaw => {
      const a = admin(c)
      const found = find(idIn(c, 'usage-records'))
      if (!found || !visible(a, found.m)) fail(404, 'GATEX_NOT_FOUND', 'not found')
      const { r, m } = found as { r: UsageRecord; m: MockUsageMember }
      return teamRow(r, m)
    },
    /** Open to every team identity; who may read which body is decided per record (usage.RecordBody). */
    'GET /gatex/team/usage-records/:id/body': (c): CallBody => {
      const a = ctx.actor(c)
      if (!requestLog.enabled) fail(404, 'GATEX_REQUEST_LOG_DISABLED', 'the request log is not enabled')
      const found = find(idIn(c, 'usage-records'))
      if (!found) fail(404, 'GATEX_NOT_FOUND', 'not found')
      const { r, m } = found as { r: UsageRecord; m: MockUsageMember }
      const own = m.member_id === a.memberId
      const asTeamAdmin = a.role === 'team_admin' && requestLog.teamAdminRead && visible({ ...a, platform: false }, m)
      if (!a.platform && !own && !asTeamAdmin) fail(404, 'GATEX_NOT_FOUND', 'not found')
      return bodyOf(r, fail)
    },
    /**
     * The failed request of an ops_error_logs row (a member's own error, or a request / upstream error of 运维监控).
     * The platform admin reads any row; the owner of the request their own; a team admin a member's in scope while
     * the operator allows it. Everyone else gets the 404 of a missing row.
     */
    'GET /gatex/team/error-records/:id/body': (c): CallBody => {
      const a = ctx.actor(c)
      if (!requestLog.enabled) fail(404, 'GATEX_REQUEST_LOG_DISABLED', 'the request log is not enabled')
      const id = idIn(c, 'error-records')
      const mayRead = (m: MockUsageMember | null): boolean =>
        a.platform || (!!m && (m.member_id === a.memberId || (a.role === 'team_admin' && requestLog.teamAdminRead && visible({ ...a, platform: false }, m))))
      const owner = mockUsageMember(Math.floor((id - 1) / 1000))
      const own = owner ? mockErrorsOf(owner.member_id).find((e) => e.id === id) : undefined
      if (owner && own) {
        if (!mayRead(owner)) fail(404, 'GATEX_NOT_FOUND', 'not found')
        if ((id - 1) % 5 === 0) fail(404, 'GATEX_REQUEST_LOG_NOT_RECORDED', 'no detail was recorded for this request')
        return errorBodyOf(own)
      }
      const ops = mockOpsErrorRow(id)
      if (!ops) fail(404, 'GATEX_NOT_FOUND', 'not found')
      const row = ops as NonNullable<typeof ops>
      // The upstream user behind the row is a member row (native id = 1000 + member id) or no GateX member at all.
      if (!mayRead(row.user_id ? mockUsageMember(row.user_id - 1000) : null)) fail(404, 'GATEX_NOT_FOUND', 'not found')
      if (row.kind === 'upstream' && id !== 80 && id !== 79) fail(404, 'GATEX_REQUEST_LOG_NO_DETAIL', 'this error has no client request')
      if (id === 55) fail(404, 'GATEX_REQUEST_LOG_NOT_RECORDED', 'no detail was recorded for this request')
      return errorBodyOf({ ...row, stream: true, path: '/v1/messages' })
    },
    'GET /gatex/team/teams/:id/usage/trend': (c): TeamTrend => {
      const { rows } = scoped(c)
      const p = q(c)
      const raw = str(p.granularity) || 'day'
      if (raw !== 'day' && raw !== 'hour') bad('invalid granularity')
      const gran = raw === 'hour' ? 'hour' : 'day'
      const { start, end } = range(c, false)
      if (gran === 'hour' && end - start > 7 * DAY) fail(400, 'GATEX_HOURLY_RANGE_TOO_LARGE', 'hourly buckets are limited to a range of 7 days')
      const step = gran === 'hour' ? HOUR : DAY
      const buckets: TrendBucket[] = []
      for (let at = Math.floor(start / step) * step; at < end; at += step) {
        buckets.push({ start: new Date(at).toISOString(), ...totalsOf(rows, Math.max(at, start), Math.min(at + step, end)) })
      }
      return { granularity: gran, timezone: str(p.timezone) || 'UTC', start: new Date(start).toISOString(), end: new Date(end).toISOString(), buckets, totals: totalsOf(rows, start, end) }
    },
    'GET /gatex/team/teams/:id/usage/models': (c): TeamModels => {
      const { rows } = scoped(c)
      const { start, end } = range(c, false)
      const by = new Map<string, ModelUsage>()
      for (const m of rows) {
        for (const r of mockRecordsOf(m.member_id)) {
          const at = Date.parse(r.created_at)
          if (at < start || at >= end) continue
          const x = by.get(r.model) ?? { model: r.model, requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }
          x.requests++
          x.input_tokens += r.input_tokens
          x.output_tokens += r.output_tokens
          x.cache_creation_tokens += r.cache_creation_tokens
          x.cache_read_tokens += r.cache_read_tokens
          x.total_tokens += r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens
          x.cost = Number((x.cost + r.actual_cost).toFixed(6))
          by.set(r.model, x)
        }
      }
      return { start: new Date(start).toISOString(), end: new Date(end).toISOString(), models: [...by.values()].sort((x, y) => y.cost - x.cost), totals: totalsOf(rows, start, end) }
    },

    /** handlers_usage.go adminUsageRecords: the platform records, keyset cursor, platform administrator only. */
    'GET /gatex/admin/usage-records': (c): PlatformUsagePage => {
      const p = q(c)
      let rows = platformMatches(c)
      const asc = str(p.sort_order) === 'asc'
      if (!['', 'asc', 'desc'].includes(str(p.sort_order))) bad('invalid sort_order')
      const size = Math.min(p.page_size ? Number(p.page_size) || 20 : 20, 100)
      const cur = p.cursor ? decodeCursor(str(p.cursor), asc) : null
      if (p.cursor && !cur) fail(400, 'GATEX_INVALID_CURSOR', 'invalid cursor')
      rows.sort((x, y) => (Date.parse(y.created_at) - Date.parse(x.created_at) || y.id - x.id) * (asc ? -1 : 1))
      const total = rows.length
      if (cur) {
        rows = rows.filter((r) => {
          const at = Date.parse(r.created_at)
          return asc ? at > cur.at || (at === cur.at && r.id > cur.id) : at < cur.at || (at === cur.at && r.id < cur.id)
        })
      }
      const page = rows.slice(0, size)
      const more = rows.length > size
      const last = page[page.length - 1]
      return {
        items: page,
        next_cursor: more && last ? encodeCursor(asc, Date.parse(last.created_at), last.id) : '',
        has_more: more,
        page_size: size,
        ...(truthy(p.with_total) ? { total } : {})
      }
    },

    'GET /admin/usage': (c): PaginatedResponse<AdminUsageRecord> => {
      platform(c)
      const p = q(c)
      const rows = adminFilter(c).sort((x, y) => (Date.parse(y.created_at) - Date.parse(x.created_at) || y.id - x.id) * (str(p.sort_order) === 'asc' ? -1 : 1))
      const size = Math.min(Number(p.page_size) > 0 ? Number(p.page_size) : 20, 1000)
      const page = Number(p.page) > 0 ? Number(p.page) : 1
      return { items: rows.slice((page - 1) * size, page * size), total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
    },
    'GET /admin/usage/stats': (c): UsageStats & { total_account_cost: number } => {
      platform(c)
      const rows = adminFilter(c)
      const sum = (f: (r: UsageRecord) => number) => rows.reduce((s, r) => s + f(r), 0)
      return {
        total_requests: rows.length,
        total_input_tokens: sum((r) => r.input_tokens),
        total_output_tokens: sum((r) => r.output_tokens),
        total_cache_tokens: sum((r) => r.cache_creation_tokens + r.cache_read_tokens),
        total_cache_creation_tokens: sum((r) => r.cache_creation_tokens),
        total_cache_read_tokens: sum((r) => r.cache_read_tokens),
        total_tokens: sum((r) => r.input_tokens + r.output_tokens + r.cache_creation_tokens + r.cache_read_tokens),
        total_cost: Number(sum((r) => r.total_cost).toFixed(6)),
        total_actual_cost: Number(sum((r) => r.actual_cost).toFixed(6)),
        total_account_cost: Number(sum((r) => r.total_cost).toFixed(6)),
        average_duration_ms: rows.length ? sum((r) => r.duration_ms ?? 0) / rows.length : 0
      }
    },
    'GET /admin/usage/search-users': (c) => {
      platform(c)
      const needle = str(q(c).q).toLowerCase()
      if (!needle) return []
      return mockAllUsageMembers()
        .map((m) => ({ id: m.native_user_id, email: `${m.team.code}-${m.email}`, deleted: m.status === 'removed' }))
        .filter((u) => u.email.toLowerCase().includes(needle))
        .slice(0, 30)
    },
    'GET /admin/usage/search-api-keys': (c) => {
      platform(c)
      const p = q(c)
      const needle = str(p.q).toLowerCase()
      const members = mockAllUsageMembers().filter((m) => p.user_id === undefined || m.native_user_id === Number(p.user_id))
      return members
        .flatMap((m) => keysOf(m.member_id).map((k) => ({ id: k.id, name: k.name, user_id: m.native_user_id })))
        .filter((k) => !needle || k.name.toLowerCase().includes(needle))
        .slice(0, 30)
    }
    // GET /admin/accounts (the account picker of the usage filter) is answered by accountsData.ts.
  }
}
