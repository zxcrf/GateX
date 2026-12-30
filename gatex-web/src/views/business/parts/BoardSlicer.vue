<template>
  <!--
    One multi-select slicer of the pivot (issue 200): a trigger that names itself and how many values it holds, and a panel
    of real checkboxes (Tab and Space work as in any form). Three of these narrow a read — 模型 / 业务分类 / 日期 — and none
    of them touches the hierarchy.
  -->
  <GxDropdown :min-width="200">
    <template #trigger="{ triggerAttrs }">
      <GxButton size="sm" variant="default" v-bind="triggerAttrs" :data-slicer="label" data-test="pivot-slicer-trigger">
        {{ label }}<span v-if="modelValue.length" class="ml-1 text-fg-muted">· {{ modelValue.length }}</span>
      </GxButton>
    </template>

    <!-- Tab is the menu's own key (it would close and refocus): the checkboxes keep it. -->
    <div class="max-h-[60vh] w-56 overflow-y-auto" data-test="pivot-slicer-panel" @keydown.tab.stop>
      <p v-if="options.length === 0" class="px-2 py-1.5 text-caption text-fg-muted" data-test="pivot-slicer-empty">{{ empty }}</p>
      <label
        v-for="o in options"
        :key="o.value"
        class="flex cursor-pointer items-center gap-2 rounded px-2 py-1 text-body hover:bg-ink-50"
      >
        <input
          type="checkbox"
          class="gx-checkbox"
          :checked="modelValue.includes(o.value)"
          :data-test="'pivot-slicer-option'"
          :data-value="o.value"
          @change="toggle(o.value, ($event.target as HTMLInputElement).checked)"
        />
        <span class="truncate" :title="o.label">{{ o.label }}</span>
      </label>
      <div class="mt-1 border-t border-border pt-1 text-right">
        <GxButton size="sm" variant="text" :disabled="modelValue.length === 0" data-test="pivot-slicer-reset" @click="emit('update:modelValue', [])">
          {{ t('businessBoard.pivot.slicer.clear') }}
        </GxButton>
      </div>
    </div>
  </GxDropdown>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { GxButton, GxDropdown } from '@/components/base'

const props = defineProps<{
  label: string
  options: Array<{ value: string; label: string }>
  modelValue: string[]
  /** What the panel says when the window offers nothing to pick. */
  empty: string
}>()
const emit = defineEmits<{ (e: 'update:modelValue', next: string[]): void }>()

const { t } = useI18n()

/** The next selection in the order the options are listed; a value the panel does not offer keeps its own place after them. */
function toggle(value: string, on: boolean): void {
  const picked = new Set(props.modelValue)
  if (on) picked.add(value)
  else picked.delete(value)
  const order = props.options.map((o) => o.value)
  emit('update:modelValue', [...order.filter((v) => picked.has(v)), ...[...picked].filter((v) => !order.includes(v))])
}
</script>
