<template>
  <GxDrawer :show="show" :title="t('autoRouter.shadowObserve.title')" :width="960" :close-on-click-outside="false" @close="emit('close')">
    <div class="space-y-4" data-test="ar-shadow-observe-drawer">
      <div class="space-y-1">
        <div class="flex flex-wrap items-center gap-2">
          <p class="text-caption text-fg-muted" data-test="ar-shadow-subtitle">{{ t('autoRouter.shadowObserve.subtitle') }}</p>
          <GxTag v-if="scopeInfo" :tone="scopeInfo.tone" data-test="ar-shadow-scope">{{ scopeInfo.label }}</GxTag>
        </div>
        <p v-if="scopeInfo" class="text-caption text-fg-muted" data-test="ar-shadow-scope-hint">{{ scopeInfo.hint }}</p>
      </div>

      <div class="flex flex-wrap items-end gap-3">
        <div class="min-w-[220px] flex-1">
          <label for="ar-shadow-profile" class="gx-form-label">{{ t('autoRouter.shadowObserve.profileFilter') }}</label>
          <GxSelect
            id="ar-shadow-profile"
            :model-value="profile"
            :options="filterOptions"
            :searchable="true"
            :aria-label="t('autoRouter.shadowObserve.profileFilter')"
            data-test="ar-shadow-profile"
            @update:model-value="(v) => emit('update:profile', String(v ?? ''))"
          />
        </div>
        <span class="text-caption text-fg-muted" data-test="ar-shadow-started-at">
          {{ t('autoRouter.shadowObserve.startedAt') }}：{{ formatTime(stats?.started_at ?? '') }}
        </span>
        <div class="ml-auto flex items-center gap-2">
          <GxButton size="sm" :loading="loading" data-test="ar-shadow-refresh" @click="emit('refresh')">
            {{ t('autoRouter.shadowObserve.refresh') }}
          </GxButton>
          <GxButton size="sm" :disabled="!hasData || loading" data-test="ar-shadow-reset" @click="confirmReset = true">
            {{ t('autoRouter.shadowObserve.reset') }}
          </GxButton>
        </div>
      </div>

      <GxAlert v-if="error" type="error" :title="t('autoRouter.shadowObserve.loadFailed')" data-test="ar-shadow-error">
        {{ error }}
        <template #action>
          <GxButton size="sm" @click="emit('refresh')">{{ t('autoRouter.shadowObserve.retry') }}</GxButton>
        </template>
      </GxAlert>

      <div v-if="loading && !stats" class="flex items-center justify-center gap-2 py-8" data-test="ar-shadow-loading">
        <GxSpinner size="sm" />
        <span class="text-body text-fg-muted">{{ t('autoRouter.shadowObserve.loading') }}</span>
      </div>

      <GxEmptyState v-else-if="!hasData" :title="t('autoRouter.shadowObserve.emptyTitle')" :description="emptyDescription" data-test="ar-shadow-empty" />

      <div v-else class="space-y-4" data-test="ar-shadow-data">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <GxStatCard
            plain
            :title="t('autoRouter.shadowObserve.kpi.total')"
            :value="stats?.summary.total ?? 0"
            :hint="t('autoRouter.shadowObserve.kpi.bufferHint', { buffered: stats?.summary.buffered ?? 0, capacity: stats?.capacity ?? 500, pct: bufferPct })"
            data-test="ar-shadow-kpi-total"
          />
          <GxStatCard
            plain
            :title="t('autoRouter.shadowObserve.kpi.avgLatency')"
            :value="`${(stats?.summary.avg_latency_ms ?? 0).toFixed(1)} ms`"
            data-test="ar-shadow-kpi-latency"
          />
          <GxStatCard
            plain
            :title="t('autoRouter.shadowObserve.kpi.degraded')"
            :value="`${stats?.summary.degraded_count ?? 0} 次`"
            :hint="t('autoRouter.shadowObserve.kpi.degradedHint', { pct: degradedPct })"
            data-test="ar-shadow-kpi-degraded"
          />
          <GxStatCard
            plain
            :title="t('autoRouter.shadowObserve.kpi.lastSeen')"
            :value="formatTime(stats?.summary.last_seen_at ?? '')"
            :hint="t('autoRouter.shadowObserve.kpi.lastSeenHint')"
            data-test="ar-shadow-kpi-last-seen"
          />
        </div>

        <section class="gx-card space-y-3 p-4" data-test="ar-shadow-tier-distribution">
          <h4 class="text-body font-medium text-fg">{{ t('autoRouter.shadowObserve.tierDistribution') }}</h4>
          <div class="flex h-2 overflow-hidden rounded-full bg-surface-2">
            <div
              v-for="row in tierRows"
              :key="row.tier"
              :class="row.tier === 'eco' ? 'bg-brand-500' : row.tier === 'balanced' ? 'bg-brand-400' : 'bg-brand-300'"
              :style="{ width: `${row.pct}%` }"
            />
          </div>
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <div v-for="row in tierRows" :key="row.tier" class="flex items-center justify-between gap-2 text-caption" data-test="ar-shadow-tier-row">
              <span class="inline-flex items-center gap-1.5 text-fg-muted">
                <span
                  :class="['h-2 w-2 rounded-full', row.tier === 'eco' ? 'bg-brand-500' : row.tier === 'balanced' ? 'bg-brand-400' : 'bg-brand-300']"
                  aria-hidden="true"
                />
                {{ row.label }}
              </span>
              <span class="tabular-nums text-fg">{{ t('autoRouter.shadowObserve.tierCount', { count: row.count, pct: row.pct }) }}</span>
            </div>
          </div>
        </section>

        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <section class="gx-card space-y-3 p-4" data-test="ar-shadow-suggested">
            <h4 class="text-body font-medium text-fg">{{ t('autoRouter.shadowObserve.suggestedModels') }}</h4>
            <p v-if="!suggestedRows.length" class="text-caption text-fg-muted">{{ t('autoRouter.shadowObserve.noModelData') }}</p>
            <ul v-else class="space-y-2">
              <li v-for="row in suggestedRows" :key="row.model" class="space-y-1">
                <div class="flex items-center justify-between gap-2 text-caption">
                  <code class="min-w-0 break-all font-mono text-fg">{{ row.model }}</code>
                  <span class="shrink-0 tabular-nums text-fg-muted">{{ row.count }}</span>
                </div>
                <div class="h-1.5 overflow-hidden rounded-full bg-surface-2">
                  <div class="h-full rounded-full bg-brand-500" :style="{ width: `${Math.round((row.count / maxSuggested) * 100)}%` }" />
                </div>
              </li>
            </ul>
          </section>
          <section class="gx-card space-y-3 p-4" data-test="ar-shadow-fallback">
            <h4 class="text-body font-medium text-fg">{{ t('autoRouter.shadowObserve.fallbackModels') }}</h4>
            <p v-if="!fallbackRows.length" class="text-caption text-fg-muted">{{ t('autoRouter.shadowObserve.noModelData') }}</p>
            <ul v-else class="space-y-2">
              <li v-for="row in fallbackRows" :key="row.model" class="space-y-1">
                <div class="flex items-center justify-between gap-2 text-caption">
                  <code class="min-w-0 break-all font-mono text-fg">{{ row.model }}</code>
                  <span class="shrink-0 tabular-nums text-fg-muted">{{ row.count }}</span>
                </div>
                <div class="h-1.5 overflow-hidden rounded-full bg-surface-2">
                  <div class="h-full rounded-full bg-warning-500" :style="{ width: `${Math.round((row.count / maxFallback) * 100)}%` }" />
                </div>
              </li>
            </ul>
          </section>
        </div>

        <section class="gx-card space-y-3 p-4" data-test="ar-shadow-recent">
          <div class="flex flex-wrap items-end justify-between gap-3">
            <h4 class="text-body font-medium text-fg">{{ t('autoRouter.shadowObserve.recentSamples') }}</h4>
            <div class="flex flex-wrap items-end gap-3">
              <div class="min-w-[160px]">
                <label for="ar-shadow-tier-filter" class="gx-form-label">{{ t('autoRouter.shadowObserve.tierFilter') }}</label>
                <GxSelect
                  id="ar-shadow-tier-filter"
                  :model-value="tierFilter"
                  :options="tierOptions"
                  :searchable="false"
                  :aria-label="t('autoRouter.shadowObserve.tierFilter')"
                  data-test="ar-shadow-tier-filter"
                  @update:model-value="(v) => (tierFilter = tierOf(v))"
                />
              </div>
              <label class="gx-check-label">
                <GxToggle v-model="onlyDegraded" data-test="ar-shadow-only-degraded" />
                <span>{{ t('autoRouter.shadowObserve.onlyDegraded') }}</span>
              </label>
            </div>
          </div>

          <div class="overflow-x-auto">
            <table class="gx-table min-w-[760px]">
              <thead>
                <tr>
                  <th>{{ t('autoRouter.shadowObserve.table.time') }}</th>
                  <th>{{ t('autoRouter.shadowObserve.table.profile') }}</th>
                  <th>{{ t('autoRouter.shadowObserve.table.tier') }}</th>
                  <th>{{ t('autoRouter.shadowObserve.table.suggested') }}</th>
                  <th>{{ t('autoRouter.shadowObserve.table.actual') }}</th>
                  <th>{{ t('autoRouter.shadowObserve.table.reason') }}</th>
                  <th>{{ t('autoRouter.shadowObserve.table.degraded') }}</th>
                  <th>{{ t('autoRouter.shadowObserve.table.latency') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="s in filteredRecent" :key="`${s.request_id}:${s.timestamp}`" data-test="ar-shadow-sample-row">
                  <td class="whitespace-nowrap text-caption text-fg-muted">{{ formatTime(s.timestamp) }}</td>
                  <td class="font-mono text-caption text-fg">{{ s.profile }}</td>
                  <td class="text-caption text-fg">{{ tierLabel(s.tier) }}</td>
                  <td class="font-mono text-caption text-fg">{{ s.suggested_model || '—' }}</td>
                  <td class="font-mono text-caption text-fg">{{ s.actual_model || '—' }}</td>
                  <td class="text-caption text-fg">{{ reasonText(s.reason) }}</td>
                  <td class="text-caption text-fg">{{ degradedText(s.degraded_reason) }}</td>
                  <td class="whitespace-nowrap tabular-nums text-caption text-fg">{{ s.latency_ms.toFixed(1) }} ms</td>
                </tr>
                <tr v-if="!filteredRecent.length">
                  <td colspan="8" class="py-6 text-center text-caption text-fg-muted">{{ t('autoRouter.shadowObserve.noFilteredSamples') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>
      </div>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <GxButton data-test="ar-shadow-adjust-rules" @click="emit('adjust-rules', profile || undefined)">
          {{ t('autoRouter.shadowObserve.adjustRules') }}
        </GxButton>
        <GxButton v-if="canSwitchActive" variant="primary" data-test="ar-shadow-observe-switch-active" @click="emit('switch-active', profile || undefined)">
          {{ t('autoRouter.shadowObserve.switchActive') }}
        </GxButton>
      </div>
    </template>
  </GxDrawer>

  <GxConfirmDialog
    :show="confirmReset"
    :title="t('autoRouter.shadowObserve.resetTitle')"
    :message="resetMessage"
    :confirm-text="t('autoRouter.shadowObserve.resetConfirm')"
    :cancel-text="t('common.cancel')"
    danger
    @confirm="confirmResetNow"
    @cancel="confirmReset = false"
  />
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { TIERS, effectiveProfileMode, type Mode, type Profile, type ShadowStats, type Tier } from '@/api/autoRouter'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxEmptyState, GxSelect, GxSpinner, GxStatCard, GxTag, GxToggle } from '@/components/base'
import { translateDegradedReason, translateDryRunReason } from './dryRunReason'

/**
 * 影子观察结果抽屉：只读展示真实影子流量统计与最近样本，样本来源（集群共享 / 单实例内存）由后端 scope 决定。
 * 数据由父页面拉取；本组件负责筛选、展示、清空确认与两个收口动作。
 */
const props = defineProps<{
  show: boolean
  profile: string
  profiles: Profile[]
  globalMode: Mode
  stats: ShadowStats | null
  loading: boolean
  error: string
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'update:profile', profile: string): void
  (e: 'refresh'): void
  (e: 'reset', profile?: string): void
  (e: 'adjust-rules', profile?: string): void
  (e: 'switch-active', profile?: string): void
}>()

const { t, te } = useI18n()

const confirmReset = ref(false)
const tierFilter = ref<Tier | ''>('')
const onlyDegraded = ref(false)

const tr = {
  t: (key: string, named?: Record<string, unknown>) => t(key, named ?? {}),
  te: (key: string) => te(key)
}

const selectedProfile = computed(() => props.profiles.find((p) => p.model_name === props.profile) ?? null)

const canSwitchActive = computed(() => {
  if (props.profile) {
    const p = selectedProfile.value
    return !!p && p.enabled && effectiveProfileMode({ mode: props.globalMode }, p) === 'shadow'
  }
  return props.globalMode === 'shadow'
})

const filterOptions = computed(() => {
  const counts = new Map((props.stats?.profiles ?? []).map((p) => [p.profile, p.total]))
  const names = new Set<string>()
  for (const p of props.profiles) {
    if (p.enabled && effectiveProfileMode({ mode: props.globalMode }, p) === 'shadow') names.add(p.model_name)
  }
  for (const p of props.stats?.profiles ?? []) names.add(p.profile)
  return [
    { value: '', label: t('autoRouter.shadowObserve.allProfiles') },
    ...[...names].sort().map((name) => ({ value: name, label: `${name} (${counts.get(name) ?? 0})` }))
  ]
})

const tierOptions = computed(() => [
  { value: '', label: t('autoRouter.shadowObserve.allTiers') },
  ...TIERS.map((tier) => ({ value: tier, label: t(`autoRouter.step1.tier.${tier}`) }))
])

const hasData = computed(() => (props.stats?.summary.total ?? 0) > 0)

/** 样本来源徽标：只有拿到统计时才知道 scope，加载与失败阶段不展示。 */
const scopeInfo = computed(() => {
  const scope = props.stats?.scope
  if (!scope) return null
  return scope === 'cluster_redis'
    ? { tone: 'brand' as const, label: t('autoRouter.shadowObserve.scope.cluster'), hint: t('autoRouter.shadowObserve.scope.clusterHint') }
    : { tone: 'warning' as const, label: t('autoRouter.shadowObserve.scope.instance'), hint: t('autoRouter.shadowObserve.scope.instanceHint') }
})

const tierRows = computed(() => {
  const total = props.stats?.summary.total ?? 0
  const counts = props.stats?.summary.tier_counts ?? {}
  return TIERS.map((tier) => {
    const count = counts[tier] ?? 0
    return {
      tier,
      label: t(`autoRouter.step1.tier.${tier}`),
      count,
      pct: total > 0 ? Math.round((count / total) * 100) : 0
    }
  })
})

const suggestedRows = computed(() => props.stats?.summary.suggested_models ?? [])
const fallbackRows = computed(() => props.stats?.summary.fallback_models ?? [])
const maxSuggested = computed(() => Math.max(1, ...suggestedRows.value.map((r) => r.count)))
const maxFallback = computed(() => Math.max(1, ...fallbackRows.value.map((r) => r.count)))

const bufferPct = computed(() => {
  const s = props.stats
  if (!s || s.capacity <= 0) return 0
  return Math.round((s.summary.buffered / s.capacity) * 100)
})

const degradedPct = computed(() => {
  const s = props.stats
  if (!s || s.summary.total <= 0) return 0
  return Math.round((s.summary.degraded_count / s.summary.total) * 100)
})

const filteredRecent = computed(() => {
  const recent = props.stats?.recent ?? []
  return recent.filter((s) => (!tierFilter.value || s.tier === tierFilter.value) && (!onlyDegraded.value || !!s.degraded_reason))
})

const emptyDescription = computed(() =>
  props.profile ? t('autoRouter.shadowObserve.emptyProfile') : t('autoRouter.shadowObserve.emptyAll')
)

const resetMessage = computed(() =>
  props.profile
    ? t('autoRouter.shadowObserve.resetMessageProfile', { profile: props.profile })
    : t('autoRouter.shadowObserve.resetMessageAll')
)

function formatTime(iso: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}

function tierLabel(tier: string): string {
  const key = `autoRouter.step1.tier.${tier}`
  return te(key) ? t(key) : tier
}

function reasonText(reason: string): string {
  return translateDryRunReason(reason, tr) || '—'
}

function degradedText(reason: string): string {
  return translateDegradedReason(reason, tr) || '—'
}

function tierOf(value: string | number | boolean | null): Tier | '' {
  return value === 'eco' || value === 'balanced' || value === 'quality' ? value : ''
}

function confirmResetNow(): void {
  confirmReset.value = false
  emit('reset', props.profile || undefined)
}
</script>
