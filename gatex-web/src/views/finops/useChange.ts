import { useI18n } from 'vue-i18n'

/** 环比的写法：比例（`+5.2%`、`−5.5%`、`持平`）与百分点（`+3.0 个百分点`）。 */
export function useChange() {
  const { t } = useI18n()
  /** `cur` 相对 `prev` 的变化比例；不到 0.05% 记为持平。 */
  const change = (cur: number, prev: number): string => {
    if (!(prev > 0)) return t('finops.kpi.flat')
    const r = cur / prev - 1
    if (Math.abs(r) < 0.0005) return t('finops.kpi.flat')
    const v = `${Math.abs(r * 100).toFixed(1)}%`
    return r > 0 ? t('finops.kpi.up', { v }) : t('finops.kpi.down', { v })
  }
  /** 两个 0..1 的比例之差，按百分点。 */
  const points = (cur: number, prev: number): string => {
    const d = (cur - prev) * 100
    if (Math.abs(d) < 0.05) return t('finops.kpi.flat')
    const v = Math.abs(d).toFixed(1)
    return d > 0 ? t('finops.kpi.pointsUp', { v }) : t('finops.kpi.pointsDown', { v })
  }
  return { change, points }
}
