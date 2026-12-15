import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockFlags } from '@/api/mock/adminData'
import { setMockProviderErrors } from '@/api/mock/providersData'
import { formatNumber } from '@/components/house'
import OpsView from '../OpsView.vue'
import { $, $$, answered, btn, captureRequests, click, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
let hidden = false

const ops = (name: string) => cap.where('GET', `/admin/ops/${name}`)
const PANELS = ['dashboard/snapshot-v2', 'dashboard/latency-histogram', 'alert-events']
/** 错误分布 is GateX's error summary of the page's window. */
const SUMMARY = '/gatex/admin/dashboard/error-summary'
const summary = () => cap.where('GET', SUMMARY)
/** The reasons of the error distribution: a row each, that opens the list. */
const distRows = () => $$('[data-test=ops-error-dist] [data-test=ops-error-reason]')
const reasonOf = (key: string) => distRows().find((r) => r.getAttribute('data-reason') === key)!
const spanOf = (p: Record<string, unknown>) => Date.parse(String(p.end_time)) - Date.parse(String(p.start_time))
const drawerRows = () => $$('[data-test=ops-errors-drawer] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const setHidden = (v: boolean) => {
  hidden = v
  document.dispatchEvent(new Event('visibilitychange'))
}

async function mount(setup?: () => void, wait = true) {
  cap = captureRequests()
  const r = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setup?.())
  if (wait) {
    await waitFor(() => PANELS.every((p) => ops(p).length > 0) && distRows().length > 0 && $$('[data-test=ops-alert]').length > 0)
    await flushPromises()
  }
  return r
}

// The mock's error summary is seeded by the hour (providersData.errorSummary: every third hour is a bad one), so in
// some hours a 1h window holds no upstream_server_error at all. The tests that read the reasons pin the clock to an
// hour that has them; it still runs, so polling and timeouts behave (afterEach restores real timers).
function pinErrorHour(): void {
  vi.useFakeTimers({ toFake: ['Date'], shouldAdvanceTime: true })
  vi.setSystemTime(new Date('2026-12-15T07:40:00Z'))
}

beforeEach(() => {
  con = spyConsole()
  hidden = false
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
})
afterEach(() => {
  vi.useRealTimers()
  setMockProviderErrors(null)
  cap?.stop()
  con.restore()
  cleanup()
})

describe('OpsView: the five panels and their requests', () => {
  it('reads realtime traffic, the snapshot, latency, the error summary (window 1h) and the alert events', async () => {
    pinErrorHour()
    await mount()
    expect($('[data-test=ops-range] .gx-segmented')!.classList.contains('gx-segmented-sm')).toBe(false)
    expect($('[data-test=ops-refresh]')!.classList.contains('gx-btn-icon-only')).toBe(true)
    expect($('[data-test=ops-refresh]')!.classList.contains('gx-btn-md')).toBe(true)
    expect(ops('realtime-traffic')[0].params).toMatchObject({ window: '1min' })
    for (const p of PANELS.slice(0, 2)) expect(ops(p)[0].params).toMatchObject({ time_range: '1h' })
    expect(ops('alert-events')[0].params).toMatchObject({ limit: 20 })
    for (const p of ['realtime-traffic', ...PANELS]) expect(ops(p)).toHaveLength(1)
    // the error summary: the last hour as a start and an end, a minute a column (the dashboard's default for an hour), in the server's zone; upstream's distribution is not read
    expect(summary()).toHaveLength(1)
    const s = summary()[0].params
    expect(spanOf(s)).toBe(3600_000)
    expect(Math.abs(Date.now() - Date.parse(String(s.end_time)))).toBeLessThan(60_000)
    expect(s).toMatchObject({ granularity: 'minute' })
    expect(typeof s.timezone).toBe('string')
    expect(s.platform).toBeUndefined()
    expect(ops('dashboard/error-distribution')).toHaveLength(0)

    expect($('[data-test=ops-rate-qps]')!.textContent).toBe('1.5')
    expect($('[data-test=ops-rate-qpsPeak]')!.textContent).toBe('4.25')
    expect($('[data-test=ops-rate-qpsAvg]')!.textContent).toBe('1.2')
    expect($('[data-test=ops-rate-tps]')!.textContent).toBe('5,200')
    expect($('[data-test=ops-rate-tpsPeak]')!.textContent).toBe('9,800')
    // the error distribution: its total is the sum of its reasons, each named in plain words
    const counts = distRows().map((r) => Number(r.querySelectorAll('td')[1].textContent!.replace(/,/g, '')))
    expect($('[data-test=ops-error-total]')!.textContent).toBe(formatNumber(counts.reduce((a, b) => a + b, 0)))
    expect(reasonOf('upstream_server_error').textContent).toContain('上游服务出错')
    // alert severity is P0..P3 (upstream's own ladder), P0 the most severe
    expect($$('[data-test=ops-alert]').slice(0, 2).map((a) => [...a.querySelectorAll('button > *')].slice(0, 3).map((c) => c.textContent!.trim()))).toEqual([
      ['P0', '错误率过高', '告警中'],
      ['P1', 'P99 延迟升高', '已恢复']
    ])
    expect($$('[data-test=ops-severity]').slice(0, 2).map((e) => e.className.match(/gx-tag-(danger|warning)/)?.[1])).toEqual(['danger', 'warning'])
    expect($$('[data-test=ops-alert]')).toHaveLength(20)
    // the upstream console is hidden: no 高级运维 link
    expect($('[data-test=ops-console-link]')).toBeNull()
    expect($$('a').some((a) => a.getAttribute('href')?.startsWith('/console'))).toBe(false)
  })

  it('another window asks the three windowed panels again with it, not the alerts', async () => {
    await mount()
    click($('[data-test=ops-range] [data-value="6h"]'))
    await waitFor(() => PANELS.slice(0, 2).every((p) => ops(p).length === 2) && summary().length === 2)
    for (const p of PANELS.slice(0, 2)) expect(ops(p)[1].params).toMatchObject({ time_range: '6h' })
    expect(spanOf(summary()[1].params)).toBe(6 * 3600_000)
    await flushPromises()
    expect(ops('alert-events')).toHaveLength(1)
  })

  it('a reason opens the failed requests of its status codes; 全部错误请求 sends no status filter', async () => {
    pinErrorHour()
    await mount()
    click(reasonOf('upstream_server_error').querySelector('[data-test=ops-error-reason-open]'))
    await waitFor(() => drawerRows().length === 3)
    // the `errors` view is sent, not left to the server's default: the reason's errors all count against the SLA
    expect(ops('request-errors')[0].params).toMatchObject({ time_range: '1h', status_codes: '502', view: 'errors', page: 1, page_size: 20, sort_by: 'created_at', sort_order: 'desc' })
    expect(drawerRows().every((r) => r.textContent!.includes('502'))).toBe(true)
    expect(drawerRows()[0].textContent).toContain('upstream answered an error')

    // 5 rows count against the SLA; the business-limited 429 is not among them
    click($('[data-test=ops-all-errors]'))
    await waitFor(() => drawerRows().length === 5)
    expect(ops('request-errors')[1].params.status_codes).toBeUndefined()
    expect(ops('request-errors')[1].params).toMatchObject({ time_range: '1h', view: 'errors', page: 1 })
  })

  it('the users of the failed requests are people (resolved in one request), not the synthetic upstream addresses; a user GateX does not know keeps the address, marked', async () => {
    await mount()
    click($('[data-test=ops-all-errors]'))
    await waitFor(() => drawerRows().length === 5)
    await waitFor(() => $$('[data-test=ops-errors-drawer] [data-test=ops-who]').length > 0)
    expect(cap.where('GET', '/admin/native-users/resolve')).toHaveLength(1)
    const who = drawerRows().map((r) => r.querySelector('[data-test=ops-who], [data-test=ops-upstream-user]')!.textContent!.replace(/\s+/g, ' ').trim())
    // name, team code and the real e-mail
    expect(who.some((w) => w.startsWith('Alice') && w.includes('rd') && w.endsWith('alice@gatex.dev'))).toBe(true)
    expect(who.some((w) => w.startsWith('Bob') && w.includes('platform') && w.endsWith('bob@gatex.dev'))).toBe(true)
    // 9001 has no member row: the upstream address, labelled
    expect(who).toContain('legacy@upstream.invalid上游用户')
    // and the synthetic `<team code>-<e-mail>` address of a known person is nowhere
    expect(document.body.textContent).not.toContain('rd-alice@gatex.dev')
    expect($('[data-test=ops-who-failed]')).toBeNull()
  })

  it('when the lookup of the people fails the rows keep the upstream address, marked, and the drawer says why', async () => {
    await mount(() => setMockFault({ method: 'GET', path: '/gatex/admin/native-users/resolve', status: 500, body: { code: 500, message: 'x' } }))
    click($('[data-test=ops-all-errors]'))
    await waitFor(() => !!$('[data-test=ops-who-failed]'))
    expect(drawerRows()[0].textContent).toContain('上游用户')
    expect($('[data-test=ops-who-failed]')!.textContent).toBe('无法读取用户信息，下列为上游用户地址。')
  })
})

describe('OpsView: ops monitoring is switched off', () => {
  it('by the admin settings: the empty state with the link to 系统设置, and no ops request', async () => {
    await mount(() => setMockFlags({ ops_monitoring_enabled: false }), false)
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    await flushPromises()
    expect($('[data-test=ops-disabled]')!.textContent).toContain('运维监控未开启')
    expect($('[data-test=ops-disabled]')!.textContent).not.toContain('控制台')
    expect($('[data-test=ops-settings-link]')!.getAttribute('href')).toBe('/platform/settings')
    expect(cap.where('GET', '/admin/ops/')).toHaveLength(0)
    expect($('[data-test=ops-range]')).toBeNull()
    expect($('[data-test=ops-console-link]')).toBeNull()
  })

  it('by the endpoints\' own 404 OPS_DISABLED when the settings could not say', async () => {
    await mount(() => {
      setMockFlags({ ops_monitoring_enabled: false })
      setMockFault({ method: 'GET', path: '/admin/settings', status: 500, body: { code: 500, message: 'x' }, times: 1 })
    }, false)
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    expect(ops('realtime-traffic').length).toBeGreaterThan(0)
    expect($('[data-test=ops-throughput]')).toBeNull()
  })
})

describe('OpsView: failures and incomplete answers', () => {
  it('a panel that fails shows its own error and retry; the others are there', async () => {
    await mount(() => setMockFault({ method: 'GET', path: '/admin/ops/dashboard/latency-histogram', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-latency-error]'))
    expect(distRows().length).toBeGreaterThan(0)
    click(btn('重试', $('[data-test=ops-latency-error]')!))
    await waitFor(() => !$('[data-test=ops-latency-error]') && ops('dashboard/latency-histogram').length === 2)
  })

  it('the error summary fails: its own error and retry, the other panels are there', async () => {
    await mount(() => setMockFault({ method: 'GET', path: SUMMARY, status: 500, body: { code: 500, message: 'boom' }, times: 1 }), false)
    await waitFor(() => !!$('[data-test=ops-dist-error]') && !!$('[data-test=ops-latency] [data-test=chart-bar]'))
    click(btn('重试', $('[data-test=ops-dist-error]')!))
    await waitFor(() => distRows().length > 0)
    expect(summary()).toHaveLength(2)
  })

  it('the error log cannot be trusted for the window: dashes and why, never 0', async () => {
    await mount(() => setMockProviderErrors({ available: false, reason: 'ops_disabled' }), false)
    await waitFor(() => !!$('[data-test=ops-error-unavailable]'))
    expect($('[data-test=ops-error-total]')!.textContent).toBe('—')
    expect($('[data-test=ops-error-unavailable]')!.textContent).toContain('运维监控未开启')
    expect(distRows()).toHaveLength(0)
    // the button to the whole list is still there: the list is upstream's own
    expect($('[data-test=ops-all-errors]')).toBeTruthy()
  })

  it('answers with fields missing render as zeros and dashes, never NaN or undefined', async () => {
    const body = (data: unknown) => ({ code: 0, message: 'success', data })
    cap = captureRequests()
    await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => {
      setMockFault({ method: 'GET', path: '/admin/ops/realtime-traffic', body: body({ enabled: false, summary: null }) })
      setMockFault({ method: 'GET', path: '/admin/ops/dashboard/snapshot-v2', body: body({ generated_at: '', overview: {}, throughput_trend: { points: null }, error_trend: {} }) })
      setMockFault({ method: 'GET', path: '/admin/ops/dashboard/latency-histogram', body: body({ buckets: null }) })
      setMockFault({ method: 'GET', path: SUMMARY, body: body({ errors: { available: true }, total: 0, reasons: null, trend: null }) })
      setMockFault({ method: 'GET', path: '/admin/ops/alert-events', body: body(null) })
    })
    await waitFor(() => !!$('[data-test=ops-alerts-empty]') && $('[data-test=ops-requests]')?.textContent === '0')
    await flushPromises()
    const text = document.body.textContent!
    expect(text).not.toMatch(/NaN|undefined|null/)
    expect($('[data-test=ops-rate-qps]')!.textContent).toBe('0')
    // nothing is served, nothing is scored: the ring says idle, and the figures a server left out are dashes
    expect($('[data-test=ops-health-status]')!.textContent).toBe('待机')
    expect($('[data-test=ops-sla]')!.textContent).toBe('-')
    expect($('[data-test=ops-duration-p99]')!.textContent).toBe('-')
    expect($('[data-test=ops-error-rate]')!.textContent).toBe('-')
    expect($('[data-test=ops-error-dist]')!.textContent).toContain('该时间窗口内没有错误请求')
    expect($$('[data-test$=-error]')).toHaveLength(0)
  })
})

describe('OpsView: a refresh that fails, and a switch that comes back on', () => {
  it('the panel keeps its data and says from when it is; the other panels and the header are not touched', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    await mount()
    const headerBefore = $('[data-test=ops-updated]')!.textContent
    expect(headerBefore).toMatch(/更新于 \d{2}:\d{2}:\d{2}/)
    expect($$('[data-test^=ops-stale-]')).toHaveLength(0)
    setMockFault({ method: 'GET', path: '/admin/ops/dashboard/latency-histogram', status: 500, body: { code: 500, message: 'boom' } })
    await waitFor(() => {
      vi.advanceTimersByTime(15000)
      return !!$('[data-test=ops-stale-latency]')
    })
    expect($('[data-test=ops-stale-latency]')!.textContent).toMatch(/^更新失败，显示的是 \d{2}:\d{2} 的数据$/)
    // the data it had is still drawn, and there is no error box in its place
    expect($('[data-test=ops-latency-error]')).toBeNull()
    expect($$('[data-test=ops-latency] [data-test=chart-bar-item]').length).toBeGreaterThan(0)
    expect($$('[data-test^=ops-stale-]').map((e) => e.getAttribute('data-test'))).toEqual(['ops-stale-latency'])
    expect(distRows().length).toBeGreaterThan(0)
  })

  it('the header time is the last moment ALL panels were fresh: absent while one has never loaded, set once it has', async () => {
    await mount(() => setMockFault({ method: 'GET', path: '/admin/ops/dashboard/latency-histogram', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-latency-error]'))
    await flushPromises()
    expect(distRows().length).toBeGreaterThan(0)
    expect($('[data-test=ops-updated]')).toBeNull()
    click(btn('重试', $('[data-test=ops-latency-error]')!))
    await waitFor(() => !!$('[data-test=ops-updated]'))
    expect($('[data-test=ops-updated]')!.textContent).toMatch(/更新于 \d{2}:\d{2}:\d{2}/)
  })

  it('the errors drawer follows the window while it is open', async () => {
    pinErrorHour()
    await mount()
    click(reasonOf('upstream_server_error'))
    await waitFor(() => drawerRows().length === 3)
    click($('[data-test=ops-range] [data-value="6h"]'))
    await waitFor(() => ops('request-errors').length === 2)
    expect(ops('request-errors')[1].params).toMatchObject({ time_range: '6h', status_codes: '502', page: 1 })
    await waitFor(() => drawerRows().length === 3)
  })

  it('switched off by the settings, then turned on: coming back to the tab reads the settings again and the panels load, without a reload', async () => {
    await mount(() => setMockFlags({ ops_monitoring_enabled: false }), false)
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    // still off: looked at again, still the empty state, and the ops endpoints are not asked
    setHidden(true)
    setHidden(false)
    await waitFor(() => cap.where('GET', '/admin/settings').length === 2)
    await answered()
    expect($('[data-test=ops-disabled]')).not.toBeNull()
    expect(cap.where('GET', '/admin/ops/')).toHaveLength(0)
    // turned on in the console meanwhile
    setMockFlags({ ops_monitoring_enabled: true })
    setHidden(true)
    setHidden(false)
    await waitFor(() => !$('[data-test=ops-disabled]') && distRows().length > 0)
    expect($('[data-test=ops-range]')).not.toBeNull()
    expect(cap.where('GET', '/admin/settings')).toHaveLength(3)
  })

  it('refused by the endpoints (404 OPS_DISABLED), then turned on: the endpoint\'s own answer brings the panels back', async () => {
    await mount(() => {
      setMockFlags({ ops_monitoring_enabled: false })
      setMockFault({ method: 'GET', path: '/admin/settings', status: 500, body: { code: 500, message: 'x' }, times: 1 })
    }, false)
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    await flushPromises()
    // still off: the probe is refused again and the empty state stays (no flash of empty panels)
    setHidden(true)
    setHidden(false)
    await waitFor(() => cap.where('GET', '/admin/settings').length === 2)
    await answered()
    expect($('[data-test=ops-disabled]')).not.toBeNull()
    setMockFlags({ ops_monitoring_enabled: true })
    setHidden(true)
    setHidden(false)
    await waitFor(() => !$('[data-test=ops-disabled]') && distRows().length > 0 && $$('[data-test=ops-alert]').length > 0)
  })

  it('while switched off the switch is looked at again once a minute, not on every tick', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    await mount(() => setMockFlags({ ops_monitoring_enabled: false }), false)
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    const settings = () => cap.where('GET', '/admin/settings').length
    expect(settings()).toBe(1)
    for (let i = 0; i < 3; i++) {
      vi.advanceTimersByTime(15000)
      await flushPromises()
    }
    expect(settings()).toBe(1)
    vi.advanceTimersByTime(15000)
    await waitFor(() => settings() === 2)
  })
})

describe('OpsView: polling', () => {
  it('refreshes on an interval, asks nothing while the tab is hidden, and everything at once when it is visible again', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    await mount()
    const counts = () => ({ rt: ops('realtime-traffic').length, snap: ops('dashboard/snapshot-v2').length, alerts: ops('alert-events').length })
    expect(counts()).toEqual({ rt: 1, snap: 1, alerts: 1 })

    // first tick: the realtime rate only
    vi.advanceTimersByTime(15000)
    await waitFor(() => counts().rt === 2)
    await flushPromises()
    expect(counts()).toEqual({ rt: 2, snap: 1, alerts: 1 })
    // second tick: the other panels too
    vi.advanceTimersByTime(15000)
    await waitFor(() => counts().rt === 3 && counts().snap === 2 && counts().alerts === 2)
    await flushPromises()
    await flushPromises()

    // hidden: nothing, however long
    setHidden(true)
    const atHide = counts()
    vi.advanceTimersByTime(10 * 60 * 1000)
    await flushPromises()
    await flushPromises()
    expect(counts()).toEqual(atHide)
    expect(atHide).toEqual({ rt: 3, snap: 2, alerts: 2 })

    // visible again: all panels at once, then the interval goes on
    setHidden(false)
    await waitFor(() => counts().rt === 4 && counts().snap === 3 && counts().alerts === 3)
    // A tick that finds the refresh still running is skipped, not queued: the next interval after it picks up.
    await waitFor(() => {
      vi.advanceTimersByTime(15000)
      return counts().rt >= 5
    })
  })

  it('stops with the page', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    const { w } = await mount()
    w.unmount()
    vi.advanceTimersByTime(60000)
    await flushPromises()
    expect(ops('realtime-traffic')).toHaveLength(1)
    setHidden(false)
    await flushPromises()
    expect(ops('realtime-traffic')).toHaveLength(1)
  })

  it('a hidden tab that was never visible starts polling when it is shown', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    hidden = true
    await mount()
    vi.advanceTimersByTime(60000)
    await flushPromises()
    expect(ops('realtime-traffic')).toHaveLength(1)
    setHidden(false)
    await waitFor(() => ops('realtime-traffic').length === 2)
  })
})
