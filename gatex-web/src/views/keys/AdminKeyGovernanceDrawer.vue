<template>
  <GxDrawer :show="show" :title="drawerTitle" :width="560" body-flush @close="emit('close')">
    <template #header="{ titleId }">
      <template v-if="data">
        <button
          v-if="backLabel"
          type="button"
          class="gx-link mb-2 inline-flex items-center gap-1 text-caption font-medium"
          data-test="drawer-back"
          @click="emit('back')"
        >
          <GxIcon name="left" size="12px" />
          <span>{{ t('limitsView.adminDrawer.backTo', { name: backLabel }) }}</span>
        </button>
        <div class="flex flex-wrap items-center gap-2">
          <h3 :id="titleId" class="drawer-title truncate">{{ decodeEntities(data.key.name) }}</h3>
          <code class="text-caption font-mono text-fg-muted">{{ data.key.masked_key }}</code>
          <GxTag v-if="session.isPlatformAdmin && data.qos?.enabled && data.qos.is_vip" tone="warning">VIP</GxTag>
        </div>
        <div class="mt-1 text-caption text-fg-muted">
          {{ data.key.member_display_name || data.key.member_email }}（{{ data.key.member_email }}）· {{ data.key.team_name }}
        </div>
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

    <div data-test="admin-key-gov-drawer">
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
      <section class="space-y-3.5 border-b border-border py-5">
        <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.keySummaryTitle') }}</h4>
        <div class="grid grid-cols-3 divide-x divide-border overflow-hidden rounded-lg border border-border bg-canvas/60">
          <div class="px-4 py-3">
            <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.effectiveConc') }}</div>
            <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">
              {{ formatConcCap(data.effective_concurrency) }}
            </div>
            <div class="mt-0.5 text-caption text-fg-muted tabular-nums">
              {{ concSubText }}
            </div>
          </div>
          <div class="px-4 py-3">
            <div class="text-caption text-fg-muted">
              {{ shortReq ? t('limitsView.adminDrawer.effectiveWin', { unit: formatWindowUnitShort(shortReq.window_seconds, false) }) : t('limitsView.adminDrawer.reqRateDefault') }}
            </div>
            <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">{{ shortReqCap !== null ? `≤ ${shortReqCap}` : t('limitsView.win.unlimited') }}</div>
            <div class="mt-0.5 text-caption text-fg-muted">
              {{ shortReq ? (shortReqOwner === 'key' ? t('limitsView.adminDrawer.fromKey') : t('limitsView.adminDrawer.fromAccount')) : t('limitsView.adminDrawer.noRule') }}
            </div>
          </div>
          <div class="px-4 py-3">
            <div class="text-caption text-fg-muted">
              {{ shortTok ? t('limitsView.adminDrawer.effectiveWin', { unit: formatWindowUnitShort(shortTok.window_seconds, true) }) : t('limitsView.adminDrawer.tokRateDefault') }}
            </div>
            <div class="mt-0.5 text-xl font-semibold leading-6 tracking-tight text-fg tabular-nums">{{ shortTokCap !== null ? `≤ ${formatAdminTokens(shortTokCap)}` : t('limitsView.win.unlimited') }}</div>
            <div class="mt-0.5 text-caption text-fg-muted">
              {{ shortTok ? (shortTokOwner === 'key' ? t('limitsView.adminDrawer.fromKey') : t('limitsView.adminDrawer.fromAccount')) : t('limitsView.adminDrawer.noTokenRule') }}
            </div>
          </div>
        </div>
      </section>

      <section class="space-y-3.5 border-b border-border py-5">
        <div class="flex items-center justify-between gap-2">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.liveRateTitle') }}</h4>
          <GxButton v-if="session.isPlatformAdmin" size="sm" :auto-insert-space="false" class="gap-1.5 text-caption" data-test="gov-adjust-binding" @click="goTo('/team/limits')">
            <span>{{ t('limitsView.adminDrawer.adjustBinding') }}</span>
            <GxIcon name="openExternal" size="12px" class="text-fg-muted" />
          </GxButton>
        </div>
        <p v-if="!hasKeyPolicy && memberPolicyName" class="m-0 text-caption text-fg-muted">
          {{ t('limitsView.adminDrawer.inheritedPolicyNote', { name: memberPolicyName }) }}
        </p>
        <div v-if="meters.length" class="space-y-4">
          <div v-for="m in meters" :key="`${m.isTokens ? 't' : 'r'}-${m.window_seconds}`" class="space-y-1.5" data-test="admin-key-meter">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="text-body font-medium text-fg">{{ meterTitle(m.window_seconds, m.isTokens) }}</span>
                <GxTag v-if="m.hasDualLayer" :tone="m.bottleneck === 'key' ? 'brand' : 'warning'">
                  {{ t('limitsView.adminDrawer.bottleneckTag', { layer: layerLabel(m.primary.layer), policy: m.primary.policyName || '-' }) }}
                </GxTag>
                <span v-else class="text-caption text-fg-muted">{{ layerLabel(m.primary.layer) }} · {{ m.primary.policyName || '-' }}</span>
              </div>
              <span class="text-body font-semibold text-fg tabular-nums">
                <template v-if="m.primary.unavailable">
                  {{ t('limitsView.userStrip.reqCapOnly', { limit: fmtVal(m.primary.limit, m.isTokens) }) }}
                  <span class="font-normal text-fg-muted">{{ formatWindowUnitShort(m.window_seconds, m.isTokens) }}</span>
                </template>
                <template v-else>
                  {{ fmtVal(m.primary.used, m.isTokens) }}
                  <span class="font-normal text-fg-muted">/ {{ fmtVal(m.primary.limit, m.isTokens) }} {{ formatWindowUnitShort(m.window_seconds, m.isTokens) }}</span>
                </template>
              </span>
            </div>
            <div class="h-1.5 w-full overflow-hidden rounded-full" :class="m.primary.unavailable ? 'gx-bar-unavailable' : 'bg-canvas'">
              <div v-if="!m.primary.unavailable" class="h-full rounded-full" :class="barClass(m.primary.pct)" :style="{ width: `${m.primary.pct}%` }" />
            </div>
            <div class="flex justify-between text-caption text-fg-muted tabular-nums">
              <template v-if="m.primary.unavailable">
                <span>{{ t('limitsView.adminDrawer.usageUnavailable') }}</span>
                <span>{{ t('limitsView.adminDrawer.usageUnavailableHint') }}</span>
              </template>
              <template v-else>
                <span>{{ t('limitsView.adminDrawer.ratioPct', { pct: m.primary.pct }) }}</span>
                <span v-if="formatResetCountdown(m.primary.reset_at)">{{ t('limitsView.userStrip.resetIn', { time: formatResetCountdown(m.primary.reset_at) }) }}</span>
              </template>
            </div>
            <div v-if="m.secondary" class="text-caption text-fg-muted tabular-nums">
              {{ otherLayerNote(m) }}
            </div>
          </div>
        </div>
        <p v-else class="m-0 text-caption text-fg-muted">{{ t('limitsView.adminDrawer.noRateRules') }}</p>
      </section>

      <section v-if="session.isPlatformAdmin && data.qos" class="space-y-3.5 border-b border-border py-5" data-test="admin-key-qos-section">
        <div class="flex items-center justify-between gap-2">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.queueSectionTitle') }}</h4>
          <GxButton v-if="data.qos.enabled" size="sm" :auto-insert-space="false" class="gap-1.5 text-caption" data-test="gov-edit-queue" @click="goTo('/platform/qos-queues')">
            <span>{{ t('limitsView.adminDrawer.editQueue') }}</span>
            <GxIcon name="openExternal" size="12px" class="text-fg-muted" />
          </GxButton>
        </div>

        <p v-if="!data.qos.enabled" class="m-0 text-caption text-fg-muted" data-test="admin-key-qos-off">
          {{ t('limitsView.adminDrawer.qosOffKeyNote', { val: formatConcPlain(data.member_concurrency) }) }}
        </p>
        <template v-else>
          <div class="grid grid-cols-2 gap-4 text-body">
            <div>
              <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.queueLabel') }}</div>
              <div class="mt-0.5 flex flex-wrap items-center gap-1.5 font-medium text-fg">
                <span>{{ data.qos.queue_name || data.qos.queue_code || '-' }}</span>
                <span class="text-caption font-normal text-fg-muted">{{ queueSourceText(data.qos.queue_source) }}</span>
              </div>
            </div>
            <div>
              <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.vipLabel') }}</div>
              <div class="mt-0.5 flex flex-wrap items-center gap-1.5 font-medium text-fg">
                <template v-if="data.qos.is_vip">
                  <GxTag tone="warning">VIP</GxTag>
                  <span class="text-caption font-normal text-fg-muted">{{ vipSourceText(data.qos.vip_source) }}</span>
                </template>
                <span v-else>{{ t('limitsView.adminDrawer.vipNone') }}</span>
              </div>
            </div>
            <div class="col-span-2">
              <div class="text-caption text-fg-muted">{{ t('limitsView.adminDrawer.concConstraintLabel') }}</div>
              <div class="mt-0.5 flex flex-wrap items-center gap-1.5 font-medium text-fg tabular-nums">
                <span>{{ data.qos.per_key_max > 0 ? t('limitsView.adminDrawer.keyMaxConc', { n: data.qos.per_key_max }) : t('limitsView.adminDrawer.keyMaxUnlimited') }}</span>
                <GxTag v-if="data.qos.per_key_overridden" tone="brand">{{ t('limitsView.adminDrawer.keyMaxOverride') }}</GxTag>
              </div>
              <div class="mt-0.5 text-caption text-fg-muted tabular-nums">
                {{ data.qos.per_user_max > 0 ? t('limitsView.adminDrawer.accountCapSub', { n: data.qos.per_user_max }) : t('limitsView.adminDrawer.accountCapUnlimitedSub') }}
              </div>
            </div>
          </div>

          <div v-if="data.qos.queue_params" class="pt-1">
            <button
              type="button"
              class="inline-flex items-center gap-1.5 text-caption font-medium text-fg-muted hover:text-brand-600"
              data-test="gov-toggle-params"
              @click="paramsOpen = !paramsOpen"
            >
              <span>{{ paramsOpen ? t('limitsView.adminDrawer.collapseParams') : t('limitsView.adminDrawer.expandParams') }}</span>
              <GxIcon name="chevronDown" size="13px" :class="paramsOpen && 'rotate-180'" class="transition-transform" />
            </button>
            <div v-if="paramsOpen" class="mt-2 grid grid-cols-2 gap-3 rounded-lg border border-border bg-canvas/60 p-3.5 text-body" data-test="gov-queue-params">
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

      <section class="space-y-3.5 py-5">
        <div class="flex items-center justify-between gap-2">
          <h4 class="m-0 text-body font-semibold text-fg">{{ t('limitsView.adminDrawer.quotaSectionTitle') }}</h4>
          <GxButton size="sm" :auto-insert-space="false" class="gap-1.5 text-caption" @click="goUsage">
            <span>{{ t('limitsView.adminDrawer.viewUsage') }}</span>
            <GxIcon name="openExternal" size="12px" class="text-fg-muted" />
          </GxButton>
        </div>
        <div class="divide-y divide-border text-body">
          <div class="flex items-center justify-between py-2.5 first:pt-0 last:pb-0">
            <span class="text-fg-muted">{{ t('limitsView.adminDrawer.totalQuota') }}</span>
            <span class="font-medium text-fg tabular-nums">
              {{ data.key.quota > 0 ? `${formatMoney(data.key.quota_used)} / ${formatMoney(data.key.quota)}` : `${t('keys.notCounted')} / ${t('keys.unlimited')}` }}
            </span>
          </div>
          <div class="flex items-center justify-between py-2.5 first:pt-0 last:pb-0">
            <span class="text-fg-muted">{{ t('limitsView.adminDrawer.rollingWindows') }}</span>
            <span class="font-medium text-fg tabular-nums">{{ costWindowsText || t('keys.notCounted') }}</span>
          </div>
        </div>
      </section>
    </div>
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { getAdminKeyGovernance, type AdminKeyGovernance } from '@/api/limitsGovernance'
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
  mergeBottleneckWindows,
  meterTone,
  normalizeTokenWindows,
  type MergedWindowEntry
} from './limitsBottleneck'

const props = defineProps<{
  show: boolean
  keyId: number | null
  backLabel?: string
}>()

const emit = defineEmits<{ (e: 'close'): void; (e: 'back'): void }>()
const { t, te } = useI18n()
const router = useRouter()
const session = useSessionStore()

const data = ref<AdminKeyGovernance | null>(null)
const loading = ref(false)
const loadError = ref('')
const paramsOpen = ref(false)

let seq = 0
async function load(): Promise<void> {
  if (!props.show || !props.keyId) return
  const mine = ++seq
  loading.value = true
  loadError.value = ''
  try {
    const res = await getAdminKeyGovernance(props.keyId)
    if (mine === seq) data.value = res
  } catch (e) {
    if (mine === seq) loadError.value = errorMessage(e, t('house.list.loadFailed'))
  } finally {
    if (mine === seq) loading.value = false
  }
}

watch(
  () => [props.show, props.keyId] as const,
  ([open, id]) => {
    if (open && id) {
      data.value = null
      paramsOpen.value = false
      void load()
    } else if (!open) {
      seq++
    }
  },
  { immediate: true }
)

const drawerTitle = computed(() => t('limitsView.adminDrawer.keyDrawerTitle'))
const hasKeyPolicy = computed(() => Boolean(data.value?.api_key_rate?.policy))
const memberPolicyName = computed(() => data.value?.member_rate?.policy?.name ?? '')

const concSubText = computed(() => {
  const d = data.value
  if (!d) return ''
  if (!session.isPlatformAdmin || !d.qos) {
    return d.account_concurrency > 0
      ? t('limitsView.adminDrawer.accountTotalConc', { n: d.account_concurrency })
      : t('limitsView.adminDrawer.accountConcUnlimited')
  }
  if (!d.qos.enabled) return t('limitsView.adminDrawer.qosOffSub')
  if (d.qos.per_key_max > 0 && d.qos.per_user_max > 0 && d.qos.per_user_max < d.qos.per_key_max) {
    return t('limitsView.adminDrawer.cappedByAccountConc', { user: d.qos.per_user_max, key: d.qos.per_key_max })
  }
  return d.qos.per_user_max > 0
    ? t('limitsView.adminDrawer.accountTotalConc', { n: d.qos.per_user_max })
    : t('limitsView.adminDrawer.accountUnlimitedConc')
})

const reqMerged = computed(() => {
  const d = data.value
  if (!d) return []
  const keyReq = d.api_key_rate?.policy
    ? applyBaseRPMToWindows(d.api_key_rate.request_usage, 0, 0, false, d.api_key_rate.usage_unavailable).windows
    : []
  const memReq = applyBaseRPMToWindows(
    d.member_rate?.request_usage ?? [],
    d.base_rpm,
    d.base_rpm_used,
    d.base_rpm_unavailable,
    d.member_rate?.usage_unavailable ?? false
  ).windows
  const memName = d.member_rate?.policy?.name ?? (d.base_rpm > 0 ? t('limitsView.adminDrawer.baseRpmName') : null)
  return mergeBottleneckWindows(keyReq, d.api_key_rate?.policy?.name ?? null, memReq, memName)
})

const tokMerged = computed(() => {
  const d = data.value
  if (!d) return []
  const keyTok = d.api_key_rate?.policy ? normalizeTokenWindows(d.api_key_rate.token_usage, d.api_key_rate.usage_unavailable) : []
  const memTok = d.member_rate?.policy ? normalizeTokenWindows(d.member_rate.token_usage, d.member_rate.usage_unavailable) : []
  return mergeBottleneckWindows(keyTok, d.api_key_rate?.policy?.name ?? null, memTok, d.member_rate?.policy?.name ?? null)
})

const meters = computed(() => [
  ...reqMerged.value.map((w) => ({ ...w, isTokens: false })),
  ...tokMerged.value.map((w) => ({ ...w, isTokens: true }))
])

const shortReq = computed(() => reqMerged.value[0] ?? null)
const shortTok = computed(() => tokMerged.value[0] ?? null)

const capOf = (w: MergedWindowEntry | null) =>
  w ? (w.secondary ? Math.min(w.primary.limit, w.secondary.limit) : w.primary.limit) : null
const ownerOf = (w: MergedWindowEntry | null) => {
  if (!w) return null
  if (!w.secondary) return w.bottleneck
  return w.primary.limit <= w.secondary.limit ? w.bottleneck : w.bottleneck === 'key' ? 'member' : 'key'
}
const shortReqCap = computed(() => capOf(shortReq.value))
const shortReqOwner = computed(() => ownerOf(shortReq.value))
const shortTokCap = computed(() => capOf(shortTok.value))
const shortTokOwner = computed(() => ownerOf(shortTok.value))

const costWindowsText = computed(() => {
  const k = data.value?.key
  if (!k) return ''
  return (
    [
      ['5h', k.usage_5h, k.rate_limit_5h],
      ['1d', k.usage_1d, k.rate_limit_1d],
      ['7d', k.usage_7d, k.rate_limit_7d]
    ] as const
  )
    .filter(([, , lim]) => lim > 0)
    .map(([key, u, lim]) => `${t(`teamKeys.window.${key}`)} ${formatMoney(u)} / ${formatMoney(lim)}`)
    .join(' · ')
})

const fmtVal = (n: number, isTokens: boolean) => (isTokens ? formatAdminTokens(n) : String(n))
const meterTitle = (sec: number, isTokens: boolean) => `${formatWindowLabel(sec)}${isTokens ? ' Token' : '请求'}`
const layerLabel = (layer: 'key' | 'member') => (layer === 'key' ? t('limitsView.adminDrawer.layerKey') : t('limitsView.adminDrawer.layerMember'))
const queueSourceText = (src: string | undefined) => {
  if (src === 'key_binding') return t('limitsView.adminDrawer.queueSourceKey')
  if (src === 'user_binding') return t('limitsView.adminDrawer.queueSourceUser')
  return t('limitsView.adminDrawer.queueSourceDefault')
}
const vipSourceText = (src: string | undefined) => (src === 'key' ? t('limitsView.adminDrawer.vipSourceKey') : t('limitsView.adminDrawer.vipSourceUser'))
const overflowLabel = (mode: string) => (te(`limitsView.overflow.${mode}`) ? t(`limitsView.overflow.${mode}`) : mode)

function otherLayerNote(m: MergedWindowEntry & { isTokens: boolean }): string {
  const s = m.secondary
  if (!s) return ''
  const unit = formatWindowUnitShort(m.window_seconds, m.isTokens)
  const val = s.unavailable
    ? t('limitsView.userStrip.reqCapOnly', { limit: fmtVal(s.limit, m.isTokens) })
    : `${fmtVal(s.used, m.isTokens)} / ${fmtVal(s.limit, m.isTokens)} ${unit}，${
        m.isTokens ? t('limitsView.adminDrawer.remainingTok', { n: formatAdminTokens(s.remaining) }) : t('limitsView.adminDrawer.remainingReq', { n: s.remaining })
      }`
  return t('limitsView.adminDrawer.otherLayerNote', { layer: layerLabel(s.layer), policy: s.policyName || '-', value: val })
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

function goUsage(): void {
  const mId = data.value?.key.member_id
  emit('close')
  void router.push(mId ? { path: '/usage/team', query: { member: String(mId) } } : '/usage/team')
}
</script>

<style scoped>
.gx-bar-unavailable {
  background: repeating-linear-gradient(-45deg, var(--bg), var(--bg) 6px, var(--border) 6px, var(--border) 12px);
}
</style>
