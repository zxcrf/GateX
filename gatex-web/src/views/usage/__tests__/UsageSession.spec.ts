import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { COLUMNS_STORAGE_KEYS, defaultSettings, SCOPE_COLUMNS, type UsageScope } from '../platformColumns'
import { SESSION_LOOKBACK_DAYS } from '../usageSource'
import { $, $$, click, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { columnOf, openUsage, tableRows } from './usageHelpers'

vi.setConfig({ testTimeout: 20000 })

/*
 * The mock's conversations (api/mock/usageRecordsData.ts MOCK_SESSIONS): the newest seven calls of every member are
 * one chat, `chat-<member>` (turn 1 is the oldest, record <member>007; turn 7 the newest, <member>001), three hours
 * apart; turn N's request carries the system prompt and the N - 1 turns before it. Bob is member 4.
 */
let page: Awaited<ReturnType<typeof openUsage>>
let con: ReturnType<typeof spyConsole>

const flat = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim()
const OWN = /^\/gatex\/team\/me\/usage-records$/
const OWN_SUMMARY = /^\/gatex\/team\/me\/usage-records\/summary$/
const BODY = /^\/gatex\/team\/usage-records\/\d+\/body$/
const turns = () => $$('[data-test=session-turn]')
const turnIds = () => turns().map((t) => Number(t.getAttribute('data-id')))
const transcript = (turn: Element) => [...turn.querySelectorAll('[data-test=turn-message]')].map((m) => `${m.getAttribute('data-role')}: ${flat(m.querySelector('[data-test=part-text]')?.textContent)}`)

/** 会话 ID shown in the list (it is hidden by default, one click away in 列设置). */
const showSession = (scope: UsageScope) => () => {
  window.localStorage.setItem(COLUMNS_STORAGE_KEYS[scope], JSON.stringify({ ...defaultSettings(SCOPE_COLUMNS[scope]), hidden: [] }))
}

async function open(email: string, url: string, setup?: () => void) {
  page = await openUsage(email, url, 0, setup)
  await waitFor(() => tableRows().length > 0 || !!$('[data-test=list-error], [data-test=list-empty], [data-test=list-no-results]'))
  await flushPromises()
  return page
}
async function openTurns(trigger: Element) {
  click(trigger)
  await waitFor(() => turns().length > 0 || !!$('[data-test=session-empty], [data-test=session-error]'))
  await waitFor(() => !!$('[data-test=session-requests]'))
  await flushPromises()
}
async function expand(turn: Element) {
  click(turn.querySelector('[data-test=turn-toggle]'))
  await waitFor(() => !!turn.querySelector('[data-test=turn-message], [data-test=body-error], [data-test=turn-input-unknown]'))
  await flushPromises()
}

beforeEach(() => {
  useToast().clear()
  window.localStorage.clear()
  con = spyConsole()
})
afterEach(() => {
  page?.cap.stop()
  con.restore()
  cleanup()
  window.localStorage.clear()
  vi.restoreAllMocks()
})

describe('调用明细 · 会话: every call of one session id, oldest first', () => {
  it('会话 ID is a column of every list, hidden by default; the own rows carry the id the client sent', async () => {
    await open('bob@gatex.dev', '/usage')
    expect($('[data-test=session-id]')).toBeNull()
    cleanup()
    page.cap.stop()
    await open('bob@gatex.dev', '/usage', showSession('mine'))
    const ids = columnOf('session')
    expect(ids.slice(0, 7).every((v) => v === 'chat-4')).toBe(true)
    expect(ids[7]).toBe('—')
  })

  it('the own list: a click on the id reads the conversation from GateX (upstream cannot filter by session), oldest first, with the totals', async () => {
    await open('bob@gatex.dev', '/usage', showSession('mine'))
    const before = Date.now()
    await openTurns($('[data-test=session-open]')!)
    expect(flat($('[data-test=session-drawer-id]')!.textContent)).toBe('chat-4')
    expect($('[role=dialog] .drawer-title')!.textContent!.trim()).toBe('会话详情')

    const list = page.get(OWN)
    expect(list).toHaveLength(1)
    expect(list[0].params).toMatchObject({ session_id: 'chat-4', sort_order: 'asc', page_size: 100, with_total: 1 })
    // a year back, and a day ahead so calls made while it is open are reached
    const start = Date.parse(String(list[0].params.start))
    const end = Date.parse(String(list[0].params.end))
    expect(Math.round((end - start) / 86400000)).toBe(SESSION_LOOKBACK_DAYS + 1)
    expect(end).toBeGreaterThan(before)
    for (const k of ['member_id', 'subtree', 'model', 'request_id']) expect(list[0].params).not.toHaveProperty(k)
    expect(page.get(OWN_SUMMARY)[0].params).toMatchObject({ session_id: 'chat-4', start: list[0].params.start, end: list[0].params.end })

    expect(turnIds()).toEqual([4007, 4006, 4005, 4004, 4003, 4002, 4001])
    expect(turns().map((t) => t.querySelector('[data-test=turn-number]')!.textContent!.trim())).toEqual(['1', '2', '3', '4', '5', '6', '7'])
    // three hours between two calls: each pause is marked
    expect($$('[data-test=session-gap]').map((g) => flat(g.textContent))).toEqual(Array(6).fill('间隔 3 小时'))
    expect(flat($('[data-test=session-requests]')!.textContent)).toBe('轮次7')
    expect(flat($('[data-test=session-span]')!.textContent)).toMatch(/至 .+，历时 18 小时$/)
    expect(flat($('[data-test=session-loaded]')!.textContent)).toBe('已加载 7 / 7 轮')
    expect($('[data-test=session-more]')).toBeNull()
    // the own calls are all the viewer's: no name on them
    expect($('[data-test=turn-who]')).toBeNull()
    // nothing of what was said is read until a turn is opened (every read is audited)
    expect(page.get(BODY)).toHaveLength(0)
  })

  it('opening a turn reads its stored call once: what it added to the conversation and the reply, as text', async () => {
    await open('bob@gatex.dev', '/usage', showSession('mine'))
    await openTurns($('[data-test=session-open]')!)

    // turn 7 (a sync call): twelve messages of earlier turns and the system prompt before it
    const last = turns()[6]
    await expand(last)
    expect(page.get(BODY).map((c) => c.url)).toEqual(['/gatex/team/usage-records/4001/body'])
    expect(flat(last.querySelector('[data-test=turn-context]')!.textContent)).toBe('此前的上下文共 13 条消息（含系统提示），以下为本轮新增内容与回复。')
    expect(transcript(last)).toEqual(['user: 你好 <img src=x onerror=alert(1)> #0', 'assistant: 回答 #0 <b>不是标签</b>'])
    expect(last.querySelector('img, b')).toBeNull()

    // closed and opened again: shown from what was read, no second read
    click(last.querySelector('[data-test=turn-toggle]'))
    await flushPromises()
    click(last.querySelector('[data-test=turn-toggle]'))
    await flushPromises()
    expect(page.get(BODY)).toHaveLength(1)

    // turn 1 (a stream): the system prompt and the first question are what it added; the reply is put back together
    const first = turns()[0]
    await expand(first)
    expect(first.querySelector('[data-test=turn-context]')).toBeNull()
    expect(transcript(first)).toEqual(['system: 你是一个乐于助人的助手。', 'user: 你好 <img src=x onerror=alert(1)> #6', 'assistant: 你好，世界 #6'])

    // turn 4 is a WebSocket call: the server keeps no body for it, said as the detail says it
    const ws = turns()[3]
    await expand(ws)
    expect(ws.querySelector('[data-test=body-error]')!.getAttribute('data-reason')).toBe('GATEX_REQUEST_LOG_NO_DETAIL')
  })

  it('详情 opens the call on top of the conversation (no link back into it), which stays as it was', async () => {
    await open('bob@gatex.dev', '/usage', showSession('mine'))
    await openTurns($('[data-test=session-open]')!)
    click(turns()[0].querySelector('[data-test=turn-detail]'))
    await waitFor(() => !!$('[data-test=usage-detail-body]'))
    const titles = () => $$('[role=dialog] .drawer-title').map((h) => h.textContent!.trim())
    expect(titles()).toEqual(['会话详情', '调用详情 - req_4_0007'])
    const item = $$('[data-test=basic-item]').find((i) => i.getAttribute('data-key') === 'session')!
    expect(flat(item.textContent)).toBe('会话 ID：chat-4')
    expect($('[data-test=detail-session]')).toBeNull()
  })

  it('the detail of a list row links to its conversation', async () => {
    await open('bob@gatex.dev', '/usage')
    click($$('[data-test=usage-detail]')[0])
    await waitFor(() => !!$('[data-test=detail-session]'))
    expect(flat($('[data-test=detail-session]')!.textContent)).toBe('chat-4')
    await openTurns($('[data-test=detail-session]')!)
    // the detail made way for the conversation
    expect($('[data-test=usage-detail-body]')).toBeNull()
    expect(turnIds()).toHaveLength(7)
    // a call outside any conversation names none, and offers no link
    cleanup()
    page.cap.stop()
    await open('bob@gatex.dev', '/usage')
    click($$('[data-test=usage-detail]')[8])
    await waitFor(() => !!$('[data-test=usage-detail-body]'))
    expect(flat($$('[data-test=basic-item]').find((i) => i.getAttribute('data-key') === 'session')!.textContent)).toBe('会话 ID：-')
    expect($('[data-test=detail-session]')).toBeNull()
  })

  it('a failed read keeps the drawer and offers a retry', async () => {
    await open('bob@gatex.dev', '/usage', showSession('mine'))
    setMockFault({ method: 'GET', path: '/gatex/team/me/usage-records', status: 503, body: { code: 503, message: 'timeout', reason: 'GATEX_USAGE_QUERY_TIMEOUT' }, times: 1 })
    click($('[data-test=session-open]'))
    await waitFor(() => !!$('[data-test=session-error]'))
    click($('[data-test=session-retry]'))
    await waitFor(() => turns().length === 7)
    expect($('[data-test=session-error]')).toBeNull()
  })
})

describe('调用明细 · 团队 / 全平台: the session filter and the conversation', () => {
  const TEAM_LIST = /^\/gatex\/team\/teams\/\d+\/usage-records$/
  const TEAM_SUMMARY = /^\/gatex\/team\/teams\/\d+\/usage-records\/summary$/

  it('the team list filters by the session id typed under 更多筛选, says so, and opens it as a conversation of the team and its descendants', async () => {
    await open('alice@gatex.dev', '/usage/team?subtree=1')
    const before = page.get(TEAM_LIST).length
    setInput($<HTMLInputElement>('[data-test=session-filter]')!, ' chat-4 ')
    click($('[data-test=qf-search]'))
    await waitFor(() => page.get(TEAM_LIST).length > before)
    await waitFor(() => tableRows().length === 7)
    const listed = page.get(TEAM_LIST)
    expect(listed[listed.length - 1].params).toMatchObject({ session_id: 'chat-4', subtree: 1 })
    await waitFor(() => page.get(TEAM_SUMMARY).some((c) => c.params.session_id === 'chat-4'))
    expect(flat($('[data-test=session-filter-note]')!.textContent)).toBe('当前只列出会话 chat-4 的调用。按会话查看')
    expect(String(page.router.currentRoute.value.query.session).trim()).toBe('chat-4')

    const n = page.get(TEAM_LIST).length
    await openTurns($('[data-test=session-filter-open]')!)
    const read = page.get(TEAM_LIST).slice(n)
    expect(read).toHaveLength(1)
    expect(read[0].params).toMatchObject({ session_id: 'chat-4', subtree: 1, sort_order: 'asc', page_size: 100, with_total: 1 })
    expect(turnIds()).toEqual([4007, 4006, 4005, 4004, 4003, 4002, 4001])
    // whose calls these are
    expect(flat(turns()[0].querySelector('[data-test=turn-who]')!.textContent)).toBe('Bob')
  })

  it('the platform list: the filter (GateX’s own, under 更多筛选) and the conversation across the platform', async () => {
    const PLATFORM = /^\/gatex\/admin\/usage-records$/
    await open('admin@gatex.dev', '/usage/all?session=chat-4', showSession('all'))
    expect(page.get(PLATFORM)[0].params).toMatchObject({ session_id: 'chat-4' })
    // the last 24 hours hold the newest calls of the chat
    expect(columnOf('session').every((v) => v === 'chat-4')).toBe(true)
    const n = page.get(PLATFORM).length
    await openTurns($('[data-test=session-open]')!)
    const read = page.get(PLATFORM).slice(n)
    expect(read[0].params).toMatchObject({ session_id: 'chat-4', sort_order: 'asc', page_size: 100, with_total: 1 })
    expect(read[0].params).not.toHaveProperty('team_id')
    expect(turnIds()).toEqual([4007, 4006, 4005, 4004, 4003, 4002, 4001])
  })

  it('a session id longer than the server takes cannot be typed', async () => {
    await open('alice@gatex.dev', '/usage/team')
    expect($<HTMLInputElement>('[data-test=session-filter]')!.maxLength).toBe(255)
  })
})
