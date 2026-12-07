/**
 * The draft form of the 模型目录 drawer: what the admin types (token prices per million tokens, as upstream's
 * channel page shows them) and what the server stores (per token, service/channel.go). Pure functions, no UI.
 *
 * Access is not here: it is the model's, not the draft's (a row action, applied at once).
 */
import type {
  BillingMode,
  CatalogCandidate,
  CatalogDetail,
  CatalogPrices,
  CatalogVersion,
  CreateCatalogBody,
  ModelType,
  SourceBody,
  SourceRole,
  UpdateCatalogBody
} from '@/api/catalog'

/** Token price keys, in the order the form shows them. */
export const TOKEN_PRICE_KEYS = ['input_price', 'output_price', 'cache_write_price', 'cache_read_price'] as const
export type TokenPriceKey = (typeof TOKEN_PRICE_KEYS)[number]

/** Bounds of the server (catalog.MaxTokenPrice per token = 1000 per million; MaxRequestPrice). */
export const MAX_MTOK_PRICE = 1000
export const MAX_REQUEST_PRICE = 1000

/** catalog.codeRe: no ':' (Gemini's models/{model}:method); '/' is refused on gemini only (validCode). */
export const CODE_RE = /^[a-z0-9][a-z0-9._/-]{0,127}$/

export interface SourceRow {
  account_id: number
  upstream_model: string
  enabled: boolean
  source_role: SourceRole
  fallback_priority: string
}

export interface CatalogForm {
  code: string
  platform: string
  display_name: string
  vendor: string
  model_type: ModelType
  context_window: string
  description: string
  billing_mode: BillingMode
  /** Per million tokens, as typed. */
  token: Record<TokenPriceKey, string>
  /** USD per request, as typed. */
  per_request: string
  sources: SourceRow[]
}

export function blankForm(platform = 'openai'): CatalogForm {
  return {
    code: '',
    platform,
    display_name: '',
    vendor: '',
    model_type: 'chat',
    context_window: '',
    description: '',
    billing_mode: 'token',
    token: { input_price: '', output_price: '', cache_write_price: '', cache_read_price: '' },
    per_request: '',
    sources: []
  }
}

/**
 * Moves the decimal point of a decimal string by `by` places, as text: no binary arithmetic, so nothing is
 * rounded. ("2.5e-6", 6) -> "2.5"; ("1.25", -6) -> "0.00000125".
 */
function shiftText(s: string, by: number): string {
  const [m, e = '0'] = s.toLowerCase().split('e')
  const dot = m.indexOf('.')
  let digits = m.replace('.', '')
  let point = (dot < 0 ? m.length : dot) + Number(e) + by
  while (digits.length > 1 && digits[0] === '0') {
    digits = digits.slice(1)
    point--
  }
  if (/^0*$/.test(digits)) return '0'
  let out: string
  if (point <= 0) out = `0.${'0'.repeat(-point)}${digits}`
  else if (point >= digits.length) out = digits + '0'.repeat(point - digits.length)
  else out = `${digits.slice(0, point)}.${digits.slice(point)}`
  return out.includes('.') ? out.replace(/0+$/, '').replace(/\.$/, '') : out
}

/**
 * Per token -> per million tokens (2.5e-6 -> "2.5"). String(v) is the shortest decimal that reads back as v; it is
 * shifted as text, so the page shows exactly that decimal, all 17 significant digits if it has them (multiplying
 * by 1e6 adds float noise; rounding to 12 digits would rewrite the price).
 */
export function perTokenToMTok(v: number | undefined): string {
  if (v === undefined || v === null) return ''
  return shiftText(String(v), 6)
}

/**
 * Per million tokens, as typed -> per token; "" -> undefined. The typed decimal is shifted as text and read once,
 * so an unchanged field sends back exactly the price it was opened with.
 */
export function mTokToPerToken(s: string): number | undefined {
  const t = s.trim()
  if (t === '') return undefined
  return Number(shiftText(t, -6))
}

/** The draft the drawer edits: the draft version, else the published one (the server copies it on save). */
export function editedVersion(d: CatalogDetail): CatalogVersion | null {
  return d.draft ?? d.published
}

export function formFromDetail(d: CatalogDetail): CatalogForm {
  const v = editedVersion(d)
  const f = blankForm(d.platform)
  f.code = d.code
  if (!v) return f
  f.display_name = v.display_name
  f.vendor = v.vendor
  f.model_type = v.model_type
  f.context_window = v.context_window ? String(v.context_window) : ''
  f.description = v.description
  f.billing_mode = v.billing_mode
  for (const k of TOKEN_PRICE_KEYS) f.token[k] = perTokenToMTok(v.prices[k])
  f.per_request = v.prices.per_request_price === undefined ? '' : String(v.prices.per_request_price)
  f.sources = v.sources.map((s) => {
    const role: SourceRole = s.source_role === 'fallback' ? 'fallback' : 'primary'
    return {
      account_id: s.account_id,
      upstream_model: s.upstream_model,
      enabled: s.enabled,
      source_role: role,
      fallback_priority: role === 'fallback' && s.fallback_priority ? String(s.fallback_priority) : ''
    }
  })
  return f
}

export type FormErrors = Partial<Record<string, string>>

/** Message keys under `catalogAdmin.error`; empty = valid. */
export function validateForm(f: CatalogForm): FormErrors {
  const e: FormErrors = {}
  const code = f.code.trim().toLowerCase()
  if (!code) e.code = 'codeRequired'
  else if (!CODE_RE.test(code)) e.code = 'codeInvalid'
  else if (f.platform === 'gemini' && code.includes('/')) e.code = 'codeSlashGemini'
  if (!f.platform) e.platform = 'platformRequired'
  if (f.display_name.trim().length > 100) e.display_name = 'tooLong100'
  if (f.vendor.trim().length > 64) e.vendor = 'tooLong64'
  if (f.description.trim().length > 2000) e.description = 'tooLong2000'
  const cw = f.context_window.trim()
  if (cw !== '' && !(/^\d+$/.test(cw) && Number(cw) <= 100_000_000)) e.context_window = 'contextInvalid'
  if (f.billing_mode === 'token') {
    for (const k of TOKEN_PRICE_KEYS) {
      if (!validPrice(f.token[k], MAX_MTOK_PRICE)) e[k] = 'priceInvalid'
    }
  } else if (!validPrice(f.per_request, MAX_REQUEST_PRICE)) {
    e.per_request_price = 'priceInvalid'
  }
  const seen = new Set<number>()
  f.sources.forEach((s, i) => {
    const m = s.upstream_model.trim()
    if (!m || /\s/.test(m) || m.length > 200) e[`source.${i}`] = 'upstreamInvalid'
    if (seen.has(s.account_id)) e[`source.${i}`] = 'sourceDuplicate'
    if (s.source_role === 'fallback' && s.fallback_priority.trim() !== '') {
      const p = s.fallback_priority.trim()
      if (!/^\d+$/.test(p) || Number(p) > 10000) e[`source.${i}.priority`] = 'fallbackPriorityInvalid'
    }
    seen.add(s.account_id)
  })
  return e
}

/** A plain non-negative decimal (stored prices are shown as plain decimals too, never with an exponent). */
function validPrice(s: string, max: number): boolean {
  const t = s.trim()
  if (t === '') return true
  if (!/^\d+(\.\d+)?$/.test(t)) return false
  const n = Number(t)
  return Number.isFinite(n) && n >= 0 && n <= max
}

function pricesOf(f: CatalogForm): CatalogPrices {
  const p: CatalogPrices = {}
  if (f.billing_mode === 'token') {
    for (const k of TOKEN_PRICE_KEYS) {
      const v = mTokToPerToken(f.token[k])
      if (v !== undefined) p[k] = v
    }
  } else if (f.per_request.trim() !== '') {
    p.per_request_price = Number(f.per_request.trim())
  }
  return p
}

function sourcesOf(f: CatalogForm): SourceBody[] {
  return f.sources.map((s) => {
    const role: SourceRole = s.source_role === 'fallback' ? 'fallback' : 'primary'
    const pri = role === 'fallback' && s.fallback_priority.trim() !== '' ? Number(s.fallback_priority.trim()) : 0
    return {
      account_id: s.account_id,
      upstream_model: s.upstream_model.trim(),
      enabled: s.enabled,
      source_role: role,
      fallback_priority: pri
    }
  })
}

function versionOf(f: CatalogForm) {
  return {
    display_name: f.display_name.trim(),
    vendor: f.vendor.trim(),
    model_type: f.model_type,
    context_window: f.context_window.trim() === '' ? 0 : Number(f.context_window.trim()),
    description: f.description.trim(),
    billing_mode: f.billing_mode,
    prices: pricesOf(f)
  }
}

/** A new model is open to everybody (the server's default); access is changed on the list. */
export function createBody(f: CatalogForm): CreateCatalogBody {
  return { code: f.code.trim().toLowerCase(), platform: f.platform, ...versionOf(f), sources: sourcesOf(f) }
}

/** The whole draft, sources included (the drawer edits them as one). */
export function updateBody(f: CatalogForm, rowVersion: number): UpdateCatalogBody {
  return { row_version: rowVersion, code: f.code.trim().toLowerCase(), platform: f.platform, ...versionOf(f), sources: sourcesOf(f) }
}

/** Unsaved changes: the form differs from what it was opened with. */
export function isDirty(f: CatalogForm, initial: CatalogForm): boolean {
  return JSON.stringify(f) !== JSON.stringify(initial)
}

/** "$2.5 / $10" per million tokens, or a per-request price (the caller formats the unit). */
export function priceSummary(v: CatalogVersion | null): { kind: 'token' | 'request' | 'none'; input?: string; output?: string; request?: string } {
  if (!v) return { kind: 'none' }
  if (v.billing_mode === 'token') {
    if (v.prices.input_price === undefined && v.prices.output_price === undefined) return { kind: 'none' }
    return { kind: 'token', input: perTokenToMTok(v.prices.input_price) || '-', output: perTokenToMTok(v.prices.output_price) || '-' }
  }
  if (v.prices.per_request_price === undefined) return { kind: 'none' }
  return { kind: 'request', request: String(v.prices.per_request_price) }
}

/**
 * The upstream models an account offers, one option per upstream model: mapping keys that send the same upstream
 * model are one option ("gpt-4o, gpt-4o-latest → gpt-4o-2024-08-06").
 */
export function upstreamOptions(c: CatalogCandidate | undefined): Array<{ value: string; label: string }> {
  const byUpstream = new Map<string, string[]>()
  for (const m of c?.models ?? []) {
    const names = byUpstream.get(m.upstream) ?? []
    if (m.name !== m.upstream) names.push(m.name)
    byUpstream.set(m.upstream, names)
  }
  return [...byUpstream.entries()].map(([upstream, names]) => ({ value: upstream, label: names.length ? `${names.join(', ')} → ${upstream}` : upstream }))
}

/**
 * The upstream model a new source starts with: what the account maps the model code to; else the code itself when
 * the account sends it as is; else the account's only upstream model; else the code (the admin picks or types).
 */
export function defaultUpstream(c: CatalogCandidate | undefined, code: string): string {
  const models = c?.models ?? []
  const byKey = models.find((m) => m.name === code)
  if (byKey) return byKey.upstream
  if (code && models.some((m) => m.upstream === code)) return code
  const upstreams = [...new Set(models.map((m) => m.upstream))]
  if (upstreams.length === 1) return upstreams[0]
  return code
}
