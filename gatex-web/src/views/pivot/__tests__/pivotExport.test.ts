import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearMockFaults, setMockFault, setMockLatency } from '@/api/mock'
import { getPlatformPivot, PIVOT_EXPORT_ROWS, type PivotItem, type PivotQuery, type PivotTotals, type UsagePivot } from '@/api/usagePivot'
import { loginAs } from '@/views/keys/__tests__/helpers'
import { readState, queryOf, type PivotState } from '../pivotState'
import { exportTruncated, pivotCsv, pivotFileName, readPivotExport, signature, type PivotExportProgress } from '../pivotExport'

vi.setConfig({ testTimeout: 15000 })

const opts = { platform: true, ownTeam: 7, today: '2026-12-15' }
const state: PivotState = readState({ period: 'day', date: '2026-11-20', dim: 'model' }, opts)
const query = queryOf(state, 1, PIVOT_EXPORT_ROWS)

const totals = (over: Partial<PivotTotals> = {}): PivotTotals => ({ requests: 10, input_tokens: 100, output_tokens: 50, cache_creation_tokens: 10, cache_read_tokens: 20, total_tokens: 180, cost: 0.5, ...over })

const row = (over: Partial<PivotItem> = {}): PivotItem => ({
  rank: 1,
  key: 'gpt-5',
  id: 0,
  name: 'gpt-5',
  detail: '',
  deleted: false,
  requests: 10,
  input_tokens: 100,
  output_tokens: 50,
  cache_creation_tokens: 10,
  cache_read_tokens: 20,
  total_tokens: 180,
  cost: 0.5,
  total_input_tokens: 130,
  token_share: 0.5,
  request_share: 0.4,
  cost_share: 0.3,
  context_reuse_rate: 0.153846,
  avg_tokens_per_request: 18,
  cost_per_million_tokens: 2777.777778,
  delta_requests: 2,
  delta_tokens: 20,
  delta_cost: 0.1,
  token_contribution: 0.5,
  cost_contribution: null,
  dropped: false,
  prev: { rank: 2, requests: 8, total_tokens: 160, cost: 0.4 },
  ...over
})

function answer(items: PivotItem[], over: Partial<UsagePivot> = {}): UsagePivot {
  return {
    dim: 'model',
    window: {
      period: 'day',
      start: '2026-11-20T00:00:00Z',
      end: '2026-11-21T00:00:00Z',
      prev_start: '2026-11-19T00:00:00Z',
      prev_end: '2026-11-20T00:00:00Z',
      effective_end: '2026-11-21T00:00:00Z',
      prev_effective_end: '2026-11-20T00:00:00Z',
      is_partial: false,
      elapsed_days: 1
    },
    items,
    total: items.length,
    page: 1,
    page_size: PIVOT_EXPORT_ROWS,
    sort_by: 'total_tokens',
    sort_order: 'desc',
    totals: totals(),
    prev_totals: totals({ requests: 8, total_tokens: 160, cost: 0.4 }),
    dropped_count: 0,
    dropped_prev_totals: totals({ requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }),
    filter_labels: {},
    ...over
  }
}

/** A loader that answers once, and says what it was asked. */
function loader(data: UsagePivot, seen: PivotQuery[] = []) {
  return async (q: PivotQuery) => {
    seen.push(q)
    return data
  }
}

/** A loader that never answers: it ends only when its signal aborts. */
const pending = (_q: PivotQuery, signal: AbortSignal): Promise<UsagePivot> =>
  new Promise((_resolve, reject) => {
    if (signal.aborted) return reject(new DOMException('cancelled', 'AbortError'))
    signal.addEventListener('abort', () => reject(new DOMException('cancelled', 'AbortError')), { once: true })
  })

describe('pivotExport', () => {
  it('writes every column, defusing the spreadsheet formulas', () => {
    const items = [
      row({ key: '=SUM(A1)', name: '=SUM(A1)' }),
      row({ key: '+1', name: '+1' }),
      row({ key: '-1', name: '-1' }),
      row({ key: '@cmd', name: '@cmd' }),
      row({ key: '\tlead', name: '\tlead' }),
      row({ key: '\rlead', name: '\rlead' }),
      row({ key: 'plain', name: 'a "quoted", name' })
    ]
    const text = pivotCsv(answer(items))
    for (const payload of ['=SUM(A1)', '+1', '-1', '@cmd', '\tlead']) expect(text).toContain(`'${payload}`)
    expect(text).toContain('"a ""quoted"", name"')
    // the header is the whole column set, and a nullable figure is an empty cell
    expect(text).toContain('名次,标识,名称,说明,应用')
    expect(text).toContain('花费变化贡献')
    expect(text.split('\r\n')[1]).toContain(`'=SUM(A1),'=SUM(A1)`)
  })

  it('writes a UTF-8 BOM and CRLF line ends', () => {
    const text = pivotCsv(answer([row()]))
    expect(text.startsWith('\uFEFF')).toBe(true)
    expect(text.includes('\r\n')).toBe(true)
    expect(text.endsWith('\r\n')).toBe(true)
    expect(text.split('\r\n').filter(Boolean)).toHaveLength(2)
  })

  it('decodes the HTML entities an upstream key name carries', () => {
    const text = pivotCsv(answer([row({ name: 'R&amp;D &lt;key&gt;', detail: 'sk-&#39;x&#39;', app_name: '客服&amp;机器人' })]))
    expect(text).toContain('R&D <key>')
    expect(text).toContain("sk-'x'")
    expect(text).toContain('客服&机器人')
    expect(text).not.toMatch(/&amp;|&lt;|&gt;|&#39;/)
  })

  it('names the file after the dimension, the days and the facets, with nothing a file system refuses', () => {
    const name = pivotFileName(state, answer([row()]), ['a/b\\c:d*e?f"g<h>i|j', '张三'])
    expect(name).toContain('用量透视')
    expect(name).toContain('模型')
    expect(name).toContain('.csv')
    expect(/[\\/:*?"<>|]/.test(name)).toBe(false)
    expect(name).not.toContain('\u0000')
  })

  it('reads one page of the whole filter and reports its progress', async () => {
    const seen: PivotQuery[] = []
    const progress: PivotExportProgress[] = []
    const res = await readPivotExport(loader(answer([row()]), seen), query, { signal: new AbortController().signal, onProgress: (p) => progress.push(p) })
    expect(seen[0]).toMatchObject({ page: 1, page_size: PIVOT_EXPORT_ROWS, dim: 'model', period: 'day', date: '2026-11-20' })
    expect(progress).toEqual([{ rows: 1, total: 1, wait: 0 }])
    expect(res.items).toHaveLength(1)
    expect(exportTruncated(res)).toBe(false)
    expect(exportTruncated(answer([row()], { total: 4 }))).toBe(true)
  })

  it('stops on the signal it was given, and on one already aborted', async () => {
    const ctrl = new AbortController()
    const running = readPivotExport(pending, query, { signal: ctrl.signal })
    ctrl.abort()
    await expect(running).rejects.toMatchObject({ name: 'AbortError' })

    const done = new AbortController()
    done.abort()
    await expect(readPivotExport(loader(answer([row()])), query, { signal: done.signal })).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('ends an export whose view moved under it', async () => {
    const ctrl = new AbortController()
    const start = signature(state)
    const running = readPivotExport(pending, query, { signal: ctrl.signal })
    // the page compares the state it is showing with the one the export was made for
    const moved: PivotState = { ...state, filters: { ...state.filters, model: 'gpt-5' } }
    expect(signature(moved)).not.toBe(start)
    // paging does not move the view: it is not part of the signature
    expect(signature({ ...state, page: 9 })).toBe(start)
    ctrl.abort()
    await expect(running).rejects.toMatchObject({ name: 'AbortError' })
  })
})

describe('pivotExport rate limit', () => {
  beforeEach(async () => {
    setMockLatency(0)
    await loginAs('admin@gatex.dev')
  })
  afterEach(() => {
    vi.useRealTimers()
    clearMockFaults()
  })

  it('waits what Retry-After says and reads again', async () => {
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/pivot', status: 429, headers: { 'retry-after': '2' }, times: 1 })
    const waits: number[] = []
    vi.useFakeTimers()
    const running = readPivotExport(getPlatformPivot, query, { signal: new AbortController().signal, onWait: (s) => waits.push(s) })
    await vi.advanceTimersByTimeAsync(10)
    expect(waits).toEqual([2])
    await vi.advanceTimersByTimeAsync(2000)
    const res = await running
    expect(res.items.length).toBeGreaterThan(0)
    // the wait is over: the export says so, so the page stops saying "waiting"
    expect(waits).toEqual([2, 0])
  })

  it('gives up after too many 429 answers in a row', async () => {
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/pivot', status: 429, headers: { 'retry-after': '1' } })
    vi.useFakeTimers()
    const running = readPivotExport(getPlatformPivot, query, { signal: new AbortController().signal })
    const settled = expect(running).rejects.toMatchObject({ status: 429 })
    for (let i = 0; i < 6; i++) await vi.advanceTimersByTimeAsync(1000)
    await settled
  })
})
