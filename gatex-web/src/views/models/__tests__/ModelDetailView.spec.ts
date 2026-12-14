import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { RouterView, createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockOwnCatalog } from '@/api/mock/platformData'
import ModelDetailView from '../ModelDetailView.vue'
import { $, $$, captureRequests, click, loginAs, pickSegment, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const settled = () => !!$('[data-test=model-detail-body]') || !!$('[data-test=model-detail-not-found]') || !!$('[data-test=model-detail-error]')

async function mount(url: string, setup?: () => void) {
  const { pinia } = await loginAs('bob@gatex.dev', 0)
  setup?.()
  cap = captureRequests()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/catalog', name: 'model-catalog', component: { template: '<div data-test="stub-catalog"/>' } },
      { path: '/catalog/:code(.+)', name: 'model-detail', component: ModelDetailView },
      { path: '/playground', name: 'model-playground', component: { template: '<div data-test="stub-playground"/>' } },
      { path: '/keys', component: { template: '<div data-test="stub-keys"/>' } }
    ]
  })
  await router.push(url)
  await router.isReady()
  mountReal(RouterView, { global: { plugins: [router, pinia] } })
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

describe('ModelDetailView: dedicated model detail & integration page', () => {
  it('renders hero, 5 KPI spec cards, pricing table, endpoint list, masked key call examples, and sibling models', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async (s: string) => void copied.push(s)) }
    })

    await mount('/catalog/qwen3-0-6b')

    expect($('[data-test=detail-back-link]')!.getAttribute('href')).toBe('/catalog')
    expect($('[data-test=detail-title]')!.textContent!.trim()).toBe('Qwen3 0.6B')
    expect($('[data-test=model-detail-code-id]')!.textContent).toBe('qwen3-0-6b')
    expect($('[data-test=model-detail-aliases]')!.textContent).toContain('qwen-small')
    expect($('[data-test=detail-playground-btn]')!.getAttribute('href')).toBe('/playground?model=qwen3-0-6b')
    expect($('[data-test=model-detail-keys-link]')!.getAttribute('href')).toBe('/keys')

    // 5 KPI cards
    expect($('[data-test=model-detail-kpis]')!.children).toHaveLength(5)
    expect($('[data-test=model-detail-kpis]')!.textContent).toContain('32K')

    // Pricing table (0 rendered as 免费)
    const pricingText = $('[data-test=model-detail-pricing]')!.textContent!
    expect(pricingText).toContain('¥0.1')
    expect(pricingText).toContain('¥0.4')
    expect(pricingText).toContain('免费')

    // Endpoint list
    const endpointsText = $('[data-test=model-detail-endpoints]')!.textContent!
    expect(endpointsText).toContain('/v1/chat/completions')
    expect(endpointsText).toContain('支持')
    expect(endpointsText).toContain('/v1/embeddings')
    expect(endpointsText).toContain('不支持')

    // Switch call example language + pick API key (DOM masked, clipboard plaintext)
    await pickSegment('model-detail-lang', 'Python')
    await waitFor(() => $('[data-test=model-detail-code]')!.textContent!.includes('from openai import OpenAI'))
    await pickSegment('model-detail-lang', 'Node.js')
    await waitFor(() => $('[data-test=model-detail-code]')!.textContent!.includes('await fetch('))
    await pickSegment('model-detail-lang', 'cURL')

    click($('#model-detail-key-select'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.includes('生产环境 1')))
    click($$('[role=option]').find((o) => o.textContent!.includes('生产环境 1')))
    await waitFor(() => $('[data-test=model-detail-base-url-hint]')!.textContent!.includes('生产环境 1'))

    const renderedCode = $('[data-test=model-detail-code]')!.textContent!
    expect(renderedCode).toContain('sk-…')
    expect(renderedCode).not.toMatch(/sk-[a-z0-9]{20}/)
    expect(document.body.textContent).not.toMatch(/sk-[a-z0-9]{20}/)

    click($('[data-test=model-detail-copy-code]')!)
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toMatch(/Authorization: Bearer sk-[a-z0-9]{20,}/)

    // Same-vendor siblings (通义千问 embedding & reranker)
    const siblings = $('[data-test=model-detail-siblings]')!
    expect(siblings.textContent).toContain('qwen3-embedding-8b')
    expect(siblings.textContent).toContain('qwen3-reranker-8b')
  })

  it('shows time-pricing alert for Claude and disables online playground for unavailable models', async () => {
    await mount('/catalog/claude-sonnet-4-5')
    expect($('[data-test=model-detail-time-pricing]')!.textContent).toContain('09:00–18:00')
    expect($('[data-test=model-detail-endpoints]')!.textContent).toContain('/v1/messages')
    cleanup()
    cap.stop()

    await mount('/catalog/gpt-image-1')
    const pgBtn = $('[data-test=detail-playground-btn]') as HTMLButtonElement
    expect(pgBtn.tagName).toBe('BUTTON')
    expect(pgBtn.disabled).toBe(true)
  })

  it('supports slash-containing model codes, prompts when user has no active keys, and renders not-found state', async () => {
    await mount('/catalog/google/gemini-2.5-pro', () =>
      setMockOwnCatalog({
        rate_multiplier: 1,
        items: [
          {
            id: 99,
            code: 'google/gemini-2.5-pro',
            platform: 'openai',
            access: 'all',
            display_name: 'Gemini 2.5 Pro',
            vendor: 'Google',
            model_type: 'chat',
            context_window: 1000000,
            description: 'Long context',
            billing_mode: 'token',
            prices: { input_price: 1.25e-6, output_price: 10e-6 },
            aliases: [],
            available: true,
            rate_multiplier: 1
          }
        ]
      })
    )
    expect($('[data-test=model-detail-code-id]')!.textContent).toBe('google/gemini-2.5-pro')
    cleanup()
    cap.stop()

    await mount('/catalog/qwen3-0-6b', () =>
      setMockFault({
        method: 'GET',
        path: '/keys',
        status: 200,
        body: { code: 0, message: 'success', data: { items: [], total: 0, page: 1, page_size: 50, pages: 1 } },
        times: 1
      })
    )
    await waitFor(() => !!$('[data-test=model-detail-key-empty]'))
    expect($('[data-test=model-detail-create-key-link]')!.getAttribute('href')).toBe('/keys')
    cleanup()
    cap.stop()

    await mount('/catalog/does-not-exist')
    expect($('[data-test=model-detail-not-found]')!.textContent).toContain('未找到该模型')
  })
})
