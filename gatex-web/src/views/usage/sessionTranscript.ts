/**
 * 会话 view: what one call of a conversation said, read from its stored request and response (the request log).
 *
 * A chat client sends the whole conversation with every call, so the request of turn N holds turns 1…N. The view
 * shows only what turn N added (`requestTranscript().latest`: the messages after the last assistant message) and what
 * the model answered (`replyTranscript`). Understood: OpenAI Chat Completions (`messages`), Anthropic Messages
 * (`system` + `messages`), OpenAI Responses (`instructions` + `input`) and Gemini (`systemInstruction` + `contents`);
 * the reply of a stream is put back together first (callStreamReply.ts).
 *
 * Display only: a reading aid derived from the stored text. Anything not understood is left out, never guessed; the
 * detail drawer shows the stored bodies as they are.
 */
import { assembleCallStreamReply } from './callStreamReply'

export type TranscriptRole = 'system' | 'user' | 'assistant' | 'tool'

export type TranscriptPart =
  | { kind: 'text'; text: string }
  /** reasoning / thinking the model returned */
  | { kind: 'thinking'; text: string }
  | { kind: 'image' }
  | { kind: 'file' }
  | { kind: 'audio' }
  /** a call the model made of one of the client's tools; `args` as sent (JSON text) */
  | { kind: 'toolCall'; name: string; args: string }
  /** what the client's tool answered */
  | { kind: 'toolResult'; text: string }

export interface TranscriptMessage {
  role: TranscriptRole
  parts: TranscriptPart[]
}

export interface RequestTranscript {
  /** Every message of the request, the system prompt first. */
  messages: TranscriptMessage[]
  /** What this call added: the messages after the last assistant message (all of them on the first turn). */
  latest: TranscriptMessage[]
}

export interface ReplyTranscript {
  /** The model's answer; null when none was found. */
  message: TranscriptMessage | null
  /** The stored response is cut off or the stream did not end as a complete one does. */
  incomplete: boolean
}

type Obj = Record<string, unknown>

const isObj = (v: unknown): v is Obj => v !== null && typeof v === 'object' && !Array.isArray(v)
const str = (v: unknown): string => (typeof v === 'string' ? v : '')

function parse(payload: unknown): unknown {
  if (typeof payload !== 'string') return payload
  try {
    return JSON.parse(payload)
  } catch {
    return undefined
  }
}

/** Arguments as text: a string as it is, anything else as JSON. */
function argsText(v: unknown): string {
  if (typeof v === 'string') return v
  if (v === undefined || v === null) return ''
  try {
    return JSON.stringify(v)
  } catch {
    return ''
  }
}

function role(v: unknown): TranscriptRole {
  switch (v) {
    case 'system':
    case 'developer':
      return 'system'
    case 'assistant':
    case 'model':
      return 'assistant'
    case 'tool':
    case 'function':
      return 'tool'
    default:
      return 'user'
  }
}

/** The text of a tool result's content: a string, or the text parts of a list. */
function resultText(v: unknown): string {
  if (typeof v === 'string') return v
  if (Array.isArray(v)) {
    return v
      .map((p) => (typeof p === 'string' ? p : isObj(p) ? str(p.text) || str(p.output) : ''))
      .filter(Boolean)
      .join('\n')
  }
  return isObj(v) ? str(v.text) || argsText(v) : ''
}

/**
 * The parts of one content value, any of the formats: a string, or a list of typed parts (OpenAI `text` /
 * `image_url` / `input_audio` / `file`, Responses `input_text` / `output_text` / `input_image` / `input_file` /
 * `refusal`, Anthropic `text` / `image` / `document` / `thinking` / `tool_use` / `tool_result`, Gemini `{ text }` /
 * `inlineData` / `functionCall` / `functionResponse`).
 */
function partsOf(content: unknown): TranscriptPart[] {
  if (typeof content === 'string') return content ? [{ kind: 'text', text: content }] : []
  if (!Array.isArray(content)) return []
  const out: TranscriptPart[] = []
  for (const p of content) {
    if (typeof p === 'string') {
      if (p) out.push({ kind: 'text', text: p })
      continue
    }
    if (!isObj(p)) continue
    const type = str(p.type)
    switch (type) {
      case 'text':
      case 'input_text':
      case 'output_text':
        if (str(p.text)) out.push({ kind: 'text', text: str(p.text) })
        continue
      case 'refusal':
        if (str(p.refusal)) out.push({ kind: 'text', text: str(p.refusal) })
        continue
      case 'thinking':
        if (str(p.thinking)) out.push({ kind: 'thinking', text: str(p.thinking) })
        continue
      case 'redacted_thinking':
        continue
      case 'image':
      case 'image_url':
      case 'input_image':
        out.push({ kind: 'image' })
        continue
      case 'document':
      case 'file':
      case 'input_file':
        out.push({ kind: 'file' })
        continue
      case 'input_audio':
      case 'audio':
        out.push({ kind: 'audio' })
        continue
      case 'tool_use':
      case 'server_tool_use':
        out.push({ kind: 'toolCall', name: str(p.name), args: argsText(p.input) })
        continue
      case 'tool_result':
        out.push({ kind: 'toolResult', text: resultText(p.content) })
        continue
    }
    // Gemini parts carry no type.
    if (typeof p.text === 'string') {
      if (p.text) out.push({ kind: p.thought === true ? 'thinking' : 'text', text: p.text })
    } else if (isObj(p.functionCall)) {
      out.push({ kind: 'toolCall', name: str(p.functionCall.name), args: argsText(p.functionCall.args) })
    } else if (isObj(p.functionResponse)) {
      out.push({ kind: 'toolResult', text: argsText(p.functionResponse.response) })
    } else if (isObj(p.inlineData) || isObj(p.fileData)) {
      const mime = str((p.inlineData as Obj | undefined)?.mimeType ?? (p.fileData as Obj | undefined)?.mimeType)
      out.push({ kind: mime.startsWith('image/') ? 'image' : mime.startsWith('audio/') ? 'audio' : 'file' })
    }
  }
  return out
}

/** One OpenAI Chat Completions message (also an Anthropic one: the same role / content shape). */
function chatMessage(m: Obj): TranscriptMessage {
  const parts = partsOf(m.content)
  // DeepSeek and others answer their reasoning as `reasoning_content`, OpenRouter and vLLM as `reasoning`.
  const reasoning = str(m.reasoning_content) || str(m.reasoning)
  if (reasoning) parts.unshift({ kind: 'thinking', text: reasoning })
  if (str(m.refusal)) parts.push({ kind: 'text', text: str(m.refusal) })
  for (const call of Array.isArray(m.tool_calls) ? m.tool_calls : []) {
    if (!isObj(call)) continue
    const fn = isObj(call.function) ? call.function : call
    parts.push({ kind: 'toolCall', name: str(fn.name), args: argsText(fn.arguments) })
  }
  if (isObj(m.function_call)) parts.push({ kind: 'toolCall', name: str(m.function_call.name), args: argsText(m.function_call.arguments) })
  const r = role(m.role)
  // A tool's answer in Chat Completions is a `tool` message whose content is the result.
  if (r === 'tool') return { role: r, parts: parts.map((p) => (p.kind === 'text' ? { kind: 'toolResult', text: p.text } : p)) }
  return toolsSpeaking({ role: r, parts })
}

/** A user message made only of tool results (Anthropic, Gemini) is the tools' answer, not the person's. */
function toolsSpeaking(m: TranscriptMessage): TranscriptMessage {
  return m.role === 'user' && m.parts.length > 0 && m.parts.every((p) => p.kind === 'toolResult') ? { role: 'tool', parts: m.parts } : m
}

/** One item of a Responses `input` (or `output`): a message, a function call or its output, reasoning. */
function responsesItem(item: unknown): TranscriptMessage | null {
  if (typeof item === 'string') return item ? { role: 'user', parts: [{ kind: 'text', text: item }] } : null
  if (!isObj(item)) return null
  switch (str(item.type)) {
    case 'function_call':
    case 'custom_tool_call':
      return { role: 'assistant', parts: [{ kind: 'toolCall', name: str(item.name), args: argsText(item.arguments ?? item.input) }] }
    case 'function_call_output':
    case 'custom_tool_call_output':
      return { role: 'tool', parts: [{ kind: 'toolResult', text: resultText(item.output) }] }
    case 'reasoning': {
      const text = (Array.isArray(item.summary) ? item.summary : [])
        .map((s) => (isObj(s) ? str(s.text) : ''))
        .filter(Boolean)
        .join('\n')
      return text ? { role: 'assistant', parts: [{ kind: 'thinking', text }] } : null
    }
    case '':
    case 'message':
      return { role: role(item.role), parts: partsOf(item.content) }
    default:
      return null
  }
}

/** Successive messages of one role (a Responses reasoning item, then its message) read as one. */
function merged(messages: TranscriptMessage[]): TranscriptMessage[] {
  const out: TranscriptMessage[] = []
  for (const m of messages) {
    const last = out[out.length - 1]
    if (last && last.role === m.role && m.role !== 'system') last.parts.push(...m.parts)
    else out.push({ role: m.role, parts: [...m.parts] })
  }
  return out
}

function systemOf(v: unknown): TranscriptMessage[] {
  // Anthropic `system`: a string or a list of text blocks; Gemini `systemInstruction`: `{ parts }`.
  const parts = isObj(v) ? partsOf(v.parts) : partsOf(v)
  return parts.length > 0 ? [{ role: 'system', parts }] : []
}

/**
 * The conversation a stored request body carries; null when it is not one of the formats (an embedding, an image
 * request, a body cut off by the store and no longer JSON).
 */
export function requestTranscript(payload: unknown): RequestTranscript | null {
  const body = parse(payload)
  if (!isObj(body)) return null
  let messages: TranscriptMessage[]
  if (Array.isArray(body.messages)) {
    messages = [...systemOf(body.system), ...body.messages.filter(isObj).map(chatMessage)]
  } else if (body.input !== undefined && (typeof body.input === 'string' || Array.isArray(body.input))) {
    const items = typeof body.input === 'string' ? [body.input] : body.input
    messages = [...systemOf(body.instructions), ...items.map(responsesItem).filter((m): m is TranscriptMessage => m !== null)]
  } else if (Array.isArray(body.contents)) {
    messages = [...systemOf(body.systemInstruction ?? body.system_instruction), ...body.contents.filter(isObj).map((c) => toolsSpeaking({ role: role(c.role), parts: partsOf(c.parts) }))]
  } else {
    return null
  }
  messages = merged(messages.filter((m) => m.parts.length > 0))
  let last = -1
  messages.forEach((m, i) => {
    if (m.role === 'assistant') last = i
  })
  return { messages, latest: messages.slice(last + 1) }
}

/** The answer of a non-stream response object (or of the one a stream was put back into). */
function answerOf(res: unknown): TranscriptMessage | null {
  if (!isObj(res)) return null
  // Chat Completions
  if (Array.isArray(res.choices)) {
    const choice = res.choices.find(isObj)
    const msg = choice && (isObj(choice.message) ? choice.message : isObj(choice.delta) ? choice.delta : null)
    if (!msg) return null
    const m = chatMessage({ ...msg, role: 'assistant' })
    return m.parts.length > 0 ? m : null
  }
  // Anthropic Messages
  if (res.type === 'message' || (Array.isArray(res.content) && res.role === 'assistant')) {
    const parts = partsOf(res.content)
    return parts.length > 0 ? { role: 'assistant', parts } : null
  }
  // Responses
  if (Array.isArray(res.output)) {
    const parts = res.output.map(responsesItem).flatMap((m) => (m && m.role !== 'tool' ? m.parts : []))
    return parts.length > 0 ? { role: 'assistant', parts } : null
  }
  // Gemini
  if (Array.isArray(res.candidates)) {
    const c = res.candidates.find(isObj)
    const parts = c && isObj(c.content) ? partsOf(c.content.parts) : []
    return parts.length > 0 ? { role: 'assistant', parts } : null
  }
  if (isObj(res.response)) return answerOf(res.response)
  return null
}

/**
 * The model's answer in a stored response body: a stream (SSE) put back together first, else the JSON response;
 * null when the body is neither (an error page, binary, nothing stored).
 */
export function replyTranscript(payload: unknown, truncated = false): ReplyTranscript | null {
  const stream = assembleCallStreamReply(payload, truncated)
  if (stream) return { message: answerOf(stream.response), incomplete: stream.incomplete }
  // Gemini streams JSON objects without `data:` lines when asked to: a JSON list of chunks.
  const body = parse(payload)
  if (Array.isArray(body)) {
    const parts = body.map(answerOf).flatMap((m) => m?.parts ?? [])
    return { message: parts.length > 0 ? { role: 'assistant', parts: mergedText(parts) } : null, incomplete: truncated }
  }
  if (!isObj(body)) return null
  return { message: answerOf(body), incomplete: truncated }
}

/** Consecutive text chunks of a chunked answer joined into one. */
function mergedText(parts: TranscriptPart[]): TranscriptPart[] {
  const out: TranscriptPart[] = []
  for (const p of parts) {
    const last = out[out.length - 1]
    if (last && (last.kind === 'text' || last.kind === 'thinking') && last.kind === p.kind) last.text += (p as { text: string }).text
    else out.push({ ...p })
  }
  return out
}

/** The text of a message's text parts, for a one-line preview. */
export function previewText(m: TranscriptMessage | null | undefined, max = 120): string {
  if (!m) return ''
  const text = m.parts
    .map((p) => (p.kind === 'text' || p.kind === 'toolResult' ? p.text : ''))
    .join(' ')
    .replace(/\s+/g, ' ')
    .trim()
  return text.length > max ? `${text.slice(0, max)}…` : text
}
