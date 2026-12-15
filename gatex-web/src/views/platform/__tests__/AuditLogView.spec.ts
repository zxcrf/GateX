import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { getAuditLog } from '@/api/audit'
import { setMockFault } from '@/api/mock'
import { setMockAuditLogs } from '@/api/mock/platformData'
import { formatJson } from '@/views/usage/payload'
import AuditLogView from '../AuditLogView.vue'
import { actionLabel, KNOWN_ACTIONS } from '../auditActions'
import { $, $$, btn, captureRequests, click, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('[data-test=audit-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const actionCell = (r: Element) => [...r.querySelectorAll('td')][2]
const lists = () => cap.calls.filter((c) => c.method === 'GET' && c.url === '/admin/audit-logs')
const labelFor = (text: string) => $$('label').find((l) => l.textContent!.trim() === text)!.getAttribute('for')!
const EXTRA = '{"request_id":"req-abc","usage_id":9007199254740993,"ratio":1.10,"part":"request"}'

async function mount(url = '/platform/audit', setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(AuditLogView, '/platform/audit', 'admin@gatex.dev', 0, url, async () => setup?.())
  await waitFor(() => rows().length > 0 || !!$('[data-test=audit-table] [data-test^=list-]'))
  await flushPromises()
  return r
}
async function openDetail(action: string) {
  click(rows().find((r) => actionCell(r).textContent!.includes(action))!.querySelector('[data-test=audit-detail]'))
  await waitFor(() => !!$('[data-test=audit-detail-body] dl, [data-test=audit-detail-error]'))
  await flushPromises()
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('AuditLogView: list', () => {
  it('fills one screen with a scrolling table and fixed pagination', async () => {
    await mount()
    const table = $('[data-test=audit-table]')!
    const pane = table.parentElement!
    const page = pane.parentElement!
    expect(page.className).toContain('h-full')
    expect(page.className).toContain('min-h-0')
    expect(pane.className).toContain('min-h-0')
    expect(pane.className).toContain('flex-1')
    for (const className of ['flex', 'min-h-0', 'max-h-full', 'flex-col', 'overflow-hidden']) expect(table.className).toContain(className)
    expect($('[data-test=pagination-total]')!.parentElement!.className).toContain('shrink-0')
  })

  it('asks the last seven days (whole local days as RFC 3339 instants), page 1, no other filter', async () => {
    await mount()
    expect(lists()).toHaveLength(1)
    const p = lists()[0].params as Record<string, string | number>
    const now = new Date()
    expect(p.start_time).toBe(new Date(now.getFullYear(), now.getMonth(), now.getDate() - 6).toISOString())
    expect(p.end_time).toBe(new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1).toISOString())
    expect(p.page).toBe(1)
    for (const k of ['action', 'actor_email', 'success', 'q', 'method', 'client_ip']) expect(p[k]).toBeUndefined()
    expect(rows()).toHaveLength(7)
  })

  it('GateX actions carry a Chinese name above the raw action; an unknown action is shown raw, unguessed', async () => {
    await mount()
    const texts = rows().map((r) => [...actionCell(r).querySelectorAll('p')].map((p) => p.textContent!.trim()))
    expect(texts).toEqual([
      ['查看调用的请求内容', 'gatex.usage_records.body.read'],
      ['新建团队', 'gatex.team.teams.create'],
      ['调拨或收回余额', 'gatex.team.members.balance.create'],
      ['发放余额', 'gatex.admin.members.mint.create'],
      ['admin.proxies.batch_test.create'],
      ['登录', 'auth.login'],
      ['新建密钥', 'keys.create']
    ])
    expect(rows().map((r) => r.querySelector('[data-test=audit-status]')!.textContent)).toEqual(['200', '200', '403', '200', '500', '200', '200'])
  })

  it('every filter of a deep link is sent under the server\'s parameter name', async () => {
    await mount('/platform/audit?range_from=2026-11-01&range_to=2026-11-02&action=gatex.team.teams.create&actor=alice&result=failed&q=teams&method=POST&ip=10.0.0.7')
    expect(lists()[0].params).toMatchObject({
      start_time: new Date(2026, 10, 1).toISOString(),
      end_time: new Date(2026, 10, 3).toISOString(),
      action: 'gatex.team.teams.create',
      actor_email: 'alice',
      success: 'false',
      q: 'teams',
      method: 'POST',
      client_ip: '10.0.0.7'
    })
  })

  it('the controls drive the request: action, result and operator', async () => {
    await mount()
    await pickOption(labelFor('操作'), '新建团队')
    await waitFor(() => lists().length === 2)
    expect(lists()[1].params).toMatchObject({ action: 'gatex.team.teams.create', page: 1 })
    await waitFor(() => rows().length === 1)

    await pickOption(labelFor('结果'), '成功')
    await waitFor(() => lists().length === 3)
    expect(lists()[2].params).toMatchObject({ action: 'gatex.team.teams.create', success: 'true' })

    setInput(document.getElementById(labelFor('操作人')) as HTMLInputElement, ' admin@ ')
    click($('[data-test=qf-search]'))
    await waitFor(() => lists().length === 4)
    expect(lists()[3].params).toMatchObject({ actor_email: 'admin@', success: 'true' })
  })

  it('failures only', async () => {
    await mount('/platform/audit?result=failed')
    expect(lists()[0].params).toMatchObject({ success: 'false' })
    expect(rows().map((r) => r.querySelector('[data-test=audit-status]')!.textContent)).toEqual(['403', '500'])
  })

  it('there is nothing on the page that clears or changes the log', async () => {
    await mount()
    await openDetail('gatex.team.teams.create')
    expect($$('button').map((b) => b.textContent!.trim()).filter((t) => /清空|清除|删除|截断/.test(t))).toEqual([])
    // signing in aside, the page only reads
    expect(cap.calls.filter((c) => c.method !== 'GET' && !c.url.startsWith('/gatex/auth/'))).toEqual([])
    expect(cap.calls.filter((c) => c.url.includes('audit-logs')).every((c) => c.method === 'GET')).toBe(true)
    expect(KNOWN_ACTIONS.some((a) => a.value === 'admin.audit_log.clear')).toBe(true) // the entry such a clear leaves can be read, not made
  })

  it('an empty log and a failed read', async () => {
    await mount(undefined, () => setMockAuditLogs([]))
    expect($('[data-test=list-empty]')!.textContent).toContain('该时间范围内没有审计记录')
    cleanup()
    cap.stop()
    await mount(undefined, () => setMockFault({ method: 'GET', path: '/admin/audit-logs', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=list-error]')).not.toBeNull()
    click(btn('重试'))
    await waitFor(() => rows().length === 7)
  })
})

describe('AuditLogView: detail', () => {
  it('reads the entry and shows `extra` exactly as the server sent it: long integers and trailing zeros survive', async () => {
    await mount()
    await openDetail('gatex.usage_records.body.read')
    expect(cap.where('GET', '/admin/audit-logs/7')).toHaveLength(1)
    const shown = $('[data-test=audit-extra]')!.textContent!
    expect(shown).toBe(formatJson(EXTRA))
    expect(shown).toContain('9007199254740993')
    expect(shown).toContain('1.10')
    // what a parse-and-print would have shown instead
    expect(JSON.stringify(JSON.parse(EXTRA))).not.toContain('9007199254740993')
    expect(shown.replace(/\s+/g, '')).toBe(EXTRA)
    const body = $('[data-test=audit-detail-body]')!.textContent!
    expect(body).toContain('查看调用的请求内容（gatex.usage_records.body.read）')
    expect(body).toContain('GET /api/v1/gatex/usage-records/:request_id/body')
    expect(body).toContain('admin@gatex.dev')
  })

  it('the client keeps the response text for `extra` (getAuditLog)', async () => {
    await mount()
    const d = await getAuditLog(7)
    expect(d.extraText).toBe(EXTRA)
    expect(d.action).toBe('gatex.usage_records.body.read')
    expect((d as unknown as Record<string, unknown>).__raw).toBeUndefined()
    expect((await getAuditLog(4)).extraText).toBeNull()
  })

  it('the redacted request body is shown indented; an entry without extra shows no such section', async () => {
    await mount()
    await openDetail('gatex.team.teams.create')
    expect($('[data-test=audit-request-body]')!.textContent).toBe(formatJson('{"name":"研发二部","parent_id":2}'))
    expect($('[data-test=audit-extra]')).toBeNull()
  })

  it('an unknown action is the raw string in the detail too', async () => {
    await mount()
    await openDetail('admin.proxies.batch_test.create')
    const body = $('[data-test=audit-detail-body]')!.textContent!
    expect(body).toContain('admin.proxies.batch_test.create')
    expect(body).not.toContain('（admin.proxies.batch_test.create）')
  })

  it('`"extra": null` is an entry without extra: no section, no "null" on the page', async () => {
    await mount()
    expect((await getAuditLog(3)).extraText).toBeNull()
    await openDetail('admin.proxies.batch_test.create')
    expect($('[data-test=audit-extra]')).toBeNull()
    expect($('[data-test=audit-detail-body]')!.textContent).not.toContain('附加信息')
  })

  it('a detail that cannot be read says so', async () => {
    await mount(undefined, () => setMockFault({ method: 'GET', path: '/admin/audit-logs/:id', status: 404, body: { code: 404, message: 'audit log not found' }, times: 1 }))
    click(rows()[0].querySelector('[data-test=audit-detail]'))
    await waitFor(() => !!$('[data-test=audit-detail-error]'))
    expect($('[data-test=audit-extra]')).toBeNull()
  })
})

describe('auditActions', () => {
  it('names the GateX team, admin and body-read actions; anything else has no name', () => {
    expect(actionLabel('gatex.team.teams.create')).toBe('新建团队')
    expect(actionLabel('gatex.team.teams.members.create')).toBe('添加成员')
    expect(actionLabel('gatex.admin.users.reset_password.create')).toBe('重置用户密码')
    expect(actionLabel('gatex.usage_records.body.read')).toBe('查看调用的请求内容')
    expect(actionLabel('gatex.team.something.new')).toBeNull()
    expect(actionLabel('')).toBeNull()
    expect(actionLabel('toString')).toBeNull()
  })
})
