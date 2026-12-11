<template>
  <!--
    One figure of a dashboard: its name (with ⓘ for how it is defined) and a small icon, the figure large, its change as a
    pill (an arrow; green where that way is better, red where worse, grey where neither), then what it was before. A cell
    without a frame: the card around the tiles parts them by hairlines.
  -->
  <div class="flex min-w-0 flex-col bg-surface px-4 py-3.5">
    <div class="flex min-w-0 items-center justify-between gap-2">
      <div class="gx-kpi-label flex min-w-0 items-center" data-test="stat-title">
        <span class="truncate">{{ title }}</span>
        <!-- A button, so it opens by click, touch or Enter (and shows as a title on hover). -->
        <GxTooltip v-if="help || $slots.help" trigger="click" :width-class="$slots.help ? 'w-80' : 'w-64'" data-test="stat-help">
          <template #trigger>
            <button type="button" :title="help" :aria-label="title" class="gx-btn gx-btn-text h-5 w-5 min-w-0 p-0 text-caption text-tertiary hover:text-brand-500" data-test="stat-help-trigger">
              <GxIcon name="info" />
            </button>
          </template>
          <slot name="help">{{ help }}</slot>
        </GxTooltip>
      </div>
      <GxIcon v-if="icon" :name="icon" size="16px" :class="['shrink-0', ICON_TONE[tone]]" aria-hidden="true" />
    </div>
    <div class="gx-kpi-value gx-kpi-value-md mt-1.5 flex min-w-0 items-baseline gap-1 truncate" :title="typeof value === 'string' ? value : undefined" data-test="stat-value">
      <slot name="value">{{ value }}</slot>
    </div>
    <!-- The pill's row is kept while there is none (nothing to compare with yet): the lines under it stay level across the tiles. -->
    <div v-if="delta !== undefined" class="mt-1.5 flex h-[22px] min-w-0 items-center gap-1">
      <template v-for="(d, i) in pills" :key="i">
        <span v-if="d" :class="['inline-flex h-[22px] shrink-0 items-center gap-0.5 rounded px-1.5 text-caption font-medium tabular-nums', PILL[d.tone]]" :data-tone="d.tone" :data-dir="d.dir" data-test="delta">
          <GxIcon v-if="d.dir !== 'flat'" name="arrowUp" size="12px" :class="d.dir === 'down' && 'rotate-180'" aria-hidden="true" />
          {{ d.text }}
        </span>
        <span v-else class="text-caption text-fg-muted" data-test="delta-none">-</span>
      </template>
    </div>
    <p v-if="compare" class="gx-kpi-hint mt-1.5 truncate" :title="compare" :data-test="compareTest">{{ compare }}</p>
    <div v-if="$slots.default" class="gx-kpi-hint mt-1 min-w-0"><slot /></div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { GxTooltip } from '@/components/base'
import { GxIcon, type GxIconName } from '@/components/icons'
import type { Delta } from '../dashboardCompare'

export type TileTone = 'brand' | 'success' | 'warning' | 'danger' | 'ink'

const props = withDefaults(
  defineProps<{
    title: string
    value?: string
    /** How the figure is defined (or the `help` slot, for more than a line). */
    help?: string
    icon?: GxIconName
    tone?: TileTone
    /**
     * The change against the comparison window: null while there is none (the row is kept, empty), undefined for a tile that
     * never has one (no row); two for a pair of figures (a missing one of the two is a dash).
     */
    delta?: Delta | Array<Delta | null> | null
    /** What the comparison window read: `较昨日同期 43,722`. */
    compare?: string
    compareTest?: string
  }>(),
  { value: '', tone: 'brand' }
)

const pills = computed<Array<Delta | null>>(() => (Array.isArray(props.delta) ? props.delta : props.delta ? [props.delta] : []))

const ICON_TONE: Record<TileTone, string> = { brand: 'text-brand-500', success: 'text-success-500', warning: 'text-warning-500', danger: 'text-danger-500', ink: 'text-ink-400' }
const PILL: Record<Delta['tone'], string> = { good: 'bg-success-50 text-success-700', bad: 'bg-danger-50 text-danger-700', flat: 'bg-ink-50 text-ink-500' }
</script>
