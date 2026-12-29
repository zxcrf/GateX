import type { CanonicalizeMode, CanonicalizeSettings } from '../canonicalize'

interface CanonicalizeMockCtx {
  actor: (config: { headers: unknown }) => { platform: boolean }
  fail: (status: number, reason: string, message: string) => never
}

let state: CanonicalizeSettings = { mode: 'off', api_key_ids: [] }

export function resetCanonicalizeData(): void {
  state = { mode: 'off', api_key_ids: [] }
}

export function setMockCanonicalizeSettings(next: Partial<CanonicalizeSettings>): void {
  state = { ...state, ...next, api_key_ids: [...(next.api_key_ids ?? state.api_key_ids)] }
}

function normalizeIDs(raw: unknown): number[] {
  if (!Array.isArray(raw)) return []
  const set = new Set<number>()
  for (const item of raw) {
    const n = Number(item)
    if (Number.isInteger(n) && n > 0) set.add(n)
  }
  return Array.from(set).sort((a, b) => a - b)
}

export function canonicalizeRoutes(ctx: CanonicalizeMockCtx) {
  const requirePlatform = (c: { headers: unknown }) => {
    if (!ctx.actor(c).platform) ctx.fail(403, 'GATEX_PLATFORM_ONLY', 'platform administrator only')
  }

  return {
    'GET /gatex/admin/canonicalize-tool-args': (c: { headers: unknown }): CanonicalizeSettings => {
      requirePlatform(c)
      return { ...state, api_key_ids: [...state.api_key_ids] }
    },
    'PUT /gatex/admin/canonicalize-tool-args': (c: { headers: unknown }, body: unknown): CanonicalizeSettings => {
      requirePlatform(c)
      const payload = (body ?? {}) as { mode?: unknown; api_key_ids?: unknown }
      const rawMode = String(payload.mode ?? '').trim()
      if (rawMode !== 'off' && rawMode !== 'allowlist' && rawMode !== 'all') {
        ctx.fail(400, 'GATEX_INVALID_REQUEST', 'invalid mode: must be off, allowlist or all')
      }
      const mode = rawMode as CanonicalizeMode
      const ids = normalizeIDs(payload.api_key_ids)
      if (mode === 'allowlist' && ids.length === 0) {
        ctx.fail(400, 'GATEX_INVALID_REQUEST', 'api_key_ids must not be empty when mode is allowlist')
      }
      state = { mode, api_key_ids: ids }
      return { ...state, api_key_ids: [...state.api_key_ids] }
    }
  }
}
