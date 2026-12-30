<template>
  <GxAlert type="error" banner :title="t('jobs.blockedTitle')" data-test="jobs-blocked-banner">
    <span>{{ t('jobs.blockedBody', { id: formatScheduleLabel(schedule.id, t), lag: humanLag(schedule.lag_seconds) }) }}</span>
    <p v-if="schedule.last_error" class="mt-1 truncate font-mono text-caption" :title="schedule.last_error" data-test="jobs-blocked-error">
      {{ schedule.last_error.split('\n')[0] }}
    </p>
    <template #action>
      <div class="flex items-center gap-2">
        <GxButton size="sm" data-test="jobs-blocked-dead-letters" @click="emit('seeDeadLetters', schedule)">
          {{ t('jobs.blockedDeadLetters') }}
        </GxButton>
        <GxButton size="sm" variant="danger" data-test="jobs-blocked-release" @click="emit('release', schedule)">
          {{ t('jobs.releaseBlock') }}
        </GxButton>
      </div>
    </template>
  </GxAlert>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { JobSchedule } from '@/api/jobs'
import { GxAlert, GxButton } from '@/components/base'
import { formatScheduleLabel, humanLag } from './model'

/** oldest_first 链遇到死信/非停机取消就卡停（blocked）：这里给出诊断与两个运维动作。 */
defineProps<{ schedule: JobSchedule }>()
const emit = defineEmits<{ (e: 'seeDeadLetters', s: JobSchedule): void; (e: 'release', s: JobSchedule): void }>()
const { t } = useI18n()
</script>
