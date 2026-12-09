import { describe, expect, it } from 'vitest'
import type { ProviderItem } from '@/api/providers'
import {
  applyPreset,
  blankModel,
  blankSelfHosted,
  blankVendor,
  changesCredentials,
  groupCount,
  selfHostedFrom,
  selfHostedUpdate,
  sentIndexToRow,
  stepOf,
  switchPreset,
  validateSelfHosted,
  validateVendorStep,
  vendorCreate,
  vendorField,
  vendorFrom,
  vendorUpdate
} from '../providers/onboardForm'
import { codeOf, presetOf, VENDOR_PRESETS } from '../providers/presets'

describe('presets', () => {
  it('ids are valid vendor ids, unique; the CN vendors use upstream native platforms', () => {
    const ids = VENDOR_PRESETS.map((p) => p.id)
    expect(new Set(ids).size).toBe(ids.length)
    for (const id of ids) expect(id).toMatch(/^[a-z0-9-]{1,32}$/)
    const platformOf = (id: string) => VENDOR_PRESETS.find((p) => p.id === id)!.platform
    expect(['deepseek', 'minimax', 'zhipu', 'zhipu-coding-plan', 'moonshot'].map(platformOf)).toEqual(['deepseek', 'minimax', 'zhipu', 'zhipu', 'kimi'])
    expect(VENDOR_PRESETS.find((p) => p.id === 'zhipu-coding-plan')!.account_mode).toBe('coding')
    for (const p of VENDOR_PRESETS.filter((x) => !['deepseek', 'minimax', 'zhipu', 'kimi'].includes(x.platform))) expect(p.account_mode).toBeUndefined()
    // Every preset model makes a valid code.
    for (const p of VENDOR_PRESETS) for (const m of p.models) expect(codeOf(m.upstream)).toMatch(/^[a-z0-9][a-z0-9._/-]{0,127}$/)
  })

  it('codeOf lower-cases and dashes spaces and colons', () => {
    expect(codeOf(' Qwen/Qwen3-32B ')).toBe('qwen/qwen3-32b')
    expect(codeOf('llama3:70b')).toBe('llama3-70b')
  })
})

describe('vendor form', () => {
  it('a preset fills address, name (while untouched) and models; the body carries the picked models only', () => {
    const f = blankVendor()
    applyPreset(f, 'zhipu-coding-plan', false)
    expect(f.name).toBe('智谱 GLM Coding Plan（套餐）')
    expect(f.base_url).toBe('https://open.bigmodel.cn/api/coding/paas/v4')
    f.api_key = 'k'
    applyPreset(f, 'zhipu', true)
    expect(f.name).toBe('智谱 GLM Coding Plan（套餐）')
    f.models[1].on = false
    const body = vendorCreate(f)
    expect(body).toMatchObject({ kind: 'vendor', platform: 'zhipu', account_mode: 'payg', vendor: 'zhipu', vendor_name: '智谱 GLM（按量 API Key）' })
    expect(body.models.map((m) => m.code)).toEqual(['glm-4.6', 'embedding-3'])
    expect(body.models[1].model_type).toBe('embedding')
    expect(body).not.toHaveProperty('create_drafts')
  })

  it('a server field models.N names the N-th model sent, not the N-th row', () => {
    const f = blankVendor()
    applyPreset(f, 'openai', false)
    f.models[0].on = false
    expect(sentIndexToRow(f, 0)).toBe(1)
    expect(vendorField(f, 'models.1.code')).toBe('models.2.code')
    expect(vendorField(f, 'models.9.code')).toBe('models')
    expect(vendorField(f, 'base_url')).toBe('base_url')
  })

  it('step checks: a preset, codes unique among the picked rows, the gemini rule', () => {
    const f = blankVendor()
    expect(validateVendorStep(f, 1, false, 'openai')).toMatchObject({ preset: 'presetRequired', name: 'nameRequired', base_url: 'urlRequired', api_key: 'apiKeyRequired' })
    expect(validateVendorStep(f, 1, true, 'openai')).not.toHaveProperty('api_key')
    f.models = [
      { ...blankModel(), upstream: 'a', code: 'a' },
      { ...blankModel(), upstream: 'b', code: 'A' },
      { ...blankModel(), upstream: 'c', code: 'a', on: false }
    ]
    expect(validateVendorStep(f, 2, false, 'openai')).toEqual({ 'models.1.code': 'codeTwice' })
    f.models = [{ ...blankModel(), upstream: 'g', code: 'google/g' }]
    expect(validateVendorStep(f, 2, false, 'gemini')).toEqual({ 'models.0.code': 'codeInvalid' })
  })

  it('step 1 holds the scheduling: priority and weight run from 1, the weight may be blank', () => {
    const f = { ...blankVendor(), preset: 'openai', name: 'x', base_url: 'https://h/v1', api_key: 'k' }
    expect(validateVendorStep(f, 1, false, 'openai')).toEqual({})
    expect(validateVendorStep({ ...f, priority: '0' }, 1, false, 'openai')).toEqual({ priority: 'priorityInvalid' })
    expect(validateVendorStep({ ...f, priority: '10001', load_factor: '0' }, 1, false, 'openai')).toEqual({ priority: 'priorityInvalid', load_factor: 'loadFactorInvalid' })
    expect(validateVendorStep({ ...f, load_factor: '10001' }, 1, false, 'openai')).toEqual({ load_factor: 'loadFactorInvalid' })
    expect(validateVendorStep({ ...f, load_factor: '10000' }, 1, false, 'openai')).toEqual({})
    expect(stepOf('priority')).toBe(1)
    expect(stepOf('models.0.code')).toBe(2)
  })
})

describe('presets: Kimi Coding Plan and the OpenAI protocol', () => {
  it('Kimi Coding Plan is a coding preset on the kimi platform', () => {
    expect(presetOf('kimi-coding-plan')).toMatchObject({ platform: 'kimi', base_url: 'https://api.kimi.com/coding/v1', account_mode: 'coding', models: [{ upstream: 'kimi-for-coding', context_window: 262144 }] })
  })

  it('the OpenAI protocol a preset starts with', () => {
    const f = blankVendor()
    applyPreset(f, 'openai', false)
    expect(f.openai_protocol).toBe('responses')
    applyPreset(f, 'qwen', false)
    expect(f.openai_protocol).toBe('chat_completions')
    applyPreset(f, 'deepseek', false)
    expect(f.openai_protocol).toBe('')
  })
})

/** A stored vendor account as the list returns it. */
const stored = (over: Partial<ProviderItem> = {}, provider: Partial<ProviderItem['provider']> = {}): ProviderItem =>
  ({
    id: 4,
    name: 'kimi-coding',
    platform: 'kimi',
    type: 'apikey',
    credentials: { base_url: 'https://api.kimi.com/coding', account_mode: 'coding' },
    priority: 1,
    concurrency: 10,
    load_factor: null,
    proxy_id: null,
    group_ids: [],
    ...over,
    provider: { kind: 'vendor', vendor: 'moonshot', vendor_name: 'Moonshot Kimi', metrics_url: '', models: [{ code: 'kimi-for-coding', upstream: 'kimi-for-coding', model_type: 'chat', context_window: 0 }], needs_recovery: false, version: 'v1', openai_protocol: '', published_codes: {}, ...provider }
  }) as unknown as ProviderItem

describe('vendor edit', () => {
  it('an untouched preset keeps the stored account mode and vendor name; the version goes with it and no proxy is sent', () => {
    const p = stored({ proxy_id: 2 })
    const f = vendorFrom(p)
    expect(vendorUpdate(f, p)).toMatchObject({ version: 'v1', vendor: 'moonshot', vendor_name: 'Moonshot Kimi', account_mode: 'coding' })
    expect(vendorUpdate(f, p)).not.toHaveProperty('proxy_id')
    expect(vendorUpdate(f, p)).not.toHaveProperty('openai_protocol')
    // No stored mode: none is sent (the server keeps what it has).
    expect(vendorUpdate(f, stored({ credentials: { base_url: 'https://api.moonshot.cn/v1' } }))).not.toHaveProperty('account_mode')
  })

  it('another preset brings its address and mode', () => {
    const p = stored()
    const f = vendorFrom(p)
    switchPreset(f, 'kimi-coding-plan')
    expect(f.base_url).toBe('https://api.kimi.com/coding/v1')
    expect(vendorUpdate(f, p)).toMatchObject({ vendor: 'kimi-coding-plan', vendor_name: 'Kimi Coding Plan（套餐）', account_mode: 'coding', base_url: 'https://api.kimi.com/coding/v1' })
    switchPreset(f, 'moonshot')
    expect(vendorUpdate(f, p)).toMatchObject({ account_mode: 'coding' })
  })

  it('published codes lock their rows; neither a create nor an edit sends a proxy', () => {
    const p = stored({ platform: 'openai', credentials: { base_url: 'https://api.openai.com/v1' } }, { vendor: 'openai', openai_protocol: 'responses', published_codes: { 'kimi-for-coding': 'kimi-for-coding' } })
    const f = vendorFrom(p)
    expect(f.models[0].locked).toBe(true)
    expect(f.openai_protocol).toBe('responses')
    expect(vendorUpdate(f, p)).toMatchObject({ openai_protocol: 'responses' })
    expect(vendorUpdate(f, p)).not.toHaveProperty('proxy_id')
    const c = blankVendor()
    applyPreset(c, 'openai', false)
    expect(vendorCreate(c)).not.toHaveProperty('proxy_id')
    expect(vendorCreate(c)).toMatchObject({
      openai_protocol: 'responses',
      priority: 1,
      concurrency: 10,
      load_factor: 0,
      region: 'internal',
      performance_tier: 'normal',
      ttft_p99_threshold_ms: 0,
      max_data_level: 0
    })
  })

  it('validates and maps routing attributes (region, performance_tier, ttft_p99_threshold_ms, max_data_level)', () => {
    const f = {
      ...blankVendor(),
      preset: 'openai',
      name: 'ext',
      base_url: 'https://api.openai.com/v1',
      api_key: 'k',
      region: 'external' as const,
      performance_tier: 'fast' as const,
      ttft_p99_threshold_ms: '700000',
      max_data_level: '101'
    }
    expect(validateVendorStep(f, 1, false, 'openai')).toEqual({
      ttft_p99_threshold_ms: 'ttftP99Invalid',
      max_data_level: 'maxDataLevelInvalid'
    })
    f.ttft_p99_threshold_ms = '2500'
    f.max_data_level = '3'
    expect(validateVendorStep(f, 1, false, 'openai')).toEqual({})
    expect(vendorCreate(f)).toMatchObject({
      region: 'external',
      performance_tier: 'fast',
      ttft_p99_threshold_ms: 2500,
      max_data_level: 3
    })
  })

  it('what counts as a credentials change: a new key, another address, another OpenAI protocol', () => {
    const p = stored({ platform: 'openai', credentials: { base_url: 'https://api.openai.com/v1' }, group_ids: [2] }, { openai_protocol: 'responses' })
    const f = vendorFrom(p)
    expect(groupCount(p)).toBe(1)
    expect(changesCredentials(f, p)).toBe(false)
    expect(changesCredentials({ ...f, api_key: 'k' }, p)).toBe(true)
    expect(changesCredentials({ ...f, base_url: 'https://api.openai.com/v2' }, p)).toBe(true)
    expect(changesCredentials({ ...f, openai_protocol: 'chat_completions' }, p)).toBe(true)
  })
})

describe('self-hosted form', () => {
  it('starts on OpenAI Chat Completions; an edit sends the version and the protocol of an openai account only', () => {
    expect(blankSelfHosted()).toMatchObject({ platform: 'openai', openai_protocol: 'chat_completions', priority: '1', concurrency: '8', load_factor: '' })
    const p = stored({ platform: 'anthropic', credentials: { base_url: 'http://h' } }, { kind: 'self_hosted', vendor: '', vendor_name: '' })
    const body = selfHostedUpdate(selfHostedFrom(p), p)
    expect(body).toMatchObject({ version: 'v1', priority: 1, load_factor: 0 })
    expect(body).not.toHaveProperty('proxy_id')
    expect(body).not.toHaveProperty('openai_protocol')
  })

  it('needs a key on create only; the metrics address is optional but must be a URL', () => {
    const f = { ...blankSelfHosted(), name: 'x', base_url: 'http://h:8000/v1', model: { ...blankModel(false), upstream: 'm', code: 'm' } }
    expect(validateSelfHosted(f, false)).toEqual({ api_key: 'apiKeyRequired' })
    expect(validateSelfHosted(f, true)).toEqual({})
    expect(validateSelfHosted({ ...f, metrics_url: 'h:9000' }, true)).toEqual({ metrics_url: 'urlInvalid' })
    expect(validateSelfHosted({ ...f, base_url: 'https://u:p@h' }, true)).toEqual({ base_url: 'urlInvalid' })
  })
})
