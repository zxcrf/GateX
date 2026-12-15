import { describe, expect, it } from 'vitest'
import { parsePath, pathFilter, pathText, percentChange, readState, remainingDims, shiftDate, writeState } from '../pivotState'

const opts = { platform: true, ownTeam: 7, today: '2026-12-15' }

describe('pivotState', () => {
  it('reads the defaults and writes them back short', () => {
    const s = readState({}, opts)
    expect(s).toMatchObject({ scope: 'all', team: 7, period: 'week', date: '2026-12-15', dim: 'model', path: [], sort: 'total_tokens', order: 'desc', page: 1 })
    expect(writeState(s)).toEqual({ period: 'week', date: '2026-12-15', dim: 'model' })
    // a team administrator is always on a team
    expect(readState({ scope: 'all' }, { ...opts, platform: false }).scope).toBe('team')
  })

  it('round-trips a drill-down path, labels with any character included', () => {
    const path = [
      { dim: 'model' as const, key: 'gpt-5:mini|x', label: 'gpt-5:mini|x' },
      { dim: 'team' as const, key: '0', label: '' },
      { dim: 'user' as const, key: '1002', label: '张三 · a@b' }
    ]
    expect(parsePath(pathText(path))).toEqual(path)
    expect(pathFilter(path)).toEqual({ model: 'gpt-5:mini|x', unassigned: true, user_id: 1002 })
    expect(remainingDims(path)).toEqual(['api_key'])
    // the listed dimension is one not drilled through yet
    const s = readState({ path: pathText(path), dim: 'model' }, opts)
    expect(s.dim).toBe('api_key')
  })

  it('drops the steps it cannot read', () => {
    expect(parsePath('bogus:1:x|user:abc:x|user:12:a|user:13:b')).toEqual([{ dim: 'user', key: '12', label: 'a' }])
  })

  it('shifts calendar periods', () => {
    expect(shiftDate('2026-12-15', 'day', -1)).toBe('2026-12-14')
    expect(shiftDate('2026-12-15', 'week', 1)).toBe('2026-12-22')
    expect(shiftDate('2026-03-31', 'month', -1)).toBe('2026-02-28')
    expect(shiftDate('2026-01-31', 'month', -1)).toBe('2025-12-31')
  })

  it('changes in percent, none without a previous figure', () => {
    expect(percentChange(150, 100)).toBe(50)
    expect(percentChange(1, 3)).toBe(-66.7)
    expect(percentChange(5, 0)).toBeNull()
  })
})
