/**
 * 运营报表 · 页面 (docs/gatex/design/business-token-board.md §8.2, issue #168): what the page asks, of whom, and what it
 * shows — 进行中周期的环比, 零计费收敛, 可用率的排除项与降级, 团队视图的诚实边界, 单面板失败隔离, 实名（不再脱敏、保留
 * Key 掩码）, 5 格 KPI 与三段趋势, 趋势图点击即日期筛选 (issue 200), 服务端 .zip 导出, 地址回放.
 *
 * The reads are mocked (`@/api/businessBoard`): the page's contract is what it asks with (the window, the scope, the
 * sliced days / models / categories) and what it draws of the answer. The sign-in and the teams of the scope still come
 * from the mock backend (loginAs), as the shell would serve them.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { BusinessActivity, BusinessAdoption, BusinessCoverage, BusinessPivotItem, BusinessPivotResult, BusinessPrevTotals, BusinessSummary, BusinessTotals, BusinessWindow } from '@/api/businessBoard'
import type { ErrorSummary } from '@/api/dashboardAdmin'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { i18n } from '@/i18n'
import BusinessBoardView from '../BusinessBoardView.vue'
import { $, $$, click, mountView, pickSegment, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

const api = vi.hoisted(() => ({ summary: vi.fn(), activity: vi.fn(), coverage: vi.fn(), facets: vi.fn(), pivot: vi.fn(), exportPivot: vi.fn() }))
/** The platform error summary the data layer's wrapper asks (getBusinessErrorSummary: same window, `granularity=day`). */
const errApi = vi.hoisted(() => ({ getErrorSummary: vi.fn() }))

// The business reads are the test's; the availability line keeps the REAL wrapper, so what it asks the error summary
// (both ends of the truncated window, the zone, the day granularity) is what this suite checks.
vi.mock('@/api/businessBoard', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  getBusinessSummary: api.summary,
  getBusinessActivity: api.activity,
  getBusinessCoverage: api.coverage,
  getBusinessFacets: api.facets,
  getBusinessPivot: api.pivot,
  getBusinessPivotExport: api.exportPivot
}))
vi.mock('@/api/dashboardAdmin', () => ({ getErrorSummary: errApi.getErrorSummary }))

/* ---- the fixtures: one 进行中 month ---- */

const WINDOW: BusinessWindow = {
  period: 'month',
  start: '2026-11-01T00:00:00+08:00',
  end: '2026-12-01T00:00:00+08:00',
  effective_end: '2026-11-16T10:00:00+08:00',
  prev_start: '2026-10-01T00:00:00+08:00',
  prev_end: '2026-11-01T00:00:00+08:00',
  prev_effective_end: '2026-10-16T10:00:00+08:00',
  is_partial: true,
  elapsed_days: 16,
  rollup_only: true
}

const TOTALS: BusinessTotals = {
  requests: 1000,
  prompt_tokens: 6_531_620_000,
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
  duration_sample_count: 998,
  isl: 6_531_620,
  osl: 446_500,
  ttft_ms: 845,
  ttft_samples: 980,
  ttft_censored: 3,
  ttft_fast_rate: 0.612,
  ttft_slow_rate: 0.041,
  output_tps: 54.2,
  cost_per_million_tokens: 1.77
}
const PREV_TOTALS: BusinessPrevTotals = {
  requests: 800,
  prompt_tokens: 5_300_000_000,
  total_tokens: 5_708_100_000,
  output_tokens: 408_100_000,
  cost: 10_085.1,
  isl: 6_625_000,
  osl: 510_000,
  ttft_ms: 900,
  ttft_samples: 800,
  ttft_fast_rate: 0.58,
  ttft_slow_rate: 0.058,
  output_tps: 50.1,
  cost_per_million_tokens: 1.77
}
const ADOPTION: BusinessAdoption = { active_members: 111, total_members: 163, active_users_total: 114, penetration: 0.681, covered_teams: 15, active_keys: 28, named_keys: 19, distinct_apps: 12 }

function summaryOf(over: { totals?: Partial<BusinessTotals>; prev?: Partial<BusinessPrevTotals>; adoption?: Partial<BusinessAdoption>; window?: BusinessWindow } = {}): BusinessSummary {
  return {
    window: over.window ?? WINDOW,
    timezone: 'Asia/Shanghai',
    snapshot_at: '2026-11-16T02:00:00Z',
    totals: { ...TOTALS, ...(over.totals ?? {}) },
    prev_totals: { ...PREV_TOTALS, ...(over.prev ?? {}) },
    adoption: { ...ADOPTION, ...(over.adoption ?? {}) }
  }
}

function activityOf(over: Partial<BusinessActivity> = {}): BusinessActivity {
  return {
    window: WINDOW,
    timezone: 'Asia/Shanghai',
    daily: [
      { date: '2026-11-01', requests: 100, prompt_tokens: 600_000_000, output_tokens: 100_000_000, total_tokens: 700_000_000, cost: 1200, dau: 18, ttft_ms: 700, ttft_samples: 90, output_tps: 52 },
      { date: '2026-11-02', requests: 200, prompt_tokens: 1_200_000_000, output_tokens: 200_000_000, total_tokens: 1_400_000_000, cost: 2400, dau: 24, ttft_ms: 780, ttft_samples: 180, output_tps: 55 },
      { date: '2026-11-03', requests: 150, prompt_tokens: 800_000_000, output_tokens: 100_000_000, total_tokens: 900_000_000, cost: 1800, dau: 20, ttft_ms: 820, ttft_samples: 140, output_tps: 50 }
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
    weekdays: [1, 2, 3, 4, 5, 6, 7].map((dow) => ({ dow, requests: dow * 10, total_tokens: dow * 1000 })),
    hours: [{ hour: 14, requests: 300, total_tokens: 1000 }],
    peak_hour: 14,
    ...over
  }
}

function coverageOf(over: Partial<BusinessCoverage> = {}): BusinessCoverage {
  return {
    window: WINDOW,
    timezone: 'Asia/Shanghai',
    rollup_only: true,
    status: 'complete',
    complete: true,
    days: [],
    ...over
  }
}

const PIVOT_TOTALS = {
  requests: 1000,
  prompt_tokens: 6_531_620_000,
  output_tokens: 446_500_000,
  total_tokens: 7_047_120_000,
  new_input_tokens: 3_120_500_000,
  context_reuse_tokens: 3_480_120_000,
  cost: 12_450.32,
  context_reuse_rate: 0.5272,
  active_users: 111,
  isl: 6_531_620,
  osl: 446_500,
  ttft_ms: 845,
  ttft_samples: 980,
  output_tps: 54.2,
  cost_per_million_tokens: 1.77
}

const DEPT_ITEM: BusinessPivotItem = {
  key: '3',
  label: '平台组',
  sub_label: 'platform',
  dim: 'dept',
  has_children: true,
  filter: { dept_id: '3' },
  requests: 700,
  prompt_tokens: 4_600_000_000,
  output_tokens: 400_000_000,
  total_tokens: 5_000_000_000,
  input_tokens: 2_000_000_000,
  cache_creation_tokens: 600_000_000,
  cache_read_tokens: 2_000_000_000,
  cost: 9000,
  token_share: 0.7095,
  context_reuse_rate: 0.43,
  active_users: 18,
  isl: 6_571_428,
  osl: 571_428,
  ttft_ms: 800,
  ttft_samples: 690,
  output_tps: 55,
  cost_per_million_tokens: 1.8,
  team_id: 3,
  team_code: 'platform',
  total_members: 20,
  penetration: 0.9,
  is_self: false,
  is_fallback: false,
  native_user_id: 0,
  display_name: '',
  email: '',
  team_name: '',
  key_id: 0,
  key_name: '',
  app_name: '',
  masked_key: '',
  owner_name: '',
  model: '',
  task_category: '',
  date: ''
}

const USER_ITEM: BusinessPivotItem = {
  ...DEPT_ITEM,
  key: '1002',
  label: '张三丰',
  sub_label: 'zhang@gatex.dev',
  dim: 'user',
  has_children: true,
  filter: { dept_id: '3', user_id: '1002' },
  display_name: '张三丰',
  email: 'zhang@gatex.dev',
  native_user_id: 1002,
  total_tokens: 3_000_000_000,
  team_id: 0,
  total_members: 0,
  penetration: null
}

const KEY_ITEM: BusinessPivotItem = {
  ...DEPT_ITEM,
  key: '7001',
  label: 'alice-main',
  sub_label: 'sk-****abcd',
  dim: 'api_key',
  filter: { dept_id: '3', user_id: '1002', api_key_id: '7001' },
  key_id: 7001,
  key_name: 'alice-main',
  masked_key: 'sk-****abcd',
  owner_name: 'Alice',
  native_user_id: 0,
  display_name: '',
  email: ''
}

function pivotOf(over: Partial<BusinessPivotResult> = {}): BusinessPivotResult {
  return {
    window: WINDOW,
    timezone: 'Asia/Shanghai',
    dims: ['day', 'dept', 'user', 'api_key', 'model', 'task_category'],
    level: 0,
    dim: 'day',
    totals: PIVOT_TOTALS,
    total_rows: 1,
    offset: 0,
    truncated: false,
    has_more: false,
    items: [DEPT_ITEM],
    ...over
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
  useToast().clear()
  api.summary.mockResolvedValue(summaryOf())
  api.activity.mockResolvedValue(activityOf())
  api.coverage.mockResolvedValue(coverageOf())
  api.facets.mockResolvedValue({
    models: ['gpt-5', 'claude-sonnet'],
    task_categories: ['writing', 'unknown'],
    depts: [{ value: '3', label: '平台组', sub: 'platform' }],
    users: [{ value: '1002', label: '张三丰', sub: 'zhang@gatex.dev' }],
    api_keys: [{ value: '7001', label: 'alice-main', sub: 'sk-****abcd' }]
  })
  api.pivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
    q.level === 0 ? pivotOf({ items: [DEPT_ITEM] }) : pivotOf({ level: q.level, dim: 'user', items: [USER_ITEM] })
  )
  api.exportPivot.mockResolvedValue({ blob: new Blob(['zip']), filename: 'ops-report-platform-2026-11-01_2026-12-01.zip' })
  errApi.getErrorSummary.mockResolvedValue(errorsOf())
})
afterEach(() => {
  con.restore()
  cleanup()
})

describe('运营报表 · 页面本身', () => {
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

  it('标题与菜单文案是「运营报表」，页面上没有姓名脱敏开关', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    expect(i18n.global.t('nav.businessBoard')).toBe('运营报表')
    // #168: masking is gone; the API Key's own mask stays the server's business.
    expect($('[data-test=board-mask]')).toBeNull()
    expect($('[data-test=board-filter]')).not.toBeNull()
  })
})

describe('运营报表 · 5 格 KPI 与进行中周期 (§8.2-1)', () => {
  it('环比说「较上月同期」，总 Token 格给出输入 / 输出 / 复用率，调用格给出 ISL / OSL', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    const tokens = text('[data-test=kpi-tokens]')
    expect(tokens).toContain('7B')
    expect(tokens).toContain('输入')
    expect(tokens).toContain('输出')
    expect(tokens).toContain('复用率 52.7%')
    expect(text('[data-test=kpi-tokens-compare]')).toBe('较上月同期 +23.5%')

    const calls = text('[data-test=kpi-calls]')
    expect(calls).toContain('1,000')
    expect(calls).toContain('ISL 6.5M')
    expect(calls).toContain('OSL 446.5K')
    expect(calls).not.toContain('单次均耗')
    expect(text('[data-test=kpi-calls-compare]')).toContain('较上月同期')

    // 3) the model experience cell: the mean TTFT as the figure, the output throughput and the latency samples under it,
    // and a 更快 / 更慢 delta of the mean (a difference, not a rate)
    const qoe = text('[data-test=kpi-experience]')
    expect(qoe).toContain('845 ms')
    expect(qoe).toContain('54.2 tok/s')
    expect(qoe).toContain('980 个延迟样本')
    expect(qoe).not.toContain('P50')
    expect(qoe).not.toContain('P90')
    expect(text('[data-test=kpi-experience]')).toContain('较上月同期 -55 ms（更快）')
    // …and the fast/slow TTFT buckets with their 环比 in percentage points (a share moves in points, not percent)
    const sla = text('[data-test=kpi-experience-sla]')
    expect(sla).toContain('快响应 61.2%')
    expect(sla).toContain('慢请求 4.1%')
    expect(text('[data-test=kpi-experience-sla-compare]')).toContain('较上月同期 快响应 +3.2pt · 慢请求 -1.7pt')

    // 4) the organisation cell: penetration over the staffed members
    const org = text('[data-test=kpi-penetration]')
    expect(org).toContain('68.1%')
    expect(org).toContain('111 / 163')
    expect(org).toContain('覆盖部门 15')

    // 5) money: the total, the price of a million tokens and the daily spend
    const cost = text('[data-test=kpi-cost]')
    expect(cost).toContain('¥12,450.32')
    expect(cost).toContain('¥1.77/M')
    expect(cost).toContain('日均')

    // The same window was asked of the server, and the summary carries the server's own truncation.
    expect(api.summary.mock.calls[0][0]).toEqual({ period: 'month', date: '2026-11-09' })
  })
})

describe('运营报表 · 零计费自适应 (§8.2-2)', () => {
  it('两个窗口的费用都是 0 时，费用 KPI、费用趋势切项与费用列都不出现', async () => {
    api.summary.mockResolvedValue(summaryOf({ totals: { cost: 0, cost_per_million_tokens: null }, prev: { cost: 0 } }))
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    await flushPromises()
    expect($('[data-test=kpi-cost]')).toBeNull()
    // the cost switch of the token trend is gone, the token one stays
    expect(text('[data-test=trend-tokens]')).not.toContain('费用')
    // and the pivot is told to hide its money column
    expect($('[data-test=board-pivot]')).not.toBeNull()
    expect(text('[data-test=pivot-table] thead')).not.toContain('费用')
    expect(text('[data-test=board-method]')).toContain('当前为内部零计费环境')
  })
})

describe('运营报表 · 可用率的口径与降级 (§8.2-3)', () => {
  it('平台视图按 summary 的窗口两端请求 error-summary，排除客户端错误', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=health-availability]'))
    expect(errApi.getErrorSummary).toHaveBeenCalledTimes(1)
    expect(errApi.getErrorSummary.mock.calls[0][0]).toEqual({ start_time: WINDOW.start, end_time: WINDOW.effective_end, granularity: 'day' })
    // 1000 / (1000 + 10 service failures) = 99.0%; the 500 client errors are not in the denominator.
    expect(text('[data-test=health-availability]')).toBe('可用率 99.0%（不含客户端错误）')
  })

  it('错误日志不可用时只说「可用率暂不可用」，绝不显示 100%', async () => {
    errApi.getErrorSummary.mockResolvedValue(errorsOf({ errors: { available: false, reason: 'before_retention', retention_days: 7, dropped_attempts: 0 }, classes: null }))
    await mount()
    await waitFor(() => !!$('[data-test=health-availability]'))
    expect(text('[data-test=health-availability]')).toBe('可用率暂不可用')
    expect(text('[data-test=board-footer]')).not.toContain('100%')
  })
})

describe('运营报表 · 团队视图的诚实边界 (§8.2-4)', () => {
  it('团队管理员读本团队，不请求 error-summary，也没有可用率；仍可切「含下级团队」', async () => {
    const r = await mountView(BusinessBoardView, '/business-board', 'alice@gatex.dev', 0, '/business-board')
    await waitFor(() => !!$('[data-test=board-filter]'))
    await flushPromises()
    expect(errApi.getErrorSummary).not.toHaveBeenCalled()
    expect(api.summary.mock.calls[0][1]).toEqual({ platform: false, teamId: 2, subtree: true })
    expect($('[data-test=health-availability]')).toBeNull()
    expect($('[data-test=board-scope]')).toBeNull()
    const footer = text('[data-test=board-footer]')
    expect(footer).not.toContain('可用率')
    expect(footer).toContain('平均响应')
    expect(r.router.currentRoute.value.path).toBe('/business-board')

    // 团队锁定本团队，但不是只读：「含下级团队」也能关掉（subtree=0 只读本团队自己那一行）
    expect($('[data-test=board-own-team]')).not.toBeNull()
    const subtree = $('[data-test=board-subtree]') as HTMLInputElement
    expect(subtree).not.toBeNull()
    expect(subtree.checked).toBe(true)
    subtree.checked = false
    subtree.dispatchEvent(new Event('change'))
    await waitFor(() => api.summary.mock.calls.length === 2)
    expect(api.summary.mock.calls[1][1]).toEqual({ platform: false, teamId: 2, subtree: false })
  })
})

describe('运营报表 · 平台管理员切到团队视图 (§3.9)', () => {
  it('切到团队后不再请求 error-summary，页脚没有可用率，范围切换与 TeamPicker 仍在', async () => {
    // 地址里带着上一支团队的身份筛选（issue 201）
    const { router } = await mount(monthUrl('&dept_ids=self&user_ids=1002&api_key_ids=7001'))
    await waitFor(() => !!$('[data-test=health-availability]'))
    expect(errApi.getErrorSummary).toHaveBeenCalledTimes(1)

    await pickSegment('board-scope', '团队')
    await waitFor(() => api.summary.mock.calls.length === 2)
    await flushPromises()

    expect(api.summary.mock.calls[1][1]).toEqual({ platform: false, teamId: 1, subtree: true })
    expect(errApi.getErrorSummary).toHaveBeenCalledTimes(1)
    expect($('[data-test=health-availability]')).toBeNull()
    // 团队视角：TeamPicker + 含下级团队
    expect($('#board-team')).not.toBeNull()
    expect($('[data-test=board-subtree]')).not.toBeNull()
    // 换范围即换人：上一支团队的部门 / 用户 / Key 不跟过来
    await waitFor(() => router.currentRoute.value.query.dept_ids === undefined)
    expect(router.currentRoute.value.query.user_ids).toBeUndefined()
    expect(router.currentRoute.value.query.api_key_ids).toBeUndefined()
  })
})

describe('运营报表 · 单一面板失败隔离 (§8.2-5)', () => {
  it('activity 503 只清空趋势行并给独立重试，KPI 与透视照常', async () => {
    api.activity.mockRejectedValueOnce({ status: 503, reason: 'GATEX_USAGE_QUERY_TIMEOUT' })
    await mount()
    await waitFor(() => !!$('[data-test=trend-tokens-error]'))
    expect(text('[data-test=trend-tokens-error]')).toContain('查询超时')
    expect(text('[data-test=kpi-tokens]')).toContain('7B')
    expect($('[data-test=board-pivot]')).not.toBeNull()
    click($('[data-test=trend-tokens-error] button'))
    await waitFor(() => !!$('[data-test=trend-tokens] [data-test=chart-multi]'))
    expect(api.activity).toHaveBeenCalledTimes(2)
    expect(api.summary).toHaveBeenCalledTimes(1)
    expect($('[data-test=trend-tokens-error]')).toBeNull()
  })
})

describe('运营报表 · 实名展示与 Key 掩码 (§8.2-7)', () => {
  it('用户姓名与 Key 负责人明文显示，API Key 仍是服务端掩码', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=board-pivot]'))
    await flushPromises()
    expect(text('[data-test=board-pivot]')).toContain('张三丰')
    expect(text('[data-test=board-pivot]')).toContain('zhang@gatex.dev')
    // the default preset's 第 4 层 is the key; its masked value never becomes plaintext
    expect(text('[data-test=board-pivot]')).not.toMatch(/sk-[a-z0-9]{8,}/)
  })

  it('透视的 Key 行显示 masked_key 与实名负责人', async () => {
    api.pivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) => (q.level === 0 ? pivotOf({ dims: ['api_key'], dim: 'api_key', items: [{ ...KEY_ITEM, has_children: false }] }) : pivotOf({ level: q.level, items: [] })))
    await mount()
    await waitFor(() => !!$('[data-test=board-pivot]'))
    await flushPromises()
    const board = text('[data-test=board-pivot]')
    expect(board).toContain('alice-main')
    expect(board).toContain('sk-****abcd')
    expect(board).toContain('Alice')
  })
})

describe('运营报表 · 趋势图点击即日期筛选 (issue 200)', () => {
  it('点击趋势图的一天把它加进 days（不是 day），透视带着 days 重读；同一天再点一次移除', async () => {
    const { router } = await mount()
    await waitFor(() => !!$('[data-test=trend-tokens] [data-test=chart-multi]'))
    await flushPromises()
    // The trend chart's per-position columns: the first one is 2026-11-01.
    const cols = $$('[data-test=trend-tokens] [data-test=chart-hover]')
    expect(cols.length).toBeGreaterThan(0)
    click(cols[0])
    await waitFor(() => router.currentRoute.value.query.days === '2026-11-01')
    expect(router.currentRoute.value.query.day).toBeUndefined()

    // 层级没有被改动：趋势图的一天只是一个独立筛选，不再前置成 dims[0]
    await waitFor(() => api.pivot.mock.calls.some((c) => ((c[2] as { days?: string[] }).days ?? []).includes('2026-11-01')))
    const sliced = api.pivot.mock.calls.map((c) => c[2] as { level: number; dims: string[]; days?: string[] }).find((q) => q.days?.includes('2026-11-01'))!
    expect(sliced.level).toBe(0)
    expect(sliced.dims).toEqual(['day', 'dept', 'user', 'api_key', 'model', 'task_category'])

    click($$('[data-test=trend-tokens] [data-test=chart-hover]')[0])
    await waitFor(() => router.currentRoute.value.query.days === undefined)
  })

  it('DAU 柱状图也可点击联动：同一个日期的点再点一次即移除', async () => {
    const { router } = await mount()
    await waitFor(() => !!$$('[data-test=trend-dau] [data-test=chart-bar-slot-1]').length)
    click($$('[data-test=trend-dau] [data-test=chart-bar-slot-1]')[0])
    await waitFor(() => router.currentRoute.value.query.days === '2026-11-02')
    click($$('[data-test=trend-dau] [data-test=chart-bar-slot-1]')[0])
    await waitFor(() => router.currentRoute.value.query.days === undefined)
  })
})

describe('运营报表 · 服务端 .zip 导出 (§168)', () => {
  it('顶栏「导出运营报表」不带 dims（默认全 6 维）、带上身份筛选请求流式 zip，并读取服务端文件名', async () => {
    const blobs: Blob[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    await mount()
    await waitFor(() => !!$('[data-test=board-filter]'))
    click($('[data-test=board-export]'))
    await waitFor(() => api.exportPivot.mock.calls.length > 0)
    await flushPromises()
    expect(api.exportPivot).toHaveBeenCalledTimes(1)
    const [win, scope, query] = api.exportPivot.mock.calls[0]
    expect(win).toEqual({ period: 'month', date: '2026-11-09' })
    expect(scope).toEqual({ platform: true })
    // 六个筛选（issue 200/201）空着也照传：数据层不把它们落到参数里
    expect(query).toEqual({ models: [], task_categories: [], days: [], dept_ids: [], user_ids: [], api_key_ids: [] })
    expect(blobs).toHaveLength(1)
  })

  it('导出失败给出错误 toast，不产生下载', async () => {
    const created = vi.fn()
    URL.createObjectURL = created as never
    api.exportPivot.mockRejectedValueOnce({ status: 503 })
    const { toasts } = useToast()
    await mount()
    await waitFor(() => !!$('[data-test=board-export]'))
    click($('[data-test=board-export]'))
    await waitFor(() => toasts.value.some((t) => t.type === 'error'))
    expect(toasts.value.filter((t) => t.type === 'error').map((t) => t.message)).toContain('导出失败，请稍后重试')
    expect(created).not.toHaveBeenCalled()
  })
})

describe('运营报表 · 速览、趋势与预设', () => {
  it('速览是可展开的事实行；三列趋势同高出现，DAU 三档紧随其后', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=board-briefing]'))
    expect(text('[data-test=board-briefing]')).toContain('本期运营速览')
    click($('[data-test=brief-toggle]'))
    await flushPromises()
    expect(text('[data-test=brief-lines]')).toContain('体验健康')
    expect($('[data-test=trend-qoe]')).not.toBeNull()
    expect($$('[data-test=trend-tier]')).toHaveLength(3)
  })

  it('默认透视是 6 维：日 → 部门 → 用户 → API Key → 模型 → 业务分类', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=board-pivot]'))
    await flushPromises()
    expect($$('[data-test=pivot-dim-chip]').map((c) => c.getAttribute('data-dim'))).toEqual(['day', 'dept', 'user', 'api_key', 'model', 'task_category'])
    expect(api.pivot.mock.calls[0][2]).toMatchObject({ dims: ['day', 'dept', 'user', 'api_key', 'model', 'task_category'], level: 0 })
  })
})

describe('运营报表 · 整板无流量 (§6.3)', () => {
  it('零流量的窗口：KPI 显示 0 与 —，趋势与透视共用一句空态，而在编部门仍可列出', async () => {
    api.summary.mockResolvedValue(
      summaryOf({
        totals: { requests: 0, total_tokens: 0, prompt_tokens: 0, output_tokens: 0, context_reuse_rate: null, isl: null, osl: null, ttft_ms: null, output_tps: null, ttft_samples: 0, ttft_fast_rate: null, ttft_slow_rate: null },
        prev: { requests: 0, total_tokens: 0, ttft_fast_rate: null, ttft_slow_rate: null },
        adoption: { active_members: 0, total_members: 12, penetration: 0, covered_teams: 0 }
      })
    )
    api.activity.mockResolvedValue(activityOf({ daily: [], peak_dau: 0, peak_date: null, peak_hour: null, activity_tiers: { mode: 'standard', tiers: [] } }))
    api.pivot.mockResolvedValue(pivotOf({ totals: { ...PIVOT_TOTALS, requests: 0, total_tokens: 0 }, items: [{ ...DEPT_ITEM, total_tokens: 0, requests: 0 }] }))
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    expect(text('[data-test=kpi-tokens]')).toContain('复用率 —')
    // No latency sample: the fast/slow line and its 环比 are `—`, never 0%.
    expect(text('[data-test=kpi-experience-sla]')).toContain('快响应 —')
    expect(text('[data-test=kpi-experience-sla]')).toContain('慢请求 —')
    expect(text('[data-test=kpi-experience-sla-compare]')).toContain('快响应 — · 慢请求 —')
    expect(text('[data-test=trend-tokens]')).toContain('当前范围与周期内暂无调用记录')
    expect(text('[data-test=pivot-zero-note]')).toContain('暂无调用记录')
  })
})

describe('运营报表 · 顶部单行工具条与窗口胶囊 (§155)', () => {
  it('窗口胶囊一行给出 MM-DD 区间与已过天数，完整句子在 title', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=board-window]'))
    expect(text('[data-test=board-window]')).toBe('11-01 ~ 11-16 · 已过 16 天')
    expect($('[data-test=board-window]')!.getAttribute('title')).toBe('2026-11-01 至 2026-11-16 · 进行中，已过 16 天')
  })

  it('说不通的自定义窗口在浮层里说清楚，且一列数字都不发请求', async () => {
    await mount('/business-board?period=custom&start=2026-11-10&end=2026-11-01')
    await waitFor(() => !!$('[data-test=board-window]'))
    expect(text('[data-test=board-window]')).toBe('11-10 ~ 11-01')
    expect(api.summary).not.toHaveBeenCalled()
    click($('[data-test=board-window]'))
    await waitFor(() => !!$('[data-test=board-custom-error]'))
    expect(text('[data-test=board-custom-error]')).toBe('结束日期不能早于开始日期')
    setInput($('[data-test=board-start]') as HTMLInputElement, '2026-11-01')
    await waitFor(() => $('[data-test=board-custom-error]') === null)
    expect(api.summary).toHaveBeenCalled()
  })
})

describe('运营报表 · 地址回放与统一格式化 (§8.2-10)', () => {
  it('地址里的窗口、范围与筛选都被重放（旧的 day 折进 days），切换周期只清空 days', async () => {
    const { router } = await mount('/business-board?scope=platform&period=week&date=2026-11-05&day=2026-11-04')
    await waitFor(() => !!$('[data-test=board-pivot]'))
    expect(api.summary.mock.calls[0][0]).toEqual({ period: 'week', date: '2026-11-05' })
    // 旧链接写的 day 现在是一条 days 筛选，层级保持原样、从第 0 层读起
    expect(api.pivot.mock.calls[0][2]).toMatchObject({ dims: ['day', 'dept', 'user', 'api_key', 'model', 'task_category'], level: 0, days: ['2026-11-04'] })
    expect(pressed('[data-test=board-period]')).toBe('')

    await pickSegment('board-period', '本月至今')
    await waitFor(() => router.currentRoute.value.query.period === 'month')
    // a new period is a new question: the sliced days are dropped, the models / categories would stay
    expect(router.currentRoute.value.query.days).toBeUndefined()
    expect(router.currentRoute.value.query.date).toBeTruthy()
  })
})

describe('运营报表 · 三个筛选器 (issue 200)', () => {
  it('多选模型：透视请求带上 models，地址写回 models=…', async () => {
    const { router } = await mount()
    await waitFor(() => !!$('[data-test=board-pivot]'))
    await flushPromises()
    click($$('[data-test=pivot-slicer-trigger]').find((b) => b.getAttribute('data-slicer') === '模型'))
    await flushPromises()
    const option = $('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option][data-value="gpt-5"]') as HTMLInputElement
    expect(option).not.toBeNull()
    option.click()
    await waitFor(() => router.currentRoute.value.query.models === 'gpt-5')
    await waitFor(() => api.pivot.mock.calls.some((c) => ((c[2] as { models?: string[] }).models ?? []).includes('gpt-5')))
    expect(router.currentRoute.value.query.task_categories).toBeUndefined()
    expect(router.currentRoute.value.query.days).toBeUndefined()
  })

  it('facets 按同一个窗口与范围读取：平台视图一次，团队视图带团队', async () => {
    await mount()
    await waitFor(() => api.facets.mock.calls.length > 0)
    expect(api.facets.mock.calls[0][0]).toEqual({ period: 'month', date: '2026-11-09' })
    expect(api.facets.mock.calls[0][1]).toEqual({ platform: true })

    cleanup()
    vi.clearAllMocks()
    api.summary.mockResolvedValue(summaryOf())
    api.activity.mockResolvedValue(activityOf())
    api.facets.mockResolvedValue({ models: [], task_categories: [], depts: [], users: [], api_keys: [] })
    api.pivot.mockResolvedValue(pivotOf())
    await mountView(BusinessBoardView, '/business-board', 'alice@gatex.dev', 0, '/business-board')
    await waitFor(() => api.facets.mock.calls.length > 0)
    expect(api.facets.mock.calls[0][1]).toEqual({ platform: false, teamId: 2, subtree: true })
  })

  it('facets 失败不清空透视：行照常有，面板只是没有可选项', async () => {
    api.facets.mockRejectedValue({ status: 503 })
    await mount()
    await waitFor(() => !!$('[data-test=pivot-table]'))
    expect(text('[data-test=board-pivot]')).toContain('平台组')
    click($$('[data-test=pivot-slicer-trigger]')[0])
    await flushPromises()
    expect($('[data-test=pivot-slicer-empty]')).not.toBeNull()
  })
})

describe('运营报表 · 小时水位与首小时空窗 (#197)', () => {
  it('滚筒窗口在工具条上写紧凑「每小时更新 · HH:00」，完整截止时刻进 tooltip，终点就是已闭合小时', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=board-watermark]'))
    expect(text('[data-test=board-watermark]')).toBe('每小时更新 · 10:00')
    expect($('[data-test=board-watermark]')!.getAttribute('title')).toBe('每小时更新 · 截止至 11-16 10:00')
    expect($('[data-test=board-empty-hour]')).toBeNull()
    // The KPI and the trend still read the same window the server cut.
    expect(api.summary.mock.calls[0][0]).toEqual({ period: 'month', date: '2026-11-09' })
  })

  it('本周期首小时没有汇总时是合法空态：一句「汇总生成中」，不是错误，也没有空水位', async () => {
    const emptyWindow: BusinessWindow = { ...WINDOW, effective_end: WINDOW.start, prev_effective_end: WINDOW.prev_start, elapsed_days: 0 }
    api.summary.mockResolvedValue(
      summaryOf({
        window: emptyWindow,
        totals: { requests: 0, total_tokens: 0, prompt_tokens: 0, output_tokens: 0, context_reuse_rate: null, isl: null, osl: null, ttft_ms: null, output_tps: null, ttft_samples: 0 },
        prev: { requests: 0, total_tokens: 0 },
        adoption: { active_members: 0, total_members: 12, penetration: 0, covered_teams: 0 }
      })
    )
    api.activity.mockResolvedValue(activityOf({ daily: [], peak_dau: 0, peak_date: null, peak_hour: null, activity_tiers: { mode: 'short', tiers: [] } }))
    await mount()
    await waitFor(() => !!$('[data-test=board-empty-hour]'))
    expect(text('[data-test=board-empty-hour]')).toBe('本周期首小时汇总生成中，汇总完成后将按小时更新。')
    expect($('[data-test=board-watermark]')).toBeNull()
    // The pill names the period's start rather than a day range that ends before it.
    expect(text('[data-test=board-window]')).toContain('11-01 起')
    expect(text('[data-test=board-window]')).not.toContain('10-31')
    expect($('[data-test=kpi-tokens]')).not.toBeNull()
  })
})

describe('运营报表 · 数据汇总完整性 (issue 198)', () => {
  it('全覆盖时提示条静默，不制造视觉噪音', async () => {
    await mount()
    await waitFor(() => !!$('[data-test=kpi-tokens]'))
    await flushPromises()
    expect(api.coverage).toHaveBeenCalled()
    expect($('[data-test=board-coverage]')).toBeNull()
    expect($('[data-test=trend-coverage-note]')).toBeNull()
  })

  it('平台管理员可展开缺口区间与调度状态，并跳转 /platform/jobs', async () => {
    api.coverage.mockResolvedValue(
      coverageOf({
        status: 'stalled',
        complete: false,
        reason: 'schedule_failed',
        days: [{ date: '2026-11-02', status: 'missing' }],
        gaps: [{ start: '2026-11-02T02:00:00Z', end: '2026-11-02T05:00:00Z', hours: 3, missing_hours: 2, partial_hours: 1 }],
        schedules: [
          {
            id: 'usage.rollup.hourly',
            enabled: true,
            next_run_at: '2026-11-16T11:00:00+08:00',
            last_status: 'failed',
            last_started_at: null,
            last_completed_window: null,
            consecutive_failures: 2,
            last_error: 'upstream timeout'
          }
        ],
        next_run_at: '2026-11-16T11:00:00+08:00'
      })
    )
    await mount()
    await waitFor(() => !!$('[data-test=board-coverage]'))
    expect(text('[data-test=board-coverage-message]')).toContain('汇总出现延迟')
    expect(text('[data-test=board-coverage-days]')).toContain('1 天受影响')
    const toggle = $('[data-test=board-coverage-toggle]')
    expect(toggle).not.toBeNull()
    click(toggle)
    await waitFor(() => !!$('[data-test=board-coverage-details]'))
    expect(text('[data-test=board-coverage-gap]')).toContain('11-02 10:00')
    expect(text('[data-test=board-coverage-gap]')).toContain('缺失 2 小时')
    expect(text('[data-test=board-coverage-error]')).toContain('upstream timeout')
    expect($('[data-test=board-coverage-jobs]')!.getAttribute('href')).toContain('/platform/jobs')
    // The trend names the day and draws a dashed placeholder instead of a zero bar.
    expect(text('[data-test=trend-coverage-note]')).toContain('11-02（未汇总）')
    expect(document.querySelectorAll('[data-test=chart-bar-missing]').length).toBe(1)
  })

  it('团队管理员只看到业务提示：没有展开按钮、调度 ID 或运维入口', async () => {
    api.coverage.mockResolvedValue(coverageOf({ status: 'catching_up', complete: false, days: [{ date: '2026-11-02', status: 'partial' }] }))
    await mountView(BusinessBoardView, '/business-board', 'alice@gatex.dev', 0, '/business-board')
    await waitFor(() => !!$('[data-test=board-coverage]'))
    expect(text('[data-test=board-coverage-message]')).toContain('正在补跑汇总')
    expect($('[data-test=board-coverage-toggle]')).toBeNull()
    expect($('[data-test=board-coverage-jobs]')).toBeNull()
    expect(document.body.textContent).not.toContain('usage.rollup.hourly')
  })
})
