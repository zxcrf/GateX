import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockFlags } from '@/api/mock/adminData'
import { setMockModelAliases, setMockPlaza } from '@/api/mock/platformData'
import ModelCatalogView from '../ModelCatalogView.vue'
import { $, $$, btn, captureRequests, click, mountView, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const rows = (group: number) => $$(`[data-test=catalog-group-${group}] tbody tr`).filter((r) => r.querySelector('td'))
const cells = (r: Element) => [...r.querySelectorAll('td')].map((c) => c.textContent!.replace(/\s+/g, ' ').trim())
const settled = () => !!$('[data-test^=catalog-group-]') || !!$('[data-test=catalog-disabled]') || !!$('[data-test=catalog-error]') || !!$('[data-test=catalog-empty]')

async function mount(email: string, setup?: () => void) {
  cap = captureRequests()
  const r = await mountView(ModelCatalogView, '/catalog', email, 0, '/catalog', async () => setup?.())
  await waitFor(settled)
  await flushPromises()
  return r
}

beforeEach(() => {
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('ModelCatalogView: the groups, their models and what a call costs', () => {
  it('one GET /model-plaza; prices are per million tokens at the group rate, next to the official price', async () => {
    await mount('bob@gatex.dev')
    expect(cap.where('GET', '/model-plaza')).toHaveLength(1)
    expect($('[data-test=catalog-count]')!.textContent).toBe('4 个模型，2 个分组')
    expect(cells(rows(1)[0])).toEqual(['claude-sonnet-4-5', '¥3', '¥15', '¥3.75', '¥0.3', '$3 / $15'])
    // rate 1.5: 1.25 -> 1.875, 10 -> 15, no cache-write price, 0.125 -> 0.1875; the official price is not multiplied
    const gpt = cells(rows(2)[0])
    expect(gpt.slice(1)).toEqual(['¥1.875', '¥15', '-', '¥0.1875', '$1.25 / $10'])
    expect($('[data-test=catalog-group-2] [data-test=group-rate]')!.textContent).toBe('倍率 ×1.5')
  })

  it('peak hours, time-of-day pricing and per-request billing are written out', async () => {
    await mount('bob@gatex.dev')
    expect($('[data-test=catalog-group-2] [data-test=group-peak]')!.textContent).toBe('高峰 09:00–18:00 ×2')
    expect($('[data-test=catalog-group-1] [data-test=group-peak]')).toBeNull()
    expect(rows(2)[0].querySelector('[data-test=model-note]')!.textContent).toBe('工作日 00:00–08:00（Asia/Shanghai）×0.5')
    // 0.04 per request at rate 1.5
    expect(rows(2)[1].querySelector('[data-test=model-note]')!.textContent).toBe('按次计费 ¥0.06 / 次')
    expect(cells(rows(2)[1]).slice(1)).toEqual(['-', '-', '-', '-', '-'])
  })

  it('models not billed by token: the image rate of the group when it is independent, per-tier prices, and the unit', async () => {
    const pricing = (billing_mode: string, per_request_price: number | null, intervals: Array<Record<string, unknown>> = []) => ({ billing_mode, input_price: 5e-6, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price, intervals })
    const tier = (max_tokens: number | null, per_request_price: number | null, tier_label = '') => ({ min_tokens: 0, max_tokens, tier_label, input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price })
    await mount('bob@gatex.dev', () =>
      setMockPlaza({
        description: '',
        groups: [
          {
            id: 7,
            name: '生图',
            description: '',
            platform: 'openai',
            subscription_type: 'standard',
            rate_multiplier: 1.5,
            peak_rate_enabled: false,
            peak_start: '',
            peak_end: '',
            peak_rate_multiplier: 1,
            is_exclusive: false,
            image_rate_independent: true,
            image_rate_multiplier: 1,
            models: [
              { name: 'img-flat', platform: 'openai', pricing: pricing('image', 0.04), official_pricing: null },
              { name: 'img-tiered', platform: 'openai', pricing: pricing('image', null, [tier(null, 0.02, '1K'), tier(null, 0.05, '2K')]), official_pricing: null },
              { name: 'req-flat', platform: 'openai', pricing: pricing('per_request', 0.04), official_pricing: null },
              { name: 'req-unpriced', platform: 'openai', pricing: pricing('per_request', null), official_pricing: null }
            ]
          }
        ]
      } as never)
    )
    const notes = (i: number) => [...rows(7)[i].querySelectorAll('[data-test=model-note]')].map((n) => n.textContent)
    // image, independent rate 1.0: 0.04 × 1.0 (the group rate 1.5 would give 0.06)
    expect(notes(0)).toEqual(['按张计费 ¥0.04 / 张', '生图独立倍率 ×1'])
    // tiers stand in for the missing base price
    expect(notes(1)).toEqual(['按张计费 1K ¥0.02 / 张', '按张计费 2K ¥0.05 / 张', '生图独立倍率 ×1'])
    // per request: the group rate, 0.04 × 1.5
    expect(notes(2)).toEqual(['按次计费 ¥0.06 / 次'])
    expect(notes(3)).toEqual(['按次计费 - / 次'])
    // no token price is shown for them, even when the channel carries one
    for (let i = 0; i < 4; i++) expect(cells(rows(7)[i]).slice(1, 5)).toEqual(['-', '-', '-', '-'])
  })

  it('the administrator\'s price note is shown as text nodes (bold kept, nothing as HTML)', async () => {
    await mount('bob@gatex.dev', () =>
      setMockPlaza({ description: '**以实际扣费为准** <img src=x onerror="window.__plaza=1">', groups: [] })
    )
    const note = $('[data-test=catalog-note]')!
    expect(note.querySelector('strong')!.textContent).toBe('以实际扣费为准')
    expect(note.querySelector('img')).toBeNull()
    expect(note.textContent).toContain('<img src=x onerror="window.__plaza=1">')
    expect((window as unknown as { __plaza?: number }).__plaza).toBeUndefined()
  })

  it('a group description with the catalog ownership marker (current or legacy wording) is not shown; a normal one is', async () => {
    const group = (id: number, description: string) => ({
      id,
      name: `g${id}`,
      description,
      platform: 'openai',
      subscription_type: 'standard',
      rate_multiplier: 1,
      peak_rate_enabled: false,
      peak_start: '',
      peak_end: '',
      peak_rate_multiplier: 1,
      is_exclusive: false,
      image_rate_independent: false,
      image_rate_multiplier: 1,
      models: [{ name: `m${id}`, platform: 'openai', pricing: { billing_mode: 'token', input_price: 1e-6, output_price: 2e-6, cache_write_price: null, cache_read_price: null, per_request_price: null, intervals: [] }, official_pricing: null }]
    })
    await mount('bob@gatex.dev', () =>
      setMockPlaza({
        description: '',
        groups: [
          group(11, 'GateX 模型目录的公共分组，由 GateX 发布对账维护，请勿手工修改。[gatex:public-gateway]'),
          group(12, 'GateX 模型目录的公共分组，由 GateX 发布对账维护，请勿手工修改。'),
          group(13, '适合日常对话的分组')
        ]
      } as never)
    )
    expect($('[data-test=catalog-group-11] [data-test=group-desc]')).toBeNull()
    expect($('[data-test=catalog-group-12] [data-test=group-desc]')).toBeNull()
    expect($('[data-test=catalog-group-13] [data-test=group-desc]')!.textContent).toBe('适合日常对话的分组')
  })

  it('searching filters the models on the page without another request; a group without a match is not shown', async () => {
    await mount('bob@gatex.dev')
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'HAIKU')
    await waitFor(() => !$('[data-test=catalog-group-2]'))
    expect(rows(1).map((r) => cells(r)[0])).toEqual(['claude-haiku-4-5'])
    expect($('[data-test=catalog-count]')!.textContent).toBe('1 个模型，1 个分组')
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'nothing-like-this')
    await waitFor(() => !!$('[data-test=catalog-no-match]'))
    expect($('[data-test=catalog-no-match]')!.textContent).toContain('没有名称包含“nothing-like-this”的模型')
    expect(cap.where('GET', '/model-plaza')).toHaveLength(1)
  })
})

describe('ModelCatalogView: aliases (兼容名称) in two layers', () => {
  const names = (group: number) => rows(group).map((r) => r.querySelector('td p')!.textContent)
  const aliasTags = (r: Element) => [...r.querySelectorAll('[data-test=model-aliases] .gx-tag')].map((x) => x.textContent)
  const toAliases = async () => {
    await pickOption('catalog-kind', '兼容')
    await waitFor(() => !!$('[data-test=alias-target]') || !!$('[data-test=catalog-alias-empty]') || !!$('[data-test=catalog-no-match]'))
  }

  it('标准 (the default): only standard models, each with its aliases under it, the case-only one included', async () => {
    await mount('bob@gatex.dev')
    expect(cap.where('GET', '/gatex/team/me/model-aliases')).toHaveLength(1)
    expect(names(2)).toEqual(['gpt-5', 'gpt-image-1'])
    expect(aliasTags(rows(2)[0])).toEqual(['GPT-5', 'gpt5-legacy'])
    expect(rows(2)[0].querySelector('[data-test=model-aliases]')!.textContent).toContain('兼容名称')
    expect(aliasTags(rows(2)[1])).toEqual([])
    expect(rows(1).every((r) => !r.querySelector('[data-test=model-aliases]'))).toBe(true)
    expect($('[data-test=catalog-count]')!.textContent).toBe('4 个模型，2 个分组')
    expect($$('[data-test=alias-target]')).toHaveLength(0)
  })

  it('兼容: the aliases, each with the model it calls and that model\'s price; groups without one are not shown', async () => {
    await mount('bob@gatex.dev')
    await toAliases()
    expect($('[data-test=catalog-group-1]')).toBeNull()
    expect(names(2)).toEqual(['GPT-5', 'gpt5-legacy'])
    for (const r of rows(2)) {
      expect(r.querySelector('[data-test=alias-target]')!.textContent).toBe('指向 gpt-5')
      // gpt-5's price at the group rate 1.5 and its official price, also for the case-only alias the plaza does not list
      expect(cells(r).slice(1)).toEqual(['¥1.875', '¥15', '-', '¥0.1875', '$1.25 / $10'])
      expect(r.querySelector('[data-test=model-note]')!.textContent).toBe('工作日 00:00–08:00（Asia/Shanghai）×0.5')
    }
    expect($('[data-test=catalog-count]')!.textContent).toBe('2 个兼容名称')
    expect(cap.where('GET', '/model-plaza')).toHaveLength(1)
    await pickOption('catalog-kind', '标准')
    await waitFor(() => !!$('[data-test=catalog-group-1]'))
    expect(names(2)).toEqual(['gpt-5', 'gpt-image-1'])
  })

  it('the keyword: 标准 finds a model by an alias; 兼容 finds an alias by its name or its model', async () => {
    await mount('bob@gatex.dev')
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'LEGACY')
    await waitFor(() => !$('[data-test=catalog-group-1]'))
    expect(names(2)).toEqual(['gpt-5'])
    await toAliases()
    expect(names(2)).toEqual(['gpt5-legacy'])
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'gpt-5')
    await waitFor(() => rows(2).length === 2)
    expect(names(2)).toEqual(['GPT-5', 'gpt5-legacy'])
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'haiku')
    await waitFor(() => !!$('[data-test=catalog-no-match]'))
  })

  it('an alias whose model the plaza does not list is left out; aliases are read on the public group only', async () => {
    await mount('bob@gatex.dev', () =>
      setMockModelAliases({
        group_id: 2,
        items: [
          { alias: 'gpt5-legacy', model: 'gpt-5' },
          { alias: 'Hidden-Old', model: 'not-listed' }
        ]
      })
    )
    expect(aliasTags(rows(2)[0])).toEqual(['gpt5-legacy'])
    await toAliases()
    expect(names(2)).toEqual(['gpt5-legacy'])
    expect(document.body.textContent).not.toContain('Hidden-Old')
    cleanup()
    cap.stop()
    // An alias name on another group is that group's model.
    await mount('bob@gatex.dev', () => setMockModelAliases({ group_id: 1, items: [{ alias: 'gpt5-legacy', model: 'gpt-5' }] }))
    expect(names(2)).toEqual(['gpt-5', 'gpt-image-1', 'gpt5-legacy'])
    expect($$('[data-test=model-aliases]')).toHaveLength(0)
  })

  it('the catalog subscription groups (one per plan) list the same models: folded into the public group, which says so; all are 模型目录', async () => {
    const model = (name: string) => ({ name, platform: 'openai', pricing: { billing_mode: 'token', input_price: 1e-6, output_price: 2e-6, cache_write_price: null, cache_read_price: null, per_request_price: null, intervals: [] }, official_pricing: null })
    const group = (id: number, name: string, subscription_type: string) => ({
      id,
      name,
      description: '',
      platform: 'composite',
      subscription_type,
      rate_multiplier: 1,
      peak_rate_enabled: false,
      peak_start: '',
      peak_end: '',
      peak_rate_multiplier: 1,
      is_exclusive: true,
      models: [model('deepseek-v4'), model('legacy-ds')]
    })
    const plaza = { description: '', groups: [group(41, 'gatex-public', 'standard'), group(42, 'gatex-public-sub', 'subscription')] } as never
    await mount('bob@gatex.dev', () => {
      setMockPlaza(plaza)
      setMockModelAliases({ group_id: 41, subscription_group_id: 42, items: [{ alias: 'legacy-ds', model: 'deepseek-v4' }] })
    })
    expect($$('[data-test^=catalog-group-]').map((g) => g.getAttribute('data-test'))).toEqual(['catalog-group-41'])
    expect($('[data-test=catalog-group-41] h2')!.textContent).toBe('模型目录')
    expect($('[data-test=group-subscription-too]')!.textContent).toBe('可用订阅额度')
    expect($('[data-test=group-subscription-too]')!.getAttribute('title')).toContain('订阅计费')
    expect($('[data-test=catalog-count]')!.textContent).toBe('1 个模型，1 个分组')
    expect(aliasTags(rows(41)[0])).toEqual(['legacy-ds'])
    cleanup()
    cap.stop()

    // The alias list unread: the two are told apart by name.
    await mount('bob@gatex.dev', () => {
      setMockPlaza(plaza)
      setMockFault({ method: 'GET', path: '/gatex/team/me/model-aliases', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    })
    expect($$('[data-test^=catalog-group-]').map((g) => g.getAttribute('data-test'))).toEqual(['catalog-group-41'])
    cleanup()
    cap.stop()

    // The subscription group alone (no public group to fold it into): shown, with its aliases.
    await mount('bob@gatex.dev', () => {
      setMockPlaza({ description: '', groups: [group(42, 'gatex-public-sub', 'subscription')] } as never)
      setMockModelAliases({ group_id: 41, subscription_group_id: 42, items: [{ alias: 'legacy-ds', model: 'deepseek-v4' }] })
    })
    expect($('[data-test=catalog-group-42] h2')!.textContent).toBe('模型目录')
    expect($('[data-test=group-subscription-too]')).toBeNull()
    expect(aliasTags(rows(42)[0])).toEqual(['legacy-ds'])
    cleanup()
    cap.stop()

    // One group per plan (Plus, Pro): all of them fold into the public group, by the ids the alias list gives…
    const tiers = { description: '', groups: [group(41, 'gatex-public', 'standard'), group(42, 'gatex-public-sub', 'subscription'), group(43, 'gatex-public-sub-2', 'subscription')] } as never
    await mount('bob@gatex.dev', () => {
      setMockPlaza(tiers)
      setMockModelAliases({ group_id: 41, subscription_group_id: 42, subscription_group_ids: [42, 43], items: [{ alias: 'legacy-ds', model: 'deepseek-v4' }] })
    })
    expect($$('[data-test^=catalog-group-]').map((g) => g.getAttribute('data-test'))).toEqual(['catalog-group-41'])
    expect($('[data-test=catalog-count]')!.textContent).toBe('1 个模型，1 个分组')
    cleanup()
    cap.stop()
    // …and by name when the alias list is unread
    await mount('bob@gatex.dev', () => {
      setMockPlaza(tiers)
      setMockFault({ method: 'GET', path: '/gatex/team/me/model-aliases', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    })
    expect($$('[data-test^=catalog-group-]').map((g) => g.getAttribute('data-test'))).toEqual(['catalog-group-41'])
  })

  it('no alias: 兼容 says so', async () => {
    await mount('bob@gatex.dev', () => setMockModelAliases({ group_id: 2, items: [] }))
    expect($('[data-test=catalog-alias-error]')).toBeNull()
    await toAliases()
    expect($('[data-test=catalog-alias-empty]')!.textContent).toContain('暂无兼容名称')
    expect($('[data-test=catalog-count]')!.textContent).toBe('0 个兼容名称')
    expect($('[data-test=catalog-alias-load-error]')).toBeNull()
  })

  it('an alias list that could not be read: 标准 lists the models as the plaza does under a notice, 兼容 shows the error; retry reads it', async () => {
    await mount('bob@gatex.dev', () => setMockFault({ method: 'GET', path: '/gatex/team/me/model-aliases', status: 503, body: { code: 503, message: 'x' }, times: 2 }))
    expect($('[data-test=catalog-error]')).toBeNull()
    expect(names(2)).toEqual(['gpt-5', 'gpt-image-1', 'gpt5-legacy'])
    expect($('[data-test=catalog-alias-error]')!.textContent).toContain('兼容名称加载失败')
    // 兼容: not an empty list.
    await pickOption('catalog-kind', '兼容')
    await waitFor(() => !!$('[data-test=catalog-alias-load-error]'))
    expect($('[data-test=catalog-alias-load-error]')!.textContent).toContain('兼容名称加载失败')
    expect($('[data-test=catalog-alias-empty]')).toBeNull()
    expect($('[data-test=catalog-count]')).toBeNull()
    expect($('[data-test=catalog-alias-error]')).toBeNull()
    expect($$('[data-test^=catalog-group-]')).toHaveLength(0)
    // The retry fails again (the second fault), then reads the list.
    click(btn('重试'))
    await waitFor(() => cap.where('GET', '/gatex/team/me/model-aliases').length === 2 && !!$('[data-test=catalog-alias-load-error]'))
    click(btn('重试'))
    await waitFor(() => rows(2).length === 2)
    expect(names(2)).toEqual(['GPT-5', 'gpt5-legacy'])
    expect($('[data-test=catalog-alias-load-error]')).toBeNull()
    expect(cap.where('GET', '/gatex/team/me/model-aliases')).toHaveLength(3)
    await pickOption('catalog-kind', '标准')
    await waitFor(() => !!$('[data-test=catalog-group-1]'))
    expect($('[data-test=catalog-alias-error]')).toBeNull()
    expect(names(2)).toEqual(['gpt-5', 'gpt-image-1'])
  })

  it('the notice\'s retry in 标准 reads the alias list again', async () => {
    await mount('bob@gatex.dev', () => setMockFault({ method: 'GET', path: '/gatex/team/me/model-aliases', status: 503, body: { code: 503, message: 'x' }, times: 1 }))
    expect($('[data-test=catalog-alias-error]')).not.toBeNull()
    click($('[data-test=catalog-alias-error] button')!)
    await waitFor(() => !$('[data-test=catalog-alias-error]'))
    expect(names(2)).toEqual(['gpt-5', 'gpt-image-1'])
    expect(aliasTags(rows(2)[0])).toEqual(['GPT-5', 'gpt5-legacy'])
  })
})

describe('ModelCatalogView: by role', () => {
  it('no role gets a link into the console', async () => {
    await mount('admin@gatex.dev')
    expect($$('[data-test=catalog-console-link]')).toHaveLength(0)
    expect($$('a[href^="/console"]')).toHaveLength(0)
    for (const email of ['alice@gatex.dev', 'bob@gatex.dev']) {
      cleanup()
      cap.stop()
      await mount(email)
      expect(rows(1).length).toBe(2)
      expect($$('a[href^="/console/"]')).toHaveLength(0)
    }
  })
})

describe('ModelCatalogView: the model plaza is switched off', () => {
  it('the platform administrator is told where to turn it on (系统设置)', async () => {
    await mount('admin@gatex.dev', () => setMockFlags({ model_plaza_enabled: false }))
    const box = $('[data-test=catalog-disabled]')!
    expect(box.textContent).toContain('模型目录未开启')
    expect(box.textContent).toContain('系统设置')
    expect(box.textContent).not.toContain('控制台')
    expect($('[data-test=catalog-settings-link]')!.getAttribute('href')).toBe('/platform/settings')
    expect($('[data-test=catalog-search]')).toBeNull()
    // the endpoint would only answer 404: it is not asked
    expect(cap.where('GET', '/model-plaza')).toHaveLength(0)
    expect(cap.where('GET', '/settings/public')).toHaveLength(1)
  })

  it('a member and a team administrator are told to ask an administrator, with no link', async () => {
    for (const email of ['bob@gatex.dev', 'alice@gatex.dev']) {
      await mount(email, () => setMockFlags({ model_plaza_enabled: false }))
      expect($('[data-test=catalog-disabled]')!.textContent).toContain('请联系平台管理员开启。')
      expect($('[data-test=catalog-settings-link]')).toBeNull()
      expect($$('a[href^="/console/"]')).toHaveLength(0)
      cleanup()
      cap.stop()
    }
  })

  it('the endpoint\'s own 404 counts as off even when the settings said on', async () => {
    await mount('bob@gatex.dev', () => setMockFault({ method: 'GET', path: '/model-plaza', status: 404, body: { code: 404, message: 'Model plaza is not enabled' } }))
    expect($('[data-test=catalog-disabled]')).not.toBeNull()
    expect($('[data-test=catalog-error]')).toBeNull()
  })

  it('settings that could not be read do not hide the list: the endpoint is asked and answers', async () => {
    await mount('bob@gatex.dev', () => setMockFault({ method: 'GET', path: '/settings/public', status: 500, body: { code: 500, message: 'x' }, times: 1 }))
    expect(cap.where('GET', '/model-plaza')).toHaveLength(1)
    expect(rows(1)).toHaveLength(2)
  })
})

describe('ModelCatalogView: empty and failed', () => {
  it('no group at all: the member is told to ask for a grant; the administrator is not sent to the console', async () => {
    await mount('bob@gatex.dev', () => setMockPlaza({ description: '', groups: [] }))
    expect($('[data-test=catalog-empty]')!.textContent).toContain('你所在的团队还没有可用分组')
    cleanup()
    cap.stop()
    await mount('admin@gatex.dev', () => setMockPlaza({ description: '', groups: [] }))
    expect($('[data-test=catalog-empty]')!.textContent).toContain('还没有可展示的分组。')
    expect($('[data-test=catalog-empty]')!.textContent).not.toContain('控制台')
  })

  it('a failed read shows the error with a retry that loads the list', async () => {
    await mount('bob@gatex.dev', () => setMockFault({ method: 'GET', path: '/model-plaza', status: 500, body: { code: 500, message: 'boom' }, times: 1 }))
    expect($('[data-test=catalog-error]')).not.toBeNull()
    expect($('[data-test^=catalog-group-]')).toBeNull()
    click(btn('重试'))
    await waitFor(() => rows(1).length === 2)
    expect(cap.where('GET', '/model-plaza')).toHaveLength(2)
  })
})
