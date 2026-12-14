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

describe('ModelCatalogView v2: vendor-grouped cards & in-page comparison table', () => {
  it('loads GET /gatex/team/me/catalog even when model_plaza_enabled is false, without calling /model-plaza', async () => {
    await mount('bob@gatex.dev', () => setMockFlags({ model_plaza_enabled: false }))
    expect(cap.where('GET', '/gatex/team/me/catalog')).toHaveLength(1)
    expect(cap.where('GET', '/model-plaza')).toHaveLength(0)

    const groups = $$('[data-test=vendor-group]')
    expect(groups.length).toBe(3)
    expect(groups[0].textContent).toContain('通义千问')
    expect(groups[0].textContent).toContain('3 个模型')
    expect(cardCodes()).toEqual(['qwen3-0-6b', 'qwen3-embedding-8b', 'qwen3-reranker-8b', 'claude-sonnet-4-5', 'gpt-image-1'])
    expect($('[data-test=catalog-count]')!.textContent!.trim()).toBe('共 5 个可调用模型 · 4 可用')
    expect($('[data-test=catalog-keys-link]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=catalog-playground-link]')!.getAttribute('href')).toBe('/playground')
  })

  it('renders model metadata, token prices (0 as 免费), peak multiplier badge, per-image/per-request price, aliases, and availability', async () => {
    await mount('bob@gatex.dev')

    const qwen = card('qwen3-0-6b')
    expect(qwen.querySelector('[data-test=card-title]')!.textContent!.trim()).toBe('Qwen3 0.6B')
    expect(qwen.querySelector('[data-test=card-code]')!.textContent).toContain('qwen3-0-6b')
    expect(qwen.querySelector('[data-test=card-aliases]')!.textContent).toContain('qwen-small')
    expect(qwen.querySelector('[data-test=card-meta]')!.textContent).toContain('32K')
    expect(qwen.querySelector('[data-test=card-meta]')!.textContent).toContain('对话')
    const qwenPricing = qwen.querySelector('[data-test=card-pricing]')!.textContent!
    expect(qwenPricing).toContain('¥0.1')
    expect(qwenPricing).toContain('¥0.4')
    expect(qwenPricing).toContain('¥0.002')
    expect(qwenPricing).toContain('免费')
    expect(qwen.querySelector('[data-test=card-status]')!.textContent).toContain('可用')
    expect(qwen.querySelector('[data-test=card-access]')).toBeNull()

    const claude = card('claude-sonnet-4-5')
    expect(claude.querySelector('[data-test=card-peak]')!.textContent!.trim()).toBe('峰谷 ×2')
    expect(claude.querySelector('[data-test=card-access]')!.textContent!.trim()).toBe('已授权')

    const img = card('gpt-image-1')
    expect(img.querySelector('[data-test=card-pricing]')!.textContent).toContain('¥0.04')
    expect(img.querySelector('[data-test=card-pricing]')!.textContent).toContain('/ 张')
    expect(img.querySelector('[data-test=card-status]')!.textContent).toContain('暂不可用')

    const rerank = card('qwen3-reranker-8b')
    expect(rerank.querySelector('[data-test=card-pricing]')!.textContent).toContain('¥0.002')
    expect(rerank.querySelector('[data-test=card-pricing]')!.textContent).toContain('/ 次')

    // In-page comparison table lists all filtered models and links
    const compareRows = $$('[data-test=catalog-compare-table] tbody tr')
    expect(compareRows).toHaveLength(5)
    expect($('[data-test=compare-row-qwen3-0-6b] a[href="/playground?model=qwen3-0-6b"]')).not.toBeNull()
    expect($('[data-test=compare-row-gpt-image-1]')!.textContent).toContain('暂不可用')
  })

  it('filters by type pills, search keyword (including aliases), status, and vendor locally, and resets cleanly', async () => {
    await mount('bob@gatex.dev')

    // Type pill filter
    click($('[data-test=catalog-type-image]')!)
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['gpt-image-1'])
    expect($('[data-test=catalog-count]')!.textContent!.trim()).toBe('显示 1 / 5 个模型')

    click($('[data-test=catalog-type-all]')!)
    await waitFor(() => cardCodes().length === 5)

    // Search by alias
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'qwen-small')
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['qwen3-0-6b'])

    // Clear search and filter by vendor + status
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
    expect(cardCodes()).toEqual(['qwen3-0-6b', 'qwen3-embedding-8b', 'qwen3-reranker-8b', 'claude-sonnet-4-5', 'gpt-image-1'])
  })
})
