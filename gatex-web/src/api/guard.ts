/**
 * 安全防护 (platform administrator): the global policy, the rule store, the published snapshots, the
 * dry run, the per-key exemptions, the account compliance attributes and the bypass audit trail
 * (backend/internal/gatex/httpapi/handlers_guard.go, guard/).
 *
 * The rule store is a draft: creating, editing, deleting or importing a rule changes nothing on the
 * gateway until a snapshot is published. The console says so on every rule screen.
 */
import { http } from './http'
import type { PaginatedResponse } from './types'
import type { CallBody } from './usageRecords'

const A = '/gatex/admin/guard'

/** guard.MaxBatchDeleteRules. */
export const MAX_BATCH_DELETE = 500
/** guard.MaxBatchImport. */
export const MAX_BATCH_IMPORT = 10000
/** httpapi.MaxGuardSnapshotNote. */
export const MAX_SNAPSHOT_NOTE = 500
/** httpapi.MaxGuardKeyword. */
export const MAX_RULE_KEYWORD = 200
/** httpapi.MaxGuardDryRunText. */
export const MAX_DRY_RUN_TEXT = 256 << 10
/** httpapi.MaxGuardDryRunAttachments. */
export const MAX_DRY_RUN_ATTACHMENTS = 32
/** guard.MaxEventRangeDays: the audit window the server accepts. */
export const MAX_EVENT_RANGE_DAYS = 93
/**
 * 聚合视图（`view=grouped`）的时间窗硬限。后端同样按这个值拒绝，前端先拦一道，
 * 免得把必然被拒的请求发出去（交互与 93 天拦截一致）。
 */
export const MAX_GROUPED_RANGE_DAYS = 7
/** guard.MaxUnanchoredRegex: enabled regex rules without an anchor prefix. */
export const MAX_UNANCHORED_REGEX = 50

/**
 * The data levels the guard grades against, lowest first. One list for every
 * level control in the console: the policy threshold, the attachment level, a
 * rule's level, a key's default level, an account's ceiling and the dry run's
 * header level all pick from here, so a level added later cannot appear in one
 * form and be missing from another.
 */
export const DATA_LEVELS = [1, 2, 3, 4, 5, 6, 7] as const

export const RULE_TYPES = ['keyword', 'whitelist', 'builtin', 'regex'] as const
export type RuleType = (typeof RULE_TYPES)[number]

/** The types a console may create; builtin rows are seeded by the migration. */
export const EDITABLE_RULE_TYPES = ['keyword', 'whitelist', 'regex'] as const

export const ACTIONS = ['allow', 'shadow', 'warn', 'mask', 'hard_filter', 'block'] as const
export type Action = (typeof ACTIONS)[number]

/** The actions a rule may carry; hard_filter is a policy disposition, not a rule action. */
export const RULE_ACTIONS = ['allow', 'shadow', 'warn', 'mask', 'block'] as const

export const MASK_STYLES = ['replace', 'keep_3_4', 'keep_last_4', 'keep_domain'] as const
export type MaskStyle = (typeof MASK_STYLES)[number]

export const MATCH_MODES = ['auto', 'word_boundary', 'substring'] as const
export type MatchMode = (typeof MATCH_MODES)[number]

export const FAIL_MODES = ['fail_open', 'fail_closed'] as const
export type FailMode = (typeof FAIL_MODES)[number]

/**
 * 审计内容留存模式：审计表里到底存多少原文。
 * `strict_redacted` 只存规则与位置，`masked_context` 存命中点前后的脱敏上下文，
 * `raw_excerpt` 存原文（含命中的敏感内容，任何平台管理员都能在审计详情里看到）。
 */
export const EXCERPT_MODES = ['strict_redacted', 'masked_context', 'raw_excerpt'] as const
export type GuardExcerptMode = (typeof EXCERPT_MODES)[number]

/** The dispositions a request at or above the threshold gets. */
export const SENSITIVE_ACTIONS = ['hard_filter', 'block', 'warn'] as const

export const EXEMPT_MODES = ['none', 'full_bypass', 'shadow_only', 'category_exempt'] as const
export type ExemptMode = (typeof EXEMPT_MODES)[number]

export const DETECTOR_CODES = [
  'phone_cn',
  'id_card_cn',
  'bank_card',
  'email',
  'private_key',
  'cloud_ak_sk',
  'uscc_cn',
  'jwt_token',
  'db_conn_uri',
  'internal_ip',
  'cn_plate',
  'cn_travel_id'
] as const

export const EVENT_SOURCES = ['gateway', 'moderation_api'] as const
export type EventSource = (typeof EVENT_SOURCES)[number]

/** Categories the engine treats specially; the console offers them as shortcuts. */
export const KNOWN_CATEGORIES = ['pii', 'secret', 'general'] as const

/**
 * The categories the console offers as one-click shortcuts when writing a rule.
 * Every one of them has a Chinese name in guard.enums.category, so the buttons
 * never show a raw key.
 */
export const RULE_CATEGORIES = [
  'pii',
  'secret',
  'classified',
  'infra',
  'content_illegal',
  'content_politics',
  'content_violence',
  'content_porn',
  'prompt_injection',
  'general'
] as const

/** The categories the rule list can be filtered by: the ones an operator picks by hand. */
export const RULE_FILTER_CATEGORIES = ['pii', 'secret', 'classified', 'infra', 'general'] as const

/**
 * 内容合规类分类：`content_*` 系列（涉政 / 色情 / 暴恐 / 违禁 / 辱骂 / 广告 / 其他）与提示词注入。
 *
 * 这些规则**不参与 L1–L7 数据密级评定**，`data_level` 恒为 1，只按 `action` 处置。原因有两层：
 * 一是概念错位——普通人名、辱骂词不是企业的商业秘密，给它挂一个密级只会让密级表失去意义；
 * 二是行为错位——动作调成 `warn` 时事件密级仍 ≥ L4，会误触发 `hard_filter` 的内网合规路由。
 * 数据定密类（pii / secret / classified / infra / general）完全不受影响。
 *
 * 判定与后端 `guard.IsContentModerationCategory` 保持一致：前缀 `content_` 或精确 `prompt_injection`。
 */
export function isContentModerationCategory(category: string): boolean {
  return category.startsWith('content_') || category === 'prompt_injection'
}

export interface AttachmentConfig {
  mime_prefixes: string[]
  extensions: string[]
  action: Action
  data_level: number
}

export interface GuardPolicy {
  enabled: boolean
  fail_mode: FailMode
  sensitive_level_threshold: number
  sensitive_default_action: Action
  recalculate_level_after_mask: boolean
  header_level_enabled: boolean
  header_level_name: string
  pii_enabled: boolean
  attachment_enabled: boolean
  attachment_config: AttachmentConfig
  block_http_status: number
  block_message: string
  audit_sample_rate: number
  audit_retention_days: number
  audit_excerpt_mode: GuardExcerptMode
  policy_version: number
  active_snapshot_version: number
  updated_at: string
  updated_by: number | null
}

/** The editable half of the policy; `policy_version` is the optimistic lock. */
export interface GuardPolicyInput {
  policy_version: number
  enabled: boolean
  fail_mode: FailMode
  sensitive_level_threshold: number
  sensitive_default_action: Action
  recalculate_level_after_mask: boolean
  header_level_enabled: boolean
  header_level_name: string
  pii_enabled: boolean
  attachment_enabled: boolean
  attachment_config: AttachmentConfig
  block_http_status: number
  block_message: string
  audit_sample_rate: number
  audit_retention_days: number
  audit_excerpt_mode: GuardExcerptMode
}

export interface GuardRule {
  id: number
  rule_type: RuleType
  category: string
  name: string
  pattern: string
  detector_code: string
  anchor_prefix: string
  match_mode: MatchMode
  action: Action
  mask_style: MaskStyle
  mask_replacement: string
  data_level: number
  priority: number
  enabled: boolean
  source: string
  remark: string
  version: number
  created_at: string
  updated_at: string
  created_by: number | null
  updated_by: number | null
}

/** The editable half of a rule; `version` is the optimistic lock on update. */
export interface GuardRuleInput {
  rule_type: RuleType
  category: string
  name: string
  pattern: string
  detector_code: string
  anchor_prefix: string
  match_mode: MatchMode
  action: Action
  mask_style: MaskStyle
  mask_replacement: string
  data_level: number
  priority: number
  enabled: boolean
  remark: string
  version?: number
}

export interface GuardRuleFilter {
  page: number
  page_size: number
  rule_type?: RuleType | ''
  category?: string
  action?: Action | ''
  data_level?: number | ''
  enabled?: boolean | ''
  keyword?: string
}

/** One rule type's counts, as GET /guard/rules/summary reports them. */
export interface GuardRuleTypeSummary {
  total: number
  enabled: number
}

/** One keyword category's counts. */
export interface GuardKeywordCategorySummary {
  category: string
  total: number
  enabled: number
}

/**
 * The rule store's counts by type and, for the word list, by category. Every
 * rule type is present even when it holds no rule, so the console never has to
 * tell "absent" from "zero".
 */
export interface GuardRulesSummary {
  by_type: Record<RuleType, GuardRuleTypeSummary>
  keyword_categories: GuardKeywordCategorySummary[]
}

export interface GuardKeyPolicy {
  api_key_id: number
  default_data_level: number
  exempt_mode: ExemptMode
  exempt_categories: string[]
  remark: string
  updated_at: string
  updated_by: number | null
}

export interface GuardKeyPolicyInput {
  default_data_level: number
  exempt_mode: ExemptMode
  exempt_categories: string[]
  remark: string
}

export interface GuardSnapshot {
  version: number
  rule_count: number
  checksum: string
  status: 'published' | 'rolled_back'
  note: string
  published_at: string
  published_by: number | null
  rolled_back_at: string | null
  rolled_back_by: number | null
}

export interface GuardBatchResult {
  inserted: number
  updated: number
  total: number
}

export interface GuardRuntimeStatus {
  ready: boolean
  enabled: boolean
  fail_mode: FailMode
  snapshot_version: number
  policy_version: number
  loaded_rules: number
  keyword_count: number
  whitelist_count: number
  builtin_count: number
  regex_count: number
  ac_nodes: number
  key_policy_count: number
  last_reload_at: string | null
  last_build_ms: number
  last_error: string
  last_error_at: string | null
  /** Events waiting for a flush. A gauge, not a total. */
  audit_queue_len: number
  audit_dropped_total: number
  audit_flushed_total: number
  audit_errors_total: number
  /** 字段缓存命中：进程内 L1。 */
  cache_l1_hits: number
  /** 字段缓存命中：Redis L2。 */
  cache_l2_hits: number
  /** 字段缓存未命中，回落到重新分级。 */
  cache_misses: number
  /** 字段缓存访问 Redis 失败次数。 */
  cache_redis_errors: number
}

export interface GuardAttachmentMeta {
  filename: string
  mime_type: string
}

export interface GuardMatchHit {
  rule_id: number
  rule_type: string
  rule_name: string
  category: string
  detector_code?: string
  action: Action
  mask_style: MaskStyle
  data_level: number
  priority: number
  /** Byte offset into the original text. */
  offset: number
  length: number
  /** Already masked by the engine; never the plaintext. */
  preview: string
}

export interface GuardEvalResult {
  final_action: Action
  data_level: number
  sensitive_content: boolean
  attachment_hit: boolean
  masked: boolean
  masked_text?: string
  hit_count: number
  hits: GuardMatchHit[]
  snapshot_version: number
  policy_version: number
  latency_us: number
  exempt_applied?: ExemptMode
}

/** The dry run's verdict plus the two switches needed to read it. */
export interface GuardDryRunResult extends GuardEvalResult {
  ignore_enabled: boolean
  policy_enabled: boolean
}

export interface GuardDryRunInput {
  text: string
  attachments: GuardAttachmentMeta[]
  api_key_id: number
  header_level: number
}

export interface GuardAccountCompliance {
  account_id: number
  max_data_level: number
  is_internal: boolean
  configured: boolean
}

export interface GuardAuditHit {
  rule_id: number
  rule_type: string
  category: string
  action: Action
  mask_style: MaskStyle
  data_level: number
  offset: number
  length: number
  preview: string
  /** 以下三项是 PR2 新增的定位信息，迁移前的历史行没有，UI 需按缺失降级。 */
  rule_name?: string
  /** 命中所在的字段路径，如 "messages.6.content"。 */
  field_path?: string
  /** 命中所在的角色，如 "tool"。 */
  role?: string
}

/** 命中字段原文里的一段命中信息；与命中明细表同源，但只带渲染 <mark> 需要的五项。 */
export interface GuardRevealHit {
  rule_id: number
  rule_name: string
  category: string
  action: string
  data_level: number
}

/**
 * 原文窗口被后端切好的一段：`hit` 有值表示这一段本身就是命中内容。
 * `segments.map(s => s.text).join('')` 与存储的窗口原文逐字节相等，前端只负责渲染，不自己算偏移。
 */
export interface GuardRevealSegment {
  text: string
  hit?: GuardRevealHit
}

/** 一个命中字段的原文窗口；`expired` 为真时窗口已被保留期清理，`segments` 为空。 */
export interface GuardRevealField {
  field_path: string
  /** user / assistant / tool / system。 */
  role: string
  /** 窗口原文的内容哈希：同一段历史文本跨事件只存一份，靠它去重。 */
  content_hash: string
  /** 已存原文的字节数。`truncated` 为真时这只是保留下来的前缀大小，不是字段全文大小。 */
  byte_size: number
  /**
   * 该字段写入时记录的命中数（单字段上限 100）。**不依赖 `segments`**：窗口被清理（`expired`）或
   * 截断后段里能数到的命中会少于它，所以卡片头部一律用它，不要自己数段。
   * 它与窗口内可定位的高亮段数也不一定相等——同一段文本被两条规则命中会合并成一个 `<mark>`，
   * 所以 UI 在两者不一致时要额外说明「可定位 N 处」，不能并排显示两个数字让人读成矛盾。
   */
  hit_count: number
  /**
   * 该字段比网关单请求的扫描预算（256 KiB）还长，只存了网关**实际检查过**的前缀。
   * 这是安全语义（没扫过的内容本来就不该留），不是存储缺陷，文案要照这个口径写。
   */
  truncated: boolean
  /** 原文已被保留期清理。 */
  expired: boolean
  segments: GuardRevealSegment[]
}

/** POST /guard/events/:id/reveal 的响应。 */
export interface GuardRevealResult {
  /** 原文来自哪一份存储：`es_full` 是请求日志里的完整报文，`pg_fallback` 是 PG 摘录。 */
  source: GuardStorageMode
  input_excerpt: string
  /**
   * 命中字段的原文窗口。`pg_fallback` 时恒为空数组（没有完整报文可切），
   * 所以 UI 一律回退到 `input_excerpt` 纯文本，不渲染字段卡片。
   */
  fields: GuardRevealField[]
}

export interface GuardEvent {
  id: number
  request_id: string
  source: EventSource
  api_key_id: number | null
  user_id: number | null
  group_id: number | null
  protocol: string
  endpoint: string
  model: string
  final_action: Action
  data_level: number
  sensitive_content: boolean
  /** **单次**命中数，不累加。 */
  hit_count: number
  /**
   * 去重分组键：同一把 Key、同一套规则与策略、同一入口 / 模型 / 协议下的重复命中共享一个键。
   * 纯净事件（没有命中）恒为空串，永远不属于任何分组。
   */
  dedup_key: string
  /** 该分组里的请求数。只有 `view=grouped` 的行非零，明细行恒为 0。 */
  group_count?: number
  /**
   * 分组里最早一次命中的时间（RFC3339）。只有 `view=grouped` 的行带这个字段；
   * 代表行的 `created_at` 是分组里最新的一次，两者合起来就是分组的时间窗。
   */
  first_seen_at?: string
  hits: GuardAuditHit[]
  input_excerpt: string
  latency_us: number
  snapshot_version: number
  created_at: string
  /** 这条审计行落库时生效的留存模式；空串是迁移前的历史行，UI 按「脱敏上下文」兜底。 */
  excerpt_mode: GuardExcerptMode | ''
  /**
   * 原文被服务端扣住了：`raw_excerpt` 的行在列表与详情里 `input_excerpt` 恒为空串，
   * 只有 POST /guard/events/:id/reveal 才拿得到原文。
   */
  excerpt_withheld: boolean
  /** 该事件命中了几个字段（按 field_path 去重）；0 表示没有命中或命中没有字段路径。 */
  hit_field_count: number
  policy_version: number
  attachment_hit: boolean
  /** 以下五项为服务端反查出来的可读名，查不到时为空串（不是 null）。 */
  user_display_name: string
  user_email: string
  team_name: string
  api_key_name: string
  /** 形如 "sk-a****wxyz"：首 4 + **** + 末 4，不是完整 Key。 */
  api_key_prefix: string
  /** 该事件引用的 Key 已被软删：名称仍返回，UI 据此加「已删除」标记。 */
  api_key_deleted: boolean
  /**
   * 「安全处置意见」里的补充事实，取自该行的处置意见文档（缺失时 UI 整行不渲染，
   * 不拿「—」冒充「未豁免」）：实际生效的豁免模式、请求头提级后的密级。
   *
   * key_default_level 没有对应字段：后端没有「Key 默认密级」这个概念，不要凭空补。
   */
  exempt_mode?: ExemptMode | ''
  header_level?: number
}

/** GET /guard/events 的两种视图。服务端默认 detail；前端要聚合视图必须显式传 grouped。 */
export const EVENT_VIEWS = ['detail', 'grouped'] as const
export type GuardEventView = (typeof EVENT_VIEWS)[number]

/**
 * 审计行读的是哪一份存储：`es_full` 是请求日志开着、走 Elasticsearch 全量，
 * `pg_fallback` 是只有 PostgreSQL 兜底。UI 据此解释「为什么这行没有原文」。
 */
export type GuardStorageMode = 'es_full' | 'pg_fallback'

/** GET /guard/events 的分页信封：比通用分页多一个 `storage_mode`。 */
export interface GuardEventPage extends PaginatedResponse<GuardEvent> {
  storage_mode: GuardStorageMode
}

/**
 * GET /guard/events/:id/body 的响应：调用报文（与调用明细同一个 callBodyDTO）+ 这一行的 guard 标记。
 * 只有 `storage_mode === 'es_full'` 时才拿得到；`pg_fallback` 下后端回 GATEX_GUARD_BODY_UNAVAILABLE。
 * 标记嵌在 `guard` 里（httpapi.guardEventBodyDTO），与报文本身的字段分开，前端整份展示成 JSON。
 */
export interface GuardCallBody extends CallBody {
  /** 响应头里回写的请求 id；'' 表示未记录。 */
  response_id: string
  guard: {
    final_action: Action
    data_level: number
    masked: boolean
    hit_count: number
  }
}

export interface GuardEventFilter {
  page: number
  page_size: number
  request_id?: string
  final_action?: Action | ''
  data_level?: number | ''
  api_key_id?: number | ''
  user_id?: number | ''
  /** 自然人 id（gatex_users.id）；服务端优先级 person_id > user_id。 */
  person_id?: number | ''
  group_id?: number | ''
  /** `detail`（默认）或 `grouped`。 */
  view?: GuardEventView
  /** 精确到一组：配合 `view=detail` 看「同组明细」。 */
  dedup_key?: string
  /** RFC3339. */
  from?: string
  to?: string
}

/** GET /guard/api-keys 的一行：审计筛选用的 Key 摘要，只有前缀，没有完整 Key。 */
export interface GuardAPIKeySummary {
  id: number
  name: string
  key_prefix: string
  user_id: number
  group_id: number | null
  deleted: boolean
}

export interface GuardAPIKeyFilter {
  /** Key 名称模糊 / Key 前缀 / 纯数字 ID 精确。 */
  search?: string
  /** 精确到一条 Key，且包含已软删的（审计行仍引用它时可确认归属）。 */
  api_key_id?: number
  user_id?: number | ''
  person_id?: number | ''
  /** 默认 20，最大 50。 */
  limit?: number
}

const clean = (p: object): Record<string, unknown> =>
  Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined && v !== null && v !== ''))

/** GET /guard/policy */
export async function getPolicy(signal?: AbortSignal): Promise<GuardPolicy> {
  return (await http.get<GuardPolicy>(`${A}/policy`, { signal })).data
}

/** PUT /guard/policy — `policy_version` must be the one the form was loaded with. */
export async function updatePolicy(input: GuardPolicyInput, signal?: AbortSignal): Promise<GuardPolicy> {
  return (await http.put<GuardPolicy>(`${A}/policy`, input, { signal })).data
}

/** GET /guard/rules */
export async function listRules(f: GuardRuleFilter, signal?: AbortSignal): Promise<PaginatedResponse<GuardRule>> {
  return (await http.get<PaginatedResponse<GuardRule>>(`${A}/rules`, { params: clean(f), signal })).data
}

/** GET /guard/rules/:id */
export async function getRule(id: number, signal?: AbortSignal): Promise<GuardRule> {
  return (await http.get<GuardRule>(`${A}/rules/${id}`, { signal })).data
}

/**
 * GET /guard/rules/summary — one aggregate query behind the segmented switch and
 * the word-list category cards. The server registers it before /rules/:id.
 */
export async function getRulesSummary(signal?: AbortSignal): Promise<GuardRulesSummary> {
  return (await http.get<GuardRulesSummary>(`${A}/rules/summary`, { signal })).data
}

/** POST /guard/rules */
export async function createRule(input: GuardRuleInput, signal?: AbortSignal): Promise<GuardRule> {
  return (await http.post<GuardRule>(`${A}/rules`, input, { signal })).data
}

/** PUT /guard/rules/:id — `version` must be the one the form was loaded with. */
export async function updateRule(id: number, input: GuardRuleInput, signal?: AbortSignal): Promise<GuardRule> {
  return (await http.put<GuardRule>(`${A}/rules/${id}`, input, { signal })).data
}

/** DELETE /guard/rules/:id — a builtin rule answers 409 GATEX_GUARD_BUILTIN_PROTECTED. */
export async function deleteRule(id: number, signal?: AbortSignal): Promise<void> {
  await http.delete(`${A}/rules/${id}`, { signal })
}

/** POST /guard/rules/batch-delete — one builtin id rejects the whole batch. */
export async function batchDeleteRules(ids: number[], signal?: AbortSignal): Promise<number> {
  const res = await http.post<{ deleted: number }>(`${A}/rules/batch-delete`, { ids }, { signal })
  return res.data.deleted
}

/** POST /guard/rules/batch-import — the server validates every row before it writes any. */
export async function batchImportRules(items: GuardRuleInput[], signal?: AbortSignal): Promise<GuardBatchResult> {
  return (await http.post<GuardBatchResult>(`${A}/rules/batch-import`, { items }, { signal })).data
}

/**
 * PUT /guard/rules/category-status — 按分类一键启停词表规则。
 *
 * 只改 `rule_type = 'keyword'` 且 `category` 匹配的**草稿** `enabled`，返回影响行数；
 * 不自动发布，管理员仍需点「发布生效」才对网关生效。
 */
export async function updateRuleCategoryStatus(
  category: string,
  enabled: boolean
): Promise<{ category: string; enabled: boolean; updated: number }> {
  return (
    await http.put<{ category: string; enabled: boolean; updated: number }>(`${A}/rules/category-status`, {
      category,
      enabled
    })
  ).data
}

/** POST /guard/snapshots/publish */
export async function publishSnapshot(note: string, signal?: AbortSignal): Promise<GuardSnapshot> {
  return (await http.post<GuardSnapshot>(`${A}/snapshots/publish`, { note }, { signal })).data
}

/** GET /guard/snapshots — metadata only; the payload never leaves the server. */
export async function listSnapshots(page: number, pageSize: number, signal?: AbortSignal): Promise<PaginatedResponse<GuardSnapshot>> {
  return (await http.get<PaginatedResponse<GuardSnapshot>>(`${A}/snapshots`, { params: { page, page_size: pageSize }, signal })).data
}

/** GET /guard/key-policies */
export async function listKeyPolicies(page: number, pageSize: number, signal?: AbortSignal): Promise<PaginatedResponse<GuardKeyPolicy>> {
  return (await http.get<PaginatedResponse<GuardKeyPolicy>>(`${A}/key-policies`, { params: { page, page_size: pageSize }, signal })).data
}

/** PUT /guard/key-policies/:api_key_id — 404 GATEX_GUARD_API_KEY_NOT_FOUND when the key does not exist. */
export async function upsertKeyPolicy(apiKeyID: number, input: GuardKeyPolicyInput, signal?: AbortSignal): Promise<GuardKeyPolicy> {
  return (await http.put<GuardKeyPolicy>(`${A}/key-policies/${apiKeyID}`, input, { signal })).data
}

/** DELETE /guard/key-policies/:api_key_id */
export async function deleteKeyPolicy(apiKeyID: number, signal?: AbortSignal): Promise<void> {
  await http.delete(`${A}/key-policies/${apiKeyID}`, { signal })
}

/** GET /guard/accounts/:account_id/compliance — 503 GATEX_GUARD_ACCOUNT_STORE_UNAVAILABLE without the adapter. */
export async function getAccountCompliance(accountID: number, signal?: AbortSignal): Promise<GuardAccountCompliance> {
  return (await http.get<GuardAccountCompliance>(`${A}/accounts/${accountID}/compliance`, { signal })).data
}

/** PUT /guard/accounts/:account_id/compliance */
export async function updateAccountCompliance(
  accountID: number,
  maxDataLevel: number,
  isInternal: boolean,
  signal?: AbortSignal
): Promise<GuardAccountCompliance> {
  return (
    await http.put<GuardAccountCompliance>(
      `${A}/accounts/${accountID}/compliance`,
      { max_data_level: maxDataLevel, is_internal: isInternal },
      { signal }
    )
  ).data
}

/**
 * GET /guard/events — the window must not exceed MAX_EVENT_RANGE_DAYS.
 * `view` defaults to `detail` on the server; `dedup_key` narrows to one group.
 */
export async function listEvents(f: GuardEventFilter, signal?: AbortSignal): Promise<GuardEventPage> {
  return (await http.get<GuardEventPage>(`${A}/events`, { params: clean(f), signal })).data
}

/** GET /guard/events/:id */
export async function getEvent(id: number, signal?: AbortSignal): Promise<GuardEvent> {
  return (await http.get<GuardEvent>(`${A}/events/${id}`, { signal })).data
}

/**
 * POST /guard/events/:id/reveal — 取回被扣住的原文，服务端同时写一条 audit_logs 留痕
 * （写失败回 503 且不下发任何原文）。
 * 无 body，回 200 + `{ source, input_excerpt, fields }`；这是 `raw_excerpt` 行拿到原文的唯一途径。
 * `pg_fallback` 时 `fields` 恒为空数组，UI 回退到 `input_excerpt` 纯文本。
 */
export async function revealGuardEvent(id: number): Promise<GuardRevealResult> {
  return (await http.post<GuardRevealResult>(`${A}/events/${id}/reveal`)).data
}

/**
 * GET /guard/events/:id/body — 这一行的完整调用报文（ES）。未开启 ES 时后端回
 * GATEX_GUARD_BODY_UNAVAILABLE，前端按 `storage_mode` 提前置灰，不去撞这个错。
 */
export async function getGuardEventBody(id: number, signal?: AbortSignal): Promise<GuardCallBody> {
  return (await http.get<GuardCallBody>(`${A}/events/${id}/body`, { signal })).data
}

/** GET /guard/api-keys — 审计筛选用的 Key 候选（名称 / 前缀 / ID 搜索），只回前缀。 */
export async function listGuardAPIKeys(f: GuardAPIKeyFilter, signal?: AbortSignal): Promise<{ items: GuardAPIKeySummary[] }> {
  return (await http.get<{ items: GuardAPIKeySummary[] }>(`${A}/api-keys`, { params: clean(f), signal })).data
}

/** POST /guard/dry-run — evaluates against the live snapshot and writes no audit row. */
export async function dryRun(input: GuardDryRunInput, signal?: AbortSignal): Promise<GuardDryRunResult> {
  return (await http.post<GuardDryRunResult>(`${A}/dry-run`, input, { signal })).data
}

/** GET /guard/runtime */
export async function getRuntime(signal?: AbortSignal): Promise<GuardRuntimeStatus> {
  return (await http.get<GuardRuntimeStatus>(`${A}/runtime`, { signal })).data
}
