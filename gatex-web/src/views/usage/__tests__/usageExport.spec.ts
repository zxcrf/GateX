import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { listUsageRecords, type UsageRecord } from '@/api/usageRecords'
import { ownUsageSource, type UsageSource } from '../usageSource'
import { collectUsageRows, csvCell, downloadText, EXPORT_ROW_CAP, usageCsv } from '../usageExport'
import UsageRecordsPanel from '../UsageRecordsPanel.vue'
import { usageFields } from '../usageFilters'
import { $, btn, captureRequests, click, loginAs, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 20000 })

/** jsdom's Response cannot read a jsdom Blob; FileReader can. */
const readBlob = (b: Blob): Promise<string> =>
  new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(String(r.result))
    r.onerror = () => reject(r.error)
    r.readAsText(b)
  })

const filters = { range: { from: '', to: '' }, key: null, model: '', kind: '', billing: '' } as const
const range = () => ({ from: '2026-11-01', to: '2026-11-30' })
const row = (id: number, over: Partial<UsageRecord> = {}): UsageRecord => ({
  id,
  request_id: `req_${id}`,
  api_key_id: 1,
  group_id: null,
  model: 'gpt-4o',
  input_tokens: 1000,
  output_tokens: 200,
  cache_creation_tokens: 0,
  cache_read_tokens: 0,
  input_cost: 0.0025,
  output_cost: 0.002,
  cache_creation_cost: 0,
  cache_read_cost: 0,
  total_cost: 0.0045,
  actual_cost: 0.0054,
  rate_multiplier: 1.2,
  billing_type: 0,
  billing_mode: 'token',
  request_type: 'stream',
  stream: true,
  duration_ms: 1500,
  first_token_ms: 300,
  image_count: 0,
  created_at: '2026-11-20T10:00:00Z',
  api_key: { id: 1, name: 'my key' },
  ...over
})

describe('csvCell', () => {
  it('quotes commas, quotes and line breaks', () => {
    expect(csvCell('a,b')).toBe('"a,b"')
    expect(csvCell('say "hi"')).toBe('"say ""hi"""')
    expect(csvCell('two\nlines')).toBe('"two\nlines"')
    expect(csvCell('plain')).toBe('plain')
  })
  it('defuses spreadsheet formulas but leaves numbers alone', () => {
    expect(csvCell('=SUM(A1)')).toBe("'=SUM(A1)")
    expect(csvCell('+1')).toBe("'+1")
    expect(csvCell('@cmd')).toBe("'@cmd")
    expect(csvCell('-5 apples')).toBe("'-5 apples")
    expect(csvCell(-5)).toBe('-5')
    expect(csvCell(0.0054)).toBe('0.0054')
  })
  it('empty values are empty cells', () => {
    expect(csvCell(null)).toBe('')
    expect(csvCell(undefined)).toBe('')
    expect(csvCell(NaN)).toBe('')
  })
})

describe('usageCsv', () => {
  it('BOM, Chinese header, CRLF lines, one line per record with translated labels and raw numbers', () => {
    const text = usageCsv([row(1), row(2, { api_key: null, api_key_id: 9, request_type: 'sync', stream: false, billing_type: 1, model: '=evil' })])
    expect(text.codePointAt(0)).toBe(0xfeff)
    // the Token columns in the drawer's order: 总输入, its parts, then the output
    expect(text.slice(1).startsWith('时间,请求ID,会话ID,模型,密钥,分组,请求类型,计费,总输入Token,未缓存输入Token,缓存写入Token,缓存命中Token,输出Token,标准费用')).toBe(true)
    const lines = text.trim().split('\r\n')
    expect(lines).toHaveLength(3)
    // no session id: an empty cell
    expect(lines[1]).toContain('req_1,,gpt-4o,my key')
    // no cache: all the input is uncached
    expect(lines[1]).toContain('流式,余额,1000,1000,0,0,200,0.0045,0.0054,1.2,300,1500')
    // 首 Token 延迟 and 总耗时 stay two columns, the output rate (tok/s, one decimal) is a third: 200 tokens over the 1.2 s after the first token
    expect(lines[0].endsWith('首 Token 延迟(毫秒),总耗时(毫秒),输出速率(tok/s)')).toBe(true)
    expect(lines[1].endsWith(',300,1500,166.7')).toBe(true)
    expect(lines[2]).toContain("'=evil,9") // key id when the key is gone
    expect(lines[2]).toContain('同步,订阅')
  })

  it('the input as the pages show it: 总输入 is the stored (uncached) input plus the cache read and written', () => {
    // upstream 536,003 prompt tokens, 535,296 of them cached: stored as input 707
    const text = usageCsv([row(1, { input_tokens: 707, output_tokens: 295, cache_read_tokens: 535_296, cache_creation_tokens: 0 }), row(2, { input_tokens: 100, cache_read_tokens: 600, cache_creation_tokens: 300 })])
    const lines = text.trim().split('\r\n')
    expect(lines[1]).toContain('余额,536003,707,0,535296,295,')
    expect(lines[2]).toContain('余额,1000,100,300,600,200,')
  })

  it('a list that carries the response id writes it and the status after the request id; empty cells when absent', () => {
    const text = usageCsv([row(1, { response_id: 'chatcmpl-abc', status_code: 200 }), row(2, { response_id: null, status_code: null })], ['response'])
    const lines = text.trim().split('\r\n')
    expect(lines[0].startsWith('时间,请求ID,响应ID,状态码,会话ID,模型,密钥')).toBe(true) // trim() drops the BOM
    expect(lines[1]).toContain(',req_1,chatcmpl-abc,200,,gpt-4o,')
    expect(lines[2]).toContain(',req_2,,,,gpt-4o,')
    // a list that names no such column writes neither
    expect(usageCsv([row(1, { response_id: 'x' })]).slice(1).startsWith('时间,请求ID,会话ID,模型')).toBe(true)
  })

  it('every list writes the session id (the conversation) after the ids', () => {
    const lines = usageCsv([row(1, { session_id: 'chat-42' }), row(2, { session_id: null })], ['response']).trim().split('\r\n')
    expect(lines[1]).toContain(',req_1,,,chat-42,gpt-4o,')
    expect(lines[2]).toContain(',req_2,,,,gpt-4o,')
  })

  it('key names are written as typed (the backend stores them html-escaped), then quoted for CSV', () => {
    const text = usageCsv([row(1, { api_key: { id: 1, name: 'R&amp;D &lt;team&gt;' } }), row(2, { api_key: { id: 2, name: 'say &#34;hi&#34;, &#39;x&#39;' } })])
    const lines = text.trim().split('\r\n')
    expect(lines[1]).toContain('gpt-4o,R&D <team>,')
    expect(lines[2]).toContain(`gpt-4o,"say ""hi"", 'x'",`)
    expect(text).not.toMatch(/&amp;|&lt;|&#34;|&#39;/)
  })
})

describe('collectUsageRows', () => {
  const paged = (total: number, size: number): UsageSource => ({
    scope: 'mine',
    paging: 'page',
    range,
    maxPageSize: size,
    list: vi.fn(async (q) => {
      const from = (q.page - 1) * q.pageSize
      return { items: Array.from({ length: Math.max(0, Math.min(q.pageSize, total - from)) }, (_, i) => row(from + i + 1)), total }
    })
  })

  it('pages with the largest page size until everything is read, reporting progress', async () => {
    const src = paged(2500, 1000)
    const seen: Array<[number, number | null]> = []
    const res = await collectUsageRows(src, { ...filters }, { onProgress: (d, t) => seen.push([d, t]) })
    expect(res.rows).toHaveLength(2500)
    expect(res.capped).toBe(false)
    expect((src.list as ReturnType<typeof vi.fn>).mock.calls.map((c) => [c[0].page, c[0].pageSize])).toEqual([[1, 1000], [2, 1000], [3, 1000]])
    expect(seen).toEqual([[1000, 2500], [2000, 2500], [2500, 2500]])
  })

  it('stops at the cap and says the set was cut', async () => {
    const res = await collectUsageRows(paged(2500, 1000), { ...filters }, { cap: 1500 })
    expect(res.rows).toHaveLength(1500)
    expect(res.capped).toBe(true)
  })

  it('exactly the cap is not "capped"', async () => {
    const res = await collectUsageRows(paged(1000, 1000), { ...filters }, { cap: 1000 })
    expect(res.rows).toHaveLength(1000)
    expect(res.capped).toBe(false)
  })

  it('follows cursors for a keyset source (total unknown) and respects the cap there too', async () => {
    const calls: Array<string | null> = []
    const src: UsageSource = {
      scope: 'mine',
      paging: 'cursor',
      range,
      maxPageSize: 100,
      list: async (q) => {
        calls.push(q.cursor)
        const from = q.cursor ? Number(q.cursor) : 0
        return { items: Array.from({ length: 100 }, (_, i) => row(from + i + 1)), nextCursor: String(from + 100) }
      }
    }
    const res = await collectUsageRows(src, { ...filters }, { cap: 250 })
    expect(calls).toEqual([null, '100', '200'])
    expect(res.rows).toHaveLength(250)
    expect(res.capped).toBe(true)
  })

  it('the hard cap is 20,000 rows', () => {
    expect(EXPORT_ROW_CAP).toBe(20000)
  })

  it('a cancelled export throws AbortError and reads no further page', async () => {
    const ac = new AbortController()
    const src = paged(5000, 1000)
    const run = collectUsageRows(src, { ...filters }, { signal: ac.signal, onProgress: () => ac.abort() })
    await expect(run).rejects.toMatchObject({ name: 'AbortError' })
    expect((src.list as ReturnType<typeof vi.fn>).mock.calls).toHaveLength(1)
  })

  it('rows that come back on the next page (new calls shifted the offsets) are written once', async () => {
    // Newest first, ids 10..1. Two new rows (12, 11) are recorded after page 1 was read: page 2 starts two rows early.
    const pages: Record<number, number[]> = { 1: [10, 9, 8, 7], 2: [8, 7, 6, 5], 3: [4, 3, 2, 1] }
    const totals: Record<number, number> = { 1: 10, 2: 12, 3: 12 }
    const src: UsageSource = { scope: 'mine', paging: 'page', range, maxPageSize: 4, list: vi.fn(async (q) => ({ items: pages[q.page].map((id) => row(id)), total: totals[q.page] })) }
    const seen: Array<[number, number | null]> = []
    const res = await collectUsageRows(src, { ...filters }, { onProgress: (d, t) => seen.push([d, t]) })
    expect(res.rows.map((r) => r.id)).toEqual([10, 9, 8, 7, 6, 5, 4, 3, 2, 1])
    expect(new Set(res.rows.map((r) => r.id)).size).toBe(res.rows.length)
    expect((src.list as ReturnType<typeof vi.fn>).mock.calls.map((c) => c[0].page)).toEqual([1, 2, 3])
    expect(seen.map((s) => s[0])).toEqual([4, 6, 10]) // progress counts rows of the file, not rows received
    expect(res.partial).toBe(false)
  })

  it('a cursor source that repeats a row is de-duplicated too', async () => {
    const src: UsageSource = {
      scope: 'mine',
      paging: 'cursor',
      range,
      maxPageSize: 2,
      list: async (q) => (q.cursor === null ? { items: [row(3), row(2)], nextCursor: 'a' } : { items: [row(2), row(1)], nextCursor: null })
    }
    expect((await collectUsageRows(src, { ...filters })).rows.map((r) => r.id)).toEqual([3, 2, 1])
  })
})

describe('collectUsageRows: 429 (fake timers)', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  const limited = (retryAfter?: number) => ({ status: 429, code: 429, message: 'too many requests', retry_after_seconds: retryAfter })
  /** 3 pages of 2 rows (ids 1..6); `plan[page]` is the list of answers that page gives before it succeeds. */
  function source(plan: Record<number, unknown[]>) {
    const calls: number[] = []
    const src: UsageSource = {
      scope: 'mine',
      paging: 'page',
      range,
      maxPageSize: 2,
      list: async (q) => {
        calls.push(q.page)
        const fail = plan[q.page]?.shift()
        if (fail) throw fail
        return { items: [row(q.page * 2 - 1), row(q.page * 2)], total: 6 }
      }
    }
    return { src, calls }
  }

  it('waits Retry-After and reads the same page again; the rows read before are kept', async () => {
    const { src, calls } = source({ 2: [limited(7)] })
    const waits: number[] = []
    const progress: number[] = []
    const run = collectUsageRows(src, { ...filters }, { onWait: (s) => waits.push(s), onProgress: (d) => progress.push(d) })
    await vi.advanceTimersByTimeAsync(0)
    expect(calls).toEqual([1, 2])
    expect(waits).toEqual([7])
    await vi.advanceTimersByTimeAsync(6999)
    expect(calls).toEqual([1, 2]) // not before the server said
    await vi.advanceTimersByTimeAsync(1)
    const res = await run
    expect(calls).toEqual([1, 2, 2, 3])
    expect(res.rows.map((r) => r.id)).toEqual([1, 2, 3, 4, 5, 6])
    expect(res).toMatchObject({ partial: false, capped: false })
    expect(progress).toEqual([2, 4, 6])
  })

  it('the wait is capped at 60 s, is 60 s without a Retry-After, and at least 1 s', async () => {
    const { src, calls } = source({ 1: [limited(3600), limited(undefined), limited(0)] })
    const waits: number[] = []
    const run = collectUsageRows(src, { ...filters }, { onWait: (s) => waits.push(s) })
    await vi.advanceTimersByTimeAsync(59_999)
    expect(calls).toEqual([1])
    await vi.advanceTimersByTimeAsync(1)
    expect(calls).toEqual([1, 1])
    await vi.advanceTimersByTimeAsync(60_000)
    expect(calls).toEqual([1, 1, 1])
    await vi.advanceTimersByTimeAsync(999)
    expect(calls).toEqual([1, 1, 1])
    await vi.advanceTimersByTimeAsync(1)
    expect((await run).rows).toHaveLength(6)
    expect(waits).toEqual([60, 60, 1])
  })

  it('gives up after 5 consecutive 429s on one page and returns what was read as partial', async () => {
    const { src, calls } = source({ 2: [limited(1), limited(1), limited(1), limited(1), limited(1), limited(1)] })
    const waits: number[] = []
    const run = collectUsageRows(src, { ...filters }, { onWait: (s) => waits.push(s) })
    await vi.advanceTimersByTimeAsync(10_000)
    const res = await run
    expect(calls).toEqual([1, 2, 2, 2, 2, 2]) // five refusals of page 2, no sixth try
    expect(waits).toEqual([1, 1, 1, 1])
    expect(res.partial).toBe(true)
    expect(res.capped).toBe(false)
    expect(res.rows.map((r) => r.id)).toEqual([1, 2])
  })

  it('the count is per page: four refusals on each of two pages still finish', async () => {
    const { src, calls } = source({ 1: [limited(1), limited(1), limited(1), limited(1)], 3: [limited(1), limited(1), limited(1), limited(1)] })
    const run = collectUsageRows(src, { ...filters })
    await vi.advanceTimersByTimeAsync(10_000)
    const res = await run
    expect(res.partial).toBe(false)
    expect(res.rows).toHaveLength(6)
    expect(calls).toEqual([1, 1, 1, 1, 1, 2, 3, 3, 3, 3, 3])
  })

  it('refused before anything was read: the 429 is the error (there is nothing to offer)', async () => {
    const { src, calls } = source({ 1: [limited(1), limited(1), limited(1), limited(1), limited(1)] })
    const run = collectUsageRows(src, { ...filters })
    const failed = expect(run).rejects.toMatchObject({ status: 429 })
    await vi.advanceTimersByTimeAsync(10_000)
    await failed
    expect(calls).toEqual([1, 1, 1, 1, 1])
  })

  it('cancelling during the wait ends it at once with AbortError; the page is not read again', async () => {
    const ac = new AbortController()
    const { src, calls } = source({ 2: [limited(30)] })
    const run = collectUsageRows(src, { ...filters }, { signal: ac.signal })
    const failed = expect(run).rejects.toMatchObject({ name: 'AbortError' })
    await vi.advanceTimersByTimeAsync(5000)
    ac.abort()
    await failed
    await vi.advanceTimersByTimeAsync(60_000)
    expect(calls).toEqual([1, 2])
    expect(vi.getTimerCount()).toBe(0)
  })

  it('a cursor source: the refused page is asked again with the same cursor, and giving up keeps the pages before', async () => {
    const cursors: Array<string | null> = []
    let refusals = 1
    const src: UsageSource = {
      scope: 'mine',
      paging: 'cursor',
      range,
      maxPageSize: 2,
      list: async (q) => {
        cursors.push(q.cursor)
        if (q.cursor === 'c2' && refusals-- > 0) throw limited(2)
        const from = q.cursor ? Number(q.cursor.slice(1)) : 0
        return { items: [row(from + 1), row(from + 2)], nextCursor: from < 4 ? `c${from + 2}` : null }
      }
    }
    const run = collectUsageRows(src, { ...filters })
    await vi.advanceTimersByTimeAsync(2000)
    const res = await run
    expect(cursors).toEqual([null, 'c2', 'c2', 'c4'])
    expect(res.rows.map((r) => r.id)).toEqual([1, 2, 3, 4, 5, 6])
    expect(res.partial).toBe(false)

    cursors.length = 0
    refusals = 99
    const second = collectUsageRows(src, { ...filters })
    await vi.advanceTimersByTimeAsync(20_000)
    const partial = await second
    expect(cursors).toEqual([null, 'c2', 'c2', 'c2', 'c2', 'c2'])
    expect(partial).toMatchObject({ partial: true, capped: false })
    expect(partial.rows.map((r) => r.id)).toEqual([1, 2])
  })

  it('any other failure ends the export at once, without a wait or a retry: the pages before are kept as partial, with the error', async () => {
    const failure = { status: 500, message: 'boom' }
    const { src, calls } = source({ 2: [failure] })
    const waits: number[] = []
    const res = await collectUsageRows(src, { ...filters }, { onWait: (s) => waits.push(s) })
    expect(calls).toEqual([1, 2])
    expect(waits).toEqual([])
    expect(res.partial).toBe(true)
    expect(res.capped).toBe(false)
    expect(res.error).toBe(failure)
    expect(res.rows.map((r) => r.id)).toEqual([1, 2])
  })

  it('a failure before anything was read is thrown (there is nothing to offer)', async () => {
    const { src, calls } = source({ 1: [{ status: 500, message: 'boom' }] })
    await expect(collectUsageRows(src, { ...filters })).rejects.toMatchObject({ status: 500 })
    expect(calls).toEqual([1])
  })

  it('a give-up after five 429s carries the 429 as its error', async () => {
    const { src } = source({ 2: [limited(1), limited(1), limited(1), limited(1), limited(1)] })
    const run = collectUsageRows(src, { ...filters })
    await vi.advanceTimersByTimeAsync(10_000)
    expect(await run).toMatchObject({ partial: true, error: { status: 429 } })
  })
})

describe('collectUsageRows: a source that fills its rows afterwards (the own list\'s response id and status)', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  const limited = (retryAfter?: number) => ({ status: 429, code: 429, message: 'too many requests', retry_after_seconds: retryAfter })
  /** 3 pages of 2 rows (ids 1..6); `plan[page]` is the list of failures the filling of that page gives first. */
  function source(plan: Record<number, unknown[]>, enrich?: UsageSource['enrich']) {
    const listed: number[] = []
    const filled: number[] = []
    /** The `answered` map each filling was handed. */
    const maps: Array<Map<string, unknown> | undefined> = []
    const src: UsageSource = {
      scope: 'mine',
      paging: 'page',
      range,
      maxPageSize: 2,
      list: async (q) => {
        listed.push(q.page)
        return { items: [row(q.page * 2 - 1), row(q.page * 2)], total: 6 }
      },
      enrich:
        enrich ??
        (async (items, _signal, answered) => {
          const page = items[1].id / 2
          filled.push(page)
          maps.push(answered)
          // the first row is answered before the failure; a retry finds it in the map
          if (!answered?.has(items[0].request_id)) answered?.set(items[0].request_id, true)
          const fail = plan[page]?.shift()
          if (fail) throw fail
          return items.map((r) => ({ ...r, response_id: `resp_${r.id}`, status_code: 200 }))
        })
    }
    return { src, listed, filled, maps }
  }

  it('every page is filled before it counts: no row of the file lacks them', async () => {
    const { src, listed, filled } = source({})
    const res = await collectUsageRows(src, { ...filters })
    expect([listed, filled]).toEqual([
      [1, 2, 3],
      [1, 2, 3]
    ])
    expect(res.rows.map((r) => `${r.response_id}:${r.status_code}`)).toEqual([1, 2, 3, 4, 5, 6].map((i) => `resp_${i}:200`))
    expect(usageCsv(res.rows, ['response']).split('\r\n')[1]).toContain(',req_1,resp_1,200,')
  })

  it('a 429 of the filling waits Retry-After and fills the same page again, without reading it again, keeping what was answered', async () => {
    const { src, listed, filled, maps } = source({ 2: [limited(3)] })
    const waits: number[] = []
    const run = collectUsageRows(src, { ...filters }, { onWait: (s) => waits.push(s) })
    await vi.advanceTimersByTimeAsync(0)
    expect(waits).toEqual([3])
    await vi.advanceTimersByTimeAsync(3000)
    const res = await run
    expect(listed).toEqual([1, 2, 3])
    expect(filled).toEqual([1, 2, 2, 3])
    // the retry of page 2 is handed the map of its first try (with its answer in it); each page starts a new one
    expect(maps[2]).toBe(maps[1])
    expect([...maps[2]!.keys()]).toEqual(['req_3'])
    expect(new Set(maps).size).toBe(3)
    expect(res.partial).toBe(false)
    expect(res.rows.every((r) => r.response_id)).toBe(true)
  })

  it('a filling that fails ends the export as partial with its error: the pages before, never a page of blanks', async () => {
    const failure = { status: 500, message: 'boom' }
    const { src, listed } = source({ 2: [failure] })
    const res = await collectUsageRows(src, { ...filters })
    expect(listed).toEqual([1, 2])
    expect(res).toMatchObject({ partial: true, capped: false, error: failure })
    expect(res.rows.map((r) => r.id)).toEqual([1, 2])
    expect(res.rows.every((r) => r.response_id)).toBe(true)
  })

  it('cancelled while a page is being filled: AbortError, and nothing further is read', async () => {
    const ac = new AbortController()
    const { src, listed } = source({}, (_items, signal) => new Promise((_resolve, reject) => signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')), { once: true })))
    const run = collectUsageRows(src, { ...filters }, { signal: ac.signal })
    const failed = expect(run).rejects.toMatchObject({ name: 'AbortError' })
    await vi.advanceTimersByTimeAsync(0)
    ac.abort()
    await failed
    await vi.advanceTimersByTimeAsync(60_000)
    expect(listed).toEqual([1])
  })
})

describe('downloadText', () => {
  it('keeps the object URL for 10 s: revoking it at once cancels the download in some browsers', () => {
    vi.useFakeTimers()
    try {
      URL.createObjectURL = vi.fn(() => 'blob:mock') as never
      const revoke = (URL.revokeObjectURL = vi.fn())
      const clicked = vi.spyOn(HTMLElement.prototype, 'click').mockImplementation(() => {})
      downloadText('a.csv', 'x')
      expect(clicked).toHaveBeenCalledTimes(1)
      vi.advanceTimersByTime(9999)
      expect(revoke).not.toHaveBeenCalled()
      vi.advanceTimersByTime(1)
      expect(revoke).toHaveBeenCalledWith('blob:mock')
    } finally {
      vi.restoreAllMocks()
      vi.useRealTimers()
    }
  })
})

describe('UsageRecordsPanel export (real mock backend)', () => {
  let cap: ReturnType<typeof captureRequests>
  let blobs: Blob[]
  let clicks: Array<{ download: string }>

  beforeEach(() => {
    useToast().clear()
    blobs = []
    clicks = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    URL.revokeObjectURL = vi.fn()
    // Only the download link is swallowed; every other element keeps its real click.
    const realClick = HTMLElement.prototype.click
    vi.spyOn(HTMLElement.prototype, 'click').mockImplementation(function (this: HTMLElement) {
      if (this instanceof HTMLAnchorElement && this.download) clicks.push({ download: this.download })
      else realClick.call(this)
    })
  })
  afterEach(() => {
    cap?.stop()
    cleanup()
    vi.restoreAllMocks()
  })

  async function open(props: Record<string, unknown> = {}, url = '/usage') {
    const { pinia } = await loginAs('bob@gatex.dev', 0)
    cap = captureRequests()
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/usage', component: UsageRecordsPanel, props: () => ({ source: ownUsageSource, fields: usageFields, ...props }) }] })
    await router.push(url)
    mountReal(RouterView, { global: { plugins: [router, pinia] } })
    // Rows are in and the export button is usable (it stays disabled while the first page loads).
    await waitFor(() => !!$('[data-test=export]') && !($('[data-test=export]') as HTMLButtonElement).disabled)
    await flushPromises()
  }
  const listCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === '/usage')

  it('exports the filtered set by paging the list endpoint at 1000 and downloads the CSV', async () => {
    await open()
    const before = listCalls().length
    click($('[data-test=export]'))
    await waitFor(() => blobs.length === 1)
    const exportCalls = listCalls().slice(before)
    expect(exportCalls).toHaveLength(1) // 57 rows fit one page of 1000
    expect(exportCalls[0].params).toMatchObject({ page: 1, page_size: 1000, sort_order: 'desc' })
    const text = await readBlob(blobs[0])
    // FileReader drops the BOM; usageCsv's own test pins it. The response id and status are GateX's lookup.
    expect(text.startsWith('时间,请求ID,响应ID,状态码,会话ID,模型')).toBe(true)
    expect(text).toMatch(/,req_4_\d{4},(chatcmpl-|msg_|resp_)\w+,200,/)
    // the mock's own calls: the newest seven are one conversation
    expect(text).toMatch(/,req_4_0001,(chatcmpl-|msg_|resp_)\w+,200,chat-4,/)
    // header + every record of the default range (the mock spans a little more than seven days)
    const { total } = await listUsageRecords({ ...listCalls()[0].params, page: 1, page_size: 1 })
    expect(total).toBeGreaterThan(40)
    expect(text.trim().split('\r\n')).toHaveLength(total + 1)
    expect(clicks[0].download).toMatch(/^调用明细-\d{4}-\d{2}-\d{2}至\d{4}-\d{2}-\d{2}\.csv$/)
    await waitFor(() => useToast().toasts.value.some((x) => x.message === `已导出 ${total} 行`))
    expect($('[data-test=export-note]')).toBeNull()
  })

  it('exports under the applied filters, not the draft', async () => {
    await open({}, '/usage?model=gpt-4o&kind=stream')
    const before = listCalls().length
    click($('[data-test=export]'))
    await waitFor(() => listCalls().length > before)
    expect(listCalls()[before].params).toMatchObject({ model: 'gpt-4o', request_type: 'stream', page_size: 1000, timezone: expect.any(String) })
    await waitFor(() => blobs.length === 1)
    const lines = (await readBlob(blobs[0])).trim().split('\r\n').slice(1)
    expect(lines.length).toBeGreaterThan(0)
    expect(lines.every((l) => l.includes(',gpt-4o,') && l.includes(',流式,'))).toBe(true)
  })

  it('a row cap smaller than the set cuts the file and says so', async () => {
    await open({ exportCap: 30 })
    click($('[data-test=export]'))
    await waitFor(() => blobs.length === 1)
    const text = await readBlob(blobs[0])
    expect(text.trim().split('\r\n')).toHaveLength(31)
    await waitFor(() => !!$('[data-test=export-note]'))
    expect($('[data-test=export-note]')!.textContent).toBe('范围内的记录超过 30 行，文件只含最新的 30 行。')
  })

  it('shows progress while paging and can be cancelled: no file, no further page', async () => {
    await open({ exportCap: 3000 })
    const exportWidth = $('[data-test=export]')!.className.match(/\bw-\[\d+px\]/)?.[0]
    expect(exportWidth).toBeTruthy()
    setMockFault({ method: 'GET', path: '/usage', delayMs: 300, times: 1 })
    click($('[data-test=export]'))
    await waitFor(() => !!$('[data-test=export-progress]') || !!$('[data-test=export-cancel]'))
    expect($('[data-test=export-cancel]')).not.toBeNull()
    expect(($('[data-test=export]'))).toBeNull() // the button is replaced while exporting
    // ...by 取消导出 of the same width; the progress, whose text changes as it runs, is said in the table card
    expect($('[data-test=export-cancel]')!.className).toContain(exportWidth)
    expect($('[data-test=usage-table] [data-test=export-progress]')).not.toBeNull()
    click($('[data-test=export-cancel]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.message === '导出已取消'))
    expect(blobs).toHaveLength(0)
    expect($('[data-test=export]')).not.toBeNull()
  })

  /** Pages of 20 so the 57 mock rows need three requests. */
  const small: UsageSource = { ...ownUsageSource, maxPageSize: 20 }
  const tooMany = (retryAfter: string, times: number) => {
    setMockFault({ method: 'GET', path: '/usage', times: 1 }) // the first page of the export passes
    setMockFault({ method: 'GET', path: '/usage', status: 429, body: { code: 429, message: 'too many requests' }, headers: { 'retry-after': retryAfter }, times })
  }
  const exportPages = (before: number) => listCalls().slice(before).map((c) => c.params.page)

  it('a 429 in the middle: the wait shows in the progress text, the page is read again and the file is complete', async () => {
    await open({ source: small })
    const { total } = await listUsageRecords({ ...listCalls()[0].params, page: 1, page_size: 1 })
    const before = listCalls().length
    tooMany('7', 1)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      click($('[data-test=export]'))
      await vi.advanceTimersByTimeAsync(10)
      await flushPromises()
      expect(exportPages(before)).toEqual([1, 2])
      expect($('[data-test=export-progress]')!.textContent).toBe('请求过于频繁，7 秒后继续 · 已导出 20 行')
      expect($('[data-test=export-cancel]')).not.toBeNull()
      expect(blobs).toHaveLength(0)
      await vi.advanceTimersByTimeAsync(6900)
      expect(exportPages(before)).toEqual([1, 2])
      await vi.advanceTimersByTimeAsync(200)
      await flushPromises()
      await vi.advanceTimersByTimeAsync(10)
      await flushPromises()
    } finally {
      vi.useRealTimers()
    }
    await waitFor(() => blobs.length === 1)
    expect(exportPages(before)).toEqual([1, 2, 2, 3])
    expect(listCalls().slice(before).every((c) => c.params.page_size === 20)).toBe(true)
    expect((await readBlob(blobs[0])).trim().split('\r\n')).toHaveLength(total + 1)
    expect(clicks[0].download).not.toContain('不完整')
    expect($('[data-test=export-partial]')).toBeNull()
  })

  it('five 429s on one page: nothing is downloaded by itself; what was read is offered as a file named incomplete', async () => {
    await open({ source: small })
    const before = listCalls().length
    tooMany('3', 5)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      click($('[data-test=export]'))
      for (let i = 0; i < 6; i++) {
        await vi.advanceTimersByTimeAsync(3010)
        await flushPromises()
      }
    } finally {
      vi.useRealTimers()
    }
    await waitFor(() => !!$('[data-test=export-partial]'))
    expect(exportPages(before)).toEqual([1, 2, 2, 2, 2, 2])
    expect(blobs).toHaveLength(0)
    expect($('[data-test=export-partial]')!.textContent).toContain('请求过于频繁，导出已中断，只取得最新的 20 行。')
    expect($('[data-test=export]')).not.toBeNull() // the export can be started again
    expect(useToast().toasts.value.some((x) => x.type === 'success')).toBe(false)

    click($('[data-test=export-partial-download]'))
    await waitFor(() => blobs.length === 1)
    expect(clicks[0].download).toMatch(/^调用明细-\d{4}-\d{2}-\d{2}至\d{4}-\d{2}-\d{2}-不完整\.csv$/)
    expect((await readBlob(blobs[0])).trim().split('\r\n')).toHaveLength(21)
    expect(listCalls()).toHaveLength(before + 6) // the download reads nothing again

    // a new export replaces the offer
    click($('[data-test=export]'))
    await waitFor(() => blobs.length === 2)
    expect($('[data-test=export-partial]')).toBeNull()
  })

  it('a wait for the rate limit can be cancelled', async () => {
    await open({ source: small })
    const before = listCalls().length
    tooMany('60', 5)
    click($('[data-test=export]'))
    await waitFor(() => !!$('[data-test=export-progress]') && $('[data-test=export-progress]')!.textContent!.includes('60 秒后继续'))
    click($('[data-test=export-cancel]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.message === '导出已取消'))
    expect(exportPages(before)).toEqual([1, 2])
    expect(blobs).toHaveLength(0)
    expect($('[data-test=export-partial]')).toBeNull()
    expect($('[data-test=export]')).not.toBeNull()
  })

  it('a failed page reports the error and downloads nothing', async () => {
    await open()
    setMockFault({ method: 'GET', path: '/usage', status: 500, body: { code: 500, message: 'x', reason: 'INTERNAL_ERROR' }, times: 1 })
    click($('[data-test=export]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.type === 'error'))
    expect(blobs).toHaveLength(0)
    expect(btn('导出 CSV')).toBeTruthy()
  })

  const EXTRAS = '/gatex/team/me/usage-extras'
  const extrasCalls = () => cap.calls.filter((c) => c.method === 'GET' && c.url === EXTRAS)
  /** The table's own lookup has answered (so a fault set next is the export's). */
  const tableFilled = () => waitFor(() => extrasCalls().length >= 1 && !!$('[data-test=usage-table] [data-col=status] [data-test=status-code]'))

  it('the response id lookup fails in the middle: the file is offered as incomplete, with the pages that were filled', async () => {
    await open({ source: small })
    await tableFilled()
    const before = extrasCalls().length
    setMockFault({ method: 'GET', path: EXTRAS, times: 1 }) // the first page's lookup passes
    setMockFault({ method: 'GET', path: EXTRAS, status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=export]'))
    await waitFor(() => !!$('[data-test=export-partial]'))
    expect(extrasCalls().length - before).toBe(2)
    expect(blobs).toHaveLength(0)
    expect($('[data-test=export-partial]')!.textContent).toContain('导出中断：boom。只取得最新的 20 行。')
    click($('[data-test=export-partial-download]'))
    await waitFor(() => blobs.length === 1)
    const lines = (await readBlob(blobs[0])).trim().split('\r\n')
    expect(lines).toHaveLength(21)
    expect(lines.slice(1).some((l) => /,req_4_\d{4},(chatcmpl-|msg_|resp_)\w+,200,/.test(l))).toBe(true)
  })

  it('cancelled while a page\'s response ids are looked up: no file, nothing read further', async () => {
    await open({ source: small })
    await tableFilled()
    const before = listCalls().length
    const lookups = extrasCalls().length
    setMockFault({ method: 'GET', path: EXTRAS, delayMs: 2000, times: 1 })
    click($('[data-test=export]'))
    await waitFor(() => extrasCalls().length > lookups && !!$('[data-test=export-cancel]'))
    click($('[data-test=export-cancel]'))
    await waitFor(() => useToast().toasts.value.some((x) => x.message === '导出已取消'))
    expect(extrasCalls().at(-1)!.signal!.aborted).toBe(true)
    expect(listCalls().length - before).toBe(1)
    expect(blobs).toHaveLength(0)
    expect($('[data-test=export-partial]')).toBeNull()
  })
})
