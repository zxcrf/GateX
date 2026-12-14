import type { CatalogPrices } from '@/api/catalog'
import type { CallableModel } from '@/api/modelPlaza'

export type CallExampleLang = 'curl' | 'python' | 'node'
export type PlaygroundMode = 'chat' | 'image' | 'embedding' | 'rerank'

export interface EndpointSupportItem {
  method: 'GET' | 'POST'
  path: string
  descKey: string
  supported: boolean
}

/** First grapheme of a vendor name (or fallback model name) uppercased for compact vendor badges. */
export function vendorGlyph(vendor: string, fallbackName = ''): string {
  const source = vendor.trim() || fallbackName.trim()
  if (!source) return 'M'
  const first = Array.from(source)[0] ?? 'M'
  return first.toUpperCase()
}

const VENDOR_BADGE_TONES = [
  'bg-brand-50 text-brand-600 ring-1 ring-inset ring-brand-200',
  'bg-warning-50 text-warning-700 ring-1 ring-inset ring-warning-200',
  'bg-success-50 text-success-700 ring-1 ring-inset ring-success-200',
  'bg-ink-100 text-fg ring-1 ring-inset ring-ink-200'
] as const

/** Deterministically maps a vendor (or fallback name) to a soft-tinted semantic badge palette. */
export function vendorBadgeClass(vendor: string, fallback = ''): string {
  const key = (vendor.trim() || fallback.trim() || 'model').toLowerCase()
  if (/(?:qwen|通义|deepseek|google|gemini|glm|智谱)/.test(key)) return VENDOR_BADGE_TONES[0]
  if (/(?:anthropic|claude|kimi|moonshot|minimax)/.test(key)) return VENDOR_BADGE_TONES[1]
  if (/(?:bge|智源|baai|cohere|jina|mistral)/.test(key)) return VENDOR_BADGE_TONES[2]
  if (/(?:openai|gpt|亚信|asiainfo)/.test(key)) return VENDOR_BADGE_TONES[3]

  let hash = 0
  for (let i = 0; i < key.length; i++) {
    hash = (hash * 31 + key.charCodeAt(i)) >>> 0
  }
  return VENDOR_BADGE_TONES[hash % VENDOR_BADGE_TONES.length]
}

/** Playground modality supported by a catalog model, or null when only API calls are offered (audio/video). */
export function modelPlaygroundMode(model: { model_type?: string; platform?: string }): PlaygroundMode | null {
  const mt = (model.model_type || 'chat').trim().toLowerCase()
  if (mt === 'chat') return 'chat'
  if (mt === 'image') return 'image'
  if (mt === 'embedding') return 'embedding'
  if (mt === 'rerank') return 'rerank'
  return null
}

/** Gateway endpoints aligned with the model's protocol platform and type. */
export function supportedEndpoints(model: { code: string; platform: string; model_type: string }): EndpointSupportItem[] {
  const mt = (model.model_type || 'chat').trim().toLowerCase()
  const platform = (model.platform || 'openai').trim().toLowerCase()

  if (platform === 'anthropic') {
    return [
      { method: 'POST', path: '/v1/messages', descKey: 'models.endpointAnthropicDesc', supported: mt === 'chat' },
      { method: 'POST', path: '/v1/chat/completions', descKey: 'models.endpointChatDesc', supported: mt === 'chat' },
      { method: 'GET', path: '/v1/models', descKey: 'models.endpointModelsDesc', supported: true },
      { method: 'POST', path: '/v1/embeddings', descKey: 'models.endpointEmbeddingDesc', supported: false },
      { method: 'POST', path: '/v1/rerank', descKey: 'models.endpointRerankDesc', supported: false },
      { method: 'POST', path: '/v1/images/generations', descKey: 'models.endpointImageDesc', supported: false }
    ]
  }

  if (platform === 'gemini') {
    return [
      { method: 'POST', path: `/v1beta/models/${model.code}:generateContent`, descKey: 'models.endpointGeminiDesc', supported: mt === 'chat' },
      { method: 'GET', path: '/v1beta/models', descKey: 'models.endpointModelsDesc', supported: true },
      { method: 'POST', path: '/v1/chat/completions', descKey: 'models.endpointChatDesc', supported: false },
      { method: 'POST', path: '/v1/embeddings', descKey: 'models.endpointEmbeddingDesc', supported: false },
      { method: 'POST', path: '/v1/rerank', descKey: 'models.endpointRerankDesc', supported: false },
      { method: 'POST', path: '/v1/images/generations', descKey: 'models.endpointImageDesc', supported: false }
    ]
  }

  return [
    { method: 'POST', path: '/v1/chat/completions', descKey: 'models.endpointChatDesc', supported: mt === 'chat' },
    { method: 'GET', path: '/v1/models', descKey: 'models.endpointModelsDesc', supported: true },
    { method: 'POST', path: '/v1/embeddings', descKey: 'models.endpointEmbeddingDesc', supported: mt === 'embedding' },
    { method: 'POST', path: '/v1/rerank', descKey: 'models.endpointRerankDesc', supported: mt === 'rerank' },
    { method: 'POST', path: '/v1/images/generations', descKey: 'models.endpointImageDesc', supported: mt === 'image' }
  ]
}

/** Groups callable models by vendor name (largest groups first, fallback label last). */
export function groupModelsByVendor(
  items: CallableModel[],
  otherLabel: string
): Array<{ vendor: string; items: CallableModel[] }> {
  const buckets = new Map<string, CallableModel[]>()
  for (const item of items) {
    const key = item.vendor.trim() || otherLabel
    const list = buckets.get(key)
    if (list) list.push(item)
    else buckets.set(key, [item])
  }
  return [...buckets.entries()]
    .map(([vendor, groupItems]) => ({ vendor, items: groupItems }))
    .sort((a, b) => {
      const aOther = a.vendor === otherLabel ? 1 : 0
      const bOther = b.vendor === otherLabel ? 1 : 0
      if (aOther !== bOther) return aOther - bOther
      if (b.items.length !== a.items.length) return b.items.length - a.items.length
      return a.vendor.localeCompare(b.vendor, 'zh-CN')
    })
}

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

export interface CodeToken {
  text: string
  cls?: string
}

const KEY_OR_URL_RE = /(YOUR_API_KEY|sk-…[A-Za-z0-9]*|https?:\/\/[^\s"'\\]+)/g
const LINE_TOKEN_RE = /("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\B-[XHd]\b|\b(?:curl|POST|GET|from|import|const|await|def|return)\b)/g

function pushStringSubtokens(out: CodeToken[], literal: string) {
  let last = 0
  KEY_OR_URL_RE.lastIndex = 0
  let m: RegExpExecArray | null
  while ((m = KEY_OR_URL_RE.exec(literal)) !== null) {
    if (m.index > last) {
      out.push({ text: literal.slice(last, m.index), cls: 'text-brand-200' })
    }
    const matched = m[0]
    const isUrl = matched.startsWith('http://') || matched.startsWith('https://')
    out.push({
      text: matched,
      cls: isUrl ? 'text-success-300' : 'rounded bg-warning-500/20 px-1 font-medium text-warning-300'
    })
    last = m.index + matched.length
  }
  if (last < literal.length) {
    out.push({ text: literal.slice(last), cls: 'text-brand-200' })
  }
}

/**
 * Splits a generated code snippet into safe semantic highlight tokens without HTML injection.
 * Guarantees `tokens.map((t) => t.text).join('') === code`.
 */
export function tokenizeCodeSnippet(code: string, _lang: CallExampleLang): CodeToken[] {
  if (!code) return []
  const out: CodeToken[] = []
  const lines = code.split('\n')

  for (let i = 0; i < lines.length; i++) {
    if (i > 0) out.push({ text: '\n' })
    const line = lines[i]
    const trimmed = line.trimStart()
    if (trimmed.startsWith('#') || trimmed.startsWith('//')) {
      out.push({ text: line, cls: 'text-ink-400' })
      continue
    }

    let last = 0
    LINE_TOKEN_RE.lastIndex = 0
    let m: RegExpExecArray | null
    while ((m = LINE_TOKEN_RE.exec(line)) !== null) {
      if (m.index > last) {
        out.push({ text: line.slice(last, m.index), cls: 'text-ink-100' })
      }
      const tok = m[0]
      if (tok.startsWith('"') || tok.startsWith("'")) {
        pushStringSubtokens(out, tok)
      } else if (tok.startsWith('-')) {
        out.push({ text: tok, cls: 'text-ink-400' })
      } else {
        out.push({ text: tok, cls: 'font-semibold text-brand-300' })
      }
      last = m.index + tok.length
    }
    if (last < line.length) {
      out.push({ text: line.slice(last), cls: 'text-ink-100' })
    }
  }
  return out
}
