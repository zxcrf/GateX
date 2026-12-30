/**
 * 业务用量看板的纯函数层 (views/business/businessBoardState.ts): the address it lives in, the request a period asks for,
 * the 环比 wording of a running period, the availability without client errors, the masked names, `null` shown as `—`,
 * the factual 速览 and the CSV. docs/gatex/design/business-token-board.md §8.2 (前端必测用例).
 */
import { describe, expect, it } from 'vitest'
import type { BusinessActivity, BusinessRankings, BusinessSummary } from '@/api/businessBoard'
import {
  DASH,
  addDays,
  applyPreset,
  availability,
  boardCsv,
  briefingLines,
  compareLabel,
  compareOf,
  customWindowIssue,
  dailyAverage,
  hasCost,
  lastDayOfMonth,
  maskDisplayName,
  maskEmail,
  mondayOf,
  presetOf,
  presetRange,
  rankingsQuery,
  readBoardState,
  scopeOf,
  windowOf,
  windowParams,
  writeBoardState,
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
    duration_sample_count: 145400
  },
  prev_totals: { requests: 117900, total_tokens: 5_708_100_000, cost: 10085.1 },
  adoption: { active_members: 111, total_members: 163, active_users_total: 114, penetration: 0.681, covered_teams: 15, active_keys: 28, named_keys: 19, distinct_apps: 12 },
  request_size_buckets: { light: 68800, medium: 11900, heavy: 26900, ultra: 37800, zero_token_requests: 239 },
  models: [
    { model: 'DeepSeek-V4-Flash-1M', requests: 24124, call_share: 0.1656, total_tokens: 2_654_000_000, token_share: 0.3766, avg_tokens_per_request: 110014.9, context_reuse_rate: 0.562, cost: 4777.2, avg_duration_ms: 21400.2 }
  ]
}

const ACTIVITY: BusinessActivity = {
  window: WINDOW,
  timezone: 'Asia/Shanghai',
  daily: [{ date: '2026-09-15', requests: 1240, total_tokens: 68_200_000, cost: 122.4, dau: 18 }],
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

const RANKINGS: BusinessRankings = {
  window: WINDOW,
  timezone: 'Asia/Shanghai',
  model_palette_order: ['DeepSeek-V4-Flash-1M'],
  departments: {
    totals: { requests: 145639, total_tokens: 7_047_120_000, cost: 12450.32 },
    total_departments: 24,
    truncated: false,
    others: null,
    items: [
      {
        team_id: 12,
        team_code: 'nmc',
        team_name: '网管中心',
        path: '/1/12/',
        depth: 1,
        is_fallback: false,
        requests: 84200,
        total_tokens: 4_120_000_000,
        token_share: 0.5846,
        cost: 7120.5,
        active_members: 24,
        total_members: 32,
        penetration: 0.75,
        top_users: [{ native_user_id: 101, display_name: '曾为民', email: 'zeng@example.com', total_tokens: 2_032_000_000 }]
      }
    ]
  },
  keys: {
    mode: 'key',
    unnamed_key_count: 3,
    total_items: 14,
    truncated: false,
    items: [
      {
        key_id: 101,
        key_ids: [101],
        key_count: 1,
        key_name: 'nmc-alarm-main',
        key_names: ['nmc-alarm-main'],
        masked_key: 'gx-****-1',
        app_name: '',
        owner_count: 1,
        owner_user_id: 55,
        owner_name: '张三',
        owner_email: 'zs@example.com',
        team_count: 1,
        team_id: 15,
        team_name: '监控室',
        requests: 11501,
        total_tokens: 1_345_000_000,
        cost: 2390.5,
        editable: true,
        model_breakdown: [{ model: 'DeepSeek-V4-Flash-1M', total_tokens: 578_000_000 }]
      }
    ]
  },
  users: {
    total_users: 114,
    truncated: false,
    top5_token_share: 0.734,
    top10_token_share: 0.833,
    items: [
      {
        native_user_id: 101,
        member_id: 55,
        display_name: '曾为民',
        email: 'zeng@example.com',
        team_id: 15,
        team_name: '监控室',
        is_fallback: false,
        active_days: 26,
        model_count: 4,
        requests: 12721,
        total_tokens: 2_032_000_000,
        avg_tokens_per_request: 159735.8,
        cost: 3560.2,
        model_breakdown: [{ model: 'DeepSeek-V4-Flash-1M', total_tokens: 780_000_000 }]
      }
    ]
  }
}

const OPTS = { platform: true, ownTeam: 7, today: '2026-10-03' }

describe('业务用量看板 · 地址回放 (§8.2-10)', () => {
  it('opens on 本月至今 of the platform, and the defaults write a short address', () => {
    const s = readBoardState({}, OPTS)
    expect(s).toEqual({
      scope: 'platform',
      team: 7,
      subtree: true,
      period: 'month',
      date: '2026-10-03',
      start: '2026-10-01',
      end: '2026-10-03',
      tab: 'dept',
      deptSort: 'tokens',
      keyMode: 'key',
      scale: 'sqrt',
      mask: false
    })
    expect(writeBoardState(s)).toEqual({ period: 'month', date: '2026-10-03' })
  })

  it('reads back every field a refresh has to replay', () => {
    const q = {
      scope: 'team',
      team: '12',
      subtree: '0',
      period: 'custom',
      start: '2026-09-01',
      end: '2026-09-15',
      tab: 'key',
      dept_sort: 'low_penetration',
      key_mode: 'app',
      scale: 'linear',
      mask: '1'
    }
    const s = readBoardState(q, OPTS)
    expect(s).toMatchObject({
      scope: 'team',
      team: 12,
      subtree: false,
      period: 'custom',
      start: '2026-09-01',
      end: '2026-09-15',
      tab: 'key',
      deptSort: 'low_penetration',
      keyMode: 'app',
      scale: 'linear',
      mask: true
    })
    // what the page writes is what a reload reads
    expect(readBoardState(writeBoardState(s), OPTS)).toEqual(s)
    // a team's subtree is on unless the address says off
    expect(writeBoardState({ ...s, subtree: true })).toMatchObject({ scope: 'team', team: '12', period: 'custom', start: '2026-09-01', end: '2026-09-15' })
    expect(writeBoardState({ ...s, subtree: true })).not.toHaveProperty('subtree')
  })

  it('地址里的数据透视 Tab 被重放并写回 (#154)', () => {
    const s = readBoardState({ tab: 'pivot', period: 'month', date: '2026-10-03' }, OPTS)
    expect(s.tab).toBe('pivot')
    expect(writeBoardState(s)).toMatchObject({ tab: 'pivot' })
    expect(readBoardState(writeBoardState(s), OPTS).tab).toBe('pivot')
  })

  it('never puts a team administrator on the platform, and drops what it cannot read', () => {
    expect(readBoardState({ scope: 'platform' }, { ...OPTS, platform: false }).scope).toBe('team')
    expect(
      readBoardState({ period: 'day', tab: 'bogus', dept_sort: 'bogus', key_mode: 'bogus', scale: 'bogus', team: 'abc', date: '03/10/2026' }, OPTS)
    ).toMatchObject({ period: 'month', tab: 'dept', deptSort: 'tokens', keyMode: 'key', scale: 'sqrt', team: 7, date: '2026-10-03' })
  })
})

describe('业务用量看板 · 周期与窗口 (§3.1, §8.2-1)', () => {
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

  it('resolves a state to the concrete days of its window, for the range picker (antd RangePicker + presets)', () => {
    // 本月至今 and 本周至今 run to today; 上月 is its whole month; a period of its own is the whole calendar unit.
    expect(presetRange('mtd', OPTS.today)).toEqual({ start: '2026-10-01', end: '2026-10-03' })
    expect(presetRange('lastMonth', OPTS.today)).toEqual({ start: '2026-09-01', end: '2026-09-30' })
    expect(presetRange('wtd', OPTS.today)).toEqual({ start: '2026-09-28', end: '2026-10-03' })
    expect(mondayOf('2026-09-20')).toBe('2026-09-14')
    expect(lastDayOfMonth('2026-07-04')).toBe('2026-07-31')

    expect(windowOf(applyPreset(base, 'mtd', OPTS.today), OPTS.today)).toEqual({ start: '2026-10-01', end: '2026-10-03' })
    expect(windowOf(applyPreset(base, 'lastMonth', OPTS.today), OPTS.today)).toEqual({ start: '2026-09-01', end: '2026-09-30' })
    expect(windowOf(applyPreset(base, 'wtd', OPTS.today), OPTS.today)).toEqual({ start: '2026-09-28', end: '2026-10-03' })
    expect(windowOf(applyPreset(base, 'custom', OPTS.today), OPTS.today)).toEqual({ start: '2026-10-01', end: '2026-10-03' })
    expect(windowOf({ ...base, date: '2026-07-04' }, OPTS.today)).toEqual({ start: '2026-07-01', end: '2026-07-31' })
    expect(windowOf({ ...base, period: 'week', date: '2026-09-20' }, OPTS.today)).toEqual({ start: '2026-09-14', end: '2026-09-20' })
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

  it('reads the platform or one team, and the two rankings of the state', () => {
    expect(scopeOf(base)).toEqual({ platform: true })
    expect(scopeOf({ ...base, scope: 'team', team: 12, subtree: false })).toEqual({ platform: false, teamId: 12, subtree: false })
    expect(rankingsQuery({ ...base, deptSort: 'low_penetration', keyMode: 'app' })).toEqual({ dept_sort: 'low_penetration', key_mode: 'app' })
  })
})

describe('业务用量看板 · 环比与派生值 (§3.1, §3.8, §8.2-1)', () => {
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

describe('业务用量看板 · 姓名脱敏 (§8.2-7)', () => {
  it('keeps the first and the last character, and one character plus * for a short name', () => {
    expect(maskDisplayName('曾为民', true)).toBe('曾*民')
    expect(maskDisplayName('欧阳明月', true)).toBe('欧**月')
    expect(maskDisplayName('张三', true)).toBe('张*')
    expect(maskDisplayName('王', true)).toBe('王*')
    expect(maskDisplayName('', true)).toBe('')
    // A nameless account's display_name is its address (the server's fallback): the domain must stay visible.
    expect(maskDisplayName('noname@gatex.dev', true)).toBe('n****e@gatex.dev')
    expect(maskDisplayName('曾为民', false)).toBe('曾为民')
  })

  it('masks the local part of an address by the same rule and keeps the domain', () => {
    expect(maskEmail('zeng@example.com', true)).toBe('z**g@example.com')
    expect(maskEmail('zs@example.com', true)).toBe('z*@example.com')
    expect(maskEmail('a@example.com', true)).toBe('a*@example.com')
    expect(maskEmail('', true)).toBe('')
    // off, the address is shown as it is (the page and the CSV never mask in only one of them)
    expect(maskEmail('zeng@example.com', false)).toBe('zeng@example.com')
  })
})

describe('业务用量看板 · 速览只写事实 (§8.2-9)', () => {
  const NO_GUESS = ['平稳', '正常', '健康', '良好', '增长', '下降', '趋势', '重度', '建议', '业务价值', '等效', '预计', '可能', '说明业务']

  it('writes the figures of the window, one sentence each', () => {
    const lines = briefingLines({ summary: SUMMARY, activity: ACTIVITY, rankings: RANKINGS })
    expect(lines).toEqual([
      '累计 7B Token（较上月 +23.5%），调用 145,639 次，单次均耗 48.4K Token。',
      '在编活跃 111 / 163 人（渗透率 68.1%），覆盖 15 个部门，单日峰值 38 人。',
      '输入复用率 52.7%，复用 Token 占总量 49.4%。',
      'Top 5 用户占 Token 总量 73.4%，待标注 API Key 3 个。',
      '高峰时段 15:00。'
    ])
    for (const line of lines) {
      expect(line.endsWith('。')).toBe(true)
      for (const word of NO_GUESS) expect(line).not.toContain(word)
    }
  })

  it('says a running period is 同期', () => {
    const partial = { ...SUMMARY, window: { ...WINDOW, is_partial: true, elapsed_days: 3, effective_end: '2026-10-03T17:20:00+08:00' } }
    expect(briefingLines({ summary: partial, activity: ACTIVITY, rankings: RANKINGS })[0]).toContain('较上月同期')
  })

  it('shows — for every figure it cannot compute, never 0%', () => {
    const nothing = {
      ...SUMMARY,
      totals: { ...SUMMARY.totals, context_reuse_rate: null, context_reuse_share: 0, output_share: 0, new_input_share: 0 },
      prev_totals: { requests: 0, total_tokens: 0, cost: 0 },
      adoption: { ...SUMMARY.adoption, active_members: 0, total_members: 0, penetration: null }
    }
    const lines = briefingLines({ summary: nothing, activity: { ...ACTIVITY, peak_hour: null }, rankings: RANKINGS })
    expect(lines[0]).toContain('较上月 —')
    expect(lines[1]).toContain(`渗透率 ${DASH}`)
    expect(lines[1]).not.toContain('0%')
    expect(lines[2]).toContain(`输入复用率 ${DASH}`)
    expect(lines[4]).toBe(`高峰时段 ${DASH}。`)
  })

  it('writes one line when the window has no call at all, and — for a panel that did not answer', () => {
    const empty = { ...SUMMARY, totals: { ...SUMMARY.totals, requests: 0 }, prev_totals: { requests: 0, total_tokens: 0, cost: 0 } }
    expect(briefingLines({ summary: empty })).toEqual(['当前范围与周期内暂无调用记录。'])
    const lines = briefingLines({ summary: SUMMARY })
    expect(lines[1]).toContain(`单日峰值 ${DASH}`)
    expect(lines[3]).toContain(`Top 5 用户占 Token 总量 ${DASH}`)
    expect(lines[4]).toBe(`高峰时段 ${DASH}。`)
  })
})

describe('业务用量看板 · 导出 CSV (§8.2-7)', () => {
  it('writes the BOM, the three fixed tables and the window in the file name', () => {
    const { filename, text } = boardCsv({ summary: SUMMARY, rankings: RANKINGS, mask: false })
    // UTF-8 BOM and CRLF, as every export of the app
    expect(text.startsWith('\uFEFF')).toBe(true)
    expect(text.endsWith('\r\n')).toBe(true)
    expect(filename).toBe('业务用量看板-2026-09-01至2026-09-30-快照2026-10-01.csv')

    const lines = text.split('\r\n')
    expect(lines).toContain('部门排行')
    expect(lines).toContain('应用 / API Key 排行')
    expect(lines).toContain('活跃用户排行')
    expect(lines).toContain('部门编码,部门名称,调用次数,Token 总量,Token 占比,费用,活跃成员,在编成员,渗透率,类型')
    expect(lines).toContain('应用名,Key 名称,Key 数量,负责人,所属部门,调用次数,Token 总量,费用,脱敏 Key')
    expect(lines).toContain('姓名,邮箱,所属部门,调用次数,Token 总量,单次均耗,活跃天数,模型数,费用,类型')
    // the rows themselves, numbers unformatted for a spreadsheet
    expect(lines).toContain('nmc,网管中心,84200,4120000000,58.5%,7120.5,24,32,75.0%,在编')
    expect(lines).toContain('待标注应用,nmc-alarm-main,1,张三,监控室,11501,1345000000,2390.5,gx-****-1')
    expect(lines).toContain('曾为民,zeng@example.com,监控室,12721,2032000000,159735.8,26,4,3560.2,在编')
  })

  it('masks the names of the file too when masking is on', () => {
    const { text } = boardCsv({ summary: SUMMARY, rankings: RANKINGS, mask: true })
    expect(text).toContain('曾*民')
    expect(text).toContain(',张*,监控室,')
    expect(text).not.toContain('曾为民')
    expect(text).not.toContain('张三')
  })

  it('writes no plaintext address of a nameless account: the name column and the email column are masked', () => {
    const nameless: BusinessRankings = {
      ...RANKINGS,
      keys: {
        ...RANKINGS.keys,
        items: [{ ...RANKINGS.keys.items[0], owner_name: '', owner_email: 'owner-alone@example.com' }]
      },
      users: {
        ...RANKINGS.users,
        total_users: 1,
        items: [{ ...RANKINGS.users.items[0], display_name: '', email: 'noname@example.com' }]
      }
    }
    const masked = boardCsv({ summary: SUMMARY, rankings: nameless, mask: true }).text
    // local part masked by the same first-and-last rule, the domain kept
    expect(masked).toContain('n****e@example.com')
    expect(masked).toContain(`o${'*'.repeat(9)}e@example.com`)
    expect(masked).not.toContain('noname@example.com')
    expect(masked).not.toContain('owner-alone@example.com')
    // masking off: the addresses are written as they are
    const plain = boardCsv({ summary: SUMMARY, rankings: nameless, mask: false }).text
    expect(plain).toContain('noname@example.com')
    expect(plain).toContain('owner-alone@example.com')
  })
})
