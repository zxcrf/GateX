import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { LOSSY_JSON, setMockRequestLog } from '@/api/mock/teamUsageData'
import { getUsageRecordBody } from '@/api/usageRecords'
import { useSessionStore } from '@/stores/session'
import { BODY_DISPLAY_LIMIT } from '../payload'
import { $, $$, btn, click, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { openUsage, readBlob, tableRows } from './usageHelpers'

vi.setConfig({ testTimeout: 20000 })

/*
 * The mock stores a different document per record (api/mock/teamUsageData.ts). Bob is member 4, so his
 * records are 4001 + i, and the own list shows them newest first: row i of the first page is record 4001 + i.
 */
let page: Awaited<ReturnType<typeof openUsage>>
let con: ReturnType<typeof spyConsole>

const BODY = /^\/gatex\/team\/usage-records\/\d+\/body$/
const bodyCalls = () => page.get(BODY)
const drawer = () => $('[data-test=usage-detail-body]')!
const drawerTitle = () => $('[role=dialog] .drawer-title')!.textContent!.trim()
const flat = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim()
/** The blocks of the drawer in order, by key, and their headings. */
const sectionKeys = () => $$('[data-test=usage-detail-body] [data-test=call-section]').map((s) => s.getAttribute('data-section'))
const sectionTitles = () => $$('[data-test=usage-detail-body] [data-test=section-title]').map((s) => s.textContent!.trim())
const section = (key: string) => $(`[data-test=usage-detail-body] [data-section=${key}]`)
const payload = (key: string) => section(key)?.querySelector('[data-test=call-payload]')?.textContent ?? null
/** 基本信息 as "label：value" items. */
const basic = () => $$('[data-test=usage-detail-body] [data-test=basic-item]').map((i) => flat(i.textContent))
const basicLabels = () => basic().map((s) => s.split('：')[0])

async function open(email = 'bob@gatex.dev', url = '/usage', index = 0, setup?: () => void | Promise<void>) {
  page = await openUsage(email, url, index, setup)
  await waitFor(() => tableRows().length > 0)
  await flushPromises()
  return page
}
/** Opens the detail of row `i` of the list and waits for its body read (when there is one) to settle. */
async function detail(i: number) {
  click($$('[data-test=usage-detail]')[i])
  await waitFor(() => !!$('[data-test=usage-detail-body]'))
  await waitFor(() => !$('[data-test=call-body-loading]'))
  await flushPromises()
}
async function closeDrawer() {
  click($('[role=dialog] button[aria-label]')) // the close button of the drawer
  await waitFor(() => !$('[data-test=usage-detail-body]'))
}
const fault = (status: number, reason: string, headers?: Record<string, string>, times = 1) =>
  setMockFault({ method: 'GET', path: '/gatex/team/usage-records/:id/body', status, body: { code: status, message: `server says ${reason}`, reason }, headers, times })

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

describe('usage detail: AIStack 调用详情 (基本信息, then the stored request and response)', () => {
  it('a sync call: the title names the request, 基本信息 comes first, then 请求头 / 请求参数 / 返回头 / 返回参数 in that order', async () => {
    await open()
    await detail(0)
    expect(drawerTitle()).toBe('调用详情 - req_4_0001')
    expect($<HTMLElement>('.drawer-panel')!.style.width).toBe('min(720px, 92vw)')
    // the body is read once, as the drawer opens
    expect(bodyCalls()).toHaveLength(1)
    expect(bodyCalls()[0].url).toBe('/gatex/team/usage-records/4001/body')
    const body = drawer()
    expect(body.firstElementChild!.getAttribute('data-test')).toBe('call-basic')
    expect(flat(body.querySelector('[data-test=call-basic] h3')!.textContent)).toBe('基本信息')
    expect(sectionKeys()).toEqual(['request-header', 'request-body', 'response-header', 'response-body'])
    expect(sectionTitles()).toEqual(['请求头 (Request Headers)', '请求参数 (Request Body)', '返回头 (Response Headers)', '返回参数 (Response Body)'])
    // the blocks come after 基本信息 in the document
    expect(body.querySelector('[data-test=call-basic]')!.compareDocumentPosition(section('request-header')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('基本信息: AIStack\'s items (method from the stored request), then every fact of the record; no upstream side in the own list', async () => {
    await open()
    await detail(0)
    await waitFor(() => page.get(/^\/usage\/\d+$/).length === 1) // the record itself is refreshed
    await flushPromises()
    const items = basic()
    expect(items.slice(0, 6)).toEqual(['请求URL：/v1/chat/completions', '请求方法：POST', '团队名称：-', '客户 IP：203.0.113.7', '请求模型：gpt-4o', '状态码：200'])
    expect(basicLabels()).toEqual(
      expect.arrayContaining(['请求 ID', '时间', '密钥', '分组', '请求类型', '计费', '总输入 Token', '未缓存输入 Token', '输出 Token', '缓存写入 Token', '缓存命中 Token', '缓存命中率', '首 Token 延迟', '总耗时', '输出速率', '未缓存输入费用', '缓存命中费用', '标准费用', '费率倍数', '实际费用', 'User-Agent', '会话 ID'])
    )
    expect(items).toContain('请求 ID：req_4_0001')
    // 输出速率 = 120 output tokens over 总耗时 − 首 Token 延迟 (each shown in 毫秒 or 秒, rounded there): the value, not just the label
    const msOf = (label: string): number => {
      const v = items.find((i) => i.startsWith(`${label}：`))!.slice(label.length + 1)
      return v.endsWith('毫秒') ? parseFloat(v) : parseFloat(v) * 1000
    }
    const rate = items.find((i) => i.startsWith('输出速率：'))!.slice('输出速率：'.length)
    expect(rate).toMatch(/^\d+\.\d tok\/s$/)
    expect(Math.abs(parseFloat(rate) - (120 * 1000) / (msOf('总耗时') - msOf('首 Token 延迟'))) / parseFloat(rate)).toBeLessThan(0.02)
    // the stored input is the part outside the cache: 800 + 400 read + 256 written
    expect(items).toEqual(expect.arrayContaining(['总输入 Token：1,456', '未缓存输入 Token：800', '缓存命中 Token：400', '缓存写入 Token：256', '缓存命中率：27.5%（400 / 1,456）', '输出 Token：120']))
    // the input: its total, its parts, the rate; then the output
    const labels = basicLabels()
    expect(labels.slice(labels.indexOf('总输入 Token'), labels.indexOf('输出 Token') + 1)).toEqual(['总输入 Token', '未缓存输入 Token', '缓存写入 Token', '缓存命中 Token', '缓存命中率', '输出 Token'])
    expect(labels).not.toContain('输入 Token')
    expect(labels).not.toContain('缓存读取 Token')
    expect(basicLabels()).not.toContain('模型供应商')
    expect(basicLabels()).not.toContain('供应商模型')
    expect(basicLabels()).not.toContain('上游入口')
    // AIStack's grid: two columns on the canvas grey
    expect($('[data-test=call-basic-grid]')!.className).toContain('grid-cols-2')
    expect($('[data-test=call-basic-grid]')!.className).toContain('bg-canvas')
    // a call without images shows no image part
    expect(labels.filter((l) => l.startsWith('图片'))).toEqual([])
  })

  it('a call with images: its image costs are listed with the others, so the parts add up to 标准费用; the image tokens are told apart', async () => {
    // record 4005: 2,292 input tokens of which 1,375 are an image, 964 output of which 482 are an image (the mock)
    await open()
    await detail(4)
    await waitFor(() => page.get(/^\/usage\/\d+$/).length === 1)
    await flushPromises()
    const items = basic()
    // an image call has no output rate: - like every other field without a value
    expect(items).toContain('输出速率：-')
    const value = (label: string) => items.find((i) => i.startsWith(`${label}：`))?.slice(label.length + 1)
    const money = (label: string) => Number(value(label)!.replace(/^¥/, ''))
    const labels = basicLabels()
    expect(labels.slice(labels.indexOf('未缓存输入费用'), labels.indexOf('标准费用') + 1)).toEqual(['未缓存输入费用', '图片输入费用', '输出费用', '图片输出费用', '缓存写入费用', '缓存命中费用', '标准费用'])
    const parts = ['未缓存输入费用', '图片输入费用', '输出费用', '图片输出费用', '缓存写入费用', '缓存命中费用'].map(money)
    expect(parts.every((p) => p >= 0)).toBe(true)
    expect(money('图片输入费用')).toBeGreaterThan(0)
    expect(money('图片输出费用')).toBeGreaterThan(0)
    expect(parts.reduce((a, b) => a + b, 0)).toBeCloseTo(money('标准费用'), 6)
    // the image tokens are part of the input and output, not added to them: 总输入 and the rate are as without them
    expect(value('图片输入 Token')).toBe('1,375')
    expect(value('图片输出 Token')).toBe('482')
    expect(value('总输入 Token')).toBe('2,292')
    expect(value('未缓存输入 Token')).toBe('2,292')
    expect(value('输出 Token')).toBe('964')
    expect(value('缓存命中率')).toBe('0%（0 / 2,292）')
    expect(labels.indexOf('图片输入 Token')).toBe(labels.indexOf('输出 Token') + 1)
  })

  it('the cost and Token splits of the list name the image parts of a call that has them, and only then', async () => {
    await open()
    const shown = (test: string) => $$(`[data-test=${test}]`).filter((d) => d.closest('.gx-tooltip'))
    // hovers one trigger (and leaves the one hovered before)
    let hovered: HTMLElement | null = null
    const open$ = async (row: number, test: string) => {
      if (hovered) {
        hovered.dispatchEvent(new MouseEvent('pointerleave', { relatedTarget: document.body }))
        document.body.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, clientX: 100, clientY: 100 }))
      }
      hovered = tableRows()[row].querySelector<HTMLElement>(`[data-test=${test}]`)!
      hovered.dispatchEvent(new MouseEvent('pointermove'))
      const breakdown = test === 'cost-cell' ? 'cost-breakdown' : 'tokens-breakdown'
      await waitFor(() => shown(breakdown).length === 1)
      await flushPromises()
    }
    const flatText = (e: Element) => e.textContent!.replace(/\s+/g, '')
    await open$(4, 'cost-cell')
    const cost = flatText(shown('cost-breakdown')[0])
    // each part: its price per million tokens when it had tokens, then its cost
    const P = '(?:¥[\\d.]+/百万)?¥[\\d.]+'
    expect(cost).toMatch(new RegExp(`^未缓存输入${P}图片输入${P}输出${P}图片输出${P}缓存写入${P}缓存命中${P}标准费用`))
    const sum = [...cost.matchAll(/(?:未缓存输入|图片输入|输出|图片输出|缓存写入|缓存命中)(?:¥[\d.]+\/百万)?¥([\d.]+)/g)].reduce((a, m) => a + Number(m[1]), 0)
    expect(sum).toBeCloseTo(Number(/标准费用¥([\d.]+)/.exec(cost)![1]), 6)
    await open$(4, 'tokens-info')
    expect(flatText(shown('tokens-breakdown')[0])).toMatch(/命中率[^图]+图片输入1,375图片输出482$/)
    // row 0 has no image
    await open$(0, 'cost-cell')
    expect(flatText(shown('cost-breakdown')[0])).not.toContain('图片')
    await open$(0, 'tokens-info')
    expect(flatText(shown('tokens-breakdown')[0])).not.toContain('图片')
  })

  it('请求头 / 返回头 are the stored headers as indented JSON, in name order and without a credential; 请求参数 is the JSON indented, with its size', async () => {
    await open()
    await detail(0)
    expect(JSON.parse(payload('request-header')!)).toEqual({ accept: '*/*', 'content-type': 'application/json', 'user-agent': 'mock-client/1.0' })
    expect(payload('request-header')).toBe('{\n  "accept": "*/*",\n  "content-type": "application/json",\n  "user-agent": "mock-client/1.0"\n}')
    expect(Object.keys(JSON.parse(payload('response-header')!))).toEqual(['content-type', 'x-request-id'])
    expect(payload('request-header')!.toLowerCase()).not.toMatch(/authorization|x-api-key|bearer/)
    expect(payload('request-body')).toContain('{\n  "model": "gpt-4o",\n  "stream": false,\n  "messages": [')
    expect(section('request-body')!.querySelector('[data-test=body-size]')!.textContent).toMatch(/^\d+ 字节$/)
    expect(payload('response-body')).toContain('{\n  "id": "chatcmpl-4001",')
    expect($('[data-test=body-truncated]')).toBeNull()
    expect(section('request-body')!.querySelector('[data-test=copy-button]')).not.toBeNull()
    expect(section('request-header')!.querySelector('[data-test=copy-button]')).toBeNull()
    // AIStack's block: canvas grey (ink-50), rounded, monospaced, scrolling sideways
    const pre = section('request-body')!.querySelector('[data-test=call-payload]')!
    for (const c of ['bg-canvas', 'rounded-md', 'font-mono', 'overflow-x-auto']) expect(pre.className).toContain(c)
  })

  it('while the body is read: 正在加载调用详情 under 基本信息', async () => {
    await open()
    setMockFault({ method: 'GET', path: '/gatex/team/usage-records/:id/body', delayMs: 400, times: 1 })
    click($$('[data-test=usage-detail]')[0])
    await waitFor(() => !!$('[data-test=call-body-loading]'))
    expect($('[data-test=call-body-loading]')!.textContent).toBe('正在加载调用详情')
    expect($('[data-test=call-basic]')).not.toBeNull()
    await waitFor(() => !$('[data-test=call-body-loading]'))
    expect(sectionKeys()).toHaveLength(4)
  })

  it('closing drops the document and aborts a read still in flight; another record is another read', async () => {
    await open()
    setMockFault({ method: 'GET', path: '/gatex/team/usage-records/:id/body', delayMs: 400, times: 1 })
    click($$('[data-test=usage-detail]')[0])
    await waitFor(() => bodyCalls().length === 1)
    await closeDrawer()
    expect(bodyCalls()[0].signal!.aborted).toBe(true)
    await detail(4)
    expect(bodyCalls()).toHaveLength(2)
    expect(bodyCalls()[1].url).toBe('/gatex/team/usage-records/4005/body')
    expect(drawerTitle()).toBe('调用详情 - req_4_0005')
    expect(payload('request-body')).toContain('#4')
    expect(payload('request-body')).not.toContain('#0')
  })

  it('JSON is re-indented without changing a literal; copy is ALWAYS the stored text', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn(async (s: string) => void copied.push(s)) } })
    await open()
    await detail(12)
    // every literal as stored: the 20-digit integer, both "a" keys, 1.0, 1e400
    expect(payload('response-body')).toBe('{\n  "seed": 12345678901234567890,\n  "a": 1,\n  "a": 2,\n  "t": 1.0,\n  "x": 1e400\n}')
    click(section('response-body')!.querySelector('[data-test=copy-button]'))
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toBe(LOSSY_JSON) // not the indented view
    const shown = payload('request-body')!
    click(section('request-body')!.querySelector('[data-test=copy-button]'))
    await waitFor(() => copied.length === 2)
    expect(copied[1].startsWith('{"model":"gpt-4o","stream":false,"messages":[')).toBe(true)
    expect(shown.replace(/\n\s*/g, '').replace(/": /g, '":')).toBe(copied[1])
  })

  it('a body of some MB: only its head is put on screen (indented within it), said so; copy and download are the whole body', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn(async (s: string) => void copied.push(s)) } })
    const blobs: Blob[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    URL.revokeObjectURL = vi.fn()
    const realClick = HTMLElement.prototype.click
    vi.spyOn(HTMLElement.prototype, 'click').mockImplementation(function (this: HTMLElement) {
      if (!(this instanceof HTMLAnchorElement && this.download)) realClick.call(this)
    })
    await open()
    // the record's own document, with a 3 MB request body
    const stored = await getUsageRecordBody(4001)
    const big = JSON.stringify({ model: 'gpt-4o', messages: Array.from({ length: 30_000 }, (_, i) => ({ role: 'user', content: `第 ${i} 条 ${'x'.repeat(80)}` })) })
    setMockFault({ method: 'GET', path: '/gatex/team/usage-records/:id/body', status: 200, body: { code: 0, message: 'success', data: { ...stored, request_body: big, request_body_bytes: new TextEncoder().encode(big).length } }, times: 1 })
    await detail(0)
    const shown = payload('request-body')!
    expect(shown.length).toBe(BODY_DISPLAY_LIMIT + '\n…'.length)
    expect(shown.startsWith('{\n  "model": "gpt-4o",\n  "messages": [\n    {\n      "role": "user",')).toBe(true)
    expect(shown.endsWith('\n…')).toBe(true)
    expect(section('request-body')!.querySelector('[data-test=body-clipped]')!.textContent).toMatch(/^内容较大（[\d.]+ MB），这里只显示开头部分；复制和下载为完整内容。$/)
    // a body of ordinary size is whole, with no note
    expect(section('response-body')!.querySelector('[data-test=body-clipped]')).toBeNull()

    click(section('request-body')!.querySelector('[data-test=copy-button]'))
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toBe(big)
    click(section('request-body')!.querySelector('[data-test=body-download]'))
    await waitFor(() => blobs.length === 1)
    expect(await readBlob(blobs[0])).toBe(big)
  })

  it('a body is characters, never markup: <img onerror> and <b> stay text', async () => {
    await open()
    await detail(0)
    expect(payload('request-body')).toContain('你好 <img src=x onerror=alert(1)> #0')
    expect(document.querySelector('img[src=x]')).toBeNull()
    expect(section('request-body')!.querySelector('[data-test=call-payload]')!.children).toHaveLength(0)
    expect(section('request-body')!.querySelector('[data-test=call-payload]')!.innerHTML).toContain('&lt;img src=x onerror=alert(1)&gt;')
    expect(payload('response-body')).toContain('"content": "回答 #0 <b>不是标签</b>"')
    expect(section('response-body')!.querySelector('b')).toBeNull()
  })
})

describe('usage detail: 拼接回复 of a streamed response (the port of AIStack assembleCallStreamReply)', () => {
  /** The reassembled reply on screen, parsed back. */
  const reply = () => JSON.parse(payload('stream-reply')!)

  it('OpenAI chat completions: the block sits between 返回头 and 返回参数 and is the chat.completion object, with the usage', async () => {
    await open()
    await detail(6)
    expect(sectionKeys()).toEqual(['request-header', 'request-body', 'response-header', 'stream-reply', 'response-body'])
    expect(sectionTitles()).toEqual(['请求头 (Request Headers)', '请求参数 (Request Body)', '返回头 (Response Headers)', '拼接回复', '返回参数 (Response Body)'])
    const r = reply()
    expect(r).toMatchObject({ id: 'chatcmpl-4007', object: 'chat.completion', model: 'gpt-4o', choices: [{ index: 0, message: { role: 'assistant', content: '你好，世界 #6' }, finish_reason: 'stop' }] })
    expect(r.usage).toMatchObject({ prompt_tokens: expect.any(Number), completion_tokens: expect.any(Number) })
    expect(section('stream-reply')!.querySelector('[data-test=reply-incomplete]')).toBeNull()
    // AIStack: the reply block wraps; 返回参数 is the stored stream, as stored
    expect(section('stream-reply')!.querySelector('[data-test=call-payload]')!.className).toContain('whitespace-pre-wrap')
    expect(payload('response-body')).toContain('"object":"chat.completion.chunk"')
    expect(payload('response-body')).toContain('data: [DONE]')
    // the request of a stream is plain JSON
    expect(payload('request-body')).toContain('"stream": true')
    // no copy / download of the derived reply, only of what was stored
    expect(section('stream-reply')!.querySelector('[data-test=copy-button]')).toBeNull()
  })

  it('a reply longer than the view: its head, never half a character, marked as cut like a body', async () => {
    await open()
    const stored = await getUsageRecordBody(4007)
    const chunk = (delta: object, finish: string | null) =>
      `data: ${JSON.stringify({ id: 'chatcmpl-big', object: 'chat.completion.chunk', created: 1, model: 'gpt-4o', choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`
    const cuts: number[] = []
    // one character more in front moves the cut by one: one of the two falls inside an emoji's surrogate pair
    for (const lead of ['', 'a']) {
      const body = chunk({ role: 'assistant', content: lead + '😀'.repeat(600_000) }, null) + chunk({}, 'stop') + 'data: [DONE]\n\n'
      setMockFault({ method: 'GET', path: '/gatex/team/usage-records/:id/body', status: 200, body: { code: 0, message: 'success', data: { ...stored, response_body: body, response_body_bytes: new TextEncoder().encode(body).length } }, times: 1 })
      await detail(6)
      const shown = payload('stream-reply')!
      expect(shown.endsWith('\n…')).toBe(true)
      const text = shown.slice(0, -'\n…'.length)
      const last = text.charCodeAt(text.length - 1)
      expect(last >= 0xd800 && last <= 0xdbff).toBe(false)
      expect(section('stream-reply')!.querySelector('[data-test=body-clipped]')).not.toBeNull()
      cuts.push(text.length)
      await closeDrawer()
    }
    expect(cuts.sort((a, b) => a - b)).toEqual([BODY_DISPLAY_LIMIT - 1, BODY_DISPLAY_LIMIT])
  })

  it('Anthropic messages: the message with its thinking block and its text block', async () => {
    await open()
    await detail(1)
    expect(reply()).toMatchObject({
      type: 'message',
      role: 'assistant',
      id: 'msg_4002',
      stop_reason: 'end_turn',
      content: [
        { type: 'thinking', thinking: '先打个招呼。', signature: 'sig-mock' },
        { type: 'text', text: '你好，世界 #1' }
      ]
    })
    expect(payload('response-body')).toContain('event: content_block_delta')
  })

  it('OpenAI responses: the completed response object; a function call has its arguments joined', async () => {
    await open()
    await detail(2)
    expect(reply()).toMatchObject({ object: 'response', id: 'resp_4003', status: 'completed', output: [{ type: 'message', content: [{ type: 'output_text', text: '你好，世界 #2' }] }] })
    await closeDrawer()
    await detail(5)
    expect(reply().output).toEqual([{ type: 'function_call', id: 'fc_4006', call_id: 'call_4006', name: 'get_weather', arguments: '{"city":"上海"}' }])
    expect(section('stream-reply')!.querySelector('[data-test=reply-incomplete]')).toBeNull()
  })

  it('OpenAI chat with n = 2: both choices, the first first', async () => {
    await open()
    await detail(10)
    expect(reply().choices.map((c: { index: number; message: { content: string } }) => [c.index, c.message.content])).toEqual([
      [0, '第一个回答'],
      [1, '第二个回答']
    ])
  })

  it('a cut-off stream: how much was stored, the reply marked incomplete, and the end as a block of its own', async () => {
    await open()
    await detail(13)
    expect($('[data-test=body-truncated]')!.textContent).toMatch(/^已截断：只保存了前 [\d.]+ (KB|字节)（原始大小 1\.00 MB）。$/)
    expect(section('response-body')!.querySelector('[data-test=body-size]')!.textContent).toBe('1.00 MB')
    expect(section('stream-reply')!.querySelector('[data-test=reply-incomplete]')!.textContent).toBe('回复可能不完整，请结合原始返回参数查看。')
    expect(reply().content.at(-1)).toEqual({ type: 'text', text: '你好，' }) // the third delta was cut off
    const tail = $('[data-test=body-tail]')!
    expect(tail.textContent).toContain('event: message_stop')
    expect($('[data-test=body-tail-block] h4')!.textContent).toBe('返回参数结尾')
    expect($('[data-test=body-tail-note]')!.textContent).toContain('与上方的返回参数不连续')
    // never spliced: the stored head does not hold the tail, and the reply is built from the head only
    expect(payload('response-body')).not.toContain('message_stop')
    expect(payload('response-body')).toContain('event: message_start')
    expect(payload('stream-reply')).not.toContain('end_turn')
  })

  it('a stream in no known format: 拼接回复 says nothing could be assembled; 返回参数 is the stored text', async () => {
    await open()
    await detail(14)
    expect(section('stream-reply')!.querySelector('[data-test=reply-empty]')!.textContent).toBe('未发现可拼接的回复')
    expect(section('stream-reply')!.querySelector('[data-test=reply-incomplete]')).not.toBeNull()
    expect(payload('stream-reply')).toBeNull()
    expect(payload('response-body')).toBe('data: hello\n\ndata: world')
  })

  it('a streaming request answered with a JSON error has no 拼接回复: its 返回参数 is the JSON indented', async () => {
    await open()
    await detail(17)
    expect(sectionKeys()).not.toContain('stream-reply')
    expect(basic()).toContain('状态码：429')
    expect(payload('response-body')).toBe('{\n  "type": "error",\n  "error": {\n    "type": "rate_limit_error",\n    "message": "slow down"\n  }\n}')
  })

  it('no response headers stored: 返回头 is 无数据; bare-CR line ends are read', async () => {
    await open()
    await detail(18)
    expect(payload('response-header')).toBe('无数据')
    expect(reply().choices[0].message.content).toBe('没有类型头')
  })
})

describe('usage detail: what GateX adds to the blocks', () => {
  it('a truncated request: the notice with what was kept, and the cut-off JSON shown as it is', async () => {
    await open()
    await detail(8)
    expect(section('request-body')!.querySelector('[data-test=body-truncated]')!.textContent).toBe('已截断：只保存了前 40 字节（原始大小 257.2 KB）。')
    expect(payload('request-body')).toBe('{"model":"gemini-2.5-pro","stream":false')
    expect(section('response-body')!.querySelector('[data-test=body-truncated]')).toBeNull()
    expect($('[data-test=body-tail]')).toBeNull()
  })

  it('an omitted body is explained in plain words, and has nothing to copy or download', async () => {
    await open()
    await detail(16)
    const req = section('request-body')!
    expect(req.querySelector('[data-test=body-omitted]')!.textContent).toBe('内容是表单上传（multipart），未保存。')
    expect(req.querySelector('[data-test=call-payload]')).toBeNull()
    expect(req.querySelector('[data-test=body-download]')).toBeNull()
    expect(req.querySelector('[data-test=body-size]')!.textContent).toBe('5.00 MB')
    expect(payload('request-header')).toContain('multipart/form-data')
    // the response of the same call was kept
    expect(section('response-body')!.querySelector('[data-test=body-download]')).not.toBeNull()
  })

  it('download hands out the body as stored (not the indented view), named after the request; the tail follows a marked line', async () => {
    const blobs: Blob[] = []
    const names: string[] = []
    URL.createObjectURL = vi.fn((b: Blob) => (blobs.push(b), 'blob:mock')) as never
    URL.revokeObjectURL = vi.fn()
    const realClick = HTMLElement.prototype.click
    vi.spyOn(HTMLElement.prototype, 'click').mockImplementation(function (this: HTMLElement) {
      if (this instanceof HTMLAnchorElement && this.download) names.push(this.download)
      else realClick.call(this)
    })
    await open()
    await detail(13)
    click(section('request-body')!.querySelector('[data-test=body-download]'))
    await waitFor(() => blobs.length === 1)
    expect(names[0]).toBe('req_4_0014-request.txt')
    expect(await readBlob(blobs[0])).toBe('{"model":"claude-sonnet-4","stream":true,"messages":[{"role":"user","content":"你好 <img src=x onerror=alert(1)> #13"}]}')
    expect(blobs[0].type).toContain('text/plain')

    click(section('response-body')!.querySelector('[data-test=body-download]'))
    await waitFor(() => blobs.length === 2)
    expect(names[1]).toBe('req_4_0014-response.txt')
    const file = await readBlob(blobs[1])
    expect(file.startsWith('event: message_start')).toBe(true)
    const [head, tail] = file.split('\n\n----- 已截断，以下为结尾部分 -----\n')
    expect(head).not.toContain('message_stop')
    expect(tail).toContain('event: message_stop')
    expect(bodyCalls()).toHaveLength(1)
  })
})

describe('usage detail: what the body endpoint can answer instead', () => {
  const message = () => flat($('[data-test=body-error] p')?.textContent)
  const reason = () => $('[data-test=body-error]')!.getAttribute('data-reason')

  it('a kind of request that has no detail (WebSocket): said so under 基本信息, nothing to retry', async () => {
    await open()
    await detail(3)
    expect(reason()).toBe('GATEX_REQUEST_LOG_NO_DETAIL')
    expect(message()).toBe('这类请求不保存请求内容。')
    expect($('[data-test=body-retry]')).toBeNull()
    expect(sectionKeys()).toEqual([])
    expect(basic()).toContain('请求方法：POST') // AIStack's fallback while there is no stored request
    // no stored response to read it from: the status is the one GateX recorded for the row (looked up for 我的, after
    // the rows are shown: the open drawer gets it when the lookup answers)
    await waitFor(() => basic().includes('状态码：200'))
    expect(bodyCalls()).toHaveLength(1)
  })

  it('a drawer opened before the response id lookup answers gets the status when it does, without reading again', async () => {
    await open('bob@gatex.dev', '/usage', 0, () => setMockFault({ method: 'GET', path: '/gatex/team/me/usage-extras', delayMs: 600, times: 1 }))
    await detail(3)
    expect(basic().some((s) => s.startsWith('状态码'))).toBe(false)
    await waitFor(() => basic().includes('状态码：200'))
    expect(bodyCalls()).toHaveLength(1)
  })

  it('nothing was recorded for this request', async () => {
    await open()
    await detail(9)
    expect(reason()).toBe('GATEX_REQUEST_LOG_NOT_RECORDED')
    expect(message()).toBe('这次请求没有保存内容（可能未被采集、尚未写入，或已过保留期被清理）。')
    expect($('[data-test=body-retry]')).toBeNull()
  })

  it.each([
    ['GATEX_NOT_FOUND', '记录不存在，或你无权查看它的请求内容。'],
    ['GATEX_REQUEST_LOG_DISABLED', '请求内容记录未开启。']
  ])('404 %s', async (code, textWanted) => {
    await open()
    fault(404, code)
    await detail(0)
    expect(reason()).toBe(code)
    expect(message()).toBe(textWanted)
    expect($('[data-test=body-retry]')).toBeNull()
    expect($('[data-test=call-payload]')).toBeNull()
  })

  it('503 GATEX_REQUEST_LOG_UNAVAILABLE: retry stays off until Retry-After has passed, with the countdown as the reason', async () => {
    await open()
    fault(503, 'GATEX_REQUEST_LOG_UNAVAILABLE', { 'retry-after': '7' })
    // Only the clock and the interval are faked: requests and the test's own polling keep real timers.
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
    try {
      await detail(0)
      const retry = () => $('[data-test=body-retry]') as HTMLButtonElement
      const waitText = () => $('[data-test=body-retry-wait]')?.textContent ?? null
      expect(reason()).toBe('GATEX_REQUEST_LOG_UNAVAILABLE')
      expect(message()).toBe('请求内容存储暂时不可用。')
      expect(retry().disabled).toBe(true)
      expect(waitText()).toBe('请在 7 秒后重试。')
      click(retry()) // a disabled button asks nothing
      await flushPromises()
      expect(bodyCalls()).toHaveLength(1) // and nothing was replayed behind the user's back

      vi.advanceTimersByTime(3000)
      await flushPromises()
      expect(waitText()).toMatch(/^请在 [34] 秒后重试。$/)
      expect(retry().disabled).toBe(true)

      vi.advanceTimersByTime(4100)
      await flushPromises()
      expect(waitText()).toBeNull()
      expect(retry().disabled).toBe(false)
      click(retry())
      await waitFor(() => !!$('[data-test=call-payload]'))
      expect(bodyCalls()).toHaveLength(2)
      expect(payload('request-body')).toContain('"model": "gpt-4o"')
    } finally {
      vi.useRealTimers()
    }
  })

  it('503 GATEX_REQUEST_LOG_BUSY (the server\'s read budget is full): said so, with the same retry after Retry-After', async () => {
    await open()
    fault(503, 'GATEX_REQUEST_LOG_BUSY', { 'retry-after': '3' })
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
    try {
      await detail(0)
      const retry = () => $('[data-test=body-retry]') as HTMLButtonElement
      expect(reason()).toBe('GATEX_REQUEST_LOG_BUSY')
      expect(message()).toBe('请求内容读取繁忙，请稍后重试。')
      expect($('[data-test=body-error]')!.textContent).not.toContain('server says')
      expect(retry().disabled).toBe(true)
      expect($('[data-test=body-retry-wait]')!.textContent).toBe('请在 3 秒后重试。')
      vi.advanceTimersByTime(3100)
      await flushPromises()
      expect(retry().disabled).toBe(false)
      click(retry())
      await waitFor(() => !!$('[data-test=call-payload]'))
      expect(bodyCalls()).toHaveLength(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('503 without a Retry-After can be retried at once', async () => {
    await open()
    fault(503, 'GATEX_REQUEST_LOG_UNAVAILABLE')
    await detail(0)
    expect(($('[data-test=body-retry]') as HTMLButtonElement).disabled).toBe(false)
    expect($('[data-test=body-retry-wait]')).toBeNull()
  })

  it('a reason this view has no text for goes through the shared error mapper, not the server\'s English', async () => {
    await open()
    fault(503, 'GATEX_UNAVAILABLE')
    await detail(0)
    expect(message()).toBe('团队系统暂不可用，请稍后重试')
    expect($('[data-test=body-error]')!.textContent).not.toContain('server says')
    await closeDrawer()
    setMockFault({ method: 'GET', path: '/gatex/team/usage-records/:id/body', status: 429, body: { code: 429, message: 'rate limit exceeded' }, times: 1 })
    await detail(0)
    expect(message()).toBe('请求过于频繁，请稍后再试')
  })

  it('503 GATEX_REQUEST_LOG_AUDIT_FAILED: the body was withheld because the read could not be audited', async () => {
    await open()
    fault(503, 'GATEX_REQUEST_LOG_AUDIT_FAILED')
    await detail(0)
    expect(message()).toBe('这次查看未能写入审计记录，内容没有返回，请重试。')
    expect($('[data-test=call-payload]')).toBeNull()
    click(btn('重试', $('[data-test=body-error]')!))
    await waitFor(() => !!$('[data-test=call-payload]'))
    expect(bodyCalls()).toHaveLength(2)
  })

  it('an answer without a reason shows the server message and can be retried', async () => {
    await open()
    setMockFault({ method: 'GET', path: '/gatex/team/usage-records/:id/body', status: 500, body: { code: 500, message: 'upstream exploded' }, times: 1 })
    await detail(0)
    expect(message()).toBe('upstream exploded')
    expect($('[data-test=body-retry]')).not.toBeNull()
  })
})

describe('usage detail: who has the body read (request_log of the team context)', () => {
  /** The operator's switches, picked up the way the app does: with the next read of the team context. */
  const switches = async (patch: Parameters<typeof setMockRequestLog>[0]) => {
    setMockRequestLog(patch)
    await useSessionStore().refreshTeamContext()
  }

  it('request log off: 基本信息 only, and nothing is ever asked', async () => {
    const { session } = await open('bob@gatex.dev', '/usage', 0, () => switches({ enabled: false }))
    expect(session.member!.request_log).toEqual({ enabled: false, can_read_team: false })
    await detail(0)
    expect($('[data-test=call-body]')).toBeNull()
    expect(basic()).toContain('请求 ID：req_4_0001')
    expect(bodyCalls()).toHaveLength(0)
  })

  it('a member: own records are read (can_read_team is false, and is not needed)', async () => {
    const { session } = await open()
    expect(session.member!.request_log).toEqual({ enabled: true, can_read_team: false })
    await detail(0)
    expect(bodyCalls()).toHaveLength(1)
    expect(sectionKeys()).toHaveLength(4)
  })

  it('the read follows the capability, not a guess about whose row it is: a refusal is the server\'s typed answer', async () => {
    // A platform row of someone else, opened by the platform admin: asked once, and the 404 is shown as such.
    await open('admin@gatex.dev', '/usage/all')
    fault(404, 'GATEX_NOT_FOUND')
    await detail(0)
    expect(bodyCalls()).toHaveLength(1)
    expect($('[data-test=body-error]')!.getAttribute('data-reason')).toBe('GATEX_NOT_FOUND')
    expect($('[data-test=body-error] p')!.textContent).toBe('记录不存在，或你无权查看它的请求内容。')
    expect($('[data-test=body-retry]')).toBeNull()
  })

  // 用户名称 shows the name; the address is on hover (AIStack UserIdentityCell).
  const rowOf = (email: string) => tableRows().findIndex((r) => r.querySelector('[data-col=user] [title]')?.getAttribute('title') === email)

  it('a team admin who may read the team: a member\'s record is read', async () => {
    const { session } = await open('alice@gatex.dev', '/usage/team')
    expect(session.member!.request_log).toEqual({ enabled: true, can_read_team: true })
    await detail(rowOf('dave@gatex.dev'))
    expect(bodyCalls()).toHaveLength(1)
    expect(bodyCalls()[0].url).toMatch(/^\/gatex\/team\/usage-records\/110\d\d\/body$/)
    expect(payload('request-body')).toContain('"model"')
  })

  it('a team admin while the operator has team reading off: no read in the team list; the own list reads', async () => {
    const { session, router } = await open('alice@gatex.dev', '/usage/team', 0, () => switches({ teamAdminRead: false }))
    expect(session.member!.request_log).toEqual({ enabled: true, can_read_team: false })
    // another member's row
    await detail(rowOf('dave@gatex.dev'))
    expect($('[data-test=call-body]')).toBeNull()
    expect(basicLabels()).toContain('请求 ID')
    await closeDrawer()
    // the admin's own row in the team list: the same (their own calls are read under 我的)
    await detail(rowOf('alice@gatex.dev'))
    expect($('[data-test=call-body]')).toBeNull()
    await closeDrawer()
    expect(bodyCalls()).toHaveLength(0)

    await router.push('/usage')
    await waitFor(() => page.get(/^\/usage$/).length === 1 && tableRows().length > 0)
    await detail(0)
    expect(bodyCalls()).toHaveLength(1)
    expect(bodyCalls()[0].url).toMatch(/^\/gatex\/team\/usage-records\/20\d\d\/body$/)
    expect(payload('request-body')).toContain('"model"')
  })

  it('the platform admin in the platform-wide list: 基本信息 has the upstream side; the read\'s typed answer is shown', async () => {
    await open('admin@gatex.dev', '/usage/all')
    fault(404, 'GATEX_REQUEST_LOG_NOT_RECORDED')
    await detail(0)
    expect(basicLabels()).toEqual(expect.arrayContaining(['模型供应商', '供应商模型', '上游用户', '上游入口']))
    expect($('[data-test=body-error]')!.textContent).toContain('这次请求没有保存内容')
  })
})

describe('错误请求: the stored request and response under the error detail', () => {
  const ERR_BODY = /^\/gatex\/team\/error-records\/\d+\/body$/
  async function openError(i: number) {
    click($$('[data-test=error-detail]')[i])
    await waitFor(() => !!$('[data-test=error-detail-body] [data-test=key-value]'))
    await waitFor(() => !$('[data-test=call-body-loading]'))
    await flushPromises()
  }

  it('read as the drawer opens with the row id, below the error detail, in AIStack\'s order', async () => {
    page = await openUsage('bob@gatex.dev', '/usage?tab=errors')
    await waitFor(() => $$('[data-test=error-detail]').length > 0)
    await openError(1)
    const calls = page.get(ERR_BODY)
    expect(calls).toHaveLength(1)
    expect(calls[0].url).toBe('/gatex/team/error-records/4002/body')
    const body = $('[data-test=error-call-body]')!
    // after the error detail
    expect($('[data-test=error-detail-body] [data-test=key-value]')!.compareDocumentPosition(body) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect($$('[data-test=error-call-body] [data-test=call-section]').map((s) => s.getAttribute('data-section'))).toEqual(['request-header', 'request-body', 'response-header', 'response-body'])
    expect(body.querySelector('[data-section=request-body] [data-test=call-payload]')!.textContent).toContain('出错的请求 #4002')
    expect(body.querySelector('[data-section=response-body] [data-test=call-payload]')!.textContent).toContain('"error": {')
    // closing drops it; another row is another read
    click($('[role=dialog] button[aria-label]'))
    await waitFor(() => !$('[data-test=error-detail-body]'))
    await openError(0)
    expect(page.get(ERR_BODY)).toHaveLength(2)
    expect($('[data-test=error-call-body] [data-test=body-error]')!.getAttribute('data-reason')).toBe('GATEX_REQUEST_LOG_NOT_RECORDED')
    expect($('[data-test=error-detail-body] [data-test=key-value]')).not.toBeNull()
  })

  it('request log off: the error detail only, and no read', async () => {
    page = await openUsage('bob@gatex.dev', '/usage?tab=errors', 0, async () => {
      setMockRequestLog({ enabled: false })
      await useSessionStore().refreshTeamContext()
    })
    await waitFor(() => $$('[data-test=error-detail]').length > 0)
    await openError(1)
    expect($('[data-test=error-call-body]')).toBeNull()
    expect(page.get(ERR_BODY)).toHaveLength(0)
  })
})
