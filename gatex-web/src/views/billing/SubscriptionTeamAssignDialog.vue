<template>
  <GxModal :show="show" :title="t('billing.subs.assignTeam')" size="md" @close="requestClose">
    <div v-if="result" class="space-y-3" data-test="team-result">
      <GxAlert v-if="result.stopped" type="warning" data-test="team-stopped">
        {{ t('billing.subs.teamStopped', { done: result.stopped.done, total: result.stopped.total }) }}
        <span class="mt-1 block text-danger-500" data-test="team-stopped-reason">{{ result.stopped.message }}</span>
      </GxAlert>
      <p class="text-body text-fg" data-test="team-result-counts">{{ t('billing.subs.teamResult', { created: result.created, reused: result.reused, failed: result.failures.length }) }}</p>
      <div v-if="result.failures.length" data-test="team-failures">
        <p class="mb-1 text-caption text-fg-muted">{{ t('billing.subs.teamFailures') }}</p>
        <ul class="max-h-[200px] space-y-1 overflow-auto text-caption text-fg">
          <li v-for="(f, i) in result.failures" :key="i" class="flex justify-between gap-3"><span class="truncate">{{ f.name }}</span><span class="shrink-0 text-danger-500" :title="f.raw">{{ f.message }}</span></li>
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
        <label for="sub-team-group" class="gx-form-label">{{ t('billing.subs.group') }}</label>
        <GxSelect id="sub-team-group" v-model="group" :options="groupOptions" :searchable="false" :placeholder="t('billing.subs.pickGroup')" :aria-label="t('billing.subs.group')" :disabled="groups.length === 0" :error="!!errors.group" data-test="team-group" />
        <p v-if="errors.group" class="gx-form-error">{{ errors.group }}</p>
        <p v-if="groups.length === 0" class="mt-1 text-caption text-fg-muted">{{ t('billing.subs.groupNone') }}</p>
        <p v-else-if="selectedGroup" class="mt-1 text-caption tabular-nums text-fg-muted" data-test="team-group-limits">{{ t('billing.subs.groupUnits', limits) }}</p>
      </div>
      <GxAlert v-if="notGranted" type="warning" data-test="team-not-granted">{{ t('billing.subs.notGranted') }}</GxAlert>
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
import { subscriptionGroupLabel } from '@/utils/groupLabel'
import { errorMessage } from '@/api/errors'
import { bulkAssignSubscriptions, type AdminGroup } from '@/api/subscriptions'
import { getTeamGroups, listMembers } from '@/api/team'
import type { MemberView, TeamListItem } from '@/api/types'
import { GxAlert, GxButton, GxInput, GxModal, GxSelect } from '@/components/base'
import { TeamPicker } from '@/components/house'
import { groupLimitsParts } from './subscriptionHelpers'

/**
 * 按团队分配: one subscription for every active member of one team (the team itself, not its subtree). "Active"
 * is the member row being active AND usable (the team chain and the person are not disabled), the same as the
 * member picker offers. The server takes at most 100 members a call, so a bigger team goes in several calls;
 * assigning is idempotent per member (an existing one is kept, an expired one renewed), so a run that stopped
 * half way can be run again. What happened to each member is shown at the end, with the reason for every
 * failure, and a run that stopped says how far it got.
 */
const props = defineProps<{ show: boolean; groups: AdminGroup[]; teams: TeamListItem[] }>()
/** `done` after a result: the page reads the list again (also when the dialog is closed with the X or Esc). */
const emit = defineEmits<{ (e: 'close', dirty: boolean): void; (e: 'done'): void }>()
const { t, te } = useI18n()

interface Failure {
  id: number
  name: string
  /** In words (or generic); the server's own text is `raw`. */
  message: string
  raw: string
}
interface Result {
  created: number
  reused: number
  failures: Failure[]
  /** The run stopped before the end: how many members were answered of how many, and why. */
  stopped?: { done: number; total: number; message: string }
}

const team = ref<number | null>(null)
const group = ref<number | null>(null)
const days = ref('30')
const notes = ref('')
const submitting = ref(false)
const errors = reactive<Record<string, string>>({})
const members = ref<MemberView[] | null>(null)
const membersState = ref<'idle' | 'loading' | 'failed'>('idle')
const granted = ref<number[] | null>(null)
const result = ref<Result | null>(null)

const groupOptions = computed(() => props.groups.map((g) => ({ value: g.id, label: subscriptionGroupLabel(g.name) })))
const selectedGroup = computed(() => props.groups.find((g) => g.id === group.value) ?? null)
const limits = computed(() => (selectedGroup.value ? groupLimitsParts(selectedGroup.value, t('billing.subs.unlimited')) : { daily: '', weekly: '', monthly: '' }))
const notGranted = computed(() => !!group.value && team.value !== null && granted.value !== null && !granted.value.includes(group.value))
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
    group.value = props.groups.length === 1 ? props.groups[0].id : null
    days.value = '30'
    notes.value = ''
    members.value = null
    membersState.value = 'idle'
    granted.value = null
    result.value = null
  },
  { immediate: true }
)

let token = 0
/** The usable members of a team (every page); the grants of the team are only a hint, read after them. */
async function loadMembers(id: number | null): Promise<void> {
  // Every change counts, a cleared choice too: an answer for the team that was left must not land.
  const mine = ++token
  members.value = null
  granted.value = null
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
    return
  }
  try {
    const grants = (await getTeamGroups(id)).map((g) => g.group_id)
    if (mine === token) granted.value = grants
  } catch {
    // The note is only a hint; without it the assignment is as possible as before.
  }
}
watch(team, (id) => void loadMembers(id))

/** The dialog is closed by any way (Cancel, the X, Esc): after a result the page reads the list again. */
function requestClose(): void {
  if (submitting.value) return
  if (result.value) emit('done')
  else emit('close', false)
}

/**
 * A member's failure in `errors` is the service's own print of the error: `error: code=409 reason="X"
 * message="..." metadata=map[...]` (or a plain database message). A known reason is put in words; an unknown
 * one shows its quoted message; text with no reason at all is a generic failure. The server's text is kept as
 * the tooltip.
 */
function failureText(raw: string): string {
  const reason = /reason="([A-Z_]+)"/.exec(raw)?.[1]
  if (!reason) return t('billing.subs.assignFailed')
  if (reason === 'SUBSCRIPTION_ASSIGN_CONFLICT') return t('billing.subs.conflictShort')
  if (te(`apiError.${reason}`)) return t(`apiError.${reason}`)
  // The message is %q-quoted: an escaped quote inside it (\") does not end it.
  const quoted = /message="((?:[^"\\]|\\.)*)"/.exec(raw)?.[1]
  return quoted ? quoted.replace(/\\(.)/g, '$1') : t('billing.subs.assignFailed')
}

async function submit(): Promise<void> {
  if (submitting.value) return
  for (const k of Object.keys(errors)) delete errors[k]
  if (team.value === null) errors.team = t('billing.subs.pickTeam')
  if (group.value === null) errors.group = t('billing.subs.pickGroup')
  const n = Number(days.value.trim())
  if (!/^\d+$/.test(days.value.trim()) || n < 1 || n > 36500) errors.days = t('billing.subs.validityInvalid')
  if (notes.value.length > 500) errors.notes = t('billing.subs.notesTooLong')
  if (Object.keys(errors).length || !members.value?.length || blocked.value) return
  submitting.value = true
  const nameOf = new Map(members.value.map((m) => [m.native_user_id, m.person.display_name || m.person.email]))
  const ids = members.value.map((m) => m.native_user_id)
  const out: Result = { created: 0, reused: 0, failures: [] }
  let answered = 0
  try {
    for (let i = 0; i < ids.length; i += 100) {
      const batch = ids.slice(i, i + 100)
      const res = await bulkAssignSubscriptions({ user_ids: batch, group_id: group.value!, validity_days: n, ...(notes.value.trim() ? { notes: notes.value.trim() } : {}) })
      answered += batch.length
      out.created += res.created_count
      out.reused += res.reused_count
      for (const line of res.errors) {
        // `user <id>: <what the service printed>`
        const m = /^user (\d+): (.*)$/s.exec(line)
        const id = m ? Number(m[1]) : 0
        const raw = m ? m[2] : line
        out.failures.push({ id, name: nameOf.get(id) ?? (m ? `#${m[1]}` : ''), message: failureText(raw), raw })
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
