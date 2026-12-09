import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { mockHigress, mockHigressExtracted, setMockHigressConfigured, setMockHigressKeys, setMockHigressSourceError, setMockHigressSyncRound } from '@/api/mock/higressData'
import HigressImportView from '../higress/HigressImportView.vue'
import { failureKind, formatModelMap, parseModelMap, warningParts } from '../higress/failure'
import { $, $$, btn, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const API = '/gatex/admin/higress-import'
const text = (el: Element | null | undefined) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
const input = (id: string) => $<HTMLInputElement>(`#${id}`)!
const toasts = () => useToast().toasts.value.map((x) => x.message)
const count = (s: string) => text($(`[data-test=hg-count-${s}] p:last-child`))
const row = (id: number) => $(`[data-test=hg-row-${id}]`)
/** A row's state: its status tag, its issue tags, then what it says under them. */
const state = (id: number) => (row(id) ? [...row(id)!.querySelectorAll('[data-test=hg-row-status], [data-test=hg-row-issue], p')].map(text) : [])
const button = (test: string) => $<HTMLButtonElement>(`[data-test=${test}]`)!

async function open(setup?: () => void) {
  cap = captureRequests()
  await mountView(HigressImportView, '/platform/higress-import', 'admin@gatex.dev', 0, '/platform/higress-import', async () => setup?.())
  await waitFor(() => !!$('[data-test=hg-summary]'))
  await flushPromises()
}

async function pickFirst(triggerId: string) {
  click(document.getElementById(triggerId))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]')[0])
  await flushPromises()
}

/** A saved connection with the six keys an extraction finds already staged. */
const staged = () => {
  setMockHigressConfigured()
  setMockHigressKeys(mockHigressExtracted())
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('Higress 迁移: 数据源与迁移目标', () => {
  it('nothing can be extracted before a connection is saved; a save sends the form and never shows the password again', async () => {
    await open()
    expect(button('hg-extract').disabled).toBe(true)
    expect(text($('[data-test=hg-not-configured]'))).toBe('先保存数据源和迁移目标，再抽取')

    // A save names every missing field instead of sending.
    click(button('hg-save'))
    await flushPromises()
    expect(cap.where('PUT', API)).toHaveLength(0)
    expect($$('.gx-form-error').length).toBeGreaterThanOrEqual(5)

    setInput(input('hg-host'), ' 10.0.0.8 ')
    setInput(input('hg-database'), 'higress')
    setInput(input('hg-username'), 'reader')
    setInput(input('hg-password'), 's3cret')
    setInput($<HTMLTextAreaElement>('#hg-model-map'), 'Qwen2.5-72B=qwen3.8-28b\ndeepseek-v3=')
    await pickFirst('hg-team')
    await pickFirst('hg-group')
    click(button('hg-save'))
    await waitFor(() => cap.where('PUT', API).length === 1)
    const body = cap.where('PUT', API)[0].body as Record<string, unknown>
    expect(body).toMatchObject({ host: '10.0.0.8', port: 3306, username: 'reader', database: 'higress', password: 's3cret', email_domain: '139.com', model_map: { 'qwen2.5-72b': 'qwen3.8-28b', 'deepseek-v3': '' } })
    expect(body.team_id).toBeGreaterThan(0)
    expect(body.group_id).toBeGreaterThan(0)
    await waitFor(() => toasts().includes('迁移配置已保存'))
    expect(mockHigress().password).toBe('s3cret')
    expect(input('hg-password').value).toBe('')
    expect(input('hg-password').placeholder).toBe('已保存，留空不修改')
    expect(button('hg-extract').disabled).toBe(false)

    // The next save keeps the stored password.
    click(button('hg-save'))
    await waitFor(() => cap.where('PUT', API).length === 2)
    expect(cap.where('PUT', API)[1].body).not.toHaveProperty('password')
  })

  it('测试连接 says what the Higress database answered and saves nothing', async () => {
    await open(() => {
      setMockHigressConfigured()
      setMockHigressSourceError("query failed: MySQL error 1054: Unknown column 'rel.user_name' in 'field list'")
    })
    setInput(input('hg-host'), '10.0.0.9')
    click(button('hg-test'))
    await waitFor(() => cap.where('POST', `${API}/test`).length === 1)
    expect(cap.where('POST', `${API}/test`)[0].body).toMatchObject({ host: '10.0.0.9' })
    expect(cap.where('POST', `${API}/test`)[0].body).not.toHaveProperty('password')
    await waitFor(() => toasts().some((m) => m.includes("Unknown column 'rel.user_name'")))
    expect(mockHigress().config.host).toBe('10.0.0.8')

    setMockHigressSourceError('')
    click(button('hg-test'))
    await waitFor(() => toasts().includes('连接成功，取数 SQL 可以执行'))
  })
})

describe('Higress 迁移: 抽取、处理、同步', () => {
  it('an extraction stages the keys: the counts, and every flagged key says what is wrong with it', async () => {
    await open(() => setMockHigressConfigured())
    expect(text($('[data-test=hg-last-extract]'))).toBe('尚未抽取')
    expect(button('hg-sync').disabled).toBe(true)

    click(button('hg-extract'))
    await waitFor(() => toasts().some((m) => m.startsWith('抽取完成')))
    expect(toasts().at(-1)).toBe('抽取完成：9 行，6 个 Key（新增 6，更新 0，保留 0）')
    await waitFor(() => !!row(1))
    expect([count('hold'), count('ready'), count('failed'), count('done'), count('skip')]).toEqual(['4', '2', '0', '0', '0'])
    expect(state(1)).toEqual(['待同步'])
    // held for the two user names; the model scopes differing is only said
    expect(state(2)).toEqual(['待处理', '模型范围不一致', '用户名不一致'])
    expect(state(4)).toEqual(['待处理', '未关联用户'])
    expect(state(5)).toEqual(['待处理', 'Key 格式不符'])
    // The value itself never reaches the page.
    expect(document.body.textContent).not.toMatch(/sk-[a-z0-9]{16,}/)
    expect(button('hg-sync').disabled).toBe(false)
  })

  it('a flagged key is decided in the drawer: what to do is said, the fields are corrected, and it becomes ready', async () => {
    await open(staged)
    await waitFor(() => !!row(4))
    click(button('hg-open-4'))
    await waitFor(() => !!$('[data-test=hg-drawer]'))
    expect(text($('[data-test=hg-fix-no_user]'))).toContain('Higress 里这个 Key 没有关联到任何用户。填写邮箱和显示名后迁移，或选择不迁移。')

    // 迁移 needs an owner.
    click(button('hg-migrate'))
    await flushPromises()
    expect(cap.where('PATCH', `${API}/keys/4`)).toHaveLength(0)
    expect($$('[data-test=hg-drawer] .gx-form-error').map(text)).toEqual(['请填写有效的邮箱', '请填写显示名'])

    setInput(input('hg-email'), 'legacy@139.com')
    setInput(input('hg-display-name'), '老系统')
    setInput(input('hg-note'), '客户确认')
    click(button('hg-migrate'))
    await waitFor(() => cap.where('PATCH', `${API}/keys/4`).length === 1)
    expect(cap.where('PATCH', `${API}/keys/4`)[0].body).toEqual({ status: 'ready', key_name: '老系统对接', email: 'legacy@139.com', display_name: '老系统', models: ['qwen3'], decision: '客户确认' })
    await waitFor(() => state(4).join('|') === '待同步|未关联用户')
    expect(count('hold')).toBe('3')
    expect(count('ready')).toBe('3')
  })

  it('a key whose value is refused can only be skipped', async () => {
    await open(staged)
    await waitFor(() => !!row(5))
    click(button('hg-open-5'))
    await waitFor(() => !!$('[data-test=hg-fix-bad_key]'))
    expect(text($('[data-test=hg-fix-bad_key]'))).toContain('只能选择不迁移，由调用方换用新 Key。')
    expect(button('hg-migrate').disabled).toBe(true)
    click(button('hg-skip'))
    await waitFor(() => cap.where('PATCH', `${API}/keys/5`).length === 1)
    expect(cap.where('PATCH', `${API}/keys/5`)[0].body).toMatchObject({ status: 'skip' })
    await waitFor(() => count('skip') === '1')
  })

  it('同步 carries the ready keys over, shows the temporary passwords once, and a failure says what happened and what to do', async () => {
    await open(staged)
    await waitFor(() => !!row(1))
    click(button('hg-sync'))
    await waitFor(() => !!btn('开始同步'))
    expect(document.body.textContent).toContain('将为 2 个待同步的 Key 创建成员、导入 Key 并授权模型。')
    click(btn('开始同步'))
    await waitFor(() => $$('[data-test=hg-password]').length === 2)
    expect(cap.where('POST', `${API}/sync`)).toHaveLength(1)
    expect($$('[data-test=hg-passwords] tbody tr').map((tr) => [...tr.querySelectorAll('td')].map(text))).toEqual([
      ['13800000001@139.com', '张三', 'Tmp-1-pass'],
      ['13800000006@139.com', '赵六', 'Tmp-6-pass']
    ])
    expect(toasts()).toContain('同步完成：新建成员 2，迁移 Key 1，已存在 0，失败 1')

    // The passwords stay until the administrator confirms they are kept.
    click(button('hg-passwords-close'))
    await waitFor(() => !!btn('关闭'))
    expect(document.body.textContent).toContain('确认已经保存这 2 个临时密码？')
    click(btn('关闭'))
    await waitFor(() => $$('[data-test=hg-password]').length === 0)

    await waitFor(() => count('done') === '1')
    expect(count('failed')).toBe('1')
    expect(state(1)).toEqual(['已迁移'])
    expect(state(6)).toEqual(['失败', 'key: api key already exists', '这个 Key 值在本平台已属于其他成员。确认归属后改成对应的邮箱，或选择不迁移。'])

    // 重试失败项 puts it back; nothing is synced until 同步 is pressed again.
    click(button('hg-retry'))
    await waitFor(() => toasts().includes('已将 1 个失败项放回待同步'))
    await waitFor(() => count('ready') === '1')
    expect(cap.where('POST', `${API}/sync`)).toHaveLength(1)
  })

  it('with an issue picked, every key waiting with it is decided at once: 迁移 only where nothing needs correcting', async () => {
    await open(staged)
    await waitFor(() => !!row(2))
    expect($('[data-test=hg-bulk-skip]')).toBeNull()

    // 模型范围不一致 holds nothing: the keys waiting with it wait for something else, so 迁移 is not offered in bulk.
    click($('[aria-label="问题"]'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.trim() === '模型范围不一致'))
    await waitFor(() => text($('[data-test=hg-bulk-skip]')) === '全部不迁移（2）')
    expect($('[data-test=hg-bulk-migrate]')).toBeNull()

    // 用户名不一致: the two keys can go over as they are.
    click($('[aria-label="问题"]'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.trim() === '用户名不一致'))
    await waitFor(() => !!$('[data-test=hg-bulk-migrate]'))
    expect(text($('[data-test=hg-bulk-migrate]'))).toBe('全部迁移（2）')
    click(button('hg-bulk-migrate'))
    await waitFor(() => document.body.textContent!.includes('将把「用户名不一致」的 2 个待处理 Key 改为待同步'))
    click(btn('确认处理'))
    await waitFor(() => cap.where('POST', `${API}/keys/bulk`).length === 1)
    expect(cap.where('POST', `${API}/keys/bulk`)[0].body).toMatchObject({ issue: 'name_conflict', status: 'ready' })
    await waitFor(() => toasts().includes('已处理 2 个'))
    await waitFor(() => count('ready') === '4')
    // Nothing waits with that issue any more: the buttons are gone.
    await waitFor(() => !$('[data-test=hg-bulk-migrate]'))

    // 未关联用户 needs an owner per key: only 不迁移 is offered in bulk.
    click($('[aria-label="问题"]'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => o.textContent!.trim() === '未关联用户'))
    await waitFor(() => text($('[data-test=hg-bulk-skip]')) === '全部不迁移（1）')
    expect($('[data-test=hg-bulk-migrate]')).toBeNull()
  })

  it('a long sync can be stopped between two rounds; the passwords of the finished rounds are still shown', async () => {
    await open(() => {
      setMockHigressConfigured()
      setMockHigressKeys(mockHigressExtracted())
      setMockHigressSyncRound(1)
    })
    await waitFor(() => !!row(1))
    click(button('hg-sync'))
    await waitFor(() => !!btn('开始同步'))
    click(btn('开始同步'))
    // 停止 is pressed while the first round is still on its way.
    await nextTick()
    click(button('hg-stop'))
    await waitFor(() => $$('[data-test=hg-password]').length === 1)
    expect(cap.where('POST', `${API}/sync`)).toHaveLength(1)
    expect(toasts().some((m) => m.startsWith('已停止：新建成员 1') && m.endsWith('还有 1 个待同步'))).toBe(true)
    await waitFor(() => count('ready') === '1')
  })

  it('模型范围不一致 alone holds nothing back: the key is ready, the hint is neutral, and a sync says what its model scope left out', async () => {
    await open(() => {
      setMockHigressConfigured()
      const [first] = mockHigressExtracted()
      const base = { email: '13800000007@139.com', display_name: '孙七', user_name: '孙七', phone_number: '13800000007', issues: ['scope_differs' as const] }
      setMockHigressKeys([
        { ...first, ...base, id: 7, key_name: '翻译助手', models: ['deepseek-v3'] },
        { ...first, ...base, id: 8, key_name: '摘要助手', models: ['qwen3', 'whisper-asr'] },
        { ...first, ...base, id: 9, key_name: '语音助手', models: ['whisper-asr'] }
      ])
    })
    await waitFor(() => !!row(7))
    expect(state(7)).toEqual(['待同步', '模型范围不一致'])
    expect(row(7)!.querySelector('[data-test=hg-row-issue]')!.className).not.toMatch(/warning/)
    click(button('hg-open-7'))
    await waitFor(() => !!$('[data-test=hg-fix-scope_differs]'))
    expect(text($('[data-test=hg-fix-scope_differs]'))).toContain('仅提示，不影响迁移')

    click(button('hg-sync'))
    await waitFor(() => !!btn('开始同步'))
    click(btn('开始同步'))
    await waitFor(() => $$('[data-test=hg-password]').length === 1)
    click(button('hg-passwords-close'))
    await waitFor(() => !!btn('关闭'))
    click(btn('关闭'))
    await waitFor(() => count('done') === '3')
    expect(state(7)).toEqual(['已迁移'])
    expect(state(8)).toEqual(['已迁移', '未授权的模型：whisper-asr', '本平台不能调用，未计入 Key 的可用模型：whisper-asr'])
    expect(state(9)).toEqual(['已迁移', '未授权的模型：whisper-asr', '它的模型本平台都不能调用，Key 未限定可用模型（可调用该成员的全部模型）'])
  })

  it('the list filters by state', async () => {
    await open(staged)
    await waitFor(() => !!row(1))
    click($$('[data-test=hg-status-filter] button').find((b) => b.textContent!.trim().startsWith('待处理')))
    await waitFor(() => !row(1) && !!row(2))
    expect(cap.where('GET', `${API}/keys`).at(-1)!.params).toMatchObject({ status: 'hold' })
    expect($$('[data-test=hg-row-status]').map(text)).toEqual(['待处理', '待处理', '待处理', '待处理'])
  })
})

describe('Higress 迁移: helpers', () => {
  it('a sync error is classified by what it says', () => {
    expect(failureKind('key: api key already exists')).toBe('exists')
    expect(failureKind('13800000002@139.com is a removed member of the team: restore it, or use another email')).toBe('removed')
    expect(failureKind('grant model 7: model is not grantable')).toBe('grant')
    expect(failureKind('key: group is not allowed')).toBe('group')
    expect(failureKind('no email: fill in the email and the display name')).toBe('noEmail')
    expect(failureKind('key: connection reset')).toBe('other')
    expect(failureKind('model scope: not found')).toBe('scope')
  })

  it('a sync warning is read part by part', () => {
    expect(warningParts('no grant made for: a, b; not callable here, left out of its models: b')).toEqual([
      { key: 'warning', models: 'a, b', raw: 'no grant made for: a, b' },
      { key: 'scopeDropped', models: 'b', raw: 'not callable here, left out of its models: b' }
    ])
    expect(warningParts('not limited to its models (none of them is callable here): it reaches every model of its member')[0].key).toBe('scopeUnlimited')
    expect(warningParts('something new')).toEqual([{ key: '', models: '', raw: 'something new' }])
    expect(warningParts('')).toEqual([])
  })

  it('the model map is "old=new" lines; an empty right side leaves the model out', () => {
    expect(parseModelMap(' Qwen2.5-72B = qwen3.8-28b \n\ndeepseek-v3=')).toEqual({ map: { 'qwen2.5-72b': 'qwen3.8-28b', 'deepseek-v3': '' }, badLine: 0 })
    expect(parseModelMap('a=b\nno equals').badLine).toBe(2)
    expect(formatModelMap({ b: '', a: 'x' })).toBe('a=x\nb=')
  })
})
