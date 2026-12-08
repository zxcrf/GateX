/**
 * The usage audit (GET/PUT /gatex/admin/usage-audit…), platform administrator only. A queued run moves one step at
 * each read of it or of the list (queued → running → done) so a page that polls sees it progress; done, it holds four
 * sources: a farming script, a suspicious SDK source, a real agent (the biggest) and a small source that is not a
 * candidate. Run 1 is a finished scheduled run.
 */
import { sameOrigin, type AuditAllowEntry, type AuditRun, type AuditSource, type UsageAuditSettings, type UsageAuditSettingsInput } from '../usageAudit'

type Req = { url?: string; headers: unknown; params?: unknown }
type Handler = (config: Req, body: unknown) => unknown

export interface AuditCtx {
  platform: (config: Req) => boolean
  fail: (status: number, reason: string, message: string, data?: unknown) => never
}

const DAY = 86400000
const iso = (ms: number) => new Date(ms).toISOString()
/** Yesterday 00:00 in the browser's zone (the scheduled run's window). */
const dayStart = (offset: number) => {
  const d = new Date()
  d.setHours(0, 0, 0, 0)
  return d.getTime() + offset * DAY
}

const defaultSettings = (): UsageAuditSettings => ({
  llm_base_url: 'http://10.0.0.5:8000/v1',
  llm_model: 'qwen3-32b',
  llm_api_key_set: true,
  samples: 5,
  top: 20,
  min_score: 30,
  biggest: 5,
  max_docs: 200000,
  schedule_enabled: true,
  schedule_hour: 3,
  keep_days: 365,
  keep_request_days: 90,
  reviewable: true
})

let available = true
let settings = defaultSettings()
let apiKey = 'sk-private'
let runs: AuditRun[] = []
let sources = new Map<number, AuditSource[]>()
let allowlist: AuditAllowEntry[] = []
let nextRun = 2
let nextSource = 100
let steps = new Map<number, number>()
let modelDown = false
let reviewVerdict: AuditSource['verdict'] = null

export const FARM_FP = 'a1b2c3d4e5f6'
export const AGENT_FP = '9a8b7c6d5e4f'

function runOf(id: number, over: Partial<AuditRun>): AuditRun {
  return {
    id,
    status: 'queued',
    trigger: 'manual',
    window_start: iso(dayStart(-1)),
    window_end: iso(dayStart(0)),
    created_by: 1001,
    created_at: iso(Date.now()),
    started_at: null,
    finished_at: null,
    cancel_requested: false,
    settings: { model: settings.llm_model, samples: settings.samples, top: settings.top, min_score: settings.min_score, biggest: settings.biggest, max_docs: settings.max_docs, review: settings.reviewable },
    docs_read: 0,
    docs_parsed: 0,
    sources: 0,
    candidates: 0,
    reviewed: 0,
    review_errors: 0,
    farming: 0,
    suspicious: 0,
    truncated: false,
    error: '',
    requests_purged_at: null,
    ...over
  }
}

/** The sources of a finished run over its window; reviewed when the run was made with a model. */
function sourcesOf(run: AuditRun): AuditSource[] {
  const start = Date.parse(run.window_start)
  const allowed = new Set(allowlist.map((a) => a.fingerprint))
  const samples = (prefix: string, n: number, every: number) => Array.from({ length: n }, (_x, i) => ({ id: `${prefix}-${run.id}-${i}`, at: iso(start + 3600000 + i * every) }))
  const base = { run_id: run.id, allowlisted: false, model: 'qwen3-32b', review_model: run.settings.review ? run.settings.model : '', reviewed_at: run.settings.review ? run.finished_at : null }
  const stats = (over: Partial<AuditSource['stats']>): AuditSource['stats'] => ({ gap_cv: null, hours: 8, night: 0, dup: 0, repetitive: 0, maxed_out: 0, long_demand: 0, agentic: 0, scripted: 0, ...over })
  const list: AuditSource[] = [
    {
      ...base, id: nextSource++, fingerprint: FARM_FP, requests: 1440, out_share: 0.62, avg_out: 3600, score: 80,
      flags: ['定时发送', '要求长输出', '回答重复', '输出顶格', '脚本客户端'], stats: stats({ gap_cv: 0.02, hours: 24, night: 0.25, dup: 0, repetitive: 1, maxed_out: 1, long_demand: 1, scripted: 1 }),
      client: 'script:python-requests', first_at: iso(start), last_at: iso(start + DAY - 60000), samples: samples('farm', run.settings.samples, 3600000), candidate: true,
      verdict: 'farming', confidence: 0.92, reasons: ['输入是同一模板，要求“越长越好”', '回答大段重复，每次都写满上限']
    },
    {
      ...base, id: nextSource++, fingerprint: '0f1e2d3c4b5a', requests: 300, out_share: 0.08, avg_out: 900, score: 35,
      flags: ['节奏均匀', '重复提问'], stats: stats({ gap_cv: 0.41, dup: 0.7, scripted: 1 }), client: 'sdk:python', first_at: iso(start + 7200000), last_at: iso(start + 30000000),
      samples: samples('sdk', run.settings.samples, 600000), candidate: true, verdict: 'suspicious', confidence: 0.6, reasons: ['大量相同问题', '看不出业务用途']
    },
    {
      ...base, id: nextSource++, fingerprint: AGENT_FP, requests: 820, out_share: 0.21, avg_out: 260, score: 0,
      flags: ['工具调用循环'], stats: stats({ gap_cv: 1.8, agentic: 0.95 }), client: 'claude-code', first_at: iso(start + 9 * 3600000), last_at: iso(start + 19 * 3600000),
      samples: samples('agent', run.settings.samples, 1800000), candidate: true, verdict: 'legit', confidence: 0.85, reasons: ['修改代码并调用工具，属于真实开发']
    },
    {
      ...base, id: nextSource++, fingerprint: '1234abcd5678', requests: 40, out_share: 0.01, avg_out: 120, score: 5,
      flags: ['脚本客户端'], stats: stats({ scripted: 1 }), client: 'script:curl', first_at: iso(start + 3600000), last_at: iso(start + 5 * 3600000),
      samples: samples('curl', 3, 600000), candidate: false, verdict: null, confidence: null, reasons: [], review_model: '', reviewed_at: null
    }
  ]
  return list.map((s) => {
    const allow = allowed.has(s.fingerprint)
    const candidate = s.candidate && !allow
    const reviewed = candidate && run.settings.review
    return { ...s, allowlisted: allow, candidate, ...(reviewed ? {} : { verdict: null, confidence: null, reasons: [], review_model: '', reviewed_at: null }) }
  })
}

function recount(run: AuditRun): void {
  const list = sources.get(run.id) ?? []
  run.reviewed = list.filter((s) => s.verdict !== null && s.verdict !== 'error').length
  run.review_errors = list.filter((s) => s.verdict === 'error').length
  run.farming = list.filter((s) => s.verdict === 'farming').length
  run.suspicious = list.filter((s) => s.verdict === 'suspicious').length
}

/** A run carried out: whether it reviews is the settings' now (as the server decides), a model down fails each review. */
function finish(run: AuditRun): void {
  run.status = 'done'
  run.finished_at = iso(Date.now())
  run.docs_read = 2600
  run.docs_parsed = 2600
  run.settings = { ...run.settings, review: settings.reviewable, model: settings.reviewable ? settings.llm_model : '' }
  const list = sourcesOf(run)
  if (run.settings.review && modelDown) {
    for (const s of list.filter((x) => x.verdict !== null)) Object.assign(s, { verdict: 'error', confidence: 0, reasons: ['模型调用失败：unreachable'] })
  }
  sources.set(run.id, list)
  run.sources = 57
  run.candidates = list.filter((s) => s.candidate).length
  recount(run)
}

/** One step of every unfinished run (each read of the runs moves them on). */
function advance(): void {
  for (const run of runs) {
    if (run.status !== 'queued' && run.status !== 'running') continue
    const n = (steps.get(run.id) ?? 0) + 1
    steps.set(run.id, n)
    if (run.cancel_requested) {
      Object.assign(run, { status: 'cancelled', finished_at: iso(Date.now()) })
    } else if (n === 1) {
      Object.assign(run, { status: 'running', started_at: iso(Date.now()), docs_read: 1200, docs_parsed: 1180 })
    } else {
      finish(run)
    }
  }
}

function seed(): void {
  const first = runOf(1, { trigger: 'schedule', created_by: null, created_at: iso(dayStart(0) + 3 * 3600000) })
  runs = [first]
  finish(first)
  first.started_at = first.created_at
  first.finished_at = iso(dayStart(0) + 3 * 3600000 + 240000)
}

export function resetAuditData(): void {
  available = true
  settings = defaultSettings()
  apiKey = 'sk-private'
  sources = new Map()
  allowlist = []
  nextRun = 2
  nextSource = 100
  steps = new Map()
  modelDown = false
  reviewVerdict = null
  seed()
}
seed()

/** Test hooks. */
export function setMockAuditAvailable(on: boolean): void {
  available = on
}
export function setMockAuditSettings(patch: Partial<UsageAuditSettings>): void {
  settings = { ...settings, ...patch }
  settings.reviewable = !!settings.llm_base_url && !!settings.llm_model
}
export function setMockAuditModelDown(down: boolean): void {
  modelDown = down
}
/** What the next 重新复核 answers (default: the same verdict again, more sure). */
export function setMockAuditReviewVerdict(v: AuditSource['verdict']): void {
  reviewVerdict = v
}
export const mockAuditRuns = (): AuditRun[] => runs.map((r) => ({ ...r }))
/** The retention deleted a run's request ids at `at`. */
export function setMockAuditRequestsPurged(id: number, at: string): void {
  const r = runs.find((x) => x.id === id)
  if (r) r.requests_purged_at = at
}
export const mockAuditKey = (): string => apiKey
export const mockAuditAllowlist = (): AuditAllowEntry[] => allowlist.map((a) => ({ ...a }))

const idOf = (c: Req, after: string): number => Number(new RegExp(`/${after}/(\\d+)`).exec(String(c.url))?.[1])

export function auditRoutes(ctx: AuditCtx): Record<string, Handler> {
  const admin = (c: Req) => {
    if (!ctx.platform(c)) ctx.fail(403, 'FORBIDDEN', 'Admin access required')
  }
  const view = () => ({ available, settings: { ...settings } })
  const checkSettings = (b: Partial<UsageAuditSettingsInput>) => {
    const bad = (field: string) => ctx.fail(400, 'GATEX_AUDIT_INVALID', `audit setting ${field} is invalid`, { field })
    const url = String(b.llm_base_url ?? '').trim()
    if (url && !/^https?:\/\/[^/\s@?#]+(\/[^\s?#]*)?$/.test(url)) bad('llm_base_url')
    const n = (v: unknown, lo: number, hi: number, f: string) => (typeof v === 'number' && Number.isInteger(v) && v >= lo && v <= hi ? v : bad(f))
    n(b.samples, 1, 10, 'samples')
    n(b.top, 1, 50, 'top')
    n(b.min_score, 0, 100, 'min_score')
    n(b.biggest, 0, 20, 'biggest')
    n(b.max_docs, 1000, 1000000, 'max_docs')
    n(b.schedule_hour, 0, 23, 'schedule_hour')
    const keep = n(b.keep_days, 1, 3650, 'keep_days')
    n(b.keep_request_days, 1, keep, 'keep_request_days')
    return url.replace(/\/+$/, '')
  }
  const run = (c: Req) => {
    const r = runs.find((x) => x.id === idOf(c, 'runs'))
    if (!r) ctx.fail(404, 'GATEX_AUDIT_NOT_FOUND', 'not found')
    return r!
  }

  return {
    'GET /gatex/admin/usage-audit': (c) => {
      admin(c)
      return view()
    },
    'PUT /gatex/admin/usage-audit/settings': (c, raw) => {
      admin(c)
      const b = (raw ?? {}) as Partial<UsageAuditSettingsInput>
      const url = checkSettings(b)
      if (typeof b.llm_api_key === 'string') apiKey = b.llm_api_key.trim()
      else if (!sameOrigin(settings.llm_base_url, url)) apiKey = ''
      settings = {
        llm_base_url: url,
        llm_model: String(b.llm_model ?? '').trim(),
        llm_api_key_set: apiKey !== '',
        samples: b.samples!,
        top: b.top!,
        min_score: b.min_score!,
        biggest: b.biggest!,
        max_docs: b.max_docs!,
        schedule_enabled: !!b.schedule_enabled,
        schedule_hour: b.schedule_hour!,
        keep_days: b.keep_days!,
        keep_request_days: b.keep_request_days!,
        reviewable: false
      }
      settings.reviewable = !!settings.llm_base_url && !!settings.llm_model
      return view()
    },
    'POST /gatex/admin/usage-audit/settings/test': (c, raw) => {
      admin(c)
      const b = (raw ?? {}) as Partial<UsageAuditSettingsInput>
      if (!String(b.llm_base_url ?? '').trim() || !String(b.llm_model ?? '').trim()) ctx.fail(409, 'GATEX_AUDIT_NO_MODEL', 'no review model is set')
      if (modelDown || String(b.llm_base_url).includes('down')) ctx.fail(502, 'GATEX_AUDIT_MODEL_FAILED', 'the review model did not answer', { cause: 'unreachable' })
      return { ok: true }
    },
    'GET /gatex/admin/usage-audit/runs': (c) => {
      admin(c)
      advance()
      const p = (c.params ?? {}) as { limit?: number; before_id?: number }
      const limit = Number(p.limit ?? 20)
      const list = [...runs].sort((a, b) => b.id - a.id).filter((r) => !p.before_id || r.id < Number(p.before_id))
      const page = list.slice(0, limit)
      return { runs: page.map((r) => ({ ...r })), has_more: page.length === limit }
    },
    'POST /gatex/admin/usage-audit/runs': (c, raw) => {
      admin(c)
      if (!available) ctx.fail(409, 'GATEX_AUDIT_UNAVAILABLE', 'the request log is off; there is nothing to audit')
      const b = (raw ?? {}) as { start?: string; end?: string }
      const start = Date.parse(String(b.start))
      const end = Date.parse(String(b.end))
      if (!(end > start) || end - start > 31 * DAY || end > Date.now() + 300000) ctx.fail(400, 'GATEX_AUDIT_INVALID', 'audit setting window is invalid', { field: 'window' })
      const r = runOf(nextRun++, { window_start: iso(start), window_end: iso(end) })
      runs.push(r)
      return { ...r }
    },
    'GET /gatex/admin/usage-audit/runs/:id': (c) => {
      admin(c)
      advance()
      return { ...run(c) }
    },
    'POST /gatex/admin/usage-audit/runs/:id/cancel': (c) => {
      admin(c)
      const r = run(c)
      if (r.status === 'queued') Object.assign(r, { status: 'cancelled', cancel_requested: true, finished_at: iso(Date.now()) })
      else if (r.status === 'running') r.cancel_requested = true
      return { ...r }
    },
    'GET /gatex/admin/usage-audit/runs/:id/sources': (c) => {
      admin(c)
      const r = run(c)
      const v = String(((c.params ?? {}) as { view?: string }).view ?? '') || 'candidates'
      const list = sources.get(r.id) ?? []
      const pick: Record<string, (s: AuditSource) => boolean> = {
        candidates: (s) => s.candidate,
        all: () => true,
        farming: (s) => s.verdict === 'farming',
        suspicious: (s) => s.verdict === 'suspicious',
        legit: (s) => s.verdict === 'legit',
        unreviewed: (s) => s.candidate && s.verdict === null
      }
      if (!pick[v]) ctx.fail(400, 'GATEX_AUDIT_INVALID', 'audit setting view is invalid', { field: 'view' })
      return { sources: list.filter(pick[v]).map((s) => ({ ...s })) }
    },
    'POST /gatex/admin/usage-audit/runs/:id/sources/:id/review': (c) => {
      admin(c)
      const r = run(c)
      if (!available) ctx.fail(409, 'GATEX_AUDIT_UNAVAILABLE', 'the request log is off; there is nothing to audit')
      if (!settings.reviewable) ctx.fail(409, 'GATEX_AUDIT_NO_MODEL', 'no review model is set')
      const s = (sources.get(r.id) ?? []).find((x) => x.id === idOf(c, 'sources'))
      if (!s) ctx.fail(404, 'GATEX_AUDIT_NOT_FOUND', 'not found')
      if (modelDown) Object.assign(s!, { verdict: 'error', confidence: 0, reasons: ['模型调用失败：unreachable'] })
      else Object.assign(s!, { verdict: reviewVerdict ?? s!.verdict ?? 'legit', confidence: 0.95, reasons: s!.reasons.length ? s!.reasons : ['复核：看不出刷量迹象'] })
      Object.assign(s!, { review_model: settings.llm_model, reviewed_at: iso(Date.now()) })
      recount(r)
      return { ...s! }
    },
    'GET /gatex/admin/usage-audit/allowlist': (c) => {
      admin(c)
      return { entries: mockAuditAllowlist() }
    },
    'PUT /gatex/admin/usage-audit/allowlist/:fp': (c, raw) => {
      admin(c)
      const fp = String(/\/allowlist\/([^/?]+)/.exec(String(c.url))?.[1] ?? '')
      if (!/^[0-9a-f]{12}$/.test(fp)) ctx.fail(400, 'GATEX_AUDIT_INVALID', 'audit setting fingerprint is invalid', { field: 'fingerprint' })
      const note = String(((raw ?? {}) as { note?: string }).note ?? '').trim()
      const e: AuditAllowEntry = { fingerprint: fp, note, created_by: 1001, created_at: iso(Date.now()) }
      allowlist = [e, ...allowlist.filter((x) => x.fingerprint !== fp)]
      for (const list of sources.values()) for (const s of list) if (s.fingerprint === fp) s.allowlisted = true
      return { ...e }
    },
    'DELETE /gatex/admin/usage-audit/allowlist/:fp': (c) => {
      admin(c)
      const fp = String(/\/allowlist\/([^/?]+)/.exec(String(c.url))?.[1] ?? '')
      if (!allowlist.some((x) => x.fingerprint === fp)) ctx.fail(404, 'GATEX_AUDIT_NOT_FOUND', 'not found')
      allowlist = allowlist.filter((x) => x.fingerprint !== fp)
      for (const list of sources.values()) for (const s of list) if (s.fingerprint === fp) s.allowlisted = false
      return { deleted: true }
    }
  }
}
