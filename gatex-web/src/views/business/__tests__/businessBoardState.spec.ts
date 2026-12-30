/**
 * 运营报表的纯函数层 (views/business/businessBoardState.ts): the address it lives in (its three pivot slicers included), the
 * request a period asks for, the 环比 wording of a running period, the availability without client errors, `null` shown
 * as `—`, the small formatters of the new metrics and the factual 速览. docs/gatex/design/business-token-board.md §8.2.
 *
 * #168 removed the masking of names (real names everywhere; only `masked_key` stays) and the three-ranking CSV: the
 * export is the server's streamed .zip, so nothing here writes a file any more. Issue 200 turned the clicked day into a
 * `days` slicer beside `models` / `task_categories`.
 */
import { describe, expect, it } from 'vitest'
import type { BusinessActivity, BusinessSummary } from '@/api/businessBoard'
import {
  DASH,
  addDays,
  applyPreset,
  availability,
  briefingLines,
  compareLabel,
  compareOf,
  customWindowIssue,
  dailyAverage,
  firstHourEmpty,
  hasCost,
  msText,
  perMillionText,
  presetOf,
  readBoardState,
  scopeOf,
  tokenText,
  tpsText,
  watermarkText,
  windowParams,
  writeBoardState,
  zoneDay,
  type AvailabilityErrors
} from '../businessBoardState'

/** 2026-09, the month of the design document's sample (§4.2), read the second it ended. */
const WINDOW = {
  period: 'month' as const,
  start: '2026-09-01T00:00:00+08:00',
  end: '2026-10-01T00:00:00+08:00',
  effective_end: '2026-10-01T00:00:00+08:00',
  prev_start: '2026-08-01T00:00:00+08:00',
  prev_end: '2026-09-01T00:00:00+08:00',
  prev_effective_end: '2026-09-01T00:00:00+08:00',
  is_partial: false,
  elapsed_days: 30
}

const SUMMARY: BusinessSummary = {
  window: WINDOW,
  timezone: 'Asia/Shanghai',
  snapshot_at: '2026-10-01T02:00:00Z',
  totals: {
    requests: 145639,
    prompt_tokens: 6_600_620_000,
    total_tokens: 7_047_120_000,
    new_input_tokens: 3_120_500_000,
    context_reuse_tokens: 3_480_120_000,
    output_tokens: 446_500_000,
    context_reuse_rate: 0.5272,
    new_input_share: 0.4428,
    context_reuse_share: 0.4938,
    output_share: 0.0634,
    cost: 12450.32,
    avg_duration_ms: 12340.5,
    duration_sample_count: 145400,
    isl: 45_321,
    osl: 3_066,
    ttft_ms: 812,
    ttft_samples: 144100,
    ttft_censored: 512,
    ttft_fast_rate: 0.62,
    ttft_slow_rate: 0.05,
    output_tps: 54.2,
    cost_per_million_tokens: 1.77
  },
  prev_totals: {
    requests: 117900,
    prompt_tokens: 5_300_000_000,
    total_tokens: 5_708_100_000,
    output_tokens: 408_100_000,
    cost: 10085.1,
    isl: 44_000,
    osl: 3_100,
    ttft_ms: 900,
    ttft_samples: 117_000,
    ttft_fast_rate: 0.55,
    ttft_slow_rate: 0.07,
    output_tps: 50.1,
    cost_per_million_tokens: 1.77
  },
  adoption: { active_members: 111, total_members: 163, active_users_total: 114, penetration: 0.681, covered_teams: 15, active_keys: 28, named_keys: 19, distinct_apps: 12 }
}

const ACTIVITY: BusinessActivity = {
  window: WINDOW,
  timezone: 'Asia/Shanghai',
  daily: [{ date: '2026-09-15', requests: 1240, prompt_tokens: 60_000_000, output_tokens: 8_200_000, total_tokens: 68_200_000, cost: 122.4, dau: 18, ttft_ms: 700, ttft_samples: 1200, output_tps: 55 }],
  peak_dau: 38,
  peak_date: '2026-09-15',
  activity_tiers: {
    mode: 'standard',
    tiers: [
      { key: 'low', min_days: 1, max_days: 2, users: 30, share: 0.2703 },
      { key: 'regular', min_days: 3, max_days: 9, users: 46, share: 0.4144 },
      { key: 'high', min_days: 10, max_days: null, users: 35, share: 0.3153 }
    ]
  },
  weekdays: [{ dow: 1, requests: 18200, total_tokens: 970_000_000 }],
  hours: [{ hour: 15, requests: 320, total_tokens: 12_400_000 }],
  peak_hour: 15
}

const OPTS = { platform: true, ownTeam: 7, today: '2026-10-03' }
// `健康` is the approved label of the experience fact (模型体验健康), not a verdict on the usage.
const NO_GUESS = ['平稳', '正常', '良好', '增长', '下降', '趋势', '重度', '建议', '业务价值', '等效', '预计', '可能', '说明业务']

describe('运营报表 · 地址回放 (§8.2-10)', () => {
  it('opens on 本月至今 of the platform with neither a sliced day nor a slicer, and the defaults write a short address', () => {
    const s = readBoardState({}, OPTS)
    expect(s).toEqual({
      scope: 'platform',
      team: 7,
      subtree: true,
      period: 'month',
      date: '2026-10-03',
      start: '2026-10-01',
      end: '2026-10-03',
      models: [],
      taskCategories: [],
      days: [],
      deptIds: [],
      userIds: [],
      apiKeyIds: []
    })
    expect(writeBoardState(s)).toEqual({ period: 'month', date: '2026-10-03' })
  })

  it('reads back every field a refresh has to replay, the three slices included', () => {
    const q = { scope: 'team', team: '12', subtree: '0', period: 'custom', start: '2026-09-01', end: '2026-09-15', models: 'gpt-5,claude-sonnet', task_categories: 'writing,unknown', days: '2026-09-08,2026-09-09' }
    const s = readBoardState(q, OPTS)
    expect(s).toMatchObject({
      scope: 'team',
      team: 12,
      subtree: false,
      period: 'custom',
      start: '2026-09-01',
      end: '2026-09-15',
      models: ['gpt-5', 'claude-sonnet'],
      taskCategories: ['writing', 'unknown'],
      days: ['2026-09-08', '2026-09-09']
    })
    // what the page writes is what a reload reads
    expect(readBoardState(writeBoardState(s), OPTS)).toEqual(s)
    // a team's subtree is on unless the address says off
    expect(writeBoardState({ ...s, subtree: true })).toMatchObject({ scope: 'team', team: '12', period: 'custom', start: '2026-09-01', end: '2026-09-15', days: '2026-09-08,2026-09-09' })
    expect(writeBoardState({ ...s, subtree: true })).not.toHaveProperty('subtree')
  })

  it('leaves an empty slice out of the address, and trims / dedupes what it reads back', () => {
    const s = readBoardState({}, OPTS)
    expect(writeBoardState({ ...s, models: [], taskCategories: [], days: [] })).not.toHaveProperty('models')
    expect(writeBoardState({ ...s, models: [], taskCategories: [], days: [] })).not.toHaveProperty('task_categories')
    expect(writeBoardState({ ...s, models: [], taskCategories: [], days: [] })).not.toHaveProperty('days')
    expect(readBoardState({ models: ' gpt-5 , ,gpt-5,claude ', days: '2026-09-08,' }, OPTS)).toMatchObject({
      models: ['gpt-5', 'claude'],
      days: ['2026-09-08']
    })
  })

  it('reads and writes the identity slicers of issue 201, dropping what the server would refuse', () => {
    const q = { dept_ids: 'self,3,fallback', user_ids: '1002,1002', api_key_ids: '7001,none' }
    const s = readBoardState(q, OPTS)
    expect(s).toMatchObject({ deptIds: ['self', '3', 'fallback'], userIds: ['1002'], apiKeyIds: ['7001', 'none'] })
    expect(writeBoardState(s)).toMatchObject({ dept_ids: 'self,3,fallback', user_ids: '1002', api_key_ids: '7001,none' })
    // 手工改坏的地址只是缩不窄，不会变成 400
    expect(readBoardState({ dept_ids: '0,abc,self,', user_ids: 'x,-1', api_key_ids: '0,none' }, OPTS)).toMatchObject({
      deptIds: ['self'],
      userIds: [],
      apiKeyIds: ['none']
    })
    expect(writeBoardState(readBoardState({}, OPTS))).not.toHaveProperty('dept_ids')
    expect(writeBoardState(readBoardState({}, OPTS))).not.toHaveProperty('user_ids')
    expect(writeBoardState(readBoardState({}, OPTS))).not.toHaveProperty('api_key_ids')
  })

  it('drops a malformed day instead of failing the whole read', () => {
    // a hand-edited address narrows nothing: the other slices still replay
    expect(readBoardState({ days: 'foo,2026-09-08,9/8' }, OPTS).days).toEqual(['2026-09-08'])
    expect(readBoardState({ days: 'foo', models: 'm-a' }, OPTS)).toMatchObject({ days: [], models: ['m-a'] })
  })

  it('folds a legacy day of a shared link into days', () => {
    // before the slicers (issue 200) a trend click wrote `day=YYYY-MM-DD`: the old link still replays
    expect(readBoardState({ day: '2026-09-08' }, OPTS).days).toEqual(['2026-09-08'])
    expect(readBoardState({ day: '2026-09-08', days: '2026-09-09' }, OPTS).days).toEqual(['2026-09-09', '2026-09-08'])
    // and it is written back as a slice, never as day
    expect(writeBoardState(readBoardState({ day: '2026-09-08' }, OPTS))).toMatchObject({ days: '2026-09-08' })
    expect(writeBoardState(readBoardState({ day: '2026-09-08' }, OPTS))).not.toHaveProperty('day')
  })

  it('never puts a team administrator on the platform, and drops what it cannot read', () => {
    expect(readBoardState({ scope: 'platform' }, { ...OPTS, platform: false }).scope).toBe('team')
    expect(readBoardState({ period: 'day', team: 'abc', date: '03/10/2026', day: 'not-a-day' }, OPTS)).toMatchObject({
      period: 'month',
      team: 7,
      date: '2026-10-03',
      days: []
    })
  })
})

describe('运营报表 · 周期与窗口 (§3.1, §8.2-1)', () => {
  const base = readBoardState({}, OPTS)

  it('offers 本月至今 / 上月 / 本周至今 / 自定义 and knows which one is on', () => {
    const mtd = applyPreset(base, 'mtd', OPTS.today)
    expect(mtd).toMatchObject({ period: 'month', date: '2026-10-03' })
    expect(presetOf(mtd, OPTS.today)).toBe('mtd')

    const last = applyPreset(base, 'lastMonth', OPTS.today)
    expect(last).toMatchObject({ period: 'month', date: '2026-09-01' })
    expect(presetOf(last, OPTS.today)).toBe('lastMonth')

    const wtd = applyPreset(base, 'wtd', OPTS.today)
    expect(wtd).toMatchObject({ period: 'week', date: '2026-10-03' })
    expect(presetOf(wtd, OPTS.today)).toBe('wtd')

    const custom = applyPreset(base, 'custom', OPTS.today)
    expect(custom).toMatchObject({ period: 'custom', start: '2026-10-01', end: '2026-10-03' })
    expect(presetOf(custom, OPTS.today)).toBe('custom')

    // a month that is neither this one nor the one before is a period of its own
    expect(presetOf({ ...base, date: '2026-07-04' }, OPTS.today)).toBeNull()
    expect(presetOf({ ...base, period: 'week', date: '2026-09-20' }, OPTS.today)).toBeNull()
  })

  it('a new period clears the sliced days and keeps the models and categories: those are the reader\'s own choice', () => {
    const sliced = { ...base, models: ['gpt-5'], taskCategories: ['writing'], days: ['2026-09-15'] }
    expect(applyPreset(sliced, 'lastMonth', OPTS.today)).toMatchObject({ days: [], models: ['gpt-5'], taskCategories: ['writing'] })
    expect(applyPreset(sliced, 'custom', OPTS.today)).toMatchObject({ days: [], models: ['gpt-5'], taskCategories: ['writing'] })
  })

  it('asks for a calendar period by its day, and for a custom window as the half-open days it was picked as', () => {
    expect(windowParams(base)).toEqual({ period: 'month', date: '2026-10-03' })
    expect(windowParams({ period: 'week', date: '2026-10-03', start: '', end: '' })).toEqual({ period: 'week', date: '2026-10-03' })
    // the end day the operator picked is included: the end sent is the first instant of the day after it
    expect(windowParams({ period: 'custom', date: '2026-10-03', start: '2026-09-01', end: '2026-09-30' })).toEqual({
      period: 'custom',
      start_time: '2026-09-01',
      end_time: '2026-10-01'
    })
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
  })

  it('refuses an empty or backwards custom window and one over 93 days before asking', () => {
    expect(customWindowIssue('2026-09-01', '2026-09-30')).toBe('')
    // a single day is a window
    expect(customWindowIssue('2026-09-01', '2026-09-01')).toBe('')
    expect(customWindowIssue('2026-09-30', '2026-09-01')).toBe('order')
    expect(customWindowIssue('2026-09-01', 'not a day')).toBe('order')
    // 93 days exactly is the server's MaxRange, 94 is not
    expect(customWindowIssue('2026-01-01', '2026-04-03')).toBe('')
    expect(customWindowIssue('2026-01-01', '2026-04-04')).toBe('long')
  })

  it('reads the platform or one team, with or without its subtree', () => {
    expect(scopeOf(base)).toEqual({ platform: true })
    expect(scopeOf({ ...base, scope: 'team', team: 12, subtree: false })).toEqual({ platform: false, teamId: 12, subtree: false })
  })
})

describe('运营报表 · 环比与派生值 (§3.1, §3.8, §8.2-1)', () => {
  it('says 同期 while the period runs and the whole one when it has ended', () => {
    expect(compareLabel('month', true)).toBe('较上月同期')
    expect(compareLabel('month', false)).toBe('较上月')
    expect(compareLabel('week', true)).toBe('较上周同期')
    expect(compareLabel('week', false)).toBe('较上周')
    expect(compareLabel('custom', false)).toBe('较上期')
  })

  it('gives the signed percent and the direction, none without a previous figure', () => {
    expect(compareOf(15, 10, 'month', true)).toEqual({ label: '较上月同期', percent: 50, direction: 'up' })
    expect(compareOf(1, 3, 'week', false)).toEqual({ label: '较上周', percent: -66.7, direction: 'down' })
    expect(compareOf(5, 5, 'week', false)).toEqual({ label: '较上周', percent: 0, direction: 'flat' })
    expect(compareOf(5, 0, 'month', false)).toEqual({ label: '较上月', percent: null, direction: null })
    // a latency may legitimately be 0: only a missing side refuses the comparison
    expect(compareOf(0, 0, 'month', false).percent).toBeNull()
    expect(compareOf(null, 10, 'month', false).percent).toBeNull()
  })

  it('hides money only when neither window has any (§3.8)', () => {
    expect(hasCost({ cost: 0 }, { cost: 0 })).toBe(false)
    expect(hasCost({ cost: 0 }, { cost: 1.5 })).toBe(true)
    expect(hasCost({ cost: 12 }, null)).toBe(true)
    expect(hasCost(null, null)).toBe(false)
  })

  it('divides the tokens by the days the window has passed, and nothing by no day', () => {
    expect(dailyAverage(7_047_120_000, 30)).toBeCloseTo(234_904_000)
    expect(dailyAverage(100, 0)).toBeNull()
    expect(dailyAverage(100, -1)).toBeNull()
  })

  it('leaves the client errors out of the availability, and answers nothing when the errors are unavailable', () => {
    const errors: AvailabilityErrors = {
      errors: { available: true },
      // 900 client errors do not count: they are the caller's, not the platform's (§3.9)
      classes: { client: 900, upstream: 20, upstream_429: 5, upstream_529: 0, platform: 5, business_limited: 7 }
    }
    expect(availability(1000, errors)).toBeCloseTo(1000 / 1030)
    expect(availability(0, errors)).toBe(0)
    // nothing to divide
    expect(availability(0, { errors: { available: true }, classes: null })).toBeNull()
    // the error log could not answer: never 100%
    expect(availability(1000, { errors: { available: false }, classes: null })).toBeNull()
    // a team view asks nothing
    expect(availability(1000, null)).toBeNull()
  })
})

describe('运营报表 · 新指标的单位 (§6.2)', () => {
  it('writes a latency in ms under a second and in s above it', () => {
    expect(msText(780)).toBe('780 ms')
    expect(msText(1920)).toBe('1.92 s')
    expect(msText(0)).toBe('0 ms')
    expect(msText(null)).toBe(DASH)
  })

  it('writes ISL / OSL through the page scaling, and throughput with its unit', () => {
    expect(tokenText(45_321)).toBe('45.3K')
    expect(tokenText(3_066)).toBe('3.1K')
    expect(tokenText(null)).toBe(DASH)
    expect(tpsText(54.2)).toBe('54.2 tok/s')
    expect(tpsText(null)).toBe(DASH)
    expect(perMillionText(1.77)).toBe('¥1.77/M')
    expect(perMillionText(null)).toBe(DASH)
  })

  it('reads a day on the zone the response carries', () => {
    expect(zoneDay('2026-10-01T00:00:00+08:00', 'Asia/Shanghai')).toBe('2026-10-01')
    expect(zoneDay('2026-09-30T16:00:00Z', 'Asia/Shanghai')).toBe('2026-10-01')
    expect(zoneDay('', 'Asia/Shanghai')).toBe('')
  })
})

describe('运营报表 · 速览只写事实 (§8.2-9)', () => {
  it('writes the figures of the window: totals and shape, experience, organisation, money', () => {
    const lines = briefingLines({ summary: SUMMARY, activity: ACTIVITY })
    expect(lines).toEqual([
      '总量与形态：累计 7B Token（输入 6.6B / 输出 446.5M），输入复用率 52.7%，调用 145,639 次，平均输入 ISL 45.3K、平均输出 OSL 3.1K（较上月 +23.5%）。',
      '体验健康：流式 TTFT 均值 812 ms，Token 加权输出吞吐 54.2 tok/s，共 144,100 个延迟样本。',
      '延迟达标率：快响应（TTFT ≤ 1000 ms）62.0%，慢请求（TTFT > 3000 ms）5.0%（较上月 快响应 +7.0pt，慢请求 -2.0pt）。',
      '组织活跃：在编活跃 111 / 163 人（渗透率 68.1%），覆盖 15 个部门，单日峰值 38 人。',
      '成本与单效：本期费用 ¥12450.32，每百万 Token 均价 ¥1.77/M，日均 ¥415.01。'
    ])
    for (const line of lines) {
      expect(line.endsWith('。')).toBe(true)
      for (const word of NO_GUESS) expect(line).not.toContain(word)
    }
  })

  it('says a running period is 同期, and leaves the cost line out in a zero-billing window', () => {
    const partial = { ...SUMMARY, window: { ...WINDOW, is_partial: true, elapsed_days: 3, effective_end: '2026-10-03T17:20:00+08:00' } }
    expect(briefingLines({ summary: partial, activity: ACTIVITY })[0]).toContain('较上月同期')
    const free = {
      ...SUMMARY,
      totals: { ...SUMMARY.totals, cost: 0, cost_per_million_tokens: null },
      prev_totals: { ...SUMMARY.prev_totals, cost: 0 }
    }
    expect(briefingLines({ summary: free, activity: ACTIVITY })).toHaveLength(4)
  })

  it('shows — for every figure it cannot compute, never 0%', () => {
    const nothing = {
      ...SUMMARY,
      totals: { ...SUMMARY.totals, context_reuse_rate: null, isl: null, osl: null, ttft_ms: null, ttft_fast_rate: null, ttft_slow_rate: null, output_tps: null },
      prev_totals: { ...SUMMARY.prev_totals, requests: 0, total_tokens: 0, cost: 0, isl: null, osl: null, ttft_ms: null, ttft_fast_rate: null, ttft_slow_rate: null, output_tps: null },
      adoption: { ...SUMMARY.adoption, active_members: 0, total_members: 0, penetration: null }
    }
    const lines = briefingLines({ summary: nothing, activity: ACTIVITY })
    expect(lines[0]).toContain('较上月 —')
    expect(lines[0]).toContain(`平均输入 ISL ${DASH}`)
    expect(lines[1]).toContain(`TTFT 均值 ${DASH}`)
    expect(lines[1]).toContain(`吞吐 ${DASH}`)
    expect(lines[2]).toContain(`快响应（TTFT ≤ 1000 ms）${DASH}`)
    expect(lines[2]).toContain(`慢请求（TTFT > 3000 ms）${DASH}`)
    expect(lines[2]).toContain(`较上月 ${DASH}`)
    expect(lines[3]).toContain(`渗透率 ${DASH}`)
    expect(lines[3]).not.toContain('0%')
  })

  it('writes one line when the window has no call at all, and — for a panel that did not answer', () => {
    const empty = { ...SUMMARY, totals: { ...SUMMARY.totals, requests: 0 }, prev_totals: { ...SUMMARY.prev_totals, requests: 0, total_tokens: 0, cost: 0 } }
    expect(briefingLines({ summary: empty })).toEqual(['当前范围与周期内暂无调用记录。'])
    const lines = briefingLines({ summary: SUMMARY })
    expect(lines[3]).toContain(`单日峰值 ${DASH}`)
  })
})

describe('rollup-only 水位与首小时空窗 (#197)', () => {
  it('states the closed-hour watermark on the window\'s own clock', () => {
    const partial = { ...SUMMARY.window, rollup_only: true, is_partial: true, effective_end: '2026-10-16T10:00:00+08:00' }
    expect(watermarkText(partial, 'Asia/Shanghai')).toBe('10-16 10:00')
    // The zone of the window decides the wall clock, never the browser's.
    expect(watermarkText(partial, 'UTC')).toBe('10-16 02:00')
    // A finished period has no cut to state.
    expect(watermarkText({ ...partial, is_partial: false }, 'Asia/Shanghai')).toBe('')
    // Not a rollup window: nothing is claimed.
    expect(watermarkText({ ...partial, rollup_only: false }, 'Asia/Shanghai')).toBe('')
    expect(watermarkText(null, 'Asia/Shanghai')).toBe('')
  })

  it('treats a running period whose first hour has no summary as a legal empty window', () => {
    const empty = { ...SUMMARY.window, rollup_only: true, is_partial: true, effective_end: SUMMARY.window.start }
    expect(firstHourEmpty(empty)).toBe(true)
    expect(firstHourEmpty({ ...empty, effective_end: '2026-10-16T10:00:00+08:00' })).toBe(false)
    expect(firstHourEmpty({ ...empty, is_partial: false })).toBe(false)
    expect(firstHourEmpty({ ...empty, rollup_only: false })).toBe(false)
    expect(firstHourEmpty(null)).toBe(false)
  })
})
