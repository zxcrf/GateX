/**
 * Tracks the offset between the server's clock and the browser's `Date.now()`.
 *
 * `RequestLogger` emits `X-Server-Time` (Unix milliseconds) when the server
 * receives each request, and CORS exposes both `X-Server-Time` and `Date`.
 * Using the request start timestamp (`startedAt`) as the client reference for
 * `X-Server-Time` keeps the estimated offset immune to slow response bodies.
 * When `X-Server-Time` is absent (for example, static or proxy responses that
 * only carry HTTP `Date`), falls back to `Date` plus 1s to compensate for RFC
 * 7231 one-second downward truncation.
 */
export const CLOCK_RESYNC_THRESHOLD_MS = 1000

let offsetMs = 0
let synced = false

export const hasServerClock = (): boolean => synced

export const serverClockOffsetMs = (): number => offsetMs

export const serverNow = (clientNow = Date.now()): Date => new Date(clientNow + offsetMs)

export function resetServerClock(): void {
  offsetMs = 0
  synced = false
}

function readHeader(headers: unknown, name: string): string {
  if (!headers || typeof headers !== 'object') return ''
  const h = headers as Record<string, unknown> & { get?: (key: string) => unknown }
  if (typeof h.get === 'function') {
    const v = h.get(name)
    if (v != null) return String(v).trim()
  }
  const target = name.toLowerCase()
  for (const [k, v] of Object.entries(h)) {
    if (k.toLowerCase() === target && v != null) return String(v).trim()
  }
  return ''
}

export function recordServerClock(headers: unknown, opts?: { startedAt?: number; receivedAt?: number }): boolean {
  const receivedAt = opts?.receivedAt ?? Date.now()
  const rawServerTime = readHeader(headers, 'x-server-time')
  if (/^\d{10,16}$/.test(rawServerTime)) {
    const serverMs = Number(rawServerTime)
    if (Number.isFinite(serverMs)) {
      const refMs =
        typeof opts?.startedAt === 'number' && Number.isFinite(opts.startedAt) && opts.startedAt <= receivedAt
          ? opts.startedAt
          : receivedAt
      offsetMs = serverMs - refMs
      synced = true
      return true
    }
  }

  const rawDate = readHeader(headers, 'date')
  if (rawDate) {
    const dateMs = Date.parse(rawDate)
    if (Number.isFinite(dateMs)) {
      offsetMs = dateMs + 1000 - receivedAt
      synced = true
      return true
    }
  }

  return false
}
