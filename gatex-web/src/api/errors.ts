/**
 * User-facing text for a rejection of http.ts. The backend's messages are English and written for
 * logs; known machine codes are translated here, everything else falls back to the server message.
 */
import { i18n } from '@/i18n'
import type { ApiError } from './types'

/**
 * The machine-readable code of an error: `reason` for handler / GateX errors, the string `code` for
 * upstream middleware errors (`TOKEN_EXPIRED`, `RATE_LIMITED`), `RATE_LIMITED` for a bare 429.
 */
export function errorKey(e: unknown): string {
  const err = (e ?? {}) as Partial<ApiError>
  if (typeof err.reason === 'string' && err.reason) return err.reason
  if (typeof err.code === 'string' && err.code) return err.code
  if (err.status === 429) return 'RATE_LIMITED'
  return ''
}

/**
 * A catalog alias error (catalog.AliasError: 409 GATEX_ALIAS_CONFLICT, 400 GATEX_ALIAS_INVALID, also on a model
 * save that its aliases refuse) names the alias and why; null for anything else.
 */
export function aliasErrorMessage(e: unknown): string | null {
  const data = ((e as { data?: unknown } | null)?.data ?? {}) as { reason?: string; alias?: string; conflict_with?: string }
  if (!data.reason || !['GATEX_ALIAS_CONFLICT', 'GATEX_ALIAS_INVALID'].includes(errorKey(e))) return null
  const { t, te } = i18n.global
  // Taken by a name spelled like it (or one the server could not name): "「x」已被「x」使用" says nothing.
  const reason = data.reason === 'taken' && (!data.conflict_with || data.conflict_with === data.alias) ? 'takenSame' : data.reason
  const key = `catalogAdmin.alias.error.${reason}`
  if (!te(key)) return null
  return t(key, { alias: data.alias ?? '', with: data.conflict_with ?? '' })
}

export function errorMessage(e: unknown, fallback = ''): string {
  const err = (e ?? {}) as Partial<ApiError>
  const key = errorKey(e)
  const { t, te } = i18n.global
  if (key && te(`apiError.${key}`)) {
    const seconds = err.retry_after_seconds
    if (key === 'RATE_LIMITED' && typeof seconds === 'number' && seconds > 0) return t('apiError.rateLimitedRetry', { seconds })
    // A refusal that names codes (409 GATEX_PROVIDER_CODE_PUBLISHED data.codes) names them in its text.
    const data = (err.data ?? {}) as { codes?: unknown; name?: unknown; conflict_code?: unknown; field?: unknown }
    if (Array.isArray(data.codes)) return t(`apiError.${key}`, { codes: data.codes.map(String).join('、') })
    // A variant collision (409 GATEX_MODEL_ACCESS_CONFLICT) names this model's code or alias and the other name.
    if (key === 'GATEX_MODEL_ACCESS_CONFLICT' && typeof data.name === 'string' && data.name && typeof data.conflict_code === 'string' && data.conflict_code) {
      return t('apiError.GATEX_MODEL_ACCESS_CONFLICT_NAMED', { name: data.name, other: data.conflict_code })
    }
    if (key === 'GATEX_MODEL_NOT_PUBLISHABLE' && typeof data.field === 'string') {
      if (data.field === 'sources') return t('apiError.GATEX_MODEL_NOT_PUBLISHABLE_SOURCES')
      if (data.field.startsWith('prices.')) {
        const priceKey = data.field.slice('prices.'.length)
        if (te(`catalogAdmin.form.${priceKey}`)) {
          return t('apiError.GATEX_MODEL_NOT_PUBLISHABLE_PRICE', { field: t(`catalogAdmin.form.${priceKey}`) })
        }
      }
    }
    return t(`apiError.${key}`)
  }
  return (typeof err.message === 'string' && err.message) || fallback || t('http.requestFailed')
}
