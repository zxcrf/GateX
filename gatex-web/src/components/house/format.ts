import { i18n } from '@/i18n'

const pad = (n: number) => String(n).padStart(2, '0')

/** `2026-11-21 14:05:09`: the time of a record (local time, to the second); '' when there is none or it is not one. */
export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

/** `2026-11-21` from an ISO timestamp (local time). */
export function formatDay(iso: string | null | undefined): string {
  return iso ? formatDateTime(iso).slice(0, 10) : ''
}

/** `YYYY-MM-DD` of a Date in local time. */
export function formatDate(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

/** `1,234,567`: an integer count (tokens, requests) with thousands separators. */
export function formatNumber(n: number): string {
  return (Number.isFinite(n) ? n : 0).toLocaleString('en-US', { maximumFractionDigits: 0 })
}

/**
 * The platform's currency: every balance, price, cost and limit is in yuan (CNY). The stored figures carry no unit;
 * the pages name it with this sign.
 */
export const CURRENCY_SYMBOL = '¥'

/** `¥1,234.50`, `-¥3.20`. Never prints `-¥0.00`. */
export function formatMoney(n: number, digits = 2): string {
  const v = Number.isFinite(n) ? n : 0
  const text = Math.abs(v).toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })
  const negative = v < 0 && Number(text.replace(/,/g, '')) !== 0
  return `${negative ? '-' : ''}${CURRENCY_SYMBOL}${text}`
}

/** `45 秒`, `12 分钟`, `3 小时 5 分钟`, `2 天 4 小时`: an age in seconds, rounded down to the two largest units (strings: `duration.*`). */
export function formatDuration(seconds: number): string {
  const { t } = i18n.global
  const s = Math.max(0, Math.floor(Number.isFinite(seconds) ? seconds : 0))
  if (s < 60) return t('duration.s', { s })
  if (s < 3600) return t('duration.m', { m: Math.floor(s / 60) })
  if (s < 86400) {
    const m = Math.floor((s % 3600) / 60)
    return m ? t('duration.hm', { h: Math.floor(s / 3600), m }) : t('duration.h', { h: Math.floor(s / 3600) })
  }
  const h = Math.floor((s % 86400) / 3600)
  return h ? t('duration.dh', { d: Math.floor(s / 86400), h }) : t('duration.d', { d: Math.floor(s / 86400) })
}

const UNITS: Array<[number, string]> = [
  [1e3, 'K'],
  [1e6, 'M'],
  [1e9, 'B']
]
const round1 = (x: number) => Math.round(x * 10) / 10

/** `999`, `1.2K`, `3.4M`, `1B`: one decimal, trailing `.0` dropped, promotes a unit when rounding reaches the next one. */
export function formatCompact(n: number): string {
  const v = Number.isFinite(n) ? n : 0
  const abs = Math.abs(v)
  if (abs < 1e3) return String(Math.round(v))
  let i = abs >= 1e9 ? 2 : abs >= 1e6 ? 1 : 0
  let scaled = round1(abs / UNITS[i][0])
  if (scaled >= 1000 && i < UNITS.length - 1) {
    i++
    scaled = round1(abs / UNITS[i][0])
  }
  return `${v < 0 ? '-' : ''}${scaled.toFixed(1).replace(/\.0$/, '')}${UNITS[i][1]}`
}

/**
 * A cache hit rate (percent 0–100, null: there was no input) as shown: one decimal; `0%` and `100%` only when exact
 * (nothing read; nothing but reads), so a rate that rounds to either end shows `0.1%` or `99.9%`. '' for null.
 */
export function formatHitRate(percent: number | null): string {
  if (percent === null || !Number.isFinite(percent)) return ''
  if (percent <= 0) return '0%'
  if (percent >= 100) return '100%'
  return `${Math.min(99.9, Math.max(0.1, round1(percent))).toFixed(1)}%`
}
