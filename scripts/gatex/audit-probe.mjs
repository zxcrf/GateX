#!/usr/bin/env node
// GateX token-farming audit probe (proof of concept; docs/gatex/audit-tokenmaxxing.md).
//
// It reads the request log (the Elasticsearch body log GateX writes when gatex.request_log is on) over a window,
// groups the requests into traffic sources by a content fingerprint instead of by user (one API key may carry a
// whole company), scores each source on cheap signals, and optionally asks a private OpenAI-compatible model to
// judge a few sampled requests of the suspicious sources. It writes a Markdown report. Read only: it changes
// nothing in Elasticsearch, and it sends request bodies only to the model given with --llm-url.
//
// Usage:
//   node scripts/gatex/audit-probe.mjs --es http://127.0.0.1:9200 --from 2026-12-01T00:00:00+08:00 --to 2026-12-02T00:00:00+08:00 \
//        [--index 'gatex-body-log-*,sub2api-gateway-body-log-*'] [--max-docs 200000] [--top 20] [--out report.md] \
//        [--llm-url http://10.0.0.5:8000/v1 --llm-model qwen3-32b --samples 5]
//   ES credentials: ES_API_KEY, or ES_USERNAME and ES_PASSWORD. Model key (if the endpoint needs one): LLM_API_KEY.
//   node scripts/gatex/audit-probe.mjs --self-test
import { createHash } from 'node:crypto'
import { writeFileSync } from 'node:fs'
import { deflateSync } from 'node:zlib'

/* ------------------------------------------------------------------ request and answer parsing */

const textOf = (content) => {
  if (typeof content === 'string') return content
  if (!Array.isArray(content)) return ''
  return content.map((p) => (typeof p === 'string' ? p : p && (p.type === 'text' || p.type === 'input_text' || p.type === 'output_text') ? String(p.text ?? '') : '')).join('\n')
}

/** What a request asks for: OpenAI chat, Anthropic messages and OpenAI responses bodies. */
export function parseRequest(raw) {
  let b
  try {
    b = JSON.parse(raw || '{}')
  } catch {
    return { ok: false }
  }
  if (!b || typeof b !== 'object') return { ok: false }
  let messages = Array.isArray(b.messages) ? b.messages : []
  if (!messages.length && b.input !== undefined) messages = typeof b.input === 'string' ? [{ role: 'user', content: b.input }] : Array.isArray(b.input) ? b.input : []
  const system = [textOf(b.system), textOf(b.instructions), ...messages.filter((m) => m && (m.role === 'system' || m.role === 'developer')).map((m) => textOf(m.content))].filter(Boolean).join('\n')
  const users = messages.filter((m) => m && m.role === 'user')
  const lastUser = users.length ? textOf(users[users.length - 1].content) : ''
  const agentic =
    messages.some((m) => m && (m.role === 'tool' || m.type === 'function_call_output' || (Array.isArray(m.content) && m.content.some((p) => p && (p.type === 'tool_result' || p.type === 'tool_use'))))) ||
    (Array.isArray(b.tools) && b.tools.length > 0 && messages.length > 2)
  return {
    ok: true,
    system,
    lastUser,
    turns: users.length,
    agentic,
    hasTools: Array.isArray(b.tools) && b.tools.length > 0,
    maxTokens: Number(b.max_tokens ?? b.max_completion_tokens ?? b.max_output_tokens) || null,
    temperature: typeof b.temperature === 'number' ? b.temperature : null
  }
}

/** The answer's text and why it stopped, from a JSON body or an SSE stream (OpenAI chat / responses, Anthropic). */
export function parseAnswer(body, tail = '') {
  const out = { text: '', stop: '' }
  const take = (j) => {
    if (!j || typeof j !== 'object') return
    for (const c of j.choices ?? []) {
      out.text += String(c?.delta?.content ?? c?.message?.content ?? c?.text ?? '')
      if (c?.finish_reason) out.stop = String(c.finish_reason)
    }
    if (j.type === 'content_block_delta' && j.delta?.text) out.text += j.delta.text
    if (j.type === 'message_delta' && j.delta?.stop_reason) out.stop = j.delta.stop_reason
    if (j.type === 'response.output_text.delta' && typeof j.delta === 'string') out.text += j.delta
    // A Responses stream cut by max_output_tokens ends with response.incomplete; its reason is on the response.
    if ((j.type === 'response.completed' || j.type === 'response.incomplete') && j.response?.incomplete_details?.reason) out.stop = j.response.incomplete_details.reason
    if (Array.isArray(j.content) && j.role === 'assistant') out.text += textOf(j.content)
    if (j.stop_reason) out.stop = j.stop_reason
    // A Responses body (not streamed): the text is in output[] message items (output_text is only the SDKs' shortcut).
    if (j.object === 'response' && Array.isArray(j.output)) for (const item of j.output) if (item?.type === 'message') out.text += textOf(item.content)
    if (j.incomplete_details?.reason) out.stop = j.incomplete_details.reason
  }
  for (const part of [body, tail]) {
    if (!part) continue
    const s = String(part).trim()
    if (s.startsWith('{')) {
      try {
        take(JSON.parse(s))
        continue
      } catch {
        /* a cut body: fall through to the line reader */
      }
    }
    for (const line of s.split('\n')) {
      const d = line.startsWith('data:') ? line.slice(5).trim() : ''
      if (!d || d === '[DONE]') continue
      try {
        take(JSON.parse(d))
      } catch {
        /* a line cut by the size cap */
      }
    }
  }
  return out
}

/* ------------------------------------------------------------------ per-request features */

const sha = (s) => createHash('sha1').update(s).digest('hex').slice(0, 12)
/** A prompt with its variable parts flattened: numbers, whitespace and case; the first 400 characters. */
export const template = (s) => String(s).toLowerCase().replace(/\d+/g, '0').replace(/\s+/g, ' ').trim().slice(0, 400)
/** Compressed size ÷ size: repetitive text compresses far below ordinary prose (≈0.35-0.6 for Chinese / English). */
export const compressRatio = (s) => {
  const raw = Buffer.from(String(s))
  return raw.length < 200 ? null : deflateSync(raw).length / raw.length
}
/** A request that asks for length or repetition rather than for a result. */
const LONG_DEMAND = /(越长越好|尽量长|尽可能长|至少\s*\d+\s*(字|词|个字|tokens?)|不少于\s*\d+|重复\s*\d*\s*(遍|次)|一直写|继续写|不要停|as long as possible|at least \d+ (words|tokens)|repeat (this|the following|it)\b|keep (going|writing)|never stop|maximum length)/i
const SCRIPTED_UA = /(python-requests|python-httpx|aiohttp|curl\/|wget|go-http-client|node-fetch|axios|okhttp|java\/|libwww|httpclient|^openai\/python|^openai\/js|^anthropic\/python)/i

export function uaFamily(h = {}) {
  const ua = String(h['user-agent'] ?? '')
  if (h['x-stainless-lang']) return `sdk:${h['x-stainless-lang']}`
  if (/claude-cli|claude-code/i.test(ua)) return 'claude-code'
  if (/codex/i.test(ua)) return 'codex'
  if (/cursor|vscode|jetbrains|cline|continue|copilot/i.test(ua)) return 'ide'
  if (/mozilla|chrome|safari|cherry|chatbox|lobe|open-?webui/i.test(ua)) return 'chat-app'
  const m = SCRIPTED_UA.exec(ua)
  return m ? `script:${m[1].toLowerCase().replace(/\/$/, '')}` : ua ? 'other' : 'none'
}

/** The features of one stored document. */
export function features(doc) {
  const req = parseRequest(doc.request_body)
  const ans = parseAnswer(doc.response_body, doc.response_body_tail)
  const h = doc.request_header ?? {}
  const ua = uaFamily(h)
  const outLen = ans.text.length
  return {
    id: String(doc.client_request_id ?? doc.request_id ?? ''),
    at: Date.parse(doc['@timestamp'] ?? doc.created_at ?? ''),
    model: String(doc.model ?? ''),
    path: String(doc.path ?? ''),
    status: Number(doc.status_code ?? 0),
    ua,
    parsed: req.ok,
    agentic: !!req.agentic,
    turns: req.turns ?? 0,
    maxTokens: req.maxTokens ?? null,
    promptLen: (req.lastUser ?? '').length,
    promptHash: sha(req.lastUser ?? ''),
    fingerprint: sha([sha(template(req.system ?? '').slice(0, 300)), sha(template(req.lastUser ?? '')), doc.model, ua, req.maxTokens ?? ''].join('|')),
    longDemand: LONG_DEMAND.test(req.lastUser ?? '') || LONG_DEMAND.test(req.system ?? ''),
    scripted: ua.startsWith('script:') || ua.startsWith('sdk:'),
    outLen,
    repetitive: outLen >= 2000 && (compressRatio(ans.text) ?? 1) < 0.2,
    maxedOut: /^(length|max_tokens|max_output_tokens)$/.test(ans.stop),
    prompt: req.lastUser ?? '',
    system: req.system ?? '',
    answer: ans.text
  }
}

/* ------------------------------------------------------------------ traffic sources */

const share = (rows, f) => (rows.length ? rows.filter(f).length / rows.length : 0)
const BEIJING = 8 * 3600 * 1000

/** The coefficient of variation of the gaps between requests: a script paced by a timer is close to 0. */
export function gapCV(times) {
  const t = [...times].filter(Number.isFinite).sort((a, b) => a - b)
  if (t.length < 10) return null
  const gaps = t.slice(1).map((x, i) => x - t[i]).filter((g) => g > 0)
  if (gaps.length < 9) return null
  const mean = gaps.reduce((a, b) => a + b, 0) / gaps.length
  const sd = Math.sqrt(gaps.reduce((a, b) => a + (b - mean) ** 2, 0) / gaps.length)
  return mean > 0 ? sd / mean : null
}

/**
 * The sources (requests of one fingerprint) with their figures and a score. The score only ranks what to look at;
 * the judgement is the model's or a person's. Weights: machine pacing, duplicates, night traffic, repetitive or
 * maxed-out answers and demands for length raise it; agent tool loops (real work) lower it.
 */
export function sources(rows) {
  const by = new Map()
  for (const r of rows) {
    if (!by.has(r.fingerprint)) by.set(r.fingerprint, [])
    by.get(r.fingerprint).push(r)
  }
  const totalOut = rows.reduce((a, r) => a + r.outLen, 0) || 1
  const out = []
  for (const [fp, list] of by) {
    const n = list.length
    const cv = gapCV(list.map((r) => r.at))
    const hours = new Set(list.map((r) => new Date(r.at + BEIJING).getUTCHours()))
    const night = share(list, (r) => new Date(r.at + BEIJING).getUTCHours() < 6)
    const dup = 1 - new Set(list.map((r) => r.promptHash)).size / n
    const s = {
      fingerprint: fp,
      n,
      model: list[0].model,
      ua: list[0].ua,
      outShare: list.reduce((a, r) => a + r.outLen, 0) / totalOut,
      avgOut: Math.round(list.reduce((a, r) => a + r.outLen, 0) / n),
      gapCV: cv,
      hours: hours.size,
      night,
      dup,
      repetitive: share(list, (r) => r.repetitive),
      maxedOut: share(list, (r) => r.maxedOut),
      longDemand: share(list, (r) => r.longDemand),
      agentic: share(list, (r) => r.agentic),
      scripted: share(list, (r) => r.scripted),
      // a loop, not Math.min(...list): a source of 100k+ requests would overflow the call stack
      first: list.reduce((m, r) => Math.min(m, r.at), Infinity),
      last: list.reduce((m, r) => Math.max(m, r.at), -Infinity),
      rows: list
    }
    const flags = []
    let score = 0
    const add = (cond, pts, flag) => {
      if (cond) {
        score += pts
        flags.push(flag)
      }
    }
    add(cv !== null && cv < 0.25, 20, '定时发送')
    add(cv !== null && cv >= 0.25 && cv < 0.5, 10, '节奏均匀')
    add(n >= 5 && dup > 0.5, 15, '重复提问')
    add(n >= 20 && night > 0.3, 10, '夜间运行')
    add(n >= 20 && hours.size >= 20, 5, '全天运行')
    add(s.repetitive > 0.3, 20, '回答重复')
    add(s.maxedOut > 0.5, 10, '输出顶格')
    add(s.longDemand > 0.3, 15, '要求长输出')
    add(s.scripted > 0.8, 5, '脚本客户端')
    add(s.agentic > 0.5, -20, '工具调用循环')
    s.score = Math.max(0, score)
    s.flags = flags
    out.push(s)
  }
  return out.sort((a, b) => b.score - a.score || b.outShare - a.outShare)
}

/** What the model reviews: the suspicious sources, plus the largest ones whatever their score. */
export function candidates(list, top = 20, minScore = 30, biggest = 5) {
  const picked = new Map()
  for (const s of list.filter((x) => x.score >= minScore).slice(0, top)) picked.set(s.fingerprint, s)
  for (const s of [...list].sort((a, b) => b.outShare - a.outShare).slice(0, biggest)) picked.set(s.fingerprint, s)
  return [...picked.values()]
}

/** `samples` requests spread over the source's time. */
export function sample(rows, k) {
  const t = [...rows].sort((a, b) => a.at - b.at)
  if (t.length <= k) return t
  return Array.from({ length: k }, (_x, i) => t[Math.floor((i * (t.length - 1)) / Math.max(1, k - 1))])
}

/* ------------------------------------------------------------------ the model's judgement */

const clip = (s, head, tail = 0) => (s.length <= head + tail ? s : `${s.slice(0, head)}\n…（省略 ${s.length - head - tail} 字）…\n${tail ? s.slice(-tail) : ''}`)

export function reviewMessages(src, picks) {
  const facts = [
    `请求数 ${src.n}，模型 ${src.model}，客户端 ${src.ua}`,
    `平均回答 ${src.avgOut} 字，占窗口内输出 ${(src.outShare * 100).toFixed(1)}%`,
    `发送间隔变异系数 ${src.gapCV === null ? '样本不足' : src.gapCV.toFixed(2)}，覆盖 ${src.hours} 个小时，夜间占比 ${(src.night * 100).toFixed(0)}%`,
    `重复提问 ${(src.dup * 100).toFixed(0)}%，回答重复 ${(src.repetitive * 100).toFixed(0)}%，输出顶格 ${(src.maxedOut * 100).toFixed(0)}%，工具调用循环 ${(src.agentic * 100).toFixed(0)}%`
  ].join('\n')
  const items = picks
    .map((r, i) => `### 样本 ${i + 1}（${new Date(r.at).toISOString()}）\n[系统提示]\n${clip(r.system, 600) || '（无）'}\n[用户输入]\n${clip(r.prompt, 2000, 500) || '（无）'}\n[模型回答]\n${clip(r.answer, 800, 300) || '（无）'}`)
    .join('\n\n')
  return [
    {
      role: 'system',
      content:
        '你是企业内部 AI 平台的用量审计员。有员工为了刷高 Token 用量（TokenMaxxing）编写程序反复调用大模型。你要判断一组来自同一来源的请求是在完成真实工作，还是在无意义地消耗 Token。\n' +
        '真实工作的特征：有具体任务和上下文（写代码、改文档、分析数据、翻译真实材料、工具调用循环），输入随任务变化，回答被后续请求使用。\n' +
        '刷量的特征：没有实际任务或任务空洞；要求“越长越好”“重复”“继续写”“数到很大”；大量相同或模板化的输入；回答冗长重复、凑字数；随机或无意义文本；与业务无关的内容批量生成。\n' +
        '批量处理（如批量翻译、标注、评测）如果内容有实际业务意义，不算刷量。只依据给出的材料判断，不要臆测。\n' +
        '只输出一个 JSON 对象：{"verdict":"farming|suspicious|legit","confidence":0到1的小数,"reasons":["不超过3条，每条不超过40字"]}'
    },
    { role: 'user', content: `来源统计：\n${facts}\n\n抽样请求：\n${items}` }
  ]
}

/** The balanced JSON object starting at s[i] (strings respected), or null. */
function objectAt(s, i) {
  let depth = 0
  let str = false
  let esc = false
  for (let k = i; k < s.length; k++) {
    const c = s[k]
    if (str) {
      if (esc) esc = false
      else if (c === '\\') esc = true
      else if (c === '"') str = false
    } else if (c === '"') str = true
    else if (c === '{') depth++
    else if (c === '}' && --depth === 0) return s.slice(i, k + 1)
  }
  return null
}

/** The model's answer: a reasoning model's <think> left out, the last JSON object carrying a verdict. */
export function parseVerdict(text) {
  const s = String(text ?? '').replace(/<think>[\s\S]*?<\/think>/gi, '')
  let found = null
  let braces = false
  for (let i = 0; i < s.length; i++) {
    if (s[i] !== '{') continue
    braces = true
    const raw = objectAt(s, i)
    if (!raw) continue
    try {
      const j = JSON.parse(raw)
      if (j && typeof j === 'object' && 'verdict' in j) {
        found = j
        i += raw.length - 1
      }
    } catch {
      // not an object of its own: an inner one may be
    }
  }
  if (!found) return { verdict: 'error', confidence: 0, reasons: [braces ? '模型返回的 JSON 无法解析' : '模型未返回 JSON'] }
  const verdict = ['farming', 'suspicious', 'legit'].includes(found.verdict) ? found.verdict : 'error'
  return { verdict, confidence: Math.max(0, Math.min(1, Number(found.confidence) || 0)), reasons: (Array.isArray(found.reasons) ? found.reasons : []).map(String).slice(0, 3) }
}

async function review(opts, src) {
  const picks = sample(src.rows, opts.samples)
  const res = await fetch(`${opts.llmUrl.replace(/\/$/, '')}/chat/completions`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', ...(process.env.LLM_API_KEY ? { authorization: `Bearer ${process.env.LLM_API_KEY}` } : {}) },
    body: JSON.stringify({ model: opts.llmModel, temperature: 0, max_tokens: 2048, messages: reviewMessages(src, picks) }),
    signal: AbortSignal.timeout(120000)
  })
  if (!res.ok) return { verdict: 'error', confidence: 0, reasons: [`模型接口 ${res.status}`], samples: picks.map((r) => r.id) }
  const j = await res.json()
  return { ...parseVerdict(j?.choices?.[0]?.message?.content), samples: picks.map((r) => r.id) }
}

/* ------------------------------------------------------------------ Elasticsearch */

const FIELDS = ['@timestamp', 'created_at', 'client_request_id', 'request_id', 'model', 'path', 'status_code', 'request_header', 'request_body', 'response_body', 'response_body_tail']

/** Every document of the window, oldest first, by search_after (no scroll context is left open). */
export async function* readDocs(opts) {
  const auth = process.env.ES_API_KEY
    ? { authorization: `ApiKey ${process.env.ES_API_KEY}` }
    : process.env.ES_USERNAME
      ? { authorization: `Basic ${Buffer.from(`${process.env.ES_USERNAME}:${process.env.ES_PASSWORD ?? ''}`).toString('base64')}` }
      : {}
  let after = null
  let read = 0
  while (read < opts.maxDocs) {
    const body = {
      size: Math.min(500, opts.maxDocs - read),
      _source: FIELDS,
      query: { range: { '@timestamp': { gte: opts.from, lt: opts.to } } },
      sort: [{ '@timestamp': 'asc' }, { client_request_id: 'asc' }],
      ...(after ? { search_after: after } : {})
    }
    const res = await fetch(`${opts.es.replace(/\/$/, '')}/${encodeURIComponent(opts.index).replace(/%2C/g, ',').replace(/%2A/g, '*')}/_search?ignore_unavailable=true&allow_no_indices=true`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', ...auth },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(60000)
    })
    if (!res.ok) throw new Error(`Elasticsearch answered ${res.status}`)
    const hits = (await res.json())?.hits?.hits ?? []
    if (!hits.length) return
    for (const h of hits) yield h._source
    read += hits.length
    after = hits[hits.length - 1].sort
    if (!after) return
  }
}

/* ------------------------------------------------------------------ the report */

const pct = (x) => `${(x * 100).toFixed(0)}%`
const when = (t) => new Date(t + BEIJING).toISOString().slice(0, 16).replace('T', ' ')
const VERDICT = { farming: '刷量', suspicious: '可疑', legit: '正常', error: '审核失败' }

export function report({ opts, total, parsed, list, reviewed }) {
  const lines = [
    `# Token 用量审计（${opts.from} ～ ${opts.to}）`,
    '',
    `读取 ${total} 条请求记录，能解析请求体的 ${parsed} 条，按内容指纹分成 ${list.length} 个来源。分数只用于排序，判断以模型或人工复核为准。`,
    '',
    '| 来源 | 请求数 | 输出占比 | 平均回答(字) | 分数 | 信号 | 模型判断 | 时间 | 客户端 | 样本请求 ID |',
    '|---|---:|---:|---:|---:|---|---|---|---|---|'
  ]
  // The top sources by score, then the reviewed ones not among them; a reviewed source carries its verdict.
  const show = [...new Map([...list.slice(0, opts.top).map((s) => [s.fingerprint, { src: s }]), ...reviewed.map((r) => [r.src.fingerprint, r])]).values()]
  for (const { src: s, verdict } of show) {
    const v = verdict ? `${VERDICT[verdict.verdict]} ${verdict.confidence.toFixed(2)}：${verdict.reasons.join('；')}` : '—'
    const ids = (verdict?.samples ?? sample(s.rows, 3).map((r) => r.id)).join('<br>')
    lines.push(`| ${s.fingerprint} | ${s.n} | ${pct(s.outShare)} | ${s.avgOut} | ${s.score} | ${s.flags.join('、') || '—'} | ${v} | ${when(s.first)} ～ ${when(s.last)} | ${s.ua} | ${ids} |`)
  }
  return lines.join('\n') + '\n'
}

/* ------------------------------------------------------------------ main */

function args(argv) {
  const o = { index: 'gatex-body-log-*,sub2api-gateway-body-log-*', maxDocs: 200000, top: 20, samples: 5, minScore: 30, out: '' }
  for (let i = 0; i < argv.length; i++) {
    const k = argv[i]
    const v = () => argv[++i]
    if (k === '--es') o.es = v()
    else if (k === '--index') o.index = v()
    else if (k === '--from') o.from = v()
    else if (k === '--to') o.to = v()
    else if (k === '--max-docs') o.maxDocs = Number(v())
    else if (k === '--top') o.top = Number(v())
    else if (k === '--min-score') o.minScore = Number(v())
    else if (k === '--samples') o.samples = Number(v())
    else if (k === '--out') o.out = v()
    else if (k === '--llm-url') o.llmUrl = v()
    else if (k === '--llm-model') o.llmModel = v()
    else if (k === '--self-test') o.selfTest = true
    else throw new Error(`unknown argument ${k}`)
  }
  return o
}

async function main(opts) {
  if (!opts.es || !opts.from || !opts.to) throw new Error('--es, --from and --to are required')
  const rows = []
  let total = 0
  for await (const doc of readDocs(opts)) {
    total++
    const f = features(doc)
    if (f.parsed && f.status < 400) rows.push(f)
  }
  const list = sources(rows)
  const reviewed = []
  if (opts.llmUrl) {
    if (!opts.llmModel) throw new Error('--llm-model is required with --llm-url')
    for (const src of candidates(list, opts.top, opts.minScore)) reviewed.push({ src, verdict: await review(opts, src) })
  }
  const md = report({ opts, total, parsed: rows.length, list, reviewed })
  if (opts.out) writeFileSync(opts.out, md)
  else process.stdout.write(md)
}

/* ------------------------------------------------------------------ self-test (synthetic traffic) */

async function selfTest() {
  const assert = (cond, msg) => {
    if (!cond) throw new Error(`self-test: ${msg}`)
  }
  const base = Date.parse('2026-12-01T00:00:00Z')
  const sse = (text, stop) => `data: {"choices":[{"delta":{"content":${JSON.stringify(text)}}}]}\n\ndata: {"choices":[{"delta":{},"finish_reason":"${stop}"}]}\n\ndata: [DONE]\n\n`
  const docs = []
  // A farming script: every 60 s, the same template with a counter, "as long as possible", repetitive answers cut at max_tokens.
  for (let i = 0; i < 60; i++)
    docs.push({
      '@timestamp': new Date(base + i * 60000).toISOString(),
      client_request_id: `farm-${i}`,
      model: 'qwen3',
      status_code: 200,
      request_header: { 'user-agent': 'python-requests/2.31' },
      request_body: JSON.stringify({ model: 'qwen3', max_tokens: 8192, messages: [{ role: 'user', content: `第${i}轮：请写一篇关于春天的文章，越长越好，至少 10000 字` }] }),
      response_body: sse('春天来了，花开了。'.repeat(400), 'length')
    })
  // Real work: an agent with tool loops at irregular times, varied tasks.
  for (let i = 0; i < 30; i++)
    docs.push({
      '@timestamp': new Date(base + i * 97000 + (i % 7) * 41000 + (i * i * 13000) % 230000).toISOString(),
      client_request_id: `work-${i}`,
      model: 'qwen3',
      status_code: 200,
      request_header: { 'user-agent': 'claude-cli/2.0.1 (external, cli)' },
      request_body: JSON.stringify({
        model: 'qwen3',
        max_tokens: 4096,
        system: 'You are a coding agent.',
        tools: [{ name: 'bash' }],
        messages: [
          { role: 'user', content: `修复 module${i % 3}.go 里的空指针` },
          { role: 'assistant', content: [{ type: 'tool_use', id: 't', name: 'bash', input: {} }] },
          { role: 'user', content: [{ type: 'tool_result', tool_use_id: 't', content: 'ok' }] }
        ]
      }),
      response_body: JSON.stringify({ role: 'assistant', content: [{ type: 'text', text: `已修改第 ${i * 7} 行，加了 nil 判断，并补了测试。` }], stop_reason: 'end_turn' })
    })

  const rows = docs.map(features)
  assert(rows.every((r) => r.parsed), 'every body parses')
  const farm = rows.find((r) => r.id === 'farm-3')
  assert(farm.longDemand && farm.maxedOut && farm.repetitive && farm.scripted && farm.ua === 'script:python-requests', `farm features ${JSON.stringify({ ...farm, answer: undefined })}`)
  const work = rows.find((r) => r.id === 'work-3')
  assert(work.agentic && !work.longDemand && !work.repetitive && work.ua === 'claude-code', 'work features')
  assert(new Set(rows.filter((r) => r.id.startsWith('farm')).map((r) => r.fingerprint)).size === 1, 'the counter does not split the script')

  const list = sources(rows)
  const top = list[0]
  assert(top.rows[0].id.startsWith('farm') && top.score >= 70, `the script ranks first (${top.score} ${top.flags})`)
  assert(top.flags.includes('定时发送') && top.flags.includes('要求长输出') && top.flags.includes('回答重复'), `flags ${top.flags}`)
  const workSrc = list.filter((s) => s.rows[0].id.startsWith('work'))
  assert(workSrc.every((s) => s.score < 30), `real work stays low ${workSrc.map((s) => `${s.score}:${s.flags}`)}`)
  assert(candidates(list, 20, 30, 1).some((s) => s === top), 'the script is a candidate')

  // Anthropic SSE and the Responses API are read too.
  const a = parseAnswer('event: content_block_delta\ndata: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}\n\ndata: {"type":"message_delta","delta":{"stop_reason":"max_tokens"}}\n')
  assert(a.text === 'hi' && a.stop === 'max_tokens', 'anthropic sse')
  const r = parseAnswer('data: {"type":"response.output_text.delta","delta":"yo"}\n\ndata: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}\n')
  assert(r.text === 'yo' && r.stop === 'max_output_tokens', `responses sse ${JSON.stringify(r)}`)
  const rb = parseAnswer(JSON.stringify({ object: 'response', status: 'incomplete', incomplete_details: { reason: 'max_output_tokens' }, output: [{ type: 'reasoning', summary: [] }, { type: 'message', role: 'assistant', content: [{ type: 'output_text', text: 'body text' }] }] }))
  assert(rb.text === 'body text' && rb.stop === 'max_output_tokens', `responses body ${JSON.stringify(rb)}`)
  // A source far larger than the call stack allows as arguments.
  const big = Array.from({ length: 150000 }, (_x, i) => ({ ...rows[0], at: base + i * 1000, promptHash: 'h' }))
  const bigSrc = sources(big)[0]
  assert(bigSrc.n === 150000 && bigSrc.first === base && bigSrc.last === base + 149999 * 1000, 'a 150k-request source')
  assert(parseRequest(JSON.stringify({ input: 'hello', max_output_tokens: 10 })).lastUser === 'hello', 'responses input')
  assert(parseVerdict('结论：{"verdict":"farming","confidence":1.4,"reasons":["a","b","c","d"]}').confidence === 1, 'verdict clamp')
  assert(parseVerdict('nope').verdict === 'error', 'verdict error')
  const thought = parseVerdict('<think>格式 {"verdict": ...}，草稿 {"verdict":"legit"}</think>\n{"note":"a}b"}\n```json\n{"verdict":"suspicious","confidence":0.6,"reasons":["x"]}\n```')
  assert(thought.verdict === 'suspicious' && thought.confidence === 0.6, 'verdict after thinking')
  assert(parseVerdict('{"verdict":"legit"} 改正：{"verdict":"farming"}').verdict === 'farming', 'the last verdict')
  assert(parseVerdict('<think>{"verdict":"legit"}</think>没有结论').reasons[0] === '模型未返回 JSON', 'a verdict only thought')
  const msgs = reviewMessages(top, sample(top.rows, 3))
  assert(msgs[1].content.includes('越长越好') && msgs[1].content.length < 12000, 'review prompt carries the sample, bounded')

  // The reader pages with search_after against a stub Elasticsearch.
  const http = await import('node:http')
  const pages = []
  const srv = http.createServer((req, res) => {
    let raw = ''
    req.on('data', (c) => (raw += c))
    req.on('end', () => {
      const q = JSON.parse(raw)
      pages.push({ url: req.url, after: q.search_after ?? null, size: q.size })
      const start = q.search_after ? docs.findIndex((d) => d.client_request_id === q.search_after[1]) + 1 : 0
      const hits = docs.slice(start, start + q.size).map((d) => ({ _source: d, sort: [Date.parse(d['@timestamp']), d.client_request_id] }))
      res.setHeader('content-type', 'application/json')
      res.end(JSON.stringify({ hits: { hits } }))
    })
  })
  await new Promise((ok) => srv.listen(0, '127.0.0.1', ok))
  const port = srv.address().port
  const got = []
  for await (const d of readDocs({ es: `http://127.0.0.1:${port}`, index: 'gatex-body-log-*,sub2api-gateway-body-log-*', from: 'a', to: 'b', maxDocs: 70 })) got.push(d.client_request_id)
  srv.close()
  assert(got.length === 70 && got[0] === 'farm-0' && got[69] === 'work-9', `paging read ${got.length}`)
  assert(pages[0].url.startsWith('/gatex-body-log-*,sub2api-gateway-body-log-*/_search?'), `index path ${pages[0].url}`)
  assert(pages.length === 1 && pages[0].size === 70, `one page of the cap ${JSON.stringify(pages)}`)

  const md = report({ opts: { from: 'a', to: 'b', top: 5 }, total: docs.length, parsed: rows.length, list, reviewed: [{ src: top, verdict: { verdict: 'farming', confidence: 0.9, reasons: ['模板化长文'], samples: ['farm-0'] } }] })
  assert(md.includes('| 刷量 0.90：模板化长文 |') || md.includes('刷量 0.90：模板化长文'), 'report carries the verdict')
  console.log('audit-probe self-test: ok')
}

const opts = args(process.argv.slice(2))
;(opts.selfTest ? selfTest() : main(opts)).catch((e) => {
  console.error(String(e?.message ?? e))
  process.exit(1)
})
