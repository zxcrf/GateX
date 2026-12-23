<template>
  <div :class="layout === 'inline' ? 'space-y-1.5' : 'space-y-2'" :data-test="dataTest">
    <template v-if="layout === 'inline'">
      <ol v-if="modelValue.length" class="flex flex-wrap items-center gap-2">
        <li
          v-for="(code, index) in modelValue"
          :key="code"
          :class="[
            'inline-flex max-w-full items-center gap-1.5 rounded-md border border-border bg-surface-2 px-2.5 py-1 text-caption',
            highlight === code && 'ring-1 ring-brand-400'
          ]"
          :data-test="`${dataTest}-row`"
        >
          <span class="shrink-0 tabular-nums text-fg-muted" :data-test="`${dataTest}-rank`">{{ index + 1 }}</span>
          <code class="min-w-0 truncate font-mono text-fg" :data-test="`${dataTest}-code`">{{ code }}</code>
          <div class="ml-1 flex shrink-0 items-center gap-0.5">
            <GxButton
              variant="text"
              size="sm"
              :disabled="disabled || index === 0"
              :aria-label="t('autoRouter.action.moveUp')"
              :data-test="`${dataTest}-up`"
              @click="move(index, index - 1)"
            >
              <template #icon><GxIcon name="chevronUp" /></template>
            </GxButton>
            <GxButton
              variant="text"
              size="sm"
              :disabled="disabled || index === modelValue.length - 1"
              :aria-label="t('autoRouter.action.moveDown')"
              :data-test="`${dataTest}-down`"
              @click="move(index, index + 1)"
            >
              <template #icon><GxIcon name="chevronDown" /></template>
            </GxButton>
            <GxButton
              variant="text"
              size="sm"
              :disabled="disabled"
              :aria-label="t('autoRouter.action.remove')"
              :data-test="`${dataTest}-remove`"
              @click="remove(index)"
            >
              <template #icon><GxIcon name="close" /></template>
            </GxButton>
          </div>
        </li>
      </ol>

      <div class="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <GxSelect
          :id="`${dataTest}-add`"
          class="w-full sm:w-72"
          :model-value="''"
          :options="addOptions"
          :searchable="true"
          :creatable="true"
          :disabled="disabled || addOptions.length === 0"
          :placeholder="placeholder"
          :aria-label="placeholder"
          :data-test="`${dataTest}-add`"
          @update:model-value="add"
        />
        <span v-if="!modelValue.length" class="text-caption text-fg-muted" :data-test="`${dataTest}-empty`">{{ emptyLabel }}</span>
      </div>
    </template>

    <template v-else>
      <ol v-if="modelValue.length" class="space-y-1.5">
        <li
          v-for="(code, index) in modelValue"
          :key="code"
          :class="[
            'flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-border bg-surface px-2 py-1.5 text-caption',
            highlight === code && 'ring-1 ring-brand-400'
          ]"
          :data-test="`${dataTest}-row`"
        >
          <span class="w-4 shrink-0 tabular-nums text-fg-muted" :data-test="`${dataTest}-rank`">{{ index + 1 }}</span>
          <code class="min-w-0 flex-1 basis-24 break-all font-mono text-fg" :data-test="`${dataTest}-code`">{{ code }}</code>
          <div class="ml-auto flex shrink-0 items-center gap-0.5">
            <GxButton
              variant="text"
              size="sm"
              :disabled="disabled || index === 0"
              :aria-label="t('autoRouter.action.moveUp')"
              :data-test="`${dataTest}-up`"
              @click="move(index, index - 1)"
            >
              <template #icon><GxIcon name="chevronUp" /></template>
            </GxButton>
            <GxButton
              variant="text"
              size="sm"
              :disabled="disabled || index === modelValue.length - 1"
              :aria-label="t('autoRouter.action.moveDown')"
              :data-test="`${dataTest}-down`"
              @click="move(index, index + 1)"
            >
              <template #icon><GxIcon name="chevronDown" /></template>
            </GxButton>
            <GxButton
              variant="text"
              size="sm"
              :disabled="disabled"
              :aria-label="t('autoRouter.action.remove')"
              :data-test="`${dataTest}-remove`"
              @click="remove(index)"
            >
              <template #icon><GxIcon name="close" /></template>
            </GxButton>
          </div>
        </li>
      </ol>
      <p v-else class="text-caption text-fg-muted" :data-test="`${dataTest}-empty`">{{ emptyLabel }}</p>

      <GxSelect
        :id="`${dataTest}-add`"
        :model-value="''"
        :options="addOptions"
        :searchable="true"
        :creatable="true"
        :disabled="disabled || addOptions.length === 0"
        :placeholder="placeholder"
        :aria-label="placeholder"
        :data-test="`${dataTest}-add`"
        @update:model-value="add"
      />
    </template>

    <p v-if="hint" class="text-caption text-fg-muted">{{ hint }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, GxSelect, type SelectOption } from '@/components/base'
import { GxIcon } from '@/components/icons'

/**
 * An ordered list of model codes (shadow fallbacks): the order is the order the
 * router tries them, so the editor exposes move up/down beside add/remove.
 */
const props = withDefaults(
  defineProps<{
    modelValue: string[]
    options: SelectOption[]
    placeholder: string
    emptyLabel: string
    hint?: string
    disabled?: boolean
    /** One code to highlight (the one currently effective). */
    highlight?: string
    layout?: 'stack' | 'inline'
    dataTest?: string
  }>(),
  { hint: '', disabled: false, highlight: '', layout: 'stack', dataTest: 'ar-ordered-models' }
)

const emit = defineEmits<{ (e: 'update:modelValue', value: string[]): void }>()

const { t } = useI18n()

/** Only the models not chosen yet, so the picker cannot create duplicates. */
const addOptions = computed<SelectOption[]>(() => {
  const chosen = new Set(props.modelValue)
  return props.options.filter((o) => !chosen.has(String(o.value)))
})

function commit(next: string[]): void {
  emit('update:modelValue', next)
}

function move(from: number, to: number): void {
  if (to < 0 || to >= props.modelValue.length) return
  const next = [...props.modelValue]
  const [item] = next.splice(from, 1)
  next.splice(to, 0, item)
  commit(next)
}

function remove(index: number): void {
  const next = [...props.modelValue]
  next.splice(index, 1)
  commit(next)
}

function add(value: string | number | boolean | null | undefined): void {
  const code = typeof value === 'string' ? value.trim() : ''
  if (!code || props.modelValue.includes(code)) return
  commit([...props.modelValue, code])
}
</script>
