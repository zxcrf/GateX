<template>
  <!-- One card, four cells parted by hairlines (they fill one, two or four columns whole). Folded, it is its title alone. -->
  <section class="gx-card relative min-w-0 overflow-hidden" data-test="dash-system">
    <h3 :class="open ? 'sr-only' : 'gx-card-title px-4 py-2.5'">{{ t('dash.system.title') }}</h3>
    <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only absolute right-2 top-2 z-10 text-fg-muted" :aria-expanded="open" :aria-label="`${t('dash.system.title')} · ${open ? t('dash.collapse') : t('dash.expand')}`" :title="open ? t('dash.collapse') : t('dash.expand')" data-test="dash-system-toggle" @click="open = !open">
      <GxIcon :name="open ? 'caretUp' : 'caretDown'" />
    </button>
    <template v-if="open">
      <PanelError v-if="state.error" class="m-4 mr-12" :message="state.error" data-test="dash-system-error" @retry="emit('retry')" />
      <div v-else class="grid grid-cols-1 gap-px bg-border sm:grid-cols-2 xl:grid-cols-4">
        <template v-if="!state.data">
          <div v-for="i in 4" :key="i" class="flex h-[84px] flex-col justify-center gap-3 bg-surface px-4 py-3"><GxSkeleton height="14px" width="40%" /><GxSkeleton height="20px" width="55%" /></div>
        </template>
        <template v-else>
          <GxStatCard v-for="c in cards" :key="c.key" cell :title="c.title" :value="c.value" :hint="c.hint" :help="c.help" :data-test="`dash-card-${c.key}`">
            <!-- 今日活跃成员 also says yesterday and the month; its own read: when it fails the card keeps its figure and offers a retry. -->
            <template v-if="c.key === 'activeUsers' && active && (active.data || active.error)" #hint>
              <div>{{ c.hint }}</div>
              <div v-if="active.data" class="tabular-nums" data-test="dash-active-extra">{{ t('dash.system.activeExtra', { yesterday: formatNumber(active.data.yesterday_active), month: formatNumber(active.data.month_active) }) }}</div>
              <button v-else type="button" class="gx-link" data-test="dash-active-retry" :title="active.error" @click="emit('retry-active')">{{ t('dash.system.activeExtra', { yesterday: '—', month: '—' }) }} · {{ t('house.list.retry') }}</button>
            </template>
          </GxStatCard>
        </template>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PlatformStats } from '@/api/adminDashboard'
import type { ActiveMembers } from '@/api/dashboardAdmin'
import { GxSkeleton, GxStatCard } from '@/components/base'
import { formatCompact, formatNumber } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { msText } from '../dashboardMetrics'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * 系统指标: what the platform is now, whatever window is chosen (upstream's /admin/dashboard/stats): keys,
 * the upstream accounts by health, the users with a request today, and the average response time with RPM / TPM.
 */
const props = defineProps<{ state: PanelView<PlatformStats>; active?: PanelView<ActiveMembers> }>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'retry-active'): void }>()
const { t } = useI18n()
const open = ref(true)

const cards = computed<Array<{ key: string; title: string; value: string; hint: string; help?: string }>>(() => {
  const s = props.state.data
  if (!s) return []
  // 异常 is the accounts in error, as AIStack counts it; rate-limited and overloaded ones are neither normal nor in error,
  // and are said in the help rather than added to a figure they would double.
  const troubled = s.error_accounts
  return [
    { key: 'keys', title: t('dash.system.keys'), value: formatNumber(s.total_api_keys), hint: t('dash.system.keysActive', { n: formatNumber(s.active_api_keys) }) },
    { key: 'accounts', title: t('dash.system.accounts'), value: formatNumber(s.total_accounts), hint: t('dash.system.accountsHealth', { ok: formatNumber(s.normal_accounts), bad: formatNumber(troubled) }), help: t('dash.system.accountsHelp', { limited: formatNumber(s.ratelimit_accounts), overloaded: formatNumber(s.overload_accounts) }) },
    { key: 'activeUsers', title: t('dash.system.activeUsers'), value: formatNumber(s.active_users), hint: t('dash.system.usersTotal', { n: formatNumber(s.total_users) }), help: t('dash.system.activeUsersHelp') },
    { key: 'duration', title: t('dash.system.duration'), value: msText(s.average_duration_ms), hint: `RPM ${formatCompact(s.rpm)} · TPM ${formatCompact(s.tpm)}`, help: t('dash.system.durationHelp') }
  ]
})
</script>
