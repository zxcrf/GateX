/**
 * The usage audit (用量审计, GATEX backend internal/gatex/audit, httpapi/handlers_audit.go): the token-farming audit of
 * docs/gatex/audit-tokenmaxxing.md, platform administrator only. A run reads the request log of a window, groups the
 * requests into traffic sources by a content fingerprint, ranks them and has a private model judge the top ones.
 */
import { http } from './http'

const BASE = '/gatex/admin/usage-audit'

/** The settings as answered: the model's key replaced by whether one is set. */
export interface UsageAuditSettings {
  llm_base_url: string
  llm_model: string
  llm_api_key_set: boolean
  samples: number
  top: number
  min_score: number
  biggest: number
  max_docs: number
  schedule_enabled: boolean
  /** Beijing time: the run of the day before is queued at this hour. */
  schedule_hour: number
  /** Days a finished run is kept (counted from the end of its window), with its sources (1–3650). */
  keep_days: number
  /** Days a run keeps its request ids, what the call list's 审计结论 filter reads (1–keep_days). */
  keep_request_days: number
  /** A model is set: runs ask it. */
  reviewable: boolean
}

/**
 * A write of the settings: every field; `llm_api_key` absent keeps the stored key (only while the address keeps its
 * scheme and host: see sameOrigin), '' clears it.
 */
export type UsageAuditSettingsInput = Omit<UsageAuditSettings, 'llm_api_key_set' | 'reviewable'> & { llm_api_key?: string }

export interface UsageAuditState {
  /** The request log is on: runs can read it. */
  available: boolean
  settings: UsageAuditSettings
}

export type AuditRunStatus = 'queued' | 'running' | 'done' | 'failed' | 'cancelled'

export interface AuditRun {
  id: number
  status: AuditRunStatus
  trigger: 'manual' | 'schedule'
  window_start: string
  window_end: string
  created_by: number | null
  created_at: string
  started_at: string | null
  finished_at: string | null
  cancel_requested: boolean
  settings: { model: string; samples: number; top: number; min_score: number; biggest: number; max_docs: number; review: boolean }
  docs_read: number
  docs_parsed: number
  sources: number
  candidates: number
  /** Sources the model judged (farming, suspicious or legit). */
  reviewed: number
  /** Sources whose review failed (model unreachable, samples gone). */
  review_errors: number
  farming: number
  suspicious: number
  /** max_docs cut the window short. */
  truncated: boolean
  error: string
  /** When the retention deleted the run's request ids: the call list's 审计结论 filter no longer finds its calls. */
  requests_purged_at: string | null
}

export type AuditVerdict = 'farming' | 'suspicious' | 'legit' | 'error'

export interface AuditSourceStats {
  gap_cv: number | null
  hours: number
  night: number
  dup: number
  repetitive: number
  maxed_out: number
  long_demand: number
  agentic: number
  scripted: number
}

export interface AuditSource {
  id: number
  run_id: number
  fingerprint: string
  requests: number
  out_share: number
  avg_out: number
  score: number
  /** The signals behind the score, in words (定时发送, 回答重复, …). */
  flags: string[]
  stats: AuditSourceStats
  model: string
  client: string
  first_at: string
  last_at: string
  samples: Array<{ id: string; at: string }>
  candidate: boolean
  allowlisted: boolean
  verdict: AuditVerdict | null
  confidence: number | null
  reasons: string[]
  review_model: string
  reviewed_at: string | null
}

export type AuditSourceView = 'candidates' | 'all' | 'farming' | 'suspicious' | 'legit' | 'unreviewed'

export interface AuditAllowEntry {
  fingerprint: string
  note: string
  created_by: number | null
  created_at: string
}

export async function getUsageAudit(signal?: AbortSignal): Promise<UsageAuditState> {
  return (await http.get<UsageAuditState>(BASE, { signal })).data
}

export async function setUsageAuditSettings(input: UsageAuditSettingsInput): Promise<UsageAuditState> {
  return (await http.put<UsageAuditState>(`${BASE}/settings`, input)).data
}

/** Checks that the model of the form answers (a key left out is the stored one); nothing is saved. */
export async function testUsageAuditModel(input: UsageAuditSettingsInput): Promise<void> {
  await http.post(`${BASE}/settings/test`, input)
}

export async function listAuditRuns(p: { limit?: number; before_id?: number } = {}, signal?: AbortSignal): Promise<{ runs: AuditRun[]; has_more: boolean }> {
  const data = (await http.get<{ runs: AuditRun[] | null; has_more: boolean }>(`${BASE}/runs`, { params: p, signal })).data
  return { runs: data.runs ?? [], has_more: data.has_more }
}

/** Queues a run over [start, end) (ISO instants; at most 31 days, not in the future). */
export async function createAuditRun(start: string, end: string): Promise<AuditRun> {
  return (await http.post<AuditRun>(`${BASE}/runs`, { start, end })).data
}

export async function getAuditRun(id: number, signal?: AbortSignal): Promise<AuditRun> {
  return (await http.get<AuditRun>(`${BASE}/runs/${id}`, { signal })).data
}

export async function cancelAuditRun(id: number): Promise<AuditRun> {
  return (await http.post<AuditRun>(`${BASE}/runs/${id}/cancel`)).data
}

export async function listAuditSources(runId: number, view: AuditSourceView, signal?: AbortSignal): Promise<AuditSource[]> {
  return (await http.get<{ sources: AuditSource[] | null }>(`${BASE}/runs/${runId}/sources`, { params: { view }, signal })).data.sources ?? []
}

/** Asks the model about one source again, with its stored samples (synchronous: it can take a minute). */
export async function reviewAuditSource(runId: number, sourceId: number): Promise<AuditSource> {
  return (await http.post<AuditSource>(`${BASE}/runs/${runId}/sources/${sourceId}/review`, undefined, { timeout: 200000 })).data
}

export async function listAuditAllowlist(signal?: AbortSignal): Promise<AuditAllowEntry[]> {
  return (await http.get<{ entries: AuditAllowEntry[] | null }>(`${BASE}/allowlist`, { signal })).data.entries ?? []
}

/** Marks a fingerprint as known business: never sent for review again. */
export async function allowAuditFingerprint(fingerprint: string, note: string): Promise<AuditAllowEntry> {
  return (await http.put<AuditAllowEntry>(`${BASE}/allowlist/${fingerprint}`, { note })).data
}

export async function disallowAuditFingerprint(fingerprint: string): Promise<void> {
  await http.delete(`${BASE}/allowlist/${fingerprint}`)
}

/**
 * Two model addresses name the same scheme and host: the server sends the stored key only to the address it was saved
 * with, so moving the address to another host drops the key unless a new one is typed.
 */
export function sameOrigin(a: string, b: string): boolean {
  try {
    const x = new URL(a.trim())
    const y = new URL(b.trim())
    return x.host !== '' && x.protocol === y.protocol && x.host === y.host
  } catch {
    return false
  }
}
