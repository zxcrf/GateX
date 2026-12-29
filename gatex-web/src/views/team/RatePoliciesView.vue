<template>
  <Page>
    <PageHeader>
      <template #actions>
        <GxButton variant="primary" data-test="rate-create" @click="openForm(null)">
          <template #icon><GxIcon name="plus" /></template>
          {{ t('rate.create') }}
        </GxButton>
      </template>
    </PageHeader>

    <RowActionsProvider>
      <div class="overflow-hidden rounded-lg border border-border bg-surface" :aria-busy="policies.loading.value" data-focus-fallback tabindex="-1" data-test="rate-policies">
        <GxDataTable :columns="policyColumns" :data="policyRows" :loading="policies.loading.value && policyRows.length === 0" row-key="id">
          <template #cell-policy="{ row }">
            <!-- One line per policy: the description is on hover over the name (and read with the cell), not a second line. -->
            <div class="flex min-w-0 items-center gap-2">
              <GxTooltip v-if="row.description" width-class="w-56" class="!ml-0 min-w-0" data-test="rate-policy-desc">
                <template #trigger>
                  <button type="button" class="cursor-help truncate font-medium text-fg underline decoration-ink-300 decoration-dotted underline-offset-4 hover:text-brand-600" data-test="rate-open" @click="openDetail(row as RatePolicy)">{{ row.name }}</button>
                </template>
                {{ row.description }}
              </GxTooltip>
              <button v-else type="button" class="truncate font-medium text-fg hover:text-brand-600" data-test="rate-open" @click="openDetail(row as RatePolicy)">{{ row.name }}</button>
              <span v-if="row.description" class="sr-only">{{ row.description }}</span>
              <GxTag v-if="row.is_default" tone="brand" data-test="rate-default-tag">{{ t('rate.defaultTag') }}</GxTag>
            </div>
          </template>
          <template #cell-request="{ row }"><RuleList :rules="(row as RatePolicy).request_rules" kind="request" /></template>
          <template #cell-token="{ row }"><RuleList :rules="(row as RatePolicy).token_rules" kind="token" /></template>
          <template #cell-schedule="{ row }"><ScheduleList :schedules="(row as RatePolicy).schedules" :active="(row as RatePolicy).active_schedule" /></template>
          <template #cell-bound="{ row }">
            <span class="whitespace-nowrap tabular-nums text-fg-muted">{{ t('rate.boundCount', { members: formatNumber(row.member_count), keys: formatNumber(row.key_count) }) }}</span>
          </template>
          <template #cell-updated_at="{ row }"><span class="whitespace-nowrap tabular-nums">{{ formatDateTime(row.updated_at) }}</span></template>
          <template #cell-actions="{ row }">
            <RowActions :inline="{ key: 'edit', label: t('rate.edit'), icon: 'pencil' }" :items="policyMenu(row as RatePolicy)" :handler="(k) => onPolicy(k, row as RatePolicy)" />
          </template>
          <template #empty>
            <TableEmpty :error="policies.error.value" :title="t('rate.emptyPolicies')" @retry="policies.reload" />
          </template>
        </GxDataTable>
      </div>
    </RowActionsProvider>

    <PolicyFormDialog :show="form.open" :target="form.target" @close="form.open = false" @saved="onPolicySaved" />
    <PolicyDrawer ref="drawer" :show="detail.open" :policy="detailPolicy" :default-policy="defaultPolicy" :initial-tab="detail.tab" @close="detail.open = false" @bind="(type) => openBind(detailPolicy?.id ?? null, type)" @changed="() => policies.reload()" />
    <BindDialog :show="bind.open" :policies="policyRows" :root-id="rootId" :policy-id="bind.policyId" :fixed-type="bind.type" @close="bind.open = false" @saved="onBound" />
  </Page>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { deleteRatePolicy, listRatePolicies, type RatePolicy, type RateTargetType } from '@/api/ratePolicies'
import { errorMessage } from '@/api/errors'
import { GxButton, GxDataTable, GxTag, GxTooltip, useToast, type Column } from '@/components/base'
import { formatDateTime, formatNumber, Page, PageHeader, RowActions, RowActionsProvider, TableEmpty, type RowMenuItem } from '@/components/house'
import { GxIcon } from '@/components/icons'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useTeamScope } from '@/composables/useTeamScope'
import BindDialog from './rate/BindDialog.vue'
import PolicyDrawer from './rate/PolicyDrawer.vue'
import PolicyFormDialog from './rate/PolicyFormDialog.vue'
import RuleList from './rate/RuleList.vue'
import ScheduleList from './rate/ScheduleList.vue'

/**
 * 限流策略 (platform administrator): named policies of request and token windows, their scheduled periods
 * (时段调度, the one in force now marked), and the members and API keys bound to them (in the detail drawer).
 * Member and key are enforced together; the default policy covers members without a binding.
 * backend/internal/gatex/ratelimit.
 */
const { t } = useI18n()
const toast = useToast()
const scope = useTeamScope()

const policies = useAsyncResource((signal) => listRatePolicies(signal))
const policyRows = computed<RatePolicy[]>(() => policies.data.value ?? [])
const defaultPolicy = computed(() => policyRows.value.find((p) => p.is_default) ?? null)
const policyColumns = computed<Column[]>(() => [
  { key: 'policy', label: t('rate.col.policy') },
  { key: 'request', label: t('rate.col.request') },
  { key: 'token', label: t('rate.col.token') },
  { key: 'schedule', label: t('rate.col.schedule') },
  { key: 'bound', label: t('rate.col.bound') },
  { key: 'updated_at', label: t('rate.col.updated') },
  { key: 'actions', label: t('team.col.actions'), width: 80 }
])

const policyMenu = (p: RatePolicy): RowMenuItem[] => {
  const bound = p.member_count + p.key_count > 0
  return [
    { key: 'detail', label: t('rate.detail'), icon: 'eye' },
    { key: 'bind-member', label: t('rate.bindMember'), icon: 'humanAdd' },
    { key: 'bind-key', label: t('rate.bindKey'), icon: 'chain' },
    { key: 'sep', label: '', divider: true },
    { key: 'delete', label: t('rate.delete'), icon: 'trash', danger: true, disabled: bound, title: bound ? t('rate.deleteBlocked') : undefined, confirm: { title: t('rate.deleteTitle'), message: t('rate.deleteMessage', { name: p.name }) } }
  ]
}

const form = reactive<{ open: boolean; target: RatePolicy | null }>({ open: false, target: null })
function openForm(target: RatePolicy | null): void {
  form.target = target
  form.open = true
}
function onPolicySaved(): void {
  form.open = false
  void policies.reload()
}

async function onPolicy(key: string, p: RatePolicy): Promise<void> {
  if (key === 'edit') return openForm(p)
  if (key === 'detail') return openDetail(p)
  if (key === 'bind-member') return openBind(p.id, 'member')
  if (key === 'bind-key') return openBind(p.id, 'api_key')
  if (key !== 'delete') return
  try {
    await deleteRatePolicy(p.id)
    toast.success(t('rate.deleted'))
  } catch (e) {
    toast.error(errorMessage(e))
  }
  await policies.reload()
}

/* ---- detail: the policy is read from the list by id, so its counts follow every reload ---- */
const drawer = ref<InstanceType<typeof PolicyDrawer> | null>(null)
const detail = reactive<{ open: boolean; id: number | null; tab: RateTargetType }>({ open: false, id: null, tab: 'member' })
const detailPolicy = computed(() => policyRows.value.find((p) => p.id === detail.id) ?? null)
function openDetail(p: RatePolicy, tab: RateTargetType = 'member'): void {
  Object.assign(detail, { open: true, id: p.id, tab })
}

/* ---- bind ---- */
const rootId = computed(() => {
  const all = scope.teams.value
  return all.length ? all.reduce((a, b) => (b.depth < a.depth ? b : a)).id : null
})
const bind = reactive<{ open: boolean; policyId: number | null; type: RateTargetType | null }>({ open: false, policyId: null, type: null })
function openBind(policyId: number | null, type: RateTargetType): void {
  Object.assign(bind, { open: true, policyId, type })
}
async function onBound(): Promise<void> {
  bind.open = false
  await policies.reload()
  await drawer.value?.reload()
}
</script>
