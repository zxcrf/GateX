<template>
  <div class="flex flex-col gap-4" data-test="subscriptions">
    <QueryFilter @search="list.search" @reset="list.reset()">
      <QueryField :label="t('billing.subs.member')">
        <template #default="{ id }">
          <MemberSelect :id="id" :model-value="list.filters.user" :root-id="rootId" include-removed clearable :fallback-label="filterLabel" :placeholder="t('billing.subs.allMembers')" :aria-label="t('billing.subs.member')" data-test="member-filter" @update:model-value="(v) => list.apply({ user: v })" />
        </template>
      </QueryField>
      <QueryField :label="t('billing.subs.group')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('billing.subs.group')" :model-value="list.filters.group ?? ''" :options="groupFilterOptions" :searchable="false" data-test="group-filter" @update:model-value="(v) => list.apply({ group: v === '' || v === null ? null : Number(v) })" />
        </template>
      </QueryField>
      <QueryField :label="t('billing.subs.col.status')">
        <template #default="{ id }">
          <GxSelect :id="id" :aria-label="t('billing.subs.col.status')" :model-value="list.filters.status" :options="statusOptions" :searchable="false" data-test="status-filter" @update:model-value="(v) => list.apply({ status: v as StatusFilter })" />
        </template>
      </QueryField>
      <template #extra>
        <GxButton data-test="plans-open" @click="openPlans">{{ t('billing.plans.open') }}</GxButton>
        <GxButton :disabled="!canAssign" :title="assignBlocked || undefined" data-test="assign-team-open" @click="teamOpen = true">{{ t('billing.subs.assignTeam') }}</GxButton>
        <GxButton variant="primary" :disabled="!canAssign" :title="assignBlocked || undefined" data-test="assign-open" @click="assignOpen = true">{{ t('billing.subs.assign') }}</GxButton>
      </template>
    </QueryFilter>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" :class="refreshing && 'opacity-60'" :aria-busy="list.loading.value" data-focus-fallback tabindex="-1" data-test="subscriptions-table">
      <GxDataTable :columns="columns" :data="list.items.value" :loading="initialLoading" row-key="id">
        <template #cell-member="{ row }">
          <span v-if="who.get((row as AdminSubscription).user_id)" class="block min-w-0" data-test="sub-member">
            <span class="flex items-center gap-2">
              <span class="truncate text-fg">{{ resolvedName(who.get((row as AdminSubscription).user_id)!) }}</span>
              <GxStatusBadge v-if="memberState((row as AdminSubscription).user_id)" status="warning" :label="t(`billing.subs.memberState.${memberState((row as AdminSubscription).user_id)}`)" data-test="sub-member-state" />
            </span>
            <span class="block truncate text-caption text-fg-muted">{{ who.get((row as AdminSubscription).user_id)!.team.name }}</span>
          </span>
          <span v-else class="text-fg-muted" data-test="sub-member">{{ t('billing.subs.memberUnknown', { id: (row as AdminSubscription).user_id }) }}</span>
        </template>
        <template #cell-group="{ row }">
          <p class="truncate text-fg" data-test="sub-group">{{ groupName(row as AdminSubscription) }}</p>
          <template v-for="c in changesOf(row as AdminSubscription)" :key="c.id">
            <p v-if="c.status === 'pending'" class="flex items-center gap-2 text-caption text-warning-700" data-test="sub-change-pending">
              <span>{{ t('billing.subs.change.pending', { date: formatDateTime(c.effective_at), plan: planName(c.to_plan_id) }) }}</span>
              <GxButton variant="link" size="sm" :disabled="busy !== 0" data-test="sub-change-cancel" @click="cancelRow = { sub: row as AdminSubscription, change: c }">{{ t('billing.subs.change.cancel') }}</GxButton>
            </p>
            <p v-if="c.status === 'pending' && c.last_error" class="max-w-[240px] truncate text-caption text-danger-500" :title="c.last_error" data-test="sub-change-error">{{ t('billing.subs.change.failed', { error: c.last_error }) }}</p>
            <p v-if="c.status === 'applied'" class="text-caption text-fg-muted" data-test="sub-change-applied">{{ t(c.kind === 'upgrade' ? 'billing.subs.change.upgraded' : 'billing.subs.change.downgraded', { plan: planName(c.to_plan_id) }) }}</p>
          </template>
          <p v-if="(row as AdminSubscription).notes" class="max-w-[200px] truncate text-caption text-fg-muted" :title="(row as AdminSubscription).notes" data-test="sub-notes">{{ (row as AdminSubscription).notes }}</p>
        </template>
        <template #cell-status="{ row }">
          <GxStatusBadge :status="STATUS_TONE[shownStatus(row as AdminSubscription)]" :label="t(`billing.subs.status.${shownStatus(row as AdminSubscription)}`)" data-test="sub-status" />
        </template>
        <template v-for="w in WINDOWS" :key="w" #[`cell-${w}`]="{ row }">
          <div class="min-w-[96px]" :data-test="`sub-${w}`">
            <p class="tabular-nums text-fg">{{ usedText(row as AdminSubscription, w) }}</p>
            <div v-if="limitOf(row as AdminSubscription, w)" class="mt-1 h-1 overflow-hidden rounded bg-canvas-hover" aria-hidden="true">
              <div :class="['h-full rounded', barTone(row as AdminSubscription, w)]" :style="{ width: `${Math.min(100, share(row as AdminSubscription, w))}%` }"></div>
            </div>
          </div>
        </template>
        <template #cell-expires="{ row }">
          <p :class="['tabular-nums', isLapsed(row as AdminSubscription) ? 'text-danger-500' : 'text-fg']" data-test="sub-expires">{{ formatDateTime((row as AdminSubscription).expires_at) }}</p>
          <p v-if="(row as AdminSubscription).revoked_at" class="text-caption text-fg-muted" data-test="sub-revoked-at">{{ t('billing.subs.revokedAt', { date: formatDateTime((row as AdminSubscription).revoked_at) }) }}</p>
        </template>
        <template #cell-actions="{ row }">
          <!-- AIStack DataTableActions: the first action an icon-only text button (its label the tooltip), the rest behind ⋮ -->
          <div class="flex items-center justify-start gap-1">
            <template v-if="shownStatus(row as AdminSubscription) !== 'revoked'">
              <GxButton variant="text" size="sm" :disabled="busy !== 0" :aria-label="t('billing.subs.extend')" :title="t('billing.subs.extend')" data-test="sub-extend" @click="extendRow = row as AdminSubscription">
                <template #icon><GxIcon name="calendarClock" /></template>
              </GxButton>
              <GxDropdown align="right" :min-width="0">
                <template #trigger="{ triggerAttrs }">
                  <GxButton
                    variant="text"
                    size="sm"
                    :loading="busy === (row as AdminSubscription).id"
                    :disabled="busy !== 0"
                    :aria-label="t('common.more')"
                    :title="t('common.more')"
                    data-test="sub-more"
                    v-bind="triggerAttrs"
                  >
                    <template #icon><GxIcon name="moreVertical" /></template>
                  </GxButton>
                </template>
                <GxDropdownItem data-test="sub-reset" @click="resetRow = row as AdminSubscription">
                  <template #icon><span class="inline-flex w-[13px] justify-center"><GxIcon name="refresh" size="12px" /></span></template>
                  {{ t('billing.subs.reset') }}
                </GxDropdownItem>
                <GxDropdownItem danger data-test="sub-revoke" @click="revokeRow = row as AdminSubscription">
                  <template #icon><span class="inline-flex w-[13px] justify-center"><GxIcon name="closeCircle" size="12px" /></span></template>
                  {{ t('billing.subs.revoke') }}
                </GxDropdownItem>
              </GxDropdown>
            </template>
            <GxButton v-else variant="text" size="sm" :loading="busy === (row as AdminSubscription).id" :disabled="busy !== 0" :aria-label="t('billing.subs.restore')" :title="t('billing.subs.restore')" data-test="sub-restore" @click="restoreRow = row as AdminSubscription">
              <template #icon><GxIcon name="refresh" /></template>
            </GxButton>
          </div>
        </template>
        <template #empty><TableEmpty :error="list.error.value" :filtered="list.filtered.value" :title="t('billing.subs.empty')" @retry="list.reload" @reset="list.reset()" /></template>
      </GxDataTable>
      <GxPagination v-if="list.total.value > 0" :total="list.total.value" :page="list.page.value" :page-size="list.pageSize.value" @update:page="list.setPage" @update:page-size="list.setPageSize" />
    </div>

    <!-- A dialog closed after a submission that failed may have been applied by the server: the list is read again. -->
    <SubscriptionAssignDialog :show="assignOpen" :root-id="rootId" :plans="plans" @close="(dirty) => closed(() => (assignOpen = false), dirty)" @done="afterWrite(() => (assignOpen = false))" />
    <SubscriptionTeamAssignDialog :show="teamOpen" :plans="plans" :teams="scope.teams.value" @close="(dirty) => closed(() => (teamOpen = false), dirty)" @done="afterWrite(() => (teamOpen = false))" />
    <SubscriptionPlansDialog v-if="!plansTo" :show="plansOpen" @close="plansOpen = false" @changed="plansChanged" />
    <SubscriptionExtendDialog :show="!!extendRow" :sub="extendRow" :name="nameOf(extendRow)" @close="(dirty) => closed(() => (extendRow = null), dirty)" @done="afterWrite(() => (extendRow = null))" />
    <SubscriptionResetDialog :show="!!resetRow" :sub="resetRow" :name="nameOf(resetRow)" @close="(dirty) => closed(() => (resetRow = null), dirty)" @done="afterWrite(() => (resetRow = null))" />
    <GxConfirmDialog
      :show="!!revokeRow"
      danger
      :title="t('billing.subs.revokeTitle')"
      :message="revokeRow ? t('billing.subs.revokeMessage', { name: nameOf(revokeRow), group: groupName(revokeRow) }) : ''"
      :confirm-text="t('billing.subs.revoke')"
      :cancel-text="t('common.cancel')"
      @confirm="revoke"
      @cancel="revokeRow = null"
    />
    <GxConfirmDialog
      :show="!!restoreRow"
      :title="t('billing.subs.restoreTitle')"
      :message="restoreRow ? t('billing.subs.restoreMessage', { name: nameOf(restoreRow), group: groupName(restoreRow) }) : ''"
      :confirm-text="t('billing.subs.restore')"
      :cancel-text="t('common.cancel')"
      @confirm="restore"
      @cancel="restoreRow = null"
    />
    <GxConfirmDialog
      :show="!!cancelRow"
      :title="t('billing.subs.change.cancelTitle')"
      :message="cancelRow ? t('billing.subs.change.cancelMessage', { name: nameOf(cancelRow.sub), date: formatDateTime(cancelRow.change.effective_at), plan: planName(cancelRow.change.to_plan_id) }) : ''"
      :confirm-text="t('billing.subs.change.cancel')"
      :cancel-text="t('common.cancel')"
      @confirm="cancelChange"
      @cancel="cancelRow = null"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import type { ResolvedNativeUser } from '@/api/admin'
import { errorMessage } from '@/api/errors'
import { listSubscriptions, revokeSubscription, SUBSCRIPTION_STATUSES, type AdminSubscription } from '@/api/subscriptions'
import { cancelPlanChange, listPlanChanges, listPlans, restorePlanSubscription, type PlanChange, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { GxButton, GxConfirmDialog, GxDataTable, GxDropdown, GxDropdownItem, GxPagination, GxSelect, GxStatusBadge, useToast, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { formatDateTime, formatMoney, QueryField, QueryFilter, TableEmpty } from '@/components/house'
import { enumField, idField } from '@/composables/listFields'
import { createNativeResolver, resolvedName } from '@/composables/nativeUsers'
import { useListPage } from '@/composables/useListPage'
import { useTeamScope } from '@/composables/useTeamScope'
import MemberSelect from './MemberSelect.vue'
import SubscriptionAssignDialog from './SubscriptionAssignDialog.vue'
import SubscriptionExtendDialog from './SubscriptionExtendDialog.vue'
import SubscriptionPlansDialog from './SubscriptionPlansDialog.vue'
import SubscriptionResetDialog from './SubscriptionResetDialog.vue'
import SubscriptionTeamAssignDialog from './SubscriptionTeamAssignDialog.vue'
import { assignable, isLapsed, shownStatus } from './subscriptionHelpers'
import { sharePlanNames } from '@/composables/planNames'
import { subscriptionGroupLabel } from '@/utils/groupLabel'

/**
 * 订阅: the subscriptions of the whole platform (upstream `/admin/subscriptions`), newest first, each hung on
 * a member row (one person in one team) that the native-user resolver names, and named by its plan (套餐:
 * Plus, Pro …, managed in the 套餐 dialog). A plan is assigned to a member row (upgrade now, downgrade at the end
 * of the term), extended, reset, revoked and restored here; a scheduled downgrade is shown on the subscription it
 * replaces and can be canceled. Redeem codes and payment orders stay in the console. The list filters by member,
 * plan and status on the server; the team is not a filter of the upstream list (it only narrows the member
 * search). The panel is the 订阅 tab of 账单 & 充值 and the 订购关系 tab of 套餐订购; there the plans have a tab of
 * their own (`plansTo`), which the 套餐 button opens instead of the dialog.
 */
const props = defineProps<{ plansTo?: RouteLocationRaw }>()
const { t } = useI18n()
const router = useRouter()
const toast = useToast()
const scope = useTeamScope()
const resolver = createNativeResolver()

const WINDOWS = ['daily', 'weekly', 'monthly'] as const
type StatusFilter = (typeof SUBSCRIPTION_STATUSES)[number] | ''
const STATUS_TONE = { active: 'success', expired: 'default', suspended: 'warning', revoked: 'danger' } as const

const who = ref(new Map<number, ResolvedNativeUser>())
async function lookUp(ids: number[]): Promise<void> {
  try {
    const found = await resolver.resolve(ids)
    const next = new Map(who.value)
    for (const [id, r] of found) if (r) next.set(id, r)
    who.value = next
  } catch {
    // Best effort: "账号 #id" stays.
  }
}

const list = useListPage({
  fields: { user: idField(), group: idField(), status: enumField(SUBSCRIPTION_STATUSES) },
  fetch: async ({ page, pageSize, filters, signal }) => {
    const res = await listSubscriptions({ page, page_size: pageSize, status: filters.status, user_id: filters.user, group_id: filters.group }, signal)
    void lookUp(res.items.map((r) => r.user_id))
    void loadChanges(res.items.map((r) => r.id))
    return { items: res.items, total: res.total }
  }
})
const initialLoading = computed(() => list.loading.value && list.items.value.length === 0)
const refreshing = computed(() => list.loading.value && list.items.value.length > 0)

/* ---- the plans (what an assignment names, and the names of the subscriptions' groups) ---- */
const plans = ref<SubscriptionPlan[]>([])
const plansFailed = ref(false)
const plansLoaded = ref(false)
let plansController: AbortController | null = null
function tookPlans(list: SubscriptionPlan[]): void {
  plans.value = [...list].sort((a, b) => a.tier - b.tier)
  plansLoaded.value = true
  plansFailed.value = false
  sharePlanNames(plans.value)
}
onMounted(async () => {
  plansController = new AbortController()
  try {
    tookPlans(await listPlans(plansController.signal))
  } catch {
    plansFailed.value = true
  }
  // A filter set by the URL names a member: say who (the member search does not know it yet).
  if (list.filters.user !== null) void lookUp([list.filters.user])
})
onBeforeUnmount(() => {
  plansController?.abort()
  changesController?.abort()
})
const planByGroup = computed(() => new Map(plans.value.filter((p) => p.group_id !== null).map((p) => [p.group_id!, p])))
const planName = (id: number): string => plans.value.find((p) => p.id === id)?.name ?? `#${id}`

/** A plan was created, edited, reordered, disabled or deleted: the plans and the list (its bars) are read again. */
function plansChanged(next: SubscriptionPlan[]): void {
  tookPlans(next)
  void list.reload()
}

/* ---- plan changes of the rows on the page: a scheduled downgrade, or what replaced the subscription ---- */
const changes = ref(new Map<number, PlanChange[]>())
let changesController: AbortController | null = null
async function loadChanges(ids: number[]): Promise<void> {
  changesController?.abort()
  const mine = (changesController = new AbortController())
  try {
    const found = await listPlanChanges(ids, mine.signal)
    if (mine !== changesController) return
    const next = new Map<number, PlanChange[]>()
    for (const c of found) next.set(c.from_subscription_id, [...(next.get(c.from_subscription_id) ?? []), c])
    changes.value = next
  } catch {
    // Best effort: the rows stand without their changes.
    if (mine === changesController) changes.value = new Map()
  }
}
const changesOf = (s: AdminSubscription): PlanChange[] => changes.value.get(s.id) ?? []

const rootId = computed(() => {
  const all = scope.teams.value
  return all.length ? all.reduce((a, b) => (b.depth < a.depth ? b : a)).id : null
})
const canAssign = computed(() => rootId.value !== null && plansLoaded.value && plans.value.some(assignable))
/** Why the assign buttons are off: the plans or the teams are not there (yet), and which. */
const assignBlocked = computed(() => {
  if (plansFailed.value) return t('billing.subs.plansFailed')
  if (plansLoaded.value && !plans.value.some(assignable)) return t('billing.subs.planNone')
  if (rootId.value !== null) return ''
  return scope.loading.value ? t('billing.subs.membersLoading') : t('http.requestFailed')
})

const groupFilterOptions = computed(() => [{ value: '', label: t('billing.subs.allGroups') }, ...plans.value.filter((p) => p.group_id !== null).map((p) => ({ value: p.group_id!, label: p.name }))])
const statusOptions = computed(() => [{ value: '', label: t('billing.subs.allStatus') }, ...SUBSCRIPTION_STATUSES.map((s) => ({ value: s, label: t(`billing.subs.status.${s}`) }))])
const filterLabel = computed(() => {
  const w = list.filters.user === null ? undefined : who.value.get(list.filters.user)
  return w ? `${resolvedName(w)} · ${w.team.name}` : undefined
})

const columns = computed<Column[]>(() => [
  { key: 'member', label: t('billing.subs.col.member') },
  { key: 'group', label: t('billing.subs.col.group') },
  { key: 'status', label: t('billing.subs.col.status') },
  { key: 'daily', label: t('billing.subs.col.daily') },
  { key: 'weekly', label: t('billing.subs.col.weekly') },
  { key: 'monthly', label: t('billing.subs.col.monthly') },
  { key: 'expires', label: t('billing.subs.col.expires') },
  { key: 'actions', label: t('billing.subs.col.actions'), width: 80 }
])

const memberState = (userId: number): '' | 'removed' | 'disabled' => {
  const w = who.value.get(userId)
  return !w ? '' : w.member_status === 'removed' || w.member_purged ? 'removed' : w.member_status === 'disabled' ? 'disabled' : ''
}
const limitOf = (s: AdminSubscription, w: (typeof WINDOWS)[number]): number => s.group?.[`${w}_limit_usd`] ?? 0
const usedOf = (s: AdminSubscription, w: (typeof WINDOWS)[number]): number => s[`${w}_usage_usd`] ?? 0
const share = (s: AdminSubscription, w: (typeof WINDOWS)[number]): number => (limitOf(s, w) > 0 ? (usedOf(s, w) / limitOf(s, w)) * 100 : 0)
const barTone = (s: AdminSubscription, w: (typeof WINDOWS)[number]): string => (share(s, w) >= 100 ? 'bg-danger-500' : share(s, w) >= 80 ? 'bg-warning-500' : 'bg-brand-500')
const usedText = (s: AdminSubscription, w: (typeof WINDOWS)[number]): string => (limitOf(s, w) > 0 ? `${formatMoney(usedOf(s, w), 2)} / ${formatMoney(limitOf(s, w), 2)}` : usedOf(s, w) > 0 ? `${formatMoney(usedOf(s, w), 2)} / ${t('billing.subs.unlimited')}` : t('billing.subs.unlimited'))

const nameOf = (s: AdminSubscription | null): string => {
  if (!s) return ''
  const w = who.value.get(s.user_id)
  return w ? `${resolvedName(w)} · ${w.team.name}` : t('billing.subs.memberUnknown', { id: s.user_id })
}
const groupName = (s: AdminSubscription): string => planByGroup.value.get(s.group_id)?.name ?? (s.group?.name ? subscriptionGroupLabel(s.group.name) : `#${s.group_id}`)

/* ---- writes ---- */
const assignOpen = ref(false)
const teamOpen = ref(false)
const plansOpen = ref(false)
const openPlans = (): void => {
  if (props.plansTo) void router.replace(props.plansTo)
  else plansOpen.value = true
}
const extendRow = ref<AdminSubscription | null>(null)
const resetRow = ref<AdminSubscription | null>(null)
const revokeRow = ref<AdminSubscription | null>(null)
const restoreRow = ref<AdminSubscription | null>(null)
const cancelRow = ref<{ sub: AdminSubscription; change: PlanChange } | null>(null)
/** The subscription being revoked or restored (0 = none); the other rows wait for the list that follows. */
const busy = ref(0)

/** A dialog was closed without a result: after a failed submission (`dirty`) the list is read again too. */
function closed(close: () => void, dirty: boolean): void {
  close()
  if (dirty) void list.reload()
}

/** A write is done: the dialog closes and the list shows what is true now. */
function afterWrite(close: () => void): void {
  close()
  void list.reload()
}

async function revoke(): Promise<void> {
  const row = revokeRow.value
  revokeRow.value = null
  if (!row || busy.value) return
  busy.value = row.id
  try {
    await revokeSubscription(row.id)
    toast.success(t('billing.subs.revoked'))
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    await list.reload()
    busy.value = 0
  }
}

async function restore(): Promise<void> {
  const row = restoreRow.value
  restoreRow.value = null
  if (!row || busy.value) return
  busy.value = row.id
  try {
    await restorePlanSubscription(row.id)
    toast.success(t('billing.subs.restored'))
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    await list.reload()
    busy.value = 0
  }
}

async function cancelChange(): Promise<void> {
  const row = cancelRow.value
  cancelRow.value = null
  if (!row || busy.value) return
  busy.value = row.sub.id
  try {
    await cancelPlanChange(row.change.id)
    toast.success(t('billing.subs.change.canceled'))
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    await list.reload()
    busy.value = 0
  }
}
</script>
