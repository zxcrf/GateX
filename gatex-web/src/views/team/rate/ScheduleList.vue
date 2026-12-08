<template>
  <span v-if="schedules.length === 0" class="text-fg-muted">{{ t('rate.schedule.none') }}</span>
  <ul v-else class="space-y-0.5" data-test="rate-schedules">
    <li v-for="(s, i) in schedules" :key="i" class="flex items-center gap-1.5 whitespace-nowrap" data-test="rate-schedule">
      <GxTooltip width-class="w-72" class="!ml-0 min-w-0">
        <template #trigger>
          <span tabindex="0" class="cursor-help truncate underline decoration-ink-300 decoration-dotted underline-offset-4 outline-none focus-visible:text-brand-600">{{ scheduleText(t, s) }}</span>
        </template>
        <span class="block">{{ t('rate.col.request') }}：{{ rulesText(s.request_rules, 'request') }}</span>
        <span class="block">{{ t('rate.col.token') }}：{{ rulesText(s.token_rules, 'token') }}</span>
      </GxTooltip>
      <span class="sr-only">{{ t('rate.col.request') }}：{{ rulesText(s.request_rules, 'request') }}；{{ t('rate.col.token') }}：{{ rulesText(s.token_rules, 'token') }}</span>
      <GxTag v-if="active === i" tone="success" data-test="rate-schedule-active">{{ t('rate.schedule.active') }}</GxTag>
    </li>
  </ul>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { RateRule, RateSchedule } from '@/api/ratePolicies'
import { GxTag, GxTooltip } from '@/components/base'
import { ruleText, type RuleKind } from './rules'
import { scheduleText } from './schedules'

/** A policy's periods, one line each (the rules on hover), the one in force now marked; — without periods. */
defineProps<{ schedules: RateSchedule[]; active: number | null }>()
const { t } = useI18n()

const rulesText = (rules: RateRule[], kind: RuleKind): string => (rules.length ? rules.map((r) => ruleText(t, r, kind)).join('，') : t('rate.none'))
</script>
