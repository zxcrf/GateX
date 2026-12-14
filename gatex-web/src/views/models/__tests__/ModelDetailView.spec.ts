import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { RouterView, createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { setMockOwnCatalog } from '@/api/mock/platformData'
import ModelDetailView from '../ModelDetailView.vue'
import { $, captureRequests, click, loginAs, pickSegment, spyConsole, waitFor } from '../../team/__tests__/helpers'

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

describe('ModelDetailView: refined model detail & placeholder-key integration page', () => {
  it('renders hero, 5 spec tiles, 4-cell pricing tray, endpoint list, placeholder call examples without key selector, and sibling models', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async (s: string) => void copied.push(s)) }
    })

    await mount('/catalog/qwen3-0-6b')

    expect($('[data-test=detail-back-link]')!.getAttribute('href')).toBe('/catalog')
    expect($('[data-test=detail-vendor-badge]')!.textContent!.trim()).toBe('通')
    expect($('[data-test=detail-title]')!.textContent!.trim()).toBe('Qwen3 0.6B')
    expect($('[data-test=model-detail-code-id]')!.textContent).toBe('qwen3-0-6b')
    expect($('[data-test=model-detail-aliases]')!.textContent).toContain('qwen-small')
    expect($('[data-test=detail-playground-btn]')!.getAttribute('href')).toBe('/playground?model=qwen3-0-6b')
    expect($('[data-test=model-detail-keys-link]')!.getAttribute('href')).toBe('/keys')

    // No API key selector on model detail page & no /keys API fetch
    expect($('[data-test=model-detail-key-select]')).toBeNull()
    expect($('#model-detail-key-select')).toBeNull()
    expect($('[data-test=model-detail-key-empty]')).toBeNull()
    expect(cap.where('GET', '/keys')).toHaveLength(0)

    // 5 spec tiles
    expect($('[data-test=model-detail-kpis]')!.children).toHaveLength(5)
    expect($('[data-test=model-detail-kpis]')!.textContent).toContain('32K')

    // 4-cell pricing tray (0 rendered as 免费 + ¥0)
    const pricingText = $('[data-test=model-detail-pricing]')!.textContent!
    expect(pricingText).toContain('¥0.1')
    expect(pricingText).toContain('¥0.4')
    expect(pricingText).toContain('¥0.002')
    expect(pricingText).toContain('免费')

    // Endpoint list
    const endpointsText = $('[data-test=model-detail-endpoints]')!.textContent!
    expect(endpointsText).toContain('/v1/chat/completions')
    expect(endpointsText).toContain('支持')
    expect(endpointsText).toContain('/v1/embeddings')
    expect(endpointsText).toContain('不支持')

    // Switch call example language; snippet & clipboard always use YOUR_API_KEY
    await pickSegment('model-detail-lang', 'Python')
    await waitFor(() => $('[data-test=model-detail-code]')!.textContent!.includes('from openai import OpenAI'))
    expect($('[data-test=model-detail-code]')!.textContent).toContain('api_key="YOUR_API_KEY"')

    await pickSegment('model-detail-lang', 'Node.js')
    await waitFor(() => $('[data-test=model-detail-code]')!.textContent!.includes('await fetch('))
    expect($('[data-test=model-detail-code]')!.textContent).toContain('Authorization: "Bearer YOUR_API_KEY"')

    await pickSegment('model-detail-lang', 'cURL')
    await waitFor(() => $('[data-test=model-detail-code]')!.textContent!.includes('curl -X POST'))
    expect($('[data-test=model-detail-code]')!.textContent).toContain('Authorization: Bearer YOUR_API_KEY')
    expect($('[data-test=model-detail-base-url-hint]')!.textContent).toContain('YOUR_API_KEY')

    click($('[data-test=model-detail-copy-code]')!)
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toContain('Authorization: Bearer YOUR_API_KEY')

    click($('[data-test=model-detail-copy-code-id]')!)
    await waitFor(() => copied.length === 2)
    expect(copied[1]).toBe('qwen3-0-6b')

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

  it('supports slash-containing model codes and renders not-found state', async () => {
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

    await mount('/catalog/does-not-exist')
    expect($('[data-test=model-detail-not-found]')!.textContent).toContain('未找到该模型')
  })
})
