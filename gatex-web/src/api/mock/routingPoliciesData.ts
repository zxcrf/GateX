/**
 * Mock of 调度策略 (`/gatex/admin/routing-policies*`, backend/internal/gatex/httpapi/handlers_routing.go
 * and gatex/routing/): 4 built-in templates, CRUD, enable/disable with reference protection
 * (409 GATEX_ROUTING_POLICY_IN_USE), default switch, and builtin immutability.
 */
import {
  ROUTING_POLICY_CODE_RE,
  ROUTING_POLICY_LIMITS,
  SELECTION_MODES,
  VIP_FAST_TIER_ACTIONS,
  type RoutingPolicy,
  type RoutingPolicyRef,
  type RoutingStrategyParams,
  type SelectionMode,
  type VIPFastTierAction
} from '../routingPolicies'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface RoutingPoliciesCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string, data?: unknown) => never
  reply: (status: number, data: unknown) => unknown
}

const DEFAULT_PARAMS: Required<Omit<RoutingStrategyParams, 'vip_cross_priority'>> & { vip_cross_priority?: boolean } = {
  tie_epsilon_ratio: 0.15,
  weight_affinity_tolerance: 10,
  stale_probe_sec: 300,
  vip_fast_tier_action: 'prefer_only'
}

const ago = (days: number): string => new Date(Date.now() - days * 86400_000).toISOString()

function seedPolicies(): RoutingPolicy[] {
  return [
    {
      id: 1,
      code: 'default-affinity',
      name: '全局默认策略（Default · 保持亲和）',
      description: '按优先级分层，同层保持会话缓存亲和并按负载率均衡，满载自动软漂移',
      selection_mode: 'default',
      strategy_params: { ...DEFAULT_PARAMS },
      ttft_p99_fallback_enabled: false,
      model_fallback_enabled: true,
      vip_fast_tier_enabled: false,
      sensitive_hard_filter_enabled: false,
      enabled: true,
      is_default: true,
      is_builtin: true,
      refs: [],
      created_at: ago(10),
      updated_at: ago(10)
    },
    {
      id: 2,
      code: 'fast-ttft',
      name: '极速低延迟策略（TTFT 优先）',
      description: '按优先级分层，同层优先选择首字延迟（TTFT）最低的健康节点，适合实时交互',
      selection_mode: 'ttft',
      strategy_params: { ...DEFAULT_PARAMS },
      ttft_p99_fallback_enabled: true,
      model_fallback_enabled: true,
      vip_fast_tier_enabled: false,
      sensitive_hard_filter_enabled: false,
      enabled: true,
      is_default: false,
      is_builtin: true,
      refs: [],
      created_at: ago(10),
      updated_at: ago(10)
    },
    {
      id: 3,
      code: 'throughput-tpot',
      name: '批量高吞吐策略（TPOT 优先）',
      description: '按优先级分层，同层优先选择单 Token 生成耗时（TPOT）最低的节点，适合批量任务',
      selection_mode: 'tpot',
      strategy_params: { ...DEFAULT_PARAMS },
      ttft_p99_fallback_enabled: false,
      model_fallback_enabled: true,
      vip_fast_tier_enabled: false,
      sensitive_hard_filter_enabled: false,
      enabled: true,
      is_default: false,
      is_builtin: true,
      refs: [],
      created_at: ago(10),
      updated_at: ago(10)
    },
    {
      id: 4,
      code: 'smooth-weight',
      name: '平滑权重分配策略（Weight）',
      description: '按优先级分层，同层按账号权重（load_factor）执行平滑加权轮询，带亲和容差',
      selection_mode: 'weight',
      strategy_params: { ...DEFAULT_PARAMS },
      ttft_p99_fallback_enabled: false,
      model_fallback_enabled: true,
      vip_fast_tier_enabled: false,
      sensitive_hard_filter_enabled: false,
      enabled: true,
      is_default: false,
      is_builtin: true,
      refs: [],
      created_at: ago(10),
      updated_at: ago(10)
    }
  ]
}

let policies: RoutingPolicy[] = seedPolicies()
let nextId = 100
let customRefs = new Map<number, RoutingPolicyRef[]>()

export function resetRoutingPoliciesData(): void {
  policies = seedPolicies()
  nextId = 100
  customRefs = new Map()
}

/** Test hook: attach active queue/template references to a routing policy (triggers 409 GATEX_ROUTING_POLICY_IN_USE). */
export function setMockRoutingPolicyRefs(policyId: number, refs: RoutingPolicyRef[]): void {
  customRefs.set(policyId, JSON.parse(JSON.stringify(refs)) as RoutingPolicyRef[])
}

/** Exposes current policy metadata for Stage 2 QoS queue & template validation/labels. */
export function mockRoutingPolicies(): RoutingPolicy[] {
  return policies.map((p) => ({ ...p, refs: [] }))
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const str = (v: unknown): string => (typeof v === 'string' ? v.trim() : '')
const idOf = (c: Req): number => Number(/\/routing-policies\/(\d+)/.exec(String(c.url ?? ''))?.[1])

export function routingPoliciesRoutes(ctx: RoutingPoliciesCtx): Record<string, Handler> {
  const guard = (c: Req): void => {
    if (!ctx.platform(c)) ctx.fail(403, 'GATEX_FORBIDDEN', 'platform administrator only')
  }
  const invalid = (field: string, reason: string): never =>
    ctx.fail(400, 'GATEX_INVALID_INPUT', `invalid ${field}: ${reason}`, { field, reason })

  const find = (id: number): RoutingPolicy => {
    const p = policies.find((x) => x.id === id)
    if (!p) ctx.fail(404, 'GATEX_ROUTING_POLICY_NOT_FOUND', 'routing policy not found')
    return p!
  }

  const refsOf = (id: number): RoutingPolicyRef[] => customRefs.get(id) ?? []

  const view = (p: RoutingPolicy): RoutingPolicy => ({
    ...(JSON.parse(JSON.stringify(p)) as RoutingPolicy),
    refs: refsOf(p.id).map((r) => ({ ...r }))
  })

  const sorted = (): RoutingPolicy[] =>
    [...policies].sort(
      (a, b) => Number(b.is_default) - Number(a.is_default) || Number(b.is_builtin) - Number(a.is_builtin) || a.id - b.id
    )

  function normalizeParams(raw: unknown): RoutingStrategyParams {
    if (raw !== undefined && raw !== null && !isObject(raw)) invalid('strategy_params', 'must be an object')
    const o = isObject(raw) ? raw : {}
    const tie = o.tie_epsilon_ratio === undefined ? 0 : Number(o.tie_epsilon_ratio)
    const tol = o.weight_affinity_tolerance === undefined ? 0 : Number(o.weight_affinity_tolerance)
    const probe = o.stale_probe_sec === undefined ? 0 : Number(o.stale_probe_sec)
    if (!Number.isFinite(tie) || tie < 0 || tie >= 1) invalid('strategy_params.tie_epsilon_ratio', 'must be in [0, 1)')
    if (!Number.isInteger(tol) || tol < 0 || tol > ROUTING_POLICY_LIMITS.maxWeightAffinityTol) {
      invalid('strategy_params.weight_affinity_tolerance', 'must be between 0 and 1000')
    }
    if (!Number.isInteger(probe) || probe < 0 || probe > ROUTING_POLICY_LIMITS.maxStaleProbeSec) {
      invalid('strategy_params.stale_probe_sec', 'must be between 0 and 3600')
    }
    const rawVipAction = str(o.vip_fast_tier_action)
    if (rawVipAction !== '' && !(VIP_FAST_TIER_ACTIONS as readonly string[]).includes(rawVipAction)) {
      invalid('strategy_params.vip_fast_tier_action', 'must be prefer_only or hard_filter')
    }
    const vipAction: VIPFastTierAction = (rawVipAction || DEFAULT_PARAMS.vip_fast_tier_action) as VIPFastTierAction
    return {
      tie_epsilon_ratio: tie > 0 && tie < 1 ? tie : DEFAULT_PARAMS.tie_epsilon_ratio,
      weight_affinity_tolerance: tol > 0 ? tol : DEFAULT_PARAMS.weight_affinity_tolerance,
      stale_probe_sec: probe > 0 ? probe : DEFAULT_PARAMS.stale_probe_sec,
      vip_fast_tier_action: vipAction,
      ...(o.vip_cross_priority === true ? { vip_cross_priority: true } : {})
    }
  }

  function validateCode(raw: unknown): string {
    const code = str(raw).toLowerCase()
    if (!ROUTING_POLICY_CODE_RE.test(code)) {
      invalid('code', '2 to 64 lowercase letters, digits, _ or -, starting with a letter')
    }
    return code
  }

  function validateName(raw: unknown): string {
    const name = str(raw)
    if (!name || [...name].length > ROUTING_POLICY_LIMITS.name) invalid('name', 'required, at most 100 characters')
    return name
  }

  function validateDescription(raw: unknown): string {
    const desc = str(raw)
    if ([...desc].length > ROUTING_POLICY_LIMITS.description) invalid('description', 'at most 500 characters')
    return desc
  }

  function validateMode(raw: unknown, fallback = ''): SelectionMode {
    const mode = str(raw) || fallback
    if (!(SELECTION_MODES as readonly string[]).includes(mode)) {
      invalid('selection_mode', 'must be default, ttft, tpot or weight')
    }
    return mode as SelectionMode
  }

  return {
    'GET /gatex/admin/routing-policies': (c) => {
      guard(c)
      return sorted().map(view)
    },

    'GET /gatex/admin/routing-policies/:id': (c) => {
      guard(c)
      return view(find(idOf(c)))
    },

    'POST /gatex/admin/routing-policies': (c, raw) => {
      guard(c)
      const b = isObject(raw) ? raw : {}
      const code = validateCode(b.code)
      const name = validateName(b.name)
      const description = validateDescription(b.description)
      const selection_mode = validateMode(b.selection_mode, 'default')
      const strategy_params = normalizeParams(b.strategy_params)
      const enabled = b.enabled === undefined ? true : b.enabled === true
      const is_default = b.is_default === true
      if (is_default && !enabled) ctx.fail(409, 'GATEX_ROUTING_DEFAULT_CANNOT_DISABLE', 'the default routing policy cannot be disabled or deleted')
      if (policies.some((p) => p.code === code)) ctx.fail(409, 'GATEX_ROUTING_POLICY_CODE_TAKEN', 'a routing policy with this code already exists')
      if (policies.some((p) => p.name.toLowerCase() === name.toLowerCase())) ctx.fail(409, 'GATEX_ROUTING_POLICY_NAME_TAKEN', 'a routing policy with this name already exists')
      if (is_default) policies.forEach((p) => (p.is_default = false))
      const now = new Date().toISOString()
      const created: RoutingPolicy = {
        id: ++nextId,
        code,
        name,
        description,
        selection_mode,
        strategy_params,
        ttft_p99_fallback_enabled: b.ttft_p99_fallback_enabled === true,
        model_fallback_enabled: b.model_fallback_enabled === undefined ? true : b.model_fallback_enabled === true,
        vip_fast_tier_enabled: b.vip_fast_tier_enabled === true,
        sensitive_hard_filter_enabled: b.sensitive_hard_filter_enabled === true,
        enabled,
        is_default,
        is_builtin: false,
        refs: [],
        created_at: now,
        updated_at: now
      }
      policies.push(created)
      return ctx.reply(201, view(created))
    },

    'PUT /gatex/admin/routing-policies/:id': (c, raw) => {
      guard(c)
      const p = find(idOf(c))
      const b = isObject(raw) ? raw : {}
      const nextCode = b.code !== undefined && b.code !== null ? validateCode(b.code) : p.code
      if (p.is_builtin && nextCode !== p.code) {
        ctx.fail(409, 'GATEX_ROUTING_POLICY_BUILTIN_LOCKED', 'built-in policy code cannot be changed or deleted')
      }
      const name = validateName(b.name)
      const description = validateDescription(b.description)
      const selection_mode = validateMode(b.selection_mode)
      const strategy_params = normalizeParams(b.strategy_params)
      if (policies.some((x) => x.id !== p.id && x.code === nextCode)) {
        ctx.fail(409, 'GATEX_ROUTING_POLICY_CODE_TAKEN', 'a routing policy with this code already exists')
      }
      if (policies.some((x) => x.id !== p.id && x.name.toLowerCase() === name.toLowerCase())) {
        ctx.fail(409, 'GATEX_ROUTING_POLICY_NAME_TAKEN', 'a routing policy with this name already exists')
      }
      p.code = nextCode
      p.name = name
      p.description = description
      p.selection_mode = selection_mode
      p.strategy_params = strategy_params
      p.ttft_p99_fallback_enabled = b.ttft_p99_fallback_enabled === true
      p.model_fallback_enabled = b.model_fallback_enabled === true
      p.vip_fast_tier_enabled = b.vip_fast_tier_enabled === true
      p.sensitive_hard_filter_enabled = b.sensitive_hard_filter_enabled === true
      p.updated_at = new Date().toISOString()
      return view(p)
    },

    'PATCH /gatex/admin/routing-policies/:id/status': (c, raw) => {
      guard(c)
      const p = find(idOf(c))
      const b = isObject(raw) ? raw : {}
      if (typeof b.enabled !== 'boolean') ctx.fail(400, 'GATEX_INVALID_REQUEST', 'enabled is required')
      const enabled = b.enabled as boolean
      if (!enabled) {
        if (p.is_default) ctx.fail(409, 'GATEX_ROUTING_DEFAULT_CANNOT_DISABLE', 'the default routing policy cannot be disabled or deleted')
        const refs = refsOf(p.id)
        if (refs.length > 0) {
          ctx.fail(409, 'GATEX_ROUTING_POLICY_IN_USE', 'routing policy is still referenced by active queues or templates', { policy_id: p.id, refs })
        }
      }
      p.enabled = enabled
      p.updated_at = new Date().toISOString()
      return view(p)
    },

    'PATCH /gatex/admin/routing-policies/:id/default': (c) => {
      guard(c)
      const p = find(idOf(c))
      policies.forEach((x) => (x.is_default = x.id === p.id))
      p.enabled = true
      p.updated_at = new Date().toISOString()
      return view(p)
    },

    'DELETE /gatex/admin/routing-policies/:id': (c) => {
      guard(c)
      const p = find(idOf(c))
      if (p.is_builtin) ctx.fail(409, 'GATEX_ROUTING_POLICY_BUILTIN_LOCKED', 'built-in policy code cannot be changed or deleted')
      if (p.is_default) ctx.fail(409, 'GATEX_ROUTING_DEFAULT_CANNOT_DISABLE', 'the default routing policy cannot be disabled or deleted')
      const refs = refsOf(p.id)
      if (refs.length > 0) {
        ctx.fail(409, 'GATEX_ROUTING_POLICY_IN_USE', 'routing policy is still referenced by active queues or templates', { policy_id: p.id, refs })
      }
      policies = policies.filter((x) => x.id !== p.id)
      customRefs.delete(p.id)
      return { deleted: true }
    }
  }
}
