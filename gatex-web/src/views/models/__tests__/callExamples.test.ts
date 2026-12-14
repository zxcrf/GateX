import { describe, expect, it } from 'vitest'
import {
  buildCallExamples,
  formatContextWindow,
  formatYuanPerMillion,
  formatYuanPerRequest,
  peakMaxMultiplier,
  resolveApiBaseUrl
} from '../callExamples'

describe('callExamples helpers', () => {
  it('resolveApiBaseUrl prefers configured api_base_url (ensuring /v1 suffix) and falls back to origin/v1', () => {
    expect(resolveApiBaseUrl('https://gw.example.com', 'http://localhost:5173')).toBe('https://gw.example.com/v1')
    expect(resolveApiBaseUrl('https://gw.example.com/', 'http://localhost:5173')).toBe('https://gw.example.com/v1')
    expect(resolveApiBaseUrl('https://gw.example.com/v1/', 'http://localhost:5173')).toBe('https://gw.example.com/v1')
    expect(resolveApiBaseUrl('  ', 'http://10.1.251.235:8024/')).toBe('http://10.1.251.235:8024/v1')
    expect(resolveApiBaseUrl('', '')).toBe('/v1')
  })

  it('formatContextWindow formats token sizes concisely', () => {
    expect(formatContextWindow(0)).toBe('')
    expect(formatContextWindow(-1)).toBe('')
    expect(formatContextWindow(512)).toBe('512')
    expect(formatContextWindow(32768)).toBe('32K')
    expect(formatContextWindow(128000)).toBe('128K')
    expect(formatContextWindow(1048576)).toBe('1M')
    expect(formatContextWindow(2000000)).toBe('2M')
  })

  it('formatYuanPerMillion and formatYuanPerRequest scale cleanly and preserve 0', () => {
    expect(formatYuanPerMillion(0)).toBe('0')
    expect(formatYuanPerMillion(undefined)).toBe('-')
    expect(formatYuanPerMillion(null)).toBe('-')
    expect(formatYuanPerMillion(0.1e-6)).toBe('0.1')
    expect(formatYuanPerMillion(0.002e-6)).toBe('0.002')
    expect(formatYuanPerMillion(1.25e-6, 1.5)).toBe('1.875')

    expect(formatYuanPerRequest(0)).toBe('0')
    expect(formatYuanPerRequest(undefined)).toBe('-')
    expect(formatYuanPerRequest(0.04, 1.5)).toBe('0.06')
  })

  it('peakMaxMultiplier returns the highest period multiplier or 1 when absent', () => {
    expect(peakMaxMultiplier(undefined)).toBe(1)
    expect(
      peakMaxMultiplier({
        time_pricing: {
          timezone: 'Asia/Shanghai',
          periods: [
            { start_time: '00:00', end_time: '08:00', multiplier: 0.5 },
            { start_time: '09:00', end_time: '18:00', multiplier: 2 }
          ]
        }
      })
    ).toBe(2)
  })
})

describe('buildCallExamples', () => {
  it('builds OpenAI chat snippets with /chat/completions and Bearer auth', () => {
    const res = buildCallExamples({
      code: 'qwen3-0-6b',
      platform: 'openai',
      modelType: 'chat',
      baseUrl: 'https://api.example.com/v1'
    })
    expect(res.curl).toContain('https://api.example.com/v1/chat/completions')
    expect(res.curl).toContain('"model": "qwen3-0-6b"')
    expect(res.curl).toContain('Authorization: Bearer YOUR_API_KEY')
    expect(res.python).toContain('base_url="https://api.example.com/v1"')
    expect(res.python).toContain('model="qwen3-0-6b"')
    expect(res.node).toContain('fetch("https://api.example.com/v1/chat/completions"')
    expect(res.node).toContain('model: "qwen3-0-6b"')
  })

  it('builds embedding, rerank, and image snippets according to modelType', () => {
    const emb = buildCallExamples({ code: 'bge-m3', platform: 'openai', modelType: 'embedding', baseUrl: 'https://api.example.com/v1' })
    expect(emb.curl).toContain('/embeddings')
    expect(emb.python).toContain('client.embeddings.create')
    expect(emb.node).toContain('/embeddings')

    const rerank = buildCallExamples({ code: 'bge-reranker', platform: 'openai', modelType: 'rerank', baseUrl: 'https://api.example.com/v1' })
    expect(rerank.curl).toContain('/rerank')
    expect(rerank.python).toContain('/rerank')
    expect(rerank.node).toContain('/rerank')

    const img = buildCallExamples({ code: 'gpt-image-1', platform: 'openai', modelType: 'image', baseUrl: 'https://api.example.com/v1' })
    expect(img.curl).toContain('/images/generations')
    expect(img.python).toContain('client.images.generate')
    expect(img.node).toContain('/images/generations')
  })

  it('builds Anthropic and Gemini platform-native snippets', () => {
    const claude = buildCallExamples({
      code: 'claude-sonnet-4-5',
      platform: 'anthropic',
      modelType: 'chat',
      baseUrl: 'https://api.example.com/v1'
    })
    expect(claude.curl).toContain('https://api.example.com/v1/messages')
    expect(claude.curl).toContain('x-api-key: YOUR_API_KEY')
    expect(claude.python).toContain('Anthropic(')
    expect(claude.python).toContain('base_url="https://api.example.com"')
    expect(claude.node).toContain('"x-api-key": "YOUR_API_KEY"')

    const gemini = buildCallExamples({
      code: 'gemini-2.5-pro',
      platform: 'gemini',
      modelType: 'chat',
      baseUrl: 'https://api.example.com/v1'
    })
    expect(gemini.curl).toContain('https://api.example.com/v1beta/models/gemini-2.5-pro:generateContent')
    expect(gemini.curl).toContain('x-goog-api-key: YOUR_API_KEY')
    expect(gemini.python).toContain('x-goog-api-key')
    expect(gemini.node).toContain('x-goog-api-key')
  })

  it('substitutes custom apiKey into OpenAI, Anthropic, and Gemini snippets', () => {
    const key = 'sk-test-1234567890'
    const openai = buildCallExamples({ code: 'qwen3-0-6b', platform: 'openai', modelType: 'chat', baseUrl: 'https://api.example.com/v1', apiKey: key })
    expect(openai.curl).toContain(`Authorization: Bearer ${key}`)
    expect(openai.python).toContain(`api_key="${key}"`)
    expect(openai.node).toContain(`Authorization: "Bearer ${key}"`)

    const claude = buildCallExamples({ code: 'claude-sonnet-4-5', platform: 'anthropic', modelType: 'chat', baseUrl: 'https://api.example.com/v1', apiKey: key })
    expect(claude.curl).toContain(`x-api-key: ${key}`)
    expect(claude.python).toContain(`api_key="${key}"`)

    const gemini = buildCallExamples({ code: 'gemini-2.5-pro', platform: 'gemini', modelType: 'chat', baseUrl: 'https://api.example.com/v1', apiKey: key })
    expect(gemini.curl).toContain(`x-goog-api-key: ${key}`)
  })
})
