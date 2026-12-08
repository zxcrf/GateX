import { OPS_ALERT_METRICS, type OpsAlertMetric, type OpsAlertOperator, type OpsAlertRuleDetail, type OpsAlertRuleInput } from '@/api/ops'

/**
 * The metrics an alert rule can watch, as upstream evaluates them (service/ops_alert_evaluator_service.go), with the
 * operator and threshold the editor suggests (upstream console's). `group`: whether the rule takes a group —
 * `required` for the group metrics (they have no value without one), `optional` where the group narrows the count,
 * `none` for the instance's own figures (CPU, memory, queue). `percent`: the threshold is 0-100 (upstream refuses
 * more); the others are counts, at least 0.
 */
export interface MetricDef {
  key: OpsAlertMetric
  scope: 'system' | 'group' | 'account'
  percent: boolean
  group: 'required' | 'optional' | 'none'
  operator: OpsAlertOperator
  threshold: number
}

const DEFS: Record<OpsAlertMetric, Omit<MetricDef, 'key'>> = {
  success_rate: { scope: 'system', percent: true, group: 'optional', operator: '<', threshold: 99 },
  error_rate: { scope: 'system', percent: true, group: 'optional', operator: '>', threshold: 1 },
  upstream_error_rate: { scope: 'system', percent: true, group: 'optional', operator: '>', threshold: 1 },
  cpu_usage_percent: { scope: 'system', percent: true, group: 'none', operator: '>', threshold: 80 },
  memory_usage_percent: { scope: 'system', percent: true, group: 'none', operator: '>', threshold: 80 },
  concurrency_queue_depth: { scope: 'system', percent: false, group: 'none', operator: '>', threshold: 10 },
  group_available_accounts: { scope: 'group', percent: false, group: 'required', operator: '<', threshold: 1 },
  group_available_ratio: { scope: 'group', percent: true, group: 'required', operator: '<', threshold: 50 },
  group_rate_limit_ratio: { scope: 'group', percent: true, group: 'required', operator: '>', threshold: 10 },
  account_rate_limited_count: { scope: 'account', percent: false, group: 'optional', operator: '>', threshold: 0 },
  account_error_count: { scope: 'account', percent: false, group: 'optional', operator: '>', threshold: 0 },
  account_error_ratio: { scope: 'account', percent: true, group: 'optional', operator: '>', threshold: 5 },
  account_temp_unscheduled_count: { scope: 'account', percent: false, group: 'optional', operator: '>', threshold: 0 },
  overload_account_count: { scope: 'account', percent: false, group: 'optional', operator: '>', threshold: 0 }
}

export const METRICS: MetricDef[] = OPS_ALERT_METRICS.map((key) => ({ key, ...DEFS[key] }))

/** The definition of a stored metric; a metric this page does not know (proxy expiry, set elsewhere) has none. */
export const metricDef = (key: string): MetricDef | undefined => METRICS.find((m) => m.key === key)

export const SUSTAINED_MAX = 1440
export const COOLDOWN_MAX = 1440
export const RULE_NAME_MAX = 100

/** The editor's form: numbers as typed, the group out of `filters`. */
export interface RuleDraft {
  name: string
  description: string
  enabled: boolean
  severity: string
  metric_type: string
  operator: string
  threshold: string
  window_minutes: number
  sustained_minutes: string
  cooldown_minutes: string
  notify_email: boolean
  group_id: number | null
}

/** A new rule starts at upstream console's: error rate over 1% for 2 minutes of the 1-minute window, P1, e-mailed. */
export function draftOf(r?: OpsAlertRuleDetail | null): RuleDraft {
  if (!r) {
    return { name: '', description: '', enabled: true, severity: 'P1', metric_type: 'error_rate', operator: '>', threshold: '1', window_minutes: 1, sustained_minutes: '2', cooldown_minutes: '10', notify_email: true, group_id: null }
  }
  const g = Number(r.filters?.group_id)
  return {
    name: r.name,
    description: r.description ?? '',
    enabled: r.enabled,
    severity: r.severity || 'P2',
    metric_type: r.metric_type,
    operator: r.operator,
    threshold: String(r.threshold),
    window_minutes: r.window_minutes || 1,
    sustained_minutes: String(r.sustained_minutes || 1),
    cooldown_minutes: String(r.cooldown_minutes ?? 0),
    notify_email: r.notify_email,
    group_id: Number.isInteger(g) && g > 0 ? g : null
  }
}

/** The fields a draft is refused for, as message keys under `ops.rules.error`. */
export type DraftErrors = Partial<Record<'name' | 'threshold' | 'sustained' | 'cooldown' | 'group' | 'metric', string>>

const INT = /^\d+$/
const NUM = /^\d+(\.\d+)?$/

/**
 * `stored`: the metric of the rule being edited. A metric this page does not offer (upstream's proxy expiry, set in its
 * console) is accepted when it is the rule's own: the rule can be renamed or retuned without picking another.
 */
export function checkDraft(d: RuleDraft, stored?: string): DraftErrors {
  const out: DraftErrors = {}
  const name = d.name.trim()
  if (!name) out.name = 'nameRequired'
  else if ([...name].length > RULE_NAME_MAX) out.name = 'nameTooLong'
  const def = metricDef(d.metric_type)
  if (!def && d.metric_type !== stored) out.metric = 'metricUnknown'
  const th = d.threshold.trim()
  if (!NUM.test(th)) out.threshold = 'thresholdInvalid'
  else if (def?.percent && Number(th) > 100) out.threshold = 'thresholdPercent'
  if (!INT.test(d.sustained_minutes.trim()) || Number(d.sustained_minutes) < 1 || Number(d.sustained_minutes) > SUSTAINED_MAX) out.sustained = 'sustainedRange'
  if (!INT.test(d.cooldown_minutes.trim()) || Number(d.cooldown_minutes) > COOLDOWN_MAX) out.cooldown = 'cooldownRange'
  if (def?.group === 'required' && d.group_id === null) out.group = 'groupRequired'
  return out
}

/**
 * The rule to save. Filters the editor does not show (a platform set elsewhere) are kept; the group is the
 * draft's, and none for a metric that takes no group.
 */
export function inputOf(d: RuleDraft, previous?: OpsAlertRuleDetail | null): OpsAlertRuleInput {
  const def = metricDef(d.metric_type)
  const filters: Record<string, unknown> = { ...(previous?.filters ?? {}) }
  delete filters.group_id
  if (def?.group !== 'none' && d.group_id !== null) filters.group_id = d.group_id
  return {
    name: d.name.trim(),
    description: d.description.trim(),
    enabled: d.enabled,
    severity: d.severity,
    metric_type: d.metric_type,
    operator: d.operator,
    threshold: Number(d.threshold.trim()),
    window_minutes: d.window_minutes,
    sustained_minutes: Number(d.sustained_minutes.trim()),
    cooldown_minutes: Number(d.cooldown_minutes.trim()),
    notify_email: d.notify_email,
    filters: Object.keys(filters).length ? (filters as OpsAlertRuleInput['filters']) : null
  }
}

/** The rule's whole saved form, to switch it on or off without opening the editor. */
export function toggled(r: OpsAlertRuleDetail, enabled: boolean): OpsAlertRuleInput {
  return { ...inputOf(draftOf(r), r), enabled }
}
