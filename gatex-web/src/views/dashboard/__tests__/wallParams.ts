import { getZone } from '@/utils/serverZone'
import { inputText } from '@/utils/zoned'

/** An RFC 3339 instant (`2026-11-20T09:00:00+08:00`) as the wall clock of the dashboard's zone shows it (`2026-11-20T09:00`); anything else as it is. */
export const wallText = (v: unknown): unknown => (typeof v === 'string' && /T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(v) ? inputText(Date.parse(v), getZone()) : v)

/**
 * A captured GateX dashboard read with its window on the wall clock: gatexWindow sends each end as RFC 3339 with the
 * zone's offset; the specs name windows as the page shows them. (The format itself is pinned in DashboardZone.spec.)
 */
export function onWall<T extends { params: Record<string, unknown> }>(c: T): T {
  const params = { ...c.params }
  for (const k of ['start_time', 'end_time']) if (k in params) params[k] = wallText(params[k])
  return { ...c, params }
}
