<template>
  <!-- AIStack QueryFilter cell: no caption (the control names itself; the label stays for assistive technology),
       200-240px wide, a faint brand ring while the filter deviates from its default.
       Expanded grid mode (QueryFilter.grid): the cell fills its grid track — no 200-240px cap / flex-1. -->
  <div :class="['min-w-0', grid ? 'w-full sm:w-auto' : 'w-full sm:w-auto sm:min-w-[200px] sm:max-w-[240px] sm:flex-1']" data-test="query-field">
    <label v-if="!labelHidden" :for="id" class="sr-only">{{ label }}</label>
    <div :class="['min-w-0 rounded ring-1 transition-shadow duration-200', active ? 'ring-brand-500/40 focus-within:ring-transparent' : 'ring-transparent']">
      <slot :id="id" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, provide, toRef, useId } from 'vue'
import { fieldLabelKey } from '@/components/base/internal/fieldLabel'
import { queryFilterKey, queryFilterMoreKey } from './queryFilterContext'

const props = defineProps<{
  label?: string
  /** No caption above the control (it names itself, e.g. a checkbox with its own text); `label` is then unused. */
  labelHidden?: boolean
  /** The filter currently deviates from its default. Hidden (更多) fields use it for the badge and auto-open. */
  active?: boolean
  /** Width hints for the QueryFilter collapse math (see queryFilterMath.ts); the field itself ignores them. */
  span?: 1 | 2
  fit?: 'content'
  estimateWidth?: number
  grow?: boolean
}>()

defineSlots<{ default(props: { id: string }): unknown }>()

/** Bind this to the control: `<GxInput :id="id">`. */
const id = `qf-${useId()}`

provide(
  fieldLabelKey,
  computed(() => (props.labelHidden ? undefined : props.label))
)

const filter = inject(queryFilterKey, null)
const inMore = inject(queryFilterMoreKey, false)
if (filter && inMore) onBeforeUnmount(filter.register(toRef(props, 'active')))

/** Expanded grid mode: the cell fills its grid track (no 200-240px cap). */
const grid = computed(() => filter?.grid.value ?? false)
</script>
