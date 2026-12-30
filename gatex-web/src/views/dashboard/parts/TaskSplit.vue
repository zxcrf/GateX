<template>
  <section class="gx-card min-w-0 p-4" data-test="dash-tasks">
    <CardHeader :title="t('dash.tasks.title')" :subtitle="t('dash.tasks.subtitle')">
      <template #help>
        <GxTooltip trigger="click" :content="t('dash.tasks.help')">
          <template #trigger>
            <button type="button" :title="t('dash.tasks.help')" :aria-label="t('dash.tasks.title')" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption font-normal text-tertiary hover:text-brand-500" data-test="dash-tasks-help"><GxIcon name="info" /></button>
          </template>
        </GxTooltip>
      </template>
    </CardHeader>
    <GxSkeleton v-if="state.loading && !state.data" height="220px" />
    <PanelError v-else-if="state.error" :message="state.error" data-test="dash-tasks-error" @retry="emit('retry')" />
    <template v-else-if="state.data">
      <!-- How far the rules got: what decides whether stage 2 (the LLM classifier) is worth turning on. -->
      <div class="mb-4 grid grid-cols-1 gap-3 sm:grid-cols-3" data-test="dash-tasks-coverage">
        <div class="rounded-md border border-border px-3 py-2" data-test="dash-tasks-sub-unknown">
          <div class="text-caption text-secondary">{{ t('dash.tasks.subUnknown') }}</div>
          <div class="text-lg font-semibold tabular-nums">{{ pct(unknown.sub.requests) }}</div>
          <div class="text-caption text-tertiary">{{ t('dash.tasks.ofCost', { p: pct(unknown.sub.cost) }) }}</div>
        </div>
        <div class="rounded-md border border-border px-3 py-2" data-test="dash-tasks-macro-unknown">
          <div class="text-caption text-secondary">{{ t('dash.tasks.macroUnknown') }}</div>
          <div class="text-lg font-semibold tabular-nums">{{ pct(unknown.macro.requests) }}</div>
          <div class="text-caption text-tertiary">{{ t('dash.tasks.ofCost', { p: pct(unknown.macro.cost) }) }}</div>
        </div>
        <div class="rounded-md border border-border px-3 py-2" data-test="dash-tasks-labelled">
          <div class="text-caption text-secondary">{{ t('dash.tasks.labelled') }}</div>
          <div class="text-lg font-semibold tabular-nums">{{ pct(labelledShare) }}</div>
          <div class="text-caption text-tertiary">{{ t('dash.tasks.labelledDetail', { n: formatNumber(state.data.labelled.requests), total: formatNumber(state.data.since_tagging.requests) }) }}</div>
          <div class="text-caption text-secondary" data-test="dash-tasks-since">{{ state.data.tagging_since ? t('dash.tasks.since', { time: formatDateTime(state.data.tagging_since) }) : t('dash.tasks.notStarted') }}</div>
        </div>
      </div>
      <GxEmpty v-if="state.data.tags.length === 0" style="height: 120px" data-test="dash-tasks-empty">{{ t('dash.tasks.empty') }}</GxEmpty>
      <template v-else>
        <div class="mb-2 flex min-h-5 items-center gap-1 text-body-sm" data-test="dash-tasks-crumb">
          <button v-if="selected" type="button" class="gx-btn gx-btn-text h-auto min-w-0 p-0 text-brand-500" data-test="dash-tasks-all" @click="emit('select', '')">{{ t('dash.tasks.all') }}</button>
          <span v-else class="text-secondary">{{ t('dash.tasks.mapHint') }}</span>
          <template v-if="selected">
            <span class="text-tertiary">›</span>
            <span class="font-medium" data-test="dash-tasks-current">{{ taskName(selected) }}</span>
          </template>
        </div>
        <!-- 面积 = 费用: the macro categories split the box, each category's tasks split its block. -->
        <div class="relative w-full overflow-hidden rounded-md" :style="{ height: `${MAP_H}px` }" data-test="dash-tasks-map">
          <button
            v-for="b in blocks"
            :key="b.tag"
            type="button"
            class="absolute flex items-start overflow-hidden rounded-[3px] border-0 p-0 text-left text-white transition-opacity focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-text-primary"
            :class="{ 'opacity-50': selected && selected !== b.tag }"
            :style="b.style"
            :data-gx-tooltip="`${taskName(b.tag)} · ${formatMoney(b.cost)} · ${pct(b.share)} · ${formatNumber(b.requests)}`"
            :aria-pressed="selected === b.tag"
            data-test="dash-tasks-block"
            :data-tag="b.tag"
            @click="emit('select', selected === b.tag ? '' : b.tag)"
          >
            <span v-if="b.roomy" class="block px-2 pt-1.5 text-caption leading-tight" :style="{ color: b.ink }">
              <span class="block truncate opacity-80">{{ macroName(b.macro) }}</span>
              <span class="block truncate text-body-sm font-semibold">{{ subName(b.tag) }}</span>
              <span v-if="b.full" class="block truncate tabular-nums">{{ formatMoney(b.cost) }} · {{ pct(b.share) }}</span>
            </span>
          </button>
        </div>
      </template>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TaskStats } from '@/api/dashboardAdmin'
import { GxEmpty, GxSkeleton, GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { CardHeader, formatDateTime, formatMoney, formatNumber } from '@/components/house'
import type { PanelView } from '../panel'
import PanelError from '../PanelError.vue'
import { squarify } from '../treemap'

/**
 * 任务类型: the window's spend by the task label of each call (tasktag rules) as a treemap (area = cost, color = macro
 * category), and how much the rules could not tell. A block picked emits `select` (TaskDrill opens it below). The unknown shares are of the labelled calls; the
 * labelled share is of the calls since tagging went live (`tagging_since`, shown under it): the calls before it cannot have a label.
 */
const props = defineProps<{ state: PanelView<TaskStats>; selected?: string }>()
const emit = defineEmits<{ (e: 'retry'): void; (e: 'select', tag: string): void }>()
const { t, te } = useI18n()

/** part / whole, null without a whole. */
const share = (part: number, whole: number): number | null => (whole > 0 ? part / whole : null)
const pct = (v: number | null): string => (v === null ? '-' : `${(v * 100).toFixed(1)}%`)

/** Of the calls since tagging went live: the calls before it cannot have a label. */
const labelledShare = computed(() => (props.state.data ? share(props.state.data.labelled.requests, props.state.data.since_tagging.requests) : null))
const unknown = computed(() => {
  const d = props.state.data
  const of = (f: { requests: number; actual_cost: number }) => ({
    requests: d ? share(f.requests, d.labelled.requests) : null,
    cost: d ? share(f.actual_cost, d.labelled.actual_cost) : null
  })
  return { sub: of(d?.unknown.sub_unknown ?? { requests: 0, actual_cost: 0 }), macro: of(d?.unknown.macro_unknown ?? { requests: 0, actual_cost: 0 }) }
})

const isUnknown = (tag: string): boolean => tag.endsWith(':unknown')
/** A label the page has no name for (a newer server's) shows as it is. */
const macroName = (m: string): string => (te(`dash.tasks.macro.${m}`) ? t(`dash.tasks.macro.${m}`) : m)
const subName = (tag: string): string => {
  const sub = tag.slice(tag.indexOf(':') + 1)
  return te(`dash.tasks.sub.${sub}`) ? t(`dash.tasks.sub.${sub}`) : sub
}
/** "编程 · 调试排错". */
const taskName = (tag: string): string => `${macroName(tag.slice(0, tag.indexOf(':')))} · ${subName(tag)}`

/** The map is laid out in these units (about its size on a wide screen), then drawn in percentages. */
const MAP_W = 1000
const MAP_H = 300
const GAP = 3
/** A color for each macro category; unknown is grey, a category's unknown tasks a paler shade of it. */
const COLORS: Record<string, string> = {
  software: '#3370ff',
  information: '#14a07a',
  data: '#f29a1a',
  writing: '#9b5de5',
  assistance: '#0fa3c4',
  creative: '#e0598b',
  media: '#7a8b2c',
  retrieval: '#5b6fd6',
  unknown: '#c9cdd4'
}
const colorOf = (macro: string): string => COLORS[macro] ?? '#86909c'

const blocks = computed(() => {
  const d = props.state.data
  if (!d) return []
  const whole = d.labelled.actual_cost
  const macros = squarify(
    d.macros.map((m) => ({ key: m.macro, value: m.actual_cost })),
    0,
    0,
    MAP_W,
    MAP_H
  )
  return macros.flatMap((m) => {
    const tags = d.tags.filter((tg) => tg.macro === m.key)
    // Each category's block, with a gap around it, split by its tasks.
    return squarify(
      tags.map((tg) => ({ key: tg.tag, value: tg.actual_cost })),
      m.x + GAP / 2,
      m.y + GAP / 2,
      m.w - GAP,
      m.h - GAP
    ).map((r) => {
      const tg = tags.find((x) => x.tag === r.key)!
      const pale = m.key === 'unknown' || isUnknown(tg.tag)
      const w = Math.max(r.w - GAP, 1)
      const h = Math.max(r.h - GAP, 1)
      return {
        tag: tg.tag,
        macro: tg.macro,
        cost: tg.actual_cost,
        requests: tg.requests,
        share: share(tg.actual_cost, whole),
        // 文本按块尺寸分级:小块不显示(悬停 title 有完整信息),中等块两行名称,高块再加费用行
        roomy: w >= 60 && h >= 42,
        full: w >= 88 && h >= 56,
        ink: m.key === 'unknown' ? '#4e5969' : '#fff',
        style: {
          left: `${((r.x + GAP / 2) / MAP_W) * 100}%`,
          top: `${((r.y + GAP / 2) / MAP_H) * 100}%`,
          width: `${(w / MAP_W) * 100}%`,
          height: `${(h / MAP_H) * 100}%`,
          background: colorOf(m.key),
          ...(pale && m.key !== 'unknown' ? { filter: 'saturate(0.45) brightness(1.15)' } : {})
        }
      }
    })
  })
})
</script>
