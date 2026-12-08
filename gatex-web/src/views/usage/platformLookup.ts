import { onBeforeUnmount, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { NATIVE_USER_QUERY_MAX, searchNativeUsers, type NativeUserMatch } from '@/api/admin'
import { searchUsageApiKeys } from '@/api/usageRecords'
import { decodeEntities } from '@/components/house'

/**
 * The server lookups of the platform filters (调用明细 and 错误请求 of 全平台): a select that searches as one types.
 * Only the latest search of a field writes its options; every name seen is kept, so a picked id the current
 * result does not hold still shows by name. The searches still running are stopped when the page goes.
 */
export type LookupOption = { value: number; label: string }

export interface Lookup {
  loading: boolean
  rows: LookupOption[]
  /** Every name seen so far, by id. */
  names: Record<number, string>
  controller: AbortController | null
}

type T = (key: string, named?: Record<string, unknown>) => string

/**
 * How an upstream user found by name or e-mail is offered: the person's name and e-mail with the team's code (one
 * person in two teams is two upstream users), marked when the member is removed or gone; an upstream user no
 * GateX member row stands behind by its own address.
 */
export function nativeUserLabel(m: NativeUserMatch, t: T): string {
  const r = m.resolved
  if (!r) return m.deleted ? t('usage.filter.userDeleted', { email: m.email }) : t('usageAll.filter.userUpstream', { email: m.email })
  const name = r.person.display_name.trim()
  const base =
    name && name !== r.person.email
      ? t('usageAll.filter.userOptionNamed', { name, email: r.person.email, team: r.team.code })
      : t('usageAll.filter.userOption', { email: r.person.email, team: r.team.code })
  if (m.deleted || r.member_purged || r.person.deleted || r.team.deleted) return t('usageAll.filter.userGone', { label: base })
  if (r.member_status === 'removed') return t('usageAll.filter.userRemoved', { label: base })
  return base
}

export function usePlatformLookups() {
  const { t } = useI18n()
  const all: Lookup[] = []

  function lookup(): Lookup {
    const state = reactive<Lookup>({ loading: false, rows: [], names: {}, controller: null })
    all.push(state)
    return state
  }

  async function run(state: Lookup, fetch: (signal: AbortSignal) => Promise<LookupOption[]>): Promise<void> {
    state.controller?.abort()
    const mine = (state.controller = new AbortController())
    state.loading = true
    try {
      const rows = await fetch(mine.signal)
      if (mine.signal.aborted) return
      state.rows = rows
      for (const r of rows) state.names[r.value] = r.label
    } catch {
      if (!mine.signal.aborted) state.rows = []
    } finally {
      if (!mine.signal.aborted) state.loading = false
    }
  }

  /**
   * The options of a field: the current result, with a picked id it does not hold in front, by the name it had in
   * an earlier result or by its id (a deep link). `labelKey` names the id's text under `usage.filter`.
   */
  function withPicked(state: Lookup, picked: number | null, labelKey: string): LookupOption[] {
    if (picked === null || state.rows.some((r) => r.value === picked)) return state.rows
    return [{ value: picked, label: state.names[picked] ?? t(`usage.filter.${labelKey}`, { id: picked }) }, ...state.rows]
  }

  const users = lookup()
  const keys = lookup()

  /**
   * Upstream users by the person's e-mail or name (GET /gatex/admin/native-users/search). Nothing is asked for an
   * empty keyword (the field says to type), nor for one the server would refuse as too long.
   */
  const searchUsers = (q: string) =>
    run(users, async (signal) => {
      const needle = q.trim()
      if (!needle || [...needle].length > NATIVE_USER_QUERY_MAX) return []
      return (await searchNativeUsers(needle, signal)).map((m) => ({ value: m.native_user_id, label: nativeUserLabel(m, t) }))
    })

  /** API keys by name, of one upstream user when one is picked (else anyone's). */
  const searchKeys = (user: number | null, q: string) =>
    run(keys, async (signal) => (await searchUsageApiKeys(user, q, signal)).map((k) => ({ value: k.id, label: decodeEntities(k.name) })))

  onBeforeUnmount(() => all.forEach((s) => s.controller?.abort()))

  return { lookup, run, withPicked, users, keys, searchUsers, searchKeys }
}
