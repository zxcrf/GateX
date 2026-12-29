<template>
  <!--
    KPI 带 (§6.2, §6.3): five cells, or four without money — the money cell exists only while some figure of either window
    is above zero (§3.8; an internal zero-billing deployment hides it). Every cell is one figure of the contract
    (api/businessBoard.ts BusinessTotals / BusinessAdoption) and its second line names the parts it is made of: 输入 / 输出
    / 复用率, 平均输入 ISL / 平均输出 OSL, TTFT P50 with its P90 and the output throughput, the staffed members behind the
    penetration, the price per million and the daily cost. There is no 单次均耗: the contract dropped it. The 环比 wording
    is 同期 while the period still runs; a figure the server could not divide is `—`, never 0%.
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
            <span>{{ t('businessBoard.kpi.input') }} {{ formatCompact(data.totals.prompt_tokens) }}</span>
            <span aria-hidden="true">·</span>
            <span>{{ t('businessBoard.kpi.output') }} {{ formatCompact(data.totals.output_tokens) }}</span>
            <span aria-hidden="true">·</span>
            <span>{{ t('businessBoard.kpi.reuseRate') }} {{ reuseText }}</span>
          </span>
          <span v-if="tokensCompare.text" :class="['mt-1 block', tokensCompare.cls]" data-test="kpi-tokens-compare">{{ tokensCompare.text }}</span>
        </template>
      </GxStatCard>

      <GxStatCard plain :title="t('businessBoard.kpi.calls')" :value="formatNumber(data.totals.requests)" data-test="kpi-calls">
        <template #hint>
          <span class="flex flex-wrap items-center gap-x-2">
            <span>{{ t('businessBoard.kpi.isl') }} {{ tokenText(data.totals.isl) }}</span>
            <span aria-hidden="true">·</span>
            <span>{{ t('businessBoard.kpi.osl') }} {{ tokenText(data.totals.osl) }}</span>
          </span>
          <span v-if="callsCompare.text" :class="['mt-1 block', callsCompare.cls]" data-test="kpi-calls-compare">{{ callsCompare.text }}</span>
        </template>
      </GxStatCard>

      <GxStatCard plain :title="t('businessBoard.kpi.experience')" :value="msText(data.totals.ttft_p50_ms)" data-test="kpi-experience">
        <template #hint>
          <span class="flex flex-wrap items-center gap-x-2">
            <span>{{ t('businessBoard.kpi.ttftP50') }}（{{ t('businessBoard.kpi.ttftP90') }} {{ msText(data.totals.ttft_p90_ms) }}）</span>
            <span aria-hidden="true">·</span>
            <span>{{ t('businessBoard.kpi.tps') }} {{ tpsText(data.totals.output_tps) }}</span>
          </span>
          <span v-if="experienceCompare.text" :class="['mt-1 block', experienceCompare.cls]" data-test="kpi-experience-compare">{{ experienceCompare.text }}</span>
        </template>
      </GxStatCard>

      <GxStatCard plain :title="t('businessBoard.kpi.activity')" :value="penetrationText" data-test="kpi-penetration">
        <template #hint>
          <span class="flex flex-wrap items-center gap-x-2">
            <span>{{ t('businessBoard.kpi.activeShort') }} {{ formatNumber(data.adoption.active_members) }} / {{ formatNumber(data.adoption.total_members) }}</span>
            <span aria-hidden="true">·</span>
            <span>{{ t('businessBoard.kpi.coveredTeams') }} {{ formatNumber(data.adoption.covered_teams) }}</span>
          </span>
        </template>
      </GxStatCard>

      <GxStatCard v-if="showCost" plain :title="t('businessBoard.kpi.cost')" :value="formatMoney(data.totals.cost, 2)" data-test="kpi-cost">
        <template #hint>
          <span class="flex flex-wrap items-center gap-x-2">
            <span>{{ t('businessBoard.kpi.perMillion') }} {{ perMillionText(data.totals.cost_per_million_tokens) }}</span>
            <span aria-hidden="true">·</span>
            <span>{{ t('businessBoard.kpi.dailyAverage') }} {{ dailyCostText }}</span>
          </span>
          <span v-if="costCompare.text" :class="['mt-1 block', costCompare.cls]" data-test="kpi-cost-compare">{{ costCompare.text }}</span>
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
import { DASH, compareLabel, compareOf, hasCost, msText, perMillionText, tokenText, tpsText } from '../businessBoardState'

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
  return rate === null || rate === undefined ? DASH : formatHitRate(rate * 100) || DASH
})
/** §3.1: the daily cost divides by the days the window has passed, never by the days it does not have yet. */
const dailyCostText = computed(() => {
  const d = props.data
  if (!d || !(d.window.elapsed_days > 0)) return DASH
  return formatMoney(d.totals.cost / d.window.elapsed_days, 2)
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

/**
 * TTFT P50 的环比 is a difference, not a rate: `较上月同期 −65 ms（更快）`, green when the first token came sooner.
 * No figure on either side is `较上月同期 —`, never `+0 ms`.
 */
const experienceCompare = computed(() => {
  const w = props.data?.window
  if (!w) return { text: '', cls: '' }
  const label = compareLabel(w.period, w.is_partial)
  const now = props.data?.totals.ttft_p50_ms
  const prev = props.data?.prev_totals.ttft_p50_ms
  if (now === null || now === undefined || prev === null || prev === undefined) return { text: `${label} ${DASH}`, cls: 'text-fg-muted' }
  const delta = Math.round(now - prev)
  const text = `${label} ${delta > 0 ? '+' : ''}${delta} ms（${delta <= 0 ? t('businessBoard.kpi.faster') : t('businessBoard.kpi.slower')}）`
  return { text, cls: delta <= 0 ? 'text-success-600' : 'text-danger-500' }
})
</script>
