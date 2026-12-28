/**
 * Pure helpers for per-upstream-model reasoning parameter mapping.
 * Validation mirrors backend/internal/pkg/reasoning/mapping.go so operators get
 * immediate inline feedback before saving.
 */
import {
  REASONING_CONDITIONS,
  type OpenAIProtocol,
  type ReasoningCondition,
  type ReasoningMappings,
  type ReasoningModelConfig,
  type ReasoningParameter,
  type ReasoningRule,
  type ReasoningRuleMode
} from '@/api/providers'

export const REASONING_PLATFORMS = ['openai', 'anthropic', 'kimi', 'zhipu', 'deepseek', 'minimax'] as const

export const REASONING_LIMITS = {
  maxParams: 16,
  maxPathLen: 128,
  maxPathSegments: 8,
  maxConfigBytes: 64 * 1024
} as const

export const SWITCH_CONDITIONS: readonly ReasoningCondition[] = ['disabled', 'enabled']
export const EFFORT_CONDITIONS: readonly ReasoningCondition[] = ['minimal', 'low', 'medium', 'high', 'xhigh', 'max']

const PATH_SEGMENT_RE = /^[A-Za-z_][A-Za-z0-9_]*$/
const FORBIDDEN_SEGMENTS = new Set(['__proto__', 'prototype', 'constructor'])
const PROTECTED_ROOTS = new Set([
  'model',
  'messages',
  'input',
  'prompt',
  'stream',
  'tools',
  'tool_choice',
  'functions',
  'function_call',
  'system',
  'instructions',
  'max_tokens',
  'max_completion_tokens',
  'max_output_tokens',
  'response_format',
  'text',
  'previous_response_id',
  'store',
  'modalities',
  'audio',
  'n',
  'user',
  'metadata',
  'api_key',
  'authorization',
  'headers'
])

export type ReasoningPresetId = 'qwen_sglang' | 'anthropic_thinking' | 'strip_disabled'

export interface ReasoningPreset {
  id: ReasoningPresetId
  rules: Partial<Record<ReasoningCondition, ReasoningRule>>
}

export const REASONING_PRESETS: readonly ReasoningPreset[] = [
  {
    id: 'qwen_sglang',
    rules: {
      disabled: {
        mode: 'replace',
        params: [{ path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: false }]
      },
      enabled: {
        mode: 'replace',
        params: [{ path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: true }]
      },
      low: {
        mode: 'replace',
        params: [
          { path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: true },
          { path: 'reasoning_effort', type: 'string', value: 'low' }
        ]
      },
      medium: {
        mode: 'replace',
        params: [
          { path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: true },
          { path: 'reasoning_effort', type: 'string', value: 'medium' }
        ]
      },
      high: {
        mode: 'replace',
        params: [
          { path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: true },
          { path: 'reasoning_effort', type: 'string', value: 'high' }
        ]
      }
    }
  },
  {
    id: 'anthropic_thinking',
    rules: {
      disabled: {
        mode: 'replace',
        params: [{ path: 'thinking.type', type: 'string', value: 'disabled' }]
      },
      low: {
        mode: 'replace',
        params: [
          { path: 'thinking.type', type: 'string', value: 'enabled' },
          { path: 'thinking.budget_tokens', type: 'number', value: 2048 }
        ]
      },
      medium: {
        mode: 'replace',
        params: [
          { path: 'thinking.type', type: 'string', value: 'enabled' },
          { path: 'thinking.budget_tokens', type: 'number', value: 8192 }
        ]
      },
      high: {
        mode: 'replace',
        params: [
          { path: 'thinking.type', type: 'string', value: 'enabled' },
          { path: 'thinking.budget_tokens', type: 'number', value: 16000 }
        ]
      }
    }
  },
  {
    id: 'strip_disabled',
    rules: {
      disabled: { mode: 'strip' }
    }
  }
]

export function takesReasoningMapping(platform: string, protocol: OpenAIProtocol | ''): boolean {
  if (!(REASONING_PLATFORMS as readonly string[]).includes(platform)) return false
  if (platform === 'openai' && protocol === 'passthrough') return false
  return true
}

export function cloneConfig(cfg?: ReasoningModelConfig | null): ReasoningModelConfig {
  const rules: Partial<Record<ReasoningCondition, ReasoningRule>> = {}
  if (cfg?.rules) {
    for (const cond of REASONING_CONDITIONS) {
      const r = cfg.rules[cond]
      if (!r || !r.mode || r.mode === 'default') continue
      rules[cond] = {
        mode: r.mode,
        ...(r.mode === 'replace' && r.params
          ? { params: r.params.map((p) => ({ path: p.path, type: p.type, value: p.value })) }
          : {})
      }
    }
  }
  return { schema_version: 1, rules }
}

export function cloneMappings(src?: ReasoningMappings | null): ReasoningMappings {
  const out: ReasoningMappings = {}
  if (!src) return out
  for (const [k, v] of Object.entries(src)) {
    const pruned = pruneConfig(v)
    if (pruned) out[k] = pruned
  }
  return out
}

export function pruneConfig(cfg?: ReasoningModelConfig | null): ReasoningModelConfig | null {
  if (!cfg?.rules) return null
  const rules: Partial<Record<ReasoningCondition, ReasoningRule>> = {}
  let count = 0
  for (const cond of REASONING_CONDITIONS) {
    const r = cfg.rules[cond]
    if (!r || !r.mode || r.mode === 'default') continue
    if (r.mode === 'strip') {
      rules[cond] = { mode: 'strip' }
      count++
    } else if (r.mode === 'replace') {
      const params: ReasoningParameter[] = (r.params ?? []).map((p) => ({
        path: p.path.trim(),
        type: p.type,
        value: p.type === 'string' && typeof p.value === 'string' ? p.value.trim() : p.value
      }))
      rules[cond] = { mode: 'replace', params }
      count++
    }
  }
  return count > 0 ? { schema_version: 1, rules } : null
}

export function activeRuleEntries(cfg?: ReasoningModelConfig | null): Array<{ condition: ReasoningCondition; rule: ReasoningRule }> {
  if (!cfg?.rules) return []
  const out: Array<{ condition: ReasoningCondition; rule: ReasoningRule }> = []
  for (const cond of REASONING_CONDITIONS) {
    const r = cfg.rules[cond]
    if (r && (r.mode === 'strip' || r.mode === 'replace')) {
      out.push({ condition: cond, rule: r })
    }
  }
  return out
}

export function activeRuleCount(cfg?: ReasoningModelConfig | null): number {
  return activeRuleEntries(cfg).length
}

export function hasAnyMapping(mappings?: ReasoningMappings | null): boolean {
  if (!mappings) return false
  return Object.values(mappings).some((c) => activeRuleCount(c) > 0)
}

export function formatParamChip(p: ReasoningParameter): string {
  const val = p.type === 'string' ? `"${String(p.value)}"` : String(p.value)
  return `${p.path} = ${val}`
}

export interface ValidationIssue {
  condition: ReasoningCondition
  paramIndex?: number
  key: string
  detail?: Record<string, string | number>
}

export function validateConfig(cfg: ReasoningModelConfig): ValidationIssue[] {
  const issues: ValidationIssue[] = []
  for (const cond of REASONING_CONDITIONS) {
    const rule = cfg.rules[cond]
    if (!rule || rule.mode === 'default') continue
    if (rule.mode === 'strip') {
      if (rule.params && rule.params.length > 0) {
        issues.push({ condition: cond, key: 'stripNoParams' })
      }
      continue
    }
    if (rule.mode !== 'replace') {
      issues.push({ condition: cond, key: 'unknownMode' })
      continue
    }
    const params = rule.params ?? []
    if (params.length === 0) {
      issues.push({ condition: cond, key: 'replaceNeedParam' })
      continue
    }
    if (params.length > REASONING_LIMITS.maxParams) {
      issues.push({ condition: cond, key: 'tooManyParams', detail: { max: REASONING_LIMITS.maxParams } })
      continue
    }
    const seen: string[] = []
    params.forEach((p, idx) => {
      const path = p.path.trim()
      if (!path) {
        issues.push({ condition: cond, paramIndex: idx, key: 'pathRequired' })
        return
      }
      if (path.length > REASONING_LIMITS.maxPathLen) {
        issues.push({ condition: cond, paramIndex: idx, key: 'pathTooLong' })
        return
      }
      const parts = path.split('.')
      if (parts.length > REASONING_LIMITS.maxPathSegments) {
        issues.push({ condition: cond, paramIndex: idx, key: 'pathTooDeep' })
        return
      }
      if (PROTECTED_ROOTS.has(parts[0].toLowerCase())) {
        issues.push({ condition: cond, paramIndex: idx, key: 'pathProtected', detail: { root: parts[0] } })
        return
      }
      if (parts.some((seg) => !PATH_SEGMENT_RE.test(seg) || FORBIDDEN_SEGMENTS.has(seg))) {
        issues.push({ condition: cond, paramIndex: idx, key: 'pathInvalid' })
        return
      }
      const conflict = seen.find((prev) => path === prev || path.startsWith(`${prev}.`) || prev.startsWith(`${path}.`))
      if (conflict) {
        issues.push({ condition: cond, paramIndex: idx, key: 'pathConflict', detail: { other: conflict } })
        return
      }
      seen.push(path)

      if (p.type === 'string') {
        if (typeof p.value !== 'string' || !p.value.trim()) {
          issues.push({ condition: cond, paramIndex: idx, key: 'stringRequired' })
        }
      } else if (p.type === 'boolean') {
        if (typeof p.value !== 'boolean') {
          issues.push({ condition: cond, paramIndex: idx, key: 'booleanRequired' })
        }
      } else if (p.type === 'number') {
        if (typeof p.value !== 'number' || !Number.isFinite(p.value)) {
          issues.push({ condition: cond, paramIndex: idx, key: 'numberRequired' })
        }
      } else {
        issues.push({ condition: cond, paramIndex: idx, key: 'typeInvalid' })
      }
    })
  }
  const pruned = pruneConfig(cfg)
  if (pruned) {
    const bytes = new TextEncoder().encode(JSON.stringify(pruned)).length
    if (bytes > REASONING_LIMITS.maxConfigBytes) {
      issues.push({ condition: 'disabled', key: 'configTooLarge' })
    }
  }
  return issues
}

function deleteLeafAndPrune(obj: Record<string, unknown>, path: string[]): void {
  if (path.length === 1) {
    delete obj[path[0]]
    return
  }
  const child = obj[path[0]]
  if (!child || typeof child !== 'object' || Array.isArray(child)) return
  deleteLeafAndPrune(child as Record<string, unknown>, path.slice(1))
  if (Object.keys(child as Record<string, unknown>).length === 0) {
    delete obj[path[0]]
  }
}

function setLeaf(obj: Record<string, unknown>, path: string[], value: unknown): void {
  if (path.length === 1) {
    const existing = obj[path[0]]
    if (existing !== undefined && existing !== null && typeof existing === 'object') return
    obj[path[0]] = value
    return
  }
  const existing = obj[path[0]]
  if (existing === undefined) {
    const child: Record<string, unknown> = {}
    obj[path[0]] = child
    setLeaf(child, path.slice(1), value)
    return
  }
  if (!existing || typeof existing !== 'object' || Array.isArray(existing)) return
  setLeaf(existing as Record<string, unknown>, path.slice(1), value)
}

export function sampleRequestForCondition(upstreamModel: string, condition: ReasoningCondition): Record<string, unknown> {
  const model = upstreamModel.trim() || 'your-model-id'
  if (condition === 'disabled') {
    return { model, reasoning_effort: 'none', messages: [{ role: 'user', content: '你好' }] }
  }
  if (condition === 'enabled') {
    return { model, thinking: { type: 'enabled' }, messages: [{ role: 'user', content: '你好' }] }
  }
  return { model, reasoning_effort: condition, messages: [{ role: 'user', content: '你好' }] }
}

/** Live JSON preview matching backend pkg/reasoning.Apply semantics. */
export function simulateRequest(
  upstreamModel: string,
  condition: ReasoningCondition,
  mode: ReasoningRuleMode,
  params: ReasoningParameter[]
): { before: Record<string, unknown>; after: Record<string, unknown> } {
  const before = sampleRequestForCondition(upstreamModel, condition)
  const after = JSON.parse(JSON.stringify(before)) as Record<string, unknown>

  if (mode === 'strip') {
    for (const p of [['reasoning_effort'], ['reasoning', 'effort'], ['output_config', 'effort'], ['thinking', 'type'], ['thinking', 'budget_tokens']]) {
      deleteLeafAndPrune(after, p)
    }
  } else if (mode === 'replace') {
    for (const p of [['reasoning_effort'], ['reasoning', 'effort'], ['output_config', 'effort'], ['thinking', 'type']]) {
      deleteLeafAndPrune(after, p)
    }
    if (condition === 'disabled') {
      deleteLeafAndPrune(after, ['thinking', 'budget_tokens'])
    }
    for (const param of params) {
      const path = param.path.trim()
      if (!path) continue
      const parts = path.split('.')
      if (parts.some((s) => !PATH_SEGMENT_RE.test(s) || FORBIDDEN_SEGMENTS.has(s))) continue
      if (PROTECTED_ROOTS.has(parts[0].toLowerCase())) continue
      const val = param.type === 'string' && typeof param.value === 'string' ? param.value.trim() : param.value
      setLeaf(after, parts, val)
    }
  }

  return { before, after }
}
