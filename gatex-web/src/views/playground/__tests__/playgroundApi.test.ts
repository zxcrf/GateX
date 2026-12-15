import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  buildPlaygroundSnippet,
  cosineSimilarity,
  cosineSimilarityMatrix,
  createEmbeddings,
  extractGatewayError,
  generateImages,
  imageSrcOf,
  parseThinkSegments,
  rerankDocuments,
  streamChatCompletion
} from '../playgroundApi'

function sseStream(events: string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder()
  return new ReadableStream<Uint8Array>({
    start(controller) {
      for (const e of events) {
        controller.enqueue(encoder.encode(e))
      }
      controller.close()
    }
  })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('playgroundApi helpers', () => {
  it('parseThinkSegments separates completed and in-flight <think> tags', () => {
    expect(parseThinkSegments('plain text')).toEqual({ reasoning: '', content: 'plain text', thinking: false })
    expect(parseThinkSegments('<think>step 1\nstep 2</think>\n\nFinal answer')).toEqual({
      reasoning: 'step 1\nstep 2',
      content: 'Final answer',
      thinking: false
    })
    expect(parseThinkSegments('<think>still reasoning')).toEqual({
      reasoning: 'still reasoning',
      content: '',
      thinking: true
    })
  })

  it('extractGatewayError parses OpenAI, Anthropic, GateX, and plain text errors', () => {
    expect(extractGatewayError(400, JSON.stringify({ error: { message: 'bad model' } }))).toBe('bad model')
    expect(extractGatewayError(403, JSON.stringify({ message: 'denied' }))).toBe('denied')
    expect(extractGatewayError(502, 'upstream down')).toBe('upstream down')
    expect(extractGatewayError(500, '<html><body>500</body></html>')).toBe('HTTP 500')
  })

  it('cosineSimilarity and matrix handle identical, orthogonal, and zero vectors', () => {
    expect(cosineSimilarity([1, 0], [1, 0])).toBeCloseTo(1, 5)
    expect(cosineSimilarity([1, 0], [0, 1])).toBeCloseTo(0, 5)
    expect(cosineSimilarity([0, 0], [1, 1])).toBe(0)
    const mat = cosineSimilarityMatrix([
      [1, 1],
      [1, 1],
      [-1, -1]
    ])
    expect(mat[0][0]).toBe(1)
    expect(mat[0][1]).toBeCloseTo(1, 5)
    expect(mat[0][2]).toBeCloseTo(-1, 5)
  })
})

describe('playgroundApi network wrappers', () => {
  it('streamChatCompletion streams OpenAI SSE deltas, reasoning, and usage', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(
        sseStream([
          'data: {"choices":[{"delta":{"reasoning_content":"思考"}}]}\n\n',
          'data: {"choices":[{"delta":{"content":"你好"}}]}\n\n',
          'data: {"choices":[{"delta":{"content":"世界"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}\n\n',
          'data: [DONE]\n\n'
        ]),
        { status: 200, headers: { 'Content-Type': 'text/event-stream' } }
      )
    )

    const updates: Array<{ content: string; reasoning: string }> = []
    const res = await streamChatCompletion({
      model: 'qwen3-0-6b',
      platform: 'openai',
      apiKey: 'sk-test-123',
      messages: [{ role: 'user', content: 'hi' }],
      params: { systemPrompt: 'sys', temperature: 0.5, maxTokens: 512, topP: 0.9, stream: true },
      onUpdate: (u) => updates.push({ content: u.content, reasoning: u.reasoning })
    })

    expect(fetchSpy).toHaveBeenCalledWith(
      '/v1/chat/completions',
      expect.objectContaining({
        method: 'POST',
        headers: expect.objectContaining({ Authorization: 'Bearer sk-test-123' })
      })
    )
    expect(updates.length).toBeGreaterThanOrEqual(2)
    expect(res.reasoning).toBe('思考')
    expect(res.content).toBe('你好世界')
    expect(res.promptTokens).toBe(10)
    expect(res.completionTokens).toBe(5)
    expect(res.totalTokens).toBe(15)
    expect(res.tokensPerSec).toBeGreaterThan(0)
  })

  it('streamChatCompletion handles Anthropic SSE and non-stream errors', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        sseStream([
          'event: message_start\ndata: {"type":"message_start","message":{"usage":{"input_tokens":12}}}\n\n',
          'event: content_block_delta\ndata: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"plan"}}\n\n',
          'event: content_block_delta\ndata: {"type":"content_block_delta","delta":{"type":"text_delta","text":"done"}}\n\n',
          'event: message_delta\ndata: {"type":"message_delta","usage":{"output_tokens":4}}\n\n'
        ]),
        { status: 200, headers: { 'Content-Type': 'text/event-stream' } }
      )
    )

    const res = await streamChatCompletion({
      model: 'claude-sonnet-4-5',
      platform: 'anthropic',
      apiKey: 'sk-ant-1',
      messages: [{ role: 'user', content: 'hi' }],
      params: { systemPrompt: '', temperature: 0.7, maxTokens: 1024, topP: 1, stream: true },
      onUpdate: () => undefined
    })
    expect(res.reasoning).toBe('plan')
    expect(res.content).toBe('done')
    expect(res.promptTokens).toBe(12)
    expect(res.completionTokens).toBe(4)

    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(JSON.stringify({ error: { message: 'quota exceeded' } }), { status: 429 })
    )
    await expect(
      streamChatCompletion({
        model: 'qwen3-0-6b',
        platform: 'openai',
        apiKey: 'sk-1',
        messages: [{ role: 'user', content: 'hi' }],
        params: { systemPrompt: '', temperature: 0.7, maxTokens: 1024, topP: 1, stream: false },
        onUpdate: () => undefined
      })
    ).rejects.toThrow('quota exceeded')
  })

  it('generateImages, createEmbeddings, and rerankDocuments parse gateway responses', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(JSON.stringify({ data: [{ b64_json: 'AAAA' }] }), { status: 200 })
    )
    const imgs = await generateImages({ model: 'gpt-image-1', apiKey: 'sk-1', prompt: 'cat', size: '1024x1024', n: 1 })
    expect(imageSrcOf(imgs.items[0])).toBe('data:image/png;base64,AAAA')

    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          data: [
            { index: 1, embedding: [0, 1] },
            { index: 0, embedding: [1, 0] }
          ],
          usage: { total_tokens: 8 }
        }),
        { status: 200 }
      )
    )
    const emb = await createEmbeddings({ model: 'qwen3-embedding-8b', apiKey: 'sk-1', input: ['a', 'b'] })
    expect(emb.vectors).toEqual([
      [1, 0],
      [0, 1]
    ])
    expect(emb.dimensions).toBe(2)
    expect(emb.totalTokens).toBe(8)

    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          results: [
            { index: 0, relevance_score: 0.25 },
            { index: 1, relevance_score: 0.92 }
          ]
        }),
        { status: 200 }
      )
    )
    const reranked = await rerankDocuments({
      model: 'qwen3-reranker-8b',
      apiKey: 'sk-1',
      query: 'q',
      documents: ['low', 'high']
    })
    expect(reranked.results.map((r) => [r.index, r.score, r.document])).toEqual([
      [1, 0.92, 'high'],
      [0, 0.25, 'low']
    ])
  })

  it('buildPlaygroundSnippet builds snippets for every mode and language', () => {
    const chatCurl = buildPlaygroundSnippet({
      mode: 'chat',
      lang: 'curl',
      model: 'qwen3-0-6b',
      platform: 'openai',
      baseUrl: 'https://gw.example.com/v1',
      apiKey: 'sk-…1234',
      chat: { messages: [{ role: 'user', content: 'hello' }], params: { systemPrompt: 'be concise', temperature: 0.3, maxTokens: 512, topP: 1, stream: true } }
    })
    expect(chatCurl).toContain('https://gw.example.com/v1/chat/completions')
    expect(chatCurl).toContain('sk-…1234')
    expect(chatCurl).toContain('be concise')

    const imgPy = buildPlaygroundSnippet({
      mode: 'image',
      lang: 'python',
      model: 'gpt-image-1',
      platform: 'openai',
      baseUrl: 'https://gw.example.com/v1',
      apiKey: 'sk-1',
      image: { prompt: 'tower', size: '1024x1024', n: 2 }
    })
    expect(imgPy).toContain('client.images.generate')
    expect(imgPy).toContain('n=2')

    const embNode = buildPlaygroundSnippet({
      mode: 'embedding',
      lang: 'node',
      model: 'qwen3-embedding-8b',
      platform: 'openai',
      baseUrl: 'https://gw.example.com/v1',
      apiKey: 'sk-1',
      embedding: { texts: ['hello'] }
    })
    expect(embNode).toContain('/embeddings')

    const rerankPy = buildPlaygroundSnippet({
      mode: 'rerank',
      lang: 'python',
      model: 'qwen3-reranker-8b',
      platform: 'openai',
      baseUrl: 'https://gw.example.com/v1',
      apiKey: 'sk-1',
      rerank: { query: 'q', documents: ['d1', 'd2'] }
    })
    expect(rerankPy).toContain('/rerank')
  })
})
