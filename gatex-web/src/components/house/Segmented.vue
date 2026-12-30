<template>
  <span class="inline-flex flex-wrap items-center gap-2">
    <!-- antd Segmented (small),选中态由滑动 thumb 表示 -->
    <span ref="groupRef" :class="['gx-segmented', size !== 'md' && 'gx-segmented-sm']" role="group" :aria-label="label">
      <span class="gx-segmented-thumb" aria-hidden="true" />
      <button
        v-for="o in options"
        :key="o.value"
        type="button"
        :aria-pressed="o.value === modelValue"
        :disabled="o.disabled"
        :class="['gx-segmented-item', o.value === modelValue && !o.disabled && 'is-selected']"
        :data-value="o.value"
        @click="emit('update:modelValue', o.value)"
      >
        {{ o.label }}<span v-if="o.count" class="tabular-nums text-tertiary" data-test="segmented-count">{{ o.count }}</span>
      </button>
    </span>
    <!-- Why an option cannot be picked is said next to the switch, not in a tooltip. -->
    <span v-for="o in blocked" :key="o.value" class="text-caption text-fg-muted" data-test="segmented-reason">{{ o.reason }}</span>
  </span>
</template>

<script setup lang="ts" generic="T extends string">
import { computed, ref } from 'vue'
import { useTabsInk } from '@/composables/useTabsInk'

/**
 * A small either/or switch (a chart's metric or granularity, a view of a stored body). `label` names the
 * group for assistive technology. An option can be `disabled`; its `reason` is then shown as text.
 */
const props = defineProps<{ modelValue: T; options: Array<{ value: T; label: string; disabled?: boolean; reason?: string; count?: number }>; label: string; size?: 'sm' | 'md' }>()
const emit = defineEmits<{ (e: 'update:modelValue', value: T): void }>()
const blocked = computed(() => props.options.filter((o) => o.disabled && o.reason))
const groupRef = ref<HTMLElement | null>(null)
useTabsInk(groupRef, [() => props.modelValue], '.gx-segmented-thumb', 'gx-tabs-ink-static', { thumbingClass: 'gx-segmented-thumbing' })
</script>
