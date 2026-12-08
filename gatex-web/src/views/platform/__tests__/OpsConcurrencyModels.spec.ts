import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { getCatalogServing } from '@/api/catalogServing'
import { getOpsAvailability } from '@/api/ops'
import { setMockFault } from '@/api/mock'
import { mockServingSeed, setMockServing } from '@/api/mock/platformData'
import { liveDashboard } from '@/api/mock/providersData'
import OpsView from '../OpsView.vue'
import { $, $$, captureRequests, click, mountView, spyConsole, waitFor } from '../../team/__tests__/helpers'

/**
 * 运维监控 并发 / 排队 below a group: the catalog's public group lists its models in service (from the catalog), each
 * with what is in flight and waiting now (GateX's live requests) and its providers (the source accounts, with
 * upstream's concurrency and availability of the account). The mock world (api/mock/platformData.ts): the public
 * group is 41; gpt-5 runs on siliconflow-pool (6 in flight) and azure-openai (1, overloaded); siliconflow-pool also
 * serves deepseek-v4.1-flash-1017 and glm-5.3; glm-5.3 has a disabled source; glm-5.3-flash has a delist not complete;
 * claude-sonnet-4-5 is the public group's anthropic model.
 */
vi.setConfig({ testTimeout: 20000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>
let page: Awaited<ReturnType<typeof mountView>>

const squash = (el: Element | null | undefined) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
/** The text of an element as words: every text node apart (what is on screen as separate pieces). */
function words(el: Element | null | undefined): string {
  if (!el) return ''
  const out: string[] = []
  const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
  while (walk.nextNode()) out.push(walk.currentNode.textContent ?? '')
  return out.join(' ').replace(/\s+/g, ' ').trim()
}
const text = (sel: string) => squash($(sel))
const level = () => text('[data-test=ops-conc-level]')
const rows = () => $$('[data-test=ops-conc-row]').map(squash)
const pick = (name: string) => $$('[data-test=ops-conc-pick]').find((b) => squash(b) === name)
const crumbs = () => $$('[data-test=ops-conc-crumbs] li').map(words)
const crumb = (name: string) => $$('[data-test=ops-conc-crumb]').find((b) => squash(b) === name)
const codes = () => $$('[data-test=ops-conc-model-toggle]').map(squash)
const modelRow = (code: string) => $$('[data-test=ops-conc-model]').find((r) => squash(r.querySelector('[data-test=ops-conc-model-toggle]')) === code)
/** The model's own line: name, in flight and waiting, providers (not its open provider list). */
const model = (code: string) => {
  const r = modelRow(code)
  return [squash(r?.querySelector('[data-test=ops-conc-model-toggle]')), squash(r?.querySelector('[data-test=ops-conc-model-live]')), squash(r?.querySelector('[data-test=ops-conc-providers]')), ...[...(r?.querySelectorAll('[data-test=ops-conc-pending]') ?? [])].map(squash)].join(' | ')
}
const toggle = (code: string) => modelRow(code)?.querySelector('[data-test=ops-conc-model-toggle]')
const providerEls = (code: string) => [...(modelRow(code)?.querySelectorAll('[data-test=ops-conc-provider]') ?? [])]
const providers = (code: string) => providerEls(code).map(words)
const servingReads = () => cap.where('GET', '/gatex/admin/catalog/serving')
/** The card's in-flight reads (the page's 实时在途 block reads the same endpoint without a window). */
const cardLive = () => cap.where('GET', '/gatex/admin/dashboard/live').filter((c) => c.params.window_minutes === 1)
const ops = (name: string) => cap.where('GET', `/admin/ops/${name}`)
const fault = (path: string, times?: number) => setMockFault({ method: 'GET', path, status: 500, body: { code: 500, message: 'boom' }, times })

async function mount(url: string, setup?: () => void | Promise<void>) {
  cap = captureRequests()
  page = await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, url, async () => {
    await setup?.()
  })
  await waitFor(() => !!$('[data-test=ops-conc-level]') || !!$('[data-test=ops-conc-error]'))
  await flushPromises()
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  // The card renders every state without a Vue warning.
  const warned = vi.mocked(console.warn).mock.calls.map((c) => c.map(String).join(' ')).filter((w) => w.includes('[Vue warn]') && w.includes('OpsConcurrencyCard'))
  con.restore()
  cleanup()
  expect(warned).toEqual([])
})

describe('运维监控 并发 / 排队: platform -> group -> the public group\'s models -> their providers', () => {
  it('a platform lists its groups (the composite public group too); the public group lists its models of that platform', async () => {
    await mount('/platform/ops')
    await waitFor(() => level() === '按平台' && rows().length === 2)
    expect(crumbs()).toEqual(['全部平台'])
    // Nothing of the catalog or the in-flight requests above the group level.
    expect(servingReads()).toHaveLength(0)
    expect(cardLive()).toHaveLength(0)

    click(pick('OpenAI'))
    await waitFor(() => level() === '按分组' && rows().length === 2)
    // upstream's summary of the openai accounts in each group: 8 + 1 of 20 + 10 + 16 + 8, one overloaded and 1 queued.
    // The public group spans platforms: its row here counts the openai accounts only, and says so.
    expect(rows()).toEqual(['gatex-public9 / 54 · 17%可用 3/4仅统计本平台账号队列 1', 'OpenAI 标准4 / 30 · 13%可用 0/1异常 1'])
    expect($$('[data-test=ops-conc-scope]')).toHaveLength(1)
    expect($('[data-test=ops-conc-scope]')!.getAttribute('title')).toBe('该分组跨平台：这里只统计其中 OpenAI 的账号，其他平台下的同名分组各自统计本平台的账号')
    expect(crumbs()).toEqual(['全部平台', '/ OpenAI'])
    expect(servingReads()).toHaveLength(0)

    click(pick('gatex-public'))
    await waitFor(() => level() === '按模型')
    expect(page.router.currentRoute.value.query).toMatchObject({ platform: 'openai', group_id: '41' })
    expect(crumbs()).toEqual(['全部平台', '/ OpenAI', '/ gatex-public'])
    // The openai models only (claude-sonnet-4-5 is the group's anthropic model), by code (gpt-5, the busy one, too).
    expect(codes()).toEqual(['deepseek-v4.1-flash-1017', 'glm-5.3', 'glm-5.3-flash', 'gpt-5'])
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/2')
    // No request now is 0, not missing; the disabled source of glm-5.3 is not one of its providers' count.
    expect(model('deepseek-v4.1-flash-1017')).toBe('deepseek-v4.1-flash-1017 | 在途 0 · 排队 0 | Provider 可用 2/2')
    expect(model('glm-5.3')).toBe('glm-5.3 | 在途 0 · 排队 0 | Provider 可用 2/2')
    // A delist not complete yet: listed, and says so (no promise it still takes requests).
    expect(model('glm-5.3-flash')).toBe('glm-5.3-flash | 在途 0 · 排队 0 | Provider 可用 1/1 | 下架未完成')
    expect(modelRow('glm-5.3-flash')!.querySelector('[data-test=ops-conc-pending]')!.getAttribute('title')).toContain('可能已经不再接受请求')
    // No load percentage on a model: the limits are the accounts'.
    expect(text('[data-test=ops-conc-models]')).not.toContain('%')
    expect(toggle('gpt-5')!.getAttribute('title')).toBe('gpt-5 · GPT-5')
    // 排队 is what has no account yet; a request waiting for its chosen account's slot is the provider's.
    const hint = modelRow('gpt-5')!.querySelector('[data-test=ops-conc-model-live]')!.getAttribute('title')!
    expect(hint).toContain('排队：其中还没分到上游账号的请求，即在等用户自己的并发名额或还在选号')
    expect(hint).toContain('已选中账号、在等账号空位的请求不算在这里，算在 Provider 的本模型在途和账号排队里')
    // This level's reads: the group's accounts, the catalog, then (the group now known) the in-flight requests.
    expect(ops('concurrency').at(-1)!.params).toMatchObject({ platform: 'openai', group_id: 41 })
    expect(ops('account-availability').at(-1)!.params).toMatchObject({ platform: 'openai', group_id: 41 })
    expect(servingReads()).toHaveLength(1)
    expect(cardLive()).toHaveLength(1)
  })

  it('a model opens to its providers: this model in flight on each, and the whole account (the same under every model it serves)', async () => {
    await mount('/platform/ops?platform=openai&group_id=41')
    await waitFor(() => level() === '按模型')
    expect(providerEls('gpt-5')).toHaveLength(0)
    expect(toggle('gpt-5')!.getAttribute('aria-expanded')).toBe('false')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)
    expect(toggle('gpt-5')!.getAttribute('aria-expanded')).toBe('true')
    expect(providers('gpt-5')).toEqual([
      'siliconflow-pool 硅基流动 可用 本模型在途 6 账号并发 8 / 20 · 排队 0 3 个模型共用',
      'azure-openai Azure OpenAI 过载 40 秒 本模型在途 1 账号并发 1 / 10 · 排队 1'
    ])
    // The shared account says so, and why its figures repeat.
    const shared = providerEls('gpt-5')[0].querySelector('[data-test=ops-conc-shared]')!
    expect(shared.getAttribute('title')).toBe('该账号列在 3 个模型下：账号的并发和排队是它上面所有模型合计，在每个模型下显示的都是同一组数字')
    expect(providerEls('gpt-5')[1].querySelector('[data-test=ops-conc-provider-account]')!.getAttribute('title')).toBe('账号整体的并发和排队：该账号上所有模型合计')

    click(toggle('deepseek-v4.1-flash-1017'))
    await waitFor(() => providers('deepseek-v4.1-flash-1017').length === 2)
    // deepseek-official is also glm-5.3's (disabled) source: listed under two models.
    expect(providers('deepseek-v4.1-flash-1017')).toEqual([
      'deepseek-official DeepSeek 可用 本模型在途 0 账号并发 0 / 16 · 排队 0 2 个模型共用',
      'siliconflow-pool 硅基流动 可用 本模型在途 0 账号并发 8 / 20 · 排队 0 3 个模型共用'
    ])
    // glm-5.3: a private deployment, the shared pool, and its disabled source last (dimmed: nothing on it).
    click(toggle('glm-5.3'))
    await waitFor(() => providers('glm-5.3').length === 3)
    expect(providers('glm-5.3')[0]).toBe('glm-selfhost 私有部署 可用 本模型在途 0 账号并发 0 / 8 · 排队 0 2 个模型共用')
    expect(providers('glm-5.3')[2]).toBe('deepseek-official DeepSeek 来源未启用 本模型在途 0 账号并发 0 / 16 · 排队 0 2 个模型共用')
    expect(providerEls('glm-5.3')[2].classList.contains('opacity-60')).toBe(true)
    expect(providerEls('glm-5.3')[0].querySelector('[title]')!.getAttribute('title')).toBe('glm-selfhost，上游模型 glm-5.3')

    // A refresh keeps what is open where it was, and asks the catalog and the in-flight requests at once (the group
    // is known). Another model getting busy does not move a row.
    const body = liveDashboard('', 1, Date.now(), 41)
    body.models.push({ ...body.models.find((m) => m.model === 'gpt-5')!, model: 'glm-5.3-flash' })
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/live', body: { code: 0, message: 'success', data: body } })
    const before = { serving: servingReads().length, live: cardLive().length }
    click($('[data-test=ops-refresh]'))
    await waitFor(() => servingReads().length === before.serving + 1 && cardLive().length === before.live + 1)
    await waitFor(() => model('glm-5.3-flash').includes('在途 7'))
    expect(codes()).toEqual(['deepseek-v4.1-flash-1017', 'glm-5.3', 'glm-5.3-flash', 'gpt-5'])
    expect(providers('gpt-5')).toHaveLength(2)
    expect(providers('glm-5.3')).toHaveLength(3)
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 0)
  })

  it('the model\'s requests on an account that is not its source are listed too, so the rows add up to the model', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      const s = mockServingSeed()
      s.models.find((m) => m.code === 'gpt-5')!.sources.splice(1, 1)
      setMockServing(s)
    })
    await waitFor(() => level() === '按模型')
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/1')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)
    expect(providers('gpt-5')).toEqual([
      'siliconflow-pool 硅基流动 可用 本模型在途 6 账号并发 8 / 20 · 排队 0 3 个模型共用',
      'azure-openai 非目录来源 本模型在途 1 账号并发 1 / 10 · 排队 1'
    ])
    expect(providerEls('gpt-5')[1].querySelector('[data-test=ops-conc-provider-state]')!.getAttribute('title')).toBe('此账号不是该模型在模型目录里的来源，但此刻有经本分组的该模型请求在它上面')
  })

  it('a source the last reconciliation dropped is not an available provider, and says why', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      const s = mockServingSeed()
      const glm = s.models.find((m) => m.code === 'glm-5.3')!
      Object.assign(glm.sources[1], { applied: false, unapplied_reason: 'not_in_mapping' })
      const ds = s.models.find((m) => m.code === 'deepseek-v4.1-flash-1017')!
      Object.assign(ds.sources[0], { applied: false, unapplied_reason: '' })
      ds.last_publish_error = 'upstream unavailable'
      setMockServing(s)
    })
    await waitFor(() => level() === '按模型')
    // Not counted among the available providers (an account that can take requests, but the catalog does not route there).
    expect(model('glm-5.3')).toBe('glm-5.3 | 在途 0 · 排队 0 | Provider 可用 1/2')
    expect(model('deepseek-v4.1-flash-1017')).toBe('deepseek-v4.1-flash-1017 | 在途 0 · 排队 0 | Provider 可用 1/2')
    click(toggle('glm-5.3'))
    await waitFor(() => providers('glm-5.3').length === 3)
    expect(providers('glm-5.3')[1]).toBe('siliconflow-pool 硅基流动 未生效 本模型在途 0 账号并发 8 / 20 · 排队 0 3 个模型共用')
    const state = (code: string, i: number) => providerEls(code)[i].querySelector('[data-test=ops-conc-provider-state]')!.getAttribute('title')
    expect(state('glm-5.3', 1)).toBe('最近一次对账没有用上这个来源：账号的模型映射没有把该模型指向 zai-org/GLM-5.3')
    // Nothing wrong with the account now, but the model has an error (dropped for a variant conflict, say):
    // the error alone, not "the next reconciliation takes it".
    click(toggle('deepseek-v4.1-flash-1017'))
    await waitFor(() => providers('deepseek-v4.1-flash-1017').length === 2)
    expect(state('deepseek-v4.1-flash-1017', 0)).toBe('最近一次发布的错误：upstream unavailable')
  })

  it('a source not applied: without a model error it waits for the next reconciliation; a reason on the account keeps the error after it', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      const s = mockServingSeed()
      const ds = s.models.find((m) => m.code === 'deepseek-v4.1-flash-1017')!
      Object.assign(ds.sources[0], { applied: false, unapplied_reason: '' })
      const glm = s.models.find((m) => m.code === 'glm-5.3')!
      Object.assign(glm.sources[1], { applied: false, unapplied_reason: 'not_in_mapping' })
      glm.last_publish_error = 'gatex catalog: glm-5.3 and GLM-5.3-thinking are variants of one model name, and their models are not both open'
      setMockServing(s)
    })
    await waitFor(() => level() === '按模型')
    const state = (code: string, i: number) => providerEls(code)[i].querySelector('[data-test=ops-conc-provider-state]')!.getAttribute('title')
    click(toggle('deepseek-v4.1-flash-1017'))
    await waitFor(() => providers('deepseek-v4.1-flash-1017').length === 2)
    expect(state('deepseek-v4.1-flash-1017', 0)).toBe('最近一次对账没有用上这个来源；账号现在看没有问题，下次对账后生效')
    click(toggle('glm-5.3'))
    await waitFor(() => providers('glm-5.3').length === 3)
    expect(state('glm-5.3', 1)).toBe(
      '最近一次对账没有用上这个来源：账号的模型映射没有把该模型指向 zai-org/GLM-5.3。最近一次发布的错误：gatex catalog: glm-5.3 and GLM-5.3-thinking are variants of one model name, and their models are not both open'
    )
  })

  it('a publication in progress is said on the model, and its new version\'s source carrying requests is told apart', async () => {
    // gpt-5's queued version adds azure-openai; the version that serves has siliconflow-pool alone.
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      const s = mockServingSeed()
      const gpt = s.models.find((m) => m.code === 'gpt-5')!
      gpt.sources.splice(1, 1)
      Object.assign(gpt, { pending_action: 'publish', pending_account_ids: [5, 6] })
      setMockServing(s)
    })
    await waitFor(() => level() === '按模型')
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/1 | 发布进行中')
    const tag = () => modelRow('gpt-5')!.querySelector('[data-test=ops-conc-pending]')!
    expect(tag().getAttribute('title')).toBe('新版本已排队等待对账；生效前仍按当前版本的来源服务，下面列的是当前版本的来源')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)
    expect(providers('gpt-5')[1]).toBe('azure-openai 新版本来源 本模型在途 1 账号并发 1 / 10 · 排队 1')
    expect(providerEls('gpt-5')[1].querySelector('[data-test=ops-conc-provider-state]')!.getAttribute('title')).toContain('此账号是排队中新版本的来源')

    // Its reconciliation failed: the tag says why.
    const s = mockServingSeed()
    const gpt = s.models.find((m) => m.code === 'gpt-5')!
    Object.assign(gpt, { pending_action: 'publish', pending_account_ids: [5, 6], last_publish_error: 'upstream unavailable' })
    setMockServing(s)
    click($('[data-test=ops-refresh]'))
    await waitFor(() => (tag().getAttribute('title') ?? '').includes('upstream unavailable'))
    expect(tag().getAttribute('title')).toBe('新版本已排队等待对账；生效前仍按当前版本的来源服务，下面列的是当前版本的来源。最近一次的错误：upstream unavailable')
  })

  it('a rate limit or an overload with under a second left (or no time from upstream) reads 限流 / 过载, never 0 秒', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', async () => {
      const av = await getOpsAvailability({ platform: 'openai', group_id: 41 })
      av.account['5'] = { ...av.account['5'], is_available: false, is_rate_limited: true, rate_limit_remaining_sec: 0.4 }
      av.account['6'] = { ...av.account['6'], overload_remaining_sec: undefined }
      av.account['12'] = { ...av.account['12'], is_available: false, is_rate_limited: true, rate_limit_remaining_sec: 1.2 }
      setMockFault({ method: 'GET', path: '/admin/ops/account-availability', body: { code: 0, message: 'success', data: av } })
      // The catalog first fails: the group's accounts are listed.
      fault('/gatex/admin/catalog/serving', 1)
    })
    await waitFor(() => level() === '按账号' && rows().length === 4)
    const row = (name: string) => rows().find((r) => r.startsWith(name)) ?? ''
    expect(row('siliconflow-pool')).toContain('限流')
    expect(row('siliconflow-pool')).not.toContain('秒')
    expect(row('azure-openai')).toContain('过载')
    expect(row('azure-openai')).not.toContain('秒')
    expect(row('deepseek-official')).toContain('限流 1 秒')

    // The same at the models' providers.
    click($('[data-test=ops-refresh]'))
    await waitFor(() => level() === '按模型')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)
    expect(providers('gpt-5')[0]).toBe('siliconflow-pool 硅基流动 限流 本模型在途 6 账号并发 8 / 20 · 排队 0 3 个模型共用')
    expect(providers('gpt-5')[1]).toBe('azure-openai Azure OpenAI 过载 本模型在途 1 账号并发 1 / 10 · 排队 1')
  })

  it('a source whose account is gone, one not in the group, one no longer a provider: each says so, none counts as available', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      const s = mockServingSeed()
      const gpt = s.models.find((m) => m.code === 'gpt-5')!
      // azure-openai no longer a provider (its provider record gone: no kind, no vendor).
      Object.assign(gpt.sources[1], { provider_kind: '', vendor_name: '' })
      const base = gpt.sources[0]
      gpt.sources.push(
        // openai-main is in OpenAI 标准 only.
        { ...base, account_id: 2, account_name: 'openai-main', vendor_name: 'OpenAI', upstream_model: 'gpt-5' },
        // A deleted account: no name.
        { ...base, account_id: 77, account_name: '', vendor_name: 'OpenAI', upstream_model: 'gpt-5' }
      )
      setMockServing(s)
    })
    await waitFor(() => level() === '按模型')
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/4')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 4)
    expect(providers('gpt-5')).toEqual([
      'siliconflow-pool 硅基流动 可用 本模型在途 6 账号并发 8 / 20 · 排队 0 3 个模型共用',
      'azure-openai 过载 40 秒 本模型在途 1 账号并发 1 / 10 · 排队 1',
      'openai-main OpenAI 不在此分组 本模型在途 0 账号并发 - / - · 排队 -',
      '#77 OpenAI 账号已删除 本模型在途 0 账号并发 - / - · 排队 -'
    ])
  })

  it('the public group moving to another group: the old one lists its accounts and is not asked again; the new one lists the models', async () => {
    await mount('/platform/ops?platform=openai&group_id=41')
    await waitFor(() => level() === '按模型' && codes().length === 4)
    const s = mockServingSeed()
    s.group_id = 2
    setMockServing(s)
    click($('[data-test=ops-refresh]'))
    await waitFor(() => level() === '按账号' && rows().length === 4)
    expect($('[data-test=ops-conc-models]')).toBeNull()
    // Known now not to be the public group: a refresh asks neither the catalog nor the in-flight requests.
    const before = { serving: servingReads().length, live: cardLive().length, conc: ops('concurrency').length }
    click($('[data-test=ops-refresh]'))
    await waitFor(() => ops('concurrency').length === before.conc + 1)
    await flushPromises()
    expect([servingReads().length, cardLive().length]).toEqual([before.serving, before.live])

    // The new public group lists the models (in flight: that group's requests).
    click(crumb('OpenAI'))
    await waitFor(() => level() === '按分组' && rows().length === 2)
    click(pick('OpenAI 标准'))
    await waitFor(() => level() === '按模型' && codes().length === 4)
    expect(cardLive().at(-1)!.params).toMatchObject({ group_id: 2 })
    expect(crumbs()).toEqual(['全部平台', '/ OpenAI', '/ OpenAI 标准'])
  })

  it('a slow catalog read of the group left behind never lands on the group switched to', async () => {
    await mount('/platform/ops?platform=openai')
    await waitFor(() => level() === '按分组' && rows().length === 2)
    // Into the public group with a slow catalog read, and on to OpenAI 标准 (the page's group filter) before it answers.
    setMockFault({ method: 'GET', path: '/gatex/admin/catalog/serving', delayMs: 300, times: 1 })
    click(pick('gatex-public'))
    await waitFor(() => servingReads().length === 1)
    click($('[data-test=ops-group] button'))
    await waitFor(() => $$('[role=option]').length > 0)
    click($$('[role=option]').find((o) => squash(o).includes('OpenAI 标准')))
    await waitFor(() => level() === '按账号' && rows().length === 1)
    expect(rows()[0]).toContain('openai-main')
    // Past the slow answer (it came back with the public group's four accounts): still OpenAI 标准's one account, no
    // models, no in-flight read for the public group.
    await new Promise((r) => setTimeout(r, 400))
    await flushPromises()
    expect(level()).toBe('按账号')
    expect(rows()).toHaveLength(1)
    expect(rows()[0]).toContain('openai-main')
    expect(crumbs()).toEqual(['全部平台', '/ OpenAI', '/ OpenAI 标准'])
    expect($('[data-test=ops-conc-models]')).toBeNull()
    expect(cardLive()).toHaveLength(0)

    // And the other way: a slow refresh of OpenAI 标准, and on to the public group before it answers.
    setMockFault({ method: 'GET', path: '/admin/ops/concurrency', delayMs: 300, times: 1 })
    click($('[data-test=ops-refresh]'))
    click(crumb('OpenAI'))
    await waitFor(() => level() === '按分组' && rows().length === 2)
    click(pick('gatex-public'))
    await waitFor(() => level() === '按模型' && codes().length === 4)
    await new Promise((r) => setTimeout(r, 400))
    await flushPromises()
    expect(level()).toBe('按模型')
    expect(crumbs()).toEqual(['全部平台', '/ OpenAI', '/ gatex-public'])
    expect(codes()).toHaveLength(4)
  })

  it('a disabled source that still carries the model\'s requests is shown with them, not dimmed', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      const s = mockServingSeed()
      s.models.find((m) => m.code === 'gpt-5')!.sources[1].enabled = false
      setMockServing(s)
    })
    await waitFor(() => level() === '按模型')
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/1')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)
    expect(providers('gpt-5')[1]).toBe('azure-openai Azure OpenAI 来源未启用 本模型在途 1 账号并发 1 / 10 · 排队 1')
    expect(providerEls('gpt-5')[1].classList.contains('opacity-60')).toBe(false)
  })

  it('the public group under another platform lists that platform\'s models; what waits for a slot is marked', async () => {
    await mount('/platform/ops?platform=anthropic&group_id=41')
    await waitFor(() => level() === '按模型')
    expect(codes()).toEqual(['claude-sonnet-4-5'])
    // The requests made through this group only: Bob's key is in Claude 标准, and his 6 requests of the same model on
    // the same two accounts (32 in flight in all) are not this group's.
    // The in-flight requests alone: the finished ones' latency is not shown here, so not read (latency=0).
    expect(cardLive().at(-1)!.params).toMatchObject({ group_id: 41, window_minutes: 1, latency: 0 })
    expect(liveDashboard('claude-sonnet-4-5', 1).totals.in_flight).toBe(32)
    expect(model('claude-sonnet-4-5')).toBe('claude-sonnet-4-5 | 在途 26 · 排队 3 | Provider 可用 1/2')
    expect(modelRow('claude-sonnet-4-5')!.querySelector('[data-test=ops-conc-model-live] .text-warning-700')).not.toBeNull()
    click(toggle('claude-sonnet-4-5'))
    await waitFor(() => providers('claude-sonnet-4-5').length === 2)
    expect(providers('claude-sonnet-4-5')).toEqual([
      'anthropic-main Anthropic 可用 本模型在途 14 账号并发 18 / 20 · 排队 2',
      'anthropic-backup Anthropic 限流 2 分钟 本模型在途 9 账号并发 13 / 16 · 排队 0'
    ])
  })

  it('an account the model\'s requests are on is listed only when upstream lists it in this group', async () => {
    // openai-main (only in OpenAI 标准) carrying gpt-5 requests of this group: not one of the group's accounts.
    const body = liveDashboard('', 1, Date.now(), 41)
    const gpt = body.models.find((m) => m.model === 'gpt-5')!
    gpt.accounts.push({ ...gpt.accounts[0], account_id: 2, name: 'openai-main', counts: { ...gpt.accounts[0].counts, in_flight: 2 } })
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/live', body: { code: 0, message: 'success', data: body } })
      const s = mockServingSeed()
      s.models.find((m) => m.code === 'gpt-5')!.sources.splice(1, 1)
      setMockServing(s)
    })
    await waitFor(() => level() === '按模型')
    click(toggle('gpt-5'))
    // azure-openai (in the group, not a source) is listed; openai-main is not.
    await waitFor(() => providers('gpt-5').length === 2)
    expect(providers('gpt-5').map((p) => p.split(' ')[0])).toEqual(['siliconflow-pool', 'azure-openai'])
  })

  it('a group that is not the public one lists its accounts; once known, it is not asked about again and nothing in flight is read', async () => {
    await mount('/platform/ops?platform=openai&group_id=2')
    await waitFor(() => level() === '按账号' && rows().length === 1)
    expect(rows()[0]).toContain('openai-main')
    expect(crumbs()).toEqual(['全部平台', '/ OpenAI', '/ OpenAI 标准'])
    expect(servingReads()).toHaveLength(1)
    expect(cardLive()).toHaveLength(0)
    const before = ops('concurrency').length
    click($('[data-test=ops-refresh]'))
    await waitFor(() => ops('concurrency').length === before + 1)
    await flushPromises()
    expect(servingReads()).toHaveLength(1)
    expect(cardLive()).toHaveLength(0)
    expect($('[data-test^=ops-conc-note-]')).toBeNull()
  })

  it('the breadcrumb goes back up: to the platform, to all platforms', async () => {
    await mount('/platform/ops?platform=openai&group_id=41')
    await waitFor(() => level() === '按模型')
    click(crumb('OpenAI'))
    await waitFor(() => level() === '按分组' && rows().length === 2)
    expect(page.router.currentRoute.value.query.group_id).toBeUndefined()
    expect(page.router.currentRoute.value.query.platform).toBe('openai')
    click(crumb('全部平台'))
    await waitFor(() => level() === '按平台' && rows().length === 2)
    expect(page.router.currentRoute.value.query.platform).toBeUndefined()
    expect($('[data-test=ops-conc-crumb]')).toBeNull()
  })

  it('another level never shows the old one under its name: the skeleton until its own reads are back', async () => {
    await mount('/platform/ops?platform=openai')
    await waitFor(() => level() === '按分组' && rows().length === 2)
    // Into the public group, its catalog read slow: no group rows meanwhile.
    setMockFault({ method: 'GET', path: '/gatex/admin/catalog/serving', delayMs: 400, times: 1 })
    click(pick('gatex-public'))
    await waitFor(() => !$('[data-test=ops-conc-rows]'))
    expect($('[data-test=ops-concurrency] .gx-skeleton')).not.toBeNull()
    expect($('[data-test=ops-conc-models]')).toBeNull()
    await waitFor(() => level() === '按模型' && codes().length === 4)
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)

    // Back up, the group read slow: no models (nor their providers) under the platform.
    setMockFault({ method: 'GET', path: '/admin/ops/concurrency', delayMs: 400, times: 1 })
    click(crumb('OpenAI'))
    await waitFor(() => !$('[data-test=ops-conc-models]'))
    expect($('[data-test=ops-concurrency] .gx-skeleton')).not.toBeNull()
    expect($('[data-test=ops-conc-rows]')).toBeNull()
    await waitFor(() => level() === '按分组' && rows().length === 2)

    // And down again: what was open was closed with its level.
    click(pick('gatex-public'))
    await waitFor(() => level() === '按模型' && codes().length === 4)
    expect(providerEls('gpt-5')).toHaveLength(0)
  })
})

describe('运维监控 并发 / 排队: one read failing does not take the card down', () => {
  it('the catalog: the group is listed by its accounts, and says why; the next refresh brings the models', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => fault('/gatex/admin/catalog/serving', 1))
    await waitFor(() => level() === '按账号' && rows().length === 4)
    expect(text('[data-test=ops-conc-note-catalog]')).toBe('模型目录读取失败，暂按账号列出。')
    expect($('[data-test=ops-conc-error]')).toBeNull()
    expect(cardLive()).toHaveLength(0)
    click($('[data-test=ops-refresh]'))
    await waitFor(() => level() === '按模型' && codes().length === 4)
    expect($('[data-test=ops-conc-note-catalog]')).toBeNull()
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/2')
  })

  it('the in-flight requests: the models and their accounts stay, their in-flight figures are missing (not 0)', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => fault('/gatex/admin/dashboard/live'))
    await waitFor(() => level() === '按模型' && !!$('[data-test=ops-conc-note-live]'))
    expect(text('[data-test=ops-conc-note-live]')).toBe('实时在途读取失败：在途和排队暂缺。')
    expect(model('gpt-5')).toBe('gpt-5 | 在途 - · 排队 - | Provider 可用 1/2')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)
    expect(providers('gpt-5')[0]).toBe('siliconflow-pool 硅基流动 可用 本模型在途 - 账号并发 8 / 20 · 排队 0 3 个模型共用')
  })

  it('upstream\'s concurrency: the models and what is in flight stay, the accounts\' figures and states are missing', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => fault('/admin/ops/concurrency', 1))
    await waitFor(() => level() === '按模型' && codes().length === 4)
    expect(text('[data-test=ops-conc-note-upstream]')).toBe('上游并发读取失败：账号的并发、排队和状态暂缺。')
    expect($('[data-test=ops-conc-error]')).toBeNull()
    expect($('[data-test=ops-stale-concurrency]')).toBeNull()
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 2 个')
    click(toggle('gpt-5'))
    await waitFor(() => providers('gpt-5').length === 2)
    expect(providers('gpt-5')[0]).toBe('siliconflow-pool 硅基流动 本模型在途 6 账号并发 - / - · 排队 - 3 个模型共用')
    expect(providerEls('gpt-5')[0].querySelector('[data-test=ops-conc-provider-state]')).toBeNull()
  })

  it('the in-flight answer of one instance only (Redis unreachable): said, and the hint does not claim every instance', async () => {
    await mount('/platform/ops?platform=openai&group_id=41')
    await waitFor(() => level() === '按模型' && model('gpt-5').includes('在途 7'))
    const hint = () => modelRow('gpt-5')!.querySelector('[data-test=ops-conc-model-live]')!.getAttribute('title')!
    expect(hint()).toContain('全部实例合计')
    expect($('[data-test=ops-conc-note-liveLocal]')).toBeNull()

    const local = { ...liveDashboard('', 1, Date.now(), 41), scope: 'local', instances: 1, warning: 'other instances unavailable: dial tcp: connection refused' }
    setMockFault({ method: 'GET', path: '/gatex/admin/dashboard/live', body: { code: 0, message: 'success', data: local } })
    click($('[data-test=ops-refresh]'))
    await waitFor(() => !!$('[data-test=ops-conc-note-liveLocal]'))
    expect(text('[data-test=ops-conc-note-liveLocal]')).toBe('读不到其他实例的在途：在途和排队仅本实例。')
    expect(hint()).toContain('仅本实例')
    expect(hint()).not.toContain('全部实例合计')
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/2')
  })

  it('a refresh that fails keeps the figures, and says from when they are', async () => {
    await mount('/platform/ops?platform=openai&group_id=41')
    await waitFor(() => level() === '按模型' && model('gpt-5').includes('在途 7'))
    fault('/gatex/admin/dashboard/live')
    fault('/gatex/admin/catalog/serving', 1)
    click($('[data-test=ops-refresh]'))
    await waitFor(() => !!$('[data-test=ops-conc-note-live]') && !!$('[data-test=ops-conc-note-catalog]'))
    expect(text('[data-test=ops-conc-note-live]')).toMatch(/^实时在途更新失败，显示的是 \d\d:\d\d 的数据$/)
    expect(text('[data-test=ops-conc-note-catalog]')).toMatch(/^模型目录更新失败，显示的是 \d\d:\d\d 的数据$/)
    expect(level()).toBe('按模型')
    expect(model('gpt-5')).toBe('gpt-5 | 在途 7 · 排队 0 | Provider 可用 1/2')
  })

  it('everything failing at a group: one error box with a retry', async () => {
    await mount('/platform/ops?platform=openai&group_id=41', () => {
      fault('/admin/ops/concurrency', 1)
      fault('/gatex/admin/catalog/serving', 1)
    })
    await waitFor(() => !!$('[data-test=ops-conc-error]'))
    click([...$('[data-test=ops-conc-error]')!.querySelectorAll('button')].find((b) => squash(b) === '重试'))
    await waitFor(() => level() === '按模型' && codes().length === 4)
  })
})

describe('GET /gatex/admin/catalog/serving: the mock answers what the handler does', () => {
  it('the keys TestCatalogServingOverHTTP pins', async () => {
    await mount('/platform/ops')
    const s = await getCatalogServing()
    const keys = (o: object) => Object.keys(o).sort()
    expect(keys(s)).toEqual(['group_id', 'models'])
    for (const m of s.models) {
      expect(keys(m)).toEqual(['code', 'display_name', 'id', 'last_publish_error', 'pending_account_ids', 'pending_action', 'platform', 'sources', 'status'])
      for (const x of m.sources) expect(keys(x)).toEqual(['account_id', 'account_name', 'applied', 'enabled', 'provider_kind', 'unapplied_reason', 'upstream_model', 'vendor_name'])
    }
    // By code, as the handler orders them.
    expect(s.models.map((m) => m.code)).toEqual([...s.models.map((m) => m.code)].sort())
  })
})
