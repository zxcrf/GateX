/**
 * 业务用量看板 · 页面 (docs/gatex/design/business-token-board.md §8.2, the ten 前端必测用例): what the page asks, of whom,
 * and what it shows — 进行中周期的环比, 零计费, 可用率的排除项与降级, 团队视图的诚实边界, 单面板失败隔离, 原地标注应用名后
 * 清 memo, 脱敏, 两个复用口径, `null` 与截断, 地址回放.
 *
 * The four reads are mocked (`@/api/businessBoard`): the page's contract is what it asks with (the window, the scope, the
 * error window's two ends) and what it draws of the answer. The sign-in and the teams of the scope still come from the
 * mock backend (loginAs), as the shell would serve them.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type {
  BusinessActivity,
  BusinessAdoption,
  BusinessDepartments,
  BusinessKeys,
  BusinessPrevTotals,
  BusinessPivotResult,
  BusinessSummary,
  BusinessTotals,
  BusinessRankings,
  BusinessUsers,
  BusinessWindow
} from '@/api/businessBoard'
import type { ErrorSummary } from '@/api/dashboardAdmin'
import { cleanup } from '@/components/base/__tests__/real'
import BusinessBoardView from '../BusinessBoardView.vue'
import { $, $$, btn, captureRequests, click, mountView, pickSegment, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

const api = vi.hoisted(() => ({
  summary: vi.fn(),
  activity: vi.fn(),
  rankings: vi.fn(),
  pivot: vi.fn()
}))
/** The platform error summary the data layer's wrapper asks (getBusinessErrorSummary: same window, `granularity=day`). */
const errApi = vi.hoisted(() => ({ getErrorSummary: vi.fn() }))
const keysApi = vi.hoisted(() => ({ setKeyApp: vi.fn() }))

// The three business reads are the test's; the availability line keeps the REAL wrapper, so what it asks the error
// summary (both ends of the truncated window, the zone, the day granularity) is what this suite checks.
vi.mock('@/api/businessBoard', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  getBusinessSummary: api.summary,
  getBusinessActivity: api.activity,
  getBusinessRankings: api.rankings,
  getBusinessPivot: api.pivot
}))
vi.mock('@/api/dashboardAdmin', () => ({ getErrorSummary: errApi.getErrorSummary }))
vi.mock('@/api/teamKeys', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  setKeyApp: keysApi.setKeyApp
}))

/* ---- the fixtures: one 进行中 month (the design's own sample figures, §4.2) ---- */

const WINDOW: BusinessWindow = {
  period: 'month',
  start: '2026-11-01T00:00:00+08:00',
  end: '2026-12-01T00:00:00+08:00',
  effective_end: '2026-11-16T10:00:00+08:00',
  prev_start: '2026-10-01T00:00:00+08:00',
  prev_end: '2026-11-01T00:00:00+08:00',
  prev_effective_end: '2026-10-16T10:00:00+08:00',
  is_partial: true,
  elapsed_days: 16
}

const TOTALS: BusinessTotals = {
  requests: 1000,
  total_tokens: 7_047_120_000,
  new_input_tokens: 3_120_500_000,
  context_reuse_tokens: 3_480_120_000,
  output_tokens: 446_500_000,
  context_reuse_rate: 0.5272,
  new_input_share: 0.4428,
  context_reuse_share: 0.4938,
  output_share: 0.0634,
  cost: 12_450.32,
  avg_duration_ms: 12_340,
  duration_sample_count: 998
}
const PREV_TOTALS: BusinessPrevTotals = { requests: 800, total_tokens: 5_708_100_000, cost: 10_085.1 }
const ADOPTION: BusinessAdoption = { active_members: 111, total_members: 163, active_users_total: 114, penetration: 0.681, covered_teams: 15, active_keys: 28, named_keys: 19, distinct_apps: 12 }

function summaryOf(over: Partial<Omit<BusinessSummary, 'totals' | 'prev_totals' | 'adoption'>> & { totals?: Partial<BusinessTotals>; prev?: Partial<BusinessPrevTotals>; adoption?: Partial<BusinessAdoption> } = {}): BusinessSummary {
  return {
    window: over.window ?? WINDOW,
    timezone: 'Asia/Shanghai',
    snapshot_at: '2026-11-16T02:00:00Z',
    totals: { ...TOTALS, ...(over.totals ?? {}) },
    prev_totals: { ...PREV_TOTALS, ...(over.prev ?? {}) },
    adoption: { ...ADOPTION, ...(over.adoption ?? {}) },
    request_size_buckets: over.request_size_buckets ?? { light: 400, medium: 300, heavy: 250, ultra: 40, zero_token_requests: 10 },
    models: over.models ?? [
      { model: 'model-a', requests: 600, call_share: 0.6, total_tokens: 4_000_000_000, token_share: 0.5677, avg_tokens_per_request: 6_666_666.7, context_reuse_rate: 0.562, cost: 7000.5, avg_duration_ms: 11_000 },
      { model: 'model-b', requests: 300, call_share: 0.3, total_tokens: 2_000_000_000, token_share: 0.2838, avg_tokens_per_request: 6_666_666.7, context_reuse_rate: 0.41, cost: 4000.25, avg_duration_ms: 12_000 },
      { model: 'model-c', requests: 90, call_share: 0.09, total_tokens: 900_000_000, token_share: 0.1277, avg_tokens_per_request: 10_000_000, context_reuse_rate: null, cost: 1000, avg_duration_ms: null },
      { model: 'model-d', requests: 9, call_share: 0.009, total_tokens: 100_000_000, token_share: 0.0142, avg_tokens_per_request: 11_111_111.1, context_reuse_rate: 0.3, cost: 449.57, avg_duration_ms: 3000 },
      { model: 'model-e', requests: 1, call_share: 0.001, total_tokens: 47_120_000, token_share: 0.0067, avg_tokens_per_request: 47_120_000, context_reuse_rate: 0.2, cost: 0, avg_duration_ms: null }
    ]
  }
}

const WEEKDAYS = [1, 2, 3, 4, 5, 6, 7].map((dow) => ({ dow, requests: dow * 10, total_tokens: dow * 1000 }))
const HOURS = Array.from({ length: 24 }, (_, hour) => ({ hour, requests: hour === 14 ? 300 : 10, total_tokens: (hour + 1) * 1000 }))

function activityOf(over: Partial<BusinessActivity> = {}): BusinessActivity {
  return {
    window: WINDOW,
    timezone: 'Asia/Shanghai',
    daily: [
      { date: '2026-11-01', requests: 100, total_tokens: 700_000_000, cost: 1200, dau: 18 },
      { date: '2026-11-02', requests: 200, total_tokens: 1_400_000_000, cost: 2400, dau: 24 },
      { date: '2026-11-03', requests: 150, total_tokens: 900_000_000, cost: 1800, dau: 20 }
    ],
    peak_dau: 24,
    peak_date: '2026-11-02',
    activity_tiers: {
      mode: 'standard',
      tiers: [
        { key: 'low', min_days: 1, max_days: 2, users: 30, share: 0.2703 },
        { key: 'regular', min_days: 3, max_days: 9, users: 46, share: 0.4144 },
        { key: 'high', min_days: 10, max_days: null, users: 35, share: 0.3153 }
      ]
    },
    weekdays: WEEKDAYS,
    hours: HOURS,
    peak_hour: 14,
    ...over
  }
}

const DEPARTMENTS: BusinessDepartments = {
  totals: { requests: 1000, total_tokens: 7_047_120_000, cost: 12_450.32 },
  total_departments: 2,
  truncated: false,
  others: null,
  items: [
    { team_id: 3, team_code: 'platform', team_name: '平台组', path: '/1/2/3/', depth: 2, is_fallback: false, requests: 700, total_tokens: 5_000_000_000, token_share: 0.7095, cost: 9000, active_members: 18, total_members: 20, penetration: 0.9, top_users: [] },
    { team_id: 4, team_code: 'mkt', team_name: '市场部', path: '/1/4/', depth: 1, is_fallback: false, requests: 300, total_tokens: 2_047_120_000, token_share: 0.2905, cost: 3450.32, active_members: 2, total_members: 12, penetration: 0.1667, top_users: [] }
  ]
}

const KEYS: BusinessKeys = {
  mode: 'key',
  unnamed_key_count: 1,
  total_items: 2,
  truncated: false,
  items: [
    { key_id: 7001, key_ids: [7001], key_count: 1, key_name: 'alice-main', key_names: ['alice-main'], masked_key: 'sk-****abcd', app_name: '', owner_count: 1, owner_user_id: 1002, owner_name: 'Alice', owner_email: 'alice@gatex.dev', team_count: 1, team_id: 3, team_name: '平台组', requests: 400, total_tokens: 3_000_000_000, cost: 5000, editable: true, model_breakdown: [] },
    { key_id: 0, key_ids: [7002, 7003], key_count: 2, key_name: '', key_names: ['bob-a', 'bob-b'], masked_key: '', app_name: '数据分析', owner_count: 2, owner_user_id: 0, owner_name: '', owner_email: '', team_count: 2, team_id: 0, team_name: '', requests: 200, total_tokens: 1_000_000_000, cost: 1500, editable: false, model_breakdown: [] }
  ]
}

const USERS: BusinessUsers = {
  total_users: 2,
  truncated: false,
  top5_token_share: 0.62,
  top10_token_share: 0.88,
  items: [
    { native_user_id: 1002, member_id: 10, display_name: '张三丰', email: 'zhang@gatex.dev', team_id: 3, team_name: '平台组', is_fallback: false, active_days: 12, model_count: 2, requests: 400, total_tokens: 3_000_000_000, avg_tokens_per_request: 7_500_000, cost: 5000, model_breakdown: [{ model: 'model-a', total_tokens: 2_000_000_000 }, { model: 'model-b', total_tokens: 900_000_000 }, { model: '__other__', total_tokens: 100_000_000 }] },
    { native_user_id: 1004, member_id: 11, display_name: '李四', email: 'li@gatex.dev', team_id: 4, team_name: '市场部', is_fallback: true, active_days: 3, model_count: 1, requests: 50, total_tokens: 500_000_000, avg_tokens_per_request: 10_000_000, cost: 500, model_breakdown: [{ model: 'model-a', total_tokens: 500_000_000 }] }
  ]
}

function rankingsOf(over: { departments?: Partial<BusinessDepartments>; keys?: Partial<BusinessKeys>; users?: Partial<BusinessUsers>; palette?: string[] } = {}): BusinessRankings {
  return {
    window: WINDOW,
    timezone: 'Asia/Shanghai',
    model_palette_order: over.palette ?? ['model-a', 'model-b', 'model-c', 'model-d'],
    departments: { ...DEPARTMENTS, ...(over.departments ?? {}) },
    keys: { ...KEYS, ...(over.keys ?? {}) },
    users: { ...USERS, ...(over.users ?? {}) }
  }
}

function errorsOf(over: Partial<ErrorSummary> = {}): ErrorSummary {
  return {
    start: WINDOW.start,
    end: WINDOW.effective_end,
    granularity: 'day',
    errors: { available: true, reason: '', retention_days: 30, dropped_attempts: 0 },
    total: 10,
    sla: 10,
    // The client's 4xx are there and must stay out of the denominator (§3.9).
    classes: { upstream: 10, upstream_429: 0, upstream_529: 0, platform: 0, client: 500, business_limited: 0, stream_failed: 0, stream_blocked: 0 },
    recovered: { total: 0, upstream: 0, upstream_429: 0, upstream_529: 0 },
    reasons: [],
    trend: [],
    ...over
  }
}

function pivotOf(over: Partial<BusinessPivotResult> = {}): BusinessPivotResult {
  return {
    window: WINDOW,
    timezone: 'Asia/Shanghai',
    dims: ['dept', 'user', 'model'],
    level: 0,
    dim: 'dept',
    totals: { requests: 1000, total_tokens: 7_047_120_000, new_input_tokens: 3_120_500_000, context_reuse_tokens: 3_480_120_000, output_tokens: 446_500_000, cost: 12_450.32, context_reuse_rate: 0.5272, avg_tokens_per_request: 7_047_120, active_users: 111 },
    total_rows: 0,
    truncated: false,
    items: [],
    ...over
  }
}

/* ---- mounting ---- */

const text = (sel: string): string => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const pressed = (segmented: string): string => text(`${segmented} button[aria-pressed=true]`)
const monthUrl = (extra = ''): string => `/business-board?period=month&date=2026-11-09${extra}`

let con: ReturnType<typeof spyConsole>

async function mount(url = monthUrl()) {
  const r = await mountView(BusinessBoardView, '/business-board', 'admin@gatex.dev', 0, url)
  await waitFor(() => !!$('[data-test=board-filter]'))
  await flushPromises()
  return r
}

beforeEach(() => {
  con = spyConsole()
  vi.clearAllMocks()
  api.summary.mockResolvedValue(summaryOf())
  api.activity.mockResolvedValue(activityOf())
  api.rankings.mockResolvedValue(rankingsOf())
  api.pivot.mockResolvedValue(pivotOf())
  errApi.getErrorSummary.mockResolvedValue(errorsOf())
  keysApi.setKeyApp.mockImplementation(async (id: number, name: string) => ({ api_key_id: id, app_name: name }))
})
afterEach(() => {
  con.restore()
  cleanup()
})

describe('业务用量看板 · 页面本身', () => {
  it('设计系统的组件全部解析（未注册的组件会静默画成一个空元素，版式随之塌掉）', async () => {
    const warns: string[] = []
    const warn = console.warn
    console.warn = (...args: unknown[]) => warns.push(args.map(String).join(' '))
    try {
      await mount()
    } finally {
      console.warn = warn
    }
    expect(warns.filter((w) => w.includes('resolve component'))).toEqual([])
  })
})

describe('业务用量看板 · 进行中周期 (§8.2-1)', () => {
  it('环比说「较上月同期」，日均按已过天数计算，副信息是输入复用率', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    const compare = text('[data-test=kpi-tokens-compare]')
    expect(compare).toContain('较上月同期')
    expect(compare).toContain('+23.5%')
    const hint = text('[data-test=kpi-tokens]')
    // 输入复用率 = context_reuse_rate (52.72% -> 52.7%), 日均 = 7,047,120,000 / 16 天 = 440.4M
    expect(hint).toContain('输入复用率 52.7%')
    expect(hint).toContain('日均 440.4M')
    // 周内分布 reads the page's own weekday names: a missing i18n key would render the raw key on the axis.
    expect(text('[data-test=weekdays]')).toContain('周一')
    expect(text('[data-test=weekdays]')).not.toContain('businessBoard.')
    // The same window was asked of the server, and the summary carries the server's own truncation.
    expect(api.summary.mock.calls[0][0]).toEqual({ period: 'month', date: '2026-11-09' })
  })
})

describe('业务用量看板 · 零计费自适应 (§8.2-2)', () => {
  it('两个窗口的费用都是 0 时，费用 KPI 与费用列都不出现', async () => {
    api.summary.mockResolvedValue(summaryOf({ totals: { cost: 0 }, prev: { cost: 0 } }))
    api.rankings.mockResolvedValue(
      rankingsOf({
        departments: { totals: { requests: 1000, total_tokens: 7_047_120_000, cost: 0 }, items: DEPARTMENTS.items.map((d) => ({ ...d, cost: 0 })) },
        keys: { items: KEYS.items.map((k) => ({ ...k, cost: 0 })) },
        users: { items: USERS.items.map((u) => ({ ...u, cost: 0 })) }
      })
    )
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    expect($('[data-test=kpi-cost]')).toBeNull()
    const heads = $$('[data-test=model-table] thead th').map((th) => th.textContent!.trim())
    expect(heads).toContain('输入复用率')
    expect(heads).not.toContain('费用')
    expect(text('[data-test=board-method]')).toContain('当前为内部零计费环境')
  })
})

describe('业务用量看板 · 可用率的口径与降级 (§8.2-3)', () => {
  it('平台视图按 summary 的窗口两端请求 error-summary，排除客户端错误', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=health-availability]'))
    // The read is of the very window the figures were read for: its start, and the instant the running month was
    // truncated at — by day (§3.9). (The zone is added by the existing client, asserted at the wire below.)
    expect(errApi.getErrorSummary).toHaveBeenCalledTimes(1)
    expect(errApi.getErrorSummary.mock.calls[0][0]).toEqual({ start_time: WINDOW.start, end_time: WINDOW.effective_end, granularity: 'day' })
    // 1000 / (1000 + 10 service failures) = 99.0%; the 500 client errors are not in the denominator.
    expect(text('[data-test=health-availability]')).toBe('可用率 99.0%（不含客户端错误）')
  })

  it('error-summary 的请求带上服务端时区与按天粒度（数据层既有客户端的契约）', async () => {
    // The real client, not the mock: what it puts on the wire is what §3.9 demands of the call.
    const actual = await vi.importActual<typeof import('@/api/dashboardAdmin')>('@/api/dashboardAdmin')
    const { loginAs } = await import('../../team/__tests__/helpers')
    await loginAs('admin@gatex.dev', 0)
    const cap = captureRequests()
    try {
      await actual.getErrorSummary({ start_time: WINDOW.start, end_time: WINDOW.effective_end, granularity: 'day' })
    } finally {
      cap.stop()
    }
    const call = cap.where('GET', '/gatex/admin/dashboard/error-summary')
    expect(call).toHaveLength(1)
    expect(call[0].params).toMatchObject({ start_time: WINDOW.start, end_time: WINDOW.effective_end, granularity: 'day' })
    expect(typeof call[0].params.timezone).toBe('string')
    expect(String(call[0].params.timezone)).not.toBe('')
  })

  it('错误日志不可用时只说「可用率暂不可用」，绝不显示 100%', async () => {
    errApi.getErrorSummary.mockResolvedValue(errorsOf({ errors: { available: false, reason: 'before_retention', retention_days: 7, dropped_attempts: 0 }, classes: null }))
    await mount()
    await waitFor(() => !!$('[data-test=health-availability]'))
    expect(text('[data-test=health-availability]')).toBe('可用率暂不可用')
    expect(text('[data-test=board-footer]')).not.toContain('100%')
    // No 运维 shortcut: the board is the operator's page, the ops console is a menu entry of its own.
    expect($('[data-test=health-ops]')).toBeNull()
  })
})

describe('业务用量看板 · 团队视图的诚实边界 (§8.2-4)', () => {
  it('团队管理员读本团队，不请求 error-summary，也没有可用率与运维跳链', async () => {
    const r = await mountView(BusinessBoardView, '/business-board', 'alice@gatex.dev', 0, '/business-board')
    await waitFor(() => !!$('[data-test=board-filter]'))
    await flushPromises()
    expect(errApi.getErrorSummary).not.toHaveBeenCalled()
    expect(api.summary.mock.calls[0][1]).toEqual({ platform: false, teamId: 2, subtree: true })
    expect($('[data-test=health-availability]')).toBeNull()
    expect($('[data-test=health-ops]')).toBeNull()
    expect($('[data-test=board-scope]')).toBeNull()
    const footer = text('[data-test=board-footer]')
    expect(footer).not.toContain('可用率')
    expect(footer).not.toContain('运行平稳')
    expect(footer).not.toContain('未发生重大中断')
    expect(footer).toContain('平均响应')
    // No error summary was asked of anything, and the platform route was not read either.
    expect(errApi.getErrorSummary.mock.calls).toEqual([])
    expect(r.router.currentRoute.value.path).toBe('/business-board')
  })
})

describe('业务用量看板 · 平台管理员切到团队视图 (§3.9)', () => {
  it('切到团队后不再请求 error-summary，页脚没有可用率与运维跳链', async () => {
    // The team read is its own window (truncated at another instant): if the availability followed the role rather than
    // the view, that second window would be a second question to the error summary.
    api.summary
      .mockResolvedValueOnce(summaryOf())
      .mockResolvedValueOnce(summaryOf({ window: { ...WINDOW, effective_end: '2026-11-16T02:00:00+08:00', prev_effective_end: '2026-10-16T02:00:00+08:00' } }))
    await mount()
    await waitFor(() => !!$('[data-test=health-availability]'))
    expect(errApi.getErrorSummary).toHaveBeenCalledTimes(1)

    // The scope is part of the address: from the switch on, the platform administrator reads one team.
    await pickSegment('board-scope', '团队')
    await waitFor(() => api.summary.mock.calls.length === 2)
    await flushPromises()

    expect(api.summary.mock.calls[1][1]).toEqual({ platform: false, teamId: 1, subtree: true })
    // The availability is of the platform view alone: it is neither asked again nor kept from the platform read.
    expect(errApi.getErrorSummary).toHaveBeenCalledTimes(1)
    expect($('[data-test=health-availability]')).toBeNull()
    expect($('[data-test=health-ops]')).toBeNull()
    const footer = text('[data-test=board-footer]')
    expect(footer).not.toContain('可用率')
    expect(footer).toContain('平均响应')
    // The scope switch itself is still the role's (the administrator may go back to the platform).
    expect($('[data-test=board-scope]')).not.toBeNull()
    expect($('#board-team')).not.toBeNull()
  })
})

describe('业务用量看板 · 单一面板失败隔离 (§8.2-5)', () => {
  it('activity 503 只清空趋势卡并给独立重试，KPI 与三榜照常', async () => {
    api.activity.mockRejectedValueOnce({ status: 503, reason: 'GATEX_USAGE_QUERY_TIMEOUT' })
    await mount()
    await waitFor(() => !!$('[data-test=trend-tokens-error]'))
    expect(text('[data-test=trend-tokens-error]')).toContain('查询超时')
    // The other panels answered: the token figures and the department table are there.
    expect(text('[data-test=kpi-tokens]')).toContain('7B')
    expect($$('[data-test=dept-row]').length).toBe(2)
    // Its own retry reads the one panel again.
    click($('[data-test=trend-tokens-error] button'))
    await waitFor(() => !!$('[data-test=trend-tokens] [data-test=chart-multi]'))
    expect(api.activity).toHaveBeenCalledTimes(2)
    expect(api.summary).toHaveBeenCalledTimes(1)
    expect($('[data-test=trend-tokens-error]')).toBeNull()
  })
})

describe('业务用量看板 · summary 失败时两栏都可重试 (§6.3)', () => {
  it('请求规模与读写构成清空旧数据并给出错误与独立重试', async () => {
    api.summary.mockRejectedValueOnce({ status: 503, reason: 'GATEX_USAGE_QUERY_TIMEOUT' })
    await mount()
    await waitFor(() => !!$('[data-test=profile-error]'))
    expect(text('[data-test=profile-error]')).toContain('查询超时')
    expect($('[data-test=size-buckets]')).toBeNull()
    expect(text('[data-test=model-error]')).toContain('查询超时')

    // 右栏的重试重读 summary，成功后两栏一起回来。
    click($('[data-test=profile-error] button'))
    await waitFor(() => !!$('[data-test=size-buckets]'))
    expect(api.summary).toHaveBeenCalledTimes(2)
    expect($('[data-test=profile-error]')).toBeNull()
  })
})

describe('业务用量看板 · 原地标注应用名 (§8.2-6)', () => {
  it('单 Key 正好有一行可编辑，保存后清 memo 并重读 rankings 与 summary；合并行没有编辑按钮', async () => {
    await mount(monthUrl('&tab=key'))
    await waitFor(() => !!$('[data-test=key-table]'))
    expect($$('[data-test=key-app-edit]').length).toBe(1)
    expect($$('[data-test=key-merged-row]').length).toBe(1)
    expect($$('[data-test=key-merged-row] [data-test=key-app-edit]').length).toBe(0)
    expect(text('[data-test=key-merged-row]')).toContain('2 个 Key · 2 人 · 2 个部门')

    click($('[data-test=key-app-edit]'))
    await waitFor(() => !!$('[data-test=key-app-input]'))
    setInput($('[data-test=key-app-input]') as HTMLInputElement, '分析平台')
    click($('[data-test=key-app-save]'))
    await waitFor(() => keysApi.setKeyApp.mock.calls.length > 0)
    await flushPromises()

    expect(keysApi.setKeyApp.mock.calls[0]).toEqual([7001, '分析平台'])
    // The memo was cleared: both the rankings and the summary were read again (the server already dropped "biz:").
    await waitFor(() => api.rankings.mock.calls.length === 2 && api.summary.mock.calls.length === 2)
    expect(api.rankings).toHaveBeenCalledTimes(2)
    expect(api.summary).toHaveBeenCalledTimes(2)
  })
})

describe('业务用量看板 · 未标注应用的 Key 标题 (§6.2)', () => {
  it('用 Key 名称作标题并标注待标注，不再只显示「未填写」', async () => {
    await mount(monthUrl('&tab=key'))
    await waitFor(() => !!$('[data-test=key-table]'))
    const row = text('[data-test=key-row]')
    expect(row).toContain('alice-main')
    expect(row).toContain('待标注应用')
    expect(row).not.toContain('未填写')
    // The name is the title now: the sub-line carries the masked value alone, not the name twice.
    expect(row).toContain('sk-****abcd')
    expect(row).not.toContain('alice-main · sk-****abcd')
  })

  it('Key 名称也缺失时，回退到「负责人 的 API Key」', async () => {
    api.rankings.mockResolvedValue(rankingsOf({ keys: { ...KEYS, items: [{ ...KEYS.items[0], key_name: '', key_names: [] }] } }))
    await mount(monthUrl('&tab=key'))
    await waitFor(() => !!$('[data-test=key-table]'))
    expect(text('[data-test=key-row]')).toContain('Alice 的 API Key')
  })
})

describe('业务用量看板 · 姓名脱敏 (§8.2-7)', () => {
  it('页面与导出的 CSV 都是首尾保留的脱敏姓名', async () => {
    const blobs: Blob[] = []
    const created = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock'))
    URL.createObjectURL = created as never
    await mount(monthUrl('&tab=user&mask=1'))
    await waitFor(() => !!$('[data-test=user-row]'))
    expect(text('[data-test=user-row]')).toContain('张*丰')
    expect(text('[data-test=board-rankings]')).not.toContain('张三丰')

    click($('[data-test=board-export]'))
    await waitFor(() => blobs.length > 0)
    const csv = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(blobs[0])
    })
    expect(csv).toContain('张*丰')
    expect(csv).not.toContain('张三丰')
  })

  it('没有姓名的账号以脱敏邮箱出现，页面与 CSV 都没有明文地址', async () => {
    const blobs: Blob[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    api.rankings.mockResolvedValue(
      rankingsOf({
        keys: {
          ...KEYS,
          items: [{ ...KEYS.items[0], key_name: 'nameless-main', key_names: ['nameless-main'], owner_name: '', owner_email: 'owner-alone@gatex.dev' }]
        },
        users: { ...USERS, total_users: 2, items: [
          { ...USERS.items[0], display_name: '', email: 'noname@gatex.dev' },
          // The server fills a nameless account's display_name with its address: masking must read it as an address.
          { ...USERS.items[1], native_user_id: 9999, display_name: 'boss@gatex.dev', email: 'boss@gatex.dev' }
        ] }
      })
    )
    await mount(monthUrl('&tab=user&mask=1'))
    await waitFor(() => !!$('[data-test=user-row]'))
    const users = text('[data-test=user-table]')
    expect(users).toContain('n****e@gatex.dev')
    expect(users).toContain('b**s@gatex.dev')
    expect($('[data-test=user-legend]')).not.toBeNull()
    expect(text('[data-test=board-rankings]')).not.toContain('noname@gatex.dev')
    expect(text('[data-test=board-rankings]')).not.toContain('boss@gatex.dev')

    click($('[data-test=board-export]'))
    await waitFor(() => blobs.length > 0)
    const csv = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(blobs[0])
    })
    expect(csv).toContain('n****e@gatex.dev')
    expect(csv).toContain('b**s@gatex.dev')
    expect(csv).not.toContain('noname@gatex.dev')
    expect(csv).not.toContain('boss@gatex.dev')
    expect(csv).not.toContain('owner-alone@gatex.dev')

    // The owner column of the key ranking falls back to the masked address too.
    await pickSegment('board-tabs', '应用 / API Key 排行')
    await waitFor(() => !!$('[data-test=key-table]'))
    expect(text('[data-test=key-row]')).toContain(`o${'*'.repeat(9)}e@gatex.dev`)
    expect(text('[data-test=board-rankings]')).not.toContain('owner-alone@gatex.dev')
  })
})

describe('业务用量看板 · 两个复用口径 (§8.2-8)', () => {
  it('KPI 与模型表用输入复用率，三段条用复用 Token 占总量', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    expect(text('[data-test=kpi-tokens]')).toContain('输入复用率 52.7%')
    // 输入复用率 of a model: context_reuse_rate 0.562 -> 56.2%
    expect(text('[data-test=model-reuse]')).toBe('56.2%')
    const readWrite = text('[data-test=read-write]')
    expect(readWrite).toContain('复用 Token')
    expect(readWrite).toContain('49.4%')
    expect(readWrite).toContain('44.3%')
    // The three parts of 总 Token sum to 100% (44.3 + 49.4 + 6.3).
    expect(readWrite).toContain('6.3%')
    expect(readWrite).toContain('占总 Token 比例')
  })
})

describe('业务用量看板 · 峰值取自服务端 peak_date (§6.2)', () => {
  it('有请求但全为零 Token 的窗口没有峰值（—），不伪造第 1 天', async () => {
    api.activity.mockResolvedValue(
      activityOf({
        daily: [
          { date: '2026-11-01', requests: 10, total_tokens: 0, cost: 0, dau: 2 },
          { date: '2026-11-02', requests: 5, total_tokens: 0, cost: 0, dau: 1 }
        ],
        peak_dau: 2,
        peak_date: null
      })
    )
    await mount()
    await waitFor(() => !!$('[data-test=trend-tokens] [data-test=card-subtitle]'))
    const subtitle = text('[data-test=trend-tokens] [data-test=card-subtitle]')
    expect(subtitle).toContain('峰值 —')
    expect(subtitle).not.toContain('11-01')
  })

  it('peak_date 指向的那一天给出它的 Token（不是遍历取最大日）', async () => {
    api.activity.mockResolvedValue(activityOf({ peak_date: '2026-11-02' }))
    await mount()
    await waitFor(() => !!$('[data-test=trend-tokens] [data-test=card-subtitle]'))
    expect(text('[data-test=trend-tokens] [data-test=card-subtitle]')).toContain('峰值 11-02（1.4B）')
  })

  it('peak_date 的那一天不在 daily 里时，仍显示该日期与 0', async () => {
    api.activity.mockResolvedValue(activityOf({ peak_date: '2026-11-09' }))
    await mount()
    await waitFor(() => !!$('[data-test=trend-tokens] [data-test=card-subtitle]'))
    const subtitle = text('[data-test=trend-tokens] [data-test=card-subtitle]')
    expect(subtitle).toContain('峰值 11-09（0）')
  })
})

describe('业务用量看板 · null 与截断 (§8.2-9)', () => {
  it('零在编成员的渗透率、缺失的高峰时段都是 —；截断显示 Top N / 共 M 与兜底行', async () => {
    api.summary.mockResolvedValue(summaryOf({ adoption: { total_members: 0, active_members: 0, penetration: null } }))
    api.activity.mockResolvedValue(activityOf({ peak_hour: null }))
    api.rankings.mockResolvedValue(
      rankingsOf({
        departments: {
          total_departments: 12,
          truncated: true,
          others: { team_count: 9, requests: 300, total_tokens: 1_000_000, cost: 0 },
          items: [
            { team_id: 3, team_code: 'platform', team_name: '平台组', path: '/1/2/3/', depth: 2, is_fallback: false, requests: 400, total_tokens: 3_000_000_000, token_share: 0.6, cost: 100, active_members: 0, total_members: 0, penetration: null, top_users: [] },
            { team_id: 4, team_code: 'mkt', team_name: '市场部', path: '/1/4/', depth: 1, is_fallback: false, requests: 300, total_tokens: 2_000_000_000, token_share: 0.4, cost: 50, active_members: 0, total_members: 8, penetration: 0, top_users: [] },
            { team_id: 0, team_code: '', team_name: '', path: '', depth: 0, is_fallback: true, requests: 300, total_tokens: 2_047_120_000, token_share: 0.1, cost: 0, active_members: 3, total_members: 0, penetration: null, top_users: [] }
          ]
        }
      })
    )
    await mount()
    await waitFor(() => !!$('[data-test=kpi-penetration]'))
    expect(text('[data-test=kpi-penetration]')).toContain('—')
    // total_members = 0: the department's penetration is —, never 0%.
    const rows = $$('[data-test=dept-row]')
    expect(rows.length).toBe(2)
    expect(rows[0].textContent).toContain('—')
    // 渗透率 0% is written for a staffed department that made no call.
    expect(rows[1].textContent).toContain('0%')
    // 兜底 last, named 历史兜底.
    expect($$('[data-test=dept-fallback]').length).toBe(1)
    expect(text('[data-test=dept-fallback]')).toContain('历史兜底')
    // The fallback row never takes a place of dept_limit (§4.4): 2 named departments are shown, not 3.
    expect(text('[data-test=rankings-truncated]')).toBe('展示 Top 2 / 共 12 个部门')
    expect(text('[data-test=dept-others]')).toContain('其他 9 个部门合计')
    // peak_hour = null: — in the 24h header, not 0:00.
    expect(text('[data-test=hours] .gx-card-section')).toContain('—')
    expect(text('[data-test=hours] .gx-card-section')).not.toContain('0:00')
  })
})

describe('业务用量看板 · 搜索与查询 (§6.2)', () => {
  it('输入停顿后只重读三榜一次，q 与当前排序、Key 模式一起发出', async () => {
    await mount(monthUrl('&tab=key'))
    await waitFor(() => !!$('[data-test=key-table]'))
    expect(api.rankings).toHaveBeenCalledTimes(1)
    setInput($('[data-test=board-search] input') as HTMLInputElement, '数据')
    await waitFor(() => api.rankings.mock.calls.length === 2)
    expect(api.rankings.mock.calls[1][2]).toEqual({ dept_sort: 'tokens', key_mode: 'key', q: '数据' })
    // The other panels are not re-read by a search.
    expect(api.summary).toHaveBeenCalledTimes(1)
    expect(api.activity).toHaveBeenCalledTimes(1)
  })
})

describe('业务用量看板 · 整板无流量 (§6.3)', () => {
  it('低渗透部门榜在零流量下仍列出在编部门（0%），其余三处共用一句空态', async () => {
    api.summary.mockResolvedValue(
      summaryOf({
        totals: { requests: 0, total_tokens: 0, context_reuse_rate: null, new_input_share: 0, context_reuse_share: 0, output_share: 0 },
        prev: { requests: 0, total_tokens: 0 },
        models: [],
        adoption: { active_members: 0, total_members: 12, penetration: 0, covered_teams: 0 }
      })
    )
    api.activity.mockResolvedValue(activityOf({ daily: [], peak_dau: 0, peak_date: null, peak_hour: null, activity_tiers: { mode: 'standard', tiers: [] } }))
    api.rankings.mockResolvedValue(
      rankingsOf({
        departments: {
          totals: { requests: 0, total_tokens: 0, cost: 0 },
          total_departments: 2,
          items: [
            { team_id: 3, team_code: 'platform', team_name: '平台组', path: '/1/2/3/', depth: 2, is_fallback: false, requests: 0, total_tokens: 0, token_share: 0, cost: 0, active_members: 0, total_members: 8, penetration: 0, top_users: [] },
            { team_id: 4, team_code: 'mkt', team_name: '市场部', path: '/1/4/', depth: 1, is_fallback: false, requests: 0, total_tokens: 0, token_share: 0, cost: 0, active_members: 0, total_members: 4, penetration: 0, top_users: [] }
          ]
        },
        keys: { items: [], total_items: 0, unnamed_key_count: 0 },
        users: { items: [], total_users: 0, top5_token_share: 0, top10_token_share: 0 }
      })
    )
    await mount(monthUrl('&dept_sort=low_penetration'))
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    // KPI shows zero, the rates are — (nothing to divide by), and the leaderboard still names the staffed departments.
    expect(text('[data-test=kpi-tokens]')).toContain('日均 0')
    expect(text('[data-test=kpi-tokens]')).toContain('输入复用率 —')
    expect($$('[data-test=dept-row]').length).toBe(2)
    expect(text('[data-test=dept-table]')).toContain('0%')
    // The panels with nothing to draw share one sentence.
    expect(text('[data-test=trend-tokens]')).toContain('当前范围与周期内暂无调用记录')
    expect(text('[data-test=model-empty]')).toBe('当前范围与周期内暂无调用记录')
  })
})

describe('业务用量看板 · 周期控件 (antd RangePicker + presets)', () => {
  const dayCell = (date: string) => $<HTMLButtonElement>(`.dp-day[data-date="${date}"]`)!
  /** 点开始再点结束(日历格子);跨月需先翻月。 */
  const setRange = (start: string, end: string) => {
    click(dayCell(start))
    click(dayCell(end))
  }

  it('周期控件是 RangePicker:点开面板有本月至今/上月/本周至今预设、antd 日历与确定', async () => {
    await mount()
    click($('[data-test=board-period] .date-picker-trigger'))
    await waitFor(() => !!$('.date-picker-dropdown'))
    const panelText = text('.date-picker-dropdown')
    expect(panelText).toContain('本月至今')
    expect(panelText).toContain('上月')
    expect(panelText).toContain('本周至今')
    expect($('[data-test=date-picker-calendar]')).not.toBeNull()
    expect($$('.dp-day').length).toBe(42)
    expect(btn('确定', $('.date-picker-dropdown')!)).toBeTruthy()
  })

  it('点「本月至今」确定 → 以今天为锚点请求 period=month', async () => {
    await mount()
    click($('[data-test=board-period] .date-picker-trigger'))
    await waitFor(() => !!$('.date-picker-dropdown'))
    click($$('.date-picker-preset').find((b) => b.textContent!.includes('本月至今'))!)
    click(btn('确定', $('.date-picker-dropdown')!))
    await waitFor(() => api.summary.mock.calls.length > 1)
    expect(api.summary.mock.calls.at(-1)![0].period).toBe('month')
  })

  it('自定义窗口:日历里点起止并确定 → 请求 period=custom 的半开区间', async () => {
    await mount()
    click($('[data-test=board-period] .date-picker-trigger'))
    await waitFor(() => !!$('.date-picker-dropdown'))
    setRange('2026-11-01', '2026-11-16')
    click(btn('确定', $('.date-picker-dropdown')!))
    await waitFor(() => api.summary.mock.calls.length > 1)
    expect(api.summary.mock.calls.at(-1)![0]).toEqual({ period: 'custom', start_time: '2026-11-01', end_time: '2026-11-17' })
  })

  it('超过 93 天的自定义窗口被拒绝:提示且确定禁用,不发请求', async () => {
    await mount()
    click($('[data-test=board-period] .date-picker-trigger'))
    await waitFor(() => !!$('.date-picker-dropdown'))
    click(dayCell('2026-11-01'))
    for (let i = 0; i < 4; i++) click($('[data-test=dp-next-month]'))
    await flushPromises() // 翻月后等网格重渲染
    click(dayCell('2027-03-31'))
    await waitFor(() => !!$('[data-test=date-picker-max-range]'))
    expect(text('[data-test=date-picker-max-range]')).toContain('93')
    expect((btn('确定', $('.date-picker-dropdown')!) as HTMLButtonElement).disabled).toBe(true)
    expect(api.summary.mock.calls.length).toBe(1)
  })

  it('说不通的自定义窗口(结束早于开始)什么都不发;在面板里修正后才请求', async () => {
    await mount('/business-board?period=custom&start=2026-11-10&end=2026-11-01')
    await flushPromises()
    expect(api.summary).not.toHaveBeenCalled()
    click($('[data-test=board-period] .date-picker-trigger'))
    await waitFor(() => !!$('.date-picker-dropdown'))
    // 反向窗口在日历上仍亮出起点(2026-11-10);点同一天两次修正为单日窗口。
    expect(dayCell('2026-11-10').classList.contains('dp-day-start')).toBe(true)
    setRange('2026-11-01', '2026-11-01')
    click(btn('确定', $('.date-picker-dropdown')!))
    await waitFor(() => api.summary.mock.calls.length > 0)
    expect(api.summary.mock.calls[0][0]).toEqual({ period: 'custom', start_time: '2026-11-01', end_time: '2026-11-02' })
  })
})

describe('业务用量看板 · 地址回放与统一格式化 (§8.2-10)', () => {
  it('地址里的窗口、范围、Tab、排序、缩放与脱敏都被重放，切换后又写回地址', async () => {
    const { router } = await mount('/business-board?scope=platform&period=week&date=2026-11-05&tab=user&dept_sort=low_penetration&key_mode=app&scale=linear&mask=1')
    await waitFor(() => !!$('[data-test=user-row]'))
    // The reads replay the address: the week of 11-05, and the rankings' own ordering and mode.
    expect(api.summary.mock.calls[0][0]).toEqual({ period: 'week', date: '2026-11-05' })
    expect(api.rankings.mock.calls[0][0]).toEqual({ period: 'week', date: '2026-11-05' })
    expect(api.rankings.mock.calls[0][2]).toEqual({ dept_sort: 'low_penetration', key_mode: 'app' })
    // The controls show the same state.
    expect(pressed('[data-test=board-tabs]')).toBe('活跃用户排行')
    expect(pressed('[data-test=user-scale]')).toBe('线性缩放')
    expect(($('[data-test=board-mask]') as HTMLInputElement).checked).toBe(true)

    // Switching the leaderboard writes the new tab (and leaves the rest of the address alone).
    click($$('[data-test=board-tabs] button').find((b) => b.textContent!.trim() === '部门排行'))
    await waitFor(() => router.currentRoute.value.query.tab === undefined)
    expect(router.currentRoute.value.query).toMatchObject({ period: 'week', date: '2026-11-05', dept_sort: 'low_penetration', key_mode: 'app', scale: 'linear', mask: '1' })
    // The platform is the platform administrator's default scope: it is left out of the address (businessBoardState.ts).
    expect(router.currentRoute.value.query.scope).toBeUndefined()
    await flushPromises()
    expect(pressed('[data-test=board-tabs]')).toBe('部门排行')
    expect(btn('高消耗')).toBeTruthy()
  })
})

describe('业务用量看板 · 数据透视 Tab (#154)', () => {
  it('第 4 个 Tab 挂载透视树，隐藏三榜的排序子控件，用当前窗口与范围读第 0 层', async () => {
    await mount(monthUrl('&tab=pivot'))
    await waitFor(() => !!$('[data-test=board-pivot]'))
    expect($('[data-test=pivot-presets]')).not.toBeNull()
    // 排序 / Key 模式 / 缩放 belong to the three leaderboards, not to the pivot.
    expect($('[data-test=dept-sort]')).toBeNull()
    expect($('[data-test=key-mode]')).toBeNull()
    expect($('[data-test=user-scale]')).toBeNull()
    expect(pressed('[data-test=board-tabs]')).toBe('数据透视')
    // The root level is read with the page's window and scope and the default 部门 → 用户 × 模型 matrix.
    expect(api.pivot).toHaveBeenCalled()
    expect(api.pivot.mock.calls[0][0]).toEqual({ period: 'month', date: '2026-11-09' })
    expect(api.pivot.mock.calls[0][1]).toEqual({ platform: true })
    expect(api.pivot.mock.calls[0][2]).toMatchObject({ dims: ['dept', 'user'], level: 0, col_dim: 'model' })
  })
})
