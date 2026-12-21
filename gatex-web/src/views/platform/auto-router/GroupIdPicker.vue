<template>
  <div class="space-y-2" :data-test="dataTest">
    <div v-if="modelValue.length" class="flex flex-wrap gap-1.5" :data-test="`${dataTest}-list`">
      <span
        v-for="id in modelValue"
        :key="id"
        class="inline-flex items-center gap-1 rounded-md border border-border bg-surface px-2 py-1 text-caption text-fg"
        :data-test="`${dataTest}-chip`"
      >
        <span class="font-mono">{{ labelOf(id) }}</span>
        <button
          type="button"
          class="text-fg-muted transition-colors hover:text-danger-600"
          :aria-label="t('autoRouter.action.remove')"
          :data-test="`${dataTest}-remove`"
          @click="remove(id)"
        >
          <GxIcon name="close" size="12px" />
        </button>
      </span>
    </div>
    <p v-else class="text-caption text-fg-muted" :data-test="`${dataTest}-empty`">{{ emptyLabel }}</p>

    <GxSelect
      :id="`${dataTest}-add`"
      :model-value="''"
      :options="addOptions"
      :searchable="true"
      :creatable="true"
      :creatable-prefix="creatablePrefix"
      :disabled="disabled || addOptions.length === 0"
      :placeholder="placeholder"
      :aria-label="placeholder"
      :data-test="`${dataTest}-add`"
      @update:model-value="add"
    />
    <p v-if="hint" class="text-caption text-fg-muted">{{ hint }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxIcon } from '@/components/icons'
import { GxSelect, type SelectOption } from '@/components/base'

/**
 * A set of group ids chosen from the visible groups, with a createable fallback
 * for an id the list does not carry. Used for the shadow canary groups and the
 * entry's allowed groups.
 */
const props = withDefaults(
  defineProps<{
    modelValue: number[]
    /** The groups the operator may pick (already filtered by the page). */
    options: Array<{ id: number; name: string }>
    placeholder: string
    emptyLabel: string
    hint?: string
    disabled?: boolean
    creatablePrefix?: string
    dataTest?: string
  }>(),
  { hint: '', disabled: false, creatablePrefix: '', dataTest: 'ar-group-ids' }
)

const emit = defineEmits<{ (e: 'update:modelValue', value: number[]): void }>()

const { t } = useI18n()

const labels = computed(() => {
  const map = new Map<number, string>()
  for (const g of props.options) map.set(g.id, `${g.name} (#${g.id})`)
  return map
})

const addOptions = computed<SelectOption[]>(() => {
  const chosen = new Set(props.modelValue)
  return props.options.filter((g) => !chosen.has(g.id)).map((g) => ({ value: String(g.id), label: `${g.name} (#${g.id})` }))
})

function labelOf(id: number): string {
  return labels.value.get(id) ?? `#${id}`
}

function remove(id: number): void {
  emit(
    'update:modelValue',
    props.modelValue.filter((x) => x !== id)
  )
}

function add(value: string | number | boolean | null | undefined): void {
  const raw = String(value ?? '').trim()
  const id = Number(raw.replace(/^#/, ''))
  if (!Number.isInteger(id) || id < 1 || props.modelValue.includes(id)) return
  emit('update:modelValue', [...props.modelValue, id])
}
</script>
