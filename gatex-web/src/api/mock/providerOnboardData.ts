/**
 * Mock of 模型供应商 onboarding (`/gatex/admin/providers*`, backend/internal/gatex/httpapi/handlers_providers.go and
 * gatex/providers): the accounts live in the accounts mock (accountsData.ts), the GateX record of each managed
 * account (kind, vendor, model metadata, metrics address, version) lives here, as gatex_providers does.
 *
 * Every upstream account is created here (GateX is greenfield): the list holds the accounts with a record only,
 * and one without a record is 404 GATEX_PROVIDER_NOT_FOUND. The other accounts of the accounts mock stay there for
 * the pages that read them (the catalog's source picker), they are just not providers.
 *
 * Faithful on what the page relies on: validation and its field names, a new account joins no group, one
 * model_mapping entry per model, edits that replace only the managed mapping keys, the version a full edit must
 * carry (409 GATEX_PROVIDER_CHANGED), codes published from the account that an edit cannot drop or remap (409
 * GATEX_PROVIDER_CODE_PUBLISHED), scheduling-only edits, recovery, the OpenAI protocol and proxy, and
 * 同时生成目录草稿 through the catalog mock's own create. Also upstream's GET /admin/proxies/all, the proxy
 * picker's list.
 */
import {
  CODE_RE,
  MODEL_TYPES,
  OPENAI_PROTOCOLS,
  PROVIDER_KINDS,
  PROVIDER_LIMITS,
  PROVIDER_REGIONS,
  PROVIDER_TIERS,
  SELF_HOSTED_PLATFORMS,
  VENDOR_PLATFORMS,
  type ProviderKind,
  type ProviderProbe,
  type ProviderRegion,
  type ProviderTier
} from '../providers'
import { mockAccountStore, type MockStoredAccount } from './accountsData'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface ProvidersCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string, data?: unknown) => never
  reply: (status: number, data: unknown) => unknown
  /** The catalog mock's create (POST /gatex/admin/catalog/models) as the same caller: the new id, or why not. */
  createDraft: (config: Req, body: Record<string, unknown>) => { model_id: number } | { reason: string; message: string }
}

interface Meta {
  code: string
  model_type: string
  context_window: number
}

interface Row {
  kind: ProviderKind
  vendor: string
  vendor_name: string
  models: Meta[]
  metrics_url: string
  region: ProviderRegion
  performance_tier: ProviderTier
  ttft_p99_threshold_ms: number
  max_data_level: number
  /** gatex_providers.updated_at: a full edit must carry it. */
  version: string
  /** Code → upstream model of the catalog models published from this account (the catalog's say, kept here). */
  published: Record<string, string>
}

const VENDOR_RE = /^[a-z0-9-]{1,32}$/
const SCHEDULE = ['priority', 'concurrency', 'load_factor', 'proxy_id']
const CREDENTIAL_FIELDS = ['version', 'name', 'account_mode', 'openai_protocol', 'reasoning_mappings', 'vendor', 'vendor_name', 'base_url', 'api_key', 'metrics_url', 'models']
const REASONING_PLATFORMS = ['openai', 'anthropic', 'kimi', 'zhipu', 'deepseek', 'minimax']

function supportsReasoningMapping(platform: string, protocol: string): boolean {
  return REASONING_PLATFORMS.includes(platform) && !(platform === 'openai' && protocol === 'passthrough')
}

function pruneReasoningMappings(raw: unknown): Record<string, unknown> | undefined {
  if (!isObject(raw)) return undefined
  const out: Record<string, unknown> = {}
  for (const [model, cfg] of Object.entries(raw)) {
    const key = model.trim()
    if (!key || !isObject(cfg) || !isObject(cfg.rules)) continue
    const rules: Record<string, unknown> = {}
    for (const [cond, r] of Object.entries(cfg.rules)) {
      if (!isObject(r) || typeof r.mode !== 'string' || r.mode === 'default' || !r.mode) continue
      rules[cond] = r.mode === 'strip' ? { mode: 'strip' } : { mode: 'replace', params: Array.isArray(r.params) ? r.params : [] }
    }
    if (Object.keys(rules).length > 0) out[key] = { schema_version: 1, rules }
  }
  return Object.keys(out).length > 0 ? out : undefined
}

function withReasoningMappings(
  extra: Record<string, unknown>,
  platform: string,
  protocol: string,
  raw: unknown
): Record<string, unknown> {
  const out = { ...extra }
  const pruned = pruneReasoningMappings(raw)
  if (!supportsReasoningMapping(platform, protocol) || !pruned) {
    delete out.reasoning_mappings
  } else {
    out.reasoning_mappings = pruned
  }
  return out
}

/** The models an upstream's list answers with, by platform (POST .../discover-models). */
const DISCOVERED: Record<string, string[]> = {
  openai: ['gpt-5', 'gpt-5-mini', 'gpt-4.1', 'gpt-4o-2024-08-06', 'text-embedding-3-large', 'tokengo-chat-pro'],
  anthropic: ['claude-sonnet-4-5', 'claude-opus-4-1', 'claude-haiku-4-5'],
  gemini: ['gemini-2.5-pro', 'gemini-2.5-flash'],
  deepseek: ['deepseek-chat', 'deepseek-reasoner'],
  kimi: ['kimi-k2-turbo-preview', 'kimi-for-coding'],
  zhipu: ['glm-4.6', 'glm-4.5-air'],
  minimax: ['MiniMax-M2']
}

/** Upstream's proxies (GET /admin/proxies/all). */
const PROXIES = [
  { id: 1, name: '香港出口', protocol: 'http', host: '10.0.8.1', port: 3128, status: 'active' },
  { id: 2, name: '新加坡出口', protocol: 'socks5', host: '10.0.9.1', port: 1080, status: 'active' }
]

let rows: Map<number, Row> | null = null
let seq = 0
/** A new updated_at, distinct from every earlier one. */
const stamp = (): string => new Date(Date.UTC(2026, 10, 1, 8) + ++seq * 1000).toISOString()

/**
 * The seed, made on first use (the account store is reset on its own): the official OpenAI account (id 1) is a
 * vendor whose gpt-5 is published in the catalog, the two Anthropic API key accounts (2, and 7 in error) are
 * vendors, and a private deployment and a Kimi Coding Plan vendor are added. The other seeded accounts (OAuth,
 * accounts with no models) are not providers.
 */
function store(): Map<number, Row> {
  if (rows) return rows
  rows = new Map()
  seq = 0
  const defaults = { region: 'internal' as ProviderRegion, performance_tier: 'normal' as ProviderTier, ttft_p99_threshold_ms: 0, max_data_level: 0 }
  const anthropic = (code: string): Row => ({ ...defaults, kind: 'vendor', vendor: 'anthropic', vendor_name: 'Anthropic', metrics_url: '', version: stamp(), published: {}, models: [{ code, model_type: 'chat', context_window: 200000 }] })
  rows.set(2, anthropic('claude-sonnet-5-5'))
  rows.set(7, anthropic('claude-opus-5-5'))
  rows.set(1, {
    ...defaults,
    kind: 'vendor',
    vendor: 'openai',
    vendor_name: 'OpenAI',
    metrics_url: '',
    version: stamp(),
    published: { 'gpt-5': 'gpt-5' },
    models: [
      { code: 'gpt-5', model_type: 'chat', context_window: 400000 },
      { code: 'gpt-4o', model_type: 'chat', context_window: 128000 }
    ]
  })
  const a = mockAccountStore.create({
    name: 'Qwen3-32B 内部',
    platform: 'openai',
    credentials: { base_url: 'http://10.20.0.8:8000/v1', api_key: 'sk-mock-vllm-secret-0000', model_mapping: { 'qwen3-32b': 'Qwen/Qwen3-32B' } },
    extra: { openai_responses_mode: 'force_chat_completions' },
    concurrency: 16,
    priority: 1,
    load_factor: null
  })
  rows.set(a.id, { ...defaults, kind: 'self_hosted', vendor: '', vendor_name: '', metrics_url: 'http://10.20.0.8:8000/metrics', version: stamp(), published: {}, models: [{ code: 'qwen3-32b', model_type: 'chat', context_window: 32768 }] })
  const k = mockAccountStore.create({
    name: 'Kimi Coding 套餐',
    platform: 'kimi',
    credentials: { base_url: 'https://api.kimi.com/coding/v1', api_key: 'sk-kimi-mock-plan-secret-0000', account_mode: 'coding', model_mapping: { 'kimi-for-coding': 'kimi-for-coding' } },
    extra: {},
    concurrency: 5,
    priority: 2,
    load_factor: null
  })
  rows.set(k.id, { ...defaults, kind: 'vendor', vendor: 'kimi-coding-plan', vendor_name: 'Kimi Coding Plan（套餐）', metrics_url: '', version: stamp(), published: {}, models: [{ code: 'kimi-for-coding', model_type: 'chat', context_window: 262144 }] })
  return rows
}

/** The pause probe's status by account (Redis on the server, not the GateX record); none seeded. */
let probes = new Map<number, ProviderProbe>()

/** The AIStack this server reaches (gatex.aistack.base_url): off unless a test turns it on (503 GATEX_AISTACK_NOT_CONFIGURED). */
let aistackOn = false
const AISTACK_CONNECTIONS = [
  { id: 'c-main', name: '主集群', enabled: true },
  { id: 'c-off', name: '停用的集群', enabled: false }
]
const AISTACK_DEPLOYMENTS = [
  { connection_id: 'c-main', model_id: 42, name: 'qwen3-32b', call_name: 'qwen3-32b', backend: 'vllm', replicas: 2, ready_replicas: 2 },
  { connection_id: 'c-main', model_id: 43, name: 'glm-4.6', call_name: 'glm-4.6-fp8', backend: 'sglang', replicas: 1, ready_replicas: 1 }
]
/** What AIStack's call-target answers for a deployment; the key must never reach the page. */
export const MOCK_AISTACK_GATEWAY = 'http://gpustack-gw.internal/v1'
const AISTACK_KEY = 'sk-created-key-gpustack'

export function resetProviderOnboardData(): void {
  rows = null
  probes = new Map()
  aistackOn = false
}

/** Test hook: whether this server reaches an AIStack. */
export function setMockAIStack(on: boolean): void {
  aistackOn = on
}

/** Test hook: what the pause probe last did to an account and plans next (null: nothing). */
export function setMockProbe(id: number, probe: ProviderProbe | null): void {
  if (probe) probes.set(id, { ...probe })
  else probes.delete(id)
}

/** Test hook: the GateX record of an account (undefined: not a provider). */
export const mockProviderRow = (id: number): Row | undefined => {
  const r = store().get(id)
  return r ? JSON.parse(JSON.stringify(r)) : undefined
}

/** Test hook: another administrator saved the account (a full edit with the old version is refused). */
export function bumpMockProvider(id: number): void {
  const r = store().get(id)
  if (r) r.version = stamp()
}

/** Test hook: the codes the catalog publishes from an account (code → upstream model). */
export function setMockPublishedCodes(id: number, codes: Record<string, string>): void {
  const r = store().get(id)
  if (r) r.published = { ...codes }
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const str = (v: unknown): string => (typeof v === 'string' ? v.trim() : '')
const idOf = (c: Req): number => Number(/\/admin\/providers\/(\d+)/.exec(String(c.url))?.[1])
const mapping = (a: MockStoredAccount): Record<string, unknown> => (isObject(a.credentials.model_mapping) ? a.credentials.model_mapping : {})
const official = (base: string): boolean => {
  try {
    return new URL(base).hostname.toLowerCase() === 'api.openai.com'
  } catch {
    return false
  }
}
const future = (v: string | null | undefined): boolean => !!v && Date.parse(v) > Date.now()
/** Upstream's status of a switched-off account is `inactive`. */
const disabled = (a: MockStoredAccount): boolean => (a.status as string) === 'inactive' || (a.status as string) === 'disabled'

/** The protocol an openai account is on: Chat Completions when forced so, else Responses. */
const isPassthrough = (a: MockStoredAccount): boolean => Array.isArray(a.credentials.openai_capabilities) && (a.credentials.openai_capabilities as unknown[]).includes('passthrough')
const protocolOf = (a: MockStoredAccount): string =>
  a.platform !== 'openai' ? '' : isPassthrough(a) ? 'passthrough' : a.extra.openai_responses_mode === 'force_chat_completions' ? 'chat_completions' : 'responses'
/** providers.withProtocolCreds: passthrough sets the capability, leaving it removes it. */
function withProtocolCreds(credentials: Record<string, unknown>, protocol: string): void {
  if (protocol === 'passthrough') credentials.openai_capabilities = ['passthrough']
  else if (Array.isArray(credentials.openai_capabilities) && (credentials.openai_capabilities as unknown[]).includes('passthrough')) delete credentials.openai_capabilities
}

/** providers.openAIExtra: Chat Completions is forced; Responses on the official API gets the WebSocket switch. */
function openAIExtra(extra: Record<string, unknown>, base: string, protocol: string): Record<string, unknown> {
  const out = { ...extra }
  if (protocol === 'chat_completions' || protocol === 'passthrough') {
    out.openai_responses_mode = 'force_chat_completions'
    delete out.openai_apikey_responses_websockets_v2_enabled
  } else if (official(base)) {
    delete out.openai_responses_mode
    out.openai_apikey_responses_websockets_v2_enabled = true
  } else {
    out.openai_responses_mode = 'force_responses'
    delete out.openai_apikey_responses_websockets_v2_enabled
  }
  return out
}

/** providers.withFillMissingUser: the switch is stored in the extra, never on a passthrough account. */
function withFillMissingUser(extra: Record<string, unknown>, protocol: string, on: boolean): Record<string, unknown> {
  const out = { ...extra }
  if (on && protocol !== 'passthrough') out.gatex_fill_missing_user = true
  else delete out.gatex_fill_missing_user
  return out
}

/** needs_recovery: in error or in a running temporary state, and not switched off. */
function needsRecovery(a: MockStoredAccount): boolean {
  if (disabled(a)) return false
  const limits = isObject(a.extra.model_rate_limits) ? Object.values(a.extra.model_rate_limits) : []
  return a.status === 'error' || future(a.rate_limit_reset_at) || future(a.overload_until) || future(a.temp_unschedulable_until) || limits.some((v) => isObject(v) && future(str(v.rate_limit_reset_at)))
}

function modelsOf(a: MockStoredAccount, row: Row) {
  const m = mapping(a)
  return row.models.map((x) => ({ ...x, upstream: typeof m[x.code] === 'string' ? (m[x.code] as string) : '' }))
}

function item(a: MockStoredAccount) {
  const row = store().get(a.id)!
  return {
    ...mockAccountStore.view(a),
    provider: {
      kind: row.kind,
      vendor: row.vendor,
      vendor_name: row.vendor_name,
      metrics_url: row.metrics_url,
      region: row.region || 'internal',
      performance_tier: row.performance_tier || 'normal',
      ttft_p99_threshold_ms: row.ttft_p99_threshold_ms ?? 0,
      max_data_level: row.max_data_level ?? 0,
      models: modelsOf(a, row),
      needs_recovery: needsRecovery(a),
      version: row.version,
      openai_protocol: protocolOf(a),
      fill_missing_user: a.extra.gatex_fill_missing_user === true,
      ...(isObject(a.extra.reasoning_mappings) && Object.keys(a.extra.reasoning_mappings).length > 0
        ? { reasoning_mappings: JSON.parse(JSON.stringify(a.extra.reasoning_mappings)) }
        : {}),
      published_codes: { ...row.published },
      probe: probes.has(a.id) ? { ...probes.get(a.id)! } : null
    }
  }
}

export function providerOnboardRoutes(ctx: ProvidersCtx): Record<string, Handler> {
  const invalid = (field: string, reason: string): never => ctx.fail(400, 'GATEX_PROVIDER_INVALID', 'invalid provider', { field, reason })
  const admin = (c: Req): void => {
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
  }
  const find = (c: Req): MockStoredAccount => {
    admin(c)
    const a = mockAccountStore.find(idOf(c))
    // An account without a GateX record is no provider.
    if (!a || !store().has(a.id)) return ctx.fail(404, 'GATEX_PROVIDER_NOT_FOUND', 'provider not found')
    return a
  }

  const url = (field: string, v: unknown, required: boolean): string => {
    const s = str(v)
    if (!s) return required ? invalid(field, 'required') : ''
    let ok = false
    try {
      const u = new URL(s)
      ok = (u.protocol === 'http:' || u.protocol === 'https:') && !!u.host && !u.username && !/\s/.test(s) && s.length <= PROVIDER_LIMITS.url
    } catch {
      ok = false
    }
    return ok ? s : invalid(field, 'an http(s) URL')
  }

  const schedule = (b: Record<string, unknown>): { priority?: number; concurrency?: number; load_factor?: number; proxy_id?: number } => {
    const out: Record<string, number> = {}
    const lim: Record<string, [number, number]> = { priority: [0, PROVIDER_LIMITS.priority], concurrency: [1, PROVIDER_LIMITS.concurrency], load_factor: [0, PROVIDER_LIMITS.loadFactor], proxy_id: [0, Number.MAX_SAFE_INTEGER] }
    for (const k of SCHEDULE) {
      if (b[k] === undefined || b[k] === null) continue
      const v = b[k]
      if (typeof v !== 'number' || !Number.isInteger(v) || v < lim[k][0] || v > lim[k][1]) invalid(k, 'out of range')
      if (k === 'proxy_id' && v !== 0 && !PROXIES.some((p) => p.id === v)) invalid('proxy_id', 'unknown proxy')
      out[k] = v as number
    }
    return out
  }

  const applySchedule = (a: MockStoredAccount, s: ReturnType<typeof schedule>): void => {
    if (s.priority !== undefined) a.priority = s.priority
    if (s.concurrency !== undefined) a.concurrency = s.concurrency
    if (s.load_factor !== undefined) a.load_factor = s.load_factor > 0 ? s.load_factor : null
    if (s.proxy_id !== undefined) a.proxy_id = s.proxy_id > 0 ? s.proxy_id : null
  }

  const routingAttrs = (b: Record<string, unknown>, base?: Row) => {
    const region = str(b.region) || base?.region || 'internal'
    if (!(PROVIDER_REGIONS as readonly string[]).includes(region)) invalid('region', 'internal or external')
    const performance_tier = str(b.performance_tier) || base?.performance_tier || 'normal'
    if (!(PROVIDER_TIERS as readonly string[]).includes(performance_tier)) invalid('performance_tier', 'normal or fast')
    const rawTtft = b.ttft_p99_threshold_ms === undefined || b.ttft_p99_threshold_ms === null ? (base?.ttft_p99_threshold_ms ?? 0) : b.ttft_p99_threshold_ms
    if (typeof rawTtft !== 'number' || !Number.isInteger(rawTtft) || rawTtft < 0 || rawTtft > PROVIDER_LIMITS.ttftP99ThresholdMs) {
      invalid('ttft_p99_threshold_ms', '0 to 600000')
    }
    const rawData = b.max_data_level === undefined || b.max_data_level === null ? (base?.max_data_level ?? 0) : b.max_data_level
    if (typeof rawData !== 'number' || !Number.isInteger(rawData) || rawData < 0 || rawData > PROVIDER_LIMITS.maxDataLevel) {
      invalid('max_data_level', '0 to 100')
    }
    return {
      region: region as ProviderRegion,
      performance_tier: performance_tier as ProviderTier,
      ttft_p99_threshold_ms: rawTtft as number,
      max_data_level: rawData as number
    }
  }

  /** providers.CreateInput.normalize: the same order of checks, the same field names. */
  function normalize(b: Record<string, unknown>, kind: string, platform: string, keyRequired: boolean) {
    if (kind !== 'self_hosted' && kind !== 'vendor') invalid('kind', 'self_hosted or vendor')
    const platforms: readonly string[] = kind === 'self_hosted' ? SELF_HOSTED_PLATFORMS : VENDOR_PLATFORMS
    if (!platforms.includes(platform)) invalid('platform', kind === 'self_hosted' ? 'openai, anthropic or gemini' : 'unsupported platform')
    const name = str(b.name)
    if (!name) invalid('name', 'required')
    if (name.length > PROVIDER_LIMITS.name) invalid('name', 'at most 100 characters')
    const vendor = str(b.vendor)
    const vendorName = str(b.vendor_name)
    if (kind === 'self_hosted' && (vendor || vendorName)) invalid('vendor', 'a private deployment has no vendor')
    if (kind === 'vendor' && !VENDOR_RE.test(vendor)) invalid('vendor', 'required: lower-case letters, digits and - only')
    const baseUrl = url('base_url', b.base_url, true)
    const apiKey = str(b.api_key)
    if (!apiKey && keyRequired && str(b.openai_protocol) !== 'passthrough') invalid('api_key', 'required')
    if (/\s/.test(apiKey) || apiKey.length > PROVIDER_LIMITS.apiKey) invalid('api_key', 'no spaces, at most 2000 characters')
    const metricsUrl = url('metrics_url', b.metrics_url, false)
    let mode = str(b.account_mode)
    if ((SELF_HOSTED_PLATFORMS as readonly string[]).includes(platform)) {
      if (mode) invalid('account_mode', 'only for kimi, zhipu, deepseek and minimax')
    } else {
      mode = mode || 'payg'
      if (mode !== 'payg' && mode !== 'coding') invalid('account_mode', 'payg or coding')
      if (mode === 'coding' && platform === 'deepseek') invalid('account_mode', 'deepseek has pay-as-you-go only')
    }
    const protocol = str(b.openai_protocol)
    if (protocol && (platform !== 'openai' || !([...OPENAI_PROTOCOLS, 'passthrough'] as readonly string[]).includes(protocol)))
      invalid('openai_protocol', 'chat_completions, responses or passthrough, openai only')
    if (b.fill_missing_user === true && platform !== 'openai') invalid('fill_missing_user', 'only for openai')
    const sched = schedule(b)
    const raw = Array.isArray(b.models) ? b.models : []
    if (raw.length === 0) invalid('models', 'at least one model')
    if (kind === 'self_hosted' && raw.length !== 1) invalid('models', 'a private deployment serves exactly one model')
    if (raw.length > PROVIDER_LIMITS.models) invalid('models', 'at most 100 models')
    const seen = new Set<string>()
    const models = raw.map((x, i) => {
      const o = isObject(x) ? x : {}
      const code = str(o.code).toLowerCase()
      const upstream = str(o.upstream)
      const type = str(o.model_type) || 'chat'
      const cw = o.context_window === undefined ? 0 : o.context_window
      if (!CODE_RE.test(code)) invalid(`models.${i}.code`, 'lower-case letters, digits and . _ / - only, at most 128 characters')
      if (platform === 'gemini' && code.includes('/')) invalid(`models.${i}.code`, 'no / on gemini')
      if (!upstream || upstream.length > PROVIDER_LIMITS.upstream || /[\s*]/.test(upstream)) invalid(`models.${i}.upstream`, 'required, at most 200 characters, no spaces or *')
      if (!(MODEL_TYPES as readonly string[]).includes(type)) invalid(`models.${i}.model_type`, 'unknown model type')
      if (typeof cw !== 'number' || !Number.isInteger(cw) || cw < 0 || cw > PROVIDER_LIMITS.contextWindow) invalid(`models.${i}.context_window`, 'out of range')
      if (seen.has(code)) invalid(`models.${i}.code`, 'used twice')
      seen.add(code)
      return { code, upstream, model_type: type, context_window: cw as number }
    })
    return { name, vendor, vendorName, baseUrl, apiKey, metricsUrl, mode, protocol, sched, models }
  }

  return {
    'GET /admin/proxies/all': (c) => {
      admin(c)
      return PROXIES.map((p) => ({ ...p }))
    },

    'GET /gatex/admin/providers': (c) => {
      admin(c)
      const p = (c.params ?? {}) as Record<string, string | undefined>
      const kind = p.kind ?? ''
      if (kind && !(PROVIDER_KINDS as readonly string[]).includes(kind)) invalid('kind', 'self_hosted or vendor')
      const sortBy = p.sort_by || 'name'
      if (!['name', 'status', 'priority', 'last_used_at', 'created_at'].includes(sortBy)) invalid('sort_by', 'unknown sort key')
      const needle = (p.search ?? '').trim().toLowerCase()
      const group = p.group ?? ''
      const rs = store()
      const list = mockAccountStore
        .all()
        .filter(
          (a) =>
            rs.has(a.id) &&
            (!p.platform || a.platform === p.platform) &&
            (!p.type || a.type === p.type) &&
            mockAccountStore.matchesStatus(a, p.status ?? '') &&
            (!needle || a.name.toLowerCase().includes(needle)) &&
            (group === '' ? true : group === 'ungrouped' ? a.group_ids.length === 0 : a.group_ids.includes(Number(group))) &&
            (!kind || rs.get(a.id)!.kind === kind)
        )
      const key = (a: MockStoredAccount): string | number =>
        sortBy === 'priority' ? a.priority : sortBy === 'status' ? a.status : sortBy === 'last_used_at' ? (a.last_used_at ?? '') : sortBy === 'created_at' ? a.created_at : a.name.toLowerCase()
      const dir = p.sort_order === 'desc' ? -1 : 1
      list.sort((x, y) => {
        const a = key(x)
        const b = key(y)
        return (a < b ? -1 : a > b ? 1 : 0) * dir || x.id - y.id
      })
      const page = Math.max(1, Number(p.page) || 1)
      const size = Math.min(1000, Math.max(1, Number(p.page_size) || 20))
      return { items: list.slice((page - 1) * size, page * size).map(item), total: list.length, page, page_size: size, pages: Math.max(1, Math.ceil(list.length / size)) }
    },

    'GET /gatex/admin/providers/:id': (c) => item(find(c)),

    'GET /gatex/admin/aistack/gpustack/connections': (c) => {
      admin(c)
      if (!aistackOn) return ctx.fail(503, 'GATEX_AISTACK_NOT_CONFIGURED', 'AIStack is not configured')
      return { items: AISTACK_CONNECTIONS.map((x) => ({ ...x })) }
    },

    'GET /gatex/admin/aistack/gpustack/deployments': (c) => {
      admin(c)
      if (!aistackOn) return ctx.fail(503, 'GATEX_AISTACK_NOT_CONFIGURED', 'AIStack is not configured')
      const p = (c.params ?? {}) as Record<string, string | undefined>
      if (!p.connection_id) invalid('connection_id', 'required')
      const needle = (p.search ?? '').trim().toLowerCase()
      const items = AISTACK_DEPLOYMENTS.filter((d) => d.connection_id === p.connection_id && (!needle || d.name.includes(needle))).map((d) => ({ ...d }))
      return { items, page: 1, page_size: Number(p.page_size) || 20, total: items.length }
    },

    'POST /gatex/admin/providers': (c, raw) => {
      admin(c)
      const b = isObject(raw) ? { ...raw } : {}
      // handlers_aistack.go applyAIStackSource: the address and key come from AIStack, whatever the body says.
      if (b.aistack !== undefined) {
        if (!aistackOn) return ctx.fail(503, 'GATEX_AISTACK_NOT_CONFIGURED', 'AIStack is not configured')
        const src = isObject(b.aistack) ? b.aistack : {}
        const d = AISTACK_DEPLOYMENTS.find((x) => x.connection_id === src.connection_id && x.model_id === src.model_id)
        if (!d) return ctx.fail(404, 'GATEX_NOT_FOUND', 'no such GPUStack connection or deployment')
        Object.assign(b, { base_url: MOCK_AISTACK_GATEWAY, api_key: AISTACK_KEY, platform: str(b.platform) || 'openai' })
        if (!str(b.name)) b.name = `GPUStack · ${d.name}`
        if (!Array.isArray(b.models) || b.models.length === 0) b.models = [{ code: d.call_name, upstream: d.call_name }]
        delete b.aistack
      }
      const kind = str(b.kind)
      const platform = str(b.platform)
      const n = normalize(b, kind, platform, true)
      const credentials: Record<string, unknown> = { base_url: n.baseUrl, model_mapping: Object.fromEntries(n.models.map((m) => [m.code, m.upstream])) }
      if (n.apiKey) credentials.api_key = n.apiKey
      if (n.mode) credentials.account_mode = n.mode
      const protocol = n.protocol || (official(n.baseUrl) ? 'responses' : 'chat_completions')
      if (platform === 'openai') withProtocolCreds(credentials, protocol)
      const prunedMappings = pruneReasoningMappings(b.reasoning_mappings)
      if (prunedMappings) {
        if (!supportsReasoningMapping(platform, protocol)) invalid('reasoning_mappings', 'only for supported non-passthrough platforms')
        const chatUpstreams = new Set(n.models.filter((x) => x.model_type === 'chat').map((x) => x.upstream))
        for (const k of Object.keys(prunedMappings)) {
          if (!chatUpstreams.has(k)) invalid('reasoning_mappings', `unknown or non-chat upstream model ${k}`)
        }
      }
      const baseExtra = platform === 'openai' ? withFillMissingUser(openAIExtra({}, n.baseUrl, protocol), protocol, b.fill_missing_user === true) : {}
      const a = mockAccountStore.create({
        name: n.name,
        platform,
        credentials,
        extra: withReasoningMappings(baseExtra, platform, protocol, prunedMappings),
        concurrency: n.sched.concurrency ?? 3,
        priority: n.sched.priority ?? 1,
        load_factor: n.sched.load_factor ? n.sched.load_factor : null
      })
      a.proxy_id = n.sched.proxy_id ? n.sched.proxy_id : null
      const routing = routingAttrs(b)
      store().set(a.id, {
        kind: kind as Row['kind'],
        vendor: n.vendor,
        vendor_name: n.vendorName,
        metrics_url: n.metricsUrl,
        ...routing,
        version: stamp(),
        published: {},
        models: n.models.map(({ code, model_type, context_window }) => ({ code, model_type, context_window }))
      })
      const out: Record<string, unknown> = item(a)
      if (b.create_drafts === true) {
        out.drafts = n.models.map((m) => {
          const r = ctx.createDraft(c, {
            code: m.code,
            platform,
            display_name: kind === 'self_hosted' ? n.name : m.code,
            vendor: n.vendorName,
            model_type: m.model_type,
            context_window: m.context_window,
            sources: [{ account_id: a.id, upstream_model: m.code, enabled: true }]
          })
          return { code: m.code, ...r }
        })
      }
      return ctx.reply(201, out)
    },

    // providers.Service.DiscoverModels: the models an upstream offers, nothing stored. An API Key containing
    // "bad" is refused by the upstream (the failure branch); a saved provider is read from its account.
    'POST /gatex/admin/providers/discover-models': (c, raw) => {
      admin(c)
      const b = isObject(raw) ? raw : {}
      const id = b.account_id === undefined ? 0 : b.account_id
      let platform: string
      let key: string
      if (id !== 0) {
        if (typeof id !== 'number' || !Number.isInteger(id) || id < 0 || str(b.platform) || str(b.base_url) || str(b.api_key) || str(b.openai_protocol)) invalid('account_id', 'a positive id alone, or the connection without it')
        const a = mockAccountStore.find(id as number)
        if (!a || !store().has(a.id)) return ctx.fail(404, 'GATEX_PROVIDER_NOT_FOUND', 'provider not found')
        if (store().get(a.id)!.kind !== 'vendor') invalid('account_id', 'a vendor provider')
        platform = a.platform
        key = str(a.credentials.api_key)
      } else {
        platform = str(b.platform)
        if (!(VENDOR_PLATFORMS as readonly string[]).includes(platform)) invalid('platform', 'unsupported platform')
        const protocol = str(b.openai_protocol)
        if (protocol && (platform !== 'openai' || !(OPENAI_PROTOCOLS as readonly string[]).includes(protocol))) invalid('openai_protocol', 'chat_completions or responses, openai only')
        url('base_url', b.base_url, true)
        key = str(b.api_key)
        if (!key) invalid('api_key', 'required')
      }
      if (key.includes('bad')) ctx.fail(502, 'GATEX_PROVIDER_DISCOVERY_AUTH', 'the upstream refused the API Key')
      return { models: [...(DISCOVERED[platform] ?? DISCOVERED.openai)].sort() }
    },

    'PUT /gatex/admin/providers/:id': (c, raw) => {
      const a = find(c)
      const b = isObject(raw) ? raw : {}
      const full = CREDENTIAL_FIELDS.some((k) => b[k] !== undefined)
      const row = store().get(a.id)!
      if (!full) {
        const routing = routingAttrs(b, row)
        applySchedule(a, schedule(b))
        if (b.region !== undefined || b.performance_tier !== undefined || b.ttft_p99_threshold_ms !== undefined || b.max_data_level !== undefined) {
          store().set(a.id, { ...row, ...routing, version: stamp() })
        }
        // The scheduling fields live on the upstream account: the GateX record (and its version) is untouched when only schedule changed.
        a.updated_at = new Date().toISOString()
        return item(a)
      }
      const version = str(b.version)
      if (!version) invalid('version', 'required')
      if (version !== row.version) ctx.fail(409, 'GATEX_PROVIDER_CHANGED', 'the provider was changed since it was loaded')
      // account_mode absent or '' keeps the stored one.
      const n = normalize({ ...b, account_mode: str(b.account_mode) || a.credentials.account_mode }, row.kind, a.platform, false)
      const routing = routingAttrs(b, row)
      const sent = new Map(n.models.map((x) => [x.code, x.upstream]))
      const lost = Object.entries(row.published)
        .filter(([code, up]) => sent.get(code) !== up)
        .map(([code]) => code)
        .sort()
      if (lost.length) ctx.fail(409, 'GATEX_PROVIDER_CODE_PUBLISHED', 'a code published from this account cannot be removed or remapped', { codes: lost })
      const m: Record<string, unknown> = { ...mapping(a) }
      for (const x of row.models) delete m[x.code]
      for (const x of n.models) m[x.code] = x.upstream
      const credentials: Record<string, unknown> = { ...a.credentials, model_mapping: m, base_url: n.baseUrl }
      if (n.apiKey) credentials.api_key = n.apiKey
      if (n.mode) credentials.account_mode = n.mode
      const effectiveProtocol = a.platform === 'openai' ? n.protocol || protocolOf(a) : ''
      if (a.platform === 'openai') {
        if (effectiveProtocol !== protocolOf(a) || official(str(a.credentials.base_url)) !== official(n.baseUrl)) a.extra = openAIExtra(a.extra, n.baseUrl, effectiveProtocol)
        // fill_missing_user absent keeps the stored switch.
        a.extra = withFillMissingUser(a.extra, effectiveProtocol, typeof b.fill_missing_user === 'boolean' ? b.fill_missing_user : a.extra.gatex_fill_missing_user === true)
        withProtocolCreds(credentials, effectiveProtocol)
      }
      if (b.reasoning_mappings !== undefined) {
        const prunedMappings = pruneReasoningMappings(b.reasoning_mappings)
        if (prunedMappings) {
          if (!supportsReasoningMapping(a.platform, effectiveProtocol)) invalid('reasoning_mappings', 'only for supported non-passthrough platforms')
          const chatUpstreams = new Set(n.models.filter((x) => x.model_type === 'chat').map((x) => x.upstream))
          for (const k of Object.keys(prunedMappings)) {
            if (!chatUpstreams.has(k)) invalid('reasoning_mappings', `unknown or non-chat upstream model ${k}`)
          }
        }
        a.extra = withReasoningMappings(a.extra, a.platform, effectiveProtocol, prunedMappings)
      } else if (a.platform === 'openai' && effectiveProtocol === 'passthrough') {
        a.extra = withReasoningMappings(a.extra, a.platform, effectiveProtocol, undefined)
      }
      a.credentials = credentials
      a.name = n.name
      applySchedule(a, n.sched)
      a.updated_at = new Date().toISOString()
      store().set(a.id, { ...row, vendor: n.vendor, vendor_name: n.vendorName, metrics_url: n.metricsUrl, ...routing, version: stamp(), models: n.models.map(({ code, model_type, context_window }) => ({ code, model_type, context_window })) })
      return item(a)
    },

    'POST /gatex/admin/providers/:id/recover': (c) => {
      const a = find(c)
      if (disabled(a)) ctx.fail(409, 'GATEX_PROVIDER_DISABLED', 'the account is disabled')
      // Scheduling comes back only for an account the error took out; a pause by hand stays.
      const wasError = a.status === 'error'
      Object.assign(a, { status: 'active', error_message: '', rate_limit_reset_at: null, overload_until: null, temp_unschedulable_until: null, temp_unschedulable_reason: '' })
      if (wasError) a.schedulable = true
      delete a.extra.model_rate_limits
      return item(a)
    }
  }
}
