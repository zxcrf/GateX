/**
 * The platform-wide dashboard: upstream's admin dashboard endpoints, unchanged (platform administrator only;
 * backend/internal/handler/admin/dashboard_handler.go, mirrors frontend/src/api/admin/dashboard.ts).
 * Dates are `YYYY-MM-DD` read in the `timezone` http.ts adds to every GET; the end day is inclusive.
 */
import { withZone } from '@/utils/serverZone'
import { http } from './http'

/** usagestats.DashboardStats: the fields the cards use. */
export interface PlatformStats {
  total_users: number
  today_new_users: number
  /** Users with a request today. */
  active_users: number
  stats_updated_at: string
  stats_stale: boolean
  total_api_keys: number
  active_api_keys: number
  total_accounts: number
  normal_accounts: number
  error_accounts: number
  ratelimit_accounts: number
  overload_accounts: number
  total_requests: number
  total_tokens: number
  total_cost: number
  total_actual_cost: number
  today_requests: number
  today_tokens: number
  today_cost: number
  today_actual_cost: number
  average_duration_ms: number
  /** Average per minute over the last five minutes. */
  rpm: number
  tpm: number
}

export interface PlatformTrendPoint {
  /** `YYYY-MM-DD`, or `YYYY-MM-DD HH:00` by hour (GateX's read of the same points, by the minute: `YYYY-MM-DD HH:mm`). */
  date: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number
  actual_cost: number
}

/** usagestats.ModelStat (by the model the caller asked for). */
export interface PlatformModelStat {
  model: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number
  actual_cost: number
}

/** usagestats.APIKeyUsageTrendPoint: one key's requests and tokens in one bucket. */
export interface PlatformKeyTrendPoint {
  date: string
  api_key_id: number
  key_name: string
  requests: number
  tokens: number
}

/** Whole days, the end day INCLUDED (upstream's parseTimeRange reads nothing finer than `start_date`/`end_date`). */
export interface DashboardRange {
  start_date: string
  end_date: string
}

/** The filters upstream's trend and model reads share. `model` only narrows the trend: the model split ignores it. */
export interface DashboardScope {
  user_id?: number
  api_key_id?: number
  model?: string
}

export async function getPlatformStats(signal?: AbortSignal): Promise<PlatformStats> {
  return (await http.get<PlatformStats>('/admin/dashboard/stats', { signal })).data
}

export async function getPlatformTrend(p: DashboardRange & DashboardScope & { granularity: 'day' | 'hour' }, signal?: AbortSignal): Promise<PlatformTrendPoint[]> {
  return (await http.get<{ trend: PlatformTrendPoint[] | null }>('/admin/dashboard/trend', { params: withZone(p), signal })).data.trend ?? []
}

/** The keys of one upstream user (GET /admin/users/:id/api-keys): only what a filter needs. The key itself is never read here. */
export interface UserKeyOption {
  id: number
  name: string
  status: string
}

/** Every key of the user, 100 at a time (the server pages this list). */
export async function listUserKeys(userId: number, signal?: AbortSignal): Promise<UserKeyOption[]> {
  const out: UserKeyOption[] = []
  for (let page = 1; page <= 20; page++) {
    const { data } = await http.get<{ items: Array<UserKeyOption & Record<string, unknown>> | null; total: number }>(`/admin/users/${userId}/api-keys`, { params: { page, page_size: 100 }, signal })
    const items = data.items ?? []
    out.push(...items.map((k) => ({ id: k.id, name: k.name, status: k.status })))
    if (items.length === 0 || out.length >= data.total) break
  }
  return out
}

