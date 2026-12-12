<template>
  <Page>
    <PageHeader :tabs="tabs" :active-tab="tab" @update:active-tab="onTab" />

    <div :id="`tabpanel-${tab}`" role="tabpanel" :aria-labelledby="`tab-${tab}`" class="flex flex-col gap-4">
      <!-- The 订阅 tab of 账单 & 充值, whole; its 套餐 button opens the 套餐管理 tab here instead of the dialog. -->
      <SubscriptionsPanel v-if="tab === 'subscriptions'" key="subscriptions" :plans-to="{ query: { tab: 'plans' } }" />
      <SubscriptionPlansPanel v-else key="plans" @show-holders="showHolders" />
    </div>
  </Page>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import type { SubscriptionPlan } from '@/api/subscriptionPlans'
import { Page, PageHeader, type PageTab } from '@/components/house'
import SubscriptionPlansPanel from './SubscriptionPlansPanel.vue'
import SubscriptionsPanel from './SubscriptionsPanel.vue'

/**
 * 套餐订购 (/platform/subscriptions, the platform administrator's): the 订阅 tab of 账单 & 充值 as a page of its own.
 * 订购关系 is who holds which plan (assign, by team, extend, reset, revoke, restore, scheduled downgrades); 套餐管理
 * maintains the plans themselves (the 套餐 dialog as a page). The tab is in the URL (`?tab=plans`), 订购关系 being
 * the default; a plan's holders open 订购关系 filtered to it.
 */
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const TABS = ['subscriptions', 'plans'] as const
type Tab = (typeof TABS)[number]
const tab = computed<Tab>(() => (String(route.query.tab ?? '') === 'plans' ? 'plans' : 'subscriptions'))
const tabs = computed<PageTab[]>(() => TABS.map((k) => ({ key: k, label: t(`billing.planSubs.tab.${k}`) })))
// A tab starts clean: the filters and the page of the one before belong to it.
const onTab = (key: string) => void router.replace({ query: key === 'plans' ? { tab: key } : {} })

/** The members holding a plan now: 订购关系 filtered to its group, active only (the URL keys of SubscriptionsPanel). */
const showHolders = (p: SubscriptionPlan) => {
  if (p.group_id !== null) void router.replace({ query: { group: String(p.group_id), status: 'active' } })
}
</script>
