import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { patchMockAccount } from '@/api/mock/accountsData'
import { bumpMockCatalogModel, failNextMockPublish, mockCatalogModel, patchMockCatalogModel, setMockCatalogDrift } from '@/api/mock/catalogData'
import { mockModelGrants } from '@/api/mock/modelGrantsData'
import CatalogAdminView from '../CatalogAdminView.vue'
import { $, $$, answered, btn, captureRequests, click, menuItem, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = () => $$('tbody tr').filter((r) => r.querySelector('[data-test=row-code]'))
const codes = () => rows().map((r) => r.querySelector('[data-test=row-code]')!.textContent!.trim())
const rowOf = (code: string) => rows().find((r) => r.querySelector('[data-test=row-code]')!.textContent!.trim() === code)!
const cell = (code: string, test: string) => rowOf(code).querySelector(`[data-test=${test}]`)!.textContent!.replace(/\s+/g, ' ').trim()
const lists = () => cap.calls.filter((c) => c.method === 'GET' && /\/admin\/catalog\/models$/.test(c.url))
const val = (id: string) => ($(`#${id}`) as HTMLInputElement).value
const codeText = () => $('#cf-code')!.textContent!.trim()
const toasts = () => useToast().toasts.value.map((x) => x.message)
const rowMenu = (code: string, label: string) => menuItem(rowOf(code).querySelector('[data-test=row-more]')!, label)
const menuLabels = async (code: string) => {
  click(rowOf(code).querySelector('[data-test=row-more]'))
  await waitFor(() => $$('[role=menuitem]').length > 0)
  const out = $$('[role=menuitem]').map((e) => (e.querySelector('.truncate')?.textContent ?? e.textContent)!.trim())
  click(rowOf(code).querySelector('[data-test=row-more]'))
  await waitFor(() => $$('[role=menuitem]').length === 0)
  return out
}
const dialogButton = (title: string, label: string) => {
  const dialog = $$('.modal-content').find((d) => d.textContent!.includes(title))
  return dialog ? btn(label, dialog) : undefined
}

const gatewayReads = () => cap.calls.filter((c) => c.method === 'GET' && c.url.endsWith('/catalog/gateway'))

async function mount(url = '/platform/models', before?: () => Promise<void>) {
  cap = captureRequests()
  const r = await mountView(CatalogAdminView, '/platform/models', 'admin@gatex.dev', 0, url, before)
  await waitFor(() => rows().length > 0 || !!$('[data-test^=list-]'))
  await waitFor(() => gatewayReads().length > 0)
  await answered()
  await flushPromises()
  return r
}

/** A row action behind a confirmation. */
async function confirmed(code: string, label: string) {
  click(await rowMenu(code, label))
  await waitFor(() => !!$('[data-test=confirm-ok]'))
  click($('[data-test=confirm-ok]'))
}

async function openEdit(code: string) {
  click(rowOf(code).querySelector('[data-test=row-inline]'))
  await waitFor(() => !!$('#cf-code') && codeText() === code)
}

async function openCreate() {
  click($('[data-test=catalog-create]'))
  await waitFor(() => !!$('#cf-code'))
}

async function pickCode(code: string) {
  await waitFor(() => !!$('#cf-code') && !($('#cf-code') as HTMLButtonElement).disabled)
  click($('#cf-code'))
  await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim().startsWith(`${code}（`) || o.textContent!.trim() === code))
  click($$('[role=option]').find((o) => o.textContent!.trim().startsWith(`${code}（`) || o.textContent!.trim() === code))
  await waitFor(() => $$('[role=option]').length === 0 && codeText() === code)
}

/** The add-source select, once the candidates are in. */
async function openAddSource() {
  await waitFor(() => !!$('[data-test=cf-source-add] button') && !($('[data-test=cf-source-add] button') as HTMLButtonElement).disabled)
  click($('[data-test=cf-source-add] button'))
}

async function addSource(name: string) {
  await openAddSource()
  await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim() === name))
  click($$('[role=option]').find((o) => o.textContent!.trim() === name))
  await waitFor(() => $$('[data-test=cf-source-list] li').some((li) => li.textContent!.includes(name)))
}

const drawerGone = () => waitFor(() => !$('#cf-code'))
const save = () => click($('[data-test=cf-save]'))
function fillCachePrices(write = '0', read = '0') {
  setInput($('#cf-cache_write_price') as HTMLInputElement, write)
  setInput($('#cf-cache_read_price') as HTMLInputElement, read)
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  const leaked = con.leaked()
  con.restore()
  cleanup()
  expect(leaked).toBe(false)
})

describe('list (GET /gatex/admin/catalog/models)', () => {
  it('loads the first page, newest change first, with the columns', async () => {
    await mount()
    expect(lists()).toHaveLength(1)
    expect(lists()[0].params).toMatchObject({ page: 1, page_size: 20 })
    expect($$('thead th').map((th) => th.textContent!.trim())).toEqual(['模型', '类型', '平台', '价格（¥ / 百万 Token）', '来源', '并发容量 / 队列模式', '状态', '更新时间', '操作'])
    // Standard models and 映射 (by their old name) in one list.
    expect(codes()).toEqual([
      'GPT-5',
      'kimi-k2',
      'Kimi-Latest',
      'gpt5-legacy',
      'gpt-4o',
      'gemini-2.5-pro',
      'Claude-Sonnet',
      'claude-sonnet-5-5',
      'gpt-5',
      'gpt-image-1',
      'claude-opus-5-5',
      'Opus-Old',
      'text-embedding-3-large'
    ])
  })

  it('prices per million tokens (the unit is the column’s) or per request; sources usable out of all; tags', async () => {
    await mount()
    // The row shows the published version when there is one: gpt-4o's draft (¥2 / ¥8) is not live yet.
    expect(cell('gpt-4o', 'row-price')).toBe('¥2.5 / ¥10')
    expect(cell('gpt-image-1', 'row-price')).toBe('¥0.04 / 次')
    expect($('[data-test=catalog-table] tbody')!.textContent).not.toContain('百万')
    expect(cell('kimi-k2', 'row-price')).toBe('未定价')
    expect(cell('gpt-4o', 'row-sources')).toBe('1 / 1 可用')
    // openai-limited is not schedulable; the disabled source does not count either.
    expect(cell('gpt-5', 'row-sources')).toBe('1 / 2 可用')
    expect(cell('text-embedding-3-large', 'row-sources')).toBe('1 / 2 可用')
    expect(cell('kimi-k2', 'row-sources')).toBe('无')
    expect(rowOf('gpt-5').querySelector('[data-test=row-sources]')!.getAttribute('title')).toContain('openai-limited · gpt-5 · 暂停调度')
    expect(cell('gpt-4o', 'row-status')).toBe('已发布待发布')
    expect(rowOf('gpt-4o').querySelector('[data-test=row-pending]')).not.toBeNull()
    expect(cell('gpt-5', 'row-status')).toBe('已发布')
    expect(cell('claude-opus-5-5', 'row-status')).toBe('已下架仅授权成员')
    expect(rowOf('claude-opus-5-5').querySelector('[data-test=row-access]')).not.toBeNull()
    expect(rowOf('gpt-5').querySelector('[data-test=row-access]')).toBeNull()
    expect(cell('gemini-2.5-pro', 'row-status')).toBe('草稿')
    // A publication whose reconciliation failed: the error is on the row.
    expect(cell('gpt-image-1', 'row-status')).toBe('草稿发布失败')
    expect(cell('gpt-image-1', 'row-error')).toBe('create route gpt-image-1: upstream error')
    expect(rowOf('gpt-5').querySelector('[data-test=row-error]')).toBeNull()
  })

  it('filters come from the address and go to the server', async () => {
    await mount('/platform/models?status=draft&platform=openai')
    expect(lists()[0].params).toMatchObject({ status: 'draft', platform: 'openai' })
    expect(codes()).toEqual(['gpt-image-1'])
  })

  it('search matches code, name and vendor', async () => {
    await mount('/platform/models?search=anthropic')
    expect(lists()[0].params).toMatchObject({ search: 'anthropic' })
    expect(codes()).toEqual(['claude-sonnet-5-5', 'claude-opus-5-5'])
  })

  it('a failed load offers a retry', async () => {
    cap = captureRequests()
    await mountView(CatalogAdminView, '/platform/models', 'admin@gatex.dev', 0, '/platform/models', async () => {
      setMockFault({ method: 'GET', path: '/gatex/admin/catalog/models', status: 500, body: { code: 500, message: '服务异常', reason: 'INTERNAL_ERROR' }, times: 1 })
    })
    await waitFor(() => !!$('[data-test^=list-]'))
    expect(rows()).toHaveLength(0)
  })
})

describe('row actions', () => {
  it('the publish action fits the row; access on every row; 下架 when published; 删除 for a never-published draft or a delisted model', async () => {
    await mount()
    expect(await menuLabels('gpt-5')).toEqual(['设为仅授权成员', '并发配比', '调用示例', '下架'])
    expect(await menuLabels('gpt-4o')).toEqual(['发布更新', '设为仅授权成员', '并发配比', '调用示例', '下架'])
    expect(await menuLabels('claude-opus-5-5')).toEqual(['重新发布', '设为所有人可用', '授权成员', '并发配比', '删除'])
    expect(await menuLabels('gemini-2.5-pro')).toEqual(['发布', '设为仅授权成员', '并发配比', '删除'])
    expect(await menuLabels('gpt-image-1')).toEqual(['重试发布', '设为仅授权成员', '并发配比', '取消发布'])
  })

  it('发布 asks first, sends the row version, and the row is 已发布', async () => {
    await mount()
    click(await rowMenu('gemini-2.5-pro', '发布'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('「gemini-2.5-pro」将发布到公共网关')
    expect(cap.where('POST', '/publish')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cell('gemini-2.5-pro', 'row-status') === '已发布')
    expect(cap.where('POST', '/catalog/models/5/publish')[0].body).toEqual({ row_version: 1 })
    expect(toasts()).toContain('已发布')
    expect(mockCatalogModel(5)!.published!.frozen).toBe(true)
  })

  it('a failed publication keeps the change: the row shows the error, the banner offers 重新对账', async () => {
    await mount()
    setMockCatalogDrift([])
    failNextMockPublish('create route gemini-2.5-pro: upstream error')
    await confirmed('gemini-2.5-pro', '发布')
    await waitFor(() => !!rowOf('gemini-2.5-pro').querySelector('[data-test=row-error]'))
    await answered()
    expect(cell('gemini-2.5-pro', 'row-status')).toBe('草稿发布失败')
    expect(cell('gemini-2.5-pro', 'row-error')).toBe('create route gemini-2.5-pro: upstream error')
    expect(toasts()).toContain('网关更新失败，改动已保留，重新对账即可完成')
    expect($('[data-test=drift-title]')!.textContent).toBe('上次对账失败：create route gemini-2.5-pro: upstream error')
  })

  it('the drift banner lists what differs; 重新对账 clears it and applies what was queued', async () => {
    await mount()
    expect($('[data-test=drift-title]')!.textContent).toBe('公共网关与目录不一致（1 处）')
    expect($$('[data-test=drift-item]').map((e) => e.textContent!.trim())).toEqual(['账号 6 · mapping gpt-5 is "gpt-5-mini", applied "gpt-5"'])
    click($('[data-test=catalog-reconcile]'))
    await waitFor(() => !$('[data-test=catalog-drift]'))
    await answered()
    expect(cap.where('POST', '/catalog/reconcile')).toHaveLength(1)
    expect(toasts()).toContain('对账完成')
    expect(cell('gpt-image-1', 'row-status')).toBe('已发布')
    expect(rowOf('gpt-image-1').querySelector('[data-test=row-error]')).toBeNull()
  })

  it('取消发布 drops a publication that never completed', async () => {
    await mount()
    await confirmed('gpt-image-1', '取消发布')
    await waitFor(() => !rowOf('gpt-image-1').querySelector('[data-test=row-error]'))
    expect(cap.where('POST', '/catalog/models/7/delist')).toHaveLength(1)
    expect(cell('gpt-image-1', 'row-status')).toBe('草稿')
    expect(toasts()).toContain('已取消发布')
  })

  it('a delisted model whose republish is queued offers 取消发布 and is tagged 待对账; a failed one keeps the failure tag', async () => {
    await mount('/platform/models', async () => {
      patchMockCatalogModel(4, { pending_action: 'publish', last_publish_error: '' })
    })
    expect(cell('claude-opus-5-5', 'row-status')).toBe('已下架待对账仅授权成员')
    expect(rowOf('claude-opus-5-5').querySelector('[data-test=row-unreconciled]')).not.toBeNull()
    expect(rowOf('claude-opus-5-5').querySelector('[data-test=row-failed]')).toBeNull()
    expect(await menuLabels('claude-opus-5-5')).toEqual(['重试发布', '设为所有人可用', '授权成员', '并发配比', '取消发布'])
    // A published model has nothing to cancel, and a plain delisted one neither.
    expect(await menuLabels('gpt-5')).not.toContain('取消发布')
    await confirmed('claude-opus-5-5', '取消发布')
    await waitFor(() => cap.where('POST', '/catalog/models/4/delist').length === 1)
    await answered()
  })

  it('a published model whose source failed shows the error without a failure tag (nothing is queued)', async () => {
    await mount('/platform/models', async () => {
      patchMockCatalogModel(1, { last_publish_error: 'account 6: the account\'s model mapping holds another value for this code' })
    })
    expect(cell('gpt-5', 'row-status')).toBe('已发布')
    expect(cell('gpt-5', 'row-error')).toContain('account 6')
  })

  it('a failed gateway read says so and offers a retry; the publication actions return with it', async () => {
    await mount('/platform/models', async () => {
      setMockFault({ method: 'GET', path: '/gatex/admin/catalog/gateway', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    })
    expect($('[data-test=catalog-gateway-error]')).not.toBeNull()
    expect($('[data-test=catalog-drift]')).toBeNull()
    expect(await menuLabels('gemini-2.5-pro')).toEqual(['设为仅授权成员', '并发配比', '删除'])
    const before = gatewayReads().length
    click($('[data-test=catalog-gateway-retry]'))
    await waitFor(() => !$('[data-test=catalog-gateway-error]'))
    expect(gatewayReads().length).toBe(before + 1)
    expect(await menuLabels('gemini-2.5-pro')).toEqual(['发布', '设为仅授权成员', '并发配比', '删除'])
  })

  it('no publication on a server without it: the actions are not offered', async () => {
    await mount('/platform/models', async () => {
      setMockFault({ method: 'GET', path: '/gatex/admin/catalog/gateway', status: 200, body: { code: 0, message: 'success', data: { available: false, group_id: null, channel_id: null, desired_rev: 0, applied_rev: 0, pending_models: 0, last_error: '', last_reconciled_at: null, drift: [] } }, times: 1 })
    })
    expect($('[data-test=catalog-drift]')).toBeNull()
    expect(await menuLabels('gemini-2.5-pro')).toEqual(['设为仅授权成员', '并发配比', '删除'])
    expect(await menuLabels('gpt-5')).toEqual(['设为仅授权成员', '并发配比', '调用示例'])
  })

  it('access applies at once and makes no draft (nothing to publish)', async () => {
    await mount()
    const before = mockCatalogModel(1)!
    click(await rowMenu('gpt-5', '设为仅授权成员'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('立即生效')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !!rowOf('gpt-5').querySelector('[data-test=row-access]'))
    expect(cap.where('POST', '/catalog/models/1/access')[0].body).toEqual({ row_version: 3, access: 'granted' })
    expect(toasts()).toContain('可用范围已更新')
    const after = mockCatalogModel(1)!
    expect(after.access).toBe('granted')
    expect(after.draft!.id).toBe(before.published!.id)
    expect(rowOf('gpt-5').querySelector('[data-test=row-pending]')).toBeNull()
    expect(cap.where('PUT', '/catalog/models/')).toHaveLength(0)
  })

  it('back to 仅授权成员 the confirmation says how many kept grants come back', async () => {
    await mount()
    click(await rowMenu('claude-opus-5-5', '设为所有人可用'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).not.toContain('恢复')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !rowOf('claude-opus-5-5').querySelector('[data-test=row-access]'))
    expect(mockModelGrants().filter((g) => g.model_id === 4)).toHaveLength(3)
    click(await rowMenu('claude-opus-5-5', '设为仅授权成员'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('恢复 3 条原授权')
    // A model without kept grants asks the plain question.
    click(btn('取消', $('.modal-content')!))
    await waitFor(() => !$('.modal-content'))
    click(await rowMenu('gpt-5', '设为仅授权成员'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).not.toContain('恢复')
  })

  it('a reconciliation failure after the access took effect is a warning, not a failure', async () => {
    await mount()
    setMockFault({
      method: 'POST',
      path: '/gatex/admin/catalog/models/:id/access',
      status: 502,
      body: { code: 502, message: 'gateway', reason: 'GATEX_MODEL_PUBLISH_FAILED', data: { model: { access: 'granted' } } },
      times: 1
    })
    click(await rowMenu('gpt-5', '设为仅授权成员'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes('可用范围已生效，兜底白名单待重新对账'))
  })

  it('授权成员 is offered only on 仅授权成员 models and opens 模型授权 on that model', async () => {
    const { router } = await mount()
    router.addRoute({ path: '/team/model-grants', component: { render: () => null } })
    expect(await menuLabels('gpt-5')).not.toContain('授权成员')
    expect(await menuLabels('gemini-2.5-pro')).not.toContain('授权成员')
    click(await rowMenu('claude-opus-5-5', '授权成员'))
    await waitFor(() => router.currentRoute.value.path === '/team/model-grants')
    expect(router.currentRoute.value.query).toEqual({ model: '4' })
    expect($('[data-test=confirm-ok]')).toBeNull()
  })

  it('下架 asks first, sends the row version, and the status follows', async () => {
    await mount()
    click(await rowMenu('gpt-5', '下架'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('gpt-5')
    expect(cap.where('POST', '/delist')).toHaveLength(0)
    click($('[data-test=confirm-ok]'))
    await waitFor(() => cell('gpt-5', 'row-status') === '已下架')
    expect(cap.where('POST', '/catalog/models/1/delist')[0].body).toEqual({ row_version: 3 })
    expect(toasts()).toContain('已下架')
  })

  it('重新发布 lists a delisted model again', async () => {
    await mount()
    await confirmed('claude-opus-5-5', '重新发布')
    await waitFor(() => cell('claude-opus-5-5', 'row-status') === '已发布仅授权成员')
    expect(cap.where('POST', '/catalog/models/4/publish')).toHaveLength(1)
  })

  it('删除 of a draft asks first, then the row is gone', async () => {
    await mount()
    click(await rowMenu('gemini-2.5-pro', '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !codes().includes('gemini-2.5-pro'))
    expect(cap.where('DELETE', '/catalog/models/5')[0].params).toEqual({ row_version: 1 })
    expect(mockCatalogModel(5)).toBeUndefined()
  })

  it('删除 of a delisted model says its versions, 映射 and kept grants go with it', async () => {
    await mount()
    click(await rowMenu('claude-opus-5-5', '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('已下架的「claude-opus-5-5」将被永久删除，它的全部版本记录、1 个映射、3 条成员授权一并删除')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !codes().includes('claude-opus-5-5'))
    await waitFor(() => !codes().includes('Opus-Old'))
    expect(cap.where('DELETE', '/catalog/models/4')[0].params).toEqual({ row_version: 3 })
    expect(mockCatalogModel(4)).toBeUndefined()
    expect(mockModelGrants().filter((g) => g.model_id === 4)).toHaveLength(0)
    expect(toasts()).toContain('已删除')
  })

  it('a model just delisted can be deleted; the confirmation leaves out what it does not have', async () => {
    await mount()
    await confirmed('gpt-5', '下架')
    await waitFor(() => cell('gpt-5', 'row-status') === '已下架')
    // gpt-5 has two 映射 (GPT-5, gpt5-legacy) and no grants.
    click(await rowMenu('gpt-5', '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('已下架的「gpt-5」将被永久删除，它的全部版本记录、2 个映射一并删除')
    expect($('.modal-content')!.textContent).not.toContain('授权')
    click($('[data-test=confirm-cancel]'))
    await waitFor(() => !$('[data-test=confirm-ok]'))
    expect(cap.where('DELETE', '/catalog/models/')).toHaveLength(0)
  })

  it('删除 of a draft with 映射 says they go with it', async () => {
    await mount()
    click(await rowMenu('kimi-k2', '删除'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('草稿「kimi-k2」和它的 1 个映射将被永久删除')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !codes().includes('kimi-k2'))
    await waitFor(() => !codes().includes('Kimi-Latest'))
  })

  it('a stale row version says so and reloads the list', async () => {
    await mount()
    bumpMockCatalogModel(1)
    click(await rowMenu('gpt-5', '下架'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    click($('[data-test=confirm-ok]'))
    await waitFor(() => toasts().includes('模型刚被修改过，已载入最新内容'))
    await answered()
    expect(lists().length).toBe(2)
    expect(cell('gpt-5', 'row-status')).toBe('已发布')
  })
})

describe('映射 (aliases)', () => {
  const inlineByLabel = (code: string, label: string) => rowOf(code).querySelector(`[data-test=row-actions] button[aria-label="${label}"]`)
  const dialogGone = () => waitFor(() => !$('#ca-target'))

  async function pickTarget(prefix: string) {
    click($('#ca-target'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim().startsWith(prefix)))
    click($$('[role=option]').find((o) => o.textContent!.trim().startsWith(prefix)))
    await waitFor(() => $$('[role=option]').length === 0)
  }

  it('the type column tells the kinds apart; an alias row shows 旧名 → 标准模型 and whether it is in force', async () => {
    await mount()
    expect(cell('GPT-5', 'row-kind')).toBe('映射')
    expect(cell('gpt-5', 'row-kind')).toBe('标准')
    expect(cell('GPT-5', 'row-alias')).toBe('GPT-5→gpt-5')
    expect(cell('GPT-5', 'row-status')).toBe('生效中')
    expect(rowOf('GPT-5').querySelector('[data-test=row-alias-reason]')).toBeNull()
    expect(cell('Opus-Old', 'row-status')).toBe('未生效仅授权成员')
    expect(cell('Opus-Old', 'row-alias-reason')).toBe('标准模型已下架')
    expect(cell('Kimi-Latest', 'row-alias-reason')).toBe('标准模型未发布')
    // 未生效 is neutral; only 待对账 (an action is due) is a warning.
    const tone = (code: string) => rowOf(code).querySelector('[data-test=row-alias-state]')!.className
    expect(tone('Opus-Old')).toContain('bg-ink-100')
    expect(tone('Kimi-Latest')).toContain('bg-ink-100')
    expect(tone('GPT-5')).toContain('bg-success-500/15')
    // No price or sources of its own.
    expect(cell('GPT-5', 'row-price')).toBe('—')
    expect(cell('GPT-5', 'row-sources')).toBe('—')
    expect([...rowOf('GPT-5').querySelectorAll('[data-test=row-actions] button')].map((b) => b.getAttribute('aria-label'))).toEqual(['修改指向', '删除映射'])
  })

  it('the type filter goes to the server', async () => {
    await mount('/platform/models?kind=alias')
    expect(lists()[0].params).toMatchObject({ kind: 'alias' })
    expect(codes()).toEqual(['GPT-5', 'Kimi-Latest', 'gpt5-legacy', 'Claude-Sonnet', 'Opus-Old'])
  })

  it('新建映射: pick the model, one old name per line, kept with its case', async () => {
    await mount()
    click($('[data-test=catalog-alias-create]'))
    await waitFor(() => !!$('#ca-target'))
    // Checked before sending.
    click($('[data-test=ca-save]'))
    await waitFor(() => !!$('[data-test=ca-target-error]'))
    expect($('[data-test=ca-target-error]')!.textContent).toBe('请选择标准模型')
    expect($('.modal-content')!.textContent).toContain('请至少输入一个旧名称')
    expect(cap.where('POST', '/catalog/aliases')).toHaveLength(0)

    await pickTarget('gpt-4o（')
    setInput($('#ca-names') as HTMLTextAreaElement, 'GPT-4o\n gpt4o-old \n')
    click($('[data-test=ca-save]'))
    await dialogGone()
    await answered()
    expect(cap.where('POST', '/catalog/aliases')[0].body).toEqual({ model_id: 2, aliases: ['GPT-4o', 'gpt4o-old'] })
    expect(toasts()).toContain('已添加 2 个映射')
    await waitFor(() => codes().includes('GPT-4o'))
    expect(cell('GPT-4o', 'row-alias')).toBe('GPT-4o→gpt-4o')
  })

  it('a name the server refuses is named under the names', async () => {
    await mount()
    click($('[data-test=catalog-alias-create]'))
    await waitFor(() => !!$('#ca-target'))
    await pickTarget('gpt-4o（')
    setInput($('#ca-names') as HTMLTextAreaElement, 'fine-name\ngpt5-LEGACY')
    click($('[data-test=ca-save]'))
    await waitFor(() => $('.modal-content')!.textContent!.includes('「gpt5-LEGACY」已被「gpt5-legacy」使用'))
    expect($('#ca-target')).not.toBeNull()
  })

  it('a write the gateway could not apply yet is kept: the dialog closes and says 待重新对账', async () => {
    await mount()
    click($('[data-test=catalog-alias-create]'))
    await waitFor(() => !!$('#ca-target'))
    await pickTarget('gpt-4o（')
    setInput($('#ca-names') as HTMLTextAreaElement, 'GPT-4o')
    setMockFault({ method: 'POST', path: '/gatex/admin/catalog/aliases', status: 502,
      body: { code: 502, message: 'reconcile failed', reason: 'GATEX_MODEL_PUBLISH_FAILED', data: { model: { id: 2 } } }, times: 1 })
    click($('[data-test=ca-save]'))
    await dialogGone()
    await waitFor(() => toasts().includes('映射已保存，公共网关待重新对账'))
  })

  it('a missing model lands on the model field; a variant names both names', async () => {
    await mount()
    click($('[data-test=catalog-alias-create]'))
    await waitFor(() => !!$('#ca-target'))
    await pickTarget('gpt-4o（')
    setInput($('#ca-names') as HTMLTextAreaElement, 'gpt-4o-old')
    setMockFault({ method: 'POST', path: '/gatex/admin/catalog/aliases', status: 400,
      body: { code: 400, message: 'invalid', reason: 'GATEX_ALIAS_TARGET_INVALID', data: { field: 'model_id' } }, times: 1 })
    click($('[data-test=ca-save]'))
    await waitFor(() => !!$('[data-test=ca-target-error]'))
    expect($('[data-test=ca-target-error]')!.textContent).toBe('标准模型不存在，请重新选择')

    setMockFault({ method: 'POST', path: '/gatex/admin/catalog/aliases', status: 409,
      body: { code: 409, message: 'conflict', reason: 'GATEX_ALIAS_CONFLICT', data: { field: 'aliases', reason: 'variant', alias: 'gpt-4o-old', conflict_with: 'gpt-4o' } }, times: 1 })
    click($('[data-test=ca-save]'))
    await waitFor(() => $('.modal-content')!.textContent!.includes('「gpt-4o-old」与「gpt-4o」互为变体'))
    expect($('#ca-target')).not.toBeNull()
  })

  it('修改指向 sends the row version; 删除映射 asks first', async () => {
    await mount()
    click(rowOf('gpt5-legacy').querySelector('[data-test=row-inline]'))
    await waitFor(() => !!$('#ca-target'))
    expect($('.modal-content')!.textContent).toContain('修改映射「gpt5-legacy」')
    expect($('#ca-names')).toBeNull()
    await pickTarget('gpt-4o（')
    click($('[data-test=ca-save]'))
    await dialogGone()
    await answered()
    expect(cap.where('PUT', '/catalog/aliases/2')[0].body).toEqual({ row_version: 1, model_id: 2 })
    await waitFor(() => cell('gpt5-legacy', 'row-alias') === 'gpt5-legacy→gpt-4o')
    expect(toasts()).toContain('映射已更新')

    click(inlineByLabel('Claude-Sonnet', '删除映射'))
    await waitFor(() => !!$('[data-test=confirm-ok]'))
    expect($('.modal-content')!.textContent).toContain('映射「Claude-Sonnet」将被删除')
    click($('[data-test=confirm-ok]'))
    await waitFor(() => !codes().includes('Claude-Sonnet'))
    expect(cap.where('DELETE', '/catalog/aliases/3')[0].params).toEqual({ row_version: 1 })
    expect(toasts()).toContain('映射已删除')
  })
})

describe('the drawer: edit the draft', () => {
  it('opens the draft of a published model: code and platform fixed, prices per million tokens, the sources', async () => {
    await mount()
    await openEdit('gpt-4o')
    expect(($('#cf-code') as HTMLButtonElement).disabled).toBe(true)
    expect(codeText()).toBe('gpt-4o')
    expect($('[data-test=cf-code-origin]')!.textContent!.trim()).toBe('来自「模型供应商」对外编码')
    expect(val('cf-name')).toBe('GPT-4o')
    expect(val('cf-input_price')).toBe('2')
    expect(val('cf-output_price')).toBe('8')
    expect(val('cf-cache_write_price')).toBe('')
    expect(($('#cf-cache_write_price') as HTMLInputElement).placeholder).toBe('请输入，不收费填 0')
    expect(val('cf-cache_read_price')).toBe('1')
    const sources = $$('[data-test=cf-source-list] li').map((li) => li.querySelector('.truncate')!.textContent!.trim())
    expect(sources).toEqual(['openai-main', 'openai-limited'])
    // Publishing is a row action, not the drawer's; access is not the draft's either.
    expect(btn('发布')).toBeUndefined()
    expect($('form#catalog-form')!.textContent).not.toContain('可用范围')
    expect($('form#catalog-form')!.textContent).not.toContain('仅授权成员')
  })

  it('the price unit is said once, in the section header, for the billing mode', async () => {
    await mount()
    await openEdit('gpt-4o')
    const prices = () => $('[data-test=cf-prices]')!.textContent!
    expect($('[data-test=cf-prices-title]')!.textContent!.trim()).toBe('价格（¥ / 百万 Token）')
    expect(prices().split('百万 Token')).toHaveLength(2)
    click(btn('按视频'))
    await waitFor(() => !!$('#cf-per-request'))
    expect($('[data-test=cf-prices-title]')!.textContent!.trim()).toBe('价格（¥ / 次）')
    expect(prices().split('/ 次')).toHaveLength(2)
  })

  it('saving without a change writes nothing: no draft, nothing pending', async () => {
    await mount()
    await openEdit('claude-sonnet-5-5')
    const before = mockCatalogModel(3)!
    save()
    await drawerGone()
    expect(cap.where('PUT', '/catalog/models/3')).toHaveLength(1)
    const after = mockCatalogModel(3)!
    expect(after.row_version).toBe(before.row_version)
    expect(after.draft!.id).toBe(before.published!.id)
    await waitFor(() => lists().length === 2)
    expect(cell('claude-sonnet-5-5', 'row-status')).toBe('已发布')
  })

  it('blocks saving when cache_write_price is blank, omits quick-fill button, and clears error once filled manually', async () => {
    await mount()
    await openEdit('gpt-4o')
    expect($('[data-test=cf-cache-zero]')).toBeNull()
    save()
    await waitFor(() => $('#cf-cache_write_price')!.getAttribute('aria-invalid') === 'true')
    expect($('[data-test=cf-prices]')!.textContent).toContain('请填写价格，不收费填 0')
    expect(cap.where('PUT', '/catalog/models/2')).toHaveLength(0)

    fillCachePrices('0', '0')
    await waitFor(() => val('cf-cache_write_price') === '0' && val('cf-cache_read_price') === '0')
    expect($('#cf-cache_write_price')!.getAttribute('aria-invalid')).not.toBe('true')
  })

  it('surfaces exact missing field when publish returns GATEX_MODEL_NOT_PUBLISHABLE', async () => {
    await mount()
    setMockFault({
      method: 'POST',
      path: '/gatex/admin/catalog/models/:id/publish',
      status: 400,
      body: { code: 400, message: 'the model cannot be published yet', reason: 'GATEX_MODEL_NOT_PUBLISHABLE', data: { field: 'prices.cache_write_price', reason: 'required to publish' } },
      times: 1
    })
    await confirmed('gemini-2.5-pro', '发布')
    await waitFor(() => toasts().includes('模型还不能发布：请先填写「缓存写入」价格（不收费填 0）'))
  })

  it('warns on a source whose provider mapping does not match the model code', async () => {
    await mount()
    await openEdit('gpt-4o')
    await waitFor(() => $$('[data-test=cf-source-mismatch]').length > 0)
    expect($$('[data-test=cf-source-mismatch]')[0].textContent).toContain('未配置对外编码映射')
  })

  it('saves the whole draft per token with the row version; the list keeps the published price', async () => {
    await mount()
    await openEdit('gpt-4o')
    setInput($('#cf-input_price') as HTMLInputElement, '2.2')
    setInput($('#cf-cache_write_price') as HTMLInputElement, '0')
    click($$('[data-test=cf-source-remove]')[1])
    save()
    await drawerGone()
    const put = cap.where('PUT', '/catalog/models/2')
    expect(put).toHaveLength(1)
    expect(put[0].body).toMatchObject({ row_version: 5, code: 'gpt-4o', platform: 'openai', prices: { input_price: 0.0000022, output_price: 0.000008, cache_write_price: 0, cache_read_price: 0.000001 }, sources: [{ account_id: 1, upstream_model: 'gpt-4o-2024-08-06', enabled: true }] })
    expect(toasts()).toContain('已保存')
    expect(mockCatalogModel(2)!.draft!.prices.input_price).toBe(0.0000022)
    expect(cell('gpt-4o', 'row-price')).toBe('¥2.5 / ¥10')
  })

  it('someone saved first: the form keeps what was typed, says so, and saving again applies it on their version', async () => {
    await mount()
    await openEdit('gpt-4o')
    bumpMockCatalogModel(2)
    setInput($('#cf-input_price') as HTMLInputElement, '3')
    setInput($('#cf-cache_write_price') as HTMLInputElement, '0')
    save()
    await waitFor(() => !!$('[data-test=cf-conflict]'))
    await answered()
    expect($('[data-test=cf-conflict]')!.textContent).toContain('这个模型刚被别人修改过')
    expect(val('cf-input_price')).toBe('3')
    expect(cap.where('GET', '/catalog/models/2')).toHaveLength(2)
    save()
    await drawerGone()
    const puts = cap.where('PUT', '/catalog/models/2')
    expect(puts.map((p) => (p.body as { row_version: number }).row_version)).toEqual([5, 6])
    expect(mockCatalogModel(2)!.draft!.prices.input_price).toBe(0.000003)
  })

  it('after a conflict the admin can take their version instead', async () => {
    await mount()
    await openEdit('gpt-4o')
    bumpMockCatalogModel(2)
    setInput($('#cf-input_price') as HTMLInputElement, '3')
    setInput($('#cf-cache_write_price') as HTMLInputElement, '0')
    save()
    await waitFor(() => !!$('[data-test=cf-use-latest]'))
    click($('[data-test=cf-use-latest]'))
    await waitFor(() => !$('[data-test=cf-conflict]'))
    expect(val('cf-input_price')).toBe('2')
    click($('[data-test=cf-cancel]'))
    await drawerGone() // nothing unsaved: closes without asking
  })

  it('a price the server refuses lands on its field', async () => {
    await mount()
    await openEdit('gemini-2.5-pro')
    setMockFault({ method: 'PUT', path: '/gatex/admin/catalog/models/:id', status: 400, body: { code: 400, message: 'invalid', reason: 'GATEX_MODEL_INVALID', data: { field: 'prices.output_price', reason: 'too_large' } }, times: 1 })
    fillCachePrices()
    setInput($('#cf-name') as HTMLInputElement, 'Gemini 2.5 Pro (preview)')
    save()
    const prices = () => $('[data-test=cf-prices]')!.textContent!
    await waitFor(() => prices().includes('请输入 0 到 1000 之间的数'))
    await answered()
    expect($('#cf-code')).not.toBeNull()
    expect(prices().split('请输入 0 到 1000 之间的数')).toHaveLength(2)
    expect($('#cf-output_price')!.getAttribute('aria-invalid')).toBe('true')
    expect(toasts()).toEqual([])
  })

  it('every token price, cache prices included, is marked required (a token-billed model cannot publish without them)', async () => {
    await mount()
    await openEdit('gemini-2.5-pro')
    const star = (id: string) => !!document.querySelector(`label[for=${id}] .text-danger-500`)
    for (const k of ['input_price', 'output_price', 'cache_read_price', 'cache_write_price']) expect(star(`cf-${k}`), k).toBe(true)
  })

  it('a missing cache price the server refuses lands on its field', async () => {
    await mount()
    await openEdit('gemini-2.5-pro')
    setMockFault({ method: 'PUT', path: '/gatex/admin/catalog/models/:id', status: 400, body: { code: 400, message: 'invalid', reason: 'GATEX_MODEL_INVALID', data: { field: 'prices.cache_read_price', reason: 'required' } }, times: 1 })
    fillCachePrices()
    setInput($('#cf-name') as HTMLInputElement, 'Gemini 2.5 Pro (preview)')
    save()
    await waitFor(() => $('#cf-cache_read_price')!.getAttribute('aria-invalid') === 'true')
    expect($('#cf-cache_write_price')!.getAttribute('aria-invalid')).not.toBe('true')
  })

  it('a source the server refuses is marked on its row', async () => {
    await mount()
    await openEdit('gpt-4o')
    setMockFault({ method: 'PUT', path: '/gatex/admin/catalog/models/:id', status: 400, body: { code: 400, message: 'unsupported', reason: 'GATEX_MODEL_ACCOUNT_UNSUPPORTED', data: { account_id: 6 } }, times: 1 })
    fillCachePrices()
    setInput($('#cf-name') as HTMLInputElement, 'GPT-4o (new)')
    save()
    await waitFor(() => $$('[data-test=cf-source-error]').length > 0)
    await answered()
    const marked = $$('[data-test=cf-source-list] li').filter((li) => li.querySelector('[data-test=cf-source-error]'))
    expect(marked.map((li) => li.getAttribute('data-account'))).toEqual(['6'])
    expect(marked[0].textContent).toContain('只有 API Key 账号可以作为来源')
    expect(toasts()).toEqual([])
  })

  it('a save its aliases refuse names the alias (no / on gemini)', async () => {
    await mount()
    await openEdit('gemini-2.5-pro')
    setMockFault({ method: 'PUT', path: '/gatex/admin/catalog/models/:id', status: 400,
      body: { code: 400, message: 'invalid', reason: 'GATEX_ALIAS_INVALID', data: { field: 'aliases', reason: 'gemini_slash', alias: 'google/Gemini-Old' } }, times: 1 })
    fillCachePrices()
    setInput($('#cf-name') as HTMLInputElement, 'Gemini 2.5 Pro (preview)')
    save()
    await waitFor(() => toasts().length > 0)
    expect(toasts()).toEqual(['Gemini 平台的映射名称不能含 /：「google/Gemini-Old」'])
    expect($('#cf-code')).not.toBeNull()
  })

  it('closing with unsaved changes asks first', async () => {
    await mount()
    await openEdit('gpt-5')
    setInput($('#cf-name') as HTMLInputElement, 'GPT-5 (new)')
    click($('[data-test=cf-cancel]'))
    await waitFor(() => !!dialogButton('放弃未保存的修改？', '继续编辑'))
    click(dialogButton('放弃未保存的修改？', '放弃修改'))
    await drawerGone()
    expect(cap.where('PUT', '/catalog/models/')).toHaveLength(0)
  })
})

describe('the drawer: create', () => {
  it('a new draft with prices and a source from the API-key accounts of its platform', async () => {
    await mount('/platform/models', async () => {
      patchMockAccount(1, {
        credentials: {
          base_url: 'https://api.openai.com',
          model_mapping: {
            'gpt-5': 'gpt-5',
            'gpt-4o': 'gpt-4o-2024-08-06',
            'claude-sonnet-5.5': 'claude-sonnet-5.5',
            'gpt-4o-mini': 'gpt-4o-2024-08-06'
          }
        }
      })
    })
    const candidateReads = () => cap.calls.filter((c) => c.method === 'GET' && c.url.includes('/catalog/source-candidates'))
    expect(candidateReads()).toHaveLength(0) // read when the drawer opens, not with the page
    await openCreate()
    expect(candidateReads()).toHaveLength(1)
    expect($('[data-test=cf-code-origin]')!.textContent!.trim()).toBe('来自「模型供应商」对外编码')
    await pickCode('gpt-4o')
    setInput($('#cf-name') as HTMLInputElement, 'GPT-4o mini')
    setInput($('#cf-input_price') as HTMLInputElement, '0.15')
    setInput($('#cf-output_price') as HTMLInputElement, '0.6')
    fillCachePrices()
    await addSource('openai-main')
    // The account maps gpt-4o: the source calls what it maps to.
    save()
    // gpt-4o is taken: said on the code field.
    await waitFor(() => ($('[data-test=cf-code-error]')?.textContent ?? '').includes('这个模型编码已被使用'))
    expect(toasts()).toEqual([])
    // Another spelling of an existing claude-* code: the field names that code.
    await pickCode('claude-sonnet-5.5')
    save()
    await waitFor(() => ($('[data-test=cf-code-error]')?.textContent ?? '').includes('与已有编码「claude-sonnet-5-5」视为同一名称（Claude 名中的点和横线等价）'))
    expect(toasts()).toEqual([])
    await pickCode('gpt-4o-mini')
    save()
    await drawerGone()
    const posts = cap.where('POST', '/catalog/models').filter((c) => /\/models$/.test(c.url))
    expect(posts).toHaveLength(3)
    expect(posts[2].body).toEqual({
      code: 'gpt-4o-mini',
      platform: 'openai',
      display_name: 'GPT-4o mini',
      vendor: '',
      model_type: 'chat',
      context_window: 0,
      description: '',
      billing_mode: 'token',
      prices: { input_price: 0.00000015, output_price: 0.0000006, cache_write_price: 0, cache_read_price: 0 },
      sources: [{ account_id: 1, upstream_model: 'gpt-4o-2024-08-06', enabled: true, source_role: 'primary', fallback_priority: 0 }]
    })
    await waitFor(() => codes()[0] === 'gpt-4o-mini')
    expect(cell('gpt-4o-mini', 'row-status')).toBe('草稿')
    expect(cell('gpt-4o-mini', 'row-price')).toBe('¥0.15 / ¥0.6')
  })

  it('峰谷定价: turned on with DeepSeek\'s official periods, peak prices shown, sent with the prices', async () => {
    await mount('/platform/models', async () => {
      patchMockAccount(1, {
        credentials: {
          base_url: 'https://api.openai.com',
          model_mapping: { 'gpt-5': 'gpt-5', 'gpt-4o': 'gpt-4o-2024-08-06', 'deepseek-v4-flash': 'deepseek-v4-flash' }
        }
      })
    })
    await openCreate()
    await pickCode('deepseek-v4-flash')
    setInput($('#cf-input_price') as HTMLInputElement, '1')
    setInput($('#cf-output_price') as HTMLInputElement, '4')
    expect($('[data-test=cf-peak-periods]')).toBeNull()
    click($('[data-test=cf-peak-toggle]'))
    await waitFor(() => $$('[data-test=cf-peak-period]').length === 2)
    const periods = () => $$('[data-test=cf-peak-period]').map((li) => Array.from(li.querySelectorAll('input')).map((i) => (i as HTMLInputElement).value))
    expect(periods()).toEqual([['09:00', '12:00', '2'], ['14:00', '18:00', '2']])
    expect(($('[data-test=cf-peak-weekdays]') as HTMLInputElement).checked).toBe(true)
    const peakPrices = () => $('[data-test=cf-peak-prices]')!.textContent!.replace(/\s+/g, ' ').trim()
    expect(peakPrices()).toMatch(/^高峰价（×2，¥ \/ 百万 Token）：/)
    expect($$('[data-test=cf-peak-prices] span').map((e) => e.textContent!.trim())).toEqual(['输入 ¥2', '输出 ¥8', '缓存写入 -', '缓存读取 -'])
    fillCachePrices()
    // A third period that overlaps: said on its row, nothing sent.
    click($('[data-test=cf-peak-add]'))
    await waitFor(() => $$('[data-test=cf-peak-period]').length === 3)
    setInput($$('[data-test=cf-peak-start]')[2] as HTMLInputElement, '11:00')
    setInput($$('[data-test=cf-peak-end]')[2] as HTMLInputElement, '13:00')
    setInput($$('[data-test=cf-peak-multiplier]')[2] as HTMLInputElement, '3')
    await waitFor(() => peakPrices().startsWith('高峰价（×3'))
    save()
    await waitFor(() => $$('[data-test=cf-peak-error]').some((e) => e.textContent!.includes('与其他时段重叠')))
    expect(cap.where('POST', '/catalog/models')).toHaveLength(0)
    click($$('[data-test=cf-peak-remove]')[2])
    await waitFor(() => $$('[data-test=cf-peak-error]').length === 0)
    save()
    await drawerGone()
    expect(cap.where('POST', '/catalog/models')[0].body).toMatchObject({
      billing_mode: 'token',
      prices: {
        input_price: 0.000001,
        output_price: 0.000004,
        cache_write_price: 0,
        cache_read_price: 0,
        time_pricing: {
          timezone: 'Asia/Shanghai',
          weekdays_only: true,
          periods: [
            { start_time: '09:00', end_time: '12:00', multiplier: 2 },
            { start_time: '14:00', end_time: '18:00', multiplier: 2 }
          ]
        }
      }
    })
    await waitFor(() => codes().includes('deepseek-v4-flash'))
    expect(cell('deepseek-v4-flash', 'row-price')).toBe('¥1 / ¥4 峰谷 ×2')
    // Opened again: the periods are there; turned off, the next save drops them.
    await openEdit('deepseek-v4-flash')
    await waitFor(() => $$('[data-test=cf-peak-period]').length === 2)
    click($('[data-test=cf-peak-toggle]'))
    await waitFor(() => !$('[data-test=cf-peak-periods]'))
    save()
    await drawerGone()
    const put = cap.calls.filter((c) => c.method === 'PUT' && /\/catalog\/models\/\d+$/.test(c.url)).at(-1)!
    expect((put.body as { prices: Record<string, unknown> }).prices).toEqual({ input_price: 0.000001, output_price: 0.000004, cache_write_price: 0, cache_read_price: 0 })
    await waitFor(() => cell('deepseek-v4-flash', 'row-price') === '¥1 / ¥4')
  })

  it('checks the form before sending', async () => {
    await mount()
    await openCreate()
    save()
    await waitFor(() => ($('[data-test=cf-code-error]')?.textContent ?? '').includes('请选择模型编码'))
    expect($('[data-test=cf-prices]')!.textContent).toContain('请填写价格，不收费填 0')
    setInput($('#cf-input_price') as HTMLInputElement, '-1')
    save()
    await waitFor(() => $('[data-test=cf-prices]')!.textContent!.includes('请输入 0 到 1000 之间的数'))
    expect(cap.where('POST', '/catalog/models')).toHaveLength(0)
  })

  it('per-request billing sends yuan per request', async () => {
    await mount('/platform/models', async () => {
      patchMockAccount(1, {
        credentials: {
          base_url: 'https://api.openai.com',
          model_mapping: { 'gpt-5': 'gpt-5', 'gpt-4o': 'gpt-4o-2024-08-06', 'dall-e-3': 'dall-e-3' }
        }
      })
    })
    await openCreate()
    await pickCode('dall-e-3')
    click(btn('按图片'))
    await waitFor(() => !!$('#cf-per-request'))
    setInput($('#cf-per-request') as HTMLInputElement, '0.08')
    save()
    await drawerGone()
    expect(cap.where('POST', '/catalog/models')[0].body).toMatchObject({ billing_mode: 'image', prices: { per_request_price: 0.08 } })
    await waitFor(() => codes().includes('dall-e-3'))
    expect(cell('dall-e-3', 'row-price')).toBe('¥0.08 / 次')
  })

  it('only accounts of the chosen platform and matching model code are offered; switching platform clears code', async () => {
    await mount('/platform/models', async () => {
      patchMockAccount(6, {
        credentials: {
          base_url: 'https://api.openai.com',
          model_mapping: { 'gpt-5': 'gpt-5' }
        }
      })
    })
    const candidateReads = () => cap.calls.filter((c) => c.method === 'GET' && c.url.includes('/catalog/source-candidates'))
    await openCreate()
    await waitFor(() => candidateReads().length === 1)
    // Before selecting a code, source selector stays disabled and asks to pick code first.
    expect(($('[data-test=cf-source-add] button') as HTMLButtonElement).disabled).toBe(true)
    expect($('[data-test=cf-source-add]')!.textContent).toContain('请先选择模型编码')
    await pickCode('gpt-5')
    await openAddSource()
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').map((o) => o.textContent!.trim())).toEqual(['openai-limited', 'openai-main'])
    expect(candidateReads().map((c) => c.params)).toEqual([{ platform: 'openai' }])
    click($('[data-test=cf-source-add] button'))
    await waitFor(() => $$('[role=option]').length === 0)
    // Switching platform clears the chosen code and loads that platform's providers.
    click($('#cf-platform'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim() === 'Anthropic'))
    click($$('[role=option]').find((o) => o.textContent!.trim() === 'Anthropic'))
    await waitFor(() => candidateReads().length === 2)
    expect(candidateReads()[1].params).toEqual({ platform: 'anthropic' })
    // the code select says it is loading the new platform's provider codes until they arrive
    await waitFor(() => codeText() !== '加载模型供应商编码中...')
    expect(codeText()).toBe('请选择模型编码')
    await pickCode('claude-sonnet-5-5')
    await openAddSource()
    await waitFor(() => $$('[role=option]').length > 0)
    expect($$('[role=option]').every((o) => !o.textContent!.includes('openai'))).toBe(true)
  })

  it('supports same-model fallback sources, no-primary warning, and ordered cross-model fallback saving', async () => {
    await mount()
    await openEdit('gpt-4o')

    // Fallback section starts collapsed when no fallback sources or cross-model fallbacks exist.
    expect($('[data-test=cf-fallback-body]')).toBeNull()
    expect($('[data-test=cf-fallback-toggle]')!.getAttribute('aria-expanded')).toBe('false')
    click($('[data-test=cf-fallback-toggle]'))
    await waitFor(() => !!$('[data-test=cf-fallback-body]'))

    // Wait for candidates load, remove openai-main from primary, move it to same-model fallback, and disable remaining primary -> warning appears.
    await answered()
    click($$('[data-test=cf-source-remove]')[0])
    await waitFor(() => $$('[data-test=cf-source-list] li').length === 1)
    click($('[data-test=cf-source-list] button[role=switch]'))
    await waitFor(() => !($('[data-test=cf-fallback-source-add] button') as HTMLButtonElement).disabled)
    click($('[data-test=cf-fallback-source-add] button'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim() === 'openai-main'))
    click($$('[role=option]').find((o) => o.textContent!.trim() === 'openai-main'))
    await waitFor(() => $$('[data-test=cf-fallback-source-list] li').length === 1)
    await waitFor(() => !!$('[data-test=cf-no-primary-warning]'))

    // Re-enable primary source -> warning clears; configure fallback priority 5.
    click($('[data-test=cf-source-list] button[role=switch]'))
    await waitFor(() => !$('[data-test=cf-no-primary-warning]'))
    setInput($$('[data-test=cf-source-priority]')[0] as HTMLInputElement, '5')

    // Add cross-model fallback target gpt-5.
    click($('[data-test=cf-fallback-add] button'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.includes('gpt-5')))
    click($$('[role=option]').find((o) => o.textContent!.includes('gpt-5')))
    await waitFor(() => $$('[data-test=cf-fallback-list] li').length === 1)

    fillCachePrices()
    save()
    await drawerGone()
    const putDraft = cap.where('PUT', '/gatex/admin/catalog/models/2').filter((c) => !c.url.endsWith('/fallback-models'))
    expect(putDraft[0].body).toMatchObject({
      sources: [
        { account_id: 6, source_role: 'primary', fallback_priority: 0 },
        { account_id: 1, source_role: 'fallback', fallback_priority: 5 }
      ]
    })
    const putFallback = cap.where('PUT', '/gatex/admin/catalog/models/2/fallback-models')
    expect(putFallback).toHaveLength(1)
    expect(putFallback[0].body).toMatchObject({ fallback_model_ids: [1] })
    await waitFor(() => !!rowOf('gpt-4o').querySelector('[data-test=row-fallback-summary]') && cell('gpt-4o', 'row-fallback-summary').includes('1 个跨模型回退'))
    // Published list row keeps published summary + cross-model fallback count.
    expect(cell('gpt-4o', 'row-fallback-summary')).toBe('1 个跨模型回退')
    // Re-opening auto-expands fallback section and shows saved priority and cross-model fallback list.
    await openEdit('gpt-4o')
    await waitFor(() => !!$('[data-test=cf-fallback-body]'))
    expect($$('[data-test=cf-fallback-list] li')).toHaveLength(1)
    expect(($$('[data-test=cf-source-priority]')[0] as HTMLInputElement).value).toBe('5')
  })

  it('hides role jargon, starts fallback section collapsed on create, filters matching providers, and allows both fallback tiers on create', async () => {
    await mount('/platform/models', async () => {
      patchMockAccount(2, {
        credentials: {
          base_url: 'https://api.anthropic.com',
          model_mapping: { 'claude-sonnet-5-5': 'claude-sonnet-5-5', 'claude-new-model': 'claude-sonnet-5-5' }
        }
      })
      patchMockAccount(7, {
        credentials: {
          base_url: 'https://api.anthropic.com',
          model_mapping: { 'claude-opus-5-5': 'claude-opus-5-5', 'claude-new-model': 'claude-opus-5-5' }
        }
      })
    })
    await openCreate()
    expect($('[data-test=cf-source-role]')).toBeNull()
    expect($('form#catalog-form')!.textContent).not.toContain('来源角色')
    expect($('[data-test=cf-fallback-body]')).toBeNull()
    expect($('[data-test=cf-fallback-toggle]')!.getAttribute('aria-expanded')).toBe('false')

    // Switch to Anthropic where both accounts have explicit model mappings.
    const candidateReads = () => cap.calls.filter((c) => c.method === 'GET' && c.url.includes('/catalog/source-candidates'))
    click($('#cf-platform'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim() === 'Anthropic'))
    click($$('[role=option]').find((o) => o.textContent!.trim() === 'Anthropic'))
    await waitFor(() => candidateReads().length === 2)
    await waitFor(() => $$('[role=option]').length === 0)
    await pickCode('claude-new-model')
    setInput($('#cf-input_price') as HTMLInputElement, '1')
    setInput($('#cf-output_price') as HTMLInputElement, '2')
    fillCachePrices()

    await addSource('anthropic-pool')
    const primaryRow = $$('[data-test=cf-source-list] li')[0]
    expect(primaryRow.textContent).toContain('claude-sonnet-5-5')

    // Expand collapsible fallback section -> displays same-model & cross-model fallback tiers.
    click($('[data-test=cf-fallback-toggle]'))
    await waitFor(() => !!$('[data-test=cf-fallback-body]'))
    const fbText = $('[data-test=cf-fallback-body]')!.textContent!
    expect(fbText).toContain('1. 同模型弹性兜底')
    expect(fbText).toContain('2. 跨模型降级兜底')

    // Add same-model fallback source with priority (auto-fills claude-opus-5-5).
    await waitFor(() => !($('[data-test=cf-fallback-source-add] button') as HTMLButtonElement).disabled)
    click($('[data-test=cf-fallback-source-add] button'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.trim() === 'anthropic-broken'))
    click($$('[role=option]').find((o) => o.textContent!.trim() === 'anthropic-broken'))
    await waitFor(() => $$('[data-test=cf-fallback-source-list] li').length === 1)
    const fbRow = $$('[data-test=cf-fallback-source-list] li')[0]
    expect(fbRow.textContent).toContain('兜底顺序')
    expect(fbRow.textContent).toContain('数字越小越优先')
    expect(fbRow.textContent).toContain('claude-opus-5-5')
    setInput($$('[data-test=cf-source-priority]')[0] as HTMLInputElement, '3')

    // Pick a cross-model fallback target right in create mode.
    click($('[data-test=cf-fallback-add] button'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.includes('gpt-5')))
    click($$('[role=option]').find((o) => o.textContent!.includes('gpt-5')))
    await waitFor(() => $$('[data-test=cf-fallback-list] li').length === 1)

    save()
    await drawerGone()
    const postCreate = cap.where('POST', '/catalog/models').filter((c) => /\/models$/.test(c.url))
    expect(postCreate).toHaveLength(1)
    expect(postCreate[0].body).toMatchObject({
      code: 'claude-new-model',
      sources: [
        { account_id: 2, upstream_model: 'claude-sonnet-5-5', source_role: 'primary', fallback_priority: 0 },
        { account_id: 7, upstream_model: 'claude-opus-5-5', source_role: 'fallback', fallback_priority: 3 }
      ]
    })
    const putFallback = cap.where('PUT', '/fallback-models')
    expect(putFallback).toHaveLength(1)
    expect(putFallback[0].body).toMatchObject({ fallback_model_ids: [1] })
    expect(toasts()).toContain('已创建')
  })

  it('调用示例 action on a published model opens the detail drawer with call examples', async () => {
    await mount()
    click(await rowMenu('gpt-5', '调用示例'))
    await waitFor(() => !!$('[data-test=model-detail-body]'))
    expect($('[data-test=model-detail-code-id]')!.textContent).toBe('gpt-5')
    expect($('[data-test=model-detail-code]')!.textContent).toContain('"model": "gpt-5"')
  })
})
