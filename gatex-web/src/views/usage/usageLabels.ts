import type { GroupOption } from '@/api/types'
import type { UsageRecord } from '@/api/usageRecords'
import { decodeEntities } from '@/components/house/entities'
import { formatMoney } from '@/components/house/format'
import { knownPlans } from '@/composables/planNames'
import { i18n } from '@/i18n'
import { groupLabel as namedGroup, isPlanGroupName, planNameOf, subscriptionGroupLabel } from '@/utils/groupLabel'

const label = (key: string, fallback: string): string => (i18n.global.te(key) ? i18n.global.t(key) : fallback)

/** 同步 / 流式 / WebSocket ... from `request_type` (falls back to the `stream` flag for old rows). */
export function kindLabel(r: Pick<UsageRecord, 'request_type' | 'stream'>): string {
  const type = r.request_type && r.request_type !== 'unknown' ? r.request_type : r.stream ? 'stream' : 'sync'
  return label(`usage.kind.${type}`, type)
}

/** 余额 / 订阅, with the billing mode when it is not plain token billing. */
export function billingLabel(r: Pick<UsageRecord, 'billing_type' | 'billing_mode'>): string {
  const base = r.billing_type === 1 ? i18n.global.t('usage.billing.subscription') : i18n.global.t('usage.billing.balance')
  const mode = r.billing_mode && r.billing_mode !== 'token' ? label(`usage.mode.${r.billing_mode}`, r.billing_mode) : ''
  return mode ? `${base} · ${mode}` : base
}

/** The key of a record by the name its owner typed (stored html-escaped, see entities.ts); `#id` once the key is gone. */
export function keyLabel(r: Pick<UsageRecord, 'api_key' | 'api_key_id'>): string {
  return r.api_key ? decodeEntities(r.api_key.name) : `#${r.api_key_id}`
}

/** What a list cell shows for a value it does not have (AIStack's em dash). */
export const NONE = '—'

/** A member by name, else by e-mail; — when the member row is gone. */
export function memberLabel(m: { display_name: string; email: string } | null | undefined): string {
  return m ? m.display_name || m.email || NONE : NONE
}

/** AIStack displayTraceID: a request id without the `client:` prefix the gateway puts in front of the client's own. */
export const traceId = (id: string | null | undefined): string => (id?.startsWith('client:') ? id.slice('client:'.length) : (id ?? ''))

/** 余额计费 / 订阅计费 (AIStack billingTypeLabel); anything else is not known. */
export function billingTypeLabel(r: Pick<UsageRecord, 'billing_type'>): string {
  if (r.billing_type === 0) return i18n.global.t('usageAll.billingType.balance')
  if (r.billing_type === 1) return i18n.global.t('usageAll.billingType.subscription')
  return NONE
}

/** 套餐 (AIStack displayPackage): 按量计费 for a balance call, else the group the subscription is for (`#id` once it is gone). */
export function packageLabel(r: Pick<UsageRecord, 'billing_type' | 'group' | 'group_id'>): string {
  if (r.billing_type === 0) return i18n.global.t('usageAll.package.payg')
  if (r.group?.name) return subscriptionGroupLabel(r.group.name)
  return r.group_id !== null && r.group_id !== undefined ? `#${r.group_id}` : NONE
}

/** 分组: GateX's catalog groups by billing mode (余额计费 / 订阅计费), any other by its name; — without one. */
export function groupLabel(r: Pick<UsageRecord, 'group'>): string {
  return r.group?.name ? namedGroup(r.group) : NONE
}

/*
 * The 分组 and 套餐 filters of the platform lists: the value is always the group's id. The labels follow the plans
 * ensurePlanNames read (reactive); until they are known, or when their read failed, a plan's group keeps its own
 * name, so the options never all read the same 订阅计费 / 订阅套餐.
 */

/** 分组: every group in the server's order, named by how it bills (groupLabel: 余额计费, 订阅计费 · <plan>). */
export function groupFilterOptions(groups: readonly GroupOption[]): Array<{ value: number; label: string }> {
  return groups.map((g) => ({ value: g.id, label: isPlanGroupName(g.name) && !planNameOf(g.name) ? g.name : namedGroup(g) }))
}

/**
 * 套餐: the subscription groups. A plan's (by group_id) is named by the plan, lowest tier first, a disabled one marked
 * (its calls stay findable); any other keeps its name, after them in the server's order.
 */
export function packageFilterOptions(groups: readonly GroupOption[]): Array<{ value: number; label: string }> {
  const plans = knownPlans() ?? []
  return groups
    .filter((g) => g.subscription_type === 'subscription')
    .map((g) => ({ g, plan: plans.find((p) => p.group_id === g.id) }))
    .sort((a, b) => (a.plan && b.plan ? a.plan.tier - b.plan.tier : a.plan ? -1 : b.plan ? 1 : 0))
    .map(({ g, plan }) => ({ value: g.id, label: !plan ? g.name : plan.disabled ? i18n.global.t('usageAll.filter.packageDisabled', { name: plan.name }) : plan.name }))
}

/** The billing mode beyond the type (按 Token / 按次 / 图片 / 视频); a row without one is token billing. */
export function modeLabel(r: Pick<UsageRecord, 'billing_mode'>): string {
  const mode = r.billing_mode || 'token'
  return label(`usage.mode.${mode}`, mode)
}

/** 模型供应商 (AIStack): the serving account's name, `供应商 #id` when it has none left, else not known. */
export function providerLabel(r: Pick<UsageRecord, 'account'>): string {
  if (!r.account) return NONE
  return r.account.name?.trim() || i18n.global.t('usageAll.provider', { id: r.account.id })
}

/** 是 / 否 of the stream flag. */
export const streamLabel = (r: Pick<UsageRecord, 'stream'>): string => i18n.global.t(r.stream ? 'usageAll.yes' : 'usageAll.no')

/** AIStack's latency cells: `8291ms`, — when not recorded. */
export const latencyLabel = (ms: number | null | undefined): string => (ms === null || ms === undefined || !Number.isFinite(ms) ? NONE : `${Math.round(ms)}ms`)

/** `1.2 KB` / `340 字节`: the size of a stored body. */
export function bytesLabel(n: number): string {
  if (!Number.isFinite(n) || n < 0) return '-'
  if (n < 1024) return i18n.global.t('usage.body.bytes', { n })
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(2)} MB`
}

/** The cost of one call: 6 decimals, a single request is often a fraction of a cent. */
export const rowCost = (n: number): string => formatMoney(n, 6)

const part = (v: number | null | undefined): number => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? v : 0)
/**
 * The image part of a call (0 when the answer has none, as older GateX answers do). Its cost is priced apart from
 * the text, so the cost parts only add up with it; its tokens are already inside the input and output counts.
 */
export const imageParts = (r: UsageRecord) => ({
  inputTokens: part(r.image_input_tokens),
  inputCost: part(r.image_input_cost),
  outputTokens: part(r.image_output_tokens),
  outputCost: part(r.image_output_cost)
})
/**
 * The price a part of a call was charged at, per million tokens: its cost ÷ its tokens (as sub2api's call list does,
 * utils/usagePricing.ts). A record keeps costs, not prices, so this is the price actually applied, peak periods
 * included, which the catalog's current price is not for an older call. null when the part had no tokens, the
 * cost is not a number, or the call is not billed by token (per request, image, video: the cost is not per token).
 * `¥1.00`, `¥0.02`, `¥0.0035`: 2 decimals, up to 6 when a cheaper price needs them.
 */
export function unitPrice(r: Pick<UsageRecord, 'billing_mode'>, cost: number | null | undefined, tokens: number): string | null {
  if (r.billing_mode && r.billing_mode !== 'token') return null
  if (!(tokens > 0) || typeof cost !== 'number' || !Number.isFinite(cost) || cost < 0) return null
  const perMillion = Number(((cost / tokens) * 1_000_000).toFixed(6))
  const text = perMillion.toString()
  const decimals = text.includes('.') ? text.split('.')[1].length : 0
  return formatMoney(perMillion, Math.min(6, Math.max(2, decimals)))
}
/** A cost summed over a range (the totals above the list): 4 decimals are enough for a total. */
export const totalCost = (n: number): string => formatMoney(n, 4)

/** `1.23 秒` / `850 毫秒`; empty duration shows `-`. */
export function durationLabel(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return '-'
  return ms >= 1000 ? i18n.global.t('usage.sec', { n: (ms / 1000).toFixed(ms >= 10000 ? 1 : 2) }) : i18n.global.t('usage.ms', { n: Math.round(ms) })
}
