import { parseWarning } from '@/api/autoRouter'

/** The i18n lookups the translator needs (vue-i18n's `t` and `te`). */
export interface WarningTranslator {
  t: (key: string, named?: Record<string, unknown>) => string
  te: (key: string) => boolean
}

/**
 * Turns the backend's warning codes into human sentences.
 *
 * `pool_missing_anthropic` is merged into one sentence covering every affected
 * tier. The backend already suppresses it when the catalog carries no messages
 * model, so the translator never second-guesses it.
 *
 * `db_config_corrupt` and `force_off_active` are skipped: each has its own alert.
 */
export function translateWarnings(warnings: string[] | undefined, { t, te }: WarningTranslator): string[] {
  const out: string[] = []
  const missingAnthropic: string[] = []

  for (const warning of warnings ?? []) {
    const { code, arg } = parseWarning(warning)
    if (code === 'db_config_corrupt' || code === 'force_off_active') continue

    if (code === 'pool_missing_anthropic') {
      const tierKey = `autoRouter.step1.tier.${arg}`
      missingAnthropic.push(te(tierKey) ? t(tierKey) : arg)
      continue
    }

    const key = `autoRouter.alert.warning.${code}`
    if (!te(key)) {
      out.push(t('autoRouter.alert.warning.unknown', { warning }))
      continue
    }
    const tierKey = `autoRouter.step1.tier.${arg}`
    out.push(t(key, { tier: te(tierKey) ? t(tierKey) : arg }))
  }

  if (missingAnthropic.length) {
    out.push(t('autoRouter.alert.warning.pool_missing_anthropic_merged', { tiers: missingAnthropic.join('、') }))
  }
  return out
}
