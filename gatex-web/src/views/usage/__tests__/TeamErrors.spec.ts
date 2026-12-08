import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { setMockFlags } from '@/api/mock/adminData'
import { setMockRequestLog } from '@/api/mock/teamUsageData'
import { setMockUserErrorView } from '@/api/mock/usageRecordsData'
import { useSessionStore } from '@/stores/session'
import { effectiveRange } from '../usageFilters'
import { $, $$, click, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { cellsOf, labelFor, openUsage } from './usageHelpers'

vi.setConfig({ testTimeout: 20000 })

/**
 * 调用明细 → 团队 → 错误请求 (issue #3): the members' failed requests for a team administrator and the platform
 * administrator, from GET /gatex/team/teams/:id/usage-errors, with the detail and the stored request.
 */
let page: Awaited<ReturnType<typeof openUsage>>
let con: ReturnType<typeof spyConsole>

const LIST = /^\/gatex\/team\/teams\/\d+\/usage-errors$/
const listCalls = () => page.get(LIST)
const detailCalls = () => page.get(/^\/gatex\/team\/usage-errors\/\d+$/)
const bodyCalls = () => page.get(/^\/gatex\/team\/error-records\/\d+\/body$/)
const rows = () => $$('[data-test=team-errors-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const headers = () => $$('[data-test=team-errors-table] thead th').map((th) => th.textContent!.trim()).filter(Boolean)
const tabs = () => $$('[data-test=page-tabs] [role=tab]').map((b) => b.textContent!.trim())
const lastParams = () => listCalls().at(-1)!.params as Record<string, unknown>

async function open(email: string, url: string, setup?: () => void | Promise<void>) {
  page = await openUsage(email, url, 0, setup)
  await waitFor(() => rows().length > 0 || !!$('[data-test=list-error], [data-test=list-empty], [data-test=list-no-results]'))
  await flushPromises()
  return page
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  page?.cap.stop()
  con.restore()
  cleanup()
  vi.restoreAllMocks()
})

describe('调用明细 · 团队 · 错误请求', () => {
  it('a team administrator has the tab in 团队, also while members may not view their own errors; it lists the team', async () => {
    await open('alice@gatex.dev', '/usage/team?tab=errors', () => setMockUserErrorView(false))
    expect(tabs()).toEqual(['调用明细', '错误请求'])
    expect(listCalls()).toHaveLength(1)
    const r = effectiveRange({ from: '', to: '' })
    expect(lastParams()).toMatchObject({ start: r.from, end: r.to, page: 1, page_size: 20 })
    expect(lastParams()).not.toHaveProperty('subtree')
    expect(page.cap.calls.some((c) => /usage-records/.test(c.url))).toBe(false)
    expect(headers()).toEqual(['时间', '成员', '模型', '密钥', '状态码', '分类', '信息', '操作'])
    expect(rows().length).toBeGreaterThan(0)
    // nothing about the serving account or the upstream's answer is shown
    for (const h of ['上游账号', '分组', '上游状态码']) expect(headers()).not.toContain(h)
    // each row names its member (and the member's team under it)
    for (const r of rows()) expect(cellsOf(r)[1]).not.toMatch(/^-?$/)
    expect($('[data-test=team-errors-scope-hint]')!.textContent).toContain('API 密钥')
    expect($('[data-test=team-errors-ops-disabled]')).toBeNull()
  })

  it('the tab switches between the two team lists; 我的 keeps the own-error switch', async () => {
    page = await openUsage('alice@gatex.dev', '/usage/team')
    const { router } = page
    await waitFor(() => $$('[data-test=usage-table] tbody tr td').length > 0)
    expect(tabs()).toEqual(['调用明细', '错误请求'])
    expect(listCalls()).toHaveLength(0)
    click($('[data-test=page-tabs] #tab-errors'))
    await waitFor(() => listCalls().length === 1 && rows().length > 0)
    expect(router.currentRoute.value.query.tab).toBe('errors')
    expect($('[data-test=usage-table]')).toBeNull()
    cleanup()
    page.cap.stop()
    page = await openUsage('alice@gatex.dev', '/usage', 0, () => setMockUserErrorView(false))
    // once the public settings are read, 我的 drops its 错误请求 tab
    await waitFor(() => $$('[data-test=usage-table] tbody tr td').length > 0 && page.get(/^\/settings\/public$/).length > 0)
    await flushPromises()
    expect($('[data-test=page-tabs]')).toBeNull()
  })

  it('filters: status and 含下级 apply at once, the request id and the model on 搜索', async () => {
    await open('alice@gatex.dev', '/usage/team?tab=errors')
    await pickOption(labelFor('状态码'), '429')
    await waitFor(() => listCalls().length === 2 && rows().length > 0 && rows().every((r) => cellsOf(r)[4] === '429'))
    expect(lastParams()).toMatchObject({ status_code: 429, page: 1 })
    setInput($('[data-test=request-filter]') as HTMLInputElement, ' err-2003 ')
    click($('[data-test=qf-search]'))
    await waitFor(() => listCalls().length === 3)
    expect(lastParams()).toMatchObject({ status_code: 429, request_id: 'err-2003' })
  })

  it('a row opens its detail with the whitelisted fields and, for whoever may read members\' bodies, the stored request', async () => {
    await open('alice@gatex.dev', '/usage/team?tab=errors')
    click($('[data-test=error-detail]'))
    await waitFor(() => detailCalls().length === 1 && !!$('[data-test=error-detail-body]')?.textContent?.includes('请求 ID'))
    await flushPromises()
    const text = $('[data-test=error-detail-body]')!.textContent!
    for (const label of ['成员', '团队', '密钥', '模型', '状态码', '分类', '信息', '请求 ID', '流式', '来源 IP']) expect(text).toContain(label)
    for (const label of ['上游状态码', '错误内容', '平台', '分组']) expect(text).not.toContain(label)
    expect(text).toMatch(/err-\d+/)
    await waitFor(() => bodyCalls().length === 1)
    expect($('[data-test=error-call-body]')).not.toBeNull()
  })

  it('without the operator letting team administrators read bodies, the detail asks for none', async () => {
    // the operator's switch reaches the app with the next read of the team context
    await open('alice@gatex.dev', '/usage/team?tab=errors', async () => {
      setMockRequestLog({ teamAdminRead: false })
      await useSessionStore().refreshTeamContext()
    })
    expect(useSessionStore().member!.request_log).toEqual({ enabled: true, can_read_team: false })
    click($('[data-test=error-detail]'))
    await waitFor(() => detailCalls().length === 1)
    await flushPromises()
    expect(bodyCalls()).toHaveLength(0)
    expect($('[data-test=error-call-body]')).toBeNull()
  })

  it('ops monitoring switched off: the page says no failures are being recorded', async () => {
    await open('alice@gatex.dev', '/usage/team?tab=errors', () => setMockFlags({ ops_monitoring_enabled: false }))
    await waitFor(() => !!$('[data-test=team-errors-ops-disabled]'))
    expect($('[data-test=team-errors-ops-disabled]')!.textContent).toContain('运维监控未开启')
  })

  it('an empty answer shows the empty state; a failed one the error with retry', async () => {
    await open('alice@gatex.dev', '/usage/team?tab=errors', () =>
      setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage-errors', status: 200, body: { code: 0, message: 'success', data: { items: [], total: 0, page: 1, page_size: 20, error_log: { available: true, reason: '', retention_days: 30 } } }, times: 1 })
    )
    expect(rows()).toHaveLength(0)
    expect(document.body.textContent).toContain('所选范围内没有错误请求')
    cleanup()
    page.cap.stop()
    await open('alice@gatex.dev', '/usage/team?tab=errors', () => setMockFault({ method: 'GET', path: '/gatex/team/teams/:id/usage-errors', status: 503, body: { code: 503, message: 'the query took too long', reason: 'GATEX_USAGE_QUERY_TIMEOUT' }, times: 1 }))
    expect($('[data-test=list-error]')).not.toBeNull()
  })

  it('the platform administrator has it at any team', async () => {
    await open('admin@gatex.dev', '/usage/team?tab=errors')
    expect(tabs()).toEqual(['调用明细', '错误请求'])
    expect(listCalls()).toHaveLength(1)
    expect(rows().length).toBeGreaterThan(0)
  })
})
