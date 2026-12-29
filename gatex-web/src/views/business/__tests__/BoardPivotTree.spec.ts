/**
 * 数据透视 v2 (#162): the 5-dim multi-level tree of 业务用量看板 crossed with one column dimension. What a preset and
 * the orchestrator ask of the server (the hierarchy, 1..5 levels, no duplicate, the column axis never inside it), a node
 * read one level at a time with the parent's exact filter and the root header's `col_keys`, a level failing and retrying
 * on its own, the 脱敏 switch over user and key-owner names, the zero-billing money column, the 2D CSV and the tree one.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { BusinessPivotCell, BusinessPivotColumn, BusinessPivotItem, BusinessPivotResult, BusinessWindow } from '@/api/businessBoard'
import { $, $$, cleanup, mountReal } from '@/components/base/__tests__/real'
import BoardPivotTree from '../parts/BoardPivotTree.vue'

const api = vi.hoisted(() => ({ getBusinessPivot: vi.fn() }))
vi.mock('@/api/businessBoard', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  getBusinessPivot: api.getBusinessPivot
}))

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

const BASE_PROPS = { window: { period: 'month' as const, date: '2026-11-09' }, scope: { platform: true as const }, mask: false, q: '' }

const totals = (over: Partial<BusinessPivotResult['totals']> = {}) => ({
  requests: 100,
  total_tokens: 1000,
  new_input_tokens: 400,
  context_reuse_tokens: 500,
  output_tokens: 100,
  cost: 0,
  context_reuse_rate: 0.5,
  avg_tokens_per_request: 10,
  active_users: 2,
  ...over
})

const cell = (over: Partial<BusinessPivotCell> = {}): BusinessPivotCell => ({
  requests: 0,
  total_tokens: 0,
  cost: 0,
  context_reuse_rate: null,
  avg_tokens_per_request: null,
  active_users: 0,
  ...over
})

const column = (over: Partial<BusinessPivotColumn>): BusinessPivotColumn => ({
  key: 'k',
  label: 'k',
  sub_label: '',
  is_other: false,
  requests: 0,
  total_tokens: 0,
  cost: 0,
  context_reuse_rate: null,
  avg_tokens_per_request: null,
  active_users: 0,
  ...over
})

const item = (over: Partial<BusinessPivotItem>): BusinessPivotItem => ({
  key: 'k',
  label: '',
  sub_label: '',
  dim: 'dept',
  has_children: false,
  filter: {},
  requests: 0,
  total_tokens: 0,
  input_tokens: 0,
  cache_creation_tokens: 0,
  cache_read_tokens: 0,
  output_tokens: 0,
  cost: 0,
  token_share: 0,
  context_reuse_rate: null,
  avg_tokens_per_request: null,
  active_users: 0,
  team_id: 0,
  team_code: '',
  total_members: 0,
  penetration: null,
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
  date: '',
  ...over
})

const result = (over: Partial<BusinessPivotResult> = {}): BusinessPivotResult => ({
  window: WINDOW,
  timezone: 'Asia/Shanghai',
  dims: ['dept', 'user'],
  level: 0,
  dim: 'dept',
  totals: totals(over.totals),
  total_rows: over.items?.length ?? 1,
  truncated: false,
  items: [],
  ...over
})

const MODEL_COLS = [
  column({ key: 'gpt-4o', label: 'gpt-4o', requests: 60, total_tokens: 600 }),
  column({ key: '__other__', label: '', is_other: true, requests: 40, total_tokens: 400 })
]
const DEPT = item({ key: '3', label: '平台组', sub_label: 'platform', dim: 'dept', filter: { dept_id: '3' }, total_tokens: 800, team_id: 3 })
const DEPT_CELLS = { ...DEPT, cells: { 'gpt-4o': cell({ requests: 50, total_tokens: 600 }), __other__: cell({ requests: 20, total_tokens: 200 }) } }
const USER = item({ key: '1002', label: '张三丰', sub_label: 'zhang@gatex.dev', dim: 'user', filter: { dept_id: '3', user_id: '1002' }, display_name: '张三丰', email: 'zhang@gatex.dev', native_user_id: 1002, total_tokens: 600 })
const KEY = item({ key: '7001', label: 'alice-main', sub_label: 'sk-****abcd', dim: 'api_key', filter: { dept_id: '3', api_key_id: '7001' }, key_id: 7001, key_name: 'alice-main', masked_key: 'sk-****abcd', owner_name: 'Alice', total_tokens: 300 })

const matrixRoot = (over: Partial<BusinessPivotResult> = {}) => result({ dims: ['dept', 'user'], dim: 'dept', col_dim: 'model', columns: MODEL_COLS, items: [DEPT_CELLS], ...over })

const text = (sel: string): string => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const lastQuery = () =>
  api.getBusinessPivot.mock.calls.at(-1)![2] as {
    dims: string[]
    level: number
    filter?: Record<string, string>
    sort_by?: string
    sort_order?: string
    col_dim?: string
    col_keys?: string[]
  }

const mount = (over: Record<string, unknown> = {}) => mountReal(BoardPivotTree, { props: { ...BASE_PROPS, ...over } })
const segment = (root: string, label: string): void => {
  const btn = $$(`[data-test=${root}] button`).find((b) => b.textContent!.trim() === label)
  if (!btn) throw new Error(`${label} not found`)
  btn.click()
}

beforeEach(() => {
  vi.clearAllMocks()
  // The default: a department root with one department; the child levels answer per test.
  api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number; col_dim?: string }) =>
    q.level === 0
      ? q.col_dim
        ? matrixRoot({ items: [DEPT_CELLS] })
        : result({ items: [DEPT], dims: ['dept', 'user', 'model'] })
      : result({ items: [], level: q.level, dim: 'user', dims: ['dept', 'user'] })
  )
})
afterEach(() => cleanup())

describe('数据透视 · 快捷预设与列维度', () => {
  it('默认预设是 部门 × 模型：行 部门 → 用户、列=模型、Token 总量，读第 0 层并自动展开首个有子节点的根行', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? matrixRoot({ items: [{ ...DEPT_CELLS, has_children: true }] }) : result({ items: [], level: 1, dim: 'user', dims: ['dept', 'user'], col_dim: 'model', columns: MODEL_COLS })
    )
    mount()
    await flushPromises()
    expect(lastQuery()).toMatchObject({ dims: ['dept', 'user'], level: 1, col_dim: 'model', sort_by: 'total_tokens', sort_order: 'desc', filter: { dept_id: '3' } })
    // The child row reuses the root header's own keys.
    expect(lastQuery().col_keys).toEqual(['gpt-4o', '__other__'])
    const heads = $$('[data-test=pivot-table] thead th').map((th) => th.textContent!.trim())
    expect(heads).toEqual(['部门 / 用户', 'gpt-4o', '其他', '合计'])
  })

  it('切到 部门 × 日 是时间列，切到多指标预设清空列维度', async () => {
    mount()
    await flushPromises()
    segment('pivot-presets', '部门 × 日')
    await flushPromises()
    expect(lastQuery()).toMatchObject({ dims: ['dept', 'user'], col_dim: 'day' })
    segment('pivot-presets', '部门 → 用户 → 模型')
    await flushPromises()
    expect(lastQuery()).toMatchObject({ dims: ['dept', 'user', 'model'], col_dim: undefined })
  })
})

describe('数据透视 · 5 维编排器', () => {
  it('最多 5 层：默认已选 部门/用户、列=模型，可加 API Key 与日，清空列维度后可补模型', async () => {
    mount()
    await flushPromises()
    expect($$('[data-test=pivot-add-dim]').map((b) => b.getAttribute('data-dim'))).toEqual(['api_key', 'day'])

    $$('[data-test=pivot-add-dim]').find((b) => b.getAttribute('data-dim') === 'api_key')!.click()
    await flushPromises()
    $$('[data-test=pivot-add-dim]').find((b) => b.getAttribute('data-dim') === 'day')!.click()
    await flushPromises()
    expect(lastQuery().dims).toEqual(['dept', 'user', 'api_key', 'day'])
    // Four levels with the model axis: nothing more to add.
    expect($$('[data-test=pivot-add-dim]').length).toBe(0)

    segment('pivot-coldim', '无（多指标）')
    await flushPromises()
    $$('[data-test=pivot-add-dim]').find((b) => b.getAttribute('data-dim') === 'model')!.click()
    await flushPromises()
    expect(lastQuery().dims).toEqual(['dept', 'user', 'api_key', 'day', 'model'])
    expect($$('[data-test=pivot-dim-chip]').length).toBe(5)
    expect($('[data-test=pivot-add-hint]')).not.toBeNull()
  })

  it('水平 ← → 调序，后者禁用首尾；只剩一层时不能再移除', async () => {
    mount()
    await flushPromises()
    $$('[data-test=pivot-dim-chip]')[0].querySelector<HTMLElement>('[data-test=pivot-dim-right]')!.click()
    await flushPromises()
    expect(lastQuery().dims).toEqual(['user', 'dept'])
    expect($$('[data-test=pivot-dim-chip]')[0].querySelector<HTMLButtonElement>('[data-test=pivot-dim-left]')!.disabled).toBe(true)
    $$('[data-test=pivot-dim-chip]')[1].querySelector<HTMLElement>('[data-test=pivot-dim-left]')!.click()
    await flushPromises()
    expect(lastQuery().dims).toEqual(['dept', 'user'])
    $$('[data-test=pivot-dim-chip]')[1].querySelector<HTMLElement>('[data-test=pivot-dim-remove]')!.click()
    await flushPromises()
    expect($$('[data-test=pivot-dim-chip]').length).toBe(1)
    expect($$('[data-test=pivot-dim-chip]')[0].querySelector<HTMLButtonElement>('[data-test=pivot-dim-remove]')!.disabled).toBe(true)
  })

  it('列维度与行维度互斥：选列为部门会把它从行里拿掉，且部门不再出现在可添加维度里', async () => {
    mount()
    await flushPromises()
    segment('pivot-coldim', '部门')
    await flushPromises()
    expect(lastQuery()).toMatchObject({ dims: ['user'], col_dim: 'dept' })
    expect($$('[data-test=pivot-add-dim]').map((b) => b.getAttribute('data-dim'))).toEqual(['api_key', 'model', 'day'])
    expect($$('[data-test=pivot-dim-chip]').map((c) => c.getAttribute('data-dim'))).toEqual(['user'])
  })
})

describe('数据透视 · 2D 交叉热力矩阵', () => {
  it('特殊列按 key 渲染中文：其他 / 更早 / 历史兜底 / 直属团队名，日期列显示 MM-DD', async () => {
    const rows = [item({ key: 'gpt-4o', label: 'gpt-4o', dim: 'model', cells: {} })]
    api.getBusinessPivot.mockResolvedValue(result({ col_dim: 'day', columns: [column({ key: '__earlier__', is_other: true }), column({ key: '2026-11-03' })], items: rows }))
    mount()
    await flushPromises()
    const heads = $$('[data-test=pivot-table] thead th').map((th) => th.textContent!.trim())
    expect(heads).toEqual(['部门 / 用户', '更早', '11-03', '合计'])
    // A zero / missing cell reads as —.
    expect($$('[data-test=pivot-row] [data-test=pivot-cell]').map((td) => td.textContent!.trim())).toEqual(['—', '—'])

    cleanup()
    api.getBusinessPivot.mockResolvedValue(result({ col_dim: 'dept', columns: [column({ key: 'fallback' }), column({ key: 'self', label: '平台组' }), column({ key: '__other__', is_other: true })], items: rows }))
    mount()
    await flushPromises()
    const deptHeads = $$('[data-test=pivot-table] thead th').map((th) => th.textContent!.trim())
    expect(deptHeads).toEqual(['部门 / 用户', '历史兜底', '平台组', '其他', '合计'])
  })

  it('缺格显示 —，行合计与总计行取所选指标，热力背景只读品牌 token', async () => {
    mount()
    await flushPromises()
    const cells = $$('[data-test=pivot-row] [data-test=pivot-cell]').map((td) => td.textContent!.trim())
    expect(cells).toEqual(['600', '200'])
    expect(text('[data-test=pivot-row-total]')).toBe('800')
    const totalCells = $$('[data-test=pivot-total] td').map((td) => td.textContent!.trim())
    expect(totalCells).toEqual(['总计', '600', '400', '1K'])
    const heat = $$('[data-test=pivot-row] [data-test=pivot-cell]').map((td) => td.getAttribute('class') ?? '')
    expect(heat.every((c) => !/#|rgb/.test(c))).toBe(true)
    expect(heat.some((c) => c.includes('bg-brand-'))).toBe(true)
  })

  it('空窗口：在编部门零用量行带一句说明，也不自动展开一个没有数据可读的行', async () => {
    api.getBusinessPivot.mockResolvedValue(result({ totals: totals({ requests: 0, total_tokens: 0 }), items: [{ ...DEPT, has_children: true, total_tokens: 0 }] }))
    mount()
    await flushPromises()
    expect(api.getBusinessPivot).toHaveBeenCalledTimes(1)
    expect(text('[data-test=pivot-zero-note]')).toContain('暂无调用记录')
  })

  it('主指标切换改写排序键与单元格口径，零计费时费用指标不出现', async () => {
    mount()
    await flushPromises()
    expect($('[data-test=pivot-metric]')).not.toBeNull()
    segment('pivot-metric', '调用次数')
    await flushPromises()
    expect(lastQuery()).toMatchObject({ col_dim: 'model', sort_by: 'requests', sort_order: 'desc' })
    const cells = $$('[data-test=pivot-row] [data-test=pivot-cell]').map((td) => td.textContent!.trim())
    expect(cells).toEqual(['50', '20'])
  })

  it('零计费时费用指标不出现', async () => {
    mount({ costVisible: false })
    await flushPromises()
    const labels = $$('[data-test=pivot-metric] button').map((b) => b.textContent!.trim())
    expect(labels).not.toContain('费用')
  })

  it('横向滚动的表格：左列与右合计列冻结，列数上限提示折叠', async () => {
    api.getBusinessPivot.mockResolvedValue(matrixRoot({ cols_truncated: true, total_cols: 10, columns: MODEL_COLS }))
    mount()
    await flushPromises()
    const ths = $$('[data-test=pivot-table] thead th')
    // The two frozen columns carry the component's own sticky class (gx-table's relative needs overriding).
    expect(ths[0].className).toContain('pivot-pin-left')
    expect(ths[ths.length - 1].className).toContain('pivot-pin-right')
    expect(text('[data-test=pivot-cols-truncated]')).toContain('折叠')
  })
})

describe('数据透视 · 表头、口径与批量操作', () => {
  it('首列表头拼接全部已选行维度，并带完整层级作为 title', async () => {
    mount()
    await flushPromises()
    let th = $('[data-test=pivot-table] thead th')!
    expect(th.textContent!.trim()).toBe('部门 / 用户')
    expect(th.getAttribute('title')).toBe('部门 / 用户')
    $$('[data-test=pivot-add-dim]').find((b) => b.getAttribute('data-dim') === 'api_key')!.click()
    await flushPromises()
    th = $('[data-test=pivot-table] thead th')!
    expect(th.getAttribute('title')).toBe('部门 / 用户 / API Key')
  })

  it('日期的数据列有独立最小宽度与左右留白，相邻两天不贴在一起', async () => {
    api.getBusinessPivot.mockResolvedValue(result({ col_dim: 'day', columns: [column({ key: '2026-11-03' })], items: [item({ key: 'gpt-4o', dim: 'model', cells: { '2026-11-03': cell({ requests: 2 }) } })] }))
    mount()
    await flushPromises()
    const th = $$('[data-test=pivot-table] thead th').find((t) => t.getAttribute('data-col') === '2026-11-03')!
    const td = $('[data-test=pivot-cell]')!
    for (const el of [th, td]) {
      expect(el.className).toContain('min-w-[74px]')
      expect(el.className).toContain('!px-2.5')
    }
  })

  it('占比单元格说明它占总计还是占上级，跨层不混淆', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0
        ? result({ items: [{ ...DEPT, has_children: true, token_share: 0.4 }] })
        : result({ items: [{ ...USER, token_share: 0.6 }], level: 1, dim: 'user' })
    )
    mount()
    await flushPromises()
    // The share column belongs to the multi-metric table, not to the matrix.
    segment('pivot-presets', '部门 → 用户 → 模型')
    await flushPromises()
    const rows = $$('[data-test=pivot-table] tbody tr')
    const share = (tr: Element) => tr.children[3].getAttribute('title')
    expect(share(rows[0])).toBe('占当前范围总计 40.0%')
    expect(share(rows[1])).toBe('占上级「平台组」60.0%')
    expect(text('[data-test=pivot-col-share]')).toBe('Token 占比')
    expect(text('[data-test=pivot-table] thead')).toContain('占总计/父级')
  })

  it('「展开首层」带 title，行维度只剩一层时两个批量按钮都不出现', async () => {
    mount()
    await flushPromises()
    const btn = $('[data-test=pivot-expand-first]')!
    expect(btn.textContent!.trim()).toBe('展开首层')
    expect(btn.getAttribute('title')).toBe('展开前 10 个根行')
    $$('[data-test=pivot-dim-chip]')[1].querySelector<HTMLElement>('[data-test=pivot-dim-remove]')!.click()
    await flushPromises()
    expect($('[data-test=pivot-expand-first]')).toBeNull()
    expect($('[data-test=pivot-collapse-all]')).toBeNull()
  })
})

describe('数据透视 · 树形视觉与交互', () => {
  it('展开图标是 chevronRight 并旋转 90°，整行可点击展开，行内不再有维度噪声标签', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [{ ...DEPT, has_children: true }] }) : result({ items: [USER], level: 1, dim: 'user' })
    )
    mount()
    await flushPromises()
    // The default auto-expands the first root row: the row is open and its child is on screen.
    const row = $$('[data-test=pivot-row]')[0]
    expect(row.querySelector('svg')).not.toBeNull()
    expect(row.querySelector('[data-test=pivot-toggle]')!.getAttribute('aria-expanded')).toBe('true')
    expect(row.querySelector('[data-test=pivot-dim-tag]')).toBeNull()
    expect(text('[data-test=pivot-table]')).toContain('张三丰')

    // Clicking the row body collapses it.
    ;($$('[data-test=pivot-row]')[0] as HTMLElement).click()
    await flushPromises()
    expect($$('[data-test=pivot-row]').length).toBe(1)
  })

  it('「展开首层（前 10）」与「全部收起」批量展开 / 收起，重展开不再请求', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) => {
      if (q.level === 0) return result({ items: [{ ...DEPT, has_children: true }] })
      return result({ items: [USER], level: 1, dim: 'user' })
    })
    mount()
    await flushPromises()
    const before = api.getBusinessPivot.mock.calls.length
    $('[data-test=pivot-collapse-all]')!.click()
    await flushPromises()
    expect($$('[data-test=pivot-row]').length).toBe(1)
    $('[data-test=pivot-expand-first]')!.click()
    await flushPromises()
    expect($$('[data-test=pivot-row]').length).toBe(2)
    const afterExpand = api.getBusinessPivot.mock.calls.length
    expect(afterExpand).toBeGreaterThanOrEqual(before)
    $('[data-test=pivot-collapse-all]')!.click()
    await flushPromises()
    $('[data-test=pivot-expand-first]')!.click()
    await flushPromises()
    expect(api.getBusinessPivot.mock.calls.length).toBe(afterExpand)
  })

  it('子行的辅助信息随层级缩进，与名称对齐', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [{ ...DEPT, has_children: true }] }) : result({ items: [USER], level: 1, dim: 'user' })
    )
    mount()
    await flushPromises()
    const subs = $$('[data-test=pivot-sub]')
    expect(subs).toHaveLength(2)
    expect((subs[0] as HTMLElement).style.paddingLeft).toBe('24px')
    expect((subs[1] as HTMLElement).style.paddingLeft).toBe('42px')
  })

  it('某层失败只影响该节点，重试只重读这一层', async () => {
    let failed = false
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) => {
      if (q.level === 0) return result({ items: [{ ...DEPT, has_children: true }] })
      if (!failed) {
        failed = true
        throw { status: 503, reason: 'GATEX_USAGE_QUERY_TIMEOUT' }
      }
      return result({ items: [USER], level: 1, dim: 'user' })
    })
    mount()
    await flushPromises()
    expect(text('[data-test=pivot-node-error]')).toContain('查询超时')
    expect($('[data-test=pivot-error]')).toBeNull()

    $('[data-test=pivot-node-retry]')!.click()
    await flushPromises()
    expect($('[data-test=pivot-node-error]')).toBeNull()
    expect(text('[data-test=pivot-table]')).toContain('张三丰')
  })
})

describe('数据透视 · 姓名脱敏、零计费与导出', () => {
  it('脱敏开启时 user 节点名称与邮箱、以及 api_key 负责人都是首尾保留的脱敏', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [{ ...DEPT, has_children: true }], dims: ['dept', 'api_key'] }) : result({ items: [KEY], level: 1, dim: 'api_key' })
    )
    mount({ mask: true })
    await flushPromises()
    const board = text('[data-test=board-pivot]')
    expect(board).toContain('A***e')
    expect(board).not.toContain('Alice')
    cleanup()

    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [{ ...DEPT, has_children: true }] }) : result({ items: [USER], level: 1, dim: 'user' })
    )
    mount({ mask: true })
    await flushPromises()
    const users = text('[data-test=board-pivot]')
    expect(users).toContain('张*丰')
    expect(users).toContain('z***g@gatex.dev')
    expect(users).not.toContain('张三丰')
    expect(users).not.toContain('zhang@gatex.dev')
  })

  it('零计费时隐藏费用列，有费用才出现', async () => {
    mount({ costVisible: false })
    await flushPromises()
    segment('pivot-presets', '部门 → 用户 → 模型')
    await flushPromises()
    let heads = $$('[data-test=pivot-table] thead th').map((th) => th.textContent!.trim())
    expect(heads).not.toContain('费用')

    cleanup()
    mount({ costVisible: true })
    await flushPromises()
    segment('pivot-presets', '部门 → 用户 → 模型')
    await flushPromises()
    heads = $$('[data-test=pivot-table] thead th').map((th) => th.textContent!.trim())
    expect(heads).toContain('费用')
  })

  const exported = async (click: () => void): Promise<string> => {
    const blobs: Blob[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    click()
    await flushPromises()
    return new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(blobs[0])
    })
  }

  it('有列维度导出 2D 交叉矩阵：各列 + 行合计 + 总计行，姓名同步脱敏', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0
        ? matrixRoot({ items: [{ ...DEPT_CELLS, has_children: true }] })
        : result({ items: [{ ...USER, cells: { 'gpt-4o': cell({ requests: 5, total_tokens: 600 }) } }], level: 1, dim: 'user', col_dim: 'model', columns: MODEL_COLS })
    )
    mount({ mask: true })
    await flushPromises()
    const csv = await exported(() => $('[data-test=pivot-export]')!.click())
    expect(csv).toContain('业务用量透视 · 部门 → 用户')
    expect(csv).toContain('列 模型（Token 总量）')
    expect(csv).toContain('gpt-4o,其他,行合计')
    expect(csv).toContain('张*丰')
    expect(csv).not.toContain('张三丰')
    expect(csv).toContain('总计')
  })

  it('无列维度导出多指标树形：层级、维度与脱敏姓名', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [{ ...DEPT, has_children: true }] }) : result({ items: [USER], level: 1, dim: 'user' })
    )
    mount({ mask: true })
    await flushPromises()
    segment('pivot-presets', '部门 → 用户 → 模型')
    await flushPromises()
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    const csv = await exported(() => $('[data-test=pivot-export]')!.click())
    expect(csv).toContain('业务用量透视')
    expect(csv).toContain('部门 → 用户 → 模型')
    expect(csv).toContain('张*丰')
    expect(csv).not.toContain('张三丰')
  })
})
