import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RouterView } from 'vue-router'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { keyScopes, keysOf } from '@/api/mock/userData'
import MemberKeysDrawer from '@/views/team/MemberKeysDrawer.vue'
import KeysView from '../KeysView.vue'
import TeamKeysView from '../TeamKeysView.vue'
import { makeRouter } from './helpers'
import { $, $$, captureRequests, click, loginAs, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

/**
 * A key's model scope (#58): the platform administrator limits a member's key to some of the models the member can
 * call (可用模型, none checked = all of them); the scope shows read-only to team administrators and to the member.
 * In the mock, alice's membership in 研发中心 (member 2) can call the four published models open to everybody
 * (claude-sonnet-5-5, gpt-4o, gpt-5, text-embedding-3-large); her grant of claude-opus-5-5 is of a delisted model.
 */

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const CALLABLE = ['claude-sonnet-5-5', 'gpt-4o', 'gpt-5', 'text-embedding-3-large']
const rows = () => $$('[data-test=team-keys-table] tbody tr').filter((r) => r.querySelector('td') && !r.querySelector('.gx-skeleton') && !r.querySelector('[data-test^=list-]'))
const toasts = () => useToast().toasts.value.map((x) => x.message)
const box = (code: string) => $<HTMLInputElement>(`[data-test=key-models] input[data-model="${code}"]`)!
const boxes = () => [...document.querySelectorAll<HTMLInputElement>('[data-test=key-models] input[data-model]')]
const listed = () => boxes().map((x) => x.dataset.model)
const checked = () => boxes().filter((x) => x.checked).map((x) => x.dataset.model)
const patches = () => cap.calls.filter((c) => c.method === 'PATCH' && /^\/gatex\/admin\/keys\/\d+$/.test(c.url))

async function mount(url: string, email = 'admin@gatex.dev', setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(TeamKeysView, '/keys/team', email, 0, url, async () => setup?.())
  await waitFor(() => rows().length > 0 || !!$('[data-test=team-keys-table] [data-test^=list-]'))
  await flushPromises()
  return r
}

/** Open the form on the row of the key named `name`; resolves once the model list is there. */
async function editRow(name: string) {
  const row = rows().find((r) => r.textContent!.includes(name))!
  click(row.querySelector('[data-test=key-edit]'))
  await waitFor(() => !!$('#key-name') && !!$('[data-test=key-models]'))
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

describe('可用模型 in the platform administrator\'s key form', () => {
  it('create: the choices are the member\'s callable models; the checked ones go in `models`, and the list shows them', async () => {
    await mount('/keys/team?team=2&member=2')
    click($('[data-test=team-key-create]'))
    await waitFor(() => !!$('#key-name') && !!$('[data-test=key-models]'))
    expect(cap.where('GET', '/gatex/admin/members/2/models')).toHaveLength(1)
    expect(listed()).toEqual(CALLABLE)
    expect(checked()).toEqual([])
    expect($('[data-test=key-models-count]')!.textContent!.trim()).toBe('全部')
    expect($('[data-test=key-models]')!.textContent).toContain('不勾选表示不限')

    setInput($<HTMLInputElement>('#key-name'), '只用 GPT')
    await pickOption('key-group', 'Claude 标准')
    expect($('[data-test=key-models-other-group]')).toBeNull()
    click(box('gpt-5'))
    click(box('gpt-4o'))
    await waitFor(() => $('[data-test=key-models-count]')!.textContent!.trim() === '已选 2 个')
    // the mock's groups are not the catalog groups (余额计费 / 订阅计费): the gateway does not narrow by model there
    expect($('[data-test=key-models-other-group]')!.textContent).toBe('所选分组不按模型目录放行，可用模型对这把密钥不起作用。')
    click($('[data-test=form-save]'))

    await waitFor(() => !!$('[data-test=secret-value]'))
    const post = cap.where('POST', '/gatex/admin/members/2/keys')
    expect(post).toHaveLength(1)
    expect(post[0].body).toMatchObject({ name: '只用 GPT', models: ['gpt-4o', 'gpt-5'] })
    const value = $('[data-test=secret-value]')!.textContent!.trim()
    const created = keysOf(2).find((k) => k.key === value)!
    expect(keyScopes.get(created.id)).toEqual(['gpt-4o', 'gpt-5'])

    click($('[data-test=secret-saved]'))
    await waitFor(() => rows().some((r) => r.textContent!.includes('只用 GPT')))
    const cell = rows().find((r) => r.textContent!.includes('只用 GPT'))!.querySelector('[data-test=key-models-cell]')!
    expect(cell.textContent!.trim()).toBe('gpt-4o, gpt-5')
    expect(cell.getAttribute('title')).toBe('gpt-4o\ngpt-5')
  })

  it('create without a checked model sends no `models`: the key is not limited', async () => {
    await mount('/keys/team?team=2&member=2')
    click($('[data-test=team-key-create]'))
    await waitFor(() => !!$('[data-test=key-models]'))
    setInput($<HTMLInputElement>('#key-name'), '不限模型')
    await pickOption('key-group', 'Claude 标准')
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=secret-value]'))
    expect(cap.where('POST', '/gatex/admin/members/2/keys')[0].body).not.toHaveProperty('models')
    expect(keyScopes.size).toBe(0)
  })

  it('edit: the key\'s scope is checked; a change sends only `models`, and clearing it sends []', async () => {
    let id = 0
    await mount('/keys/team?team=2&member=2', 'admin@gatex.dev', () => {
      id = keysOf(2).find((k) => k.name === '测试环境 2')!.id
      keyScopes.set(id, ['gpt-5'])
    })
    const cell = rows().find((r) => r.textContent!.includes('测试环境 2'))!.querySelector('[data-test=key-models-cell]')!
    expect(cell.textContent!.trim()).toBe('gpt-5')
    // the other keys are not limited
    expect(rows().filter((r) => r.querySelector('[data-test=key-models-cell]')!.textContent!.trim() === '全部')).toHaveLength(rows().length - 1)

    await editRow('测试环境 2')
    expect(cap.where('GET', '/gatex/admin/members/2/models')).toHaveLength(1)
    expect(checked()).toEqual(['gpt-5'])
    click(box('claude-sonnet-5-5'))
    click($('[data-test=form-save]'))
    await waitFor(() => toasts().includes('密钥已更新'))
    expect(patches()).toHaveLength(1)
    expect(patches()[0].body).toEqual({ models: ['claude-sonnet-5-5', 'gpt-5'] })
    expect(keyScopes.get(id)).toEqual(['claude-sonnet-5-5', 'gpt-5'])
    await waitFor(() => rows().find((r) => r.textContent!.includes('测试环境 2'))!.querySelector('[data-test=key-models-cell]')!.textContent!.trim() === 'claude-sonnet-5-5, gpt-5')

    await editRow('测试环境 2')
    expect(checked()).toEqual(['claude-sonnet-5-5', 'gpt-5'])
    click($('[data-test=key-models-clear]'))
    await waitFor(() => checked().length === 0)
    click($('[data-test=form-save]'))
    await waitFor(() => patches().length === 2)
    expect(patches()[1].body).toEqual({ models: [] })
    // the request is seen before the mock answers it
    await waitFor(() => !keyScopes.has(id))
  })

  it('checking a model and unchecking it again changes nothing: 保存 sends no request', async () => {
    await mount('/keys/team?team=2&member=2')
    await editRow('测试环境 2')
    click(box('gpt-4o'))
    await waitFor(() => checked().length === 1)
    click(box('gpt-4o'))
    await waitFor(() => checked().length === 0)
    click($('[data-test=form-save]'))
    await waitFor(() => !$('[data-test=key-models]'))
    expect(patches()).toHaveLength(0)
  })

  it('a scoped model the member can no longer call is listed and flagged; it must be unchecked before the scope changes', async () => {
    let id = 0
    await mount('/keys/team?team=2&member=2', 'admin@gatex.dev', () => {
      id = keysOf(2).find((k) => k.name === '测试环境 2')!.id
      keyScopes.set(id, ['claude-opus-5-5', 'gpt-5'])
    })
    await editRow('测试环境 2')
    expect(listed()).toEqual([...CALLABLE, 'claude-opus-5-5'])
    expect(checked()).toEqual(['gpt-5', 'claude-opus-5-5'])
    const stale = box('claude-opus-5-5').closest('label')!
    expect(stale.querySelector('[data-test=key-model-stale]')!.textContent).toBe('已撤销授权')
    expect($('[data-test=key-models-stale-note]')!.textContent).toContain('有 1 个已勾选的模型该成员已不能调用')

    // a rename keeps the scope as it is: allowed
    setInput($<HTMLInputElement>('#key-name'), '测试环境（改名）')
    click(box('gpt-4o'))
    // a field's message goes away when the field changes: let that settle before 保存
    await waitFor(() => checked().includes('gpt-4o'))
    await flushPromises()
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=err-models]'))
    expect($('[data-test=err-models]')!.textContent).toBe('修改可用模型时，请先取消勾选已撤销授权的模型')
    expect(patches()).toHaveLength(0)

    click(box('claude-opus-5-5'))
    await waitFor(() => !$('[data-test=err-models]') && !$('[data-test=key-models-stale-note]'))
    click($('[data-test=form-save]'))
    await waitFor(() => toasts().includes('密钥已更新'))
    expect(patches()[0].body).toEqual({ name: '测试环境（改名）', models: ['gpt-4o', 'gpt-5'] })
    expect(keyScopes.get(id)).toEqual(['gpt-4o', 'gpt-5'])
  })

  it('a rename alone leaves a scope with a revoked model untouched (no `models` sent)', async () => {
    await mount('/keys/team?team=2&member=2', 'admin@gatex.dev', () => {
      keyScopes.set(keysOf(2).find((k) => k.name === '测试环境 2')!.id, ['claude-opus-5-5'])
    })
    await editRow('测试环境 2')
    setInput($<HTMLInputElement>('#key-name'), '只改名字')
    click($('[data-test=form-save]'))
    await waitFor(() => toasts().includes('密钥已更新'))
    expect(patches()[0].body).toEqual({ name: '只改名字' })
  })

  it('the server\'s refusal (400 GATEX_KEY_MODELS_INVALID, a grant revoked meanwhile) names the models under the list', async () => {
    await mount('/keys/team?team=2&member=2', 'admin@gatex.dev', () =>
      setMockFault({ method: 'PATCH', path: '/gatex/admin/keys/:id', status: 400, times: 1, body: { code: 400, reason: 'GATEX_KEY_MODELS_INVALID', message: 'the member cannot call some of these models', data: { models: ['gpt-5'] } } })
    )
    await editRow('测试环境 2')
    click(box('gpt-5'))
    click($('[data-test=form-save]'))
    await waitFor(() => !!$('[data-test=err-models]'))
    expect($('[data-test=err-models]')!.textContent).toBe('该成员不能调用以下模型，不能加入密钥的可用模型：gpt-5')
    // the form stays open, nothing in a toast
    expect($('[data-test=key-models]')).not.toBeNull()
    expect(toasts()).toEqual([])
  })

  it('the callable models fail to load: the form does not open, and the toast says why', async () => {
    await mount('/keys/team?team=2&member=2', 'admin@gatex.dev', () =>
      setMockFault({ method: 'GET', path: '/gatex/admin/members/:id/models', status: 500, times: 1 })
    )
    click(rows()[0].querySelector('[data-test=key-edit]'))
    await waitFor(() => toasts().some((m) => m.startsWith('无法加载该成员可调用的模型')))
    expect($('#key-name')).toBeNull()
  })

  it('a member who can call no model: said in place of the list', async () => {
    await mount('/keys/team?team=2&member=2', 'admin@gatex.dev', () =>
      setMockFault({ method: 'GET', path: '/gatex/admin/members/:id/models', body: { code: 0, message: 'success', data: { models: null } } })
    )
    await editRow('测试环境 2')
    expect($('[data-test=key-models-none]')!.textContent).toContain('该成员当前没有可调用的模型')
    expect(listed()).toEqual([])
  })
})

describe('可用模型, read only', () => {
  it('成员 → 密钥 shows each key\'s scope to a team administrator, who cannot change it', async () => {
    const { pinia } = await loginAs('alice@gatex.dev')
    const id = keysOf(2)[0].id
    keyScopes.set(id, ['gpt-5', 'gpt-4o', 'claude-sonnet-5-5'])
    cap = captureRequests()
    mountReal(MemberKeysDrawer, { props: { show: true, memberId: 2, label: 'alice@gatex.dev', teamId: 2 }, global: { plugins: [pinia] } })
    await waitFor(() => $$('[data-test=key-models-cell]').length === keysOf(2).length)
    const cells = $$('[data-test=key-models-cell]').map((c) => c.textContent!.trim())
    expect(cells).toContain('3 个模型')
    expect(cells.filter((c) => c === '全部')).toHaveLength(keysOf(2).length - 1)
    expect($$('[data-test=key-models-cell]').find((c) => c.textContent!.includes('3 个模型'))!.getAttribute('title')).toBe('claude-sonnet-5-5\ngpt-4o\ngpt-5')
    expect($$('[data-test=member-key-edit]')).toHaveLength(0)
  })

  it('the member\'s own API 密钥 page: a 可用模型 column once a key is limited, else no column', async () => {
    const { pinia } = await loginAs('alice@gatex.dev')
    cap = captureRequests()
    let router = await makeRouter(KeysView, '/keys', '/keys')
    let w = mountReal(RouterView, { global: { plugins: [router, pinia] } })
    await waitFor(() => cap.where('GET', '/gatex/team/me/key-models').length === 1 && $$('tbody tr td').length > 0)
    await flushPromises()
    expect($$('th').map((th) => th.textContent!.trim())).not.toContain('可用模型')
    w.unmount()
    cleanup()
    cap.stop()

    const id = keysOf(2).find((k) => k.name === '测试环境 2')!.id
    keyScopes.set(id, ['gpt-5'])
    cap = captureRequests()
    router = await makeRouter(KeysView, '/keys', '/keys')
    w = mountReal(RouterView, { global: { plugins: [router, pinia] } })
    await waitFor(() => $$('[data-test=key-models-cell]').length > 0)
    expect($$('th').map((th) => th.textContent!.trim())).toContain('可用模型')
    const row = $$('tbody tr').find((r) => r.textContent!.includes('测试环境 2'))!
    expect(row.querySelector('[data-test=key-models-cell]')!.textContent!.trim()).toBe('gpt-5')
    expect($$('[data-test=key-models-cell]').filter((c) => c.textContent!.trim() === '全部').length).toBeGreaterThan(0)
    // the member's own form has no model list: only the platform administrator sets a scope
    click(row.querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#key-name'))
    expect($('[data-test=key-models]')).toBeNull()
  })

  it('the member\'s page still lists the keys when the scopes cannot be read (the column is left out)', async () => {
    const { pinia } = await loginAs('alice@gatex.dev')
    keyScopes.set(keysOf(2)[0].id, ['gpt-5'])
    setMockFault({ method: 'GET', path: '/gatex/team/me/key-models', status: 500 })
    cap = captureRequests()
    const router = await makeRouter(KeysView, '/keys', '/keys')
    mountReal(RouterView, { global: { plugins: [router, pinia] } })
    await waitFor(() => cap.where('GET', '/gatex/team/me/key-models').length === 1 && $$('tbody tr td').length > 1)
    await flushPromises()
    expect($$('th').map((th) => th.textContent!.trim())).not.toContain('可用模型')
    expect($('[data-test^=list-error]')).toBeNull()
  })
})
