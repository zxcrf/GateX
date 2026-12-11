import { reactive } from 'vue'

/**
 * The columns of the call list (AIStack's call-details table), in their default order, every scope's: a scope shows
 * the ones it has data for (SCOPE_COLUMNS). `time` and `actions` are always shown and never move. The widths are the
 * inner widths of the cells (each cell adds 24px of padding): AIStack's column widths less that padding. The `hidden`
 * ones are GateX's own (AIStack has no such column), off by default and one click away in 列设置.
 */
export const USAGE_COLUMNS = [
  { key: 'time', width: 156, fixed: true },
  { key: 'request', width: 196 },
  { key: 'response', width: 196 },
  // GateX's own: the conversation id the client sent; a click opens the conversation (会话 view).
  { key: 'session', width: 196, hidden: true },
  { key: 'key', width: 116 },
  { key: 'model', width: 216 },
  { key: 'upstream', width: 196, hidden: true },
  { key: 'account', width: 156 },
  { key: 'package', width: 116 },
  { key: 'group', width: 116, hidden: true },
  { key: 'billing', width: 76 },
  { key: 'mode', width: 76, hidden: true },
  { key: 'user', width: 116 },
  { key: 'team', width: 136 },
  { key: 'ip', width: 156 },
  { key: 'status', width: 66 },
  { key: 'stream', width: 76 },
  { key: 'kind', width: 76, hidden: true },
  { key: 'latency', width: 176 },
  { key: 'tokens', width: 216 },
  { key: 'cost', width: 116 },
  { key: 'actions', width: 64, fixed: true }
] as const satisfies ReadonlyArray<{ key: string; width: number; fixed?: boolean; hidden?: boolean }>

export type UsageColumnKey = (typeof USAGE_COLUMNS)[number]['key']
export type UsageScope = 'mine' | 'team' | 'all'

const ALL_KEYS = USAGE_COLUMNS.map((c) => c.key) as UsageColumnKey[]
const without = (...gone: UsageColumnKey[]): UsageColumnKey[] => ALL_KEYS.filter((k) => !gone.includes(k))

/**
 * The columns each scope has data for.
 * - 团队: no serving account and no upstream model (a team administrator never sees the upstream side).
 * - 我的: the rows are the viewer's own, so there is no person, team or serving account to name. The response id and
 *   status code are looked up from GateX after each page (upstream's GET /usage carries neither).
 */
export const SCOPE_COLUMNS: Record<UsageScope, UsageColumnKey[]> = {
  all: ALL_KEYS,
  team: without('account', 'upstream'),
  mine: without('account', 'upstream', 'user', 'team')
}

/**
 * Where a list keeps its column settings. The version is part of the key: settings stored under an earlier default
 * set are read once through LEGACY_COLUMNS, not as they stand.
 */
export const COLUMNS_STORAGE_KEYS: Record<UsageScope, string> = {
  all: 'gatex.usage.platform.columns.v4',
  team: 'gatex.usage.team.columns.v2',
  mine: 'gatex.usage.mine.columns.v2'
}

/**
 * The lists' earlier settings. `prev` (the version before the merged 耗时 column: 首 Token 延迟 and 总耗时 were two
 * columns) is carried over once when the current key has nothing yet (withLatency), then removed. The platform list's
 * v2 (the eight-column default set) is carried over once when neither has anything (fromV2); its v1 (the upstream side
 * shown, wider than the window) is removed unread.
 */
const LEGACY_COLUMNS: Record<string, { prev: string; v2?: string; dropped: string[] }> = {
  [COLUMNS_STORAGE_KEYS.all]: { prev: 'gatex.usage.platform.columns.v3', v2: 'gatex.usage.platform.columns.v2', dropped: ['gatex.usage.platform.columns.v1'] },
  [COLUMNS_STORAGE_KEYS.team]: { prev: 'gatex.usage.team.columns.v1', dropped: [] },
  [COLUMNS_STORAGE_KEYS.mine]: { prev: 'gatex.usage.mine.columns.v1', dropped: [] }
}
const V2_ORDER: string[] = ['time', 'user', 'team', 'model', 'upstream', 'key', 'account', 'group', 'kind', 'billing', 'tokens', 'cost', 'ttft', 'duration', 'ip', 'actions']
const V2_HIDDEN: string[] = ['upstream', 'account', 'group', 'kind', 'billing', 'ttft', 'ip']

/**
 * Columns added after lists had stored settings, hidden by default: settings stored before a column existed (their
 * order does not name it) keep it hidden too, as the defaults have it, instead of showing it at the end.
 */
const ADDED_HIDDEN: UsageColumnKey[] = ['session']

export const COLUMN_MIN_WIDTH = 56
export const COLUMN_MAX_WIDTH = 640

export interface ColumnSettings {
  /** Every column key of the list, in display order. */
  order: UsageColumnKey[]
  hidden: UsageColumnKey[]
  widths: Partial<Record<UsageColumnKey, number>>
}

const spec = (k: UsageColumnKey) => USAGE_COLUMNS.find((c) => c.key === k) as { width: number; fixed?: boolean; hidden?: boolean }
export const defaultWidth = (k: UsageColumnKey): number => spec(k).width
export const isFixed = (k: UsageColumnKey): boolean => !!spec(k).fixed

export function defaultSettings(keys: UsageColumnKey[] = ALL_KEYS): ColumnSettings {
  return { order: [...keys], hidden: keys.filter((k) => spec(k).hidden), widths: {} }
}

/**
 * What was stored, made whole for the list's `keys`: unknown keys dropped, columns added since appended in their
 * default place (before `actions`), widths clamped. Anything unreadable falls back to the defaults.
 */
export function sanitise(raw: unknown, keys: UsageColumnKey[] = ALL_KEYS): ColumnSettings {
  const def = defaultSettings(keys)
  if (!raw || typeof raw !== 'object') return def
  const isKey = (k: unknown): k is UsageColumnKey => typeof k === 'string' && (keys as string[]).includes(k)
  const r = raw as Partial<Record<keyof ColumnSettings, unknown>>
  const order = Array.isArray(r.order) ? [...new Set(r.order.filter(isKey))] : []
  for (const k of keys) if (!order.includes(k)) order.push(k)
  // The fixed columns keep their place: time first, actions last.
  const middle = order.filter((k) => !isFixed(k))
  const stored = Array.isArray(r.order) ? r.order : []
  const unseen = ADDED_HIDDEN.filter((k) => keys.includes(k) && !stored.includes(k))
  const hidden = Array.isArray(r.hidden) ? [...new Set([...r.hidden.filter(isKey), ...unseen])].filter((k) => !isFixed(k)) : def.hidden
  const widths: ColumnSettings['widths'] = {}
  if (r.widths && typeof r.widths === 'object') {
    for (const [k, v] of Object.entries(r.widths as Record<string, unknown>)) {
      if (isKey(k) && typeof v === 'number' && Number.isFinite(v)) widths[k] = Math.round(Math.min(COLUMN_MAX_WIDTH, Math.max(COLUMN_MIN_WIDTH, v)))
    }
  }
  return { order: ['time', ...middle, 'actions'], hidden, widths }
}

/**
 * v2 settings made current (v4) ones: only what the user changed against v2's defaults is carried, on the columns both
 * sets have; everything else is the current default (so a v2 default does not hide a column v4 shows). A column shown
 * or hidden against v2's default stays so, and a dragged width is kept. The order is the current one (AIStack's): v2's
 * order was its own, and one move there would carry the whole of it. v2's 首 Token and 耗时 are not carried: 耗时 is
 * always shown.
 */
export function fromV2(raw: unknown, keys: UsageColumnKey[] = ALL_KEYS): ColumnSettings {
  const def = defaultSettings(keys)
  if (!raw || typeof raw !== 'object') return def
  const r = raw as Partial<Record<keyof ColumnSettings, unknown>>
  const shared = (k: unknown): k is UsageColumnKey => typeof k === 'string' && V2_ORDER.includes(k) && keys.includes(k as UsageColumnKey)
  let hidden = def.hidden
  if (Array.isArray(r.hidden)) {
    const was = new Set(r.hidden.filter(shared))
    hidden = keys.filter((k) => (shared(k) && was.has(k) !== V2_HIDDEN.includes(k) ? was.has(k) : def.hidden.includes(k)))
    // v2's 首 Token and 耗时 are not carried: v2 hid the first token by default, which is no choice of the user's, so as
    // v2 → v3 → v4 would have it (v3 shows the first token) 耗时 is always shown.
  }
  return sanitise({ order: def.order, hidden, widths: r.widths }, keys)
}

/**
 * Settings of the version with 首 Token 延迟 and 总耗时 as two columns, made current: the merged 耗时 takes the place of
 * the first of the two that was shown (both shown: the first; both hidden: the first, and 耗时 is hidden), is hidden only
 * when both were, and the two widths are dropped (the cell is another one now); everything else stays as it was.
 */
export function withLatency(raw: unknown, keys: UsageColumnKey[] = ALL_KEYS): ColumnSettings {
  if (!raw || typeof raw !== 'object') return defaultSettings(keys)
  const r = raw as Partial<Record<keyof ColumnSettings, unknown>>
  const strings = (v: unknown): string[] | undefined => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : undefined)
  const split = (k: string) => k === 'ttft' || k === 'duration'
  const order = strings(r.order)
  const was = strings(r.hidden)
  // where the first of the two that was shown stood (both hidden: the first of them), counted among the columns that stay
  const anchor = order?.find((k) => split(k) && !was?.includes(k)) ?? order?.find(split)
  const merged = order && order.filter((k) => !split(k))
  if (merged && order && anchor !== undefined) merged.splice(order.slice(0, order.indexOf(anchor)).filter((k) => !split(k)).length, 0, 'latency')
  const hidden = was && [...was.filter((k) => !split(k)), ...(was.includes('ttft') && was.includes('duration') ? ['latency'] : [])]
  const widths = r.widths && typeof r.widths === 'object' ? Object.fromEntries(Object.entries(r.widths).filter(([k]) => !split(k))) : undefined
  return sanitise({ order: merged, hidden, widths }, keys)
}

/** Moves `key` to index `to` of the order; the fixed columns (first and last) never move and nothing passes them. */
export function moved(order: UsageColumnKey[], key: UsageColumnKey, to: number): UsageColumnKey[] {
  if (isFixed(key)) return order
  const rest = order.filter((k) => k !== key)
  const at = Math.min(Math.max(1, to), rest.length - 1)
  return [...rest.slice(0, at), key, ...rest.slice(at)]
}

function read(storageKey: string): unknown {
  try {
    const s = window.localStorage.getItem(storageKey)
    return s ? JSON.parse(s) : null
  } catch {
    return null
  }
}

/** The stored settings of a list; when it has none, its earlier ones are carried over (and removed) once (LEGACY_COLUMNS). */
function initialSettings(storageKey: string, keys: UsageColumnKey[]): ColumnSettings {
  const current = read(storageKey)
  const legacy = LEGACY_COLUMNS[storageKey]
  if (!legacy) return sanitise(current, keys)
  const prev = current === null ? read(legacy.prev) : null
  const old = current === null && prev === null && legacy.v2 ? read(legacy.v2) : null
  const state = current !== null ? sanitise(current, keys) : prev !== null ? withLatency(prev, keys) : old !== null ? fromV2(old, keys) : defaultSettings(keys)
  // Only a carry done now removes the earlier keys: an older build still running (a rolling update) may write its own
  // key again, and the one that is there beside a current key is not this load's to delete.
  if (prev === null && old === null) return state
  try {
    window.localStorage.setItem(storageKey, JSON.stringify(state))
    for (const k of [legacy.prev, ...(legacy.v2 ? [legacy.v2] : []), ...legacy.dropped]) window.localStorage.removeItem(k)
  } catch {
    /* storage not writable: read the same way next time */
  }
  return state
}

/**
 * The column settings of a list, kept in this browser (localStorage under `storageKey`): what is shown, in which
 * order and how wide, among the list's `keys`. Storage that cannot be read or written leaves the defaults working.
 * Every change is written when it is made, except a width being dragged: that one is written once, when the drag
 * ends (`save`).
 */
export function useColumnSettings(storageKey: string, keys: UsageColumnKey[] = ALL_KEYS) {
  const state = reactive<ColumnSettings>(initialSettings(storageKey, keys))
  function save(): void {
    try {
      window.localStorage.setItem(storageKey, JSON.stringify(state))
    } catch {
      /* private mode or full: the settings last for this page only */
    }
  }
  function reset(): void {
    Object.assign(state, defaultSettings(keys))
    save()
  }
  function toggle(k: UsageColumnKey, shown: boolean): void {
    if (isFixed(k)) return
    state.hidden = shown ? state.hidden.filter((x) => x !== k) : [...new Set([...state.hidden, k])]
    save()
  }
  function move(k: UsageColumnKey, to: number): void {
    state.order = moved(state.order, k, to)
    save()
  }
  /** `persist: false` while dragging; the drag calls `save` when it ends. */
  function setWidth(k: UsageColumnKey, w: number, persist = true): void {
    state.widths = { ...state.widths, [k]: Math.round(Math.min(COLUMN_MAX_WIDTH, Math.max(COLUMN_MIN_WIDTH, w))) }
    if (persist) save()
  }
  const widthOf = (k: UsageColumnKey): number => state.widths[k] ?? defaultWidth(k)
  return { state, reset, toggle, move, setWidth, widthOf, save }
}
export type ColumnSettingsApi = ReturnType<typeof useColumnSettings>
