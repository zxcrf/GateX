/**
 * Mock of 智能路由 (`/gatex/admin/auto-router/*`, backend/internal/gatex/httpapi/handlers_auto_router.go
 * and gatex/autorouter/): the business-policy layer with optimistic locking (409 GATEX_CONFIG_VERSION_CONFLICT),
 * the published catalog models with a static protocol hint, and the classifier status.
 */
import type {
  AutoRouterConfig,
  AutoRouterState,
  CatalogModel,
  DiagnoseCost,
  DiagnoseInput,
  DiagnoseResult,
  DryRunInput,
  DryRunResult,
  Profile,
  ShadowModelCount,
  ShadowSample,
  ShadowStats,
  Tier
} from '../autoRouter'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface AutoRouterCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string, data?: unknown) => never
  reply: (status: number, data: unknown) => unknown
}

const defaultProfiles = (): Profile[] => [
  {
    id: 'auto',
    model_name: 'auto',
    label: '自动',
    description: '按请求复杂度在 eco / balanced / quality 之间动态选择',
    builtin: true,
    enabled: true,
    routing_mode: 'dynamic',
    bias: '',
    min_tier: 'eco',
    max_tier: 'quality',
    fixed_tier: '',
    sticky: true,
    tool_error_upgrade: true,
    tier_overrides: {},
    mode: '',
    shadow_fallback_models: [],
    canary_group_ids: [],
    allowed_group_ids: []
  },
  {
    id: 'eco',
    model_name: 'auto:eco',
    label: '经济',
    description: '固定使用 eco 档位',
    builtin: false,
    enabled: true,
    routing_mode: 'fixed',
    bias: '',
    min_tier: '',
    max_tier: '',
    fixed_tier: 'eco',
    sticky: false,
    tool_error_upgrade: false,
    tier_overrides: {},
    mode: '',
    shadow_fallback_models: [],
    canary_group_ids: [],
    allowed_group_ids: []
  },
  {
    id: 'balanced',
    model_name: 'auto:balanced',
    label: '均衡',
    description: '固定使用 balanced 档位',
    builtin: false,
    enabled: true,
    routing_mode: 'fixed',
    bias: '',
    min_tier: '',
    max_tier: '',
    fixed_tier: 'balanced',
    sticky: false,
    tool_error_upgrade: false,
    tier_overrides: {},
    mode: '',
    shadow_fallback_models: [],
    canary_group_ids: [],
    allowed_group_ids: []
  },
  {
    id: 'quality',
    model_name: 'auto:quality',
    label: '高质量',
    description: '固定使用 quality 档位',
    builtin: false,
    enabled: true,
    routing_mode: 'fixed',
    bias: '',
    min_tier: '',
    max_tier: '',
    fixed_tier: 'quality',
    sticky: false,
    tool_error_upgrade: false,
    tier_overrides: {},
    mode: '',
    shadow_fallback_models: [],
    canary_group_ids: [],
    allowed_group_ids: []
  }
]

const seedConfig = (): AutoRouterConfig => ({
  mode: 'active',
  shadow_fallback_models: [],
  expose_in_models_list: true,
  allow_tier_fallback: true,
  explicit_tier_fallback: false,
  bias: 'balanced',
  tool_floor: 'balanced',
  tool_error_upgrade: true,
  session_ttl_sec: 1800,
  decision_service_url: 'http://decision-service:8000',
  decision_timeout_ms: 250,
  tier_pools: {
    eco: ['gpt-4o-mini', 'claude-haiku-4-5'],
    balanced: ['gpt-4o', 'claude-sonnet-4-5'],
    quality: ['claude-opus-4-1']
  },
  profiles: defaultProfiles()
})

const seedCatalog = (): CatalogModel[] => [
  { code: 'gpt-4o-mini', platform: 'openai', display_name: 'GPT-4o mini', supported_protocols: ['chat', 'responses'], price: { input_price: 0.15, output_price: 0.6 } },
  { code: 'gpt-4o', platform: 'openai', display_name: 'GPT-4o', supported_protocols: ['chat', 'responses'], price: { input_price: 2.5, output_price: 10 } },
  { code: 'claude-haiku-4-5', platform: 'anthropic', display_name: 'Claude Haiku 4.5', supported_protocols: ['chat', 'messages'], price: { input_price: 1, output_price: 5 } },
  { code: 'claude-sonnet-4-5', platform: 'anthropic', display_name: 'Claude Sonnet 4.5', supported_protocols: ['chat', 'messages'], price: { input_price: 3, output_price: 15 } },
  { code: 'claude-opus-4-1', platform: 'anthropic', display_name: 'Claude Opus 4.1', supported_protocols: ['chat', 'messages'], price: { input_price: 15, output_price: 75 } }
]

let catalog: CatalogModel[] = seedCatalog()

let config: AutoRouterConfig = seedConfig()
let version = 2
let source: AutoRouterState['source'] = 'db'
let warnings: string[] = []
let classifier: AutoRouterState['classifier_health'] = { status: 'healthy', latency_ms: 12.4, checked_at: new Date().toISOString() }
let shadowSamples: ShadowSample[] = seedShadowSamples()
let shadowStartedAt = '2026-12-20T02:15:00Z'

function seedShadowSamples(): ShadowSample[] {
  return [
  {
    timestamp: '2026-12-20T07:11:42Z',
    request_id: 'req_9f2a1c',
    profile: 'auto:coding',
    requested_model: 'auto:coding',
    tier: 'balanced',
    suggested_model: 'claude-sonnet-4',
    actual_model: 'gpt-4o',
    reason: 'heuristic:medium',
    degraded_reason: '',
    latency_ms: 2
  },
  {
    timestamp: '2026-12-20T07:10:15Z',
    request_id: 'req_7c1b2d',
    profile: 'auto:coding',
    requested_model: 'auto:coding',
    tier: 'eco',
    suggested_model: 'gpt-4o-mini',
    actual_model: 'gpt-4o',
    reason: 'heuristic:simple',
    degraded_reason: '',
    latency_ms: 1.5
  },
  {
    timestamp: '2026-12-20T07:09:03Z',
    request_id: 'req_5a8e0f',
    profile: 'auto:eco',
    requested_model: 'auto:eco',
    tier: 'eco',
    suggested_model: 'gpt-4o-mini',
    actual_model: 'gpt-4o',
    reason: 'explicit_tier',
    degraded_reason: 'classifier_timeout',
    latency_ms: 3
  },
  {
    timestamp: '2026-12-20T07:08:20Z',
    request_id: 'req_3d4c5e',
    profile: 'auto:coding',
    requested_model: 'auto:coding',
    tier: 'quality',
    suggested_model: 'claude-opus-4-1',
    actual_model: 'gpt-4o',
    reason: 'heuristic:long,code',
    degraded_reason: '',
    latency_ms: 2.5
    }
  ]
}

export function resetAutoRouterData(): void {
  catalog = seedCatalog()
  config = seedConfig()
  version = 2
  source = 'db'
  warnings = []
  classifier = { status: 'healthy', latency_ms: 12.4, checked_at: new Date().toISOString() }
  shadowSamples = seedShadowSamples()
  shadowStartedAt = '2026-12-20T02:15:00Z'
}

/** Test hooks: drive the state the page reads. */
export function setMockAutoRouterState(patch: Partial<Pick<AutoRouterState, 'source' | 'warnings' | 'classifier_health'>>): void {
  if (patch.source !== undefined) source = patch.source
  if (patch.warnings !== undefined) warnings = [...patch.warnings]
  if (patch.classifier_health !== undefined) classifier = { ...patch.classifier_health }
}

export function setMockAutoRouterCatalog(models: CatalogModel[]): void {
  catalog = clone(models)
}

export function setMockAutoRouterShadowSamples(samples: ShadowSample[]): void {
  shadowSamples = samples.map((s) => ({ ...s }))
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T
const codesOf = (codes: string[] | null | undefined): string[] =>
  Array.isArray(codes) ? codes.map((c) => String(c ?? '').trim()).filter(Boolean) : []
const isAutoCode = (code: string): boolean => code === 'auto' || code.startsWith('auto:')

export function autoRouterRoutes(ctx: AutoRouterCtx): Record<string, Handler> {
  const guard = (c: Req): void => {
    if (!ctx.platform(c)) ctx.fail(403, 'GATEX_FORBIDDEN', 'platform administrator only')
  }
  const invalid = (field: string, reason: string): never =>
    ctx.fail(400, 'GATEX_INVALID_REQUEST', `${field}: ${reason}`)

  const validate = (raw: unknown): AutoRouterConfig => {
    if (!isObject(raw)) invalid('config', 'must be an object')
    const c = raw as unknown as AutoRouterConfig
    if (!['off', 'shadow', 'active'].includes(c.mode)) invalid('config.mode', 'illegal mode')
    // Shadow mode may leave the fallback lists empty: the router then falls back to the tier baseline pool.
    for (const code of codesOf(c.shadow_fallback_models)) {
      if (isAutoCode(code)) invalid('config.shadow_fallback_models', 'fallback must not be an auto model')
    }
    if (!Array.isArray(c.profiles) || c.profiles.length === 0) invalid('config.profiles', 'at least one profile is required')
    if (!c.profiles.some((p) => p.model_name === 'auto')) invalid('config.profiles', 'must contain the builtin auto profile')
    if (c.profiles.length > 32) invalid('config.profiles', 'at most 32 profiles')
    const ids = new Set<string>()
    const names = new Set<string>()
    for (const p of c.profiles) {
      if (!p.id || ids.has(p.id)) invalid('config.profiles', 'duplicate profile id')
      ids.add(p.id)
      if (!p.model_name || names.has(p.model_name)) invalid('config.profiles', 'duplicate profile model_name')
      names.add(p.model_name)
      if (p.model_name === 'auto' && (!p.builtin || !p.enabled || p.routing_mode !== 'dynamic')) {
        invalid('config.profiles', 'auto must be builtin, enabled and dynamic')
      }
      if (p.routing_mode === 'dynamic' && p.min_tier && p.max_tier) {
        const rank: Record<string, number> = { eco: 0, balanced: 1, quality: 2 }
        if ((rank[p.min_tier] ?? 0) > (rank[p.max_tier] ?? 0)) invalid('config.profiles', 'min_tier > max_tier')
      }
      if (p.mode && p.mode !== 'shadow' && p.mode !== 'active') invalid('config.profiles', 'illegal profile mode')
      for (const code of codesOf(p.shadow_fallback_models)) {
        if (isAutoCode(code)) invalid('config.profiles', 'fallback must not be an auto model')
      }
    }
    for (const tier of ['eco', 'balanced', 'quality'] as Tier[]) {
      const pool = c.tier_pools?.[tier] ?? []
      if (pool.length > 32) invalid(`config.tier_pools.${tier}`, 'at most 32 models')
    }
    return clone(c)
  }

  return {
    'GET /gatex/admin/auto-router/config': (c) => {
      guard(c)
      return {
        config: clone(config),
        source,
        version,
        warnings: [...warnings],
        classifier_health: { ...classifier }
      }
    },

    'PUT /gatex/admin/auto-router/config': (c, body) => {
      guard(c)
      const b = isObject(body) ? body : {}
      const expected = Number(b.expected_version ?? 0)
      if (expected !== version) {
        ctx.fail(409, 'GATEX_CONFIG_VERSION_CONFLICT', 'the configuration was changed in the meantime; reload and try again')
      }
      const next = validate(b.config)
      config = next
      version += 1
      source = 'db'
      warnings = []
      return { config: clone(config), version, applied: true, warnings: [] }
    },

    'GET /gatex/admin/auto-router/catalog-models': (c) => {
      guard(c)
      return { models: clone(catalog) }
    },

    'POST /gatex/admin/auto-router/dry-run': (c, body) => {
      guard(c)
      return dryRun(body, ctx.fail)
    },

    'POST /gatex/admin/auto-router/diagnose': (c, body) => {
      guard(c)
      return diagnose(body, ctx.fail)
    },

    'GET /gatex/admin/auto-router/shadow-stats': (c) => {
      guard(c)
      const params = isObject(c.params) ? c.params : {}
      const profile = String(params.profile ?? '').trim()
      let limit = 20
      if (params.limit !== undefined) {
        const raw = String(params.limit).trim()
        if (!/^-?\d+$/.test(raw)) invalid('limit', 'must be an integer')
        limit = Number(raw)
      }
      if (limit <= 0) limit = 20
      if (limit > 100) limit = 100
      return shadowStats(profile, limit)
    },

    'POST /gatex/admin/auto-router/shadow-stats/reset': (c, body) => {
      guard(c)
      const profile = isObject(body) ? String(body.profile ?? '').trim() : ''
      resetShadow(profile)
      return { ok: true, reset_at: new Date().toISOString() }
    },

    'POST /gatex/admin/auto-router/test-classifier': (c, body) => {
      guard(c)
      const b = isObject(body) ? body : {}
      const raw = String(b.url ?? '').trim()
      if (!/^https?:\/\/[^/\s]+/i.test(raw)) invalid('url', 'url must be an http or https address')
      const timeoutMs = Number(b.timeout_ms ?? 1000)
      if (!Number.isFinite(timeoutMs) || timeoutMs < 50 || timeoutMs > 2000) {
        invalid('timeout_ms', 'timeout_ms must be within [50, 2000]')
      }
      if (/fail|unreachable/i.test(raw)) {
        return { ok: false, latency_ms: 12, error: 'connection refused' }
      }
      return { ok: true, status: 'ok', backend: 'onnxruntime', model: 'mock-classifier', latency_ms: 14 }
    }
  }
}

/**
 * The backend's pool warnings for the simulated config (warnings.go). Like the
 * backend, `pool_missing_anthropic` is only produced when the catalog actually
 * carries a messages (Anthropic) model: it is noise for an OpenAI-only deployment.
 */
function dryRunPoolWarnings(cfg: AutoRouterConfig): string[] {
  const out: string[] = []
  const catalogHasMessages = catalog.some(
    (m) => m.platform === 'anthropic' || (m.supported_protocols ?? []).includes('messages')
  )
  for (const tier of ['eco', 'balanced', 'quality'] as Tier[]) {
    const pool = cfg.tier_pools?.[tier] ?? []
    if (!pool.length) {
      out.push(`pool_empty:${tier}`)
      continue
    }
    if (!catalogHasMessages) continue
    const hasAnthropic = pool.some((code) => catalog.find((m) => m.code === code)?.platform === 'anthropic')
    if (!hasAnthropic) out.push(`pool_missing_anthropic:${tier}`)
  }
  return out
}

/** Tier of a pool index: a stable, deterministic stand-in for the real classifier. */
const TIER_OF_MODEL: Record<string, Tier> = {
  'gpt-4o-mini': 'eco',
  'claude-haiku-4-5': 'eco',
  'gpt-4o': 'balanced',
  'claude-sonnet-4-5': 'balanced',
  'claude-opus-4-1': 'quality'
}

/** The fallback order of a shadow entry: its own list first, then the global one, auto aliases dropped. */
function effectiveFallbackList(cfg: AutoRouterConfig, profile?: Profile): string[] {
  const out: string[] = []
  for (const code of [...codesOf(profile?.shadow_fallback_models), ...codesOf(cfg.shadow_fallback_models)]) {
    if (isAutoCode(code) || out.includes(code)) continue
    out.push(code)
  }
  return out
}

/**
 * A deterministic simulation shaped like the backend's three steps: the pool of
 * the requested tier is evaluated against the group allowlist and the endpoint,
 * so the page renders the same reject reasons the gateway produces.
 */
function dryRun(body: unknown, fail: AutoRouterCtx['fail']): DryRunResult {
  const b = isObject(body) ? (body as unknown as DryRunInput) : ({} as DryRunInput)
  const model = String(b.model ?? '').trim()
  const endpoint = String(b.endpoint ?? 'chat')
  if (!model || !model.startsWith('auto')) fail(400, 'GATEX_INVALID_REQUEST', 'model must be in the auto namespace')
  if (!Number(b.group_id) || Number(b.group_id) <= 0) fail(400, 'GATEX_INVALID_REQUEST', 'group_id is required')
  if (!['chat', 'messages', 'responses'].includes(endpoint)) fail(400, 'GATEX_INVALID_REQUEST', 'endpoint is illegal')
  if (new TextEncoder().encode(String(b.prompt ?? '')).length > 12 * 1024) {
    fail(400, 'GATEX_INVALID_REQUEST', 'prompt is too large')
  }

  // A draft replaces the saved business-policy layer for this simulation only.
  const cfg = isObject(b.draft_config) ? (b.draft_config as unknown as AutoRouterConfig) : config
  const usedDraft = isObject(b.draft_config)
  const mode = String(b.mode_override || cfg.mode || 'active')
  const tier: Tier = model === 'auto' ? 'balanced' : ((String(model).split(':')[1] as Tier) || 'balanced')
  const pool = cfg.tier_pools?.[tier] ?? []
  const profile = (cfg.profiles ?? []).find((p) => p.model_name === model)
  // The entry's own mode overrides the global one; the global off is the master gate.
  const profileMode = profile?.mode === 'shadow' || profile?.mode === 'active' ? profile.mode : ''
  const effectiveMode = mode === 'off' ? 'off' : profileMode || mode

  const evaluated = pool.map((code, index) => {
    const platform = catalog.find((m) => m.code === code)?.platform ?? ''
    // /v1/messages only routes to Anthropic; a chat endpoint takes everything.
    const allowed = endpoint === 'messages' ? platform === 'anthropic' : true
    return {
      code,
      tiers: [TIER_OF_MODEL[code] ?? tier],
      priority: index + 1,
      source: 'global',
      allowed,
      reason: (allowed ? 'ok' : 'endpoint_incompatible') as DryRunResult['steps']['step2'][number]['reason']
    }
  })
  // The router walks the pool in order: the first allowed candidate wins and is flagged selected.
  const selected = evaluated.find((c) => c.allowed)?.code ?? ''
  const step2 = evaluated.map((c) => ({ ...c, selected: c.code === selected }))
  const fallbacks = effectiveFallbackList(cfg, profile)
  const tierPath = profile && profile.routing_mode === 'fixed' ? 'fixed_profile' : 'heuristic'
  const tierReason = profile && profile.routing_mode === 'fixed' ? 'fixed_profile' : 'heuristic:simple'

  const result: DryRunResult = {
    mode: config.mode,
    simulated_mode: mode as DryRunResult['simulated_mode'],
    generation: `mock-${version}`,
    draft: usedDraft,
    public_group_projected: !!b.user_id && Number(b.user_id) > 0,
    steps: {
      step1: {
        path: effectiveMode === 'shadow' ? 'shadow' : tierPath,
        reason: effectiveMode === 'shadow' ? 'shadow' : tierReason,
        shadow_path: effectiveMode === 'shadow' ? tierPath : undefined,
        shadow_reason: effectiveMode === 'shadow' ? tierReason : undefined,
        tier,
        scores: { eco: 0.2, balanced: 0.6, quality: 0.2 },
        latency_ms: 1.5
      },
      step2,
      step3: {
        profile: profile?.model_name,
        selected_model: effectiveMode === 'off' ? '' : selected,
        tier,
        reason: effectiveMode === 'off' ? 'passthrough' : selected ? 'ok' : 'no_candidate'
      }
    },
    warnings: dryRunPoolWarnings(cfg)
  }
  if (effectiveMode === 'shadow') {
    // An empty list is valid now: the router falls back to the tier baseline pool.
    const fallback = fallbacks[0] ?? ''
    result.steps.step3.shadow = {
      active: true,
      shadow_selected: selected,
      shadow_fallback_model: fallback,
      fallback_allowed: true,
      fallback_reason: 'ok'
    }
    result.steps.step3.selected_model = fallback
    // Like the gateway: SelectedModel is the real forward (the fallback) and the rules' pick rides in
    // shadow_selected, so Step 2's `selected` flag marks the fallback row, not the suggestion.
    result.steps.step2 = result.steps.step2.map((c) => ({ ...c, selected: !!fallback && c.code === fallback }))
  }
  return result
}

/** The 12 built-in diagnose scenarios (autorouter/diagnose.go): a fixed, deterministic set. */
const DIAGNOSE_SCENARIOS = [
  '简单问候',
  '20 工具调用',
  '中英翻译',
  '长文摘要',
  'JSON 抽取',
  '知识问答',
  '代码实现',
  '堆栈调试',
  '架构设计',
  '32K 长上下文',
  '图片理解',
  '显式推理'
] as const

const DIAGNOSE_PROTOCOLS = ['chat', 'responses', 'messages'] as const

/** Token shape of one simulated call, only used to make the cost estimate non-trivial. */
const DIAGNOSE_TOKENS = { input: 1200, output: 400 } as const

/**
 * A deterministic stand-in for the backend's 12 scenarios × 3 protocols matrix:
 * every scenario walks one tier pool through the same endpoint compatibility the
 * gateway applies, so the page renders the same risk cells.
 */
function diagnose(body: unknown, fail: AutoRouterCtx['fail']): DiagnoseResult {
  const b = isObject(body) ? (body as unknown as DiagnoseInput) : ({} as DiagnoseInput)
  if (!Number(b.group_id) || Number(b.group_id) <= 0) fail(400, 'GATEX_INVALID_REQUEST', 'group_id is required')
  // A draft replaces the saved business-policy layer for this diagnostic only.
  const cfg = isObject(b.draft_config) ? (b.draft_config as unknown as AutoRouterConfig) : config
  const usedDraft = isObject(b.draft_config)
  const tiers: Tier[] = ['eco', 'balanced', 'quality']

  const matrix = DIAGNOSE_SCENARIOS.map((label, i) => {
    const tier = tiers[i % tiers.length]
    const pool = cfg.tier_pools?.[tier] ?? []
    const cells = DIAGNOSE_PROTOCOLS.map((protocol) => {
      // /v1/messages only routes to Anthropic; a chat endpoint takes everything.
      const usable = pool.filter((code) => protocol !== 'messages' || catalog.find((m) => m.code === code)?.platform === 'anthropic')
      const picked = usable[0] ?? ''
      return {
        protocol,
        tier,
        selected_model: picked || undefined,
        status: picked ? 'ok' : 'no_candidate',
        latency_ms: 2 + i
      }
    })
    return { key: `scenario_${i + 1}`, label, cells }
  })

  const tierCounts = { eco: 0, balanced: 0, quality: 0, none: 0 }
  let risk = 0
  const calls = matrix.flatMap((s) => s.cells)
  for (const cell of calls) {
    if (!cell.selected_model) tierCounts.none++
    else tierCounts[cell.tier ?? 'balanced']++
    if (cell.status !== 'ok') risk++
  }

  const cost = estimateCost(calls, cfg)
  const recommendations: string[] = []
  if (risk > 0) recommendations.push('存在无可用候选的格子，请检查对应档位候选池与分组授权（含 /v1/messages）')
  if (cost.price_incomplete) recommendations.push('部分模型缺少定价，成本估算仅覆盖已定价样本')

  return {
    mode: cfg.mode,
    simulated_mode: cfg.mode,
    generation: `mock-${version}`,
    draft: usedDraft,
    model: String(b.model ?? 'auto'),
    protocols: [...DIAGNOSE_PROTOCOLS],
    matrix,
    summary: {
      scenarios: matrix.length,
      calls: calls.length,
      risk_count: risk,
      tier_counts: tierCounts,
      cost
    },
    recommendations,
    warnings: dryRunPoolWarnings(cfg)
  }
}

/**
 * Cost of the diagnosed calls from the catalog prices. An unpriced model makes the
 * estimate incomplete; the baseline is the same calls all served by the quality pool.
 */
function estimateCost(calls: Array<{ tier?: Tier; selected_model?: string }>, cfg: AutoRouterConfig): DiagnoseCost {
  const priceOf = (code: string): { input: number; output: number } | null => {
    const price = catalog.find((m) => m.code === code)?.price
    if (!price || typeof price.input_price !== 'number' || typeof price.output_price !== 'number') return null
    return { input: price.input_price, output: price.output_price }
  }
  const costOf = (code: string): number | null => {
    const price = priceOf(code)
    if (!price) return null
    return (price.input * DIAGNOSE_TOKENS.input + price.output * DIAGNOSE_TOKENS.output) / 1e6
  }
  const baselineModel = (cfg.tier_pools?.quality ?? [])[0] ?? ''
  const baselineUnit = baselineModel ? costOf(baselineModel) : null

  let estimated = 0
  let baseline = 0
  let priced = 0
  let unpriced = 0
  for (const cell of calls) {
    const unit = cell.selected_model ? costOf(cell.selected_model) : null
    if (unit === null) {
      unpriced++
      continue
    }
    priced++
    estimated += unit
    baseline += baselineUnit ?? unit
  }
  const round = (n: number): number => Math.round(n * 1e4) / 1e4
  return {
    price_incomplete: unpriced > 0,
    priced_calls: priced,
    unpriced_calls: unpriced,
    estimated_cost: round(estimated),
    baseline_cost: round(baseline),
    saving_ratio: baseline > 0 ? Math.round((1 - estimated / baseline) * 1e3) / 1e3 : 0
  }
}

/** The in-memory shadow observation answer, shaped like the backend's ShadowStats. */
function shadowStats(profile: string, limit: number): ShadowStats {
  const sorted = [...shadowSamples].sort((a, b) => new Date(a.timestamp).getTime() - new Date(b.timestamp).getTime())
  const scoped = profile ? sorted.filter((s) => s.profile === profile) : sorted
  const total = scoped.length
  const tierCounts: Record<string, number> = { eco: 0, balanced: 0, quality: 0 }
  const suggested = new Map<string, number>()
  const fallback = new Map<string, number>()
  let degraded = 0
  let latencySum = 0
  for (const s of scoped) {
    tierCounts[s.tier] = (tierCounts[s.tier] ?? 0) + 1
    if (s.suggested_model) suggested.set(s.suggested_model, (suggested.get(s.suggested_model) ?? 0) + 1)
    if (s.actual_model) fallback.set(s.actual_model, (fallback.get(s.actual_model) ?? 0) + 1)
    if (s.degraded_reason) degraded++
    latencySum += s.latency_ms
  }

  const profiles = new Map<string, { total: number; degraded: number; tierCounts: Record<string, number>; lastSeen: string }>()
  for (const s of sorted) {
    let p = profiles.get(s.profile)
    if (!p) {
      p = { total: 0, degraded: 0, tierCounts: { eco: 0, balanced: 0, quality: 0 }, lastSeen: '' }
      profiles.set(s.profile, p)
    }
    p.total++
    if (s.degraded_reason) p.degraded++
    p.tierCounts[s.tier] = (p.tierCounts[s.tier] ?? 0) + 1
    p.lastSeen = s.timestamp
  }

  return {
    scope: 'instance_memory',
    capacity: 500,
    started_at: shadowStartedAt,
    summary: {
      total,
      buffered: total,
      avg_latency_ms: total ? Math.round((latencySum / total) * 10) / 10 : 0,
      degraded_count: degraded,
      last_seen_at: scoped.length ? scoped[scoped.length - 1].timestamp : '',
      tier_counts: tierCounts,
      suggested_models: sortedCounts(suggested),
      fallback_models: sortedCounts(fallback)
    },
    profiles: [...profiles.entries()]
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([name, p]) => ({
        profile: name,
        total: p.total,
        degraded_count: p.degraded,
        tier_counts: p.tierCounts,
        last_seen_at: p.lastSeen
      })),
    recent: [...scoped].sort((a, b) => new Date(b.timestamp).getTime() - new Date(a.timestamp).getTime()).slice(0, limit)
  }
}

function sortedCounts(counts: Map<string, number>): ShadowModelCount[] {
  return [...counts.entries()]
    .map(([model, count]) => ({ model, count }))
    .sort((a, b) => (b.count !== a.count ? b.count - a.count : a.model.localeCompare(b.model)))
}

function resetShadow(profile: string): void {
  if (profile) {
    shadowSamples = shadowSamples.filter((s) => s.profile !== profile)
    return
  }
  shadowSamples = []
  shadowStartedAt = new Date().toISOString()
}
