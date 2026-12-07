/**
 * 安全防护页面（重构后）：单行状态条 + 引擎详情弹窗、4 个 Tab、旧链接兼容（演练 / 发布历史改成抽屉）、
 * 规则页的分段与词表分类卡、策略页的快速上手与高级折叠、合规页的账号密级列、审计页的 93 天窗口拦截。
 *
 * 这里把 `@/api/guard` 整个模块换成 vi.fn()（常量与枚举保留真实值），所以断言的是「页面在什么响应下
 * 渲染成什么样」，不经过 axios 与 mock 后端。
 *
 * GxModal / GxDrawer 的根是 `<Teleport to="body">`，普通 mount 查不到它们的内容，所以统一用
 * `mountReal`（attachTo body + 不 stub Teleport）：`w.find()` 查页面内元素，`$()` 查弹窗 / 抽屉里的元素。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { useToast } from '@/components/base'
import { $, $$, cleanup, mountReal } from '@/components/base/__tests__/real'
import {
  batchImportRules,
  createRule,
  dryRun,
  getAccountCompliance,
  getEvent,
  getGuardEventBody,
  getPolicy,
  getRulesSummary,
  getRuntime,
  listEvents,
  listGuardAPIKeys,
  listKeyPolicies,
  listRules,
  listSnapshots,
  publishSnapshot,
  revealGuardEvent,
  updatePolicy,
  updateRule,
  updateRuleCategoryStatus,
  type GuardAPIKeySummary,
  type GuardAuditHit,
  type GuardCallBody,
  type GuardEvent,
  type GuardPolicy,
  type GuardRevealField,
  type GuardRevealHit,
  type GuardRule,
  type GuardRuntimeStatus,
  type GuardStorageMode
} from '@/api/guard'
import { listAccounts, type ProviderAccount } from '@/api/accounts'
import { listUsers } from '@/api/admin'
import GuardAPIKeySelect from '../guard/GuardAPIKeySelect.vue'
import GuardUserSelect from '../guard/GuardUserSelect.vue'
import GuardView from '../GuardView.vue'

vi.mock('@/api/guard', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/guard')>()
  return {
    ...actual,
    getRuntime: vi.fn(),
    publishSnapshot: vi.fn(),
    getPolicy: vi.fn(),
    updatePolicy: vi.fn(),
    listRules: vi.fn(),
    getRulesSummary: vi.fn(),
    getRule: vi.fn(),
    createRule: vi.fn(),
    updateRule: vi.fn(),
    deleteRule: vi.fn(),
    batchDeleteRules: vi.fn(),
    batchImportRules: vi.fn(),
    updateRuleCategoryStatus: vi.fn(),
    listSnapshots: vi.fn(),
    listKeyPolicies: vi.fn(),
    upsertKeyPolicy: vi.fn(),
    deleteKeyPolicy: vi.fn(),
    getAccountCompliance: vi.fn(),
    updateAccountCompliance: vi.fn(),
    listEvents: vi.fn(),
    listGuardAPIKeys: vi.fn(),
    getEvent: vi.fn(),
    getGuardEventBody: vi.fn(),
    revealGuardEvent: vi.fn(),
    dryRun: vi.fn()
  }
})

// 审计页的「用户」筛选会读用户列表；这里不关心候选，给空页即可。
vi.mock('@/api/admin', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/admin')>()
  return { ...actual, listUsers: vi.fn() }
})

// 合规 Tab 会读供应商账号列表；这里只关心账号合规属性，列表给一条即可。
vi.mock('@/api/accounts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/accounts')>()
  return { ...actual, listAccounts: vi.fn() }
})

const runtimeMock = vi.mocked(getRuntime)
const publishMock = vi.mocked(publishSnapshot)
const getPolicyMock = vi.mocked(getPolicy)
const updatePolicyMock = vi.mocked(updatePolicy)
const listRulesMock = vi.mocked(listRules)
const summaryMock = vi.mocked(getRulesSummary)
const updateRuleMock = vi.mocked(updateRule)
const createRuleMock = vi.mocked(createRule)
const batchImportRulesMock = vi.mocked(batchImportRules)
const updateRuleCategoryStatusMock = vi.mocked(updateRuleCategoryStatus)
const listSnapshotsMock = vi.mocked(listSnapshots)
const listKeyPoliciesMock = vi.mocked(listKeyPolicies)
const listEventsMock = vi.mocked(listEvents)
const getEventMock = vi.mocked(getEvent)
const getGuardEventBodyMock = vi.mocked(getGuardEventBody)
const revealGuardEventMock = vi.mocked(revealGuardEvent)
const dryRunMock = vi.mocked(dryRun)
const getAccountComplianceMock = vi.mocked(getAccountCompliance)
const listAccountsMock = vi.mocked(listAccounts)
const listGuardAPIKeysMock = vi.mocked(listGuardAPIKeys)
const listUsersMock = vi.mocked(listUsers)

/** 轮询到条件成立（不写死 sleep）。 */
const waitFor = (fn: () => boolean) =>
  vi.waitFor(
    () => {
      if (!fn()) throw new Error('condition not met')
    },
    { timeout: 5000, interval: 5 }
  )

/** 点一个元素（页面内或 teleport 到 body 的弹窗 / 抽屉里都能用）。 */
async function clickEl(selector: string): Promise<void> {
  const el = $(selector)
  if (!el) throw new Error(`未找到元素：${selector}`)
  el.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
}

/** 往受控输入框里写值（GxInput / GxTextArea / 原生 input 都走 input 事件）。 */
async function typeInto(selector: string, value: string): Promise<void> {
  const el = $<HTMLInputElement | HTMLTextAreaElement>(selector)
  if (!el) throw new Error(`未找到输入框：${selector}`)
  el.value = value
  el.dispatchEvent(new Event('input'))
  await flushPromises()
}

const text = (selector: string): string => ($(selector)?.textContent ?? '').trim()

const emptyPage = { items: [], total: 0, page: 1, page_size: 20, pages: 0 }

const runtimeOf = (over: Partial<GuardRuntimeStatus> = {}): GuardRuntimeStatus => ({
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
  cache_l1_hits: 120,
  cache_l2_hits: 30,
  cache_misses: 5,
  cache_redis_errors: 2,
  ...over
})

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

const ruleOf = (over: Partial<GuardRule> = {}): GuardRule => ({
  id: 1,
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
  version: 1,
  created_at: '2025-01-01T00:00:00Z',
  updated_at: '2025-01-01T00:00:00Z',
  created_by: 1,
  updated_by: 1,
  ...over
})

const onePage = (items: GuardRule[]) => ({ items, total: items.length, page: 1, page_size: 20, pages: 1 })

/** 审计事件行：只填断言关心的字段，其余给中性默认值。 */
const eventOf = (over: Partial<GuardEvent> = {}): GuardEvent => ({
  id: 1,
  request_id: 'req-1',
  source: 'gateway',
  api_key_id: null,
  user_id: null,
  group_id: null,
  protocol: 'openai',
  endpoint: '/v1/chat/completions',
  model: 'gpt-4o',
  final_action: 'allow',
  data_level: 1,
  sensitive_content: false,
  hit_count: 0,
  // 纯净事件：没有命中，因此不属于任何去重分组。
  dedup_key: '',
  hits: [],
  input_excerpt: '',
  latency_us: 1000,
  snapshot_version: 7,
  created_at: '2025-01-01T00:00:00Z',
  excerpt_mode: 'masked_context',
  excerpt_withheld: false,
  hit_field_count: 0,
  policy_version: 4,
  attachment_hit: false,
  user_display_name: '',
  user_email: '',
  team_name: '',
  api_key_name: '',
  api_key_prefix: '',
  api_key_deleted: false,
  ...over
})

/** 审计列表的分页信封：服务端恒带 `storage_mode`（能力标识，不是本次列表的来源）。 */
const eventPage = (items: GuardEvent[], total = items.length, storageMode: GuardStorageMode = 'pg_fallback') => ({
  items,
  total,
  page: 1,
  page_size: 20,
  pages: 1,
  storage_mode: storageMode
})

/** 分段计数与词表分类卡的数据源。 */
const summary = {
  by_type: {
    builtin: { total: 12, enabled: 7 },
    regex: { total: 13, enabled: 2 },
    keyword: { total: 27427, enabled: 27427 },
    whitelist: { total: 0, enabled: 0 }
  },
  keyword_categories: [
    { category: 'content_illegal', total: 14590, enabled: 14590 },
    { category: 'content_abuse_en', total: 10006, enabled: 10006 },
    { category: 'content_politics', total: 320, enabled: 320 }
  ]
}

const account = { id: 9, name: '账号 A', platform: 'openai' } as unknown as ProviderAccount

/** 挂载页面；`url` 决定初始 Tab（Tab 存在 query 里）。 */
async function mountGuard(url = '/platform/guard') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/platform/guard', component: GuardView }]
  })
  await router.push(url)
  await router.isReady()
  const w = mountReal(GuardView, { global: { plugins: [router] } })
  await flushPromises()
  return { w, router }
}

/** 切到规则页的某个分段（Segmented 的按钮带 data-value）。 */
async function pickSegment(w: Awaited<ReturnType<typeof mountGuard>>['w'], value: string): Promise<void> {
  await waitFor(() => w.find('[data-test=guard-rules-segments]').exists())
  await w.find(`[data-test=guard-rules-segments] button[data-value="${value}"]`).trigger('click')
  await flushPromises()
}

/** 打开 GxSelect 并点选指定文案的选项（下拉被 teleport 到 body）。 */
async function pickLevel(selector: string, label: string): Promise<void> {
  const trigger = $(`${selector} button[aria-haspopup="listbox"]`)
  if (!trigger) throw new Error(`未找到下拉：${selector}`)
  trigger.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
  const option = $$('.select-dropdown-portal .select-option-label').find((el) => el.textContent?.trim() === label)
  if (!option) throw new Error(`未找到选项：${label}`)
  option.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
}

/** 打开远程下拉并输入搜索词（防抖 300ms 后才 emit search，调用方自己 waitFor 选项）。 */
async function searchSelect(selector: string, q: string): Promise<void> {
  const trigger = $(`${selector} button[aria-haspopup="listbox"]`)
  if (!trigger) throw new Error(`未找到下拉：${selector}`)
  trigger.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
  const input = $<HTMLInputElement>('.select-dropdown-portal .select-search-input')
  if (!input) throw new Error('未找到下拉的搜索框')
  input.value = q
  input.dispatchEvent(new Event('input'))
  await flushPromises()
}

/** 点选下拉里指定文案的选项（下拉被 teleport 到 body）。 */
async function clickOption(label: string): Promise<void> {
  const option = $$('.select-dropdown-portal .select-option-label').find((el) => el.textContent?.trim() === label)
  if (!option) throw new Error(`未找到选项：${label}`)
  option.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
}

/** 点确认弹窗页脚里指定文案的按钮（GxConfirmDialog 没有 data-test，按文案找）。 */
async function clickDialogFooter(label: string): Promise<void> {
  const btn = $$('.modal-content .modal-footer button').find((el) => el.textContent?.trim() === label)
  if (!btn) throw new Error(`未找到弹窗页脚按钮：${label}`)
  btn.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
}

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.clear()
  useToast().clear()
  runtimeMock.mockResolvedValue(runtimeOf())
  getPolicyMock.mockResolvedValue(policy)
  updatePolicyMock.mockResolvedValue(policy)
  listRulesMock.mockResolvedValue(emptyPage)
  summaryMock.mockResolvedValue(summary)
  updateRuleMock.mockResolvedValue(ruleOf())
  createRuleMock.mockResolvedValue(ruleOf())
  batchImportRulesMock.mockResolvedValue({ inserted: 1, updated: 0, total: 1 })
  updateRuleCategoryStatusMock.mockResolvedValue({ category: 'content_politics', enabled: false, updated: 320 })
  listSnapshotsMock.mockResolvedValue(emptyPage)
  listKeyPoliciesMock.mockResolvedValue(emptyPage)
  listEventsMock.mockResolvedValue(eventPage([]))
  listGuardAPIKeysMock.mockResolvedValue({ items: [] })
  listUsersMock.mockResolvedValue(emptyPage)
  listAccountsMock.mockResolvedValue(emptyPage)
  getAccountComplianceMock.mockResolvedValue({ account_id: 9, max_data_level: 1, is_internal: false, configured: false })
  publishMock.mockResolvedValue({
    version: 8,
    rule_count: 12,
    checksum: 'abc',
    status: 'published',
    note: '',
    published_at: '2025-01-01T00:00:00Z',
    published_by: 1,
    rolled_back_at: null,
    rolled_back_by: null
  })
})

afterEach(() => {
  cleanup()
})

describe('GuardView: 状态条', () => {
  it('ready + enabled 显示「运行中」，且没有未就绪告警', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '运行中')
    expect(w.find('[data-test=guard-runtime-state]').text()).toBe('运行中')
    expect(w.find('[data-test=guard-runtime-not-ready]').exists()).toBe(false)
  })

  it('ready 但总开关关闭显示「未启用」', async () => {
    runtimeMock.mockResolvedValue(runtimeOf({ enabled: false }))
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '未启用')
    expect(w.find('[data-test=guard-runtime-state]').text()).toBe('未启用')
    expect(w.find('[data-test=guard-runtime-not-ready]').exists()).toBe(false)
  })

  it('未就绪且带 last_error 时给出告警与最近错误', async () => {
    runtimeMock.mockResolvedValue(runtimeOf({ ready: false, last_error: 'snapshot load failed' }))
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-not-ready]').exists())
    const alert = w.find('[data-test=guard-runtime-not-ready]')
    expect(alert.text()).toContain('引擎尚未加载到规则快照')
    expect(alert.text()).toContain('snapshot load failed')
    expect(w.find('[data-test=guard-runtime-state]').text()).toBe('未就绪')
  })

  it('审计队列有丢弃时给出告警', async () => {
    runtimeMock.mockResolvedValue(runtimeOf({ audit_dropped_total: 3 }))
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-audit-warning]').exists())
    expect(w.find('[data-test=guard-audit-warning]').text()).toContain('审计队列出现丢弃或写入失败')
  })

  it('没有丢弃也没有写入失败时不告警', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '运行中')
    expect(w.find('[data-test=guard-audit-warning]').exists()).toBe(false)
  })

  it('状态条给出生效快照与规则总数', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-snapshot]').text() === 'v7')
    expect(w.find('[data-test=guard-runtime-snapshot]').text()).toBe('v7')
    expect(w.find('[data-test=guard-runtime-rules]').text()).toBe('12')
  })
})

describe('GuardView: 引擎详情弹窗', () => {
  it('打开后展示 8 个引擎指标', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '运行中')

    await clickEl('[data-test=guard-engine-detail-open]')
    await waitFor(() => !!$('[data-test=guard-engine-detail]'))

    expect(text('[data-test=guard-engine-ac-nodes]')).toBe('30')
    expect(text('[data-test=guard-engine-build-ms]')).toBe('8 ms')
    expect(text('[data-test=guard-engine-policy]')).toBe('v4')
    expect(text('[data-test=guard-engine-fail-mode]')).toBe('故障放行')
    expect(text('[data-test=guard-engine-audit-inflight]')).toBe('0')
    expect(text('[data-test=guard-engine-audit-dropped]')).toBe('0')
    expect(text('[data-test=guard-engine-audit-errors]')).toBe('0')
    expect(text('[data-test=guard-engine-cache-hits]')).toBe('120 / 30 / 5')
  })

  it('弹窗里的刷新按钮重新读运行态', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '运行中')
    expect(runtimeMock).toHaveBeenCalledTimes(1)

    await clickEl('[data-test=guard-engine-detail-open]')
    await waitFor(() => !!$('[data-test=guard-engine-detail]'))

    await clickEl('[data-test=guard-engine-detail-refresh]')
    await waitFor(() => runtimeMock.mock.calls.length === 2)
    expect(runtimeMock).toHaveBeenCalledTimes(2)
  })
})

describe('GuardView: Tab', () => {
  it('默认是全局策略，且只有 4 个 Tab（演练 / 发布历史不再是 Tab）', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-tab]').exists())

    expect(w.find('[data-test=guard-tab-snapshots]').exists()).toBe(false)
    expect(w.find('[data-test=guard-tab-dryRun]').exists()).toBe(false)
    expect(w.findAll('[data-test^="guard-tab-"]')).toHaveLength(4)
  })

  it('点检测规则后 replace 到 query.tab=rules', async () => {
    const { w, router } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-tab]').exists())
    const replace = vi.spyOn(router, 'replace')

    await w.find('[data-test=guard-tab-rules]').trigger('click')
    await flushPromises()

    expect(replace).toHaveBeenCalledTimes(1)
    expect(replace.mock.calls[0][0]).toMatchObject({ query: { tab: 'rules' } })
    expect(router.currentRoute.value.query.tab).toBe('rules')
    await waitFor(() => w.find('[data-test=guard-rules-tab]').exists())
    expect(w.find('[data-test=guard-policy-tab]').exists()).toBe(false)
  })
})

describe('GuardView: 旧链接兼容（抽屉）', () => {
  it('?tab=dryRun 打开演练抽屉并把 URL 换成 policy', async () => {
    const { router } = await mountGuard('/platform/guard?tab=dryRun')
    await waitFor(() => !!$('[data-test=guard-dry-run-drawer]'))
    expect($('[data-test=guard-dry-run-drawer]')).not.toBeNull()
    await waitFor(() => router.currentRoute.value.query.tab === 'policy')
    expect(router.currentRoute.value.query.tab).toBe('policy')
  })

  it('?tab=snapshots 打开发布历史抽屉并把 URL 换成 policy', async () => {
    const { router } = await mountGuard('/platform/guard?tab=snapshots')
    await waitFor(() => !!$('[data-test=guard-snapshots-drawer]'))
    expect($('[data-test=guard-snapshots-drawer]')).not.toBeNull()
    await waitFor(() => router.currentRoute.value.query.tab === 'policy')
    expect(router.currentRoute.value.query.tab).toBe('policy')
  })

  it('状态条上的两个按钮分别打开演练与发布历史抽屉', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '运行中')
    expect($('[data-test=guard-dry-run-drawer]')).toBeNull()
    expect($('[data-test=guard-snapshots-drawer]')).toBeNull()

    await clickEl('[data-test=guard-dry-run-open]')
    await waitFor(() => !!$('[data-test=guard-dry-run-drawer]'))
    expect($('[data-test=guard-dry-run-drawer]')).not.toBeNull()

    await clickEl('[data-test=guard-snapshots-open]')
    await waitFor(() => !!$('[data-test=guard-snapshots-drawer]'))
    expect($('[data-test=guard-snapshots-drawer]')).not.toBeNull()
  })
})

describe('GuardView: 发布快照', () => {
  it('打开弹窗、填说明、发布成功后重新读运行态', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-tab]').exists())
    expect(runtimeMock).toHaveBeenCalledTimes(1)

    await clickEl('[data-test=guard-publish-open]')
    await waitFor(() => !!$('[data-test=guard-publish-note] textarea'))
    await typeInto('[data-test=guard-publish-note] textarea', '新增 120 条业务密级词')

    await clickEl('[data-test=guard-publish-confirm]')
    await waitFor(() => runtimeMock.mock.calls.length === 2)

    expect(publishMock).toHaveBeenCalledWith('新增 120 条业务密级词')
    expect(runtimeMock).toHaveBeenCalledTimes(2)
  })

  it('规则草稿写操作后出现「有未发布变更」，发布成功后消失', async () => {
    listRulesMock.mockResolvedValue(onePage([ruleOf({ id: 1, rule_type: 'keyword', enabled: true })]))
    updateRuleMock.mockResolvedValue(ruleOf({ id: 1, rule_type: 'keyword', enabled: false }))
    const { w } = await mountGuard('/platform/guard?tab=rules')

    await pickSegment(w, 'keyword')
    await waitFor(() => w.find('[data-test=guard-rules-toggle-1]').exists())
    await w.find('[data-test=guard-rules-toggle-1]').trigger('click')
    await waitFor(() => w.find('[data-test=guard-unpublished]').exists())
    expect(w.find('[data-test=guard-unpublished]').text()).toBe('有未发布变更')

    await clickEl('[data-test=guard-publish-open]')
    await waitFor(() => !!$('[data-test=guard-publish-note] textarea'))
    await typeInto('[data-test=guard-publish-note] textarea', '发布草稿')
    await clickEl('[data-test=guard-publish-confirm]')

    await waitFor(() => !w.find('[data-test=guard-unpublished]').exists())
    expect(w.find('[data-test=guard-unpublished]').exists()).toBe(false)
  })
})

describe('GuardView: 规则页分段与计数', () => {
  it('默认选中内置识别器分段，分段按钮带 builtin 计数', async () => {
    const { w } = await mountGuard('/platform/guard?tab=rules')
    await waitFor(() => w.find('[data-test=guard-rules-segments]').exists())

    const builtin = w.find('[data-test=guard-rules-segments] button[data-value="builtin"]')
    expect(builtin.exists()).toBe(true)
    expect(builtin.classes()).toContain('is-selected')
    expect(summaryMock).toHaveBeenCalled()
    await waitFor(() => builtin.text().includes('12'))
    expect(builtin.text()).toContain('12')
  })

  it('行内开关切换启用状态：调 updateRule、提示草稿已保存、状态条出现未发布', async () => {
    listRulesMock.mockResolvedValue(onePage([ruleOf({ id: 1, rule_type: 'keyword', enabled: true })]))
    updateRuleMock.mockResolvedValue(ruleOf({ id: 1, rule_type: 'keyword', enabled: false }))
    const { w } = await mountGuard('/platform/guard?tab=rules')

    await pickSegment(w, 'keyword')
    await waitFor(() => w.find('[data-test=guard-rules-toggle-1]').exists())
    await w.find('[data-test=guard-rules-toggle-1]').trigger('click')

    await waitFor(() => updateRuleMock.mock.calls.length === 1)
    expect(updateRuleMock.mock.calls[0][0]).toBe(1)
    expect(updateRuleMock.mock.calls[0][1].enabled).toBe(false)

    await waitFor(() => useToast().toasts.value.some((item) => item.message.includes('草稿已保存')))
    await waitFor(() => w.find('[data-test=guard-unpublished]').exists())
    expect(w.find('[data-test=guard-unpublished]').exists()).toBe(true)
  })

  it('词表分类卡按分类筛选，再点一次取消', async () => {
    const { w } = await mountGuard('/platform/guard?tab=rules')
    await pickSegment(w, 'keyword')
    await waitFor(() => w.find('[data-test=guard-rules-category-cards]').exists())

    const card = w.find('[data-test=guard-rules-category-content_illegal]')
    expect(card.exists()).toBe(true)
    expect(card.text()).toContain('违法违禁')
    expect(card.text()).toContain('14590')

    await card.trigger('click')
    await waitFor(() => listRulesMock.mock.calls.some((call) => call[0].category === 'content_illegal'))
    expect(listRulesMock.mock.calls.some((call) => call[0].category === 'content_illegal')).toBe(true)

    await w.find('[data-test=guard-rules-category-content_illegal]').trigger('click')
    await waitFor(() => listRulesMock.mock.calls[listRulesMock.mock.calls.length - 1][0].category === '')
    expect(listRulesMock.mock.calls[listRulesMock.mock.calls.length - 1][0].category).toBe('')
  })

  it('加白名单：弹窗预填白名单类型、词条与名称', async () => {
    listRulesMock.mockResolvedValue(onePage([ruleOf({ id: 1, rule_type: 'keyword', pattern: '手机号', enabled: true })]))
    const { w } = await mountGuard('/platform/guard?tab=rules')

    await pickSegment(w, 'keyword')
    await waitFor(() => w.find('[data-test=guard-rules-whitelist-1]').exists())
    await w.find('[data-test=guard-rules-whitelist-1]').trigger('click')

    await waitFor(() => !!$('[data-test=guard-rule-modal]'))
    expect($('[data-test=guard-rule-modal]')).not.toBeNull()
    expect(text('[data-test=guard-rule-type]')).toContain('白名单')
    expect($<HTMLTextAreaElement>('[data-test=guard-rule-pattern] textarea')!.value).toBe('手机号')
    // GxInput 把 data-test 透传到 <input> 本身（inheritAttrs: false + v-bind="inputAttrs"）
    expect($<HTMLInputElement>('[data-test=guard-rule-name]')!.value).toBe('白名单: 手机号')
  })

  it('内置规则行的删除按钮禁用并说明原因', async () => {
    listRulesMock.mockResolvedValue(onePage([ruleOf({ id: 5, rule_type: 'builtin', name: '身份证', pattern: '' })]))
    const { w } = await mountGuard('/platform/guard?tab=rules')
    await waitFor(() => w.find('[data-test=guard-rules-delete-5]').exists())

    const del = w.find('[data-test=guard-rules-delete-5]')
    expect((del.element as HTMLButtonElement).disabled).toBe(true)
    expect(del.attributes('title')).toBe('内置规则不可删除')
  })
})

describe('GuardView: 内容合规词表与密级解耦', () => {
  it('内容合规分类的规则行密级列显示 —，pii 行仍显示 L5', async () => {
    listRulesMock.mockResolvedValue(
      onePage([
        ruleOf({ id: 1, category: 'content_politics', data_level: 1, pattern: '某词' }),
        ruleOf({ id: 2, category: 'pii', data_level: 5, pattern: '手机号' })
      ])
    )
    const { w } = await mountGuard('/platform/guard?tab=rules')
    await pickSegment(w, 'keyword')
    await waitFor(() => $$('[data-test=guard-rules-level]').length === 2)

    const cells = $$('[data-test=guard-rules-level]')
    expect(cells.map((el) => el.textContent?.trim())).toEqual(['—', 'L5'])
    expect(cells[0].getAttribute('title')).toBe('内容合规规则不参与数据密级评定')
    // 数据定密类的 title 仍是密级的中文说明
    expect(cells[1].getAttribute('title')).toContain('L5 · 高敏')
  })

  it('选中「涉政敏感」分类卡后出现「停用本分类」，确认后调 updateRuleCategoryStatus 并提示需发布', async () => {
    const { w } = await mountGuard('/platform/guard?tab=rules')
    await pickSegment(w, 'keyword')
    await waitFor(() => w.find('[data-test=guard-rules-category-content_politics]').exists())
    await w.find('[data-test=guard-rules-category-content_politics]').trigger('click')

    // 该分类 320 条全部启用 → 按钮是「停用本分类」
    await waitFor(() => w.find('[data-test=guard-rules-category-toggle]').exists())
    const toggle = w.find('[data-test=guard-rules-category-toggle]')
    expect(toggle.text()).toBe('停用本分类')

    await toggle.trigger('click')
    await waitFor(() => !!$('.modal-content'))
    const dialogText = $('.modal-content')!.textContent ?? ''
    expect(dialogText).toContain('只影响草稿')
    expect(dialogText).toContain('发布生效')

    await clickDialogFooter('停用本分类')
    await waitFor(() => updateRuleCategoryStatusMock.mock.calls.length === 1)
    expect(updateRuleCategoryStatusMock).toHaveBeenCalledWith('content_politics', false)

    await waitFor(() => useToast().toasts.value.some((item) => item.message.includes('已停用')))
    const messages = useToast().toasts.value.map((item) => item.message).join(' ')
    expect(messages).toContain('320')
    expect(messages).toContain('发布生效')
    // 列表与统计卡都重读
    await waitFor(() => summaryMock.mock.calls.length >= 2)
  })

  it('规则弹窗选内容合规分类时密级下拉消失、出现提示，提交的 data_level 为 1', async () => {
    const { w } = await mountGuard('/platform/guard?tab=rules')
    await waitFor(() => w.find('[data-test=guard-rules-create]').exists())
    await w.find('[data-test=guard-rules-create]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-rule-modal]'))

    // 默认分类 general：密级下拉在，提示不在
    expect($('[data-test=guard-rule-data-level]')).not.toBeNull()
    expect($('[data-test=guard-rule-content-level-hint]')).toBeNull()

    await clickEl('[data-test=guard-rule-category-content_politics]')
    await waitFor(() => $('[data-test=guard-rule-data-level]') === null)
    expect($('[data-test=guard-rule-content-level-hint]')!.textContent).toContain('不参与 L1–L7 数据密级评定')

    await typeInto('[data-test=guard-rule-name]', '涉政敏感词')
    await typeInto('[data-test=guard-rule-pattern] textarea', '某词')
    await clickEl('[data-test=guard-rule-save]')

    await waitFor(() => createRuleMock.mock.calls.length === 1)
    expect(createRuleMock.mock.calls[0][0].category).toBe('content_politics')
    expect(createRuleMock.mock.calls[0][0].data_level).toBe(1)
  })

  it('批量导入词表模式选内容合规分类时密级下拉消失，提交的每条 data_level 为 1', async () => {
    const { w } = await mountGuard('/platform/guard?tab=rules')
    await waitFor(() => w.find('[data-test=guard-rules-import]').exists())
    await w.find('[data-test=guard-rules-import]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-import-modal]'))

    await typeInto('[data-test=guard-import-lines] textarea', '词一\n词二')
    expect($('[data-test=guard-import-data-level]')).not.toBeNull()

    await clickEl('[data-test=guard-import-category-content_politics]')
    await waitFor(() => $('[data-test=guard-import-data-level]') === null)
    expect($('[data-test=guard-import-content-level-hint]')!.textContent).toContain('不参与 L1–L7 数据密级评定')

    await clickEl('[data-test=guard-import-submit]')
    await waitFor(() => batchImportRulesMock.mock.calls.length === 1)
    const items = batchImportRulesMock.mock.calls[0][0]
    expect(items).toHaveLength(2)
    expect(items.map((item) => item.data_level)).toEqual([1, 1])
    expect(items.every((item) => item.category === 'content_politics')).toBe(true)
  })

  it('审计命中明细里内容合规分类的密级列显示 —，数据定密类仍是 L5', async () => {
    const hitOf = (over: Partial<GuardAuditHit> = {}): GuardAuditHit => ({
      rule_id: 7,
      rule_type: 'keyword',
      category: 'pii',
      action: 'warn',
      mask_style: 'replace',
      data_level: 5,
      offset: 0,
      length: 2,
      preview: '**',
      rule_name: '手机号',
      field_path: 'messages.0.content',
      role: 'user',
      ...over
    })
    const event = eventOf({
      id: 7,
      hit_count: 2,
      hits: [hitOf({ rule_id: 1, category: 'content_politics', data_level: 1, rule_name: '涉政词' }), hitOf()]
    })
    listEventsMock.mockResolvedValue(eventPage([event], 1))
    getEventMock.mockResolvedValue(event)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => $$('[data-test=guard-events-drawer-hit-level]').length === 2)

    const cells = $$('[data-test=guard-events-drawer-hit-level]')
    expect(cells.map((el) => el.textContent?.trim())).toEqual(['—', 'L5'])
    expect(cells[0].getAttribute('title')).toBe('内容合规规则不参与数据密级评定')
  })

  it('演练命中明细里内容合规分类的密级列显示 —，数据定密类仍是 L5', async () => {
    dryRunMock.mockResolvedValue({
      final_action: 'warn',
      data_level: 5,
      sensitive_content: true,
      attachment_hit: false,
      masked: false,
      hit_count: 2,
      hits: [
        {
          rule_id: 1,
          rule_type: 'keyword',
          rule_name: '涉政词',
          category: 'content_politics',
          action: 'warn',
          mask_style: 'replace',
          data_level: 1,
          priority: 10,
          offset: 0,
          length: 2,
          preview: '**'
        },
        {
          rule_id: 2,
          rule_type: 'keyword',
          rule_name: '手机号',
          category: 'pii',
          action: 'warn',
          mask_style: 'replace',
          data_level: 5,
          priority: 10,
          offset: 3,
          length: 2,
          preview: '**'
        }
      ],
      snapshot_version: 7,
      policy_version: 4,
      latency_us: 120,
      ignore_enabled: false,
      policy_enabled: true
    })
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '运行中')

    await clickEl('[data-test=guard-dry-run-open]')
    await waitFor(() => !!$('[data-test=guard-dry-run-form]'))
    await typeInto('[data-test=guard-dry-run-text] textarea', '某词 13812345678')
    $('[data-test=guard-dry-run-form]')!.dispatchEvent(new Event('submit'))
    await waitFor(() => $$('[data-test=guard-dry-run-hit-level]').length === 2)

    const cells = $$('[data-test=guard-dry-run-hit-level]')
    expect(cells.map((el) => el.textContent?.trim())).toEqual(['—', 'L5'])
    expect(cells[0].getAttribute('title')).toBe('内容合规规则不参与数据密级评定')
  })
})

describe('GuardView: 策略页', () => {
  it('快速上手引导条可关闭，关闭状态记在 localStorage', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-quick-start]').exists())
    expect(w.find('[data-test=guard-policy-quick-start]').isVisible()).toBe(true)

    await w.find('[data-test=guard-policy-quick-start-close]').trigger('click')
    await flushPromises()

    expect(w.find('[data-test=guard-policy-quick-start]').exists()).toBe(false)
    expect(localStorage.getItem('gatex.guard.policy.quickStartDismissed')).toBe('1')
  })

  it('高级配置默认折叠，点标题栏展开', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-advanced-body]').exists())

    const body = w.find('[data-test=guard-policy-advanced-body]')
    expect(body.exists()).toBe(true)
    expect(body.isVisible()).toBe(false)

    await w.find('[data-test=guard-policy-advanced-toggle]').trigger('click')
    await flushPromises()
    expect(w.find('[data-test=guard-policy-advanced-body]').isVisible()).toBe(true)
  })

  it('常用配置只留 3 项，PII 开关与失效模式不再展示但值仍回传', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-form]').exists())

    // 常用配置：启用安全防护 / 敏感请求兜底动作 / 多模态输入管控
    expect(w.find('[data-test=guard-policy-enabled]').exists()).toBe(true)
    expect(w.find('[data-test=guard-policy-default-action]').exists()).toBe(true)
    expect(w.find('[data-test=guard-policy-attachment-enabled]').exists()).toBe(true)
    // 移除的两项
    expect(w.find('[data-test=guard-policy-pii-enabled]').exists()).toBe(false)
    expect(w.find('[data-test=guard-policy-fail-mode]').exists()).toBe(false)

    // 控件没了，但提交给后端的字段一个不少
    await w.find('[data-test=guard-policy-form]').trigger('submit')
    await waitFor(() => updatePolicyMock.mock.calls.length === 1)
    const sent = updatePolicyMock.mock.calls[0][0]
    expect(sent.pii_enabled).toBe(policy.pii_enabled)
    expect(sent.fail_mode).toBe(policy.fail_mode)
  })

  it('高级配置展开后底部也有保存按钮，与常用配置共用提交', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-advanced-body]').exists())
    await w.find('[data-test=guard-policy-advanced-toggle]').trigger('click')
    await flushPromises()

    const advancedSave = w.find('[data-test=guard-policy-save-advanced]')
    expect(advancedSave.exists()).toBe(true)
    expect(advancedSave.isVisible()).toBe(true)

    await advancedSave.trigger('click')
    await waitFor(() => updatePolicyMock.mock.calls.length === 1)
    expect(updatePolicyMock).toHaveBeenCalledTimes(1)
  })

  it('敏感等级阈值是带中文说明的下拉，选中后提交数字', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-form]').exists())

    // 不再是手填数字框：控件是 GxSelect，选项带中文分级说明
    const trigger = $('[data-test=guard-policy-threshold] button[aria-haspopup="listbox"]')
    expect(trigger).not.toBeNull()
    expect($('[data-test=guard-policy-threshold] input')).toBeNull()

    await pickLevel('[data-test=guard-policy-threshold]', 'L5 · 高敏（身份证、银行卡、多模态输入）')
    expect($('[data-test=guard-policy-threshold]')!.textContent).toContain('L5 · 高敏')

    await w.find('[data-test=guard-policy-form]').trigger('submit')
    await waitFor(() => updatePolicyMock.mock.calls.length === 1)
    // 提交给后端的仍是数字，不是下拉的字符串值
    expect(updatePolicyMock.mock.calls[0][0].sensitive_level_threshold).toBe(5)
  })

  it('审计留存模式：默认脱敏上下文，选原始片段时给出明文风险提示，并随保存提交', async () => {
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-form]').exists())
    await w.find('[data-test=guard-policy-advanced-toggle]').trigger('click')
    await flushPromises()

    // 初值来自服务端（masked_context），说明文字跟着选中项走
    expect($('[data-test=guard-policy-excerpt-mode]')!.textContent).toContain('脱敏上下文')
    expect(text('[data-test=guard-policy-excerpt-mode-help]')).toContain('前后各约 100 字')
    expect($('[data-test=guard-policy-excerpt-mode-risk]')).toBeNull()

    await pickLevel('[data-test=guard-policy-excerpt-mode]', '原始片段留存（默认）')
    await flushPromises()
    // 风险提示说的是「这是默认档位、原文会落库」，不是「你正在开启一个危险选项」
    const risk = $('[data-test=guard-policy-excerpt-mode-risk]')!.textContent ?? ''
    expect(risk).toContain('明文写入审计表')
    expect(risk).toContain('这是默认档位')
    expect(risk).toContain('缩短保留天数')
    // 三档说明都要写清各自的代价：去重 + 二次请求留痕 / 不落原文 / 零原文
    expect(text('[data-test=guard-policy-excerpt-mode-help]')).toContain('内容哈希去重')
    expect(text('[data-test=guard-policy-excerpt-mode-help]')).toContain('二次请求并留痕')

    await w.find('[data-test=guard-policy-form]').trigger('submit')
    await waitFor(() => updatePolicyMock.mock.calls.length === 1)
    expect(updatePolicyMock.mock.calls[0][0].audit_excerpt_mode).toBe('raw_excerpt')
  })

  it('409 版本冲突时给出提示，重新加载后再次读策略', async () => {
    updatePolicyMock.mockRejectedValueOnce({ reason: 'GATEX_GUARD_VERSION_CONFLICT' })
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-policy-form]').exists())
    expect(getPolicyMock).toHaveBeenCalledTimes(1)

    await w.find('[data-test=guard-policy-form]').trigger('submit')
    await waitFor(() => w.find('[data-test=guard-policy-conflict]').exists())
    expect(w.find('[data-test=guard-policy-conflict]').text()).toContain('策略已被其他人修改')

    await w.find('[data-test=guard-policy-reload]').trigger('click')
    await waitFor(() => getPolicyMock.mock.calls.length === 2)
    expect(getPolicyMock).toHaveBeenCalledTimes(2)
    await waitFor(() => !w.find('[data-test=guard-policy-conflict]').exists())
  })
})

describe('GuardView: 合规页', () => {
  it('账号表给出最高密级与内网合规两列', async () => {
    listAccountsMock.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    getAccountComplianceMock.mockResolvedValue({ account_id: 9, max_data_level: 3, is_internal: true, configured: true })
    const { w } = await mountGuard('/platform/guard?tab=compliance')

    await waitFor(() => w.find('[data-test=guard-compliance-account-table]').exists())
    const table = w.find('[data-test=guard-compliance-account-table]').text()
    expect(table).toContain('最高密级')
    expect(table).toContain('内网合规')

    await waitFor(() => text('[data-test=guard-compliance-account-level-9]') === 'L3')
    expect(text('[data-test=guard-compliance-account-level-9]')).toBe('L3')
    expect(text('[data-test=guard-compliance-account-internal-9]')).toBe('是')
  })

  it('账号服务未接入（503）时给出告警并禁用保存', async () => {
    listAccountsMock.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 20, pages: 1 })
    // 列表页读得到（按钮可用），打开表单时账号服务已经不可用。
    getAccountComplianceMock.mockResolvedValueOnce({ account_id: 9, max_data_level: 3, is_internal: true, configured: true })
    getAccountComplianceMock.mockRejectedValue({ reason: 'GATEX_GUARD_ACCOUNT_STORE_UNAVAILABLE' })
    const { w } = await mountGuard('/platform/guard?tab=compliance')

    await waitFor(() => w.find('[data-test=guard-compliance-account-configure]').exists())
    await waitFor(() => !(w.find('[data-test=guard-compliance-account-configure]').element as HTMLButtonElement).disabled)

    await w.find('[data-test=guard-compliance-account-configure]').trigger('click')
    await waitFor(() => w.find('[data-test=guard-compliance-unavailable]').exists())

    expect(w.find('[data-test=guard-compliance-unavailable]').text()).toContain('账号服务未接入')
    await waitFor(() => !!$('[data-test=guard-compliance-account-form-save]'))
    const save = $<HTMLButtonElement>('[data-test=guard-compliance-account-form-save]')!
    expect(save.disabled).toBe(true)
  })
})

describe('GuardView: 审计页', () => {
  it('筛选区换成 QueryFilter，旧的 guard-events-filter 不再存在', async () => {
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=query-filter]').exists())

    expect(w.find('[data-test=query-filter]').exists()).toBe(true)
    expect(w.find('[data-test=guard-events-filter]').exists()).toBe(false)
  })

  it('时间跨度超过 93 天时拦住查询，不发请求', async () => {
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=guard-events-filter-range]').exists())
    await waitFor(() => listEventsMock.mock.calls.length === 1)

    const day = (offset: number): string => {
      const d = new Date()
      d.setDate(d.getDate() + offset)
      const pad = (n: number) => String(n).padStart(2, '0')
      return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
    }

    // 打开日期选择器，把起止日期改成跨度 201 天，再点「应用」。
    const trigger = $('[data-test=guard-events-filter-range] .date-picker-trigger')
    expect(trigger).not.toBeNull()
    ;(trigger as HTMLElement).click()
    await flushPromises()

    const inputs = Array.from(document.querySelectorAll<HTMLInputElement>('.date-picker-dropdown input[type=date]'))
    expect(inputs).toHaveLength(2)
    inputs[0].value = day(-200)
    inputs[0].dispatchEvent(new Event('input'))
    inputs[1].value = day(0)
    inputs[1].dispatchEvent(new Event('input'))
    await flushPromises()

    const apply = document.querySelector<HTMLElement>('.date-picker-actions button')
    expect(apply).not.toBeNull()
    apply!.click()
    await flushPromises()

    await waitFor(() => w.find('[data-test=guard-events-filter-range-error]').exists())
    expect(w.find('[data-test=guard-events-filter-range-error]').text()).toContain('时间跨度不能超过 93 天')

    const before = listEventsMock.mock.calls.length
    await w.find('[data-test=qf-search]').trigger('click')
    await flushPromises()
    expect(listEventsMock.mock.calls.length).toBe(before)
  })

  it('已软删 Key 在 owner 列带「已删除」标记，未删的不带', async () => {
    listEventsMock.mockResolvedValue(
      eventPage([
        eventOf({ id: 1, api_key_id: 4, api_key_name: 'old', api_key_prefix: 'sk-o****gone', api_key_deleted: true }),
        eventOf({ id: 2, api_key_id: 5, api_key_name: 'live', api_key_prefix: 'sk-l****live' })
      ])
    )
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.findAll('[data-test=guard-events-owner]').length === 2)

    const owners = w.findAll('[data-test=guard-events-owner]')
    expect(owners[0].text()).toContain('old')
    expect(owners[0].text()).toContain('已删除')
    expect(owners[1].text()).toContain('live')
    expect(owners[1].text()).not.toContain('已删除')
  })

  it('原文被扣住时默认遮罩，抽屉里看不到原文', async () => {
    const raw = eventOf({ id: 3, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    listEventsMock.mockResolvedValue(eventPage([raw], 1))
    getEventMock.mockResolvedValue(raw)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-masked]'))

    expect(text('[data-test=guard-events-drawer-excerpt-mode]')).toBe('原始片段')
    // 遮罩态：模糊且不可选中，里面是占位文案（原文根本没下发），上面盖着展开按钮
    const pre = $<HTMLElement>('[data-test=guard-events-drawer-excerpt]')!
    expect(pre.className).toContain('blur-sm')
    expect(pre.className).toContain('select-none')
    // 空摘录 + 遮罩时靠 min-h 撑住高度，不能塌成一条缝
    expect(pre.className).toContain('min-h-[96px]')
    expect(pre.textContent).toContain('原文已隐藏，点击展开查看')
    expect($('[data-test=guard-events-drawer-excerpt-reveal]')).not.toBeNull()
    expect(revealGuardEventMock).not.toHaveBeenCalled()
  })

  it('点「展开查看原文」才向服务端要原文，拿到后解除遮罩', async () => {
    const raw = eventOf({ id: 3, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    listEventsMock.mockResolvedValue(eventPage([raw], 1))
    getEventMock.mockResolvedValue(raw)
    revealGuardEventMock.mockResolvedValue({ source: 'pg_fallback', input_excerpt: 'sk-live-1234567890', fields: [] })
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-reveal]'))

    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => revealGuardEventMock.mock.calls.length === 1)
    expect(revealGuardEventMock.mock.calls[0][0]).toBe(3)

    await waitFor(() => !$('[data-test=guard-events-drawer-excerpt-masked]'))
    const pre = $<HTMLElement>('[data-test=guard-events-drawer-excerpt]')!
    expect(pre.className).not.toContain('blur-sm')
    expect(pre.textContent).toBe('sk-live-1234567890')
    expect($('[data-test=guard-events-drawer-excerpt-error]')).toBeNull()
  })

  it('展开失败时保持遮罩并给出错误提示', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const raw = eventOf({ id: 5, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    listEventsMock.mockResolvedValue(eventPage([raw], 1))
    getEventMock.mockResolvedValue(raw)
    revealGuardEventMock.mockRejectedValueOnce({ status: 500, message: '服务端开小差了' })
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-reveal]'))

    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-error]'))

    // 拿不到原文就不能假装展开：遮罩还在，错误提示说清楚
    expect($('[data-test=guard-events-drawer-excerpt-masked]')).not.toBeNull()
    expect(text('[data-test=guard-events-drawer-excerpt-error]')).toContain('展开失败')
    expect(text('[data-test=guard-events-drawer-excerpt-error]')).toContain('服务端开小差了')
    expect(warn).toHaveBeenCalled()
    warn.mockRestore()
  })

  it('历史行（excerpt_mode 为空）标「历史记录」，提示说实话：只存了标记，没存原文', async () => {
    const legacy = eventOf({ id: 6, excerpt_mode: '', excerpt_withheld: false, input_excerpt: '[REDACTED]' })
    listEventsMock.mockResolvedValue(eventPage([legacy], 1))
    getEventMock.mockResolvedValue(legacy)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt]'))

    // 展示上必须区分：这行写入时还没有留存模式，套用 masked_context 的说法就是假话
    expect(text('[data-test=guard-events-drawer-excerpt-mode]')).toBe('历史记录')
    const hint = text('[data-test=guard-events-drawer-excerpt-hint]')
    expect(hint).toContain('未保存原文')
    expect(hint).not.toContain('命中点前后各约 100 字')
    expect($('[data-test=guard-events-drawer]')!.textContent).not.toContain('已脱敏上下文')
    // 兜底行为不变：不遮罩、不需要 reveal，直接把标记显示出来
    expect($('[data-test=guard-events-drawer-excerpt-masked]')).toBeNull()
    expect($('[data-test=guard-events-drawer-excerpt-reveal]')).toBeNull()
    expect(text('[data-test=guard-events-drawer-excerpt]')).toBe('[REDACTED]')
    expect(revealGuardEventMock).not.toHaveBeenCalled()
  })

  it('历史行的命中明细下方说明「未保存规则名称与触发位置」', async () => {
    const legacy = eventOf({ id: 61, excerpt_mode: '', excerpt_withheld: false, input_excerpt: '[REDACTED]', hit_count: 1 })
    listEventsMock.mockResolvedValue(eventPage([legacy], 1))
    getEventMock.mockResolvedValue(legacy)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-hits-legacy]'))

    expect(text('[data-test=guard-events-drawer-hits-legacy]')).toBe('历史记录未保存规则名称与触发位置。')
  })

  it('非历史行的命中明细下方没有那条说明', async () => {
    const raw = eventOf({ id: 62, excerpt_mode: 'raw_excerpt', excerpt_withheld: false, input_excerpt: 'sk-live-1', hit_count: 1 })
    listEventsMock.mockResolvedValue(eventPage([raw], 1))
    getEventMock.mockResolvedValue(raw)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt]'))

    expect($('[data-test=guard-events-drawer-hits-legacy]')).toBeNull()
  })

  it('换一条事件后遮罩重置，上一次展开的原文不会带过去', async () => {
    const first = eventOf({ id: 3, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    const second = eventOf({ id: 4, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    listEventsMock.mockResolvedValue(eventPage([first, second], 2))
    getEventMock.mockResolvedValueOnce(first).mockResolvedValueOnce(second)
    revealGuardEventMock.mockResolvedValue({ source: 'pg_fallback', input_excerpt: 'sk-live-1234567890', fields: [] })
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.findAll('[data-test=guard-events-detail]').length === 2)
    await w.findAll('[data-test=guard-events-detail]')[0].trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-reveal]'))
    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => !$('[data-test=guard-events-drawer-excerpt-masked]'))

    // 换到第二条：回到遮罩态，且看不到上一条的原文
    await w.findAll('[data-test=guard-events-detail]')[1].trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-masked]'))
    expect($('[data-test=guard-events-drawer-excerpt]')!.textContent).not.toContain('sk-live-1234567890')
    expect($('[data-test=guard-events-drawer-excerpt]')!.textContent).toContain('原文已隐藏，点击展开查看')
  })

  it('纯净放行抽检行（零命中）同样遮罩，提示说清存的是原文抽检片段', async () => {
    const sampled = eventOf({
      id: 8,
      excerpt_mode: 'masked_context',
      excerpt_withheld: true,
      input_excerpt: '',
      hit_count: 0
    })
    listEventsMock.mockResolvedValue(eventPage([sampled], 1))
    getEventMock.mockResolvedValue(sampled)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-masked]'))

    expect(text('[data-test=guard-events-drawer-excerpt-mode]')).toBe('脱敏上下文')
    expect($('[data-test=guard-events-drawer]')!.textContent).toContain('纯净放行抽检片段')
    expect($('[data-test=guard-events-drawer]')!.textContent).not.toContain('已脱敏上下文')
    expect($('[data-test=guard-events-drawer-excerpt-reveal]')).not.toBeNull()
  })

  it('reveal 返回空串也解除遮罩，不报错也不残留', async () => {
    const raw = eventOf({ id: 9, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    listEventsMock.mockResolvedValue(eventPage([raw], 1))
    getEventMock.mockResolvedValue(raw)
    revealGuardEventMock.mockResolvedValue({ source: 'pg_fallback', input_excerpt: '', fields: [] })
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-reveal]'))

    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => !$('[data-test=guard-events-drawer-excerpt-masked]'))

    // 遮罩靠布尔位解除：空串是服务端的答复，不能把用户卡在按钮上
    expect($('[data-test=guard-events-drawer-excerpt-error]')).toBeNull()
    expect($('[data-test=guard-events-drawer-excerpt-reveal]')).toBeNull()
    expect(text('[data-test=guard-events-drawer-excerpt]')).toBe('—')
  })

  it('未知的 excerpt_mode 不渲染裸 i18n key，按脱敏上下文兜底', async () => {
    const future = eventOf({
      id: 10,
      excerpt_mode: 'future_mode' as unknown as GuardEvent['excerpt_mode'],
      excerpt_withheld: false,
      input_excerpt: '138****5678',
      hit_count: 2
    })
    listEventsMock.mockResolvedValue(eventPage([future], 1))
    getEventMock.mockResolvedValue(future)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt]'))

    expect(text('[data-test=guard-events-drawer-excerpt-mode]')).toBe('脱敏上下文')
    expect($('[data-test=guard-events-drawer]')!.textContent).not.toContain('excerptModes')
    expect(text('[data-test=guard-events-drawer-excerpt]')).toBe('138****5678')
  })

  it('有命中的脱敏上下文行，提示是「已脱敏上下文」', async () => {
    const masked = eventOf({
      id: 11,
      excerpt_mode: 'masked_context',
      excerpt_withheld: false,
      input_excerpt: '138****5678',
      hit_count: 3
    })
    listEventsMock.mockResolvedValue(eventPage([masked], 1))
    getEventMock.mockResolvedValue(masked)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt]'))

    expect(text('[data-test=guard-events-drawer-excerpt-mode]')).toBe('脱敏上下文')
    expect($('[data-test=guard-events-drawer]')!.textContent).toContain('已脱敏上下文')
    expect($('[data-test=guard-events-drawer]')!.textContent).not.toContain('纯净放行抽检')
    expect($('[data-test=guard-events-drawer]')!.textContent).not.toContain('历史记录')
  })

  it('原始片段 + 零命中：提示说「未命中任何规则 / 前 256 字」，不说「命中内容未脱敏」', async () => {
    const sampled = eventOf({
      id: 13,
      excerpt_mode: 'raw_excerpt',
      excerpt_withheld: true,
      input_excerpt: '',
      hit_count: 0
    })
    listEventsMock.mockResolvedValue(eventPage([sampled], 1))
    getEventMock.mockResolvedValue(sampled)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-masked]'))

    const drawer = $('[data-test=guard-events-drawer]')!.textContent ?? ''
    expect(drawer).toContain('未命中任何规则')
    expect(drawer).toContain('前 256 字')
    expect(drawer).not.toContain('命中内容未脱敏')
  })

  it('原始片段 + 有命中：提示说「命中内容未脱敏」', async () => {
    const raw = eventOf({
      id: 14,
      excerpt_mode: 'raw_excerpt',
      excerpt_withheld: true,
      input_excerpt: '',
      hit_count: 2
    })
    listEventsMock.mockResolvedValue(eventPage([raw], 1))
    getEventMock.mockResolvedValue(raw)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-masked]'))

    const drawer = $('[data-test=guard-events-drawer]')!.textContent ?? ''
    expect(drawer).toContain('命中内容未脱敏')
    expect(drawer).not.toContain('未命中任何规则')
  })

  it('严格脱敏行不谎称存了抽检片段，并说明 [BLOCKED] / [REDACTED] 标记', async () => {
    const strict = eventOf({
      id: 12,
      excerpt_mode: 'strict_redacted',
      excerpt_withheld: false,
      input_excerpt: '',
      hit_count: 0
    })
    listEventsMock.mockResolvedValue(eventPage([strict], 1))
    getEventMock.mockResolvedValue(strict)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt]'))

    const drawer = $('[data-test=guard-events-drawer]')!.textContent ?? ''
    expect(drawer).toContain('严格脱敏：只记录命中的规则与位置')
    expect(drawer).toContain('[BLOCKED]')
    expect(drawer).toContain('[REDACTED]')
    expect(drawer).not.toContain('纯净放行抽检')
  })

  it('命中明细给出规则名称与触发位置两列，历史命中缺字段时降级为占位符', async () => {
    const hit = {
      rule_id: 7,
      rule_type: 'keyword',
      category: 'pii',
      action: 'mask' as const,
      mask_style: 'keep_last_4' as const,
      data_level: 3,
      offset: 0,
      length: 11,
      preview: '138****5678'
    }
    const event = eventOf({
      id: 7,
      hits: [
        { ...hit, rule_name: '手机号', field_path: 'messages.6.content', role: 'tool' },
        { ...hit, rule_id: 8, rule_name: '手机号', field_path: 'messages.0.content' },
        { ...hit, rule_id: 9 }
      ]
    })
    listEventsMock.mockResolvedValue(eventPage([event], 1))
    getEventMock.mockResolvedValue(event)
    const { w } = await mountGuard('/platform/guard?tab=events')

    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => $$('[data-test=guard-events-drawer-hit-location]').length === 3)

    const drawerText = $('[data-test=guard-events-drawer]')!.textContent ?? ''
    expect(drawerText).toContain('规则名称')
    expect(drawerText).toContain('触发位置')

    const names = $$('[data-test=guard-events-drawer-hit-rule-name]').map((el) => el.textContent?.trim())
    expect(names).toEqual(['手机号', '手机号', '—'])
    // field_path + role 拼成一行；只有其一时只显示有的那个
    const locations = $$('[data-test=guard-events-drawer-hit-location]').map((el) => el.textContent?.trim())
    expect(locations).toEqual(['messages.6.content · tool', 'messages.0.content', '—'])
  })
})

describe('GuardView: 审计页 · 命中字段原文卡片', () => {
  /** 一个命中字段窗口：默认一段无命中的文本、未截断、未过期。 */
  const fieldOf = (over: Partial<GuardRevealField> = {}): GuardRevealField => ({
    field_path: 'messages.6.content',
    role: 'tool',
    content_hash: 'sha256:abc',
    byte_size: 2048,
    hit_count: 0,
    truncated: false,
    expired: false,
    segments: [{ text: 'plain ' }],
    ...over
  })

  const revealHitOf = (ruleId: number, ruleName = '密钥凭证'): GuardRevealHit => ({
    rule_id: ruleId,
    rule_name: ruleName,
    category: 'secret',
    action: 'block',
    data_level: 4
  })

  /** 命中明细表的一行（只有定位联动关心的字段）。 */
  const auditHitOf = (ruleId: number, ruleName: string, fieldPath: string, role: string): GuardAuditHit => ({
    rule_id: ruleId,
    rule_type: 'builtin',
    category: 'secret',
    action: 'block',
    mask_style: 'replace',
    data_level: 4,
    offset: 0,
    length: 11,
    preview: 'sk-****',
    rule_name: ruleName,
    field_path: fieldPath,
    role
  })

  /** 打开第一条事件的详情抽屉并点「展开查看原文」。 */
  async function revealFirst(event: GuardEvent, fields: GuardRevealField[]) {
    listEventsMock.mockResolvedValue(eventPage([event], 1))
    getEventMock.mockResolvedValue(event)
    revealGuardEventMock.mockResolvedValue({ source: 'pg_fallback', input_excerpt: 'input-excerpt-fallback', fields })
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-reveal]'))
    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => revealGuardEventMock.mock.calls.length === 1)
    await flushPromises()
    return w
  }

  it('fields 非空时渲染卡片：<mark> 数等于命中段数，原文按文本节点渲染', async () => {
    const segments = [
      { text: 'key=' },
      { text: '<img src=x onerror="alert(1)">', hit: revealHitOf(7) },
      { text: ' tail ' },
      { text: 'sk-live-1234567890', hit: revealHitOf(8, '手机号') }
    ]
    const event = eventOf({
      id: 21,
      excerpt_mode: 'raw_excerpt',
      excerpt_withheld: true,
      hit_field_count: 1,
      hit_count: 2
    })
    await revealFirst(event, [fieldOf({ segments, hit_count: 2 })])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    expect($$('[data-test=guard-events-drawer-field]')).toHaveLength(1)
    const marks = $$('[data-test=guard-events-drawer-field-mark]')
    expect(marks).toHaveLength(2)

    // 命中内容逐字渲染成文本节点：不会被当成 HTML 解析（没有 v-html）
    expect(marks[0].textContent).toBe('<img src=x onerror="alert(1)">')
    expect(marks[0].querySelector('img')).toBeNull()

    // 段拼接与后端给的窗口原文逐字节相等：模板没有混进空白
    const body = $('[data-test=guard-events-drawer-field-body]')!
    expect(body.textContent).toBe(segments.map((seg) => seg.text).join(''))
    expect(body.className).toContain('whitespace-pre-wrap')
    expect(body.className).toContain('max-h-64')
    expect(body.className).toContain('overflow-auto')

    // 卡片区出现后不再重复展示 input_excerpt
    expect($('[data-test=guard-events-drawer-excerpt]')).toBeNull()

    // 头部三件事：角色标签、字段路径、命中数、大小
    expect($('[data-test=guard-events-drawer-field]')!.textContent).toContain('工具')
    expect(text('[data-test=guard-events-drawer-field-path]')).toBe('messages.6.content')
    expect(text('[data-test=guard-events-drawer-field-hits]')).toBe('命中 2 处')
    expect(text('[data-test=guard-events-drawer-field-size]')).toBe('2.0 KiB')
    // <mark> 的悬浮提示：规则名 · 密级 · 动作
    expect(marks[1].getAttribute('title')).toBe('手机号 · 密级 L4 · 阻断')
  })

  it('fields 为空（旧数据）时回退展示 input_excerpt，没有卡片区', async () => {
    const event = eventOf({ id: 22, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    await revealFirst(event, [])
    await waitFor(() => !$('[data-test=guard-events-drawer-excerpt-masked]'))

    expect($('[data-test=guard-events-drawer-fields]')).toBeNull()
    expect(text('[data-test=guard-events-drawer-excerpt]')).toBe('input-excerpt-fallback')
  })

  it('expired 的卡片显示「原文已被保留期清理」，命中数用后端的 hit_count，不渲染任何段', async () => {
    const event = eventOf({ id: 23, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 1 })
    await revealFirst(event, [fieldOf({ expired: true, hit_count: 3, segments: [{ text: 'should-not-render' }] })])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    expect(text('[data-test=guard-events-drawer-field-expired]')).toBe('原文已被保留期清理')
    // 它是「有命中」才进的列表：段被清理后数不出命中，但头部不能写成「命中 0 处」；
    // 已清理的卡片没有可定位的段，也不该补「（可定位 0 处）」这种括号
    expect(text('[data-test=guard-events-drawer-field-hits]')).toBe('命中 3 处')
    expect(text('[data-test=guard-events-drawer-field-hits]')).not.toContain('可定位')
    expect($('[data-test=guard-events-drawer-field-body]')).toBeNull()
    expect($('[data-test=guard-events-drawer]')!.textContent).not.toContain('should-not-render')
    // 已清理的卡片没有展开 / 收起按钮
    expect($('[data-test=guard-events-drawer-field-toggle]')).toBeNull()
  })

  it('expired 字段的 segments 是 null 时也不崩，按空态渲染', async () => {
    // The API sends [] for a cleaned-up field, but a null must not blank the
    // drawer: markCountOf and hitSegmentIndexes both iterate Segments.
    const event = eventOf({ id: 41, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 1 })
    await revealFirst(event, [
      fieldOf({ expired: true, hit_count: 2, segments: null as unknown as [] })
    ])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    expect(text('[data-test=guard-events-drawer-field-expired]')).toBe('原文已被保留期清理')
    expect(text('[data-test=guard-events-drawer-field-hits]')).toBe('命中 2 处')
    expect($('[data-test=guard-events-drawer-field-body]')).toBeNull()
  })

  it('全部字段 expired 时在卡片区下方补渲染摘要，并说明原文已清理', async () => {
    const event = eventOf({ id: 31, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 2 })
    await revealFirst(event, [
      fieldOf({ field_path: 'messages.0.content', expired: true, hit_count: 2, segments: [] }),
      fieldOf({ field_path: 'messages.1.content', expired: true, hit_count: 1, segments: [] })
    ])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    // 两张卡片都在（空态），下面补上 reveal 同时返回的 input_excerpt，不是「一个字都看不到」
    expect($$('[data-test=guard-events-drawer-field]')).toHaveLength(2)
    expect($$('[data-test=guard-events-drawer-field-expired]')).toHaveLength(2)
    expect(text('[data-test=guard-events-drawer-excerpt]')).toBe('input-excerpt-fallback')

    const hint = text('[data-test=guard-events-drawer-excerpt-expired-hint]')
    expect(hint).toContain('均已清理')
    expect(hint).toContain('事件写入时保留的摘要')
    // hit_field_count 在 UI 上可见：说清几个字段都没了
    expect(hint).toContain('2 个命中字段')
  })

  it('部分字段 expired 时不重复渲染摘要（正常卡片已经在展示原文）', async () => {
    const event = eventOf({ id: 32, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 2 })
    await revealFirst(event, [
      fieldOf({ field_path: 'messages.0.content', expired: true, hit_count: 1, segments: [] }),
      fieldOf({ field_path: 'messages.1.content', hit_count: 1, segments: [{ text: 'sk-', hit: revealHitOf(7) }] })
    ])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    expect($$('[data-test=guard-events-drawer-field]')).toHaveLength(2)
    expect($('[data-test=guard-events-drawer-field-expired]')).not.toBeNull()
    expect($('[data-test=guard-events-drawer-excerpt]')).toBeNull()
    expect($('[data-test=guard-events-drawer-excerpt-expired-hint]')).toBeNull()
  })

  it('truncated 的卡片说明是扫描预算造成的，保留的是已检查的前缀', async () => {
    const event = eventOf({ id: 24, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 1 })
    // 字段超过 256 KiB 扫描预算：存下来的正好是已检查的前 256 KiB
    await revealFirst(event, [fieldOf({ truncated: true, byte_size: 262144 })])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    const hint = text('[data-test=guard-events-drawer-field-truncated]')
    expect(hint).toContain('256 KiB')
    expect(hint).toContain('扫描预算')
    expect(hint).toContain('已检查')
    // 说清是网关的预算，不是「我们只存了一段」
    expect(hint).toContain('网关')
    // 头部的大小要标出「这不是字段全文」
    expect(text('[data-test=guard-events-drawer-field-size]')).toBe('256.0 KiB / 已截断')
  })

  it('未截断的卡片没有截断提示，大小就是字段大小', async () => {
    const event = eventOf({ id: 25, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 1 })
    await revealFirst(event, [fieldOf({ truncated: false, byte_size: 2048 })])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    expect($('[data-test=guard-events-drawer-field-truncated]')).toBeNull()
    expect(text('[data-test=guard-events-drawer-field-size]')).toBe('2.0 KiB')
  })

  it('写入时命中数多于窗口内可定位段数时，用括号说明可定位几处', async () => {
    const event = eventOf({ id: 33, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 1 })
    // 同一段文本被两条规则命中会合并成一个 <mark>：3 处命中只剩 2 处可定位
    await revealFirst(event, [
      fieldOf({
        hit_count: 3,
        segments: [{ text: 'a', hit: revealHitOf(7) }, { text: 'b', hit: revealHitOf(8) }, { text: 'c' }]
      })
    ])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    expect(text('[data-test=guard-events-drawer-field-hits]')).toBe('命中 3 处（可定位 2 处）')
    // 定位器的分母仍是窗口里真能滚到的段数，不被头部数字带偏
    expect(text('[data-test=guard-events-drawer-field-position]')).toBe('1/2')
    expect($$('[data-test=guard-events-drawer-field-mark]')).toHaveLength(2)
  })

  it('命中数与可定位段数相等时只显示命中数，不多加括号', async () => {
    const event = eventOf({ id: 34, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 1 })
    await revealFirst(event, [
      fieldOf({
        hit_count: 2,
        segments: [{ text: 'a', hit: revealHitOf(7) }, { text: 'b', hit: revealHitOf(8) }]
      })
    ])
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    expect(text('[data-test=guard-events-drawer-field-hits]')).toBe('命中 2 处')
    expect(text('[data-test=guard-events-drawer-field-hits]')).not.toContain('可定位')
  })

  it('3 张卡片时第 3 张默认折叠，点「展开」后显示正文', async () => {
    const fields = [
      fieldOf({ field_path: 'messages.0.content', role: 'system', segments: [{ text: 'a', hit: revealHitOf(1) }] }),
      fieldOf({ field_path: 'messages.1.content', role: 'user', segments: [{ text: 'b', hit: revealHitOf(2) }] }),
      fieldOf({ field_path: 'messages.2.content', role: 'assistant', segments: [{ text: 'c', hit: revealHitOf(3) }] })
    ]
    const event = eventOf({ id: 25, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_field_count: 3, hit_count: 3 })
    await revealFirst(event, fields)
    await waitFor(() => $$('[data-test=guard-events-drawer-field]').length === 3)

    const cards = $$('[data-test=guard-events-drawer-field]')
    expect(cards[0].getAttribute('data-expanded')).toBe('true')
    expect(cards[1].getAttribute('data-expanded')).toBe('true')
    expect(cards[2].getAttribute('data-expanded')).toBe('false')
    expect(cards[2].querySelector('[data-test=guard-events-drawer-field-body]')).toBeNull()

    const toggles = $$('[data-test=guard-events-drawer-field-toggle]')
    expect(toggles[2].textContent?.trim()).toBe('展开')
    toggles[2].dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await flushPromises()

    const third = $$('[data-test=guard-events-drawer-field]')[2]
    expect(third.getAttribute('data-expanded')).toBe('true')
    expect(third.querySelector('[data-test=guard-events-drawer-field-body]')).not.toBeNull()

    // 前两张默认展开，点「收起」要真的收起来（不是只换标签）
    const firstToggle = $$('[data-test=guard-events-drawer-field-toggle]')[0]
    expect(firstToggle.textContent?.trim()).toBe('收起')
    firstToggle.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await flushPromises()
    expect($$('[data-test=guard-events-drawer-field]')[0].getAttribute('data-expanded')).toBe('false')
  })

  it('点命中明细某一行时展开对应字段卡片并定位到那处命中', async () => {
    const paths = ['messages.0.content', 'messages.1.content', 'messages.2.content']
    const roles = ['system', 'user', 'assistant']
    const hits = [auditHitOf(7, '密钥凭证', paths[0], roles[0]), auditHitOf(8, '手机号', paths[1], roles[1]), auditHitOf(9, '内网 IP', paths[2], roles[2])]
    const fields = paths.map((fieldPath, i) =>
      fieldOf({ field_path: fieldPath, role: roles[i], segments: [{ text: `body-${i}`, hit: revealHitOf(7 + i) }] })
    )
    const event = eventOf({
      id: 26,
      excerpt_mode: 'raw_excerpt',
      excerpt_withheld: true,
      hit_field_count: 3,
      hit_count: 3,
      hits
    })
    await revealFirst(event, fields)
    await waitFor(() => $$('[data-test=guard-events-drawer-field]').length === 3)

    // 第 3 张一开始是折叠的
    expect($$('[data-test=guard-events-drawer-field]')[2].getAttribute('data-expanded')).toBe('false')

    const rows = $$('[data-test=guard-events-drawer-hits-table] tbody tr.gx-tr')
    expect(rows).toHaveLength(3)
    rows[2].dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    await flushPromises()

    const card = $$('[data-test=guard-events-drawer-field]')[2]
    expect(card.getAttribute('data-expanded')).toBe('true')
    expect(card.querySelector('[data-test=guard-events-drawer-field-mark]')!.getAttribute('data-active')).toBe('true')
  })

  it('hit_field_count > 0 且 excerpt_withheld 时先遮罩，展开后才渲染卡片', async () => {
    const event = eventOf({
      id: 27,
      excerpt_mode: 'raw_excerpt',
      excerpt_withheld: true,
      hit_field_count: 2,
      hit_count: 2
    })
    listEventsMock.mockResolvedValue(eventPage([event], 1))
    getEventMock.mockResolvedValue(event)
    revealGuardEventMock.mockResolvedValue({
      source: 'pg_fallback',
      input_excerpt: '',
      fields: [
        fieldOf({ segments: [{ text: 'sk-', hit: revealHitOf(7) }] }),
        fieldOf({ field_path: 'messages.7.content', role: 'user', segments: [{ text: '138', hit: revealHitOf(8, '手机号') }] })
      ]
    })
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-masked]'))

    // 遮罩态：一张卡片都不渲染，也不发 reveal
    expect($('[data-test=guard-events-drawer-fields]')).toBeNull()
    expect(revealGuardEventMock).not.toHaveBeenCalled()

    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => $$('[data-test=guard-events-drawer-field]').length === 2)

    expect(revealGuardEventMock.mock.calls[0][0]).toBe(27)
    expect($('[data-test=guard-events-drawer-excerpt-masked]')).toBeNull()
    expect($('[data-test=guard-events-drawer-field-mark]')).not.toBeNull()
  })
})

describe('GuardView: 审计筛选的换人与 ID 空间', () => {
  const keyOf = (id: number): GuardAPIKeySummary => ({
    id,
    name: `Key ${id}`,
    key_prefix: 'sk-a***wxyz',
    user_id: 9,
    group_id: null,
    deleted: false
  })

  /** 前 20 条里没有已选 Key，只有精确查询（limit 1）才查得到。 */
  const onlyExactHit = (hit: GuardAPIKeySummary | null) =>
    listGuardAPIKeysMock.mockImplementation(async (f) => ({ items: f.limit === 1 && hit ? [hit] : [] }))

  it('已选 Key 排在 20 名之外但归属确认查得到时不清空', async () => {
    onlyExactHit(keyOf(42))
    const w = mountReal(GuardAPIKeySelect, { props: { modelValue: 42, personId: 1 } })
    await flushPromises()

    await w.setProps({ personId: 2 })
    await flushPromises()

    expect(listGuardAPIKeysMock).toHaveBeenLastCalledWith({ api_key_id: 42, person_id: 2, limit: 1 }, expect.anything())
    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  it('已软删的已选 Key 仍保留（api_key_id 精确查不过滤 deleted_at）', async () => {
    onlyExactHit({ ...keyOf(42), name: 'Old', deleted: true })
    const w = mountReal(GuardAPIKeySelect, { props: { modelValue: 42, personId: 1 } })
    await flushPromises()

    await w.setProps({ personId: 2 })
    await flushPromises()

    expect(w.emitted('update:modelValue')).toBeUndefined()
    // 唯一一条就是它本身，文案按它刷新（带「已删除」标记）。
    expect(w.find('[data-test=guard-events-filter-api-key]').text()).toContain('Old')
    expect(w.find('[data-test=guard-events-filter-api-key]').text()).toContain('已删除')
  })

  it('归属确认查不到才清空', async () => {
    onlyExactHit(null)
    const w = mountReal(GuardAPIKeySelect, { props: { modelValue: 42, personId: 1 } })
    await flushPromises()

    await w.setProps({ personId: 2 })
    await flushPromises()

    expect(w.emitted('update:modelValue')).toEqual([[null]])
  })

  it('切到裸 user ID 筛选（personId 为空）时保留选择，也不发确认查询', async () => {
    listGuardAPIKeysMock.mockResolvedValue({ items: [] })
    const w = mountReal(GuardAPIKeySelect, { props: { modelValue: 42, personId: 1 } })
    await flushPromises()

    await w.setProps({ personId: '' })
    await flushPromises()

    expect(listGuardAPIKeysMock.mock.calls.some(([f]) => f.limit === 1)).toBe(false)
    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  it('重置后清掉手输标记：换人时不再豁免归属确认', async () => {
    onlyExactHit(keyOf(42))
    const w = mountReal(GuardAPIKeySelect, { props: { modelValue: null, personId: 1 } })
    await flushPromises()

    // 搜纯数字 → 出现「按 Key ID 精确筛选」，选中它（手输值，不参与自动清空）。
    await searchSelect('[data-test=guard-events-filter-api-key]', '42')
    await waitFor(() => $$('.select-dropdown-portal .select-option-label').some((el) => el.textContent?.trim() === '按 Key ID 42 精确筛选'))
    await clickOption('按 Key ID 42 精确筛选')
    expect(w.emitted('update:modelValue')).toEqual([[42]])

    // 父组件先回填 42，再点重置置 null。
    await w.setProps({ modelValue: 42 })
    await flushPromises()
    await w.setProps({ modelValue: null })
    await flushPromises()

    // 值为空时换人不该发归属确认查询。
    await w.setProps({ personId: 2 })
    await flushPromises()
    expect(listGuardAPIKeysMock.mock.calls.some(([f]) => f.limit === 1)).toBe(false)

    // 值再被回填（例如从 URL 还原）时已不是手输值，换人必须确认归属。
    await w.setProps({ modelValue: 42 })
    await flushPromises()
    await w.setProps({ personId: 3 })
    await flushPromises()
    expect(listGuardAPIKeysMock).toHaveBeenLastCalledWith({ api_key_id: 42, person_id: 3, limit: 1 }, expect.anything())
  })

  it('上游用户 ID 选项与自然人选项的文案分开', async () => {
    listUsersMock.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    const w = mountReal(GuardUserSelect, { props: { modelValue: 'user:9' } })
    await flushPromises()
    // 兜底文案写死「上游用户」，不跟自然人混成一个「用户」。
    expect(w.find('[data-test=guard-events-filter-user]').text()).toContain('上游用户 #9')

    await w.find('[data-test=guard-events-filter-user] button[aria-haspopup="listbox"]').trigger('click')
    await flushPromises()
    const input = $<HTMLInputElement>('.select-dropdown-portal .select-search-input')!
    input.value = '9'
    input.dispatchEvent(new Event('input'))
    // 远程搜索防抖 300ms 后才 emit('search')；已选值就是 user:9，所以下拉里只有这一条。
    const optionLabels = () => $$('.select-dropdown-portal .select-option-label').map((el) => el.textContent?.trim() ?? '')
    await waitFor(() => optionLabels().some((l) => l.includes('精确筛选')))

    expect(optionLabels()).toEqual(['按上游用户 ID 9 精确筛选（非自然人）'])
  })
})

describe('GuardView: 演练抽屉', () => {
  it('总开关关闭时给出提示，并展示遮挡后的文本', async () => {
    dryRunMock.mockResolvedValue({
      final_action: 'mask',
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
    })
    const { w } = await mountGuard()
    await waitFor(() => w.find('[data-test=guard-runtime-state]').text() === '运行中')

    await clickEl('[data-test=guard-dry-run-open]')
    await waitFor(() => !!$('[data-test=guard-dry-run-form]'))

    await typeInto('[data-test=guard-dry-run-text] textarea', '13812345678')
    $('[data-test=guard-dry-run-form]')!.dispatchEvent(new Event('submit'))
    await waitFor(() => !!$('[data-test=guard-dry-run-result]'))

    expect(dryRunMock).toHaveBeenCalledWith({ text: '13812345678', attachments: [], api_key_id: 0, header_level: 0 })
    expect(text('[data-test=guard-dry-run-policy-disabled]')).toContain('当前线上总开关处于关闭状态')
    expect($<HTMLTextAreaElement>('[data-test=guard-dry-run-masked] textarea')!.value).toBe('138****5678')
  })
})

describe('GuardView: 审计页 · 强审计查阅', () => {
  /** 相对今天偏移 offset 天的 YYYY-MM-DD。 */
  function dayOf(offset: number): string {
    const d = new Date()
    d.setDate(d.getDate() + offset)
    const p = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
  }

  /** 打开日期选择器，把起止日期改成 [今天+from, 今天+to]，再点「应用」。 */
  async function setRange(from: number, to: number): Promise<void> {
    const trigger = $('[data-test=guard-events-filter-range] .date-picker-trigger')
    if (!trigger) throw new Error('未找到日期选择器')
    ;(trigger as HTMLElement).click()
    await flushPromises()
    const inputs = Array.from(document.querySelectorAll<HTMLInputElement>('.date-picker-dropdown input[type=date]'))
    if (inputs.length !== 2) throw new Error('日期选择器输入框数量不对')
    inputs[0].value = dayOf(from)
    inputs[0].dispatchEvent(new Event('input'))
    inputs[1].value = dayOf(to)
    inputs[1].dispatchEvent(new Event('input'))
    await flushPromises()
    const apply = document.querySelector<HTMLElement>('.date-picker-actions button')
    if (!apply) throw new Error('未找到日期选择器的应用按钮')
    apply.click()
    await flushPromises()
  }

  /** 打开第一条事件的详情抽屉。 */
  async function openFirstDrawer(w: Awaited<ReturnType<typeof mountGuard>>['w']): Promise<void> {
    await waitFor(() => w.find('[data-test=guard-events-detail]').exists())
    await w.find('[data-test=guard-events-detail]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-drawer]'))
  }

  /** 一个命中字段窗口：一段无命中前缀 + 一段命中内容。 */
  const revealFieldOf = (over: Partial<GuardRevealField> = {}): GuardRevealField => ({
    field_path: 'messages.3.content',
    role: 'tool',
    content_hash: 'sha256:abc',
    byte_size: 1024,
    hit_count: 1,
    truncated: false,
    expired: false,
    segments: [
      { text: 'phone ' },
      { text: '139****3333', hit: { rule_id: 9, rule_name: '手机号', category: 'pii', action: 'mask', data_level: 4 } }
    ],
    ...over
  })

  /** 完整报文的响应：只填断言关心的字段。 */
  const bodyOf = (over: Partial<GuardCallBody> = {}): GuardCallBody => ({
    client_request_id: 'cli-1',
    request_id: 'req-1',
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
    guard: { final_action: 'mask', data_level: 4, masked: true, hit_count: 1 },
    ...over
  })

  it('存储模式 es_full：状态条说「完整强审计」，用正向语义色', async () => {
    listEventsMock.mockResolvedValue(eventPage([eventOf()], 1, 'es_full'))
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=guard-events-storage-mode]').exists())

    expect(w.find('[data-test=guard-events-storage-mode]').attributes('data-mode')).toBe('es_full')
    expect(w.find('[data-test=guard-events-storage-label]').text()).toBe('完整强审计（PG 索引 + ES 完整报文）')
    expect(w.find('[data-test=guard-events-storage-hint]').text()).toBe('可按字段查看原文高亮，并可展开完整报文')
    // 成功语义的点：状态条在筛选区上方，一行，不抢重心
    expect(w.find('[data-test=guard-events-storage-mode] .bg-success-500').exists()).toBe(true)
  })

  it('存储模式 pg_fallback：状态条说「基础兜底模式」并说明高亮与报文不可用', async () => {
    listEventsMock.mockResolvedValue(eventPage([eventOf()], 1, 'pg_fallback'))
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=guard-events-storage-mode]').exists())

    expect(w.find('[data-test=guard-events-storage-mode]').attributes('data-mode')).toBe('pg_fallback')
    expect(w.find('[data-test=guard-events-storage-label]').text()).toBe('基础兜底模式（PG 索引 + 命中摘录，未开启 ES）')
    expect(w.find('[data-test=guard-events-storage-hint]').text()).toBe('完整报文与字段高亮不可用')
    expect(w.find('[data-test=guard-events-storage-mode] .bg-warning-500').exists()).toBe(true)
  })

  it('默认聚合视图：首次查询显式传 view=grouped，切到明细视图传 view=detail', async () => {
    listEventsMock.mockResolvedValue(eventPage([eventOf()], 1, 'es_full'))
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => listEventsMock.mock.calls.length === 1)

    // 服务端默认是 detail，聚合视图必须由前端显式要求
    expect(listEventsMock.mock.calls[0][0].view).toBe('grouped')
    expect(w.find('[data-test=guard-events-grouped-hint]').text()).toContain('仅展示安全命中记录')

    await w.find('[data-test=guard-events-view-switch] button[data-value="detail"]').trigger('click')
    await waitFor(() => listEventsMock.mock.calls.length === 2)
    expect(listEventsMock.mock.calls[1][0].view).toBe('detail')
    expect(w.find('[data-test=guard-events-grouped-hint]').exists()).toBe(false)
  })

  it('聚合行显示 ×N 次，group_count 为 1 或明细行不显示', async () => {
    listEventsMock.mockResolvedValue(
      eventPage(
        [
          eventOf({ id: 1, dedup_key: 'g1', group_count: 5, first_seen_at: '2025-01-01T00:00:00Z' }),
          eventOf({ id: 2, dedup_key: 'g2', group_count: 1 }),
          eventOf({ id: 3, dedup_key: '' })
        ],
        3,
        'es_full'
      )
    )
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.findAll('[data-test=guard-events-group-count]').length === 1)

    expect(w.find('[data-test=guard-events-group-count]').text()).toBe('×5 次')
    expect(w.find('[data-test=guard-events-group-count]').attributes('title')).toBe('该分组共 5 次触发，查看同组记录')
    // 行内「查看同组记录」只在重复触发的行出现
    expect(w.findAll('[data-test=guard-events-view-group]')).toHaveLength(1)
  })

  it('点 ×N 次 在同一个抽屉里列出同组记录，面包屑「返回聚合视图」回到列表', async () => {
    const grouped = eventOf({ id: 1, dedup_key: 'g1', group_count: 3, first_seen_at: '2025-01-01T00:00:00Z' })
    listEventsMock.mockResolvedValue(eventPage([grouped], 1, 'es_full'))
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=guard-events-group-count]').exists())

    listEventsMock.mockResolvedValue(
      eventPage([eventOf({ id: 11 }), eventOf({ id: 12 }), eventOf({ id: 13 })], 3, 'es_full')
    )
    getEventMock.mockResolvedValue(eventOf({ id: 11 }))
    await w.find('[data-test=guard-events-group-count]').trigger('click')
    await waitFor(() => !!$('[data-test=guard-events-group]'))

    // 组明细：view=detail + dedup_key，不是又一次聚合查询
    const call = listEventsMock.mock.calls.at(-1)![0]
    expect(call.view).toBe('detail')
    expect(call.dedup_key).toBe('g1')

    await waitFor(() => $$('[data-test=guard-events-group-detail]').length === 3)
    expect($$('[data-test=guard-events-group-table]').length).toBe(1)
    // 同一个抽屉换内容，没有嵌套抽屉
    expect(document.querySelectorAll('.drawer-panel')).toHaveLength(1)
    expect(text('[data-test=guard-events-drawer-crumb-back]')).toBe('返回聚合视图')

    // 组内子行进详情，面包屑给「同组记录」回去
    await clickEl('[data-test=guard-events-group-detail]')
    await waitFor(() => !!$('[data-test=guard-events-drawer]'))
    expect($('[data-test=guard-events-group]')).toBeNull()
    await clickEl('[data-test=guard-events-drawer-crumb-group]')
    await waitFor(() => !!$('[data-test=guard-events-group]'))
    expect($$('[data-test=guard-events-group-detail]')).toHaveLength(3)

    // 「返回聚合视图」把抽屉关掉，回到后面那张聚合列表
    await clickEl('[data-test=guard-events-drawer-crumb-back]')
    await waitFor(() => !$('[data-test=guard-events-group]'))
    expect($('[data-test=guard-events-drawer]')).toBeNull()
  })

  it('聚合视图下范围超过 7 天时拦住查询并提示，切到明细视图后放行', async () => {
    listEventsMock.mockResolvedValue(eventPage([eventOf()], 1, 'es_full'))
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=guard-events-filter-range]').exists())
    await waitFor(() => listEventsMock.mock.calls.length === 1)

    // 11 天：没超 93 天，但超了聚合视图的 7 天
    await setRange(-10, 0)
    await waitFor(() => w.find('[data-test=guard-events-grouped-range-error]').exists())
    expect(w.find('[data-test=guard-events-grouped-range-error]').text()).toContain('聚合视图仅支持最近 7 天')
    expect(w.find('[data-test=guard-events-filter-range-error]').exists()).toBe(false)

    const before = listEventsMock.mock.calls.length
    await w.find('[data-test=qf-search]').trigger('click')
    await flushPromises()
    expect(listEventsMock.mock.calls.length).toBe(before)

    // 明细视图没有 7 天限制：切过去就放行
    await w.find('[data-test=guard-events-view-switch] button[data-value="detail"]').trigger('click')
    await waitFor(() => listEventsMock.mock.calls.length === before + 1)
    expect(listEventsMock.mock.calls.at(-1)![0].view).toBe('detail')
    expect(w.find('[data-test=guard-events-grouped-range-error]').exists()).toBe(false)
  })

  it('后端拒绝聚合查询（400 GATEX_GUARD_INVALID_INPUT）时把错误展示出来', async () => {
    listEventsMock.mockRejectedValue({
      status: 400,
      reason: 'GATEX_GUARD_INVALID_INPUT',
      message: 'invalid input'
    })
    const { w } = await mountGuard('/platform/guard?tab=events')
    await waitFor(() => w.find('[data-test=list-error]').exists())

    expect(w.find('[data-test=list-error]').text()).toContain('输入不合法')
  })

  it('es_full 展开原文时按命中字段渲染 <mark> 高亮', async () => {
    const event = eventOf({ id: 31, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_count: 1, hit_field_count: 1 })
    listEventsMock.mockResolvedValue(eventPage([event], 1, 'es_full'))
    getEventMock.mockResolvedValue(event)
    revealGuardEventMock.mockResolvedValue({
      source: 'es_full',
      input_excerpt: 'phone 139****3333',
      fields: [revealFieldOf()]
    })
    const { w } = await mountGuard('/platform/guard?tab=events')
    await openFirstDrawer(w)

    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => revealGuardEventMock.mock.calls.length === 1)
    await waitFor(() => !!$('[data-test=guard-events-drawer-fields]'))

    // 命中段数 = <mark> 数，非命中段原样文本
    expect($$('[data-test=guard-events-drawer-field-mark]')).toHaveLength(1)
    expect($('[data-test=guard-events-drawer-field-mark]')!.textContent).toBe('139****3333')
    expect($('[data-test=guard-events-drawer-field-body]')!.textContent).toBe('phone 139****3333')
    // 来源标明是 ES，且没有 PG 兜底提示
    expect(text('[data-test=guard-events-drawer-reveal-source]')).toBe('ES 完整报文')
    expect($('[data-test=guard-events-drawer-pg-fallback]')).toBeNull()
    // 卡片已经在展示同一段原文，不再重复渲染摘录
    expect($('[data-test=guard-events-drawer-excerpt]')).toBeNull()
  })

  it('pg_fallback 展开原文只展示摘录，没有 <mark> 高亮', async () => {
    const event = eventOf({ id: 32, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, hit_count: 1 })
    listEventsMock.mockResolvedValue(eventPage([event], 1, 'pg_fallback'))
    getEventMock.mockResolvedValue(event)
    revealGuardEventMock.mockResolvedValue({
      source: 'pg_fallback',
      input_excerpt: 'phone 139****3333',
      fields: []
    })
    const { w } = await mountGuard('/platform/guard?tab=events')
    await openFirstDrawer(w)

    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => revealGuardEventMock.mock.calls.length === 1)
    await waitFor(() => !$('[data-test=guard-events-drawer-excerpt-masked]'))

    expect($$('[data-test=guard-events-drawer-field-mark]')).toHaveLength(0)
    expect($('[data-test=guard-events-drawer-fields]')).toBeNull()
    expect(text('[data-test=guard-events-drawer-excerpt]')).toBe('phone 139****3333')
    expect(text('[data-test=guard-events-drawer-reveal-source]')).toBe('PG 兜底')
    expect(text('[data-test=guard-events-drawer-pg-fallback]')).toBe('PG 兜底模式只提供命中摘录，没有字段级原文与高亮。')
  })

  it('reveal 被拒（503）时给出错误、不展示任何原文', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const event = eventOf({ id: 33, excerpt_mode: 'raw_excerpt', excerpt_withheld: true, input_excerpt: '' })
    listEventsMock.mockResolvedValue(eventPage([event], 1, 'es_full'))
    getEventMock.mockResolvedValue(event)
    revealGuardEventMock.mockRejectedValueOnce({ status: 503, message: '审计日志写入失败' })
    const { w } = await mountGuard('/platform/guard?tab=events')
    await openFirstDrawer(w)

    await clickEl('[data-test=guard-events-drawer-excerpt-reveal]')
    await waitFor(() => !!$('[data-test=guard-events-drawer-excerpt-error]'))

    expect(text('[data-test=guard-events-drawer-excerpt-error]')).toContain('审计日志写入失败')
    expect($('[data-test=guard-events-drawer-excerpt-masked]')).not.toBeNull()
    expect($('[data-test=guard-events-drawer-fields]')).toBeNull()
    expect($('[data-test=guard-events-drawer-reveal-source]')).toBeNull()
    warn.mockRestore()
  })

  it('完整报文弹窗：格式化 JSON、可复制、可下载 .json', async () => {
    const blobs: Blob[] = []
    const names: string[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    URL.revokeObjectURL = vi.fn()
    const realClick = HTMLElement.prototype.click
    vi.spyOn(HTMLElement.prototype, 'click').mockImplementation(function (this: HTMLElement) {
      if (this instanceof HTMLAnchorElement && this.download) names.push(this.download)
      else realClick.call(this)
    })

    const event = eventOf({ id: 41 })
    listEventsMock.mockResolvedValue(eventPage([event], 1, 'es_full'))
    getEventMock.mockResolvedValue(event)
    getGuardEventBodyMock.mockResolvedValue(bodyOf())
    const { w } = await mountGuard('/platform/guard?tab=events')
    await openFirstDrawer(w)

    await clickEl('[data-test=guard-events-body-open]')
    await waitFor(() => !!$('[data-test=guard-events-body-json]'))
    expect(getGuardEventBodyMock.mock.calls[0][0]).toBe(41)

    // 已格式化：两格缩进 + 换行，不是一行压扁的 JSON
    const shown = $('[data-test=guard-events-body-json]')!.textContent ?? ''
    expect(shown).toContain('\n  "request_id": "req-1"')
    expect(shown).toContain('\n  "guard": {\n    "final_action": "mask"')
    expect(shown).not.toContain('{"client_request_id"')

    // 复制按钮可用（house 的 CopyButton）
    expect($('[data-test=guard-events-body-copy] button')).not.toBeNull()
    // 抽屉里的下载入口在 es_full 下可用
    expect($<HTMLButtonElement>('[data-test=guard-events-body-download]')!.disabled).toBe(false)

    // 下载：文件名带事件 id，内容是同一份格式化文本
    await clickEl('[data-test=guard-events-body-modal-download]')
    await waitFor(() => names.length === 1)
    expect(names[0]).toBe('guard-event-41.json')
    expect(blobs).toHaveLength(1)
  })

  it('storage_mode 为 pg_fallback 时完整报文按钮置灰并说明原因', async () => {
    const event = eventOf({ id: 42 })
    listEventsMock.mockResolvedValue(eventPage([event], 1, 'pg_fallback'))
    getEventMock.mockResolvedValue(event)
    const { w } = await mountGuard('/platform/guard?tab=events')
    await openFirstDrawer(w)

    expect($<HTMLButtonElement>('[data-test=guard-events-body-open]')!.disabled).toBe(true)
    expect($<HTMLButtonElement>('[data-test=guard-events-body-download]')!.disabled).toBe(true)
    expect(text('[data-test=guard-events-body-disabled]')).toBe('未开启请求日志（ES），无法获取完整报文')

    // 置灰就不该去打接口
    await clickEl('[data-test=guard-events-body-open]')
    expect(getGuardEventBodyMock).not.toHaveBeenCalled()
    expect($('[data-test=guard-events-body-json]')).toBeNull()
  })

  it('完整报文已过期（GATEX_GUARD_BODY_UNAVAILABLE）时给出明确提示', async () => {
    const event = eventOf({ id: 43 })
    listEventsMock.mockResolvedValue(eventPage([event], 1, 'es_full'))
    getEventMock.mockResolvedValue(event)
    getGuardEventBodyMock.mockRejectedValueOnce({
      status: 404,
      reason: 'GATEX_GUARD_BODY_UNAVAILABLE',
      message: 'body unavailable'
    })
    const { w } = await mountGuard('/platform/guard?tab=events')
    await openFirstDrawer(w)

    await clickEl('[data-test=guard-events-body-open]')
    await waitFor(() => !!$('[data-test=guard-events-body-modal-error]'))
    expect(text('[data-test=guard-events-body-modal-error]')).toBe('该请求的完整报文已过期或未记录')
  })
})
