/**
 * 安全防护 API 层：逐个方法断言请求路径、方法与参数。
 *
 * 这里只测「前端发了什么」——把 `@/api/http` 的 `http` 换成 vi.fn()，不经过 axios，
 * 也不碰 mock 后端。服务端行为由后端测试覆盖。
 */
import { beforeEach, describe, expect, it, vi, type Mock } from 'vitest'

// 只替换 http 实例：guard.ts 只从这里取 http，其余导出（拦截器、hooks）与本次测试无关。
vi.mock('@/api/http', () => ({
  http: { get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() }
}))

import { http } from '@/api/http'
import {
  MAX_BATCH_DELETE,
  MAX_BATCH_IMPORT,
  MAX_EVENT_RANGE_DAYS,
  MAX_SNAPSHOT_NOTE,
  MAX_UNANCHORED_REGEX,
  batchDeleteRules,
  batchImportRules,
  createRule,
  deleteKeyPolicy,
  deleteRule,
  dryRun,
  getAccountCompliance,
  getEvent,
  getGuardEventBody,
  getPolicy,
  getRule,
  getRuntime,
  isContentModerationCategory,
  listEvents,
  listKeyPolicies,
  listRules,
  listSnapshots,
  publishSnapshot,
  revealGuardEvent,
  updateAccountCompliance,
  updatePolicy,
  updateRule,
  updateRuleCategoryStatus,
  upsertKeyPolicy,
  type GuardPolicy,
  type GuardPolicyInput,
  type GuardRule,
  type GuardRuleInput,
  type GuardRuntimeStatus
} from '../guard'

const get = http.get as unknown as Mock
const put = http.put as unknown as Mock
const post = http.post as unknown as Mock
const del = http.delete as unknown as Mock

const A = '/gatex/admin/guard'

/** http 的响应信封在拦截器里已被拆成 `{ data }`，这里直接给拆好的形状。 */
const ok = <T>(data: T) => ({ data })

const policy: GuardPolicy = {
  enabled: true,
  fail_mode: 'fail_open',
  sensitive_level_threshold: 3,
  sensitive_default_action: 'warn',
  recalculate_level_after_mask: false,
  header_level_enabled: false,
  header_level_name: '',
  pii_enabled: true,
  attachment_enabled: false,
  attachment_config: { mime_prefixes: [], extensions: [], action: 'warn', data_level: 1 },
  block_http_status: 403,
  block_message: '',
  audit_sample_rate: 100,
  audit_retention_days: 90,
  audit_excerpt_mode: 'masked_context',
  policy_version: 4,
  active_snapshot_version: 7,
  updated_at: '2025-01-01T00:00:00Z',
  updated_by: 1
}

const policyInput: GuardPolicyInput = {
  policy_version: 4,
  enabled: true,
  fail_mode: 'fail_open',
  sensitive_level_threshold: 3,
  sensitive_default_action: 'warn',
  recalculate_level_after_mask: false,
  header_level_enabled: false,
  header_level_name: '',
  pii_enabled: true,
  attachment_enabled: false,
  attachment_config: { mime_prefixes: [], extensions: [], action: 'warn', data_level: 1 },
  block_http_status: 403,
  block_message: '',
  audit_sample_rate: 100,
  audit_retention_days: 90,
  audit_excerpt_mode: 'masked_context'
}

const rule: GuardRule = {
  id: 7,
  rule_type: 'keyword',
  category: 'pii',
  name: '手机号',
  pattern: '手机号',
  detector_code: '',
  anchor_prefix: '',
  match_mode: 'auto',
  action: 'mask',
  mask_style: 'keep_last_4',
  mask_replacement: '',
  data_level: 3,
  priority: 10,
  enabled: true,
  source: 'console',
  remark: '',
  version: 2,
  created_at: '2025-01-01T00:00:00Z',
  updated_at: '2025-01-01T00:00:00Z',
  created_by: 1,
  updated_by: 1
}

const ruleInput: GuardRuleInput = {
  rule_type: 'keyword',
  category: 'pii',
  name: '手机号',
  pattern: '手机号',
  detector_code: '',
  anchor_prefix: '',
  match_mode: 'auto',
  action: 'mask',
  mask_style: 'keep_last_4',
  mask_replacement: '',
  data_level: 3,
  priority: 10,
  enabled: true,
  remark: '',
  version: 2
}

const runtime: GuardRuntimeStatus = {
  ready: true,
  enabled: true,
  fail_mode: 'fail_open',
  snapshot_version: 7,
  policy_version: 4,
  loaded_rules: 12,
  keyword_count: 5,
  whitelist_count: 2,
  builtin_count: 4,
  regex_count: 1,
  ac_nodes: 30,
  key_policy_count: 0,
  last_reload_at: '2025-01-01T00:00:00Z',
  last_build_ms: 8,
  last_error: '',
  last_error_at: null,
  audit_queue_len: 0,
  audit_dropped_total: 0,
  audit_flushed_total: 10,
  audit_errors_total: 0,
  cache_l1_hits: 0,
  cache_l2_hits: 0,
  cache_misses: 0,
  cache_redis_errors: 0
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('guard 常量与后端校验保持一致', () => {
  it('批量与窗口上限', () => {
    expect(MAX_BATCH_DELETE).toBe(500)
    expect(MAX_BATCH_IMPORT).toBe(10000)
    expect(MAX_SNAPSHOT_NOTE).toBe(500)
    expect(MAX_EVENT_RANGE_DAYS).toBe(93)
    expect(MAX_UNANCHORED_REGEX).toBe(50)
  })
})

describe('guard 全局策略', () => {
  it('getPolicy: GET /guard/policy，返回 data', async () => {
    get.mockResolvedValueOnce(ok(policy))
    await expect(getPolicy()).resolves.toEqual(policy)
    expect(get).toHaveBeenCalledWith(`${A}/policy`, { signal: undefined })
  })

  it('updatePolicy: PUT /guard/policy，body 带 policy_version', async () => {
    put.mockResolvedValueOnce(ok(policy))
    await expect(updatePolicy(policyInput)).resolves.toEqual(policy)
    expect(put).toHaveBeenCalledWith(`${A}/policy`, policyInput, { signal: undefined })
    expect(put.mock.calls[0][1]).toMatchObject({ policy_version: 4 })
  })
})

describe('guard 规则库', () => {
  it('listRules: GET /guard/rules，空串与 undefined 被 clean 掉', async () => {
    const page = { items: [rule], total: 1, page: 1, page_size: 20, pages: 1 }
    get.mockResolvedValueOnce(ok(page))
    await expect(
      listRules({ page: 1, page_size: 20, rule_type: '', category: '', action: '', data_level: '', enabled: '', keyword: undefined })
    ).resolves.toEqual(page)
    expect(get).toHaveBeenCalledWith(`${A}/rules`, { params: { page: 1, page_size: 20 }, signal: undefined })
  })

  it('listRules: 有值的筛选条件原样带上', async () => {
    get.mockResolvedValueOnce(ok({ items: [], total: 0, page: 1, page_size: 20, pages: 0 }))
    await listRules({ page: 2, page_size: 50, rule_type: 'regex', category: 'secret', action: 'block', data_level: 5, enabled: false, keyword: '密码' })
    expect(get.mock.calls[0][1].params).toEqual({
      page: 2,
      page_size: 50,
      rule_type: 'regex',
      category: 'secret',
      action: 'block',
      data_level: 5,
      enabled: false,
      keyword: '密码'
    })
  })

  it('getRule: GET /guard/rules/:id', async () => {
    get.mockResolvedValueOnce(ok(rule))
    await expect(getRule(7)).resolves.toEqual(rule)
    expect(get).toHaveBeenCalledWith(`${A}/rules/7`, { signal: undefined })
  })

  it('createRule: POST /guard/rules', async () => {
    post.mockResolvedValueOnce(ok(rule))
    await expect(createRule(ruleInput)).resolves.toEqual(rule)
    expect(post).toHaveBeenCalledWith(`${A}/rules`, ruleInput, { signal: undefined })
  })

  it('updateRule: PUT /guard/rules/:id，body 带 version', async () => {
    put.mockResolvedValueOnce(ok(rule))
    await expect(updateRule(7, ruleInput)).resolves.toEqual(rule)
    expect(put).toHaveBeenCalledWith(`${A}/rules/7`, ruleInput, { signal: undefined })
    expect(put.mock.calls[0][1]).toMatchObject({ version: 2 })
  })

  it('deleteRule: DELETE /guard/rules/:id', async () => {
    del.mockResolvedValueOnce(ok(null))
    await expect(deleteRule(7)).resolves.toBeUndefined()
    expect(del).toHaveBeenCalledWith(`${A}/rules/7`, { signal: undefined })
  })

  it('batchDeleteRules: POST /guard/rules/batch-delete，body {ids}，返回 deleted', async () => {
    post.mockResolvedValueOnce(ok({ deleted: 3 }))
    await expect(batchDeleteRules([1, 2, 3])).resolves.toBe(3)
    expect(post).toHaveBeenCalledWith(`${A}/rules/batch-delete`, { ids: [1, 2, 3] }, { signal: undefined })
  })

  it('batchImportRules: POST /guard/rules/batch-import，body {items}', async () => {
    const result = { inserted: 1, updated: 1, total: 2 }
    post.mockResolvedValueOnce(ok(result))
    await expect(batchImportRules([ruleInput, ruleInput])).resolves.toEqual(result)
    expect(post).toHaveBeenCalledWith(`${A}/rules/batch-import`, { items: [ruleInput, ruleInput] }, { signal: undefined })
  })

  it('updateRuleCategoryStatus: PUT /guard/rules/category-status，body {category, enabled}，返回 updated', async () => {
    const result = { category: 'content_politics', enabled: false, updated: 320 }
    put.mockResolvedValueOnce(ok(result))
    await expect(updateRuleCategoryStatus('content_politics', false)).resolves.toEqual(result)
    expect(put).toHaveBeenCalledWith(`${A}/rules/category-status`, { category: 'content_politics', enabled: false })
  })
})

describe('guard 内容合规分类判定', () => {
  it('content_* 系列与 prompt_injection 是内容合规类', () => {
    for (const category of [
      'content_illegal',
      'content_politics',
      'content_violence',
      'content_porn',
      'content_abuse_en',
      'prompt_injection'
    ]) {
      expect(isContentModerationCategory(category)).toBe(true)
    }
  })

  it('数据定密类与空串不是内容合规类', () => {
    for (const category of ['pii', 'secret', 'classified', 'infra', 'general', '', 'content', 'contentx']) {
      expect(isContentModerationCategory(category)).toBe(false)
    }
  })
})

describe('guard 快照', () => {
  it('publishSnapshot: POST /guard/snapshots/publish，body {note}', async () => {
    const snapshot = {
      version: 8,
      rule_count: 12,
      checksum: 'abc',
      status: 'published' as const,
      note: '新增词表',
      published_at: '2025-01-01T00:00:00Z',
      published_by: 1,
      rolled_back_at: null,
      rolled_back_by: null
    }
    post.mockResolvedValueOnce(ok(snapshot))
    await expect(publishSnapshot('新增词表')).resolves.toEqual(snapshot)
    expect(post).toHaveBeenCalledWith(`${A}/snapshots/publish`, { note: '新增词表' }, { signal: undefined })
  })

  it('listSnapshots: GET /guard/snapshots，params {page, page_size}', async () => {
    const page = { items: [], total: 0, page: 2, page_size: 10, pages: 0 }
    get.mockResolvedValueOnce(ok(page))
    await expect(listSnapshots(2, 10)).resolves.toEqual(page)
    expect(get).toHaveBeenCalledWith(`${A}/snapshots`, { params: { page: 2, page_size: 10 }, signal: undefined })
  })
})

describe('guard Key 例外', () => {
  it('listKeyPolicies: GET /guard/key-policies', async () => {
    const page = { items: [], total: 0, page: 1, page_size: 20, pages: 0 }
    get.mockResolvedValueOnce(ok(page))
    await expect(listKeyPolicies(1, 20)).resolves.toEqual(page)
    expect(get).toHaveBeenCalledWith(`${A}/key-policies`, { params: { page: 1, page_size: 20 }, signal: undefined })
  })

  it('upsertKeyPolicy: PUT /guard/key-policies/:api_key_id', async () => {
    const keyPolicy = {
      api_key_id: 12,
      default_data_level: 2,
      exempt_mode: 'shadow_only' as const,
      exempt_categories: ['pii'],
      remark: '',
      updated_at: '2025-01-01T00:00:00Z',
      updated_by: 1
    }
    const input = { default_data_level: 2, exempt_mode: 'shadow_only' as const, exempt_categories: ['pii'], remark: '' }
    put.mockResolvedValueOnce(ok(keyPolicy))
    await expect(upsertKeyPolicy(12, input)).resolves.toEqual(keyPolicy)
    expect(put).toHaveBeenCalledWith(`${A}/key-policies/12`, input, { signal: undefined })
  })

  it('deleteKeyPolicy: DELETE /guard/key-policies/:api_key_id', async () => {
    del.mockResolvedValueOnce(ok(null))
    await expect(deleteKeyPolicy(12)).resolves.toBeUndefined()
    expect(del).toHaveBeenCalledWith(`${A}/key-policies/12`, { signal: undefined })
  })
})

describe('guard 账号合规属性', () => {
  it('getAccountCompliance: GET /guard/accounts/:id/compliance', async () => {
    const compliance = { account_id: 9, max_data_level: 3, is_internal: true, configured: true }
    get.mockResolvedValueOnce(ok(compliance))
    await expect(getAccountCompliance(9)).resolves.toEqual(compliance)
    expect(get).toHaveBeenCalledWith(`${A}/accounts/9/compliance`, { signal: undefined })
  })

  it('updateAccountCompliance: PUT /guard/accounts/:id/compliance，body {max_data_level, is_internal}', async () => {
    const compliance = { account_id: 9, max_data_level: 5, is_internal: true, configured: true }
    put.mockResolvedValueOnce(ok(compliance))
    await expect(updateAccountCompliance(9, 5, true)).resolves.toEqual(compliance)
    expect(put).toHaveBeenCalledWith(`${A}/accounts/9/compliance`, { max_data_level: 5, is_internal: true }, { signal: undefined })
  })
})

describe('guard 审计与演练', () => {
  it('listEvents: GET /guard/events，from / to 原样带上', async () => {
    const page = { items: [], total: 0, page: 1, page_size: 20, pages: 0, storage_mode: 'pg_fallback' as const }
    get.mockResolvedValueOnce(ok(page))
    await listEvents({
      page: 1,
      page_size: 20,
      request_id: '',
      final_action: '',
      data_level: '',
      api_key_id: '',
      user_id: '',
      group_id: '',
      from: '2025-01-01T00:00:00Z',
      to: '2025-02-01T00:00:00Z'
    })
    expect(get).toHaveBeenCalledWith(`${A}/events`, {
      params: { page: 1, page_size: 20, from: '2025-01-01T00:00:00Z', to: '2025-02-01T00:00:00Z' },
      signal: undefined
    })
  })

  it('listEvents: view 与 dedup_key 透传，storage_mode 随信封返回', async () => {
    const page = { items: [], total: 0, page: 1, page_size: 20, pages: 0, storage_mode: 'es_full' as const }
    get.mockResolvedValueOnce(ok(page))
    await expect(listEvents({ page: 1, page_size: 20, view: 'grouped', dedup_key: 'abc123' })).resolves.toEqual(page)
    expect(get).toHaveBeenCalledWith(`${A}/events`, {
      params: { page: 1, page_size: 20, view: 'grouped', dedup_key: 'abc123' },
      signal: undefined
    })
  })

  it('getEvent: GET /guard/events/:id', async () => {
    const event = { id: 3, request_id: 'req-3' }
    get.mockResolvedValueOnce(ok(event))
    await expect(getEvent(3)).resolves.toEqual(event)
    expect(get).toHaveBeenCalledWith(`${A}/events/3`, { signal: undefined })
  })

  it('getGuardEventBody: GET /guard/events/:id/body，返回报文与这一行的 guard 标记', async () => {
    const body = {
      client_request_id: 'cli-1',
      request_id: 'req-3',
      created_at: '2025-01-01T00:00:00Z',
      started_at: '2025-01-01T00:00:00Z',
      duration_ms: 120,
      method: 'POST',
      path: '/v1/chat/completions',
      path_truncated: false,
      status_code: 200,
      response_id: 'resp-1',
      stream: false,
      client_aborted: false,
      model: 'gpt-4o',
      request_header: {},
      response_header: {},
      request_content_type: 'application/json',
      request_body_bytes: 12,
      request_body: '{"a":1}',
      request_body_truncated: false,
      response_body_bytes: 12,
      response_body: '{"b":2}',
      response_body_truncated: false,
      response_body_tail: '',
      body_omitted_reason: '',
      guard: { final_action: 'mask' as const, data_level: 4, masked: true, hit_count: 1 }
    }
    get.mockResolvedValueOnce(ok(body))
    await expect(getGuardEventBody(3)).resolves.toEqual(body)
    expect(get).toHaveBeenCalledWith(`${A}/events/3/body`, { signal: undefined })
  })

  it('revealGuardEvent: POST /guard/events/:id/reveal，无 body，返回被扣住的原文与命中字段窗口', async () => {
    const payload = {
      source: 'pg_fallback' as const,
      input_excerpt: 'sk-live-1234567890',
      fields: [
        {
          field_path: 'messages.6.content',
          role: 'tool',
          content_hash: 'sha256:abc',
          byte_size: 2048,
          hit_count: 1,
          truncated: false,
          expired: false,
          segments: [
            { text: 'key=' },
            {
              text: 'sk-live-1234567890',
              hit: { rule_id: 7, rule_name: '密钥凭证', category: 'secret', action: 'block', data_level: 4 }
            }
          ]
        }
      ]
    }
    post.mockResolvedValueOnce(ok(payload))
    await expect(revealGuardEvent(3)).resolves.toEqual(payload)
    expect(post).toHaveBeenCalledWith(`${A}/events/3/reveal`)
  })

  it('dryRun: POST /guard/dry-run', async () => {
    const result = {
      final_action: 'mask' as const,
      data_level: 3,
      sensitive_content: true,
      attachment_hit: false,
      masked: true,
      masked_text: '138****5678',
      hit_count: 1,
      hits: [],
      snapshot_version: 7,
      policy_version: 4,
      latency_us: 120,
      ignore_enabled: true,
      policy_enabled: false
    }
    const input = { text: '13812345678', attachments: [], api_key_id: 0, header_level: 0 }
    post.mockResolvedValueOnce(ok(result))
    await expect(dryRun(input)).resolves.toEqual(result)
    expect(post).toHaveBeenCalledWith(`${A}/dry-run`, input, { signal: undefined })
  })

  it('getRuntime: GET /guard/runtime', async () => {
    get.mockResolvedValueOnce(ok(runtime))
    await expect(getRuntime()).resolves.toEqual(runtime)
    expect(get).toHaveBeenCalledWith(`${A}/runtime`, { signal: undefined })
  })
})
