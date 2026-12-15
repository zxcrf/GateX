import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockOwnCatalog } from '@/api/mock/platformData'
import PlaygroundView from '../PlaygroundView.vue'
import { $, $$, click, loginAs, pickSegment, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let con: ReturnType<typeof spyConsole>

const settled = () => !!$('[data-test=pg-chat-stream]') || !!$('[data-test=pg-catalog-error]')

async function mount(url = '/playground', setup?: () => void) {
  const { pinia } = await loginAs('bob@gatex.dev', 0)
  setup?.()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/playground', name: 'model-playground', component: PlaygroundView },
      { path: '/catalog', name: 'model-catalog', component: { template: '<div/>' } },
      { path: '/keys', component: { template: '<div/>' } }
    ]
  })
  await router.push(url)
  await router.isReady()
  mountReal(PlaygroundView, { global: { plugins: [router, pinia] } })
  await waitFor(settled)
  await flushPromises()
  return { router }
}

beforeEach(() => {
  con = spyConsole()
})

afterEach(() => {
  vi.restoreAllMocks()
  expect(con.leaked()).toBe(false)
  con.restore()
  cleanup()
})

describe('PlaygroundView: multi-modal interactive workbench', () => {
  it('pre-selects model from ?model= query, masks active API key in DOM, and supports chat streaming + live code modal', async () => {
    const copied: string[] = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async (s: string) => void copied.push(s)) }
    })

    const encoder = new TextEncoder()
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(
              encoder.encode('data: {"choices":[{"delta":{"reasoning_content":"先分析问题"}}]}\n\n')
            )
            controller.enqueue(
              encoder.encode(
                'data: {"choices":[{"delta":{"content":"KV Cache 是键值缓存。"}}],"usage":{"prompt_tokens":20,"completion_tokens":12,"total_tokens":32}}\n\n'
              )
            )
            controller.enqueue(encoder.encode('data: [DONE]\n\n'))
            controller.close()
          }
        }),
        { status: 200, headers: { 'Content-Type': 'text/event-stream' } }
      )
    )

    await mount('/playground?model=qwen3-0-6b')

    expect($('[data-test=pg-model-select]')!.textContent).toContain('Qwen3 0.6B')
    const emptyIcon = $('[data-test=pg-chat-empty-icon]')!
    expect(emptyIcon.querySelector('svg')).not.toBeNull()
    expect(emptyIcon.textContent!.trim()).toBe('')
    // Masked secret shown in key selector, NEVER plaintext key
    expect($('[data-test=pg-key-select]')!.textContent).toContain('sk-…')
    expect(document.body.textContent).not.toMatch(/sk-[a-z0-9]{20}/)

    // Toggle params drawer
    expect($('[data-test=pg-params-panel]')).not.toBeNull()
    click($('[data-test=pg-toggle-params]')!)
    await waitFor(() => !$('[data-test=pg-params-panel]'))

    // Send chat message
    setInput($('[data-test=pg-chat-input]') as HTMLTextAreaElement, '解释 KV Cache')
    await waitFor(() => !($('[data-test=pg-chat-send]') as HTMLButtonElement).disabled)
    click($('[data-test=pg-chat-send]')!)

    await waitFor(() => !!$('[data-test=pg-msg-meta]'))
    expect($('[data-test=pg-msg-user]')!.textContent).toContain('解释 KV Cache')
    expect($('[data-test=pg-msg-assistant]')!.textContent).toContain('KV Cache 是键值缓存。')
    expect($('[data-test=pg-msg-meta]')!.textContent).toContain('输入 20 / 输出 12 tok')

    const avatar = $('[data-test=pg-msg-assistant-avatar]')!
    expect(avatar.querySelector('svg')).not.toBeNull()
    expect(avatar.textContent!.trim()).toBe('')
    expect(avatar.classList.contains('h-7')).toBe(true)
    expect(avatar.classList.contains('w-7')).toBe(true)
    expect(avatar.classList.contains('mt-0.5')).toBe(false)
    expect($('[data-test=pg-thinking-toggle]')!.classList.contains('h-7')).toBe(true)
    expect($('[data-test=pg-msg-answer]')!.classList.contains('pt-1')).toBe(false)

    // Expand thinking process
    click($('[data-test=pg-thinking-toggle]')!)
    await waitFor(() => !!$('[data-test=pg-thinking-body]'))
    expect($('[data-test=pg-thinking-body]')!.classList.contains('w-full')).toBe(true)
    expect($('[data-test=pg-thinking-body]')!.textContent).toContain('先分析问题')

    // Open Live Code Modal (DOM masked, copy writes plaintext key)
    click($('[data-test=pg-view-code]')!)
    await waitFor(() => !!$('[data-test=pg-code-preview]'))
    const preview = $('[data-test=pg-code-preview]')!.textContent!
    expect(preview).toContain('解释 KV Cache')
    expect(preview).toContain('sk-…')
    expect(preview).not.toMatch(/sk-[a-z0-9]{20}/)

    click($('[data-test=pg-code-copy]')!)
    await waitFor(() => copied.length === 1)
    expect(copied[0]).toMatch(/Authorization: Bearer sk-[a-z0-9]{20,}/)
  })

  it('runs image, embedding, and rerank modalities end-to-end when switching modes', async () => {
    await mount('/playground', () =>
      setMockOwnCatalog({
        rate_multiplier: 1,
        items: [
          {
            id: 1,
            code: 'qwen3-0-6b',
            platform: 'openai',
            access: 'all',
            display_name: 'Qwen3 0.6B',
            vendor: '通义千问',
            model_type: 'chat',
            context_window: 32768,
            description: '',
            billing_mode: 'token',
            prices: { input_price: 0.1e-6, output_price: 0.4e-6 },
            aliases: [],
            available: true,
            rate_multiplier: 1
          },
          {
            id: 3,
            code: 'gpt-image-1',
            platform: 'openai',
            access: 'all',
            display_name: 'GPT Image 1',
            vendor: 'OpenAI',
            model_type: 'image',
            context_window: 0,
            description: '',
            billing_mode: 'image',
            prices: { per_request_price: 0.04 },
            aliases: [],
            available: true,
            rate_multiplier: 1
          },
          {
            id: 4,
            code: 'qwen3-embedding-8b',
            platform: 'openai',
            access: 'all',
            display_name: 'Qwen3 Embedding 8B',
            vendor: '通义千问',
            model_type: 'embedding',
            context_window: 32768,
            description: '',
            billing_mode: 'token',
            prices: { input_price: 0.05e-6 },
            aliases: [],
            available: true,
            rate_multiplier: 1
          },
          {
            id: 5,
            code: 'qwen3-reranker-8b',
            platform: 'openai',
            access: 'all',
            display_name: 'Qwen3 Reranker 8B',
            vendor: '通义千问',
            model_type: 'rerank',
            context_window: 32768,
            description: '',
            billing_mode: 'per_request',
            prices: { per_request_price: 0.002 },
            aliases: [],
            available: true,
            rate_multiplier: 1
          }
        ]
      })
    )

    // Image mode
    await pickSegment('pg-mode-switch', '图像')
    await waitFor(() => !!$('[data-test=pg-image-submit]'))
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(JSON.stringify({ data: [{ b64_json: 'AAAA' }] }), { status: 200 })
    )
    click($('[data-test=pg-image-submit]')!)
    await waitFor(() => $$('[data-test=pg-image-card]').length === 1)

    // Embedding mode
    await pickSegment('pg-mode-switch', '向量')
    await waitFor(() => !!$('[data-test=pg-embed-submit]'))
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          data: [
            { index: 0, embedding: [1, 0] },
            { index: 1, embedding: [0.9, 0.43589] },
            { index: 2, embedding: [0, 1] }
          ],
          usage: { total_tokens: 24 }
        }),
        { status: 200 }
      )
    )
    click($('[data-test=pg-embed-submit]')!)
    await waitFor(() => !!$('[data-test=pg-embed-matrix]'))
    expect($('[data-test=pg-embed-summary]')!.textContent).toContain('2 维')
    expect($('[data-test=pg-embed-matrix]')!.textContent).toContain('1.00')

    // Rerank mode
    await pickSegment('pg-mode-switch', '重排')
    await waitFor(() => !!$('[data-test=pg-rerank-submit]'))
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          results: [
            { index: 1, relevance_score: 0.954 },
            { index: 0, relevance_score: 0.786 },
            { index: 2, relevance_score: 0.142 }
          ]
        }),
        { status: 200 }
      )
    )
    click($('[data-test=pg-rerank-submit]')!)
    await waitFor(() => $$('[data-test=pg-rerank-card]').length === 3)
    expect($$('[data-test=pg-rerank-card]')[0].textContent).toContain('95.4%')
  })

  it('prompts with a /keys link when no active API key exists, explains Top P, and warns when switching to a mode with no models', async () => {
    await mount('/playground', () => {
      setMockOwnCatalog({
        rate_multiplier: 1,
        items: [
          {
            id: 1,
            code: 'qwen3-0-6b',
            platform: 'openai',
            access: 'all',
            display_name: 'Qwen3 0.6B',
            vendor: '通义千问',
            model_type: 'chat',
            context_window: 32768,
            description: '',
            billing_mode: 'token',
            prices: { input_price: 0.1e-6, output_price: 0.4e-6 },
            aliases: [],
            available: true,
            rate_multiplier: 1
          }
        ]
      })
      setMockFault({
        method: 'GET',
        path: '/keys',
        status: 200,
        body: { code: 0, message: 'success', data: { items: [], total: 0, page: 1, page_size: 50, pages: 1 } },
        times: 1
      })
    })

    // Right params panel documents Top P clearly.
    expect($('[data-test=pg-param-topp]')!.textContent).toContain('核采样 (Top P)')
    expect($('[data-test=pg-param-topp]')!.textContent).toContain('一般保持 1.00 仅调 Temperature')

    // Missing key banner, toolbar shortcut link, and inline composer warning are all visible.
    await waitFor(() => !!$('[data-test=pg-prereq-alert]') && !!$('[data-test=pg-no-keys-hint]'))
    expect($('[data-test=pg-toolbar-create-key]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=pg-create-key-link]')!.getAttribute('href')).toBe('/keys')
    expect($('[data-test=pg-chat-blocked-hint]')!.textContent).toContain('API 密钥')

    // Switching to image mode with no image models highlights the missing model prerequisite and /catalog link.
    await pickSegment('pg-mode-switch', '图像')
    await waitFor(() => !!$('[data-test=pg-no-models-hint]') && !!$('[data-test=pg-action-blocked-hint]'))
    expect($('[data-test=pg-prereq-alert]')!.textContent).toContain('模型广场')
    expect($('[data-test=pg-action-blocked-hint]')!.textContent).toContain('请先选择可用模型')
  })

  it('optically aligns non-thinking assistant reply with the 28px generic icon avatar', async () => {
    const encoder = new TextEncoder()
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(
              encoder.encode('data: {"choices":[{"delta":{"content":"直接回复内容"}}],"usage":{"prompt_tokens":10,"completion_tokens":6,"total_tokens":16}}\n\n')
            )
            controller.enqueue(encoder.encode('data: [DONE]\n\n'))
            controller.close()
          }
        }),
        { status: 200, headers: { 'Content-Type': 'text/event-stream' } }
      )
    )

    await mount('/playground?model=qwen3-0-6b')
    setInput($('[data-test=pg-chat-input]') as HTMLTextAreaElement, '你好')
    await waitFor(() => !($('[data-test=pg-chat-send]') as HTMLButtonElement).disabled)
    click($('[data-test=pg-chat-send]')!)

    await waitFor(() => !!$('[data-test=pg-msg-meta]'))
    expect($('[data-test=pg-thinking-toggle]')).toBeNull()
    expect($('[data-test=pg-msg-assistant-avatar]')!.classList.contains('h-7')).toBe(true)
    expect($('[data-test=pg-msg-answer]')!.classList.contains('pt-1')).toBe(true)
  })
})
