/**
 * Mock of GET /gatex/admin/dashboard/users/:id/performance (backend usage/user_performance.go): one user's experience
 * over the request rows of dashboardData.ts, overall and per route (a model and the account that served it).
 *
 * The rows have no account: each is put on one of the accounts providersData.ts has for its model, by its hour (the
 * same row always on the same account), so a user's model spreads over several routes with different times. The
 * figures follow the server's rules: TTFT over the rows with a first token, TPOT and rate over the streamed rows with
 * at least 10 output tokens, the shape (ISL, prefill ISL, OSL) over the rows with usage, percentiles interpolated. The
 * failures are made up per account (its failure share), an account that only fails is a route of its own, and all of
 * them are null when the provider mock says errors are unavailable (setMockProviderErrors).
 */
import type { Dist, PerfStat, UserPerformance, UserPerfRoute } from '../dashboardAdmin'
import type { Row } from './dashboardData'
import { mockErrorsInfo, mockServingAccounts } from './providersData'

const round2 = (v: number): number => Math.round(v * 100) / 100
const PCT = [0.5, 0.75, 0.9, 0.95, 0.99] as const

/** percentile_cont over sorted values (linear interpolation). */
function at(sorted: number[], p: number): number | null {
  if (sorted.length === 0) return null
  const i = p * (sorted.length - 1)
  const lo = Math.floor(i)
  const hi = Math.ceil(i)
  return round2(sorted[lo] + (sorted[hi] - sorted[lo]) * (i - lo))
}

/** A distribution; `desc` sorts faster first (the rate). */
function dist(values: number[], desc = false): Dist {
  const sorted = [...values].sort((a, b) => (desc ? b - a : a - b))
  const [p50, p75, p90, p95, p99] = PCT.map((p) => at(sorted, p))
  return { samples: sorted.length, avg: sorted.length ? round2(sorted.reduce((s, v) => s + v, 0) / sorted.length) : null, p50, p75, p90, p95, p99 }
}

const sum = (list: Row[], f: (r: Row) => number): number => list.reduce((s, r) => s + f(r), 0)
const hasUsage = (r: Row): boolean => r.input + r.output + r.cacheCreation + r.cacheRead > 0
const tpotSample = (r: Row): boolean => r.stream && r.ttft > 0 && r.output >= 10 && r.duration > r.ttft

function stat(list: Row[]): PerfStat {
  const input = sum(list, (r) => r.input)
  const cc = sum(list, (r) => r.cacheCreation)
  const cr = sum(list, (r) => r.cacheRead)
  const output = sum(list, (r) => r.output)
  const used = list.filter(hasUsage)
  const per = (v: number): number | null => (used.length ? round2(v / used.length) : null)
  const samples = list.filter(tpotSample)
  return {
    requests: list.length,
    input_tokens: input,
    cache_creation_tokens: cc,
    cache_read_tokens: cr,
    output_tokens: output,
    prompt_tokens: input + cc + cr,
    prefill_tokens: input + cc,
    total_tokens: input + cc + cr + output,
    cache_hit_rate: input + cc + cr > 0 ? cr / (input + cc + cr) : null,
    actual_cost: round2(sum(list, (r) => r.actual)),
    isl: per(input + cc + cr),
    prefill_isl: per(input + cc),
    osl: per(output),
    isl_dist: dist(used.map((r) => r.input + r.cacheCreation + r.cacheRead)),
    prefill_isl_dist: dist(used.map((r) => r.input + r.cacheCreation)),
    osl_dist: dist(used.map((r) => r.output)),
    stream_requests: list.filter((r) => r.stream).length,
    ttft_censored: 0,
    incomplete: 0,
    usage_requests: used.length,
    ttft: dist(list.filter((r) => r.ttft > 0).map((r) => r.ttft)),
    tpot: dist(samples.map((r) => (r.duration - r.ttft) / r.output)),
    output_rate: dist(
      samples.map((r) => (r.output * 1000) / (r.duration - r.ttft)),
      true
    ),
    duration: dist(list.filter((r) => r.duration > 0).map((r) => r.duration))
  }
}

/** The user's experience over `list` (the user's rows of the window, already narrowed by key and model). */
export function userPerformance(userId: number, list: Row[], start: number, end: number): UserPerformance {
  const errors = mockErrorsInfo()
  const ok = errors.available
  const routes = new Map<string, { model: string; account: ReturnType<typeof mockServingAccounts>[number]; rows: Row[] }>()
  for (const r of list) {
    const serving = mockServingAccounts(r.model).filter((a) => !a.onlyFails)
    const a = serving[Math.floor(r.at / 3_600_000) % serving.length]
    const k = `${r.model}|${a.id}`
    if (!routes.has(k)) routes.set(k, { model: r.model, account: a, rows: [] })
    routes.get(k)!.rows.push(r)
  }
  // An account of a model the user used that only fails: a route of its own.
  for (const model of new Set(list.map((r) => r.model))) {
    for (const a of mockServingAccounts(model).filter((x) => x.onlyFails)) routes.set(`${model}|${a.id}`, { model, account: a, rows: [] })
  }
  let failedAll = 0
  const out: UserPerfRoute[] = [...routes.values()].map(({ model, account: a, rows }) => {
    const s = stat(rows)
    const failed = a.onlyFails ? 2 : Math.round((rows.length * a.fail) / (1 - a.fail) + (a.fail > 0.05 ? 1 : 0))
    failedAll += failed
    return {
      ...s,
      model,
      account_id: a.id,
      name: a.name,
      platform: a.platform,
      deleted: a.deleted,
      upstream_model: rows.length ? a.upstream || model : '',
      other_upstream_models: rows.length ? a.other : 0,
      failed_attempts: ok ? failed : null,
      success_rate: ok && rows.length + failed > 0 ? rows.length / (rows.length + failed) : null
    }
  })
  out.sort((x, y) => y.total_tokens - x.total_tokens || y.requests - x.requests || x.model.localeCompare(y.model) || x.account_id - y.account_id)
  // Most failed attempts were recovered by the next account; a third of them reached the user.
  const finalFailed = Math.floor(failedAll / 3)
  return {
    user_id: userId,
    start: new Date(start).toISOString(),
    end: new Date(end).toISOString(),
    errors,
    availability: {
      requests: list.length,
      final_failed: ok ? finalFailed : null,
      recovered: ok ? failedAll - finalFailed : null,
      rate: ok && list.length + finalFailed > 0 ? list.length / (list.length + finalFailed) : null
    },
    overall: stat(list),
    routes: out
  }
}
