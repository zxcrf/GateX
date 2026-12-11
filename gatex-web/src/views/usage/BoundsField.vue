<template>
  <div
    class="fit-control gx-field h-ctl min-w-0"
    :class="invalid && 'is-invalid'"
    :title="problem ?? undefined"
    :data-test="dataTest"
  >
    <span v-if="problem" class="sr-only" role="alert" data-test="bounds-problem">{{ problem }}</span>
    <input
      :value="min ?? ''"
      type="number"
      inputmode="numeric"
      min="0"
      step="1"
      class="gx-field-input h-full w-0 flex-1 px-[11px]"
      :placeholder="name"
      :aria-label="t('usageAll.filter.rangeMin', { name })"
      :aria-invalid="invalid || undefined"
      @input="(e) => emit('update:min', parse(e))"
    />
    <span class="shrink-0 text-fg-muted" aria-hidden="true">~</span>
    <input
      :value="max ?? ''"
      type="number"
      inputmode="numeric"
      min="0"
      step="1"
      class="gx-field-input h-full w-0 flex-1 px-[11px]"
      :placeholder="t('usageAll.filter.max')"
      :aria-label="t('usageAll.filter.rangeMax', { name })"
      :aria-invalid="invalid || undefined"
      @input="(e) => emit('update:max', parse(e))"
    />
    <span v-if="unit" class="shrink-0 pr-2.5 text-caption text-fg-muted">{{ unit }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { badBound, MAX_BOUND } from './usageFilters'

/**
 * A min ~ max pair of whole numbers in one control (the latency, token and cache hit rate ranges); an empty side is
 * open. What is typed is what the value holds (never rounded or dropped behind the user's back): a negative,
 * fractional or too large number (above `limit`, MAX_BOUND by default), or a minimum above the maximum, is marked
 * invalid here and the bar does not search with it.
 */
const props = defineProps<{ name: string; min: number | null; max: number | null; unit?: string; limit?: number; dataTest?: string }>()
const emit = defineEmits<{ (e: 'update:min', v: number | null): void; (e: 'update:max', v: number | null): void }>()
const { t } = useI18n()

const problem = computed((): string | null => {
  const limit = props.limit ?? MAX_BOUND
  if (badBound(props.min, limit) || badBound(props.max, limit)) return t('usageAll.boundInvalid', { name: props.name, max: limit })
  if (props.min !== null && props.max !== null && props.min > props.max) return t('usageAll.filter.rangeInvalid', { name: props.name })
  return null
})
const invalid = computed(() => problem.value !== null)

function parse(e: Event): number | null {
  const raw = (e.target as HTMLInputElement).value.trim()
  if (raw === '') return null
  const n = Number(raw)
  return Number.isFinite(n) ? n : null
}
</script>
