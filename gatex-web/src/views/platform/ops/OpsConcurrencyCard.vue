<template>
  <!-- A column: the list takes the height the row gives (its neighbours' charts), and scrolls; it never makes the row taller. -->
  <OpsCard :title="t('ops.conc.title')" class="flex flex-col" data-test="ops-concurrency">
    <template #action>
      <span v-if="staleText" class="text-caption text-warning-700" data-test="ops-stale-concurrency">{{ staleText }}</span>
      <Segmented v-model="view" :options="viewOptions" :label="t('ops.conc.title')" data-test="ops-conc-view" />
    </template>

    <p v-if="!enabled" class="py-6 text-center text-body text-fg-muted" data-test="ops-conc-off">{{ t('ops.conc.off') }}</p>
    <GxSkeleton v-else-if="loading && !hasData" height="140px" />
    <PanelError v-else-if="error && !hasData" :message="error" data-test="ops-conc-error" @retry="load" />
    <template v-else>
      <div class="mb-2 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-caption text-fg-muted">
        <nav v-if="view === 'resource'" :aria-label="t('ops.conc.crumbs')" class="min-w-0" data-test="ops-conc-crumbs">
          <ol class="flex min-w-0 flex-wrap items-center gap-x-1">
            <li v-for="(c, i) in crumbs" :key="c.key" class="flex min-w-0 items-center gap-1">
              <span v-if="i > 0" aria-hidden="true">/</span>
              <button v-if="c.go" type="button" class="max-w-[14rem] truncate gx-link" data-test="ops-conc-crumb" @click="c.go()">{{ c.label }}</button>
              <span v-else class="max-w-[14rem] truncate text-fg" aria-current="location" data-test="ops-conc-here">{{ c.label }}</span>
            </li>
          </ol>
        </nav>
        <!-- The breadcrumb says the level; the level's name is there for screen readers (and the 用户 view). -->
        <span class="ml-auto shrink-0">
          <span :class="view === 'resource' && 'sr-only'" data-test="ops-conc-level">{{ levelTitle }}</span><span v-if="view === 'user'"> · </span>{{ t('ops.conc.rows', { n: count }) }}
        </span>
      </div>
      <p v-for="n in notes" :key="n.key" class="mb-2 text-caption text-warning-700" :data-test="`ops-conc-note-${n.key}`">{{ n.text }}</p>
      <p v-if="people.failed.value && dimension === 'user'" class="mb-2 text-caption text-fg-muted" data-test="ops-who-failed">{{ t('usage.resolveFailed') }}</p>

      <!-- The public group: its models in service, each with its providers (opened in place). -->
      <template v-if="dimension === 'model'">
        <GxEmpty v-if="models.length === 0" class="py-6" data-test="ops-conc-empty">{{ t('ops.conc.noModels') }}</GxEmpty>
        <div v-else class="relative min-h-[180px] flex-1">
          <ul class="absolute inset-0 divide-y divide-border overflow-y-auto pr-1.5" data-test="ops-conc-models">
            <!-- As the live table of models and accounts reads: a model is a row in the medium weight with its figures at the right; its
                 providers are rows under it, set in 16px and muted, their state a pill at the right. -->
            <li v-for="m in models" :key="m.code" class="py-2" data-test="ops-conc-model">
              <div class="flex items-center justify-between gap-3">
                <button
                  type="button"
                  class="flex min-w-0 items-center gap-1 rounded text-left text-body font-medium text-fg hover:text-brand-600"
                  :aria-expanded="isOpen(m.code)"
                  :aria-controls="`ops-conc-providers-${m.id}`"
                  :title="m.title"
                  data-test="ops-conc-model-toggle"
                  @click="toggle(m.code)"
                >
                  <GxIcon name="chevronRight" :class="['shrink-0 text-fg-muted transition-transform', isOpen(m.code) && 'rotate-90']" />
                  <span class="truncate">{{ m.code }}</span>
                </button>
                <span class="shrink-0 tabular-nums text-body" :title="liveHint" data-test="ops-conc-model-live">
                  <span :class="m.inflight ? 'text-fg' : 'text-fg-muted'">{{ t('ops.conc.inflight', { n: orDash(m.inflight) }) }}</span>
                  <span class="text-fg-muted"> · </span>
                  <span :class="m.queued ? 'font-medium text-warning-700' : 'text-fg-muted'">{{ t('ops.conc.waiting', { n: orDash(m.queued) }) }}</span>
                </span>
              </div>
              <div class="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1 pl-5 text-caption text-fg-muted">
                <span data-test="ops-conc-providers">{{ m.availability }}</span>
                <GxStatusBadge v-if="m.pendingTag" :status="m.pendingTag.tone" :label="m.pendingTag.text" :title="m.pendingTag.title" data-test="ops-conc-pending" />
              </div>
              <ul v-if="isOpen(m.code)" :id="`ops-conc-providers-${m.id}`" class="mt-2 space-y-2 pl-9" data-test="ops-conc-provider-list">
                <li v-for="p in m.providers" :key="p.accountId" :class="p.kind === 'off' && !p.inflight && 'opacity-60'" data-test="ops-conc-provider">
                  <div class="flex items-center justify-between gap-2">
                    <span class="min-w-0 truncate text-body text-fg-muted" :title="p.title">
                      {{ p.name }} <span v-if="p.vendor" class="ml-0.5 text-caption">{{ p.vendor }}</span>
                    </span>
                    <GxStatusBadge v-if="p.tag" :status="p.tag.tone" :label="p.tag.text" :title="p.tag.title" data-test="ops-conc-provider-state" />
                  </div>
                  <div class="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-caption">
                    <span :class="['tabular-nums', p.inflight ? 'text-fg' : 'text-fg-muted']" :title="t('ops.conc.modelInflightHint')" data-test="ops-conc-provider-live">{{ t('ops.conc.modelInflight', { n: orDash(p.inflight) }) }}</span>
                    <!-- The account's own figures (every model on it): the same under each model it serves. -->
                    <span class="tabular-nums text-fg-muted" :title="p.shared > 1 ? t('ops.conc.sharedHint', { n: p.shared }) : t('ops.conc.accountWide')" data-test="ops-conc-provider-account">
                      {{ t('ops.conc.accountLoad', { used: orDash(p.used), max: orDash(p.max) }) }} · {{ t('ops.conc.waiting', { n: orDash(p.waiting) }) }}
                    </span>
                    <span v-if="p.shared > 1" class="text-fg-muted underline decoration-dotted underline-offset-2" :title="t('ops.conc.sharedHint', { n: p.shared })" data-test="ops-conc-shared">{{ t('ops.conc.shared', { n: p.shared }) }}</span>
                  </div>
                </li>
              </ul>
            </li>
          </ul>
        </div>
      </template>

      <template v-else>
        <GxEmpty v-if="rows.length === 0" class="py-6" data-test="ops-conc-empty">{{ t('ops.conc.empty') }}</GxEmpty>
        <div v-else class="relative min-h-[180px] flex-1">
          <ul class="absolute inset-0 divide-y divide-border overflow-y-auto" data-test="ops-conc-rows">
            <li v-for="r in rows" :key="r.key" class="py-2" data-test="ops-conc-row">
              <div class="flex items-center justify-between gap-2">
                <button v-if="r.pick" type="button" class="min-w-0 truncate text-left text-body font-medium gx-link" :title="r.pickTitle" data-test="ops-conc-pick" @click="r.pick()">{{ r.name }}</button>
                <PersonCell v-else-if="r.user" :id="r.user.id" :email="r.user.email" :people="people.people.value" class="min-w-0" />
                <span v-else class="min-w-0 truncate text-body font-medium text-fg">{{ r.name }}</span>
                <span :class="['shrink-0 tabular-nums text-body', levelText(r.load)]" data-test="ops-conc-load">{{ r.used }} / {{ r.max }} · {{ r.load }}%</span>
              </div>
              <div class="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-surface-2" aria-hidden="true">
                <div :class="['h-full', levelBar(r.load)]" :style="{ width: `${Math.min(100, Math.max(0, r.load))}%` }"></div>
              </div>
              <div class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-caption text-fg-muted">
                <span v-if="r.accounts" data-test="ops-conc-accounts">{{ t('ops.conc.available', { a: r.accounts.available, n: r.accounts.total }) }}</span>
                <span v-if="r.platformOnly" :title="t('ops.conc.platformOnlyHint', { platform: platformLabel(props.platform) })" data-test="ops-conc-scope">{{ t('ops.conc.platformOnly') }}</span>
                <GxStatusBadge v-if="r.accounts && r.accounts.rateLimited > 0" status="warning" :label="t('ops.conc.rateLimited', { count: r.accounts.rateLimited })" />
                <GxStatusBadge v-if="r.accounts && r.accounts.errors > 0" status="danger" :label="t('ops.conc.errorAccounts', { count: r.accounts.errors })" />
                <template v-if="r.state">
                  <GxStatusBadge :status="stateTag(r.state).tone" :label="stateTag(r.state).text" :title="stateTag(r.state).title" />
                  <span v-if="r.state.error && r.state.message" class="truncate">{{ r.state.message }}</span>
                </template>
                <span v-if="r.waiting > 0" data-test="ops-conc-queue">{{ t('ops.conc.queued', { count: r.waiting }) }}</span>
              </div>
            </li>
          </ul>
        </div>
      </template>
    </template>
  </OpsCard>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { getCatalogServing, type CatalogServing, type ServingModel, type ServingSource } from '@/api/catalogServing'
import { getLiveDashboard, type LiveDashboard, type LiveModel } from '@/api/dashboardAdmin'
import { liveOnlyAccounts } from '@/views/dashboard/liveMetrics'
import { errorKey, errorMessage } from '@/api/errors'
import { getOpsAvailability, getOpsConcurrency, getOpsUserConcurrency, type OpsAvailability, type OpsConcurrency, type OpsUserConcurrency } from '@/api/ops'
import { platformLabel } from '@/api/limits'
import { GxSkeleton, GxStatusBadge, GxEmpty } from '@/components/base'
import { Segmented } from '@/components/house'
import { GxIcon } from '@/components/icons'
import PanelError from '@/views/dashboard/PanelError.vue'
import { num, orDash } from './loaded'
import OpsCard from './OpsCard.vue'
import PersonCell from './PersonCell.vue'
import { useOpsPeople } from './people'

/**
 * 并发 / 排队: how loaded the accounts are. The level follows the page's filter: no filter lists the platforms,
 * a platform its groups, a group its accounts (with whether each can take requests), and a platform or group
 * row is a way into the next level (it sets that filter); the breadcrumb goes back up. 用户 lists the upstream
 * users by what they hold, named through the native-user resolver. Refreshed with the rest of the page
 * (`refreshToken`).
 *
 * The catalog's public group lists its models in service instead of its accounts (aliases are not models: their
 * traffic is counted on the model they point to). Three reads make that level, each one allowed to fail alone:
 * - the catalog (GET /gatex/admin/catalog/serving): which models, and which accounts serve each (its providers);
 * - GateX's in-flight requests made through this group (GET /gatex/admin/dashboard/live?group_id=): a model's
 *   requests in flight now, those of them not yet on an account (排队: waiting for the user's own concurrency slot,
 *   or still choosing one; a request waiting for its chosen account's slot is on that account, in the provider's
 *   in-flight figure and the account's queue), and how many are on each provider (a model without requests reads 0;
 *   the same model through another group is not counted);
 * - upstream's concurrency and availability of the group's accounts: each provider account's slots in use, its
 *   limit and its queue (the whole account: the same under every model it serves) and whether it can take requests.
 * A model has no load percentage: the limits are the accounts'. Its providers are its catalog sources (the disabled
 * ones listed last: an account still in the group with the code in its mapping can still be routed to) and any other
 * account of the group its requests are on now, so the in-flight figures of the rows add up to the model's (less what
 * waits for an account). Which group is the public one is known from the catalog read; until then a group is read as accounts,
 * and the in-flight requests are only asked for there.
 */
const props = defineProps<{ platform: string; groupId: number | null; refreshToken: number }>()
const emit = defineEmits<{ (e: 'selectPlatform', platform: string): void; (e: 'selectGroup', id: number): void; (e: 'refused'): void }>()
const { t } = useI18n()
const people = useOpsPeople()

const view = ref<'resource' | 'user'>('resource')
const viewOptions = computed(() => [
  { value: 'resource' as const, label: t('ops.conc.resource') },
  { value: 'user' as const, label: t('ops.conc.user') }
])

const clock = (): string => new Date().toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' })

const loading = ref(true)
/** Of the upstream read (concurrency and availability, or the users); `at` is when its data is from. */
const error = ref('')
const at = ref('')
const conc = ref<OpsConcurrency | null>(null)
const avail = ref<OpsAvailability | null>(null)
const users = ref<OpsUserConcurrency | null>(null)
/** The catalog's models in service and the in-flight requests, with the error and time of their last reads. */
const serving = ref<CatalogServing | null>(null)
const live = ref<LiveDashboard | null>(null)
const side = reactive({ servingError: '', servingAt: '', liveError: '', liveAt: '' })
/** The public group, once a catalog read said it (undefined: not known yet; null: none). Kept across levels. */
let knownPublic: number | null | undefined
/** The group whose catalog read already told what it is in this visit (a group that is not the public one is not asked again). */
let checkedFor: number | null = null
/** Group names seen in any answer, so that the breadcrumb names a group before its own level has answered. */
const groupNames = reactive(new Map<number, string>())
/** The models opened to their providers (kept across refreshes, dropped with the level). */
const open = ref(new Set<string>())

/** A group is the public one: its level lists models. */
const modelLevel = computed(() => view.value === 'resource' && !!props.groupId && serving.value !== null && serving.value.group_id === props.groupId)
const upstreamHas = computed(() => (view.value === 'user' ? !!users.value : !!conc.value && !!avail.value))
const hasData = computed(() => upstreamHas.value || modelLevel.value)
const staleText = computed(() => (error.value && upstreamHas.value ? t('ops.stale', { time: at.value }) : ''))
/** The realtime monitor off in the ops settings: the endpoints say so, and there is nothing to list. */
const enabled = computed(() => (view.value === 'user' ? (users.value?.enabled ?? true) : (conc.value?.enabled ?? true) && (avail.value?.enabled ?? true)))

type Settled<T> = { ok: true; value: T } | { ok: false; reason: unknown }
const settle = <T,>(p: Promise<T>): Promise<Settled<T>> => p.then((value) => ({ ok: true as const, value }), (reason: unknown) => ({ ok: false as const, reason }))

let controller: AbortController | null = null
async function load(): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  loading.value = true
  if (view.value === 'user') await loadUsers(mine.signal)
  else await loadResources(mine.signal)
  if (!mine.signal.aborted) loading.value = false
}

/** The message of a failed read; null when it was cancelled (another read took over). */
function failure(e: unknown, signal: AbortSignal, ops: boolean): string | null {
  if (signal.aborted || axios.isCancel(e)) return null
  if (ops && errorKey(e) === 'OPS_DISABLED') emit('refused')
  return errorMessage(e, t('house.list.loadFailed'))
}

async function loadUsers(signal: AbortSignal): Promise<void> {
  try {
    const u = await getOpsUserConcurrency(signal)
    if (signal.aborted) return
    users.value = u
    void people.resolve(Object.values(u.user ?? {}).map((x) => x.user_id), signal)
    error.value = ''
    at.value = clock()
  } catch (e) {
    const msg = failure(e, signal, true)
    if (msg !== null) error.value = msg
  }
}

/**
 * Upstream's figures of the level, and at a group what the catalog says of it; at the public group also the
 * in-flight requests (at once when the group is known to be it, else after the catalog said so). Everything that
 * came back is put on screen together, so no level ever shows one read's new figures beside another's old ones.
 */
async function loadResources(signal: AbortSignal): Promise<void> {
  const gid = props.groupId
  const f = { platform: props.platform || undefined, group_id: gid }
  const askServing = !!gid && (knownPublic === gid || checkedFor !== gid)
  const askLive = !!gid && knownPublic === gid
  // The requests made through this group only: the same model through another group is not this group's. Nothing of
  // the finished requests' latency is shown here, so they are not read.
  const liveRead = () => settle(getLiveDashboard({ window_minutes: 1, group_id: gid ?? undefined, latency: false }, signal))
  const [up, sv, first] = await Promise.all([
    settle(Promise.all([getOpsConcurrency(f, signal), getOpsAvailability(f, signal)])),
    askServing ? settle(getCatalogServing(signal)) : Promise.resolve(null),
    askLive ? liveRead() : Promise.resolve(null)
  ])
  if (signal.aborted) return
  let lv = first
  if (!askLive && gid && sv?.ok && sv.value.group_id === gid) {
    lv = await liveRead()
    if (signal.aborted) return
  }
  const now = clock()
  if (up.ok) {
    conc.value = up.value[0]
    avail.value = up.value[1]
    error.value = ''
    at.value = now
    for (const g of [...Object.values(up.value[0].group ?? {}), ...Object.values(up.value[1].group ?? {})]) {
      if (typeof g.group_id === 'number' && g.group_name) groupNames.set(g.group_id, g.group_name)
    }
  } else {
    const msg = failure(up.reason, signal, true)
    if (msg !== null) error.value = msg
  }
  if (sv) {
    if (sv.ok) {
      serving.value = sv.value
      Object.assign(side, { servingError: '', servingAt: now })
      knownPublic = sv.value.group_id
      checkedFor = gid
    } else {
      side.servingError = failure(sv.reason, signal, false) ?? side.servingError
    }
  }
  if (lv) {
    if (lv.ok) {
      live.value = lv.value
      Object.assign(side, { liveError: '', liveAt: now })
    } else {
      side.liveError = failure(lv.reason, signal, false) ?? side.liveError
    }
  }
}

onMounted(load)
onBeforeUnmount(() => controller?.abort())
watch(() => props.refreshToken, () => void load())
// Another filter or view is another list: ask again, and do not show the old one under the new name.
watch(
  () => [props.platform, props.groupId, view.value] as const,
  () => {
    // Whatever list was shown is gone: the skeleton until the new one is there (no resource rows under "用户", no old users on the way back).
    conc.value = null
    avail.value = null
    users.value = null
    serving.value = null
    live.value = null
    error.value = ''
    Object.assign(side, { servingError: '', servingAt: '', liveError: '', liveAt: '' })
    checkedFor = null
    open.value = new Set()
    void load()
  }
)

const dimension = computed<'platform' | 'group' | 'account' | 'model' | 'user'>(() =>
  view.value === 'user' ? 'user' : modelLevel.value ? 'model' : props.groupId ? 'account' : props.platform ? 'group' : 'platform'
)
const levelTitle = computed(() => t(`ops.conc.by.${dimension.value}`))
const count = computed(() => (dimension.value === 'model' ? models.value.length : rows.value.length))

/** All platforms / the platform / the group: every level above the one shown is a way back to it. */
const crumbs = computed(() => {
  const out: Array<{ key: string; label: string; go?: () => void }> = [{ key: 'all', label: t('ops.conc.all'), go: props.platform || props.groupId ? () => emit('selectPlatform', '') : undefined }]
  if (props.platform) out.push({ key: 'platform', label: platformLabel(props.platform), go: props.groupId ? () => emit('selectPlatform', props.platform) : undefined })
  if (props.groupId) out.push({ key: 'group', label: groupNames.get(props.groupId) ?? `#${props.groupId}` })
  return out
})

/** What did not come back at this level, and what is shown instead. */
const notes = computed(() => {
  const out: Array<{ key: string; text: string }> = []
  if (view.value !== 'resource' || !props.groupId) return out
  if (dimension.value === 'model') {
    if (error.value && !upstreamHas.value) out.push({ key: 'upstream', text: t('ops.conc.note.upstream') })
    if (side.servingError) out.push({ key: 'catalog', text: t('ops.conc.note.staleCatalog', { time: side.servingAt }) })
    if (side.liveError) out.push({ key: 'live', text: live.value ? t('ops.conc.note.staleLive', { time: side.liveAt }) : t('ops.conc.note.live') })
    // The answering instance could not read the others' (Redis): its own requests only.
    else if (live.value?.warning) out.push({ key: 'liveLocal', text: t('ops.conc.note.liveLocal') })
  } else if (side.servingError && !serving.value) {
    out.push({ key: 'catalog', text: t('ops.conc.note.catalog') })
  }
  return out
})

interface AccountState {
  available: boolean
  error: boolean
  message: string
  limitedFor: number | null
  overloadedFor: number | null
}

interface Row {
  key: string
  name: string
  used: number
  max: number
  load: number
  waiting: number
  accounts?: { total: number; available: number; rateLimited: number; errors: number }
  /** A group spanning platforms (composite) under one platform: its figures are that platform's accounts only. */
  platformOnly?: boolean
  state?: AccountState
  user?: { id: number; email: string }
  pick?: () => void
  pickTitle?: string
}

const pct = (used: number, max: number): number => (max > 0 ? Math.round((used / max) * 100) : 0)

function stateOf(av: OpsAvailability['account'][string]): AccountState {
  return {
    available: !!av.is_available,
    error: !!av.has_error,
    message: String(av.error_message ?? ''),
    limitedFor: av.is_rate_limited ? num(av.rate_limit_remaining_sec) : null,
    overloadedFor: av.is_overloaded ? num(av.overload_remaining_sec) : null
  }
}

/** Platforms and groups: the accounts' availability next to the concurrency they hold. */
function summary(level: 'platform' | 'group'): Row[] {
  const c = conc.value?.[level] ?? {}
  const a = avail.value?.[level] ?? {}
  const keys = new Set([...Object.keys(c), ...Object.keys(a)])
  return [...keys]
    .map((k): Row | null => {
      const load = c[k] ?? {}
      const av = a[k] ?? {}
      const gid = (load as { group_id?: number }).group_id ?? (av as { group_id?: number }).group_id
      const plat = String((load as { platform?: string }).platform ?? (av as { platform?: string }).platform ?? (level === 'platform' ? k : ''))
      // The server already scoped the accounts to the platform; a composite group (the catalog's public group) spans platforms.
      if (level === 'group' && props.platform && plat && plat !== 'composite' && plat !== props.platform) return null
      const total = num(av.total_accounts)
      const used = num(load.current_in_use)
      const max = num(load.max_capacity)
      return {
        key: k,
        name: level === 'platform' ? platformLabel(k) : String((load as { group_name?: string }).group_name ?? (av as { group_name?: string }).group_name ?? `#${k}`),
        used,
        max,
        load: pct(used, max),
        waiting: num(load.waiting_in_queue),
        accounts: { total, available: num(av.available_count), rateLimited: num(av.rate_limit_count), errors: num(av.error_count) },
        platformOnly: level === 'group' && !!props.platform && plat === 'composite',
        pick: level === 'platform' ? () => emit('selectPlatform', k) : typeof gid === 'number' ? () => emit('selectGroup', gid) : undefined,
        pickTitle: level === 'platform' ? t('ops.chart.pickPlatform', { name: platformLabel(k) }) : t('ops.chart.pickGroup', { name: (load as { group_name?: string }).group_name ?? k })
      }
    })
    .filter((r): r is Row => r !== null)
    .sort((x, y) => y.load - x.load)
}

function accountRows(): Row[] {
  const c = conc.value?.account ?? {}
  const a = avail.value?.account ?? {}
  return [...new Set([...Object.keys(c), ...Object.keys(a)])]
    .map((k): Row | null => {
      const load = c[k] ?? {}
      const av = a[k] ?? {}
      if (props.groupId && load.group_id !== props.groupId && av.group_id !== props.groupId) return null
      return {
        key: k,
        name: String(load.account_name ?? av.account_name ?? `#${k}`),
        used: num(load.current_in_use),
        max: num(load.max_capacity),
        // The server's load is a raw ratio (13.333...): whole percent on screen.
        load: Math.round(num(load.load_percentage)),
        waiting: num(load.waiting_in_queue),
        state: stateOf(av)
      }
    })
    .filter((r): r is Row => r !== null)
    .sort((x, y) => Number(y.state!.error) - Number(x.state!.error) || Number(y.state!.limitedFor !== null) - Number(x.state!.limitedFor !== null) || y.load - x.load)
}

function userRows(): Row[] {
  return Object.entries(users.value?.user ?? {})
    .map(([k, u]): Row => ({
      key: k,
      name: u.user_email || `#${k}`,
      used: num(u.current_in_use),
      max: num(u.max_capacity),
      load: Math.round(num(u.load_percentage)),
      waiting: num(u.waiting_in_queue),
      user: { id: num(u.user_id), email: u.user_email ?? '' }
    }))
    .sort((x, y) => y.used - x.used || y.load - x.load)
}

const rows = computed<Row[]>(() => (dimension.value === 'user' ? userRows() : dimension.value === 'account' ? accountRows() : dimension.value === 'model' ? [] : summary(dimension.value)))

/* ---- the public group: models and their providers ---- */

interface Tag {
  tone: 'neutral' | 'success' | 'warning' | 'danger'
  text: string
  title?: string
}

interface ProviderRow {
  accountId: number
  /**
   * source: an enabled catalog source (a provider of the model); off: a disabled one (still listed: an account that
   * stays in the group with the code in its mapping can still be routed to); extra: not a source, but the model's
   * requests are in flight on it now (the in-flight figures of the rows then add up to the model's).
   */
  kind: 'source' | 'off' | 'extra'
  name: string
  vendor: string
  title: string
  available: boolean
  /** This model's requests in flight on the account; null: the in-flight read is missing. */
  inflight: number | null
  /** The whole account (every model on it); null: not known. */
  used: number | null
  max: number | null
  waiting: number | null
  /** Null: the availability read is missing. */
  tag: Tag | null
  /** Under how many models of the group the account is listed (its figures are the same under each). */
  shared: number
}

interface ModelRow {
  id: number
  code: string
  title: string
  /** A publication or a delist not applied yet. */
  pendingTag: Tag | null
  /** Null: the in-flight read is missing (a model without requests is 0). */
  inflight: number | null
  queued: number | null
  availability: string
  providers: ProviderRow[]
}

function stateTag(s: AccountState): Tag {
  if (s.error) return { tone: 'danger', text: t('ops.conc.accountError'), title: s.message || undefined }
  if (s.limitedFor !== null) return { tone: 'warning', text: waitText('limited', s.limitedFor) }
  if (s.overloadedFor !== null) return { tone: 'warning', text: waitText('overloaded', s.overloadedFor) }
  if (s.available) return { tone: 'success', text: t('ops.conc.accountOk') }
  return { tone: 'neutral', text: t('ops.conc.unavailable') }
}

interface ProviderIn {
  id: number
  name: string
  vendor: string
  upstream: string
  kind: ProviderRow['kind']
  /** An extra account that is a source of the model's queued version (a publication in progress). */
  next?: boolean
  /** A source the last reconciliation dropped (not routed to by the catalog), with why when known. */
  unapplied?: { reason: ServingSource['unapplied_reason']; error: string }
}

/** Why a source is not applied: as its account reads now, and the model's last publication error. */
function unappliedHint(a: ProviderIn): string {
  const u = a.unapplied!
  // Nothing wrong with the account now, but the model failed (dropped for a variant conflict, say): the
  // error says why, and "the next reconciliation takes it" would not be true.
  if (!u.reason && u.error) return t('ops.conc.notAppliedOnlyError', { error: u.error })
  const why = t(`ops.conc.notAppliedHint.${u.reason || 'none'}`, { upstream: a.upstream })
  return u.error ? t('ops.conc.notAppliedError', { why, error: u.error }) : why
}

/** One account under one model: a catalog source, or an account the model's requests are on now (`extra`). */
function providerRow(a: ProviderIn, l: LiveModel | undefined): ProviderRow {
  const key = String(a.id)
  const load = conc.value ? conc.value.account?.[key] : undefined
  const av = avail.value ? avail.value.account?.[key] : undefined
  const name = a.name || `#${a.id}`
  let tag: Tag | null = null
  if (a.kind === 'off') tag = { tone: 'neutral', text: t('ops.conc.sourceOff'), title: t('ops.conc.sourceOffHint') }
  else if (a.kind === 'extra' && a.next) tag = { tone: 'neutral', text: t('ops.conc.nextSource'), title: t('ops.conc.nextSourceHint') }
  else if (a.kind === 'extra') tag = { tone: 'neutral', text: t('ops.conc.extraSource'), title: t('ops.conc.extraSourceHint') }
  else if (!a.name) tag = { tone: 'danger', text: t('ops.conc.accountGone') }
  else if (a.unapplied) tag = { tone: 'warning', text: t('ops.conc.notApplied'), title: unappliedHint(a) }
  else if (avail.value) tag = av ? stateTag(stateOf(av)) : { tone: 'neutral', text: t('ops.conc.notInGroup') }
  const known = (v: number | undefined): number | null => (conc.value && load ? num(v) : null)
  return {
    accountId: a.id,
    kind: a.kind,
    name,
    vendor: a.vendor,
    title: a.upstream ? t('ops.conc.upstreamModel', { name, upstream: a.upstream }) : name,
    // A provider the catalog routes to now, and that can take requests.
    available: a.kind === 'source' && !!a.name && !a.unapplied && !!av?.is_available,
    inflight: live.value ? num(l?.accounts.find((acc) => acc.account_id === a.id)?.counts.in_flight) : null,
    used: known(load?.current_in_use),
    max: known(load?.max_capacity),
    waiting: known(load?.waiting_in_queue),
    tag,
    shared: 0
  }
}

/** A publication (its new version queued) or a delist not applied yet, with the last error when there is one. */
function pendingTag(m: ServingModel): Tag | null {
  if (!m.pending_action) return null
  const publish = m.pending_action === 'publish'
  const hint = t(publish ? 'ops.conc.publishingHint' : 'ops.conc.delistingHint')
  return {
    tone: publish && !m.last_publish_error ? 'neutral' : 'warning',
    text: t(publish ? 'ops.conc.publishing' : 'ops.conc.delisting'),
    title: m.last_publish_error ? t('ops.conc.pendingError', { hint, error: m.last_publish_error }) : hint
  }
}

const sourceOf = (x: ServingSource, m: ServingModel): ProviderIn => ({
  id: x.account_id,
  name: x.account_name,
  vendor: x.provider_kind === 'self_hosted' ? t('ops.conc.selfHosted') : x.vendor_name,
  upstream: x.upstream_model,
  kind: x.enabled ? 'source' : 'off',
  unapplied: x.enabled && !x.applied ? { reason: x.unapplied_reason, error: m.last_publish_error } : undefined
})

const models = computed<ModelRow[]>(() => {
  const s = serving.value
  if (!s || dimension.value !== 'model') return []
  const inflight = new Map((live.value?.models ?? []).map((m) => [m.model, m]))
  const all = s.models.map((m): ModelRow & { platform: string } => {
    const l = inflight.get(m.code)
    const sources = m.sources.map((x) => providerRow(sourceOf(x, m), l))
    // The model's requests on an account that is not one of its sources (requests not yet on an account are 排队), if
    // upstream lists that account in this group.
    const inGroup = (id: number) => !!conc.value?.account?.[String(id)] || !!avail.value?.account?.[String(id)]
    // A publication in progress: the queued version's new sources may take requests before it is applied; say so.
    const next = new Set(m.pending_action === 'publish' ? m.pending_account_ids : [])
    const extra = liveOnlyAccounts(live.value, m.code, m.sources.map((x) => x.account_id)).filter((acc) => inGroup(acc.account_id)).map((acc) =>
      providerRow({ id: acc.account_id, name: conc.value?.account?.[String(acc.account_id)]?.account_name || acc.name, vendor: '', upstream: '', kind: 'extra', next: next.has(acc.account_id) }, l)
    )
    // The catalog's order (the order the sources were added), then the extra accounts, the disabled sources last.
    const providers = [...sources.filter((p) => p.kind === 'source'), ...extra, ...sources.filter((p) => p.kind === 'off')]
    const on = providers.filter((p) => p.kind === 'source')
    return {
      id: m.id,
      code: m.code,
      platform: m.platform,
      title: m.display_name && m.display_name !== m.code ? `${m.code} · ${m.display_name}` : m.code,
      pendingTag: pendingTag(m),
      inflight: live.value ? num(l?.counts.in_flight) : null,
      queued: live.value ? num(l?.counts.queued) : null,
      availability: avail.value ? t('ops.conc.providers', { a: on.filter((p) => p.available).length, n: on.length }) : t('ops.conc.providerCount', { n: on.length }),
      providers
    }
  })
  // An account listed under several models shows the same account figures under each: say under how many.
  const listed = new Map<number, number>()
  for (const m of all) for (const p of m.providers) listed.set(p.accountId, (listed.get(p.accountId) ?? 0) + 1)
  for (const m of all) for (const p of m.providers) p.shared = listed.get(p.accountId) ?? 0
  // By code: a refresh never moves a row (an open one stays where it is).
  return all.filter((m) => !props.platform || m.platform === props.platform).sort((x, y) => x.code.localeCompare(y.code))
})

/** What a model's 在途 and 排队 count; the instances they cover as the in-flight answer says (local: this one only). */
const liveHint = computed(() => t('ops.conc.liveHint', { scope: t(`ops.conc.liveScope.${live.value?.scope === 'local' ? 'local' : 'cluster'}`) }))

const isOpen = (code: string): boolean => open.value.has(code)
function toggle(code: string): void {
  const next = new Set(open.value)
  if (!next.delete(code)) next.add(code)
  open.value = next
}

const levelText = (l: number): string => (l >= 90 ? 'text-danger-500' : l >= 70 ? 'text-warning-700' : 'text-fg')
/** Colour is for a load that is high; an ordinary one is the house blue (green would call it a verdict). */
const levelBar = (l: number): string => (l >= 90 ? 'bg-danger-500' : l >= 70 ? 'bg-warning-500' : 'bg-brand-500')
/** `限流 2 分钟`; the state alone when under a second is left (or upstream gave no time), never `限流 0 秒`. */
function waitText(kind: 'limited' | 'overloaded', seconds: number): string {
  return seconds >= 1 ? t(`ops.conc.${kind}For`, { time: duration(seconds) }) : t(`ops.conc.${kind}`)
}
/** `45 秒`, `3 分钟`, `2 小时` of a remaining wait. */
function duration(seconds: number): string {
  if (seconds < 60) return t('duration.s', { s: Math.max(0, Math.round(seconds)) })
  if (seconds < 3600) return t('duration.m', { m: Math.floor(seconds / 60) })
  return t('duration.h', { h: Math.floor(seconds / 3600) })
}
</script>
