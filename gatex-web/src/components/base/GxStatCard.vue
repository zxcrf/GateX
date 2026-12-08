<template>
  <!-- AIStack StatCard (compact): label, a large bold figure and a hint on the left; the icon in a white tile on the
       right; a soft glow of the tone in the top-right corner. -->
  <!-- `plain` (the dashboards): no glow, no icon tile; the figure in the KPI roles (gx-kpi-*). `cell`: without a frame of its own, inside a card that parts its cells by hairlines. -->
  <div :class="[cell ? 'bg-surface px-4 py-3' : 'gx-card p-4', 'relative min-w-0 cursor-default overflow-hidden']">
    <div v-if="!quiet" :class="['pointer-events-none absolute -right-12 -top-12 h-32 w-32 rounded-full bg-gradient-to-br opacity-70 ring-1 blur-2xl', glowClass]" aria-hidden="true"></div>
    <div :class="['relative flex items-start justify-between', quiet ? 'flex-wrap gap-x-5 gap-y-2' : 'gap-3']">
      <div :class="['min-w-0 flex-1', $slots.aside && 'basis-36']">
        <div :class="['flex min-w-0 items-center gap-1', quiet ? 'gx-kpi-label' : 'text-xs font-medium text-ink-500']" data-test="stat-title">
          <span class="truncate">{{ title }}</span>
          <!-- How the figure is defined: a button, so it opens by click, touch or Enter (and shows as a title on hover). -->
          <GxTooltip v-if="help" trigger="click" :content="help" data-test="stat-help">
            <template #trigger>
              <button type="button" :title="help" :aria-label="title" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption text-tertiary hover:text-brand-500" data-test="stat-help-trigger">
                <GxIcon name="info" />
              </button>
            </template>
          </GxTooltip>
        </div>
        <!-- The figure; a card with more than one (a total and a count side by side) draws them in the `value` slot, at the same size. -->
        <div v-if="$slots.value" :class="['flex flex-wrap items-baseline gap-x-4 gap-y-0', valueClass]" data-test="stat-value">
          <slot name="value" />
        </div>
        <div v-else :class="['flex items-baseline gap-2', quiet ? 'mt-1' : 'mt-1.5']">
          <p :class="['truncate', cell ? 'gx-kpi-value' : plain ? 'gx-kpi-value gx-kpi-value-md' : 'text-2xl font-bold tracking-tight text-ink-900']" :title="String(formattedValue)" data-test="stat-value">
            {{ formattedValue }}
          </p>
          <span v-if="change !== undefined" :class="['inline-flex items-center gap-1 text-xs font-semibold', trendClass]">
            <GxIcon v-if="changeType !== 'neutral'" name="arrowUp" :class="changeType === 'down' && 'rotate-180'" />
            {{ formattedChange }}
          </span>
        </div>
        <!-- Detail under the figure: a plain line, or whatever the card needs (a small table of percentiles). -->
        <div v-if="hint || $slots.hint" :class="quiet ? 'gx-kpi-hint mt-1' : 'mt-1 text-caption text-ink-500'" data-test="stat-hint">
          <slot name="hint">{{ hint }}</slot>
        </div>
      </div>
      <!-- Beside the figure (a small table of percentiles); it goes below where the card is too narrow for both. -->
      <div v-if="$slots.aside" class="min-w-0 shrink-0 gx-kpi-hint"><slot name="aside" /></div>
      <div v-else-if="icon && !quiet" :class="['flex h-10 w-10 shrink-0 items-center justify-center rounded bg-white/70 text-lg ring-1 ring-ink-200/60', iconClass]">
        <component :is="icon" aria-hidden="true" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { Component } from 'vue'
import { GxIcon } from '@/components/icons'
import GxTooltip from './GxTooltip.vue'

type ChangeType = 'up' | 'down' | 'neutral'
type IconVariant = 'brand' | 'success' | 'warning' | 'danger'

interface Props {
  title: string
  value: number | string
  /** A line under the figure (or the `hint` slot). */
  hint?: string
  /** How the figure is defined: the title's tooltip, marked by a small icon. */
  help?: string
  icon?: Component
  iconVariant?: IconVariant
  change?: number
  changeType?: ChangeType
  formatValue?: (value: number | string) => string
  /** No glow and no icon tile, the figure in the KPI roles: a card of a dashboard, where colour is kept for what is wrong. */
  plain?: boolean
  /** A plain card without a frame of its own: a cell of a card that parts its cells by hairlines. */
  cell?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  changeType: 'neutral',
  iconVariant: 'brand',
  plain: false,
  cell: false
})

const quiet = computed(() => props.plain || props.cell)
/** Several figures side by side (the `value` slot): a cell's are the size of every figure of its strip, a card's its headline. */
const valueClass = computed(() => (props.cell ? 'mt-1 gx-kpi-value' : props.plain ? 'mt-1 gx-kpi-value gx-kpi-value-md' : 'mt-1.5 text-2xl font-bold tracking-tight text-ink-900'))

const formattedValue = computed(() => {
  if (props.formatValue) return props.formatValue(props.value)
  if (typeof props.value === 'number') return props.value.toLocaleString()
  return props.value
})

const formattedChange = computed(() => (props.change === undefined ? '' : `${Math.abs(props.change)}%`))

const iconClass = computed(
  () =>
    ({
      brand: 'text-brand-500',
      success: 'text-success-500',
      warning: 'text-warning-500',
      danger: 'text-danger-500'
    })[props.iconVariant]
)

const glowClass = computed(
  () =>
    ({
      brand: 'from-brand-500/15 to-brand-500/0 ring-brand-500/20',
      success: 'from-success-500/15 to-success-500/0 ring-success-500/20',
      warning: 'from-warning-500/15 to-warning-500/0 ring-warning-500/20',
      danger: 'from-danger-500/15 to-danger-500/0 ring-danger-500/20'
    })[props.iconVariant]
)

const trendClass = computed(
  () =>
    ({
      up: 'text-success-500',
      down: 'text-danger-500',
      neutral: 'text-ink-400'
    })[props.changeType]
)
</script>
