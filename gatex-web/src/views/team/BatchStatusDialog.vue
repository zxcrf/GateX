<template>
  <GxModal :show="show" :title="modalTitle" size="lg" @close="requestClose">
    <div class="space-y-4">
      <p class="text-caption text-fg-muted">{{ isDisable ? t('team.batch.status.disableSubtitle') : t('team.batch.status.enableSubtitle') }}</p>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <div class="rounded-lg border border-border bg-canvas px-4 py-3">
          <div class="gx-kpi-label">{{ isDisable ? t('team.batch.status.statDisableCount') : t('team.batch.status.statEnableCount') }}</div>
          <div :class="['gx-kpi-value tabular-nums', isDisable ? 'text-danger-600' : 'text-success-600']" data-test="status-action-count">
            {{ t('team.batch.balance.peopleCount', { n: actionable.length }) }}
          </div>
        </div>
        <div class="rounded-lg border border-border bg-canvas px-4 py-3">
          <div class="gx-kpi-label">{{ isDisable ? t('team.batch.status.statAffectedKeys') : t('team.batch.status.statRecoverCount') }}</div>
          <div :class="['gx-kpi-value tabular-nums', isDisable && affectedKeyCount > 0 ? 'text-danger-600' : 'text-fg']" data-test="status-keys-count">
            {{ isDisable ? affectedKeyCount : actionable.length }}
          </div>
        </div>
        <div class="rounded-lg border border-border bg-canvas px-4 py-3">
          <div class="gx-kpi-label">{{ isDisable ? t('team.batch.status.statSkipDisabled') : t('team.batch.status.statSkipActive') }}</div>
          <div class="gx-kpi-value tabular-nums text-fg-muted">{{ t('team.batch.balance.peopleCount', { n: skipped.length }) }}</div>
        </div>
      </div>

      <GxAlert :type="isDisable ? 'error' : 'success'">
        {{ isDisable ? t('team.batch.status.disableAlert') : t('team.batch.status.enableAlert') }}
      </GxAlert>

      <div class="space-y-2">
        <div class="flex items-center justify-between gap-2">
          <span class="gx-form-label">{{ t('team.batch.status.tableTitle') }}</span>
          <span class="text-caption text-fg-muted">{{ t('team.batch.move.removeHint') }}</span>
        </div>

        <div class="gx-table-frame max-h-64 overflow-auto">
          <table class="gx-table gx-table-compact gx-table-sticky">
            <thead>
              <tr>
                <th>{{ t('team.batch.move.colMember') }}</th>
                <th>{{ t('team.batch.status.colStatus') }}</th>
                <th>{{ t('team.batch.status.colKeys') }}</th>
                <th>{{ t('team.batch.status.colResult') }}</th>
                <th class="w-10"></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="m in rows" :key="m.id" :class="willSkip(m) && 'bg-canvas text-fg-muted'">
                <td>
                  <div class="font-medium text-fg">{{ m.person.email }}</div>
                  <div v-if="m.person.display_name" class="text-caption text-fg-muted">{{ m.person.display_name }}</div>
                </td>
                <td>
                  <GxStatusBadge :status="m.status === 'active' ? 'active' : 'inactive'" :label="t(`team.memberStatus.${m.status}`)" />
                </td>
                <td>
                  <span v-if="loadingKeys" class="text-caption text-fg-muted">{{ t('team.batch.status.loadingKeys') }}</span>
                  <div v-else-if="keysOfMember(m.id).length > 0" class="flex flex-wrap gap-1">
                    <GxTag v-for="k in keysOfMember(m.id)" :key="k.id" :tone="isDisable && !willSkip(m) ? 'danger' : 'brand'" data-test="status-key-tag">
                      {{ k.name }}
                    </GxTag>
                  </div>
                  <span v-else class="text-caption text-fg-muted">{{ t('team.batch.status.noActiveKeys') }}</span>
                </td>
                <td>
                  <GxTag v-if="willSkip(m)" tone="warning">{{ isDisable ? t('team.batch.status.skipDisabled') : t('team.batch.status.skipActive') }}</GxTag>
                  <span v-else :class="['font-medium', isDisable ? 'text-danger-600' : 'text-success-600']">
                    {{ isDisable ? t('team.batch.status.willDisable') : t('team.batch.status.willEnable') }}
                  </span>
                </td>
                <td class="text-center">
                  <GxButton variant="text" size="sm" :aria-label="t('team.batch.removeRowTip')" :title="t('team.batch.removeRowTip')" @click="removeMember(m.id)">
                    <template #icon><GxIcon name="close" /></template>
                  </GxButton>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <template #footer>
      <span class="mr-auto text-caption text-fg-muted">{{ footerHint }}</span>
      <GxButton :disabled="submitting" @click="requestClose">{{ t('common.cancel') }}</GxButton>
      <GxButton
        :variant="isDisable ? 'danger' : 'primary'"
        :loading="submitting"
        :disabled="actionable.length === 0"
        data-test="status-confirm"
        @click="submit"
      >
        {{ isDisable ? t('team.batch.status.confirmDisable', { n: actionable.length }) : t('team.batch.status.confirmEnable', { n: actionable.length }) }}
      </GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { batchSetMemberStatus, getMembersActiveKeys } from '@/api/team'
import { errorMessage } from '@/api/errors'
import type { ActiveKeyBrief, BatchResult, MemberView } from '@/api/types'
import { GxAlert, GxButton, GxModal, GxStatusBadge, GxTag, useToast } from '@/components/base'
import { GxIcon } from '@/components/icons'

const props = defineProps<{
  show: boolean
  action: 'disable' | 'enable'
  members: MemberView[]
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'done', title: string, result: BatchResult): void
}>()

const { t } = useI18n()
const toast = useToast()

const rows = ref<MemberView[]>([])
const activeKeysMap = ref<Record<string, ActiveKeyBrief[]>>({})
const loadingKeys = ref(false)
const submitting = ref(false)

const isDisable = computed(() => props.action === 'disable')
const targetStatus = computed(() => (isDisable.value ? 'disabled' : 'active'))
const willSkip = (m: MemberView) => m.status === targetStatus.value
const actionable = computed(() => rows.value.filter((m) => !willSkip(m)))
const skipped = computed(() => rows.value.filter((m) => willSkip(m)))
const keysOfMember = (id: number): ActiveKeyBrief[] => activeKeysMap.value[String(id)] ?? []
const affectedKeyCount = computed(() => actionable.value.reduce((sum, m) => sum + keysOfMember(m.id).length, 0))

const modalTitle = computed(() =>
  isDisable.value ? t('team.batch.status.disableTitle', { n: rows.value.length }) : t('team.batch.status.enableTitle', { n: rows.value.length })
)
const footerHint = computed(() => {
  if (actionable.value.length === 0) {
    return isDisable.value ? t('team.batch.status.footerNoneDisabled') : t('team.batch.status.footerNoneActive')
  }
  return isDisable.value ? t('team.batch.status.footerDisableKeys', { n: affectedKeyCount.value }) : t('team.batch.status.footerEnable')
})

watch(
  () => [props.show, props.action, props.members] as const,
  async ([open]) => {
    if (!open) return
    rows.value = [...props.members]
    activeKeysMap.value = {}
    if (rows.value.length === 0) return
    loadingKeys.value = true
    try {
      activeKeysMap.value = await getMembersActiveKeys(rows.value.map((m) => m.id))
    } catch {
      activeKeysMap.value = {}
    } finally {
      loadingKeys.value = false
    }
  }
)

function removeMember(id: number): void {
  rows.value = rows.value.filter((m) => m.id !== id)
  if (rows.value.length === 0) emit('close')
}

function requestClose(): void {
  if (!submitting.value) emit('close')
}

async function submit(): Promise<void> {
  if (submitting.value || actionable.value.length === 0) return
  submitting.value = true
  try {
    const res = await batchSetMemberStatus({
      member_ids: rows.value.map((m) => m.id),
      status: targetStatus.value
    })
    emit('done', isDisable.value ? t('team.batch.status.disableResultTitle') : t('team.batch.status.enableResultTitle'), res)
  } catch (e) {
    toast.error(errorMessage(e))
  } finally {
    submitting.value = false
  }
}
</script>
