import type { CatalogPrices } from '@/api/catalog'

export type CallExampleLang = 'curl' | 'python' | 'node'

/**
 * Resolves the API Base URL shown in call examples: prefers server-configured `api_base_url`,
 * falling back to `<origin>/v1`.
 */
export function resolveApiBaseUrl(configured: string, origin: string): string {
  const trimmed = configured.trim().replace(/\/+$/, '')
  if (trimmed) return trimmed.endsWith('/v1') ? trimmed : `${trimmed}/v1`
  const baseOrigin = origin.trim().replace(/\/+$/, '')
  return baseOrigin ? `${baseOrigin}/v1` : '/v1'
}

/** Formats a token count cleanly (e.g. 8192 -> 8K, 128000 -> 128K, 1048576 -> 1M). */
export function formatContextWindow(tokens: number): string {
  if (!Number.isFinite(tokens) || tokens <= 0) return ''
  if (tokens >= 1_000_000) {
    const m = tokens % 1_048_576 === 0 ? tokens / 1_048_576 : tokens / 1_000_000
    return `${Number(m.toFixed(1))}M`
  }
  if (tokens >= 1000 && tokens % 1000 === 0) {
    return `${tokens / 1000}K`
  }
  if (tokens >= 1024 && tokens % 1024 === 0) {
    return `${tokens / 1024}K`
  }
  if (tokens >= 1000) {
    return `${Number((tokens / 1000).toFixed(1))}K`
  }
  return String(Math.round(tokens))
}

/** Converts a per-token yuan price into per-million-token yuan text ('0' when zero, '-' when unset). */
export function formatYuanPerMillion(perToken: number | undefined | null, rateMultiplier = 1): string {
  if (perToken === undefined || perToken === null || !Number.isFinite(perToken)) return '-'
  const scaled = Number((perToken * 1_000_000 * rateMultiplier).toPrecision(12))
  return String(scaled === 0 ? 0 : scaled)
}

/** Formats a per-request / per-image / per-video yuan price ('0' when zero, '-' when unset). */
export function formatYuanPerRequest(perReq: number | undefined | null, rateMultiplier = 1): string {
  if (perReq === undefined || perReq === null || !Number.isFinite(perReq)) return '-'
  const scaled = Number((perReq * rateMultiplier).toPrecision(12))
  return String(scaled === 0 ? 0 : scaled)
}

/** Highest multiplier of time-of-day pricing (> 1 when peak periods apply). */
export function peakMaxMultiplier(prices: CatalogPrices | undefined): number {
  const periods = prices?.time_pricing?.periods ?? []
  let max = 1
  for (const p of periods) {
    if (Number.isFinite(p.multiplier)) max = Math.max(max, p.multiplier)
  }
  return max
}

/** Builds cURL / Python / Node.js quickstart snippets tailored to the model's platform, type, and API key. */
export function buildCallExamples(opts: {
  code: string
  platform: string
  modelType: string
  baseUrl: string
  apiKey?: string
}): Record<CallExampleLang, string> {
  const code = opts.code
  const baseUrl = opts.baseUrl.replace(/\/+$/, '') || '/v1'
  const apiOrigin = baseUrl.replace(/\/v1$/, '') || ''
  const mt = (opts.modelType || 'chat').toLowerCase()
  const platform = (opts.platform || 'openai').toLowerCase()
  const apiKey = opts.apiKey?.trim() || 'YOUR_API_KEY'

  if (mt === 'embedding') {
    return {
      curl: [
        `curl -X POST "${baseUrl}/embeddings" \\`,
        `  -H "Authorization: Bearer ${apiKey}" \\`,
        '  -H "Content-Type: application/json" \\',
        "  -d '{",
        `    "model": "${code}",`,
        '    "input": "请将这段文本转为向量表示"',
        "  }'"
      ].join('\n'),
      python: [
        'from openai import OpenAI',
        '',
        'client = OpenAI(',
        `    api_key="${apiKey}",`,
        `    base_url="${baseUrl}",`,
        ')',
        '',
        'response = client.embeddings.create(',
        `    model="${code}",`,
        '    input="请将这段文本转为向量表示",',
        ')',
        'print(len(response.data[0].embedding))'
      ].join('\n'),
      node: [
        `const response = await fetch("${baseUrl}/embeddings", {`,
        '  method: "POST",',
        '  headers: {',
        `    Authorization: "Bearer ${apiKey}",`,
        '    "Content-Type": "application/json",',
        '  },',
        '  body: JSON.stringify({',
        `    model: "${code}",`,
        '    input: "请将这段文本转为向量表示",',
        '  }),',
        '});',
        '',
        'const data = await response.json();',
        'console.log(data.data?.[0]?.embedding?.length);'
      ].join('\n')
    }
  }

  if (mt === 'rerank') {
    return {
      curl: [
        `curl -X POST "${baseUrl}/rerank" \\`,
        `  -H "Authorization: Bearer ${apiKey}" \\`,
        '  -H "Content-Type: application/json" \\',
        "  -d '{",
        `    "model": "${code}",`,
        '    "query": "大模型网关是什么？",',
        '    "documents": ["统一大模型 API 网关提供鉴权与路由", "今日天气晴朗"]',
        "  }'"
      ].join('\n'),
      python: [
        'import requests',
        '',
        'response = requests.post(',
        `    "${baseUrl}/rerank",`,
        `    headers={"Authorization": "Bearer ${apiKey}"},`,
        '    json={',
        `        "model": "${code}",`,
        '        "query": "大模型网关是什么？",',
        '        "documents": ["统一大模型 API 网关提供鉴权与路由", "今日天气晴朗"],',
        '    },',
        '    timeout=30,',
        ')',
        'print(response.json())'
      ].join('\n'),
      node: [
        `const response = await fetch("${baseUrl}/rerank", {`,
        '  method: "POST",',
        '  headers: {',
        `    Authorization: "Bearer ${apiKey}",`,
        '    "Content-Type": "application/json",',
        '  },',
        '  body: JSON.stringify({',
        `    model: "${code}",`,
        '    query: "大模型网关是什么？",',
        '    documents: ["统一大模型 API 网关提供鉴权与路由", "今日天气晴朗"],',
        '  }),',
        '});',
        '',
        'console.log(await response.json());'
      ].join('\n')
    }
  }

  if (mt === 'image') {
    return {
      curl: [
        `curl -X POST "${baseUrl}/images/generations" \\`,
        `  -H "Authorization: Bearer ${apiKey}" \\`,
        '  -H "Content-Type: application/json" \\',
        "  -d '{",
        `    "model": "${code}",`,
        '    "prompt": "极简科技感数据中心插画"',
        "  }'"
      ].join('\n'),
      python: [
        'from openai import OpenAI',
        '',
        'client = OpenAI(',
        `    api_key="${apiKey}",`,
        `    base_url="${baseUrl}",`,
        ')',
        '',
        'response = client.images.generate(',
        `    model="${code}",`,
        '    prompt="极简科技感数据中心插画",',
        ')',
        'print(response.data[0].url)'
      ].join('\n'),
      node: [
        `const response = await fetch("${baseUrl}/images/generations", {`,
        '  method: "POST",',
        '  headers: {',
        `    Authorization: "Bearer ${apiKey}",`,
        '    "Content-Type": "application/json",',
        '  },',
        '  body: JSON.stringify({',
        `    model: "${code}",`,
        '    prompt: "极简科技感数据中心插画",',
        '  }),',
        '});',
        '',
        'console.log(await response.json());'
      ].join('\n')
    }
  }

  if (platform === 'anthropic') {
    const endpoint = `${apiOrigin}/v1/messages`
    return {
      curl: [
        `curl -X POST "${endpoint}" \\`,
        `  -H "x-api-key: ${apiKey}" \\`,
        '  -H "anthropic-version: 2023-06-01" \\',
        '  -H "Content-Type: application/json" \\',
        "  -d '{",
        `    "model": "${code}",`,
        '    "max_tokens": 1024,',
        '    "messages": [{"role": "user", "content": "你好，请介绍一下你自己"}]',
        "  }'"
      ].join('\n'),
      python: [
        'from anthropic import Anthropic',
        '',
        'client = Anthropic(',
        `    api_key="${apiKey}",`,
        `    base_url="${apiOrigin || baseUrl}",`,
        ')',
        '',
        'message = client.messages.create(',
        `    model="${code}",`,
        '    max_tokens=1024,',
        '    messages=[{"role": "user", "content": "你好，请介绍一下你自己"}],',
        ')',
        'print(message.content[0].text)'
      ].join('\n'),
      node: [
        `const response = await fetch("${endpoint}", {`,
        '  method: "POST",',
        '  headers: {',
        `    "x-api-key": "${apiKey}",`,
        '    "anthropic-version": "2023-06-01",',
        '    "Content-Type": "application/json",',
        '  },',
        '  body: JSON.stringify({',
        `    model: "${code}",`,
        '    max_tokens: 1024,',
        '    messages: [{ role: "user", content: "你好，请介绍一下你自己" }],',
        '  }),',
        '});',
        '',
        'const data = await response.json();',
        'console.log(data.content?.[0]?.text);'
      ].join('\n')
    }
  }

  if (platform === 'gemini') {
    const endpoint = `${apiOrigin}/v1beta/models/${code}:generateContent`
    return {
      curl: [
        `curl -X POST "${endpoint}" \\`,
        `  -H "x-goog-api-key: ${apiKey}" \\`,
        '  -H "Content-Type: application/json" \\',
        "  -d '{",
        '    "contents": [{"parts": [{"text": "你好，请介绍一下你自己"}]}]',
        "  }'"
      ].join('\n'),
      python: [
        'import requests',
        '',
        'response = requests.post(',
        `    "${endpoint}",`,
        `    headers={"x-goog-api-key": "${apiKey}"},`,
        '    json={"contents": [{"parts": [{"text": "你好，请介绍一下你自己"}]}]},',
        '    timeout=60,',
        ')',
        'print(response.json())'
      ].join('\n'),
      node: [
        `const response = await fetch("${endpoint}", {`,
        '  method: "POST",',
        '  headers: {',
        `    "x-goog-api-key": "${apiKey}",`,
        '    "Content-Type": "application/json",',
        '  },',
        '  body: JSON.stringify({',
        '    contents: [{ parts: [{ text: "你好，请介绍一下你自己" }] }],',
        '  }),',
        '});',
        '',
        'console.log(await response.json());'
      ].join('\n')
    }
  }

  // OpenAI-compatible chat default
  return {
    curl: [
      `curl -X POST "${baseUrl}/chat/completions" \\`,
      `  -H "Authorization: Bearer ${apiKey}" \\`,
      '  -H "Content-Type: application/json" \\',
      "  -d '{",
      `    "model": "${code}",`,
      '    "messages": [{"role": "user", "content": "你好，请介绍一下你自己"}]',
      "  }'"
    ].join('\n'),
    python: [
      'from openai import OpenAI',
      '',
      'client = OpenAI(',
      `    api_key="${apiKey}",`,
      `    base_url="${baseUrl}",`,
      ')',
      '',
      'response = client.chat.completions.create(',
      `    model="${code}",`,
      '    messages=[{"role": "user", "content": "你好，请介绍一下你自己"}],',
      ')',
      'print(response.choices[0].message.content)'
    ].join('\n'),
    node: [
      `const response = await fetch("${baseUrl}/chat/completions", {`,
      '  method: "POST",',
      '  headers: {',
      `    Authorization: "Bearer ${apiKey}",`,
      '    "Content-Type": "application/json",',
      '  },',
      '  body: JSON.stringify({',
      `    model: "${code}",`,
      '    messages: [{ role: "user", content: "你好，请介绍一下你自己" }],',
      '  }),',
      '});',
      '',
      'const data = await response.json();',
      'console.log(data.choices?.[0]?.message?.content);'
    ].join('\n')
  }
}
