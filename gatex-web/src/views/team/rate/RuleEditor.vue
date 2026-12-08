<template>
  <section class="rounded border border-border p-3" :data-test="`${idPrefix}rules-${kind}`">
    <div class="mb-2 flex items-center justify-between gap-3">
      <h4 class="gx-card-title">{{ t(`rate.${kind}`) }}</h4>
      <GxButton size="sm" :disabled="rules.length >= MAX_RULES_PER_KIND" :data-test="`${idPrefix}rules-${kind}-add`" @click="emit('add')">
        <template #icon><GxIcon name="plus" /></template>
        {{ t('rate.addRule') }}
      </GxButton>
    </div>
    <p v-if="rules.length === 0" class="rounded border border-dashed border-border px-3 py-3 text-center text-caption text-fg-muted">{{ t('rate.none') }}</p>
    <div v-for="(rule, i) in rules" :key="i" class="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-start gap-2 py-1" :data-test="`${idPrefix}rule-${kind}`">
      <GxInput
        :id="`${idPrefix}rule-${kind}-${i}-limit`"
        :model-value="rule.limit"
        :label="i === 0 ? t('rate.limit') : undefined"
        :aria-label="t('rate.limit')"
        inputmode="numeric"
        autocomplete="off"
        :error="errors[i]?.limit ? t('rate.limitInvalid', { max: formatNumber(maxLimitOf(kind)) }) : undefined"
        @update:model-value="(v) => patch(i, { limit: v })"
      >
        <template #suffix><span class="text-caption text-fg-muted">{{ t(`rate.unit.${kind}`) }}</span></template>
      </GxInput>
      <div>
        <label v-if="i === 0" :for="`${idPrefix}rule-${kind}-${i}-window`" class="gx-form-label">{{ t('rate.window') }}</label>
        <div class="flex gap-2">
          <GxInput :id="`${idPrefix}rule-${kind}-${i}-window`" class="min-w-0 flex-1" :model-value="rule.value" :aria-label="t('rate.window')" inputmode="numeric" autocomplete="off" @update:model-value="(v) => patch(i, { value: v })" />
          <div class="w-[88px] shrink-0">
            <GxSelect :id="`${idPrefix}rule-${kind}-${i}-unit`" :model-value="rule.unit" :options="unitOptions" :searchable="false" :aria-label="t('rate.window')" @update:model-value="(v) => patch(i, { unit: v as WindowUnit })" />
          </div>
        </div>
        <p v-if="windowError(i)" class="gx-form-error">{{ windowError(i) }}</p>
      </div>
      <button
        type="button"
        class="gx-btn gx-btn-text gx-btn-md gx-btn-icon-only text-icon hover:text-danger-500"
        :class="i === 0 && 'mt-[26px]'"
        :aria-label="`${t('rate.removeRule')} ${i + 1}`"
        :data-test="`${idPrefix}rule-${kind}-remove`"
        @click="emit('remove', i)"
      >
        <GxIcon name="trash" size="16px" />
      </button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { MAX_RULES_PER_KIND } from '@/api/ratePolicies'
import { GxButton, GxInput, GxSelect } from '@/components/base'
import { formatNumber } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { maxLimitOf, WINDOW_UNITS, type RuleDraft, type RuleError, type RuleKind, type WindowUnit } from './rules'

/**
 * The rules of one kind (requests or tokens) of a policy: up to five fixed windows, all enforced. Changes go up
 * as events the form applies to its own state at once (two edits in one tick must not rebuild from a stale prop).
 */
const props = withDefaults(defineProps<{ kind: RuleKind; rules: RuleDraft[]; errors: RuleError[]; /** Keeps ids unique when a scheduled period has its own editors. */ idPrefix?: string }>(), { idPrefix: '' })
const emit = defineEmits<{ (e: 'add'): void; (e: 'remove', index: number): void; (e: 'patch', index: number, change: Partial<RuleDraft>): void }>()
const { t } = useI18n()

const unitOptions = computed(() => WINDOW_UNITS.map((u) => ({ value: u, label: t(`rate.windowUnit.${u}`) })))
const patch = (i: number, p: Partial<RuleDraft>) => emit('patch', i, p)
const windowError = (i: number): string => {
  const e = props.errors[i]?.window
  return e === 'duplicate' ? t('rate.windowDuplicate') : e === 'invalid' ? t('rate.windowInvalid') : ''
}
</script>
