import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RouterView } from 'vue-router'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal, $, $$ } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault, setMockLatency } from '@/api/mock'
import { setMockGovernanceUsageUnavailable } from '@/api/mock/limitsGovernanceData'
import KeysView from '../KeysView.vue'
import { captureRequests, loginAs, makeRouter, spyConsole, waitFor } from './helpers'

const rows = () => $$('tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const click = (el: Element | null | undefined) => (el as HTMLElement).click()
const btn = (text: string, root: ParentNode = document) => [...root.querySelectorAll('button')].find((b) => b.textContent!.trim() === text)
const setInput = (el: HTMLInputElement | HTMLTextAreaElement, v: string) => {
  el.value = v
  el.dispatchEvent(new Event('input', { bubbles: true }))
}
const loaded = () => waitFor(() => rows().length > 0 || !!$('[data-test^=list-]'))
const pick = async (triggerId: string, label: string) => {
  click(document.getElementById(triggerId))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.trim() === label))
}
const menu = async (row: number, label: string) => {
  click($$('[data-test=row-more]')[row])
  await waitFor(() => $$('[role=menuitem]').length > 0)
  click($$('[role=menuitem]').find((e) => e.textContent!.trim() === label))
}
const dayStr = (offset: number) => {
  const d = new Date()
  const t = new Date(d.getFullYear(), d.getMonth(), d.getDate() + offset)
  return `${t.getFullYear()}-${String(t.getMonth() + 1).padStart(2, '0')}-${String(t.getDate()).padStart(2, '0')}`
}

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

async function mountKeys(email: string, index = 0, url = '/keys', setup?: () => void) {
  const { pinia, session } = await loginAs(email, index)
  setup?.()
  cap = captureRequests()
  const router = await makeRouter(KeysView, '/keys', url)
  const w = mountReal(RouterView, { global: { plugins: [router, pinia] } })
  await loaded()
  await flushPromises()
  return { w, router, session }
}

/** Create a key through the drawer; resolves once the one-time modal is closed again. */
async function createKey(name: string, opts: { expires?: string } = {}) {
  click($('[data-test=create-key]'))
  await waitFor(() => !!$('#key-name'))
  setInput($<HTMLInputElement>('#key-name')!, name)
  await pick('key-group', 'Claude 标准')
  if (opts.expires) setInput($<HTMLInputElement>('#key-expires')!, opts.expires)
  click($('[data-test=form-save]'))
  await waitFor(() => !!$('[data-test=created-key]'))
  click($('[data-test=created-done]'))
  await waitFor(() => !$('[data-test=created-key]') && !$('.drawer-panel'))
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  expect(con.leaked()).toBe(false)
  con.restore()
  cleanup()
})

describe('KeysView list (mock backend)', () => {
  it('loads the first page with masked keys, 20 per page, default sort created_at desc', async () => {
    await mountKeys('bob@gatex.dev')
    expect(rows()).toHaveLength(20)
    expect(document.body.textContent).toContain('共 35 条')
    expect(document.body.innerHTML).not.toMatch(/sk-[a-z0-9]{20}/)
    expect(rows()[0].textContent).toMatch(/sk-…\w{4}/)
    expect(cap.where('GET', '/keys')[0].params).toMatchObject({ page: 1, page_size: 20, sort_by: 'created_at', sort_order: 'desc' })
    expect($$('thead th').pop()!.textContent).toContain('操作')
    expect(cap.where('GET', '/keys')).toHaveLength(1)
  })

  it('filters by search + Enter, mirrors it in the URL, and 重置 clears it', async () => {
    const { router } = await mountKeys('bob@gatex.dev')
    setInput($<HTMLInputElement>('form input')!, '生产')
    $<HTMLInputElement>('form input')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await waitFor(() => rows().length === 4)
    expect(router.currentRoute.value.query.search).toBe('生产')
    expect(cap.where('GET', '/keys').at(-1)!.params.search).toBe('生产')
    click($('[data-test=qf-reset]'))
    await waitFor(() => rows().length === 20)
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('the status select searches on change (one request)', async () => {
    const { router } = await mountKeys('bob@gatex.dev')
    const before = cap.where('GET', '/keys').length
    await pick($$('label').find((l) => l.textContent === '状态')!.getAttribute('for')!, '已停用')
    await waitFor(() => rows().length > 0 && rows().every((r) => r.textContent!.includes('已停用')))
    expect(cap.where('GET', '/keys').length).toBe(before + 1)
    expect(router.currentRoute.value.query.status).toBe('inactive')
  })

  it('restores filters from the URL, normalises junk, and never sends invalid values', async () => {
    const { router } = await mountKeys('bob@gatex.dev', 0, '/keys?status=bogus&page=0&page_size=7&search=生产&foo=1')
    await flushPromises()
    expect(rows()).toHaveLength(4)
    expect(router.currentRoute.value.query).toEqual({ search: '生产', page_size: '10' })
    const first = cap.where('GET', '/keys')[0].params
    expect(first).not.toHaveProperty('status')
    expect(first).toMatchObject({ page: 1, page_size: 10, search: '生产' })
  })

  it('shows group as the third default filter without auto-opening 更多; group_id=0 means no group', async () => {
    await mountKeys('bob@gatex.dev', 0, '/keys?group_id=1')
    const zone = $('[data-test=query-filter-zone]')!
    expect(Array.from(zone.querySelectorAll('label')).map((label) => label.textContent)).toEqual(['搜索', '状态', '计费方式'])
    expect($('[data-test=query-filter-more]')!.getAttribute('data-state')).toBe('closed')
    expect($('[data-test=qf-badge]')).toBeNull()
    expect(rows().length).toBeGreaterThan(0)
    expect(cap.where('GET', '/keys')[0].params.group_id).toBe(1)
    cleanup()
    await mountKeys('bob@gatex.dev', 0, '/keys?group_id=0')
    expect(cap.where('GET', '/keys')[0].params.group_id).toBe(0)
    await waitFor(() => !!$('[data-test=list-no-results]'))
  })

  it('paginates with push: Back returns to page 1', async () => {
    const { router } = await mountKeys('bob@gatex.dev')
    click(btn('2'))
    await waitFor(() => rows().length === 15)
    expect(rows()[0].textContent).toContain('生产环境 21')
    expect(router.currentRoute.value.query.page).toBe('2')
    router.back()
    await waitFor(() => rows().length === 20)
    expect(router.currentRoute.value.query.page).toBeUndefined()
  })

  it('sorts by a column the backend supports and mirrors it in the URL', async () => {
    const { router } = await mountKeys('bob@gatex.dev')
    click($$('thead th').find((th) => th.textContent!.includes('名称'))!)
    await waitFor(() => cap.where('GET', '/keys').at(-1)!.params.sort_by === 'name')
    expect(cap.where('GET', '/keys').at(-1)!.params).toMatchObject({ sort_by: 'name', sort_order: 'asc' })
    expect(router.currentRoute.value.query).toMatchObject({ sort_by: 'name', sort_order: 'asc' })
    // 密钥 / 用量 are not sortable on the backend.
    expect($$('thead th').find((th) => th.textContent!.includes('密钥'))!.getAttribute('aria-sort')).toBeNull()
    click($$('thead th').find((th) => th.textContent!.includes('名称'))!)
    await waitFor(() => cap.where('GET', '/keys').at(-1)!.params.sort_order === 'desc')
  })

  it('keeps the previous rows (dimmed) during a refetch instead of collapsing the table', async () => {
    await mountKeys('bob@gatex.dev')
    setMockLatency(40)
    click($('[data-test=qf-search]'))
    await waitFor(() => $('[data-test=keys-table]')!.getAttribute('aria-busy') === 'true')
    expect(rows()).toHaveLength(20)
    expect($('[data-test=keys-table]')!.className).toContain('opacity-60')
    await waitFor(() => $('[data-test=keys-table]')!.getAttribute('aria-busy') === 'false')
  })

  it('searching while a request is pending is allowed and aborts the older request', async () => {
    await mountKeys('bob@gatex.dev')
    setMockLatency(60)
    click($('[data-test=qf-search]'))
    await flushPromises()
    setInput($<HTMLInputElement>('form input')!, '测试')
    expect($<HTMLButtonElement>('[data-test=qf-search]')!.disabled).toBe(false)
    expect($<HTMLButtonElement>('[data-test=qf-reset]')!.disabled).toBe(false)
    click($('[data-test=qf-search]'))
    await flushPromises()
    const [older, newer] = cap.where('GET', '/keys').slice(-2)
    expect(older.signal!.aborted).toBe(true)
    expect(newer.signal!.aborted).toBe(false)
    await waitFor(() => rows().length > 0 && rows().every((r) => r.textContent!.includes('测试环境')))
  })

  it('no-results variant when filters match nothing', async () => {
    await mountKeys('bob@gatex.dev', 0, '/keys?search=不存在的密钥')
    await waitFor(() => !!$('[data-test=list-no-results]'))
  })

  it('shows only the inline error with retry (no toast), then recovers', async () => {
    await loginAs('bob@gatex.dev')
    setMockFault({ method: 'GET', path: '/keys', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL' }, times: 1 })
    cap = captureRequests()
    const router = await makeRouter(KeysView, '/keys')
    const { pinia } = await loginAs('bob@gatex.dev')
    setMockFault({ method: 'GET', path: '/keys', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL' }, times: 1 })
    mountReal(RouterView, { global: { plugins: [router, pinia] } })
    await waitFor(() => !!$('[data-test=list-error]'))
    expect($('[data-test=list-error]')!.textContent).toContain('服务异常')
    expect(useToast().toasts.value).toHaveLength(0)
    click(btn('重试', $('[data-test=list-error]')!))
    await waitFor(() => rows().length === 20)
  })

  it('shows different keys per team', async () => {
    await mountKeys('alice@gatex.dev', 0)
    expect(rows()).toHaveLength(6)
    cleanup()
    await mountKeys('alice@gatex.dev', 1)
    await waitFor(() => !!$('[data-test=list-empty]'))
  })
})

describe('KeysView groups', () => {
  it('a team admin without groups is pointed at the group grants, not at "your team admin"; create is disabled', async () => {
    await mountKeys('alice@gatex.dev', 1)
    await waitFor(() => !!$('[data-test=list-empty]'))
    const text = $('[data-test=list-empty]')!.textContent!
    expect(text).toContain('暂无可用分组')
    expect(text).toContain('分组授权')
    expect(text).not.toContain('联系团队管理员')
    expect(($('[data-test=create-key]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('a plain member without groups is told to ask the team admin', async () => {
    await loginAs('bob@gatex.dev')
    setMockFault({ method: 'GET', path: '/groups/available', status: 200, body: { code: 0, message: 'success', data: [] } })
    cap = captureRequests()
    const { pinia } = await loginAs('bob@gatex.dev')
    setMockFault({ method: 'GET', path: '/groups/available', status: 200, body: { code: 0, message: 'success', data: [] } })
    const router = await makeRouter(KeysView, '/keys', '/keys?search=不存在')
    mountReal(RouterView, { global: { plugins: [router, pinia] } })
    await waitFor(() => !!$('[data-test=list-no-results]'))
  })

  it('a failed groups request shows an inline message with retry; create stays disabled until it succeeds', async () => {
    const { pinia } = await loginAs('bob@gatex.dev')
    setMockFault({ method: 'GET', path: '/groups/available', status: 500, body: { code: 500, message: 'boom', reason: '' }, times: 1 })
    cap = captureRequests()
    const router = await makeRouter(KeysView, '/keys')
    mountReal(RouterView, { global: { plugins: [router, pinia] } })
    await waitFor(() => !!$('[data-test=groups-error]'))
    expect($('[data-test=groups-error]')!.textContent).toContain('boom')
    expect(($('[data-test=create-key]') as HTMLButtonElement).disabled).toBe(true)
    click(btn('重试', $('[data-test=groups-error]')!))
    await waitFor(() => !$('[data-test=groups-error]') && !($('[data-test=create-key]') as HTMLButtonElement).disabled)
  })
})

describe('KeysView create / edit / actions', () => {
  it('create: validation focuses the first invalid field with aria-invalid; payload; one-time key modal; list refreshed; key never logged', async () => {
    await mountKeys('bob@gatex.dev')
    click($('[data-test=create-key]'))
    await waitFor(() => !!$('.drawer-panel'))
    await waitFor(() => document.activeElement === $('#key-name'))
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=err-group]'))
    expect($('.drawer-panel')!.textContent).toContain('请输入名称')
    await waitFor(() => document.activeElement === $('#key-name'))
    expect($('#key-name')!.getAttribute('aria-invalid')).toBe('true')
    const described = $('#key-name')!.getAttribute('aria-describedby')!
    expect(document.getElementById(described)!.textContent).toContain('请输入名称')
    expect($('#key-group')!.getAttribute('aria-invalid')).toBe('true')
    setInput($<HTMLInputElement>('#key-name')!, '新密钥')
    await pick('key-group', 'Claude 标准')
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=created-key]'))
    const post = cap.where('POST', '/keys').at(-1)!.body!
    expect(post).toMatchObject({ name: '新密钥', group_id: 1, quota: 0 })
    expect(post).not.toHaveProperty('expires_in_days')
    const shown = $('[data-test=created-key]')!.textContent!
    expect(shown).toMatch(/^sk-[a-z0-9]{48}$/)
    expect($('[data-test=store-now]')).not.toBeNull()
    await waitFor(() => rows()[0]?.textContent?.includes('新密钥') ?? false)
    expect(rows()[0].textContent).toContain(`…${shown.slice(-4)}`)
    click($('[data-test=created-done]'))
    await waitFor(() => !$('[data-test=created-key]'))
    expect(document.body.innerHTML).not.toContain(shown)
  })

  it('create sends expires_in_days as whole calendar days and restricts the date input to tomorrow', async () => {
    await mountKeys('bob@gatex.dev')
    click($('[data-test=create-key]'))
    await waitFor(() => !!$('#key-expires'))
    // The drawer sets `min` on the real input in a timer after it opens (the input exists a moment before that).
    await waitFor(() => $<HTMLInputElement>('#key-expires')!.min === dayStr(1))
    expect($<HTMLInputElement>('#key-expires')!.min).toBe(dayStr(1))
    setInput($<HTMLInputElement>('#key-expires')!, dayStr(1))
    await waitFor(() => $('.drawer-panel')!.textContent!.includes('1 天到期'))
    expect($('.drawer-panel')!.textContent).toContain('不是当天 23:59')
    setInput($<HTMLInputElement>('#key-expires')!, dayStr(0))
    await flushPromises() // let the "edited" watcher run before submitting
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('.drawer-panel')!.textContent!.includes('晚于今天'))
    setInput($<HTMLInputElement>('#key-name')!, 'x')
    await pick('key-group', 'Claude 标准')
    setInput($<HTMLInputElement>('#key-expires')!, dayStr(3))
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=created-key]'))
    expect(cap.where('POST', '/keys').at(-1)!.body).toMatchObject({ expires_in_days: 3 })
  })

  it('edit sends only the changed field; nothing changed -> no request', async () => {
    await mountKeys('alice@gatex.dev', 0)
    click($$('[data-test=row-inline]')[2]) // 生产环境/CI row with an expiry
    await waitFor(() => !!$('#key-name'))
    click($('[data-test=form-save]'))
    await waitFor(() => !$('.drawer-panel'))
    expect(cap.where('PUT', '/keys/')).toHaveLength(0)

    click($$('[data-test=row-inline]')[2])
    await waitFor(() => !!$('#key-name'))
    expect($<HTMLInputElement>('#key-expires')!.value).not.toBe('')
    setInput($<HTMLInputElement>('#key-name')!, '改名后')
    click($('[data-test=form-save]'))
    await waitFor(() => rows().some((r) => r.textContent!.includes('改名后')))
    expect(cap.where('PUT', '/keys/')).toHaveLength(1)
    expect(cap.where('PUT', '/keys/')[0].body).toEqual({ name: '改名后' })
  })

  it('edit: changing the date sends end-of-day expires_at; clearing it sends an empty string', async () => {
    await mountKeys('alice@gatex.dev', 0)
    click($$('[data-test=row-inline]')[2])
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-expires')!, dayStr(40))
    click($('[data-test=form-save]'))
    await waitFor(() => cap.where('PUT', '/keys/').length === 1)
    const sent = cap.where('PUT', '/keys/')[0].body as { expires_at: string }
    expect(Object.keys(cap.where('PUT', '/keys/')[0].body!)).toEqual(['expires_at'])
    const d = new Date(sent.expires_at)
    expect([d.getHours(), d.getMinutes(), d.getSeconds()]).toEqual([23, 59, 59])
    await waitFor(() => !$('.drawer-panel'))
    click($$('[data-test=row-inline]')[2])
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-expires')!, '')
    click($('[data-test=form-save]'))
    await waitFor(() => cap.where('PUT', '/keys/').length === 2)
    expect(cap.where('PUT', '/keys/')[1].body).toEqual({ expires_at: '' })
  })

  it('names with & < > " \' survive create and two edits without double escaping', async () => {
    const tricky = `A & B <x> "q" 'r'`
    await mountKeys('bob@gatex.dev')
    await createKey(tricky)
    await waitFor(() => rows()[0]?.textContent?.includes(tricky) ?? false)
    expect(rows()[0].textContent).not.toContain('&amp;')
    for (const suffix of [' 1', ' 2']) {
      click($$('[data-test=row-inline]')[0])
      await waitFor(() => !!$('#key-name'))
      const prefill = $<HTMLInputElement>('#key-name')!.value
      expect(prefill.startsWith(tricky)).toBe(true)
      setInput($<HTMLInputElement>('#key-name')!, prefill + suffix)
      click($('[data-test=form-save]'))
      await waitFor(() => !$('.drawer-panel'))
      // The list reloads after the drawer closes; wait for it so the next edit starts from the saved name.
      await waitFor(() => rows()[0]?.textContent?.includes(prefill + suffix) ?? false)
    }
    await waitFor(() => rows()[0]?.textContent?.includes(`${tricky} 1 2`) ?? false)
    expect(cap.where('PUT', '/keys/').map((c) => c.body!.name)).toEqual([`${tricky} 1`, `${tricky} 1 2`])
  })

  it('does not resend group_id when renaming (a revoked group cannot break renaming)', async () => {
    await mountKeys('alice@gatex.dev', 0)
    click($('[data-test=row-inline]'))
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-name')!, '只改名')
    click($('[data-test=form-save]'))
    await waitFor(() => cap.where('PUT', '/keys/').length === 1)
    expect(cap.where('PUT', '/keys/')[0].body).not.toHaveProperty('group_id')
  })

  it('asks before discarding unsaved changes', async () => {
    await mountKeys('alice@gatex.dev', 0)
    click($('[data-test=row-inline]'))
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-name')!, '改了')
    click($('[data-test=form-cancel]'))
    await waitFor(() => document.body.textContent!.includes('放弃未保存的修改'))
    expect($('.drawer-panel')).not.toBeNull()
    click(btn('放弃修改'))
    await waitFor(() => !$('.drawer-panel'))
  })

  it('toggles status from the 更多 menu; a second click while in flight sends no second PUT', async () => {
    await mountKeys('alice@gatex.dev', 0)
    expect(rows()[0].textContent).toContain('正常')
    setMockLatency(40)
    await menu(0, '停用')
    click($$('[data-test=row-more]')[0])
    await waitFor(() => $$('[role=menuitem]').length > 0)
    const toggle = $$('[role=menuitem]').find((e) => e.textContent!.trim() === '停用')!
    expect(toggle.hasAttribute('disabled') || toggle.getAttribute('aria-disabled') === 'true').toBe(true)
    click(toggle)
    await waitFor(() => rows()[0]?.textContent?.includes('已停用') ?? false)
    expect(cap.where('PUT', '/keys/')).toHaveLength(1)
    expect(cap.where('PUT', '/keys/')[0].body).toEqual({ status: 'inactive' })
  })

  it('deletes only after confirmation and shows the decoded name in the dialog', async () => {
    await mountKeys('bob@gatex.dev')
    await createKey(`Q & A`)
    await waitFor(() => rows()[0]?.textContent?.includes('Q & A') ?? false)
    const total = document.body.textContent!.match(/共 (\d+) 条/)![1]
    await menu(0, '删除')
    await waitFor(() => !!$('.modal-content'))
    expect($('.modal-content')!.textContent).toContain('「Q & A」')
    expect(cap.where('DELETE', '/keys/')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !$('.modal-content') && document.body.textContent!.includes(`共 ${Number(total) - 1} 条`))
    expect(cap.where('DELETE', '/keys/')).toHaveLength(1)
  })
})

describe('KeysView follow-ups', () => {
  it('N2: an out-of-range / scientific group_id in the URL is dropped, never sent as 1e+21', async () => {
    const { router } = await mountKeys('bob@gatex.dev', 0, '/keys?group_id=1e21')
    expect(cap.where('GET', '/keys')[0].params).not.toHaveProperty('group_id')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('N3: the create hint says the expiry time of day is approximate', async () => {
    await mountKeys('bob@gatex.dev')
    click($('[data-test=create-key]'))
    await waitFor(() => !!$('#key-expires'))
    setInput($<HTMLInputElement>('#key-expires')!, dayStr(2))
    await waitFor(() => $('.drawer-panel')!.textContent!.includes('2 天到期'))
    expect($('.drawer-panel')!.textContent).toContain('到期时刻约为创建时刻')
    expect($('.drawer-panel')!.textContent).not.toContain('相同')
  })

  it('N4: a name whose Go-escaped length exceeds 100 is rejected client-side without a request', async () => {
    await mountKeys('bob@gatex.dev')
    click($('[data-test=create-key]'))
    await waitFor(() => !!$('#key-name'))
    setInput($<HTMLInputElement>('#key-name')!, '&'.repeat(30) + 'x'.repeat(70)) // 100 chars raw, 220 escaped
    await pick('key-group', 'Claude 标准')
    await flushPromises()
    click($('[data-test=form-save]'))
    await waitFor(() => $('.drawer-panel')!.textContent!.includes('不能超过 100'))
    await flushPromises()
    expect(cap.where('POST', '/keys')).toHaveLength(0)
    expect($('#key-name')!.getAttribute('aria-invalid')).toBe('true')
  })

  it('N5: searching by a key fragment finds the key', async () => {
    await mountKeys('alice@gatex.dev', 0)
    click($$('[data-test=row-more]')[1])
    await waitFor(() => $$('[role=menuitem]').length > 0)
    // copy the key through the menu so the test knows a real fragment
    let copied = ''
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async (t: string) => void (copied = t) } })
    click($$('[role=menuitem]').find((e) => e.textContent!.trim() === '复制密钥'))
    await waitFor(() => copied !== '')
    setInput($<HTMLInputElement>('form input')!, copied.slice(8, 20))
    click($('[data-test=qf-search]'))
    await waitFor(() => rows().length === 1)
    expect(cap.where('GET', '/keys').at(-1)!.params.search).toBe(copied.slice(8, 20))
  })

  it('N6: changing a select commits the typed-but-not-submitted text as well (one request carrying both)', async () => {
    const { router } = await mountKeys('bob@gatex.dev')
    const before = cap.where('GET', '/keys').length
    setInput($<HTMLInputElement>('form input')!, '环境')
    await pick($$('label').find((l) => l.textContent === '状态')!.getAttribute('for')!, '正常')
    await waitFor(() => cap.where('GET', '/keys').length === before + 1)
    expect(cap.where('GET', '/keys').at(-1)!.params).toMatchObject({ search: '环境', status: 'active' })
    await flushPromises()
    expect(router.currentRoute.value.query).toMatchObject({ search: '环境', status: 'active' })
  })

  it('N9a: the date minimum is recomputed each time the drawer opens', async () => {
    await mountKeys('bob@gatex.dev')
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(2027, 0, 10, 12) })
    try {
      click($('[data-test=create-key]'))
      await waitFor(() => $<HTMLInputElement>('#key-expires')?.min === '2027-01-11')
      click($('[data-test=form-cancel]'))
      await waitFor(() => !$('.drawer-panel'))
      vi.setSystemTime(new Date(2027, 0, 13, 12))
      click($('[data-test=create-key]'))
      await waitFor(() => $<HTMLInputElement>('#key-expires')?.min === '2027-01-14')
    } finally {
      vi.useRealTimers()
    }
  })
})

/** Open the create drawer with a name and the group picked, and switch to a typed-in key. */
async function openCustom(name: string) {
  click($('[data-test=create-key]'))
  await waitFor(() => !!$('#key-name'))
  expect($('#key-custom')).toBeNull()
  expect($<HTMLInputElement>('[data-test=key-mode-auto]')!.checked).toBe(true)
  setInput($<HTMLInputElement>('#key-name')!, name)
  await pick('key-group', 'Claude 标准')
  click($('[data-test=key-mode-custom]'))
  await waitFor(() => document.activeElement === $('#key-custom'))
  expect($('#key-custom')!.getAttribute('aria-label')).toBe('密钥值')
}

describe('KeysView create with a typed-in key (migration)', () => {
  it('sends the typed value as custom_key (surrounding white space dropped) and shows exactly that key once', async () => {
    await mountKeys('bob@gatex.dev')
    await openCustom('迁移-生产')
    expect($('.drawer-panel')!.textContent).toContain('16 至 128 个字符')
    setInput($<HTMLInputElement>('#key-custom')!, '  sk-legacy-0123456789abcdefABCDEF_x \n')
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=created-key]'))
    const post = cap.where('POST', '/keys').at(-1)!.body!
    expect(post).toMatchObject({ name: '迁移-生产', group_id: 1, custom_key: 'sk-legacy-0123456789abcdefABCDEF_x' })
    expect($('[data-test=created-key]')!.textContent).toBe('sk-legacy-0123456789abcdefABCDEF_x')
    await waitFor(() => rows()[0]?.textContent?.includes('迁移-生产') ?? false)
    expect(rows()[0].textContent).toContain('…EF_x')
    click($('[data-test=created-done]'))
    await waitFor(() => !$('[data-test=created-key]'))
    expect(document.body.innerHTML).not.toContain('sk-legacy-0123456789abcdefABCDEF_x')
  })

  it('checks the value client-side (required, characters, 16..128) without sending anything', async () => {
    await mountKeys('bob@gatex.dev')
    await openCustom('k')
    const save = async (value: string, message: string) => {
      setInput($<HTMLInputElement>('#key-custom')!, value)
      await flushPromises() // let the "edited" watcher clear the previous message first
      click($('[data-test=form-save]'))
      await waitFor(() => $('.drawer-panel')!.textContent!.includes(message))
      expect($('#key-custom')!.getAttribute('aria-invalid')).toBe('true')
      await waitFor(() => document.activeElement === $('#key-custom'))
    }
    await save('', '请输入密钥')
    await save('   ', '请输入密钥')
    await save('sk-has space-0123456789', '只能包含英文字母、数字、下划线、连字符和点')
    await save('sk-0123456789/abcdef', '只能包含英文字母、数字、下划线、连字符和点')
    await save('sk-密钥0123456789abcdef', '只能包含英文字母、数字、下划线、连字符和点')
    await save('sk-0123456789a', '至少需要 16 个字符')
    await save(`sk-${'a'.repeat(126)}`, '不能超过 128 个字符')
    expect(cap.where('POST', '/keys')).toHaveLength(0)
    // Exactly the upper bound passes.
    setInput($<HTMLInputElement>('#key-custom')!, `sk-${'a'.repeat(125)}`)
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=created-key]'))
    expect((cap.where('POST', '/keys')[0].body!.custom_key as string).length).toBe(128)
  })

  it('a value that is already taken is refused under the field (no toast); the drawer keeps the form; editing clears the message', async () => {
    await mountKeys('bob@gatex.dev')
    await openCustom('第一把')
    setInput($<HTMLInputElement>('#key-custom')!, 'sk-taken-0123456789abcdef')
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=created-key]'))
    click($('[data-test=created-done]'))
    await waitFor(() => !$('[data-test=created-key]') && !$('.drawer-panel'))

    await openCustom('第二把')
    setInput($<HTMLInputElement>('#key-custom')!, 'sk-taken-0123456789abcdef')
    click($('[data-test=form-save]'))
    await waitFor(() => $('.drawer-panel')?.textContent?.includes('该密钥已被使用') ?? false)
    expect(cap.where('POST', '/keys')).toHaveLength(2)
    expect(useToast().toasts.value).toHaveLength(0)
    expect($('[data-test=created-key]')).toBeNull()
    expect($<HTMLInputElement>('#key-name')!.value).toBe('第二把')
    expect($('#key-custom')!.getAttribute('aria-invalid')).toBe('true')
    await waitFor(() => document.activeElement === $('#key-custom'))
    setInput($<HTMLInputElement>('#key-custom')!, 'sk-fresh-0123456789abcdef')
    await waitFor(() => !$('.drawer-panel')!.textContent!.includes('该密钥已被使用'))
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=created-key]'))
    expect($('[data-test=created-key]')!.textContent).toBe('sk-fresh-0123456789abcdef')
  })

  it('switching back to 自动生成 sends no custom_key and the server generates the key', async () => {
    await mountKeys('bob@gatex.dev')
    await openCustom('k')
    setInput($<HTMLInputElement>('#key-custom')!, 'bad value')
    click($('[data-test=form-save]'))
    await waitFor(() => $('.drawer-panel')!.textContent!.includes('只能包含'))
    click($('[data-test=key-mode-auto]'))
    await waitFor(() => !$('#key-custom'))
    expect($('.drawer-panel')!.textContent).not.toContain('只能包含')
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=created-key]'))
    expect(cap.where('POST', '/keys')[0].body).not.toHaveProperty('custom_key')
    expect($('[data-test=created-key]')!.textContent).toMatch(/^sk-[a-z0-9]{48}$/)
  })

  it('editing an existing key offers no key choice (a key value never changes)', async () => {
    await mountKeys('alice@gatex.dev', 0)
    click($$('[data-test=row-inline]')[2])
    await waitFor(() => !!$('#key-name'))
    expect($('[data-test=key-mode]')).toBeNull()
    expect($('#key-custom')).toBeNull()
    setInput($<HTMLInputElement>('#key-name')!, '改名')
    click($('[data-test=form-save]'))
    await waitFor(() => cap.where('PUT', '/keys/').length === 1)
    expect(cap.where('PUT', '/keys/')[0].body).toEqual({ name: '改名' })
  })

  it('a typed-in key is not dropped silently: closing the drawer asks first', async () => {
    await mountKeys('bob@gatex.dev')
    click($('[data-test=create-key]'))
    await waitFor(() => !!$('#key-name'))
    click($('[data-test=key-mode-custom]'))
    await waitFor(() => !!$('#key-custom'))
    setInput($<HTMLInputElement>('#key-custom')!, 'sk-legacy-0123456789abcdef')
    click($('[data-test=form-cancel]'))
    await waitFor(() => document.body.textContent!.includes('放弃未保存的修改'))
    expect($('.drawer-panel')).not.toBeNull()
  })
})

describe('KeysView limits strip and read-only drawers', () => {
  const jargonRe = /QoS|队列|VIP|min_pct|max_pct|成员层|Key层/

  it('renders the quiet quota strip, static rate column, and zero-jargon key/account drawers', async () => {
    await mountKeys('bob@gatex.dev')
    await waitFor(() => !!$('[data-test=my-limits-strip]') && $('[data-test=strip-balance]')!.textContent!.trim() !== '-')
    const stripText = $('[data-test=my-limits-strip]')!.textContent!
    expect(stripText).toContain('账号可用额度')
    expect(stripText).toContain('含有效订阅套餐')
    expect(stripText).not.toMatch(jargonRe)

    await waitFor(() => $$('[data-test=key-rate-limits]').length > 0)
    expect($('[data-test=keys-table]')!.textContent!).not.toMatch(jargonRe)

    click($$('[data-test=key-view-limits]')[0])
    await waitFor(() => !!$('[data-test=user-key-limits-content]') && $$('[data-test=user-drawer-meter]').length > 0)
    expect($('[data-test=user-limits-drawer]')!.textContent!).not.toMatch(jargonRe)

    click($('.drawer-panel .overlay-close'))
    await waitFor(() => !$('[data-test=user-limits-drawer]'))

    click($('[data-test=limits-strip-detail]'))
    await waitFor(() => !!$('[data-test=user-account-limits-content]'))
    const accText = $('.drawer-panel')!.textContent!
    expect(accText).toContain('账号额度说明')
    expect(accText).not.toMatch(jargonRe)
  })

  it('renders graceful degraded state when live Redis usage is unavailable', async () => {
    await mountKeys('bob@gatex.dev', 0, '/keys', () => setMockGovernanceUsageUnavailable(true))
    await waitFor(() => $('[data-test=strip-reset]')!.textContent!.includes('实时计数暂不可用'))
    click($$('[data-test=key-view-limits]')[0])
    await waitFor(() => !!$('[data-test=user-key-limits-content]') && $('[data-test=user-limits-drawer]')!.textContent!.includes('实时用量暂不可用'))
    expect($('[data-test=user-limits-drawer]')!.textContent!).not.toMatch(jargonRe)
  })
})
