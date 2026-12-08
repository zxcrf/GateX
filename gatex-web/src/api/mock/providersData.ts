/**
 * Mock of the south-bound reads (GET /gatex/admin/dashboard/model-providers, model-providers/:account_id,
 * active-members, error-summary; backend/internal/gatex/usage/model_providers.go, error_summary.go, active_members.go).
 *
 * Unlike the dashboard's other mocks this one is not made of the few request rows of dashboardData.ts: a model
 * is served by several accounts with hundreds of requests each, bucket by bucket, from a fixed pseudo-random
 * generator (the same window gives the same answer). What the contract promises holds in it: the errors of a bar add
 * up to the account's failed attempts, its success rate is served / (served + failed), the availability after
 * failover is below 100 % with some requests recovered, an account may have only failures (no requests, a success
 * rate of 0, no distributions), a deleted account serves part of the traffic, an account without a name exists, and
 * the detail of a known account without traffic is an answer of zeros (only an unknown account is a 404).
 * Errors can be switched off (`setMockProviderErrors`), as the server does when ops logging is off or the window
 * starts before the error log retention: every rate is then null.
 */
import { dayText, inputText, wallOf, wallToMs } from '@/utils/zoned'

interface Account {
  id: number
  name: string
  platform: string
  deleted: boolean
  /** Part of the model's traffic. */
  share: number
  upstream: string
  other: number
  /** Multiplies the first-token and total time. */
  slow: number
  /** Share of the attempts that fail (failed / (served + failed)). */
  fail: number
  /** One bucket of the account is a bad one (a quarter of its attempts or more failed). */
  burst?: boolean
  /** Only failures: it was tried and failed every time. */
  onlyFails?: boolean
  /** Some of its requests are not streamed (no first-token sample). */
  noStream?: boolean
}

const ACCOUNTS: Record<string, Account[]> = {
  'claude-sonnet-4-5': [
    { id: 1, name: 'anthropic-main', platform: 'anthropic', deleted: false, share: 0.56, upstream: 'claude-sonnet-4-5-20250929', other: 0, slow: 1, fail: 0.008 },
    { id: 3, name: 'anthropic-backup', platform: 'anthropic', deleted: false, share: 0.3, upstream: 'claude-sonnet-4-5-20250929', other: 1, slow: 3.4, fail: 0.07, burst: true },
    { id: 9, name: 'anthropic-legacy', platform: 'anthropic', deleted: true, share: 0.09, upstream: 'claude-sonnet-4-5', other: 0, slow: 1.8, fail: 0.2 },
    { id: 11, name: 'anthropic-eu', platform: 'anthropic', deleted: false, share: 0, upstream: 'claude-sonnet-4-5-20250929', other: 0, slow: 1, fail: 1, onlyFails: true }
  ],
  'gpt-5': [
    { id: 5, name: 'openai-main', platform: 'openai', deleted: false, share: 0.68, upstream: 'gpt-5', other: 0, slow: 1, fail: 0.012 },
    { id: 6, name: 'openai-azure', platform: 'openai', deleted: false, share: 0.32, upstream: 'gpt-5-2025-08-07', other: 2, slow: 1.7, fail: 0.04 }
  ],
  'claude-haiku-4-5': [
    { id: 1, name: 'anthropic-main', platform: 'anthropic', deleted: false, share: 0.86, upstream: 'claude-haiku-4-5-20251001', other: 0, slow: 1, fail: 0.01 },
    { id: 13, name: '', platform: 'anthropic', deleted: false, share: 0.14, upstream: 'claude-haiku-4-5-20251001', other: 0, slow: 1.3, fail: 0.03, noStream: true }
  ]
}
const FALLBACK: Account[] = [{ id: 1, name: 'anthropic-main', platform: 'anthropic', deleted: false, share: 1, upstream: '', other: 0, slow: 1, fail: 0.01 }]
const accountsOf = (model: string): Account[] => ACCOUNTS[model] ?? FALLBACK.map((a) => ({ ...a, upstream: model }))

/** What a model costs in time and tokens (per request, and per day of traffic). */
interface Profile {
  perDay: number
  ttft: number
  tpot: number
  rate: number
  duration: number
  input: number
  cacheCreation: number
  cacheRead: number
  output: number
  cost: number
}
const PROFILES: Record<string, Profile> = {
  'claude-sonnet-4-5': { perDay: 2200, ttft: 420, tpot: 9.4, rate: 105, duration: 3800, input: 3200, cacheCreation: 250, cacheRead: 6500, output: 760, cost: 0.034 },
  'gpt-5': { perDay: 1500, ttft: 650, tpot: 14, rate: 70, duration: 5200, input: 2600, cacheCreation: 0, cacheRead: 3400, output: 900, cost: 0.028 },
  'claude-haiku-4-5': { perDay: 1000, ttft: 260, tpot: 4.6, rate: 220, duration: 1500, input: 1800, cacheCreation: 120, cacheRead: 2400, output: 420, cost: 0.006 }
}
const profileOf = (model: string): Profile => PROFILES[model] ?? PROFILES['claude-sonnet-4-5']

export interface MockErrorsInfo {
  available: boolean
  reason: '' | 'ops_disabled' | 'before_retention'
  retention_days: number | null
  dropped_attempts: number
}
let errorsInfo: MockErrorsInfo = { available: true, reason: '', retention_days: null, dropped_attempts: 0 }
/** Test hook: whether the failed attempts can be trusted (default: they can), why not, and how many were dropped. */
export function setMockProviderErrors(next: Partial<MockErrorsInfo> | null): void {
  errorsInfo = { available: true, reason: '', retention_days: null, dropped_attempts: 0, ...(next ?? {}) }
}
const availableNow = (): boolean => errorsInfo.available

const round2 = (v: number): number => Math.round(v * 100) / 100
const pad = (n: number): string => String(n).padStart(2, '0')
/** 0..1, fixed for the same two numbers. */
function rnd(a: number, b: number): number {
  const x = Math.sin(a * 12.9898 + b * 78.233) * 43758.5453
  return x - Math.floor(x)
}
const hashOf = (s: string): number => [...s].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 9973, 7)

/** A granularity of GateX's trends. */
type Gran = 'day' | 'hour' | 'minute'

/** The buckets of a window as the server keys them: `YYYY-MM-DD`, `YYYY-MM-DD HH:00`, or by the minute `YYYY-MM-DD HH:mm`. */
export function bucketKeysOf(start: number, end: number, zone: string, hourly: boolean | Gran): string[] {
  const keys: string[] = []
  const w = wallOf(start, zone)
  if (hourly === 'minute') {
    for (let at = Math.floor(start / 60_000) * 60_000; at < end && keys.length < 1500; at += 60_000) keys.push(inputText(at, zone).replace('T', ' '))
  } else if (hourly === true || hourly === 'hour') {
    for (let at = wallToMs(w.y, w.mo, w.d, w.h, 0, zone); at < end && keys.length < 200; at += 3600_000) keys.push(`${dayText(at, zone)} ${pad(wallOf(at, zone).h)}:00`)
  } else {
    for (let i = 0; i < 100; i++) {
      const at = wallToMs(w.y, w.mo, w.d + i, 0, 0, zone)
      if (at >= end) break
      keys.push(dayText(at, zone))
    }
  }
  return [...new Set(keys)]
}

interface Bucket {
  start: string
  requests: number
  errors: number
  ttft: number | null
}

/** One account's buckets. `zero`: the account is known but did not serve or fail anything. */
function bucketsOf(model: string, a: Account, keys: string[], gran: Gran, zero: boolean): Bucket[] {
  const p = profileOf(model)
  const hourly = gran !== 'day'
  const per = (p.perDay / (gran === 'minute' ? 1440 : hourly ? 24 : 1)) * a.share
  const burstAt = Math.max(0, Math.floor(keys.length * 0.7))
  return keys.map((start, i) => {
    if (zero) return { start, requests: 0, errors: 0, ttft: null }
    const seed = a.id * 1000 + i
    // the day has a shape: quiet at night, busy by day (hourly, by the minute), a little unevenness by day (daily)
    const hour = hourly ? Number(start.slice(11, 13)) : 12
    const wave = hourly ? 0.35 + 1.1 * Math.max(0, Math.sin(((hour - 6) / 24) * Math.PI * 2 * 0.5 + 0.2)) : 0.8 + 0.4 * rnd(i, hashOf(model))
    if (a.onlyFails) return { start, requests: 0, errors: rnd(seed, 3) < 0.55 ? Math.round(3 + 9 * rnd(seed, 4)) : 0, ttft: null }
    const requests = Math.max(0, Math.round(per * wave * (0.75 + 0.5 * rnd(seed, 1))))
    let errors = Math.round(((requests * a.fail) / (1 - a.fail)) * (0.3 + 1.4 * rnd(seed, 2)))
    if (a.burst && i === burstAt && requests > 0) errors = Math.max(errors, Math.ceil(requests * 0.45))
    const streamed = !(a.noStream && rnd(seed, 5) < 0.4)
    return { start, requests, errors, ttft: requests > 0 && streamed ? Math.round(p.ttft * a.slow * (0.75 + 0.5 * rnd(seed, 6))) : null }
  })
}

/** A distribution around its median: the multipliers of the other percentiles (below 1 for a rate, whose percentiles run descending). */
function distOf(samples: number, p50: number, k: { avg: number; p75: number; p90: number; p95: number; p99: number }) {
  if (samples <= 0) return { samples: 0, avg: null, p50: null, p75: null, p90: null, p95: null, p99: null }
  const at = (m: number): number => round2(p50 * m)
  return { samples, avg: at(k.avg), p50: round2(p50), p75: at(k.p75), p90: at(k.p90), p95: at(k.p95), p99: at(k.p99) }
}

function statOf(model: string, a: Account, b: Bucket[], modelTokens: number) {
  const p = profileOf(model)
  const ok = availableNow()
  const requests = b.reduce((s, x) => s + x.requests, 0)
  const failed = b.reduce((s, x) => s + x.errors, 0)
  const f = 1 + 0.08 * (a.id % 3)
  const input = Math.round(requests * p.input * f)
  const cc = Math.round(requests * p.cacheCreation * f)
  const cr = Math.round(requests * p.cacheRead * f)
  const output = Math.round(requests * p.output * f)
  const prompt = input + cc + cr
  const cost = round2(requests * p.cost * f)
  const sq = Math.sqrt(a.slow)
  const ttftSamples = b.filter((x) => x.ttft !== null).reduce((s, x) => s + x.requests, 0)
  const streamed = Math.round(ttftSamples * 0.9)
  return {
    account_id: a.id,
    name: a.name,
    platform: a.platform,
    deleted: a.deleted,
    upstream_model: requests > 0 ? a.upstream : '',
    upstream_model_requests: requests,
    other_upstream_models: requests > 0 ? a.other : 0,
    requests,
    failed_attempts: ok ? failed : null,
    success_rate: ok && requests + failed > 0 ? requests / (requests + failed) : null,
    input_tokens: input,
    cache_creation_tokens: cc,
    cache_read_tokens: cr,
    output_tokens: output,
    prompt_tokens: prompt,
    total_tokens: prompt + output,
    token_share: modelTokens > 0 ? (prompt + output) / modelTokens : 0,
    cache_hit_rate: prompt > 0 ? cr / prompt : null,
    isl: requests > 0 ? round2(prompt / requests) : null,
    osl: requests > 0 ? round2(output / requests) : null,
    stream_requests: ttftSamples,
    ttft_censored: 0,
    incomplete: 0,
    usage_requests: requests,
    cost,
    actual_cost: round2(cost * 0.85),
    account_cost: round2(cost * 1.1),
    ttft: distOf(ttftSamples, p.ttft * a.slow, { avg: 1.15, p75: 1.35, p90: 1.9, p95: 2.5, p99: 4 }),
    tpot: distOf(streamed, p.tpot * sq, { avg: 1.05, p75: 1.1, p90: 1.25, p95: 1.4, p99: 1.8 }),
    output_rate: distOf(streamed, p.rate / sq, { avg: 0.97, p75: 0.88, p90: 0.72, p95: 0.62, p99: 0.45 }),
    duration: distOf(requests, p.duration * Math.pow(a.slow, 0.7), { avg: 1.2, p75: 1.3, p90: 1.9, p95: 2.4, p99: 3.5 }),
    // (a streamed bucket: every request of it has a first token)
    bar: b.map((x) => ({ start: x.start, requests: x.requests, errors: ok ? x.errors : null, ttft_ms: x.ttft, ttft_samples: x.ttft === null ? 0 : x.requests }))
  }
}

const info = () => ({ ...errorsInfo })

/** The accounts that serve a model and whether failures can be trusted, for the user performance mock (userPerformanceData.ts). */
export const mockServingAccounts = (model: string): Array<Pick<Account, 'id' | 'name' | 'platform' | 'deleted' | 'upstream' | 'other' | 'fail' | 'onlyFails'>> => accountsOf(model)
export const mockErrorsInfo = info

/** The accounts of the model with their buckets (those with nothing at all are left out, as the server does). */
function listed(model: string, keys: string[], gran: Gran) {
  const accounts = accountsOf(model)
  const all = accounts.map((a) => ({ a, b: bucketsOf(model, a, keys, gran, false) }))
  const tokens = (b: Bucket[]): number => {
    const p = profileOf(model)
    return b.reduce((s, x) => s + x.requests, 0) * (p.input + p.cacheCreation + p.cacheRead + p.output)
  }
  const modelTokens = all.reduce((s, x) => s + Math.round(tokens(x.b) * (1 + 0.08 * (x.a.id % 3))), 0)
  return { all, modelTokens }
}

export function modelProviders(model: string, known: boolean, start: number, end: number, zone: string, gran: Gran) {
  const keys = bucketKeysOf(start, end, zone, gran)
  const { all, modelTokens } = listed(model, keys, gran)
  const providers = known
    ? all
        .map(({ a, b }) => statOf(model, a, b, modelTokens))
        .filter((s) => s.requests > 0 || (s.failed_attempts ?? 0) > 0)
        .sort((x, y) => y.total_tokens - x.total_tokens || x.account_id - y.account_id)
    : []
  const served = providers.reduce((s, x) => s + x.requests, 0)
  const failedAttempts = providers.reduce((s, x) => s + (x.failed_attempts ?? 0), 0)
  const finalFailed = Math.round(served * 0.012)
  const ok = availableNow()
  return {
    model,
    granularity: gran,
    start: new Date(start).toISOString(),
    end: new Date(end).toISOString(),
    buckets: keys,
    errors: info(),
    model_availability: {
      requests: served,
      final_failed: ok ? finalFailed : null,
      recovered: ok ? Math.round(failedAttempts * 0.8) : null,
      rate: ok && served + finalFailed > 0 ? served / (served + finalFailed) : null
    },
    total_tokens: providers.reduce((s, x) => s + x.total_tokens, 0),
    providers
  }
}

/** The account of the model: its answer, an answer of zeros for a known account without traffic, or null for an unknown id. */
export function providerDetail(model: string, accountId: number, known: boolean, start: number, end: number, zone: string, gran: Gran) {
  const a = accountsOf(model).find((x) => x.id === accountId)
  if (!a) return null
  const keys = bucketKeysOf(start, end, zone, gran)
  const { all, modelTokens } = listed(model, keys, gran)
  const mine = all.find((x) => x.a.id === accountId)!
  const buckets = known ? mine.b : bucketsOf(model, a, keys, gran, true)
  const provider = statOf(model, a, buckets, modelTokens)
  const p = profileOf(model)
  const sq = Math.sqrt(a.slow)
  const trend = buckets.map((x, i) => ({
    start: x.start,
    requests: x.requests,
    errors: availableNow() ? x.errors : null,
    ttft_p50: x.ttft,
    ttft_p90: x.ttft === null ? null : round2(x.ttft * 1.8),
    output_rate_p50: x.ttft === null ? null : round2((p.rate / sq) * (0.9 + 0.2 * rnd(accountId, i + 7))),
    output_rate_p90: x.ttft === null ? null : round2((p.rate / sq) * 0.72 * (0.9 + 0.2 * rnd(accountId, i + 9))),
    duration_avg: x.requests > 0 ? round2(p.duration * Math.pow(a.slow, 0.7) * (0.9 + 0.2 * rnd(accountId, i + 11))) : null
  }))
  const requests = provider.requests
  const chains =
    requests === 0
      ? []
      : a.other > 0
        ? [
            { chain: `${model} → ${a.upstream}`, requests: Math.round(requests * 0.8) },
            { chain: `${model} → ${a.upstream}-preview`, requests: requests - Math.round(requests * 0.8) }
          ]
        : [{ chain: a.upstream === model ? model : `${model} → ${a.upstream}`, requests }]
  return { model, granularity: gran, start: new Date(start).toISOString(), end: new Date(end).toISOString(), buckets: keys, errors: info(), provider, mapping_chains: chains, trend }
}

export function activeMembers(zone: string, now = Date.now()) {
  const w = wallOf(now, zone)
  return { today_active: 9, yesterday_active: 14, month_active: 31, today: dayText(now, zone), month_start: `${w.y}-${pad(w.mo)}-01`, timezone: zone }
}

type ErrorClass = 'upstream' | 'upstream_429' | 'upstream_529' | 'platform' | 'client' | 'business_limited' | 'stream_failed' | 'stream_blocked'
type ClassCounts = Record<ErrorClass, number>
const ERROR_CLASSES: ErrorClass[] = ['upstream', 'upstream_429', 'upstream_529', 'platform', 'client', 'business_limited', 'stream_failed', 'stream_blocked']
const SLA_CLASSES: ErrorClass[] = ['upstream', 'upstream_429', 'upstream_529', 'platform', 'client']
const noClasses = (): ClassCounts => ({ upstream: 0, upstream_429: 0, upstream_529: 0, platform: 0, client: 0, business_limited: 0, stream_failed: 0, stream_blocked: 0 })
const sumOf = (c: ClassCounts, of: ErrorClass[] = ERROR_CLASSES): number => of.reduce((s, k) => s + c[k], 0)

/** What fails in an hour of traffic (each reason in the class and with the code the server would give it), on average. */
const ERROR_RECIPE: Array<{ reason: string; cls: ErrorClass; code: number; rate: number }> = [
  { reason: 'upstream_server_error', cls: 'upstream', code: 502, rate: 3 },
  { reason: 'upstream_rate_limited', cls: 'upstream_429', code: 429, rate: 2 },
  { reason: 'upstream_overloaded', cls: 'upstream_529', code: 529, rate: 0.7 },
  { reason: 'upstream_timeout', cls: 'upstream', code: 504, rate: 1 },
  { reason: 'upstream_auth', cls: 'upstream', code: 401, rate: 0.3 },
  { reason: 'no_available_account', cls: 'business_limited', code: 503, rate: 0.8 },
  { reason: 'no_available_account', cls: 'platform', code: 503, rate: 0.3 },
  { reason: 'platform_internal', cls: 'platform', code: 500, rate: 0.3 },
  { reason: 'client_closed', cls: 'platform', code: 499, rate: 0.4 },
  { reason: 'invalid_request', cls: 'client', code: 400, rate: 1 },
  { reason: 'user_limit', cls: 'business_limited', code: 429, rate: 1.6 },
  { reason: 'balance', cls: 'business_limited', code: 403, rate: 0.3 },
  { reason: 'model_not_found', cls: 'business_limited', code: 404, rate: 0.3 },
  // failed inside a stream that had started (HTTP 200): every account failed, the queue was full
  { reason: 'upstream_timeout', cls: 'stream_failed', code: 504, rate: 0.4 },
  { reason: 'user_limit', cls: 'stream_failed', code: 200, rate: 0.2 },
  { reason: 'content_blocked', cls: 'stream_blocked', code: 200, rate: 0.15 },
  { reason: 'other', cls: 'client', code: 418, rate: 0.1 }
]
/** The part of the errors of a model / a platform (claude-haiku-4-5 and gemini have none: an empty, available answer). */
const ERROR_SHARE: Record<string, number> = { 'claude-sonnet-4-5': 0.6, 'gpt-5': 0.4, anthropic: 0.6, openai: 0.4 }

/**
 * GET /gatex/admin/dashboard/error-summary (usage/error_summary.go): the errors of the window by class, by reason and
 * by minute, hour or day, the same numbers for the same buckets whatever the window around them (each bucket's from its
 * key); every third hour is a bad one. Unavailable: null counts, empty lists.
 */
export function errorSummary(start: number, end: number, zone: string, gran: Gran, f: { model?: string; platform?: string; groupId?: number } = {}) {
  const base = { start: new Date(start).toISOString(), end: new Date(end).toISOString(), granularity: gran, errors: info() }
  if (!availableNow()) return { ...base, total: null, sla: null, classes: null, recovered: null, reasons: [], trend: [] }
  let share = 1
  if (f.model) share *= ERROR_SHARE[f.model] ?? 0
  if (f.platform) share *= ERROR_SHARE[f.platform] ?? 0
  if (f.groupId) share *= 0.5
  const classes = noClasses()
  const recovered = { total: 0, upstream: 0, upstream_429: 0, upstream_529: 0 }
  const reasons = new Map<string, { key: string; count: number; sla: number; codes: Set<number>; classes: ClassCounts }>()
  const trend = bucketKeysOf(start, end, zone, gran).map((key) => {
    const h = hashOf(key)
    // a day is 24 hours of it, a minute a sixtieth of its hour; a bad hour fails five times as often
    const hours = gran === 'day' ? 24 : gran === 'hour' ? 1 : 1 / 60
    const bad = gran === 'day' || hashOf(`${key.slice(0, 13)}:00`) % 3 === 0
    // (a minute's share of an error is one now and then, by chance, not rounded away)
    const count = (x: number, salt: number): number => (gran === 'minute' ? Math.floor(x + rnd(h, salt)) : Math.round(x))
    const b = { start: key, total: 0, classes: noClasses(), recovered: 0 }
    ERROR_RECIPE.forEach((r, j) => {
      const n = count(r.rate * hours * (bad ? 2.5 : 0.5) * share * (0.4 + rnd(h, j + 1)), 60 + j)
      if (n <= 0) return
      b.classes[r.cls] += n
      classes[r.cls] += n
      const acc = reasons.get(r.reason) ?? { key: r.reason, count: 0, sla: 0, codes: new Set<number>(), classes: noClasses() }
      acc.count += n
      if (SLA_CLASSES.includes(r.cls)) acc.sla += n
      // an error answered 200 (inside a started stream) has no failing code of its own
      if (r.code >= 400) acc.codes.add(r.code)
      acc.classes[r.cls] += n
      reasons.set(r.reason, acc)
    })
    b.total = sumOf(b.classes)
    const rec = [502, 429, 529].map((code, j) => ({ code, n: count(hours * share * (bad ? 1.5 : 0.3) * rnd(h, 40 + j) * (code === 502 ? 2 : 1), 90 + j) }))
    for (const { code, n } of rec) {
      b.recovered += n
      recovered.total += n
      if (code === 429) recovered.upstream_429 += n
      else if (code === 529) recovered.upstream_529 += n
      else recovered.upstream += n
    }
    return b
  })
  const list = [...reasons.values()]
    .map((r) => ({ key: r.key, count: r.count, sla: r.sla, codes: [...r.codes].sort((a, b) => a - b), classes: r.classes }))
    .sort((a, b) => b.count - a.count || a.key.localeCompare(b.key))
  return { ...base, total: sumOf(classes), sla: sumOf(classes, SLA_CLASSES), classes, recovered, reasons: list, trend }
}

/* ---- GET /gatex/admin/dashboard/live: the requests in flight now (handlers_live.go, gatex/live/summary.go) ---- */

type LivePhase = 'queued' | 'waiting' | 'streaming' | 'stalled' | 'finishing'
interface LiveReq {
  model: string
  account: number
  stream: boolean
  /** Ago, in ms: the start, the first and the last output (null: none yet). */
  age: number
  firstOut: number | null
  lastOut: number | null
  frames: number
  terminal?: boolean
  gone?: boolean
  key: string
  /** The group of the key (platformData's groups: 41 the catalog's public group, 1 Claude 标准). */
  group: number
}
const STALL_MS = 60_000
const MIN = 60_000

/**
 * The scene: anthropic-backup (3) of claude-sonnet-4-5 has a backlog, requests waiting minutes for a first token and
 * streams that stopped; a few wait for a slot; anthropic-main and gpt-5 stream normally; nothing of claude-haiku-4-5.
 * Bob's key is in Claude 标准 (1), the others in the public group (41): the same model on the same accounts through two
 * groups.
 */
/**
 * Dev aids (`?mock_live=…`), to look at 实时在途 in the states the default scene does not reach:
 * - `idle`: nothing in flight;
 * - `busy`: a healthy crowd, six models on four accounts each, and more longest-running requests (40) than the server
 *   lists (20): the per-model table and the list both overflow their box;
 * - `stuck`: the default scene (stuck requests) answered by one instance, with both notes (Redis unreadable, requests
 *   beyond the publication cap).
 */
export type MockLiveScene = 'default' | 'idle' | 'busy' | 'stuck'
let liveMode: MockLiveScene = 'default'
export function setMockLiveScene(scene: MockLiveScene): void {
  liveMode = scene
}
export function setMockLiveIdle(idle: boolean): void {
  liveMode = idle ? 'idle' : 'default'
}
const BUSY_MODELS = ['claude-sonnet-4-5', 'gpt-5', 'claude-haiku-4-5', 'deepseek-v3.2', 'glm-4.6', 'qwen3-coder-plus']
const BUSY_VENDOR = ['anthropic', 'openai', 'anthropic', 'deepseek', 'zhipu', 'qwen']
/** The busy scene's accounts: 200 + model × 10 + n, four a model. */
const busyAccount = (id: number): string => (id >= 200 && id < 260 ? `${BUSY_VENDOR[Math.floor((id - 200) / 10)]}-pool-${(id % 10) + 1}` : '')

function busyScene(): LiveReq[] {
  const out: LiveReq[] = []
  BUSY_MODELS.forEach((model, m) => {
    for (let a = 0; a < 4; a++)
      for (let i = 0; i < 3; i++) {
        const age = (5 + m * 7 + a * 3 + i * 11) * 1000
        out.push({ model, account: 200 + m * 10 + a, stream: true, age, firstOut: age - 900 - i * 300, lastOut: 150 + i * 200, frames: 30 + a * 10 + i * 7, key: i % 2 ? 'Alice 主密钥' : 'Admin 密钥', group: 41 })
      }
  })
  return out
}

function liveScene(): LiveReq[] {
  const out: LiveReq[] = []
  if (liveMode === 'idle') return out
  if (liveMode === 'busy') return busyScene()
  const add = (n: number, f: (i: number) => Omit<LiveReq, 'group'>) => {
    for (let i = 0; i < n; i++) {
      const r = f(i)
      out.push({ ...r, group: r.key === 'Bob 密钥' ? 1 : 41 })
    }
  }
  const m = 'claude-sonnet-4-5'
  add(14, (i) => ({ model: m, account: 1, stream: true, age: 3000 + i * 900, firstOut: 2400 + i * 700, lastOut: 200 + (i % 4) * 150, frames: 40 + i * 6, key: 'Alice 主密钥' }))
  add(2, (i) => ({ model: m, account: 1, stream: true, age: 9000 + i * 1000, firstOut: 8000, lastOut: 0, frames: 300, terminal: true, key: 'Bob 密钥' }))
  add(9, (i) => ({ model: m, account: 3, stream: true, age: (2 + i * 4) * MIN, firstOut: null, lastOut: null, frames: 0, gone: i % 3 === 0, key: 'Alice 脚本' }))
  add(4, (i) => ({ model: m, account: 3, stream: true, age: (6 + i * 9) * MIN, firstOut: (6 + i * 9) * MIN - 4000, lastOut: (4 + i * 8) * MIN, frames: 12 + i * 5, key: 'Bob 密钥' }))
  add(3, (i) => ({ model: m, account: 0, stream: true, age: 20_000 + i * 35_000, firstOut: null, lastOut: null, frames: 0, key: 'Alice 主密钥' }))
  add(6, (i) => ({ model: 'gpt-5', account: 5, stream: true, age: 1500 + i * 2200, firstOut: 1100 + i * 1800, lastOut: 300, frames: 20 + i * 9, key: 'Admin 密钥' }))
  add(1, () => ({ model: 'gpt-5', account: 6, stream: false, age: 4200, firstOut: null, lastOut: null, frames: 0, key: 'Admin 密钥' }))
  return out
}

function livePhase(r: LiveReq): LivePhase {
  if (r.terminal) return 'finishing'
  if (r.lastOut !== null) return r.lastOut >= STALL_MS ? 'stalled' : 'streaming'
  return r.account > 0 ? 'waiting' : 'queued'
}
const pct = (sorted: number[], p: number): number | null => {
  if (sorted.length === 0) return null
  const pos = p * (sorted.length - 1)
  const lo = Math.floor(pos)
  const hi = Math.ceil(pos)
  return sorted[lo] + (sorted[hi] - sorted[lo]) * (pos - lo)
}
function liveCounts(reqs: LiveReq[]) {
  const ages = reqs.map((r) => r.age).sort((a, b) => a - b)
  const by = (p: LivePhase) => reqs.filter((r) => livePhase(r) === p).length
  const noOut = reqs.filter((r) => r.lastOut === null && !r.terminal)
  return {
    in_flight: reqs.length,
    stream: reqs.filter((r) => r.stream).length,
    queued: by('queued'),
    waiting: by('waiting'),
    streaming: by('streaming'),
    stalled: by('stalled'),
    finishing: by('finishing'),
    silent: by('stalled') + noOut.filter((r) => r.age >= STALL_MS).length,
    client_gone: reqs.filter((r) => r.gone).length,
    over_1m: ages.filter((a) => a >= MIN).length,
    over_5m: ages.filter((a) => a >= 5 * MIN).length,
    over_30m: ages.filter((a) => a >= 30 * MIN).length,
    age_p50_ms: pct(ages, 0.5),
    age_p90_ms: pct(ages, 0.9),
    age_p99_ms: pct(ages, 0.99),
    age_max_ms: ages.length ? ages[ages.length - 1] : null,
    oldest_without_output_ms: noOut.length ? Math.max(...noOut.map((r) => r.age)) : null
  }
}
const stats = (values: number[]) => {
  const v = [...values].sort((a, b) => a - b)
  return { sample_count: v.length, avg_ms: v.length ? v.reduce((s, x) => s + x, 0) / v.length : null, p50_ms: pct(v, 0.5), p90_ms: pct(v, 0.9), p95_ms: pct(v, 0.95), p99_ms: pct(v, 0.99) }
}

export function liveDashboard(model: string, windowMinutes: number, now = Date.now(), groupId = 0) {
  const reqs = liveScene().filter((r) => (!model || r.model === model) && (!groupId || r.group === groupId))
  const name = (id: number) => (id === 0 ? '' : (Object.values(ACCOUNTS).flat().find((a) => a.id === id)?.name ?? busyAccount(id)))
  const models = [...new Set(reqs.map((r) => r.model))]
    .map((m) => {
      const mine = reqs.filter((r) => r.model === m)
      const accounts = [...new Set(mine.map((r) => r.account))]
        .map((id) => ({ account_id: id, name: name(id), platform: id === 5 || id === 6 ? 'openai' : 'anthropic', deleted: false, concurrency: id === 0 ? null : mine.filter((r) => r.account === id).length, counts: liveCounts(mine.filter((r) => r.account === id)) }))
        .sort((a, b) => b.counts.in_flight - a.counts.in_flight || a.account_id - b.account_id)
      return { model: m, counts: liveCounts(mine), accounts }
    })
    .sort((a, b) => b.counts.in_flight - a.counts.in_flight || a.model.localeCompare(b.model))
  const oldest = [...reqs]
    .sort((a, b) => b.age - a.age)
    // the server lists 20 (live.OldestLimit); the busy scene lists more, to see the box scroll
    .slice(0, liveMode === 'busy' ? 40 : 20)
    .map((r) => ({
      instance: r.account === 5 ? 'gatex-1-3f9a2c1d' : 'gatex-0-8b1e6d47',
      model: r.model,
      path: '/v1/chat/completions',
      stream: r.stream,
      account_id: r.account,
      account_name: name(r.account),
      api_key_id: 11,
      api_key_name: r.key,
      user_id: 1002,
      phase: livePhase(r),
      started_at_ms: now - r.age,
      age_ms: r.age,
      ttft_ms: r.firstOut === null ? null : r.age - r.firstOut,
      since_output_ms: r.lastOut,
      output_frames: r.frames,
      client_gone: !!r.gone
    }))
  // The finished requests of the window: fine. With the in-flight ones (lower bounds) the backlog shows.
  const done = { ttft: [380, 420, 450, 510, 640, 720, 900], tpot: [8.8, 9.4, 10.1, 12], duration: [2100, 3400, 3900, 4600, 5200, 7800, 9100] }
  const streams = reqs.filter((r) => r.stream && !r.terminal)
  const ttftIn = streams.map((r) => (r.firstOut === null ? r.age : r.age - r.firstOut))
  const tpotIn = streams.filter((r) => r.firstOut !== null && r.frames >= 10).map((r) => (r.firstOut as number) / r.frames)
  const durIn = reqs.map((r) => r.age)
  return {
    at: new Date(now).toISOString(),
    ...(liveMode === 'stuck'
      ? { scope: 'local', instances: 1, unpublished: 1234, warning: 'other instances unavailable: dial tcp 10.0.0.7:6379: connection refused' }
      : { scope: 'cluster', instances: 2, unpublished: 0 }),
    stall_after_ms: STALL_MS,
    model,
    group_id: groupId,
    window_minutes: windowMinutes,
    totals: liveCounts(reqs),
    models,
    oldest,
    latency: {
      start: new Date(now - windowMinutes * MIN).toISOString(),
      end: new Date(now).toISOString(),
      completed: { ttft: stats(done.ttft), tpot: stats(done.tpot), duration: stats(done.duration) },
      with_in_flight: { ttft: stats([...done.ttft, ...ttftIn]), tpot: stats([...done.tpot, ...tpotIn]), duration: stats([...done.duration, ...durIn]) },
      completed_requests: done.duration.length,
      stream_requests: done.ttft.length,
      ttft_censored: 0,
      incomplete: 0,
      in_flight_ttft_censored: streams.filter((r) => r.firstOut === null).length
    }
  }
}

