/**
 * How a key's model scope (#58) reads in a list. `models` null / empty: the key is not limited (it reaches every model
 * its member can call). A short scope is spelled out; a longer one is counted, the codes in the tooltip.
 */
export interface KeyModelsLabel {
  /** False when the key is not limited. */
  scoped: boolean
  text: string
  /** Every code, one per line (empty when not limited). */
  title: string
}

/** Up to this many codes are listed inline. */
export const KEY_MODELS_INLINE = 2

export function keyModelsLabel(models: string[] | null | undefined, t: (key: string, named?: Record<string, unknown>) => string): KeyModelsLabel {
  if (!models || models.length === 0) return { scoped: false, text: t('adminKeys.models.all'), title: '' }
  const sorted = [...models].sort()
  const text = sorted.length <= KEY_MODELS_INLINE ? sorted.join(', ') : t('adminKeys.models.count', { n: sorted.length })
  return { scoped: true, text, title: sorted.join('\n') }
}
