/**
 * The forms of 私有化部署 and 接供应商: blank and loaded values, the checks the server makes (gatex/providers
 * providers.go, same field names), and the request bodies. Numbers are typed as text and checked here.
 */
import {
  CODE_RE,
  PROVIDER_LIMITS,
  type CreateProviderBody,
  type OpenAIProtocol,
  type ProviderItem,
  type ProviderRegion,
  type ProviderTier,
  type ReasoningMappings,
  type UpdateProviderBody
} from '@/api/providers'
import { codeOf, presetOf, presetProtocol, type VendorPreset } from './presets'
import { cloneMappings, hasAnyMapping, pruneConfig, takesReasoningMapping } from './reasoningMapping'

export interface ModelRow {
  /** Picked: sent. Preset rows start picked; a row added by hand is always picked. */
  on: boolean
  upstream: string
  code: string
  /** The code was typed: it no longer follows the upstream id. */
  codeTouched: boolean
  model_type: string
  context_window: string
  /** Added by hand: it can be removed. */
  manual: boolean
  /** Published from this account (provider.published_codes): its code and upstream model are fixed, it stays. */
  locked: boolean
}

export interface ScheduleForm {
  priority: string
  concurrency: string
  /** 权重; blank: the upstream falls back to the concurrency. */
  load_factor: string
  region: ProviderRegion
  performance_tier: ProviderTier
  ttft_p99_threshold_ms: string
  max_data_level: string
}

export interface SelfHostedForm extends ScheduleForm {
  name: string
  platform: string
  /** openai platform only, else ''. */
  openai_protocol: OpenAIProtocol | ''
  /** openai platform only: send requests without a user message with an empty one. */
  fill_missing_user: boolean
  /** Keyed by upstream chat model ID. */
  reasoning_mappings: ReasoningMappings
  base_url: string
  api_key: string
  metrics_url: string
  model: ModelRow
  /** Create only: a GPUStack deployment in AIStack; the server reads base_url and api_key from it. */
  aistack?: { connection_id: string; model_id: number } | null
}

export interface VendorForm extends ScheduleForm {
  preset: string
  name: string
  /** openai platform only, else ''. */
  openai_protocol: OpenAIProtocol | ''
  /** openai platform only: send requests without a user message with an empty one. */
  fill_missing_user: boolean
  /** Keyed by upstream chat model ID. */
  reasoning_mappings: ReasoningMappings
  base_url: string
  api_key: string
  models: ModelRow[]
  create_drafts: boolean
}

/** Field → message key under platform.providers.onboard.error. */
export type FormErrors = Record<string, string>

const schedule = (): ScheduleForm => ({
  priority: '1',
  concurrency: '3',
  load_factor: '',
  region: 'internal',
  performance_tier: 'normal',
  ttft_p99_threshold_ms: '',
  max_data_level: ''
})

export const blankModel = (manual = true): ModelRow => ({ on: true, upstream: '', code: '', codeTouched: false, model_type: 'chat', context_window: '', manual, locked: false })

export const blankSelfHosted = (): SelfHostedForm => ({ ...schedule(), concurrency: '8', name: '', platform: 'openai', openai_protocol: 'chat_completions', fill_missing_user: false, reasoning_mappings: {}, base_url: '', api_key: '', metrics_url: '', model: blankModel(false), aistack: null })

export const blankVendor = (): VendorForm => ({ ...schedule(), region: 'external', concurrency: '10', preset: '', name: '', openai_protocol: '', fill_missing_user: false, reasoning_mappings: {}, base_url: '', api_key: '', models: [], create_drafts: false })

/** The preset's models as rows, all picked. */
export const presetRows = (p: VendorPreset): ModelRow[] =>
  p.models.map((m) => ({ on: true, upstream: m.upstream, code: m.code ?? codeOf(m.upstream), codeTouched: false, model_type: m.model_type ?? 'chat', context_window: m.context_window ? String(m.context_window) : '', manual: false, locked: false }))

/** A preset fills the address, the protocol, the name while it is untouched, and the model list. */
export function applyPreset(f: VendorForm, id: string, nameTouched: boolean): void {
  const p = presetOf(id)
  if (!p) return
  f.preset = id
  f.base_url = p.base_url
  f.openai_protocol = p.platform === 'openai' ? presetProtocol(id) : ''
  if (!nameTouched) f.name = p.id === 'other' ? '' : p.label
  f.models = presetRows(p)
}

/** Another preset on an edit: its address (when it has one) and protocol; the models and the name stay. */
export function switchPreset(f: VendorForm, id: string): void {
  const p = presetOf(id)
  f.preset = id
  if (!p) return
  if (p.base_url) f.base_url = p.base_url
  if (p.platform === 'openai') f.openai_protocol = presetProtocol(id)
}

const scheduleOf = (p: ProviderItem): ScheduleForm => ({
  priority: String(p.priority),
  concurrency: String(p.concurrency),
  load_factor: p.load_factor ? String(p.load_factor) : '',
  region: p.provider.region || 'internal',
  performance_tier: p.provider.performance_tier || 'normal',
  ttft_p99_threshold_ms: p.provider.ttft_p99_threshold_ms ? String(p.provider.ttft_p99_threshold_ms) : '',
  max_data_level: p.provider.max_data_level ? String(p.provider.max_data_level) : ''
})

const rowOf = (m: ProviderItem['provider']['models'][number], published: Record<string, string>): ModelRow => ({
  on: true,
  upstream: m.upstream,
  code: m.code,
  codeTouched: true,
  model_type: m.model_type || 'chat',
  context_window: m.context_window ? String(m.context_window) : '',
  manual: true,
  locked: Object.prototype.hasOwnProperty.call(published, m.code)
})

const publishedOf = (p: ProviderItem): Record<string, string> => p.provider.published_codes ?? {}

const protocolOf = (p: ProviderItem): OpenAIProtocol | '' => (p.platform === 'openai' ? p.provider.openai_protocol || 'chat_completions' : '')

export function selfHostedFrom(p: ProviderItem): SelfHostedForm {
  const m = p.provider.models[0]
  return {
    ...scheduleOf(p),
    name: p.name,
    platform: p.platform,
    openai_protocol: protocolOf(p),
    fill_missing_user: !!p.provider.fill_missing_user,
    reasoning_mappings: cloneMappings(p.provider.reasoning_mappings),
    base_url: String(p.credentials?.base_url ?? ''),
    api_key: '',
    metrics_url: p.provider.metrics_url,
    model: m ? { ...rowOf(m, publishedOf(p)), manual: false } : blankModel(false),
    aistack: null
  }
}

export function vendorFrom(p: ProviderItem): VendorForm {
  const published = publishedOf(p)
  return {
    ...scheduleOf(p),
    preset: p.provider.vendor,
    name: p.name,
    openai_protocol: protocolOf(p),
    fill_missing_user: !!p.provider.fill_missing_user,
    reasoning_mappings: cloneMappings(p.provider.reasoning_mappings),
    base_url: String(p.credentials?.base_url ?? ''),
    api_key: '',
    models: p.provider.models.map((m) => rowOf(m, published)),
    create_drafts: false
  }
}

/**
 * The platform, account mode and vendor a vendor form sends. A create takes the preset's. An edit keeps the
 * stored mode and vendor name unless the admin picked another preset (of the same platform: it cannot change).
 */
export function vendorTarget(f: VendorForm, stored?: ProviderItem | null): { platform: string; account_mode?: string; vendor: string; vendor_name: string } {
  const p = presetOf(f.preset)
  if (!stored) return { platform: p?.platform ?? 'openai', ...(p?.account_mode ? { account_mode: p.account_mode } : {}), vendor: f.preset || 'other', vendor_name: p?.label ?? '' }
  const platform = stored.platform
  const storedMode = typeof stored.credentials?.account_mode === 'string' ? (stored.credentials.account_mode as string) : ''
  const changed = !!f.preset && f.preset !== stored.provider.vendor
  const mode = changed && p && p.platform === platform ? (p.account_mode ?? '') : storedMode
  const vendorName = changed ? (p?.label ?? stored.provider.vendor_name) : stored.provider.vendor_name || p?.label || ''
  return { platform, ...(mode ? { account_mode: mode } : {}), vendor: f.preset || stored.provider.vendor || 'other', vendor_name: vendorName }
}

/** The account serves traffic now: how many groups it is in. */
export const groupCount = (p: ProviderItem): number => p.group_ids?.length || p.groups?.length || 0

/** The edit changes what live requests are sent with: a new key, another address, another OpenAI protocol. */
export function changesCredentials(f: { api_key: string; base_url: string; openai_protocol: string }, stored: ProviderItem): boolean {
  if (f.api_key.trim()) return true
  if (f.base_url.trim() !== String(stored.credentials?.base_url ?? '').trim()) return true
  return stored.platform === 'openai' && f.openai_protocol !== protocolOf(stored)
}

const isInt = (s: string, min: number, max: number): boolean => /^\d+$/.test(s.trim()) && Number(s) >= min && Number(s) <= max

function checkUrl(e: FormErrors, field: string, v: string, required: boolean): void {
  const s = v.trim()
  if (!s) {
    if (required) e[field] = 'urlRequired'
    return
  }
  let ok = false
  try {
    const u = new URL(s)
    ok = (u.protocol === 'http:' || u.protocol === 'https:') && !!u.host && !u.username && !/\s/.test(s) && s.length <= PROVIDER_LIMITS.url
  } catch {
    ok = false
  }
  if (!ok) e[field] = 'urlInvalid'
}

function checkSchedule(e: FormErrors, f: ScheduleForm): void {
  if (!isInt(f.priority, 1, PROVIDER_LIMITS.priority)) e.priority = 'priorityInvalid'
  if (!isInt(f.concurrency, 1, PROVIDER_LIMITS.concurrency)) e.concurrency = 'concurrencyInvalid'
  if (f.load_factor.trim() && !isInt(f.load_factor, 1, PROVIDER_LIMITS.loadFactor)) e.load_factor = 'loadFactorInvalid'
  if (f.ttft_p99_threshold_ms.trim() && !isInt(f.ttft_p99_threshold_ms, 0, PROVIDER_LIMITS.ttftP99ThresholdMs)) {
    e.ttft_p99_threshold_ms = 'ttftP99Invalid'
  }
  if (f.max_data_level.trim() && !isInt(f.max_data_level, 0, PROVIDER_LIMITS.maxDataLevel)) {
    e.max_data_level = 'maxDataLevelInvalid'
  }
}

function checkModel(e: FormErrors, prefix: string, m: ModelRow, platform: string, seen: Set<string>): void {
  const code = m.code.trim().toLowerCase()
  const up = m.upstream.trim()
  if (!up) e[`${prefix}.upstream`] = 'upstreamRequired'
  else if (/[\s*]/.test(up) || up.length > PROVIDER_LIMITS.upstream) e[`${prefix}.upstream`] = 'upstreamInvalid'
  if (!code) e[`${prefix}.code`] = 'codeRequired'
  else if (!CODE_RE.test(code) || (platform === 'gemini' && code.includes('/'))) e[`${prefix}.code`] = 'codeInvalid'
  else if (seen.has(code)) e[`${prefix}.code`] = 'codeTwice'
  seen.add(code)
  if (m.context_window.trim() && !isInt(m.context_window, 0, PROVIDER_LIMITS.contextWindow)) e[`${prefix}.context_window`] = 'contextInvalid'
}

function checkName(e: FormErrors, name: string): void {
  if (!name.trim()) e.name = 'nameRequired'
  else if (name.trim().length > PROVIDER_LIMITS.name) e.name = 'nameTooLong'
}

function checkKey(e: FormErrors, key: string, required: boolean): void {
  if (!key.trim()) {
    if (required) e.api_key = 'apiKeyRequired'
  } else if (/\s/.test(key.trim()) || key.trim().length > PROVIDER_LIMITS.apiKey) e.api_key = 'apiKeyInvalid'
}

export function validateSelfHosted(f: SelfHostedForm, editing: boolean): FormErrors {
  const e: FormErrors = {}
  checkName(e, f.name)
  checkModel(e, 'models.0', f.model, f.platform, new Set())
  if (!f.aistack) {
    checkUrl(e, 'base_url', f.base_url, true)
    checkKey(e, f.api_key, !editing && f.openai_protocol !== 'passthrough')
  }
  checkUrl(e, 'metrics_url', f.metrics_url, false)
  checkSchedule(e, f)
  return e
}

/** Step 1 (where to connect and how to schedule), step 2 (models): the errors of one step. */
export function validateVendorStep(f: VendorForm, step: 1 | 2, editing: boolean, platform: string): FormErrors {
  const e: FormErrors = {}
  if (step === 1) {
    if (!f.preset) e.preset = 'presetRequired'
    checkName(e, f.name)
    checkUrl(e, 'base_url', f.base_url, true)
    checkKey(e, f.api_key, !editing)
    checkSchedule(e, f)
  } else {
    const picked = f.models.filter((m) => m.on)
    if (picked.length === 0) e.models = 'modelsRequired'
    else if (picked.length > PROVIDER_LIMITS.models) e.models = 'modelsTooMany'
    const seen = new Set<string>()
    f.models.forEach((m, i) => {
      if (m.on) checkModel(e, `models.${i}`, m, platform, seen)
    })
  }
  return e
}

export function validateVendor(f: VendorForm, editing: boolean, platform: string): FormErrors {
  return { ...validateVendorStep(f, 1, editing, platform), ...validateVendorStep(f, 2, editing, platform) }
}

/** Which step a field belongs to (a server refusal opens that step). */
export const stepOf = (field: string): 1 | 2 => (field.startsWith('models') ? 2 : 1)

const modelBody = (m: ModelRow) => ({ code: m.code.trim().toLowerCase(), upstream: m.upstream.trim(), model_type: m.model_type, context_window: m.context_window.trim() ? Number(m.context_window) : 0 })

/** No proxy is sent: a new account has none and an edited one keeps its own. */
const scheduleBody = (f: ScheduleForm) => ({
  priority: Number(f.priority),
  concurrency: Number(f.concurrency),
  load_factor: f.load_factor.trim() ? Number(f.load_factor) : 0,
  region: f.region,
  performance_tier: f.performance_tier,
  ttft_p99_threshold_ms: f.ttft_p99_threshold_ms.trim() ? Number(f.ttft_p99_threshold_ms) : 0,
  max_data_level: f.max_data_level.trim() ? Number(f.max_data_level) : 0
})

const protocolBody = (platform: string, protocol: OpenAIProtocol | ''): { openai_protocol?: OpenAIProtocol } => (platform === 'openai' && protocol ? { openai_protocol: protocol } : {})

/** The missing-user switch: an openai account's, never a passthrough one's (it has no Chat Completions path). */
export const takesFillMissingUser = (platform: string, protocol: OpenAIProtocol | ''): boolean => platform === 'openai' && protocol !== 'passthrough'

const fillBody = (platform: string, protocol: OpenAIProtocol | '', on: boolean): { fill_missing_user?: boolean } =>
  platform === 'openai' ? { fill_missing_user: on && takesFillMissingUser(platform, protocol) } : {}

function filteredMappings(platform: string, protocol: OpenAIProtocol | '', models: ModelRow[], raw: ReasoningMappings): ReasoningMappings {
  if (!takesReasoningMapping(platform, protocol)) return {}
  const chatUpstreams = new Set(models.filter((m) => m.on && m.model_type === 'chat' && m.upstream.trim()).map((m) => m.upstream.trim()))
  const out: ReasoningMappings = {}
  for (const [k, v] of Object.entries(raw)) {
    if (!chatUpstreams.has(k)) continue
    const pruned = pruneConfig(v)
    if (pruned) out[k] = pruned
  }
  return out
}

function reasoningMappingsBody(
  platform: string,
  protocol: OpenAIProtocol | '',
  models: ModelRow[],
  raw: ReasoningMappings,
  stored?: ProviderItem
): { reasoning_mappings?: ReasoningMappings } {
  const next = filteredMappings(platform, protocol, models, raw)
  if (!stored) {
    return hasAnyMapping(next) ? { reasoning_mappings: next } : {}
  }
  const hadStored = hasAnyMapping(stored.provider.reasoning_mappings)
  if (hasAnyMapping(next) || (hadStored && takesReasoningMapping(platform, protocol))) {
    return { reasoning_mappings: next }
  }
  return {}
}

export function selfHostedCreate(f: SelfHostedForm): CreateProviderBody {
  return {
    kind: 'self_hosted',
    name: f.name.trim(),
    platform: f.platform,
    ...protocolBody(f.platform, f.openai_protocol),
    ...fillBody(f.platform, f.openai_protocol, f.fill_missing_user),
    ...reasoningMappingsBody(f.platform, f.openai_protocol, [f.model], f.reasoning_mappings),
    base_url: f.aistack ? '' : f.base_url.trim(),
    api_key: f.aistack ? '' : f.api_key.trim(),
    metrics_url: f.metrics_url.trim(),
    models: [modelBody(f.model)],
    ...scheduleBody(f),
    ...(f.aistack ? { aistack: { ...f.aistack } } : {})
  }
}

export function selfHostedUpdate(f: SelfHostedForm, stored: ProviderItem): UpdateProviderBody {
  const key = f.api_key.trim()
  return {
    version: stored.provider.version,
    name: f.name.trim(),
    ...protocolBody(stored.platform, f.openai_protocol),
    ...fillBody(stored.platform, f.openai_protocol, f.fill_missing_user),
    ...reasoningMappingsBody(stored.platform, f.openai_protocol, [f.model], f.reasoning_mappings, stored),
    base_url: f.base_url.trim(),
    ...(key ? { api_key: key } : {}),
    metrics_url: f.metrics_url.trim(),
    models: [modelBody(f.model)],
    ...scheduleBody(f)
  }
}

/** The models sent, in the rows' order. A server field `models.N` names the N-th model SENT. */
const picked = (f: VendorForm): ModelRow[] => f.models.filter((m) => m.on)

/** The row of the N-th model sent, -1 if there is none. */
export function sentIndexToRow(f: VendorForm, n: number): number {
  let k = -1
  for (let i = 0; i < f.models.length; i++) {
    if (f.models[i].on) k++
    if (k === n) return i
  }
  return -1
}

export function vendorCreate(f: VendorForm): CreateProviderBody {
  const target = vendorTarget(f)
  return {
    kind: 'vendor',
    name: f.name.trim(),
    ...target,
    ...protocolBody(target.platform, f.openai_protocol),
    ...fillBody(target.platform, f.openai_protocol, f.fill_missing_user),
    ...reasoningMappingsBody(target.platform, f.openai_protocol, picked(f), f.reasoning_mappings),
    base_url: f.base_url.trim(),
    api_key: f.api_key.trim(),
    models: picked(f).map(modelBody),
    ...scheduleBody(f),
    ...(f.create_drafts ? { create_drafts: true } : {})
  }
}

export function vendorUpdate(f: VendorForm, stored: ProviderItem): UpdateProviderBody {
  const { platform, ...target } = vendorTarget(f, stored)
  const key = f.api_key.trim()
  return {
    version: stored.provider.version,
    name: f.name.trim(),
    ...target,
    ...protocolBody(platform, f.openai_protocol),
    ...fillBody(platform, f.openai_protocol, f.fill_missing_user),
    ...reasoningMappingsBody(platform, f.openai_protocol, picked(f), f.reasoning_mappings, stored),
    base_url: f.base_url.trim(),
    ...(key ? { api_key: key } : {}),
    models: picked(f).map(modelBody),
    ...scheduleBody(f)
  }
}

/** A server field of a vendor create or update, made the form's own (models.N counts the picked rows). */
export function vendorField(f: VendorForm, field: string): string {
  const m = /^models\.(\d+)\.(.+)$/.exec(field)
  if (!m) return field
  const row = sentIndexToRow(f, Number(m[1]))
  return row === -1 ? 'models' : `models.${row}.${m[2]}`
}
