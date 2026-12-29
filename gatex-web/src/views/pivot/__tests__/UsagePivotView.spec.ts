import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { setMockLatency } from '@/api/mock'
import { cleanup } from '@/components/base/__tests__/real'
import { clearMockFaults, setMockFault } from '@/api/mock'
import { setMockServerTimezone } from '@/api/mock/zone'
import type { PivotItem, UsagePivot } from '@/api/usagePivot'
import { setServerZone } from '@/utils/serverZone'
import { dayText } from '@/utils/zoned'
import { $, $$, answered, captureRequests, click, mountView, pickSegment, spyConsole, waitFor } from '@/views/team/__tests__/helpers'
import UsagePivotView from '../UsagePivotView.vue'

vi.setConfig({ testTimeout: 15000 })

/** The answers a test can put in place of the platform and the team read (the mock always bills something). */
const platformOverride = vi.hoisted(() => ({ value: null as UsagePivot | null }))
const teamOverride = vi.hoisted(() => ({ value: null as UsagePivot | null }))
vi.mock('@/api/usagePivot', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/api/usagePivot')>()
  return {
    ...real,
    getPlatformPivot: async (q: import('@/api/usagePivot').PivotQuery, signal?: AbortSignal) => platformOverride.value ?? (await real.getPlatformPivot(q, signal)),
    getTeamPivot: async (id: number, q: import('@/api/usagePivot').PivotQuery & { subtree?: boolean }, signal?: AbortSignal) => teamOverride.value ?? (await real.getTeamPivot(id, q, signal))
  }
})

/** A day's window and its before, and the zero the server writes where nothing was billed. */
const DAY_WINDOW: UsagePivot['window'] = { period: 'day', start: '2026-11-20T00:00:00Z', end: '2026-11-21T00:00:00Z', prev_start: '2026-11-19T00:00:00Z', prev_end: '2026-11-20T00:00:00Z', effective_end: '2026-11-21T00:00:00Z', prev_effective_end: '2026-11-20T00:00:00Z', is_partial: false, elapsed_days: 1 }
const ZERO_TOTALS = { requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }

/** A row of the fixture answers, its figures and its before figures to be overridden. */
const item = (over: Partial<PivotItem> = {}): PivotItem => ({
  rank: 1,
  key: 'gpt-5',
  id: 0,
  name: 'gpt-5',
  detail: '',
  deleted: false,
  requests: 10,
  input_tokens: 100,
  output_tokens: 50,
  cache_creation_tokens: 0,
  cache_read_tokens: 0,
  total_tokens: 150,
  cost: 1,
  total_input_tokens: 100,
  token_share: 1,
  request_share: 1,
  cost_share: 1,
  context_reuse_rate: 0,
  avg_tokens_per_request: 15,
  cost_per_million_tokens: 6666.67,
  delta_requests: 0,
  delta_tokens: 0,
  delta_cost: 0,
  token_contribution: 0,
  cost_contribution: 0,
  dropped: false,
  prev: { rank: 1, requests: 10, total_tokens: 150, cost: 1 },
  ...over
})

/** A whole answer around some rows. */
const answer = (items: PivotItem[], over: Partial<UsagePivot> = {}): UsagePivot => ({
  dim: 'model',
  window: DAY_WINDOW,
  items,
  total: items.length,
  page: 1,
  page_size: 20,
  sort_by: 'total_tokens',
  sort_order: 'desc',
  totals: ZERO_TOTALS,
  prev_totals: ZERO_TOTALS,
  dropped_count: 0,
  dropped_prev_totals: ZERO_TOTALS,
  filter_labels: {},
  ...over
})

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const DAY = '/pivot?period=day&date=2026-11-20'
const text = (el: Element | null | undefined) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
const names = () => $$('[data-test=pivot-table] [data-test=pivot-name]').map(text)
const rows = () => $$('[data-test=pivot-table] tbody tr.gx-tr')
const headers = () => $$('[data-test=pivot-table] thead th').map(text)
const reads = (part: string) => cap.where('GET', part)
const lastRead = (part: string) => reads(part).at(-1)!.params
/** The table card is ready and holds rows. */
const loaded = () => $('[data-test=pivot-table-card]')?.getAttribute('data-state') === 'ready' && names().length > 0
/** Every read asked for so far has been answered, and the render it caused has run. */
const settle = async () => {
  await answered()
  await flushPromises()
}
/** Do something that reads again, and wait for that read's answer. */
const act = async (fn: () => unknown) => {
  const n = cap.calls.length
  await fn()
  await waitFor(() => cap.calls.length > n)
  await settle()
}
const rowNamed = (name: string) => rows().find((r) => text(r.querySelector('[data-test=pivot-name]')) === name)
const setDate = (testId: string, value: string) => {
  const el = $(`[data-test=${testId}]`) as HTMLInputElement
  el.value = value
  el.dispatchEvent(new Event('change', { bubbles: true }))
}
const more = (row: Element) => click(row.querySelector('[data-test=pivot-row-more]'))
const menuAction = async (testId: string) => {
  await waitFor(() => $$('[role=menuitem]').length > 0)
  return $$('[role=menuitem]').find((e) => e.getAttribute('data-test') === testId)!
}

async function mount(email: string, url = DAY) {
  cap = captureRequests()
  const r = await mountView(UsagePivotView, '/pivot', email, 0, url)
  await settle()
  return r
}
/** A second mount of the page in the same test: the first page stops recording and unmounts. */
async function remount(email: string, url: string) {
  cap.stop()
  cleanup()
  return mount(email, url)
}

beforeEach(() => {
  con = spyConsole()
  platformOverride.value = null
  teamOverride.value = null
})
afterEach(() => {
  cap?.stop()
  con.restore()
  clearMockFaults()
  cleanup()
  setMockServerTimezone(null)
  setServerZone(null)
})

describe('用量透视 (platform administrator)', () => {
  it('reads the address and lists the models of the day', async () => {
    const { router } = await mount('admin@gatex.dev')
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ period: 'day', date: '2026-11-20', dim: 'model', sort_by: 'total_tokens', sort_order: 'desc', page: 1 })
    expect(names()).toEqual(['claude-sonnet-4-5', 'gpt-5', 'claude-haiku-4-5'])
    expect(text($('[data-test=pivot-window]'))).toBe('2026-11-20 至 2026-11-20')
    expect(text($('[data-test=pivot-compare]'))).toBe('较上期（2026-11-19 至 2026-11-19）')
    expect(text($('[data-test=pivot-facet-empty]'))).toBe('未筛选')
    expect(router.currentRoute.value.query).toMatchObject({ period: 'day', date: '2026-11-20' })
  })

  it('drills with a click, keeps the other facets, and takes one back with its chip', async () => {
    const { router } = await mount('admin@gatex.dev')
    await act(() => click(rowNamed('gpt-5')))
    expect(router.currentRoute.value.query).toMatchObject({ dim: 'team', model: 'gpt-5' })
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'team', model: 'gpt-5' })
    expect(text($('[data-test=pivot-chip-model]'))).toContain('gpt-5')
    expect(names()).toEqual(['平台组', '总部'])

    await act(() => click(rowNamed('平台组')))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'app', model: 'gpt-5', team_id: 3 })
    expect($('[data-test=pivot-chip-team]')).not.toBeNull()

    // the chip takes back only its own facet
    await act(() => click($('[data-test=pivot-chip-remove-model]')))
    const q = lastRead('/gatex/admin/dashboard/pivot')
    expect(q).toMatchObject({ dim: 'app', team_id: 3 })
    expect(q.model).toBeUndefined()
    expect(router.currentRoute.value.query.model).toBeUndefined()
    expect(router.currentRoute.value.query.team_id).toBe('3')
  })

  it('names a facet it did not see clicked from the server labels', async () => {
    await mount('admin@gatex.dev', `${DAY}&dim=user&user_id=1004`)
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'model', user_id: 1004 })
    expect(text($('[data-test=pivot-chip-user]'))).toContain('Bob')
    expect(names()).toEqual(['gpt-5'])
  })

  it('blocks the read while a custom window is refused, and reads once it is not', async () => {
    await mount('admin@gatex.dev', '/pivot?period=custom&start=2026-01-01&end=2026-04-04&dim=model')
    expect(text($('[data-test=pivot-custom-problem]'))).toBe('自定义区间最多 93 天')
    expect(reads('/gatex/admin/dashboard/pivot')).toHaveLength(0)

    await act(() => setDate('pivot-custom-end', '2026-04-03'))
    expect($('[data-test=pivot-custom-problem]')).toBeNull()
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ start_time: '2026-01-01', end_time: '2026-04-04' })
    // a custom window carries no period: the two instants say it
    expect(lastRead('/gatex/admin/dashboard/pivot').period).toBeUndefined()
  })

  it('names the window steps: a calendar period by name, a custom window by its own span', async () => {
    await mount('admin@gatex.dev', DAY)
    expect(text($('[data-test=pivot-today]'))).toBe('本日')
    expect($('[data-test=pivot-prev]')?.getAttribute('aria-label')).toBe('上一日')
    expect($('[data-test=pivot-next]')?.getAttribute('aria-label')).toBe('下一日')

    await remount('admin@gatex.dev', '/pivot?period=custom&start=2026-11-01&end=2026-11-07&dim=model')
    // "本自定义" / "上一自定义" would be nonsense: a custom window steps by its own span
    expect(text($('[data-test=pivot-today]'))).toBe('回到最近')
    expect($('[data-test=pivot-prev]')?.getAttribute('aria-label')).toBe('上一区间')
    expect($('[data-test=pivot-next]')?.getAttribute('aria-label')).toBe('下一区间')
  })

  it('says the window is still running, and compares like for like', async () => {
    await mount('admin@gatex.dev', '/pivot?period=day')
    expect($('[data-test=pivot-cutoff]')).not.toBeNull()
    expect(text($('[data-test=pivot-cutoff]'))).toMatch(/^截至 \d{2}:\d{2}$/)
    expect(text($('[data-test=pivot-compare]'))).toMatch(/^较上期同期（\d{4}-\d{2}-\d{2} 至 \d{4}-\d{2}-\d{2}）$/)
  })

  it('switches all six dimensions', async () => {
    await mount('admin@gatex.dev')
    for (const [label, dim] of [['用户', 'user'], ['应用', 'app'], ['API Key', 'api_key'], ['分组', 'group'], ['团队', 'team']] as const) {
      await act(() => pickSegment('pivot-dim', label))
      expect(lastRead('/gatex/admin/dashboard/pivot').dim).toBe(dim)
    }
    expect(names()).toEqual(['研发中心', '平台组', '总部', '未归属团队'])
  })

  it('searches once the typing has settled', async () => {
    const { router } = await mount('admin@gatex.dev')
    const input = $('[data-test=pivot-q] input') as HTMLInputElement
    const before = reads('/gatex/admin/dashboard/pivot').length
    input.value = 'haiku'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()
    // nothing is asked while the keyword is still being typed
    expect(router.currentRoute.value.query.q).toBeUndefined()
    expect(reads('/gatex/admin/dashboard/pivot')).toHaveLength(before)
    await waitFor(() => reads('/gatex/admin/dashboard/pivot').length > before)
    await settle()
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ q: 'haiku' })
    expect(names()).toEqual(['claude-haiku-4-5'])
  })

  it('switches the presence, showing how many rows dropped', async () => {
    await mount('admin@gatex.dev')
    const dropped = $$('[data-test=pivot-presence] button').find((b) => text(b).startsWith('仅看清零'))!
    expect(text(dropped)).toBe('仅看清零（0）')
    await act(() => click(dropped))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ presence: 'dropped' })
    expect($('[data-test=pivot-dropped-note]')).not.toBeNull()
    expect(rows()).toHaveLength(0)

    await act(() => click($$('[data-test=pivot-presence] button').find((b) => text(b) === '含清零项')!))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ presence: 'all' })
  })

  it('sorts on the server and follows the sort family with the share and change columns', async () => {
    const { router } = await mount('admin@gatex.dev')
    const share = () => text(rowNamed('gpt-5')!.querySelector('[data-test=pivot-share]'))
    expect(share()).toBe('33.7%')

    await act(() => click($$('[data-test=pivot-table] thead th').find((h) => text(h) === '请求数')))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ sort_by: 'requests', sort_order: 'desc' })
    expect(share()).toBe('40.0%')

    await act(() => click($$('[data-test=pivot-table] thead th').find((h) => text(h) === '花费')))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ sort_by: 'cost' })
    expect(share()).toBe('45.2%')

    // sorting by the change column orders by the delta of the family in force
    await act(() => click($$('[data-test=pivot-table] thead th').find((h) => text(h) === '环比')))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ sort_by: 'delta_cost', presence: 'all' })
    expect(router.currentRoute.value.query.sort).toBe('delta_cost')
  })

  it('shows the change as an absolute delta of the sort family and its percentage', async () => {
    await mount('admin@gatex.dev')
    const delta = () => text(rowNamed('gpt-5')!.querySelector('[data-test=pivot-change-delta]'))
    const percent = () => text(rowNamed('gpt-5')!.querySelector('[data-test=pivot-change-percent]'))
    // the default order is by tokens: a compact token figure and the signed percentage
    expect(delta()).toMatch(/^[+-]?[\d.,]+[KM]?$/)
    expect(percent()).toMatch(/^[+-]?[\d.]+%$/)

    await act(() => click($$('[data-test=pivot-table] thead th').find((h) => text(h) === '请求数')))
    expect(delta()).toMatch(/^[+-]?[\d,]+$/)

    // the cost family is money, not a token count
    await act(() => click($$('[data-test=pivot-table] thead th').find((h) => text(h) === '花费')))
    expect(delta()).toMatch(/^[+-]?¥[\d,]+\.\d{2}$/)
  })

  it('shows the absolute delta and no percentage for a row without previous usage (NEW)', async () => {
    platformOverride.value = answer([item({ total_tokens: 1500, delta_tokens: 1500, prev: { rank: null, requests: 0, total_tokens: 0, cost: 0 } })])
    await mount('admin@gatex.dev', `${DAY}&sort=delta_tokens`)
    const row = rows()[0]
    expect(text(row.querySelector('[data-test=pivot-rank-new]'))).toBe('NEW')
    expect(text(row.querySelector('[data-test=pivot-change-delta]'))).toBe('+1.5K')
    // nothing to take a percentage of: the row is not left with a bare dash
    expect(row.querySelector('[data-test=pivot-change-percent]')).toBeNull()
  })

  it('shows the columns the settings list, and the ones it keeps hidden', async () => {
    await mount('admin@gatex.dev')
    expect(headers()).toContain('输入')
    expect(headers()).toContain('花费')
    expect(headers()).not.toContain('缓存读取')
    expect($$('[data-test=column-settings]').length).toBeGreaterThan(0)
    click($('[data-test=column-settings]'))
    await waitFor(() => $('[data-test=column-settings-panel]') !== null)
    click($('[data-test=column-setting-cache_read_tokens]'))
    click($('[data-test=column-setting-context_reuse_rate]'))
    await flushPromises()
    expect(headers()).toContain('缓存读取')
    expect(headers()).toContain('上下文复用率')
  })

  it('drills into a dimension picked from a row menu', async () => {
    const { router } = await mount('admin@gatex.dev')
    await more(rowNamed('gpt-5')!)
    const item = await menuAction('pivot-drill-user')
    await act(() => click(item))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'user', model: 'gpt-5' })
    expect(router.currentRoute.value.query).toMatchObject({ model: 'gpt-5', dim: 'user' })
  })

  it('opens the calls of a row in the platform list, with its window and facets', async () => {
    const { router } = await mount('admin@gatex.dev')
    router.addRoute({ path: '/usage/all', component: { template: '<i/>' } })
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    await more(rowNamed('gpt-5')!)
    const calls = await menuAction('pivot-row-calls')
    click(calls)
    await waitFor(() => router.currentRoute.value.path === '/usage/all')
    const at = router.currentRoute.value
    expect(at.path).toBe('/usage/all')
    expect(at.query).toMatchObject({ time_from: '2026-11-20T00:00:00', time_to: '2026-11-20T23:59:59', model: 'gpt-5' })
  })

  it('disables the call list where the facets cannot be expressed 1:1', async () => {
    await mount('admin@gatex.dev', `${DAY}&dim=team`)
    await more(rowNamed('未归属团队')!)
    const unassigned = await menuAction('pivot-row-calls')
    expect((unassigned as HTMLButtonElement).disabled).toBe(true)
    expect(unassigned.getAttribute('title')).toContain('未归属团队')

    await remount('admin@gatex.dev', `${DAY}&dim=app`)
    await more(rowNamed('数据分析')!)
    const app = await menuAction('pivot-row-calls')
    expect((app as HTMLButtonElement).disabled).toBe(true)
    expect(app.getAttribute('title')).toContain('应用')
    expect(con.leaked()).toBe(false)
  })

  it('hides the cost card and columns when nothing was billed, and orders by tokens instead', async () => {
    platformOverride.value = {
      dim: 'model',
      window: { period: 'day', start: '2026-11-20T00:00:00Z', end: '2026-11-21T00:00:00Z', prev_start: '2026-11-19T00:00:00Z', prev_end: '2026-11-20T00:00:00Z', effective_end: '2026-11-21T00:00:00Z', prev_effective_end: '2026-11-20T00:00:00Z', is_partial: false, elapsed_days: 1 },
      items: [
        {
          rank: 1, key: 'gpt-5', id: 0, name: 'gpt-5', detail: '', deleted: false, requests: 3, input_tokens: 10, output_tokens: 5, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 15, cost: 0,
          total_input_tokens: 10, token_share: 1, request_share: 1, cost_share: 0, context_reuse_rate: 0, avg_tokens_per_request: 5, cost_per_million_tokens: null,
          delta_requests: 1, delta_tokens: 5, delta_cost: 0, token_contribution: 1, cost_contribution: null, dropped: false, prev: { rank: 1, requests: 2, total_tokens: 10, cost: 0 }
        }
      ],
      total: 1, page: 1, page_size: 20, sort_by: 'total_tokens', sort_order: 'desc',
      totals: { requests: 3, input_tokens: 10, output_tokens: 5, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 15, cost: 0 },
      prev_totals: { requests: 2, input_tokens: 6, output_tokens: 4, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 10, cost: 0 },
      dropped_count: 0,
      dropped_prev_totals: { requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 },
      filter_labels: {}
    }
    const { router } = await mount('admin@gatex.dev', `${DAY}&sort=cost`)
    expect($('[data-test=pivot-stat-cost]')).toBeNull()
    expect($('[data-test=pivot-stat-tokens]')).not.toBeNull()
    expect(headers()).not.toContain('花费')
    // the address falls back to the token order (the read in flight follows the same state)
    await waitFor(() => router.currentRoute.value.query.sort === undefined)
  })

  it('renders a dropped row without a rank, with its before figures and its tag', async () => {
    platformOverride.value = {
      dim: 'model',
      window: { period: 'day', start: '2026-11-20T00:00:00Z', end: '2026-11-21T00:00:00Z', prev_start: '2026-11-19T00:00:00Z', prev_end: '2026-11-20T00:00:00Z', effective_end: '2026-11-21T00:00:00Z', prev_effective_end: '2026-11-20T00:00:00Z', is_partial: false, elapsed_days: 1 },
      items: [
        {
          rank: 0, key: 'gpt-4o', id: 0, name: 'gpt-4o', detail: '', deleted: false, requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0,
          total_input_tokens: 0, token_share: 0, request_share: 0, cost_share: 0, context_reuse_rate: null, avg_tokens_per_request: null, cost_per_million_tokens: null,
          delta_requests: -4, delta_tokens: -100, delta_cost: -0.5, token_contribution: -1, cost_contribution: -1, dropped: true, prev: { rank: 2, requests: 4, total_tokens: 100, cost: 0.5 }
        }
      ],
      total: 1, page: 1, page_size: 20, sort_by: 'total_tokens', sort_order: 'desc',
      totals: { requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 },
      prev_totals: { requests: 4, input_tokens: 80, output_tokens: 20, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 100, cost: 0.5 },
      dropped_count: 1,
      dropped_prev_totals: { requests: 4, input_tokens: 80, output_tokens: 20, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 100, cost: 0.5 },
      filter_labels: {}
    }
    await mount('admin@gatex.dev', `${DAY}&presence=all`)
    const row = rows()[0]
    expect(text(row.querySelector('[data-test=pivot-rank-dropped]'))).toBe('—')
    // the previous rank is not lost: the dash's tooltip names it
    expect(row.querySelector('[data-test=pivot-rank-dropped]')!.getAttribute('title')).toBe('本期已清零；上期第 2 名')
    expect(text(row.querySelector('[data-test=pivot-dropped-tag]'))).toBe('已清零')
    // the change of a dropped row is its previous usage, in the danger tone: the magnitude and the percentage
    const delta = row.querySelector('[data-test=pivot-change-delta]')!
    expect(text(delta)).toBe('-100')
    expect(delta.className).toContain('text-danger-500')
    expect(text(row.querySelector('[data-test=pivot-change-percent]'))).toBe('-100%')
    expect(text($('[data-test=pivot-stat-rows]'))).toContain('1')
  })

  it('exports the whole filter, showing its progress and its cancel action', async () => {
    await mount('admin@gatex.dev')
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/pivot', delayMs: 3000, times: 1 })
    await click($('[data-test=pivot-export]'))
    await waitFor(() => $('[data-test=pivot-export-progress]') !== null)
    expect(text($('[data-test=pivot-export-progress]'))).toBe('已读取 0 行')
    expect(($('[data-test=pivot-export]') as HTMLButtonElement).disabled).toBe(true)
    expect(reads('/gatex/admin/dashboard/pivot').at(-1)!.params).toMatchObject({ page: 1, page_size: 5000 })
    await click($('[data-test=pivot-export-cancel]'))
    await waitFor(() => text($('[data-test=pivot-export-note]')) === '导出已取消')
  })

  it('shows the loading state and no stale rows while a dimension switch is in flight', async () => {
    await mount('admin@gatex.dev')
    expect(names()).toEqual(['claude-sonnet-4-5', 'gpt-5', 'claude-haiku-4-5'])

    // Hold the next read in flight: the table must leave the old dimension behind.
    setMockLatency(200)
    const before = cap.calls.length
    pickSegment('pivot-dim', '团队')
    await waitFor(() => cap.calls.length > before)
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'team' })
    expect($('[data-test=pivot-table-card]')?.getAttribute('data-state')).toBe('loading')
    expect(names()).toHaveLength(0)

    setMockLatency(0)
    await waitFor(loaded)
    expect(names()).toEqual(['研发中心', '平台组', '总部', '未归属团队'])
  })

  it('reads a team with the scope switch', async () => {
    await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&subtree=1`)
    expect(lastRead('/gatex/team/teams/2/usage/pivot')).toMatchObject({ dim: 'model', subtree: 1 })
    expect(reads('/gatex/admin/dashboard/pivot')).toHaveLength(0)
  })

  it('decodes the HTML entities an upstream name carries', async () => {
    platformOverride.value = answer([item({ key: '14', id: 14, name: 'Alice 旧版 &amp; 备份', detail: 'sk-&#39;a&#39;' })])
    await mount('admin@gatex.dev', `${DAY}&dim=api_key`)
    expect(names()).toEqual(['Alice 旧版 & 备份'])
    expect(text($('[data-test=pivot-table] tbody'))).not.toMatch(/&amp;|&#39;/)
  })

  it('decodes the HTML entities a facet chip label carries', async () => {
    platformOverride.value = answer([item()], { filter_labels: { user_id: 'Alice 旧版 &amp; 备份' } })
    await mount('admin@gatex.dev', `${DAY}&dim=user&user_id=1004`)
    const chip = $('[data-test=pivot-chip-user]')
    expect(text(chip)).toContain('Alice 旧版 & 备份')
    expect(text(chip)).not.toContain('&amp;')
  })

  it('takes today from the server zone once it is known, not from the UTC fallback', async () => {
    const now = Date.now()
    const utc = dayText(now, 'UTC')
    // a zone whose calendar day is not UTC's at any hour of the day
    const server = ['Pacific/Kiritimati', 'Etc/GMT+12'].find((z) => dayText(now, z) !== utc)!
    cap = captureRequests()
    await mountView(UsagePivotView, '/pivot', 'admin@gatex.dev', 0, '/pivot?period=day&dim=model', async () => setMockServerTimezone(server))
    await settle()
    expect(lastRead('/gatex/admin/dashboard/pivot').date).toBe(dayText(now, server))
    expect(lastRead('/gatex/admin/dashboard/pivot').date).not.toBe(utc)
  })

  it('stops saying it is waiting for the rate limit once the retry is on its way', async () => {
    await mount('admin@gatex.dev')
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/pivot', status: 429, headers: { 'retry-after': '1' }, times: 1 })
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/pivot', delayMs: 3000, times: 1 })
    await click($('[data-test=pivot-export]'))
    await waitFor(() => text($('[data-test=pivot-export-note]')) === '触发限流，1 秒后重试…')
    // the wait is over and the read is in flight again: the countdown goes with it
    await waitFor(() => text($('[data-test=pivot-export-note]')) === '')
    expect(($('[data-test=pivot-export]') as HTMLButtonElement).disabled).toBe(true)
    await click($('[data-test=pivot-export-cancel]'))
    await waitFor(() => text($('[data-test=pivot-export-note]')) === '导出已取消')
  })
})

describe('用量透视 查看调用明细 (team scope)', () => {
  it('opens a model row in the team call list as it is, with no member', async () => {
    const { router } = await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&dim=model`)
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    const row = rows()[0]
    const model = text(row.querySelector('[data-test=pivot-name]'))
    await more(row)
    const calls = await menuAction('pivot-row-calls')
    expect((calls as HTMLButtonElement).disabled).toBe(false)
    click(calls)
    await waitFor(() => router.currentRoute.value.path === '/usage/team')
    expect(router.currentRoute.value.query).toMatchObject({ team: '2', range_from: '2026-11-20', range_to: '2026-11-20', model })
    expect(router.currentRoute.value.query.member).toBeUndefined()
  })

  it('blocks a user row that has no member record', async () => {
    teamOverride.value = answer([item({ key: '1004', id: 1004, name: 'Bob', detail: 'bob@gatex.dev' })])
    await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&dim=user`)
    await more(rows()[0])
    const calls = await menuAction('pivot-row-calls')
    expect((calls as HTMLButtonElement).disabled).toBe(true)
    expect(calls.getAttribute('title')).toContain('成员记录')
  })

  it('blocks the drill-through while a group facet is active: the team call list has no group filter', async () => {
    teamOverride.value = answer([item()])
    await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&dim=model&group_id=2`)
    await more(rows()[0])
    const calls = await menuAction('pivot-row-calls')
    expect((calls as HTMLButtonElement).disabled).toBe(true)
    expect(calls.getAttribute('title')).toContain('分组')
  })

  it('blocks the drill-through while a user facet is active and the listing is not at the user level', async () => {
    teamOverride.value = answer([item()])
    const { router } = await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&dim=model&user_id=1004`)
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    await more(rows()[0])
    const calls = await menuAction('pivot-row-calls')
    expect((calls as HTMLButtonElement).disabled).toBe(true)
    expect(calls.getAttribute('title')).toContain('按用户')
    click(calls)
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/pivot')
  })

  it('opens an API key row with a user facet active: the key already names its owner', async () => {
    teamOverride.value = answer([item({ key: '14', id: 14, name: 'Alice' })], { dim: 'api_key' })
    const { router } = await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&dim=api_key&user_id=1004`)
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    await more(rows()[0])
    const calls = await menuAction('pivot-row-calls')
    expect((calls as HTMLButtonElement).disabled).toBe(false)
    click(calls)
    await waitFor(() => router.currentRoute.value.path === '/usage/team')
    expect(router.currentRoute.value.query).toMatchObject({ team: '2', key: '14' })
    expect(router.currentRoute.value.query.member).toBeUndefined()
  })

  it('opens a user row with its member, no user facet needed', async () => {
    teamOverride.value = answer([item({ key: '1004', id: 1004, name: 'Bob', detail: 'bob@gatex.dev', member_id: 4 })], { dim: 'user' })
    const { router } = await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&dim=user`)
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    await more(rows()[0])
    const calls = await menuAction('pivot-row-calls')
    expect((calls as HTMLButtonElement).disabled).toBe(false)
    click(calls)
    await waitFor(() => router.currentRoute.value.path === '/usage/team')
    expect(router.currentRoute.value.query).toMatchObject({ team: '2', member: '4' })
    expect(router.currentRoute.value.query.user).toBeUndefined()
  })

  it('opens a team row as that team itself, never as its subtree', async () => {
    teamOverride.value = answer([item({ key: '5', id: 5, name: '子团队', detail: 'SUB' })], { dim: 'team' })
    const { router } = await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&subtree=1&dim=team`)
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    await more(rows()[0])
    click(await menuAction('pivot-row-calls'))
    await waitFor(() => router.currentRoute.value.path === '/usage/team')
    expect(router.currentRoute.value.query).toMatchObject({ team: '5' })
    expect(String(router.currentRoute.value.query.range_from)).toMatch(/^2026-11-2\d$/)
    expect(router.currentRoute.value.query.subtree).toBeUndefined()
  })

  it('opens the calls of the team facet the page is narrowed to, not of the page team', async () => {
    teamOverride.value = answer([item()])
    const { router } = await mount('admin@gatex.dev', `${DAY}&scope=team&team=2&subtree=1&dim=model&team_id=5`)
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    await more(rows()[0])
    click(await menuAction('pivot-row-calls'))
    await waitFor(() => router.currentRoute.value.path === '/usage/team')
    expect(router.currentRoute.value.query).toMatchObject({ team: '5', model: 'gpt-5' })
    expect(router.currentRoute.value.query.subtree).toBeUndefined()
  })
})

describe('用量透视 (team administrator)', () => {
  it("reads only the administrator's team, with no platform switch, and opens its member's calls", async () => {
    const { router } = await mount('alice@gatex.dev', '/pivot?period=day&date=2026-11-20&dim=user&subtree=1')
    router.addRoute({ path: '/usage/team', component: { template: '<i/>' } })
    expect($('[data-test=pivot-scope]')).toBeNull()
    expect(reads('/gatex/admin/dashboard/pivot')).toHaveLength(0)
    expect(lastRead('/gatex/team/teams/2/usage/pivot')).toMatchObject({ dim: 'user', period: 'day' })
    expect(names()).toEqual(['Alice', 'Bob'])

    await more(rowNamed('Bob')!)
    const calls = await menuAction('pivot-row-calls')
    click(calls)
    await waitFor(() => router.currentRoute.value.path === '/usage/team')
    const at = router.currentRoute.value
    expect(at.path).toBe('/usage/team')
    expect(at.query).toMatchObject({ team: '2', range_from: '2026-11-20', range_to: '2026-11-20', member: '4' })
    expect(at.query.time_from).toBeUndefined()

    // a team's call list has no group dimension
    await remount('alice@gatex.dev', '/pivot?period=day&date=2026-11-20&dim=group')
    await more(rows()[0])
    const group = await menuAction('pivot-row-calls')
    expect((group as HTMLButtonElement).disabled).toBe(true)
    expect(group.getAttribute('title')).toContain('分组')
  })
})
