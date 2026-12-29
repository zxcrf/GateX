<template>
  <GxDrawer :show="show" :title="drawerTitle" :width="580" body-flush @close="emit('close')">
    <template #header="{ titleId }">
      <template v-if="data">
        <div class="flex flex-wrap items-center gap-2">
          <h3 :id="titleId" class="drawer-title truncate">{{ displayName }}</h3>
          <GxTag tone="neutral">{{ roleLabel }}</GxTag>
          <GxTag v-if="session.isPlatformAdmin && data.qos?.enabled && data.qos.is_vip" tone="warning">VIP</GxTag>
        </div>
        <div class="mt-1 text-caption text-fg-muted">{{ data.member.person.email }} · {{ data.member.team.name }}</div>
      </template>
      <h3 v-else :id="titleId" class="drawer-title">{{ drawerTitle }}</h3>
    </template>
    <template #header-actions>
      <GxButton
        variant="text"
        size="sm"
        class="h-7 w-7"
        :aria-label="t('limitsView.adminDrawer.refresh')"
        :title="t('limitsView.adminDrawer.refresh')"
        @click="load"
      >
        <template #icon><GxIcon name="refresh" size="14px" /></template>
      </GxButton>
    </template>
    <template v-if="data" #subheader>
      <div class="flex gap-5">
        <button
          type="button"
          class="-mb-px border-b-2 py-2.5 text-body font-medium transition-colors"
          :class="activeTab === 'overview' ? 'border-brand-500 text-fg' : 'border-transparent text-fg-muted hover:text-fg'"
          data-test="member-gov-tab-overview"
          @click="activeTab = 'overview'"
        >
          {{ t('limitsView.adminDrawer.tabOverview') }}
        </button>
        <button
          type="button"
          class="-mb-px border-b-2 py-2.5 text-body font-medium transition-colors"
          :class="activeTab === 'keys' ? 'border-brand-500 text-fg' : 'border-transparent text-fg-muted hover:text-fg'"
          data-test="member-gov-tab-keys"
          @click="activeTab = 'keys'"
        >
          {{ t('limitsView.adminDrawer.tabKeys', { n: data.keys.length }) }}
        </button>
      </div>
    </template>

    <div data-test="admin-member-gov-drawer">
    <div v-if="loading" class="space-y-3 py-5">
      <GxSkeleton height="72px" />
      <GxSkeleton height="140px" />
    </div>
    <div v-else-if="loadError" class="py-5">
      <GxAlert type="error">
        <span>{{ loadError }}</span>
        <template #action><GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton></template>
      </GxAlert>
    </div>
    <div v-else-if="data">
      <template v-if="activeTab === 'overview'">
        <section class="space-y-3.5 border-b border-border py-5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.memberSummaryTitle') }}</h4>
            <GxButton v-if="editable" size="sm" :auto-insert-space="false" class="text-caption" data-test="member-gov-edit" @click="emit('edit', data.member)">
              {{ t('limitsView.adminDrawer.edit') }}
            </GxButton>
          </div>
          <div class="grid grid-cols-3 divide-x divide-border overflow-hidden rounded-lg border border-border bg-canvas/60">
            <div class="px-4 py-3">
              <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.effectiveConc') }}</div>
              <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">{{ formatConcCap(data.effective_concurrency) }}</div>
              <div class="mt-0.5 text-caption text-fg-muted">
                {{ concSourceSub }}
              </div>
            </div>
            <div class="px-4 py-3">
              <div class="text-caption text-fg-muted">
                {{ reqWindows[0] ? t('limitsView.adminDrawer.effectiveWin', { unit: formatWindowUnitShort(reqWindows[0].window_seconds, false) }) : t('limitsView.adminDrawer.reqRateDefault') }}
              </div>
              <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">{{ reqWindows[0] ? `≤ ${reqWindows[0].limit}` : t('limitsView.win.unlimited') }}</div>
              <div class="mt-0.5 text-caption" :class="rpmCappedByBase ? 'text-warning-700' : 'text-fg-muted'">
                {{ rpmCappedByBase ? t('limitsView.adminDrawer.baseRpmTightenedChip') : policyName || t('limitsView.adminDrawer.noRule') }}
              </div>
            </div>
            <div class="px-4 py-3">
              <div class="text-caption text-fg-muted">
                {{ tokWindows[0] ? t('limitsView.adminDrawer.effectiveWin', { unit: formatWindowUnitShort(tokWindows[0].window_seconds, true) }) : t('limitsView.adminDrawer.tokRateDefault') }}
              </div>
              <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">{{ tokWindows[0] ? `≤ ${formatAdminTokens(tokWindows[0].limit)}` : t('limitsView.win.unlimited') }}</div>
              <div class="mt-0.5 text-caption text-fg-muted">{{ tokWindows[0] ? policyName : t('limitsView.adminDrawer.noTokenRule') }}</div>
            </div>
          </div>
        </section>

        <section class="space-y-3.5 border-b border-border py-5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.memberUsageTitle') }}</h4>
            <GxButton v-if="session.isPlatformAdmin" size="sm" :auto-insert-space="false" class="gap-1.5 text-caption" @click="goTo('/team/limits')">
              <span>{{ t('limitsView.adminDrawer.adjustBinding') }}</span>
              <GxIcon name="openExternal" size="12px" class="text-fg-muted" />
            </GxButton>
          </div>
          <GxAlert v-if="activeScheduleName" type="warning">
            {{ activeScheduleName }}
          </GxAlert>
          <div v-if="meters.length" class="space-y-4">
            <div v-for="m in meters" :key="`${m.isTokens ? 't' : 'r'}-${m.window_seconds}`" class="space-y-1.5">
              <div class="flex items-center justify-between gap-2">
                <span class="text-body font-medium text-fg">{{ formatWindowLabel(m.window_seconds) }}{{ m.isTokens ? ' Token' : '请求' }}</span>
                <span class="text-body font-semibold text-fg tabular-nums">
                  <template v-if="m.unavailable">
                    {{ t('limitsView.userStrip.reqCapOnly', { limit: fmtVal(m.limit, m.isTokens) }) }}
                    <span class="font-normal text-fg-muted">{{ formatWindowUnitShort(m.window_seconds, m.isTokens) }}</span>
                  </template>
                  <template v-else>
                    {{ fmtVal(m.used, m.isTokens) }}
                    <span class="font-normal text-fg-muted">/ {{ fmtVal(m.limit, m.isTokens) }} {{ formatWindowUnitShort(m.window_seconds, m.isTokens) }}</span>
                  </template>
                </span>
              </div>
              <div class="h-1.5 w-full overflow-hidden rounded-full" :class="m.unavailable ? 'gx-bar-unavailable' : 'bg-canvas'">
                <div v-if="!m.unavailable" class="h-full rounded-full" :class="barClass(m.pct)" :style="{ width: `${m.pct}%` }" />
              </div>
              <div class="flex justify-between text-caption text-fg-muted tabular-nums">
                <template v-if="m.unavailable">
                  <span>{{ t('limitsView.adminDrawer.usageUnavailable') }}</span>
                  <span>{{ t('limitsView.adminDrawer.usageUnavailableHint') }}</span>
                </template>
                <template v-else>
                  <span>{{ t('limitsView.adminDrawer.ratioPct', { pct: m.pct }) }}</span>
                  <span v-if="formatResetCountdown(m.reset_at)">{{ t('limitsView.userStrip.resetIn', { time: formatResetCountdown(m.reset_at) }) }}</span>
                </template>
              </div>
            </div>
          </div>
          <p v-if="meters.length === 0" class="m-0 text-caption text-fg-muted">{{ t('limitsView.adminDrawer.noRateRules') }}</p>
          <p v-else-if="tokWindows.length === 0" class="m-0 text-caption text-fg-muted">{{ t('limitsView.adminDrawer.noTokenRule') }}</p>
        </section>

        <section v-if="session.isPlatformAdmin && data.qos" class="space-y-3.5 border-b border-border py-5" data-test="member-gov-qos-section">
          <div class="flex items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.memberQueueTitle') }}</h4>
            <GxButton v-if="data.qos.enabled" size="sm" :auto-insert-space="false" class="gap-1.5 text-caption" @click="goTo('/platform/qos-queues')">
              <span>{{ t('limitsView.adminDrawer.manageQueue') }}</span>
              <GxIcon name="openExternal" size="12px" class="text-fg-muted" />
            </GxButton>
          </div>
          <p v-if="!data.qos.enabled" class="m-0 text-caption text-fg-muted">
            {{ t('limitsView.adminDrawer.qosOffMemberNote', { val: formatConcPlain(data.member.concurrency) }) }}
          </p>
          <template v-else>
            <div class="grid grid-cols-2 gap-4 text-body">
              <div>
                <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.queueLabel') }}</div>
                <div class="mt-0.5 font-medium text-fg">{{ data.qos.queue_name || data.qos.queue_code || '-' }}</div>
              </div>
              <div>
                <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.vipMemberLabel') }}</div>
                <div class="mt-0.5 font-medium text-fg">
                  <GxTag v-if="data.qos.is_vip" tone="warning">VIP</GxTag>
                  <span v-else>{{ t('limitsView.adminDrawer.normalMember') }}</span>
                </div>
              </div>
              <div>
                <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.perUserMaxLabel') }}</div>
                <div class="mt-0.5 font-medium text-fg tabular-nums">{{ data.qos.per_user_max > 0 ? data.qos.per_user_max : t('limitsView.adminDrawer.accountUnlimitedConc') }}</div>
              </div>
              <div>
                <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.perKeyMaxLabel') }}</div>
                <div class="mt-0.5 font-medium text-fg tabular-nums">{{ formatConcPlain(data.qos.per_key_max) }}</div>
              </div>
            </div>

            <div v-if="data.qos.queue_params" class="pt-1">
              <button
                type="button"
                class="inline-flex items-center gap-1.5 text-caption font-medium text-fg-muted hover:text-brand-600"
                data-test="member-gov-toggle-params"
                @click="paramsOpen = !paramsOpen"
              >
                <span>{{ paramsOpen ? t('limitsView.adminDrawer.collapseParams') : t('limitsView.adminDrawer.expandParams') }}</span>
                <GxIcon name="chevronDown" size="13px" :class="paramsOpen && 'rotate-180'" class="transition-transform" />
              </button>
              <div v-if="paramsOpen" class="mt-2 grid grid-cols-2 gap-3 rounded-lg border border-border bg-canvas/60 p-3.5 text-body">
                <div>
                  <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.minMaxPct') }}</div>
                  <div class="mt-0.5 font-medium text-fg tabular-nums">{{ data.qos.queue_params.min_pct }}% / {{ data.qos.queue_params.max_pct }}%</div>
                </div>
                <div>
                  <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.hardReserve') }}</div>
                  <div class="mt-0.5 font-medium text-fg">{{ data.qos.queue_params.hard_reserve ? t('limitsView.adminDrawer.enabled') : t('limitsView.adminDrawer.disabled') }}</div>
                </div>
                <div>
                  <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.overflowMode') }}</div>
                  <div class="mt-0.5 font-medium text-fg">{{ overflowLabel(data.qos.queue_params.overflow_mode) }}</div>
                </div>
                <div>
                  <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.routingPolicy') }}</div>
                  <div class="mt-0.5 font-medium text-fg">{{ data.qos.queue_params.routing_policy_name || t('limitsView.adminDrawer.defaultRouting') }}</div>
                </div>
              </div>
            </div>
          </template>
        </section>

        <section class="space-y-3 border-b border-border py-5" data-test="member-gov-channel-quotas">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.channelQuotaSectionTitle') }}</h4>
          <div v-if="quotaRows.length" class="divide-y divide-border text-body">
            <div v-for="q in quotaRows" :key="q.platform" class="flex items-start justify-between gap-4 py-2.5 first:pt-0 last:pb-0">
              <span class="shrink-0 text-fg-muted">{{ q.label }}</span>
              <span class="text-right font-medium text-fg tabular-nums">{{ q.summary }}</span>
            </div>
          </div>
          <p v-else class="m-0 text-caption text-fg-muted">{{ t('limitsView.adminDrawer.channelQuotaNone') }}</p>
        </section>

        <section class="py-5">
          <button
            type="button"
            class="inline-flex items-center gap-1.5 text-caption font-medium text-fg-muted hover:text-brand-600"
            data-test="member-gov-toggle-conflict"
            @click="conflictOpen = !conflictOpen"
          >
            <span v-if="rpmCappedByBase" class="h-1.5 w-1.5 rounded-full bg-warning-500" data-test="member-gov-conflict-dot" />
            <span>{{ t('limitsView.adminDrawer.conflictToggle') }}</span>
            <GxIcon name="chevronDown" size="13px" :class="conflictOpen && 'rotate-180'" class="transition-transform" />
          </button>
          <div v-if="conflictOpen" class="mt-2.5 divide-y divide-border rounded-lg border border-border bg-canvas/60 px-3.5 py-1 text-caption" data-test="member-gov-conflict-panel">
            <div v-if="session.isPlatformAdmin && data.qos" class="flex items-start justify-between gap-3 py-2.5">
              <div class="min-w-0">
                <div class="font-medium text-fg">
                  {{ t('limitsView.adminDrawer.legacyConcTitle', { val: data.member.concurrency > 0 ? data.member.concurrency : t('limitsView.adminDrawer.legacyConcUnset') }) }}
                </div>
                <div class="mt-0.5 text-fg-muted">
                  {{ data.qos.enabled
                    ? t('limitsView.adminDrawer.legacyConcIgnoredDesc', { queue: data.qos.queue_name || data.qos.queue_code || '-' })
                    : t('limitsView.adminDrawer.legacyConcActiveDesc') }}
                </div>
              </div>
              <GxTag :tone="data.qos.enabled ? 'neutral' : 'success'" class="shrink-0">
                {{ data.qos.enabled ? t('limitsView.adminDrawer.legacyConcIgnoredChip') : t('limitsView.adminDrawer.legacyConcActiveChip') }}
              </GxTag>
            </div>
            <div class="flex items-start justify-between gap-3 py-2.5">
              <div class="min-w-0">
                <div class="font-medium text-fg">
                  {{ t('limitsView.adminDrawer.baseRpmTitle', { val: data.base_rpm > 0 ? t('limitsView.adminDrawer.baseRpmUnit', { val: data.base_rpm }) : t('limitsView.win.unlimited') }) }}
                </div>
                <div class="mt-0.5 text-fg-muted">{{ baseRpmExplain.desc }}</div>
              </div>
              <GxTag :tone="baseRpmExplain.tone" class="shrink-0">{{ baseRpmExplain.chip }}</GxTag>
            </div>
          </div>
        </section>
      </template>

      <template v-else>
        <div class="overflow-x-auto py-5">
          <table class="gx-table w-full text-body">
            <thead>
              <tr class="border-b border-border text-left text-caption font-medium text-fg-muted">
                <th class="px-2 py-2">{{ t('limitsView.adminDrawer.keyColKey') }}</th>
                <th class="px-2 py-2">{{ t('limitsView.adminDrawer.keyColRule') }}</th>
                <th class="px-2 py-2 text-right">{{ t('limitsView.adminDrawer.keyColConc') }}</th>
                <th class="px-2 py-2">{{ t('limitsView.adminDrawer.keyColAction') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="k in data.keys" :key="k.id" data-test="member-gov-key-row">
                <td class="px-2 py-2.5">
                  <div class="font-medium text-fg">{{ decodeEntities(k.name) }}</div>
                  <code class="text-caption font-mono text-fg-muted">{{ k.masked_key }}</code>
                </td>
                <td class="px-2 py-2.5">
                  <div v-if="k.has_custom_policy || (session.isPlatformAdmin && k.has_custom_queue)" class="flex flex-wrap gap-1">
                    <GxTag v-if="k.has_custom_policy" tone="brand">{{ t('limitsView.adminDrawer.keyRuleCustomPolicy') }}</GxTag>
                    <GxTag v-if="session.isPlatformAdmin && k.has_custom_queue" tone="brand">{{ t('limitsView.adminDrawer.keyRuleCustomQueue', { name: k.queue_name || '-' }) }}</GxTag>
                  </div>
                  <span v-else class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.keyRuleInherited') }}</span>
                </td>
                <td class="px-2 py-2.5 text-right tabular-nums">
                  {{ formatConcPlain(k.effective_concurrency) }}
                </td>
                <td class="px-2 py-2.5">
                  <GxButton
                    variant="text"
                    size="sm"
                    :aria-label="t('limitsView.adminDrawer.keyViewDetail')"
                    :title="t('limitsView.adminDrawer.keyViewDetail')"
                    data-test="member-gov-drill-key"
                    @click="emit('drill-key', k.id, displayName)"
                  >
                    <template #icon><GxIcon name="eye" /></template>
                  </GxButton>
                </td>
              </tr>
              <tr v-if="data.keys.length === 0">
                <td colspan="4" class="px-2 py-8 text-center text-caption text-fg-muted">{{ t('limitsView.adminDrawer.keysEmpty') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </div>
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { platformLabel, QUOTA_WINDOWS, type MemberLimits } from '@/api/limits'
import { getAdminMemberGovernance, type AdminMemberGovernance } from '@/api/limitsGovernance'
import { GxAlert, GxButton, GxDrawer, GxSkeleton, GxTag } from '@/components/base'
import { decodeEntities, formatMoney } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useSessionStore } from '@/stores/session'
import {
  applyBaseRPMToWindows,
  formatAdminTokens,
  formatConcCap,
  formatConcPlain,
  formatResetCountdown,
  formatWindowLabel,
  formatWindowUnitShort,
  meterTone,
  normalizeTokenWindows
} from '@/views/keys/limitsBottleneck'

const props = defineProps<{
  show: boolean
  memberId: number | null
  initialTab?: 'overview' | 'keys'
  editable?: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'edit', member: MemberLimits): void
  (e: 'drill-key', keyId: number, memberName: string): void
}>()

const { t, te } = useI18n()
const router = useRouter()
const session = useSessionStore()

const data = ref<AdminMemberGovernance | null>(null)
const loading = ref(false)
const loadError = ref('')
const activeTab = ref<'overview' | 'keys'>('overview')
const paramsOpen = ref(false)
const conflictOpen = ref(false)

let seq = 0
async function load(): Promise<void> {
  if (!props.show || !props.memberId) return
  const mine = ++seq
  loading.value = true
  loadError.value = ''
  try {
    const res = await getAdminMemberGovernance(props.memberId)
    if (mine === seq) data.value = res
  } catch (e) {
    if (mine === seq) loadError.value = errorMessage(e, t('house.list.loadFailed'))
  } finally {
    if (mine === seq) loading.value = false
  }
}

watch(
  () => [props.show, props.memberId, props.initialTab] as const,
  ([open, id, tab]) => {
    if (open && id) {
      data.value = null
      activeTab.value = tab ?? 'overview'
      paramsOpen.value = false
      conflictOpen.value = false
      void load()
    } else if (!open) {
      seq++
    }
  },
  { immediate: true }
)

const displayName = computed(() => {
  const m = data.value?.member
  return m ? m.person.display_name || m.person.email : ''
})
const drawerTitle = computed(() => t('limitsView.adminDrawer.memberDrawerTitle'))
const roleLabel = computed(() => {
  const r = data.value?.member.role ?? ''
  return te(`role.${r}`) ? t(`role.${r}`) : r
})

const concSourceSub = computed(() => {
  const d = data.value
  if (!d) return ''
  if (!session.isPlatformAdmin || !d.qos) return t('limitsView.memberLimits.accountConcSub')
  if (!d.qos.enabled) return t('limitsView.adminDrawer.fromBaseConc')
  return d.effective_concurrency === 0
    ? t('limitsView.adminDrawer.constrainedByQueue')
    : t('limitsView.adminDrawer.fromQueue', { name: d.qos.queue_name || d.qos.queue_code || '-' })
})

const policyName = computed(() => data.value?.rate?.policy?.name ?? '')
const activeScheduleName = computed(() => {
  const p = data.value?.rate?.policy
  if (!p || p.active_schedule === null || p.active_schedule === undefined) return ''
  return p.schedules?.[p.active_schedule]?.name ?? ''
})

const reqResult = computed(() => {
  const d = data.value
  if (!d) return { windows: [], rpmCappedByBase: false, policy60sLimit: null as number | null }
  return applyBaseRPMToWindows(
    d.rate?.request_usage ?? [],
    d.base_rpm,
    d.base_rpm_used,
    d.base_rpm_unavailable,
    d.rate?.usage_unavailable ?? false
  )
})

const reqWindows = computed(() => reqResult.value.windows)
const rpmCappedByBase = computed(() => reqResult.value.rpmCappedByBase)
const policy60sLimit = computed(() => reqResult.value.policy60sLimit)
const tokWindows = computed(() => normalizeTokenWindows(data.value?.rate?.token_usage ?? [], data.value?.rate?.usage_unavailable ?? false))
const meters = computed(() => [
  ...reqWindows.value.map((w) => ({ ...w, isTokens: false })),
  ...tokWindows.value.map((w) => ({ ...w, isTokens: true }))
])

const baseRpmExplain = computed<{ desc: string; chip: string; tone: 'neutral' | 'success' | 'warning' }>(() => {
  const base = data.value?.base_rpm ?? 0
  const p60 = policy60sLimit.value
  const pol = policyName.value || '-'
  if (base <= 0) {
    if (p60 && p60 > 0) {
      return {
        desc: t('limitsView.adminDrawer.baseRpmUnsetWithPolicy', { policy: pol, limit: p60 }),
        chip: t('limitsView.adminDrawer.baseRpmFollowPolicyChip'),
        tone: 'neutral'
      }
    }
    return {
      desc: t('limitsView.adminDrawer.baseRpmUnsetNoPolicy'),
      chip: t('limitsView.adminDrawer.baseRpmUnsetChip'),
      tone: 'neutral'
    }
  }
  if (!p60 || p60 <= 0) {
    return {
      desc: t('limitsView.adminDrawer.baseRpmActiveNoPolicy', { val: base }),
      chip: t('limitsView.adminDrawer.baseRpmActiveChip'),
      tone: 'success'
    }
  }
  if (base < p60) {
    return {
      desc: t('limitsView.adminDrawer.baseRpmTightenedDesc', { policy: pol, limit: p60, val: base }),
      chip: t('limitsView.adminDrawer.baseRpmTightenedChip'),
      tone: 'warning'
    }
  }
  return {
    desc: t('limitsView.adminDrawer.baseRpmLooserDesc', { policy: pol, limit: p60 }),
    chip: t('limitsView.adminDrawer.baseRpmFollowPolicyChip'),
    tone: 'neutral'
  }
})

const quotaRows = computed(() => {
  const qs = data.value?.member.platform_quotas ?? []
  return qs.map((q) => {
    const parts = QUOTA_WINDOWS.filter((w) => q[`${w}_limit_usd`] !== null).map(
      (w) => `${t(`limits.windowShort.${w}`)} ${formatMoney(q[`${w}_usage_usd`])} / ${formatMoney(q[`${w}_limit_usd`] as number)}`
    )
    return { platform: q.platform, label: platformLabel(q.platform), summary: parts.join(' · ') }
  })
})

const fmtVal = (n: number, isTokens: boolean) => (isTokens ? formatAdminTokens(n) : String(n))
const overflowLabel = (mode: string) => (te(`limitsView.overflow.${mode}`) ? t(`limitsView.overflow.${mode}`) : mode)

function barClass(pct: number): string {
  const tone = meterTone(pct)
  if (tone === 'danger') return 'bg-danger-500'
  if (tone === 'warn') return 'bg-warning-500'
  return 'bg-brand-500'
}

function goTo(path: string): void {
  emit('close')
  void router.push(path)
}
</script>

<style scoped>
.gx-bar-unavailable {
  background: repeating-linear-gradient(-45deg, var(--bg), var(--bg) 6px, var(--border) 6px, var(--border) 12px);
}
</style>
