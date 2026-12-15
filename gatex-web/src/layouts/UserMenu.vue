<template>
  <GxDropdown align="right" :min-width="240">
    <template #trigger>
      <!-- AIStack TopBar: a round avatar with the initial and a green presence dot. -->
      <button type="button" class="relative ml-1 block rounded-full" :aria-label="session.displayName" data-test="user-menu">
        <span class="flex h-9 w-9 items-center justify-center rounded-full bg-brand-50 font-semibold text-brand-600 ring-2 ring-white" aria-hidden="true">{{ initial }}</span>
        <span class="absolute -bottom-0.5 -right-0.5 h-3 w-3 rounded-full bg-success-500 ring-2 ring-white" aria-hidden="true"></span>
      </button>
    </template>
    <!-- One width for the whole menu, never wider than the screen. -->
    <div class="w-[264px] max-w-[calc(100vw-1.5rem)]">
      <div class="px-3 py-3" data-test="menu-person">
        <p class="truncate text-body font-semibold text-fg">{{ session.displayName || '—' }}</p>
        <p v-if="email" class="truncate font-mono text-caption text-ink-500">{{ email }}</p>
        <div v-if="roleText" class="mt-1.5 flex items-center gap-1.5">
          <span class="rounded bg-brand-500/15 px-1.5 py-0.5 text-caption font-semibold text-brand-600">{{ roleText }}</span>
        </div>
      </div>
      <div class="mx-3 h-px bg-border" role="separator"></div>
      <!-- The teams of the person: the current one checked; with many, the list scrolls inside the menu. -->
      <div v-if="options.length" role="group" :aria-label="t('switcher.switchTeam')" class="max-h-[192px] overflow-y-auto py-1" data-test="team-list">
        <template v-for="opt in options" :key="opt.membership.member_id">
          <!-- The only team: shown as current, with nothing to pick. -->
          <div
            v-if="options.length === 1"
            role="menuitem"
            tabindex="-1"
            aria-disabled="true"
            aria-current="true"
            class="flex min-h-8 w-full items-center gap-2 px-3 text-body text-fg outline-none focus:bg-ink-50"
            data-test="team-row"
          >
            <TeamRow :membership="opt.membership" current :role-label="roleLabel(opt.membership)" />
          </div>
          <GxDropdownItem v-else :style="{ paddingLeft: `${12 + opt.indent * 12}px` }" :aria-current="isCurrent(opt.membership) ? 'true' : undefined" data-test="team-row" @click="pick(opt.membership)">
            <TeamRow :membership="opt.membership" :current="isCurrent(opt.membership)" :role-label="roleLabel(opt.membership)" />
          </GxDropdownItem>
        </template>
      </div>
      <div v-if="options.length" class="mx-3 h-px bg-border" role="separator"></div>
      <div class="py-1">
        <GxDropdownItem data-test="menu-profile" @click="profile">
          <template #icon><GxIcon name="human" class="text-ink-400" /></template>
          {{ t('nav.profile') }}
        </GxDropdownItem>
        <GxDropdownItem danger data-test="menu-logout" @click="logout">
          <template #icon><GxIcon name="logoutRight" class="text-current" /></template>
          {{ t('auth.logout') }}
        </GxDropdownItem>
      </div>
    </div>
  </GxDropdown>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { GxDropdown, GxDropdownItem } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { useSessionStore } from '@/stores/session'
import TeamRow from './TeamRow.vue'
import { useTeamSwitch } from './useTeamSwitch'

/**
 * The one menu at the top right (AIStack TopBar user dropdown): the person (name, email, role), the teams of the
 * person (the current one checked, a click switches), a line, then 个人资料 and 退出登录. The trigger is the avatar.
 */
const { t } = useI18n()
const router = useRouter()
const session = useSessionStore()
const { options, roleLabel, isCurrent, pick } = useTeamSwitch()

const initial = computed(() => (session.displayName.trim() || '—').slice(0, 1).toUpperCase())
const email = computed(() => session.gatex?.user.email ?? '')
const roleText = computed(() => {
  const current = options.value.find((o) => isCurrent(o.membership))
  return current ? roleLabel(current.membership) : ''
})

async function profile(): Promise<void> {
  await router.push({ name: 'profile' })
}
async function logout(): Promise<void> {
  await session.logout()
  await router.replace({ name: 'login' })
}
</script>
