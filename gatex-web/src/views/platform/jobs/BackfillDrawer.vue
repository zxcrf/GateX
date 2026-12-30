<template>
  <GxDrawer
    :show="show"
    :title="schedule ? `${t('jobs.backfillTitle')} · ${formatScheduleLabel(schedule.id, t)}` : t('jobs.backfillTitle')"
    @close="emit('close')"
  >
    <div v-if="schedule" class="space-y-4" data-test="jobs-backfill-drawer">
      <GxAlert type="info">{{ t('jobs.backfillNote') }}</GxAlert>

      <div>
        <span class="gx-form-label">{{ t('jobs.backfillPreset') }}</span>
        <div class="flex flex-wrap gap-1.5">
          <button
            v-for="preset in PRESETS"
            :key="preset.hours"
            type="button"
            class="rounded-full border border-border px-2.5 py-0.5 text-caption text-fg-muted transition-colors hover:border-brand-300 hover:text-brand-700"
            :data-test="`jobs-backfill-preset-${preset.hours}`"
            @click="applyPreset(preset.hours)"
          >
            {{ t(preset.labelKey) }}
          </button>
        </div>
      </div>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <div>
          <label class="gx-form-label" for="jobs-backfill-start">{{ t('jobs.backfillStart') }}</label>
          <GxInput
            id="jobs-backfill-start"
            v-model="start"
            type="datetime-local"
            data-test="jobs-backfill-start"
            @update:model-value="ackLarge = false"
          />
        </div>
        <div>
          <label class="gx-form-label" for="jobs-backfill-end">{{ t('jobs.backfillEnd') }}</label>
          <GxInput
            id="jobs-backfill-end"
            v-model="end"
            type="datetime-local"
            data-test="jobs-backfill-end"
            @update:model-value="ackLarge = false"
          />
        </div>
      </div>

      <div>
        <span class="gx-form-label">{{ t('jobs.backfillOrder') }}</span>
        <Segmented v-model="order" :options="orderOptions" :label="t('jobs.backfillOrder')" data-test="jobs-backfill-order" />
        <p class="gx-form-help">{{ t('jobs.backfillOrderHint') }}</p>
      </div>

      <div class="rounded border border-border bg-surface-2 p-3">
        <div class="flex items-center justify-between gap-2">
          <span class="text-caption text-secondary">{{ t('jobs.backfillEstimate') }}</span>
          <span class="font-mono text-body font-semibold tabular-nums" :class="estimateTone" data-test="jobs-backfill-estimate">
            {{ invalid ? '-' : t('jobs.backfillEstimateValue', { n: formatNumber(estimate) }) }}
          </span>
        </div>
        <p class="mt-1 text-caption text-fg-muted">{{ t('jobs.backfillEstimateTarget') }}</p>
      </div>

      <GxAlert v-if="invalid" type="warning" data-test="jobs-backfill-empty">{{ t('jobs.backfillEmpty') }}</GxAlert>
      <GxAlert v-else-if="overCap" type="error" data-test="jobs-backfill-over-cap">{{ t('jobs.backfillOverCap') }}</GxAlert>
      <GxAlert v-else-if="tooMany" type="warning" data-test="jobs-backfill-too-many">
        <div class="space-y-2">
          <span>{{ t('jobs.backfillTooMany', { n: formatNumber(estimate) }) }}</span>
          <label class="gx-check-label">
            <input v-model="ackLarge" type="checkbox" class="gx-checkbox" data-test="jobs-backfill-ack" />
            {{ t('jobs.backfillAck') }}
          </label>
        </div>
      </GxAlert>
    </div>

    <template #footer>
      <div class="flex w-full items-center justify-between gap-2">
        <span class="text-caption text-fg-muted">{{ t('jobs.backfillNoWatermark') }}</span>
        <div class="flex gap-2">
          <GxButton data-test="jobs-backfill-cancel" @click="emit('close')">{{ t('common.cancel') }}</GxButton>
          <GxButton variant="primary" :loading="submitting" :disabled="!canSubmit" data-test="jobs-backfill-submit" @click="submit">
            {{ t('jobs.backfillSubmit') }}
          </GxButton>
        </div>
      </div>
    </template>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { backfillJobSchedule, type BackfillOrder, type JobSchedule } from '@/api/jobs'
import { GxAlert, GxButton, GxDrawer, GxInput, useToast } from '@/components/base'
import { Segmented, formatNumber } from '@/components/house'
import { estimateWindows, formatScheduleLabel, toRfc3339 } from './model'

/** 区间回填：预估窗口数（>200 需勾选确认，>100,000 直接禁用），提交 RFC3339 的 [start, end)。 */
const props = defineProps<{ show: boolean; schedule: JobSchedule | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'submitted', inserted: number): void }>()
const { t } = useI18n()
const toast = useToast()

const PRESETS = [
  { hours: 6, labelKey: 'jobs.backfill6h' },
  { hours: 24, labelKey: 'jobs.backfill24h' },
  { hours: 168, labelKey: 'jobs.backfill7d' },
  { hours: 720, labelKey: 'jobs.backfill30d' }
]
const WARN_AT = 200
const CAP = 100_000

const start = ref('')
const end = ref('')
const order = ref<BackfillOrder>('newest_first')
const ackLarge = ref(false)
const submitting = ref(false)

const orderOptions = computed<Array<{ value: BackfillOrder; label: string }>>(() => [
  { value: 'newest_first', label: t('jobs.backfillOrderNewest') },
  { value: 'oldest_first', label: t('jobs.backfillOrderOldest') }
])

const pad = (n: number): string => String(n).padStart(2, '0')
const toInput = (d: Date): string =>
  `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`

function applyPreset(hours: number): void {
  const now = new Date()
  end.value = toInput(now)
  start.value = toInput(new Date(now.getTime() - hours * 3600_000))
  ackLarge.value = false
}

watch(
  () => props.show,
  (open) => {
    if (open) applyPreset(24)
  },
  { immediate: true }
)

const estimate = computed(() => estimateWindows(props.schedule, start.value, end.value))
const invalid = computed(() => estimate.value <= 0)
const overCap = computed(() => estimate.value > CAP)
const tooMany = computed(() => estimate.value > WARN_AT && !overCap.value)
const canSubmit = computed(() => !invalid.value && !overCap.value && (!tooMany.value || ackLarge.value))
const estimateTone = computed(() => (invalid.value || overCap.value ? 'text-danger-700' : tooMany.value ? 'text-warning-700' : 'text-fg'))

async function submit(): Promise<void> {
  const schedule = props.schedule
  if (!schedule || !canSubmit.value || submitting.value) return
  submitting.value = true
  try {
    const inserted = await backfillJobSchedule(schedule.id, toRfc3339(new Date(start.value)), toRfc3339(new Date(end.value)), order.value)
    toast.success(t('jobs.backfillDone', { order: order.value, n: inserted }))
    emit('submitted', inserted)
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}
</script>
