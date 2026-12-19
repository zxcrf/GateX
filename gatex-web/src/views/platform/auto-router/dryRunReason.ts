/** The i18n lookups the dry-run reason translator needs (vue-i18n's `t` and `te`). */
export interface DryRunReasonTranslator {
  t: (key: string, named?: Record<string, unknown>) => string
  te: (key: string) => boolean
}

const TIER_KEYS: Record<string, string> = {
  eco: 'autoRouter.step1.tier.eco',
  balanced: 'autoRouter.step1.tier.balanced',
  quality: 'autoRouter.step1.tier.quality'
}

function tierName(tier: string, { t, te }: DryRunReasonTranslator): string {
  const key = TIER_KEYS[tier] ?? `autoRouter.step1.tier.${tier}`
  return te(key) ? t(key) : tier
}

function heuristicTag(tag: string, { t, te }: DryRunReasonTranslator): string {
  const key = `autoRouter.sandbox.dryRun.reason.heuristicTag.${tag}`
  return te(key) ? t(key) : tag
}

/**
 * Turns the router's internal decision reason into a human sentence.
 *
 * `tier_fallback:<from>-><to>` is parsed by pattern so any tier pair works;
 * `sticky_reselect:` wraps another reason; `heuristic:<tags>` lists the
 * heuristic signals. Unknown codes are returned verbatim.
 */
export function translateDryRunReason(reason: string | undefined, tr: DryRunReasonTranslator): string {
  const raw = (reason ?? '').trim()
  if (!raw) return ''

  if (raw.startsWith('sticky_reselect:')) {
    const inner = raw.slice('sticky_reselect:'.length)
    return tr.t('autoRouter.sandbox.dryRun.reason.stickyReselectWith', { reason: translateDryRunReason(inner, tr) })
  }

  const fallback = /^tier_fallback:([a-z0-9_-]+)->([a-z0-9_-]+)$/.exec(raw)
  if (fallback) {
    return tr.t('autoRouter.sandbox.dryRun.reason.tierFallback', {
      from: tierName(fallback[1], tr),
      to: tierName(fallback[2], tr)
    })
  }

  const heuristic = /^heuristic:(.*)$/.exec(raw)
  if (heuristic) {
    const tags = heuristic[1]
      .split(',')
      .map((tag) => tag.trim())
      .filter(Boolean)
    if (!tags.length || (tags.length === 1 && tags[0] === 'simple')) {
      return tr.t('autoRouter.sandbox.dryRun.reason.heuristicSimple')
    }
    return tr.t('autoRouter.sandbox.dryRun.reason.heuristic', {
      tags: tags.map((tag) => heuristicTag(tag, tr)).join('、')
    })
  }

  const key = `autoRouter.sandbox.dryRun.reason.${raw}`
  return tr.te(key) ? tr.t(key) : raw
}

/** Turns the classifier degradation code into a human sentence; unknown codes stay verbatim. */
export function translateDegradedReason(reason: string | undefined, tr: DryRunReasonTranslator): string {
  const raw = (reason ?? '').trim()
  if (!raw) return ''
  const key = `autoRouter.sandbox.dryRun.degraded.${raw}`
  return tr.te(key) ? tr.t(key) : raw
}
