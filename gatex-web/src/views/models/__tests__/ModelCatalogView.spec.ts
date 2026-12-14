import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockFlags } from '@/api/mock/adminData'
import { setMockOwnCatalog } from '@/api/mock/platformData'
import ModelCatalogView from '../ModelCatalogView.vue'
import { $, $$, btn, captureRequests, click, mountView, pickOption, pickSegment, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const settled = () => !!$('[data-test=catalog-grid]') || !!$('[data-test=catalog-empty]') || !!$('[data-test=catalog-error]')
const card = (code: string) => $(`[data-test="catalog-card-${code}"]`)!
const cardCodes = () => $$('[data-test^="catalog-card-"]').map((el) => el.getAttribute('data-test')!.replace('catalog-card-', ''))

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
  expect(con.leaked()).toBe(false)
  con.restore()
  cleanup()
})

describe('ModelCatalogView: personal user callable model marketplace', () => {
  it('loads GET /gatex/team/me/catalog even when model_plaza_enabled is false, without calling /model-plaza', async () => {
    await mount('bob@gatex.dev', () => setMockFlags({ model_plaza_enabled: false }))
    expect(cap.where('GET', '/gatex/team/me/catalog')).toHaveLength(1)
    expect(cap.where('GET', '/model-plaza')).toHaveLength(0)
    expect(cardCodes()).toEqual(['qwen3-0-6b', 'claude-sonnet-4-5', 'gpt-image-1'])
    expect($('[data-test=catalog-count]')!.textContent!.trim()).toBe('共 3 个可调用模型')
    expect($('[data-test=catalog-keys-link]')!.getAttribute('href')).toBe('/keys')
  })

  it('renders model metadata, token prices (0 as 免费), peak multiplier badge, per-image price, aliases, and availability', async () => {
    await mount('bob@gatex.dev')

    const qwen = card('qwen3-0-6b')
    expect(qwen.querySelector('[data-test=card-title]')!.textContent!.trim()).toBe('Qwen3 0.6B')
    expect(qwen.querySelector('[data-test=card-code]')!.textContent).toContain('qwen3-0-6b')
    expect(qwen.querySelector('[data-test=card-aliases]')!.textContent).toContain('qwen-small')
    expect(qwen.querySelector('[data-test=card-meta]')!.textContent).toContain('通义千问')
    expect(qwen.querySelector('[data-test=card-meta]')!.textContent).toContain('32K')
    const qwenPricing = qwen.querySelector('[data-test=card-pricing]')!.textContent!
    expect(qwenPricing).toContain('¥0.1')
    expect(qwenPricing).toContain('¥0.4')
    expect(qwenPricing).toContain('¥0.002')
    expect(qwenPricing).toContain('免费')
    expect(qwen.querySelector('[data-test=card-status]')!.textContent).toContain('可用')
    expect(qwen.querySelector('[data-test=card-access]')!.textContent).toBe('所有人可用')

    const claude = card('claude-sonnet-4-5')
    expect(claude.querySelector('[data-test=card-peak]')!.textContent!.trim()).toBe('峰谷 ×2')
    expect(claude.querySelector('[data-test=card-access]')!.textContent).toBe('已授权')

    const img = card('gpt-image-1')
    expect(img.querySelector('[data-test=card-pricing]')!.textContent).toContain('¥0.04')
    expect(img.querySelector('[data-test=card-pricing]')!.textContent).toContain('/ 张')
    expect(img.querySelector('[data-test=card-status]')!.textContent).toContain('暂不可用')
  })

  it('filters by search keyword (including aliases), type, vendor, and availability locally, and resets filters cleanly', async () => {
    await mount('bob@gatex.dev')

    // Search by alias
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, 'qwen-small')
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['qwen3-0-6b'])
    expect($('[data-test=catalog-count]')!.textContent!.trim()).toBe('显示 1 / 3 个模型')

    // Clear search and pick type filter
    setInput($('[data-test=catalog-search] input') as HTMLInputElement, '')
    await waitFor(() => cardCodes().length === 3)
    await pickOption('catalog-filter-type', '图像')
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['gpt-image-1'])

    // Reset via picking all types
    await pickOption('catalog-filter-type', '全部类型')
    await waitFor(() => cardCodes().length === 3)

    // Filter by vendor
    await pickOption('catalog-filter-vendor', 'Anthropic')
    await waitFor(() => cardCodes().length === 1)
    expect(cardCodes()).toEqual(['claude-sonnet-4-5'])

    // Combine with unavailable status -> empty match state -> reset button
    await pickOption('catalog-filter-status', '暂不可用')
    await waitFor(() => !!$('[data-test=catalog-no-match]'))
    click($('[data-test=catalog-reset-btn]')!)
    await waitFor(() => cardCodes().length === 3)

    // Never refetched catalog for client-side filtering
    expect(cap.where('GET', '/gatex/team/me/catalog')).toHaveLength(1)
  })

  it('opens detail drawer with pricing, metadata, multi-language call examples, copy button, and /keys link', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async (s: string) => void copied.push(s)) }
    })

    await mount('bob@gatex.dev')

    // Open OpenAI-compatible model
    click(card('qwen3-0-6b').querySelector('[data-test=card-detail-btn]')!)
    await waitFor(() => !!$('[data-test=model-detail-body]'))
    expect($('[data-test=model-detail-code-id]')!.textContent).toBe('qwen3-0-6b')
    expect($('[data-test=model-detail-aliases]')!.textContent).toContain('qwen-small')
    expect($('[data-test=model-detail-pricing]')!.textContent).toContain('免费')
    expect($('[data-test=model-detail-base-url-hint]')!.textContent).toContain(`${window.location.origin}/v1`)
    expect($('[data-test=model-detail-keys-link]')!.getAttribute('href')).toBe('/keys')

    const curlCode = $('[data-test=model-detail-code]')!.textContent!
    expect(curlCode).toContain(`${window.location.origin}/v1/chat/completions`)
    expect(curlCode).toContain('"model": "qwen3-0-6b"')

    // Switch to Python & copy
    await pickSegment('model-detail-lang', 'Python')
    await waitFor(() => $('[data-test=model-detail-code]')!.textContent!.includes('from openai import OpenAI'))
    await pickSegment('model-detail-lang', 'Node.js')
    await waitFor(() => $('[data-test=model-detail-code]')!.textContent!.includes('await fetch('))

    click($('[data-test=model-detail-copy-code]')!)
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toContain('qwen3-0-6b')

    click(btn('关闭'))
    await waitFor(() => !$('[data-test=model-detail-body]'))

    // Open Anthropic model and verify native /v1/messages snippet + reset back to cURL
    click(card('claude-sonnet-4-5').querySelector('[data-test=card-detail-btn]')!)
    await waitFor(() => !!$('[data-test=model-detail-body]'))
    const anthropicCurl = $('[data-test=model-detail-code]')!.textContent!
    expect(anthropicCurl).toContain('/v1/messages')
    expect(anthropicCurl).toContain('x-api-key: YOUR_API_KEY')
    expect(anthropicCurl).toContain('"model": "claude-sonnet-4-5"')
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
    await waitFor(() => cardCodes().length === 3)
    expect(cap.where('GET', '/gatex/team/me/catalog')).toHaveLength(2)
    cleanup()
    cap.stop()

    await mount('bob@gatex.dev', () =>
      setMockFault({ method: 'GET', path: '/settings/public', status: 500, body: { code: 500, message: 'down' }, times: 1 })
    )
    expect(cardCodes()).toEqual(['qwen3-0-6b', 'claude-sonnet-4-5', 'gpt-image-1'])
  })

  it('lets the user pick an active API key (kept masked in DOM, plaintext copied on click) and prompts when none exist', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async (s: string) => void copied.push(s)) }
    })

    await mount('bob@gatex.dev')
    click(card('qwen3-0-6b').querySelector('[data-test=card-detail-btn]')!)
    await waitFor(() => !!$('[data-test=model-detail-key-select]'))

    // Pick first active key ("生产环境 1 (sk-…)")
    click($('#model-detail-key-select'))
    await waitFor(() => $$('[role=option]').some((o) => o.textContent!.includes('生产环境 1')))
    click($$('[role=option]').find((o) => o.textContent!.includes('生产环境 1')))
    await waitFor(() => $('[data-test=model-detail-base-url-hint]')!.textContent!.includes('生产环境 1'))

    // Code block shows masked secret, NEVER plaintext sk-<long>
    const rendered = $('[data-test=model-detail-code]')!.textContent!
    expect(rendered).toContain('sk-…')
    expect(rendered).not.toMatch(/sk-[a-z0-9]{20}/)
    expect(document.body.textContent).not.toMatch(/sk-[a-z0-9]{20}/)

    // Copying puts the real plaintext key on the clipboard
    click($('[data-test=model-detail-copy-code]')!)
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toMatch(/Authorization: Bearer sk-[a-z0-9]{20,}/)

    cleanup()
    cap.stop()

    // Empty active keys renders prompt link to /keys instead of empty select
    await mount('bob@gatex.dev', () =>
      setMockFault({
        method: 'GET',
        path: '/keys',
        status: 200,
        body: { code: 0, message: 'success', data: { items: [], total: 0, page: 1, page_size: 50, pages: 1 } },
        times: 1
      })
    )
    click(card('qwen3-0-6b').querySelector('[data-test=card-detail-btn]')!)
    await waitFor(() => !!$('[data-test=model-detail-key-empty]'))
    expect($('[data-test=model-detail-create-key-link]')!.getAttribute('href')).toBe('/keys')
  })
})
