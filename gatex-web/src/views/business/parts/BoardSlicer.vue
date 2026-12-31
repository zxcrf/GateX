<template>
  <!--
    One multi-select slicer of the pivot (issue 200): a trigger that names itself and how many values it holds, and a panel
    of real checkboxes (Tab and Space work as in any form). Six of these narrow a read — 模型 / 业务分类 / 日期, and the
    identity ones 部门 / 用户 / API Key (issue 201) — and none of them touches the hierarchy.
  -->
  <GxDropdown ref="dropdownRef" :min-width="200" @open="onOpen" @close="onClose">
    <template #trigger="{ triggerAttrs }">
      <GxButton size="sm" variant="default" v-bind="triggerAttrs" :data-slicer="label" data-test="pivot-slicer-trigger">
        {{ label }}<span v-if="modelValue.length" class="ml-1 font-medium text-brand-600">· {{ modelValue.length }}</span><GxIcon name="chevronDown" size="12px" class="ml-0.5 text-fg-muted" />
      </GxButton>
    </template>

    <!-- Tab is the menu's own key (it would close and refocus): the checkboxes keep it. -->
    <div class="flex max-h-[60vh] w-56 flex-col" data-test="pivot-slicer-panel" @keydown.tab.stop>
      <!-- 选项多时才给一个面板内搜索：只过滤本面板，不进查询 (issue 201) -->
      <div v-if="options.length > 8" class="shrink-0 border-b border-border p-1.5">
        <GxInput v-model="filter" type="search" :placeholder="t('businessBoard.pivot.slicer.search')" data-test="pivot-slicer-filter" />
      </div>
      <div class="min-h-0 flex-1 overflow-y-auto">
        <p v-if="options.length === 0" class="px-2 py-1.5 text-caption text-fg-muted" data-test="pivot-slicer-empty">{{ empty }}</p>
        <label
          v-for="o in shown"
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
          <!-- 名字一行、副行一行，各截断一次，选项永远只有一行高 -->
          <span class="min-w-0 flex-1">
            <span class="block truncate" :title="o.label">{{ o.label }}</span>
            <span v-if="o.sub" class="block truncate text-caption text-fg-muted" :title="o.sub">{{ o.sub }}</span>
          </span>
        </label>
      </div>
      <div class="mt-1 shrink-0 border-t border-border pt-1 text-right">
        <GxButton size="sm" variant="text" :disabled="modelValue.length === 0" data-test="pivot-slicer-reset" @click="emit('update:modelValue', [])">
          {{ t('businessBoard.pivot.slicer.clear') }}
        </GxButton>
      </div>
    </div>
  </GxDropdown>
</template>

<script lang="ts">
/**
 * 同一组 slicer 同时只开一个面板：GxDropdown 自带的 overlayStack 只监听 mousedown，连续 click 或键盘激活
 * 不会关掉上一个面板（issue 201 截图里三个面板横向叠压）。模块级变量让同一页的所有 slicer 共享这一状态。
 */
let closeActiveSlicer: (() => void) | null = null
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, GxDropdown, GxInput } from '@/components/base'
import { GxIcon } from '@/components/icons'

const props = defineProps<{
  label: string
  options: Array<{ value: string; label: string; sub?: string }>
  modelValue: string[]
  /** What the panel says when the window offers nothing to pick. */
  empty: string
}>()
const emit = defineEmits<{ (e: 'update:modelValue', next: string[]): void }>()

const { t } = useI18n()

const dropdownRef = ref<{ close: () => void } | null>(null)
const closeSelf = (): void => dropdownRef.value?.close()
/** 打开自己之前先关掉上一个，所以任何激活方式都只会留下一个面板。 */
function onOpen(): void {
  if (closeActiveSlicer && closeActiveSlicer !== closeSelf) closeActiveSlicer()
  closeActiveSlicer = closeSelf
}
function onClose(): void {
  if (closeActiveSlicer === closeSelf) closeActiveSlicer = null
}
onBeforeUnmount(onClose)

/** The panel's own search: a filter of what is listed, never part of what is asked. */
const filter = ref('')
const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  if (!q) return props.options
  return props.options.filter((o) => o.label.toLowerCase().includes(q) || o.value.toLowerCase().includes(q) || (o.sub ?? '').toLowerCase().includes(q))
})

/** The next selection in the order the options are listed; a value the panel does not offer keeps its own place after them. */
function toggle(value: string, on: boolean): void {
  const picked = new Set(props.modelValue)
  if (on) picked.add(value)
  else picked.delete(value)
  const order = props.options.map((o) => o.value)
  emit('update:modelValue', [...order.filter((v) => picked.has(v)), ...[...picked].filter((v) => !order.includes(v))])
}
</script>
