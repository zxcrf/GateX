<template>
  <GxDrawer :show="show" :title="t('routing.accountsDrawer.title', { name: group?.name ?? '' })" :width="920" @close="emit('close')">
    <div class="space-y-3">
      <div class="flex justify-end">
        <GxButton size="sm" :loading="loading" :aria-label="t('routing.accountsDrawer.refresh')" :title="t('routing.accountsDrawer.refresh')" data-test="accounts-refresh" @click="load">
          <GxIcon name="refresh" />
        </GxButton>
      </div>

      <p v-if="total > rows.length" class="text-caption text-warning-700" data-test="accounts-truncated">{{ t('routing.accountsDrawer.truncated', { n: rows.length, total }) }}</p>
      <PanelError v-if="error" :message="error" data-test="accounts-error" @retry="load" />

      <div v-else class="overflow-hidden rounded-lg border border-border bg-surface" :aria-busy="loading" data-test="accounts-table">
        <GxDataTable :columns="columns" :data="rows" :loading="loading && rows.length === 0" row-key="id">
          <template #cell-name="{ row }">
            <div class="min-w-0">
              <span class="font-medium text-fg">{{ row.name }}</span>
              <span class="ml-1 text-caption text-fg-muted tabular-nums">#{{ row.id }}</span>
            </div>
            <p v-if="row.status === 'error' && row.error_message" class="mt-0.5 max-w-xs truncate text-caption text-danger-500" :title="row.error_message">{{ row.error_message }}</p>
          </template>
          <template #cell-status="{ row }">
            <GxStatusBadge :status="row.status" :label="statusText(row.status)" />
          </template>
          <template #cell-schedulable="{ row }">
            <GxStatusBadge :status="row.schedulable ? 'active' : 'inactive'" :label="t(row.schedulable ? 'routing.accountsDrawer.schedulable.on' : 'routing.accountsDrawer.schedulable.off')" data-test="schedulable" />
          </template>
          <template #cell-priority="{ row }">
            <AccountNumberCell
              :value="row.priority"
              :label="t('routing.accountsDrawer.col.priority')"
              :min="PRIORITY_RANGE.min"
              :max="PRIORITY_RANGE.max"
              :hint="t('routing.accountsDrawer.priorityHint')"
              :invalid-text="t('routing.accountsDrawer.invalidInteger', PRIORITY_RANGE)"
              :save="(v) => saveField(row, 'priority', v)"
              data-test="priority"
            />
          </template>
          <template #cell-concurrency="{ row }">
            <AccountNumberCell
              :value="row.concurrency"
              :label="t('routing.accountsDrawer.col.concurrency')"
              :min="CONCURRENCY_RANGE.min"
              :max="CONCURRENCY_RANGE.max"
              :invalid-text="t('routing.accountsDrawer.invalidInteger', CONCURRENCY_RANGE)"
              :save="(v) => saveField(row, 'concurrency', v)"
              data-test="concurrency"
            />
          </template>
          <template #cell-load_factor="{ row }">
            <AccountNumberCell
              :value="row.load_factor ?? null"
              :label="t('routing.accountsDrawer.col.loadFactor')"
              :min="1"
              :max="LOAD_FACTOR_MAX"
              clearable
              :empty-text="t('routing.accountsDrawer.loadFactorDefault')"
              :hint="t('routing.accountsDrawer.loadFactorHint')"
              :invalid-text="t('routing.accountsDrawer.invalidLoadFactor', { max: LOAD_FACTOR_MAX })"
              :save="(v) => saveField(row, 'load_factor', v)"
              data-test="load-factor"
            />
          </template>
          <template #cell-actions="{ row }">
            <!-- AIStack DataTableActions: an action with an icon is an icon-only text button, its label the tooltip -->
            <div class="flex items-center justify-start gap-1">
              <RouterLink
                :to="{ path: '/platform/providers', query: { search: row.name } }"
                class="gx-btn gx-btn-text gx-btn-sm gx-btn-icon-only"
                :aria-label="t('routing.accountsDrawer.providers')"
                :title="t('routing.accountsDrawer.providers')"
                data-test="provider-link"
              >
                <GxIcon name="export" />
              </RouterLink>
            </div>
          </template>
          <template #empty>
            <GxEmptyState :title="t('routing.accountsDrawer.empty')" data-test="accounts-empty" />
          </template>
        </GxDataTable>
      </div>
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { CONCURRENCY_RANGE, LOAD_FACTOR_MAX, listGroupAccounts, PRIORITY_RANGE, updateAccountScheduling, type SchedulingAccount, type SchedulingPatch } from '@/api/routing'
import { GxButton, GxDataTable, GxDrawer, GxEmptyState, GxStatusBadge, useToast, type Column } from '@/components/base'
import { GxIcon } from '@/components/icons'
import PanelError from '@/views/dashboard/PanelError.vue'
import AccountNumberCell from './AccountNumberCell.vue'

/**
 * The accounts bound to one group, with their scheduling numbers editable in place. A save sends ONE field
 * (`{priority}`, `{concurrency}` or `{load_factor}`) and nothing else: credentials, extra and group_ids are not
 * part of the request, so the account's other settings cannot be touched. Pausing or enabling an account is
 * done on 模型供应商; the state is only shown here.
 */
const props = defineProps<{ show: boolean; group: { id: number; name: string } | null }>()
const emit = defineEmits<{ (e: 'close'): void }>()
const { t } = useI18n()
const toast = useToast()

const rows = ref<SchedulingAccount[]>([])
const total = ref(0)
const loading = ref(false)
const error = ref('')

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('routing.accountsDrawer.col.name') },
  { key: 'status', label: t('routing.accountsDrawer.col.status') },
  { key: 'schedulable', label: t('routing.accountsDrawer.col.schedulable') },
  { key: 'priority', label: t('routing.accountsDrawer.col.priority'), class: 'text-right' },
  { key: 'concurrency', label: t('routing.accountsDrawer.col.concurrency'), class: 'text-right' },
  { key: 'load_factor', label: t('routing.accountsDrawer.col.loadFactor'), class: 'text-right' },
  { key: 'actions', label: t('routing.accountsDrawer.col.actions'), width: 80 }
])

const statusText = (s: string): string => (['active', 'inactive', 'error'].includes(s) ? t(`routing.accountsDrawer.status.${s}`) : s)

let seq = 0
async function load(): Promise<void> {
  if (!props.group) return
  const mine = ++seq
  loading.value = true
  error.value = ''
  try {
    const res = await listGroupAccounts(props.group.id)
    if (mine === seq) {
      rows.value = res.items
      total.value = res.total
    }
  } catch (e) {
    if (mine === seq) error.value = errorMessage(e, t('routing.loadFailed'))
  } finally {
    if (mine === seq) loading.value = false
  }
}

watch(
  () => [props.show, props.group?.id] as const,
  ([open]) => {
    if (open) {
      rows.value = []
      void load()
    } else seq++
  },
  { immediate: true }
)

const FIELD_LABEL = { priority: 'priority', concurrency: 'concurrency', load_factor: 'loadFactor' } as const

/** Per row: the number of the last request sent, so only its answer may speak for the row's state. */
const sent = new Map<number, number>()

async function saveField(row: SchedulingAccount, field: keyof typeof FIELD_LABEL, value: number): Promise<void> {
  const field_ = t(`routing.accountsDrawer.col.${FIELD_LABEL[field]}`)
  const mine = (sent.get(row.id) ?? 0) + 1
  sent.set(row.id, mine)
  try {
    const saved = await updateAccountScheduling(row.id, { [field]: value } as SchedulingPatch)
    // The answer is the truth for the field it changed (a cleared load factor is null). The rest of the row (state, the
    // other numbers) is taken from the answer to the LAST request sent only: with two fields in flight, the answer
    // that comes back first or last must not put the other field back to what it was.
    const at = rows.value.findIndex((r) => r.id === row.id)
    if (at >= 0) rows.value[at] = { ...(mine === sent.get(row.id) ? saved : rows.value[at]), [field]: saved[field] }
    toast.success(t('routing.accountsDrawer.saved', { field: field_ }))
  } catch (e) {
    toast.error(`${t('routing.accountsDrawer.saveFailed', { field: field_ })}：${errorMessage(e)}`)
    throw e
  }
}
</script>
