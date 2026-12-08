<template>
  <Page>
    <PageHeader v-if="scopes.length > 1 || tabs" :tabs="tabs" tab-query="tab">
      <template v-if="scopes.length > 1" #scope>
        <ScopeTabs :scopes="scopes" :current="scope" :label="t('usage.scope.label')" data-test="usage-scope" />
      </template>
    </PageHeader>

    <!-- Keyed by scope: each list has its own filters and URL keys, so nothing carries over. -->
    <template v-if="scope === 'team'">
      <TeamUsagePanel v-if="tab === 'calls'" key="team" />
      <TeamErrorsPanel v-else key="team-errors" />
    </template>
    <template v-else-if="scope === 'all'">
      <PlatformUsagePanel v-if="tab === 'calls'" key="all" />
      <PlatformErrorsPanel v-else key="all-errors" />
    </template>
    <template v-else>
      <UsageRecordsPanel v-if="tab === 'calls'" key="mine" :source="ownUsageSource" :fields="usageFields">
        <template #filters="{ list, exportAction }">
          <UsageFilterBar mode="calls" :filters="list.filters" :key-options="keyOptions" @search="list.search" @reset="list.reset()" @apply="(p) => list.apply(p)" @draft="(p) => Object.assign(list.filters, p)">
            <template #extra><component :is="exportAction" /></template>
          </UsageFilterBar>
        </template>
      </UsageRecordsPanel>
      <UsageErrorsPanel v-else :key-options="keyOptions" />
    </template>
  </Page>
</template>

<script setup lang="ts">
import type { ScopeKey } from '@/components/house/ScopeTabs.vue'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { listKeys } from '@/api/keys'
import { Page, PageHeader, type PageTab, ScopeTabs } from '@/components/house'
import { decodeEntities } from '@/components/house'
import { MY_USAGE } from '@/navigation/home'
import { useFeaturesStore } from '@/stores/features'
import { useSessionStore } from '@/stores/session'
import PlatformErrorsPanel from './PlatformErrorsPanel.vue'
import PlatformUsagePanel from './PlatformUsagePanel.vue'
import TeamErrorsPanel from './TeamErrorsPanel.vue'
import TeamUsagePanel from './TeamUsagePanel.vue'
import UsageErrorsPanel from './UsageErrorsPanel.vue'
import UsageFilterBar from './UsageFilterBar.vue'
import UsageRecordsPanel from './UsageRecordsPanel.vue'
import { usageFields } from './usageFilters'
import { ownUsageSource } from './usageSource'

/**
 * 调用明细. Whose calls is the route: /usage (我的: upstream's own usage endpoints), /usage/team (团队) and
 * /usage/all (全平台). The routes carry the roles, so the guard answers a typed address the same way the
 * switch decides what to offer: a member has only 我的 and no switch at all. The switch reads widest first (全平台,
 * 团队, 我的), and the menu entry opens on the first the role has (navigation/home.ts USAGE_HOME).
 */
const props = withDefaults(defineProps<{ scope?: 'mine' | 'team' | 'all' }>(), { scope: 'mine' })
const { t } = useI18n()
const route = useRoute()
const session = useSessionStore()
const features = useFeaturesStore()

const scopes = computed(() => {
  const out: Array<{ key: ScopeKey; label: string; to: string }> = []
  if (session.isPlatformAdmin) out.push({ key: 'all', label: t('usage.scope.all'), to: '/usage/all' })
  if (session.roles.includes('team_admin') || session.isPlatformAdmin) out.push({ key: 'team', label: t('usage.scope.team'), to: '/usage/team' })
  out.push({ key: 'mine', label: t('usage.scope.mine'), to: MY_USAGE })
  return out
})

/**
 * 错误请求 of the own calls is offered unless the public settings say the administrator switched it off
 * (allow_user_view_error_requests). While that is unknown the tab stays, and the panel's own 403 handling
 * says so. Without it there is one list and no tab strip.
 */
// 团队 and 全平台 always have it: the failed requests of the ops error log. That switch is about a member's own
// failures; a team administrator already sees the members' calls (the ops log's own switch is the ops page's).
const errorsOffered = computed(() => props.scope === 'all' || props.scope === 'team' || (props.scope === 'mine' && features.userErrorView !== false))
const tabs = computed<PageTab[] | undefined>(() =>
  errorsOffered.value
    ? [
        { key: 'calls', label: t('usage.tab.calls') },
        { key: 'errors', label: t('usage.tab.errors') }
      ]
    : undefined
)
const tab = computed(() => (errorsOffered.value && route.query.tab === 'errors' ? 'errors' : 'calls'))

/** Keys are listed 100 a page; a member has a handful, and the filter stops asking at this many. */
const KEY_PAGE_SIZE = 100
const KEY_OPTION_CAP = 1000

/**
 * The member's own keys for the key filter of 我的, all pages of them up to KEY_OPTION_CAP. A deleted key
 * is not in this list; its old records still show under its id.
 */
const keyOptions = ref<Array<{ value: number; label: string }>>([])
const keysController = new AbortController()
onBeforeUnmount(() => keysController.abort())

async function loadKeys(): Promise<void> {
  const all: Array<{ value: number; label: string }> = []
  try {
    for (let page = 1; all.length < KEY_OPTION_CAP; page++) {
      const res = await listKeys({ page, page_size: KEY_PAGE_SIZE }, keysController.signal)
      all.push(...res.items.map((k) => ({ value: k.id, label: decodeEntities(k.name) })))
      if (res.items.length < KEY_PAGE_SIZE || all.length >= res.total) break
    }
  } catch {
    // The filter offers the pages that did arrive.
  }
  if (!keysController.signal.aborted) keyOptions.value = all.slice(0, KEY_OPTION_CAP)
}

onMounted(() => void features.ensure())
// Only 我的 has the key filter; the page instance can outlive a change of scope.
let keysAsked = false
watch(
  () => props.scope,
  (s) => {
    if (s !== 'mine' || keysAsked) return
    keysAsked = true
    void loadKeys()
  },
  { immediate: true }
)
</script>
