<template>
  <Page>
    <!-- AIStack settings template (admin/templates/settings): one card per section, a title with a subtitle, the fields in a
         grid with their labels above (antd vertical form), and the section's own action at the bottom right after a divider. -->
    <section class="gx-card p-4" data-test="profile-account">
      <CardHeader :title="t('profile.account')" :subtitle="t('profile.accountSubtitle')" />
      <form novalidate @submit.prevent="saveName">
        <div class="grid grid-cols-1 gap-x-6 md:grid-cols-2 xl:grid-cols-3">
          <!-- 平台托管模式 (D3): the name is the platform administrator's to set; it is shown, not edited. -->
          <GxInput
            id="profile-name"
            v-model="name"
            class="gx-form-item"
            :label="t('profile.displayName')"
            :required="!held"
            :disabled="held"
            :hint="held ? t('profile.nameManaged') : undefined"
            :error="nameError"
            maxlength="100"
            autocomplete="name"
            data-test="profile-name"
          />
          <GxInput id="profile-email" class="gx-form-item" :model-value="session.gatex?.user.email ?? ''" :label="t('auth.email')" disabled />
          <GxInput id="profile-last-login" class="gx-form-item" :model-value="lastLogin" :label="t('team.members.lastLogin')" disabled />
          <!-- in the grid, so every field above keeps antd's 24px item margin before the divider -->
          <div v-if="!held" class="col-span-full flex justify-end border-t border-border pt-4">
            <GxButton type="submit" variant="primary" :loading="savingName" :disabled="!nameChanged" data-test="profile-name-save">{{ t('common.save') }}</GxButton>
          </div>
        </div>
      </form>
    </section>

    <section class="gx-card p-4" data-test="profile-password">
      <CardHeader :title="t('auth.changePassword')" :subtitle="t('profile.passwordSubtitle')" />
      <!-- Remounted after a change: neither password stays in the page. -->
      <ChangePasswordForm :key="passwordForm" layout="card" @done="passwordForm++" />
    </section>

    <section class="gx-card p-4" data-test="profile-memberships">
      <CardHeader :title="t('profile.memberships')" :subtitle="t('profile.membershipsSubtitle')" />
      <div class="gx-table-frame">
        <GxDataTable :columns="columns" :data="rows" row-key="member_id">
          <template #cell-team="{ row }">
            <span class="font-medium text-fg">{{ row.team.name }}</span>
            <code class="ml-2 font-mono text-caption text-fg-muted">{{ row.team.code }}</code>
            <GxTag v-if="row.member_id === session.member?.member_id" tone="brand" class="ml-2" data-test="current-team">{{ t('profile.current') }}</GxTag>
          </template>
          <template #cell-role="{ row }"><GxStatusBadge :status="row.role === 'team_admin' ? 'error' : 'default'" :label="t(`role.${row.role}`)" /></template>
          <template #cell-status="{ row }">
            <GxStatusBadge :status="row.status === 'active' ? 'active' : 'inactive'" :label="t(`team.memberStatus.${row.status}`)" />
          </template>
        </GxDataTable>
      </div>
    </section>
  </Page>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage, isManagedRefusal } from '@/api/errors'
import { GxButton, GxDataTable, GxInput, GxStatusBadge, GxTag, useToast, type Column } from '@/components/base'
import { CardHeader, formatDateTime, Page } from '@/components/house'
import { useSessionStore } from '@/stores/session'
import ChangePasswordForm from '@/views/auth/ChangePasswordForm.vue'

const { t } = useI18n()
const toast = useToast()
const session = useSessionStore()

const name = ref(session.gatex?.user.display_name ?? '')
/** 平台托管模式 holds this user: the server refuses a new name (403 GATEX_MANAGED_MODE). */
const held = computed(() => session.selfServiceHeld)
watch(held, (now) => {
  // Switched on while a new name was being typed: show the stored one, which is what stays.
  if (now) name.value = session.gatex?.user.display_name ?? ''
})
const nameError = ref('')
const savingName = ref(false)
// An emptied name also counts as a change: saving it is what says a name is required.
const nameChanged = computed(() => name.value.trim() !== (session.gatex?.user.display_name ?? ''))
watch(name, () => (nameError.value = ''))
const passwordForm = ref(0)

const lastLogin = computed(() => formatDateTime(session.gatex?.user.last_login_at) || t('team.members.neverLoggedIn'))
const rows = computed(() => session.memberships)
const columns = computed<Column[]>(() => [
  { key: 'team', label: t('team.members.team') },
  { key: 'role', label: t('team.members.role') },
  { key: 'status', label: t('team.members.status') }
])

onMounted(() => void session.refreshProfile())
// A refresh (or another tab) may bring a newer name; do not overwrite what is being typed.
watch(
  () => session.gatex?.user.display_name,
  (now, before) => {
    if (name.value === (before ?? '')) name.value = now ?? ''
  }
)

async function saveName(): Promise<void> {
  nameError.value = ''
  if (held.value) return
  const next = name.value.trim()
  if (!next) {
    nameError.value = t('profile.nameRequired')
    return
  }
  savingName.value = true
  try {
    await session.updateDisplayName(next)
    name.value = session.gatex?.user.display_name ?? next
    toast.success(t('profile.nameSaved'))
  } catch (e) {
    nameError.value = errorMessage(e)
    if (isManagedRefusal(e)) void session.refreshTeamContext()
  } finally {
    savingName.value = false
  }
}
</script>
