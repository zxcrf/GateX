/**
 * Mock of 智能路由 (`/gatex/admin/auto-router/*`, backend/internal/gatex/httpapi/handlers_auto_router.go
 * and gatex/autorouter/): the business-policy layer with optimistic locking (409 GATEX_CONFIG_VERSION_CONFLICT),
 * the published catalog models with a static protocol hint, and the classifier/sandbox status.
 */
import type { AutoRouterConfig, AutoRouterState, CatalogModel, DryRunInput, DryRunResult, Profile, Tier } from '../autoRouter'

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
    id: 'default',
    model_name: 'auto',
    label: '自动',
    description: '按请求复杂度在 eco / balanced / quality 之间动态选择',
    builtin: true,
    enabled: true,
    routing_mode: 'dynamic',
    bias: 'balanced',
    min_tier: 'eco',
    max_tier: 'quality',
    fixed_tier: '',
    sticky: true,
    tool_error_upgrade: true,
    tier_overrides: {},
    mode: '',
    shadow_fallback_model: ''
  },
  {
    id: 'preset-eco',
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
    shadow_fallback_model: ''
  },
  {
    id: 'preset-balanced',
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
    shadow_fallback_model: ''
  },
  {
    id: 'preset-quality',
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
    shadow_fallback_model: ''
  }
]

const seedConfig = (): AutoRouterConfig => ({
  mode: 'active',
  shadow_fallback_model: null,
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
let sandbox: AutoRouterState['sandbox_agent'] = { enabled: false, reason: 'disabled' }

export function resetAutoRouterData(): void {
  catalog = seedCatalog()
  config = seedConfig()
  version = 2
  source = 'db'
  warnings = []
  classifier = { status: 'healthy', latency_ms: 12.4, checked_at: new Date().toISOString() }
  sandbox = { enabled: false, reason: 'disabled' }
}

/** Test hooks: drive the state the page reads. */
export function setMockAutoRouterState(patch: Partial<Pick<AutoRouterState, 'source' | 'warnings' | 'classifier_health' | 'sandbox_agent'>>): void {
  if (patch.source !== undefined) source = patch.source
  if (patch.warnings !== undefined) warnings = [...patch.warnings]
  if (patch.classifier_health !== undefined) classifier = { ...patch.classifier_health }
  if (patch.sandbox_agent !== undefined) sandbox = { ...patch.sandbox_agent }
}

export function setMockAutoRouterCatalog(models: CatalogModel[]): void {
  catalog = clone(models)
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T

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
    if (c.mode === 'shadow' && !String(c.shadow_fallback_model ?? '').trim()) {
      invalid('config.shadow_fallback_model', 'shadow mode requires shadow_fallback_model')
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
      const ownFb = String(p.shadow_fallback_model ?? '').trim()
      if (ownFb && (ownFb === 'auto' || ownFb.startsWith('auto:'))) {
        invalid('config.profiles', 'shadow_fallback_model must not be an auto model')
      }
      if (p.enabled && p.mode === 'shadow') {
        const globalFb = String(c.shadow_fallback_model ?? '').trim()
        if (!ownFb && !globalFb) invalid('config.profiles', 'shadow mode requires shadow_fallback_model')
        if (globalFb && (globalFb === 'auto' || globalFb.startsWith('auto:'))) {
          invalid('config.profiles', 'shadow_fallback_model must not be an auto model')
        }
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
        classifier_health: { ...classifier },
        sandbox_agent: { ...sandbox }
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
    }
  }
}

/** The backend's pool warnings for the simulated config (warnings.go). */
function dryRunPoolWarnings(cfg: AutoRouterConfig): string[] {
  const out: string[] = []
  for (const tier of ['eco', 'balanced', 'quality'] as Tier[]) {
    const pool = cfg.tier_pools?.[tier] ?? []
    if (!pool.length) {
      out.push(`pool_empty:${tier}`)
      continue
    }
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

  const evaluated = pool.map((code) => {
    const platform = catalog.find((m) => m.code === code)?.platform ?? ''
    // /v1/messages only routes to Anthropic; a chat endpoint takes everything.
    const allowed = endpoint === 'messages' ? platform === 'anthropic' : true
    return {
      code,
      tiers: [TIER_OF_MODEL[code] ?? tier],
      allowed,
      reason: (allowed ? 'ok' : 'endpoint_incompatible') as DryRunResult['steps']['step2'][number]['reason']
    }
  })
  // The router walks the pool in order; the response lists candidates by code like the backend.
  const selected = evaluated.find((c) => c.allowed)?.code ?? ''
  const step2 = [...evaluated].sort((a, b) => a.code.localeCompare(b.code))

  const result: DryRunResult = {
    mode: config.mode,
    simulated_mode: mode as DryRunResult['simulated_mode'],
    generation: `mock-${version}`,
    draft: usedDraft,
    public_group_projected: !!b.user_id && Number(b.user_id) > 0,
    steps: {
      step1: {
        path: profile && profile.routing_mode === 'fixed' ? 'fixed_profile' : 'heuristic',
        reason: profile && profile.routing_mode === 'fixed' ? 'fixed_profile' : 'heuristic:simple',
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
    const fallback = String(profile?.shadow_fallback_model ?? '').trim() || String(cfg.shadow_fallback_model ?? '').trim()
    result.steps.step3.shadow = {
      active: true,
      shadow_selected: selected,
      shadow_fallback_model: fallback,
      fallback_allowed: !!fallback,
      fallback_reason: fallback ? 'ok' : 'not_in_allowlist'
    }
    result.steps.step3.selected_model = fallback
  }
  return result
}
