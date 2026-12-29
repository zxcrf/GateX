<template>
  <GxDrawer :show="show" :title="drawerTitle" :width="mode === 'account' ? 460 : 480" body-flush @close="emit('close')">
    <template #header="{ titleId }">
      <template v-if="mode === 'key' && detail">
        <div class="flex flex-wrap items-center gap-2">
          <h3 :id="titleId" class="drawer-title truncate">{{ decodeEntities(detail.name) }}</h3>
          <GxStatusBadge :status="detail.status === 'active' ? 'active' : 'inactive'" :label="statusText(detail.status)" />
        </div>
        <div class="mt-1 text-caption text-fg-muted">
          <code class="font-mono">{{ detail.masked_key }}</code>
        </div>
      </template>
      <template v-else-if="mode === 'account'">
        <h3 :id="titleId" class="drawer-title">{{ t('limitsView.userDrawer.accountTitle') }}</h3>
        <div class="mt-1 text-caption text-fg-muted">{{ userSubtitle }}</div>
      </template>
      <h3 v-else :id="titleId" class="drawer-title">{{ drawerTitle }}</h3>
    </template>
    <template #header-actions>
      <GxButton
        variant="text"
        size="sm"
        class="h-7 w-7"
        :aria-label="t('limitsView.userStrip.refresh')"
        :title="t('limitsView.userStrip.refresh')"
        data-test="user-drawer-refresh"
        @click="mode === 'key' ? loadKey() : emit('refresh-account')"
      >
        <template #icon><GxIcon name="refresh" size="14px" /></template>
      </GxButton>
    </template>

    <div data-test="user-limits-drawer">
    <div v-if="mode === 'key'" data-test="user-key-limits-content">
      <div v-if="loading" class="space-y-3 py-5">
        <GxSkeleton height="72px" />
        <GxSkeleton height="120px" />
      </div>
      <div v-else-if="loadError" class="py-5">
        <GxAlert type="error">
          <span>{{ loadError }}</span>
          <template #action><GxButton size="sm" @click="loadKey">{{ t('house.list.retry') }}</GxButton></template>
        </GxAlert>
      </div>
      <template v-else-if="detail">
        <section class="space-y-3.5 border-b border-border py-5">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.userDrawer.keyLimitsTitle') }}</h4>
          <div class="grid grid-cols-3 divide-x divide-border overflow-hidden rounded-lg border border-border bg-canvas/60">
            <div class="px-4 py-3">
              <div class="text-caption text-fg-muted">{{ t('limitsView.userDrawer.concurrency') }}</div>
              <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">{{ formatConcCap(detail.effective_concurrency) }}</div>
            </div>
            <div class="px-4 py-3">
              <div class="text-caption text-fg-muted">
                {{ shortKeyReq ? t('limitsView.userDrawer.reqRate', { window: formatWindowLabel(shortKeyReq.window_seconds) }) : t('limitsView.userDrawer.reqRateDefault') }}
              </div>
              <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">
                <template v-if="shortKeyReq">
                  ≤ {{ shortKeyReqCap }}<span class="ml-0.5 text-caption font-normal tracking-normal text-fg-muted">{{ t('limitsView.userDrawer.capUnitReq') }}</span>
                </template>
                <span v-else>{{ t('limitsView.userStrip.unlimited') }}</span>
              </div>
            </div>
            <div class="px-4 py-3">
              <div class="text-caption text-fg-muted">
                {{ shortKeyTok ? t('limitsView.userDrawer.tokRate', { window: formatWindowLabel(shortKeyTok.window_seconds) }) : t('limitsView.userDrawer.tokRateDefault') }}
              </div>
              <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">
                <template v-if="shortKeyTok">≤ {{ formatUserTokens(shortKeyTokCap!) }}</template>
                <span v-else>{{ t('limitsView.userStrip.unlimited') }}</span>
              </div>
            </div>
          </div>
          <GxAlert v-if="detail.active_schedule_name" type="warning">
            {{ t('limitsView.userDrawer.peakNote') }}
          </GxAlert>
        </section>

        <section class="space-y-3.5 border-b border-border py-5">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.userDrawer.usageTitle') }}</h4>
          <div v-if="keyMeters.length" class="space-y-4">
            <div v-for="m in keyMeters" :key="`${m.isTokens ? 't' : 'r'}-${m.window_seconds}`" class="space-y-1.5" data-test="user-drawer-meter">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span class="text-body font-medium text-fg">{{ meterTitle(m.window_seconds, m.isTokens) }}</span>
                  <GxTag v-if="m.hasDualLayer" :tone="m.bottleneck === 'key' ? 'brand' : 'warning'">
                    {{ m.bottleneck === 'key' ? t('limitsView.userDrawer.constrainedByKey') : t('limitsView.userDrawer.constrainedByAccount') }}
                  </GxTag>
                </div>
                <span class="text-body font-semibold text-fg tabular-nums">
                  <template v-if="m.primary.unavailable">
                    {{ t('limitsView.userStrip.reqCapOnly', { limit: fmtVal(m.primary.limit, m.isTokens) }) }}
                    <span class="font-normal text-fg-muted">{{ formatWindowUnitUser(m.window_seconds, m.isTokens) }}</span>
                  </template>
                  <template v-else>
                    {{ fmtVal(m.primary.used, m.isTokens) }}
                    <span class="font-normal text-fg-muted">/ {{ fmtVal(m.primary.limit, m.isTokens) }} {{ formatWindowUnitUser(m.window_seconds, m.isTokens) }}</span>
                  </template>
                </span>
              </div>
              <div class="h-1.5 w-full overflow-hidden rounded-full" :class="m.primary.unavailable ? 'gx-bar-unavailable' : 'bg-canvas'">
                <div v-if="!m.primary.unavailable" class="h-full rounded-full" :class="barClass(m.primary.pct)" :style="{ width: `${m.primary.pct}%` }" />
              </div>
              <div class="flex justify-between text-caption text-fg-muted tabular-nums">
                <template v-if="m.primary.unavailable">
                  <span>{{ t('limitsView.userDrawer.usageUnavailable') }}</span>
                  <span>{{ t('limitsView.userDrawer.usageUnavailableHint') }}</span>
                </template>
                <template v-else>
                  <span>{{ t('limitsView.userDrawer.usedPct', { pct: m.primary.pct }) }}</span>
                  <span v-if="formatResetCountdown(m.primary.reset_at)">{{ t('limitsView.userStrip.resetIn', { time: formatResetCountdown(m.primary.reset_at) }) }}</span>
                </template>
              </div>
              <div v-if="m.secondary" class="text-caption text-fg-muted tabular-nums">
                {{ secondaryRef(m) }}
              </div>
            </div>
          </div>
          <p v-else class="m-0 text-caption text-fg-muted">{{ t('limitsView.userDrawer.noRateLimit') }}</p>
          <p v-if="!hasOwnKeyRules && keyMeters.length" class="m-0 text-caption text-fg-muted">{{ t('limitsView.userDrawer.sharedRateNote') }}</p>
        </section>

        <section class="space-y-3.5 py-5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.userDrawer.costTitle') }}</h4>
            <GxButton size="sm" :auto-insert-space="false" class="gap-1.5 text-caption" @click="goTo('/usage')">
              <span>{{ t('limitsView.userDrawer.goUsage') }}</span>
              <GxIcon name="openExternal" size="12px" class="text-fg-muted" />
            </GxButton>
          </div>
          <div class="divide-y divide-border text-body">
            <div class="flex items-center justify-between py-2.5 first:pt-0 last:pb-0">
              <span class="text-fg-muted">{{ t('limitsView.userDrawer.totalQuota') }}</span>
              <span class="font-medium text-fg tabular-nums">{{ detail.quota > 0 ? `${formatMoney(detail.quota_used)} / ${formatMoney(detail.quota)}` : t('keys.unlimited') }}</span>
            </div>
            <div class="flex items-center justify-between py-2.5 first:pt-0 last:pb-0">
              <span class="text-fg-muted">{{ t('limitsView.userDrawer.windowQuota') }}</span>
              <span class="font-medium text-fg tabular-nums">{{ costWindowsText || t('limitsView.userDrawer.windowNotSet') }}</span>
            </div>
          </div>
        </section>
      </template>
    </div>

    <div v-else data-test="user-account-limits-content">
      <section class="space-y-3.5 border-b border-border py-5">
        <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.userDrawer.accountLimitsTitle') }}</h4>
        <div class="grid grid-cols-3 divide-x divide-border overflow-hidden rounded-lg border border-border bg-canvas/60">
          <div class="px-4 py-3">
            <div class="text-caption text-fg-muted">{{ t('limitsView.userDrawer.accountConcurrency') }}</div>
            <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">{{ limits ? formatConcCap(limits.effective_concurrency) : '-' }}</div>
          </div>
          <div class="px-4 py-3">
            <div class="text-caption text-fg-muted">
              {{ accountReq[0] ? t('limitsView.userDrawer.reqRate', { window: formatWindowLabel(accountReq[0].window_seconds) }) : t('limitsView.userDrawer.reqRateDefault') }}
            </div>
            <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">
              <template v-if="accountReq[0]">
                ≤ {{ accountReq[0].limit }}<span class="ml-0.5 text-caption font-normal tracking-normal text-fg-muted">{{ t('limitsView.userDrawer.capUnitReq') }}</span>
              </template>
              <span v-else>{{ t('limitsView.userStrip.unlimited') }}</span>
            </div>
          </div>
          <div class="px-4 py-3">
            <div class="text-caption text-fg-muted">
              {{ accountTok[0] ? t('limitsView.userDrawer.tokRate', { window: formatWindowLabel(accountTok[0].window_seconds) }) : t('limitsView.userDrawer.tokRateDefault') }}
            </div>
            <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">
              <template v-if="accountTok[0]">≤ {{ formatUserTokens(accountTok[0].limit) }}</template>
              <span v-else>{{ t('limitsView.userStrip.unlimited') }}</span>
            </div>
          </div>
        </div>

        <div v-if="accountMeters.length" class="space-y-4 pt-1">
          <div v-for="m in accountMeters" :key="`${m.isTokens ? 't' : 'r'}-${m.window_seconds}`" class="space-y-1.5">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-body font-medium text-fg">{{ meterTitle(m.window_seconds, m.isTokens) }}</span>
              <span class="text-body font-semibold text-fg tabular-nums">
                <template v-if="m.unavailable">
                  {{ t('limitsView.userStrip.reqCapOnly', { limit: fmtVal(m.limit, m.isTokens) }) }}
                  <span class="font-normal text-fg-muted">{{ formatWindowUnitUser(m.window_seconds, m.isTokens) }}</span>
                </template>
                <template v-else>
                  {{ fmtVal(m.used, m.isTokens) }}
                  <span class="font-normal text-fg-muted">/ {{ fmtVal(m.limit, m.isTokens) }} {{ formatWindowUnitUser(m.window_seconds, m.isTokens) }}</span>
                </template>
              </span>
            </div>
            <div class="h-1.5 w-full overflow-hidden rounded-full" :class="m.unavailable ? 'gx-bar-unavailable' : 'bg-canvas'">
              <div v-if="!m.unavailable" class="h-full rounded-full" :class="barClass(m.pct)" :style="{ width: `${m.pct}%` }" />
            </div>
            <div class="flex justify-between text-caption text-fg-muted tabular-nums">
              <template v-if="m.unavailable">
                <span>{{ t('limitsView.userDrawer.usageUnavailable') }}</span>
                <span>{{ t('limitsView.userDrawer.usageUnavailableHint') }}</span>
              </template>
              <template v-else>
                <span>{{ t('limitsView.userDrawer.usedPct', { pct: m.pct }) }}</span>
                <span v-if="formatResetCountdown(m.reset_at)">{{ t('limitsView.userStrip.resetIn', { time: formatResetCountdown(m.reset_at) }) }}</span>
              </template>
            </div>
          </div>
        </div>
      </section>

      <section class="space-y-3.5 border-b border-border py-5">
        <div class="flex items-center justify-between gap-2">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.userDrawer.balanceSection') }}</h4>
          <GxButton size="sm" :auto-insert-space="false" class="gap-1.5 text-caption" @click="goTo('/billing')">
            <span>{{ t('limitsView.userDrawer.goBilling') }}</span>
            <GxIcon name="openExternal" size="12px" class="text-fg-muted" />
          </GxButton>
        </div>
        <div class="divide-y divide-border text-body">
          <div class="flex items-center justify-between py-2.5 first:pt-0 last:pb-0">
            <span class="text-fg-muted">{{ t('limitsView.userDrawer.availableBalance') }}</span>
            <span class="font-semibold text-fg tabular-nums">{{ balance !== null ? formatMoney(balance) : '-' }}</span>
          </div>
          <div v-if="activeSubCount > 0" class="flex items-center justify-between py-2.5 first:pt-0 last:pb-0">
            <span class="text-fg-muted">{{ t('limitsView.userDrawer.activeSub') }}</span>
            <span class="font-medium text-fg">{{ t('limitsView.userDrawer.activeSubCount', { n: activeSubCount }) }}</span>
          </div>
          <div class="flex items-center justify-between py-2.5 first:pt-0 last:pb-0">
            <span class="text-fg-muted">{{ t('limitsView.userDrawer.todaySpent') }}</span>
            <span class="text-fg-muted tabular-nums">{{ todaySpent !== null ? formatMoney(todaySpent) : '-' }}</span>
          </div>
        </div>
      </section>

      <div class="py-5">
        <p class="m-0 text-caption text-fg-muted">{{ t('limitsView.userDrawer.contactAdmin') }}</p>
      </div>
    </div>
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { getMyKeyLimits, type MyKeyLimitsDetail, type MyLimitsResponse } from '@/api/limitsGovernance'
import { GxAlert, GxButton, GxDrawer, GxSkeleton, GxStatusBadge, GxTag } from '@/components/base'
import { decodeEntities, formatMoney } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useSessionStore } from '@/stores/session'
import {
  applyBaseRPMToWindows,
  formatConcCap,
  formatResetCountdown,
  formatUserTokens,
  formatWindowLabel,
  formatWindowUnitUser,
  mergeBottleneckWindows,
  meterTone,
  normalizeTokenWindows,
  type MergedWindowEntry
} from './limitsBottleneck'

const props = defineProps<{
  show: boolean
  mode: 'key' | 'account'
  keyId: number | null
  limits: MyLimitsResponse | null
  balance: number | null
  todaySpent: number | null
  activeSubCount: number
}>()

const emit = defineEmits<{ (e: 'close'): void; (e: 'refresh-account'): void }>()
const { t, te } = useI18n()
const router = useRouter()
const session = useSessionStore()

const detail = ref<MyKeyLimitsDetail | null>(null)
const loading = ref(false)
const loadError = ref('')

let seq = 0
async function loadKey(): Promise<void> {
  if (!props.show || props.mode !== 'key' || !props.keyId) return
  const mine = ++seq
  loading.value = true
  loadError.value = ''
  try {
    const res = await getMyKeyLimits(props.keyId)
    if (mine === seq) detail.value = res
  } catch (e) {
    if (mine === seq) loadError.value = errorMessage(e, t('house.list.loadFailed'))
  } finally {
    if (mine === seq) loading.value = false
  }
}

watch(
  () => [props.show, props.mode, props.keyId] as const,
  ([open, mode, id]) => {
    if (open && mode === 'key' && id) {
      detail.value = null
      void loadKey()
    } else if (!open) {
      seq++
    }
  },
  { immediate: true }
)

const drawerTitle = computed(() =>
  props.mode === 'account' ? t('limitsView.userDrawer.accountTitle') : t('limitsView.userDrawer.keyDrawerTitle')
)

const userSubtitle = computed(() => {
  const u = session.gatex?.user
  if (!u) return ''
  return u.display_name ? `${u.display_name} · ${u.email}` : u.email
})

const statusText = (s: string) => (te(`keys.status.${s}`) ? t(`keys.status.${s}`) : s)

const hasOwnKeyRules = computed(() => {
  const kw = detail.value?.key_windows
  return Boolean(kw && (kw.request_usage.length > 0 || kw.token_usage.length > 0))
})

const reqMerged = computed(() => {
  const d = detail.value
  if (!d) return []
  const keyReq = d.key_windows ? applyBaseRPMToWindows(d.key_windows.request_usage, 0, 0, false, d.key_windows.usage_unavailable).windows : []
  const accReq = applyBaseRPMToWindows(
    d.account_windows?.request_usage ?? [],
    d.base_rpm,
    d.base_rpm_used,
    d.base_rpm_unavailable,
    d.account_windows?.usage_unavailable ?? false
  ).windows
  return mergeBottleneckWindows(keyReq, null, accReq, null)
})

const tokMerged = computed(() => {
  const d = detail.value
  if (!d) return []
  const keyTok = d.key_windows ? normalizeTokenWindows(d.key_windows.token_usage, d.key_windows.usage_unavailable) : []
  const accTok = d.account_windows ? normalizeTokenWindows(d.account_windows.token_usage, d.account_windows.usage_unavailable) : []
  return mergeBottleneckWindows(keyTok, null, accTok, null)
})

const keyMeters = computed(() => [
  ...reqMerged.value.map((w) => ({ ...w, isTokens: false })),
  ...tokMerged.value.map((w) => ({ ...w, isTokens: true }))
])

const shortKeyReq = computed(() => reqMerged.value[0] ?? null)
const shortKeyTok = computed(() => tokMerged.value[0] ?? null)
const shortKeyReqCap = computed(() => {
  const w = shortKeyReq.value
  if (!w) return null
  return w.secondary ? Math.min(w.primary.limit, w.secondary.limit) : w.primary.limit
})
const shortKeyTokCap = computed(() => {
  const w = shortKeyTok.value
  if (!w) return null
  return w.secondary ? Math.min(w.primary.limit, w.secondary.limit) : w.primary.limit
})

const accountReq = computed(() => {
  if (!props.limits) return []
  return applyBaseRPMToWindows(
    props.limits.request_usage,
    props.limits.base_rpm,
    props.limits.base_rpm_used,
    props.limits.base_rpm_unavailable,
    props.limits.usage_unavailable
  ).windows
})

const accountTok = computed(() => {
  if (!props.limits) return []
  return normalizeTokenWindows(props.limits.token_usage, props.limits.usage_unavailable)
})

const accountMeters = computed(() => [
  ...accountReq.value.map((w) => ({ ...w, isTokens: false })),
  ...accountTok.value.map((w) => ({ ...w, isTokens: true }))
])

const costWindowsText = computed(() => {
  const d = detail.value
  if (!d) return ''
  return (
    [
      ['5h', d.usage_5h, d.rate_limit_5h],
      ['1d', d.usage_1d, d.rate_limit_1d],
      ['7d', d.usage_7d, d.rate_limit_7d]
    ] as const
  )
    .filter(([, , lim]) => lim > 0)
    .map(([k, u, lim]) => `${t(`teamKeys.window.${k}`)} ${formatMoney(u)} / ${formatMoney(lim)}`)
    .join(' · ')
})

const fmtVal = (n: number, isTokens: boolean) => (isTokens ? formatUserTokens(n) : String(n))
const meterTitle = (sec: number, isTokens: boolean) => `${formatWindowLabel(sec)}${isTokens ? ' Token' : '请求'}`

function secondaryRef(m: MergedWindowEntry & { isTokens: boolean }): string {
  const s = m.secondary
  if (!s) return ''
  const unit = formatWindowUnitUser(m.window_seconds, m.isTokens)
  const val = s.unavailable
    ? t('limitsView.userStrip.reqCapOnly', { limit: fmtVal(s.limit, m.isTokens) })
    : `${fmtVal(s.used, m.isTokens)} / ${fmtVal(s.limit, m.isTokens)}`
  return m.bottleneck === 'key'
    ? t('limitsView.userDrawer.accountPoolRef', { value: val, unit })
    : t('limitsView.userDrawer.keyUsedRef', { value: val, unit })
}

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
