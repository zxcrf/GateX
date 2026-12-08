<template>
  <DrillFrame :title="title" :meta="meta" :crumbs="[{ label: t('nav.teamDashboard'), to: home }, { label: t('dash.drill.user') }]">
    <template #tag><GxTag v-if="who.state === 'unknown'" tone="neutral">{{ t('usage.upstreamUser') }}</GxTag></template>
    <p v-if="!valid" class="rounded-lg border border-border bg-surface p-6 text-body text-fg-muted" data-test="drill-no-user">{{ t('dash.drill.noUserId') }}</p>
    <template v-else>
      <p v-if="who.state === 'failed'" class="text-caption text-fg-muted" data-test="drill-who-failed">{{ t('dash.drill.resolveFailed') }}</p>
      <DashFilterBar :range="d.range.value" :granularity="d.granularity.value" :busy="d.busy.value" @update:range="d.setRange" @update:granularity="(g) => (d.granularity.value = g)" @refresh="d.refresh">
        <div class="flex flex-col gap-1">
          <span class="text-caption text-fg-muted">API Key</span>
          <div class="w-[220px] max-w-full">
            <GxSelect id="drill-key" :model-value="keyId" :options="keyOptions" :loading="keys.loading" :aria-label="t('dash.drill.keyFilter')" data-test="drill-key" @update:model-value="(v) => (keyId = typeof v === 'number' ? v : 0)" />
          </div>
        </div>
      </DashFilterBar>
      <PanelError v-if="keys.error" :message="keys.error" data-test="drill-keys-error" @retry="loadKeys" />
      <DrillStats :tokens="d.totals.value" :latency="d.summary" @retry-tokens="d.loadModels" @retry-latency="d.loadSummary" />
      <UserPerformance :user-id="userId" :range="d.range.value" :refresh-token="d.readToken.value" :key-id="keyId" />
      <DrillTrends :state="d.rows.value" :latency="d.latRows.value" @retry="d.loadChart" @retry-latency="d.loadLatTrend" />
      <ModelDistribution :state="d.models" :selected="''" :options="null" @retry="d.loadModels" @open="openModel" />
    </template>
  </DrillFrame>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { listUserKeys, type UserKeyOption } from '@/api/adminDashboard'
import type { ResolvedNativeUser } from '@/api/admin'
import { GxSelect, GxTag } from '@/components/base'
import { decodeEntities } from '@/components/house'
import { createNativeResolver, resolvedName } from '@/composables/nativeUsers'
import { loaded } from '@/views/platform/ops/loaded'
import { rangeText } from './dashboardRange'
import { runPanel } from './panel'
import PanelError from './PanelError.vue'
import DashFilterBar from './parts/DashFilterBar.vue'
import DrillFrame from './parts/DrillFrame.vue'
import DrillStats from './parts/DrillStats.vue'
import DrillTrends from './parts/DrillTrends.vue'
import ModelDistribution from './parts/ModelDistribution.vue'
import UserPerformance from './parts/UserPerformance.vue'
import { useDrill } from './useDrill'
import { userIdOf } from './userId'

/**
 * 用户详情 (platform administrator): one upstream user over the window, named as the person behind it. The figures
 * are the user's; the three trends and the user's experience (UserPerformance: latency percentiles, ISL / Prefill ISL /
 * OSL, per model and upstream account) can be narrowed to one of the user's API keys; the model split (GateX's, by the
 * raw model column, like every filter here) opens a user's model.
 */
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const userId = userIdOf(route.params.userId)
const valid = userId > 0

const first = (v: unknown): string => String(Array.isArray(v) ? v[0] : (v ?? ''))
const keyId = ref(Number(first(route.query.key)) > 0 ? Number(first(route.query.key)) : 0)
const d = useDrill({ scope: () => ({ user_id: userId }), keyId: () => keyId.value, enabled: () => valid, extraQuery: (): Record<string, string> => (keyId.value ? { key: String(keyId.value) } : {}) })
// The way back: the dashboard with the window (a rolling one stays rolling there).
const home = computed(() => ({ path: '/platform/dashboard', query: d.homeQuery() }))

/* ---- who the user is: found, unknown to GateX, or not readable (a read that failed is not "unknown") ---- */
const who = reactive<{ state: 'loading' | 'known' | 'unknown' | 'failed'; person: ResolvedNativeUser | null }>({ state: 'loading', person: null })
const resolver = createNativeResolver()
const ctl = new AbortController()
if (valid) {
  resolver
    .resolve([userId], ctl.signal)
    .then((m) => {
      who.person = m.get(userId) ?? null
      who.state = who.person ? 'known' : 'unknown'
    })
    .catch(() => {
      if (!ctl.signal.aborted) who.state = 'failed'
    })
}
const title = computed(() => (who.person ? resolvedName(who.person) : valid ? t('dash.drill.userId', { id: userId }) : t('dash.drill.user')))
const meta = computed(() => [who.person ? who.person.person.email : '', who.person ? who.person.team.code : '', rangeText(d.range.value)].filter(Boolean).join(' · '))

/* ---- the user's keys, for the filter (only what the filter needs is kept) ---- */
const keys = reactive(loaded<UserKeyOption[]>())
const loadKeys = () => runPanel(keys, (s) => listUserKeys(userId, s), t('dash.drill.keysFailed'))
if (valid) void loadKeys()
/** active is not said; disabled, quota_exhausted and expired are (upstream's four statuses). */
const statusText = (s: string): string => (s === 'active' ? '' : ` · ${t(`dash.drill.keyStatus.${s}`, s)}`)
const keyOptions = computed(() => {
  const list = keys.data ?? []
  // A key named in the address stays selectable while the list is read or when it is no longer there.
  const extra = keyId.value && !list.some((k) => k.id === keyId.value) ? [{ value: keyId.value, label: `#${keyId.value}` }] : []
  return [{ value: 0, label: t('dash.drill.allKeys') }, ...list.map((k) => ({ value: k.id, label: `${decodeEntities(k.name) || `#${k.id}`}${statusText(k.status)}` })), ...extra]
})
onBeforeUnmount(() => {
  ctl.abort()
  keys.controller?.abort()
})

const openModel = (model: string): void => void router.push({ path: `/platform/dashboard/users/${userId}/models`, query: { ...d.windowQuery(), model, ...(keyId.value ? { key: String(keyId.value) } : {}) } })
</script>
