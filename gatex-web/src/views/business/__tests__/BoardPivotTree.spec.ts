/**
 * 数据透视 (#154): the 5-dim multi-level tree of 业务用量看板. What a preset and the orchestrator ask of the server
 * (the hierarchy, 1..4 levels, no duplicate), a node read one level at a time with the parent's exact filter and kept
 * on the node (re-expanding never reads again), a level failing and retrying on its own, the 脱敏 switch over user and
 * key-owner names, the zero-billing money column, a column's order and the export of the loaded rows.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { BusinessPivotItem, BusinessPivotResult, BusinessWindow } from '@/api/businessBoard'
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
  dims: ['dept', 'user', 'model'],
  level: 0,
  dim: 'dept',
  totals: totals(over.totals),
  total_rows: over.items?.length ?? 1,
  truncated: false,
  items: [],
  ...over
})

const DEPT = item({ key: '3', label: '平台组', sub_label: 'platform', dim: 'dept', has_children: true, filter: { dept_id: '3' }, total_tokens: 800, team_id: 3 })
const USER = item({ key: '1002', label: '张三丰', sub_label: 'zhang@gatex.dev', dim: 'user', has_children: true, filter: { dept_id: '3', user_id: '1002' }, display_name: '张三丰', email: 'zhang@gatex.dev', native_user_id: 1002, total_tokens: 600 })
const KEY = item({ key: '7001', label: 'alice-main', sub_label: 'sk-****abcd', dim: 'api_key', filter: { dept_id: '3', api_key_id: '7001' }, key_id: 7001, key_name: 'alice-main', masked_key: 'sk-****abcd', owner_name: 'Alice', total_tokens: 300 })

const text = (sel: string): string => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const lastQuery = () => api.getBusinessPivot.mock.calls.at(-1)![2] as { dims: string[]; level: number; filter?: Record<string, string>; sort_by?: string; sort_order?: string }

const mount = (over: Record<string, unknown> = {}) => mountReal(BoardPivotTree, { props: { ...BASE_PROPS, ...over } })
const segment = (root: string, label: string): void => {
  const btn = $$(`[data-test=${root}] button`).find((b) => b.textContent!.trim() === label)
  if (!btn) throw new Error(`${label} not found`)
  btn.click()
}

beforeEach(() => {
  vi.clearAllMocks()
  // The default: a department root with one staffed department; the child levels answer per test.
  api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
    q.level === 0 ? result({ items: [DEPT], dims: ['dept', 'user', 'model'] }) : result({ items: [], level: q.level, dim: 'user', dims: ['dept', 'user', 'model'] })
  )
})
afterEach(() => cleanup())

describe('数据透视 · 快捷预设', () => {
  it('默认预设 部门 → 用户 → 模型 读第 0 层，按 Token 总量降序', async () => {
    mount()
    await flushPromises()
    expect(api.getBusinessPivot).toHaveBeenCalledTimes(1)
    expect(lastQuery()).toMatchObject({ dims: ['dept', 'user', 'model'], level: 0, sort_by: 'total_tokens', sort_order: 'desc' })
    expect(text('[data-test=pivot-row]')).toContain('平台组')
  })

  it('切换预设改写层级并重读根层', async () => {
    mount()
    await flushPromises()
    segment('pivot-presets', '模型 → 部门 → 用户')
    await flushPromises()
    expect(lastQuery().dims).toEqual(['model', 'dept', 'user'])
    expect(api.getBusinessPivot).toHaveBeenCalledTimes(2)
  })
})

describe('数据透视 · 5 维编排器', () => {
  it('从缺失的维度添加，最多 4 层且不出现在可选里；上移 / 移除都改写层级', async () => {
    mount()
    await flushPromises()
    // dept,user,model are in the hierarchy: only api_key and day can be added.
    const addable = $$('[data-test=pivot-add-dim]').map((b) => b.getAttribute('data-dim'))
    expect(addable).toEqual(['api_key', 'day'])

    $$('[data-test=pivot-add-dim]').find((b) => b.getAttribute('data-dim') === 'api_key')!.click()
    await flushPromises()
    expect(lastQuery().dims).toEqual(['dept', 'user', 'model', 'api_key'])
    // Four levels: nothing more to add.
    expect($$('[data-test=pivot-add-dim]').length).toBe(0)

    // Move the second level up: dept <-> user.
    $$('[data-test=pivot-dim-chip]')[0].querySelector<HTMLElement>('[data-test=pivot-dim-down]')!.click()
    await flushPromises()
    expect(lastQuery().dims).toEqual(['user', 'dept', 'model', 'api_key'])

    // Remove the last level (api_key).
    $$('[data-test=pivot-dim-chip]')[3].querySelector<HTMLElement>('[data-test=pivot-dim-remove]')!.click()
    await flushPromises()
    expect(lastQuery().dims).toEqual(['user', 'dept', 'model'])
  })

  it('只剩一层时不能再移除', async () => {
    mount()
    await flushPromises()
    $$('[data-test=pivot-dim-chip]')[2].querySelector<HTMLElement>('[data-test=pivot-dim-remove]')!.click()
    await flushPromises()
    $$('[data-test=pivot-dim-chip]')[1].querySelector<HTMLElement>('[data-test=pivot-dim-remove]')!.click()
    await flushPromises()
    expect($$('[data-test=pivot-dim-chip]').length).toBe(1)
    expect($$('[data-test=pivot-dim-chip]')[0].querySelector<HTMLButtonElement>('[data-test=pivot-dim-remove]')!.disabled).toBe(true)
  })
})

describe('数据透视 · 按层懒展开与缓存', () => {
  it('展开节点用父节点的 filter 读下一层；收起后再展开不再请求', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) => {
      if (q.level === 0) return result({ items: [DEPT] })
      return result({ items: [USER], level: 1, dim: 'user' })
    })
    mount()
    await flushPromises()
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    expect(api.getBusinessPivot).toHaveBeenCalledTimes(2)
    expect(lastQuery()).toMatchObject({ level: 1, filter: { dept_id: '3' } })
    expect(text('[data-test=pivot-table]')).toContain('张三丰')

    // Collapse, then expand again: the children are cached on the node.
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    expect(api.getBusinessPivot).toHaveBeenCalledTimes(2)
  })

  it('某层失败只影响该节点，重试只重读这一层', async () => {
    let failed = false
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) => {
      if (q.level === 0) return result({ items: [DEPT] })
      if (!failed) {
        failed = true
        throw { status: 503, reason: 'GATEX_USAGE_QUERY_TIMEOUT' }
      }
      return result({ items: [USER], level: 1, dim: 'user' })
    })
    mount()
    await flushPromises()
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    expect(text('[data-test=pivot-node-error]')).toContain('查询超时')
    // The root is untouched; its retry is the node's alone.
    expect($('[data-test=pivot-error]')).toBeNull()

    $('[data-test=pivot-node-retry]')!.click()
    await flushPromises()
    expect($('[data-test=pivot-node-error]')).toBeNull()
    expect(text('[data-test=pivot-table]')).toContain('张三丰')
  })
})

describe('数据透视 · 姓名脱敏与零计费', () => {
  it('脱敏开启时 user 节点名称与邮箱、以及 api_key 负责人都是首尾保留的脱敏', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [DEPT] }) : result({ items: [USER], level: 1, dim: 'user' })
    )
    mount({ mask: true })
    await flushPromises()
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    const board = text('[data-test=board-pivot]')
    expect(board).toContain('张*丰')
    expect(board).toContain('z***g@gatex.dev')
    expect(board).not.toContain('张三丰')
    expect(board).not.toContain('zhang@gatex.dev')
  })

  it('api_key 节点的负责人也随脱敏开关脱敏', async () => {
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [DEPT], dims: ['dept', 'api_key', 'day'] }) : result({ items: [KEY], level: 1, dim: 'api_key', dims: ['dept', 'api_key', 'day'] })
    )
    mount({ mask: true })
    await flushPromises()
    segment('pivot-presets', '部门 → API Key → 日')
    await flushPromises()
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    const board = text('[data-test=board-pivot]')
    expect(board).toContain('A***e')
    expect(board).not.toContain('Alice')
  })

  it('零计费时隐藏费用列，有费用才出现', async () => {
    // The page decides once from both windows and passes it down (业务用量看板 §3.8).
    mount({ costVisible: false })
    await flushPromises()
    let heads = $$('[data-test=pivot-table] thead th').map((th) => th.textContent!.trim())
    expect(heads).not.toContain('费用')

    cleanup()
    mount({ costVisible: true })
    await flushPromises()
    heads = $$('[data-test=pivot-table] thead th').map((th) => th.textContent!.trim())
    expect(heads).toContain('费用')
  })
})

describe('数据透视 · 排序与导出', () => {
  it('点击列头排序：同列再点切换升降序', async () => {
    mount()
    await flushPromises()
    $('[data-test=pivot-sort-requests]')!.click()
    await flushPromises()
    expect(lastQuery()).toMatchObject({ sort_by: 'requests', sort_order: 'desc' })
    $('[data-test=pivot-sort-requests]')!.click()
    await flushPromises()
    expect(lastQuery()).toMatchObject({ sort_by: 'requests', sort_order: 'asc' })
  })

  it('导出当前已加载的树形层级行，姓名同步脱敏', async () => {
    const blobs: Blob[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: { level: number }) =>
      q.level === 0 ? result({ items: [DEPT] }) : result({ items: [USER], level: 1, dim: 'user' })
    )
    mount({ mask: true })
    await flushPromises()
    $('[data-test=pivot-toggle]')!.click()
    await flushPromises()
    $('[data-test=pivot-export]')!.click()
    await flushPromises()
    const csv = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(blobs[0])
    })
    expect(csv).toContain('业务用量透视')
    expect(csv).toContain('部门 → 用户 → 模型')
    expect(csv).toContain('张*丰')
    expect(csv).not.toContain('张三丰')
  })
})
