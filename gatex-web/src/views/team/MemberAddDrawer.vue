<template>
  <GxDrawer :show="show" :title="person ? t('platform.users.joinTeamTitle', { name: person.email }) : t('team.members.addTitle')" size="md" :close-on-click-outside="false" @close="requestClose">
    <form id="member-add-form" novalidate @submit.prevent="submit">
      <div class="gx-form-item">
        <label for="member-team" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('team.members.team') }}</label>
        <TeamPicker id="member-team" v-model="teamId" :teams="teams" :disabled-ids="disabledIds" :aria-label="t('team.members.team')" :error="!!errors.team" />
        <p v-if="errors.team" class="gx-form-error">{{ errors.team }}</p>
      </div>
      <GxInput id="member-email" v-model="email" class="gx-form-item" type="email" :label="t('team.members.email')" :error="errors.email" required maxlength="254" autocomplete="off" :readonly="!!person" />
      <GxInput v-if="!person" id="member-name" v-model="displayName" class="gx-form-item" :label="t('team.members.name')" :error="errors.name" maxlength="100" autocomplete="off" />
      <div class="gx-form-item">
        <label for="member-role" class="gx-form-label">{{ t('team.members.role') }}</label>
        <GxSelect id="member-role" :aria-label="t('team.members.role')" :model-value="role" :options="roleOptions" :searchable="false" @update:model-value="(v) => (role = v as MemberRole)" />
      </div>
      <p v-if="errors.form" class="gx-form-error" data-test="member-add-error">{{ errors.form }}</p>
    </form>
    <template #footer>
      <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="member-add-form" variant="primary" :loading="submitting" data-test="member-add-save">{{ t('team.members.add') }}</GxButton>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { createMember } from '@/api/team'
import { errorKey, errorMessage } from '@/api/errors'
import type { CreateMemberResult, MemberRole, TeamNode } from '@/api/types'
import { GxButton, GxDrawer, GxInput, GxSelect } from '@/components/base'
import { TeamPicker } from '@/components/house'

const props = defineProps<{
  show: boolean
  teams: TeamNode[]
  defaultTeamId: number | null
  /**
   * 用户管理 → 成员关系 → 加入团队: an existing person joins another team. The e-mail is fixed, the name is
   * the person's own (not asked), and the teams where the person already has a live membership are disabled.
   */
  person?: { email: string; takenTeamIds: number[] } | null
}>()
const emit = defineEmits<{
  (e: 'close'): void
  /** The member was added (also on 202). `result.temp_password` is present once for a new person. */
  (e: 'added', result: CreateMemberResult, pending: boolean): void
}>()
const { t } = useI18n()

/** A disabled team cannot take members (409 GATEX_TEAM_DISABLED). */
const disabledIds = computed(() => [...props.teams.filter((x) => x.status !== 'active').map((x) => x.id), ...(props.person?.takenTeamIds ?? [])])
const teamId = ref<number | null>(null)
const email = ref('')
const displayName = ref('')
const role = ref<MemberRole>('team_member')
const submitting = ref(false)
const errors = reactive<Record<string, string>>({})

const roleOptions = computed(() => [
  { value: 'team_member', label: t('role.team_member') },
  { value: 'team_admin', label: t('role.team_admin') }
])

watch(
  () => props.show,
  (open) => {
    if (!open) return
    for (const k of Object.keys(errors)) delete errors[k]
    teamId.value = props.defaultTeamId
    email.value = props.person?.email ?? ''
    displayName.value = ''
    role.value = 'team_member'
    setTimeout(() => document.getElementById(props.person ? 'member-team' : 'member-email')?.focus(), 0)
  },
  { immediate: true }
)

const EMAIL = /^[^@\s]+@[^@\s]+\.[^@\s]+$/

function requestClose() {
  if (!submitting.value) emit('close')
}

async function submit() {
  if (submitting.value) return
  for (const k of Object.keys(errors)) delete errors[k]
  if (teamId.value === null) errors.team = t('team.members.teamRequired')
  if (!EMAIL.test(email.value.trim())) errors.email = t('team.members.emailInvalid')
  if (Object.keys(errors).length) {
    document.getElementById(errors.team ? 'member-team' : 'member-email')?.focus()
    return
  }
  submitting.value = true
  try {
    const res = await createMember(teamId.value!, { email: email.value.trim(), display_name: displayName.value.trim() || undefined, role: role.value })
    emit('added', res.data, !!res.warning)
  } catch (e) {
    const key = errorKey(e)
    if (key === 'GATEX_INVALID_EMAIL') errors.email = errorMessage(e)
    else errors.form = errorMessage(e)
  } finally {
    submitting.value = false
  }
}
</script>
