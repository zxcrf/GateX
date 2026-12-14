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
  CatalogTimePricing,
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

/** Bounds of the server's time pricing (catalog.MaxTimePeriods, MaxTimeMultiplier). */
export const MAX_PEAK_PERIODS = 8
export const MAX_PEAK_MULTIPLIER = 10

/**
 * DeepSeek's official peak pricing (catalog.DeepSeekPeak, upstream deepseekPeakMultiplierAt): 2× the off-peak prices
 * 09:00–12:00 and 14:00–18:00 Beijing time, weekdays only; weekends are off-peak all day.
 */
export const DEEPSEEK_PEAK: CatalogTimePricing = {
  timezone: 'Asia/Shanghai',
  weekdays_only: true,
  periods: [
    { start_time: '09:00', end_time: '12:00', multiplier: 2 },
    { start_time: '14:00', end_time: '18:00', multiplier: 2 }
  ]
}

/** Time zones offered by the 峰谷定价 section; any IANA name can be typed. */
export const PEAK_TIMEZONES = ['Asia/Shanghai', 'UTC', 'Asia/Tokyo', 'Asia/Singapore', 'Europe/London', 'America/Los_Angeles', 'America/New_York'] as const

/** catalog.codeRe: no ':' (Gemini's models/{model}:method); '/' is refused on gemini only (validCode). */
export const CODE_RE = /^[a-z0-9][a-z0-9._/-]{0,127}$/

export interface SourceRow {
  account_id: number
  upstream_model: string
  enabled: boolean
  source_role: SourceRole
  fallback_priority: string
}

export interface PeakPeriodRow {
  start_time: string
  end_time: string
  /** As typed. */
  multiplier: string
}

/** 峰谷定价, as typed. Off = no time pricing is sent (the other fields are kept while the drawer is open). */
export interface PeakForm {
  enabled: boolean
  timezone: string
  weekdays_only: boolean
  periods: PeakPeriodRow[]
}

/** Rows for a time pricing (DeepSeek's when none is given). */
export function peakRows(tp: CatalogTimePricing = DEEPSEEK_PEAK): PeakPeriodRow[] {
  return tp.periods.map((p) => ({ start_time: p.start_time, end_time: p.end_time, multiplier: String(p.multiplier) }))
}

/** The 峰谷定价 section set to DeepSeek's official periods (on). */
export function deepSeekPeak(): PeakForm {
  return { enabled: true, timezone: DEEPSEEK_PEAK.timezone, weekdays_only: true, periods: peakRows() }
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
  /** Yuan (the platform's currency) per request, as typed. */
  per_request: string
  /** Token billing only. */
  peak: PeakForm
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
    peak: { enabled: false, timezone: DEEPSEEK_PEAK.timezone, weekdays_only: true, periods: [] },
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
  const tp = v.prices.time_pricing
  if (tp && tp.periods.length) f.peak = { enabled: true, timezone: tp.timezone, weekdays_only: !!tp.weekdays_only, periods: peakRows(tp) }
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
      if (f.token[k].trim() === '') e[k] = 'priceRequired'
      else if (!validPrice(f.token[k], MAX_MTOK_PRICE)) e[k] = 'priceInvalid'
    }
    if (f.peak.enabled) Object.assign(e, validatePeak(f.peak))
  } else if (f.per_request.trim() === '') {
    e.per_request_price = 'priceRequired'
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

const HHMM = /^([01]\d|2[0-3]):[0-5]\d$/

/** HH:mm in minutes; an end of 00:00 is midnight (catalog.minuteOf). */
function minuteOf(s: string, end: boolean): number {
  if (end && s === '00:00') return 24 * 60
  return Number(s.slice(0, 2)) * 60 + Number(s.slice(3, 5))
}

/** A name the browser knows as a time zone ("Local" is refused by upstream). */
export function validTimezone(tz: string): boolean {
  const t = tz.trim()
  if (!t || t === 'Local') return false
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: t })
    return true
  } catch {
    return false
  }
}

/** A multiplier the server takes: 0.01 to 10, at most two decimals. */
function validMultiplier(s: string): boolean {
  const t = s.trim()
  if (!/^\d+(\.\d{1,2})?$/.test(t)) return false
  const n = Number(t)
  return n >= 0.01 && n <= MAX_PEAK_MULTIPLIER
}

/** The 峰谷定价 checks of catalog.validTimePricing, keyed peak.timezone, peak.periods and peak.{row}. */
export function validatePeak(p: PeakForm): FormErrors {
  const e: FormErrors = {}
  if (!validTimezone(p.timezone)) e['peak.timezone'] = 'timezoneInvalid'
  if (p.periods.length === 0) e['peak.periods'] = 'peakPeriodsRequired'
  else if (p.periods.length > MAX_PEAK_PERIODS) e['peak.periods'] = 'peakTooMany'
  const spans: { i: number; start: number; end: number }[] = []
  p.periods.forEach((r, i) => {
    const s = r.start_time.trim()
    const t = r.end_time.trim()
    if (!HHMM.test(s) || !HHMM.test(t)) e[`peak.${i}`] = 'peakTimeInvalid'
    else if (minuteOf(s, false) >= minuteOf(t, true)) e[`peak.${i}`] = 'peakOrder'
    else if (!validMultiplier(r.multiplier)) e[`peak.${i}`] = 'peakMultiplierInvalid'
    else spans.push({ i, start: minuteOf(s, false), end: minuteOf(t, true) })
  })
  spans.sort((a, b) => a.start - b.start)
  for (let k = 1; k < spans.length; k++) {
    if (spans[k].start < spans[k - 1].end) e[`peak.${spans[k].i}`] = 'peakOverlap'
  }
  return e
}

/** The highest multiplier of the periods typed (1 when none is above it, or one is not a number yet). */
export function peakMultiplier(p: PeakForm): number {
  let m = 1
  for (const r of p.periods) {
    const n = Number(r.multiplier.trim())
    if (r.multiplier.trim() !== '' && Number.isFinite(n)) m = Math.max(m, n)
  }
  return m
}

/** A typed per-million price times a multiplier, for display ("" when the price is not a number). */
export function scaledPrice(mtok: string, multiplier: number): string {
  const t = mtok.trim()
  if (t === '' || !/^\d+(\.\d+)?$/.test(t)) return ''
  return String(Number((Number(t) * multiplier).toPrecision(12)))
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
    if (f.peak.enabled && f.peak.periods.length) {
      p.time_pricing = {
        timezone: f.peak.timezone.trim(),
        weekdays_only: f.peak.weekdays_only,
        periods: f.peak.periods
          .map((r) => ({ start_time: r.start_time.trim(), end_time: r.end_time.trim(), multiplier: Number(r.multiplier.trim()) }))
          .sort((a, b) => a.start_time.localeCompare(b.start_time))
      }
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

/**
 * "2.5 / 10" per million tokens, or a per-request price (the caller formats the unit). `peak` is the highest
 * multiplier of the version's 峰谷定价 when one is above 1 (the prices shown are then the off-peak ones).
 */
export function priceSummary(v: CatalogVersion | null): { kind: 'token' | 'request' | 'none'; input?: string; output?: string; request?: string; peak?: number } {
  if (!v) return { kind: 'none' }
  if (v.billing_mode === 'token') {
    if (v.prices.input_price === undefined && v.prices.output_price === undefined) return { kind: 'none' }
    const peak = Math.max(1, ...(v.prices.time_pricing?.periods ?? []).map((p) => p.multiplier))
    return { kind: 'token', input: perTokenToMTok(v.prices.input_price) || '-', output: perTokenToMTok(v.prices.output_price) || '-', ...(peak > 1 ? { peak } : {}) }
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
  const target = code.trim().toLowerCase()
  const byKey = models.find((m) => m.name.trim().toLowerCase() === target)
  if (byKey) return byKey.upstream
  if (target && models.some((m) => m.upstream === target)) return target
  const upstreams = [...new Set(models.map((m) => m.upstream))]
  if (upstreams.length === 1) return upstreams[0]
  return target
}

export interface ProviderCodeOption {
  value: string
  count: number
  orphan?: boolean
}

/**
 * Distinct external codes configured on provider accounts of the selected platform, with how many accounts offer
 * each. Wildcard entries are skipped because catalog models require concrete codes.
 */
export function providerCodeOptions(candidates: CatalogCandidate[] | null | undefined, currentCode = ''): ProviderCodeOption[] {
  const accountsByCode = new Map<string, Set<number>>()
  for (const cand of candidates ?? []) {
    for (const m of cand.models ?? []) {
      const code = m.name.trim().toLowerCase()
      if (!code || code.includes('*')) continue
      let set = accountsByCode.get(code)
      if (!set) {
        set = new Set<number>()
        accountsByCode.set(code, set)
      }
      set.add(cand.account_id)
    }
  }
  const list: ProviderCodeOption[] = [...accountsByCode.entries()]
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([value, set]) => ({ value, count: set.size }))
  const cur = currentCode.trim().toLowerCase()
  if (cur && !accountsByCode.has(cur)) {
    list.unshift({ value: cur, count: 0, orphan: true })
  }
  return list
}

/** Provider candidates whose model_mapping explicitly serves `code`. */
export function matchingCandidates(candidates: CatalogCandidate[] | null | undefined, code: string): CatalogCandidate[] {
  const target = code.trim().toLowerCase()
  if (!target) return []
  return (candidates ?? []).filter((cand) => (cand.models ?? []).some((m) => m.name.trim().toLowerCase() === target))
}

/** Upstream model options of `c` matching `code`, falling back to all upstream models on `c` when none match. */
export function matchingUpstreamOptions(c: CatalogCandidate | undefined, code: string): Array<{ value: string; label: string }> {
  if (!c) return []
  const target = code.trim().toLowerCase()
  if (!target) return upstreamOptions(c)
  const matched = (c.models ?? []).filter((m) => m.name.trim().toLowerCase() === target)
  if (matched.length === 0) return upstreamOptions(c)
  return upstreamOptions({ ...c, models: matched })
}

/** Returns mapped codes when a source's candidate does not map `code -> upstream`; null when valid or unloaded. */
export function sourceMismatch(
  c: CatalogCandidate | undefined,
  code: string,
  upstream: string
): { mappedCodes: string[] } | null {
  const target = code.trim().toLowerCase()
  if (!c || !target) return null
  const up = upstream.trim()
  if ((c.models ?? []).some((m) => m.name.trim().toLowerCase() === target && m.upstream === up)) {
    return null
  }
  const mappedCodes = [...new Set((c.models ?? []).map((m) => m.name.trim()).filter(Boolean))]
  return { mappedCodes }
}
