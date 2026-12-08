<template>
  <GxModal :show="show" :title="t('billing.subs.assignTeam')" size="md" @close="requestClose">
    <div v-if="result" class="space-y-3" data-test="team-result">
      <GxAlert v-if="result.stopped" type="warning" data-test="team-stopped">
        {{ t('billing.subs.teamStopped', { done: result.stopped.done, total: result.stopped.total }) }}
        <span class="mt-1 block text-danger-500" data-test="team-stopped-reason">{{ result.stopped.message }}</span>
      </GxAlert>
      <p class="text-body text-fg" data-test="team-result-counts">{{ t('billing.subs.teamResult', { ...result.counts, failed: result.failed }) }}</p>
      <div v-if="result.failures.length" data-test="team-failures">
        <p class="mb-1 text-caption text-fg-muted">{{ t('billing.subs.teamFailures') }}</p>
        <ul class="max-h-[200px] space-y-1 overflow-auto text-caption text-fg">
          <li v-for="(f, i) in result.failures" :key="i" class="flex justify-between gap-3"><span class="truncate">{{ f.name }}</span><span class="min-w-0 text-right text-danger-500">{{ f.message }}</span></li>
        </ul>
      </div>
    </div>
    <form v-else id="sub-team-form" class="space-y-4" novalidate @submit.prevent="submit">
      <div class="gx-form-item min-w-0">
        <label for="sub-team-team" class="gx-form-label">{{ t('billing.subs.team') }}</label>
        <TeamPicker id="sub-team-team" v-model="team" :teams="teams" :placeholder="t('billing.subs.pickTeam')" :aria-label="t('billing.subs.team')" :error="!!errors.team" data-test="team-team" />
        <p v-if="errors.team" class="gx-form-error">{{ errors.team }}</p>
        <p v-if="team !== null" class="mt-1 flex items-center gap-2 text-caption text-fg-muted" data-test="team-members">
          <span>{{ membersText }}</span>
          <GxButton v-if="membersState === 'failed'" size="sm" variant="link" data-test="team-members-retry" @click="loadMembers(team)">{{ t('billing.subs.teamMembersRetry') }}</GxButton>
        </p>
      </div>
      <div class="gx-form-item min-w-0">
        <label for="sub-team-plan" class="gx-form-label">{{ t('billing.subs.group') }}</label>
        <GxSelect id="sub-team-plan" v-model="plan" :options="planOptions" :searchable="false" :placeholder="t('billing.subs.pickPlan')" :aria-label="t('billing.subs.group')" :disabled="!anyAssignable" :error="!!errors.plan" data-test="team-plan" />
        <p v-if="errors.plan" class="gx-form-error">{{ errors.plan }}</p>
        <p v-if="!anyAssignable" class="mt-1 text-caption text-fg-muted">{{ t('billing.subs.planNone') }}</p>
        <p v-else-if="selected" class="mt-1 text-caption tabular-nums text-fg-muted" data-test="team-plan-limits">{{ t('billing.subs.groupUnits', planLimitsParts(selected, t('billing.subs.unlimited'))) }}</p>
      </div>
      <p class="text-caption text-fg-muted">{{ t('billing.subs.planRule') }}</p>
      <GxInput id="sub-team-days" v-model="days" class="gx-form-item" type="text" inputmode="numeric" :label="t('billing.subs.validity')" :error="errors.days" required autocomplete="off" />
      <GxInput id="sub-team-notes" v-model="notes" class="gx-form-item" :label="t('billing.subs.notes')" :error="errors.notes" maxlength="500" autocomplete="off" />
      <p v-if="errors.form" class="gx-form-error" data-test="team-error">{{ errors.form }}</p>
    </form>
    <template #footer>
      <template v-if="result">
        <GxButton variant="primary" data-test="team-done" @click="emit('done')">{{ t('billing.subs.teamDone') }}</GxButton>
      </template>
      <template v-else>
        <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
        <GxButton type="submit" form="sub-team-form" variant="primary" :loading="submitting" :disabled="blocked !== ''" :title="blocked || undefined" data-test="team-save">{{ t('billing.subs.assignConfirm') }}</GxButton>
      </template>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { assignPlan, type PlanAction, type SubscriptionPlan } from '@/api/subscriptionPlans'
import { listMembers } from '@/api/team'
import type { MemberView, TeamListItem } from '@/api/types'
import { GxAlert, GxButton, GxInput, GxModal, GxSelect } from '@/components/base'
import { TeamPicker } from '@/components/house'
import { assignable, assignErrorText, planLimitsParts } from './subscriptionHelpers'

/**
 * 按团队分配: one plan for every active member of one team (the team itself, not its subtree). "Active" is the
 * member row being active AND usable (the team chain and the person are not disabled), the same as the member
 * picker offers. Each member gets the plan by the plan rules (opened, extended, upgraded now, or a downgrade
 * scheduled for the end of their term). The members go 100 a call, so a big team shows progress in steps; a run
 * that stopped half way can be run again (who already holds the plan is extended by the days again, so run it
 * for the members that are left only if that matters). What happened is counted at the end, with the reason for
 * every failure, and a run that stopped says how far it got.
 */
const props = defineProps<{ show: boolean; plans: SubscriptionPlan[]; teams: TeamListItem[] }>()
/** `done` after a result: the page reads the list again (also when the dialog is closed with the X or Esc). */
const emit = defineEmits<{ (e: 'close', dirty: boolean): void; (e: 'done'): void }>()
const { t } = useI18n()

/** Members one call names (the server takes up to MAX_PLAN_ASSIGN_USERS; smaller steps show progress). */
const BATCH = 100

interface Failure {
  id: number
  name: string
  message: string
}
type Counted = Exclude<PlanAction, 'failed'>
interface Result {
  counts: Record<Counted, number>
  /** Members that got nothing. */
  failed: number
  /** Their reasons, and what an upgrade left undone. */
  failures: Failure[]
  /** The run stopped before the end: how many members were answered of how many, and why. */
  stopped?: { done: number; total: number; message: string }
}

const team = ref<number | null>(null)
const plan = ref<number | null>(null)
const days = ref('30')
const notes = ref('')
const submitting = ref(false)
const errors = reactive<Record<string, string>>({})
const members = ref<MemberView[] | null>(null)
const membersState = ref<'idle' | 'loading' | 'failed'>('idle')
const result = ref<Result | null>(null)

const anyAssignable = computed(() => props.plans.some(assignable))
const planOptions = computed(() =>
  props.plans.map((p) => ({
    value: p.id,
    label: assignable(p) ? p.name : t('billing.subs.planOff', { name: p.name, why: p.disabled ? t('billing.subs.planOffDisabled') : t('billing.subs.planOffNotReady') }),
    disabled: !assignable(p)
  }))
)
const selected = computed(() => props.plans.find((p) => p.id === plan.value) ?? null)
const membersText = computed(() => (membersState.value === 'loading' ? t('billing.subs.teamMembersLoading') : membersState.value === 'failed' ? t('billing.subs.teamMembersFailed') : members.value === null ? '' : members.value.length === 0 ? t('billing.subs.teamMembersNone') : t('billing.subs.teamMembers', { count: members.value.length })))
/** Why the button is off (empty = it is on). */
const blocked = computed(() => {
  if (team.value === null) return ''
  if (membersState.value === 'loading') return t('billing.subs.teamMembersLoading')
  if (membersState.value === 'failed') return t('billing.subs.teamMembersFailed')
  return members.value !== null && members.value.length === 0 ? t('billing.subs.teamMembersNone') : ''
})

watch(
  () => props.show,
  (open) => {
    if (!open) return
    for (const k of Object.keys(errors)) delete errors[k]
    team.value = null
    const usable = props.plans.filter(assignable)
    plan.value = usable.length === 1 ? usable[0].id : null
    days.value = '30'
    notes.value = ''
    members.value = null
    membersState.value = 'idle'
    result.value = null
  },
  { immediate: true }
)

let token = 0
/** The usable members of a team (every page). */
async function loadMembers(id: number | null): Promise<void> {
  // Every change counts, a cleared choice too: an answer for the team that was left must not land.
  const mine = ++token
  members.value = null
  membersState.value = 'idle'
  if (id === null) return
  membersState.value = 'loading'
  try {
    const all: MemberView[] = []
    for (let page = 1; ; page++) {
      const res = await listMembers(id, { status: 'active', page, page_size: 100 })
      all.push(...res.items)
      if (all.length >= res.total || res.items.length === 0) break
    }
    if (mine !== token) return
    // A member row that is active but cannot be used (the team or the person is disabled) is not assigned to.
    members.value = all.filter((m) => m.status === 'active' && m.effective_status === 'active')
    membersState.value = 'idle'
  } catch {
    if (mine !== token) return
    membersState.value = 'failed'
  }
}
watch(team, (id) => void loadMembers(id))

/** The dialog is closed by any way (Cancel, the X, Esc): after a result the page reads the list again. */
function requestClose(): void {
  if (submitting.value) return
  if (result.value) emit('done')
  else emit('close', false)
}

async function submit(): Promise<void> {
  if (submitting.value) return
  for (const k of Object.keys(errors)) delete errors[k]
  if (team.value === null) errors.team = t('billing.subs.pickTeam')
  if (plan.value === null || !selected.value || !assignable(selected.value)) errors.plan = t('billing.subs.pickPlan')
  const n = Number(days.value.trim())
  if (!/^\d+$/.test(days.value.trim()) || n < 1 || n > 36500) errors.days = t('billing.subs.validityInvalid')
  if (notes.value.length > 500) errors.notes = t('billing.subs.notesTooLong')
  if (Object.keys(errors).length || !members.value?.length || blocked.value) return
  submitting.value = true
  const nameOf = new Map(members.value.map((m) => [m.native_user_id, m.person.display_name || m.person.email]))
  const ids = members.value.map((m) => m.native_user_id)
  const out: Result = { counts: { assigned: 0, extended: 0, upgraded: 0, scheduled: 0 }, failed: 0, failures: [] }
  let answered = 0
  try {
    for (let i = 0; i < ids.length; i += BATCH) {
      const batch = ids.slice(i, i + BATCH)
      const res = await assignPlan(plan.value!, { user_ids: batch, validity_days: n, ...(notes.value.trim() ? { notes: notes.value.trim() } : {}) })
      answered += batch.length
      for (const r of res.items) {
        if (r.action === 'failed') {
          out.failed++
          out.failures.push({ id: r.user_id, name: nameOf.get(r.user_id) ?? `#${r.user_id}`, message: assignErrorText(r.error, t) })
        } else {
          out.counts[r.action]++
          // An upgrade in place with a step left undone is listed too, with what is left.
          if (r.error) out.failures.push({ id: r.user_id, name: nameOf.get(r.user_id) ?? `#${r.user_id}`, message: t('billing.subs.upgradeLeftover', { error: r.error }) })
        }
      }
    }
    // The result dialog is the one place the counts are told (no toast beside it).
    result.value = out
  } catch (e) {
    // A call that failed as a whole: what the earlier calls did stands. With anything answered the result is
    // shown with how far the run got; with nothing answered the form stays, with the reason.
    const message = errorMessage(e)
    if (answered > 0) result.value = { ...out, stopped: { done: answered, total: ids.length, message } }
    else errors.form = message
  } finally {
    submitting.value = false
  }
}
</script>
