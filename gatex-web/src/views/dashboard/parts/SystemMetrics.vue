<template>
  <!--
    实时状态: what the platform is now, whatever window is picked. Beside the window's tiles (a column, on a wide screen)
    or above them (a row): the requests and tokens per minute large, then the upstream accounts, the keys and the members
    active today small, and the way to 运维监控, where the live view is.
  -->
  <section class="gx-card flex min-w-0 flex-col p-4" data-test="dash-system">
    <div class="flex items-center justify-between gap-2">
      <h3 class="gx-card-title flex min-w-0 items-center gap-1.5">
        <GxIcon name="monitorService" size="16px" class="shrink-0 text-brand-500" aria-hidden="true" />
        <span class="truncate">{{ t('dash.system.title') }}</span>
        <GxTooltip trigger="click" :content="t('dash.system.liveHelp')" data-test="dash-system-help">
          <template #trigger>
            <button type="button" :title="t('dash.system.liveHelp')" :aria-label="t('dash.system.title')" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption font-normal text-tertiary hover:text-brand-500" data-test="stat-help-trigger">
              <GxIcon name="info" />
            </button>
          </template>
        </GxTooltip>
      </h3>
      <span class="gx-tag gx-tag-success shrink-0" data-test="dash-live-badge"><span class="h-1.5 w-1.5 rounded-full bg-success-500" aria-hidden="true"></span>{{ t('dash.system.live') }}</span>
    </div>

    <PanelError v-if="state.error" class="mt-3" :message="state.error" data-test="dash-system-error" @retry="emit('retry')" />
    <div v-else-if="!state.data" class="mt-4 flex flex-col gap-3"><GxSkeleton height="32px" width="60%" /><GxSkeleton height="14px" width="45%" /><GxSkeleton height="40px" width="90%" /></div>
    <div v-else class="mt-3 flex flex-1 flex-wrap items-end gap-x-10 gap-y-4 min-[1400px]:flex-col min-[1400px]:flex-nowrap min-[1400px]:items-stretch min-[1400px]:gap-0">
      <!-- RPM / TPM: the last five minutes -->
      <div class="min-w-0" data-test="dash-card-throughput">
        <div class="flex items-baseline gap-x-5 gap-y-1 tabular-nums">
          <span class="whitespace-nowrap"><span class="gx-kpi-value gx-kpi-value-lg" data-test="dash-rpm">{{ formatCompact(state.data.rpm) }}</span><span class="ml-1 text-caption text-fg-muted">RPM</span></span>
          <span class="whitespace-nowrap"><span class="gx-kpi-value gx-kpi-value-lg" data-test="dash-tpm">{{ formatCompact(state.data.tpm) }}</span><span class="ml-1 text-caption text-fg-muted">TPM</span></span>
        </div>
        <p class="gx-kpi-hint mt-1">{{ t('dash.system.liveNote') }}</p>
      </div>

      <div class="hidden border-t border-border min-[1400px]:my-4 min-[1400px]:block" aria-hidden="true"></div>

      <dl class="grid min-w-0 grid-cols-2 gap-x-8 gap-y-3 sm:grid-cols-3 min-[1400px]:grid-cols-2 min-[1400px]:gap-x-4">
        <div v-for="s in small" :key="s.key" :class="['min-w-0', s.key === 'activeUsers' && 'min-[1400px]:col-span-2']" :data-test="`dash-card-${s.key}`">
          <dt class="gx-kpi-label flex h-5 min-w-0 items-center gap-1" data-test="stat-title">
            <GxIcon :name="s.icon" size="14px" class="shrink-0 text-ink-400" aria-hidden="true" />
            <span class="truncate">{{ s.title }}</span>
            <GxTooltip v-if="s.help" trigger="click" :content="s.help" data-test="stat-help">
              <template #trigger>
                <button type="button" :title="s.help" :aria-label="s.title" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption text-tertiary hover:text-brand-500" data-test="stat-help-trigger">
                  <GxIcon name="info" />
                </button>
              </template>
            </GxTooltip>
          </dt>
          <dd class="mt-1 flex min-w-0 flex-wrap items-baseline gap-x-2 tabular-nums">
            <span class="text-emphasis font-semibold text-heading" data-test="stat-value">{{ s.value }}</span>
            <span v-if="s.of" class="-ml-1 text-caption text-fg-muted" :title="s.ofTitle" data-test="dash-users-total">{{ s.of }}</span>
            <span class="gx-kpi-hint" data-test="stat-hint">
              <template v-if="s.key === 'accounts'">
                {{ t('dash.system.ok', { n: formatNumber(state.data.normal_accounts) }) }} ·
                <span :class="state.data.error_accounts > 0 && 'font-medium text-danger-600'" data-test="dash-accounts-bad">{{ t('dash.system.bad', { n: formatNumber(state.data.error_accounts) }) }}</span>
              </template>
              <!-- 今日活跃成员 also says yesterday and the month; its own read: when it fails the figure stays and a retry is offered. -->
              <template v-else-if="s.key === 'activeUsers'">
                <span v-if="active?.data" data-test="dash-active-extra">{{ t('dash.system.activeExtra', { yesterday: formatNumber(active.data.yesterday_active), month: formatNumber(active.data.month_active) }) }}</span>
                <button v-else-if="active?.error" type="button" class="gx-link" data-test="dash-active-retry" :title="active.error" @click="emit('retry-active')">{{ t('dash.system.activeExtra', { yesterday: '—', month: '—' }) }} · {{ t('house.list.retry') }}</button>
              </template>
              <template v-else>{{ s.hint }}</template>
            </span>
          </dd>
        </div>
      </dl>

      <RouterLink to="/platform/ops" class="gx-btn gx-btn-default gx-btn-sm ml-auto self-center min-[1400px]:ml-0 min-[1400px]:mt-auto min-[1400px]:self-start" data-test="dash-open-ops">
        <GxIcon name="arrowRight" aria-hidden="true" />
        {{ t('dash.system.openOps') }}
      </RouterLink>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import type { PlatformStats } from '@/api/adminDashboard'
import type { ActiveMembers } from '@/api/dashboardAdmin'
import { GxSkeleton, GxTooltip } from '@/components/base'
import { formatCompact, formatNumber } from '@/components/house'
import { GxIcon, type GxIconName } from '@/components/icons'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'

/**
 * 实时状态: what the platform is now, whatever window is chosen (upstream's /admin/dashboard/stats): RPM and TPM of the
 * last five minutes, the upstream accounts by health, the keys, and the members with a request today (with yesterday and
 * the month, GateX's active-members). Upstream's average response time is of every request ever made, and is not shown:
 * the window's own is a tile of 区间指标.
 */
const props = defineProps<{ state: PanelView<PlatformStats>; active?: PanelView<ActiveMembers> }>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'retry-active'): void }>()
const { t } = useI18n()

const small = computed<Array<{ key: string; title: string; icon: GxIconName; value: string; hint?: string; help?: string; of?: string; ofTitle?: string }>>(() => {
  const s = props.state.data
  if (!s) return []
  // 异常 is the accounts in error, as AIStack counts it; rate-limited and overloaded ones are neither normal nor in error,
  // and are said in the help rather than added to a figure they would double.
  return [
    { key: 'accounts', title: t('dash.system.accounts'), icon: 'serverNode', value: formatNumber(s.total_accounts), help: t('dash.system.accountsHelp', { limited: formatNumber(s.ratelimit_accounts), overloaded: formatNumber(s.overload_accounts) }) },
    { key: 'keys', title: t('dash.system.keys'), icon: 'key', value: formatNumber(s.total_api_keys), hint: t('dash.system.keysActive', { n: formatNumber(s.active_api_keys) }) },
    {
      key: 'activeUsers',
      title: t('dash.system.activeUsers'),
      icon: 'human',
      value: formatNumber(s.active_users),
      // (the leading space is for the text read out; the line's own gap draws it)
      of: ` / ${formatNumber(s.total_users)}`,
      ofTitle: t('dash.system.usersTotal', { n: formatNumber(s.total_users) }),
      help: t('dash.system.activeUsersHelp')
    }
  ]
})
</script>
