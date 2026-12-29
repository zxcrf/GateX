/**
 * Mock of Stage 2 QoS APIs (/gatex/admin/qos/*, /gatex/admin/users/:id/vip,
 * /gatex/admin/api-keys/:id/qos, /gatex/team/qos/summary), synced with
 * catalogData.ts, routingPoliciesData.ts, teamData.ts, and userData.ts.
 */
import {
  QOS_CODE_RE,
  QOS_DEFAULT_BILLING_MULTIPLIER,
  QOS_LIMITS,
  QOS_MODES,
  QOS_QUEUE_CODE_RE,
  QOS_OVERFLOW_MODES,
  QOS_WAIT_DEPTH_MODES,
  allocateSlotsPreview,
  computeWaitDepthPreview,
  isHardReserveEffective,
  isQoSBillingMultiplier,
  normalizeQueueCode,
  type QoSBindableKey,
  type QoSBindableUser,
  type QoSGlobalMode,
  type QoSMetricsSnapshot,
  type QoSModelCapacityDetail,
  type QoSOverflowMode,
  type QoSQueue,
  type QoSSettings,
  type QoSSharedProviderWarning,
  type QoSTemplate,
  type QoSVIPKey,
  type QoSVIPList,
  type QoSVIPUser,
  type QoSWaitDepthMode,
  type TeamQoSSummary
} from '../qos'
import { mockCatalogModelsForQoS, setMockCatalogOverrideEnabled } from './catalogData'
import { mockRoutingPolicies, setMockRoutingPolicyRefs } from './routingPoliciesData'
import { people, teams as seedTeams } from './seed'
import { MockReply, mockPersons } from './teamData'
import { keysOf } from './userData'

interface Req {
  url?: string
  headers: unknown
  params?: unknown
}
type Handler = (config: Req, body: unknown) => unknown

export interface QoSCtx {
  platform: (config: Req) => boolean
  actor: (config: Req) => { memberId: number; nativeId: number; platform: boolean; role: string; teamId: number }
  fail: (status: number, reason: string, message: string, data?: unknown) => never
  reply: (status: number, data: unknown) => unknown
}

const ago = (days: number): string => new Date(Date.now() - days * 86400_000).toISOString()
const nowIso = (): string => new Date().toISOString()
const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const str = (v: unknown): string => (typeof v === 'string' ? v.trim() : '')
const maskKey = (raw: string): string => {
  const s = raw.trim()
  if (s.length >= 24) return `${s.slice(0, 4)}****${s.slice(-4)}`
  if (s.length >= 12) return `${s.slice(0, 4)}****`
  return '****'
}

function seedTemplates(): QoSTemplate[] {
  return [
    {
      id: 1,
      code: 'realtime',
      name: '实时对话（Realtime）',
      description: '低延迟交互聊天、IDE 补全与在线问答：短等待、P1 最高优先、支持兜底溢出',
      default_priority: 1,
      default_max_wait_seconds: 5,
      default_wait_depth_mode: 'pct',
      default_wait_depth_value: 50,
      default_per_user_max: 0,
      default_overflow_mode: 'fallback',
      default_routing_policy_id: null,
      default_routing_policy_code: '',
      default_routing_policy_name: '',
      default_profile_isl: 1200,
      default_profile_osl: 600,
      default_profile_cache_hit_pct: 20,
      default_min_pct: 30,
      default_max_pct: 60,
      is_builtin: true,
      created_at: ago(10),
      updated_at: ago(10)
    },
    {
      id: 2,
      code: 'agent',
      name: '长上下文 Agent（Agent）',
      description: '多轮规划与代码 Agent，长 prompt 缓存命中高：适中等待时间与缓存亲和提示',
      default_priority: 2,
      default_max_wait_seconds: 15,
      default_wait_depth_mode: 'pct',
      default_wait_depth_value: 50,
      default_per_user_max: 0,
      default_overflow_mode: 'retry_pool',
      default_routing_policy_id: null,
      default_routing_policy_code: '',
      default_routing_policy_name: '',
      default_profile_isl: 16000,
      default_profile_osl: 2000,
      default_profile_cache_hit_pct: 70,
      default_min_pct: 25,
      default_max_pct: 55,
      is_builtin: true,
      created_at: ago(10),
      updated_at: ago(10)
    },
    {
      id: 3,
      code: 'general',
      name: '常规业务（General）',
      description: '日常 API 接入与通用任务：P3 基准优先级，平衡等待与弹性扩展上限',
      default_priority: 3,
      default_max_wait_seconds: 10,
      default_wait_depth_mode: 'pct',
      default_wait_depth_value: 50,
      default_per_user_max: 0,
      default_overflow_mode: 'retry_pool',
      default_routing_policy_id: null,
      default_routing_policy_code: '',
      default_routing_policy_name: '',
      default_profile_isl: 2000,
      default_profile_osl: 800,
      default_profile_cache_hit_pct: 10,
      default_min_pct: 20,
      default_max_pct: 70,
      is_builtin: true,
      created_at: ago(10),
      updated_at: ago(10)
    },
    {
      id: 4,
      code: 'batch',
      name: '离线批处理（Batch）',
      description: '异步文档摘要与批量评测：允许波谷借用闲置并发，突发时让位于高优场景',
      default_priority: 4,
      default_max_wait_seconds: 30,
      default_wait_depth_mode: 'pct',
      default_wait_depth_value: 50,
      default_per_user_max: 0,
      default_overflow_mode: 'retry_pool',
      default_routing_policy_id: null,
      default_routing_policy_code: '',
      default_routing_policy_name: '',
      default_profile_isl: 4000,
      default_profile_osl: 1500,
      default_profile_cache_hit_pct: 0,
      default_min_pct: 10,
      default_max_pct: 80,
      is_builtin: true,
      created_at: ago(10),
      updated_at: ago(10)
    }
  ]
}

function seedQueues(): QoSQueue[] {
  return [
    {
      id: 1,
      code: 'default',
      name: 'default 默认队列',
      description: '兜底承接所有未显式绑定队列的 API Key，自动吸收剩余保底配额以维持 ∑min% = 100%',
      template_id: 3,
      template_code: 'general',
      template_name: '常规业务（General）',
      priority: 3,
      max_wait_seconds: 10,
      wait_depth_mode: 'pct',
      wait_depth_value: 50,
      overflow_mode: 'retry_pool',
      min_pct: 55,
      max_pct: 100,
      hard_reserve: false,
      per_key_max: 0,
      per_user_max: 0,
      group_tag: '',
      routing_policy_id: null,
      routing_policy_code: '',
      routing_policy_name: '',
      profile_isl: 0,
      profile_osl: 0,
      profile_cache_hit_pct: 0,
      billing_multiplier: 1,
      enabled: true,
      is_default: true,
      bound_key_count: 0,
      created_at: ago(10),
      updated_at: ago(10)
    },
    {
      id: 2,
      code: 'realtime',
      name: '实时在线服务',
      description: '高优先保障线上对话与代码补全交互',
      template_id: 1,
      template_code: 'realtime',
      template_name: '实时对话（Realtime）',
      priority: 1,
      max_wait_seconds: 5,
      wait_depth_mode: 'pct',
      wait_depth_value: 50,
      overflow_mode: 'fail_fast',
      min_pct: 30,
      max_pct: 70,
      hard_reserve: true,
      per_key_max: 12,
      per_user_max: 0,
      group_tag: '',
      routing_policy_id: 1,
      routing_policy_code: 'default-affinity',
      routing_policy_name: '全局默认策略（Default · 保持亲和）',
      profile_isl: 1200,
      profile_osl: 600,
      profile_cache_hit_pct: 20,
      billing_multiplier: 1.5,
      enabled: true,
      is_default: false,
      bound_key_count: 0,
      created_at: ago(8),
      updated_at: ago(5)
    },
    {
      id: 3,
      code: 'batch',
      name: '后台批处理',
      description: '离线任务与评估集运行，允许波谷借用闲置配额',
      template_id: 4,
      template_code: 'batch',
      template_name: '离线批处理（Batch）',
      priority: 4,
      max_wait_seconds: 20,
      wait_depth_mode: 'pct',
      wait_depth_value: 50,
      overflow_mode: 'retry_pool',
      min_pct: 15,
      max_pct: 80,
      hard_reserve: false,
      per_key_max: 6,
      per_user_max: 0,
      group_tag: '',
      routing_policy_id: null,
      routing_policy_code: '',
      routing_policy_name: '',
      profile_isl: 4000,
      profile_osl: 1500,
      profile_cache_hit_pct: 0,
      billing_multiplier: 0.5,
      enabled: true,
      is_default: false,
      bound_key_count: 0,
      created_at: ago(7),
      updated_at: ago(4)
    }
  ]
}

interface KeyBindingState {
  queue_id: number | null
  is_vip: boolean
  vip_granted_at: string | null
  per_key_max_override: number | null
  routing_policy_id: number | null
}

let settings: QoSSettings = { global_mode: 'off', updated_at: ago(10) }
let templates: QoSTemplate[] = seedTemplates()
let queues: QoSQueue[] = seedQueues()
let userVIPs = new Map<number, { is_vip: boolean; vip_granted_at: string | null }>()
/** User-level default queue bindings (empty on seed so legacy key counts stay deterministic). */
let userBindings = new Map<number, number>()
/** null until a QoS route touches key bindings, matching rateData.ts so resetMockState() does not shift userData.keysOf() IDs. */
let keyBindings: Map<number, KeyBindingState> | null = null
interface MockOverrideEntry {
  min_pct: number
  max_pct: number
  wait_depth_mode?: QoSWaitDepthMode | null
  wait_depth_value?: number | null
}
let modelOverrides = new Map<number, Map<number, MockOverrideEntry>>()
let seq = { queue: 20, tpl: 20 }

function initSeeds(): void {
  userVIPs = new Map([[2, { is_vip: true, vip_granted_at: ago(3) }]])
  userBindings = new Map()
  keyBindings = null
  modelOverrides = new Map()
}

function ensureKeyBindings(): Map<number, KeyBindingState> {
  if (keyBindings !== null) return keyBindings
  const kb = new Map<number, KeyBindingState>()
  const m1Keys = keysOf(1)
  if (m1Keys[0]) {
    kb.set(m1Keys[0].id, {
      queue_id: 2,
      is_vip: true,
      vip_granted_at: ago(2),
      per_key_max_override: null,
      routing_policy_id: null
    })
  }
  const m2Keys = keysOf(2)
  if (m2Keys[0]) {
    kb.set(m2Keys[0].id, {
      queue_id: 3,
      is_vip: false,
      vip_granted_at: null,
      per_key_max_override: null,
      routing_policy_id: null
    })
  }
  keyBindings = kb
  return kb
}

initSeeds()

export function resetQoSData(): void {
  settings = { global_mode: 'off', updated_at: ago(10) }
  templates = seedTemplates()
  queues = seedQueues()
  seq = { queue: 20, tpl: 20 }
  initSeeds()
}

export function getMockUserVIP(userId: number): { is_vip: boolean; vip_granted_at: string | null } {
  return userVIPs.get(userId) ?? { is_vip: false, vip_granted_at: null }
}

export function mockQoSGlobalMode(): QoSGlobalMode {
  return settings.global_mode
}

/** Test hook: switch global QoS mode ('off' | 'shadow' | 'enforce'). */
export function setMockQoSGlobalMode(mode: QoSGlobalMode): void {
  settings = { global_mode: mode, updated_at: nowIso() }
}

/** Test hook: override a user's default queue binding and/or queue per_user_max. */
export function setMockUserQueueBinding(gatexUserId: number, queueId: number | null): void {
  if (queueId === null) userBindings.delete(gatexUserId)
  else userBindings.set(gatexUserId, queueId)
}

export function setMockQueueCaps(queueId: number, caps: { per_key_max?: number; per_user_max?: number }): void {
  const q = queues.find((x) => x.id === queueId)
  if (!q) return
  if (caps.per_key_max !== undefined) q.per_key_max = caps.per_key_max
  if (caps.per_user_max !== undefined) q.per_user_max = caps.per_user_max
}

export interface MockResolvedQoSDetail {
  enabled: boolean
  global_mode: QoSGlobalMode
  queue_id: number
  queue_code: string
  queue_name: string
  queue_priority: number
  queue_source: 'key_binding' | 'user_binding' | 'default'
  is_vip: boolean
  vip_source: 'key' | 'user' | 'none'
  per_key_max: number
  per_key_overridden: boolean
  per_user_max: number
  min_pct: number
  max_pct: number
  hard_reserve: boolean
  overflow_mode: QoSOverflowMode
  routing_policy_name: string
}

export function mockResolveQoSDetail(gatexUserId: number, apiKeyId = 0): MockResolvedQoSDetail {
  const qById = new Map(queues.map((x) => [x.id, x]))
  const defQ = queues.find((x) => x.is_default)
  const kb = apiKeyId > 0 ? ensureKeyBindings().get(apiKeyId) : undefined
  let resolvedQ: QoSQueue | undefined
  let queueSource: 'key_binding' | 'user_binding' | 'default' = 'default'
  if (kb?.queue_id) {
    const c = qById.get(kb.queue_id)
    if (c?.enabled) {
      resolvedQ = c
      queueSource = 'key_binding'
    }
  }
  if (!resolvedQ && gatexUserId > 0) {
    const uqid = userBindings.get(gatexUserId)
    if (uqid) {
      const c = qById.get(uqid)
      if (c?.enabled) {
        resolvedQ = c
        queueSource = 'user_binding'
      }
    }
  }
  if (!resolvedQ) {
    resolvedQ = defQ
    queueSource = 'default'
  }
  const uv = getMockUserVIP(gatexUserId)
  const isVip = Boolean(kb?.is_vip || uv.is_vip)
  const vipSource: 'key' | 'user' | 'none' = kb?.is_vip ? 'key' : uv.is_vip ? 'user' : 'none'
  const perKeyOverridden = kb?.per_key_max_override !== undefined && kb?.per_key_max_override !== null
  const perKeyMax = perKeyOverridden ? kb!.per_key_max_override! : resolvedQ?.per_key_max ?? 0
  const pols = mockRoutingPolicies()
  const pid = kb?.routing_policy_id ?? resolvedQ?.routing_policy_id ?? pols.find((p) => p.is_default)?.id ?? null
  const pol = pid ? pols.find((p) => p.id === pid) : undefined
  return {
    enabled: settings.global_mode !== 'off',
    global_mode: settings.global_mode,
    queue_id: resolvedQ?.id ?? 0,
    queue_code: resolvedQ?.code ?? 'default',
    queue_name: resolvedQ?.name ?? 'default 默认队列',
    queue_priority: resolvedQ?.priority ?? 3,
    queue_source: queueSource,
    is_vip: isVip,
    vip_source: vipSource,
    per_key_max: perKeyMax,
    per_key_overridden: perKeyOverridden,
    per_user_max: resolvedQ?.per_user_max ?? 0,
    min_pct: resolvedQ?.min_pct ?? 0,
    max_pct: resolvedQ?.max_pct ?? 100,
    hard_reserve: resolvedQ?.hard_reserve ?? false,
    overflow_mode: resolvedQ?.overflow_mode ?? 'retry_pool',
    routing_policy_name: pol?.name ?? ''
  }
}

export function mockVIPGatexUserIDs(): number[] {
  return [...userVIPs.entries()].filter(([, v]) => v.is_vip).map(([id]) => id)
}

export function mockGovernanceQoSKeyFilter(kind: 'vip' | 'key_queue'): { keyIds: number[]; gatexUserIds: number[] } {
  const kb = ensureKeyBindings()
  const qById = new Map(queues.map((x) => [x.id, x]))
  if (kind === 'vip') {
    const keyIds = [...kb.entries()].filter(([, v]) => v.is_vip).map(([id]) => id)
    return { keyIds, gatexUserIds: mockVIPGatexUserIDs() }
  }
  const keyIds = [...kb.entries()]
    .filter(([, v]) => {
      if (!v.queue_id) return false
      const q = qById.get(v.queue_id)
      return Boolean(q && q.enabled)
    })
    .map(([id]) => id)
  return { keyIds, gatexUserIds: [] }
}

function rebalanceDefault(): void {
  const def = queues.find((q) => q.is_default)
  if (!def) return
  const nonDefaultSum = queues.filter((q) => q.enabled && !q.is_default).reduce((s, q) => s + q.min_pct, 0)
  def.min_pct = Math.max(0, 100 - nonDefaultSum)
  if (def.max_pct < def.min_pct) def.max_pct = def.min_pct
}

function syncPolicyRefsToRoutingMock(): void {
  const pols = mockRoutingPolicies()
  for (const p of pols) {
    const refs: Array<{ kind: string; id: number; code: string; name: string }> = []
    for (const q of queues) {
      if (q.enabled && q.routing_policy_id === p.id) {
        refs.push({ kind: 'queue', id: q.id, code: q.code, name: q.name })
      }
    }
    for (const t of templates) {
      if (t.default_routing_policy_id === p.id) {
        refs.push({ kind: 'template', id: t.id, code: t.code, name: t.name })
      }
    }
    setMockRoutingPolicyRefs(p.id, refs)
  }
}

function enrichTemplate(t: QoSTemplate): QoSTemplate {
  const pols = mockRoutingPolicies()
  const p = t.default_routing_policy_id ? pols.find((x) => x.id === t.default_routing_policy_id) : undefined
  return {
    ...t,
    default_routing_policy_code: p?.code ?? '',
    default_routing_policy_name: p?.name ?? ''
  }
}

function allBindableKeys(): QoSBindableKey[] {
  const pols = mockRoutingPolicies()
  const qById = new Map(queues.map((q) => [q.id, q]))
  const defQ = queues.find((q) => q.is_default)
  const kb = ensureKeyBindings()
  const out: QoSBindableKey[] = []

  for (const person of people) {
    const uv = getMockUserVIP(person.id)
    for (const mem of person.members) {
      const team = seedTeams[mem.team_id]
      if (!team) continue
      for (const k of keysOf(mem.member_id)) {
        const b = kb.get(k.id)
        const activeQ = b?.queue_id ? qById.get(b.queue_id) : undefined
        const hasEnabledKeyQ = !!(activeQ && activeQ.enabled)
        const uqid = userBindings.get(person.id)
        const activeUserQ = uqid ? qById.get(uqid) : undefined
        const hasEnabledUserQ = !!(activeUserQ && activeUserQ.enabled)
        const inheritedFromUser = !hasEnabledKeyQ && hasEnabledUserQ
        const resolvedQ = hasEnabledKeyQ ? activeQ : hasEnabledUserQ ? activeUserQ : defQ
        const pol = b?.routing_policy_id ? pols.find((p) => p.id === b.routing_policy_id) : undefined
        out.push({
          api_key_id: k.id,
          key_name: k.name,
          masked_key: maskKey(k.key),
          status: k.status,
          team_id: team.id,
          team_code: team.code,
          team_name: team.name,
          member_id: mem.member_id,
          gatex_user_id: person.id,
          user_email: person.email,
          user_display_name: person.display_name,
          user_is_vip: uv.is_vip,
          queue_id: hasEnabledKeyQ ? activeQ!.id : hasEnabledUserQ ? activeUserQ!.id : null,
          queue_code: resolvedQ?.code ?? 'default',
          queue_name: resolvedQ?.name ?? 'default 默认队列',
          inherited_from_user: inheritedFromUser,
          user_queue_id: hasEnabledUserQ ? activeUserQ!.id : null,
          user_queue_name: hasEnabledUserQ ? activeUserQ!.name : '',
          key_is_vip: b?.is_vip ?? false,
          vip_granted_at: b?.vip_granted_at ?? null,
          per_key_max_override: b?.per_key_max_override ?? null,
          routing_policy_id: b?.routing_policy_id ?? null,
          routing_policy_name: pol?.name ?? ''
        })
      }
    }
  }
  return out.sort((a, b) => b.api_key_id - a.api_key_id)
}

function allBindableUsers(): QoSBindableUser[] {
  const qById = new Map(queues.map((q) => [q.id, q]))
  const defQ = queues.find((q) => q.is_default)
  const out: QoSBindableUser[] = []
  for (const p of mockPersons()) {
    const uv = getMockUserVIP(p.id)
    const seedP = people.find((x) => x.id === p.id)
    const teamNames = [...new Set((seedP?.members ?? []).map((m) => seedTeams[m.team_id]?.name).filter((x): x is string => !!x))].sort()
    const keyCount = (seedP?.members ?? []).reduce((sum, m) => sum + keysOf(m.member_id).length, 0)
    const uqid = userBindings.get(p.id)
    const activeQ = uqid ? qById.get(uqid) : undefined
    const hasEnabled = !!(activeQ && activeQ.enabled)
    const resolvedQ = hasEnabled ? activeQ : defQ
    out.push({
      user_id: p.id,
      email: p.email,
      display_name: p.display_name,
      status: p.status,
      is_vip: uv.is_vip,
      teams: teamNames,
      key_count: keyCount,
      queue_id: resolvedQ?.id ?? null,
      queue_code: resolvedQ?.code ?? 'default',
      queue_name: resolvedQ?.name ?? 'default 默认队列',
      is_default: !hasEnabled || !!activeQ?.is_default
    })
  }
  return out.sort((a, b) => b.user_id - a.user_id)
}

function enrichQueue(q: QoSQueue): QoSQueue {
  const pols = mockRoutingPolicies()
  const p = q.routing_policy_id ? pols.find((x) => x.id === q.routing_policy_id) : undefined
  const tpl = q.template_id ? templates.find((x) => x.id === q.template_id) : undefined
  const keys = allBindableKeys()
  const count = q.is_default ? keys.filter((k) => k.queue_id === null || k.queue_id === q.id).length : keys.filter((k) => k.queue_id === q.id).length
  const users = allBindableUsers()
  const userCount = q.is_default
    ? users.filter((u) => {
        const bound = userBindings.get(u.user_id)
        const bq = bound ? queues.find((x) => x.id === bound) : undefined
        return bound === undefined || bound === q.id || (bq !== undefined && !bq.enabled)
      }).length
    : users.filter((u) => userBindings.get(u.user_id) === q.id).length
  return {
    ...q,
    template_code: tpl?.code ?? '',
    template_name: tpl?.name ?? '',
    routing_policy_code: p?.code ?? '',
    routing_policy_name: p?.name ?? '',
    bound_key_count: count,
    bound_user_count: userCount
  }
}

function computeMockSharedWarnings(): {
  all: QoSSharedProviderWarning[]
  byModel: Map<number, QoSSharedProviderWarning[]>
  otherByModelAcc: Map<number, Map<number, { otherCM: number; otherCodes: string[] }>>
} {
  const models = mockCatalogModelsForQoS().filter((m) => m.status === 'published')
  const byAcc = new Map<
    number,
    { account_id: number; account_name: string; concurrency: number; models: Array<{ model_id: number; model_code: string; effective_cm: number; capped_cm: number; passthrough: boolean }> }
  >()
  for (const m of models) {
    for (const s of m.primary_sources) {
      let entry = byAcc.get(s.account_id)
      if (!entry) {
        entry = { account_id: s.account_id, account_name: s.account_name, concurrency: s.concurrency, models: [] }
        byAcc.set(s.account_id, entry)
      }
      if (!entry.models.some((x) => x.model_id === m.id)) {
        entry.models.push({
          model_id: m.id,
          model_code: m.code,
          effective_cm: m.effective_cm,
          capped_cm: m.capped_cm,
          passthrough: m.passthrough
        })
      }
    }
  }
  const all: QoSSharedProviderWarning[] = []
  const byModel = new Map<number, QoSSharedProviderWarning[]>()
  const otherByModelAcc = new Map<number, Map<number, { otherCM: number; otherCodes: string[] }>>()
  for (const entry of byAcc.values()) {
    if (entry.models.length < 2) continue
    const sum = entry.models.reduce((acc, x) => acc + (x.passthrough ? 0 : Math.max(0, x.effective_cm)), 0)
    const hasUnlimited = entry.models.some((x) => x.passthrough)
    for (const self of entry.models) {
      const others = entry.models.filter((x) => x.model_id !== self.model_id)
      const otherCM = others.reduce((acc, x) => acc + (x.passthrough ? 0 : Math.max(0, x.effective_cm)), 0)
      let mMap = otherByModelAcc.get(self.model_id)
      if (!mMap) {
        mMap = new Map()
        otherByModelAcc.set(self.model_id, mMap)
      }
      mMap.set(entry.account_id, { otherCM, otherCodes: others.map((x) => x.model_code) })
    }
    if (entry.concurrency > 0 && (sum > entry.concurrency || hasUnlimited)) {
      const w: QoSSharedProviderWarning = {
        account_id: entry.account_id,
        account_name: entry.account_name,
        provider_concurrency: entry.concurrency,
        sum_effective_cm: sum,
        has_unlimited_model: hasUnlimited,
        models: entry.models
      }
      all.push(w)
      for (const self of entry.models) {
        const list = byModel.get(self.model_id) ?? []
        list.push(w)
        byModel.set(self.model_id, list)
      }
    }
  }
  return { all, byModel, otherByModelAcc }
}

function buildModelDetail(modelId: number, fail: QoSCtx['fail']): QoSModelCapacityDetail {
  const model = mockCatalogModelsForQoS().find((m) => m.id === modelId)
  if (!model) fail(404, 'GATEX_QOS_MODEL_NOT_FOUND', 'catalog model not found')
  const m = model!
  const enabledQs = queues.filter((q) => q.enabled).sort((a, b) => Number(a.is_default) - Number(b.is_default) || a.priority - b.priority || a.id - b.id)
  const ovMap = modelOverrides.get(m.id)
  const specs = enabledQs.map((q) => {
    const ov = m.qos_override_enabled && ovMap ? ovMap.get(q.id) : undefined
    const minPct = m.qos_override_enabled ? (ov ? ov.min_pct : q.is_default ? q.min_pct : 0) : q.min_pct
    const maxPct = m.qos_override_enabled ? (ov ? ov.max_pct : q.max_pct) : q.max_pct
    const gMode: QoSWaitDepthMode = q.wait_depth_mode === 'fixed' ? 'fixed' : 'pct'
    const gVal = q.wait_depth_value ?? 50
    const ovMode = m.qos_override_enabled && ov?.wait_depth_mode ? ov.wait_depth_mode : null
    const ovVal = m.qos_override_enabled && ov?.wait_depth_mode ? (ov.wait_depth_value ?? 0) : null
    const effMode: QoSWaitDepthMode = ovMode ?? gMode
    const effVal = ovMode ? (ovVal ?? 0) : gVal
    return {
      queue: q,
      min_pct: minPct,
      max_pct: maxPct,
      gMode,
      gVal,
      ovMode,
      ovVal,
      effMode,
      effVal
    }
  })
  const alloc = allocateSlotsPreview(
    m.effective_cm,
    specs.map((s) => ({
      queue_id: s.queue.id,
      priority: s.queue.priority,
      min_pct: s.min_pct,
      max_pct: s.max_pct,
      is_default: s.queue.is_default
    }))
  )
  const sumHardMin = specs.reduce((acc, s) => {
    if (!s.queue.hard_reserve) return acc
    const a = alloc.get(s.queue.id)
    return acc + (a?.min_slots ?? 0)
  }, 0)
  const shared = computeMockSharedWarnings()
  const otherMap = shared.otherByModelAcc.get(m.id)
  return {
    model_id: m.id,
    model_code: m.code,
    capped_cm: m.capped_cm,
    raw_cm: m.raw_cm,
    effective_cm: m.effective_cm,
    passthrough: m.passthrough,
    qos_mode: m.qos_mode,
    global_mode: settings.global_mode,
    effective_mode: m.qos_mode === 'inherit' ? settings.global_mode : m.qos_mode,
    qos_override_enabled: m.qos_override_enabled,
    row_version: m.row_version,
    primary_sources: m.primary_sources.map((s) => {
      const info = otherMap?.get(s.account_id)
      return {
        ...s,
        shared_other_cm: info?.otherCM,
        shared_model_codes: info?.otherCodes
      }
    }),
    shared_provider_warnings: shared.byModel.get(m.id),
    isolation_warnings: [],
    allocations: specs.map((s) => {
      const a = alloc.get(s.queue.id) ?? { min_slots: 0, max_slots: 0 }
      const hardEff = isHardReserveEffective(m.effective_cm, a.min_slots, s.queue.hard_reserve, sumHardMin)
      return {
        queue_id: s.queue.id,
        queue_code: s.queue.code,
        queue_name: s.queue.name,
        priority: s.queue.priority,
        is_default: s.queue.is_default,
        min_pct: s.min_pct,
        max_pct: s.max_pct,
        effective_min_slots: a.min_slots,
        effective_max_slots: a.max_slots,
        global_min_pct: s.queue.min_pct,
        global_max_pct: s.queue.max_pct,
        hard_reserve: hardEff,
        hard_reserve_configured: s.queue.hard_reserve,
        wait_depth_mode: s.ovMode,
        wait_depth_value: s.ovVal,
        global_wait_depth_mode: s.gMode,
        global_wait_depth_value: s.gVal,
        effective_wait_depth_mode: s.effMode,
        effective_wait_depth_value: s.effVal,
        effective_wait_depth: computeWaitDepthPreview(a.max_slots, s.effMode, s.effVal, s.queue.overflow_mode),
        per_key_max: s.queue.per_key_max,
        per_user_max: s.queue.per_user_max ?? 0,
        max_wait_seconds: s.queue.max_wait_seconds,
        overflow_mode: s.queue.overflow_mode
      }
    })
  }
}

export function qosRoutes(ctx: QoSCtx): Record<string, Handler> {
  const admin = (c: Req): void => {
    if (!ctx.platform(c)) ctx.fail(403, 'GATEX_FORBIDDEN', 'platform administrator only')
  }
  const invalid = (field: string, reason: string): never =>
    ctx.fail(400, 'GATEX_QOS_INVALID_INPUT', `invalid ${field}: ${reason}`, { field, reason })
  const firstId = (c: Req, seg: string): number => Number(new RegExp(`/${seg}/(\\d+)`).exec(String(c.url ?? ''))?.[1])
  const secondKeyId = (c: Req): number => Number(/\/keys\/(\d+)/.exec(String(c.url ?? ''))?.[1])
  const secondUserId = (c: Req): number => Number(/\/users\/(\d+)/.exec(String(c.url ?? ''))?.[1])
  const q = (c: Req) => (c.params ?? {}) as Record<string, unknown>

  const checkPolicy = (pid: number | null): void => {
    if (pid === null) return
    if (!mockRoutingPolicies().some((p) => p.id === pid)) ctx.fail(404, 'GATEX_QOS_POLICY_NOT_FOUND', 'routing policy not found')
  }
  const validateWaitDepth = (modeRaw: unknown, valRaw: unknown, fieldMode = 'wait_depth_mode', fieldVal = 'wait_depth_value'): { mode: QoSWaitDepthMode; val: number } => {
    const mode = modeRaw === undefined || modeRaw === null || modeRaw === '' ? 'pct' : str(modeRaw).toLowerCase()
    if (!(QOS_WAIT_DEPTH_MODES as readonly string[]).includes(mode)) invalid(fieldMode, 'must be pct or fixed')
    const val = valRaw === undefined || valRaw === null || valRaw === '' ? (mode === 'pct' ? 50 : 0) : Number(valRaw)
    if (!Number.isInteger(val) || val < 0 || (mode === 'pct' && val > QOS_LIMITS.maxWaitDepthPct)) {
      invalid(fieldVal, mode === 'pct' ? 'must be 0..500' : 'must be >= 0')
    }
    return { mode: mode as QoSWaitDepthMode, val }
  }
  const validateCommon = (priority: number, waitSec: number, overflow: string, minPct: number, maxPct: number, perKey: number, perUser: number, isl: number, osl: number, cacheHit: number): QoSOverflowMode => {
    if (!Number.isInteger(priority) || priority < 1 || priority > 4) invalid('priority', 'must be 1..4')
    if (!Number.isInteger(waitSec) || waitSec < QOS_LIMITS.minWaitSeconds || waitSec > QOS_LIMITS.maxWaitSeconds) invalid('max_wait_seconds', 'must be 1..300')
    if (!(QOS_OVERFLOW_MODES as readonly string[]).includes(overflow)) invalid('overflow_mode', 'invalid overflow mode')
    if (!Number.isInteger(minPct) || minPct < 0 || minPct > 100) invalid('min_pct', 'must be 0..100')
    if (!Number.isInteger(maxPct) || maxPct < minPct || maxPct > 100) invalid('max_pct', 'must be >= min_pct and <= 100')
    if (!Number.isInteger(perKey) || perKey < 0) invalid('per_key_max', 'must be >= 0')
    if (!Number.isInteger(perUser) || perUser < 0) invalid('per_user_max', 'must be >= 0')
    if (!Number.isInteger(isl) || isl < 0) invalid('profile_isl', 'must be >= 0')
    if (!Number.isInteger(osl) || osl < 0) invalid('profile_osl', 'must be >= 0')
    if (!Number.isInteger(cacheHit) || cacheHit < 0 || cacheHit > 100) invalid('profile_cache_hit_pct', 'must be 0..100')
    return overflow as QoSOverflowMode
  }
  const billingMultiplier = (raw: unknown, current: number): number => {
    if (raw === undefined || raw === null) return current
    if (!isQoSBillingMultiplier(raw)) invalid('billing_multiplier', 'must be between 0.10 and 10.00 with at most 2 decimal places')
    return Math.round((raw as number) * 100) / 100
  }

  return {
    'GET /gatex/admin/qos/settings': (c): QoSSettings => {
      admin(c)
      return { ...settings }
    },
    'PUT /gatex/admin/qos/settings': (c, raw): QoSSettings => {
      admin(c)
      const mode = isObject(raw) ? str(raw.global_mode) : ''
      if (!(QOS_MODES as readonly string[]).includes(mode)) invalid('global_mode', 'must be off, shadow or enforce')
      settings = { global_mode: mode as QoSGlobalMode, updated_at: nowIso() }
      return { ...settings }
    },
    'GET /gatex/admin/qos/metrics': (c): QoSMetricsSnapshot => {
      admin(c)
      const shared = computeMockSharedWarnings()
      const today = new Date().toISOString().slice(0, 10)
      const models = mockCatalogModelsForQoS().map((m) => {
        const d = buildModelDetail(m.id, ctx.fail)
        return {
          model_id: m.id,
          model_code: m.code,
          effective_cm: d.effective_cm,
          raw_cm: d.raw_cm,
          passthrough: d.passthrough,
          debounce_pending: false,
          effective_mode: d.effective_mode,
          qos_override_enabled: d.qos_override_enabled,
          inflight_total: d.effective_cm > 0 ? Math.min(2, d.effective_cm) : 0,
          waiting_total: 0,
          cm_changes_total: 1,
          shared_provider_warnings: d.shared_provider_warnings,
          isolation_warnings: d.isolation_warnings,
          queues: d.allocations.map((a, idx) => {
            const qObj = queues.find((x) => x.id === a.queue_id)
            return {
              queue_id: a.queue_id,
              queue_code: a.queue_code,
              queue_name: a.queue_name,
              priority: a.priority,
              is_default: a.is_default,
              min_pct: a.min_pct,
              max_pct: a.max_pct,
              min_slots: a.effective_min_slots,
              max_slots: a.effective_max_slots,
              max_wait_depth: a.effective_wait_depth,
              overflow_mode: a.overflow_mode,
              per_user_max: a.per_user_max,
              group_tag: qObj?.group_tag ?? '',
              hard_reserve: a.hard_reserve,
              hard_reserve_configured: a.hard_reserve_configured,
              inflight: idx === 0 && d.effective_cm > 0 ? 1 : 0,
              waiting: 0,
              admitted_total: 42 - idx * 8,
              enqueued_total: 3,
              timeout_total: 0,
              overflow_total: 0,
              queue_full_total: 0,
              rejected_total: 0,
              timeout_rejected_total: 0,
              busy_rejected_total: 0,
              no_capacity_rejected_total: 0,
              shadow_total: d.effective_mode === 'shadow' ? 10 : 0,
              shadow_would_block_total: d.effective_mode === 'shadow' ? 1 : 0,
              shadow_would_block_rate: d.effective_mode === 'shadow' ? 0.1 : 0,
              wait_p50_ms: 12,
              wait_p95_ms: 48
            }
          })
        }
      })
      return {
        global_mode: settings.global_mode,
        collected_at: nowIso(),
        stats_scope: 'cluster_daily',
        stats_date: today,
        shared_provider_warnings: shared.all,
        models
      }
    },
    'GET /gatex/admin/qos/queues': (c): QoSQueue[] => {
      admin(c)
      rebalanceDefault()
      return [...queues]
        .sort((a, b) => Number(a.is_default) - Number(b.is_default) || a.priority - b.priority || a.id - b.id)
        .map(enrichQueue)
    },
    'GET /gatex/admin/qos/queues/:id': (c): QoSQueue => {
      admin(c)
      const found = queues.find((x) => x.id === firstId(c, 'queues'))
      if (!found) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      return enrichQueue(found!)
    },
    'POST /gatex/admin/qos/queues': (c, raw) => {
      admin(c)
      const b = isObject(raw) ? raw : {}
      const code = normalizeQueueCode(str(b.code))
      const name = str(b.name)
      const desc = str(b.description)
      if (!code || !QOS_QUEUE_CODE_RE.test(code)) invalid('code', 'invalid code')
      if (!name || name.length > QOS_LIMITS.nameMax) invalid('name', 'invalid name')
      if (queues.some((x) => x.code.toLowerCase() === code.toLowerCase())) ctx.fail(409, 'GATEX_QOS_QUEUE_CODE_TAKEN', 'queue code taken')
      if (queues.some((x) => x.name === name)) ctx.fail(409, 'GATEX_QOS_QUEUE_NAME_TAKEN', 'queue name taken')

      const minPct = Number(b.min_pct ?? 0)
      const maxPct = Number(b.max_pct ?? 100)
      const wd = validateWaitDepth(b.wait_depth_mode, b.wait_depth_value)
      const groupTag = str(b.group_tag)
      if (groupTag.length > QOS_LIMITS.groupTagMax) invalid('group_tag', 'too long')
      const overflow = validateCommon(
        Number(b.priority ?? 3),
        Number(b.max_wait_seconds ?? 10),
        str(b.overflow_mode || 'retry_pool'),
        minPct,
        maxPct,
        Number(b.per_key_max ?? 0),
        Number(b.per_user_max ?? 0),
        Number(b.profile_isl ?? 0),
        Number(b.profile_osl ?? 0),
        Number(b.profile_cache_hit_pct ?? 0)
      )
      const multiplier = billingMultiplier(b.billing_multiplier, QOS_DEFAULT_BILLING_MULTIPLIER)
      const enabled = b.enabled !== false
      const existingSum = queues.filter((x) => x.enabled && !x.is_default).reduce((s, x) => s + x.min_pct, 0)
      if (enabled && existingSum + minPct > 100) ctx.fail(409, 'GATEX_QOS_MIN_PCT_EXCEEDED', 'sum of enabled non-default min_pct exceeds 100')

      const policyId = b.routing_policy_id ? Number(b.routing_policy_id) : null
      checkPolicy(policyId)
      const tplId = b.template_id ? Number(b.template_id) : null
      if (tplId && !templates.some((x) => x.id === tplId)) ctx.fail(404, 'GATEX_QOS_TEMPLATE_NOT_FOUND', 'template not found')

      const keyIDs = Array.isArray(b.api_key_ids) ? b.api_key_ids.map(Number) : []
      if (keyIDs.length > 0 && !enabled) invalid('enabled', 'cannot bind keys to disabled queue')
      const knownKeyIDs = new Set(allBindableKeys().map((k) => k.api_key_id))
      for (const kid of keyIDs) {
        if (!knownKeyIDs.has(kid)) ctx.fail(404, 'GATEX_QOS_API_KEY_NOT_FOUND', 'api key not found')
      }

      const now = nowIso()
      const created: QoSQueue = {
        id: ++seq.queue,
        code,
        name,
        description: desc,
        template_id: tplId,
        priority: Number(b.priority),
        max_wait_seconds: Number(b.max_wait_seconds),
        wait_depth_mode: wd.mode,
        wait_depth_value: wd.val,
        overflow_mode: overflow,
        min_pct: minPct,
        max_pct: maxPct,
        hard_reserve: !!b.hard_reserve,
        per_key_max: Number(b.per_key_max ?? 0),
        per_user_max: Number(b.per_user_max ?? 0),
        group_tag: groupTag,
        routing_policy_id: policyId,
        profile_isl: Number(b.profile_isl ?? 0),
        profile_osl: Number(b.profile_osl ?? 0),
        profile_cache_hit_pct: Number(b.profile_cache_hit_pct ?? 0),
        billing_multiplier: multiplier,
        enabled,
        is_default: false,
        bound_key_count: 0,
        created_at: now,
        updated_at: now
      }
      queues.push(created)
      const kb = ensureKeyBindings()
      for (const kid of keyIDs) {
        const prev = kb.get(kid)
        kb.set(kid, {
          queue_id: created.id,
          is_vip: prev?.is_vip ?? false,
          vip_granted_at: prev?.vip_granted_at ?? null,
          per_key_max_override: prev?.per_key_max_override ?? null,
          routing_policy_id: prev?.routing_policy_id ?? null
        })
      }
      rebalanceDefault()
      syncPolicyRefsToRoutingMock()
      return ctx.reply(201, enrichQueue(created))
    },
    'PUT /gatex/admin/qos/queues/:id': (c, raw): QoSQueue => {
      admin(c)
      const target = queues.find((x) => x.id === firstId(c, 'queues'))
      if (!target) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      const qRow = target!
      const b = isObject(raw) ? raw : {}

      if (b.code !== undefined) {
        const nextCode = normalizeQueueCode(str(b.code))
        if (!nextCode || !QOS_QUEUE_CODE_RE.test(nextCode)) invalid('code', 'invalid code')
        if (queues.some((x) => x.id !== qRow.id && x.code.toLowerCase() === nextCode.toLowerCase())) ctx.fail(409, 'GATEX_QOS_QUEUE_CODE_TAKEN', 'queue code taken')
        qRow.code = nextCode
      }
      const nextName = str(b.name)
      if (!nextName) invalid('name', 'required')
      if (queues.some((x) => x.id !== qRow.id && x.name === nextName)) ctx.fail(409, 'GATEX_QOS_QUEUE_NAME_TAKEN', 'queue name taken')

      const nextMin = b.min_pct !== undefined && b.min_pct !== null ? Number(b.min_pct) : qRow.min_pct
      if (b.min_pct !== undefined && b.min_pct !== null && qRow.is_default && nextMin !== qRow.min_pct) {
        ctx.fail(409, 'GATEX_QOS_DEFAULT_QUEUE_LOCKED', 'default queue min_pct is auto-balanced')
      }
      const nextMax = Number(b.max_pct ?? qRow.max_pct)
      const wd = validateWaitDepth(b.wait_depth_mode ?? qRow.wait_depth_mode, b.wait_depth_value ?? qRow.wait_depth_value)
      const nextGroupTag = b.group_tag !== undefined ? str(b.group_tag) : (qRow.group_tag ?? '')
      if (nextGroupTag.length > QOS_LIMITS.groupTagMax) invalid('group_tag', 'too long')
      const overflow = validateCommon(
        Number(b.priority ?? qRow.priority),
        Number(b.max_wait_seconds ?? qRow.max_wait_seconds),
        str(b.overflow_mode || qRow.overflow_mode),
        nextMin,
        nextMax,
        Number(b.per_key_max ?? qRow.per_key_max),
        Number(b.per_user_max ?? qRow.per_user_max ?? 0),
        Number(b.profile_isl ?? qRow.profile_isl),
        Number(b.profile_osl ?? qRow.profile_osl),
        Number(b.profile_cache_hit_pct ?? qRow.profile_cache_hit_pct)
      )
      if (qRow.enabled && !qRow.is_default) {
        const otherSum = queues.filter((x) => x.enabled && !x.is_default && x.id !== qRow.id).reduce((s, x) => s + x.min_pct, 0)
        if (otherSum + nextMin > 100) ctx.fail(409, 'GATEX_QOS_MIN_PCT_EXCEEDED', 'sum of enabled non-default min_pct exceeds 100')
      }
      const policyId = b.routing_policy_id ? Number(b.routing_policy_id) : null
      checkPolicy(policyId)
      const multiplier = billingMultiplier(b.billing_multiplier, qRow.billing_multiplier ?? QOS_DEFAULT_BILLING_MULTIPLIER)

      qRow.name = nextName
      qRow.description = str(b.description)
      qRow.template_id = b.template_id ? Number(b.template_id) : null
      qRow.priority = Number(b.priority)
      qRow.max_wait_seconds = Number(b.max_wait_seconds)
      qRow.wait_depth_mode = wd.mode
      qRow.wait_depth_value = wd.val
      qRow.overflow_mode = overflow
      if (!qRow.is_default) qRow.min_pct = nextMin
      qRow.max_pct = nextMax
      qRow.hard_reserve = !!b.hard_reserve
      qRow.per_key_max = Number(b.per_key_max ?? 0)
      qRow.per_user_max = Number(b.per_user_max ?? qRow.per_user_max ?? 0)
      qRow.group_tag = nextGroupTag
      qRow.routing_policy_id = policyId
      qRow.profile_isl = Number(b.profile_isl ?? 0)
      qRow.profile_osl = Number(b.profile_osl ?? 0)
      qRow.profile_cache_hit_pct = Number(b.profile_cache_hit_pct ?? 0)
      qRow.billing_multiplier = multiplier
      qRow.updated_at = nowIso()

      rebalanceDefault()
      syncPolicyRefsToRoutingMock()
      return enrichQueue(qRow)
    },
    'PATCH /gatex/admin/qos/queues/:id/status': (c, raw): QoSQueue => {
      admin(c)
      const target = queues.find((x) => x.id === firstId(c, 'queues'))
      if (!target) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      const qRow = target!
      if (!isObject(raw) || typeof raw.enabled !== 'boolean') invalid('enabled', 'boolean required')
      const enabled = (raw as { enabled: boolean }).enabled
      if (qRow.is_default && !enabled) ctx.fail(409, 'GATEX_QOS_DEFAULT_QUEUE_LOCKED', 'default queue cannot be disabled')
      if (enabled && !qRow.is_default) {
        const otherSum = queues.filter((x) => x.enabled && !x.is_default && x.id !== qRow.id).reduce((s, x) => s + x.min_pct, 0)
        if (otherSum + qRow.min_pct > 100) ctx.fail(409, 'GATEX_QOS_MIN_PCT_EXCEEDED', 'sum of enabled non-default min_pct exceeds 100')
      }
      qRow.enabled = enabled
      qRow.updated_at = nowIso()
      rebalanceDefault()
      syncPolicyRefsToRoutingMock()
      return enrichQueue(qRow)
    },
    'DELETE /gatex/admin/qos/queues/:id': (c) => {
      admin(c)
      const id = firstId(c, 'queues')
      const target = queues.find((x) => x.id === id)
      if (!target) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      if (target!.is_default) ctx.fail(409, 'GATEX_QOS_DEFAULT_QUEUE_LOCKED', 'default queue cannot be deleted')
      queues = queues.filter((x) => x.id !== id)
      ensureKeyBindings().forEach((b) => {
        if (b.queue_id === id) b.queue_id = null
      })
      userBindings.forEach((qid, uid) => {
        if (qid === id) userBindings.delete(uid)
      })
      modelOverrides.forEach((m) => m.delete(id))
      rebalanceDefault()
      syncPolicyRefsToRoutingMock()
      return { deleted: true }
    },
    'POST /gatex/admin/qos/queues/:id/keys': (c, raw) => {
      admin(c)
      const qid = firstId(c, 'queues')
      const target = queues.find((x) => x.id === qid)
      if (!target) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      if (!target!.enabled) invalid('queue_id', 'cannot assign keys to disabled queue')
      const b = isObject(raw) ? raw : {}
      const mode = str(b.mode || 'add').toLowerCase()
      if (mode !== 'add' && mode !== 'replace') invalid('mode', 'must be add or replace')
      const keyIDs = Array.isArray(b.api_key_ids) ? b.api_key_ids.map(Number) : []
      const known = new Set(allBindableKeys().map((k) => k.api_key_id))
      for (const kid of keyIDs) {
        if (!known.has(kid)) ctx.fail(404, 'GATEX_QOS_API_KEY_NOT_FOUND', 'api key not found')
      }
      const kb = ensureKeyBindings()
      if (mode === 'replace') {
        kb.forEach((st) => {
          if (st.queue_id === qid) st.queue_id = null
        })
      }
      for (const kid of keyIDs) {
        const prev = kb.get(kid)
        kb.set(kid, {
          queue_id: qid,
          is_vip: prev?.is_vip ?? false,
          vip_granted_at: prev?.vip_granted_at ?? null,
          per_key_max_override: prev?.per_key_max_override ?? null,
          routing_policy_id: prev?.routing_policy_id ?? null
        })
      }
      return { bound: true }
    },
    'DELETE /gatex/admin/qos/queues/:id/keys/:id': (c) => {
      admin(c)
      const qid = firstId(c, 'queues')
      const kid = secondKeyId(c)
      if (!queues.some((x) => x.id === qid)) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      const st = ensureKeyBindings().get(kid)
      if (st && st.queue_id === qid) st.queue_id = null
      return { unbound: true }
    },
    'GET /gatex/admin/qos/keys': (c) => {
      admin(c)
      const p = q(c)
      const search = str(p.search).toLowerCase()
      const teamId = p.team_id !== undefined && p.team_id !== '' ? Number(p.team_id) : 0
      const unbound = p.unbound === '1' || p.unbound === 'true'
      const assignableFor = p.assignable_for_queue_id !== undefined && p.assignable_for_queue_id !== '' ? Number(p.assignable_for_queue_id) : 0
      const queueId = p.queue_id !== undefined && p.queue_id !== '' ? Number(p.queue_id) : null
      const kb = ensureKeyBindings()
      let items = allBindableKeys()
      if (teamId > 0) items = items.filter((k) => k.team_id === teamId)
      if (unbound && assignableFor > 0) {
        items = items.filter((k) => {
          const explicit = kb.get(k.api_key_id)?.queue_id ?? null
          const eq = explicit ? queues.find((x) => x.id === explicit && x.enabled) : undefined
          return !eq || eq.id !== assignableFor
        })
      } else if (unbound) {
        const defId = queues.find((x) => x.is_default)?.id
        items = items.filter((k) => k.queue_id === null || (defId !== undefined && k.queue_id === defId))
      } else if (queueId === 0) items = items.filter((k) => k.queue_id === null)
      else if (queueId !== null && queueId > 0) {
        items = items.filter((k) => {
          const explicit = kb.get(k.api_key_id)?.queue_id ?? null
          if (explicit === queueId) return true
          return !!(k.inherited_from_user && k.queue_id === queueId)
        })
      }
      if (search) {
        items = items.filter((k) =>
          [k.key_name, k.masked_key, k.user_display_name, k.user_email, k.team_name].some((s) => s.toLowerCase().includes(search))
        )
      }
      const page = Math.max(1, Number(p.page) || 1)
      const pageSize = Math.min(100, Math.max(1, Number(p.page_size) || 20))
      return {
        items: items.slice((page - 1) * pageSize, page * pageSize),
        total: items.length,
        page,
        page_size: pageSize,
        pages: Math.max(1, Math.ceil(items.length / pageSize))
      }
    },
    'POST /gatex/admin/qos/queues/:id/users': (c, raw) => {
      admin(c)
      const qid = firstId(c, 'queues')
      const target = queues.find((x) => x.id === qid)
      if (!target) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      if (!target!.enabled) invalid('queue_id', 'cannot assign users to disabled queue')
      const b = isObject(raw) ? raw : {}
      const mode = str(b.mode || 'add').toLowerCase()
      if (mode !== 'add' && mode !== 'replace') invalid('mode', 'must be add or replace')
      const userIDs = Array.isArray(b.user_ids) ? b.user_ids.map(Number) : []
      const known = new Set(mockPersons().map((u) => u.id))
      for (const uid of userIDs) {
        if (!known.has(uid)) ctx.fail(404, 'GATEX_QOS_USER_NOT_FOUND', 'user not found')
      }
      if (mode === 'replace') {
        userBindings.forEach((v, k) => {
          if (v === qid) userBindings.delete(k)
        })
      }
      for (const uid of userIDs) {
        userBindings.set(uid, qid)
      }
      return { bound: true }
    },
    'DELETE /gatex/admin/qos/queues/:id/users/:id': (c) => {
      admin(c)
      const qid = firstId(c, 'queues')
      const uid = secondUserId(c)
      if (!queues.some((x) => x.id === qid)) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
      if (userBindings.get(uid) === qid) userBindings.delete(uid)
      return { unbound: true }
    },
    'GET /gatex/admin/qos/users': (c) => {
      admin(c)
      const p = q(c)
      const search = str(p.search).toLowerCase()
      const unbound = p.unbound === '1' || p.unbound === 'true'
      const assignableFor = p.assignable_for_queue_id !== undefined && p.assignable_for_queue_id !== '' ? Number(p.assignable_for_queue_id) : 0
      const queueId = p.queue_id !== undefined && p.queue_id !== '' ? Number(p.queue_id) : null
      let items = allBindableUsers()
      if (assignableFor > 0) {
        items = items.filter((u) => userBindings.get(u.user_id) !== assignableFor)
      } else if (unbound) {
        items = items.filter((u) => u.is_default)
      } else if (queueId !== null && queueId > 0) {
        items = items.filter((u) => userBindings.get(u.user_id) === queueId)
      }
      if (search) {
        items = items.filter((u) => [u.display_name, u.email, ...u.teams].some((s) => s.toLowerCase().includes(search)))
      }
      const page = Math.max(1, Number(p.page) || 1)
      const pageSize = Math.min(100, Math.max(1, Number(p.page_size) || 20))
      return {
        items: items.slice((page - 1) * pageSize, page * pageSize),
        total: items.length,
        page,
        page_size: pageSize,
        pages: Math.max(1, Math.ceil(items.length / pageSize))
      }
    },
    'GET /gatex/admin/qos/templates': (c): QoSTemplate[] => {
      admin(c)
      return templates.map(enrichTemplate)
    },
    'POST /gatex/admin/qos/templates': (c, raw) => {
      admin(c)
      const b = isObject(raw) ? raw : {}
      const code = str(b.code).toLowerCase()
      const name = str(b.name)
      if (!code || !QOS_CODE_RE.test(code)) invalid('code', 'invalid code')
      if (!name) invalid('name', 'required')
      if (templates.some((x) => x.code === code)) ctx.fail(409, 'GATEX_QOS_TEMPLATE_CODE_TAKEN', 'template code taken')
      if (templates.some((x) => x.name === name)) ctx.fail(409, 'GATEX_QOS_TEMPLATE_NAME_TAKEN', 'template name taken')
      const minPct = Number(b.default_min_pct ?? 10)
      const maxPct = Number(b.default_max_pct ?? 60)
      const wd = validateWaitDepth(b.default_wait_depth_mode, b.default_wait_depth_value, 'default_wait_depth_mode', 'default_wait_depth_value')
      const overflow = validateCommon(
        Number(b.default_priority ?? 3),
        Number(b.default_max_wait_seconds ?? 10),
        str(b.default_overflow_mode || 'retry_pool'),
        minPct,
        maxPct,
        0,
        Number(b.default_per_user_max ?? 0),
        Number(b.default_profile_isl ?? 0),
        Number(b.default_profile_osl ?? 0),
        Number(b.default_profile_cache_hit_pct ?? 0)
      )
      const polId = b.default_routing_policy_id ? Number(b.default_routing_policy_id) : null
      checkPolicy(polId)
      const now = nowIso()
      const tpl: QoSTemplate = {
        id: ++seq.tpl,
        code,
        name,
        description: str(b.description),
        default_priority: Number(b.default_priority ?? 3),
        default_max_wait_seconds: Number(b.default_max_wait_seconds ?? 10),
        default_wait_depth_mode: wd.mode,
        default_wait_depth_value: wd.val,
        default_per_user_max: Number(b.default_per_user_max ?? 0),
        default_overflow_mode: overflow,
        default_routing_policy_id: polId,
        default_profile_isl: Number(b.default_profile_isl ?? 0),
        default_profile_osl: Number(b.default_profile_osl ?? 0),
        default_profile_cache_hit_pct: Number(b.default_profile_cache_hit_pct ?? 0),
        default_min_pct: minPct,
        default_max_pct: maxPct,
        is_builtin: false,
        created_at: now,
        updated_at: now
      }
      templates.push(tpl)
      syncPolicyRefsToRoutingMock()
      return ctx.reply(201, enrichTemplate(tpl))
    },
    'PUT /gatex/admin/qos/templates/:id': (c, raw): QoSTemplate => {
      admin(c)
      const tpl = templates.find((x) => x.id === firstId(c, 'templates'))
      if (!tpl) ctx.fail(404, 'GATEX_QOS_TEMPLATE_NOT_FOUND', 'template not found')
      const t = tpl!
      const b = isObject(raw) ? raw : {}
      if (b.code !== undefined) {
        const nextCode = str(b.code).toLowerCase()
        if (!nextCode || !QOS_CODE_RE.test(nextCode)) invalid('code', 'invalid code')
        if (templates.some((x) => x.id !== t.id && x.code === nextCode)) ctx.fail(409, 'GATEX_QOS_TEMPLATE_CODE_TAKEN', 'template code taken')
        t.code = nextCode
      }
      const nextName = str(b.name)
      if (!nextName) invalid('name', 'required')
      if (templates.some((x) => x.id !== t.id && x.name === nextName)) ctx.fail(409, 'GATEX_QOS_TEMPLATE_NAME_TAKEN', 'template name taken')
      const minPct = Number(b.default_min_pct ?? t.default_min_pct)
      const maxPct = Number(b.default_max_pct ?? t.default_max_pct)
      const wd = validateWaitDepth(b.default_wait_depth_mode ?? t.default_wait_depth_mode, b.default_wait_depth_value ?? t.default_wait_depth_value, 'default_wait_depth_mode', 'default_wait_depth_value')
      const overflow = validateCommon(
        Number(b.default_priority ?? t.default_priority),
        Number(b.default_max_wait_seconds ?? t.default_max_wait_seconds),
        str(b.default_overflow_mode || t.default_overflow_mode),
        minPct,
        maxPct,
        0,
        Number(b.default_per_user_max ?? t.default_per_user_max ?? 0),
        Number(b.default_profile_isl ?? t.default_profile_isl),
        Number(b.default_profile_osl ?? t.default_profile_osl),
        Number(b.default_profile_cache_hit_pct ?? t.default_profile_cache_hit_pct)
      )
      const polId = b.default_routing_policy_id ? Number(b.default_routing_policy_id) : null
      checkPolicy(polId)

      t.name = nextName
      t.description = str(b.description)
      t.default_priority = Number(b.default_priority)
      t.default_max_wait_seconds = Number(b.default_max_wait_seconds)
      t.default_wait_depth_mode = wd.mode
      t.default_wait_depth_value = wd.val
      t.default_per_user_max = Number(b.default_per_user_max ?? t.default_per_user_max ?? 0)
      t.default_overflow_mode = overflow
      t.default_routing_policy_id = polId
      t.default_profile_isl = Number(b.default_profile_isl ?? 0)
      t.default_profile_osl = Number(b.default_profile_osl ?? 0)
      t.default_profile_cache_hit_pct = Number(b.default_profile_cache_hit_pct ?? 0)
      t.default_min_pct = minPct
      t.default_max_pct = maxPct
      t.updated_at = nowIso()
      syncPolicyRefsToRoutingMock()
      return enrichTemplate(t)
    },
    'DELETE /gatex/admin/qos/templates/:id': (c) => {
      admin(c)
      const id = firstId(c, 'templates')
      const tpl = templates.find((x) => x.id === id)
      if (!tpl) ctx.fail(404, 'GATEX_QOS_TEMPLATE_NOT_FOUND', 'template not found')
      templates = templates.filter((x) => x.id !== id)
      queues.forEach((qRow) => {
        if (qRow.template_id === id) qRow.template_id = null
      })
      syncPolicyRefsToRoutingMock()
      return { deleted: true }
    },
    'GET /gatex/admin/qos/vips': (c): QoSVIPList => {
      admin(c)
      const users: QoSVIPUser[] = []
      for (const p of mockPersons()) {
        const uv = getMockUserVIP(p.id)
        if (!uv.is_vip) continue
        const seedP = people.find((x) => x.id === p.id)
        const teamNames = (seedP?.members ?? [])
          .map((m) => seedTeams[m.team_id]?.name)
          .filter((x): x is string => !!x)
        users.push({
          user_id: p.id,
          email: p.email,
          display_name: p.display_name,
          status: p.status,
          is_vip: true,
          vip_granted_at: uv.vip_granted_at,
          teams: [...new Set(teamNames)]
        })
      }
      const keys: QoSVIPKey[] = allBindableKeys()
        .filter((k) => k.key_is_vip)
        .map((k) => ({
          api_key_id: k.api_key_id,
          key_name: k.key_name,
          masked_key: k.masked_key,
          status: k.status,
          team_id: k.team_id,
          team_name: k.team_name,
          user_email: k.user_email,
          queue_id: k.queue_id,
          queue_name: k.queue_name,
          is_vip: true,
          vip_granted_at: k.vip_granted_at ?? null
        }))
      return { users, keys }
    },
    'PATCH /gatex/admin/users/:id/vip': (c, raw) => {
      admin(c)
      const uid = firstId(c, 'users')
      if (!mockPersons().some((x) => x.id === uid)) ctx.fail(404, 'GATEX_QOS_USER_NOT_FOUND', 'user not found')
      if (!isObject(raw) || typeof raw.is_vip !== 'boolean') invalid('is_vip', 'boolean required')
      const next = (raw as { is_vip: boolean }).is_vip
      const prev = getMockUserVIP(uid)
      const grantedAt = next ? prev.vip_granted_at ?? nowIso() : null
      userVIPs.set(uid, { is_vip: next, vip_granted_at: grantedAt })
      return { user_id: uid, is_vip: next, vip_granted_at: grantedAt }
    },
    'PUT /gatex/admin/api-keys/:id/qos': (c, raw): QoSBindableKey => {
      admin(c)
      const kid = firstId(c, 'api-keys')
      if (!allBindableKeys().some((k) => k.api_key_id === kid)) ctx.fail(404, 'GATEX_QOS_API_KEY_NOT_FOUND', 'api key not found')
      const kb = ensureKeyBindings()
      const b = isObject(raw) ? raw : {}
      const cur: KeyBindingState = kb.get(kid) ?? {
        queue_id: null,
        is_vip: false,
        vip_granted_at: null,
        per_key_max_override: null,
        routing_policy_id: null
      }
      if (b.queue_id !== undefined) {
        const qid = b.queue_id === null ? 0 : Number(b.queue_id)
        if (qid <= 0) {
          cur.queue_id = null
        } else {
          const foundQ = queues.find((x) => x.id === qid)
          if (!foundQ) ctx.fail(404, 'GATEX_QOS_QUEUE_NOT_FOUND', 'qos queue not found')
          if (!foundQ!.enabled) invalid('queue_id', 'queue is disabled')
          cur.queue_id = qid
        }
      }
      if (typeof b.is_vip === 'boolean') {
        cur.is_vip = b.is_vip
        cur.vip_granted_at = b.is_vip ? cur.vip_granted_at ?? nowIso() : null
      }
      if (b.clear_per_key_max) {
        cur.per_key_max_override = null
      } else if (b.per_key_max_override !== undefined && b.per_key_max_override !== null) {
        const v = Number(b.per_key_max_override)
        if (!Number.isInteger(v) || v < 0) invalid('per_key_max_override', 'must be >= 0')
        cur.per_key_max_override = v
      }
      if (b.routing_policy_id !== undefined) {
        const pid = b.routing_policy_id === null ? null : Number(b.routing_policy_id)
        checkPolicy(pid)
        cur.routing_policy_id = pid
      }
      kb.set(kid, cur)
      syncPolicyRefsToRoutingMock()
      return allBindableKeys().find((k) => k.api_key_id === kid)!
    },
    'GET /gatex/admin/qos/models/:id/overrides': (c): QoSModelCapacityDetail => {
      admin(c)
      return buildModelDetail(firstId(c, 'models'), ctx.fail)
    },
    'PUT /gatex/admin/qos/models/:id/overrides': (c, raw): QoSModelCapacityDetail => {
      admin(c)
      const modelId = firstId(c, 'models')
      const b = isObject(raw) ? raw : {}
      const rowVer = Number(b.row_version ?? 0)
      if (!Number.isInteger(rowVer) || rowVer <= 0) invalid('row_version', 'required')
      if (typeof b.qos_override_enabled !== 'boolean') invalid('qos_override_enabled', 'boolean required')
      const ovEnabled = b.qos_override_enabled as boolean

      const enabledQs = queues.filter((x) => x.enabled)
      const qMap = new Map(enabledQs.map((x) => [x.id, x]))
      const defQ = enabledQs.find((x) => x.is_default)

      const nextMap = new Map<number, MockOverrideEntry>()
      if (ovEnabled) {
        const items = Array.isArray(b.overrides) ? b.overrides : []
        let nonDefSum = 0
        for (const item of items) {
          if (!isObject(item)) invalid('overrides', 'invalid entry')
          const o = item as Record<string, unknown>
          const qid = Number(o.queue_id)
          const qObj = qMap.get(qid)
          if (!qObj) invalid('overrides', 'unknown or disabled queue_id')
          const mn = Number(o.min_pct)
          const mx = Number(o.max_pct)
          if (!Number.isInteger(mn) || mn < 0 || mn > 100) invalid('min_pct', 'must be 0..100')
          if (!Number.isInteger(mx) || mx < mn || mx > 100) invalid('max_pct', 'must be >= min_pct')
          let ovWDMode: QoSWaitDepthMode | null = null
          let ovWDVal: number | null = null
          const hasM = o.wait_depth_mode !== undefined && o.wait_depth_mode !== null && o.wait_depth_mode !== ''
          const hasV = o.wait_depth_value !== undefined && o.wait_depth_value !== null && o.wait_depth_value !== ''
          if (hasM !== hasV) invalid('wait_depth_mode', 'mode and value must be set together')
          if (hasM && hasV) {
            const wd = validateWaitDepth(o.wait_depth_mode, o.wait_depth_value)
            ovWDMode = wd.mode
            ovWDVal = wd.val
          }
          if (!qObj!.is_default) nonDefSum += mn
          nextMap.set(qid, { min_pct: mn, max_pct: mx, wait_depth_mode: ovWDMode, wait_depth_value: ovWDVal })
        }
        if (nonDefSum > 100) ctx.fail(409, 'GATEX_QOS_MIN_PCT_EXCEEDED', 'sum of non-default min_pct exceeds 100')
        for (const [qid, qObj] of qMap) {
          if (!nextMap.has(qid)) nextMap.set(qid, { min_pct: 0, max_pct: qObj.max_pct })
        }
        if (defQ) {
          const rem = 100 - nonDefSum
          const cur = nextMap.get(defQ.id) ?? { min_pct: rem, max_pct: defQ.max_pct }
          cur.min_pct = rem
          if (cur.max_pct < rem) cur.max_pct = rem
          nextMap.set(defQ.id, cur)
        }
      }

      const status = setMockCatalogOverrideEnabled(modelId, rowVer, ovEnabled)
      if (status === 'not_found') ctx.fail(404, 'GATEX_QOS_MODEL_NOT_FOUND', 'model not found')
      if (status === 'stale') ctx.fail(409, 'GATEX_QOS_MODEL_CHANGED', 'model changed concurrently')
      if (ovEnabled) modelOverrides.set(modelId, nextMap)

      return buildModelDetail(modelId, ctx.fail)
    },
    'GET /gatex/team/qos/summary': (c): TeamQoSSummary => {
      const a = ctx.actor(c)
      const teamKeys = allBindableKeys()
        .filter((k) => k.team_id === a.teamId)
        .map((k) => {
          const qObj = queues.find((x) => x.code === k.queue_code)
          return {
            api_key_id: k.api_key_id,
            key_name: k.key_name,
            masked_key: k.masked_key,
            status: k.status,
            queue_id: qObj?.id ?? 1,
            queue_code: k.queue_code,
            queue_name: k.queue_name,
            priority: qObj?.priority ?? 3,
            is_default: qObj?.is_default ?? true,
            is_vip: k.user_is_vip || k.key_is_vip,
            per_key_max: k.per_key_max_override ?? qObj?.per_key_max ?? 0
          }
        })
      const models = mockCatalogModelsForQoS()
        .filter((m) => m.status === 'published')
        .map((m) => ({
          model_code: m.code,
          effective_cm: m.effective_cm,
          passthrough: m.passthrough,
          effective_mode: (m.qos_mode === 'inherit' ? settings.global_mode : m.qos_mode) as QoSGlobalMode,
          inflight_total: m.effective_cm > 0 ? 1 : 0,
          waiting_total: 0
        }))
      return {
        team_id: a.teamId,
        global_mode: settings.global_mode,
        keys: teamKeys,
        models
      }
    }
  }
}

export { MockReply }
