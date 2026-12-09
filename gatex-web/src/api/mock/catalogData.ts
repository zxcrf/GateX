/**
 * Mock of the model catalog management API (backend/internal/gatex/httpapi/handlers_catalog.go, catalog/service.go),
 * platform administrator only. Faithful where it bites: every write checks `row_version` (409
 * GATEX_MODEL_CHANGED), a published version is never edited (the edit becomes the next draft version), a save that
 * changes nothing writes nothing and a draft edited back to the published content is dropped, access is the model's
 * (its own call, no draft), code and platform are fixed once published, sources must be API key accounts of the
 * model's platform (errors name the account), prices are per token and unknown price keys are refused. Source
 * health comes from the accounts mock (the 模型供应商 page's data).
 *
 * Publication (S2): publish freezes the version and, unless a failure is armed (failNextMockPublish), applies it
 * at once; a failure keeps the intent (pending_action, last_publish_error, 502 GATEX_MODEL_PUBLISH_FAILED with
 * data.model) until 重新对账 applies it. The gateway reports drift (setMockCatalogDrift) until a reconcile.
 *
 * 映射 (catalog/alias.go): an alias names a standard model and is served while it is (state from the model's status);
 * names are checked like the server does, without regard to case, except the server's allowlist-variant check
 * (reason `variant`), which the mock does not imitate. Deleting a model (a never-published draft, or a delisted one,
 * with no intent left to apply) deletes its aliases and its member grants.
 */
import { PLATFORMS } from '@/views/platform/providers/labels'
import type {
  CatalogAliasRow,
  CatalogAliasState,
  CatalogCandidate,
  CatalogDetail,
  CatalogDrift,
  CatalogFallbackModel,
  CatalogGateway,
  CatalogListItem,
  CatalogPendingAction,
  CatalogPrices,
  CatalogRow,
  CatalogSource,
  CatalogTimePricing,
  CatalogVersion,
  ModelQoSMode,
  ReconcileResult,
  SourceHealth,
  SourceRole
} from '../catalog'
import { mockAccountsSnapshot } from './accountsData'
import { MockReply } from './teamData'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface CatalogCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string, data?: unknown) => never
}

interface StoredSource {
  account_id: number
  upstream_model: string
  enabled: boolean
  source_role: SourceRole
  fallback_priority: number
}

type StoredVersion = Omit<CatalogVersion, 'sources'> & { sources: StoredSource[] }

interface StoredModel {
  id: number
  code: string
  platform: string
  status: 'draft' | 'published' | 'delisted'
  access: 'all' | 'granted'
  row_version: number
  last_publish_error: string
  draft: StoredVersion | null
  published: StoredVersion | null
  pending_action: CatalogPendingAction
  /** The version a pending publish names. */
  pending: StoredVersion | null
  published_at: string | null
  capped_cm: number
  qos_mode: ModelQoSMode
  qos_override_enabled: boolean
  fallback_model_ids: number[]
  created_at: string
  updated_at: string
}

const DAY = 86400_000
const ago = (ms: number): string => new Date(Date.now() - ms).toISOString()
const perM = (v: number): number => Number((v / 1_000_000).toPrecision(12))

let versionSeq = 100
function version(no: number, v: Partial<StoredVersion> & Pick<StoredVersion, 'display_name' | 'vendor'>, sources: StoredSource[], frozen: boolean, at: string): StoredVersion {
  return {
    id: ++versionSeq,
    version_no: no,
    model_type: 'chat',
    context_window: 0,
    description: '',
    billing_mode: 'token',
    prices: {},
    ...v,
    frozen,
    updated_at: at,
    sources
  }
}

const src = (account_id: number, upstream_model: string, enabled = true, source_role: SourceRole = 'primary', fallback_priority = 0): StoredSource => ({
  account_id,
  upstream_model,
  enabled,
  source_role,
  fallback_priority
})

function seed(): StoredModel[] {
  versionSeq = 100
  const m = (id: number, code: string, platform: string, status: StoredModel['status'], draft: StoredVersion | null, published: StoredVersion | null, updatedAgo: number, extra: Partial<StoredModel> = {}): StoredModel => ({
    id,
    code,
    platform,
    status,
    access: 'all',
    row_version: 3,
    last_publish_error: '',
    draft,
    published,
    pending_action: '',
    pending: null,
    published_at: published ? ago(updatedAgo + DAY) : null,
    capped_cm: 0,
    qos_mode: 'inherit',
    qos_override_enabled: false,
    fallback_model_ids: [],
    created_at: ago(updatedAgo + 20 * DAY),
    updated_at: ago(updatedAgo),
    ...extra
  })
  const gpt5 = version(1, { display_name: 'GPT-5', vendor: 'OpenAI', context_window: 400000, description: 'OpenAI 旗舰推理模型', prices: { input_price: perM(1.25), output_price: perM(10), cache_read_price: perM(0.125) } }, [src(1, 'gpt-5'), src(6, 'gpt-5')], true, ago(2 * DAY))
  const gpt4o = version(1, { display_name: 'GPT-4o', vendor: 'OpenAI', context_window: 128000, prices: { input_price: perM(2.5), output_price: perM(10), cache_read_price: perM(1.25) } }, [src(1, 'gpt-4o-2024-08-06')], true, ago(9 * DAY))
  const gpt4oDraft = version(2, { display_name: 'GPT-4o', vendor: 'OpenAI', context_window: 128000, prices: { input_price: perM(2), output_price: perM(8), cache_read_price: perM(1) } }, [src(1, 'gpt-4o-2024-08-06'), src(6, 'gpt-4o')], false, ago(3 * 3600_000))
  const sonnet = version(1, { display_name: 'Claude Sonnet 5.5', vendor: 'Anthropic', context_window: 200000, prices: { input_price: perM(3), output_price: perM(15), cache_write_price: perM(3.75), cache_read_price: perM(0.3) } }, [src(2, 'claude-sonnet-5-5'), src(7, 'claude-sonnet-5-5')], true, ago(1 * DAY))
  const opus = version(1, { display_name: 'Claude Opus 5.5', vendor: 'Anthropic', context_window: 200000, prices: { input_price: perM(15), output_price: perM(75), cache_write_price: perM(18.75), cache_read_price: perM(1.5) } }, [src(7, 'claude-opus-5-5')], true, ago(6 * DAY))
  const gemini = version(1, { display_name: 'Gemini 2.5 Pro', vendor: 'Google', context_window: 1048576, prices: { input_price: perM(1.25), output_price: perM(10) } }, [src(3, 'gemini-2.5-pro')], false, ago(5 * 3600_000))
  const kimi = version(1, { display_name: 'Kimi K2', vendor: '月之暗面', context_window: 256000 }, [], false, ago(40 * 60_000))
  // A publication whose reconciliation failed: frozen, queued, the error on the row until 重新对账.
  const image = version(1, { display_name: 'GPT Image 1', vendor: 'OpenAI', model_type: 'image', billing_mode: 'image', prices: { per_request_price: 0.04 } }, [src(1, 'gpt-image-1')], true, ago(4 * DAY))
  const embed = version(1, { display_name: 'Text Embedding 3 Large', vendor: 'OpenAI', model_type: 'embedding', context_window: 8191, prices: { input_price: perM(0.13), output_price: 0 } }, [src(1, 'text-embedding-3-large'), src(6, 'text-embedding-3-large', false)], true, ago(12 * DAY))
  return [
    m(1, 'gpt-5', 'openai', 'published', gpt5, gpt5, 2 * DAY),
    m(2, 'gpt-4o', 'openai', 'published', gpt4oDraft, gpt4o, 3 * 3600_000, { row_version: 5 }),
    m(3, 'claude-sonnet-5-5', 'anthropic', 'published', sonnet, sonnet, 1 * DAY),
    m(4, 'claude-opus-5-5', 'anthropic', 'delisted', opus, opus, 6 * DAY, { access: 'granted' }),
    m(5, 'gemini-2.5-pro', 'gemini', 'draft', gemini, null, 5 * 3600_000, { row_version: 1 }),
    m(6, 'kimi-k2', 'kimi', 'draft', kimi, null, 40 * 60_000, { row_version: 1 }),
    m(7, 'gpt-image-1', 'openai', 'draft', image, null, 4 * DAY, { row_version: 2, pending_action: 'publish', pending: image, last_publish_error: PUBLISH_ERROR }),
    m(8, 'text-embedding-3-large', 'openai', 'published', embed, embed, 12 * DAY)
  ]
}

const PUBLISH_ERROR = 'create route gpt-image-1: upstream error'

interface StoredAlias {
  id: number
  alias: string
  model_id: number
  row_version: number
  created_at: string
  updated_at: string
}

function seedAliases(): StoredAlias[] {
  const a = (id: number, alias: string, model_id: number, updatedAgo: number): StoredAlias => ({
    id,
    alias,
    model_id,
    row_version: 1,
    created_at: ago(updatedAgo + DAY),
    updated_at: ago(updatedAgo)
  })
  return [
    a(1, 'GPT-5', 1, 30 * 60_000),
    a(2, 'gpt5-legacy', 1, 2 * 3600_000),
    a(3, 'Claude-Sonnet', 3, 20 * 3600_000),
    a(4, 'Opus-Old', 4, 7 * DAY),
    a(5, 'Kimi-Latest', 6, 50 * 60_000)
  ]
}

function seedGateway(): CatalogGateway {
  return {
    available: true,
    group_id: 41,
    channel_id: 12,
    desired_rev: 9,
    applied_rev: 8,
    pending_models: 1,
    last_error: PUBLISH_ERROR,
    last_reconciled_at: ago(2 * DAY),
    drift: [{ kind: 'account', ref: '6', detail: 'mapping gpt-5 is "gpt-5-mini", applied "gpt-5"' }]
  }
}

let models: StoredModel[] = seed()
let aliases: StoredAlias[] = seedAliases()
let nextId = 100
let nextAliasId = 100
let gateway: CatalogGateway = seedGateway()
let failNext = ''

export function resetCatalogData(): void {
  models = seed()
  aliases = seedAliases()
  nextId = 100
  nextAliasId = 100
  gateway = seedGateway()
  failNext = ''
}

/** Test hook: the aliases the mock holds (alias -> model id). */
export function mockCatalogAliases(): Record<string, number> {
  return Object.fromEntries(aliases.map((a) => [a.alias, a.model_id]))
}

/** Test hook: the next publish or delist fails its reconciliation with this message (kept on the row). */
export function failNextMockPublish(message: string): void {
  failNext = message
}

/** Test hook: what the gateway reports as drift (and its last error). */
export function setMockCatalogDrift(drift: CatalogDrift[], lastError = ''): void {
  gateway = { ...gateway, drift: JSON.parse(JSON.stringify(drift)), last_error: lastError }
}

/** Test hook: what the mock holds for a model. */
export function mockCatalogModel(id: number): StoredModel | undefined {
  const m = models.find((x) => x.id === id)
  return m ? (JSON.parse(JSON.stringify(m)) as StoredModel) : undefined
}

/** Test hook: put a model into a state the flows reach only in rare cases (a queued intent, a failed republish). */
export function patchMockCatalogModel(id: number, patch: Partial<Pick<StoredModel, 'status' | 'pending_action' | 'last_publish_error' | 'access'>>): void {
  const m = models.find((x) => x.id === id)
  if (m) Object.assign(m, patch)
}

/** 模型授权 (modelGrantsData.ts): every model with its access and the name grants show (published, else draft). */
export function mockCatalogGrantView(): Array<{ id: number; code: string; display_name: string; platform: string; status: StoredModel['status']; access: StoredModel['access'] }> {
  return models.map((m) => ({ id: m.id, code: m.code, display_name: m.published?.display_name || m.draft?.display_name || '', platform: m.platform, status: m.status, access: m.access }))
}

export interface MockCatalogQoSModel {
  id: number
  code: string
  status: StoredModel['status']
  row_version: number
  capped_cm: number
  raw_cm: number
  effective_cm: number
  passthrough: boolean
  qos_mode: ModelQoSMode
  qos_override_enabled: boolean
  primary_sources: Array<{ account_id: number; account_name: string; concurrency: number; health: SourceHealth; counted: boolean }>
}

/** Exposes catalog models and their live primary-source concurrency for Stage 2 QoS mock endpoints. */
export function mockCatalogModelsForQoS(): MockCatalogQoSModel[] {
  const accts = accounts()
  return models.map((m) => {
    const v = m.published ?? m.draft
    const sources: MockCatalogQoSModel['primary_sources'] = []
    let sum = 0
    let unlimited = false
    for (const s of v?.sources ?? []) {
      if (!s.enabled || (s.source_role || 'primary') !== 'primary') continue
      const a = accts.find((x) => x.id === s.account_id)
      const h = healthOf(s.account_id)
      const conc = a?.concurrency ?? 0
      const counted = h === 'healthy'
      if (h === 'healthy') {
        if (conc <= 0) unlimited = true
        else sum += conc
      }
      sources.push({ account_id: s.account_id, account_name: a?.name ?? `#${s.account_id}`, concurrency: conc, health: h, counted })
    }
    const rawCM = !unlimited && sum <= 0 ? 0 : m.capped_cm > 0 ? (unlimited ? m.capped_cm : Math.min(m.capped_cm, sum)) : unlimited ? 0 : sum
    const passthrough = m.capped_cm === 0 && unlimited
    return {
      id: m.id,
      code: m.code,
      status: m.status,
      row_version: m.row_version,
      capped_cm: m.capped_cm,
      raw_cm: rawCM,
      effective_cm: rawCM,
      passthrough,
      qos_mode: m.qos_mode,
      qos_override_enabled: m.qos_override_enabled,
      primary_sources: sources
    }
  })
}

export function setMockCatalogOverrideEnabled(modelId: number, rowVersion: number, enabled: boolean): 'ok' | 'not_found' | 'stale' {
  const m = models.find((x) => x.id === modelId)
  if (!m) return 'not_found'
  if (m.row_version !== rowVersion) return 'stale'
  m.qos_override_enabled = enabled
  m.row_version++
  m.updated_at = new Date().toISOString()
  return 'ok'
}

/** Test hook: let another writer change a model in between (the next write with the old row_version is stale). */
export function bumpMockCatalogModel(id: number): void {
  const m = models.find((x) => x.id === id)
  if (m) m.row_version++
}

const CODE_RE = /^[a-z0-9][a-z0-9._/-]{0,127}$/
const MODEL_TYPES = ['chat', 'embedding', 'rerank', 'image', 'audio', 'video']
const BILLING_MODES = ['token', 'per_request', 'image', 'video']
const TOKEN_KEYS = ['input_price', 'output_price', 'cache_write_price', 'cache_read_price'] as const
const PRICE_KEYS: readonly string[] = [...TOKEN_KEYS, 'per_request_price', 'time_pricing']

type Content = Omit<StoredVersion, 'id' | 'version_no' | 'frozen' | 'updated_at'>

/** catalog.sameContent: the version fields, prices and sources (a set by account). */
function sameContent(a: Content, b: Content): boolean {
  const fields = ['display_name', 'vendor', 'model_type', 'context_window', 'description', 'billing_mode'] as const
  if (fields.some((k) => a[k] !== b[k])) return false
  if (PRICE_KEYS.some((k) => JSON.stringify((a.prices as Record<string, unknown>)[k]) !== JSON.stringify((b.prices as Record<string, unknown>)[k]))) return false
  if (a.sources.length !== b.sources.length) return false
  return a.sources.every((s) =>
    b.sources.some(
      (x) =>
        x.account_id === s.account_id &&
        x.upstream_model === s.upstream_model &&
        x.enabled === s.enabled &&
        (x.source_role || 'primary') === (s.source_role || 'primary') &&
        (x.fallback_priority ?? 0) === (s.fallback_priority ?? 0)
    )
  )
}

/** catalog.collapseDraft: a separate draft equal to the published version is dropped. */
function collapse(m: StoredModel): void {
  if (m.draft && m.published && m.draft !== m.published && !m.draft.frozen && sameContent(m.draft, m.published)) m.draft = m.published
}

const future = (v: string | null): boolean => !!v && Date.parse(v) > Date.now()

function accounts() {
  return mockAccountsSnapshot()
}

function healthOf(id: number): SourceHealth {
  const a = accounts().find((x) => x.id === id)
  if (!a) return 'missing'
  if (a.status === 'error') return 'error'
  if (a.status !== 'active') return 'disabled'
  if (!a.schedulable || future(a.rate_limit_reset_at) || future(a.overload_until) || future(a.temp_unschedulable_until)) return 'unschedulable'
  return 'healthy'
}

function viewSource(s: StoredSource): CatalogSource {
  const a = accounts().find((x) => x.id === s.account_id)
  return {
    ...s,
    source_role: s.source_role || 'primary',
    fallback_priority: s.fallback_priority ?? 0,
    concurrency: a?.concurrency ?? 0,
    account_name: a?.name ?? '',
    account_platform: a?.platform ?? '',
    account_status: a?.status ?? '',
    health: healthOf(s.account_id)
  }
}

function viewVersion(v: StoredVersion | null): CatalogVersion | null {
  return v ? { ...JSON.parse(JSON.stringify(v)), sources: v.sources.map(viewSource) } : null
}

let grantCounter: (modelId: number) => number = () => 0

/** modelGrantsData.ts tells the catalogue how many grants a model keeps (grant_count). */
export function setMockGrantCounter(fn: (modelId: number) => number): void {
  grantCounter = fn
}

function computePrimaryCM(m: StoredModel): { primary_cm: number; passthrough: boolean } {
  const v = m.published ?? m.draft
  if (!v) return { primary_cm: 0, passthrough: false }
  const accts = accounts()
  let total = 0
  let unlimited = false
  for (const s of v.sources) {
    if (!s.enabled || (s.source_role || 'primary') !== 'primary') continue
    if (healthOf(s.account_id) !== 'healthy') continue
    const a = accts.find((x) => x.id === s.account_id)
    if (!a || a.concurrency <= 0) {
      unlimited = true
      continue
    }
    total += a.concurrency
  }
  return { primary_cm: total, passthrough: m.capped_cm === 0 && unlimited }
}

function resolveFallbacks(m: StoredModel): CatalogFallbackModel[] {
  return m.fallback_model_ids
    .map((fid, idx): CatalogFallbackModel | null => {
      const target = models.find((x) => x.id === fid)
      if (!target) return null
      const tv = target.published ?? target.draft
      return {
        model_id: target.id,
        code: target.code,
        display_name: tv?.display_name ?? '',
        platform: target.platform,
        status: target.status,
        priority: idx
      }
    })
    .filter((x): x is CatalogFallbackModel => x !== null)
}

let grantDropper: (modelId: number) => void = () => {}

/** modelGrantsData.ts drops a deleted model's grants (ON DELETE CASCADE). */
export function setMockGrantDropper(fn: (modelId: number) => void): void {
  grantDropper = fn
}

function base(m: StoredModel) {
  const cap = computePrimaryCM(m)
  return {
    id: m.id,
    code: m.code,
    platform: m.platform,
    status: m.status,
    access: m.access,
    row_version: m.row_version,
    last_publish_error: m.last_publish_error,
    code_locked: m.published !== null,
    pending_draft: m.draft !== null && m.published !== null && m.draft.id !== m.published.id,
    grant_count: grantCounter(m.id),
    pending_action: m.pending_action,
    published_at: m.published_at,
    capped_cm: m.capped_cm,
    qos_mode: m.qos_mode,
    qos_override_enabled: m.qos_override_enabled,
    primary_cm: cap.primary_cm,
    passthrough: cap.passthrough,
    fallback_models: resolveFallbacks(m),
    created_at: m.created_at,
    updated_at: m.updated_at,
    aliases: aliases
      .filter((a) => a.model_id === m.id)
      .map((a) => a.alias)
      .sort((x, y) => x.toLowerCase().localeCompare(y.toLowerCase()))
  }
}

const detail = (m: StoredModel): CatalogDetail => ({ ...base(m), draft: viewVersion(m.draft), published: viewVersion(m.published) })
const listItem = (m: StoredModel): CatalogListItem => ({ kind: 'standard', ...base(m), version: viewVersion(m.published ?? m.draft) })

/** catalog.aliasState: served while the model is (the mock applies every reconciliation at once). */
function aliasState(m: StoredModel): CatalogAliasState {
  if (m.status === 'published' || m.pending_action === 'publish') return m.pending_action === 'publish' ? 'pending' : 'active'
  return m.status === 'delisted' ? 'target_delisted' : 'target_draft'
}

function aliasRow(a: StoredAlias): CatalogAliasRow {
  const m = models.find((x) => x.id === a.model_id)!
  return {
    kind: 'alias',
    id: a.id,
    alias: a.alias,
    row_version: a.row_version,
    state: aliasState(m),
    target: {
      id: m.id,
      code: m.code,
      platform: m.platform,
      status: m.status,
      access: m.access,
      pending_action: m.pending_action,
      display_name: (m.published ?? m.draft)?.display_name ?? ''
    },
    created_at: a.created_at,
    updated_at: a.updated_at
  }
}

const ALIAS_RE = /^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$/

const q = (c: Req) => (c.params ?? {}) as Record<string, string | number | undefined>
const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

export function catalogRoutes(ctx: CatalogCtx): Record<string, Handler> {
  const guard = (c: Req) => {
    if (!ctx.platform(c)) ctx.fail(403, 'GATEX_FORBIDDEN', 'platform administrator only')
  }
  const invalid = (field: string, reason: string): never => ctx.fail(400, 'GATEX_MODEL_INVALID', 'invalid model field', { field, reason })
  const modelOf = (c: Req): StoredModel => {
    const id = Number(/\/catalog\/models\/(\d+)/.exec(String(c.url))?.[1])
    const m = models.find((x) => x.id === id)
    return m ?? ctx.fail(404, 'GATEX_MODEL_NOT_FOUND', 'model not found')
  }
  const checkRowVersion = (m: StoredModel, rv: unknown) => {
    if (Number(rv) !== m.row_version) ctx.fail(409, 'GATEX_MODEL_CHANGED', 'the model was changed in the meantime; reload and try again')
  }
  const touch = (m: StoredModel) => {
    m.row_version++
    m.updated_at = new Date().toISOString()
  }

  /** Source errors name the account (data.account_id), as catalog.SourceError does. */
  function checkSources(platform: string, list: StoredSource[], skip: Set<number> = new Set()): void {
    if (list.length > 50) ctx.fail(400, 'GATEX_MODEL_TOO_MANY_SOURCES', 'a model has at most 50 sources')
    const seen = new Set<number>()
    for (const s of list) {
      const id = { account_id: s.account_id }
      if (!(s.account_id > 0)) invalid('sources.account_id', 'required')
      if (!s.upstream_model || /\s/.test(s.upstream_model) || s.upstream_model.length > 200) {
        ctx.fail(400, 'GATEX_MODEL_INVALID', 'invalid model field', { field: 'sources.upstream_model', reason: 'required, at most 200 characters, no spaces', ...id })
      }
      if (seen.has(s.account_id)) ctx.fail(409, 'GATEX_MODEL_SOURCE_EXISTS', 'the account is already a source of this model', id)
      seen.add(s.account_id)
    }
    for (const s of list) {
      if (skip.has(s.account_id)) continue
      const id = { account_id: s.account_id }
      const a = accounts().find((x) => x.id === s.account_id)
      if (!a) ctx.fail(400, 'GATEX_MODEL_ACCOUNT_NOT_FOUND', 'a source account does not exist', id)
      else if (a.type !== 'apikey') ctx.fail(400, 'GATEX_MODEL_ACCOUNT_UNSUPPORTED', 'only API key accounts can serve catalog models', id)
      else if (a.platform !== platform) ctx.fail(400, 'GATEX_MODEL_PLATFORM_MISMATCH', 'a source account is on another platform than the model', id)
    }
  }

  function readSources(raw: unknown): StoredSource[] {
    if (!Array.isArray(raw)) return []
    return raw.map((x) => {
      const o = isObject(x) ? x : {}
      const role = String(o.source_role ?? 'primary').trim().toLowerCase()
      if (role !== 'primary' && role !== 'fallback') invalid('sources.source_role', 'must be primary or fallback')
      const pri = o.fallback_priority === undefined || o.fallback_priority === null ? 0 : Number(o.fallback_priority)
      if (!Number.isInteger(pri) || pri < 0) invalid('sources.fallback_priority', 'must be >= 0')
      return {
        account_id: Number(o.account_id),
        upstream_model: String(o.upstream_model ?? '').trim(),
        enabled: o.enabled !== false,
        source_role: role as SourceRole,
        fallback_priority: pri
      }
    })
  }

  /** catalog.parseTimePricing + validTimePricing, in short: no periods = none; periods sorted by start. */
  function readTimePricing(raw: unknown): CatalogTimePricing | undefined {
    if (raw === undefined || raw === null) return undefined
    if (!isObject(raw) || !Array.isArray(raw.periods)) invalid('prices.time_pricing', 'must be {timezone, weekdays_only, periods}')
    const o = raw as Record<string, unknown>
    const list = o.periods as unknown[]
    if (list.length === 0) return undefined
    const tz = String(o.timezone ?? '').trim()
    if (!tz || tz === 'Local') invalid('prices.time_pricing.timezone', 'an IANA time zone such as Asia/Shanghai')
    const hhmm = /^([01]\d|2[0-3]):[0-5]\d$/
    const minute = (s: string, end: boolean) => (end && s === '00:00' ? 1440 : Number(s.slice(0, 2)) * 60 + Number(s.slice(3)))
    const periods = list.map((x) => {
      const p = isObject(x) ? x : {}
      const start = String(p.start_time ?? '')
      const end = String(p.end_time ?? '')
      const mult = Number(p.multiplier)
      if (!hhmm.test(start) || !hhmm.test(end) || minute(start, false) >= minute(end, true)) invalid('prices.time_pricing.periods', 'times are HH:mm, start before end')
      if (!(mult >= 0.01 && mult <= 10)) invalid('prices.time_pricing.periods', 'a multiplier is 0.01 to 10')
      return { start_time: start, end_time: end, multiplier: mult }
    })
    periods.sort((a, b) => a.start_time.localeCompare(b.start_time))
    for (let i = 1; i < periods.length; i++) {
      if (minute(periods[i].start_time, false) < minute(periods[i - 1].end_time, true)) invalid('prices.time_pricing.periods', 'periods overlap')
    }
    return { timezone: tz, weekdays_only: o.weekdays_only === true, periods }
  }

  function readVersion(b: Record<string, unknown>): Omit<Content, 'sources'> {
    const billing = String(b.billing_mode || 'token') as StoredVersion['billing_mode']
    const type = String(b.model_type || 'chat') as StoredVersion['model_type']
    if (!MODEL_TYPES.includes(type)) invalid('model_type', 'unknown model type')
    const raw = isObject(b.prices) ? b.prices : {}
    // catalog.ParsePrices: an unknown key is refused by name, not dropped.
    for (const k of Object.keys(raw).sort()) if (!PRICE_KEYS.includes(k)) invalid(`prices.${k}`, 'unknown price')
    const prices: CatalogPrices = {}
    for (const k of [...TOKEN_KEYS, 'per_request_price'] as const) {
      if (raw[k] === undefined || raw[k] === null) continue
      if (typeof raw[k] !== 'number') invalid(`prices.${k}`, 'must be a number')
      prices[k] = raw[k] as number
    }
    if (!BILLING_MODES.includes(billing)) invalid('billing_mode', 'must be token, per_request, image or video')
    for (const k of [...TOKEN_KEYS, 'per_request_price'] as const) {
      const v = prices[k]
      if (v === undefined) continue
      const isToken = k !== 'per_request_price'
      if (isToken !== (billing === 'token')) invalid(`prices.${k}`, billing === 'token' ? 'not used in token billing' : 'not used in per-request billing')
      if (!Number.isFinite(v) || v < 0 || v > (isToken ? 0.001 : 1000)) invalid(`prices.${k}`, 'out of range')
    }
    const tp = readTimePricing(raw.time_pricing)
    if (tp) {
      // Upstream refuses time pricing outside token billing (TIME_PRICING_UNSUPPORTED_MODE).
      if (billing !== 'token') invalid('prices.time_pricing', 'token billing only')
      prices.time_pricing = tp
    }
    const cw = Number(b.context_window ?? 0)
    if (!Number.isInteger(cw) || cw < 0 || cw > 100_000_000) invalid('context_window', 'out of range')
    return {
      display_name: String(b.display_name ?? '').trim(),
      vendor: String(b.vendor ?? '').trim(),
      model_type: type,
      context_window: cw,
      description: String(b.description ?? '').trim(),
      billing_mode: billing,
      prices
    }
  }

  function readAccess(v: unknown): StoredModel['access'] {
    const access = String(v || 'all') as StoredModel['access']
    if (access !== 'all' && access !== 'granted') invalid('access', 'must be all or granted')
    return access
  }

  function readHead(b: Record<string, unknown>): { code: string; platform: string } {
    const code = String(b.code ?? '').trim().toLowerCase()
    const platform = String(b.platform ?? '').trim()
    if (!(PLATFORMS as readonly string[]).includes(platform)) invalid('platform', 'unknown platform')
    if (!CODE_RE.test(code)) invalid('code', 'lower-case letters, digits and . _ / - only, at most 128 characters')
    if (platform === 'gemini' && code.includes('/')) invalid('code', 'no / on gemini')
    return { code, platform }
  }

  const codeTaken = (code: string, except = 0) => {
    if (models.some((x) => x.code === code && x.id !== except)) ctx.fail(409, 'GATEX_MODEL_CODE_TAKEN', 'another model already uses this code', { field: 'code' })
    // catalog.codeAliasClash: another model's alias (without case), or exactly one of its own.
    const a = aliases.find((x) => x.alias.toLowerCase() === code && (x.model_id !== except || x.alias === code))
    if (a) ctx.fail(409, 'GATEX_MODEL_CODE_TAKEN', 'another model already uses this code', { field: 'code', conflict_alias: a.alias })
    // catalog.CodeKeyError: another spelling of a code under upstream's pricing key (claude-*: '.' is '-').
    const key = (n: string) => (n.startsWith('claude-') ? n.replace(/\./g, '-') : n)
    const same = models.find((x) => x.id !== except && x.code !== code && key(x.code) === key(code))
    if (same) ctx.fail(409, 'GATEX_MODEL_CODE_TAKEN', 'another model already uses this code', { field: 'code', conflict_code: same.code })
  }

  const aliasFail = (status: number, reason: string, message: string, alias: string, why: string, withName = ''): never =>
    ctx.fail(status, reason, message, { field: 'aliases', reason: why, alias, ...(withName ? { conflict_with: withName } : {}) })
  const aliasInvalid = (alias: string, why: string): never => aliasFail(400, 'GATEX_ALIAS_INVALID', 'invalid alias', alias, why)
  const aliasConflict = (alias: string, why: string, withName: string): never =>
    aliasFail(409, 'GATEX_ALIAS_CONFLICT', 'the alias is already a name of another model, or a variant of one and the two models are not both open', alias, why, withName)

  /** catalog.validAlias + checkAliasName. */
  function checkAlias(name: string, m: StoredModel, self = 0): void {
    if (!ALIAS_RE.test(name)) aliasInvalid(name, 'format')
    if (m.platform === 'gemini' && name.includes('/')) aliasInvalid(name, 'gemini_slash')
    const code = models.find((x) => x.code === name.toLowerCase())
    if (code && code.id !== m.id) aliasConflict(name, 'taken', code.code)
    if (code && code.code === name) aliasConflict(name, 'own_code', code.code)
    const other = aliases.find((x) => x.id !== self && x.alias.toLowerCase() === name.toLowerCase())
    if (other) aliasConflict(name, 'taken', other.alias)
  }

  const targetOf = (id: unknown): StoredModel => models.find((x) => x.id === Number(id)) ?? ctx.fail(400, 'GATEX_ALIAS_TARGET_INVALID', 'an alias must point to an existing standard model', { field: 'model_id' })
  const aliasOf = (c: Req): StoredAlias => {
    const id = Number(/\/catalog\/aliases\/(\d+)/.exec(String(c.url))?.[1])
    return aliases.find((x) => x.id === id) ?? ctx.fail(404, 'GATEX_ALIAS_NOT_FOUND', 'alias not found')
  }
  const checkAliasVersion = (a: StoredAlias, rv: unknown) => {
    if (Number(rv) !== a.row_version) ctx.fail(409, 'GATEX_ALIAS_CHANGED', 'the alias was changed in the meantime; reload and try again')
  }

  /** catalog.publishable: an enabled primary source and the prices upstream bills by. */
  function publishable(v: StoredVersion): void {
    const fail = (field: string, reason: string): never => ctx.fail(400, 'GATEX_MODEL_NOT_PUBLISHABLE', 'the model cannot be published yet', { field, reason })
    if (v.billing_mode === 'token') {
      if (v.prices.input_price === undefined) fail('prices.input_price', 'required to publish')
      if (v.prices.output_price === undefined) fail('prices.output_price', 'required to publish')
    } else if (v.prices.per_request_price === undefined) fail('prices.per_request_price', 'required to publish')
    if (!v.sources.some((s) => s.enabled && (s.source_role || 'primary') === 'primary')) {
      fail('sources', 'an enabled primary source is required to publish')
    }
  }

  /** Applies every queued intent (the whole published state, as Reconcile does). */
  function reconcile(): ReconcileResult {
    const res: ReconcileResult = { changes: [], published: [], delisted: [] }
    for (const m of models) {
      if (m.pending_action === 'publish' && m.pending) {
        m.published = m.pending
        m.status = 'published'
        m.published_at = new Date().toISOString()
        res.published.push(m.id)
        res.changes.push(`route ${m.code} created`)
      } else if (m.pending_action === 'delist') {
        m.status = 'delisted'
        res.delisted.push(m.id)
        res.changes.push(`route ${m.code} deleted`)
      } else {
        continue
      }
      m.pending_action = ''
      m.pending = null
      m.last_publish_error = ''
      touch(m)
    }
    for (const d of gateway.drift) res.changes.push(`${d.kind} ${d.ref} restored`)
    gateway = { ...gateway, drift: [], last_error: '', applied_rev: gateway.desired_rev, last_reconciled_at: new Date().toISOString() }
    return res
  }

  /** The reconciliation behind publish and delist: a failure keeps the intent and answers 502 with the model. */
  function settle(m: StoredModel): CatalogDetail {
    if (failNext) {
      m.last_publish_error = failNext
      gateway.last_error = failNext
      failNext = ''
      ctx.fail(502, 'GATEX_MODEL_PUBLISH_FAILED', 'the public gateway could not be updated; the change is kept and a retry completes it', { model: detail(m) })
    }
    reconcile()
    return detail(m)
  }

  /** The editable draft: in place when not published yet, else a copy of the newest version. */
  function ensureDraft(m: StoredModel): StoredVersion {
    if (m.draft && !m.draft.frozen) return m.draft
    const baseV = (m.draft ?? m.published)!
    m.draft = { ...JSON.parse(JSON.stringify(baseV)), id: ++versionSeq, version_no: baseV.version_no + 1, frozen: false, updated_at: new Date().toISOString() }
    return m.draft!
  }

  return {
    'GET /gatex/admin/catalog/models': (c) => {
      guard(c)
      const p = q(c)
      const search = String(p.search ?? '').trim().toLowerCase()
      const platform = String(p.platform ?? '')
      const status = String(p.status ?? '')
      const kind = String(p.kind ?? '')
      if (status && !['draft', 'published', 'delisted'].includes(status)) invalid('status', 'unknown status')
      if (kind && kind !== 'standard' && kind !== 'alias') invalid('kind', 'must be standard or alias')
      const fits = (m: StoredModel) => (!platform || m.platform === platform) && (!status || m.status === status)
      const standard: CatalogRow[] =
        kind === 'alias'
          ? []
          : models
              .filter(fits)
              .filter((m) => {
                if (!search) return true
                const v = m.published ?? m.draft
                return [m.code, v?.display_name ?? '', v?.vendor ?? ''].some((s) => s.toLowerCase().includes(search))
              })
              .map(listItem)
      const alias: CatalogRow[] =
        kind === 'standard'
          ? []
          : aliases
              .filter((a) => {
                const m = models.find((x) => x.id === a.model_id)!
                return fits(m) && (!search || a.alias.toLowerCase().includes(search) || m.code.includes(search))
              })
              .map(aliasRow)
      const rows = [...standard, ...alias].sort((a, b) => b.updated_at.localeCompare(a.updated_at) || b.id - a.id)
      const page = Math.max(1, Number(p.page) || 1)
      const size = Math.min(100, Math.max(1, Number(p.page_size) || 20))
      return { items: rows.slice((page - 1) * size, page * size), total: rows.length, page, page_size: size, pages: Math.max(1, Math.ceil(rows.length / size)) }
    },
    'POST /gatex/admin/catalog/aliases': (c, body) => {
      guard(c)
      const b = isObject(body) ? body : {}
      const m = targetOf(b.model_id)
      const names: string[] = []
      for (const raw of Array.isArray(b.aliases) ? b.aliases : []) {
        const n = String(raw ?? '').trim()
        if (!n) continue
        if (names.some((x) => x.toLowerCase() === n.toLowerCase())) aliasInvalid(n, 'duplicate')
        names.push(n)
      }
      if (names.length === 0) aliasInvalid('', 'empty')
      if (names.length > 50) aliasInvalid('', 'too_many')
      if (aliases.filter((a) => a.model_id === m.id).length + names.length > 100) aliasInvalid('', 'model_limit')
      for (const n of names) checkAlias(n, m)
      const now = new Date().toISOString()
      const added = names.map((alias) => ({ id: ++nextAliasId, alias, model_id: m.id, row_version: 1, created_at: now, updated_at: now }))
      aliases.push(...added)
      return new MockReply(201, { code: 0, message: 'success', data: added.map(aliasRow) })
    },
    'PUT /gatex/admin/catalog/aliases/:id': (c, body) => {
      guard(c)
      const a = aliasOf(c)
      const b = isObject(body) ? body : {}
      checkAliasVersion(a, b.row_version)
      const m = targetOf(b.model_id)
      if (m.id === a.model_id) return aliasRow(a)
      checkAlias(a.alias, m, a.id)
      a.model_id = m.id
      a.row_version++
      a.updated_at = new Date().toISOString()
      return aliasRow(a)
    },
    'DELETE /gatex/admin/catalog/aliases/:id': (c) => {
      guard(c)
      const a = aliasOf(c)
      checkAliasVersion(a, q(c).row_version)
      aliases = aliases.filter((x) => x.id !== a.id)
      return {}
    },
    'GET /gatex/admin/catalog/models/:id': (c) => {
      guard(c)
      return detail(modelOf(c))
    },
    'POST /gatex/admin/catalog/models': (c, body) => {
      guard(c)
      const b = isObject(body) ? body : {}
      const head = readHead(b)
      const access = readAccess(b.access)
      const v = readVersion(b)
      const sources = readSources(b.sources)
      checkSources(head.platform, sources)
      codeTaken(head.code)
      const now = new Date().toISOString()
      const draft: StoredVersion = { ...v, id: ++versionSeq, version_no: 1, frozen: false, updated_at: now, sources }
      const m: StoredModel = {
        id: ++nextId,
        ...head,
        access,
        status: 'draft',
        row_version: 1,
        last_publish_error: '',
        draft,
        published: null,
        pending_action: '',
        pending: null,
        published_at: null,
        capped_cm: 0,
        qos_mode: 'inherit',
        qos_override_enabled: false,
        fallback_model_ids: [],
        created_at: now,
        updated_at: now
      }
      models.push(m)
      return new MockReply(201, { code: 0, message: 'success', data: detail(m) })
    },
    // Access is not part of the draft (POST .../access); a body that carries it is not refused, it is ignored.
    'PUT /gatex/admin/catalog/models/:id': (c, body) => {
      guard(c)
      const m = modelOf(c)
      const b = isObject(body) ? body : {}
      const head = readHead(b)
      const v = readVersion(b)
      const next = b.sources === undefined ? null : readSources(b.sources)
      if (next) checkSources(head.platform, next, new Set(next.map((s) => s.account_id)))
      checkRowVersion(m, b.row_version)
      const codeChanged = head.code !== m.code || head.platform !== m.platform
      if (m.published && codeChanged) ctx.fail(409, 'GATEX_MODEL_CODE_LOCKED', 'code and platform cannot change after the model was published')
      if (codeChanged) codeTaken(head.code, m.id)
      const cur = (m.draft ?? m.published)!
      const want: Content = { ...v, sources: next ?? cur.sources }
      const contentChanged = !sameContent(cur, want)
      // A save that changes nothing writes nothing (not even the row version).
      if (!codeChanged && !contentChanged) return detail(m)
      // Accounts already on the draft are re-checked only when the platform changes (a vanished one shows as missing).
      checkSources(head.platform, want.sources, head.platform === m.platform ? new Set(cur.sources.map((s) => s.account_id)) : new Set())
      if (contentChanged) {
        const d = ensureDraft(m)
        Object.assign(d, v, { sources: JSON.parse(JSON.stringify(want.sources)), updated_at: new Date().toISOString() })
        collapse(m)
      }
      Object.assign(m, head)
      touch(m)
      return detail(m)
    },
    'POST /gatex/admin/catalog/models/:id/access': (c, body) => {
      guard(c)
      const m = modelOf(c)
      const b = isObject(body) ? body : {}
      const access = readAccess(b.access)
      checkRowVersion(m, b.row_version)
      if (m.access === access) return detail(m)
      m.access = access
      touch(m)
      return detail(m)
    },
    'PATCH /gatex/admin/catalog/models/:id/qos': (c, body) => {
      guard(c)
      const m = modelOf(c)
      const b = isObject(body) ? body : {}
      checkRowVersion(m, b.row_version)
      const capped = Number(b.capped_cm ?? 0)
      if (!Number.isInteger(capped) || capped < 0) invalid('capped_cm', 'must be >= 0')
      const mode = String(b.qos_mode || 'inherit') as ModelQoSMode
      if (!['inherit', 'off', 'shadow', 'enforce'].includes(mode)) invalid('qos_mode', 'must be inherit, off, shadow or enforce')
      m.capped_cm = capped
      m.qos_mode = mode
      m.qos_override_enabled = b.qos_override_enabled === true
      touch(m)
      return detail(m)
    },
    'PUT /gatex/admin/catalog/models/:id/fallback-models': (c, body) => {
      guard(c)
      const m = modelOf(c)
      const b = isObject(body) ? body : {}
      checkRowVersion(m, b.row_version)
      const ids = Array.isArray(b.fallback_model_ids) ? b.fallback_model_ids.map(Number) : []
      const seen = new Set<number>()
      for (const fid of ids) {
        if (!Number.isInteger(fid) || fid <= 0 || fid === m.id || seen.has(fid)) {
          ctx.fail(400, 'GATEX_CATALOG_FALLBACK_TARGET_INVALID', 'invalid cross-model fallback target')
        }
        seen.add(fid)
        const target = models.find((x) => x.id === fid)
        if (!target || target.status !== 'published') {
          ctx.fail(400, 'GATEX_CATALOG_FALLBACK_TARGET_INVALID', 'cross-model fallback target must be published')
        }
      }
      m.fallback_model_ids = ids
      touch(m)
      return detail(m)
    },
    'DELETE /gatex/admin/catalog/models/:id': (c) => {
      guard(c)
      const m = modelOf(c)
      checkRowVersion(m, q(c).row_version)
      const deletable = !m.pending_action && ((m.status === 'draft' && !m.published) || m.status === 'delisted')
      if (!deletable) ctx.fail(409, 'GATEX_MODEL_NOT_DELETABLE', 'only a draft that was never published or a delisted model, with no publication or delist in progress, can be deleted')
      models = models.filter((x) => x.id !== m.id)
      aliases = aliases.filter((x) => x.model_id !== m.id) // its aliases and grants go with it
      grantDropper(m.id)
      return {}
    },
    'POST /gatex/admin/catalog/models/:id/sources': (c, body) => {
      guard(c)
      const m = modelOf(c)
      const b = isObject(body) ? body : {}
      checkRowVersion(m, b.row_version)
      const [s] = readSources([b])
      checkSources(m.platform, [s])
      const current = (m.draft ?? m.published)!
      if (current.sources.some((x) => x.account_id === s.account_id)) ctx.fail(409, 'GATEX_MODEL_SOURCE_EXISTS', 'the account is already a source of this model', { account_id: s.account_id })
      ensureDraft(m).sources.push(s)
      collapse(m)
      touch(m)
      return detail(m)
    },
    'DELETE /gatex/admin/catalog/models/:id/sources/:id': (c) => {
      guard(c)
      const m = modelOf(c)
      checkRowVersion(m, q(c).row_version)
      const accountId = Number(/\/sources\/(\d+)/.exec(String(c.url))?.[1])
      const current = (m.draft ?? m.published)!
      if (!current.sources.some((x) => x.account_id === accountId)) ctx.fail(404, 'GATEX_MODEL_SOURCE_NOT_FOUND', 'source not found', { account_id: accountId })
      const d = ensureDraft(m)
      d.sources = d.sources.filter((x) => x.account_id !== accountId)
      collapse(m)
      touch(m)
      return detail(m)
    },
    'POST /gatex/admin/catalog/models/:id/publish': (c, body) => {
      guard(c)
      const m = modelOf(c)
      checkRowVersion(m, isObject(body) ? body.row_version : undefined)
      const v = (m.draft ?? m.published)!
      publishable(v)
      v.frozen = true
      m.pending_action = 'publish'
      m.pending = v
      m.last_publish_error = ''
      touch(m)
      gateway.desired_rev++
      return settle(m)
    },
    'POST /gatex/admin/catalog/models/:id/delist': (c, body) => {
      guard(c)
      const m = modelOf(c)
      checkRowVersion(m, isObject(body) ? body.row_version : undefined)
      if (m.status === 'published') {
        m.pending_action = 'delist'
      } else if (m.pending_action === 'publish') {
        m.pending_action = '' // a publication that never completed: cancelled
      } else {
        ctx.fail(409, 'GATEX_MODEL_INVALID_STATE', 'this status change is not allowed now')
      }
      m.pending = null
      m.last_publish_error = ''
      touch(m)
      gateway.desired_rev++
      return settle(m)
    },
    'POST /gatex/admin/catalog/reconcile': (c): ReconcileResult => {
      guard(c)
      return reconcile()
    },
    'GET /gatex/admin/catalog/gateway': (c): CatalogGateway => {
      guard(c)
      return { ...JSON.parse(JSON.stringify(gateway)), pending_models: models.filter((x) => x.pending_action).length }
    },
    'GET /gatex/admin/catalog/source-candidates': (c): CatalogCandidate[] => {
      guard(c)
      // One platform at a time (the server reads that platform's accounts only).
      const platform = String(q(c).platform ?? '')
      if (!platform) invalid('platform', 'required')
      if (!(PLATFORMS as readonly string[]).includes(platform)) invalid('platform', 'unknown platform')
      return accounts()
        .filter((a) => a.type === 'apikey' && a.platform === platform)
        .map((a) => {
          const mapping = isObject(a.credentials.model_mapping) ? a.credentials.model_mapping : {}
          const models = Object.entries(mapping)
            .filter(([k]) => k.trim() && !k.includes('*'))
            .map(([k, v]) => ({ name: k, upstream: typeof v === 'string' && v.trim() && !v.includes('*') ? v.trim() : k }))
            .sort((x, y) => x.name.localeCompare(y.name))
          return { account_id: a.id, name: a.name, platform: a.platform, status: a.status, schedulable: a.schedulable, health: healthOf(a.id), models }
        })
        .sort((x, y) => x.name.localeCompare(y.name))
    }
  }
}
