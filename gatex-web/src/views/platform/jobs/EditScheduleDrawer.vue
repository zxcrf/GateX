<template>
  <GxDrawer
    :show="show"
    :title="schedule ? `${t('jobs.editTitle')} · ${formatScheduleLabel(schedule.id, t)}` : t('jobs.editTitle')"
    size="lg"
    @close="emit('close')"
  >
    <div v-if="schedule" class="space-y-4" data-test="jobs-edit-drawer">
      <!-- 保存任意改动都会把该调度永久置 config_overridden=true；没有 reset-override 接口。 -->
      <GxAlert type="warning">
        {{ schedule.config_overridden ? t('jobs.editDriftOverridden') : t('jobs.editDriftPending') }}
      </GxAlert>

      <div class="flex items-center justify-between gap-3 rounded border border-border px-3 py-2">
        <div>
          <div class="text-body font-medium text-fg">{{ t('jobs.editEnabled') }}</div>
          <div class="text-caption text-fg-muted">{{ t('jobs.editEnabledHint') }}</div>
        </div>
        <GxToggle v-model="draft.enabled" :aria-label="t('jobs.editEnabled')" data-test="jobs-edit-enabled" />
      </div>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <div>
          <label class="gx-form-label" for="jobs-edit-queue">{{ t('jobs.editQueue') }}</label>
          <GxSelect
            id="jobs-edit-queue"
            v-model="draft.queue"
            :options="queueOptions"
            :searchable="false"
            :aria-label="t('jobs.editQueue')"
            data-test="jobs-edit-queue"
          />
        </div>
        <div>
          <label class="gx-form-label" for="jobs-edit-timeout">{{ t('jobs.editTimeout') }}</label>
          <GxInput id="jobs-edit-timeout" v-model="draft.timeout_seconds" type="number" min="1" data-test="jobs-edit-timeout" />
        </div>
      </div>

      <div>
        <div class="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <span class="gx-form-label !mb-0">{{ t('jobs.editCadence') }}</span>
          <Segmented v-model="draft.schedule_type" :options="cadenceOptions" :label="t('jobs.editCadence')" data-test="jobs-edit-cadence" />
        </div>
        <div v-if="draft.schedule_type === 'cron'" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <GxInput v-model="draft.cron" placeholder="5 * * * *" :aria-label="t('jobs.editCron')" data-test="jobs-edit-cron" />
          <GxInput v-model="draft.timezone" placeholder="Asia/Shanghai" :aria-label="t('jobs.editTimezone')" data-test="jobs-edit-timezone" />
        </div>
        <div v-else>
          <GxInput v-model="draft.every_seconds" type="number" min="1" :aria-label="t('jobs.editEvery')" data-test="jobs-edit-every" />
        </div>
        <p class="gx-form-help" data-test="jobs-edit-cadence-hint">{{ t('jobs.editCadenceHint') }}</p>
      </div>

      <div>
        <label class="gx-form-label" for="jobs-edit-policy">{{ t('jobs.editPolicy') }}</label>
        <GxSelect
          id="jobs-edit-policy"
          v-model="draft.catchup_policy"
          :options="policyOptions"
          :searchable="false"
          :aria-label="t('jobs.editPolicy')"
          data-test="jobs-edit-policy"
        />
      </div>

      <!-- 每种策略只有一个参数；只显示当前策略要用的那个。 -->
      <div v-if="draft.catchup_policy === 'skip'">
        <label class="gx-form-label" for="jobs-edit-misfire">{{ t('jobs.editMisfire') }}</label>
        <GxInput
          id="jobs-edit-misfire"
          v-model="draft.misfire_grace_seconds"
          type="number"
          min="0"
          :hint="t('jobs.editMisfireHint')"
          data-test="jobs-edit-misfire"
        />
      </div>
      <div v-else-if="draft.catchup_policy === 'newest_first'">
        <label class="gx-form-label" for="jobs-edit-max-windows">{{ t('jobs.editMaxWindows') }}</label>
        <GxInput
          id="jobs-edit-max-windows"
          v-model="draft.max_catchup_windows"
          type="number"
          min="1"
          :hint="t('jobs.editMaxWindowsHint')"
          data-test="jobs-edit-max-windows"
        />
      </div>
      <div v-else-if="draft.catchup_policy === 'oldest_first'">
        <label class="gx-form-label" for="jobs-edit-max-age">{{ t('jobs.editMaxAge') }}</label>
        <GxInput
          id="jobs-edit-max-age"
          v-model="draft.max_catchup_age_seconds"
          type="number"
          min="0"
          :hint="t('jobs.editMaxAgeHint')"
          data-test="jobs-edit-max-age"
        />
      </div>
      <div v-else class="rounded border border-border bg-surface-2 p-2.5 text-caption text-fg-muted" data-test="jobs-edit-latest-only">
        {{ t('jobs.editLatestOnlyHint') }}
      </div>

      <div>
        <div class="mb-1 flex flex-wrap items-center justify-between gap-2">
          <span class="text-body font-medium text-fg">{{ t('jobs.editDiffPreview') }}</span>
          <span class="text-caption text-fg-muted" data-test="jobs-edit-dirty-count">
            {{ dirtyCount ? t('jobs.editDiffDirty', { n: dirtyCount }) : t('jobs.editDiffClean') }}
          </span>
        </div>
        <pre class="max-h-48 overflow-auto rounded border border-border bg-surface-2 p-2.5 font-mono text-caption text-fg" data-test="jobs-edit-diff">{{ diffPreview }}</pre>
      </div>
    </div>

    <template #footer>
      <div class="flex w-full items-center justify-between gap-2">
        <span class="text-caption text-fg-muted">
          {{ dirtyCount ? t('jobs.editDiffDirty', { n: dirtyCount }) : t('jobs.editNothing') }}
        </span>
        <div class="flex gap-2">
          <GxButton data-test="jobs-edit-cancel" @click="emit('close')">{{ t('common.cancel') }}</GxButton>
          <GxButton variant="primary" :loading="saving" :disabled="!dirtyCount" data-test="jobs-edit-save" @click="save">
            {{ t('jobs.editSave') }}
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
import { updateJobSchedule, type CatchupPolicy, type JobQueue, type JobSchedule, type ScheduleType } from '@/api/jobs'
import { GxAlert, GxButton, GxDrawer, GxInput, GxSelect, GxToggle, useToast } from '@/components/base'
import { Segmented } from '@/components/house'
import { draftOf, formatQueueLabel, formatScheduleLabel, scheduleDiff, type ScheduleDraft } from './model'

/** 编辑调度策略：只提交脏字段（空 PUT 会被后端 400），节奏 cron / interval 互斥。 */
const props = defineProps<{ show: boolean; schedule: JobSchedule | null; queues: JobQueue[] }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved'): void }>()
const { t } = useI18n()
const toast = useToast()

const draft = ref<ScheduleDraft>({
  enabled: true,
  queue: '',
  schedule_type: 'cron',
  every_seconds: '60',
  cron: '0 * * * *',
  timezone: 'Asia/Shanghai',
  catchup_policy: 'skip',
  misfire_grace_seconds: '60',
  max_catchup_windows: '30',
  max_catchup_age_seconds: '0',
  timeout_seconds: '300'
})
const saving = ref(false)

watch(
  () => props.schedule,
  (s) => {
    if (s) draft.value = draftOf(s)
  },
  { immediate: true }
)

const queueOptions = computed(() => props.queues.map((q) => ({ value: q.name, label: formatQueueLabel(q.name, t) })))
const cadenceOptions = computed<Array<{ value: ScheduleType; label: string }>>(() => [
  { value: 'cron', label: t('jobs.editCron') },
  { value: 'interval', label: t('jobs.editInterval') }
])
const policyOptions = computed<Array<{ value: CatchupPolicy; label: string }>>(() => [
  { value: 'skip', label: t('jobs.policySkip') },
  { value: 'latest_only', label: t('jobs.policyLatestOnly') },
  { value: 'newest_first', label: t('jobs.policyNewestFirst') },
  { value: 'oldest_first', label: t('jobs.policyOldestFirst') }
])

const diff = computed(() => (props.schedule ? scheduleDiff(props.schedule, draft.value) : {}))
const dirtyCount = computed(() => Object.keys(diff.value).length)
const diffPreview = computed(() => JSON.stringify(diff.value, null, 2))

async function save(): Promise<void> {
  const schedule = props.schedule
  if (!schedule || dirtyCount.value === 0 || saving.value) return
  saving.value = true
  try {
    await updateJobSchedule(schedule.id, diff.value)
    toast.success(t('jobs.editSaved', { id: schedule.id }))
    emit('saved')
  } catch (err) {
    toast.error(errorMessage(err))
  } finally {
    saving.value = false
  }
}
</script>
