<template>
  <GxModal :show="show" :title="t('platform.users.createTitle')" size="md" @close="emit('close')">
    <form id="user-create-form" novalidate @submit.prevent="submit">
      <GxInput id="user-create-email" v-model="form.email" class="gx-form-item" type="email" :label="t('team.members.email')" :error="errors.email" required maxlength="254" autocomplete="off" />
      <GxInput id="user-create-name" v-model="form.name" class="gx-form-item" :label="t('team.members.name')" maxlength="100" autocomplete="off" />
      <div class="gx-form-item">
        <label for="user-create-team" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('team.members.team') }}</label>
        <TeamPicker id="user-create-team" v-model="form.teamId" :teams="teams" :disabled-ids="disabledIds" :aria-label="t('team.members.team')" :error="!!errors.team" />
        <p v-if="errors.team" class="gx-form-error" data-test="user-create-team-error">{{ errors.team }}</p>
      </div>
      <div class="gx-form-item">
        <label for="user-create-role" class="gx-form-label">{{ t('team.members.role') }}</label>
        <GxSelect id="user-create-role" :aria-label="t('team.members.role')" :model-value="form.role" :options="roleOptions" :searchable="false" @update:model-value="(v) => (form.role = v as MemberRole)" />
      </div>
      <p v-if="errors.form" class="gx-form-error" data-test="user-create-error">{{ errors.form }}</p>
    </form>
    <template #footer>
      <GxButton :disabled="submitting" @click="emit('close')">{{ t('common.cancel') }}</GxButton>
      <GxButton type="submit" form="user-create-form" variant="primary" :loading="submitting" data-test="user-create-save">{{ t('platform.users.create') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { createUser } from '@/api/admin'
import { errorMessage } from '@/api/errors'
import { listTeams } from '@/api/team'
import type { CreateMemberResult, MemberRole, TeamListItem } from '@/api/types'
import { GxButton, GxInput, GxModal, GxSelect } from '@/components/base'
import { TeamPicker } from '@/components/house'

/**
 * 新建用户 (platform administrator): a new person in their first team. The temporary password is handed to the
 * page once (`created`), which shows it in the one-time dialog.
 */
const props = defineProps<{ show: boolean }>()
const emit = defineEmits<{
  (e: 'close'): void
  /** The person was created; `pending`: the team's account is still being set up (202). */
  (e: 'created', res: CreateMemberResult, pending: boolean): void
}>()
const { t } = useI18n()

const blank = () => ({ email: '', name: '', teamId: null as number | null, role: 'team_member' as MemberRole })
const form = reactive(blank())
const errors = reactive<{ email?: string; team?: string; form?: string }>({})
const submitting = ref(false)
const teams = ref<TeamListItem[]>([])
/** A disabled team cannot take members (409 GATEX_TEAM_DISABLED). */
const disabledIds = computed(() => teams.value.filter((x) => x.status !== 'active').map((x) => x.id))
const roleOptions = computed(() => [
  { value: 'team_member', label: t('role.team_member') },
  { value: 'team_admin', label: t('role.team_admin') }
])

function clearErrors(): void {
  delete errors.email
  delete errors.team
  delete errors.form
}

watch(
  () => props.show,
  async (open) => {
    if (!open) return
    Object.assign(form, blank())
    clearErrors()
    try {
      teams.value = await listTeams()
    } catch (e) {
      errors.form = errorMessage(e)
    }
  }
)

async function submit(): Promise<void> {
  if (submitting.value) return
  clearErrors()
  const email = form.email.trim()
  if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email)) errors.email = t('platform.users.emailInvalid')
  if (form.teamId === null) errors.team = t('team.members.teamRequired')
  if (errors.email || form.teamId === null) return
  submitting.value = true
  try {
    const name = form.name.trim()
    const res = await createUser({ email, team_id: form.teamId, role: form.role, ...(name ? { display_name: name } : {}) })
    emit('created', res.data, !!res.warning)
  } catch (e) {
    errors.form = errorMessage(e)
  } finally {
    submitting.value = false
  }
}
</script>
