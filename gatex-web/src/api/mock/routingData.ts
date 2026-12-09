/**
 * Mock of the upstream endpoints behind 路由策略: GET /admin/groups, GET + PUT /admin/groups/:id and the scheduler keys
 * of GET /admin/settings. Shapes, refusals and update semantics mirror backend/internal/handler/admin (group_handler.go)
 * and backend/internal/service (admin_group.go), probed against a real service (docs/gatex/providers-routing-notes.md).
 * The accounts of a group (GET /admin/accounts?group=, PUT /admin/accounts/:id) are the providers page's mock,
 * accountsData.ts: `account_count` is read from it.
 *
 * - PUT /admin/groups/:id is a partial update. `model_routing` null / missing changes NOTHING, `{}` clears the rules,
 *   an object replaces them; `model_routing_enabled` is independent of the rules; `fallback_group_id` <= 0 clears.
 *   A `platform` in the body IS applied (the real server does, and then every key of the group answers 503): the
 *   page must never send one.
 * - The fallback checks are plain Go errors upstream, so a refusal is `500 internal error` with no reason. The
 *   on-invalid-request fallback is re-checked on EVERY update while the group has one.
 */
import type { PaginatedResponse } from '../types'
import { mockGroupAccountCount } from './accountsData'
import { mockPatchGroupLimits } from './subscriptionData'

export interface RoutingCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string) => never
}

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface StoredRoutingGroup {
  id: number
  name: string
  platform: string
  rate_multiplier: number
  is_exclusive: boolean
  status: string
  subscription_type: string
  rpm_limit: number
  claude_code_only: boolean
  fallback_group_id: number | null
  fallback_group_id_on_invalid_request: number | null
  model_routing: Record<string, number[]> | null
  model_routing_enabled: boolean
}

const group = (id: number, name: string, platform: string, over: Partial<StoredRoutingGroup> = {}): StoredRoutingGroup => ({
  id,
  name,
  platform,
  rate_multiplier: 1,
  is_exclusive: false,
  status: 'active',
  subscription_type: 'standard',
  rpm_limit: 0,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  model_routing: null,
  model_routing_enabled: false,
  ...over
})

/**
 * 1-3 are the groups the rest of the mock knows; 4-7 exist only here:
 * 4 Claude 备用 falls back to 6 (so 6 may not pick 4: a cycle), 5 is a subscription group, 6 and 7 are Claude Code only,
 * 7 has an invalid-request fallback of its own.
 */
const seedGroups = (): StoredRoutingGroup[] => [
  group(1, 'Claude 标准', 'anthropic'),
  group(2, 'OpenAI 标准', 'openai', { rate_multiplier: 1.2, rpm_limit: 600, model_routing_enabled: true, model_routing: { 'gpt-5*': [1] } }),
  group(3, 'Gemini 实验', 'gemini', { rate_multiplier: 0.8, is_exclusive: true }),
  group(4, 'Claude 备用', 'anthropic', { fallback_group_id: 6 }),
  group(5, 'Claude 订阅', 'anthropic', { subscription_type: 'subscription' }),
  group(6, 'Claude Code 专用', 'anthropic', { claude_code_only: true, fallback_group_id: 1 }),
  group(7, 'Claude Code 备用', 'anthropic', { claude_code_only: true, fallback_group_id_on_invalid_request: 4 }),
  // Composite groups apply model_routing too (gateway_scheduling.go); the page shows the rules and leaves the editing to the console.
  group(8, '复合分组', 'composite', { model_routing_enabled: true, model_routing: { 'claude-*': [2], 'gpt-*': [1] } })
]

let groups = seedGroups()

export function resetRoutingData(): void {
  groups = seedGroups()
}

const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T
export const mockRoutingGroup = (id: number): StoredRoutingGroup | undefined => clone(groups.find((g) => g.id === id))
export function patchMockRoutingGroup(id: number, patch: Partial<StoredRoutingGroup>): void {
  Object.assign(groups.find((g) => g.id === id)!, patch)
}

/** The scheduler keys of GET /admin/settings (strings for the numbers, as upstream's SystemSettings). */
export const mockSchedulerSettings = (): Record<string, unknown> => ({
  openai_advanced_scheduler_enabled: true,
  openai_advanced_scheduler_sticky_weighted_enabled: true,
  openai_advanced_scheduler_subscription_priority_enabled: false,
  openai_advanced_scheduler_lb_top_k: '7',
  openai_advanced_scheduler_weight_priority: '1.0',
  openai_advanced_scheduler_weight_load: '1.0',
  openai_advanced_scheduler_weight_queue: '0.7',
  openai_advanced_scheduler_weight_error_rate: '0.8',
  openai_advanced_scheduler_weight_ttft: '0.5',
  openai_advanced_scheduler_weight_reset: '0.3',
  openai_advanced_scheduler_weight_quota_headroom: '0.2',
  openai_advanced_scheduler_weight_upstream_cost: '0.1',
  openai_advanced_scheduler_weight_previous_response: '1.5',
  openai_advanced_scheduler_weight_session_sticky: '1.2',
  openai_advanced_scheduler_effective_lb_top_k: '5',
  openai_advanced_scheduler_effective_weight_priority: '1.0',
  openai_advanced_scheduler_effective_weight_load: '1.0',
  openai_advanced_scheduler_effective_weight_queue: '0.7',
  openai_advanced_scheduler_effective_weight_error_rate: '0.8',
  openai_advanced_scheduler_effective_weight_ttft: '0.5',
  openai_advanced_scheduler_effective_weight_reset: '0.3',
  openai_advanced_scheduler_effective_weight_quota_headroom: '0.2',
  openai_advanced_scheduler_effective_weight_upstream_cost: '0.1',
  openai_advanced_scheduler_effective_weight_previous_response: '1.5',
  openai_advanced_scheduler_effective_weight_session_sticky: '1.2'
})

const q = (c: Req) => (c.params ?? {}) as Record<string, string | number | undefined>
const idOf = (c: Req, after: string): number => Number(new RegExp(`/${after}/(\\d+)`).exec(String(c.url))?.[1])

/** response.ParsePagination: positive decimal ints only; page_size 1..1000 else 20. */
function pagination(c: Req): { page: number; pageSize: number } {
  const num = (v: unknown) => (typeof v !== 'undefined' && /^\d+$/.test(String(v)) ? Number(v) : NaN)
  const p = num(q(c).page)
  const ps = num(q(c).page_size)
  return { page: p > 0 ? p : 1, pageSize: ps > 0 && ps <= 1000 ? ps : 20 }
}

function paged<T>(c: Req, all: T[]): PaginatedResponse<T> {
  const { page, pageSize } = pagination(c)
  return { items: all.slice((page - 1) * pageSize, page * pageSize), total: all.length, page, page_size: pageSize, pages: Math.max(1, Math.ceil(all.length / pageSize)) }
}

/** `account_count` is `omitempty` upstream: a group without accounts does not carry it. */
const groupView = (g: StoredRoutingGroup) => ({ ...clone(g), ...(mockGroupAccountCount(g.id) > 0 ? { account_count: mockGroupAccountCount(g.id) } : {}) })

export function routingRoutes(ctx: RoutingCtx): Record<string, Handler> {
  const admin = (c: Req) => {
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
  }
  /** A Go `error` that is not an application error: 500, no reason, the message hidden. */
  const plain = (): never => ctx.fail(500, '', 'internal error')
  const findGroup = (c: Req): StoredRoutingGroup => groups.find((g) => g.id === idOf(c, 'groups')) ?? ctx.fail(404, 'GROUP_NOT_FOUND', 'group not found')

  /** admin_group.go validateFallbackGroup. */
  function validateFallback(currentId: number, fallbackId: number): void {
    if (currentId === fallbackId) plain()
    const visited = new Set<number>()
    let next = fallbackId
    for (;;) {
      if (visited.has(next) || next === currentId) plain()
      visited.add(next)
      const g = groups.find((x) => x.id === next) ?? ctx.fail(404, 'GROUP_NOT_FOUND', 'group not found')
      if (next === fallbackId && g.claude_code_only) plain()
      if (g.fallback_group_id === null) return
      next = g.fallback_group_id
    }
  }

  /** admin_group.go validateFallbackGroupOnInvalidRequest. */
  function validateInvalidFallback(current: StoredRoutingGroup, platform: string, subscriptionType: string, targetId: number): void {
    if (platform !== 'anthropic' && platform !== 'antigravity') plain()
    if (subscriptionType === 'subscription') plain()
    if (current.id === targetId) plain()
    const target = groups.find((x) => x.id === targetId) ?? ctx.fail(404, 'GROUP_NOT_FOUND', 'group not found')
    if (target.platform !== 'anthropic') plain()
    if (target.subscription_type === 'subscription') plain()
    if (target.fallback_group_id_on_invalid_request !== null) plain()
  }

  return {
    'GET /admin/groups': (c) => {
      admin(c)
      const p = q(c)
      const search = String(p.search ?? '').trim().toLowerCase()
      const rows = groups
        .filter((g) => (!p.platform || g.platform === p.platform) && (!p.status || g.status === p.status) && (!search || g.name.toLowerCase().includes(search)))
        .map(groupView)
      return paged(c, rows)
    },
    'GET /admin/groups/:id': (c) => {
      admin(c)
      return groupView(findGroup(c))
    },
    'PUT /admin/groups/:id': (c, raw) => {
      admin(c)
      const b = (raw ?? {}) as Record<string, unknown>
      // A subscription group's quota (订阅额度) is the subscription mock's.
      const limited = mockPatchGroupLimits(idOf(c, 'groups'), b, ctx.fail)
      if (limited) return limited
      const g = findGroup(c)
      const next = clone(g)
      if (b.model_routing !== undefined && b.model_routing !== null && (typeof b.model_routing !== 'object' || Array.isArray(b.model_routing))) ctx.fail(400, '', 'Invalid request: model_routing')
      if (b.model_routing_enabled !== undefined && b.model_routing_enabled !== null && typeof b.model_routing_enabled !== 'boolean') ctx.fail(400, '', 'Invalid request: model_routing_enabled')
      for (const k of ['fallback_group_id', 'fallback_group_id_on_invalid_request'] as const) {
        if (b[k] !== undefined && b[k] !== null && !Number.isInteger(b[k])) ctx.fail(400, '', `Invalid request: ${k}`)
      }
      if (typeof b.name === 'string' && b.name !== '') next.name = b.name
      if (typeof b.platform === 'string' && b.platform !== '') next.platform = b.platform
      if (typeof b.fallback_group_id === 'number') {
        if (b.fallback_group_id > 0) {
          validateFallback(g.id, b.fallback_group_id)
          next.fallback_group_id = b.fallback_group_id
        } else next.fallback_group_id = null
      }
      let onInvalid = next.fallback_group_id_on_invalid_request
      if (typeof b.fallback_group_id_on_invalid_request === 'number') onInvalid = b.fallback_group_id_on_invalid_request > 0 ? b.fallback_group_id_on_invalid_request : null
      // Whatever is set is checked again on every update, changed or not.
      if (onInvalid !== null) validateInvalidFallback(g, next.platform, next.subscription_type, onInvalid)
      next.fallback_group_id_on_invalid_request = onInvalid
      if (b.model_routing && typeof b.model_routing === 'object') next.model_routing = clone(b.model_routing) as Record<string, number[]>
      if (typeof b.model_routing_enabled === 'boolean') next.model_routing_enabled = b.model_routing_enabled
      Object.assign(g, next)
      return groupView(g)
    }
    // The accounts (GET /admin/accounts?group=, PUT /admin/accounts/:id) are accountsData.ts's.
  }
}
