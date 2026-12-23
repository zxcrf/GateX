<template>
  <!--
    KPI 带 (§6.2, §6.3): 4 cells, or 5 with 预估使用费用 — the money cell exists only while some figure of either window is
    above zero (§3.8; an internal zero-billing deployment hides it). The token cell's second line is 输入复用率
    (context_reuse_rate, §3.5) and 日均 (total / the days the window has passed, §3.1); the 环比 wording is 同期 while the
    period still runs. A figure the server could not divide is `—`, never 0%.
  -->
  <section v-if="error" class="rounded-lg border border-border bg-surface p-4" data-test="kpi-error">
    <GxAlert type="error">
      <span class="text-fg">{{ error }}</span>
      <template #action><GxButton size="sm" @click="emit('retry')">{{ t('businessBoard.error.retry') }}</GxButton></template>
    </GxAlert>
  </section>

  <section v-else class="grid grid-cols-1 gap-4 sm:grid-cols-2" :class="showCost ? 'xl:grid-cols-5' : 'xl:grid-cols-4'" data-test="board-kpi">
    <!-- A window that cannot be asked (an invalid custom range) has nothing to show: no skeleton pretends to be reading. -->
    <div v-if="!data && !loading" class="rounded-lg border border-border bg-surface p-4 sm:col-span-2" :class="showCost ? 'xl:col-span-5' : 'xl:col-span-4'" data-test="kpi-empty">
      <GxEmpty>{{ t('businessBoard.empty.panel') }}</GxEmpty>
    </div>
    <template v-else-if="!data">
      <div v-for="i in cells" :key="i" class="flex h-[96px] items-center rounded-lg border border-border bg-surface p-4">
        <GxSkeleton height="20px" width="60%" />
      </div>
    </template>
    <template v-else>
      <GxStatCard plain :title="t('businessBoard.kpi.tokens')" :value="formatCompact(data.totals.total_tokens)" data-test="kpi-tokens">
        <template #hint>
          <span class="flex flex-wrap items-center gap-x-2">
            <span>{{ t('businessBoard.kpi.reuseRate') }} {{ reuseText }}</span>
            <span aria-hidden="true">·</span>
            <span>{{ t('businessBoard.kpi.dailyAverage') }} {{ dailyText }}</span>
          </span>
          <span v-if="tokensCompare.text" :class="['mt-1 block', tokensCompare.cls]" data-test="kpi-tokens-compare">{{ tokensCompare.text }}</span>
        </template>
      </GxStatCard>

      <GxStatCard plain :title="t('businessBoard.kpi.calls')" :value="formatNumber(data.totals.requests)" data-test="kpi-calls">
        <template #hint>
          <span>{{ t('businessBoard.kpi.avgPerCall') }} {{ avgPerCallText }}</span>
          <span v-if="callsCompare.text" :class="['mt-1 block', callsCompare.cls]" data-test="kpi-calls-compare">{{ callsCompare.text }}</span>
        </template>
      </GxStatCard>

      <GxStatCard plain :title="t('businessBoard.kpi.activeMembers')" :value="`${formatNumber(data.adoption.active_members)} / ${formatNumber(data.adoption.total_members)}`" data-test="kpi-active">
        <template #hint>
          <span>{{ t('businessBoard.kpi.coveredTeams') }} {{ formatNumber(data.adoption.covered_teams) }}</span>
        </template>
      </GxStatCard>

      <GxStatCard plain :title="t('businessBoard.kpi.penetration')" :value="penetrationText" data-test="kpi-penetration">
        <template #hint>
          <span>{{ t('businessBoard.col.members') }} {{ formatNumber(data.adoption.total_members) }}</span>
        </template>
      </GxStatCard>

      <GxStatCard v-if="showCost" plain :title="t('businessBoard.kpi.cost')" :value="formatMoney(data.totals.cost, 2)" data-test="kpi-cost">
        <template #hint>
          <span v-if="costCompare.text" :class="costCompare.cls" data-test="kpi-cost-compare">{{ costCompare.text }}</span>
        </template>
      </GxStatCard>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { BusinessSummary } from '@/api/businessBoard'
import { GxAlert, GxButton, GxEmpty, GxSkeleton, GxStatCard } from '@/components/base'
import { formatCompact, formatHitRate, formatMoney, formatNumber } from '@/components/house'
import { DASH, compareOf, dailyAverage, hasCost } from '../businessBoardState'

const props = defineProps<{
  data: BusinessSummary | null
  loading: boolean
  error: string
}>()
const emit = defineEmits<{ (e: 'retry'): void }>()

const { t } = useI18n()

/** §3.8: money is shown only when a figure of this window or the one before it is above zero. */
const showCost = computed(() => hasCost(props.data?.totals, props.data?.prev_totals))
const cells = computed(() => (showCost.value ? 5 : 4))

const reuseText = computed(() => {
  const rate = props.data?.totals.context_reuse_rate
  return rate === null || rate === undefined ? DASH : formatHitRate(rate * 100)
})
const dailyText = computed(() => {
  const d = props.data
  if (!d) return DASH
  const avg = dailyAverage(d.totals.total_tokens, d.window.elapsed_days)
  return avg === null ? DASH : formatCompact(avg)
})
const avgPerCallText = computed(() => {
  const totals = props.data?.totals
  return totals && totals.requests > 0 ? formatCompact(totals.total_tokens / totals.requests) : DASH
})
/** §3.4: no staffed member is `—` (the server answers null), never 0%. */
const penetrationText = computed(() => {
  const p = props.data?.adoption.penetration
  return p === null || p === undefined ? DASH : formatHitRate(p * 100) || DASH
})

/** 环比: 较上月同期 while the month runs, 较上月 once it ended (§3.1); `—` when the previous window has nothing. */
function compare(now: number | undefined, prev: number | undefined): { text: string; cls: string } {
  const w = props.data?.window
  if (!w || now === undefined || prev === undefined) return { text: '', cls: '' }
  const c = compareOf(now, prev, w.period, w.is_partial)
  const text = c.percent === null ? `${c.label} ${DASH}` : `${c.label} ${c.percent > 0 ? '+' : ''}${c.percent.toFixed(1)}%`
  const cls = c.percent === null || c.percent === 0 ? 'text-fg-muted' : c.percent > 0 ? 'text-success-600' : 'text-danger-500'
  return { text, cls }
}
const tokensCompare = computed(() => compare(props.data?.totals.total_tokens, props.data?.prev_totals.total_tokens))
const callsCompare = computed(() => compare(props.data?.totals.requests, props.data?.prev_totals.requests))
const costCompare = computed(() => compare(props.data?.totals.cost, props.data?.prev_totals.cost))
</script>
