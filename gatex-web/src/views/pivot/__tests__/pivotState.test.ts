import { describe, expect, it } from 'vitest'
import {
  addDays,
  COST_SORTS,
  customRangeProblem,
  FACET_PARAM,
  facetFilter,
  fallbackSort,
  familyDelta,
  isDeltaSort,
  parsePath,
  pathFilter,
  pathText,
  percentChange,
  presenceForSort,
  queryOf,
  rangeDays,
  readState,
  remainingDims,
  shiftDate,
  sortFamily,
  writeState,
  zeroCostWindow,
  type PivotState
} from '../pivotState'

const opts = { platform: true, ownTeam: 7, today: '2026-12-15' }
/** An address as the router hands it: every value percent-encoded by URLSearchParams, decoded again by it. */
const address = (s: PivotState): Record<string, string> => Object.fromEntries(new URLSearchParams(writeState(s)))
const roundTrip = (s: PivotState): PivotState => readState(address(s), opts)

describe('pivotState', () => {
  it('reads the defaults and writes them back short', () => {
    const s = readState({}, opts)
    expect(s).toMatchObject({ scope: 'all', team: 7, subtree: false, period: 'week', date: '2026-12-15', dim: 'model', filters: {}, presence: 'active', q: '', sort: 'total_tokens', order: 'desc', page: 1 })
    expect(writeState(s)).toEqual({ period: 'week', date: '2026-12-15', dim: 'model' })
    // a team administrator is always on a team
    expect(readState({ scope: 'all' }, { ...opts, platform: false }).scope).toBe('team')
  })

  it('round-trips a faceted view, with one URL key per facet and no label in it', () => {
    const s: PivotState = {
      scope: 'team',
      team: 2,
      subtree: true,
      period: 'custom',
      date: '2026-12-15',
      start: '2026-12-01',
      end: '2026-12-07',
      filters: { model: 'gpt-5', user: '1002', api_key: '21' },
      dim: 'team',
      presence: 'all',
      q: 'alice',
      sort: 'delta_tokens',
      order: 'asc',
      page: 3
    }
    expect(roundTrip(s)).toEqual(s)
    expect(writeState(s)).toMatchObject({ scope: 'team', team: '2', subtree: '1', presence: 'all', q: 'alice', sort: 'delta_tokens', order: 'asc', page: '3', model: 'gpt-5', user_id: '1002', api_key_id: '21', dim: 'team' })
    expect(writeState(s).path).toBeUndefined()
  })

  it('survives : | % and non-ASCII names in the address', () => {
    const labels = { model: 'gpt-5:mini|x%41/测试', app: '知识库 助手%20' }
    const s: PivotState = { ...readState({}, opts), filters: labels, dim: 'app' }
    // the app facet holds the only remaining dimension's slot; the model name is written as it is
    const back = roundTrip({ ...s, dim: 'team' })
    expect(back.filters).toEqual(labels)
    expect(writeState(back)[FACET_PARAM.model]).toBe(labels.model)
    // the address really encodes them (a browser reading it gets the same text back)
    expect(new URLSearchParams(writeState(back)).toString()).toContain('gpt-5%3Amini%7Cx%2541%2F')
  })

  it('maps a facet key to the server parameter, and 0 to the none bucket', () => {
    expect(facetFilter({ team: '0' })).toEqual({ unassigned: true })
    expect(facetFilter({ team: '3' })).toEqual({ team_id: 3 })
    expect(facetFilter({ app: '0' })).toEqual({ app_unnamed: true })
    expect(facetFilter({ app: '知识库' })).toEqual({ app: '知识库' })
    expect(facetFilter({ group: '0' })).toEqual({ no_group: true })
    expect(facetFilter({ group: '2' })).toEqual({ group_id: 2 })
    expect(facetFilter({ user: '1002', api_key: '21', model: 'gpt-5' })).toEqual({ user_id: 1002, api_key_id: 21, model: 'gpt-5' })
    // the address's own spelling of the none buckets reads back as key 0
    expect(readState({ unassigned: '1', app_unnamed: '1', no_group: '1' }, opts).filters).toEqual({ team: '0', app: '0', group: '0' })
  })

  it('reads a legacy path as facets and drops its labels', () => {
    const path = [
      { dim: 'model' as const, key: 'gpt-5:mini|x', label: 'gpt-5:mini|x' },
      { dim: 'team' as const, key: '0', label: '' },
      { dim: 'user' as const, key: '1002', label: '张三 · a@b' }
    ]
    expect(parsePath(pathText(path))).toEqual(path)
    expect(pathFilter(path)).toEqual({ model: 'gpt-5:mini|x', unassigned: true, user_id: 1002 })
    expect(remainingDims({ model: 'x', team: '0', user: '1' })).toEqual(['app', 'api_key', 'group'])
    const s = readState({ path: pathText(path), dim: 'model' }, opts)
    expect(s.filters).toEqual({ model: 'gpt-5:mini|x', team: '0', user: '1002' })
    // the listing dimension may not be one that is already filtered
    expect(s.dim).toBe('app')
    // an explicit facet key wins over the legacy path's
    expect(readState({ path: 'model:gpt-5:gpt-5', model: 'gpt-4o' }, opts).filters.model).toBe('gpt-4o')
  })

  it('drops the path steps it cannot read', () => {
    expect(parsePath('bogus:1:x|user:abc:x|user:12:a|user:13:b')).toEqual([{ dim: 'user', key: '12', label: 'a' }])
  })

  it('falls back for invalid values', () => {
    const s = readState({ period: 'year', date: 'nope', dim: 'bogus', presence: 'x', q: 'x'.repeat(200), sort: 'nope', order: 'up', page: '-3', team: 'abc' }, opts)
    expect(s).toMatchObject({ period: 'week', date: '2026-12-15', dim: 'model', presence: 'active', sort: 'total_tokens', order: 'desc', page: 1, team: 7 })
    expect(s.q).toHaveLength(100)
    expect(readState({ start: 'nope', end: 'nope' }, opts)).toMatchObject({ start: '2026-12-09', end: '2026-12-15' })
  })

  it('reads a custom window as a half-open [start, end + 1 day)', () => {
    const s: PivotState = { ...readState({}, opts), period: 'custom', start: '2026-12-01', end: '2026-12-07', filters: { team: '0' }, dim: 'model' }
    const q = queryOf(s, 2, 20)
    expect(q).toMatchObject({ start_time: '2026-12-01', end_time: '2026-12-08', page: 2, page_size: 20, unassigned: true })
    expect(q.team_id).toBeUndefined()
    expect(q.period).toBe('custom')
    expect(q.date).toBeUndefined()
    expect(roundTrip(s)).toMatchObject({ period: 'custom', start: '2026-12-01', end: '2026-12-07' })
  })

  it('sends the presence and the keyword only when they are not the default', () => {
    const base = readState({}, opts)
    expect(queryOf(base, 1, 20).presence).toBeUndefined()
    expect(queryOf(base, 1, 20).q).toBeUndefined()
    expect(queryOf({ ...base, presence: 'dropped', q: '  alice ' }, 1, 20)).toMatchObject({ presence: 'dropped', q: 'alice' })
    expect(queryOf({ ...base, presence: 'all', q: '  ' }, 1, 20).q).toBeUndefined()
  })

  it('checks a custom window: 93 days are fine, 94 are not', () => {
    const day = { today: '2026-12-15' }
    expect(rangeDays('2026-01-01', '2026-04-03')).toBe(93)
    expect(customRangeProblem({ start: '2026-01-01', end: '2026-04-03', ...day })).toBeNull()
    expect(customRangeProblem({ start: '2026-01-01', end: '2026-04-04', ...day })).toBe('pivot.custom.tooLong')
    expect(customRangeProblem({ start: '2026-12-10', end: '2026-12-09', ...day })).toBe('pivot.custom.inverted')
    expect(customRangeProblem({ start: '2026-12-16', end: '2026-12-20', ...day })).toBe('pivot.custom.future')
    expect(customRangeProblem({ start: '', end: '2026-12-01', ...day })).toBe('pivot.custom.invalid')
    expect(customRangeProblem({ start: '2026-12-15', end: '2026-12-15', ...day })).toBeNull()
  })

  it('shifts calendar periods, and a custom one by its own length', () => {
    expect(shiftDate('2026-12-15', 'day', -1)).toBe('2026-12-14')
    expect(shiftDate('2026-12-15', 'week', 1)).toBe('2026-12-22')
    expect(shiftDate('2026-03-31', 'month', -1)).toBe('2026-02-28')
    expect(shiftDate('2026-01-31', 'month', -1)).toBe('2025-12-31')
    expect(shiftDate('2026-12-01', 'custom', -1, '2026-12-07')).toBe('2026-11-24')
    expect(shiftDate('2026-12-01', 'custom', 1, '2026-12-07')).toBe('2026-12-08')
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
  })

  it('changes in percent, none without a previous figure', () => {
    expect(percentChange(150, 100)).toBe(50)
    expect(percentChange(1, 3)).toBe(-66.7)
    expect(percentChange(5, 0)).toBeNull()
  })

  it('follows the metric family of the order, and falls back when nothing was billed', () => {
    expect(sortFamily('requests')).toBe('requests')
    expect(sortFamily('delta_requests')).toBe('requests')
    expect(sortFamily('cost')).toBe('cost')
    expect(sortFamily('delta_cost')).toBe('cost')
    // the unit price is money: the change column and the share bar follow the cost family for it
    expect(sortFamily('cost_per_million_tokens')).toBe('cost')
    expect(sortFamily('total_input_tokens')).toBe('tokens')
    expect(familyDelta('requests')).toBe('delta_requests')
    expect(familyDelta('cost')).toBe('delta_cost')
    expect(isDeltaSort('delta_tokens')).toBe(true)
    expect(isDeltaSort('total_tokens')).toBe(false)
    for (const key of COST_SORTS) expect(fallbackSort(key, true)).toBe('total_tokens')
    expect(fallbackSort('cost', false)).toBe('cost')
    expect(fallbackSort('requests', true)).toBe('requests')
    expect(zeroCostWindow(0, 0)).toBe(true)
    expect(zeroCostWindow(0, 1)).toBe(false)
    // a change column hides the dropped rows: sorting by it lists them
    expect(presenceForSort('delta_tokens', 'active')).toBe('all')
    expect(presenceForSort('delta_tokens', 'dropped')).toBe('dropped')
    expect(presenceForSort('total_tokens', 'active')).toBe('active')
  })
})
