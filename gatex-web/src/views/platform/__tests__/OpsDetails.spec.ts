import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockFlags } from '@/api/mock/adminData'
import { mockFireAlert, mockResolveAlert, setMockOpsRealtime } from '@/api/mock/platformData'
import { setMockRequestLog } from '@/api/mock/teamUsageData'
import { useSessionStore } from '@/stores/session'
import OpsView from '../OpsView.vue'
import { $, $$, btn, captureRequests, click, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 20000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
let page: Awaited<ReturnType<typeof mountView>>

const ops = (name: string) => cap.where('GET', `/admin/ops/${name}`)
/** The requests to exactly this path (`ops('request-errors/60')` would also match `.../60/upstream-errors`). */
const exact = (name: string) => cap.calls.filter((c) => c.method === 'GET' && c.url.endsWith(`/admin/ops/${name}`))
const text = (sel: string) => ($(sel)?.textContent ?? '').replace(/\s+/g, ' ').trim()
const rowsOf = (root: string) => $$(`${root} tbody tr`).filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const errorRows = () => rowsOf('[data-test=ops-errors-drawer]')
const requestRows = () => rowsOf('[data-test=ops-requests-drawer]')

async function mount(url = '/platform/ops', setup?: () => void) {
  cap = captureRequests()
  page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, url, async () => setup?.())
  await waitFor(() => !!$('[data-test=ops-sla]') && $$('[data-test=ops-alert]').length > 0 && $$('[data-test=ops-conc-row]').length > 0)
  await flushPromises()
}

async function pick(root: string, label: string) {
  click($(`${root} button`))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.includes(label)))
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  vi.useRealTimers()
  cap?.stop()
  con.restore()
  cleanup()
})

describe('运维监控: 并发 / 排队', () => {
  const rows = () => $$('[data-test=ops-conc-row]').map((r) => r.textContent!.replace(/\s+/g, ' ').trim())

  it('the level follows the filter: platforms, then the groups of a platform, then the accounts of a group; a row is the way down', async () => {
    await mount()
    expect(text('[data-test=ops-conc-level]')).toBe('按平台')
    // anthropic: 18 + 13 of 36 (86 %), 2 queued; one of its two accounts is rate limited. openai: 13 of 84 over five
    // accounts, one in error and one overloaded (not available), 1 queued
    expect(rows()).toEqual(['Anthropic31 / 36 · 86%可用 1/2限流 1队列 2', 'OpenAI13 / 84 · 15%可用 3/5异常 1队列 1'])
    expect(ops('concurrency')[0].params.platform).toBeUndefined()
    expect(ops('account-availability')).toHaveLength(1)

    click($$('[data-test=ops-conc-pick]')[0])
    await waitFor(() => text('[data-test=ops-conc-level]') === '按分组')
    expect(ops('concurrency').at(-1)!.params).toMatchObject({ platform: 'anthropic' })
    expect(ops('account-availability').at(-1)!.params).toMatchObject({ platform: 'anthropic' })
    expect(page.router.currentRoute.value.query.platform).toBe('anthropic')
    // its accounts are in two groups: their own and the catalog's public group (a composite group, listed too)
    await waitFor(() => rows().length === 2)
    expect(rows()[0]).toContain('Claude 标准')
    expect(rows()[1]).toContain('gatex-public')

    click($('[data-test=ops-conc-pick]'))
    await waitFor(() => text('[data-test=ops-conc-level]') === '按账号')
    expect(ops('concurrency').at(-1)!.params).toMatchObject({ platform: 'anthropic', group_id: 1 })
    await waitFor(() => rows().length === 2)
    // the limited one first (what needs attention), with how long the limit lasts; the healthy one after it
    expect(rows()[0]).toContain('anthropic-backup')
    expect(rows()[0]).toContain('限流 2 分钟')
    expect(rows()[1]).toContain('anthropic-main')
    expect(rows()[1]).toContain('可用')
    expect(rows()[1]).toContain('18 / 20 · 90%')
    expect($$('[data-test=ops-conc-row]')[1].querySelector('.text-danger-500')).not.toBeNull() // 90 % is red
  })

  it('an account in error is marked, with the reason', async () => {
    await mount('/platform/ops?platform=openai&group_id=2')
    await waitFor(() => rows().length === 1)
    expect(rows()[0]).toContain('openai-main')
    expect(rows()[0]).toContain('异常')
    expect(rows()[0]).toContain('invalid api key')
    // the server's 4 of 30 is 13.333...: shown as 13 %, never as a long fraction
    expect(rows()[0]).toContain('4 / 30 · 13%')
    expect(rows()[0]).not.toMatch(/13\.\d/)
  })

  it('用户 does not show the resource list while its own list is loading (nor the old users on the way back)', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/admin/ops/user-concurrency', delayMs: 400, times: 1 })
    click($('[data-test=ops-conc-view] [data-value="user"]'))
    await waitFor(() => !$('[data-test=ops-conc-rows]'))
    expect($('[data-test=ops-concurrency] .gx-skeleton')).not.toBeNull()
    await waitFor(() => rows().length === 3)
    click($('[data-test=ops-conc-view] [data-value="resource"]'))
    await waitFor(() => rows().length === 2)
    setMockFault({ method: 'GET', path: '/admin/ops/user-concurrency', delayMs: 400, times: 1 })
    click($('[data-test=ops-conc-view] [data-value="user"]'))
    await waitFor(() => !$('[data-test=ops-conc-rows]'))
  })

  it('the realtime monitor off answers empty maps (and the page lists nothing, whichever view)', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockOpsRealtime(false))
    await waitFor(() => !!$('[data-test=ops-conc-off]'))
    click($('[data-test=ops-conc-view] [data-value="user"]'))
    await waitFor(() => ops('user-concurrency').length === 1)
    await waitFor(() => !!$('[data-test=ops-conc-off]') && !$('[data-test=ops-conc-rows]'))
  })

  it('用户: the upstream users by what they hold, named through the resolver; a user GateX does not know keeps its address, marked', async () => {
    await mount()
    click($('[data-test=ops-conc-view] [data-value="user"]'))
    await waitFor(() => text('[data-test=ops-conc-level]') === '按用户' && rows().length === 3)
    expect(ops('user-concurrency')).toHaveLength(1)
    await waitFor(() => $$('[data-test=ops-conc-rows] [data-test=ops-who]').length === 2)
    const r = rows()
    expect(r[0]).toMatch(/^Alice.*rd.*alice@gatex\.dev3 \/ 5 · 60%队列 1$/)
    expect(r[1]).toContain('legacy@upstream.invalid')
    expect(r[1]).toContain('上游用户')
    expect(r[2]).toMatch(/^Bob/)
    // the server's load is a raw ratio (1 of 3 is 33.33...): the page rounds what it shows
    expect(r[2]).toContain('1 / 3 · 33%')
    expect(cap.where('GET', '/admin/native-users/resolve').length).toBeGreaterThan(0)
    // and back
    click($('[data-test=ops-conc-view] [data-value="resource"]'))
    await waitFor(() => text('[data-test=ops-conc-level]') === '按平台' && rows().length === 2)
  })

  it('the realtime monitor off in the ops settings: it says so and lists nothing', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockOpsRealtime(false))
    await waitFor(() => !!$('[data-test=ops-conc-off]'))
    expect(text('[data-test=ops-conc-off]')).toBe('已在设置中关闭实时监控。')
    expect($('[data-test=ops-conc-rows]')).toBeNull()
  })

  it('a failed read has its own error and retry; a failed refresh keeps the list and says from when it is', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockFault({ method: 'GET', path: '/admin/ops/concurrency', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-conc-error]'))
    expect($('[data-test=ops-sla]')).not.toBeNull()
    click(btn('重试', $('[data-test=ops-conc-error]')!))
    await waitFor(() => rows().length === 2)
    setMockFault({ method: 'GET', path: '/admin/ops/concurrency', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=ops-refresh]'))
    await waitFor(() => !!$('[data-test=ops-stale-concurrency]'))
    expect(rows()).toHaveLength(2)
    expect($('[data-test=ops-conc-error]')).toBeNull()
  })

  it('the refresh button reads it again, with the filter', async () => {
    await mount('/platform/ops?platform=openai')
    const before = ops('concurrency').length
    click($('[data-test=ops-refresh]'))
    await waitFor(() => ops('concurrency').length === before + 1)
    expect(ops('concurrency').at(-1)!.params).toMatchObject({ platform: 'openai' })
  })
})

describe('运维监控: 错误分布 and 错误明细', () => {
  const counts = (o: Record<string, number> = {}) => ({ upstream: 0, upstream_429: 0, upstream_529: 0, platform: 0, client: 0, business_limited: 0, stream_failed: 0, stream_blocked: 0, ...o })
  /** A summary of known numbers: three reasons, one all SLA, one none, one both; one more of failures inside a stream only. */
  const FIXED = {
    start: '',
    end: '',
    granularity: 'hour',
    errors: { available: true, reason: '', retention_days: null, dropped_attempts: 0 },
    total: 7,
    sla: 4,
    classes: counts({ upstream: 3, platform: 1, business_limited: 2, stream_failed: 1 }),
    recovered: { total: 2, upstream: 2, upstream_429: 0, upstream_529: 0 },
    reasons: [
      { key: 'upstream_server_error', count: 3, sla: 3, codes: [502], classes: counts({ upstream: 3 }) },
      { key: 'no_available_account', count: 2, sla: 1, codes: [503], classes: counts({ platform: 1, business_limited: 1 }) },
      { key: 'user_limit', count: 1, sla: 0, codes: [429], classes: counts({ business_limited: 1 }) },
      { key: 'upstream_timeout', count: 1, sla: 0, codes: [504], classes: counts({ stream_failed: 1 }) }
    ],
    trend: [{ start: '2026-11-20 10:00', total: 7, classes: counts({ upstream: 3, platform: 1, business_limited: 2, stream_failed: 1 }), recovered: 2 }]
  }
  const fixed = () => setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/error-summary', body: { code: 0, message: 'success', data: FIXED } })
  const openReason = (key: string) => click($(`[data-test=ops-error-reason][data-reason=${key}] [data-test=ops-error-reason-open]`))

  it('the distribution: the total, SLA or not by class, the reasons; a reason opens the list at its codes in its view, and the codes can be dropped', async () => {
    await mount('/platform/ops', fixed)
    await waitFor(() => $$('[data-test=ops-error-reason]').length === 4)
    expect(text('[data-test=ops-error-total]')).toBe('7')
    expect(text('[data-test=ops-error-sla]')).toBe('4')
    expect(text('[data-test=ops-error-not-sla]')).toBe('3')
    expect(text('[data-test=ops-error-recovered]')).toBe('另有 2 次上游失败重试后成功，不算错误')
    // a class keeps its colour wherever it is drawn: upstream red, business-limited grey
    expect($('[data-test=ops-error-class][data-class=upstream] span')!.className).toContain('bg-danger-500')
    expect($('[data-test=ops-error-class][data-class=business_limited] span')!.className).toContain('bg-ink-400')
    // a failure inside a started stream is the light red in the legend, the share bar and the columns alike
    expect($('[data-test=ops-error-class][data-class=stream_failed] span')!.className).toContain('bg-danger-300')
    expect($$('[data-test=ops-error-split] span')[3].className).toContain('bg-danger-300')
    expect($$('[data-test=ops-error-bucket] span').filter((s) => s.className.includes('bg-danger-300'))).toHaveLength(1)
    // the share bar: a segment grows with its count
    expect($$('[data-test=ops-error-split] span').map((s) => s.getAttribute('style'))).toEqual([3, 1, 2, 1].map((n) => `flex-grow: ${n};`))
    // the failures inside a started stream are not in the error list: that reason opens nothing, and says why
    const inStream = $('[data-test=ops-error-reason][data-reason=upstream_timeout]')!
    expect(inStream.querySelector('[data-test=ops-error-reason-open]')).toBeNull()
    expect(inStream.querySelector('td > span')!.getAttribute('title')).toContain('不在错误明细列表里')
    const asked = ops('request-errors').length
    click(inStream)
    await flushPromises()
    expect(ops('request-errors')).toHaveLength(asked)

    // every error of the reason counts against the SLA: 计入 SLA; all are the upstream's: its owner
    openReason('upstream_server_error')
    await waitFor(() => errorRows().length === 3)
    expect(text('[data-test=ops-errors-codes]')).toContain('状态码：502')
    expect(ops('request-errors').at(-1)!.params).toMatchObject({ status_codes: '502', view: 'errors', error_owner: 'provider' })
    // the owner is a preset: the 更多 panel stays closed (the codes line is not covered), the filter button counts it
    expect($('[data-test=ops-errors-filters] [data-test=query-filter-more]')!.getAttribute('data-state')).toBe('closed')
    expect($('[data-test=ops-errors-filters] [data-test=qf-badge]')!.textContent!.trim()).toBe('1')
    // none does: 不计入 SLA (the business-limited 429 of the mock), of no one owner
    openReason('user_limit')
    await waitFor(() => ops('request-errors').at(-1)!.params.view === 'excluded' && errorRows().length === 1)
    expect(ops('request-errors').at(-1)!.params).toMatchObject({ status_codes: '429', view: 'excluded' })
    expect(ops('request-errors').at(-1)!.params.error_owner).toBeUndefined()
    expect($('[data-test=ops-errors-filters] [data-test=qf-badge]')).toBeNull()
    expect(errorRows()[0].textContent).toContain('429')
    // some do: 全部
    openReason('no_available_account')
    await waitFor(() => ops('request-errors').at(-1)!.params.view === 'all')
    expect(ops('request-errors').at(-1)!.params).toMatchObject({ status_codes: '503' })
    expect(ops('request-errors').at(-1)!.params.error_owner).toBeUndefined()

    openReason('upstream_server_error')
    await waitFor(() => ops('request-errors').at(-1)!.params.status_codes === '502' && errorRows().length === 3)
    click($('[data-test=ops-errors-codes-clear]'))
    await waitFor(() => errorRows().length === 5)
    expect(ops('request-errors').at(-1)!.params.status_codes).toBeUndefined()
    expect($('[data-test=ops-errors-codes]')).toBeNull()
  })

  it('全部错误请求 opens the list in the SLA view, without codes, after a reason opened it elsewhere', async () => {
    await mount('/platform/ops', fixed)
    await waitFor(() => $$('[data-test=ops-error-reason]').length === 4)
    openReason('user_limit')
    await waitFor(() => errorRows().length === 1)
    click($('[data-test=ops-all-errors]'))
    await waitFor(() => ops('request-errors').at(-1)!.params.view === 'errors' && errorRows().length === 5)
    expect(ops('request-errors').at(-1)!.params.status_codes).toBeUndefined()
  })

  it('请求错误 from the card: search, status, phase, owner, view and sort are asked of the server; reset goes back to the default view', async () => {
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    expect(ops('request-errors')).toHaveLength(1)
    expect(ops('request-errors')[0].params).toMatchObject({ time_range: '1h', view: 'errors', sort_by: 'created_at', sort_order: 'desc', page: 1, page_size: 20 })

    // the view: what the SLA leaves out is one row
    await pick('[data-test=ops-errors-view]', '不计入 SLA')
    await waitFor(() => errorRows().length === 1)
    expect(ops('request-errors').at(-1)!.params).toMatchObject({ view: 'excluded' })
    expect(errorRows()[0].textContent).toContain('429')
    await pick('[data-test=ops-errors-view]', '全部')
    await waitFor(() => errorRows().length === 6)

    await pick('[data-test=ops-errors-status]', '500')
    await waitFor(() => errorRows().length === 1)
    expect(ops('request-errors').at(-1)!.params).toMatchObject({ status_codes: '500', view: 'all' })
    // there is no "the others" choice: no list handler reads `status_codes_other` (only the repository knows it)
    click($('[data-test=ops-errors-status] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).not.toContain('其他')
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toContain('502')
    click($$('[role=option]').find((o) => o.textContent!.trim() === '全部状态码'))
    await waitFor(() => ops('request-errors').at(-1)!.params.status_codes === undefined)
    expect(cap.calls.some((c) => 'status_codes_other' in c.params)).toBe(false)
    await pick('[data-test=ops-errors-owner]', '客户端')
    await waitFor(() => ops('request-errors').at(-1)!.params.error_owner === 'client')
    await waitFor(() => !!$('[data-test=list-no-results]'))
    await pick('[data-test=ops-errors-phase]', '上游')
    await waitFor(() => ops('request-errors').at(-1)!.params.phase === 'upstream')

    // reset: the default view again
    click($('[data-test=ops-errors-drawer] [data-test=qf-reset]'))
    await waitFor(() => errorRows().length === 5)
    expect(ops('request-errors').at(-1)!.params).toMatchObject({ view: 'errors' })
    expect(ops('request-errors').at(-1)!.params.error_owner).toBeUndefined()
    expect(ops('request-errors').at(-1)!.params.phase).toBeUndefined()
  })

  it('the search is the server\'s (after a pause), and a sort click asks for that sort', async () => {
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    const input = $('[data-test=ops-errors-search] input, input[data-test=ops-errors-search]') as HTMLInputElement
    input.value = 'req-err-59'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await waitFor(() => ops('request-errors').at(-1)!.params.q === 'req-err-59')
    await waitFor(() => errorRows().length === 1)
    click($('[data-test=ops-errors-drawer] [data-test=qf-reset]'))
    await waitFor(() => errorRows().length === 5)
    const header = $$('[data-test=ops-errors-drawer] thead th').find((th) => th.textContent!.includes('状态码'))!
    click(header)
    await waitFor(() => ops('request-errors').at(-1)!.params.sort_by === 'status_code')
    expect(ops('request-errors').at(-1)!.params.page).toBe(1)
  })

  it('上游错误: the other list (its own endpoint), by account; switching back asks the first again', async () => {
    await mount()
    click($('[data-test=ops-open-upstream]'))
    await waitFor(() => errorRows().length === 4)
    expect(ops('upstream-errors')).toHaveLength(1)
    expect(ops('upstream-errors')[0].params).toMatchObject({ view: 'errors', time_range: '1h' })
    // the upstream list reads no phase and no owner (it is fixed to the provider's upstream failures): neither is offered, sent, or counted as a filter
    expect($('[data-test=ops-errors-phase]')).toBeNull()
    expect($('[data-test=ops-errors-owner]')).toBeNull()
    expect(ops('upstream-errors')[0].params.phase).toBeUndefined()
    expect(ops('upstream-errors')[0].params.error_owner).toBeUndefined()
    expect($('[data-test=list-no-results]')).toBeNull()
    click($('[data-test=ops-errors-drawer] [data-test=qf-reset]'))
    await waitFor(() => ops('upstream-errors').length === 2)
    expect(ops('upstream-errors')[1].params.phase).toBeUndefined()
    // a call that failed and was recovered by a retry (the client got a success) is listed, and is not painted as a failure
    const recovered = errorRows().find((r) => r.textContent!.includes('recovered by a retry'))!
    expect(recovered).toBeDefined()
    expect(recovered.querySelector('.bg-danger-50, .bg-warning-50')).toBeNull()
    expect(errorRows().map((r) => r.textContent).join('|')).toContain('anthropic-main')
    expect(errorRows().map((r) => r.textContent).join('|')).toContain('openai-main')
    expect($('[data-test=ops-errors-kind] [aria-pressed=true]')!.textContent!.trim()).toBe('上游错误')
    click($('[data-test=ops-errors-kind] [data-value="request"]'))
    await waitFor(() => ops('request-errors').length === 1 && errorRows().length === 5)
  })

  it('the window, platform and group of the page reach the list and follow it while it is open', async () => {
    await mount('/platform/ops?platform=openai')
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => ops('request-errors').length === 1)
    expect(ops('request-errors')[0].params).toMatchObject({ platform: 'openai', time_range: '1h' })
    click($('[data-test=ops-range] [data-value="6h"]'))
    await waitFor(() => ops('request-errors').length === 2)
    expect(ops('request-errors')[1].params).toMatchObject({ platform: 'openai', time_range: '6h', page: 1 })
  })

  it('a list that cannot be read has its error and retry', async () => {
    await mount('/platform/ops', () => setMockFault({ method: 'GET', path: '/admin/ops/request-errors', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => !!$('[data-test=list-error]'))
    click($('[data-test=list-error] button'))
    await waitFor(() => errorRows().length === 5)
  })

  it('a link with open_error_details opens the list at that kind, once, and leaves the URL clean', async () => {
    await mount('/platform/ops?open_error_details=1&error_type=upstream&platform=anthropic')
    await waitFor(() => errorRows().length > 0)
    expect(ops('upstream-errors')).toHaveLength(1)
    expect(ops('request-errors')).toHaveLength(0)
    expect(page.router.currentRoute.value.query.open_error_details).toBeUndefined()
    expect(page.router.currentRoute.value.query.error_type).toBeUndefined()
    expect(page.router.currentRoute.value.query.platform).toBe('anthropic')
    cleanup()
    cap.stop()
    await mount('/platform/ops?open_error_details=true')
    await waitFor(() => ops('request-errors').length === 1)
  })

  it('a link waits for the switch: on a page that turns out to be off nothing is opened and nothing is asked', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops?open_error_details=1&error_type=upstream', async () => setMockFlags({ ops_monitoring_enabled: false }))
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    await flushPromises()
    expect(cap.where('GET', '/admin/ops/')).toHaveLength(0)
    expect($('[data-test=ops-errors-drawer]')).toBeNull()
  })

  it('a list that is refused with 404 OPS_DISABLED (the settings could not say) puts the page in its off state', async () => {
    const refused = { status: 404, body: { code: 404, message: 'Ops monitoring is disabled', reason: 'OPS_DISABLED' }, times: 1 }
    await mount()
    setMockFault({ method: 'GET', path: '/admin/ops/request-errors', ...refused })
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    cleanup()
    cap.stop()
    await mount()
    setMockFault({ method: 'GET', path: '/admin/ops/requests', ...refused })
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => !!$('[data-test=ops-disabled]'))
    cleanup()
    cap.stop()
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    setMockFault({ method: 'GET', path: '/admin/ops/request-errors/:id', ...refused })
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-disabled]'))
  })
})

describe('运维监控: 错误详情', () => {
  async function openDetail(first = 0) {
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    click($$('[data-test=ops-error-open]')[first])
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
  }

  it('a request error: who and what, the root cause, the payloads (indented, monospaced), the upstream calls behind it', async () => {
    await openDetail()
    expect(exact('request-errors/60')).toHaveLength(1)
    expect(text('[data-test=ops-detail-request-id]')).toBe('req-err-60')
    const meta = text('[data-test=ops-detail-meta]')
    expect(meta).toContain('claude-sonnet-4-5')
    expect(meta).toContain('claude-sonnet-4-5-20250929') // the model mapping
    expect(meta).toContain('/v1/messages')
    expect(meta).toContain('sk-abc123')
    expect(meta).toContain('流式')
    // the person, not the synthetic address
    await waitFor(() => !!$('[data-test=ops-error-detail] [data-test=ops-who]'))
    expect($('[data-test=ops-error-detail] [data-test=ops-who]')!.textContent).toContain('Alice')
    expect(document.body.textContent).not.toContain('rd-alice@gatex.dev')
    // the root cause: the upstream message first
    expect(text('[data-test=ops-detail-cause]')).toContain('upstream answered an error')
    // the payloads: client body and upstream detail (the upstream message equals the root cause and is its own section)
    const payloads = $$('[data-test=ops-detail-payload]')
    expect(payloads.length).toBeGreaterThanOrEqual(2)
    expect(payloads[0].className).toContain('font-mono')
    expect(payloads[0].textContent).toContain('"type": "upstream_error"') // indented JSON
    // the upstream call behind it, its body unfolds
    await waitFor(() => $$('[data-test=ops-related]').length === 1)
    expect(ops('request-errors/60/upstream-errors')[0].params).toMatchObject({ include_detail: '1', view: 'all' })
    expect($('[data-test=ops-related-body]')).toBeNull()
    click($('[data-test=ops-related-toggle]'))
    await waitFor(() => !!$('[data-test=ops-related-body]'))
    expect($('[data-test=ops-related-body]')!.textContent).toContain('overloaded_error')
    click($('[data-test=ops-related-toggle]'))
    await waitFor(() => !$('[data-test=ops-related-body]'))
    // nothing here writes: no resolve, no mark
    expect(cap.calls.filter((c) => c.method !== 'GET' && c.url.includes('/ops/'))).toHaveLength(0)
  })

  it('where the time went: only the latencies the server measured, each in ms; the upstream events are indented, their own bodies too', async () => {
    await openDetail()
    const labels = $$('[data-test=ops-detail-meta] dt').map((d) => d.textContent)
    expect(labels).toEqual(expect.arrayContaining(['路由耗时', '上游耗时', '响应耗时', '首 Token']))
    expect(labels).not.toContain('鉴权耗时') // null: not measured, not a zero
    const meta = text('[data-test=ops-detail-meta]')
    expect(meta).toContain('上游耗时1200 ms')
    expect(meta).toContain('首 Token380 ms')
    // the events section: indented JSON with the nested body opened (an object, not an escaped string)
    const events = $$('[data-test=ops-detail-payload]').map((p) => p.textContent!).find((s) => s.includes('"kind": "failover"'))!
    expect(events).toBeDefined()
    expect(events).toContain('"detail": {')
    expect(events).toContain('"code": "overloaded"')
    expect(events).not.toContain('\\"')
  })

  it('from a request id to the call list: 调用明细 · 全平台, opened on that request and its day', async () => {
    await openDetail()
    const link = $('[data-test=ops-detail-usage]') as HTMLAnchorElement
    const href = link.getAttribute('href')!
    expect(href).toMatch(/^\/usage\/all\?request=req-err-60&range_from=\d{4}-\d{2}-\d{2}&range_to=\d{4}-\d{2}-\d{2}$/)
  })

  const detailBody = (over: Record<string, unknown>) => ({
    code: 0,
    message: 'success',
    data: { id: 60, created_at: new Date().toISOString(), phase: 'upstream', type: 'upstream_error', error_owner: 'provider', status_code: 502, platform: 'anthropic', model: 'm', request_id: 'req-err-60', message: 'm', user_id: 1002, user_email: 'rd-alice@gatex.dev', account_name: '', group_name: '', error_body: '{}', ...over }
  })

  it('only the gateway\'s own request id leads to the call list; a client request id is shown and copyable but is not a link', async () => {
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    setMockFault({ method: 'GET', path: '/admin/ops/request-errors/:id', body: detailBody({ request_id: '', client_request_id: 'cli-abc' }), times: 1 })
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
    expect(text('[data-test=ops-detail-request-id]')).toBe('cli-abc')
    expect($('[data-test=ops-error-detail] [data-test=copy-button]')).not.toBeNull()
    expect($('[data-test=ops-detail-usage]')).toBeNull()
  })

  it('the detail tells the client status (what the gateway answered) from the upstream status; the upstream line is there only when one was recorded', async () => {
    await openDetail()
    // the mock's first request: the client got 502, the upstream had answered 400
    const labels = () => $$('[data-test=ops-detail-meta] dt').map((d) => d.textContent)
    expect(labels()).toContain('客户端状态码')
    expect(labels()).toContain('上游状态码')
    const dd = (label: string) => $$('[data-test=ops-detail-meta] dt').find((d) => d.textContent === label)!.nextElementSibling!.textContent!.trim()
    expect(dd('客户端状态码')).toBe('502')
    expect(dd('上游状态码')).toBe('400')
    // each upstream call behind it carries both
    await waitFor(() => $$('[data-test=ops-related]').length === 1)
    expect(text('[data-test=ops-related-upstream-status]')).toContain('上游')
    expect(text('[data-test=ops-related-client-status]')).toContain('客户端')
    cleanup()
    cap.stop()
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    setMockFault({ method: 'GET', path: '/admin/ops/request-errors/:id', body: detailBody({ status_code: 502, upstream_status_code: null }), times: 1 })
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
    expect(labels()).toContain('客户端状态码')
    expect(labels()).not.toContain('上游状态码')
  })

  it('an upstream error: the account, and no upstream calls behind it', async () => {
    await mount()
    click($('[data-test=ops-open-upstream]'))
    await waitFor(() => errorRows().length === 4)
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
    expect(exact('upstream-errors/80')).toHaveLength(1)
    expect(text('[data-test=ops-detail-meta]')).toContain('anthropic-main')
    expect($('[data-test=ops-detail-related]')).toBeNull()
    expect(ops('request-errors/')).toHaveLength(0)
  })

  const bodyReads = (id?: number) => cap.calls.filter((c) => c.method === 'GET' && (id === undefined ? /^\/gatex\/team\/error-records\/\d+\/body$/.test(c.url) : c.url === `/gatex/team/error-records/${id}/body`))
  const sectionKeys = () => $$('[data-test=ops-call-body] [data-test=call-section]').map((s) => s.getAttribute('data-section'))

  it('under the details: the stored request and response of the call (the row id), read once as the drawer opens, in AIStack\'s order', async () => {
    await openDetail()
    await waitFor(() => sectionKeys().length > 0)
    expect(bodyReads(60)).toHaveLength(1)
    expect(sectionKeys()).toEqual(['request-header', 'request-body', 'response-header', 'response-body'])
    expect($$('[data-test=ops-call-body] [data-test=section-title]').map((s) => s.textContent!.trim())).toEqual(['请求头 (Request Headers)', '请求参数 (Request Body)', '返回头 (Response Headers)', '返回参数 (Response Body)'])
    // below the existing details (the payloads and the upstream calls behind the request)
    await waitFor(() => $$('[data-test=ops-related]').length === 1)
    const related = $('[data-test=ops-detail-related]')!
    expect(related.compareDocumentPosition($('[data-test=ops-call-body]')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect($('[data-test=ops-call-body] [data-section=request-body] [data-test=call-payload]')!.textContent).toContain('"model": "claude-sonnet-4-5"')
    expect($('[data-test=ops-call-body] [data-section=response-body] [data-test=call-payload]')!.textContent).toContain('"message": "upstream answered an error"')
    // the drawer closed and another row opened: another read, of that row
    click($('[data-test=ops-error-detail]')!.closest('[role=dialog]')!.querySelector('button[aria-label]'))
    await waitFor(() => !$('[data-test=ops-error-detail]'))
    click($$('[data-test=ops-error-open]')[4])
    await waitFor(() => !!$('[data-test=ops-call-body] [data-test=body-error]'))
    expect(bodyReads(55)).toHaveLength(1)
    expect($('[data-test=ops-call-body] [data-test=body-error]')!.getAttribute('data-reason')).toBe('GATEX_REQUEST_LOG_NOT_RECORDED')
    expect(bodyReads()).toHaveLength(2)
  })

  it('a retry of the detail does not read the body again', async () => {
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    setMockFault({ method: 'GET', path: '/admin/ops/request-errors/:id', status: 500, body: { code: 500, message: '详情暂不可用' }, times: 1 })
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-detail-error]') && sectionKeys().length > 0)
    click(btn('重试', $('[data-test=ops-detail-error]')!))
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
    expect(bodyReads()).toHaveLength(1)
    expect(sectionKeys()).toHaveLength(4)
  })

  it('an upstream error with no client request behind it says so; with the request log off nothing is read', async () => {
    await mount()
    click($('[data-test=ops-open-upstream]'))
    await waitFor(() => errorRows().length === 4)
    click($$('[data-test=ops-error-open]')[2])
    await waitFor(() => !!$('[data-test=ops-call-body] [data-test=body-error]'))
    expect($('[data-test=ops-call-body] [data-test=body-error]')!.getAttribute('data-reason')).toBe('GATEX_REQUEST_LOG_NO_DETAIL')
    expect($('[data-test=ops-call-body] [data-test=body-retry]')).toBeNull()
    cleanup()
    cap.stop()
    await mount('/platform/ops', () => {
      setMockRequestLog({ enabled: false })
      void useSessionStore().refreshTeamContext()
    })
    await waitFor(() => useSessionStore().member?.request_log?.enabled === false)
    click($('[data-test=ops-open-upstream]'))
    await waitFor(() => errorRows().length === 4)
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
    expect($('[data-test=ops-call-body]')).toBeNull()
    expect(bodyReads()).toHaveLength(0)
  })

  it('a detail that cannot be read has its error and retry; failing upstream calls do not hide the detail', async () => {
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    setMockFault({ method: 'GET', path: '/admin/ops/request-errors/:id', status: 500, body: { code: 500, message: '详情暂不可用' }, times: 1 })
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-detail-error]'))
    expect(text('[data-test=ops-detail-error]')).toContain('详情暂不可用')
    click(btn('重试', $('[data-test=ops-detail-error]')!))
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
    cleanup()
    cap.stop()
    await mount()
    click($('[data-test=ops-open-errors]'))
    await waitFor(() => errorRows().length === 5)
    setMockFault({ method: 'GET', path: '/admin/ops/request-errors/:id/upstream-errors', status: 500, body: { code: 500, message: 'x' }, times: 1 })
    click($$('[data-test=ops-error-open]')[0])
    await waitFor(() => !!$('[data-test=ops-related-error]'))
    expect($('[data-test=ops-detail-meta]')).not.toBeNull()
  })
})

describe('运维监控: 请求明细', () => {
  it('the cards open it at their preset: all, only failures, the slowest, the slowest to the first token', async () => {
    await mount()
    const params = () => ops('requests').at(-1)!.params
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => requestRows().length === 14)
    expect(params()).toMatchObject({ kind: 'all', sort: 'created_at_desc', time_range: '1h', page: 1, page_size: 20 })
    expect(Number(params().page_size)).toBeLessThanOrEqual(100)

    click($('[data-test=ops-requests-preset] [data-value="error"]'))
    await waitFor(() => params().kind === 'error')
    await waitFor(() => requestRows().length === 5) // the failures: every third request
    click($('[data-test=ops-requests-preset] [data-value="duration"]'))
    await waitFor(() => params().sort === 'duration_desc')
    await waitFor(() => requestRows().length === 14)
    const ds = $$('[data-test=ops-request-duration]').map((c) => parseInt(c.textContent!, 10))
    expect(ds).toEqual([...ds].sort((a, b) => b - a))
    click($('[data-test=ops-requests-preset] [data-value="ttft"]'))
    await waitFor(() => params().sort === 'ttft_desc')
    expect(params()).toMatchObject({ kind: 'success' })
  })

  it('each card opens its own preset', async () => {
    await mount()
    const last = () => ops('requests').at(-1)!.params
    click($('[data-test=ops-open-sla]'))
    await waitFor(() => ops('requests').length === 1)
    expect(last()).toMatchObject({ kind: 'error' })
    expect($('[data-test=ops-requests-preset] [aria-pressed=true]')!.getAttribute('data-value')).toBe('error')
    click($('[data-test=ops-open-ttft]'))
    await waitFor(() => ops('requests').length === 2)
    expect(last()).toMatchObject({ kind: 'success', sort: 'ttft_desc' })
    click($('[data-test=ops-open-duration]'))
    await waitFor(() => ops('requests').length === 3)
    expect(last()).toMatchObject({ kind: 'all', sort: 'duration_desc' })
  })

  it('a failure leads to its error detail; every request to the call list; the request id can be copied', async () => {
    await mount()
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => requestRows().length === 14)
    expect($$('[data-test=ops-requests-drawer] [data-test=copy-button]')).toHaveLength(14)
    expect($$('[data-test=ops-request-error]')).toHaveLength(5)
    click($$('[data-test=ops-request-error]')[0])
    await waitFor(() => !!$('[data-test=ops-detail-meta]'))
    expect(exact('request-errors/60')).toHaveLength(1)
    const link = $$('[data-test=ops-request-usage]')[0]
    expect(link.getAttribute('href')).toMatch(/^\/usage\/all\?request=req-err-60&range_from=/)
  })

  it('the request id of a success is shown without its "client:" prefix (the call list link keeps it); a failure\'s id is as it is', async () => {
    await mount()
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => requestRows().length === 14)
    const ids = $$('[data-test=ops-requests-drawer] [data-test=ops-request-id]').map((c) => c.textContent)
    expect(ids).toHaveLength(14)
    expect(ids.some((i) => i!.startsWith('client:'))).toBe(false)
    expect(ids).toContain('req-ok-99') // the second row: client:req-ok-99
    expect(ids).toContain('req-err-60')
    const success = requestRows()[1]
    expect(success.querySelector('[data-test=ops-request-usage]')!.getAttribute('href')).toMatch(/^\/usage\/all\?request=client:req-ok-99&range_from=/)
    // the copy button copies what is shown
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    click(success.querySelector('[data-test=copy-button]'))
    await waitFor(() => writeText.mock.calls.length === 1)
    expect(writeText).toHaveBeenCalledWith('req-ok-99')
  })

  it('every column of the list is in the drawer without a sideways scroll: time with the request id, type with the status, duration with the first token', async () => {
    await mount()
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => requestRows().length === 14)
    expect($$('[data-test=ops-requests-drawer] thead th').map((th) => th.textContent!.trim())).toEqual(['时间', '类型', '模型', '用户', '上游账号', '耗时', '操作'])
    const failed = requestRows().find((r) => r.querySelector('[data-test=ops-request-error]'))!
    expect(failed.textContent).toContain('502')
    expect(requestRows()[1].querySelector('[data-test=ops-request-ttft]')).not.toBeNull()
  })

  it('the users are people (one lookup); the account is #id; the platform and group of the page filter the list', async () => {
    await mount('/platform/ops?platform=openai')
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => requestRows().length > 0)
    expect(ops('requests')[0].params).toMatchObject({ platform: 'openai' })
    await waitFor(() => $$('[data-test=ops-requests-drawer] [data-test=ops-who]').length > 0)
    expect(requestRows().every((r) => r.textContent!.includes('openai') || r.textContent!.includes('OpenAI'))).toBe(true)
    expect(requestRows()[0].textContent).toContain('#2')
    expect(cap.where('GET', '/admin/native-users/resolve')).toHaveLength(1)
  })

  it('a user the resolver does not know is "#id" and marked as an upstream user, not a dash', async () => {
    await mount()
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => requestRows().length === 14)
    await waitFor(() => $$('[data-test=ops-requests-drawer] [data-test=ops-who]').length > 0)
    // the eighth request is user 9001 (no GateX member row)
    const unknown = requestRows()[7]
    expect(unknown.querySelector('[data-test=ops-upstream-user]')!.textContent!.replace(/\s+/g, '')).toBe('#9001上游用户')
    expect(unknown.textContent).not.toMatch(/(^|\s)-(\s|$)/)
    // a failed lookup marks every row the same way (and says why)
    cleanup()
    cap.stop()
    await mount('/platform/ops', () => setMockFault({ method: 'GET', path: '/gatex/admin/native-users/resolve', status: 500, body: { code: 500, message: 'x' } }))
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => !!$('[data-test=ops-requests-drawer] [data-test=ops-who-failed]'))
    expect($$('[data-test=ops-requests-drawer] [data-test=ops-upstream-user]').length).toBe(14)
  })

  it('a list that cannot be read has its error and retry', async () => {
    await mount('/platform/ops', () => setMockFault({ method: 'GET', path: '/admin/ops/requests', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    click($('[data-test=ops-open-requests]'))
    await waitFor(() => !!$('[data-test=list-error]'))
    click($('[data-test=list-error] button'))
    await waitFor(() => requestRows().length === 14)
  })
})

describe('运维监控: 告警事件', () => {
  const alerts = () => $$('[data-test=ops-alert]')

  it('twenty rows, then the next page by cursor (the last row\'s time and id); the end of the list ends the button', async () => {
    await mount()
    expect(alerts()).toHaveLength(20)
    expect(ops('alert-events')[0].params).toMatchObject({ limit: 20, time_range: '24h' })
    click($('[data-test=ops-alerts-more]'))
    await waitFor(() => alerts().length === 40)
    const more = ops('alert-events')[1].params
    expect(more.before_id).toBe(26) // ids run 45 down: the 20th row is 26
    expect(typeof more.before_fired_at).toBe('string')
    click($('[data-test=ops-alerts-more]'))
    await waitFor(() => alerts().length === 45)
    expect($('[data-test=ops-alerts-more]')).toBeNull()
    expect(new Set(alerts().map((a) => a.textContent)).size).toBe(45)
  })

  it('severity, state and e-mail are asked of the server and start the list over; the window too', async () => {
    await mount()
    await pick('[data-test=ops-alert-severity]', 'P1')
    await waitFor(() => ops('alert-events').at(-1)!.params.severity === 'P1')
    await waitFor(() => alerts().length > 0 && alerts().every((a) => a.querySelector('[data-test=ops-severity]')!.textContent === 'P1'))
    await pick('[data-test=ops-alert-status]', '告警中')
    await waitFor(() => ops('alert-events').at(-1)!.params.status === 'firing')
    await pick('[data-test=ops-alert-email]', '未发送')
    await waitFor(() => ops('alert-events').at(-1)!.params.email_sent === false)
    expect(ops('alert-events').at(-1)!.params).toMatchObject({ severity: 'P1', status: 'firing', email_sent: false, limit: 20 })
    await pick('[data-test=ops-alert-range]', '7 天')
    await waitFor(() => ops('alert-events').at(-1)!.params.time_range === '7d')
    expect(ops('alert-events').at(-1)!.params.before_id).toBeUndefined()
  })

  it('a filter that matches nothing says so, not "no alerts"', async () => {
    await mount()
    await pick('[data-test=ops-alert-severity]', 'P0')
    await pick('[data-test=ops-alert-status]', '已手动恢复')
    // every P0 of the mock was e-mailed (an even position), so "not sent" is nothing
    await pick('[data-test=ops-alert-email]', '未发送')
    await waitFor(() => !!$('[data-test=ops-alerts-empty]'))
    expect(text('[data-test=ops-alerts-empty]')).toBe('没有符合条件的结果')
  })

  it('an event opens with its figures and the history of the same rule (events carry no scope); nothing here silences or resolves', async () => {
    await mount()
    click(alerts()[0].querySelector('button'))
    // the event itself is read (a skeleton until then), then its history
    await waitFor(() => text('[data-test=ops-alert-detail]').includes('7.5 / 5') && $$('[data-test=ops-alert-history-row]').length > 0)
    expect(exact('alert-events/45')).toHaveLength(1)
    const detail = text('[data-test=ops-alert-detail]')
    expect(detail).toContain('error rate above 5% for 5 minutes')
    expect(detail).toContain('7.5 / 5')
    // the real events have no `dimensions`: there is no "范围" line, and it is no longer asked
    expect($$('[data-test=ops-alert-detail] dt').map((d) => d.textContent)).not.toContain('范围')
    await waitFor(() => !$('[data-test=ops-alert-history] .gx-skeleton'))
    // the history asks for the window only (no platform, no group: the list reads none) and keeps the rows of the same rule
    const history = ops('alert-events').at(-1)!.params
    expect(history).toMatchObject({ limit: 20, time_range: '7d' })
    expect(history.platform).toBeUndefined()
    expect(history.group_id).toBeUndefined()
    const rows = $$('[data-test=ops-alert-history-row]')
    expect(rows.length).toBeGreaterThan(0)
    // no actions: the only controls are the history window
    expect($$('[data-test=ops-alert-detail] button').map((b) => b.textContent!.trim()).filter((s) => /静默|恢复/.test(s))).toEqual([])
    expect(cap.calls.filter((c) => c.method !== 'GET' && c.url.includes('/ops/'))).toHaveLength(0)
    // the history windows are 7 and 30 days (upstream's own), nothing shorter
    click($('[data-test=ops-alert-history-range] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['7 天', '30 天'])
    click($$('[role=option]').find((o) => o.textContent!.trim() === '30 天'))
    await waitFor(() => ops('alert-events').at(-1)!.params.time_range === '30d')
  })

  it('the rows opened in quick succession: a slow answer for the first never overwrites the second\'s detail', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/admin/ops/alert-events/:id', delayMs: 500, times: 1 })
    click(alerts()[0].querySelector('button')) // 45 (7.5 / 5): its detail answers late
    click(alerts()[1].querySelector('button')) // 44 (12000 / 10000)
    await waitFor(() => text('[data-test=ops-alert-detail]').includes('12000 / 10000'))
    await waitFor(() => exact('alert-events/45').length === 1 && exact('alert-events/44').length === 1)
    await new Promise((r) => setTimeout(r, 700)) // the late answer has come
    await flushPromises()
    expect(text('[data-test=ops-alert-detail]')).toContain('12000 / 10000')
    expect(text('[data-test=ops-alert-detail]')).not.toContain('7.5 / 5')
  })

  it('the page\'s refresh starts the list over at the newest page: no row twice, none lost, and "加载更多" goes on from the new end', async () => {
    await mount()
    const ids = () => alerts().map((a) => Number(a.getAttribute('data-id')))
    click($('[data-test=ops-alerts-more]'))
    await waitFor(() => alerts().length === 40)
    expect(ids()).toEqual(Array.from({ length: 40 }, (_x, i) => 45 - i))
    // an alert fires and another is resolved while the page is open
    mockFireAlert()
    mockResolveAlert(45)
    const before = ops('alert-events').length
    click($('[data-test=ops-refresh]'))
    await waitFor(() => ops('alert-events').length === before + 1 && ids()[0] === 46)
    // the first page only: its cursor starts over (the older pages are not kept, so none can be doubled or cut)
    expect(alerts()).toHaveLength(20)
    expect(ids()).toEqual(Array.from({ length: 20 }, (_x, i) => 46 - i))
    expect(text('[data-test=ops-alert]:nth-child(2)')).toContain('已恢复') // 45, now resolved
    click($('[data-test=ops-alerts-more]'))
    await waitFor(() => alerts().length === 40)
    expect(ids()).toEqual(Array.from({ length: 40 }, (_x, i) => 46 - i))
    expect(new Set(ids()).size).toBe(40)
  })

  it('"加载更多" that fails says so and can be tried again (the button does not just disappear)', async () => {
    await mount()
    setMockFault({ method: 'GET', path: '/admin/ops/alert-events', status: 500, body: { code: 500, message: '加载更多失败' }, times: 1 })
    click($('[data-test=ops-alerts-more]'))
    await waitFor(() => !!$('[data-test=ops-alerts-more-error]'))
    expect(text('[data-test=ops-alerts-more-error]')).toContain('加载更多失败')
    expect(alerts()).toHaveLength(20)
    expect(btn('重试', $('[data-test=ops-alerts]')!)).toBeDefined()
    click($('[data-test=ops-alerts-more]'))
    await waitFor(() => alerts().length === 40)
    expect($('[data-test=ops-alerts-more-error]')).toBeNull()
  })

  it('a list that fails shows its error with a retry; a failed refresh keeps the rows and says from when', async () => {
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => setMockFault({ method: 'GET', path: '/admin/ops/alert-events', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    await waitFor(() => !!$('[data-test=ops-alerts-error]'))
    click(btn('重试', $('[data-test=ops-alerts-error]')!))
    await waitFor(() => alerts().length === 20)
    setMockFault({ method: 'GET', path: '/admin/ops/alert-events', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    click($('[data-test=ops-refresh]'))
    await waitFor(() => !!$('[data-test=ops-stale-alerts]'))
    expect(alerts()).toHaveLength(20)
  })
})

describe('运维监控: 系统指标', () => {
  it('CPU, memory, the pools, goroutines and the jobs, as the overview reports them', async () => {
    await mount()
    expect(text('[data-test=ops-cpu]')).toBe('35.2%')
    expect(text('[data-test=ops-memory]')).toBe('60.0%')
    expect(text('[data-test=ops-memory-size]')).toBe('4.8 GB / 8.0 GB')
    expect(text('[data-test=ops-db]')).toBe('9%') // 24 of 256
    expect(text('[data-test=ops-db-conns]')).toBe('连接 24 / 256 · 活跃 8 · 空闲 16 · 等待 0')
    expect(text('[data-test=ops-redis]')).toBe('1%') // 24 of 4096
    expect(text('[data-test=ops-redis-conns]')).toBe('连接 24 / 4096 · 活跃 4 · 空闲 20')
    // each part is kept whole, so a narrow card breaks between parts and never inside "空闲 19"
    expect($$('[data-test=ops-db-conns] span').map((s) => s.textContent)).toEqual(['连接 24 / 256', '活跃 8', '空闲 16', '等待 0'])
    expect($$('[data-test=ops-db-conns] span').every((s) => s.classList.contains('whitespace-nowrap'))).toBe(true)
    expect($$('[data-test=ops-redis-conns] span').every((s) => s.classList.contains('whitespace-nowrap'))).toBe(true)
    expect(text('[data-test=ops-goroutines]')).toBe('正常')
    expect(text('[data-test=ops-goroutine-count]')).toBe('640')
    // one of the two jobs failed after it last succeeded
    expect(text('[data-test=ops-jobs]')).toBe('警告')
    expect(text('[data-test=ops-jobs-count]')).toBe('共 2 · 异常 1')
    expect($('[data-test=ops-cpu]')!.getAttribute('data-level')).toBe('normal')
  })

  it('the jobs open as a list, the failing one marked with its error (read only)', async () => {
    await mount()
    click($('[data-test=ops-jobs-open]'))
    await waitFor(() => $$('[data-test=ops-job]').length === 2)
    const jobs = $$('[data-test=ops-job]').map((j) => j.textContent!.replace(/\s+/g, ' '))
    expect(jobs[0]).toContain('ops_metrics_collector')
    expect(jobs[0]).not.toContain('警告')
    expect(jobs[1]).toContain('ops_alert_evaluator')
    expect(jobs[1]).toContain('警告')
    expect(jobs[1]).toContain('rule 3: query timed out')
    expect(jobs[1]).toContain('5000 ms')
  })

  it('a figure that was not collected is a dash and gauges that are over their limits are coloured; no jobs is "no data"', async () => {
    const body = (data: unknown) => ({ code: 0, message: 'success', data })
    cap = captureRequests()
    page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => {
      setMockFault({
        method: 'GET',
        path: '/admin/ops/dashboard/snapshot-v2',
        body: body({
          generated_at: '',
          overview: { request_count_total: 5, success_count: 5, error_count_total: 0, qps: { current: 1, peak: 1, avg: 1 }, system_metrics: { cpu_usage_percent: 96, memory_usage_percent: 86, db_ok: false, redis_ok: true, goroutine_count: 16000 }, job_heartbeats: null },
          throughput_trend: { points: null },
          error_trend: { points: null }
        })
      })
    })
    await waitFor(() => !!$('[data-test=ops-cpu]') && text('[data-test=ops-cpu]') === '96.0%')
    expect($('[data-test=ops-cpu]')!.getAttribute('data-level')).toBe('critical')
    expect($('[data-test=ops-memory]')!.getAttribute('data-level')).toBe('warning')
    expect(text('[data-test=ops-memory-size]')).toBe('-')
    expect(text('[data-test=ops-db]')).toBe('FAIL')
    expect($('[data-test=ops-db]')!.className).toContain('text-danger-500')
    expect(text('[data-test=ops-redis]')).toBe('正常')
    expect(text('[data-test=ops-redis-conns]')).toBe('连接 - / -')
    expect(text('[data-test=ops-goroutines]')).toBe('严重')
    expect(text('[data-test=ops-jobs]')).toBe('暂无数据')
    expect($('[data-test=ops-jobs-open]')).toBeNull()
    // memory has a percentage here; a missing figure is grey, not the green of "normal"
    expect($('[data-test=ops-memory]')!.className).not.toContain('text-fg-muted')
    expect(document.body.textContent).not.toMatch(/NaN|undefined/)
  })
})
