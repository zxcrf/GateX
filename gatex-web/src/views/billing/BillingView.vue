<template>
  <Page>
    <PageHeader v-if="scopes.length > 1" :tabs="tabs" :active-tab="tab" @update:active-tab="onTab">
      <template #scope>
        <ScopeTabs :scopes="scopes" :current="scope" :label="t('usage.scope.label')" data-test="billing-scope" />
      </template>
    </PageHeader>

    <!-- Keyed by scope: each list has its own filters and URL keys, so nothing carries over. -->
    <MyBillingPanel v-if="scope === 'mine'" key="mine" />
    <BalanceOverview v-else-if="scope === 'team'" key="team" />
    <div v-else :id="`tabpanel-${tab}`" role="tabpanel" :aria-labelledby="`tab-${tab}`" class="flex flex-col gap-4">
      <BalanceOverview v-if="tab === 'balances'" key="balances" default-subtree />
      <PlatformTransfersPanel v-else-if="tab === 'transfers'" key="transfers" />
      <SubscriptionsPanel v-else-if="tab === 'subscriptions'" key="subscriptions" />
      <LeftoversPanel v-else key="leftovers" />
    </div>
  </Page>
</template>

<script setup lang="ts">
import type { ScopeKey } from '@/components/house/ScopeTabs.vue'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { Page, PageHeader, type PageTab, ScopeTabs } from '@/components/house'
import { MY_BILLING } from '@/navigation/home'
import { useSessionStore } from '@/stores/session'
import BalanceOverview from './BalanceOverview.vue'
import LeftoversPanel from './LeftoversPanel.vue'
import MyBillingPanel from './MyBillingPanel.vue'
import PlatformTransfersPanel from './PlatformTransfersPanel.vue'
import SubscriptionsPanel from './SubscriptionsPanel.vue'

/**
 * 账单 & 充值. Whose figures is the route: /billing (我的), /billing/team (团队) and /billing/all (全平台).
 * The routes carry the roles, so the guard answers a typed address the same way the switch decides what to
 * offer: a member has only 我的 and no switch at all. Members have no top-up of their own. The switch reads widest
 * first (全平台, 团队, 我的), and the menu entry opens on the first the role has (navigation/home.ts BILLING_HOME).
 */
const props = withDefaults(defineProps<{ scope?: 'mine' | 'team' | 'all' }>(), { scope: 'mine' })
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()

const scopes = computed(() => {
  const out: Array<{ key: ScopeKey; label: string; to: string }> = []
  if (session.isPlatformAdmin) out.push({ key: 'all', label: t('usage.scope.all'), to: '/billing/all' })
  if (session.roles.includes('team_admin') || session.isPlatformAdmin) out.push({ key: 'team', label: t('usage.scope.team'), to: '/billing/team' })
  out.push({ key: 'mine', label: t('usage.scope.mine'), to: MY_BILLING })
  return out
})

const TABS = ['balances', 'transfers', 'subscriptions', 'leftovers'] as const
type Tab = (typeof TABS)[number]
/** The platform-wide view has four panels (the third assigns subscriptions); the tab is in the URL (`?tab=`), 余额 being the default. */
const tab = computed<Tab>(() => {
  const q = String(route.query.tab ?? '')
  return (TABS as readonly string[]).includes(q) ? (q as Tab) : 'balances'
})
const tabs = computed<PageTab[] | undefined>(() => (props.scope === 'all' ? TABS.map((k) => ({ key: k, label: t(`billing.tab.${k}`) })) : undefined))
// A tab starts clean: the filters and the page of the one before belong to it.
const onTab = (key: string) => void router.replace({ query: key === 'balances' ? {} : { tab: key } })
</script>
