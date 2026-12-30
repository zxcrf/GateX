import { describe, expect, it } from 'vitest'
import type { OpsAlertEvent, OpsErrorDetail } from '@/api/ops'
import { lifeSeconds, sameSource, severityKey, severityText, severityTone } from '../ops/alerts'
import { ERROR_CLASSES, type ErrorClassCounts } from '@/api/dashboardAdmin'
import { bucketLabel as dashBucketLabel } from '@/views/dashboard/dashboardRange'
import { CLASS_BG, classRows, columnsOf, isSla, listOf, mergeColumns, SLA_CLASSES, summaryQuery, totalsOf } from '../ops/errorCategories'
import { displayModel, hasModelMapping, meaningful, payloadSections, pretty, rootCause, upstreamPreview } from '../ops/errorDetail'
import { bucketLabel, defaultFilters, isCustom, queryOf, rangeMinutes, realtimeWindowsFor, switchQuery } from '../ops/opsFilters'
import { latencyLabel } from '../ops/latency'
import { displayRequestId, usageLinkOf } from '../ops/usageLink'

describe('short labels and ids', () => {
  it('latency buckets lose the unit and write thousands as k; another shape is kept', () => {
    expect(['0-100ms', '100-200ms', '200-500ms', '500-1000ms', '1000-2000ms', '2000ms+'].map(latencyLabel)).toEqual(['0-100', '100-200', '200-500', '500-1k', '1k-2k', '2k+'])
    expect(latencyLabel('1-2s')).toBe('1-2s')
    expect(latencyLabel('')).toBe('')
  })

  it('only the "client:" prefix of a request id is dropped', () => {
    expect(displayRequestId('client:abc-1')).toBe('abc-1')
    expect(displayRequestId('abc-1')).toBe('abc-1')
    expect(displayRequestId('x-client:1')).toBe('x-client:1')
  })
})

describe('error summary helpers (the classes and reasons of the window)', () => {
  const counts = (o: Partial<ErrorClassCounts> = {}): ErrorClassCounts => ({ upstream: 0, upstream_429: 0, upstream_529: 0, platform: 0, client: 0, business_limited: 0, stream_failed: 0, stream_blocked: 0, ...o })

  it('the five classes that count against the SLA come first; each class keeps its colour', () => {
    expect(SLA_CLASSES).toEqual(['upstream', 'upstream_429', 'upstream_529', 'platform', 'client'])
    expect(ERROR_CLASSES.filter((c) => !isSla(c))).toEqual(['business_limited', 'stream_failed', 'stream_blocked'])
    expect(new Set(Object.values(CLASS_BG)).size).toBe(ERROR_CLASSES.length)
    // no class is drawn in a colour that reads as success; a failure inside a stream is a red (a failure), the business limits the one grey
    expect(Object.values(CLASS_BG).filter((c) => c.includes('success'))).toEqual([])
    expect([CLASS_BG.stream_failed, CLASS_BG.business_limited]).toEqual(['bg-danger-300', 'bg-ink-400'])
    expect(Object.entries(CLASS_BG).filter(([, c]) => c.includes('ink')).map(([k]) => k)).toEqual(['business_limited'])
  })

  it('the class split: only the classes with errors, in the fixed order, with their share', () => {
    expect(classRows(counts({ client: 1, upstream: 3 }))).toEqual([
      { cls: 'upstream', count: 3, share: 0.75 },
      { cls: 'client', count: 1, share: 0.25 }
    ])
    expect(classRows(null)).toEqual([])
    expect(classRows(counts())).toEqual([])
  })

  it('a reason opens the list at its codes, in the view its listed errors are in; one of failures inside a stream only, nowhere', () => {
    expect(listOf({ codes: [502, 500], count: 4, sla: 4, classes: counts({ upstream: 4 }) })).toEqual({ codes: [502, 500], view: 'errors', owner: 'provider' })
    expect(listOf({ codes: [429], count: 4, sla: 0, classes: counts({ business_limited: 4 }) })).toEqual({ codes: [429], view: 'excluded' })
    expect(listOf({ codes: [503], count: 4, sla: 1, classes: counts({ platform: 1, business_limited: 3 }) })).toEqual({ codes: [503], view: 'all' })
    // the failures inside a started stream are not in the list: the rest decide the view and the owner
    expect(listOf({ codes: [500], count: 5, sla: 4, classes: counts({ upstream: 4, stream_failed: 1 }) })).toEqual({ codes: [500], view: 'errors', owner: 'provider' })
    expect(listOf({ codes: [500], count: 2, sla: 0, classes: counts({ stream_failed: 2 }) })).toBeNull()
  })

  it('a reason whose listed errors are all on one owner opens the list at it: 上游 provider, 平台 platform, 请求 client', () => {
    const of = (o: Partial<ErrorClassCounts>) => listOf({ codes: [400], count: 9, sla: 9, classes: counts(o) })?.owner
    expect(of({ upstream: 1, upstream_429: 2, upstream_529: 3 })).toBe('provider')
    expect(of({ platform: 2 })).toBe('platform')
    expect(of({ client: 2 })).toBe('client')
    expect(of({ upstream: 1, platform: 1 })).toBeUndefined()
    expect(of({ client: 1, business_limited: 1 })).toBeUndefined()
    expect(of({ stream_blocked: 1 })).toBeUndefined()
  })

  it('a column a bucket, split by class in the fixed order, labelled like every trend of the dashboard (bucketLabel)', () => {
    const cols = columnsOf([
      { start: '2026-11-20 23:00', total: 3, classes: counts({ business_limited: 2, upstream: 1 }), recovered: 0 },
      { start: '2026-11-21 00:00', total: 0, classes: counts(), recovered: 1 }
    ])
    expect(cols).toEqual([
      { key: '2026-11-20 23:00', label: dashBucketLabel('2026-11-20 23:00'), total: 3, parts: [{ cls: 'upstream', count: 1 }, { cls: 'business_limited', count: 2 }] },
      { key: '2026-11-21 00:00', label: dashBucketLabel('2026-11-21 00:00'), total: 0, parts: [] }
    ])
    expect(columnsOf([{ start: '2026-11-20', total: 0, classes: counts(), recovered: 0 }])[0].label).toBe(dashBucketLabel('2026-11-20'))
    // minutes carry their day only when the window spans several days
    const minutes = (...keys: string[]) => columnsOf(keys.map((start) => ({ start, total: 0, classes: counts(), recovered: 0 })), 'minute').map((c) => c.label)
    expect(minutes('2026-11-20 09:00', '2026-11-20 09:01')).toEqual(['09:00', '09:01'])
    expect(minutes('2026-11-20 23:59', '2026-11-21 00:00')).toEqual(['11-20 23:59', '11-21 00:00'])
  })

  it('past as many columns as the chart has room for, several buckets in a row are one: summed by class, from the first to the last', () => {
    const cols = columnsOf(
      Array.from({ length: 1440 }, (_, i) => {
        const key = `2026-11-20 ${String(Math.floor(i / 60)).padStart(2, '0')}:${String(i % 60).padStart(2, '0')}`
        return { start: key, total: i % 2 ? 1 : 2, classes: counts(i % 2 ? { upstream: 1 } : { client: 1, business_limited: 1 }), recovered: 0 }
      }),
      'minute'
    )
    const merged = mergeColumns(cols, 180)
    expect(merged).toHaveLength(180)
    expect(merged[0]).toEqual({ key: '2026-11-20 00:00', end: '2026-11-20 00:07', label: '00:00', total: 12, parts: [{ cls: 'upstream', count: 4 }, { cls: 'client', count: 4 }, { cls: 'business_limited', count: 4 }] })
    expect(merged.at(-1)).toMatchObject({ key: '2026-11-20 23:52', end: '2026-11-20 23:59' })
    expect(merged.reduce((s, c) => s + c.total, 0)).toBe(1440 * 1.5)
    // within the room each bucket is its own column; merged again, a column keeps its own end
    const hour = cols.slice(0, 60)
    expect(mergeColumns(hour, 180)).toBe(hour)
    expect(mergeColumns(merged, 90)[0]).toMatchObject({ key: '2026-11-20 00:00', end: '2026-11-20 00:15', total: 24 })
  })

  it('the totals are null while the log cannot be trusted (never zeros)', () => {
    const errors = { available: true, reason: '' as const, retention_days: 30, dropped_attempts: 0 }
    const base = { start: '', end: '', granularity: 'day' as const, reasons: [], trend: [] }
    expect(totalsOf({ ...base, errors, total: 5, sla: 3, classes: counts({ upstream: 3, business_limited: 2 }), recovered: { total: 2, upstream: 2, upstream_429: 0, upstream_529: 0 } })).toEqual({ total: 5, sla: 3, recovered: 2 })
    expect(totalsOf({ ...base, errors: { ...errors, available: false, reason: 'ops_disabled' }, total: null, sla: null, classes: null, recovered: null })).toBeNull()
    expect(totalsOf(null)).toBeNull()
  })

  it('the ops page asks for its window as a start and an end, by the dashboard\'s default granularity, with its platform and group', () => {
    const now = new Date('2026-11-20T10:00:00Z')
    expect(summaryQuery({ ...defaultFilters(), range: '6h', platform: 'openai', groupId: 2 }, now)).toEqual({ start_time: '2026-11-20T04:00:00.000Z', end_time: '2026-11-20T10:00:00.000Z', granularity: 'minute', platform: 'openai', group_id: 2 })
    expect(summaryQuery({ ...defaultFilters(), range: 'custom', start: '2026-11-01T00:00:00.000Z', end: '2026-11-20T00:00:00.000Z' }, now)).toEqual({ start_time: '2026-11-01T00:00:00.000Z', end_time: '2026-11-20T00:00:00.000Z', granularity: 'day' })
    // a minute up to 6 hours, an hour up to 2 days, a day beyond (defaultGranularity)
    const custom = (start: string, end: string) => summaryQuery({ ...defaultFilters(), range: 'custom', start, end }, now).granularity
    expect((['5m', '30m', '1h', '6h', '24h'] as const).map((range) => summaryQuery({ ...defaultFilters(), range }, now).granularity)).toEqual(['minute', 'minute', 'minute', 'minute', 'hour'])
    expect(custom('2026-11-20T03:00:00.000Z', '2026-11-20T09:00:00.000Z')).toBe('minute')
    expect(custom('2026-11-20T03:00:00.000Z', '2026-11-20T09:01:00.000Z')).toBe('hour')
    expect(custom('2026-11-18T00:00:00.000Z', '2026-11-20T00:00:00.000Z')).toBe('hour')
    expect(custom('2026-11-17T23:00:00.000Z', '2026-11-20T00:00:00.000Z')).toBe('day')
  })

  it('a preset window ends at the next whole minute: every read of that minute is the same (cached) request', () => {
    const at = (iso: string) => summaryQuery({ ...defaultFilters(), range: '1h' }, new Date(iso))
    expect(at('2026-11-20T10:00:20.500Z')).toMatchObject({ start_time: '2026-11-20T09:01:00.000Z', end_time: '2026-11-20T10:01:00.000Z' })
    expect(at('2026-11-20T10:00:59.999Z')).toEqual(at('2026-11-20T10:00:00.001Z'))
    expect(at('2026-11-20T10:00:00.000Z').end_time).toBe('2026-11-20T10:00:00.000Z')
    // a custom window is kept as it is
    const custom = { ...defaultFilters(), range: 'custom' as const, start: '2026-11-20T09:00:30.000Z', end: '2026-11-20T10:00:30.000Z' }
    expect(summaryQuery(custom, new Date('2026-11-20T10:05:00Z'))).toMatchObject({ start_time: custom.start, end_time: custom.end })
  })
})

describe('error detail payloads', () => {
  const base = (o: Partial<OpsErrorDetail> = {}): OpsErrorDetail => ({ id: 1, created_at: '', phase: 'upstream', type: '', error_owner: 'provider', status_code: 502, platform: '', model: 'm', request_id: 'r', message: 'gateway message', user_email: '', account_name: '', group_name: '', error_body: '', ...o })

  it('an empty payload, [] , {} and null say nothing', () => {
    for (const v of ['', '  ', '[]', '{}', 'null', 'NULL', undefined, null]) expect(meaningful(v)).toBe('')
    expect(meaningful(' x ')).toBe('x')
  })

  it('the root cause is the first thing that explains: upstream message, its detail, the gateway message, the body', () => {
    expect(rootCause(base({ upstream_error_message: 'up msg', upstream_error_detail: 'up detail' }))).toBe('up msg')
    expect(rootCause(base({ upstream_error_message: '[]', upstream_error_detail: 'up detail' }))).toBe('up detail')
    expect(rootCause(base())).toBe('gateway message')
    expect(rootCause(base({ message: '', error_body: '{"a":1}' }))).toBe('{"a":1}')
    expect(rootCause(base({ message: '' }))).toBe('')
    expect(rootCause(null)).toBe('')
  })

  it('each distinct payload is one section, in order; equal texts are listed once', () => {
    expect(payloadSections(base({ error_body: 'same', upstream_error_message: 'same', upstream_error_detail: 'd', upstream_errors: '[]' }))).toEqual([
      { key: 'client', value: 'same' },
      { key: 'upstream_detail', value: 'd' }
    ])
    expect(payloadSections(base())).toEqual([])
  })

  it('JSON is shown indented, anything else as it came, nothing as a dash', () => {
    expect(pretty('{"a":1}')).toBe('{\n  "a": 1\n}')
    expect(pretty('plain text')).toBe('plain text')
    // a JSON text inside a JSON text is opened too (the upstream events keep each body so); a broken one stays a string
    expect(pretty('[{"detail":"{\\"error\\":{\\"code\\":\\"x\\"}}","message":"m"}]')).toBe('[\n  {\n    "detail": {\n      "error": {\n        "code": "x"\n      }\n    },\n    "message": "m"\n  }\n]')
    expect(pretty('{"detail":"{not json}"}')).toBe('{\n  "detail": "{not json}"\n}')
    expect(pretty(undefined)).toBe('-')
  })

  it('the preview of an upstream call is its own payload, else the body the gateway kept', () => {
    expect(upstreamPreview(base({ upstream_error_detail: 'detail', error_body: 'body' }))).toBe('detail')
    expect(upstreamPreview(base({ error_body: ' body ' }))).toBe('body')
  })

  it('the model: the mapping when the upstream model differs, else the upstream, requested or logged one', () => {
    expect(hasModelMapping(base({ requested_model: 'a', upstream_model: 'b' }))).toBe(true)
    expect(hasModelMapping(base({ requested_model: 'a', upstream_model: 'a' }))).toBe(false)
    expect(displayModel(base({ requested_model: 'a', upstream_model: 'b' }))).toBe('b')
    expect(displayModel(base({ requested_model: 'a' }))).toBe('a')
    expect(displayModel(base())).toBe('m')
  })
})

describe('alerts', () => {
  const ev = (o: Partial<OpsAlertEvent> = {}): OpsAlertEvent => ({ id: 1, rule_id: 1, severity: 'P0', status: 'firing', fired_at: '2026-11-23T10:00:00Z', ...o })

  it('severity is P0..P3; the older critical / warning / info map onto the same ladder; anything else is shown as it is, grey', () => {
    expect(['P0', 'p1', 'critical', 'warning', 'info', 'P3'].map(severityKey)).toEqual(['P0', 'P1', 'P0', 'P1', 'P2', 'P3'])
    expect(['P0', 'P1', 'P2', 'P3', 'weird'].map(severityTone)).toEqual(['danger', 'warning', 'brand', 'neutral', 'neutral'])
    expect(severityText('weird')).toBe('weird')
    expect(severityText(undefined)).toBe('-')
  })

  it('how long an event lived', () => {
    expect(lifeSeconds(ev({ resolved_at: '2026-11-23T10:05:00Z' }))).toBe(300)
    expect(lifeSeconds(ev(), Date.parse('2026-11-23T10:00:30Z'))).toBe(30)
    expect(lifeSeconds(ev({ fired_at: 'nope' }))).toBeNull()
  })

  it('the history lists the same rule (events carry no scope)', () => {
    expect(sameSource(ev(), ev({ id: 2 }))).toBe(true)
    expect(sameSource(ev(), ev({ id: 2, rule_id: 2 }))).toBe(false)
  })
})

describe('the window of the page', () => {
  it('a preset asks with time_range, a complete custom window with start and end, an incomplete one with the default', () => {
    expect(queryOf(defaultFilters())).toEqual({ time_range: '1h', platform: undefined, group_id: null })
    expect(queryOf({ ...defaultFilters(), range: '6h', platform: 'openai', groupId: 2 })).toEqual({ time_range: '6h', platform: 'openai', group_id: 2 })
    expect(queryOf({ ...defaultFilters(), model: 'gpt-4o' })).toEqual({ time_range: '1h', group_id: null, model: 'gpt-4o' })
    expect(switchQuery({ ...defaultFilters(), model: 'gpt-4o' }).model).toBe('gpt-4o')
    expect(switchQuery(defaultFilters()).model).toBeUndefined()
    const f = { ...defaultFilters(), range: 'custom' as const, start: '2026-11-23T08:00:00.000Z', end: '2026-11-23T09:30:00.000Z' }
    expect(isCustom(f)).toBe(true)
    expect(queryOf(f)).toMatchObject({ start_time: f.start, end_time: f.end })
    expect(queryOf(f).time_range).toBeUndefined()
    expect(rangeMinutes(f)).toBe(90)
    const half = { ...defaultFilters(), range: 'custom' as const, start: '2026-11-23T08:00:00.000Z' }
    expect(isCustom(half)).toBe(false)
    expect(queryOf(half).time_range).toBe('1h')
  })

  it('the realtime windows that fit in the page window: always one minute, then those not longer than it', () => {
    expect(realtimeWindowsFor({ ...defaultFilters(), range: '5m' })).toEqual(['1min', '5min'])
    expect(realtimeWindowsFor({ ...defaultFilters(), range: '30m' })).toEqual(['1min', '5min', '30min'])
    expect(realtimeWindowsFor({ ...defaultFilters(), range: '24h' })).toEqual(['1min', '5min', '30min', '1h'])
    expect(realtimeWindowsFor({ ...defaultFilters(), range: 'custom', start: '2026-11-23T08:00:00.000Z', end: '2026-11-23T08:00:20.000Z' })).toEqual(['1min'])
  })

  it('the switch-rate chart is always the last five hours, with the platform and group of the page', () => {
    const now = new Date('2026-11-23T12:00:00Z')
    expect(switchQuery({ ...defaultFilters(), platform: 'openai', groupId: 2 }, now)).toEqual({ start_time: '2026-11-23T07:00:00.000Z', end_time: '2026-11-23T12:00:00.000Z', platform: 'openai', group_id: 2 })
  })

  it('a bucket label is the time of day, with the date for a window longer than a day', () => {
    const iso = new Date(2026, 10, 23, 9, 5).toISOString()
    expect(bucketLabel(iso, false)).toBe('09:05')
    expect(bucketLabel(iso, true)).toBe('11-23 09:05')
    expect(bucketLabel('nope', false)).toBe('nope')
  })

  it('the call list link carries the request id and its day', () => {
    const at = new Date(2026, 10, 23, 23, 59).toISOString()
    expect(usageLinkOf('req-1', at)).toEqual({ path: '/usage/all', query: { request: 'req-1', range_from: '2026-11-23', range_to: '2026-11-23' } })
    expect(usageLinkOf('req-1', null)).toEqual({ path: '/usage/all', query: { request: 'req-1' } })
  })
})
