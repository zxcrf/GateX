import type { CallExampleLang, PlaygroundMode } from '../models/callExamples'

export interface ChatApiMessage {
  role: 'system' | 'user' | 'assistant'
  content: string
}

export interface ChatParams {
  systemPrompt: string
  temperature: number
  maxTokens: number
  topP: number
  stream: boolean
}

export interface ChatStreamUpdate {
  content: string
  reasoning: string
  thinking: boolean
  ttftMs: number | null
  thinkingMs: number | null
}

export interface ChatCompletionResult extends ChatStreamUpdate {
  totalMs: number
  promptTokens: number | null
  completionTokens: number | null
  totalTokens: number | null
  tokensPerSec: number | null
}

export interface ImageResultItem {
  url?: string
  b64_json?: string
  revised_prompt?: string
}

export interface ImageGenerationResult {
  items: ImageResultItem[]
  elapsedMs: number
}

export interface EmbeddingResult {
  vectors: number[][]
  dimensions: number
  totalTokens: number | null
  elapsedMs: number
}

export interface RerankResultItem {
  index: number
  score: number
  document: string
}

export interface RerankResult {
  results: RerankResultItem[]
  elapsedMs: number
}

/**
 * Extracts `<think>...</think>` blocks (including an unclosed trailing `<think>...` while streaming)
 * from model text output so reasoning models render cleanly with a collapsible thought section.
 */
export function parseThinkSegments(raw: string): { reasoning: string; content: string; thinking: boolean } {
  if (!raw || !raw.includes('<think>')) {
    return { reasoning: '', content: raw, thinking: false }
  }
  const reasoningParts: string[] = []
  const contentParts: string[] = []
  let cursor = 0
  let thinking = false

  while (cursor < raw.length) {
    const start = raw.indexOf('<think>', cursor)
    if (start === -1) {
      contentParts.push(raw.slice(cursor))
      break
    }
    if (start > cursor) {
      contentParts.push(raw.slice(cursor, start))
    }
    const afterOpen = start + '<think>'.length
    const end = raw.indexOf('</think>', afterOpen)
    if (end === -1) {
      reasoningParts.push(raw.slice(afterOpen))
      thinking = true
      break
    }
    reasoningParts.push(raw.slice(afterOpen, end))
    cursor = end + '</think>'.length
  }

  return {
    reasoning: reasoningParts.join('\n').trim(),
    content: contentParts.join('').replace(/^\s+/, ''),
    thinking
  }
}

/** Extracts a concise error message from OpenAI / Anthropic / GateX HTTP error responses. */
export function extractGatewayError(status: number, bodyText: string): string {
  const trimmed = bodyText.trim()
  if (trimmed) {
    try {
      const parsed = JSON.parse(trimmed) as {
        error?: { message?: unknown } | string
        message?: unknown
        detail?: unknown
      }
      if (parsed && typeof parsed === 'object') {
        if (parsed.error && typeof parsed.error === 'object' && typeof parsed.error.message === 'string' && parsed.error.message.trim()) {
          return parsed.error.message.trim()
        }
        if (typeof parsed.error === 'string' && parsed.error.trim()) {
          return parsed.error.trim()
        }
        if (typeof parsed.message === 'string' && parsed.message.trim()) {
          return parsed.message.trim()
        }
        if (typeof parsed.detail === 'string' && parsed.detail.trim()) {
          return parsed.detail.trim()
        }
      }
    } catch {
      if (!trimmed.startsWith('<') && trimmed.length <= 280) {
        return trimmed
      }
    }
  }
  return `HTTP ${status}`
}

async function consumeSseLines(
  body: ReadableStream<Uint8Array>,
  onData: (payload: string) => void
): Promise<void> {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''

  const processLine = (line: string) => {
    const clean = line.replace(/\r$/, '')
    if (!clean || clean.startsWith(':')) return
    if (clean.startsWith('data:')) {
      onData(clean.slice(5).trimStart())
    }
  }

  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })
    let nl = buffer.indexOf('\n')
    while (nl !== -1) {
      processLine(buffer.slice(0, nl))
      buffer = buffer.slice(nl + 1)
      nl = buffer.indexOf('\n')
    }
  }
  buffer += decoder.decode()
  if (buffer.trim()) {
    for (const tail of buffer.split('\n')) {
      processLine(tail)
    }
  }
}

function toFiniteNumber(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

function combineReasoning(explicit: string, parsedReasoning: string): string {
  if (explicit && parsedReasoning) return `${explicit}\n${parsedReasoning}`
  return explicit || parsedReasoning
}

/**
 * Calls the same-origin gateway chat endpoint (`/v1/chat/completions`, `/v1/messages`, or `/v1beta/models/...`)
 * with streaming or non-streaming output and returns timing + token statistics.
 */
export async function streamChatCompletion(opts: {
  model: string
  platform: string
  apiKey: string
  messages: ChatApiMessage[]
  params: ChatParams
  signal?: AbortSignal
  onUpdate: (update: ChatStreamUpdate) => void
}): Promise<ChatCompletionResult> {
  const platform = (opts.platform || 'openai').trim().toLowerCase()
  const startedAt = performance.now()
  let ttftMs: number | null = null
  let thinkingStartAt: number | null = null
  let thinkingMs: number | null = null

  let explicitReasoning = ''
  let rawText = ''
  let promptTokens: number | null = null
  let completionTokens: number | null = null
  let totalTokens: number | null = null

  const emitProgress = () => {
    const parsed = parseThinkSegments(rawText)
    const reasoning = combineReasoning(explicitReasoning, parsed.reasoning)
    const content = parsed.content
    const stillThinking = parsed.thinking || (reasoning.length > 0 && content.length === 0)

    const now = performance.now()
    if (ttftMs === null && (reasoning.length > 0 || content.length > 0)) {
      ttftMs = Math.max(1, Math.round(now - startedAt))
    }
    if (reasoning.length > 0 && thinkingStartAt === null) {
      thinkingStartAt = now
    }
    if (thinkingStartAt !== null) {
      if (stillThinking || thinkingMs === null) {
        thinkingMs = Math.max(100, Math.round(now - thinkingStartAt))
      }
    }

    opts.onUpdate({
      content,
      reasoning,
      thinking: stillThinking,
      ttftMs,
      thinkingMs
    })
  }

  let url = '/v1/chat/completions'
  let headers: Record<string, string> = {
    'Content-Type': 'application/json',
    Authorization: `Bearer ${opts.apiKey}`
  }
  let bodyPayload: Record<string, unknown>

  const systemText = opts.params.systemPrompt.trim()
  const nonSystem = opts.messages.filter((m) => m.role !== 'system')

  if (platform === 'anthropic') {
    url = '/v1/messages'
    headers = {
      'Content-Type': 'application/json',
      'x-api-key': opts.apiKey,
      'anthropic-version': '2023-06-01'
    }
    bodyPayload = {
      model: opts.model,
      max_tokens: opts.params.maxTokens,
      temperature: opts.params.temperature,
      top_p: opts.params.topP,
      stream: opts.params.stream,
      ...(systemText ? { system: systemText } : {}),
      messages: nonSystem.map((m) => ({ role: m.role, content: m.content }))
    }
  } else if (platform === 'gemini') {
    const action = opts.params.stream ? 'streamGenerateContent?alt=sse' : 'generateContent'
    url = `/v1beta/models/${encodeURIComponent(opts.model)}:${action}`
    headers = {
      'Content-Type': 'application/json',
      'x-goog-api-key': opts.apiKey
    }
    bodyPayload = {
      ...(systemText ? { systemInstruction: { parts: [{ text: systemText }] } } : {}),
      contents: nonSystem.map((m) => ({
        role: m.role === 'assistant' ? 'model' : 'user',
        parts: [{ text: m.content }]
      })),
      generationConfig: {
        temperature: opts.params.temperature,
        topP: opts.params.topP,
        maxOutputTokens: opts.params.maxTokens
      }
    }
  } else {
    const apiMessages: ChatApiMessage[] = [
      ...(systemText ? [{ role: 'system' as const, content: systemText }] : []),
      ...nonSystem
    ]
    bodyPayload = {
      model: opts.model,
      messages: apiMessages,
      temperature: opts.params.temperature,
      top_p: opts.params.topP,
      max_tokens: opts.params.maxTokens,
      stream: opts.params.stream,
      ...(opts.params.stream ? { stream_options: { include_usage: true } } : {})
    }
  }

  const response = await fetch(url, {
    method: 'POST',
    headers,
    body: JSON.stringify(bodyPayload),
    signal: opts.signal
  })

  if (!response.ok) {
    const text = await response.text().catch(() => '')
    throw new Error(extractGatewayError(response.status, text))
  }

  if (opts.params.stream && response.body) {
    await consumeSseLines(response.body, (payload) => {
      if (!payload || payload === '[DONE]') return
      let chunk: Record<string, any>
      try {
        chunk = JSON.parse(payload) as Record<string, any>
      } catch {
        return
      }
      if (chunk.error?.message) {
        throw new Error(String(chunk.error.message))
      }

      if (platform === 'anthropic') {
        if (chunk.type === 'message_start' && chunk.message?.usage) {
          promptTokens = toFiniteNumber(chunk.message.usage.input_tokens) ?? promptTokens
        } else if (chunk.type === 'content_block_delta' && chunk.delta) {
          if (chunk.delta.type === 'thinking_delta' && typeof chunk.delta.thinking === 'string') {
            explicitReasoning += chunk.delta.thinking
            emitProgress()
          } else if (chunk.delta.type === 'text_delta' && typeof chunk.delta.text === 'string') {
            rawText += chunk.delta.text
            emitProgress()
          }
        } else if (chunk.type === 'message_delta' && chunk.usage) {
          completionTokens = toFiniteNumber(chunk.usage.output_tokens) ?? completionTokens
        }
        return
      }

      if (platform === 'gemini') {
        const parts = chunk.candidates?.[0]?.content?.parts
        if (Array.isArray(parts)) {
          let changed = false
          for (const part of parts) {
            if (typeof part?.text === 'string' && part.text.length > 0) {
              if (part.thought) explicitReasoning += part.text
              else rawText += part.text
              changed = true
            }
          }
          if (changed) emitProgress()
        }
        if (chunk.usageMetadata) {
          promptTokens = toFiniteNumber(chunk.usageMetadata.promptTokenCount) ?? promptTokens
          completionTokens = toFiniteNumber(chunk.usageMetadata.candidatesTokenCount) ?? completionTokens
          totalTokens = toFiniteNumber(chunk.usageMetadata.totalTokenCount) ?? totalTokens
        }
        return
      }

      const choice = chunk.choices?.[0]
      const delta = choice?.delta ?? choice?.message
      if (delta) {
        const r = delta.reasoning_content ?? delta.reasoning
        if (typeof r === 'string' && r.length > 0) {
          explicitReasoning += r
        }
        if (typeof delta.content === 'string' && delta.content.length > 0) {
          rawText += delta.content
        }
        if ((typeof r === 'string' && r.length > 0) || (typeof delta.content === 'string' && delta.content.length > 0)) {
          emitProgress()
        }
      }
      if (chunk.usage) {
        promptTokens = toFiniteNumber(chunk.usage.prompt_tokens) ?? promptTokens
        completionTokens = toFiniteNumber(chunk.usage.completion_tokens) ?? completionTokens
        totalTokens = toFiniteNumber(chunk.usage.total_tokens) ?? totalTokens
      }
    })
  } else {
    const data = (await response.json()) as Record<string, any>
    if (data?.error?.message) {
      throw new Error(String(data.error.message))
    }

    if (platform === 'anthropic') {
      const blocks = Array.isArray(data.content) ? data.content : []
      for (const blk of blocks) {
        if (blk?.type === 'thinking' && typeof blk.thinking === 'string') explicitReasoning += blk.thinking
        else if (blk?.type === 'text' && typeof blk.text === 'string') rawText += blk.text
      }
      if (data.usage) {
        promptTokens = toFiniteNumber(data.usage.input_tokens)
        completionTokens = toFiniteNumber(data.usage.output_tokens)
      }
    } else if (platform === 'gemini') {
      const parts = data.candidates?.[0]?.content?.parts
      if (Array.isArray(parts)) {
        for (const part of parts) {
          if (typeof part?.text === 'string') {
            if (part.thought) explicitReasoning += part.text
            else rawText += part.text
          }
        }
      }
      if (data.usageMetadata) {
        promptTokens = toFiniteNumber(data.usageMetadata.promptTokenCount)
        completionTokens = toFiniteNumber(data.usageMetadata.candidatesTokenCount)
        totalTokens = toFiniteNumber(data.usageMetadata.totalTokenCount)
      }
    } else {
      const msg = data.choices?.[0]?.message
      if (typeof msg?.reasoning_content === 'string') explicitReasoning = msg.reasoning_content
      else if (typeof msg?.reasoning === 'string') explicitReasoning = msg.reasoning
      if (typeof msg?.content === 'string') rawText = msg.content
      if (data.usage) {
        promptTokens = toFiniteNumber(data.usage.prompt_tokens)
        completionTokens = toFiniteNumber(data.usage.completion_tokens)
        totalTokens = toFiniteNumber(data.usage.total_tokens)
      }
    }
    emitProgress()
  }

  const totalMs = Math.max(1, Math.round(performance.now() - startedAt))
  const parsed = parseThinkSegments(rawText)
  const finalReasoning = combineReasoning(explicitReasoning, parsed.reasoning)
  const finalContent = parsed.content
  if (totalTokens === null && promptTokens !== null && completionTokens !== null) {
    totalTokens = promptTokens + completionTokens
  }
  const tokensPerSec =
    completionTokens !== null && completionTokens > 0
      ? Number((completionTokens / Math.max(0.05, totalMs / 1000)).toFixed(1))
      : null

  return {
    content: finalContent,
    reasoning: finalReasoning,
    thinking: false,
    ttftMs: ttftMs ?? totalMs,
    thinkingMs: finalReasoning ? (thinkingMs ?? totalMs) : null,
    totalMs,
    promptTokens,
    completionTokens,
    totalTokens,
    tokensPerSec
  }
}

/** Resolves a renderable `src` string from an OpenAI Images API result item. */
export function imageSrcOf(item: ImageResultItem): string {
  if (item.url) return item.url
  if (item.b64_json) {
    return item.b64_json.startsWith('data:') ? item.b64_json : `data:image/png;base64,${item.b64_json}`
  }
  return ''
}

export async function generateImages(opts: {
  model: string
  apiKey: string
  prompt: string
  size: string
  n: number
  signal?: AbortSignal
}): Promise<ImageGenerationResult> {
  const startedAt = performance.now()
  const response = await fetch('/v1/images/generations', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${opts.apiKey}`
    },
    body: JSON.stringify({
      model: opts.model,
      prompt: opts.prompt,
      size: opts.size,
      n: opts.n
    }),
    signal: opts.signal
  })
  if (!response.ok) {
    const text = await response.text().catch(() => '')
    throw new Error(extractGatewayError(response.status, text))
  }
  const data = (await response.json()) as { data?: ImageResultItem[]; error?: { message?: string } }
  if (data.error?.message) throw new Error(data.error.message)
  return {
    items: Array.isArray(data.data) ? data.data : [],
    elapsedMs: Math.max(1, Math.round(performance.now() - startedAt))
  }
}

export async function createEmbeddings(opts: {
  model: string
  apiKey: string
  input: string[]
  signal?: AbortSignal
}): Promise<EmbeddingResult> {
  const startedAt = performance.now()
  const response = await fetch('/v1/embeddings', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${opts.apiKey}`
    },
    body: JSON.stringify({
      model: opts.model,
      input: opts.input.length === 1 ? opts.input[0] : opts.input
    }),
    signal: opts.signal
  })
  if (!response.ok) {
    const text = await response.text().catch(() => '')
    throw new Error(extractGatewayError(response.status, text))
  }
  const data = (await response.json()) as {
    data?: Array<{ index?: number; embedding?: number[] }>
    usage?: { total_tokens?: number; prompt_tokens?: number }
    error?: { message?: string }
  }
  if (data.error?.message) throw new Error(data.error.message)
  const rows = [...(data.data ?? [])].sort((a, b) => (a.index ?? 0) - (b.index ?? 0))
  const vectors = rows.map((r) => (Array.isArray(r.embedding) ? r.embedding : []))
  const dimensions = vectors[0]?.length ?? 0
  const totalTokens = toFiniteNumber(data.usage?.total_tokens) ?? toFiniteNumber(data.usage?.prompt_tokens)
  return {
    vectors,
    dimensions,
    totalTokens,
    elapsedMs: Math.max(1, Math.round(performance.now() - startedAt))
  }
}

/** Computes cosine similarity in [-1, 1] with zero-norm protection. */
export function cosineSimilarity(a: number[], b: number[]): number {
  if (a.length === 0 || a.length !== b.length) return 0
  let dot = 0
  let normA = 0
  let normB = 0
  for (let i = 0; i < a.length; i++) {
    dot += a[i] * b[i]
    normA += a[i] * a[i]
    normB += b[i] * b[i]
  }
  if (normA === 0 || normB === 0) return 0
  const sim = dot / (Math.sqrt(normA) * Math.sqrt(normB))
  return Math.max(-1, Math.min(1, sim))
}

export function cosineSimilarityMatrix(vectors: number[][]): number[][] {
  return vectors.map((rowVec, i) =>
    vectors.map((colVec, j) => (i === j ? (rowVec.length > 0 ? 1 : 0) : cosineSimilarity(rowVec, colVec)))
  )
}

export async function rerankDocuments(opts: {
  model: string
  apiKey: string
  query: string
  documents: string[]
  topN?: number
  signal?: AbortSignal
}): Promise<RerankResult> {
  const startedAt = performance.now()
  const response = await fetch('/v1/rerank', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${opts.apiKey}`
    },
    body: JSON.stringify({
      model: opts.model,
      query: opts.query,
      documents: opts.documents,
      ...(opts.topN ? { top_n: opts.topN } : {})
    }),
    signal: opts.signal
  })
  if (!response.ok) {
    const text = await response.text().catch(() => '')
    throw new Error(extractGatewayError(response.status, text))
  }
  const data = (await response.json()) as {
    results?: Array<{
      index: number
      relevance_score?: number
      score?: number
      document?: string | { text?: string }
    }>
    error?: { message?: string }
  }
  if (data.error?.message) throw new Error(data.error.message)

  const list = (data.results ?? [])
    .map((item) => {
      const docText =
        typeof item.document === 'string'
          ? item.document
          : typeof item.document?.text === 'string'
            ? item.document.text
            : (opts.documents[item.index] ?? '')
      const rawScore = toFiniteNumber(item.relevance_score) ?? toFiniteNumber(item.score) ?? 0
      return {
        index: item.index,
        score: rawScore,
        document: docText
      }
    })
    .sort((a, b) => b.score - a.score)

  return {
    results: list,
    elapsedMs: Math.max(1, Math.round(performance.now() - startedAt))
  }
}

/** Builds live cURL / Python / Node.js code reflecting the current playground inputs and parameters. */
export function buildPlaygroundSnippet(opts: {
  mode: PlaygroundMode
  lang: CallExampleLang
  model: string
  platform: string
  baseUrl: string
  apiKey: string
  chat?: {
    messages: ChatApiMessage[]
    params: ChatParams
  }
  image?: {
    prompt: string
    size: string
    n: number
  }
  embedding?: {
    texts: string[]
  }
  rerank?: {
    query: string
    documents: string[]
  }
}): string {
  const baseUrl = opts.baseUrl.replace(/\/+$/, '') || '/v1'
  const apiOrigin = baseUrl.replace(/\/v1$/, '') || ''
  const key = opts.apiKey.trim() || 'YOUR_API_KEY'
  const platform = (opts.platform || 'openai').trim().toLowerCase()

  if (opts.mode === 'image') {
    const body = {
      model: opts.model,
      prompt: opts.image?.prompt || '极简建筑摄影',
      size: opts.image?.size || '1024x1024',
      n: opts.image?.n ?? 1
    }
    if (opts.lang === 'curl') {
      return [
        `curl -X POST "${baseUrl}/images/generations" \\`,
        `  -H "Authorization: Bearer ${key}" \\`,
        '  -H "Content-Type: application/json" \\',
        `  -d '${JSON.stringify(body, null, 2)}'`
      ].join('\n')
    }
    if (opts.lang === 'python') {
      return [
        'from openai import OpenAI',
        '',
        `client = OpenAI(api_key="${key}", base_url="${baseUrl}")`,
        'response = client.images.generate(',
        `    model=${JSON.stringify(body.model)},`,
        `    prompt=${JSON.stringify(body.prompt)},`,
        `    size=${JSON.stringify(body.size)},`,
        `    n=${body.n},`,
        ')',
        'print(response.data[0].url or response.data[0].b64_json[:32])'
      ].join('\n')
    }
    return [
      `const response = await fetch("${baseUrl}/images/generations", {`,
      '  method: "POST",',
      `  headers: { Authorization: "Bearer ${key}", "Content-Type": "application/json" },`,
      `  body: JSON.stringify(${JSON.stringify(body, null, 2)}),`,
      '});',
      'console.log(await response.json());'
    ].join('\n')
  }

  if (opts.mode === 'embedding') {
    const texts = opts.embedding?.texts?.filter((t) => t.trim()) ?? ['文本向量示例']
    const input = texts.length === 1 ? texts[0] : texts
    const body = { model: opts.model, input }
    if (opts.lang === 'curl') {
      return [
        `curl -X POST "${baseUrl}/embeddings" \\`,
        `  -H "Authorization: Bearer ${key}" \\`,
        '  -H "Content-Type: application/json" \\',
        `  -d '${JSON.stringify(body, null, 2)}'`
      ].join('\n')
    }
    if (opts.lang === 'python') {
      return [
        'from openai import OpenAI',
        '',
        `client = OpenAI(api_key="${key}", base_url="${baseUrl}")`,
        'response = client.embeddings.create(',
        `    model=${JSON.stringify(body.model)},`,
        `    input=${JSON.stringify(body.input)},`,
        ')',
        'print(len(response.data[0].embedding))'
      ].join('\n')
    }
    return [
      `const response = await fetch("${baseUrl}/embeddings", {`,
      '  method: "POST",',
      `  headers: { Authorization: "Bearer ${key}", "Content-Type": "application/json" },`,
      `  body: JSON.stringify(${JSON.stringify(body, null, 2)}),`,
      '});',
      'console.log(await response.json());'
    ].join('\n')
  }

  if (opts.mode === 'rerank') {
    const body = {
      model: opts.model,
      query: opts.rerank?.query || '大模型网关是什么？',
      documents: opts.rerank?.documents?.filter((d) => d.trim()) ?? ['文档 A', '文档 B']
    }
    if (opts.lang === 'curl') {
      return [
        `curl -X POST "${baseUrl}/rerank" \\`,
        `  -H "Authorization: Bearer ${key}" \\`,
        '  -H "Content-Type: application/json" \\',
        `  -d '${JSON.stringify(body, null, 2)}'`
      ].join('\n')
    }
    if (opts.lang === 'python') {
      return [
        'import requests',
        '',
        'response = requests.post(',
        `    "${baseUrl}/rerank",`,
        `    headers={"Authorization": "Bearer ${key}"},`,
        `    json=${JSON.stringify(body, null, 4)},`,
        '    timeout=30,',
        ')',
        'print(response.json())'
      ].join('\n')
    }
    return [
      `const response = await fetch("${baseUrl}/rerank", {`,
      '  method: "POST",',
      `  headers: { Authorization: "Bearer ${key}", "Content-Type": "application/json" },`,
      `  body: JSON.stringify(${JSON.stringify(body, null, 2)}),`,
      '});',
      'console.log(await response.json());'
    ].join('\n')
  }

  // Chat mode
  const params = opts.chat?.params ?? { systemPrompt: '', temperature: 0.7, maxTokens: 2048, topP: 1, stream: true }
  const rawMsgs = opts.chat?.messages.filter((m) => m.role !== 'system') ?? []
  const msgList = rawMsgs.length > 0 ? rawMsgs : [{ role: 'user' as const, content: '你好，请介绍一下你自己' }]

  if (platform === 'anthropic') {
    const endpoint = `${apiOrigin}/v1/messages`
    const body = {
      model: opts.model,
      max_tokens: params.maxTokens,
      temperature: params.temperature,
      top_p: params.topP,
      stream: params.stream,
      ...(params.systemPrompt.trim() ? { system: params.systemPrompt.trim() } : {}),
      messages: msgList
    }
    if (opts.lang === 'curl') {
      return [
        `curl -X POST "${endpoint}" \\`,
        `  -H "x-api-key: ${key}" \\`,
        '  -H "anthropic-version: 2023-06-01" \\',
        '  -H "Content-Type: application/json" \\',
        `  -d '${JSON.stringify(body, null, 2)}'`
      ].join('\n')
    }
    if (opts.lang === 'python') {
      return [
        'from anthropic import Anthropic',
        '',
        `client = Anthropic(api_key="${key}", base_url="${apiOrigin || baseUrl}")`,
        'message = client.messages.create(',
        `    model=${JSON.stringify(body.model)},`,
        `    max_tokens=${body.max_tokens},`,
        `    temperature=${body.temperature},`,
        `    messages=${JSON.stringify(body.messages)},`,
        ')',
        'print(message.content[0].text)'
      ].join('\n')
    }
    return [
      `const response = await fetch("${endpoint}", {`,
      '  method: "POST",',
      `  headers: { "x-api-key": "${key}", "anthropic-version": "2023-06-01", "Content-Type": "application/json" },`,
      `  body: JSON.stringify(${JSON.stringify(body, null, 2)}),`,
      '});',
      'console.log(await response.json());'
    ].join('\n')
  }

  if (platform === 'gemini') {
    const endpoint = `${apiOrigin}/v1beta/models/${opts.model}:generateContent`
    const body = {
      ...(params.systemPrompt.trim() ? { systemInstruction: { parts: [{ text: params.systemPrompt.trim() }] } } : {}),
      contents: msgList.map((m) => ({ role: m.role === 'assistant' ? 'model' : 'user', parts: [{ text: m.content }] })),
      generationConfig: { temperature: params.temperature, topP: params.topP, maxOutputTokens: params.maxTokens }
    }
    if (opts.lang === 'curl') {
      return [
        `curl -X POST "${endpoint}" \\`,
        `  -H "x-goog-api-key: ${key}" \\`,
        '  -H "Content-Type: application/json" \\',
        `  -d '${JSON.stringify(body, null, 2)}'`
      ].join('\n')
    }
    if (opts.lang === 'python') {
      return [
        'import requests',
        '',
        'response = requests.post(',
        `    "${endpoint}",`,
        `    headers={"x-goog-api-key": "${key}"},`,
        `    json=${JSON.stringify(body, null, 4)},`,
        '    timeout=60,',
        ')',
        'print(response.json())'
      ].join('\n')
    }
    return [
      `const response = await fetch("${endpoint}", {`,
      '  method: "POST",',
      `  headers: { "x-goog-api-key": "${key}", "Content-Type": "application/json" },`,
      `  body: JSON.stringify(${JSON.stringify(body, null, 2)}),`,
      '});',
      'console.log(await response.json());'
    ].join('\n')
  }

  const messages = [
    ...(params.systemPrompt.trim() ? [{ role: 'system' as const, content: params.systemPrompt.trim() }] : []),
    ...msgList
  ]
  const body = {
    model: opts.model,
    messages,
    temperature: params.temperature,
    top_p: params.topP,
    max_tokens: params.maxTokens,
    stream: params.stream
  }
  if (opts.lang === 'curl') {
    return [
      `curl -X POST "${baseUrl}/chat/completions" \\`,
      `  -H "Authorization: Bearer ${key}" \\`,
      '  -H "Content-Type: application/json" \\',
      `  -d '${JSON.stringify(body, null, 2)}'`
    ].join('\n')
  }
  if (opts.lang === 'python') {
    return [
      'from openai import OpenAI',
      '',
      `client = OpenAI(api_key="${key}", base_url="${baseUrl}")`,
      'response = client.chat.completions.create(',
      `    model=${JSON.stringify(body.model)},`,
      `    messages=${JSON.stringify(body.messages)},`,
      `    temperature=${body.temperature},`,
      `    max_tokens=${body.max_tokens},`,
      ')',
      'print(response.choices[0].message.content)'
    ].join('\n')
  }
  return [
    `const response = await fetch("${baseUrl}/chat/completions", {`,
    '  method: "POST",',
    `  headers: { Authorization: "Bearer ${key}", "Content-Type": "application/json" },`,
    `  body: JSON.stringify(${JSON.stringify(body, null, 2)}),`,
    '});',
    'console.log(await response.json());'
  ].join('\n')
}
