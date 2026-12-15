import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockFlags } from '@/api/mock/adminData'
import { setMockOwnCatalog } from '@/api/mock/platformData'
import ModelCatalogView from '../ModelCatalogView.vue'
import { $, $$, btn, captureRequests, click, loginAs, pickOption, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const settled = () => !!$('[data-test=catalog-grid]') || !!$('[data-test=catalog-empty]') || !!$('[data-test=catalog-error]')
const card = (code: string) => $(`[data-test="catalog-card-${code}"]`)!
const cardCodes = () => $$('[data-test^="catalog-card-"]').map((el) => el.getAttribute('data-test')!.replace('catalog-card-', ''))

const EXPECTED_ORDER = ['qwen3-0-6b', 'claude-sonnet-4-5', 'gpt-image-1', 'qwen3-embedding-8b', 'qwen3-reranker-8b']

async function mount(email: string, setup?: () => void) {
  const { pinia } = await loginAs(email, 0)
  setup?.()
  cap = captureRequests()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/catalog', name: 'model-catalog', component: ModelCatalogView },
      { path: '/catalog/:code(.+)', name: 'model-detail', component: { template: '<div data-test="stub-detail"/>' } },
      { path: '/playground', name: 'model-playground', component: { template: '<div data-test="stub-playground"/>' } },
      { path: '/keys', component: { template: '<div data-test="stub-keys"/>' } }
    ]
  })
  await router.push('/catalog')
  await router.isReady()
  mountReal(ModelCatalogView, { global: { plugins: [router, pinia] } })
  await waitFor(settled)
  await flushPromises()
  return { router }
}

beforeEach(() => {
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  expect(con.leaked()).toBe(false)
  con.restore()
  cleanup()
})

describe('ModelCatalogView: flat 3-col cards & cards/comparison-table view switcher', () => {
  it('loads GET /gatex/team/me/catalog without calling /model-plaza, omits anchor buttons and vendor groups, and renders flat card grid by default', async () => {
    await mount('bob@gatex.dev', () => setMockFlags({ model_plaza_enabled: false }))
    expect(cap.where('GET', '/gatex/team/me/catalog')).toHaveLength(1)
    expect(cap.where('GET', '/model-plaza')).toHaveLength(0)

    expect($('[data-test=anchor-list]')).toBeNull()
    expect($('[data-test=anchor-compare]')).toBeNull()
    expect($$('[data-test=vendor-group]')).toHaveLength(0)

    expect(cardCodes()).toEqual(EXPECTED_ORDER)
    expect($('[data-test=catalog-compare-table]')).toBeNull()
    expect($('[data-test=catalog-count]')!.textContent!.trim()).toBe('共 5 个可调用模型 · 4 可用')
    expect($('[data-test=catalog-keys-link]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=catalog-playground-link]')!.getAttribute('href')).toBe('/playground')
  })

  it('renders refined cards with vendor badge, specs, calm pricing surface, and modality-aware action buttons', async () => {
    await mount('bob@gatex.dev')

    const qwen = card('qwen3-0-6b')
    expect(qwen.querySelector('[data-test=card-vendor-badge]')!.textContent!.trim()).toBe('通')
    expect(qwen.querySelector('[data-test=card-title]')!.textContent!.trim()).toBe('Qwen3 0.6B')
    expect(qwen.querySelector('[data-test=card-code]')!.textContent).toContain('qwen3-0-6b')
    expect(qwen.querySelector('[data-test=card-meta]')!.textContent).toContain('通义千问')
    expect(qwen.querySelector('[data-test=card-meta]')!.textContent).toContain('32K 上下文')
    expect(qwen.querySelector('[data-test=card-meta]')!.textContent).toContain('对话')
    expect(qwen.querySelector('[data-test=card-aliases]')!.textContent).toContain('qwen-small')

    const qwenPricing = qwen.querySelector('[data-test=card-pricing]')!.textContent!
    expect(qwenPricing).toContain('¥0.1')
    expect(qwenPricing).toContain('¥0.4')
    expect(qwenPricing).toContain('¥0.002')
    expect(qwenPricing).toContain('免费')
    expect(qwen.querySelector('[data-test=card-status]')!.textContent).toContain('可用')
    expect(qwen.querySelector('[data-test=card-access]')).toBeNull()
    expect(qwen.querySelector('[data-test=card-detail-btn]')!.getAttribute('href')).toBe('/catalog/qwen3-0-6b')
    expect(qwen.querySelector('[data-test=card-try-btn]')!.textContent!.trim()).toBe('在线体验')
    expect(qwen.querySelector('[data-test=card-try-btn]')!.getAttribute('href')).toBe('/playground?model=qwen3-0-6b')

    const claude = card('claude-sonnet-4-5')
    expect(claude.querySelector('[data-test=card-peak]')!.textContent!.trim()).toBe('峰谷 ×2')
    expect(claude.querySelector('[data-test=card-access]')!.textContent!.trim()).toBe('已授权')

    const img = card('gpt-image-1')
    expect(img.querySelector('[data-test=card-pricing]')!.textContent).toContain('¥0.04')
    expect(img.querySelector('[data-test=card-pricing]')!.textContent).toContain('/ 张')
    expect(img.querySelector('[data-test=card-status]')!.textContent).toContain('暂不可用')
    const imgTryBtn = img.querySelector('[data-test=card-try-btn]') as HTMLButtonElement
    expect(imgTryBtn.tagName).toBe('BUTTON')
    expect(imgTryBtn.disabled).toBe(true)

    const emb = card('qwen3-embedding-8b')
    expect(emb.querySelector('[data-test=card-try-btn]')!.textContent!.trim()).toBe('向量体验')

    const rerank = card('qwen3-reranker-8b')
    expect(rerank.querySelector('[data-test=card-pricing]')!.textContent).toContain('¥0.002')
    expect(rerank.querySelector('[data-test=card-pricing]')!.textContent).toContain('/ 次')
    expect(rerank.querySelector('[data-test=card-try-btn]')!.textContent!.trim()).toBe('重排体验')
  })

  it('switches cleanly between 卡片 and 比价表 views', async () => {
    await mount('bob@gatex.dev')

    expect($('[data-test=view-switch-cards]')!.getAttribute('aria-pressed')).toBe('true')
    expect($('[data-test=view-switch-table]')!.getAttribute('aria-pressed')).toBe('false')
    expect($('[data-test=catalog-grid]')).not.toBeNull()
    expect($('[data-test=catalog-compare-table]')).toBeNull()

    click($('[data-test=view-switch-table]')!)
    await waitFor(() => !!$('[data-test=catalog-compare-table]'))

    expect($('[data-test=catalog-grid]')).toBeNull()
    expect($('[data-test=view-switch-table]')!.getAttribute('aria-pressed')).toBe('true')
    const compareRows = $$('[data-test=catalog-compare-table] tbody tr')
    expect(compareRows).toHaveLength(5)
    expect($('[data-test=compare-row-qwen3-0-6b] a[href="/playground?model=qwen3-0-6b"]')).not.toBeNull()
    expect($('[data-test=compare-row-gpt-image-1]')!.textContent).toContain('暂不可用')

    click($('[data-test=view-switch-cards]')!)
    await waitFor(() => !!$('[data-test=catalog-grid]'))
    expect($('[data-test=catalog-compare-table]')).toBeNull()
  })

  it('filters by category tabs, search keyword (including aliases), status, and vendor locally, and resets cleanly', async () => {
    await mount('bob@gatex.dev')

    click($('[data-test=catalog-type-image]')!)
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['gpt-image-1'])
    expect($('[data-test=catalog-count]')!.textContent!.trim()).toBe('显示 1 / 5 个模型')

    click($('[data-test=catalog-type-all]')!)
    await waitFor(() => cardCodes().length === 5)

    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'qwen-small')
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['qwen3-0-6b'])

    setInput($('[data-test=catalog-search] input') as HTMLInputElement, '')
    await waitFor(() => cardCodes().length === 5)
    await pickOption('catalog-filter-vendor', 'Anthropic')
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['claude-sonnet-4-5'])

    await pickOption('catalog-filter-status', '暂不可用')
    await waitFor(() => !!$('[data-test=catalog-no-match]'))
    click($('[data-test=catalog-reset-btn]')!)
    await waitFor(() => cardCodes().length === 5)

    expect(cap.where('GET', '/gatex/team/me/catalog')).toHaveLength(1)
  })

  it('navigates to /catalog/:code when clicking a model card, while copy button stays local', async () => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async () => undefined) }
    })
    const { router } = await mount('bob@gatex.dev')

    click(card('qwen3-0-6b').querySelector('[data-test=copy-button]')!)
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/catalog')

    click(card('qwen3-0-6b'))
    await waitFor(() => router.currentRoute.value.path === '/catalog/qwen3-0-6b')
  })

  it('handles empty state, catalog error retry, and ignores /settings/public failure', async () => {
    await mount('bob@gatex.dev', () => setMockOwnCatalog({ items: [], rate_multiplier: 1 }))
    expect($('[data-test=catalog-empty]')!.textContent).toContain('暂无可调用模型')
    cleanup()
    cap.stop()

    await mount('bob@gatex.dev', () =>
      setMockFault({ method: 'GET', path: '/gatex/team/me/catalog', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    )
    expect($('[data-test=catalog-error]')).not.toBeNull()
    click(btn('重试'))
    await waitFor(() => cardCodes().length === 5)
    expect(cap.where('GET', '/gatex/team/me/catalog')).toHaveLength(2)
    cleanup()
    cap.stop()

    await mount('bob@gatex.dev', () =>
      setMockFault({ method: 'GET', path: '/settings/public', status: 500, body: { code: 500, message: 'down' }, times: 1 })
    )
    expect(cardCodes()).toEqual(EXPECTED_ORDER)
  })
})
