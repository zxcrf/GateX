/**
 * 多维运营透视 (#168): the 6-dim tree read one level at a time. What a preset / the chips / the sort / the column view
 * ask of the server, the two-row grouped header, the labels (real names, masked key), the three slicers of issue 200 (the
 * models / task categories / days panels, which reach every level), the in-level paging (offset = rows loaded), a level
 * failing alone, and the server-side export.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type { BusinessPivotDim, BusinessPivotItem, BusinessPivotResult, BusinessPivotTotals, BusinessWindow } from '@/api/businessBoard'
import { useToast } from '@/components/base'
import { $, $$, cleanup, mountReal } from '@/components/base/__tests__/real'
import BoardPivotTree from '../parts/BoardPivotTree.vue'

const api = vi.hoisted(() => ({ getBusinessPivot: vi.fn(), getBusinessPivotExport: vi.fn() }))
vi.mock('@/api/businessBoard', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  getBusinessPivot: api.getBusinessPivot,
  getBusinessPivotExport: api.getBusinessPivotExport
}))

const files = vi.hoisted(() => ({ downloadBlob: vi.fn() }))
vi.mock('@/utils/exportFile', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  downloadBlob: files.downloadBlob
}))

const WINDOW: BusinessWindow = {
  period: 'month',
  start: '2026-12-01T00:00:00+08:00',
  end: '2027-01-01T00:00:00+08:00',
  effective_end: '2026-12-29T10:00:00+08:00',
  prev_start: '2026-11-01T00:00:00+08:00',
  prev_end: '2026-12-01T00:00:00+08:00',
  prev_effective_end: '2026-11-29T10:00:00+08:00',
  is_partial: true,
  elapsed_days: 29
}

const SIX: BusinessPivotDim[] = ['day', 'dept', 'user', 'api_key', 'model', 'task_category']
const PARAMS = { period: 'month' as const, date: '2026-12-29' }
const SCOPE = { platform: true as const }
const NO_SLICER = { models: [] as string[], taskCategories: [] as string[], days: [] as string[], deptIds: [] as string[], userIds: [] as string[], apiKeyIds: [] as string[] }
const BASE_PROPS = { window: PARAMS, scope: SCOPE, slicers: NO_SLICER, facets: null, dayOptions: [] as string[], costVisible: true }
const FACETS = {
  models: ['gpt-5', 'claude-sonnet'],
  task_categories: ['writing', 'unknown'],
  depts: [
    { value: '3', label: '研发中心', sub: 'RD' },
    { value: 'self', label: '直属成员', sub: '' }
  ],
  users: [{ value: '1002', label: '张伟', sub: 'zhangwei@gatex.dev' }],
  api_keys: [
    { value: '7001', label: 'claude-code-prod', sub: 'sk-***9f2a' },
    { value: 'none', label: '未归属 Key', sub: '' }
  ]
}

const totals = (over: Partial<BusinessPivotTotals> = {}): BusinessPivotTotals => ({
  requests: 1000,
  prompt_tokens: 5_000_000,
  output_tokens: 1_000_000,
  total_tokens: 6_000_000,
  new_input_tokens: 3_000_000,
  context_reuse_tokens: 2_000_000,
  cost: 12.5,
  context_reuse_rate: 0.4,
  active_users: 7,
  isl: 5000,
  osl: 1000,
  ttft_ms: 420,
  ttft_samples: 900,
  output_tps: 88.2,
  cost_per_million_tokens: 2.1,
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
  prompt_tokens: 0,
  output_tokens: 0,
  total_tokens: 0,
  input_tokens: 0,
  cache_creation_tokens: 0,
  cache_read_tokens: 0,
  cost: 0,
  token_share: 0,
  context_reuse_rate: null,
  active_users: 0,
  isl: null,
  osl: null,
  ttft_ms: null,
  ttft_samples: 0,
  output_tps: null,
  cost_per_million_tokens: null,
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
  task_category: '',
  date: '',
  ...over
})

const result = (over: Partial<BusinessPivotResult> = {}): BusinessPivotResult => ({
  window: WINDOW,
  timezone: 'Asia/Shanghai',
  dims: SIX,
  level: 0,
  dim: 'day',
  totals: totals(),
  total_rows: over.items?.length ?? 0,
  offset: 0,
  truncated: false,
  has_more: false,
  items: [],
  ...over
})

const DAY = item({ key: '2026-12-29', dim: 'day', date: '2026-12-29', label: '2026-12-29', has_children: true, filter: { day: '2026-12-29' }, requests: 120, prompt_tokens: 1_200_000, output_tokens: 400_000, total_tokens: 1_600_000, token_share: 0.6, context_reuse_rate: 0.5, active_users: 12, cost: 16.42, isl: 6000, osl: 3000, ttft_ms: 761, output_tps: 58.4 })
const DAY_OLD = item({ key: '2026-12-28', dim: 'day', date: '2026-12-28', label: '2026-12-28', has_children: true, filter: { day: '2026-12-28' }, requests: 80, total_tokens: 800_000, token_share: 0.4 })
const DEPT = item({ key: '3', dim: 'dept', label: '研发中心', sub_label: 'RD', has_children: true, filter: { day: '2026-12-29', dept_id: '3' }, requests: 120, total_tokens: 1_600_000 })
const DEPT_B = item({ key: '4', dim: 'dept', label: '数据智能部', sub_label: 'DAT', has_children: true, filter: { day: '2026-12-29', dept_id: '4' }, requests: 30, total_tokens: 300_000 })
const USER = item({ key: '1002', dim: 'user', label: '张伟', sub_label: 'zhangwei@gatex.dev', display_name: '张伟', email: 'zhangwei@gatex.dev', native_user_id: 1002, filter: { user_id: '1002' }, requests: 120, total_tokens: 1_600_000 })
const KEY = item({ key: '7001', dim: 'api_key', key_id: 7001, key_name: 'claude-code-prod', app_name: 'claude-code', masked_key: 'sk-***9f2a', owner_name: '张伟', label: 'claude-code-prod', requests: 120, total_tokens: 1_600_000, filter: { api_key_id: '7001' } })

type Query = {
  dims: BusinessPivotDim[]
  level: number
  filter?: Record<string, string>
  sort_by?: string
  sort_order?: string
  limit?: number
  offset?: number
  q?: string
  models?: string[]
  task_categories?: string[]
  days?: string[]
  dept_ids?: string[]
  user_ids?: string[]
  api_key_ids?: string[]
}

const calls = (): Query[] => api.getBusinessPivot.mock.calls.map((c) => c[2] as Query)
const first = (): Query => calls()[0]
const last = (): Query => calls()[calls().length - 1]
/** 自动展开会让最后一次读取落在子层，树根的读取要单独取。 */
const lastRoot = (): Query => calls().filter((c) => c.level === 0).at(-1)!

/** 一次层读取的回答；level 决定用哪一份。 */
const answers = (byLevel: Record<number, BusinessPivotResult | (() => BusinessPivotResult)>) =>
  api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: Query) => {
    const a = byLevel[q.level]
    return typeof a === 'function' ? a() : (a ?? result({ level: q.level, dim: q.dims[q.level], items: [] }))
  })

/** 默认：日根两层，首行自动展开成部门，部门层无子行。 */
const mountTree = (over: Record<string, unknown> = {}) =>
  mountReal(BoardPivotTree, { props: { ...BASE_PROPS, ...over } })

const text = (sel: string): string => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const button = (root: string, label: string): HTMLElement => {
  const btn = $$(`[data-test=${root}] button`).find((b) => b.textContent!.trim() === label)
  if (!btn) throw new Error(`${label} not found`)
  return btn as HTMLElement
}
const heads = (): string[] =>
  $$('[data-test=pivot-table] thead tr:nth-child(2) th').map((th) => {
    const sub = th.querySelector('span.block')?.textContent?.trim() ?? ''
    const main = (th.querySelector('button') ?? th.querySelector('span:not(.block)'))?.textContent?.trim() ?? ''
    return sub ? `${main} ${sub}` : main
  })
const cells = (i: number): string[] => $$('[data-test=pivot-row]')[i] ? Array.from($$('[data-test=pivot-row]')[i].querySelectorAll('[data-test=pivot-cell]')).map((td) => td.textContent!.trim()) : []
/** A slicer's trigger, by the label it shows (模型 / 业务分类 / 日期). */
const slicerTrigger = (label: string): HTMLElement => {
  const el = $$('[data-test=pivot-slicer-trigger]').find((b) => b.getAttribute('data-slicer') === label)
  if (!el) throw new Error(`slicer ${label} not found`)
  return el
}
/** One checkbox of the open panel. */
const slicerOption = (value: string): HTMLInputElement => {
  const el = $(`[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option][data-value="${value}"]`)
  if (!el) throw new Error(`option ${value} not found`)
  return el as HTMLInputElement
}

beforeEach(() => {
  vi.clearAllMocks()
  useToast().clear()
  answers({ 0: () => result({ items: [DAY, DAY_OLD] }), 1: () => result({ level: 1, dim: 'dept', items: [DEPT] }) })
})
afterEach(() => cleanup())

describe('多维运营透视 · 维度与预设', () => {
  it('默认 6 维从第 0 层读起，日在前按最新倒序，一页 50 行', async () => {
    mountTree()
    await flushPromises()
    expect(first()).toMatchObject({ dims: SIX, level: 0, filter: undefined, sort_by: 'label', sort_order: 'desc', limit: 50, offset: undefined, q: undefined })
    expect($$('[data-test=pivot-dim-chip]').map((c) => c.getAttribute('data-dim'))).toEqual(SIX)
    // 6 维已满：没有可加的维度，只留提示
    expect($$('[data-test=pivot-add-dim]').length).toBe(0)
    expect(text('[data-test=pivot-add-hint]')).toBe('最多 6 层，至少 1 层')
  })

  it('六个预设各自发自己的层级，首维不是日时默认按总 Token 倒序', async () => {
    mountTree()
    await flushPromises()
    button('pivot-presets', '按部门').click()
    await flushPromises()
    expect(lastRoot()).toMatchObject({ dims: ['dept', 'user', 'model', 'task_category'], level: 0, sort_by: 'total_tokens', sort_order: 'desc' })

    button('pivot-presets', '按 API Key').click()
    await flushPromises()
    expect(lastRoot().dims).toEqual(['api_key', 'model', 'task_category'])

    button('pivot-presets', '按用户').click()
    await flushPromises()
    expect(lastRoot().dims).toEqual(['user', 'model', 'task_category'])

    button('pivot-presets', '按模型').click()
    await flushPromises()
    expect(lastRoot().dims).toEqual(['model', 'task_category', 'dept'])

    button('pivot-presets', '按业务分类').click()
    await flushPromises()
    expect(lastRoot().dims).toEqual(['task_category', 'model', 'dept'])
  })

  it('← → 调序、移除到 1 层、再加回维度；首尾与只剩 1 层时按钮禁用', async () => {
    mountTree()
    await flushPromises()
    const chips = () => $$('[data-test=pivot-dim-chip]')
    expect((chips()[0].querySelector('[data-test=pivot-dim-left]') as HTMLButtonElement).disabled).toBe(true)
    expect((chips()[5].querySelector('[data-test=pivot-dim-right]') as HTMLButtonElement).disabled).toBe(true)

    ;(chips()[0].querySelector('[data-test=pivot-dim-right]') as HTMLElement).click()
    await flushPromises()
    expect(lastRoot().dims).toEqual(['dept', 'day', 'user', 'api_key', 'model', 'task_category'])
    expect($$('[data-test=pivot-dim-chip]').map((c) => c.getAttribute('data-dim'))[0]).toBe('dept')

    for (let i = 5; i > 0; i--) {
      $$('[data-test=pivot-dim-chip]')[i].querySelector<HTMLElement>('[data-test=pivot-dim-remove]')!.click()
      await flushPromises()
    }
    expect($$('[data-test=pivot-dim-chip]').length).toBe(1)
    expect(($('[data-test=pivot-dim-remove]') as HTMLButtonElement).disabled).toBe(true)

    // 只剩一层时可以重新加回，但最多回到 6 层
    expect($$('[data-test=pivot-add-dim]').length).toBe(5)
    ;$$('[data-test=pivot-add-dim]')
      .filter((b) => b.getAttribute('data-dim') === 'model')
      .forEach((b) => (b as HTMLElement).click())
    await flushPromises()
    expect(lastRoot().dims).toEqual(['dept', 'model'])
    expect($$('[data-test=pivot-add-dim]').length).toBe(4)
  })
})

describe('多维运营透视 · 列视图与表头', () => {
  it('默认全部指标：三组表头带 colspan，行单元格取各自口径', async () => {
    mountTree()
    await flushPromises()
    expect($('[data-test=pivot-group-usage]')).not.toBeNull()
    expect($('[data-test=pivot-group-shape]')).not.toBeNull()
    expect($('[data-test=pivot-group-qoe]')).not.toBeNull()
    expect($('[data-test=pivot-group-usage]')!.getAttribute('colspan')).toBe('8')
    expect($('[data-test=pivot-group-shape]')!.getAttribute('colspan')).toBe('2')
    expect($('[data-test=pivot-group-qoe]')!.getAttribute('colspan')).toBe('2')
    expect(heads()).toEqual(['调用次数', '输入 Token', '输出 Token', '总 Token', '占比', '输入复用率', '活跃人数', '费用', '平均输入 ISL tok/req', '平均输出 OSL tok/req', '延迟 TTFT', '输出吞吐'])
    expect(cells(0).slice(0, 4)).toEqual(['120', '1.2M', '400K', '1.6M'])
    expect(cells(0)[4]).toBe('60.0%')
    expect(cells(0)[7]).toBe('¥16.42')
    expect(cells(0)[10]).toBe('761 ms')
    expect(cells(0)[11]).toBe('58.4 tok/s')
  })

  it('用量与成本只留用量组，体验与形态是调用次数 + 请求形态 + 体验', async () => {
    mountTree()
    await flushPromises()
    button('pivot-colsets', '用量与成本').click()
    await flushPromises()
    expect($('[data-test=pivot-group-shape]')).toBeNull()
    expect($('[data-test=pivot-group-qoe]')).toBeNull()
    expect(cells(0).length).toBe(8)

    button('pivot-colsets', '体验与形态').click()
    await flushPromises()
    expect($('[data-test=pivot-group-usage]')!.getAttribute('colspan')).toBe('1')
    expect(heads()).toEqual(['调用次数', '平均输入 ISL tok/req', '平均输出 OSL tok/req', '延迟 TTFT', '输出吞吐'])
    expect(cells(0)).toEqual(['120', '6K', '3K', '761 ms', '58.4 tok/s'])
  })

  it('延迟按数值上色：<1s 成功、<1.5s 警告、其余危险，只走色 class', async () => {
    answers({
      0: () => result({ items: [{ ...DAY, has_children: false }] }),
      1: () => result({ level: 1, dim: 'dept', items: [{ ...DEPT, ttft_ms: 1200, has_children: false }] })
    })
    mountTree()
    await flushPromises()
    answers({
      0: () =>
        result({
          items: [
            { ...DAY, key: 'a', has_children: false, ttft_ms: 420 },
            { ...DAY, key: 'b', has_children: false, ttft_ms: 1200 },
            { ...DAY, key: 'c', has_children: false, ttft_ms: 2100 }
          ]
        })
    })
    ;($$('[data-test=pivot-sort-total_tokens]')[0] as HTMLElement).click()
    await flushPromises()
    const tones = $$('[data-test=pivot-row]').map((tr) => tr.querySelector('[data-col=ttft]')!.className)
    expect(tones[0]).toContain('text-success-600')
    expect(tones[1]).toContain('text-warning-600')
    expect(tones[2]).toContain('text-danger-600')
    expect(tones.every((c) => !/#|rgb/.test(c))).toBe(true)
  })

  it('排序按钮按下即降序，再点一次升序；占比列不可排序', async () => {
    mountTree()
    await flushPromises()
    ;($$('[data-test=pivot-sort-total_tokens]')[0] as HTMLElement).click()
    await flushPromises()
    expect(lastRoot()).toMatchObject({ sort_by: 'total_tokens', sort_order: 'desc' })
    expect($('[data-test=pivot-sort-total_tokens]')!.getAttribute('aria-pressed')).toBe('true')
    ;($$('[data-test=pivot-sort-total_tokens]')[0] as HTMLElement).click()
    await flushPromises()
    expect(lastRoot()).toMatchObject({ sort_by: 'total_tokens', sort_order: 'asc' })
    expect($$('[data-test=pivot-sort-label]').length).toBe(1)
    expect($('[data-test=pivot-col-share]')).not.toBeNull()
    expect($('[data-test=pivot-sort-share]')).toBeNull()
  })
})

describe('多维运营透视 · 行的标签', () => {
  it('日显示日期；部门兜底读「历史兜底」；用户实名 + 邮箱；Key 显示掩码与负责人', async () => {
    answers({
      0: () => result({ items: [DAY] }),
      1: () => result({ level: 1, dim: 'dept', items: [{ ...DEPT, is_fallback: true, label: '', has_children: false }] })
    })
    mountTree()
    await flushPromises()
    expect(text('[data-test=pivot-row]')).toContain('2026-12-29')
    expect(text('[data-test=pivot-table]')).toContain('历史兜底')
    expect($('[data-test=pivot-node-tag]')).not.toBeNull()

    cleanup()
    answers({ 0: () => result({ items: [{ ...DAY, has_children: true }] }), 1: () => result({ level: 1, dim: 'user', items: [USER] }) })
    mountTree()
    await flushPromises()
    expect(text('[data-test=pivot-table]')).toContain('张伟')
    expect($$('[data-test=pivot-sub]').map((s) => s.textContent!.trim())).toContain('zhangwei@gatex.dev')

    cleanup()
    answers({ 0: () => result({ items: [{ ...DAY, has_children: true }] }), 1: () => result({ level: 1, dim: 'api_key', items: [KEY] }) })
    mountTree()
    await flushPromises()
    const keyRow = text('[data-test=pivot-table]')
    expect(keyRow).toContain('claude-code-prod')
    expect(keyRow).toContain('sk-***9f2a')
    expect(keyRow).toContain('张伟')
    // 兜底标签与 Key 无关
    expect($$('[data-test=pivot-node-tag]').length).toBe(0)
  })

  it('业务分类按 macro 读中文，未识别 / 未打标分开，未知 key 原样显示', async () => {
    const task = (key: string) => item({ key, dim: 'task_category', task_category: key, label: key, requests: 10 })
    answers({ 0: () => result({ dims: ['task_category', 'model'], dim: 'task_category', items: [task('unknown'), task('unlabelled'), task('writing'), task('zzz')] }) })
    mountTree()
    await flushPromises()
    button('pivot-presets', '按业务分类').click()
    await flushPromises()
    const labels = $$('[data-test=pivot-row]').map((tr) => tr.querySelector('td span.font-medium')?.textContent?.trim())
    expect(labels).toEqual(['未识别', '未打标', '写作', 'zzz'])
  })
})

describe('多维运营透视 · 六个筛选器 (issue 200 / 201)', () => {
  it('模型筛选在每一层都带上（根层与子层），且不改动层级', async () => {
    answers({ 0: () => result({ items: [DAY] }), 1: () => result({ level: 1, dim: 'dept', items: [DEPT] }) })
    mountTree({ slicers: { ...NO_SLICER, models: ['gpt-5'] } })
    await flushPromises()
    expect(first()).toMatchObject({ dims: SIX, level: 0, models: ['gpt-5'], task_categories: [], days: [] })
    expect($$('[data-test=pivot-dim-chip]').map((c) => c.getAttribute('data-dim'))).toEqual(SIX)
    // 子层同样带着同一组筛选（不是只放在父层的 filter 里）
    expect(calls()[1]).toMatchObject({ level: 1, filter: { day: '2026-12-29' }, models: ['gpt-5'] })
  })

  it('面板勾选后发出下一组选择，未选中时面板里的「清除」禁用', async () => {
    const wrapper = mountReal(BoardPivotTree, { props: { ...BASE_PROPS, facets: FACETS, dayOptions: ['2026-12-29', '2026-12-28'] } })
    await flushPromises()
    slicerTrigger('模型').click()
    await flushPromises()
    // 选项来自 facets
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').map((i) => i.getAttribute('data-value'))).toEqual(['gpt-5', 'claude-sonnet'])
    expect(($('[data-test=pivot-slicer-reset]') as HTMLButtonElement).disabled).toBe(true)
    slicerOption('gpt-5').click()
    await flushPromises()
    expect(wrapper.emitted('slicers')!.at(-1)![0]).toEqual({ models: ['gpt-5'], taskCategories: [], days: [], deptIds: [], userIds: [], apiKeyIds: [] })
  })

  it('部门筛选 (issue 201)：勾选后面板发出 deptIds，读取与子层都带上 dept_ids', async () => {
    const wrapper = mountReal(BoardPivotTree, { props: { ...BASE_PROPS, facets: FACETS } })
    await flushPromises()
    slicerTrigger('部门').click()
    await flushPromises()
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').map((i) => i.getAttribute('data-value'))).toEqual(['3', 'self'])
    // 副行（团队编码）画在名字之下，两者都在同一个选项里
    const firstLabel = $$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]')[0].closest('label')!
    expect(firstLabel.textContent).toContain('研发中心')
    expect(firstLabel.textContent).toContain('RD')
    // 选项不多时不塞搜索框
    expect($('[data-test=pivot-slicer-filter]')).toBeNull()
    slicerOption('self').click()
    await flushPromises()
    expect(wrapper.emitted('slicers')!.at(-1)![0]).toMatchObject({ deptIds: ['self'], userIds: [], apiKeyIds: [] })
    cleanup()

    // 页面把它写回地址后再读：根层带着三个身份筛选（空的也不落到参数里）
    mountTree({ slicers: { ...NO_SLICER, deptIds: ['self'] }, facets: FACETS })
    await flushPromises()
    expect(lastRoot()).toMatchObject({ level: 0, dept_ids: ['self'], user_ids: [], api_key_ids: [] })
    expect(calls()[calls().length - 1]).toMatchObject({ level: 1, dept_ids: ['self'] })
  })

  it('选项多过 8 个才有面板内搜索：只过滤列出的选项，不改筛选、也不发事件', async () => {
    const models = Array.from({ length: 10 }, (_, i) => `model-${i}`)
    const wrapper = mountReal(BoardPivotTree, { props: { ...BASE_PROPS, facets: { ...FACETS, models } } })
    await flushPromises()
    slicerTrigger('模型').click()
    await flushPromises()
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').length).toBe(10)
    const box = $('[data-test=pivot-slicer-filter]') as HTMLInputElement
    expect(box).not.toBeNull()
    box.value = 'MODEL-1'
    box.dispatchEvent(new Event('input'))
    await flushPromises()
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').map((i) => i.getAttribute('data-value'))).toEqual(['model-1'])
    expect(wrapper.emitted('slicers')).toBeUndefined()
  })

  it('同一组 slicer 只留一个面板：连续点开两个，DOM 里也只有 1 个', async () => {
    mountTree({ facets: FACETS })
    await flushPromises()
    slicerTrigger('模型').click()
    await flushPromises()
    slicerTrigger('部门').click()
    await flushPromises()
    expect(document.querySelectorAll('[data-test=pivot-slicer-panel]').length).toBe(1)
  })

  it('面板搜索也匹配副行：邮箱 / 掩码 Key / 部门编码 (issue 201)', async () => {
    const users = Array.from({ length: 10 }, (_, i) => ({ value: String(i + 1), label: `成员${i}`, sub: `user-${i}@x.co` }))
    mountTree({ facets: { ...FACETS, users } })
    await flushPromises()
    slicerTrigger('用户').click()
    await flushPromises()
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').length).toBe(10)
    const box = $('[data-test=pivot-slicer-filter]') as HTMLInputElement
    box.value = 'user-3@x.co'
    box.dispatchEvent(new Event('input'))
    await flushPromises()
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').map((i) => i.getAttribute('data-value'))).toEqual(['4'])
  })

  it('业务分类的选项读 tasktag 的中文 macro，日期按页面给的顺序列出', async () => {
    mountTree({ facets: FACETS, dayOptions: ['2026-12-29', '2026-12-28'] })
    await flushPromises()
    slicerTrigger('业务分类').click()
    await flushPromises()
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').map((i) => i.closest('label')!.textContent!.trim())).toEqual(['写作', '未识别'])

    cleanup()
    mountTree({ dayOptions: ['2026-12-29', '2026-12-28'] })
    await flushPromises()
    slicerTrigger('日期').click()
    await flushPromises()
    expect($$('[data-test=pivot-slicer-panel] [data-test=pivot-slicer-option]').map((i) => i.getAttribute('data-value'))).toEqual(['2026-12-29', '2026-12-28'])
  })

  it('早先的「趋势图联动 day」已经删除：没有 day 时根层仍是第 0 层、维度原样，且「日」可以删到只剩一层', async () => {
    mountTree()
    await flushPromises()
    expect(first()).toMatchObject({ dims: SIX, level: 0, filter: undefined })
    expect($('[data-test=pivot-drill]')).toBeNull()
    for (let i = 5; i > 0; i--) {
      $$('[data-test=pivot-dim-chip]')[i].querySelector<HTMLElement>('[data-test=pivot-dim-remove]')!.click()
      await flushPromises()
    }
    expect($$('[data-test=pivot-dim-chip]').map((c) => c.getAttribute('data-dim'))).toEqual(['day'])
    expect(($('[data-test=pivot-dim-remove]') as HTMLButtonElement).disabled).toBe(true)
    expect(lastRoot()).toMatchObject({ dims: ['day'], level: 0 })
  })

  it('工具栏的「清除筛选」把三项一起清空，没有筛选时不出现', async () => {
    const wrapper = mountReal(BoardPivotTree, {
      props: { ...BASE_PROPS, slicers: { ...NO_SLICER, models: ['gpt-5', 'claude-sonnet'], taskCategories: ['writing'], days: ['2026-12-29'] }, facets: FACETS, dayOptions: ['2026-12-29'] }
    })
    await flushPromises()
    // 每个触发器自带选中计数
    expect(slicerTrigger('模型').textContent).toContain('· 2')
    expect(slicerTrigger('业务分类').textContent).toContain('· 1')
    expect(slicerTrigger('日期').textContent).toContain('· 1')
    ;($('[data-test=pivot-slicer-clear]') as HTMLElement).click()
    await flushPromises()
    expect(wrapper.emitted('slicers')!.at(-1)![0]).toEqual({ models: [], taskCategories: [], days: [], deptIds: [], userIds: [], apiKeyIds: [] })
    cleanup()
    mountTree()
    await flushPromises()
    expect($('[data-test=pivot-slicer-clear]')).toBeNull()
  })

  it('子层沿用节点自带的 filter，不再重复拼接', async () => {
    answers({ 0: () => result({ items: [DAY] }), 1: () => result({ level: 1, dim: 'dept', items: [DEPT] }), 2: () => result({ level: 2, dim: 'user', items: [USER] }) })
    mountTree({ slicers: { ...NO_SLICER, models: ['gpt-5'] } })
    await flushPromises()
    // 展开根行下那一层，读第 2 层
    const toggles = $$('[data-test=pivot-toggle]')
    toggles[toggles.length - 1].click()
    await flushPromises()
    expect(last()).toMatchObject({ level: 2, filter: { day: '2026-12-29', dept_id: '3' }, dims: SIX, models: ['gpt-5'] })
  })
})

describe('多维运营透视 · 展开与空窗口', () => {
  it('日在前时最新一行自动展开一次，失败的那层不牵连根行', async () => {
    mountTree()
    await flushPromises()
    expect(calls().map((c) => c.level)).toEqual([0, 1])
    expect(calls()[1].filter).toEqual({ day: '2026-12-29' })
    expect(text('[data-test=pivot-table]')).toContain('研发中心')
  })

  it('零调用时给一句说明，也不自动展开', async () => {
    answers({ 0: () => result({ totals: totals({ requests: 0, total_tokens: 0 }), items: [{ ...DEPT, dim: 'day', has_children: false }] }) })
    mountTree()
    await flushPromises()
    expect(calls().length).toBe(1)
    expect(text('[data-test=pivot-zero-note]')).toContain('暂无调用记录')
  })

  it('根层为空时给空的提示，总计行仍按同一批列出', async () => {
    answers({ 0: () => result({ items: [] }) })
    mountTree()
    await flushPromises()
    expect($('[data-test=pivot-empty]')).not.toBeNull()
    expect($('[data-test=pivot-table]')).toBeNull()
  })

  it('tfoot 的总计行用同一批列', async () => {
    mountTree()
    await flushPromises()
    expect($$('[data-test=pivot-total] td').map((td) => td.textContent!.trim())).toEqual(['总计', '1,000', '5M', '1M', '6M', '—', '40.0%', '7', '¥12.50', '5K', '1K', '420 ms', '88.2 tok/s'])
  })
})

describe('多维运营透视 · 层内分页', () => {
  it('根层的「加载更多」按已加载行数作 offset，追加不丢失已展开的子层，has_more 为假后消失', async () => {
    let page = 0
    answers({
      0: () => {
        page++
        return page === 1
          ? result({ items: [DAY, DAY_OLD], has_more: true, total_rows: 3 })
          : result({ items: [item({ key: '2026-12-27', dim: 'day', date: '2026-12-27', label: '2026-12-27' })], total_rows: 3 })
      },
      1: () => result({ level: 1, dim: 'dept', items: [{ ...DEPT, has_children: false }] })
    })
    mountTree()
    await flushPromises()
    expect(text('[data-test=pivot-load-more]')).toBe('加载更多（已显示 2 / 共 3 项）')

    ;($('[data-test=pivot-load-more]') as HTMLElement).click()
    await flushPromises()
    expect(last()).toMatchObject({ level: 0, offset: 2, limit: 50 })
    // 已展开子的日仍在，新的一页接在后面
    expect($$('[data-test=pivot-row]').length).toBe(4)
    expect(text('[data-test=pivot-table]')).toContain('2026-12-27')
    expect(text('[data-test=pivot-table]')).toContain('研发中心')
    expect($('[data-test=pivot-load-more]')).toBeNull()
  })

  it('子层的「加载更多」跟在它最后一行之后，offset 为该层已加载行数', async () => {
    answers({
      0: () => result({ items: [{ ...DAY, has_children: true }] }),
      1: (() => {
        let page = 0
        return () => {
          page++
          return page === 1
            ? result({ level: 1, dim: 'dept', items: [DEPT], has_more: true, total_rows: 2 })
            : result({ level: 1, dim: 'dept', items: [DEPT_B], total_rows: 2 })
        }
      })()
    })
    mountTree()
    await flushPromises()
    expect(text('[data-test=pivot-load-more]')).toBe('加载更多（已显示 1 / 共 2 项）')
    ;($('[data-test=pivot-load-more]') as HTMLElement).click()
    await flushPromises()
    expect(last()).toMatchObject({ level: 1, offset: 1, limit: 50, filter: { day: '2026-12-29' } })
    expect(text('[data-test=pivot-table]')).toContain('数据智能部')
    expect($('[data-test=pivot-load-more]')).toBeNull()
  })

  it('层级变化后重新从 offset 0 读整棵树', async () => {
    answers({ 0: () => result({ items: [DAY], has_more: true, total_rows: 90 }), 1: () => result({ level: 1, dim: 'dept', items: [{ ...DEPT, has_children: false }] }) })
    mountTree()
    await flushPromises()
    expect($('[data-test=pivot-load-more]')).not.toBeNull()
    ;($$('[data-test=pivot-dim-remove]')[5] as HTMLElement).click()
    await flushPromises()
    expect(lastRoot()).toMatchObject({ dims: ['day', 'dept', 'user', 'api_key', 'model'], level: 0, offset: undefined })
  })

  it('has_more 为真时不再显示「本层展示前 N / 共 M」，只在 truncated 且无下一页时提示截断', async () => {
    answers({ 0: () => result({ items: [DAY, DAY_OLD], has_more: true, total_rows: 3, truncated: true }) })
    mountTree()
    await flushPromises()
    expect($('[data-test=pivot-load-more]')).not.toBeNull()
    expect($('[data-test=pivot-truncated]')).toBeNull()
    cleanup()

    answers({ 0: () => result({ items: [DAY, DAY_OLD], has_more: false, total_rows: 2, truncated: true }) })
    mountTree()
    await flushPromises()
    expect($('[data-test=pivot-load-more]')).toBeNull()
    expect(text('[data-test=pivot-truncated]')).toContain('共 2')
  })

  it('搜索 300ms 去抖后带上 q，并从头读', async () => {
    mountTree()
    await flushPromises()
    const input = $('[data-test=pivot-search] input') as HTMLInputElement
    input.value = 'claude'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    expect(lastRoot().q).toBeUndefined()
    await new Promise((r) => setTimeout(r, 350))
    await flushPromises()
    expect(lastRoot()).toMatchObject({ q: 'claude', level: 0, offset: undefined })
  })
})

describe('多维运营透视 · 某层失败与零计费', () => {
  it('某层失败只在该节点提示，重试只重读这一层', async () => {
    let failed = false
    api.getBusinessPivot.mockImplementation(async (_w: unknown, _s: unknown, q: Query) => {
      if (q.level === 0) return result({ items: [{ ...DAY, has_children: true }] })
      if (!failed) {
        failed = true
        throw { status: 503, reason: 'GATEX_USAGE_QUERY_TIMEOUT' }
      }
      return result({ level: 1, dim: 'dept', items: [DEPT] })
    })
    mountTree()
    await flushPromises()
    expect(text('[data-test=pivot-node-error]')).toContain('查询超时')
    expect($('[data-test=pivot-error]')).toBeNull()
    const reads = calls().length
    ;($('[data-test=pivot-node-retry]') as HTMLElement).click()
    await flushPromises()
    expect(calls().length).toBe(reads + 1)
    expect(last().level).toBe(1)
    expect($('[data-test=pivot-node-error]')).toBeNull()
    expect(text('[data-test=pivot-table]')).toContain('研发中心')
  })

  it('零计费时费用列不出现，有费用才出现', async () => {
    mountTree({ costVisible: false })
    await flushPromises()
    expect(heads()).not.toContain('费用')
    expect($$('[data-test=pivot-sort-cost]').length).toBe(0)

    cleanup()
    mountTree({ costVisible: true })
    await flushPromises()
    expect(heads()).toContain('费用')
  })
})

describe('多维运营透视 · 导出', () => {
  it('导出把当前层级 / 六个筛选 / 关键词交给服务端，取回的 zip 交给下载', async () => {
    const blob = new Blob(['zip'])
    api.getBusinessPivotExport.mockResolvedValue({ blob, filename: 'ops-report-platform-2026-12-01_2027-01-01.zip' })
    mountTree({ slicers: { ...NO_SLICER, models: ['gpt-5'], taskCategories: ['writing'], days: ['2026-12-29'] } })
    await flushPromises()
    ;($('[data-test=pivot-export]') as HTMLElement).click()
    await flushPromises()
    expect(api.getBusinessPivotExport).toHaveBeenCalledWith(PARAMS, SCOPE, {
      dims: SIX,
      models: ['gpt-5'],
      task_categories: ['writing'],
      days: ['2026-12-29'],
      dept_ids: [],
      user_ids: [],
      api_key_ids: [],
      q: undefined
    })
    expect(files.downloadBlob).toHaveBeenCalledWith('ops-report-platform-2026-12-01_2027-01-01.zip', blob)
  })

  it('导出同样带上关键词；没有筛选时六项是空数组（不落到参数里）', async () => {
    api.getBusinessPivotExport.mockResolvedValue({ blob: new Blob(['zip']), filename: 'a.zip' })
    mountTree()
    await flushPromises()
    const input = $('[data-test=pivot-search] input') as HTMLInputElement
    input.value = 'claude'
    input.dispatchEvent(new Event('input'))
    await new Promise((r) => setTimeout(r, 350))
    await flushPromises()
    ;($('[data-test=pivot-export]') as HTMLElement).click()
    await flushPromises()
    expect(api.getBusinessPivotExport).toHaveBeenCalledWith(PARAMS, SCOPE, {
      dims: SIX,
      models: [],
      task_categories: [],
      days: [],
      dept_ids: [],
      user_ids: [],
      api_key_ids: [],
      q: 'claude'
    })
  })

  it('导出失败给出错误提示，不下载文件', async () => {
    api.getBusinessPivotExport.mockRejectedValue({ status: 500 })
    mountTree()
    await flushPromises()
    ;($('[data-test=pivot-export]') as HTMLElement).click()
    await flushPromises()
    expect(files.downloadBlob).not.toHaveBeenCalled()
    expect(useToast().toasts.value.some((t) => t.type === 'error' && t.message === '导出失败，请稍后重试')).toBe(true)
  })
})
