<template>
  <!-- A plan's name and quota; submitted by a button of the surrounding dialog (form="plan-form"). -->
  <form id="plan-form" class="space-y-4" novalidate data-test="plan-form" @submit.prevent="emit('submit')">
    <GxInput id="plan-name" v-model="form.name" class="gx-form-item" :label="t('billing.plans.name')" :placeholder="t('billing.plans.namePlaceholder')" :error="errors.name" maxlength="32" required autocomplete="off" data-test="plan-name" />
    <div class="grid grid-cols-3 gap-3">
      <GxInput
        v-for="w in PLAN_WINDOWS"
        :id="`plan-${w}`"
        :key="w"
        v-model="form[w]"
        type="text"
        inputmode="decimal"
        :label="t(`billing.plans.${w}`)"
        :error="errors[w]"
        :placeholder="t('billing.subs.unlimited')"
        autocomplete="off"
        :data-test="`plan-${w}`"
      />
    </div>
    <p class="text-caption text-fg-muted">{{ t('billing.plans.limitHint') }}</p>
    <p v-if="errors.form" class="gx-form-error" data-test="plan-form-error">{{ errors.form }}</p>
  </form>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { GxInput } from '@/components/base'
import { PLAN_WINDOWS, type PlanForm, type PlanFormErrors } from './usePlanEditor'

/** The fields of one plan (usePlanEditor's form, edited in place); the editor validates and saves it on `submit`. */
const form = defineModel<PlanForm>({ required: true })
defineProps<{ errors: PlanFormErrors }>()
const emit = defineEmits<{ (e: 'submit'): void }>()
const { t } = useI18n()
</script>
