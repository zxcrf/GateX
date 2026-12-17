import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { setMockLatency } from '@/api/mock'
import { cleanup } from '@/components/base/__tests__/real'
import { $, $$, captureRequests, click, mountView, pickSegment, spyConsole, waitFor } from '@/views/team/__tests__/helpers'
import UsagePivotView from '../UsagePivotView.vue'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const DAY = '/pivot?period=day&date=2026-11-20'
const text = (el: Element | null | undefined) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
const names = () => $$('[data-test=pivot-table] [data-test=pivot-name]').map(text)
const rows = () => $$('[data-test=pivot-table] tbody tr.gx-tr')
const crumbs = () => $$('[data-test=pivot-crumb]').map(text)
const reads = (part: string) => cap.where('GET', part)
const lastRead = (part: string) => reads(part).at(-1)!.params
const loaded = () => $('[data-test=pivot-table-card]')?.getAttribute('data-state') === 'ready' && names().length > 0
const settle = async () => {
  await waitFor(loaded)
  await flushPromises()
}
/** Do something that reads again, and wait for that read's answer. */
const act = async (fn: () => unknown) => {
  const n = cap.calls.length
  await fn()
  await waitFor(() => cap.calls.length > n && loaded())
  await flushPromises()
}
const rowNamed = (name: string) => rows().find((r) => text(r.querySelector('[data-test=pivot-name]')) === name)

async function mount(email: string, url = DAY) {
  cap = captureRequests()
  const r = await mountView(UsagePivotView, '/pivot', email, 0, url)
  await settle()
  return r
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('用量透视 (platform administrator)', () => {
  it('lists the models of the day, then drills down model → team → user → key and back', async () => {
    const { router } = await mount('admin@gatex.dev')
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ period: 'day', date: '2026-11-20', dim: 'model', sort_by: 'total_tokens', sort_order: 'desc', page: 1 })
    expect(names()).toEqual(['claude-sonnet-4-5', 'gpt-5', 'claude-haiku-4-5'])
    expect(text($('[data-test=pivot-window]'))).toBe('2026-11-20 至 2026-11-20')
    expect(text($('[data-test=pivot-compare]'))).toBe('对比 2026-11-19 至 2026-11-19')
    expect(crumbs()).toEqual(['全部'])

    // model → its teams
    await act(() => click(rowNamed('gpt-5')))
    expect(router.currentRoute.value.query).toMatchObject({ dim: 'team', path: 'model:gpt-5:gpt-5' })
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'team', model: 'gpt-5' })
    expect(names()).toEqual(['平台组', '总部'])
    expect(crumbs()).toEqual(['全部', '模型：gpt-5'])

    // team → its users
    await act(() => click(rowNamed('平台组')))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'user', model: 'gpt-5', team_id: 3 })
    expect(names()).toHaveLength(1)

    // user → keys: the last dimension, no drill-down further
    await act(() => click(rows()[0]))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'api_key', model: 'gpt-5', team_id: 3, user_id: 1004 })
    expect(names()).toEqual(['Bob 密钥'])
    expect(text($('[data-test=pivot-hint]'))).toBe('已无可下钻的维度')
    const before = reads('/gatex/admin/dashboard/pivot').length
    click(rows()[0])
    await flushPromises()
    expect(reads('/gatex/admin/dashboard/pivot')).toHaveLength(before)

    // a step of the path leads back to its listing
    await act(() => click($$('[data-test=pivot-crumb]')[1]))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'team', model: 'gpt-5' })
    expect(lastRead('/gatex/admin/dashboard/pivot').team_id).toBeUndefined()
    await act(() => click($$('[data-test=pivot-crumb]')[0]))
    expect(names()).toEqual(['claude-sonnet-4-5', 'gpt-5', 'claude-haiku-4-5'])
    expect(con.leaked()).toBe(false)
  })

  it('lists the users without a team as 未归属团队 and drills into them', async () => {
    await mount('admin@gatex.dev', `${DAY}&dim=team`)
    expect(names()).toContain('未归属团队')
    await act(() => click(rowNamed('未归属团队')))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'model', unassigned: 1 })
    expect(lastRead('/gatex/admin/dashboard/pivot').team_id).toBeUndefined()
    expect(crumbs()).toEqual(['全部', '团队：未归属团队'])
    expect($('[data-test=pivot-team-note]')).not.toBeNull()
  })

  it('switches the dimension, sorts on the server and steps through the periods', async () => {
    const { router } = await mount('admin@gatex.dev', '/pivot?period=week&date=2026-11-20')
    expect(text($('[data-test=pivot-window]'))).toBe('2026-11-16 至 2026-11-22')
    await act(() => pickSegment('pivot-dim', '用户'))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ dim: 'user', period: 'week' })

    await act(() => click($$('[data-test=pivot-table] thead th').find((h) => text(h) === '请求数')))
    expect(lastRead('/gatex/admin/dashboard/pivot')).toMatchObject({ sort_by: 'requests', sort_order: 'desc' })

    await act(() => click($('[data-test=pivot-prev]')))
    expect(router.currentRoute.value.query.date).toBe('2026-11-13')
    expect(text($('[data-test=pivot-window]'))).toBe('2026-11-09 至 2026-11-15')

    await act(() => pickSegment('pivot-period', '月'))
    expect(text($('[data-test=pivot-window]'))).toBe('2026-11-01 至 2026-11-30')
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
})

describe('用量透视 (team administrator)', () => {
  it("reads only the administrator's team, with no platform switch", async () => {
    await mount('alice@gatex.dev', `${DAY}&scope=all`)
    expect($('[data-test=pivot-scope]')).toBeNull()
    expect(reads('/gatex/admin/dashboard/pivot')).toHaveLength(0)
    expect(lastRead('/gatex/team/teams/2/usage/pivot')).toMatchObject({ dim: 'model', period: 'day' })
    // alice's own requests only: the platform administrator's and outsiders' are not in team 2
    expect(names()).toEqual(['claude-sonnet-4-5', 'claude-haiku-4-5'])
  })
})
