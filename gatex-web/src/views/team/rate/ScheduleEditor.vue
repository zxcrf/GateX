<template>
  <section class="rounded border border-border p-3" data-test="schedules">
    <div class="mb-2 flex items-center justify-between gap-3">
      <div class="flex items-center gap-1.5">
        <h4 class="gx-card-title">{{ t('rate.schedule.title') }}</h4>
        <GxTooltip width-class="w-72">
          <template #trigger>
            <span tabindex="0" class="inline-flex text-icon outline-none hover:text-brand-500 focus-visible:text-brand-500" :aria-label="t('rate.schedule.hint')" data-test="schedules-hint"><GxIcon name="infoCircle" size="14px" /></span>
          </template>
          {{ t('rate.schedule.hint') }}
        </GxTooltip>
      </div>
      <GxButton size="sm" :disabled="schedules.length >= MAX_SCHEDULES" data-test="schedules-add" @click="emit('add')">
        <template #icon><GxIcon name="plus" /></template>
        {{ t('rate.schedule.add') }}
      </GxButton>
    </div>

    <p v-if="schedules.length === 0" class="rounded border border-dashed border-border px-3 py-3 text-center text-caption text-fg-muted" data-test="schedules-empty">{{ t('rate.schedule.empty') }}</p>
    <div v-else class="space-y-3">
      <GxInput
        id="rate-timezone"
        :model-value="timezone"
        :label="t('rate.schedule.timezone')"
        :hint="t('rate.schedule.timezoneHint')"
        :error="tried && !timezoneOk ? t('rate.schedule.timezoneInvalid') : undefined"
        :maxlength="TIMEZONE_MAX"
        autocomplete="off"
        data-test="rate-timezone"
        @update:model-value="(v) => emit('update:timezone', String(v ?? ''))"
      />

      <div v-for="(s, i) in schedules" :key="i" class="space-y-3 rounded border border-border bg-surface-2 p-3" data-test="schedule">
        <div class="flex items-center justify-between gap-2">
          <span class="text-body font-medium text-fg">{{ t('rate.schedule.index', { n: i + 1 }) }}</span>
          <div class="flex items-center gap-1">
            <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-icon" :disabled="i === 0" :aria-label="`${t('rate.schedule.moveUp')} ${i + 1}`" :title="t('rate.schedule.moveUp')" data-test="schedule-up" @click="emit('move', i, -1)">
              <GxIcon name="chevronUp" size="14px" />
            </button>
            <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-icon" :disabled="i === schedules.length - 1" :aria-label="`${t('rate.schedule.moveDown')} ${i + 1}`" :title="t('rate.schedule.moveDown')" data-test="schedule-down" @click="emit('move', i, 1)">
              <GxIcon name="chevronDown" size="14px" />
            </button>
            <button type="button" class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only text-icon hover:text-danger-500" :aria-label="`${t('rate.schedule.remove')} ${i + 1}`" :title="t('rate.schedule.remove')" data-test="schedule-remove" @click="emit('remove', i)">
              <GxIcon name="trash" size="14px" />
            </button>
          </div>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_minmax(0,1fr)]">
          <GxInput
            :id="`schedule-${i}-name`"
            :model-value="s.name"
            :label="t('rate.schedule.name')"
            :placeholder="t('rate.schedule.namePlaceholder')"
            :maxlength="SCHEDULE_NAME_MAX"
            :error="tried && errors[i]?.name ? t('rate.schedule.nameTooLong', { max: SCHEDULE_NAME_MAX }) : undefined"
            autocomplete="off"
            @update:model-value="(v) => emit('patch', i, { name: String(v ?? '') })"
          />
          <GxInput
            :id="`schedule-${i}-start`"
            type="time"
            :model-value="s.start"
            :label="t('rate.schedule.start')"
            :error="tried && errors[i]?.start ? t('rate.schedule.timeInvalid') : undefined"
            @update:model-value="(v) => emit('patch', i, { start: String(v ?? '') })"
          />
          <GxInput
            :id="`schedule-${i}-end`"
            type="time"
            :model-value="s.end"
            :label="t('rate.schedule.end')"
            :error="tried && errors[i]?.end ? t('rate.schedule.timeInvalid') : undefined"
            @update:model-value="(v) => emit('patch', i, { end: String(v ?? '') })"
          />
        </div>
        <p class="-mt-1 text-caption text-fg-muted" :data-test="`schedule-${i}-summary`">{{ rangeText(t, s.start, s.end) }} · {{ t('rate.schedule.overnightHint') }}</p>

        <div>
          <span :id="`schedule-${i}-days-label`" class="gx-form-label">{{ t('rate.schedule.days') }}</span>
          <div class="flex flex-wrap items-center gap-2">
            <!-- antd Segmented look, several days pressed at once -->
            <span class="gx-segmented gx-segmented-sm" role="group" :aria-labelledby="`schedule-${i}-days-label`">
              <button
                v-for="d in WEEKDAYS"
                :key="d"
                type="button"
                :class="['gx-segmented-item min-w-[32px]', s.days.includes(d) && 'is-selected']"
                :aria-pressed="s.days.includes(d)"
                :aria-label="t(`rate.schedule.day.d${d}`)"
                :data-test="`schedule-${i}-day-${d}`"
                @click="toggleDay(i, d)"
              >
                {{ t(`rate.schedule.dayShort.d${d}`) }}
              </button>
            </span>
            <button v-for="p in presets" :key="p.key" type="button" class="gx-btn gx-btn-text gx-btn-sm px-1.5 text-caption" :data-test="`schedule-${i}-preset-${p.key}`" @click="emit('patch', i, { days: [...p.days] })">{{ t(`rate.schedule.${p.key}`) }}</button>
          </div>
          <p v-if="tried && errors[i]?.days" class="gx-form-error">{{ t('rate.schedule.daysRequired') }}</p>
        </div>

        <RuleEditor
          v-for="kind in KINDS"
          :key="kind"
          :kind="kind"
          :id-prefix="`schedule-${i}-`"
          :rules="s[kind]"
          :errors="tried ? (errors[i]?.[kind] ?? []) : []"
          @add="emit('rules', i, kind, { op: 'add' })"
          @remove="(j) => emit('rules', i, kind, { op: 'remove', index: j })"
          @patch="(j, p) => emit('rules', i, kind, { op: 'patch', index: j, change: p })"
        />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { MAX_SCHEDULES, SCHEDULE_NAME_MAX, TIMEZONE_MAX, type Weekday } from '@/api/ratePolicies'
import { GxButton, GxInput, GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import RuleEditor from './RuleEditor.vue'
import type { RuleKind } from './rules'
import { rangeText, WEEKDAYS, WEEKEND, WORKDAYS, type RuleOp, type ScheduleDraft, type ScheduleError } from './schedules'

/**
 * The scheduled periods (时段调度 / 潮汐) of a policy: up to eight weekly periods, each with its own request and token
 * rules that replace the base rules while it lasts, and the zone they are read in. Like RuleEditor, every change goes
 * up as an event the form applies to its own state.
 */
const props = defineProps<{ schedules: ScheduleDraft[]; errors: ScheduleError[]; timezone: string; timezoneOk: boolean; tried: boolean }>()
const emit = defineEmits<{
  (e: 'add'): void
  (e: 'remove', index: number): void
  (e: 'move', index: number, delta: -1 | 1): void
  (e: 'patch', index: number, change: Partial<ScheduleDraft>): void
  (e: 'rules', index: number, kind: RuleKind, op: RuleOp): void
  (e: 'update:timezone', value: string): void
}>()
const { t } = useI18n()

const KINDS: readonly RuleKind[] = ['request', 'token']
const presets = [
  { key: 'everyDay', days: WEEKDAYS },
  { key: 'workdays', days: WORKDAYS },
  { key: 'weekend', days: WEEKEND }
] as const

function toggleDay(i: number, d: Weekday): void {
  const days = props.schedules[i].days
  emit('patch', i, { days: days.includes(d) ? days.filter((x) => x !== d) : [...days, d].sort((a, b) => a - b) })
}
</script>
