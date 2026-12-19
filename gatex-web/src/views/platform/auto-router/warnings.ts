import type { CatalogModel } from '@/api/autoRouter'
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
 * tier, and dropped entirely when the catalog has no Anthropic (messages) model
 * at all: the hint would only be noise for an OpenAI-only deployment.
 *
 * `db_config_corrupt` and `force_off_active` are skipped: each has its own alert.
 */
export function translateWarnings(warnings: string[] | undefined, catalog: CatalogModel[], { t, te }: WarningTranslator): string[] {
  const out: string[] = []
  const missingAnthropic: string[] = []
  const hasAnthropicModel = catalog.some((m) => (m.supported_protocols ?? []).includes('messages'))

  for (const warning of warnings ?? []) {
    const { code, arg } = parseWarning(warning)
    if (code === 'db_config_corrupt' || code === 'force_off_active') continue

    if (code === 'pool_missing_anthropic') {
      if (!hasAnthropicModel) continue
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
