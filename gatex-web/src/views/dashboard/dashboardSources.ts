/**
 * Where the dashboard's model split and token trend are read from, in one place.
 *  - The model split is GateX's `/gatex/admin/dashboard/models`: the window to the minute, grouped by the raw model
 *    column, with the same filters (user, API key, model) as the latency reads. The figures of the window (requests,
 *    tokens) are the sum of its rows, so they are exactly the window's.
 *  - The token trend by day or hour is still upstream's (whole days; hourly buckets are cut to the window by
 *    `windowTrend`). By the minute it is GateX's `/gatex/admin/dashboard/usage-trend`: upstream's own query and points
 *    (requests, the four token kinds, cost), read to the minute, keyed `YYYY-MM-DD HH:mm` like the latency trend. That
 *    read answers by day and hour too: moving those to it is a change of this body alone.
 * A source changes in its body here and no page changes.
 */
import { getPlatformTrend, type DashboardScope, type PlatformModelStat, type PlatformTrendPoint } from '@/api/adminDashboard'
import { getModelStats, getUsageTrend, type DashboardFilter } from '@/api/dashboardAdmin'
import { gatexWindow, upstreamDays, type DashRange, type Granularity } from './dashboardRange'

type Window = Pick<DashRange, 'start' | 'end'>

/** The tokens of the window by bucket. Hourly answers cover whole days: cut them with `windowTrend` (a minute answer is the window's already). */
export const readTrend = (range: Window, scope: DashboardScope, granularity: Granularity, signal?: AbortSignal): Promise<PlatformTrendPoint[]> =>
  granularity === 'minute' ? getUsageTrend({ ...gatexWindow(range), ...scope, granularity }, signal) : getPlatformTrend({ ...upstreamDays(range), ...scope, granularity }, signal)

/** The model split of the window (and, summed, its totals). */
export const readModels = (range: Window, scope: DashboardFilter, signal?: AbortSignal): Promise<PlatformModelStat[]> => getModelStats({ ...gatexWindow(range), ...scope }, signal)
