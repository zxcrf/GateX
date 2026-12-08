import { afterEach, describe, expect, it, vi } from 'vitest'
import { RANK_EXPORT_ROWS, type RankingItem, type RankingQuery, type UsageRanking } from '@/api/usageRanking'
import { NO_LATENCY } from '@/api/mock/rankingData'
import { csvText, RATE_LIMIT_MAX_HITS } from '@/utils/exportFile'
import { exportCut, exportFileName, rankingRows, readRankingExport, safeFileName } from '../parts/rankingExport'

const ZONE = 'Asia/Shanghai'

const zero = { requests: 0, input_tokens: 0, output_tokens: 0, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 0, cost: 0 }

function item(over: Partial<RankingItem> = {}): RankingItem {
  return {
    ...zero,
    rank: 1,
    known: true,
    member_id: 7,
    native_user_id: 70,
    gatex_user_id: 700,
    email: 'alice@gatex.dev',
    display_name: 'Alice',
    member_status: 'active',
    member_purged: false,
    team_id: 2,
    team_code: 'rd',
    team_name: '研发中心',
    team_deleted: false,
    cache_hit_rate: null,
    last_used_at: null,
    latency: NO_LATENCY,
    usage_requests: 0,
    isl: null,
    prefill_isl: null,
    osl: null,
    ...over
  }
}

function ranking(items: RankingItem[], over: Partial<UsageRanking> = {}): UsageRanking {
  return {
    dim: 'user',
    items,
    total: items.length,
    all: items.length,
    active: items.length,
    page: 1,
    page_size: RANK_EXPORT_ROWS,
    sort_by: 'total_tokens',
    sort_order: 'desc',
    totals: { ...zero },
    unlisted: { ...zero },
    ...over
  }
}

const rateLimited = (seconds?: number) => Object.assign(new Error('slow down'), { status: 429, retry_after_seconds: seconds })

afterEach(() => {
  vi.useRealTimers()
})

describe('readRankingExport', () => {
  it('reads one page of RANK_EXPORT_ROWS in the query given', async () => {
    const load = vi.fn(async (_q: RankingQuery) => ranking([item()]))
    await readRankingExport(load, { dim: 'key', q: 'x', usage: 'idle', sort_by: 'cost', sort_order: 'asc' }, { signal: new AbortController().signal })
    expect(load).toHaveBeenCalledTimes(1)
    expect(load.mock.calls[0][0]).toEqual({ dim: 'key', q: 'x', usage: 'idle', sort_by: 'cost', sort_order: 'asc', page: 1, page_size: RANK_EXPORT_ROWS })
  })

  it('waits out a 429 as Retry-After says, and asks the same read again', async () => {
    vi.useFakeTimers()
    let n = 0
    const load = vi.fn(async () => {
      if (n++ === 0) throw rateLimited(3)
      return ranking([item()])
    })
    const waits: number[] = []
    const p = readRankingExport(load, {}, { signal: new AbortController().signal, onWait: (s) => waits.push(s) })
    await vi.advanceTimersByTimeAsync(2900)
    expect(load).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(200)
    await expect(p).resolves.toMatchObject({ total: 1 })
    expect(load).toHaveBeenCalledTimes(2)
    // the wait is said, and unsaid when the read is asked again
    expect(waits).toEqual([3, 0])
  })

  it(`gives up after ${RATE_LIMIT_MAX_HITS} refusals in a row; any other failure ends it at once`, async () => {
    vi.useFakeTimers()
    const load = vi.fn(async () => {
      throw rateLimited(1)
    })
    const p = readRankingExport(load, {}, { signal: new AbortController().signal })
    const seen = p.catch((e: unknown) => e)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(await seen).toMatchObject({ status: 429 })
    expect(load).toHaveBeenCalledTimes(RATE_LIMIT_MAX_HITS)
    const boom = vi.fn(async () => {
      throw Object.assign(new Error('boom'), { status: 500 })
    })
    await expect(readRankingExport(boom, {}, { signal: new AbortController().signal })).rejects.toMatchObject({ status: 500 })
    expect(boom).toHaveBeenCalledTimes(1)
  })

  it('a cancel during the wait ends it with AbortError, without another read', async () => {
    vi.useFakeTimers()
    const load = vi.fn(async () => {
      throw rateLimited(30)
    })
    const c = new AbortController()
    const p = readRankingExport(load, {}, { signal: c.signal })
    const seen = p.catch((e: unknown) => e)
    await vi.advanceTimersByTimeAsync(1000)
    c.abort()
    expect(await seen).toMatchObject({ name: 'AbortError' })
    await vi.advanceTimersByTimeAsync(60_000)
    expect(load).toHaveBeenCalledTimes(1)
  })
})

describe('rankingRows', () => {
  it('writes every column of the user dimension as raw numbers, with the member state of each row', async () => {
    const rows = rankingRows(
      'user',
      ranking([
        item({
          requests: 1234567,
          input_tokens: 100,
          cache_creation_tokens: 20,
          cache_read_tokens: 30,
          output_tokens: 5,
          total_tokens: 155,
          cost: 0.123456,
          cache_hit_rate: 0.19354,
          latency: { ...NO_LATENCY, ttft_samples: 9, ttft_p50_ms: 812.4, ttft_p75_ms: 1000, ttft_p90_ms: 1500, ttft_p95_ms: 2000.6, ttft_p99_ms: 4000, tpot_samples: 7, tpot_p50_ms: 33.33, tpot_p99_ms: 61.06, stream_requests: 8 },
          usage_requests: 1234560,
          isl: 1500.04,
          prefill_isl: 120.55,
          osl: 3.33
        }),
        item({ rank: 2, known: false, member_id: 0, display_name: '', email: 'up@x.test', member_status: '', team_code: '', team_name: '' }),
        item({ rank: 3, known: false, member_purged: true, member_status: 'removed' }),
        item({ rank: 4, known: false, team_deleted: true }),
        item({ rank: 5, member_status: 'disabled', last_used_at: '2026-11-30T23:30:00Z' })
      ]),
      true,
      ZONE
    )
    expect(rows[0]).toEqual([
      '排名', '成员', '邮箱', '成员状态', '团队', '团队编码', '请求数', '总输入 Token', '未缓存输入 Token', '缓存写入 Token', '缓存命中 Token', '输出 Token', '总 Token', '费用', '缓存命中率(%)', '最近使用(UTC+8)',
      '首 Token P50(ms)', '首 Token P75(ms)', '首 Token P90(ms)', '首 Token P95(ms)', '首 Token P99(ms)', '首 Token 样本数',
      'TPOT P50(ms)', 'TPOT P75(ms)', 'TPOT P90(ms)', 'TPOT P95(ms)', 'TPOT P99(ms)', 'TPOT 样本数', '流式请求数',
      '有用量的请求数', 'ISL(Token)', 'Prefill ISL(Token)', 'OSL(Token)'
    ])
    // every percentile of both latencies (TPOT to a tenth of a millisecond), their samples, and the request shape
    expect(rows[1]).toEqual([1, 'Alice', 'alice@gatex.dev', '正常', '研发中心', 'rd', 1234567, 150, 100, 20, 30, 5, 155, 0.123456, 19.35, '', 812, 1000, 1500, 2001, 4000, 9, 33.3, null, null, null, 61.1, 7, 8, 1234560, 1500, 120.6, 3.3])
    // a row without a sample: blanks, not zeros
    expect(rows[2].slice(16, 22)).toEqual([null, null, null, null, null, 0])
    // the time in the zone the header names, whatever the browser's
    expect(rows[5][15]).toBe('2026-12-01 07:30:00')
    expect(rows.slice(2).map((r) => r[3])).toEqual(['上游用户', '已移除', '团队已删除', '已停用'])
    // nothing unlisted: no extra line
    expect(rows).toHaveLength(6)
  })

  it('writes the key dimension: the name as typed, the masked key, deleted keys; a formula in a name is defused in the file', async () => {
    const rows = rankingRows(
      'key',
      ranking([
        item({ key_id: 9, key_name: '=HYPERLINK(&#34;x&#34;)', masked_key: 'sk-a****wxyz', key_status: 'active', group_name: 'g1', key_created_at: '2026-11-01T02:03:04Z' }),
        item({ rank: 2, key_id: 10, key_name: 'old', masked_key: '', key_deleted: true, group_name: '' })
      ]),
      true,
      ZONE
    )
    expect(rows[0].slice(0, 10)).toEqual(['排名', 'Key 名称', 'Key', 'Key 状态', '成员', '邮箱', '成员状态', '团队', '团队编码', '分组'])
    expect(rows[0].at(-1)).toBe('创建时间(UTC+8)')
    expect(rows[1].at(-1)).toBe('2026-11-01 10:03:04')
    expect(rows[1].slice(0, 4)).toEqual([1, '=HYPERLINK("x")', 'sk-a****wxyz', '正常'])
    expect(rows[1][9]).toBe('g1')
    expect(rows[2][3]).toBe('已删除')
    expect(rows[2][9]).toBe('未分组')
    const text = csvText(rows)
    expect(text.startsWith('\u{feff}排名,')).toBe(true)
    expect(text).toContain(`"'=HYPERLINK(""x"")"`)
    expect(text.endsWith('\r\n')).toBe(true)
  })

  it('adds the team\'s removed members as a last line without a rank, only when the rows are the whole scope', () => {
    const u = { ...zero, requests: 3, input_tokens: 10, output_tokens: 2, total_tokens: 12, cost: 0.5 }
    for (const dim of ['user', 'key'] as const) {
      const all = rankingRows(dim, ranking([item({ key_id: 1 })], { unlisted: u }), true, ZONE)
      expect(all).toHaveLength(3)
      expect(all[2].length).toBe(all[0].length)
      expect(all[2][0]).toBeNull()
      expect(all[2]).toContain('已移除成员')
      expect(all[2][all[0].indexOf('请求数')]).toBe(3)
      expect(all[2][all[0].indexOf('费用')]).toBe(0.5)
      expect(rankingRows(dim, ranking([item()], { unlisted: u }), false, ZONE)).toHaveLength(2)
    }
  })

  it('exportCut: fewer rows than matched; the file name keeps to what every file system takes, the label cut short', () => {
    expect(exportCut(ranking([item()], { total: 6000 }))).toBe(true)
    expect(exportCut(ranking([item()]))).toBe(false)
    expect(safeFileName('用量排行-用户-2026-12-07 10:00至2026-12-07 16:00-a/b.csv')).toBe('用量排行-用户-2026-12-07 10-00至2026-12-07 16-00-a-b.csv')
    expect(safeFileName('a\u0000b\u001fc\u007fd')).toBe('a-b-c-d')
    expect(exportFileName('用户', 'x'.repeat(500))).toBe(`用量排行-用户-${'x'.repeat(120)}.csv`)
  })
})
