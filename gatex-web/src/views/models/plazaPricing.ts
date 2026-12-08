/**
 * What a call costs, computed the way upstream's own model plaza shows it
 * (frontend/src/components/modelPlaza/PlazaModelPricingTable.vue and utils/pricing.ts). Kept rule for rule:
 *
 * - the effective rate of a group is the user's own rate when the administrator set one, else the group's;
 * - a token price is `price × effective rate`, shown per million tokens;
 * - a model billed per request / per image / per video is `price × requestRate`, NOT per million, where
 *   requestRate is the group's independent image (or video) rate when that switch is on, else the effective
 *   rate; an independent video rate is floored at 0, a missing independent rate counts as 1;
 * - tiers: a token tier gives absolute prices or multipliers of the base price; for a non-token model only the
 *   tiers that carry a per-request price count, and when there are any they replace the base price;
 * - the official price is a reference and is never multiplied.
 *
 * The prices the platform charges are in yuan (¥, CNY); the official price is the provider's list price in US
 * dollars (upstream's price catalogue), so it keeps the dollar sign.
 */
import type { PlazaGroup, PlazaModel, PlazaPricingInterval } from '@/api/modelPlaza'
import { CURRENCY_SYMBOL } from '@/components/house/format'

export type BillingMode = 'token' | 'per_request' | 'image' | 'video'

const PER_MILLION = 1_000_000

export const billingMode = (m: PlazaModel): BillingMode => (m.pricing?.billing_mode || 'token') as BillingMode

/** The user's own rate for the group when there is one, else the group's. */
export const effectiveRate = (g: PlazaGroup): number => g.user_rate_multiplier ?? g.rate_multiplier

/** A non-token model of a group whose image (video) rate is independent of the group's rate. */
export function usesIndependentMediaRate(m: PlazaModel, g: PlazaGroup): boolean {
  return (billingMode(m) === 'image' && g.image_rate_independent === true) || (billingMode(m) === 'video' && g.video_rate_independent === true)
}

/** The rate a non-token model is charged at (upstream `requestRate`). */
export function requestRate(m: PlazaModel, g: PlazaGroup): number {
  if (billingMode(m) === 'video' && g.video_rate_independent === true) return Math.max(0, g.video_rate_multiplier ?? 1)
  return billingMode(m) === 'image' && g.image_rate_independent === true ? (g.image_rate_multiplier ?? 1) : effectiveRate(g)
}

/**
 * `¥3`, `¥0.0125`, `-` for no price (upstream `formatScaled`): ten significant digits, so binary noise goes
 * and a small price keeps every digit it has. `symbol` is the platform's currency unless said otherwise.
 */
export function formatScaled(value: number | null | undefined, scale: number, symbol = CURRENCY_SYMBOL): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '-'
  return `${symbol}${Number((value * scale).toPrecision(10)).toString()}`
}

/** A token price at the group's effective rate, per million tokens. */
export const paidPerMillion = (price: number | null | undefined, g: PlazaGroup): string => (price === null || price === undefined ? '-' : formatScaled(price * effectiveRate(g), PER_MILLION))

/** A per-request / per-image price at the model's request rate (not per million). */
export const paidRequestPrice = (m: PlazaModel, g: PlazaGroup, price: number | null | undefined): string => (price === null || price === undefined ? '-' : formatScaled(price * requestRate(m, g), 1))

/** The provider's list price per million tokens, in US dollars (upstream's catalogue); never multiplied. */
export const officialPerMillion = (price: number | null | undefined): string => formatScaled(price, PER_MILLION, '$')

const byContext = (list: PlazaPricingInterval[]): PlazaPricingInterval[] => [...list].sort((a, b) => a.min_tokens - b.min_tokens)

/** Token tiers with their prices resolved: an absolute price, else base × multiplier (upstream `resolveIntervalPrices`). */
export function tokenIntervals(m: PlazaModel): PlazaPricingInterval[] {
  const base = m.pricing
  if (!base) return []
  const price = (absolute: number | null | undefined, multiplier: number | null | undefined, fallback: number | null | undefined): number | null =>
    absolute ?? (fallback === null || fallback === undefined ? null : fallback * (multiplier ?? 1))
  return byContext(base.intervals ?? []).map((iv) => ({
    ...iv,
    input_price: price(iv.input_price, iv.input_multiplier, base.input_price),
    output_price: price(iv.output_price, iv.output_multiplier, base.output_price),
    cache_write_price: price(iv.cache_write_price, iv.cache_write_multiplier, base.cache_write_price),
    cache_read_price: price(iv.cache_read_price, iv.cache_read_multiplier, base.cache_read_price)
  }))
}

/** The tiers of a non-token model: only those with a per-request price, in the order sent (upstream `requestIntervals`). */
export const requestIntervals = (m: PlazaModel): PlazaPricingInterval[] => (m.pricing?.intervals ?? []).filter((iv) => iv.per_request_price !== null && iv.per_request_price !== undefined)

const trimZero = (n: number): string => String(Math.round(n * 100) / 100)
function tokenCount(n: number): string {
  if (n >= 1_000_000) return `${trimZero(n / 1_000_000)}M`
  if (n >= 1_000) return `${trimZero(n / 1_000)}K`
  return String(n)
}

/** The tier's own label, else `≤200K` for a bounded tier and `>200K` for the last one. */
export function tierLabel(iv: PlazaPricingInterval): string {
  if (iv.tier_label) return iv.tier_label
  return iv.max_tokens === null || iv.max_tokens === undefined ? `>${tokenCount(iv.min_tokens)}` : `≤${tokenCount(iv.max_tokens)}`
}

/** What a non-token model costs: one entry per priced tier, else the base price, else nothing. */
export function requestPrices(m: PlazaModel, g: PlazaGroup): Array<{ tier: string; price: string }> {
  const tiers = requestIntervals(m)
  if (tiers.length > 0) return tiers.map((iv) => ({ tier: tierLabel(iv), price: paidRequestPrice(m, g, iv.per_request_price) }))
  const base = m.pricing?.per_request_price
  return base === null || base === undefined ? [] : [{ tier: '', price: paidRequestPrice(m, g, base) }]
}
